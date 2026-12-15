package app

// Perf batch (2026-12-15), items 1 + 3 (server side):
//
//  1. Responsive image variants for public uploads. Convention for the
//     frontend: append ?w=<pixels> to any /uploads/<name> URL, e.g.
//     /uploads/abc123.jpg?w=320. The server snaps w up to a fixed bucket
//     (96/192/320/640/960/1280), generates that variant on first request
//     (JPEG/PNG only — the stdlib has no WebP codec, so WebP/GIF/video
//     originals are served unchanged), caches it on disk under
//     <dataDir>/thumbs/, and serves it with immutable cache headers +
//     ETag. On-demand (not on upload) so never-viewed uploads cost no
//     CPU/disk and pre-existing uploads get variants too. Upload names
//     are random and content never changes under a name, so originals
//     and variants are both `public, max-age=31536000, immutable`.
//     srcset example: /uploads/x.jpg?w=320 320w, /uploads/x.jpg?w=640 640w
//  3. DB indexes for the hot query shapes (migratePerf), N+1 removal in
//     post enrichment / service images / portfolio attach / Find People
//     (batched IN queries), and short-TTL server-side response caching:
//     the public landing payload (60s, public, ETag/304) and the
//     personalized feed (5s, per-user key, server-side only — the HTTP
//     response stays `private, no-store`, so no shared/browser cache
//     ever holds one user's feed). Any successful mutating /api request
//     bumps a cache generation (apiGuard), invalidating both caches, so
//     a write is never hidden by a stale read for more than the request
//     that made it. TTLs are the backstop for writes that bypass the API
//     (seed/CLI) and for time-based changes (featured expiry, online).

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// --- item 3a: additive indexes for hot shapes not already covered ---
// (hardening.go migrateIndexes + per-feature migrations cover the rest;
// every index here is a shape those do not: feed scan, reaction grouping,
// login-alert history, landing counts, covering review averages, ...)

func (s *Server) migratePerf() error {
	_, err := s.db.Exec(`
CREATE INDEX IF NOT EXISTS idx_posts_feed ON posts(group_id,moderation_hidden,id DESC);
CREATE INDEX IF NOT EXISTS idx_posts_author_visible ON posts(author_id,moderation_hidden,id DESC);
CREATE INDEX IF NOT EXISTS idx_reactions_post_kind ON reactions(post_id,kind);
CREATE INDEX IF NOT EXISTS idx_comments_post_visible ON comments(post_id,moderation_hidden,id);
CREATE INDEX IF NOT EXISTS idx_security_events_user_kind ON security_events(user_id,kind,created_at);
CREATE INDEX IF NOT EXISTS idx_login_attempts_identifier_time ON login_attempts(identifier,created_at);
CREATE INDEX IF NOT EXISTS idx_friendships_requester_status ON friendships(requester_id,status,addressee_id);
CREATE INDEX IF NOT EXISTS idx_users_public ON users(is_banned,is_test,deactivated_at,id);
CREATE INDEX IF NOT EXISTS idx_jobs_status_client ON jobs(status,client_id,id);
CREATE INDEX IF NOT EXISTS idx_reviews_reviewee_stars ON contract_reviews(reviewee_id,stars);
CREATE INDEX IF NOT EXISTS idx_contracts_freelancer_status_updated ON contracts(freelancer_id,status,updated_at);
CREATE INDEX IF NOT EXISTS idx_upload_events_stored_name ON upload_events(stored_name);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);
CREATE INDEX IF NOT EXISTS idx_notifications_user_kind_time ON notifications(user_id,kind,created_at);
CREATE INDEX IF NOT EXISTS idx_messages_to_visible ON messages(to_id,moderation_hidden,id);
CREATE INDEX IF NOT EXISTS idx_wall_comments_profile_visible ON wall_comments(profile_id,moderation_hidden,id);
`)
	return err
}

// --- item 1: responsive upload variants (?w=) ---

// thumbBuckets are the only variant widths generated; a requested ?w=
// snaps UP to the next bucket so srcset sizes stay predictable and the
// on-disk cache cannot be filled with arbitrary widths. ?w= above the
// largest bucket (or missing/invalid) serves the original.
var thumbBuckets = []int{96, 192, 320, 640, 960, 1280}

func thumbBucket(w int) int {
	for _, b := range thumbBuckets {
		if w <= b {
			return b
		}
	}
	return 0
}

