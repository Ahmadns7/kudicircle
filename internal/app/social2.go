package app

// Batch D (features 61-80): social, wallet UX and trust.
//
// Wiring (parent/integration): call s.migrateSocial2() from migrate()
// after migrateMarket() (contracts/ledger/fee_settings must exist), and
// s.registerSocial2Routes(mux) from Handler(). All migrations are
// additive and idempotent; every new table is s2_-prefixed so parallel
// feature batches cannot collide.
//
// Money rules are unchanged: nothing here moves money except reading the
// ledger. Savings goals (76) are tracking-only and payment requests (77)
// are a clearly labelled  simulation, because money.go forbids
// direct user-to-user transfers (money moves between users only through
// contracts). No ledger entries are written by this file.

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// --- migrations (additive only) ---

func (s *Server) migrateSocial2() error {
	s.addColumn("comments", "edited_at", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS s2_post_hashtags(
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  tag TEXT NOT NULL,
  PRIMARY KEY(post_id,tag));
CREATE INDEX IF NOT EXISTS idx_s2_hashtags_tag ON s2_post_hashtags(tag,post_id);
CREATE TABLE IF NOT EXISTS s2_hashtag_state(
  post_id INTEGER PRIMARY KEY REFERENCES posts(id) ON DELETE CASCADE,
  body_hash TEXT NOT NULL,
  indexed_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE TABLE IF NOT EXISTS s2_bookmark_collections(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE UNIQUE INDEX IF NOT EXISTS idx_s2_bookmark_name
  ON s2_bookmark_collections(user_id,lower(name));
CREATE TABLE IF NOT EXISTS s2_bookmark_items(
  collection_id INTEGER NOT NULL REFERENCES s2_bookmark_collections(id) ON DELETE CASCADE,
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  added_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(collection_id,post_id));
CREATE TABLE IF NOT EXISTS s2_pinned_posts(
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  pinned_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE TABLE IF NOT EXISTS s2_post_drafts(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  type TEXT NOT NULL DEFAULT 'post',
  image_url TEXT NOT NULL DEFAULT '',
  group_id INTEGER NOT NULL DEFAULT 0,
  audience TEXT NOT NULL DEFAULT 'public',
  scheduled_at TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'draft',
  published_post_id INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  CHECK(status IN ('draft','scheduled','published','failed')));
CREATE INDEX IF NOT EXISTS idx_s2_drafts_user ON s2_post_drafts(user_id,status,id);
CREATE INDEX IF NOT EXISTS idx_s2_drafts_due ON s2_post_drafts(status,scheduled_at);
CREATE TABLE IF NOT EXISTS s2_group_settings(
  group_id INTEGER PRIMARY KEY REFERENCES groups(id) ON DELETE CASCADE,
  rules TEXT NOT NULL DEFAULT '',
  pinned_post_id INTEGER NOT NULL DEFAULT 0,
  updated_by INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE TABLE IF NOT EXISTS s2_group_roles(
  group_id INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role TEXT NOT NULL,
  granted_by INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(group_id,user_id),
  CHECK(role IN ('admin','moderator')));
CREATE TABLE IF NOT EXISTS s2_event_reminders(
  event_id INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  minutes_before INTEGER NOT NULL DEFAULT 60,
  notified_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(event_id,user_id));
CREATE TABLE IF NOT EXISTS s2_comment_reactions(
  comment_id INTEGER NOT NULL REFERENCES comments(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(comment_id,user_id));
CREATE TABLE IF NOT EXISTS s2_savings_goals(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  target_kobo INTEGER NOT NULL,
  saved_kobo INTEGER NOT NULL DEFAULT 0,
  deadline TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_s2_goals_user ON s2_savings_goals(user_id,id);
CREATE TABLE IF NOT EXISTS s2_payment_requests(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  code TEXT NOT NULL UNIQUE,
  requester_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  payer_id INTEGER NOT NULL DEFAULT 0,
  amount_kobo INTEGER NOT NULL,
  note TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  expires_at TEXT NOT NULL DEFAULT '',
  paid_by INTEGER NOT NULL DEFAULT 0,
  paid_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  CHECK(status IN ('pending','paid','cancelled')));
CREATE INDEX IF NOT EXISTS idx_s2_payreq_requester ON s2_payment_requests(requester_id,id);
CREATE TABLE IF NOT EXISTS s2_invoices(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  number TEXT NOT NULL DEFAULT '',
  client_name TEXT NOT NULL,
  client_email TEXT NOT NULL DEFAULT '',
  items_json TEXT NOT NULL DEFAULT '[]',
  subtotal_kobo INTEGER NOT NULL DEFAULT 0,
  tax_bps INTEGER NOT NULL DEFAULT 0,
  tax_kobo INTEGER NOT NULL DEFAULT 0,
  total_kobo INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'draft',
  due_date TEXT NOT NULL DEFAULT '',
  notes TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  CHECK(status IN ('draft','sent','paid')));
CREATE INDEX IF NOT EXISTS idx_s2_invoices_user ON s2_invoices(user_id,id);
`)
	return err
}

func (s *Server) registerSocial2Routes(mux *http.ServeMux) {
	// 61 hashtags
	mux.HandleFunc("GET /api/hashtags/trending", s.requireAuth(s.s2TrendingTags))
	mux.HandleFunc("GET /api/hashtags/{tag}/posts", s.requireAuth(s.s2PostsByTag))
	mux.HandleFunc("GET /api/posts/{id}/hashtags", s.requireAuth(s.s2PostHashtags))
	// 62 bookmark collections
	mux.HandleFunc("GET /api/me/bookmark-collections", s.requireAuth(s.s2ListCollections))
	mux.HandleFunc("POST /api/me/bookmark-collections", s.requireAuth(s.s2CreateCollection))
	mux.HandleFunc("PATCH /api/me/bookmark-collections/{id}", s.requireAuth(s.s2RenameCollection))
	mux.HandleFunc("DELETE /api/me/bookmark-collections/{id}", s.requireAuth(s.s2DeleteCollection))
	mux.HandleFunc("GET /api/me/bookmark-collections/{id}/posts", s.requireAuth(s.s2CollectionPosts))
	mux.HandleFunc("POST /api/me/bookmark-collections/{id}/posts", s.requireAuth(s.s2AddToCollection))
	mux.HandleFunc("DELETE /api/me/bookmark-collections/{id}/posts/{postId}", s.requireAuth(s.s2RemoveFromCollection))
	// 63 pinned post on profile
	mux.HandleFunc("PUT /api/me/pinned-post", s.requireAuth(s.s2SetPinnedPost))
	mux.HandleFunc("DELETE /api/me/pinned-post", s.requireAuth(s.s2ClearPinnedPost))
	mux.HandleFunc("GET /api/users/{id}/pinned-post", s.requireAuth(s.s2GetPinnedPost))
	// 64 quote share
	mux.HandleFunc("POST /api/posts/{id}/quote", s.requireAuth(s.s2QuotePost))
	mux.HandleFunc("GET /api/posts/{id}/quotes", s.requireAuth(s.s2ListQuotes))
	// 65 drafts + 66 scheduled posts
	mux.HandleFunc("GET /api/me/drafts", s.requireAuth(s.s2ListDrafts))
	mux.HandleFunc("POST /api/me/drafts", s.requireAuth(s.s2CreateDraft))
	mux.HandleFunc("GET /api/me/drafts/{id}", s.requireAuth(s.s2GetDraft))
	mux.HandleFunc("PATCH /api/me/drafts/{id}", s.requireAuth(s.s2UpdateDraft))
	mux.HandleFunc("DELETE /api/me/drafts/{id}", s.requireAuth(s.s2DeleteDraft))
	mux.HandleFunc("POST /api/me/drafts/{id}/publish", s.requireAuth(s.s2PublishDraft))
	mux.HandleFunc("GET /api/me/scheduled-posts", s.requireAuth(s.s2ListScheduled))
	mux.HandleFunc("POST /api/me/scheduled-posts/publish-due", s.requireAuth(s.s2PublishDue))
	// 67 group rules + pinned post, 68 group roles
	mux.HandleFunc("GET /api/groups/{id}/info", s.requireAuth(s.s2GroupInfo))
	mux.HandleFunc("PUT /api/groups/{id}/rules", s.requireAuth(s.s2SetGroupRules))
	mux.HandleFunc("PUT /api/groups/{id}/pinned-post", s.requireAuth(s.s2SetGroupPinned))
	mux.HandleFunc("DELETE /api/groups/{id}/pinned-post", s.requireAuth(s.s2ClearGroupPinned))
	mux.HandleFunc("GET /api/groups/{id}/roles", s.requireAuth(s.s2GroupRoles))
	mux.HandleFunc("PUT /api/groups/{id}/roles/{userId}", s.requireAuth(s.s2SetGroupRole))
	mux.HandleFunc("DELETE /api/groups/{id}/roles/{userId}", s.requireAuth(s.s2RemoveGroupRole))
	// 69 event reminders
	mux.HandleFunc("PUT /api/events/{id}/reminder", s.requireAuth(s.s2SetEventReminder))
	mux.HandleFunc("DELETE /api/events/{id}/reminder", s.requireAuth(s.s2ClearEventReminder))
	mux.HandleFunc("GET /api/me/event-reminders", s.requireAuth(s.s2MyEventReminders))
	// 70 comment reactions, 71 comment edit/delete
	mux.HandleFunc("POST /api/comments/{id}/react", s.requireAuth(s.s2ReactComment))
	mux.HandleFunc("GET /api/comments/{id}/reactions", s.requireAuth(s.s2CommentReactions))
	mux.HandleFunc("GET /api/posts/{id}/comment-reactions", s.requireAuth(s.s2PostCommentReactions))
	mux.HandleFunc("PATCH /api/comments/{id}", s.requireAuth(s.s2EditComment))
	mux.HandleFunc("DELETE /api/comments/{id}", s.requireAuth(s.s2DeleteComment))
	// 72 wallet search/CSV, 73 statement, 75 fee calculator
	mux.HandleFunc("GET /api/wallet/transactions", s.requireAuth(s.s2WalletTransactions))
	mux.HandleFunc("GET /api/wallet/transactions.csv", s.requireAuth(s.s2WalletTransactionsCSV))
	mux.HandleFunc("GET /api/wallet/statement", s.requireAuth(s.s2WalletStatement))
	mux.HandleFunc("GET /api/wallet/fee-calculator", s.requireAuth(s.s2FeeCalculator))
	mux.HandleFunc("POST /api/wallet/fee-calculator", s.requireAuth(s.s2FeeCalculator))
	// 74 escrow explainer timeline
	mux.HandleFunc("GET /api/contracts/{id}/escrow-timeline", s.requireAuth(s.s2EscrowTimeline))
	// 76 savings goals ( tracking, no ledger movement)
	mux.HandleFunc("GET /api/me/savings-goals", s.requireAuth(s.s2ListGoals))
	mux.HandleFunc("POST /api/me/savings-goals", s.requireAuth(s.s2CreateGoal))
	mux.HandleFunc("PATCH /api/me/savings-goals/{id}", s.requireAuth(s.s2UpdateGoal))
	mux.HandleFunc("DELETE /api/me/savings-goals/{id}", s.requireAuth(s.s2DeleteGoal))
	mux.HandleFunc("POST /api/me/savings-goals/{id}/contribute", s.requireAuth(s.s2ContributeGoal))
	// 77 payment request links ( simulation, no ledger movement)
	mux.HandleFunc("GET /api/me/payment-requests", s.requireAuth(s.s2ListPaymentRequests))
	mux.HandleFunc("POST /api/me/payment-requests", s.requireAuth(s.s2CreatePaymentRequest))
	mux.HandleFunc("POST /api/me/payment-requests/{id}/cancel", s.requireAuth(s.s2CancelPaymentRequest))
	mux.HandleFunc("GET /api/payment-requests/{code}", s.requireAuth(s.s2GetPaymentRequest))
	mux.HandleFunc("POST /api/payment-requests/{code}/pay", s.requireAuth(s.s2PayPaymentRequest))
	// 78 invoices
	mux.HandleFunc("GET /api/me/invoices", s.requireAuth(s.s2ListInvoices))
	mux.HandleFunc("POST /api/me/invoices", s.requireAuth(s.s2CreateInvoice))
	mux.HandleFunc("GET /api/me/invoices/{id}", s.requireAuth(s.s2GetInvoice))
	mux.HandleFunc("PATCH /api/me/invoices/{id}", s.requireAuth(s.s2UpdateInvoice))
	mux.HandleFunc("DELETE /api/me/invoices/{id}", s.requireAuth(s.s2DeleteInvoice))
	// 79 trust score, 80 scam-pattern detector
	mux.HandleFunc("GET /api/me/trust-score", s.requireAuth(s.s2MyTrustScore))
	mux.HandleFunc("GET /api/users/{id}/trust-score", s.requireAuth(s.s2UserTrustScore))
	mux.HandleFunc("POST /api/trust/scam-scan", s.requireAuth(s.s2ScamScan))
}

// --- small helpers ---

func s2TrimLimit(v string, max int) (string, bool) {
	v = strings.TrimSpace(v)
	return v, utf8.RuneCountInString(v) <= max
}

func s2QueryInt(r *http.Request, name string, fallback, min, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n < min {
		return fallback
	}
	if n > max {
		return max
	}
	return n
}

// --- 61. hashtags ---

var s2HashtagRe = regexp.MustCompile(`#([A-Za-z0-9_]{2,50})`)

// s2ExtractHashtags returns lowercased, de-duplicated tags (without '#').
// A tag must contain at least one letter or underscore, so "#2026" and
// "#500" (prices/years) are not treated as hashtags. Max 10 per post.
func s2ExtractHashtags(text string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range s2HashtagRe.FindAllStringSubmatch(text, -1) {
		tag := strings.ToLower(m[1])
		if !strings.ContainsAny(tag, "abcdefghijklmnopqrstuvwxyz_") || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
		if len(out) >= 10 {
			break
		}
	}
	return out
}

func s2NormalizeTag(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(raw, "#")))
	if !regexp.MustCompile(`^[a-z0-9_]{2,50}$`).MatchString(raw) ||
		!strings.ContainsAny(raw, "abcdefghijklmnopqrstuvwxyz_") {
		return ""
	}
	return raw
}

// s2IndexPostHashtags (re)indexes one post from its current title+body.
func (s *Server) s2IndexPostHashtags(postID int64) {
	var title, body string
	if err := s.db.QueryRow(`SELECT title,body FROM posts WHERE id=?`, postID).
		Scan(&title, &body); err != nil {
		return
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(title+"\x00"+body)))
	var existing string
	_ = s.db.QueryRow(`SELECT body_hash FROM s2_hashtag_state WHERE post_id=?`, postID).Scan(&existing)
	if existing == hash {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM s2_post_hashtags WHERE post_id=?`, postID); err != nil {
		return
	}
	for _, tag := range s2ExtractHashtags(title + " " + body) {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO s2_post_hashtags(post_id,tag) VALUES(?,?)`,
			postID, tag); err != nil {
			return
		}
	}
	if _, err := tx.Exec(`INSERT INTO s2_hashtag_state(post_id,body_hash,indexed_at)
		VALUES(?,?,datetime('now')) ON CONFLICT(post_id) DO UPDATE SET
		body_hash=excluded.body_hash,indexed_at=excluded.indexed_at`, postID, hash); err != nil {
		return
	}
	_ = tx.Commit()
}

// s2SyncHashtags lazily indexes new/edited posts. createPost/editPost live
// in shared files this batch must not edit, so indexing is reconciled on
// read (bounded to the newest 2000 posts) instead of on write. Posts this
// file creates (quotes, published drafts) are indexed immediately.
func (s *Server) s2SyncHashtags() {
	rows, err := s.db.Query(`SELECT p.id FROM posts p
		LEFT JOIN s2_hashtag_state st ON st.post_id=p.id
		WHERE st.post_id IS NULL ORDER BY p.id DESC LIMIT 500`)
	if err != nil {
		return
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		s.s2IndexPostHashtags(id)
	}
	// Edited posts: re-check the newest indexed ones by hash (cheap no-op
	// when unchanged). Bounded so a trending read stays fast.
	rows, err = s.db.Query(`SELECT id FROM posts WHERE edited_at<>'' ORDER BY id DESC LIMIT 200`)
	if err != nil {
		return
	}
	ids = ids[:0]
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		s.s2IndexPostHashtags(id)
	}
}

func (s *Server) s2TrendingTags(w http.ResponseWriter, r *http.Request, user *User) {
	s.s2SyncHashtags()
	days := s2QueryInt(r, "days", 7, 1, 90)
	limit := s2QueryInt(r, "limit", 20, 1, 50)
	// Public posts only: trending must never leak friends/only-me content.
	rows, err := s.db.Query(`SELECT h.tag,COUNT(DISTINCT h.post_id) AS n,
		MAX(p.created_at) AS latest
		FROM s2_post_hashtags h JOIN posts p ON p.id=h.post_id
		WHERE p.audience='public' AND p.created_at >= datetime('now',?)
		GROUP BY h.tag ORDER BY n DESC, latest DESC LIMIT ?`,
		fmt.Sprintf("-%d days", days), limit)
	if err != nil {
		fail(w, 500, "could not load trending tags")
		return
	}
	defer rows.Close()
	type tagCount struct {
		Tag      string `json:"tag"`
		Posts    int    `json:"posts"`
		LatestAt string `json:"latestAt"`
	}
	out := []tagCount{}
	for rows.Next() {
		var t tagCount
		if rows.Scan(&t.Tag, &t.Posts, &t.LatestAt) == nil {
			out = append(out, t)
		}
	}
	writeJSON(w, 200, map[string]any{"days": days, "tags": out})
}

func (s *Server) s2PostsByTag(w http.ResponseWriter, r *http.Request, user *User) {
	tag := s2NormalizeTag(r.PathValue("tag"))
	if tag == "" {
		fail(w, 400, "invalid hashtag")
		return
	}
	s.s2SyncHashtags()
	posts, err := s.fetchPosts(user,
		`WHERE EXISTS(SELECT 1 FROM s2_post_hashtags h WHERE h.post_id=p.id AND h.tag=?) AND `+visibleClause,
		append([]any{tag}, visibleArgs(user.ID)...)...)
	if err != nil {
		fail(w, 500, "could not load posts")
		return
	}
	writeJSON(w, 200, map[string]any{"tag": tag, "posts": posts})
}

func (s *Server) s2PostHashtags(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if _, _, ok := s.canViewPost(user, id); !ok {
		fail(w, 404, "post not found")
		return
	}
	s.s2IndexPostHashtags(id)
	rows, err := s.db.Query(`SELECT tag FROM s2_post_hashtags WHERE post_id=? ORDER BY tag`, id)
	if err != nil {
		fail(w, 500, "could not load hashtags")
		return
	}
	defer rows.Close()
	tags := []string{}
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			tags = append(tags, t)
		}
	}
	writeJSON(w, 200, map[string]any{"postId": id, "tags": tags})
}

// --- 62. bookmark collections ---

type s2Collection struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Posts     int    `json:"posts"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

func (s *Server) s2OwnCollection(userID, id int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM s2_bookmark_collections WHERE id=? AND user_id=?`,
		id, userID).Scan(&n)
	return n > 0
}

