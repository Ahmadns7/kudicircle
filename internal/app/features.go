package app

// Facebook-style feature expansion, written from scratch for KudiCircle:
// stories, reactions, shares, follows, events, marketplace, threaded
// comments, audiences, mentions, memories, and polls. Original code and UI.

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// --- types ---

type Story struct {
	ID             int64          `json:"id"`
	AuthorID       int64          `json:"authorId"`
	Author         string         `json:"author"`
	AuthorAvatar   string         `json:"authorAvatar"`
	Username       string         `json:"username"`
	Body           string         `json:"body"`
	ImageURL       string         `json:"imageUrl"`
	VideoURL       string         `json:"videoUrl"`
	VideoPosterURL string         `json:"videoPosterUrl"`
	CreatedAt      string         `json:"createdAt"`
	ExpiresAt      string         `json:"expiresAt"`
	Viewed         bool           `json:"viewed"`
	Views          int            `json:"views"`
	Audience       string         `json:"audience"`
	BgColor        string         `json:"bgColor"`
	Caption        string         `json:"caption"`
	IsHighlight    bool           `json:"isHighlight"`
	HighlightTitle string         `json:"highlightTitle"`
	Reactions      map[string]int `json:"reactions"`
	MyReaction     string         `json:"myReaction"`
}

type Event struct {
	ID          int64  `json:"id"`
	CreatorID   int64  `json:"creatorId"`
	Creator     string `json:"creator"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Location    string `json:"location"`
	StartsAt    string `json:"startsAt"`
	CreatedAt   string `json:"createdAt"`
	Going       int    `json:"going"`
	Interested  int    `json:"interested"`
	MyRSVP      string `json:"myRsvp"`
}

type Listing struct {
	ID             int64  `json:"id"`
	SellerID       int64  `json:"sellerId"`
	Seller         string `json:"seller"`
	SellerAvatar   string `json:"sellerAvatar"`
	Username       string `json:"username"`
	Title          string `json:"title"`
	Description    string `json:"description"`
	PriceNaira     int64  `json:"priceNaira"`
	Category       string `json:"category"`
	ImageURL       string `json:"imageUrl"`
	VideoURL       string `json:"videoUrl"`
	VideoPosterURL string `json:"videoPosterUrl"`
	Sold           bool   `json:"sold"`
	CreatedAt      string `json:"createdAt"`
}

type PollOption struct {
	ID      int64   `json:"id"`
	Label   string  `json:"label"`
	Votes   int     `json:"votes"`
	Percent float64 `json:"percent"`
}

type Poll struct {
	Options    []PollOption `json:"options"`
	TotalVotes int          `json:"totalVotes"`
	MyVote     int64        `json:"myVote"`
}

var reactionKinds = map[string]bool{
	"like": true, "love": true, "haha": true, "wow": true, "sad": true, "angry": true,
}

var usernameRe = regexp.MustCompile(`^[a-z0-9_]{3,30}$`)
var mentionRe = regexp.MustCompile(`@([a-z0-9_]{3,30})`)

// --- usernames & mentions ---

func sanitizeUsername(raw string) string {
	raw = strings.ToLower(raw)
	var b strings.Builder
	for _, c := range raw {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteRune(c)
		}
	}
	name := b.String()
	if len(name) < 3 {
		name = "user" + name
	}
	if len(name) > 24 {
		name = name[:24]
	}
	return name
}

// uniqueUsername returns base, or base2, base3, ... until free (excluding excludeID).
func (s *Server) uniqueUsername(base string, excludeID int64) string {
	candidate := base
	for i := 2; ; i++ {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE username=? AND id<>?`, candidate, excludeID).Scan(&n)
		if n == 0 {
			return candidate
		}
		candidate = base + strconv.Itoa(i)
		if len(candidate) > 30 {
			candidate = candidate[:30]
		}
	}
}