const (
	thumbJPEGQuality  = 80
	thumbMaxSource    = 10 << 20 // variants only for sources up to 10MB
	uploadCacheHeader = "public, max-age=31536000, immutable"
)

// serveThumb handles GET /uploads/<name>?w=<px>. Returns false when the
// original should be served instead (no/invalid w, non-JPEG/PNG, source
// already narrower than the bucket, oversize/corrupt source). Variant
// generation is serialized with thumbMu: generation is a few ms on a
// downscaled image, and serializing keeps a burst of first-hits for many
// variants from spiking CPU/RAM on the small VM.
func (s *Server) serveThumb(w http.ResponseWriter, r *http.Request, name, full string, info os.FileInfo) bool {
	rawW := r.URL.Query().Get("w")
	if rawW == "" {
		return false
	}
	want, err := strconv.Atoi(rawW)
	if err != nil || want <= 0 {
		return false
	}
	bucket := thumbBucket(want)
	ext := strings.ToLower(filepath.Ext(name))
	if bucket == 0 || (ext != ".jpg" && ext != ".jpeg" && ext != ".png") {
		return false
	}
	if info.Size() > thumbMaxSource {
		return false
	}
	thumbName := strings.TrimSuffix(name, filepath.Ext(name)) + "_" + strconv.Itoa(bucket) + ext
	thumbPath := filepath.Join(s.dataDir, "thumbs", thumbName)

	s.thumbMu.Lock()
	thumbInfo, statErr := os.Stat(thumbPath)
	if statErr != nil {
		thumbInfo, statErr = s.generateThumb(full, thumbPath, ext, bucket)
	}
	s.thumbMu.Unlock()
	if statErr != nil || thumbInfo == nil {
		return false // fall back to the original; never fail the image
	}

	contentType := "image/jpeg"
	if ext == ".png" {
		contentType = "image/png"
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", uploadCacheHeader)
	h.Set("Content-Disposition", `inline; filename="`+thumbName+`"`)
	h.Set("ETag", fmt.Sprintf(`"%x-%x"`, thumbInfo.Size(), thumbInfo.ModTime().UnixNano()))
	f, err := os.Open(thumbPath)
	if err != nil {
		return false
	}
	defer f.Close()
	// ServeContent answers If-None-Match/If-Modified-Since with 304 and
	// handles HEAD/Range against the variant representation.
	http.ServeContent(w, r, thumbName, thumbInfo.ModTime(), f)
	return true
}

// generateThumb decodes the source (dimension/pixel caps first, same as
// upload processing), downscales to the bucket width and writes the
// variant atomically (temp file + rename). Returns (nil, nil) when the
// source is already at/below the bucket width — serving the original is
// smaller and sharper than a re-encode.
func (s *Server) generateThumb(full, thumbPath, ext string, bucket int) (os.FileInfo, error) {
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxImageDimension || cfg.Height > maxImageDimension ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, fmt.Errorf("thumb: unreadable source")
	}
	if (ext == ".png") != (format == "png") {
		return nil, fmt.Errorf("thumb: format mismatch")
	}
	if cfg.Width <= bucket {
		return nil, nil
	}
	var src image.Image
	if format == "png" {
		src, err = png.Decode(bytes.NewReader(data))
	} else {
		src, err = jpeg.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, err
	}
	// downscaleImage caps the LONGEST side; scale the cap so the WIDTH
	// lands on the bucket for portrait images too.
	maxDim := bucket
	if cfg.Height > cfg.Width {
		maxDim = bucket * cfg.Height / cfg.Width
	}
	img := downscaleImage(src, maxDim)
	var buf bytes.Buffer
	if format == "png" {
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, img); err != nil {
			return nil, err
		}
	} else if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: thumbJPEGQuality}); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(thumbPath), 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(thumbPath), ".thumb-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpName, thumbPath); err != nil {
		return nil, err
	}
	return os.Stat(thumbPath)
}

// --- item 3b: response caches (landing + personalized feed) ---

const (
	landingCacheTTL = 60 * time.Second
	feedCacheTTL    = 5 * time.Second
	feedCacheMax    = 512 // entries; cleared wholesale past this (small VM)
)

type feedCacheEntry struct {
	body    []byte
	ids     []int64 // for hide/delete validation on hit
	gen     uint64
	expires time.Time
}