func (s *Server) s2ListCollections(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT c.id,c.name,
		(SELECT COUNT(*) FROM s2_bookmark_items i WHERE i.collection_id=c.id),
		c.created_at,c.updated_at FROM s2_bookmark_collections c
		WHERE c.user_id=? ORDER BY c.name LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load collections")
		return
	}
	defer rows.Close()
	out := []s2Collection{}
	for rows.Next() {
		var c s2Collection
		if rows.Scan(&c.ID, &c.Name, &c.Posts, &c.CreatedAt, &c.UpdatedAt) == nil {
			out = append(out, c)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) s2CreateCollection(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	name, ok := s2TrimLimit(in.Name, 60)
	if !ok || name == "" {
		fail(w, 400, "collection name must be 1-60 characters")
		return
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM s2_bookmark_collections WHERE user_id=?`, user.ID).Scan(&count)
	if count >= 50 {
		fail(w, 400, "you can have at most 50 collections")
		return
	}
	res, err := s.db.Exec(`INSERT INTO s2_bookmark_collections(user_id,name) VALUES(?,?)`, user.ID, name)
	if err != nil {
		fail(w, 409, "you already have a collection with that name")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]any{"id": id, "name": name})
}

func (s *Server) s2RenameCollection(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var in struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	name, ok := s2TrimLimit(in.Name, 60)
	if !ok || name == "" {
		fail(w, 400, "collection name must be 1-60 characters")
		return
	}
	res, err := s.db.Exec(`UPDATE s2_bookmark_collections SET name=?,updated_at=datetime('now')
		WHERE id=? AND user_id=?`, name, id, user.ID)
	if err != nil {
		fail(w, 409, "you already have a collection with that name")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "collection not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) s2DeleteCollection(w http.ResponseWriter, r *http.Request, user *User) {
	// Deleting a folder never unsaves the posts themselves.
	res, err := s.db.Exec(`DELETE FROM s2_bookmark_collections WHERE id=? AND user_id=?`,
		pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not delete collection")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "collection not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) s2CollectionPosts(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if !s.s2OwnCollection(user.ID, id) {
		fail(w, 404, "collection not found")
		return
	}
	s.queryPosts(w, user,
		`WHERE EXISTS(SELECT 1 FROM s2_bookmark_items i WHERE i.collection_id=? AND i.post_id=p.id) AND `+visibleClause,
		append([]any{id}, visibleArgs(user.ID)...)...)
}

func (s *Server) s2AddToCollection(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var in struct {
		PostID int64 `json:"postId"`
	}
	if err := readJSON(r, &in); err != nil || in.PostID <= 0 {
		fail(w, 400, "postId is required")
		return
	}
	if !s.s2OwnCollection(user.ID, id) {
		fail(w, 404, "collection not found")
		return
	}
	if _, _, ok := s.canViewPost(user, in.PostID); !ok {
		fail(w, 404, "post not found")
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO s2_bookmark_items(collection_id,post_id) VALUES(?,?)`,
		id, in.PostID); err != nil {
		fail(w, 500, "could not add post")
		return
	}
	// Filing a post also bookmarks it (saved_posts), matching user intent.
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO saved_posts(post_id,user_id) VALUES(?,?)`, in.PostID, user.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) s2RemoveFromCollection(w http.ResponseWriter, r *http.Request, user *User) {
	id, postID := pathID(r, "id"), pathID(r, "postId")
	if !s.s2OwnCollection(user.ID, id) {
		fail(w, 404, "collection not found")
		return
	}
	// Removing from a folder keeps the bookmark itself.
	_, _ = s.db.Exec(`DELETE FROM s2_bookmark_items WHERE collection_id=? AND post_id=?`, id, postID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 63. pinned post on profile ---

func (s *Server) s2SetPinnedPost(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		PostID int64 `json:"postId"`
	}
	if err := readJSON(r, &in); err != nil || in.PostID <= 0 {
		fail(w, 400, "postId is required")
		return
	}
	if s.postAuthor(in.PostID) != user.ID {
		fail(w, 403, "you can only pin your own post")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO s2_pinned_posts(user_id,post_id,pinned_at)
		VALUES(?,?,datetime('now')) ON CONFLICT(user_id) DO UPDATE SET
		post_id=excluded.post_id,pinned_at=excluded.pinned_at`, user.ID, in.PostID); err != nil {
		fail(w, 500, "could not pin post")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "postId": in.PostID})
}