func (s *Server) backfillUsernames() {
	rows, err := s.db.Query(`SELECT id,email FROM users WHERE username=''`)
	if err != nil {
		return
	}
	type pending struct {
		id    int64
		email string
	}
	var list []pending
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.email) == nil {
			list = append(list, p)
		}
	}
	rows.Close()
	for _, p := range list {
		prefix := p.email
		if at := strings.Index(prefix, "@"); at > 0 {
			prefix = prefix[:at]
		}
		_, _ = s.db.Exec(`UPDATE users SET username=? WHERE id=?`,
			s.uniqueUsername(sanitizeUsername(prefix), p.id), p.id)
	}
}

func (s *Server) notifyMentions(actor *User, body string, refID int64) {
	seen := map[string]bool{}
	for _, m := range mentionRe.FindAllStringSubmatch(strings.ToLower(body), -1) {
		name := m[1]
		if seen[name] || name == actor.Username {
			continue
		}
		seen[name] = true
		var id int64
		if err := s.db.QueryRow(`SELECT id FROM users WHERE username=? AND is_banned=0`, name).Scan(&id); err == nil {
			s.notify(id, actor.ID, "mention", actor.Name+" mentioned you (@"+name+")", refID)
		}
	}
}

// --- audience visibility ---

// visibleClause is a WHERE fragment (with three ? args: viewer, viewer,
// viewer) that enforces post audience: public for all, friends for
// accepted friends, only-me for the author alone. Moderation-hidden
// posts are excluded for everyone, author included.
const visibleClause = `(p.moderation_hidden=0 AND (p.author_id=? OR p.audience='public' OR (p.audience='friends' AND EXISTS(
  SELECT 1 FROM friendships f WHERE f.status='accepted' AND
  ((f.requester_id=? AND f.addressee_id=p.author_id) OR (f.requester_id=p.author_id AND f.addressee_id=?))))))`

func visibleArgs(viewerID int64) []any { return []any{viewerID, viewerID, viewerID} }

// canViewPost reports whether viewer may see the post, plus its author/audience.
func (s *Server) canViewPost(viewer *User, postID int64) (authorID int64, audience string, ok bool) {
	var hidden int
	err := s.db.QueryRow(`SELECT author_id,audience,moderation_hidden FROM posts WHERE id=?`, postID).Scan(&authorID, &audience, &hidden)
	if err != nil {
		return 0, "", false
	}
	if hidden == 1 && !viewer.IsAdmin {
		return authorID, audience, false
	}
	if authorID == viewer.ID || audience == "public" {
		return authorID, audience, true
	}
	if audience == "friends" && s.friendStatus(viewer.ID, authorID) == "accepted" {
		return authorID, audience, true
	}
	return authorID, audience, false
}

func validAudience(a string) bool {
	return a == "public" || a == "friends" || a == "only_me"
}

// --- post enrichment (reactions, poll, shared original) ---

func (s *Server) enrichPosts(posts []Post, viewer *User) {
	for i := range posts {
		p := &posts[i]
		p.Reactions = map[string]int{}
		if rows, err := s.db.Query(`SELECT kind,COUNT(*) FROM reactions WHERE post_id=? GROUP BY kind`, p.ID); err == nil {
			for rows.Next() {
				var kind string
				var n int
				if rows.Scan(&kind, &n) == nil {
					p.Reactions[kind] = n
				}
			}
			rows.Close()
		}
		_ = s.db.QueryRow(`SELECT kind FROM reactions WHERE post_id=? AND user_id=?`, p.ID, viewer.ID).Scan(&p.MyReaction)
		// poll
		if rows, err := s.db.Query(`SELECT o.id,o.label,(SELECT COUNT(*) FROM poll_votes v WHERE v.option_id=o.id)
			FROM poll_options o WHERE o.post_id=? ORDER BY o.sort,o.id`, p.ID); err == nil {
			var opts []PollOption
			total := 0
			for rows.Next() {
				var o PollOption
				if rows.Scan(&o.ID, &o.Label, &o.Votes) == nil {
					opts = append(opts, o)
					total += o.Votes
				}
			}
			rows.Close()
			if len(opts) > 0 {
				for j := range opts {
					if total > 0 {
						opts[j].Percent = float64(opts[j].Votes) * 100 / float64(total)
					}
				}
				poll := &Poll{Options: opts, TotalVotes: total}
				_ = s.db.QueryRow(`SELECT option_id FROM poll_votes WHERE post_id=? AND user_id=?`, p.ID, viewer.ID).Scan(&poll.MyVote)
				p.Poll = poll
			}
		}
		// shared original (one level; only if still public/visible)
		if p.SharedPostID != 0 {
			if _, _, ok := s.canViewPost(viewer, p.SharedPostID); ok {
				if shared, err := s.fetchPosts(viewer, `WHERE p.id=?`, p.SharedPostID); err == nil && len(shared) == 1 {
					orig := shared[0]
					orig.SharedPost = nil
					p.SharedPost = &orig
				}
			}
		}
	}
}

