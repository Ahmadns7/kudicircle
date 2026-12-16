package app

// Toolbox extras (docs/features-100-more.md): private notes, a task
// list and a reading list, plus an own-data summary for the Toolbox
// page. Everything here is strictly private to the signed-in user:
// every query is scoped by user_id, and another user's row id is a
// plain 404 (no existence leak). Writes get the same origin check +
// per-user rate limit as the fun/money routes. Saved links are stored
// as text only — the server never fetches them (no SSRF surface) —
// and only http/https URLs without embedded credentials are accepted.
// No money tables are touched; money stays test-mode elsewhere.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	extrasMaxNotes = 200
	extrasMaxTasks = 300
	extrasMaxLinks = 300
)

func (s *Server) migrateExtras() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS kc_notes(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  pinned INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_kc_notes_user ON kc_notes(user_id, pinned, updated_at);
CREATE TABLE IF NOT EXISTS kc_tasks(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  due TEXT NOT NULL DEFAULT '',
  priority TEXT NOT NULL DEFAULT 'normal',
  done INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_kc_tasks_user ON kc_tasks(user_id, done, due);
CREATE TABLE IF NOT EXISTS kc_links(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  url TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  tag TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_kc_links_user ON kc_links(user_id, created_at);`)
	return err
}

func (s *Server) registerExtrasRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/extras/summary", s.requireAuth(s.extrasSummary))
	mux.HandleFunc("GET /api/extras/notes", s.requireAuth(s.listNotes))
	mux.HandleFunc("POST /api/extras/notes", s.requireAuth(s.createNote))
	mux.HandleFunc("PATCH /api/extras/notes/{id}", s.requireAuth(s.updateNote))
	mux.HandleFunc("DELETE /api/extras/notes/{id}", s.requireAuth(s.deleteNote))
	mux.HandleFunc("GET /api/extras/tasks", s.requireAuth(s.listTasks))
	mux.HandleFunc("POST /api/extras/tasks", s.requireAuth(s.createTask))
	mux.HandleFunc("POST /api/extras/tasks/clear-done", s.requireAuth(s.clearDoneTasks))
	mux.HandleFunc("PATCH /api/extras/tasks/{id}", s.requireAuth(s.updateTask))
	mux.HandleFunc("DELETE /api/extras/tasks/{id}", s.requireAuth(s.deleteTask))
	mux.HandleFunc("GET /api/extras/links", s.requireAuth(s.listLinks))
	mux.HandleFunc("POST /api/extras/links", s.requireAuth(s.createLink))
	mux.HandleFunc("PATCH /api/extras/links/{id}", s.requireAuth(s.updateLink))
	mux.HandleFunc("DELETE /api/extras/links/{id}", s.requireAuth(s.deleteLink))
}

// extrasGuard: CSRF origin check + per-user rate limit for writes.
func (s *Server) extrasGuard(w http.ResponseWriter, r *http.Request, user *User, route string) bool {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return false
	}
	if !s.rateLimitMoney(user.ID, "extras:"+route) {
		fail(w, 429, "too many requests, slow down")
		return false
	}
	return true
}

func extrasID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func extrasCount(s *Server, table string, userID int64) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE user_id=?`, userID).Scan(&n)
	return n
}

// --- summary: own counts only, for the Toolbox header ---

func (s *Server) extrasSummary(w http.ResponseWriter, r *http.Request, user *User) {
	count := func(query string, args ...any) int {
		var n int
		_ = s.db.QueryRow(query, args...).Scan(&n)
		return n
	}
	today := watToday(time.Now())
	writeJSON(w, 200, map[string]any{
		"notes":           count(`SELECT COUNT(*) FROM kc_notes WHERE user_id=?`, user.ID),
		"openTasks":       count(`SELECT COUNT(*) FROM kc_tasks WHERE user_id=? AND done=0`, user.ID),
		"overdueTasks":    count(`SELECT COUNT(*) FROM kc_tasks WHERE user_id=? AND done=0 AND due<>'' AND due<?`, user.ID, today),
		"links":           count(`SELECT COUNT(*) FROM kc_links WHERE user_id=?`, user.ID),
		"savedPosts":      count(`SELECT COUNT(*) FROM saved_posts WHERE user_id=?`, user.ID),
		"groupsJoined":    count(`SELECT COUNT(*) FROM group_members WHERE user_id=?`, user.ID),
		"unreadNotifs":    count(`SELECT COUNT(*) FROM notifications WHERE user_id=? AND is_read=0`, user.ID),
		"activeContracts": count(`SELECT COUNT(*) FROM contracts WHERE (client_id=? OR freelancer_id=?) AND status IN ('pending','in_progress','delivered','disputed')`, user.ID, user.ID),
		"kudiPoints":      count(`SELECT COALESCE(SUM(points),0) FROM kudi_points_ledger WHERE user_id=?`, user.ID),
	})
}

// --- notes ---

type kcNote struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Pinned    bool   `json:"pinned"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

func scanNote(sc interface{ Scan(...any) error }) (kcNote, error) {
	var n kcNote
	var pinned int
	err := sc.Scan(&n.ID, &n.Title, &n.Body, &pinned, &n.CreatedAt, &n.UpdatedAt)
	n.Pinned = pinned == 1
	return n, err
}

const noteCols = `id,title,body,pinned,created_at,updated_at`

func (s *Server) listNotes(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) > 100 {
		fail(w, 400, "search is too long")
		return
	}
	rows, err := s.db.Query(`SELECT `+noteCols+` FROM kc_notes WHERE user_id=?
		AND (?='' OR title LIKE '%'||?||'%' OR body LIKE '%'||?||'%')
		ORDER BY pinned DESC, updated_at DESC, id DESC LIMIT ?`,
		user.ID, q, q, q, extrasMaxNotes)
	if err != nil {
		fail(w, 500, "could not load notes")
		return
	}
	defer rows.Close()
	notes := []kcNote{}
	for rows.Next() {
		if n, err := scanNote(rows); err == nil {
			notes = append(notes, n)
		}
	}
	writeJSON(w, 200, notes)
}

func validNote(title, body string) string {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return "write something first"
	}
	if utf8.RuneCountInString(title) > 120 {
		return "title is too long (120 characters max)"
	}
	if utf8.RuneCountInString(body) > 10000 {
		return "note is too long (10,000 characters max)"
	}
	return ""
}

func (s *Server) createNote(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "notes") {
		return
	}
	var in struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Pinned bool   `json:"pinned"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if msg := validNote(in.Title, in.Body); msg != "" {
		fail(w, 400, msg)
		return
	}
	if extrasCount(s, "kc_notes", user.ID) >= extrasMaxNotes {
		fail(w, 400, "note limit reached — delete some notes first")
		return
	}
	pinned := 0
	if in.Pinned {
		pinned = 1
	}
	res, err := s.db.Exec(`INSERT INTO kc_notes(user_id,title,body,pinned) VALUES(?,?,?,?)`,
		user.ID, in.Title, in.Body, pinned)
	if err != nil {
		fail(w, 500, "could not save note")
		return
	}
	id, _ := res.LastInsertId()
	n, err := scanNote(s.db.QueryRow(`SELECT `+noteCols+` FROM kc_notes WHERE id=? AND user_id=?`, id, user.ID))
	if err != nil {
		fail(w, 500, "could not save note")
		return
	}
	writeJSON(w, 201, n)
}