func (s *Server) s2ClearPinnedPost(w http.ResponseWriter, r *http.Request, user *User) {
	_, _ = s.db.Exec(`DELETE FROM s2_pinned_posts WHERE user_id=?`, user.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) s2GetPinnedPost(w http.ResponseWriter, r *http.Request, user *User) {
	ownerID := pathID(r, "id")
	var postID int64
	var pinnedAt string
	err := s.db.QueryRow(`SELECT post_id,pinned_at FROM s2_pinned_posts WHERE user_id=?`, ownerID).
		Scan(&postID, &pinnedAt)
	if err != nil {
		writeJSON(w, 200, map[string]any{"post": nil})
		return
	}
	if _, _, ok := s.canViewPost(user, postID); !ok {
		writeJSON(w, 200, map[string]any{"post": nil})
		return
	}
	posts, err := s.fetchPosts(user, `WHERE p.id=?`, postID)
	if err != nil || len(posts) == 0 {
		writeJSON(w, 200, map[string]any{"post": nil})
		return
	}
	writeJSON(w, 200, map[string]any{"post": posts[0], "pinnedAt": pinnedAt})
}

// --- 64. quote share ---

// A quote is a new public post (type='quote') whose body is the quoter's
// comment and whose shared_post_id references the original, so existing
// enrichment renders the original inside it. Like sharePost, only public
// posts (or your own) can be quoted, and quotes always reference the root.
func (s *Server) s2QuotePost(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var in struct {
		Body string `json:"body"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	body, ok := s2TrimLimit(in.Body, 2000)
	if !ok || body == "" {
		fail(w, 400, "a quote needs your comment (1-2000 characters)")
		return
	}
	if !s.checkContentGuards(w, r, user, "post", body) {
		return
	}
	author, audience, ok := s.canViewPost(user, id)
	if !ok {
		fail(w, 404, "post not found")
		return
	}
	if audience != "public" && author != user.ID {
		fail(w, 403, "only public posts can be quoted")
		return
	}
	rootID := id
	var sharedID int64
	if err := s.db.QueryRow(`SELECT shared_post_id FROM posts WHERE id=?`, id).Scan(&sharedID); err == nil && sharedID != 0 {
		rootID = sharedID
		author = s.postAuthor(rootID)
	}
	res, err := s.db.Exec(`INSERT INTO posts(author_id,body,type,audience,shared_post_id)
		VALUES(?,?,'quote','public',?)`, user.ID, body, rootID)
	if err != nil {
		fail(w, 500, "could not quote post")
		return
	}
	newID, _ := res.LastInsertId()
	s.s2IndexPostHashtags(newID)
	s.notify(author, user.ID, "quote", user.Name+" quoted your post", rootID)
	s.notifyMentions(user, body, newID)
	writeJSON(w, 201, map[string]any{"id": newID, "quotedPostId": rootID})
}

func (s *Server) s2ListQuotes(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if _, _, ok := s.canViewPost(user, id); !ok {
		fail(w, 404, "post not found")
		return
	}
	s.queryPosts(w, user,
		`WHERE p.shared_post_id=? AND p.type='quote' AND `+visibleClause,
		append([]any{id}, visibleArgs(user.ID)...)...)
}

// --- 65. post drafts + 66. scheduled posts ---
//
// Drafts and scheduled posts share s2_post_drafts. There is no cron
// dependency: due scheduled posts are published when any signed-in user
// polls POST /api/me/scheduled-posts/publish-due, and opportunistically
// when the owner reads their drafts/scheduled list. The SocialHub UI
// polls on mount. Publishing re-validates group membership/audience.

type s2Draft struct {
	ID              int64  `json:"id"`
	Title           string `json:"title"`
	Body            string `json:"body"`
	Type            string `json:"type"`
	ImageURL        string `json:"imageUrl"`
	GroupID         int64  `json:"groupId"`
	Audience        string `json:"audience"`
	ScheduledAt     string `json:"scheduledAt"`
	Status          string `json:"status"`
	PublishedPostID int64  `json:"publishedPostId"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
}

type s2DraftInput struct {
	Title       string `json:"title"`
	Body        string `json:"body"`
	Type        string `json:"type"`
	ImageURL    string `json:"imageUrl"`
	GroupID     int64  `json:"groupId"`
	Audience    string `json:"audience"`
	ScheduledAt string `json:"scheduledAt"`
}

const s2DraftCols = `id,title,body,type,image_url,group_id,audience,scheduled_at,status,published_post_id,created_at,updated_at`

func s2ScanDraft(sc interface{ Scan(...any) error }) (s2Draft, error) {
	var d s2Draft
	err := sc.Scan(&d.ID, &d.Title, &d.Body, &d.Type, &d.ImageURL, &d.GroupID,
		&d.Audience, &d.ScheduledAt, &d.Status, &d.PublishedPostID, &d.CreatedAt, &d.UpdatedAt)
	return d, err
}

// s2ValidateDraft normalizes input; returns (status, scheduledAtUTC, errMsg).
func (s *Server) s2ValidateDraft(user *User, in *s2DraftInput, requireBody bool) (string, string, string) {
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(in.Body)
	if in.Type != "note" {
		in.Type = "post"
	}
	limit := 2000
	if in.Type == "note" {
		limit = 10000
		if len(in.Title) > 200 {
			return "", "", "note title must be 200 characters or fewer"
		}
	}
	if len(in.Body) > limit || len(in.Title) > 200 {
		return "", "", "draft is too long"
	}
	if requireBody && in.Body == "" && in.ImageURL == "" {
		return "", "", "draft needs a body or an image before it can be scheduled/published"
	}
	if in.ImageURL != "" && !validUploadURL(in.ImageURL) {
		return "", "", "invalid image"
	}
	if in.Audience == "" {
		in.Audience = "public"
	}
	if !validAudience(in.Audience) {
		return "", "", "audience must be public, friends, or only_me"
	}
	if in.GroupID != 0 {
		var member int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_members WHERE group_id=? AND user_id=?`,
			in.GroupID, user.ID).Scan(&member)
		if member == 0 {
			return "", "", "join the group before drafting a post for it"
		}
	}
	if strings.TrimSpace(in.ScheduledAt) == "" {
		return "draft", "", ""
	}
	when, ok := parseEventTime(in.ScheduledAt)
	if !ok {
		return "", "", "scheduledAt must be a valid date/time"
	}
	t, err := time.Parse("2006-01-02 15:04:05", when)
	if err != nil || t.Before(time.Now().UTC().Add(-time.Minute)) {
		return "", "", "scheduled time must be in the future"
	}
	if t.After(time.Now().UTC().AddDate(1, 0, 0)) {
		return "", "", "scheduled time must be within one year"
	}
	if in.Body == "" && in.ImageURL == "" {
		return "", "", "a scheduled post needs a body or an image"
	}
	return "scheduled", when, ""
}

func (s *Server) s2ListDrafts(w http.ResponseWriter, r *http.Request, user *User) {
	s.s2PublishDueScheduled()
	status := r.URL.Query().Get("status")
	q := `SELECT ` + s2DraftCols + ` FROM s2_post_drafts WHERE user_id=?`
	args := []any{user.ID}
	if status == "draft" || status == "scheduled" || status == "published" || status == "failed" {
		q += ` AND status=?`
		args = append(args, status)
	}
	q += ` ORDER BY id DESC LIMIT 100`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		fail(w, 500, "could not load drafts")
		return
	}
	defer rows.Close()
	out := []s2Draft{}
	for rows.Next() {
		if d, err := s2ScanDraft(rows); err == nil {
			out = append(out, d)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) s2CreateDraft(w http.ResponseWriter, r *http.Request, user *User) {
	var in s2DraftInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	status, scheduledAt, msg := s.s2ValidateDraft(user, &in, false)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM s2_post_drafts WHERE user_id=? AND status IN ('draft','scheduled')`,
		user.ID).Scan(&count)
	if count >= 100 {
		fail(w, 400, "you can keep at most 100 drafts/scheduled posts")
		return
	}
	res, err := s.db.Exec(`INSERT INTO s2_post_drafts
		(user_id,title,body,type,image_url,group_id,audience,scheduled_at,status)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		user.ID, in.Title, in.Body, in.Type, in.ImageURL, in.GroupID, in.Audience, scheduledAt, status)
	if err != nil {
		fail(w, 500, "could not save draft")
		return
	}
	id, _ := res.LastInsertId()
	d, _ := s2ScanDraft(s.db.QueryRow(`SELECT `+s2DraftCols+` FROM s2_post_drafts WHERE id=?`, id))
	writeJSON(w, 201, d)
}

func (s *Server) s2GetDraft(w http.ResponseWriter, r *http.Request, user *User) {
	d, err := s2ScanDraft(s.db.QueryRow(`SELECT `+s2DraftCols+
		` FROM s2_post_drafts WHERE id=? AND user_id=?`, pathID(r, "id"), user.ID))
	if err != nil {
		fail(w, 404, "draft not found")
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) s2UpdateDraft(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	existing, err := s2ScanDraft(s.db.QueryRow(`SELECT `+s2DraftCols+
		` FROM s2_post_drafts WHERE id=? AND user_id=?`, id, user.ID))
	if err != nil {
		fail(w, 404, "draft not found")
		return
	}
	if existing.Status == "published" {
		fail(w, 409, "this draft was already published")
		return
	}
	var in s2DraftInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	status, scheduledAt, msg := s.s2ValidateDraft(user, &in, false)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	if _, err := s.db.Exec(`UPDATE s2_post_drafts SET title=?,body=?,type=?,image_url=?,
		group_id=?,audience=?,scheduled_at=?,status=?,updated_at=datetime('now')
		WHERE id=? AND user_id=? AND status<>'published'`,
		in.Title, in.Body, in.Type, in.ImageURL, in.GroupID, in.Audience, scheduledAt, status,
		id, user.ID); err != nil {
		fail(w, 500, "could not update draft")
		return
	}
	d, _ := s2ScanDraft(s.db.QueryRow(`SELECT `+s2DraftCols+` FROM s2_post_drafts WHERE id=?`, id))
	writeJSON(w, 200, d)
}

func (s *Server) s2DeleteDraft(w http.ResponseWriter, r *http.Request, user *User) {
	res, err := s.db.Exec(`DELETE FROM s2_post_drafts WHERE id=? AND user_id=? AND status<>'published'`,
		pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not delete draft")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "draft not found (published drafts cannot be deleted here)")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// s2PublishDraftRow turns one draft/scheduled row into a real post.
// Returns the new post id, or 0 with a reason. Caller owns status checks.
func (s *Server) s2PublishDraftRow(d s2Draft, ownerID int64) (int64, string) {
	if d.Body == "" && d.ImageURL == "" {
		return 0, "draft is empty"
	}
	// Scheduled posts must not publish for banned/deactivated
	// authors, and the spam-link policy applies at publish time
	// (a domain blocked after scheduling still blocks the post).
	var banned, isAdmin int
	var deactivatedAt string
	if err := s.db.QueryRow(`SELECT is_banned,is_admin,deactivated_at FROM users WHERE id=?`,
		ownerID).Scan(&banned, &isAdmin, &deactivatedAt); err != nil {
		return 0, "author not found"
	}
	if banned == 1 || deactivatedAt != "" {
		return 0, "author account is unavailable"
	}
	if problem := s.spamLinkProblem(ownerID, isAdmin == 1, "post", d.Title+" "+d.Body); problem != "" {
		return 0, problem
	}
	if d.GroupID != 0 {
		var member int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_members WHERE group_id=? AND user_id=?`,
			d.GroupID, ownerID).Scan(&member)
		if member == 0 {
			return 0, "author is no longer a member of the target group"
		}
	}
	// Claim first so two concurrent polls cannot publish twice.
	res, err := s.db.Exec(`UPDATE s2_post_drafts SET status='published',updated_at=datetime('now')
		WHERE id=? AND user_id=? AND status IN ('draft','scheduled','failed')`, d.ID, ownerID)
	if err != nil {
		return 0, "could not publish"
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, "already published"
	}
	res, err = s.db.Exec(`INSERT INTO posts(author_id,body,title,type,image_url,group_id,audience)
		VALUES(?,?,?,?,?,?,?)`, ownerID, d.Body, d.Title, d.Type, d.ImageURL, d.GroupID, d.Audience)
	if err != nil {
		_, _ = s.db.Exec(`UPDATE s2_post_drafts SET status='failed' WHERE id=?`, d.ID)
		return 0, "could not publish"
	}
	postID, _ := res.LastInsertId()
	_, _ = s.db.Exec(`UPDATE s2_post_drafts SET published_post_id=? WHERE id=?`, postID, d.ID)
	s.s2IndexPostHashtags(postID)
	var owner User
	owner.ID = ownerID
	_ = s.db.QueryRow(`SELECT name,username FROM users WHERE id=?`, ownerID).Scan(&owner.Name, &owner.Username)
	s.notifyMentions(&owner, d.Body, postID)
	return postID, ""
}

func (s *Server) s2PublishDraft(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	d, err := s2ScanDraft(s.db.QueryRow(`SELECT `+s2DraftCols+
		` FROM s2_post_drafts WHERE id=? AND user_id=?`, id, user.ID))
	if err != nil {
		fail(w, 404, "draft not found")
		return
	}
	if d.Status == "published" {
		fail(w, 409, "this draft was already published")
		return
	}
	if !s.checkContentGuards(w, r, user, "post", d.Title+" "+d.Body) {
		return
	}
	postID, msg := s.s2PublishDraftRow(d, user.ID)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	writeJSON(w, 201, map[string]any{"ok": true, "postId": postID})
}

func (s *Server) s2ListScheduled(w http.ResponseWriter, r *http.Request, user *User) {
	s.s2PublishDueScheduled()
	rows, err := s.db.Query(`SELECT `+s2DraftCols+` FROM s2_post_drafts
		WHERE user_id=? AND status IN ('scheduled','failed')
		ORDER BY scheduled_at,id LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load scheduled posts")
		return
	}
	defer rows.Close()
	out := []s2Draft{}
	for rows.Next() {
		if d, err := s2ScanDraft(rows); err == nil {
			out = append(out, d)
		}
	}
	writeJSON(w, 200, out)
}

// s2PublishDueScheduled publishes every due scheduled post (bounded).
// Returns how many were published. Safe to call on any read/poll.
func (s *Server) s2PublishDueScheduled() int {
	rows, err := s.db.Query(`SELECT user_id,` + s2DraftCols + ` FROM s2_post_drafts
		WHERE status='scheduled' AND scheduled_at<>'' AND scheduled_at<=datetime('now')
		ORDER BY scheduled_at,id LIMIT 50`)
	if err != nil {
		return 0
	}
	type due struct {
		ownerID int64
		draft   s2Draft
	}
	var list []due
	for rows.Next() {
		var ownerID int64
		// Scan owner first, then the draft columns via a shim.
		var d s2Draft
		if err := rows.Scan(&ownerID, &d.ID, &d.Title, &d.Body, &d.Type, &d.ImageURL,
			&d.GroupID, &d.Audience, &d.ScheduledAt, &d.Status, &d.PublishedPostID,
			&d.CreatedAt, &d.UpdatedAt); err == nil {
			list = append(list, due{ownerID, d})
		}
	}
	rows.Close()
	published := 0
	for _, item := range list {
		if postID, msg := s.s2PublishDraftRow(item.draft, item.ownerID); msg == "" && postID != 0 {
			published++
		} else {
			// e.g. left the group: mark failed instead of retrying forever.
			_, _ = s.db.Exec(`UPDATE s2_post_drafts SET status='failed',updated_at=datetime('now')
				WHERE id=? AND status='scheduled'`, item.draft.ID)
		}
	}
	return published
}

func (s *Server) s2PublishDue(w http.ResponseWriter, r *http.Request, user *User) {
	published := s.s2PublishDueScheduled()
	// Report only the caller's own newly published posts.
	rows, err := s.db.Query(`SELECT published_post_id FROM s2_post_drafts
		WHERE user_id=? AND status='published' AND published_post_id>0
		AND updated_at>=datetime('now','-2 minutes') ORDER BY id DESC LIMIT 50`, user.ID)
	mine := []int64{}
	if err == nil {
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				mine = append(mine, id)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "published": published, "myPublishedPostIds": mine})
}

// --- 67. group rules + pinned post, 68. group moderators/roles ---

// s2GroupRole returns "owner", "admin", "moderator", "member" or "".
func (s *Server) s2GroupRole(groupID, userID int64) string {
	var ownerID int64
	if err := s.db.QueryRow(`SELECT owner_id FROM groups WHERE id=?`, groupID).Scan(&ownerID); err != nil {
		return ""
	}
	if ownerID == userID {
		return "owner"
	}
	// Membership first: a stale role row (e.g. left behind before
	// leaveGroup started deleting roles) must not grant admin/moderator
	// powers to someone who is no longer in the group.
	var member int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_members WHERE group_id=? AND user_id=?`,
		groupID, userID).Scan(&member)
	if member == 0 {
		return ""
	}
	var role string
	if err := s.db.QueryRow(`SELECT role FROM s2_group_roles WHERE group_id=? AND user_id=?`,
		groupID, userID).Scan(&role); err == nil && role != "" {
		return role
	}
	return "member"
}

func (s *Server) s2GroupInfo(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	g, err := scanGroup(s.db.QueryRow(groupSelect+`WHERE g.id=?`, append(groupSelectArgs(user.ID), id)...))
	if err != nil {
		fail(w, 404, "group not found")
		return
	}
	var rules string
	var pinnedPostID int64
	_ = s.db.QueryRow(`SELECT rules,pinned_post_id FROM s2_group_settings WHERE group_id=?`, id).
		Scan(&rules, &pinnedPostID)
	var pinned any
	if pinnedPostID != 0 {
		if _, _, ok := s.canViewPost(user, pinnedPostID); ok {
			if posts, err := s.fetchPosts(user, `WHERE p.id=?`, pinnedPostID); err == nil && len(posts) == 1 {
				pinned = posts[0]
			}
		}
	}
	myRole := s.s2GroupRole(id, user.ID)
	pending := 0
	if user.IsAdmin || groupRoleRank(myRole) >= groupRoleRank("moderator") {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_join_requests WHERE group_id=?`, id).Scan(&pending)
	}
	writeJSON(w, 200, map[string]any{
		"group": g, "rules": rules, "pinnedPost": pinned,
		"myRole": myRole, "joinApproval": g.JoinApproval,
		"joinPending": g.JoinPending, "pendingRequests": pending,
	})
}

// s2RequireGroupAdmin gates owner/admin actions (rules, settings).
// The full matrix lives in groups.go (requireGroupMinRole).
func (s *Server) s2RequireGroupAdmin(w http.ResponseWriter, groupID int64, user *User) bool {
	_, ok := s.requireGroupMinRole(w, groupID, user, "admin")
	return ok
}

// s2RequireGroupModerator gates moderator+ actions (pin/unpin, join
// requests, removing group posts).
func (s *Server) s2RequireGroupModerator(w http.ResponseWriter, groupID int64, user *User) bool {
	_, ok := s.requireGroupMinRole(w, groupID, user, "moderator")
	return ok
}

func (s *Server) s2SetGroupRules(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if !s.s2RequireGroupAdmin(w, id, user) {
		return
	}
	var in struct {
		Rules string `json:"rules"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	rules, ok := s2TrimLimit(in.Rules, 4000)
	if !ok {
		fail(w, 400, "rules must be 4000 characters or fewer")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO s2_group_settings(group_id,rules,updated_by,updated_at)
		VALUES(?,?,?,datetime('now')) ON CONFLICT(group_id) DO UPDATE SET
		rules=excluded.rules,updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
		id, rules, user.ID); err != nil {
		fail(w, 500, "could not save rules")
		return
	}
	s.auditGroupAction(user.ID, "rules_update", id, "updated group rules")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) s2SetGroupPinned(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if !s.s2RequireGroupModerator(w, id, user) {
		return
	}
	var in struct {
		PostID int64 `json:"postId"`
	}
	if err := readJSON(r, &in); err != nil || in.PostID <= 0 {
		fail(w, 400, "postId is required")
		return
	}
	var postGroup int64
	if err := s.db.QueryRow(`SELECT group_id FROM posts WHERE id=?`, in.PostID).Scan(&postGroup); err != nil {
		fail(w, 404, "post not found")
		return
	}
	if postGroup != id {
		fail(w, 400, "only a post from this group can be pinned here")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO s2_group_settings(group_id,pinned_post_id,updated_by,updated_at)
		VALUES(?,?,?,datetime('now')) ON CONFLICT(group_id) DO UPDATE SET
		pinned_post_id=excluded.pinned_post_id,updated_by=excluded.updated_by,
		updated_at=excluded.updated_at`, id, in.PostID, user.ID); err != nil {
		fail(w, 500, "could not pin post")
		return
	}
	s.auditGroupAction(user.ID, "pin", id, fmt.Sprintf("pinned post %d", in.PostID))
	writeJSON(w, 200, map[string]any{"ok": true, "postId": in.PostID})
}

func (s *Server) s2ClearGroupPinned(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if !s.s2RequireGroupModerator(w, id, user) {
		return
	}
	_, _ = s.db.Exec(`UPDATE s2_group_settings SET pinned_post_id=0,updated_by=?,
		updated_at=datetime('now') WHERE group_id=?`, user.ID, id)
	s.auditGroupAction(user.ID, "unpin", id, "cleared group pinned post")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) s2GroupRoles(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var ownerID int64
	if err := s.db.QueryRow(`SELECT owner_id FROM groups WHERE id=?`, id).Scan(&ownerID); err != nil {
		fail(w, 404, "group not found")
		return
	}
	rows, err := s.db.Query(`SELECT u.id,u.name,u.username,u.avatar_url,
		CASE WHEN u.id=? THEN 'owner' ELSE COALESCE(gr.role,'member') END
		FROM group_members m JOIN users u ON u.id=m.user_id
		LEFT JOIN s2_group_roles gr ON gr.group_id=m.group_id AND gr.user_id=m.user_id
		WHERE m.group_id=? ORDER BY CASE WHEN u.id=? THEN 0
		WHEN gr.role='admin' THEN 1 WHEN gr.role='moderator' THEN 2 ELSE 3 END, u.name
		LIMIT 200`, ownerID, id, ownerID)
	if err != nil {
		fail(w, 500, "could not load group roles")
		return
	}
	defer rows.Close()
	type member struct {
		UserID   int64  `json:"userId"`
		Name     string `json:"name"`
		Username string `json:"username"`
		Avatar   string `json:"avatarUrl"`
		Role     string `json:"role"`
	}
	out := []member{}
	for rows.Next() {
		var m member
		if rows.Scan(&m.UserID, &m.Name, &m.Username, &m.Avatar, &m.Role) == nil {
			out = append(out, m)
		}
	}
	writeJSON(w, 200, map[string]any{"groupId": id, "ownerId": ownerID,
		"myRole": s.s2GroupRole(id, user.ID), "members": out})
}

// s2SetGroupRole enforces who may grant what:
//   - owner (or site admin): admin, moderator or member for anyone.
//   - group admin: moderator/member only, and only for a current
//     member/moderator — never grant admin, never touch another admin
//     or the owner, so admins cannot escalate anyone (including self).
//   - moderator/member/non-member: nothing.
func (s *Server) s2SetGroupRole(w http.ResponseWriter, r *http.Request, user *User) {
	groupID, targetID := pathID(r, "id"), pathID(r, "userId")
	var ownerID int64
	if err := s.db.QueryRow(`SELECT owner_id FROM groups WHERE id=?`, groupID).Scan(&ownerID); err != nil {
		fail(w, 404, "group not found")
		return
	}
	var in struct {
		Role string `json:"role"`
	}
	if err := readJSON(r, &in); err != nil ||
		(in.Role != "admin" && in.Role != "moderator" && in.Role != "member") {
		fail(w, 400, "role must be admin, moderator, or member")
		return
	}
	if targetID == ownerID {
		fail(w, 400, "the group owner's role cannot be changed")
		return
	}
	actorRole := s.s2GroupRole(groupID, user.ID)
	isOwner := ownerID == user.ID || user.IsAdmin
	if !isOwner {
		if actorRole != "admin" {
			fail(w, 403, "only the group owner can grant admin; group admins can set moderators")
			return
		}
		if in.Role == "admin" {
			fail(w, 403, "only the group owner can grant admin")
			return
		}
		if targetRole := s.s2GroupRole(groupID, targetID); targetRole == "admin" || targetRole == "owner" {
			fail(w, 403, "group admins cannot change another admin's role")
			return
		}
	}
	var member int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_members WHERE group_id=? AND user_id=?`,
		groupID, targetID).Scan(&member)
	if member == 0 {
		fail(w, 400, "that user is not a member of this group")
		return
	}
	if in.Role == "member" {
		_, _ = s.db.Exec(`DELETE FROM s2_group_roles WHERE group_id=? AND user_id=?`, groupID, targetID)
	} else if _, err := s.db.Exec(`INSERT INTO s2_group_roles(group_id,user_id,role,granted_by)
		VALUES(?,?,?,?) ON CONFLICT(group_id,user_id) DO UPDATE SET
		role=excluded.role,granted_by=excluded.granted_by`,
		groupID, targetID, in.Role, user.ID); err != nil {
		fail(w, 500, "could not set role")
		return
	}
	s.notify(targetID, user.ID, "group_role",
		"Your role in a group is now "+in.Role, groupID)
	s.auditGroupAction(user.ID, "role_set", groupID,
		fmt.Sprintf("set user %d role to %s as %s", targetID, in.Role, actorRole))
	writeJSON(w, 200, map[string]any{"ok": true, "role": in.Role})
}

func (s *Server) s2RemoveGroupRole(w http.ResponseWriter, r *http.Request, user *User) {
	groupID, targetID := pathID(r, "id"), pathID(r, "userId")
	var ownerID int64
	if err := s.db.QueryRow(`SELECT owner_id FROM groups WHERE id=?`, groupID).Scan(&ownerID); err != nil {
		fail(w, 404, "group not found")
		return
	}
	if targetID == ownerID {
		fail(w, 400, "the group owner's role cannot be changed")
		return
	}
	actorRole := s.s2GroupRole(groupID, user.ID)
	if ownerID != user.ID && !user.IsAdmin {
		// A group admin may only demote a moderator back to member.
		if actorRole != "admin" || s.s2GroupRole(groupID, targetID) != "moderator" {
			fail(w, 403, "only the group owner can remove admin roles; group admins can demote moderators")
			return
		}
	}
	_, _ = s.db.Exec(`DELETE FROM s2_group_roles WHERE group_id=? AND user_id=?`, groupID, targetID)
	s.auditGroupAction(user.ID, "role_remove", groupID,
		fmt.Sprintf("removed role of user %d as %s", targetID, actorRole))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 69. event reminders ---
//
// Opt-in reminders with no cron dependency: when the owner polls
// GET /api/me/event-reminders (SocialHub does on mount), any reminder
// whose window has arrived creates one notification (notified_at guard)
// which also enqueues Web Push via the existing notify path.

func (s *Server) s2SetEventReminder(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var in struct {
		MinutesBefore int `json:"minutesBefore"`
	}
	_ = readJSON(r, &in)
	if in.MinutesBefore == 0 {
		in.MinutesBefore = 60
	}
	if in.MinutesBefore < 5 || in.MinutesBefore > 10080 {
		fail(w, 400, "minutesBefore must be between 5 and 10080 (one week)")
		return
	}
	var startsAt, title string
	if err := s.db.QueryRow(`SELECT starts_at,title FROM events WHERE id=?`, id).
		Scan(&startsAt, &title); err != nil {
		fail(w, 404, "event not found")
		return
	}
	if startsAt <= time.Now().UTC().Format("2006-01-02 15:04:05") {
		fail(w, 400, "that event has already started")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO s2_event_reminders(event_id,user_id,minutes_before)
		VALUES(?,?,?) ON CONFLICT(event_id,user_id) DO UPDATE SET
		minutes_before=excluded.minutes_before,notified_at=''`,
		id, user.ID, in.MinutesBefore); err != nil {
		fail(w, 500, "could not set reminder")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "eventId": id,
		"minutesBefore": in.MinutesBefore, "startsAt": startsAt})
}

func (s *Server) s2ClearEventReminder(w http.ResponseWriter, r *http.Request, user *User) {
	_, _ = s.db.Exec(`DELETE FROM s2_event_reminders WHERE event_id=? AND user_id=?`,
		pathID(r, "id"), user.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) s2MyEventReminders(w http.ResponseWriter, r *http.Request, user *User) {
	// Deliver due reminders as notifications (once each).
	if rows, err := s.db.Query(`SELECT er.event_id,e.title,e.starts_at,e.creator_id
		FROM s2_event_reminders er JOIN events e ON e.id=er.event_id
		WHERE er.user_id=? AND er.notified_at=''
		AND datetime(e.starts_at,'-'||er.minutes_before||' minutes')<=datetime('now')
		AND e.starts_at>datetime('now')`, user.ID); err == nil {
		type due struct {
			eventID, creatorID int64
			title, startsAt    string
		}
		var list []due
		for rows.Next() {
			var d due
			if rows.Scan(&d.eventID, &d.title, &d.startsAt, &d.creatorID) == nil {
				list = append(list, d)
			}
		}
		rows.Close()
		for _, d := range list {
			res, _ := s.db.Exec(`UPDATE s2_event_reminders SET notified_at=datetime('now')
				WHERE event_id=? AND user_id=? AND notified_at=''`, d.eventID, user.ID)
			if n, _ := res.RowsAffected(); n == 1 {
				actor := d.creatorID
				if actor == user.ID {
					// notify() skips self; insert directly for own events.
					_, _ = s.db.Exec(`INSERT INTO notifications(user_id,actor_id,kind,text,ref_id)
						VALUES(?,?, 'event_reminder',?,?)`,
						user.ID, user.ID, "Reminder: "+d.title+" starts at "+d.startsAt+" UTC", d.eventID)
				} else {
					s.notify(user.ID, actor, "event_reminder",
						"Reminder: "+d.title+" starts at "+d.startsAt+" UTC", d.eventID)
				}
			}
		}
	}
	rows, err := s.db.Query(`SELECT e.id,e.creator_id,u.name,e.title,e.description,e.location,
		e.starts_at,e.created_at,er.minutes_before,er.notified_at
		FROM s2_event_reminders er JOIN events e ON e.id=er.event_id
		JOIN users u ON u.id=e.creator_id
		WHERE er.user_id=? AND e.starts_at>=datetime('now','-1 day')
		ORDER BY e.starts_at LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load reminders")
		return
	}
	defer rows.Close()
	type reminder struct {
		EventID       int64  `json:"eventId"`
		CreatorID     int64  `json:"creatorId"`
		Creator       string `json:"creator"`
		Title         string `json:"title"`
		Description   string `json:"description"`
		Location      string `json:"location"`
		StartsAt      string `json:"startsAt"`
		MinutesBefore int    `json:"minutesBefore"`
		Notified      bool   `json:"notified"`
		DueSoon       bool   `json:"dueSoon"`
	}
	out := []reminder{}
	now := time.Now().UTC()
	for rows.Next() {
		var rem reminder
		var createdAt, notifiedAt string
		if rows.Scan(&rem.EventID, &rem.CreatorID, &rem.Creator, &rem.Title, &rem.Description,
			&rem.Location, &rem.StartsAt, &createdAt, &rem.MinutesBefore, &notifiedAt) == nil {
			rem.Notified = notifiedAt != ""
			if t, err := time.Parse("2006-01-02 15:04:05", rem.StartsAt); err == nil {
				rem.DueSoon = !t.After(now.Add(time.Duration(rem.MinutesBefore) * time.Minute))
			}
			out = append(out, rem)
		}
	}
	writeJSON(w, 200, out)
}

// --- 70. comment reactions + 71. comment edit/delete ---

func (s *Server) s2CommentPost(commentID int64) (postID, authorID int64, ok bool) {
	err := s.db.QueryRow(`SELECT post_id,author_id FROM comments WHERE id=?`, commentID).
		Scan(&postID, &authorID)
	return postID, authorID, err == nil
}

func (s *Server) s2ReactComment(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var in struct {
		Kind string `json:"kind"`
	}
	if err := readJSON(r, &in); err != nil || !reactionKinds[in.Kind] {
		fail(w, 400, "reaction must be like, love, haha, wow, sad, or angry")
		return
	}
	postID, authorID, ok := s.s2CommentPost(id)
	if !ok {
		fail(w, 404, "comment not found")
		return
	}
	if _, _, ok := s.canViewPost(user, postID); !ok {
		fail(w, 404, "comment not found")
		return
	}
	var existing string
	_ = s.db.QueryRow(`SELECT kind FROM s2_comment_reactions WHERE comment_id=? AND user_id=?`,
		id, user.ID).Scan(&existing)
	if existing == in.Kind {
		_, _ = s.db.Exec(`DELETE FROM s2_comment_reactions WHERE comment_id=? AND user_id=?`, id, user.ID)
		writeJSON(w, 200, map[string]any{"ok": true, "myReaction": ""})
		return
	}
	if _, err := s.db.Exec(`INSERT INTO s2_comment_reactions(comment_id,user_id,kind) VALUES(?,?,?)
		ON CONFLICT(comment_id,user_id) DO UPDATE SET kind=excluded.kind`,
		id, user.ID, in.Kind); err != nil {
		fail(w, 500, "could not react")
		return
	}
	s.notify(authorID, user.ID, "comment_reaction",
		user.Name+" reacted ("+in.Kind+") to your comment", postID)
	writeJSON(w, 200, map[string]any{"ok": true, "myReaction": in.Kind})
}

func (s *Server) s2CommentReactionSummary(commentID, userID int64) map[string]any {
	counts := map[string]int{}
	if rows, err := s.db.Query(`SELECT kind,COUNT(*) FROM s2_comment_reactions
		WHERE comment_id=? GROUP BY kind`, commentID); err == nil {
		for rows.Next() {
			var kind string
			var n int
			if rows.Scan(&kind, &n) == nil {
				counts[kind] = n
			}
		}
		rows.Close()
	}
	var mine string
	_ = s.db.QueryRow(`SELECT kind FROM s2_comment_reactions WHERE comment_id=? AND user_id=?`,
		commentID, userID).Scan(&mine)
	return map[string]any{"commentId": commentID, "reactions": counts, "myReaction": mine}
}

func (s *Server) s2CommentReactions(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	postID, _, ok := s.s2CommentPost(id)
	if !ok {
		fail(w, 404, "comment not found")
		return
	}
	if _, _, ok := s.canViewPost(user, postID); !ok {
		fail(w, 404, "comment not found")
		return
	}
	writeJSON(w, 200, s.s2CommentReactionSummary(id, user.ID))
}

func (s *Server) s2PostCommentReactions(w http.ResponseWriter, r *http.Request, user *User) {
	postID := pathID(r, "id")
	if _, _, ok := s.canViewPost(user, postID); !ok {
		fail(w, 404, "post not found")
		return
	}
	out := map[string]any{}
	if rows, err := s.db.Query(`SELECT cr.comment_id,cr.kind,COUNT(*),
		MAX(CASE WHEN cr.user_id=? THEN 1 ELSE 0 END)
		FROM s2_comment_reactions cr JOIN comments c ON c.id=cr.comment_id
		WHERE c.post_id=? GROUP BY cr.comment_id,cr.kind`, user.ID, postID); err == nil {
		for rows.Next() {
			var commentID int64
			var kind string
			var n, mine int
			if rows.Scan(&commentID, &kind, &n, &mine) != nil {
				continue
			}
			key := strconv.FormatInt(commentID, 10)
			entry, _ := out[key].(map[string]any)
			if entry == nil {
				entry = map[string]any{"commentId": commentID,
					"reactions": map[string]int{}, "myReaction": ""}
				out[key] = entry
			}
			entry["reactions"].(map[string]int)[kind] = n
			if mine == 1 {
				entry["myReaction"] = kind
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, out)
}

func (s *Server) s2EditComment(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var in struct {
		Body string `json:"body"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	body, ok := s2TrimLimit(in.Body, 1000)
	if !ok || body == "" {
		fail(w, 400, "comment must be 1-1000 characters")
		return
	}
	// Own comments only (not even admins edit other people's words).
	res, err := s.db.Exec(`UPDATE comments SET body=?,edited_at=datetime('now')
		WHERE id=? AND author_id=?`, body, id, user.ID)
	if err != nil {
		fail(w, 500, "could not edit comment")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "comment not found")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "edited": true})
}

func (s *Server) s2DeleteComment(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	_, authorID, ok := s.s2CommentPost(id)
	if !ok || (authorID != user.ID && !user.IsAdmin) {
		fail(w, 404, "comment not found")
		return
	}
	// Keep replies readable: promote them to top level instead of
	// deleting other people's comments along with the parent.
	_, _ = s.db.Exec(`UPDATE comments SET parent_id=0 WHERE parent_id=?`, id)
	if _, err := s.db.Exec(`DELETE FROM comments WHERE id=?`, id); err != nil {
		fail(w, 500, "could not delete comment")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 72. wallet transaction search/filter + CSV, 73. monthly statement ---
//
// Read-only views over the caller's own ledger account
// (userAccount(user.ID)); there is no way to name another account.

type s2TxFilter struct {
	q, kind, direction, from, to string
	minKobo, maxKobo             int64
	hasMin, hasMax               bool
}

func s2ParseTxFilter(r *http.Request) (s2TxFilter, string) {
	q := r.URL.Query()
	f := s2TxFilter{
		q: strings.TrimSpace(q.Get("q")), kind: strings.TrimSpace(q.Get("kind")),
		direction: strings.TrimSpace(q.Get("direction")),
		from:      strings.TrimSpace(q.Get("from")), to: strings.TrimSpace(q.Get("to")),
	}
	if len(f.q) > 100 || len(f.kind) > 60 {
		return f, "search text is too long"
	}
	if f.direction != "" && f.direction != "in" && f.direction != "out" {
		return f, "direction must be in or out"
	}
	for _, d := range []string{f.from, f.to} {
		if d != "" {
			if _, err := time.Parse("2006-01-02", d); err != nil {
				return f, "from/to must be YYYY-MM-DD"
			}
		}
	}
	if f.from != "" && f.to != "" && f.from > f.to {
		return f, "from must not be after to"
	}
	if v := q.Get("minKobo"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return f, "minKobo must be a non-negative integer"
		}
		f.minKobo, f.hasMin = n, true
	}
	if v := q.Get("maxKobo"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return f, "maxKobo must be a non-negative integer"
		}
		f.maxKobo, f.hasMax = n, true
	}
	return f, ""
}

func (f s2TxFilter) where() (string, []any) {
	clauses := []string{"e.account_id=?"}
	args := []any{}
	if f.q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(f.q) + "%"
		clauses = append(clauses, `(t.kind LIKE ? ESCAPE '\' OR t.memo LIKE ? ESCAPE '\' OR t.reference LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	if f.kind != "" {
		clauses = append(clauses, "t.kind=?")
		args = append(args, f.kind)
	}
	if f.direction == "in" {
		clauses = append(clauses, "e.amount_kobo>0")
	} else if f.direction == "out" {
		clauses = append(clauses, "e.amount_kobo<0")
	}
	if f.from != "" {
		clauses = append(clauses, "date(t.created_at)>=date(?)")
		args = append(args, f.from)
	}
	if f.to != "" {
		clauses = append(clauses, "date(t.created_at)<=date(?)")
		args = append(args, f.to)
	}
	if f.hasMin {
		clauses = append(clauses, "ABS(e.amount_kobo)>=?")
		args = append(args, f.minKobo)
	}
	if f.hasMax {
		clauses = append(clauses, "ABS(e.amount_kobo)<=?")
		args = append(args, f.maxKobo)
	}
	return strings.Join(clauses, " AND "), args
}

func (s *Server) s2QueryWalletTxs(userID int64, f s2TxFilter, limit, offset int) ([]walletTx, error) {
	where, args := f.where()
	args = append([]any{userAccount(userID)}, args...)
	args = append(args, limit, offset)
	rows, err := s.db.Query(`SELECT t.id,t.reference,t.kind,e.amount_kobo,t.fee_kobo,e.balance_after_kobo,
		COALESCE(t.contract_id,0),t.memo,t.created_at
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE `+where+` ORDER BY e.id DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []walletTx{}
	for rows.Next() {
		var t walletTx
		if rows.Scan(&t.ID, &t.Reference, &t.Kind, &t.AmountKobo, &t.FeeKobo, &t.BalanceAfter,
			&t.ContractID, &t.Memo, &t.CreatedAt) == nil {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *Server) s2WalletTransactions(w http.ResponseWriter, r *http.Request, user *User) {
	f, msg := s2ParseTxFilter(r)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	limit := s2QueryInt(r, "limit", 50, 1, 200)
	offset := s2QueryInt(r, "offset", 0, 0, 100000)
	txs, err := s.s2QueryWalletTxs(user.ID, f, limit+1, offset)
	if err != nil {
		fail(w, 500, "could not load transactions")
		return
	}
	hasMore := len(txs) > limit
	if hasMore {
		txs = txs[:limit]
	}
	writeJSON(w, 200, map[string]any{"transactions": txs, "hasMore": hasMore,
		"limit": limit, "offset": offset, "testMode": false})
}

// s2CSVCell neutralizes spreadsheet formula injection in exported text.
func s2CSVCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func (s *Server) s2WalletTransactionsCSV(w http.ResponseWriter, r *http.Request, user *User) {
	f, msg := s2ParseTxFilter(r)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	txs, err := s.s2QueryWalletTxs(user.ID, f, 5000, 0)
	if err != nil {
		fail(w, 500, "could not export transactions")
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		`attachment; filename="kudicircle-wallet.csv"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "reference", "created_at_utc", "kind", "amount_kobo", "amount_naira",
		"fee_kobo", "balance_after_kobo", "contract_id", "memo", "test_mode"})
	for _, t := range txs {
		_ = cw.Write([]string{
			strconv.FormatInt(t.ID, 10), s2CSVCell(t.Reference), t.CreatedAt, s2CSVCell(t.Kind),
			strconv.FormatInt(t.AmountKobo, 10),
			fmt.Sprintf("%.2f", float64(t.AmountKobo)/100),
			strconv.FormatInt(t.FeeKobo, 10),
			strconv.FormatInt(t.BalanceAfter, 10),
			strconv.FormatInt(t.ContractID, 10), s2CSVCell(t.Memo), "false",
		})
	}
	cw.Flush()
}

func (s *Server) s2WalletStatement(w http.ResponseWriter, r *http.Request, user *User) {
	month := strings.TrimSpace(r.URL.Query().Get("month"))
	if month == "" {
		month = time.Now().UTC().Format("2006-01")
	}
	start, err := time.Parse("2006-01", month)
	if err != nil || start.Year() < 2000 || start.After(time.Now().UTC().AddDate(0, 1, 0)) {
		fail(w, 400, "month must be YYYY-MM")
		return
	}
	account := userAccount(user.ID)
	monthStart := start.Format("2006-01-02")
	nextMonth := start.AddDate(0, 1, 0).Format("2006-01-02")

	var opening int64
	_ = s.db.QueryRow(`SELECT e.balance_after_kobo FROM ledger_entries e
		JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE e.account_id=? AND t.created_at<? ORDER BY e.id DESC LIMIT 1`,
		account, monthStart).Scan(&opening)

	var count int
	var totalIn, totalOut, fees int64
	_ = s.db.QueryRow(`SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN e.amount_kobo>0 THEN e.amount_kobo ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN e.amount_kobo<0 THEN -e.amount_kobo ELSE 0 END),0),
		COALESCE(SUM(t.fee_kobo),0)
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE e.account_id=? AND t.created_at>=? AND t.created_at<?`,
		account, monthStart, nextMonth).Scan(&count, &totalIn, &totalOut, &fees)

	closing := opening
	_ = s.db.QueryRow(`SELECT e.balance_after_kobo FROM ledger_entries e
		JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE e.account_id=? AND t.created_at>=? AND t.created_at<?
		ORDER BY e.id DESC LIMIT 1`,
		account, monthStart, nextMonth).Scan(&closing)
	if count == 0 {
		closing = opening
	}

	type kindTotal struct {
		Kind     string `json:"kind"`
		Count    int    `json:"count"`
		NetKobo  int64  `json:"netKobo"`
		FeesKobo int64  `json:"feesKobo"`
	}
	byKind := []kindTotal{}
	if rows, err := s.db.Query(`SELECT t.kind,COUNT(*),COALESCE(SUM(e.amount_kobo),0),
		COALESCE(SUM(t.fee_kobo),0)
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE e.account_id=? AND t.created_at>=? AND t.created_at<?
		GROUP BY t.kind ORDER BY COUNT(*) DESC`, account, monthStart, nextMonth); err == nil {
		for rows.Next() {
			var k kindTotal
			if rows.Scan(&k.Kind, &k.Count, &k.NetKobo, &k.FeesKobo) == nil {
				byKind = append(byKind, k)
			}
		}
		rows.Close()
	}
	// Individual transactions for the month (with traceable
	// references), capped so a busy month stays a sane payload.
	statementTxs := []walletTx{}
	if rows, err := s.db.Query(`SELECT t.id,t.reference,t.kind,e.amount_kobo,t.fee_kobo,
		e.balance_after_kobo,COALESCE(t.contract_id,0),t.memo,t.created_at
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE e.account_id=? AND t.created_at>=? AND t.created_at<?
		ORDER BY e.id DESC LIMIT 501`, account, monthStart, nextMonth); err == nil {
		for rows.Next() {
			var t walletTx
			if rows.Scan(&t.ID, &t.Reference, &t.Kind, &t.AmountKobo, &t.FeeKobo,
				&t.BalanceAfter, &t.ContractID, &t.Memo, &t.CreatedAt) == nil {
				statementTxs = append(statementTxs, t)
			}
		}
		rows.Close()
	}
	statementTruncated := len(statementTxs) > 500
	if statementTruncated {
		statementTxs = statementTxs[:500]
	}
	writeJSON(w, 200, map[string]any{
		"month": month, "testMode": false, "currency": "NGN",
		"transactions": statementTxs, "transactionsTruncated": statementTruncated,
		"openingBalanceKobo": opening, "closingBalanceKobo": closing,
		"transactionCount": count, "totalInKobo": totalIn, "totalOutKobo": totalOut,
		"netKobo": totalIn - totalOut, "feesKobo": fees, "byKind": byKind,
		"note": " statement. Fees are the platform fee recorded on each transaction touching your wallet.",
	})
}

// --- 75. fee calculator ---

// s2FeeConfig reads the live fee_settings (same source as money.go). If
// the row is missing/unreadable it falls back to the documented defaults
// from the fee_settings schema: 5% commission, 1% deposit, ₦100 cash-out,
// ₦1,000 featured for 7 days.
func (s *Server) s2FeeConfig() (FeeSettings, bool) {
	f := s.feeSettings()
	if f.CommissionBps == 0 && f.DepositBps == 0 && f.CashoutFlatKobo == 0 &&
		f.FeaturedFlatKobo == 0 {
		return FeeSettings{CommissionBps: 500, DepositBps: 100,
			CashoutFlatKobo: 10000, FeaturedFlatKobo: 100000, FeaturedDays: 7}, false
	}
	return f, true
}

func (s *Server) s2FeeCalculator(w http.ResponseWriter, r *http.Request, user *User) {
	var amount int64
	var err error
	if r.Method == http.MethodPost {
		var in amountInput
		if err := readJSON(r, &in); err != nil {
			fail(w, 400, "invalid request")
			return
		}
		amount, err = in.kobo()
	} else {
		amount, err = amountInput{Amount: r.URL.Query().Get("amount")}.kobo()
	}
	if err != nil || amount <= 0 || amount > priceMaxKobo*10 {
		fail(w, 400, "amount must be a positive naira amount, e.g. 10000 or 10000.50")
		return
	}
	fees, live := s.s2FeeConfig()
	depositFee := feeFromBps(amount, fees.DepositBps)
	commission := feeFromBps(amount, fees.CommissionBps)
	writeJSON(w, 200, map[string]any{
		"testMode": false, "amountKobo": amount, "fees": fees, "feesAreLive": live,
		"deposit": map[string]any{"feeKobo": depositFee, "netKobo": amount - depositFee,
			"note": "Adding money: fee is taken from the amount added."},
		"contract": map[string]any{"commissionKobo": commission,
			"freelancerReceivesKobo": amount - commission, "clientPaysKobo": amount,
			"note": "Escrow release: commission is taken from the released amount."},
		"cashout": map[string]any{"feeKobo": fees.CashoutFlatKobo,
			"netKobo": amount - fees.CashoutFlatKobo,
			"valid":   amount > fees.CashoutFlatKobo,
			"note":    "Cash-out must be larger than the flat fee."},
		"featured": map[string]any{"feeKobo": fees.FeaturedFlatKobo, "days": fees.FeaturedDays,
			"note": "Flat fee to feature a service or job."},
	})
}

// --- 74. escrow explainer timeline (contract parties + admin only) ---

func (s *Server) s2EscrowTimeline(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var c struct {
		ID, ClientID, FreelancerID, AmountKobo, ReleasedKobo, RefundedKobo, CommissionBps int64
		Title, Status, DeliveredAt, Resolution, CreatedAt, UpdatedAt                      string
	}
	err := s.db.QueryRow(`SELECT id,client_id,freelancer_id,amount_kobo,
		COALESCE(released_kobo,0),COALESCE(refunded_kobo,0),commission_bps,
		title,status,delivered_at,resolution,created_at,updated_at
		FROM contracts WHERE id=?`, id).Scan(&c.ID, &c.ClientID, &c.FreelancerID,
		&c.AmountKobo, &c.ReleasedKobo, &c.RefundedKobo, &c.CommissionBps,
		&c.Title, &c.Status, &c.DeliveredAt, &c.Resolution, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		fail(w, 404, "contract not found")
		return
	}
	role := ""
	switch user.ID {
	case c.ClientID:
		role = "client"
	case c.FreelancerID:
		role = "freelancer"
	default:
		if !user.IsAdmin {
			fail(w, 404, "contract not found")
			return
		}
		role = "admin"
	}
	remaining := c.AmountKobo - c.ReleasedKobo - c.RefundedKobo
	if remaining < 0 {
		remaining = 0
	}
	commissionOnRemaining := feeFromBps(remaining, c.CommissionBps)

	type step struct {
		Key    string `json:"key"`
		Label  string `json:"label"`
		State  string `json:"state"` // done|current|upcoming|blocked
		Detail string `json:"detail"`
	}
	// Canonical happy path; disputed/cancelled/resolved branch off it.
	order := []string{"pending_acceptance", "in_progress", "delivered", "completed"}
	rank := map[string]int{"pending_acceptance": 0, "in_progress": 1, "delivered": 2, "completed": 3}
	current, known := rank[c.Status]
	labels := map[string][2]string{
		"pending_acceptance": {"Funded into escrow", "The client's money is held in escrow, not yet paid to the freelancer. The freelancer accepts to start."},
		"in_progress":        {"Work in progress", "Escrow stays locked while the freelancer works. Milestones can release part of it early."},
		"delivered":          {"Delivered, awaiting review", "The client reviews the delivery, then releases escrow or requests changes."},
		"completed":          {"Released to freelancer", "Escrow was released minus the platform commission. The contract is complete."},
	}
	steps := []step{}
	for i, key := range order {
		state := "upcoming"
		switch {
		case c.Status == "completed" && i <= current:
			state = "done"
		case known && i < current:
			state = "done"
		case known && i == current:
			state = "current"
		case !known && (c.Status == "disputed" || c.Status == "resolved") && i < 2:
			state = "done"
		case !known && c.Status == "cancelled" && i == 0:
			state = "done"
		}
		if !known && state == "upcoming" {
			state = "blocked"
		}
		steps = append(steps, step{key, labels[key][0], state, labels[key][1]})
	}
	explain := map[string]string{
		"pending_acceptance": "Escrow is funded. Nothing has been paid to the freelancer yet; if they decline, the full amount returns to the client.",
		"in_progress":        "Escrow is locked while work happens. The client cannot take it back unilaterally, and the freelancer cannot withdraw it early.",
		"delivered":          "Work was delivered. Releasing pays the freelancer minus commission; requesting changes sends it back to in-progress.",
		"completed":          "Escrow has been fully released. Any remaining balance shown is zero.",
		"disputed":           "A dispute froze the escrow. Both sides submit statements and an admin decides how the remaining escrow is split.",
		"resolved":           "An admin resolved the dispute and split the remaining escrow between the parties.",
		"cancelled":          "The contract was cancelled and escrow was refunded to the client.",
	}[c.Status]
	if explain == "" {
		explain = "Escrow holds the contract amount until it is released, refunded, or split by dispute resolution."
	}
	next := []string{}
	switch {
	case role == "client" && c.Status == "delivered":
		next = []string{"Release escrow if the work is right", "Request changes if it is not", "Open a dispute if you cannot agree"}
	case role == "freelancer" && c.Status == "pending_acceptance":
		next = []string{"Accept to start work", "Decline to refund the client in full"}
	case role == "freelancer" && c.Status == "in_progress":
		next = []string{"Deliver the work to move escrow to review"}
	case c.Status == "disputed":
		next = []string{"Submit your statement for the admin review"}
	case c.Status == "delivered":
		next = []string{"Waiting for the client to review the delivery"}
	}
	autoReviewAt := ""
	if c.Status == "delivered" && c.DeliveredAt != "" {
		if t, err := time.Parse("2006-01-02 15:04:05", c.DeliveredAt); err == nil {
			autoReviewAt = t.Add(72 * time.Hour).Format("2006-01-02 15:04:05")
		}
	}
	type ledgerRow struct {
		ID        int64  `json:"id"`
		Reference string `json:"reference"`
		Kind      string `json:"kind"`
		GrossKobo int64  `json:"grossKobo"`
		FeeKobo   int64  `json:"feeKobo"`
		Memo      string `json:"memo"`
		CreatedAt string `json:"createdAt"`
	}
	ledger := []ledgerRow{}
	if rows, err := s.db.Query(`SELECT id,reference,kind,gross_kobo,fee_kobo,memo,created_at
		FROM ledger_transactions WHERE contract_id=? ORDER BY id`, id); err == nil {
		for rows.Next() {
			var lr ledgerRow
			if rows.Scan(&lr.ID, &lr.Reference, &lr.Kind, &lr.GrossKobo, &lr.FeeKobo, &lr.Memo, &lr.CreatedAt) == nil {
				ledger = append(ledger, lr)
			}
		}
		rows.Close()
	}
	var clientName, freelancerName string
	_ = s.db.QueryRow(`SELECT name FROM users WHERE id=?`, c.ClientID).Scan(&clientName)
	_ = s.db.QueryRow(`SELECT name FROM users WHERE id=?`, c.FreelancerID).Scan(&freelancerName)
	writeJSON(w, 200, map[string]any{
		"testMode": false, "contractId": c.ID, "title": c.Title, "status": c.Status,
		"yourRole": role, "clientName": clientName, "freelancerName": freelancerName,
		"amountKobo": c.AmountKobo, "releasedKobo": c.ReleasedKobo,
		"refundedKobo": c.RefundedKobo, "remainingInEscrowKobo": remaining,
		"commissionBps":              c.CommissionBps,
		"commissionOnRemainingKobo":  commissionOnRemaining,
		"freelancerWouldReceiveKobo": remaining - commissionOnRemaining,
		"explanation":                explain, "steps": steps, "nextActions": next,
		"deliveredAt": c.DeliveredAt, "adminReviewAvailableAt": autoReviewAt,
		"resolution": c.Resolution, "createdAt": c.CreatedAt, "updatedAt": c.UpdatedAt,
		"ledger": ledger,
	})
}

// --- 76. savings goals ( tracking only, NO ledger movement) ---

type s2Goal struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	TargetKobo int64   `json:"targetKobo"`
	SavedKobo  int64   `json:"savedKobo"`
	Deadline   string  `json:"deadline"`
	Percent    float64 `json:"percent"`
	Remaining  int64   `json:"remainingKobo"`
	CreatedAt  string  `json:"createdAt"`
	UpdatedAt  string  `json:"updatedAt"`
}

func (g *s2Goal) finish() {
	if g.TargetKobo > 0 {
		g.Percent = float64(g.SavedKobo) * 100 / float64(g.TargetKobo)
		if g.Percent > 100 {
			g.Percent = 100
		}
	}
	g.Remaining = g.TargetKobo - g.SavedKobo
	if g.Remaining < 0 {
		g.Remaining = 0
	}
}

const s2GoalCols = `id,name,target_kobo,saved_kobo,deadline,created_at,updated_at`

func s2ScanGoal(sc interface{ Scan(...any) error }) (s2Goal, error) {
	var g s2Goal
	err := sc.Scan(&g.ID, &g.Name, &g.TargetKobo, &g.SavedKobo, &g.Deadline, &g.CreatedAt, &g.UpdatedAt)
	g.finish()
	return g, err
}

type s2GoalInput struct {
	Name       string `json:"name"`
	Target     string `json:"target"`
	TargetKobo *int64 `json:"targetKobo"`
	Saved      string `json:"saved"`
	SavedKobo  *int64 `json:"savedKobo"`
	Deadline   string `json:"deadline"`
}

func s2ValidateGoal(in *s2GoalInput) (target, saved int64, msg string) {
	name, ok := s2TrimLimit(in.Name, 80)
	if !ok || name == "" {
		return 0, 0, "goal name must be 1-80 characters"
	}
	in.Name = name
	target, err := amountInput{Amount: in.Target, AmountKobo: in.TargetKobo}.kobo()
	if err != nil || target <= 0 || target > priceMaxKobo*10 {
		return 0, 0, "target must be a positive naira amount"
	}
	if in.Saved != "" || in.SavedKobo != nil {
		saved, err = amountInput{Amount: in.Saved, AmountKobo: in.SavedKobo}.kobo()
		if err != nil || saved < 0 {
			return 0, 0, "saved amount is invalid"
		}
	}
	if in.Deadline != "" {
		if _, err := time.Parse("2006-01-02", in.Deadline); err != nil {
			return 0, 0, "deadline must be YYYY-MM-DD"
		}
	}
	return target, saved, ""
}

func (s *Server) s2ListGoals(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT `+s2GoalCols+` FROM s2_savings_goals
		WHERE user_id=? ORDER BY id DESC LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load savings goals")
		return
	}
	defer rows.Close()
	out := []s2Goal{}
	for rows.Next() {
		if g, err := s2ScanGoal(rows); err == nil {
			out = append(out, g)
		}
	}
	writeJSON(w, 200, map[string]any{"goals": out, "testMode": true,
		"note": "Tracking only: goals never move wallet money."})
}

func (s *Server) s2CreateGoal(w http.ResponseWriter, r *http.Request, user *User) {
	var in s2GoalInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	target, saved, msg := s2ValidateGoal(&in)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	res, err := s.db.Exec(`INSERT INTO s2_savings_goals(user_id,name,target_kobo,saved_kobo,deadline)
		VALUES(?,?,?,?,?)`, user.ID, in.Name, target, saved, in.Deadline)
	if err != nil {
		fail(w, 500, "could not create goal")
		return
	}
	id, _ := res.LastInsertId()
	g, _ := s2ScanGoal(s.db.QueryRow(`SELECT `+s2GoalCols+` FROM s2_savings_goals WHERE id=?`, id))
	writeJSON(w, 201, g)
}

func (s *Server) s2UpdateGoal(w http.ResponseWriter, r *http.Request, user *User) {
	var in s2GoalInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	target, saved, msg := s2ValidateGoal(&in)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	res, err := s.db.Exec(`UPDATE s2_savings_goals SET name=?,target_kobo=?,saved_kobo=?,
		deadline=?,updated_at=datetime('now') WHERE id=? AND user_id=?`,
		in.Name, target, saved, in.Deadline, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not update goal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "goal not found")
		return
	}
	g, _ := s2ScanGoal(s.db.QueryRow(`SELECT `+s2GoalCols+` FROM s2_savings_goals WHERE id=?`,
		pathID(r, "id")))
	writeJSON(w, 200, g)
}

func (s *Server) s2DeleteGoal(w http.ResponseWriter, r *http.Request, user *User) {
	res, err := s.db.Exec(`DELETE FROM s2_savings_goals WHERE id=? AND user_id=?`,
		pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not delete goal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "goal not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) s2ContributeGoal(w http.ResponseWriter, r *http.Request, user *User) {
	var in amountInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	amount, err := in.kobo()
	if err != nil || amount <= 0 {
		fail(w, 400, "amount must be a positive naira amount")
		return
	}
	res, err := s.db.Exec(`UPDATE s2_savings_goals
		SET saved_kobo=MAX(0,saved_kobo+?),updated_at=datetime('now')
		WHERE id=? AND user_id=?`, amount, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not update goal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "goal not found")
		return
	}
	g, _ := s2ScanGoal(s.db.QueryRow(`SELECT `+s2GoalCols+` FROM s2_savings_goals WHERE id=?`,
		pathID(r, "id")))
	writeJSON(w, 200, map[string]any{"goal": g, "testMode": true, "ledgerMoved": false})
}

// --- 77. payment request links (simulation) ---
//
// money.go rule: "No direct user-to-user transfers: money moves between
// users only through contracts." That rule is unchanged, so paying a
// request only marks it paid in a simulation — no ledger entry, no
// balance change — and every response says so explicitly.

type s2PaymentRequest struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	Link        string `json:"link"`
	RequesterID int64  `json:"requesterId"`
	Requester   string `json:"requester"`
	PayerID     int64  `json:"payerId"`
	AmountKobo  int64  `json:"amountKobo"`
	Note        string `json:"note"`
	Status      string `json:"status"`
	ExpiresAt   string `json:"expiresAt"`
	PaidBy      int64  `json:"paidBy"`
	PaidAt      string `json:"paidAt"`
	CreatedAt   string `json:"createdAt"`
}

const s2PayReqCols = `pr.id,pr.code,pr.requester_id,u.name,pr.payer_id,pr.amount_kobo,
	pr.note,pr.status,pr.expires_at,pr.paid_by,pr.paid_at,pr.created_at`

func s2ScanPayReq(sc interface{ Scan(...any) error }) (s2PaymentRequest, error) {
	var p s2PaymentRequest
	err := sc.Scan(&p.ID, &p.Code, &p.RequesterID, &p.Requester, &p.PayerID,
		&p.AmountKobo, &p.Note, &p.Status, &p.ExpiresAt, &p.PaidBy, &p.PaidAt, &p.CreatedAt)
	p.Link = "/?paymentRequest=" + p.Code
	return p, err
}

func s2RandomCode() (string, error) {
	raw := make([]byte, 9)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (s *Server) s2CreatePaymentRequest(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		amountInput
		Note       string `json:"note"`
		PayerID    int64  `json:"payerId"`
		ExpiryDays int    `json:"expiryDays"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	amount, err := in.kobo()
	if err != nil || amount < priceMinKobo || amount > priceMaxKobo {
		fail(w, 400, "amount must be between ₦500 and ₦1,000,000 ")
		return
	}
	note, ok := s2TrimLimit(in.Note, 280)
	if !ok {
		fail(w, 400, "note must be 280 characters or fewer")
		return
	}
	if in.PayerID == user.ID {
		fail(w, 400, "you cannot request payment from yourself")
		return
	}
	if in.PayerID != 0 {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id=? AND is_banned=0 AND deactivated_at=''`, in.PayerID).Scan(&n)
		if n == 0 {
			fail(w, 400, "payer not found")
			return
		}
		if s.eitherBlocked(user.ID, in.PayerID) {
			fail(w, 403, "you cannot send a payment request to this member")
			return
		}
	}
	if in.ExpiryDays == 0 {
		in.ExpiryDays = 7
	}
	if in.ExpiryDays < 1 || in.ExpiryDays > 90 {
		fail(w, 400, "expiryDays must be 1-90")
		return
	}
	expires := time.Now().UTC().AddDate(0, 0, in.ExpiryDays).Format("2006-01-02 15:04:05")
	for attempt := 0; attempt < 5; attempt++ {
		code, err := s2RandomCode()
		if err != nil {
			break
		}
		res, err := s.db.Exec(`INSERT INTO s2_payment_requests
			(code,requester_id,payer_id,amount_kobo,note,expires_at) VALUES(?,?,?,?,?,?)`,
			code, user.ID, in.PayerID, amount, note, expires)
		if err != nil {
			continue // code collision: retry with a fresh code
		}
		id, _ := res.LastInsertId()
		p, _ := s2ScanPayReq(s.db.QueryRow(`SELECT `+s2PayReqCols+`
			FROM s2_payment_requests pr JOIN users u ON u.id=pr.requester_id WHERE pr.id=?`, id))
		if in.PayerID != 0 {
			s.notify(in.PayerID, user.ID, "payment_request",
				user.Name+" sent you a payment request", id)
		}
		writeJSON(w, 201, map[string]any{"request": p, "testMode": true,
			"note": ": paying this request is a simulation and moves no wallet money."})
		return
	}
	fail(w, 500, "could not create payment request")
}