// --- stories ---

func (s *Server) createStory(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Body           string `json:"body"`
		ImageURL       string `json:"imageUrl"`
		VideoURL       string `json:"videoUrl"`
		VideoPosterURL string `json:"videoPosterUrl"`
		Audience       string `json:"audience"`
		BgColor        string `json:"bgColor"`
		Caption        string `json:"caption"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Body = strings.TrimSpace(in.Body)
	in.Caption = strings.TrimSpace(in.Caption)
	if in.Audience == "" {
		in.Audience = "public"
	}
	if (in.Body == "" && in.ImageURL == "" && in.VideoURL == "") || len(in.Body) > 280 || len(in.Caption) > 140 {
		fail(w, 400, "story needs text (max 280 chars) or a photo")
		return
	}
	if !validStoryAudience(in.Audience) || !storyBgColors[in.BgColor] {
		fail(w, 400, "invalid audience or background")
		return
	}
	if in.ImageURL != "" && !strings.HasPrefix(in.ImageURL, "/uploads/") {
		fail(w, 400, "invalid image")
		return
	}
	if !validVideoURL(in.VideoURL) || !validPosterURL(in.VideoPosterURL) {
		fail(w, 400, "invalid video")
		return
	}
	res, err := s.db.Exec(`INSERT INTO stories(author_id,body,image_url,video_url,video_poster_url,audience,bg_color,caption,expires_at)
		VALUES(?,?,?,?,?,?,?,?,datetime('now','+24 hours'))`, user.ID, in.Body, in.ImageURL, in.VideoURL, in.VideoPosterURL, in.Audience, in.BgColor, in.Caption)
	if err != nil {
		fail(w, 500, "could not post story")
		return
	}
	id, _ := res.LastInsertId()
	s.notifyMentions(user, in.Body, id)
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) listStories(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT `+storyCols+`
		FROM stories st JOIN users u ON u.id=st.author_id
		WHERE st.expires_at > datetime('now') AND u.is_banned=0
		AND (st.author_id=? OR (
			NOT EXISTS(SELECT 1 FROM story_mutes m WHERE m.muter_id=? AND m.muted_id=st.author_id)
			AND NOT EXISTS(SELECT 1 FROM user_blocks b WHERE (b.blocker_id=? AND b.blocked_id=st.author_id) OR (b.blocker_id=st.author_id AND b.blocked_id=?))
			AND (st.audience='public'
				OR (st.audience='friends' AND EXISTS(SELECT 1 FROM friendships f WHERE f.status='accepted' AND ((f.requester_id=? AND f.addressee_id=st.author_id) OR (f.requester_id=st.author_id AND f.addressee_id=?))))
				OR (st.audience='close_friends' AND EXISTS(SELECT 1 FROM close_friends c WHERE c.owner_id=st.author_id AND c.friend_id=?)))
		))
		ORDER BY st.id DESC LIMIT 100`, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not load stories")
		return
	}
	defer rows.Close()
	out := []Story{}
	for rows.Next() {
		if st, err := scanStory(rows); err == nil {
			out = append(out, st)
		}
	}
	s.enrichStories(out, user)
	writeJSON(w, 200, out)
}