func (s *Server) updateNote(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "notes") {
		return
	}
	var in struct {
		Title  *string `json:"title"`
		Body   *string `json:"body"`
		Pinned *bool   `json:"pinned"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	cur, err := scanNote(s.db.QueryRow(`SELECT `+noteCols+` FROM kc_notes WHERE id=? AND user_id=?`, extrasID(r), user.ID))
	if err != nil {
		fail(w, 404, "note not found")
		return
	}
	if in.Title != nil {
		cur.Title = strings.TrimSpace(*in.Title)
	}
	if in.Body != nil {
		cur.Body = *in.Body
	}
	if in.Pinned != nil {
		cur.Pinned = *in.Pinned
	}
	if msg := validNote(cur.Title, cur.Body); msg != "" {
		fail(w, 400, msg)
		return
	}
	pinned := 0
	if cur.Pinned {
		pinned = 1
	}
	if _, err := s.db.Exec(`UPDATE kc_notes SET title=?,body=?,pinned=?,updated_at=datetime('now')
		WHERE id=? AND user_id=?`, cur.Title, cur.Body, pinned, cur.ID, user.ID); err != nil {
		fail(w, 500, "could not update note")
		return
	}
	n, _ := scanNote(s.db.QueryRow(`SELECT `+noteCols+` FROM kc_notes WHERE id=? AND user_id=?`, cur.ID, user.ID))
	writeJSON(w, 200, n)
}

func (s *Server) deleteNote(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "notes") {
		return
	}
	res, err := s.db.Exec(`DELETE FROM kc_notes WHERE id=? AND user_id=?`, extrasID(r), user.ID)
	if err != nil {
		fail(w, 500, "could not delete note")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "note not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- tasks ---

type kcTask struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Due       string `json:"due"`
	Priority  string `json:"priority"`
	Done      bool   `json:"done"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

const taskCols = `id,title,due,priority,done,created_at,updated_at`

func scanTask(sc interface{ Scan(...any) error }) (kcTask, error) {
	var t kcTask
	var done int
	err := sc.Scan(&t.ID, &t.Title, &t.Due, &t.Priority, &done, &t.CreatedAt, &t.UpdatedAt)
	t.Done = done == 1
	return t, err
}

func validTask(title, due, priority string) string {
	if strings.TrimSpace(title) == "" {
		return "give the task a title"
	}
	if utf8.RuneCountInString(title) > 200 {
		return "task title is too long (200 characters max)"
	}
	if due != "" {
		if _, err := time.Parse("2006-01-02", due); err != nil {
			return "due date must be YYYY-MM-DD"
		}
	}
	switch priority {
	case "low", "normal", "high":
	default:
		return "priority must be low, normal or high"
	}
	return ""
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM kc_tasks WHERE user_id=?
		ORDER BY done ASC, CASE WHEN due='' THEN 1 ELSE 0 END, due ASC,
		CASE priority WHEN 'high' THEN 0 WHEN 'normal' THEN 1 ELSE 2 END, id DESC
		LIMIT ?`, user.ID, extrasMaxTasks)
	if err != nil {
		fail(w, 500, "could not load tasks")
		return
	}
	defer rows.Close()
	tasks := []kcTask{}
	for rows.Next() {
		if t, err := scanTask(rows); err == nil {
			tasks = append(tasks, t)
		}
	}
	writeJSON(w, 200, tasks)
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "tasks") {
		return
	}
	var in struct {
		Title    string `json:"title"`
		Due      string `json:"due"`
		Priority string `json:"priority"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Priority == "" {
		in.Priority = "normal"
	}
	if msg := validTask(in.Title, in.Due, in.Priority); msg != "" {
		fail(w, 400, msg)
		return
	}
	if extrasCount(s, "kc_tasks", user.ID) >= extrasMaxTasks {
		fail(w, 400, "task limit reached — clear some tasks first")
		return
	}
	res, err := s.db.Exec(`INSERT INTO kc_tasks(user_id,title,due,priority) VALUES(?,?,?,?)`,
		user.ID, in.Title, in.Due, in.Priority)
	if err != nil {
		fail(w, 500, "could not save task")
		return
	}
	id, _ := res.LastInsertId()
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM kc_tasks WHERE id=? AND user_id=?`, id, user.ID))
	if err != nil {
		fail(w, 500, "could not save task")
		return
	}
	writeJSON(w, 201, t)
}

func (s *Server) updateTask(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "tasks") {
		return
	}
	var in struct {
		Title    *string `json:"title"`
		Due      *string `json:"due"`
		Priority *string `json:"priority"`
		Done     *bool   `json:"done"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	cur, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM kc_tasks WHERE id=? AND user_id=?`, extrasID(r), user.ID))
	if err != nil {
		fail(w, 404, "task not found")
		return
	}
	if in.Title != nil {
		cur.Title = strings.TrimSpace(*in.Title)
	}
	if in.Due != nil {
		cur.Due = *in.Due
	}
	if in.Priority != nil {
		cur.Priority = *in.Priority
	}
	if in.Done != nil {
		cur.Done = *in.Done
	}
	if msg := validTask(cur.Title, cur.Due, cur.Priority); msg != "" {
		fail(w, 400, msg)
		return
	}
	done := 0
	if cur.Done {
		done = 1
	}
	if _, err := s.db.Exec(`UPDATE kc_tasks SET title=?,due=?,priority=?,done=?,updated_at=datetime('now')
		WHERE id=? AND user_id=?`, cur.Title, cur.Due, cur.Priority, done, cur.ID, user.ID); err != nil {
		fail(w, 500, "could not update task")
		return
	}
	t, _ := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM kc_tasks WHERE id=? AND user_id=?`, cur.ID, user.ID))
	writeJSON(w, 200, t)
}