func (s *Server) s2ListPaymentRequests(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT `+s2PayReqCols+`
		FROM s2_payment_requests pr JOIN users u ON u.id=pr.requester_id
		WHERE pr.requester_id=? OR pr.payer_id=? ORDER BY pr.id DESC LIMIT 100`,
		user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not load payment requests")
		return
	}
	defer rows.Close()
	out := []s2PaymentRequest{}
	for rows.Next() {
		if p, err := s2ScanPayReq(rows); err == nil {
			out = append(out, p)
		}
	}
	writeJSON(w, 200, map[string]any{"requests": out, "testMode": true})
}

func (s *Server) s2GetPaymentRequest(w http.ResponseWriter, r *http.Request, user *User) {
	p, err := s2ScanPayReq(s.db.QueryRow(`SELECT `+s2PayReqCols+`
		FROM s2_payment_requests pr JOIN users u ON u.id=pr.requester_id WHERE pr.code=?`,
		r.PathValue("code")))
	if err != nil {
		fail(w, 404, "payment request not found")
		return
	}
	// A request addressed to a specific payer is visible only to the two
	// parties; an open link is visible to anyone signed in who has it.
	if p.PayerID != 0 && p.PayerID != user.ID && p.RequesterID != user.ID {
		fail(w, 404, "payment request not found")
		return
	}
	if p.RequesterID != user.ID && s.eitherBlocked(user.ID, p.RequesterID) {
		fail(w, 404, "payment request not found")
		return
	}
	writeJSON(w, 200, map[string]any{"request": p, "testMode": true,
		"note": ": paying is a simulation and moves no wallet money."})
}

func (s *Server) s2PayPaymentRequest(w http.ResponseWriter, r *http.Request, user *User) {
	p, err := s2ScanPayReq(s.db.QueryRow(`SELECT `+s2PayReqCols+`
		FROM s2_payment_requests pr JOIN users u ON u.id=pr.requester_id WHERE pr.code=?`,
		r.PathValue("code")))
	if err != nil {
		fail(w, 404, "payment request not found")
		return
	}
	if p.RequesterID == user.ID {
		fail(w, 400, "you cannot pay your own payment request")
		return
	}
	if p.PayerID != 0 && p.PayerID != user.ID {
		fail(w, 403, "this payment request was addressed to someone else")
		return
	}
	if s.eitherBlocked(user.ID, p.RequesterID) {
		fail(w, 403, "you cannot pay a payment request from this member")
		return
	}
	if p.Status != "pending" {
		fail(w, 409, "this payment request is "+p.Status)
		return
	}
	if p.ExpiresAt != "" && p.ExpiresAt <= time.Now().UTC().Format("2006-01-02 15:04:05") {
		fail(w, 409, "this payment request has expired")
		return
	}
	// Conditional transition: only the first payer wins. Simulation only —
	// deliberately no postLedger call (see file header / money.go rules).
	res, err := s.db.Exec(`UPDATE s2_payment_requests SET status='paid',paid_by=?,
		paid_at=datetime('now') WHERE id=? AND status='pending'`, user.ID, p.ID)
	if err != nil {
		fail(w, 500, "could not mark request paid")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "this payment request was already paid or cancelled")
		return
	}
	s.notify(p.RequesterID, user.ID, "payment_request_paid",
		user.Name+" marked your payment request as paid (simulation)", p.ID)
	writeJSON(w, 200, map[string]any{"ok": true, "status": "paid", "testMode": false,
		"simulated": true, "ledgerMoved": false,
		"note": "Simulation only: no wallet money moved. Real payment happens through a contract escrow."})
}

func (s *Server) s2CancelPaymentRequest(w http.ResponseWriter, r *http.Request, user *User) {
	res, err := s.db.Exec(`UPDATE s2_payment_requests SET status='cancelled'
		WHERE id=? AND requester_id=? AND status='pending'`, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not cancel payment request")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "pending payment request not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 78. invoice generator (data + print-friendly UI) ---

type s2InvoiceItem struct {
	Description string `json:"description"`
	Quantity    int64  `json:"quantity"`
	UnitKobo    int64  `json:"unitKobo"`
	Unit        string `json:"unit,omitempty"` // naira string alternative
	LineKobo    int64  `json:"lineKobo"`
}

type s2Invoice struct {
	ID           int64           `json:"id"`
	Number       string          `json:"number"`
	ClientName   string          `json:"clientName"`
	ClientEmail  string          `json:"clientEmail"`
	Items        []s2InvoiceItem `json:"items"`
	SubtotalKobo int64           `json:"subtotalKobo"`
	TaxBps       int64           `json:"taxBps"`
	TaxKobo      int64           `json:"taxKobo"`
	TotalKobo    int64           `json:"totalKobo"`
	Status       string          `json:"status"`
	DueDate      string          `json:"dueDate"`
	Notes        string          `json:"notes"`
	CreatedAt    string          `json:"createdAt"`
	UpdatedAt    string          `json:"updatedAt"`
	// VerifyURL is the public verification link (txnref.go), filled
	// per-request by decorateInvoice. The raw token never leaves the
	// server except inside that URL.
	VerifyURL   string `json:"verifyUrl,omitempty"`
	VerifyToken string `json:"-"`
}

type s2InvoiceInput struct {
	ClientName  string          `json:"clientName"`
	ClientEmail string          `json:"clientEmail"`
	Items       []s2InvoiceItem `json:"items"`
	TaxBps      int64           `json:"taxBps"`
	Status      string          `json:"status"`
	DueDate     string          `json:"dueDate"`
	Notes       string          `json:"notes"`
}

// s2ValidateInvoice computes totals server-side (integer kobo only) so a
// client can never submit a total that disagrees with its line items.
func s2ValidateInvoice(in *s2InvoiceInput) (subtotal, tax, total int64, itemsJSON, msg string) {
	name, ok := s2TrimLimit(in.ClientName, 120)
	if !ok || name == "" {
		return 0, 0, 0, "", "client name is required (max 120 characters)"
	}
	in.ClientName = name
	in.ClientEmail = strings.TrimSpace(in.ClientEmail)
	if len(in.ClientEmail) > 160 ||
		(in.ClientEmail != "" && !strings.Contains(in.ClientEmail, "@")) {
		return 0, 0, 0, "", "client email looks invalid"
	}
	if len(in.Items) == 0 || len(in.Items) > 50 {
		return 0, 0, 0, "", "an invoice needs 1-50 line items"
	}
	for i := range in.Items {
		item := &in.Items[i]
		desc, ok := s2TrimLimit(item.Description, 200)
		if !ok || desc == "" {
			return 0, 0, 0, "", "every line item needs a description (max 200 characters)"
		}
		item.Description = desc
		if item.Quantity <= 0 || item.Quantity > 10000 {
			return 0, 0, 0, "", "quantity must be 1-10000"
		}
		if item.Unit != "" {
			unit, err := parseNairaToKobo(item.Unit)
			if err != nil {
				return 0, 0, 0, "", "unit price must be a naira amount like 25000 or 25000.50"
			}
			item.UnitKobo = unit
		}
		if item.UnitKobo < 0 || item.UnitKobo > priceMaxKobo {
			return 0, 0, 0, "", "unit price is out of range"
		}
		item.LineKobo = item.Quantity * item.UnitKobo
		subtotal += item.LineKobo
		if subtotal > priceMaxKobo*10 {
			return 0, 0, 0, "", "invoice total is too large"
		}
	}
	if in.TaxBps < 0 || in.TaxBps > 3000 {
		return 0, 0, 0, "", "tax must be 0-30% (taxBps 0-3000)"
	}
	tax = feeFromBps(subtotal, in.TaxBps)
	total = subtotal + tax
	if in.Status == "" {
		in.Status = "draft"
	}
	if in.Status != "draft" && in.Status != "sent" && in.Status != "paid" {
		return 0, 0, 0, "", "status must be draft, sent, or paid"
	}
	if in.DueDate != "" {
		if _, err := time.Parse("2006-01-02", in.DueDate); err != nil {
			return 0, 0, 0, "", "dueDate must be YYYY-MM-DD"
		}
	}
	if notes, ok := s2TrimLimit(in.Notes, 1000); ok {
		in.Notes = notes
	} else {
		return 0, 0, 0, "", "notes must be 1000 characters or fewer"
	}
	raw, err := json.Marshal(in.Items)
	if err != nil {
		return 0, 0, 0, "", "could not encode line items"
	}
	return subtotal, tax, total, string(raw), ""
}

const s2InvoiceCols = `id,number,client_name,client_email,items_json,subtotal_kobo,
	tax_bps,tax_kobo,total_kobo,status,due_date,notes,created_at,updated_at,verify_token`

func s2ScanInvoice(sc interface{ Scan(...any) error }) (s2Invoice, error) {
	var inv s2Invoice
	var itemsJSON string
	err := sc.Scan(&inv.ID, &inv.Number, &inv.ClientName, &inv.ClientEmail, &itemsJSON,
		&inv.SubtotalKobo, &inv.TaxBps, &inv.TaxKobo, &inv.TotalKobo, &inv.Status,
		&inv.DueDate, &inv.Notes, &inv.CreatedAt, &inv.UpdatedAt, &inv.VerifyToken)
	inv.Items = []s2InvoiceItem{}
	_ = json.Unmarshal([]byte(itemsJSON), &inv.Items)
	return inv, err
}

func (s *Server) s2ListInvoices(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT `+s2InvoiceCols+` FROM s2_invoices
		WHERE user_id=? ORDER BY id DESC LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load invoices")
		return
	}
	defer rows.Close()
	out := []s2Invoice{}
	for rows.Next() {
		if inv, err := s2ScanInvoice(rows); err == nil {
			out = append(out, inv)
		}
	}
	rows.Close() // before decorateInvoice, which may write a lazy token
	for i := range out {
		s.decorateInvoice(r, &out[i])
	}
	writeJSON(w, 200, map[string]any{"invoices": out, "testMode": false,
		"note": "Invoices are documents only; they do not move wallet money."})
}

func (s *Server) s2CreateInvoice(w http.ResponseWriter, r *http.Request, user *User) {
	var in s2InvoiceInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	subtotal, tax, total, itemsJSON, msg := s2ValidateInvoice(&in)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	var id int64
	for attempt := 0; ; attempt++ {
		verifyToken, err := newInvoiceVerifyToken()
		if err != nil {
			fail(w, 500, "could not create invoice")
			return
		}
		res, err := s.db.Exec(`INSERT INTO s2_invoices(user_id,client_name,client_email,items_json,
			subtotal_kobo,tax_bps,tax_kobo,total_kobo,status,due_date,notes,verify_token)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, user.ID, in.ClientName, in.ClientEmail, itemsJSON,
			subtotal, in.TaxBps, tax, total, in.Status, in.DueDate, in.Notes, verifyToken)
		if err == nil {
			id, _ = res.LastInsertId()
			break
		}
		if isUniqueViolation(err, "s2_invoices.verify_token") && attempt < 8 {
			continue
		}
		fail(w, 500, "could not create invoice")
		return
	}
	number := fmt.Sprintf("KC-INV-%s-%d", time.Now().UTC().Format("20060102"), id)
	_, _ = s.db.Exec(`UPDATE s2_invoices SET number=? WHERE id=?`, number, id)
	inv, _ := s2ScanInvoice(s.db.QueryRow(`SELECT `+s2InvoiceCols+` FROM s2_invoices WHERE id=?`, id))
	s.decorateInvoice(r, &inv)
	writeJSON(w, 201, inv)
}