func (s *Server) viewStory(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	author, _, ok := s.storyAccess(user, id)
	if !ok {
		fail(w, 404, "story not found")
		return
	}
	if author != user.ID {
		_, _ = s.db.Exec(`INSERT OR IGNORE INTO story_views(story_id,user_id) VALUES(?,?)`, id, user.ID)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) storyViews(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var author int64
	if err := s.db.QueryRow(`SELECT author_id FROM stories WHERE id=?`, id).Scan(&author); err != nil || author != user.ID {
		fail(w, 404, "story not found")
		return
	}
	type viewer struct {
		User
		Reaction string `json:"reaction"`
		ViewedAt string `json:"viewedAt"`
	}
	rows, err := s.db.Query(`SELECT `+userCols+`,COALESCE((SELECT kind FROM story_reactions sr WHERE sr.story_id=v.story_id AND sr.user_id=v.user_id),''),v.viewed_at
		FROM story_views v JOIN users u ON u.id=v.user_id
		WHERE v.story_id=? ORDER BY v.viewed_at DESC LIMIT 100`, id)
	if err != nil {
		fail(w, 500, "could not load viewers")
		return
	}
	defer rows.Close()
	out := []viewer{}
	for rows.Next() {
		// scanUser consumes userCols; wrap row to capture trailing cols.
		var v viewer
		var admin, banned, online, verified int
		if err := rows.Scan(&v.ID, &v.Email, &v.Name, &v.Bio, &v.Location, &v.Status, &v.AvatarURL, &admin, &banned, &v.Username, &verified, &online, &v.Reaction, &v.ViewedAt); err == nil {
			v.IsAdmin, v.Online = admin == 1, online == 1
			v.Email = ""
			out = append(out, v)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) deleteStory(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	q, args := `DELETE FROM stories WHERE id=? AND author_id=?`, []any{id, user.ID}
	if user.IsAdmin {
		q, args = `DELETE FROM stories WHERE id=?`, []any{id}
	}
	res, err := s.db.Exec(q, args...)
	if err != nil {
		fail(w, 500, "could not delete story")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "story not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- reactions / shares / edit / poll vote ---

func (s *Server) reactPost(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Kind string `json:"kind"`
	}
	if err := readJSON(r, &in); err != nil || !reactionKinds[in.Kind] {
		fail(w, 400, "reaction must be like, love, haha, wow, sad, or angry")
		return
	}
	author, _, ok := s.canViewPost(user, id)
	if !ok {
		fail(w, 404, "post not found")
		return
	}
	var existing string
	_ = s.db.QueryRow(`SELECT kind FROM reactions WHERE post_id=? AND user_id=?`, id, user.ID).Scan(&existing)
	if existing == in.Kind {
		_, _ = s.db.Exec(`DELETE FROM reactions WHERE post_id=? AND user_id=?`, id, user.ID)
		if in.Kind == "like" {
			_, _ = s.db.Exec(`DELETE FROM likes WHERE post_id=? AND user_id=?`, id, user.ID)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "myReaction": ""})
		return
	}
	if _, err := s.db.Exec(`INSERT INTO reactions(post_id,user_id,kind) VALUES(?,?,?)
		ON CONFLICT(post_id,user_id) DO UPDATE SET kind=excluded.kind`, id, user.ID, in.Kind); err != nil {
		fail(w, 500, "could not react")
		return
	}
	if in.Kind == "like" {
		_, _ = s.db.Exec(`INSERT OR IGNORE INTO likes(post_id,user_id) VALUES(?,?)`, id, user.ID)
	} else if existing == "like" {
		_, _ = s.db.Exec(`DELETE FROM likes WHERE post_id=? AND user_id=?`, id, user.ID)
	}
	s.notify(author, user.ID, "reaction", user.Name+" reacted ("+in.Kind+") to your post", id)
	writeJSON(w, 200, map[string]any{"ok": true, "myReaction": in.Kind})
}

func (s *Server) sharePost(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Body string `json:"body"`
	}
	_ = readJSON(r, &in)
	in.Body = strings.TrimSpace(in.Body)
	if len(in.Body) > 2000 {
		fail(w, 400, "share comment is too long")
		return
	}
	author, audience, ok := s.canViewPost(user, id)
	if !ok {
		fail(w, 404, "post not found")
		return
	}
	if audience != "public" && author != user.ID {
		fail(w, 403, "only public posts can be shared")
		return
	}
	// share the root original, not a share of a share
	rootID := id
	var sharedID int64
	if err := s.db.QueryRow(`SELECT shared_post_id FROM posts WHERE id=?`, id).Scan(&sharedID); err == nil && sharedID != 0 {
		rootID = sharedID
		author = s.postAuthor(rootID)
	}
	res, err := s.db.Exec(`INSERT INTO posts(author_id,body,type,audience,shared_post_id) VALUES(?,?,'share','public',?)`,
		user.ID, in.Body, rootID)
	if err != nil {
		fail(w, 500, "could not share post")
		return
	}
	newID, _ := res.LastInsertId()
	s.notify(author, user.ID, "share", user.Name+" shared your post", rootID)
	s.notifyMentions(user, in.Body, newID)
	writeJSON(w, 201, map[string]int64{"id": newID})
}

func (s *Server) editPost(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Body     string `json:"body"`
		Title    string `json:"title"`
		Audience string `json:"audience"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Body, in.Title = strings.TrimSpace(in.Body), strings.TrimSpace(in.Title)
	if (in.Audience != "" && !validAudience(in.Audience)) || len(in.Body) > 10000 || len(in.Title) > 200 {
		fail(w, 400, "invalid audience or fields too long")
		return
	}
	var author int64
	var imageURL, currentAudience string
	var sharedID int64
	if err := s.db.QueryRow(`SELECT author_id,image_url,shared_post_id,audience FROM posts WHERE id=?`, id).
		Scan(&author, &imageURL, &sharedID, &currentAudience); err != nil || author != user.ID {
		fail(w, 404, "post not found")
		return
	}
	if in.Audience == "" {
		// Omitted audience keeps the post's existing one — editing a
		// friends/only-me post must not silently make it public.
		in.Audience = currentAudience
	}
	if in.Body == "" && imageURL == "" && sharedID == 0 {
		fail(w, 400, "post body cannot be empty")
		return
	}
	if _, err := s.db.Exec(`UPDATE posts SET body=?,title=?,audience=?,edited_at=datetime('now') WHERE id=? AND author_id=?`,
		in.Body, in.Title, in.Audience, id, user.ID); err != nil {
		fail(w, 500, "could not edit post")
		return
	}
	s.notifyMentions(user, in.Body, id)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) votePoll(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		OptionID int64 `json:"optionId"`
	}
	if err := readJSON(r, &in); err != nil || in.OptionID == 0 {
		fail(w, 400, "choose an option")
		return
	}
	if _, _, ok := s.canViewPost(user, id); !ok {
		fail(w, 404, "post not found")
		return
	}
	var belongs int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM poll_options WHERE id=? AND post_id=?`, in.OptionID, id).Scan(&belongs)
	if belongs == 0 {
		fail(w, 400, "option does not belong to this poll")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO poll_votes(post_id,user_id,option_id) VALUES(?,?,?)
		ON CONFLICT(post_id,user_id) DO UPDATE SET option_id=excluded.option_id`, id, user.ID, in.OptionID); err != nil {
		fail(w, 500, "could not vote")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- follows ---

func (s *Server) toggleFollow(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id == user.ID {
		fail(w, 400, "you cannot follow yourself")
		return
	}
	var exists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id=? AND is_banned=0`, id).Scan(&exists)
	if exists == 0 {
		fail(w, 404, "user not found")
		return
	}
	var already int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE follower_id=? AND followee_id=?`, user.ID, id).Scan(&already)
	if already == 0 && s.eitherBlocked(user.ID, id) {
		fail(w, 403, "you cannot follow this user")
		return
	}
	res, _ := s.db.Exec(`DELETE FROM follows WHERE follower_id=? AND followee_id=?`, user.ID, id)
	following := false
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.db.Exec(`INSERT INTO follows(follower_id,followee_id) VALUES(?,?)`, user.ID, id); err != nil {
			fail(w, 500, "could not follow")
			return
		}
		following = true
		s.notify(id, user.ID, "follow", user.Name+" started following you", user.ID)
	}
	var followers int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE followee_id=?`, id).Scan(&followers)
	writeJSON(w, 200, map[string]any{"ok": true, "following": following, "followers": followers})
}