func (s *Server) deleteTask(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "tasks") {
		return
	}
	res, err := s.db.Exec(`DELETE FROM kc_tasks WHERE id=? AND user_id=?`, extrasID(r), user.ID)
	if err != nil {
		fail(w, 500, "could not delete task")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "task not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) clearDoneTasks(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "tasks") {
		return
	}
	res, err := s.db.Exec(`DELETE FROM kc_tasks WHERE user_id=? AND done=1`, user.ID)
	if err != nil {
		fail(w, 500, "could not clear tasks")
		return
	}
	n, _ := res.RowsAffected()
	writeJSON(w, 200, map[string]any{"ok": true, "cleared": n})
}

// --- reading-list links (stored as text; never fetched) ---

type kcLink struct {
	ID        int64  `json:"id"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	Tag       string `json:"tag"`
	CreatedAt string `json:"createdAt"`
}

const linkCols = `id,url,title,tag,created_at`

func scanLink(sc interface{ Scan(...any) error }) (kcLink, error) {
	var l kcLink
	err := sc.Scan(&l.ID, &l.URL, &l.Title, &l.Tag, &l.CreatedAt)
	return l, err
}

// validLinkURL accepts only absolute http/https URLs with a host and
// no embedded credentials (user:pass@), so a saved link can never be
// a javascript:/data: payload or a credential-phishing lookalike.
func validLinkURL(raw string) string {
	if utf8.RuneCountInString(raw) > 2048 {
		return "link is too long"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "link must start with http:// or https://"
	}
	if u.User != nil {
		return "links with embedded passwords are not allowed"
	}
	return ""
}

func validLink(rawURL, title, tag string) string {
	if msg := validLinkURL(rawURL); msg != "" {
		return msg
	}
	if utf8.RuneCountInString(title) > 160 {
		return "title is too long (160 characters max)"
	}
	if utf8.RuneCountInString(tag) > 40 {
		return "tag is too long (40 characters max)"
	}
	return ""
}

func (s *Server) listLinks(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT `+linkCols+` FROM kc_links WHERE user_id=?
		ORDER BY id DESC LIMIT ?`, user.ID, extrasMaxLinks)
	if err != nil {
		fail(w, 500, "could not load links")
		return
	}
	defer rows.Close()
	links := []kcLink{}
	for rows.Next() {
		if l, err := scanLink(rows); err == nil {
			links = append(links, l)
		}
	}
	writeJSON(w, 200, links)
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "links") {
		return
	}
	var in struct {
		URL   string `json:"url"`
		Title string `json:"title"`
		Tag   string `json:"tag"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.URL = strings.TrimSpace(in.URL)
	in.Title = strings.TrimSpace(in.Title)
	in.Tag = strings.TrimSpace(in.Tag)
	if msg := validLink(in.URL, in.Title, in.Tag); msg != "" {
		fail(w, 400, msg)
		return
	}
	if extrasCount(s, "kc_links", user.ID) >= extrasMaxLinks {
		fail(w, 400, "reading-list limit reached — delete some links first")
		return
	}
	res, err := s.db.Exec(`INSERT INTO kc_links(user_id,url,title,tag) VALUES(?,?,?,?)`,
		user.ID, in.URL, in.Title, in.Tag)
	if err != nil {
		fail(w, 500, "could not save link")
		return
	}
	id, _ := res.LastInsertId()
	l, err := scanLink(s.db.QueryRow(`SELECT `+linkCols+` FROM kc_links WHERE id=? AND user_id=?`, id, user.ID))
	if err != nil {
		fail(w, 500, "could not save link")
		return
	}
	writeJSON(w, 201, l)
}

func (s *Server) updateLink(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "links") {
		return
	}
	var in struct {
		URL   *string `json:"url"`
		Title *string `json:"title"`
		Tag   *string `json:"tag"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	cur, err := scanLink(s.db.QueryRow(`SELECT `+linkCols+` FROM kc_links WHERE id=? AND user_id=?`, extrasID(r), user.ID))
	if err != nil {
		fail(w, 404, "link not found")
		return
	}
	if in.URL != nil {
		cur.URL = strings.TrimSpace(*in.URL)
	}
	if in.Title != nil {
		cur.Title = strings.TrimSpace(*in.Title)
	}
	if in.Tag != nil {
		cur.Tag = strings.TrimSpace(*in.Tag)
	}
	if msg := validLink(cur.URL, cur.Title, cur.Tag); msg != "" {
		fail(w, 400, msg)
		return
	}
	if _, err := s.db.Exec(`UPDATE kc_links SET url=?,title=?,tag=? WHERE id=? AND user_id=?`,
		cur.URL, cur.Title, cur.Tag, cur.ID, user.ID); err != nil {
		fail(w, 500, "could not update link")
		return
	}
	l, _ := scanLink(s.db.QueryRow(`SELECT `+linkCols+` FROM kc_links WHERE id=? AND user_id=?`, cur.ID, user.ID))
	writeJSON(w, 200, l)
}

func (s *Server) deleteLink(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.extrasGuard(w, r, user, "links") {
		return
	}
	res, err := s.db.Exec(`DELETE FROM kc_links WHERE id=? AND user_id=?`, extrasID(r), user.ID)
	if err != nil {
		fail(w, 500, "could not delete link")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "link not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
