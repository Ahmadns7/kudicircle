package app

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/crypto/bcrypt"
)

type Server struct {
	db         *sql.DB
	webDir     string
	secure     bool
	demoMode   bool
}

type User struct {
	ID       int64  `json:"id"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Bio      string `json:"bio"`
	Location string `json:"location"`
}

type Post struct {
	ID        int64  `json:"id"`
	AuthorID  int64  `json:"authorId"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	Likes     int    `json:"likes"`
	Liked     bool   `json:"liked"`
	Comments  int    `json:"comments"`
}

type Comment struct {
	ID        int64  `json:"id"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

type Message struct {
	ID        int64  `json:"id"`
	FromID    int64  `json:"fromId"`
	ToID      int64  `json:"toId"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

func New() (*Server, error) {
	dataDir := env("DATA_DIR", "./data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", filepath.Join(dataDir, "circle.db")+"?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Server{
		db:       db,
		webDir:   env("WEB_DIR", "./web/dist"),
		secure:   os.Getenv("SECURE_COOKIES") == "true",
		demoMode: os.Getenv("DEMO_MODE") == "true",
	}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	if s.demoMode {
		s.seedDemo()
	}
	return s, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func (s *Server) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS users(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  email TEXT UNIQUE NOT NULL,
  name TEXT NOT NULL,
  password_hash TEXT NOT NULL,
  bio TEXT NOT NULL DEFAULT '',
  location TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS sessions(
  token TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS posts(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS likes(
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY(post_id, user_id)
);
CREATE TABLE IF NOT EXISTS comments(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS messages(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  from_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  to_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS friendships(
  requester_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  addressee_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  status TEXT NOT NULL DEFAULT 'pending',
  PRIMARY KEY(requester_id, addressee_id)
);`)
	return err
}

func (s *Server) seedDemo() {
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count)
	if count > 0 {
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("demo-password"), bcrypt.DefaultCost)
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,bio,location) VALUES(?,?,?,?,?)`,
		"demo@mercureal.chat", "Demo User", string(hash), "Exploring MercuReal Chat.", "Kano, Nigeria")
	if err != nil {
		return
	}
	id, _ := res.LastInsertId()
	_, _ = s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`, id, "Welcome to MercuReal Chat — a modern social core built with Go and React.")
	_, _ = s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`, id, "Create an account, post to the feed, like and comment, and message other members privately.")
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.db.Ping(); err != nil {
			writeJSON(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("POST /api/auth/signup", s.signup)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.requireAuth(s.logout))
	mux.HandleFunc("GET /api/me", s.requireAuth(s.me))
	mux.HandleFunc("PATCH /api/me", s.requireAuth(s.updateMe))
	mux.HandleFunc("GET /api/posts", s.requireAuth(s.listPosts))
	mux.HandleFunc("POST /api/posts", s.requireAuth(s.createPost))
	mux.HandleFunc("DELETE /api/posts/{id}", s.requireAuth(s.deletePost))
	mux.HandleFunc("POST /api/posts/{id}/like", s.requireAuth(s.toggleLike))
	mux.HandleFunc("GET /api/posts/{id}/comments", s.requireAuth(s.listComments))
	mux.HandleFunc("POST /api/posts/{id}/comments", s.requireAuth(s.createComment))
	mux.HandleFunc("GET /api/users", s.requireAuth(s.listUsers))
	mux.HandleFunc("POST /api/friends/{id}", s.requireAuth(s.requestFriend))
	mux.HandleFunc("POST /api/friends/{id}/accept", s.requireAuth(s.acceptFriend))
	mux.HandleFunc("GET /api/messages/{userId}", s.requireAuth(s.listMessages))
	mux.HandleFunc("POST /api/messages/{userId}", s.requireAuth(s.sendMessage))
	mux.Handle("/", s.static())
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) static() http.Handler {
	fs := http.FileServer(http.Dir(s.webDir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, 404, map[string]string{"error": "not found"})
			return
		}
		path := filepath.Join(s.webDir, filepath.Clean(r.URL.Path))
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(s.webDir, "index.html"))
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

type handlerFunc func(http.ResponseWriter, *http.Request, *User)

func (s *Server) requireAuth(next handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := s.currentUser(r)
		if err != nil {
			fail(w, 401, "sign in required")
			return
		}
		next(w, r, user)
	}
}

func (s *Server) currentUser(r *http.Request) (*User, error) {
	cookie, err := r.Cookie("circle_session")
	if err != nil || cookie.Value == "" {
		return nil, errors.New("no session")
	}
	var u User
	err = s.db.QueryRow(`
SELECT u.id,u.email,u.name,u.bio,u.location FROM sessions s
JOIN users u ON u.id=s.user_id
WHERE s.token=? AND s.expires_at > datetime('now')`, cookie.Value).
		Scan(&u.ID, &u.Email, &u.Name, &u.Bio, &u.Location)
	return &u, err
}

func (s *Server) startSession(w http.ResponseWriter, userID int64) error {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	token := hex.EncodeToString(raw)
	expires := time.Now().Add(30 * 24 * time.Hour)
	if _, err := s.db.Exec(`INSERT INTO sessions(token,user_id,expires_at) VALUES(?,?,?)`,
		token, userID, expires.UTC().Format("2006-01-02 15:04:05")); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: "circle_session", Value: token, Path: "/", HttpOnly: true,
		Secure: s.secure, SameSite: http.SameSiteLaxMode, Expires: expires,
	})
	return nil
}

func (s *Server) signup(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Name, Password string }
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	in.Name = strings.TrimSpace(in.Name)
	if !strings.Contains(in.Email, "@") || in.Name == "" || len(in.Password) < 8 {
		fail(w, 400, "name, valid email, and a password of 8+ characters are required")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		fail(w, 500, "could not create account")
		return
	}
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash) VALUES(?,?,?)`, in.Email, in.Name, string(hash))
	if err != nil {
		fail(w, 409, "an account with that email already exists")
		return
	}
	id, _ := res.LastInsertId()
	if err := s.startSession(w, id); err != nil {
		fail(w, 500, "could not start session")
		return
	}
	writeJSON(w, 201, User{ID: id, Email: in.Email, Name: in.Name})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Password string }
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	var u User
	var hash string
	err := s.db.QueryRow(`SELECT id,email,name,bio,location,password_hash FROM users WHERE email=?`,
		strings.ToLower(strings.TrimSpace(in.Email))).Scan(&u.ID, &u.Email, &u.Name, &u.Bio, &u.Location, &hash)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		fail(w, 401, "invalid email or password")
		return
	}
	if err := s.startSession(w, u.ID); err != nil {
		fail(w, 500, "could not start session")
		return
	}
	writeJSON(w, 200, u)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, user *User) {
	if cookie, err := r.Cookie("circle_session"); err == nil {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token=?`, cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: "circle_session", Value: "", Path: "/", HttpOnly: true, Secure: s.secure, MaxAge: -1})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, user)
}