// invalidateResponseCaches is called by apiGuard after every successful
// mutating /api request. Bumping the generation lazily invalidates the
// landing body and every feed entry without walking the maps.
func (s *Server) invalidateResponseCaches() {
	s.cacheMu.Lock()
	s.cacheGen++
	s.cacheMu.Unlock()
}

// landingFingerprint is a cheap visibility fingerprint (indexed counts)
// validated on every cache hit, so out-of-band changes that bypass the
// API — manual is_test/is_banned flags, seeding, direct DB edits to
// counts — are reflected immediately instead of after the TTL. Content
// edits (names, titles) still rely on mutation invalidation + TTL.
func (s *Server) landingFingerprint() string {
	var print string
	_ = s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM users WHERE is_banned=0 AND is_test=0 AND deactivated_at='') || ':' ||
		(SELECT COALESCE(SUM(is_test),0)+COALESCE(SUM(is_banned),0) FROM users) || ':' ||
		(SELECT COUNT(*) FROM freelancer_profiles) || ':' ||
		(SELECT COUNT(*) FROM services WHERE status='active') || ':' ||
		(SELECT COUNT(*) FROM jobs WHERE status='open') || ':' ||
		(SELECT COALESCE(MAX(id),0) FROM users) || ':' ||
		(SELECT COALESCE(MAX(id),0) FROM services) || ':' ||
		(SELECT COALESCE(MAX(id),0) FROM jobs)`).Scan(&print)
	return print
}

// landingCached returns the marshaled landing payload + its ETag,
// rebuilding at most once per landingCacheTTL (or after a mutation, or
// when the visibility fingerprint changes).
func (s *Server) landingCached(build func() landingResponse) ([]byte, string) {
	print := s.landingFingerprint()
	s.cacheMu.Lock()
	if s.landingBody != nil && s.landingGen == s.cacheGen &&
		s.landingPrint == print && time.Now().Before(s.landingExpires) {
		body, etag := s.landingBody, s.landingETag
		s.cacheMu.Unlock()
		return body, etag
	}
	gen := s.cacheGen
	s.cacheMu.Unlock()

	// Build outside the lock (DB queries); a concurrent rebuild is
	// harmless — last writer wins with equivalent data.
	body, err := json.Marshal(build())
	if err != nil {
		return []byte(`{"stats":{"users":0,"freelancers":0,"services":0,"openJobs":0},"freelancers":[],"services":[]}`), `""`
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`

	s.cacheMu.Lock()
	// Only store if no mutation landed while we were building.
	if s.cacheGen == gen {
		s.landingBody, s.landingETag, s.landingGen = body, etag, gen
		s.landingPrint = print
		s.landingExpires = time.Now().Add(landingCacheTTL)
	}
	s.cacheMu.Unlock()
	return body, etag
}

// serveFeed is listPosts with a per-user server-side cache. The key
// includes the user ID and the `since` cursor, entries live 5s, and any
// successful mutation invalidates them (generation check) — a cached
// feed is therefore never served to a different user and never survives
// a write. The HTTP response itself stays private/no-store.
func (s *Server) serveFeed(w http.ResponseWriter, r *http.Request, user *User, since int64) {
	key := fmt.Sprintf("%d|%d", user.ID, since)
	s.cacheMu.Lock()
	entry, hit := s.feedCache[key]
	gen := s.cacheGen
	s.cacheMu.Unlock()
	if hit && entry.gen == gen && time.Now().Before(entry.expires) &&
		s.feedEntryStillVisible(entry) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(entry.body)
		return
	}

	args := append(visibleArgs(user.ID), user.ID, since)
	posts, err := s.fetchPosts(user, `WHERE p.group_id=0 AND `+visibleClause+`
		AND NOT EXISTS(SELECT 1 FROM user_mutes m WHERE m.muter_id=? AND m.muted_id=p.author_id)
		AND p.id>?`, args...)
	if err != nil {
		fail(w, 500, "could not load posts")
		return
	}
	body, err := json.Marshal(posts)
	if err != nil {
		fail(w, 500, "could not load posts")
		return
	}
	ids := make([]int64, len(posts))
	for i := range posts {
		ids[i] = posts[i].ID
	}
	s.cacheMu.Lock()
	if s.cacheGen == gen {
		if s.feedCache == nil || len(s.feedCache) >= feedCacheMax {
			s.feedCache = map[string]feedCacheEntry{}
		}
		s.feedCache[key] = feedCacheEntry{
			body: body, ids: ids, gen: gen,
			expires: time.Now().Add(feedCacheTTL),
		}
	}
	s.cacheMu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// feedEntryStillVisible guarantees a cached feed never serves a post