func (s *Server) enrichFollow(u *User, viewer *User) {
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE followee_id=?`, u.ID).Scan(&u.Followers)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE follower_id=?`, u.ID).Scan(&u.Following)
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE follower_id=? AND followee_id=?`, viewer.ID, u.ID).Scan(&n)
	u.IsFollowing = n > 0
}

// --- events ---

func parseEventTime(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Format("2006-01-02 15:04:05"), true
		}
	}
	return "", false
}

func (s *Server) createEvent(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Location    string `json:"location"`
		StartsAt    string `json:"startsAt"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	startsAt, ok := parseEventTime(in.StartsAt)
	if in.Title == "" || len(in.Title) > 150 || len(in.Description) > 2000 || len(in.Location) > 200 || !ok {
		fail(w, 400, "event needs a title and a valid start time")
		return
	}
	res, err := s.db.Exec(`INSERT INTO events(creator_id,title,description,location,starts_at) VALUES(?,?,?,?,?)`,
		user.ID, in.Title, strings.TrimSpace(in.Description), strings.TrimSpace(in.Location), startsAt)
	if err != nil {
		fail(w, 500, "could not create event")
		return
	}
	id, _ := res.LastInsertId()
	_, _ = s.db.Exec(`INSERT INTO event_rsvps(event_id,user_id,status) VALUES(?,?,'going')`, id, user.ID)
	writeJSON(w, 201, map[string]int64{"id": id})
}