func (s *Server) updateMe(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct{ Name, Bio, Location string }
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Name) == "" {
		fail(w, 400, "name is required")
		return
	}
	_, err := s.db.Exec(`UPDATE users SET name=?,bio=?,location=? WHERE id=?`,
		strings.TrimSpace(in.Name), strings.TrimSpace(in.Bio), strings.TrimSpace(in.Location), user.ID)
	if err != nil {
		fail(w, 500, "could not update profile")
		return
	}
	user.Name, user.Bio, user.Location = strings.TrimSpace(in.Name), strings.TrimSpace(in.Bio), strings.TrimSpace(in.Location)
	writeJSON(w, 200, user)
}

func (s *Server) listPosts(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`
SELECT p.id,p.author_id,u.name,p.body,p.created_at,
 (SELECT COUNT(*) FROM likes l WHERE l.post_id=p.id),
 EXISTS(SELECT 1 FROM likes l WHERE l.post_id=p.id AND l.user_id=?),
 (SELECT COUNT(*) FROM comments c WHERE c.post_id=p.id)
FROM posts p JOIN users u ON u.id=p.author_id
ORDER BY p.id DESC LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load feed")
		return
	}
	defer rows.Close()
	posts := []Post{}
	for rows.Next() {
		var p Post
		var liked int
		if err := rows.Scan(&p.ID, &p.AuthorID, &p.Author, &p.Body, &p.CreatedAt, &p.Likes, &liked, &p.Comments); err == nil {
			p.Liked = liked == 1
			posts = append(posts, p)
		}
	}
	writeJSON(w, 200, posts)
}

func (s *Server) createPost(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct{ Body string }
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Body) == "" || len(in.Body) > 2000 {
		fail(w, 400, "post must be 1-2000 characters")
		return
	}
	res, err := s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`, user.ID, strings.TrimSpace(in.Body))
	if err != nil {
		fail(w, 500, "could not post")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) deletePost(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, err := s.db.Exec(`DELETE FROM posts WHERE id=? AND author_id=?`, id, user.ID)
	if err != nil {
		fail(w, 500, "could not delete post")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "post not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) toggleLike(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, _ := s.db.Exec(`DELETE FROM likes WHERE post_id=? AND user_id=?`, id, user.ID)
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.db.Exec(`INSERT INTO likes(post_id,user_id) VALUES(?,?)`, id, user.ID); err != nil {
			fail(w, 404, "post not found")
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	rows, err := s.db.Query(`SELECT c.id,u.name,c.body,c.created_at FROM comments c JOIN users u ON u.id=c.author_id WHERE c.post_id=? ORDER BY c.id`, id)
	if err != nil {
		fail(w, 500, "could not load comments")
		return
	}
	defer rows.Close()
	comments := []Comment{}
	for rows.Next() {
		var c Comment
		if err := rows.Scan(&c.ID, &c.Author, &c.Body, &c.CreatedAt); err == nil {
			comments = append(comments, c)
		}
	}
	writeJSON(w, 200, comments)
}

func (s *Server) createComment(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct{ Body string }
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Body) == "" || len(in.Body) > 1000 {
		fail(w, 400, "comment must be 1-1000 characters")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO comments(post_id,author_id,body) VALUES(?,?,?)`, id, user.ID, strings.TrimSpace(in.Body)); err != nil {
		fail(w, 404, "post not found")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT id,email,name,bio,location FROM users WHERE id<>? ORDER BY name LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load people")
		return
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.Bio, &u.Location); err == nil {
			u.Email = ""
			users = append(users, u)
		}
	}
	writeJSON(w, 200, users)
}

func (s *Server) requestFriend(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id == user.ID {
		fail(w, 400, "you cannot friend yourself")
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO friendships(requester_id,addressee_id) VALUES(?,?)`, user.ID, id); err != nil {
		fail(w, 404, "user not found")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) acceptFriend(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, err := s.db.Exec(`UPDATE friendships SET status='accepted' WHERE requester_id=? AND addressee_id=?`, id, user.ID)
	if err != nil {
		fail(w, 500, "could not accept request")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "request not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) listMessages(w http.ResponseWriter, r *http.Request, user *User) {
	other, _ := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	rows, err := s.db.Query(`SELECT id,from_id,to_id,body,created_at FROM messages
WHERE (from_id=? AND to_id=?) OR (from_id=? AND to_id=?) ORDER BY id LIMIT 200`, user.ID, other, other, user.ID)
	if err != nil {
		fail(w, 500, "could not load messages")
		return
	}
	defer rows.Close()
	messages := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.FromID, &m.ToID, &m.Body, &m.CreatedAt); err == nil {
			messages = append(messages, m)
		}
	}
	writeJSON(w, 200, messages)
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request, user *User) {
	other, _ := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	var in struct{ Body string }
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Body) == "" || len(in.Body) > 2000 {
		fail(w, 400, "message must be 1-2000 characters")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO messages(from_id,to_id,body) VALUES(?,?,?)`, user.ID, other, strings.TrimSpace(in.Body)); err != nil {
		fail(w, 404, "user not found")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func Run() error {
	s, err := New()
	if err != nil {
		return err
	}
	addr := env("ADDR", "127.0.0.1:8080")
	log.Printf("MercuReal Chat listening on %s", addr)
	server := &http.Server{
		Addr: addr, Handler: s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}