func (s *Server) s2GetInvoice(w http.ResponseWriter, r *http.Request, user *User) {
	inv, err := s2ScanInvoice(s.db.QueryRow(`SELECT `+s2InvoiceCols+
		` FROM s2_invoices WHERE id=? AND user_id=?`, pathID(r, "id"), user.ID))
	if err != nil {
		fail(w, 404, "invoice not found")
		return
	}
	s.decorateInvoice(r, &inv)
	writeJSON(w, 200, inv)
}

func (s *Server) s2UpdateInvoice(w http.ResponseWriter, r *http.Request, user *User) {
	var in s2InvoiceInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	subtotal, tax, total, itemsJSON, msg := s2ValidateInvoice(&in)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	res, err := s.db.Exec(`UPDATE s2_invoices SET client_name=?,client_email=?,items_json=?,
		subtotal_kobo=?,tax_bps=?,tax_kobo=?,total_kobo=?,status=?,due_date=?,notes=?,
		updated_at=datetime('now') WHERE id=? AND user_id=?`,
		in.ClientName, in.ClientEmail, itemsJSON, subtotal, in.TaxBps, tax, total,
		in.Status, in.DueDate, in.Notes, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not update invoice")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "invoice not found")
		return
	}
	inv, _ := s2ScanInvoice(s.db.QueryRow(`SELECT `+s2InvoiceCols+` FROM s2_invoices WHERE id=?`,
		pathID(r, "id")))
	s.decorateInvoice(r, &inv)
	writeJSON(w, 200, inv)
}