// that has since been moderation-hidden or deleted — including by
// out-of-band DB writes that bypass mutation invalidation. One indexed
// COUNT over the cached IDs (<=100) per hit.
func (s *Server) feedEntryStillVisible(entry feedCacheEntry) bool {
	if len(entry.ids) == 0 {
		return true
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM posts
		WHERE moderation_hidden=0 AND id IN (`+inPlaceholders(len(entry.ids))+`)`,
		idArgs(entry.ids)...).Scan(&n)
	return n == len(entry.ids)
}

// statusRecorder captures the response status for apiGuard's cache
// invalidation while preserving Flush (CSV export) via delegation and
// Unwrap for http.ResponseController.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (rec *statusRecorder) WriteHeader(status int) {
	if rec.status == 0 {
		rec.status = status
	}
	rec.ResponseWriter.WriteHeader(status)
}

func (rec *statusRecorder) Write(b []byte) (int, error) {
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return rec.ResponseWriter.Write(b)
}

func (rec *statusRecorder) Flush() {
	if f, ok := rec.ResponseWriter.(http.Flusher); ok {
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		f.Flush()
	}
}

func (rec *statusRecorder) Unwrap() http.ResponseWriter { return rec.ResponseWriter }

// --- item 3c: N+1 removal (batched enrichment) ---

func inPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func idArgs(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

// enrichPostsBatched replaces the old per-post enrichment (4-6 queries
// per post, plus a recursive fetch per shared post) with a fixed handful
// of IN queries for the whole page. Output is identical to the old
// enrichPosts: reaction counts, my reaction, poll options/votes/my vote,
// and one level of shared original (only when visible to the viewer).
func (s *Server) enrichPostsBatched(posts []Post, viewer *User) {
	s.enrichPostsDepth(posts, viewer, 0)
}

func (s *Server) enrichPostsDepth(posts []Post, viewer *User, depth int) {
	if len(posts) == 0 {
		return
	}
	ids := make([]int64, len(posts))
	byID := make(map[int64]*Post, len(posts))
	for i := range posts {
		posts[i].Reactions = map[string]int{}
		ids[i] = posts[i].ID
		byID[posts[i].ID] = &posts[i]
	}
	in := inPlaceholders(len(ids))

	// Reaction counts for the whole page.
	if rows, err := s.db.Query(`SELECT post_id,kind,COUNT(*) FROM reactions
		WHERE post_id IN (`+in+`) GROUP BY post_id,kind`, idArgs(ids)...); err == nil {
		for rows.Next() {
			var postID int64
			var kind string
			var n int
			if rows.Scan(&postID, &kind, &n) == nil {
				if p := byID[postID]; p != nil {
					p.Reactions[kind] = n
				}
			}
		}
		rows.Close()
	}
	// My reactions.
	if rows, err := s.db.Query(`SELECT post_id,kind FROM reactions
		WHERE user_id=? AND post_id IN (`+in+`)`, append([]any{viewer.ID}, idArgs(ids)...)...); err == nil {
		for rows.Next() {
			var postID int64
			var kind string
			if rows.Scan(&postID, &kind) == nil {
				if p := byID[postID]; p != nil {
					p.MyReaction = kind
				}
			}
		}
		rows.Close()
	}
	// Poll options + vote counts.
	if rows, err := s.db.Query(`SELECT o.post_id,o.id,o.label,
		(SELECT COUNT(*) FROM poll_votes v WHERE v.option_id=o.id)
		FROM poll_options o WHERE o.post_id IN (`+in+`) ORDER BY o.post_id,o.sort,o.id`,
		idArgs(ids)...); err == nil {
		for rows.Next() {
			var postID int64
			var o PollOption
			if rows.Scan(&postID, &o.ID, &o.Label, &o.Votes) == nil {
				if p := byID[postID]; p != nil {
					if p.Poll == nil {
						p.Poll = &Poll{Options: []PollOption{}}
					}
					p.Poll.Options = append(p.Poll.Options, o)
					p.Poll.TotalVotes += o.Votes
				}
			}
		}
		rows.Close()
	}
	for i := range posts {
		if poll := posts[i].Poll; poll != nil && poll.TotalVotes > 0 {
			for j := range poll.Options {
				poll.Options[j].Percent = float64(poll.Options[j].Votes) * 100 / float64(poll.TotalVotes)
			}
		}
	}
	// My poll votes.
	if rows, err := s.db.Query(`SELECT post_id,option_id FROM poll_votes
		WHERE user_id=? AND post_id IN (`+in+`)`, append([]any{viewer.ID}, idArgs(ids)...)...); err == nil {
		for rows.Next() {
			var postID, optionID int64
			if rows.Scan(&postID, &optionID) == nil {
				if p := byID[postID]; p != nil && p.Poll != nil {
					p.Poll.MyVote = optionID
				}
			}
		}
		rows.Close()
	}

	if depth >= 1 {
		return // shared originals do not nest further (as before)
	}
	// Shared originals: one visibility sweep + one fetch for all of them.
	sharedIDs := []int64{}
	seen := map[int64]bool{}
	for i := range posts {
		if id := posts[i].SharedPostID; id != 0 && !seen[id] {
			seen[id] = true
			sharedIDs = append(sharedIDs, id)
		}
	}
	if len(sharedIDs) == 0 {
		return
	}
	visible := s.visiblePostIDs(viewer, sharedIDs)
	fetchIDs := []int64{}
	for _, id := range sharedIDs {
		if visible[id] {
			fetchIDs = append(fetchIDs, id)
		}
	}
	if len(fetchIDs) == 0 {
		return
	}
	originals, err := s.fetchPostsRaw(viewer,
		`WHERE p.id IN (`+inPlaceholders(len(fetchIDs))+`)`, idArgs(fetchIDs)...)
	if err != nil {
		return
	}
	s.enrichPostsDepth(originals, viewer, depth+1)
	origByID := make(map[int64]*Post, len(originals))
	for i := range originals {
		originals[i].SharedPost = nil
		origByID[originals[i].ID] = &originals[i]
	}
	for i := range posts {
		if orig := origByID[posts[i].SharedPostID]; orig != nil {
			cp := *orig
			posts[i].SharedPost = &cp
		}
	}
}

// visiblePostIDs is canViewPost for a set of posts in two queries
// (post rows + the viewer's accepted-friend set) instead of two per post.
func (s *Server) visiblePostIDs(viewer *User, ids []int64) map[int64]bool {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out
	}
	type meta struct {
		author   int64
		audience string
		hidden   bool
	}
	metas := map[int64]meta{}
	needFriends := false
	if rows, err := s.db.Query(`SELECT id,author_id,audience,moderation_hidden FROM posts
		WHERE id IN (`+inPlaceholders(len(ids))+`)`, idArgs(ids)...); err == nil {
		for rows.Next() {
			var id, author int64
			var audience string
			var hidden int
			if rows.Scan(&id, &author, &audience, &hidden) == nil {
				metas[id] = meta{author, audience, hidden == 1}
				if audience == "friends" && author != viewer.ID {
					needFriends = true
				}
			}
		}
		rows.Close()
	}
	friends := map[int64]bool{}
	if needFriends {
		if rows, err := s.db.Query(`SELECT requester_id,addressee_id FROM friendships
			WHERE status='accepted' AND (requester_id=? OR addressee_id=?)`,
			viewer.ID, viewer.ID); err == nil {
			for rows.Next() {
				var req, addr int64
				if rows.Scan(&req, &addr) == nil {
					if req == viewer.ID {
						friends[addr] = true
					} else {
						friends[req] = true
					}
				}
			}
			rows.Close()
		}
	}
	for id, m := range metas {
		switch {
		case m.hidden && !viewer.IsAdmin:
		case m.author == viewer.ID || m.audience == "public":
			out[id] = true
		case m.audience == "friends" && friends[m.author]:
			out[id] = true
		}
	}
	return out
}

// attachServiceImages fills Images for a page of services in one query
// (was one query per service in queryServices). Per-service cap of 3
// images is preserved in Go.
func (s *Server) attachServiceImages(services []service) {
	if len(services) == 0 {
		return
	}
	ids := make([]int64, len(services))
	byID := make(map[int64]*service, len(services))
	for i := range services {
		ids[i] = services[i].ID
		byID[services[i].ID] = &services[i]
	}
	rows, err := s.db.Query(`SELECT service_id,image_url FROM service_images
		WHERE service_id IN (`+inPlaceholders(len(ids))+`) ORDER BY service_id,sort,id`,
		idArgs(ids)...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var serviceID int64
		var img string
		if rows.Scan(&serviceID, &img) == nil {
			if sv := byID[serviceID]; sv != nil && len(sv.Images) < 3 {
				sv.Images = append(sv.Images, img)
			}
		}
	}
}

// attachPortfolios fills Portfolio for a page of freelancers in one
// query (was one attachPortfolio query per freelancer in list/landing/
// recommended/market handlers). Per-user cap of 12 items is preserved.
func (s *Server) attachPortfolios(freelancers []freelancer) {
	if len(freelancers) == 0 {
		return
	}
	ids := make([]int64, len(freelancers))
	byID := make(map[int64]*freelancer, len(freelancers))
	for i := range freelancers {
		ids[i] = freelancers[i].UserID
		byID[freelancers[i].UserID] = &freelancers[i]
	}
	rows, err := s.db.Query(`SELECT user_id,id,title,description,image_url,link_url
		FROM portfolio_items WHERE user_id IN (`+inPlaceholders(len(ids))+`)
		ORDER BY user_id,sort,id`, idArgs(ids)...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var userID int64
		var p portfolioItem
		if rows.Scan(&userID, &p.ID, &p.Title, &p.Description, &p.ImageURL, &p.LinkURL) == nil {
			if f := byID[userID]; f != nil && len(f.Portfolio) < 12 {
				f.Portfolio = append(f.Portfolio, p)
			}
		}
	}
}

// batchFriendAndFollow enriches a page of users (Find People) with
// friend status + follower/following counts + is-following in three
// queries total, replacing friendStatus+enrichFollow per row
// (4 queries × up to 100 rows).
func (s *Server) batchFriendAndFollow(users []peopleListUser, viewer *User) {
	if len(users) == 0 {
		return
	}
	ids := make([]int64, len(users))
	byID := make(map[int64]*User, len(users))
	for i := range users {
		ids[i] = users[i].ID
		byID[users[i].ID] = &users[i].User
		users[i].Friend = "none"
		if users[i].ID == viewer.ID {
			users[i].Friend = "self"
		}
	}
	in := inPlaceholders(len(ids))
	// Friendships between the viewer and anyone on the page.
	if rows, err := s.db.Query(`SELECT requester_id,addressee_id,status FROM friendships
		WHERE (requester_id=? AND addressee_id IN (`+in+`))
		   OR (addressee_id=? AND requester_id IN (`+in+`))`,
		append(append([]any{viewer.ID}, idArgs(ids)...), append([]any{viewer.ID}, idArgs(ids)...)...)...); err == nil {
		for rows.Next() {
			var req, addr int64
			var status string
			if rows.Scan(&req, &addr, &status) != nil {
				continue
			}
			other := req
			if req == viewer.ID {
				other = addr
			}
			u := byID[other]
			if u == nil {
				continue
			}
			switch {
			case status == "accepted":
				u.Friend = "accepted"
			case req == viewer.ID:
				u.Friend = "pending_out"
			default:
				u.Friend = "pending_in"
			}
		}
		rows.Close()
	}
	// Follower counts for the page.
	if rows, err := s.db.Query(`SELECT followee_id,COUNT(*) FROM follows
		WHERE followee_id IN (`+in+`) GROUP BY followee_id`, idArgs(ids)...); err == nil {
		for rows.Next() {
			var id int64
			var n int
			if rows.Scan(&id, &n) == nil {
				if u := byID[id]; u != nil {
					u.Followers = n
				}
			}
		}
		rows.Close()
	}
	// Following counts for the page.
	if rows, err := s.db.Query(`SELECT follower_id,COUNT(*) FROM follows
		WHERE follower_id IN (`+in+`) GROUP BY follower_id`, idArgs(ids)...); err == nil {
		for rows.Next() {
			var id int64
			var n int
			if rows.Scan(&id, &n) == nil {
				if u := byID[id]; u != nil {
					u.Following = n
				}
			}
		}
		rows.Close()
	}
	// Which of them the viewer follows.
	if rows, err := s.db.Query(`SELECT followee_id FROM follows
		WHERE follower_id=? AND followee_id IN (`+in+`)`,
		append([]any{viewer.ID}, idArgs(ids)...)...); err == nil {
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				if u := byID[id]; u != nil {
					u.IsFollowing = true
				}
			}
		}
		rows.Close()
	}
}