const eventSelect = `
SELECT e.id,e.creator_id,u.name,e.title,e.description,e.location,e.starts_at,e.created_at,
 (SELECT COUNT(*) FROM event_rsvps r WHERE r.event_id=e.id AND r.status='going'),
 (SELECT COUNT(*) FROM event_rsvps r WHERE r.event_id=e.id AND r.status='interested'),
 COALESCE((SELECT r.status FROM event_rsvps r WHERE r.event_id=e.id AND r.user_id=?),'')
FROM events e JOIN users u ON u.id=e.creator_id `

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(eventSelect+`WHERE e.starts_at >= datetime('now','-1 day') ORDER BY e.starts_at LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load events")
		return
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.CreatorID, &e.Creator, &e.Title, &e.Description, &e.Location,
			&e.StartsAt, &e.CreatedAt, &e.Going, &e.Interested, &e.MyRSVP); err == nil {
			out = append(out, e)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) rsvpEvent(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Status string `json:"status"`
	}
	if err := readJSON(r, &in); err != nil || (in.Status != "going" && in.Status != "interested" && in.Status != "none") {
		fail(w, 400, "status must be going, interested, or none")
		return
	}
	var creator int64
	var title string
	if err := s.db.QueryRow(`SELECT creator_id,title FROM events WHERE id=?`, id).Scan(&creator, &title); err != nil {
		fail(w, 404, "event not found")
		return
	}
	if in.Status == "none" {
		_, _ = s.db.Exec(`DELETE FROM event_rsvps WHERE event_id=? AND user_id=?`, id, user.ID)
	} else {
		if _, err := s.db.Exec(`INSERT INTO event_rsvps(event_id,user_id,status) VALUES(?,?,?)
			ON CONFLICT(event_id,user_id) DO UPDATE SET status=excluded.status`, id, user.ID, in.Status); err != nil {
			fail(w, 500, "could not RSVP")
			return
		}
		s.notify(creator, user.ID, "event_rsvp", user.Name+" is "+in.Status+" to your event "+title, id)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteEvent(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	q, args := `DELETE FROM events WHERE id=? AND creator_id=?`, []any{id, user.ID}
	if user.IsAdmin {
		q, args = `DELETE FROM events WHERE id=?`, []any{id}
	}
	res, err := s.db.Exec(q, args...)
	if err != nil {
		fail(w, 500, "could not delete event")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "event not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- marketplace ---

var listingCategories = map[string]bool{
	"general": true, "electronics": true, "fashion": true, "home": true,
	"vehicles": true, "property": true, "services": true, "other": true,
}

func (s *Server) createListing(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Title          string `json:"title"`
		Description    string `json:"description"`
		PriceNaira     int64  `json:"priceNaira"`
		Category       string `json:"category"`
		ImageURL       string `json:"imageUrl"`
		VideoURL       string `json:"videoUrl"`
		VideoPosterURL string `json:"videoPosterUrl"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Category == "" {
		in.Category = "general"
	}
	if in.Title == "" || len(in.Title) > 150 || len(in.Description) > 2000 ||
		in.PriceNaira < 0 || in.PriceNaira > 1_000_000_000_000 || !listingCategories[in.Category] {
		fail(w, 400, "listing needs a title, valid category, and a non-negative naira price")
		return
	}
	if in.ImageURL != "" && !strings.HasPrefix(in.ImageURL, "/uploads/") {
		fail(w, 400, "invalid image")
		return
	}
	if !validVideoURL(in.VideoURL) || !validPosterURL(in.VideoPosterURL) {
		fail(w, 400, "invalid video")
		return
	}
	res, err := s.db.Exec(`INSERT INTO listings(seller_id,title,description,price_naira,category,image_url,video_url,video_poster_url)
		VALUES(?,?,?,?,?,?,?,?)`, user.ID, in.Title, strings.TrimSpace(in.Description), in.PriceNaira, in.Category, in.ImageURL, in.VideoURL, in.VideoPosterURL)
	if err != nil {
		fail(w, 500, "could not create listing")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) listListings(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(q, "%", `\%`), "_", `\_`) + "%"
	rows, err := s.db.Query(`SELECT l.id,l.seller_id,u.name,u.avatar_url,u.username,l.title,l.description,
		l.price_naira,l.category,l.image_url,l.video_url,l.video_poster_url,l.sold,l.created_at
		FROM listings l JOIN users u ON u.id=l.seller_id
		WHERE u.is_banned=0 AND l.moderation_hidden=0 AND (?='' OR l.title LIKE ? ESCAPE '\' OR l.description LIKE ? ESCAPE '\')
		  AND (?='' OR l.category=?)
		ORDER BY l.sold ASC, l.id DESC LIMIT 100`, q, like, like, category, category)
	if err != nil {
		fail(w, 500, "could not load listings")
		return
	}
	defer rows.Close()
	out := []Listing{}
	for rows.Next() {
		var l Listing
		var sold int
		if err := rows.Scan(&l.ID, &l.SellerID, &l.Seller, &l.SellerAvatar, &l.Username, &l.Title,
			&l.Description, &l.PriceNaira, &l.Category, &l.ImageURL, &l.VideoURL, &l.VideoPosterURL, &sold, &l.CreatedAt); err == nil {
			l.Sold = sold == 1
			out = append(out, l)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) updateListing(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Sold *bool `json:"sold"`
	}
	if err := readJSON(r, &in); err != nil || in.Sold == nil {
		fail(w, 400, "provide sold true/false")
		return
	}
	sold := 0
	if *in.Sold {
		sold = 1
	}
	res, err := s.db.Exec(`UPDATE listings SET sold=? WHERE id=? AND seller_id=?`, sold, id, user.ID)
	if err != nil {
		fail(w, 500, "could not update listing")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "listing not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteListing(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	q, args := `DELETE FROM listings WHERE id=? AND seller_id=?`, []any{id, user.ID}
	if user.IsAdmin {
		q, args = `DELETE FROM listings WHERE id=?`, []any{id}
	}
	res, err := s.db.Exec(q, args...)
	if err != nil {
		fail(w, 500, "could not delete listing")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "listing not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- memories ---

func (s *Server) memories(w http.ResponseWriter, r *http.Request, user *User) {
	posts, err := s.fetchPosts(user, `WHERE p.author_id=? AND p.group_id=0
		AND strftime('%m-%d',p.created_at)=strftime('%m-%d','now')
		AND strftime('%Y',p.created_at) < strftime('%Y','now')`, user.ID)
	fallback := false
	if err == nil && len(posts) == 0 {
		fallback = true
		posts, err = s.fetchPosts(user, `WHERE p.author_id=? AND p.group_id=0
			AND p.created_at < datetime('now','-30 days')`, user.ID)
	}
	if err != nil {
		fail(w, 500, "could not load memories")
		return
	}
	if len(posts) > 10 {
		posts = posts[:10]
	}
	writeJSON(w, 200, map[string]any{"memories": posts, "fallback": fallback})
}