func (s *Server) s2DeleteInvoice(w http.ResponseWriter, r *http.Request, user *User) {
	res, err := s.db.Exec(`DELETE FROM s2_invoices WHERE id=? AND user_id=?`,
		pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not delete invoice")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "invoice not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 79. trust score breakdown ---
//
// Transparent, additive 0-100 score. Every component reports its points,
// maximum and the raw facts behind it, so the number is explainable and
// never presented as a guarantee:
//   account age   0-20  (1 point per ~18 days, capped at a year)
//   verification  0-20  (email verified 10 + identity verified 10)
//   ratings       0-25  (average stars scaled, weighted by review count)
//   completed     0-25  (completed/resolved contracts, capped at 10)
//   reports       0-10  (starts at 10, -2 per report against the user;
//                        if no reports table exists yet this is flagged
//                        as unavailable rather than silently assumed)

func (s *Server) s2ReportsAgainst(userID int64) (int, bool) {
	// Batch A (reports) may land separately with an unknown schema, so
	// probe candidate tables/columns instead of hard-coding one.
	for _, table := range []string{"reports", "user_reports", "content_reports"} {
		cols := map[string]bool{}
		rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			continue
		}
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var dflt sql.NullString
			if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil {
				cols[name] = true
			}
		}
		rows.Close()
		if len(cols) == 0 {
			continue
		}
		for _, col := range []string{"target_user_id", "reported_user_id", "subject_user_id"} {
			if cols[col] {
				// Dismissed reports were reviewed and not upheld, so
				// they must not deduct trust points.
				where := col + "=?"
				if cols["status"] {
					where += " AND status<>'dismissed'"
				}
				var n int
				if err := s.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE `+where,
					userID).Scan(&n); err == nil {
					return n, true
				}
			}
		}
		// A reports table exists but we cannot tell who was reported.
		return 0, false
	}
	return 0, false
}

func (s *Server) s2TrustScore(userID int64) (map[string]any, bool) {
	var name, username, createdAt string
	var emailVerified, isBanned int
	err := s.db.QueryRow(`SELECT name,username,created_at,email_verified,is_banned
		FROM users WHERE id=?`, userID).
		Scan(&name, &username, &createdAt, &emailVerified, &isBanned)
	if err != nil {
		return nil, false
	}
	ageDays := 0
	if t, err := time.Parse("2006-01-02 15:04:05", createdAt); err == nil {
		ageDays = int(time.Since(t).Hours() / 24)
		if ageDays < 0 {
			ageDays = 0
		}
	}
	agePoints := ageDays * 20 / 365
	if agePoints > 20 {
		agePoints = 20
	}
	identityVerified := 0
	_ = s.db.QueryRow(`SELECT COALESCE(identity_verified,0) FROM freelancer_profiles
		WHERE user_id=?`, userID).Scan(&identityVerified)
	verifyPoints := 0
	if emailVerified == 1 {
		verifyPoints += 10
	}
	if identityVerified == 1 {
		verifyPoints += 10
	}
	var avgStars float64
	var reviewCount int
	_ = s.db.QueryRow(`SELECT COALESCE(AVG(stars),0),COUNT(*) FROM contract_reviews
		WHERE reviewee_id=?`, userID).Scan(&avgStars, &reviewCount)
	ratingPoints := 0
	if reviewCount > 0 {
		weight := float64(reviewCount)
		if weight > 5 {
			weight = 5
		}
		ratingPoints = int(avgStars / 5 * 25 * weight / 5)
	}
	var completed int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM contracts
		WHERE (client_id=? OR freelancer_id=?) AND status IN ('completed','resolved')`,
		userID, userID).Scan(&completed)
	completedPoints := completed * 25 / 10
	if completedPoints > 25 {
		completedPoints = 25
	}
	reports, reportsKnown := s.s2ReportsAgainst(userID)
	reportPoints := 10 - 2*reports
	if reportPoints < 0 {
		reportPoints = 0
	}
	score := agePoints + verifyPoints + ratingPoints + completedPoints + reportPoints
	if isBanned == 1 {
		score = 0
	}
	level := "new"
	switch {
	case score >= 80:
		level = "high"
	case score >= 55:
		level = "good"
	case score >= 30:
		level = "building"
	}
	return map[string]any{
		"userId": userID, "name": name, "username": username,
		"score": score, "maxScore": 100, "level": level, "isBanned": isBanned == 1,
		"components": []map[string]any{
			{"key": "accountAge", "label": "Account age", "points": agePoints, "max": 20,
				"detail": fmt.Sprintf("%d days on KudiCircle", ageDays)},
			{"key": "verification", "label": "Verification", "points": verifyPoints, "max": 20,
				"detail": fmt.Sprintf("email verified: %v, identity verified: %v",
					emailVerified == 1, identityVerified == 1)},
			{"key": "ratings", "label": "Ratings", "points": ratingPoints, "max": 25,
				"detail": fmt.Sprintf("%.1f average stars from %d review(s)", avgStars, reviewCount)},
			{"key": "completed", "label": "Completed contracts", "points": completedPoints, "max": 25,
				"detail": fmt.Sprintf("%d completed/resolved contract(s)", completed)},
			{"key": "reports", "label": "Reports", "points": reportPoints, "max": 10,
				"available": reportsKnown,
				"detail": func() string {
					if !reportsKnown {
						return "report history is not available yet, so no points were deducted"
					}
					return fmt.Sprintf("%d report(s) against this user", reports)
				}()},
		},
		"facts": map[string]any{
			"accountAgeDays": ageDays, "emailVerified": emailVerified == 1,
			"identityVerified": identityVerified == 1, "averageStars": avgStars,
			"reviewCount": reviewCount, "completedContracts": completed,
			"reportsAgainst": reports, "reportsAvailable": reportsKnown,
		},
		"note": "A transparency aid, not a guarantee. Always keep payment in escrow.",
	}, true
}

func (s *Server) s2MyTrustScore(w http.ResponseWriter, r *http.Request, user *User) {
	out, ok := s.s2TrustScore(user.ID)
	if !ok {
		fail(w, 404, "user not found")
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) s2UserTrustScore(w http.ResponseWriter, r *http.Request, user *User) {
	out, ok := s.s2TrustScore(pathID(r, "id"))
	if !ok {
		fail(w, 404, "user not found")
		return
	}
	writeJSON(w, 200, out)
}

// --- 80. scam-pattern detector ---

type s2ScamWarning struct {
	Code     string `json:"code"`
	Severity string `json:"severity"` // high|medium|low
	Message  string `json:"message"`
}

var (
	s2URLRe     = regexp.MustCompile(`(?i)\b(?:https?://|www\.)[^\s<>"']+`)
	s2ShortRe   = regexp.MustCompile(`(?i)\b(?:bit\.ly|tinyurl\.com|t\.me|wa\.me|rb\.gy|cutt\.ly|shorturl\.at)/[^\s<>"']*`)
	s2PhoneRe   = regexp.MustCompile(`(?:\+?234[\s-]?|0)[789][01]\d[\s-]?\d{3}[\s-]?\d{4}\b`)
	s2EmailRe   = regexp.MustCompile(`(?i)\b[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}\b`)
	s2OffPlatRe = regexp.MustCompile(`(?i)\b(?:pay|paid|payment|transfer|send money|deposit)\b[^.\n]{0,60}\b(?:outside|off[- ]?platform|direct(?:ly)?|bank transfer|my account|personal account)\b|\b(?:outside|off[- ]?platform|avoid (?:the )?(?:platform )?fees?|skip (?:the )?escrow|no escrow|without escrow)\b`)
	s2GiftRe    = regexp.MustCompile(`(?i)\b(?:gift ?cards?|itunes|steam card|amazon card|google play card|recharge cards?|airtime (?:as|for) payment|pay (?:with|in) (?:airtime|recharge))\b`)
	s2FeeRe     = regexp.MustCompile(`(?i)\b(?:activation fee|registration fee|unlock fee|processing fee|training fee|equipment fee|onboarding fee|pay (?:first )?to (?:start|begin|unlock|activate)|refundable (?:deposit|fee) (?:before|first)|security deposit before)\b`)
	s2CryptoRe  = regexp.MustCompile(`(?i)\b(?:bitcoin|btc|usdt|crypto(?:currency)?|western union|moneygram|cash ?app|gift ?card)\b[^.\n]{0,40}\b(?:pay|payment|send|transfer)\b|\b(?:pay|send|transfer)\b[^.\n]{0,40}\b(?:bitcoin|btc|usdt|crypto|western union|moneygram|cash ?app)\b`)
	s2CredRe    = regexp.MustCompile(`(?i)\b(?:send|share|give|provide|confirm)\b[^.\n]{0,40}\b(?:otp|one[- ]time (?:code|password)|password|pin|bvn|nin|card (?:number|details)|bank (?:login|password))\b`)
	s2ChatRe    = regexp.MustCompile(`(?i)\b(?:whatsapp|telegram|signal app|chat (?:me )?on|message me on|call me on|text me on)\b`)
	s2UrgencyRe = regexp.MustCompile(`(?i)\b(?:act now|pay now|offer expires|limited slots?|only \d+ slots? left|don't tell|do not tell|keep (?:this|it) secret|hurry (?:up )?and pay)\b`)
)

// s2ScanScamText is a pure, deterministic pattern scan. It never echoes
// the matched phone number/email/link back, only the category.
func s2ScanScamText(text string) (warnings []s2ScamWarning, score int, level string) {
	add := func(code, severity, message string, points int) {
		warnings = append(warnings, s2ScamWarning{code, severity, message})
		score += points
	}
	if s2CredRe.MatchString(text) {
		add("credential_request", "high",
			"Asks for an OTP, password, PIN, BVN or NIN. Never share these — KudiCircle staff will never ask.", 40)
	}
	if s2FeeRe.MatchString(text) {
		add("activation_fee", "high",
			"Asks you to pay a fee before work starts (activation/registration/training/equipment). Legitimate clients fund escrow instead.", 35)
	}
	if s2GiftRe.MatchString(text) {
		add("gift_card_payment", "high",
			"Mentions gift cards, recharge cards or airtime as payment — a classic scam pattern.", 35)
	}
	if s2OffPlatRe.MatchString(text) {
		add("off_platform_payment", "high",
			"Pushes payment outside KudiCircle escrow. Off-platform payment removes your protection if anything goes wrong.", 30)
	}
	if s2CryptoRe.MatchString(text) {
		add("untraceable_payment", "medium",
			"Suggests crypto or money-transfer services, which are hard to reverse or dispute.", 20)
	}
	if s2ShortRe.MatchString(text) {
		add("shortened_link", "medium",
			"Contains a shortened or chat-app link that hides where it really goes. Check before opening.", 15)
	} else if s2URLRe.MatchString(text) {
		add("external_link", "low",
			"Contains an external link. Make sure it is really needed and never enter your password there.", 8)
	}
	if s2ChatRe.MatchString(text) {
		add("off_platform_chat", "medium",
			"Tries to move the conversation to WhatsApp/Telegram/another app, where KudiCircle cannot help if there is a dispute.", 18)
	}
	if s2PhoneRe.MatchString(text) {
		add("phone_number", "low",
			"Contains a phone number. Sharing contact details early is a common step toward off-platform scams.", 8)
	}
	if s2EmailRe.MatchString(text) {
		add("email_address", "low",
			"Contains an email address. Keep early communication on KudiCircle.", 5)
	}
	if s2UrgencyRe.MatchString(text) {
		add("urgency_or_secrecy", "medium",
			"Uses urgency or secrecy pressure ('pay now', 'don't tell anyone'). Slow down and verify.", 12)
	}
	if warnings == nil {
		warnings = []s2ScamWarning{}
	}
	sort.SliceStable(warnings, func(i, j int) bool {
		rank := map[string]int{"high": 0, "medium": 1, "low": 2}
		return rank[warnings[i].Severity] < rank[warnings[j].Severity]
	})
	if score > 100 {
		score = 100
	}
	hasHigh := false
	for _, w := range warnings {
		if w.Severity == "high" {
			hasHigh = true
		}
	}
	switch {
	case hasHigh || score >= 50:
		level = "high"
	case score >= 25:
		level = "medium"
	case score > 0:
		level = "low"
	default:
		level = "none"
	}
	return warnings, score, level
}

func (s *Server) s2ScamScan(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if strings.TrimSpace(in.Text) == "" || len(in.Text) > 5000 {
		fail(w, 400, "text must be 1-5000 characters")
		return
	}
	warnings, score, level := s2ScanScamText(in.Text)
	writeJSON(w, 200, map[string]any{
		"riskLevel": level, "riskScore": score, "warnings": warnings,
		"advice": "Keep communication and payment inside KudiCircle escrow. " +
			"Never pay an activation fee, buy gift cards for a client, or share an OTP/BVN/NIN.",
	})
}
