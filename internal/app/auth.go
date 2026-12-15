package app

// Authentication upgrade: email-or-username login, chosen usernames,
// remember-me sessions, session management, password reset + email
// verification tokens, login throttling/lockout, and a self-hosted
// CAPTCHA (no external service or keys; light enough for a ~900MB VM).
//
// Email delivery: there is no mail service configured. Reset/verify links
// are written to the server log via sendAuthEmail (and reset requests are
// listed for admins). To plug in real email later, implement sendAuthEmail
// with an SMTP/API client — callers already pass recipient, subject, link.
// Tokens are stored only as SHA-256 hashes, expire, and are single-use.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookie   = "circle_session"
	rememberTTL     = 30 * 24 * time.Hour
	sessionTTL      = 12 * time.Hour
	captchaTTL      = 5 * time.Minute
	resetTTL        = time.Hour
	verifyTTL       = 48 * time.Hour
	captchaAfter    = 3  // failed logins before CAPTCHA is required
	lockoutAfter    = 10 // failed logins (per identifier or IP, 15m) before lockout
	lockoutWindow   = 15 * time.Minute
	minFormFillMs   = 800
	dummyBcryptHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy" // timing equaliser
)

var reservedUsernames = map[string]bool{
	"admin": true, "administrator": true, "api": true, "root": true,
	"system": true, "support": true, "mercureal": true, "moderator": true,
	"login": true, "signup": true, "settings": true, "help": true,
}

func (s *Server) migrateAuth() error {
	// email_verified: pre-existing accounts are grandfathered as verified
	// the first time the column appears, so nobody is nagged retroactively.
	hadVerified := s.hasColumn("users", "email_verified")
	s.addColumn("users", "email_verified", "INTEGER NOT NULL DEFAULT 0")
	if !hadVerified {
		_, _ = s.db.Exec(`UPDATE users SET email_verified=1`)
	}
	s.addColumn("sessions", "created_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("sessions", "last_used_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("sessions", "user_agent", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("sessions", "ip", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("sessions", "remember", "INTEGER NOT NULL DEFAULT 1")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS auth_tokens(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  expires_at TEXT NOT NULL,
  used_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS captchas(
  nonce TEXT PRIMARY KEY,
  answer_hash TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  used INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS login_attempts(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  identifier TEXT NOT NULL,
  ip TEXT NOT NULL,
  success INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_login_attempts ON login_attempts(identifier, ip, created_at);
CREATE INDEX IF NOT EXISTS idx_auth_tokens_user ON auth_tokens(user_id, kind);`)
	if err != nil {
		return err
	}
	s.normalizeStoredEmails()
	return nil
}

func (s *Server) hasColumn(table, col string) bool {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name == col {
			return true
		}
	}
	return false
}

// normalizeStoredEmails fixes legacy rows stored with mixed case/whitespace
// (login lowercases its input, so those accounts could never sign in).
// Rows whose normalized form collides with another account are left alone;
// login still matches them via lower(email).
func (s *Server) normalizeStoredEmails() {
	rows, err := s.db.Query(`SELECT id,email FROM users WHERE email <> lower(trim(email))`)
	if err != nil {
		return
	}
	type row struct {
		id    int64
		email string
	}
	var list []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.id, &r.email) == nil {
			list = append(list, r)
		}
	}
	rows.Close()
	for _, r := range list {
		normalized := normalizeEmail(r.email)
		var clash int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE lower(trim(email))=? AND id<>?`, normalized, r.id).Scan(&clash)
		if clash == 0 {
			_, _ = s.db.Exec(`UPDATE users SET email=? WHERE id=?`, normalized, r.id)
		}
	}
	// Case-insensitive uniqueness going forward (best effort: fails silently
	// if legacy duplicates differing only by case still exist).
	_, _ = s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_lower ON users(lower(email))`)
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validEmail(email string) bool {
	if len(email) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email && strings.Contains(email, "@")
}

// passwordProblem returns "" or a user-facing requirement message. Applied
// only when a password is SET (signup/reset), never at login, so existing
// passwords keep working.
func passwordProblem(pw, email, username string) string {
	if len(pw) < 8 {
		return "password must be at least 8 characters"
	}
	if len(pw) > 72 { // bcrypt input limit
		return "password must be at most 72 characters"
	}
	var letter, digit bool
	for _, c := range pw {
		letter = letter || unicode.IsLetter(c)
		digit = digit || unicode.IsDigit(c)
	}
	if !letter || !digit {
		return "password must contain at least one letter and one number"
	}
	lower := strings.ToLower(pw)
	if username != "" && lower == username {
		return "password must not be your username"
	}
	if email != "" && lower == strings.SplitN(email, "@", 2)[0] {
		return "password must not be your email name"
	}
	return ""
}

// --- request helpers ---

func (s *Server) clientIP(r *http.Request) string {
	if s.trustProxy {
		// Take the LAST X-Forwarded-For entry: the trusted proxy (Caddy /
		// cloudflared) appends the real peer IP, while earlier entries and
		// CF-Connecting-IP can be spoofed by the client through Caddy and
		// would let attackers evade per-IP rate limits and lockouts.
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isSecureRequest decides the cookie Secure flag. Behind the Cloudflare
// tunnel the app sees plain HTTP, so X-Forwarded-Proto must be honoured or
// the session cookie would be set without Secure on an HTTPS site. Trusting
// it for this flag alone is safe: a spoofed header only makes the caller's
// own cookie Secure.
func (s *Server) isSecureRequest(r *http.Request) bool {
	if s.secure || r.TLS != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("X-Forwarded-Proto"), ",", 2)[0]))
	return proto == "https"
}

// rateLimitAuth is a small in-memory limiter (single-instance deployment).
func (s *Server) rateLimitAuth(key string, limit int, window time.Duration) bool {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	if s.authHits == nil {
		s.authHits = map[string][]time.Time{}
	}
	now := time.Now()
	// Bound memory: keys are per-IP/per-identifier, so a flood of distinct
	// keys could otherwise grow the map forever. Only entries idle longer
	// than the longest window in use (1h) are dropped, so no active limit
	// is ever reset by the sweep.
	if len(s.authHits) > 8192 {
		cutoff := now.Add(-time.Hour)
		for k, v := range s.authHits {
			if len(v) == 0 || v[len(v)-1].Before(cutoff) {
				delete(s.authHits, k)
			}
		}
	}
	hits := s.authHits[key][:0]
	for _, t := range s.authHits[key] {
		if now.Sub(t) < window {
			hits = append(hits, t)
		}
	}
	if len(hits) >= limit {
		s.authHits[key] = hits
		return false
	}
	s.authHits[key] = append(hits, now)
	return true
}

// botSignals checks the honeypot field and minimum form-fill time.
// Returns "" when the submission looks human. A honeypot value that merely
// repeats one of the identity fields (name, username, email, identifier) is
// treated as browser/password-manager autofill, not a bot: Android autofill
// was filling the hidden field for real users (15 Dec 2026) even after it
// was renamed to a non-semantic name.
func botSignals(honeypot string, formStartedAt int64, identity ...string) string {
	if hp := strings.TrimSpace(honeypot); hp != "" {
		autofilled := false
		for _, v := range identity {
			if v = strings.TrimSpace(v); v != "" && strings.EqualFold(hp, v) {
				autofilled = true
				break
			}
		}
		if !autofilled {
			return "could not process this request, please try again"
		}
	}
	if formStartedAt > 0 {
		elapsed := time.Now().UnixMilli() - formStartedAt
		if elapsed < minFormFillMs {
			return "that was a little too fast — please try again"
		}
		if elapsed > 2*time.Hour.Milliseconds() {
			return "this form has expired — please reload and try again"
		}
	}
	return ""
}

// --- CAPTCHA (self-hosted) ---

var numberWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve"}

func randInt(max int) int {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return int(n.Int64())
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newCaptcha creates a math challenge. The answer is stored only as a
// salted hash; the challenge itself is rendered as a noisy SVG image.
func (s *Server) newCaptcha() (token, svg string, err error) {
	a, b := 2+randInt(11), 2+randInt(11)
	op, answer := "+", a+b
	switch randInt(3) {
	case 1:
		op = "−"
		if b > a {
			a, b = b, a
		}
		answer = a - b
	case 2:
		op, a, b, answer = "×", 2+randInt(8), 2+randInt(8), 0
		answer = a * b
	}
	// Accessible text variant: spell the question out in words sometimes.
	question := fmt.Sprintf("%d %s %d = ?", a, op, b)
	if randInt(2) == 0 && a < len(numberWords) && b < len(numberWords) {
		word := map[string]string{"+": "plus", "−": "minus", "×": "times"}[op]
		question = fmt.Sprintf("%s %s %s = ?", numberWords[a], word, numberWords[b])
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token = hex.EncodeToString(raw)
	answerHash := hashToken(token + ":" + strconv.Itoa(answer))
	expires := time.Now().Add(captchaTTL).UTC().Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`INSERT INTO captchas(nonce,answer_hash,expires_at) VALUES(?,?,?)`, token, answerHash, expires); err != nil {
		return "", "", err
	}
	_, _ = s.db.Exec(`DELETE FROM captchas WHERE expires_at <= datetime('now')`)
	return token, captchaSVG(question), nil
}

// captchaSVG renders the question with per-character rotation/offset and
// noise shapes. Pure string building — no image libraries needed.
func captchaSVG(question string) string {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="220" height="64" viewBox="0 0 220 64">`)
	b.WriteString(`<rect width="220" height="64" rx="12" fill="#fff7ed"/>`)
	for i := 0; i < 6; i++ {
		fmt.Fprintf(&b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#fdba74" stroke-width="1.5" opacity="0.7"/>`,
			randInt(220), randInt(64), randInt(220), randInt(64))
	}
	for i := 0; i < 14; i++ {
		fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="%d" fill="#fed7aa" opacity="0.8"/>`, randInt(220), randInt(64), 1+randInt(3))
	}
	runes := []rune(question)
	step := 200 / max(len(runes), 1)
	if step > 17 {
		step = 17
	}
	font := 24
	if len(runes) > 13 {
		font = 17
	}
	x := 110 - step*len(runes)/2
	for _, c := range runes {
		rot := randInt(31) - 15
		y := 40 + randInt(9) - 4
		fmt.Fprintf(&b, `<text x="%d" y="%d" font-family="monospace" font-size="%d" font-weight="bold" fill="#9a3412" transform="rotate(%d %d %d)">%s</text>`,
			x, y, font, rot, x, y, xmlEscape(string(c)))
		x += step
	}
	b.WriteString(`</svg>`)
	return b.String()
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// verifyCaptcha consumes the challenge (single-use, even on failure) and
// checks the answer in constant time.
func (s *Server) verifyCaptcha(token, answer string) bool {
	token = strings.TrimSpace(token)
	answer = strings.TrimSpace(answer)
	if token == "" || answer == "" {
		return false
	}
	var storedHash string
	var used int
	err := s.db.QueryRow(`SELECT answer_hash,used FROM captchas WHERE nonce=? AND expires_at > datetime('now')`, token).Scan(&storedHash, &used)
	if err != nil || used != 0 {
		return false
	}
	res, err := s.db.Exec(`UPDATE captchas SET used=1 WHERE nonce=? AND used=0`, token)
	if err != nil {
		return false
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false
	}
	candidate := hashToken(token + ":" + answer)
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(storedHash)) == 1
}

func (s *Server) captchaHandler(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimitAuth("captcha:"+s.clientIP(r), 30, 10*time.Minute) {
		fail(w, 429, "too many challenges requested, please wait a few minutes")
		return
	}
	token, svg, err := s.newCaptcha()
	if err != nil {
		fail(w, 500, "could not create challenge")
		return
	}
	writeJSON(w, 200, map[string]any{
		"token":     token,
		"image":     "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)),
		"expiresIn": int(captchaTTL.Seconds()),
		"prompt":    "Solve the maths question in the image",
	})
}

// --- sessions ---

func sessionTokenHash(token string) string { return hashToken("session:" + token) }

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID int64, remember bool) error {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	token := hex.EncodeToString(raw)
	ttl := sessionTTL
	if remember {
		ttl = rememberTTL
	}
	expires := time.Now().Add(ttl)
	now := time.Now().UTC().Format("2006-01-02 15:04:05")
	ua := r.UserAgent()
	if len(ua) > 300 {
		ua = ua[:300]
	}
	// Only the hash is stored, so a database leak cannot hijack sessions.
	if _, err := s.db.Exec(`INSERT INTO sessions(token,user_id,expires_at,created_at,last_used_at,user_agent,ip,remember)
VALUES(?,?,?,?,?,?,?,?)`, sessionTokenHash(token), userID, expires.UTC().Format("2006-01-02 15:04:05"),
		now, now, ua, s.clientIP(r), boolInt(remember)); err != nil {
		return err
	}
	cookie := &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: s.isSecureRequest(r), SameSite: http.SameSiteLaxMode,
	}
	if remember {
		cookie.Expires = expires
		cookie.MaxAge = int(rememberTTL.Seconds())
	} // else: browser-session cookie; server-side expiry still applies
	http.SetCookie(w, cookie)
	return nil
}

func (s *Server) currentUser(r *http.Request) (*User, error) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return nil, errors.New("no session")
	}
	// Accept the hashed form (new) and the raw form (sessions issued before
	// this upgrade, so nobody is signed out by deploying it).
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM sessions s JOIN users u ON u.id=s.user_id
WHERE s.token IN (?,?) AND s.expires_at > datetime('now')`, sessionTokenHash(cookie.Value), cookie.Value))
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", HttpOnly: true,
		Secure: s.isSecureRequest(r), SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

type sessionInfo struct {
	ID         int64  `json:"id"`
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt"`
	UserAgent  string `json:"userAgent"`
	IP         string `json:"ip"`
	Remember   bool   `json:"remember"`
	Current    bool   `json:"current"`
	ExpiresAt  string `json:"expiresAt"`
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request, user *User) {
	current := ""
	if c, err := r.Cookie(sessionCookie); err == nil {
		current = c.Value
	}
	rows, err := s.db.Query(`SELECT rowid,token,created_at,last_used_at,user_agent,ip,remember,expires_at
FROM sessions WHERE user_id=? AND expires_at > datetime('now') ORDER BY rowid DESC`, user.ID)
	if err != nil {
		fail(w, 500, "could not list sessions")
		return
	}
	defer rows.Close()
	out := []sessionInfo{}
	for rows.Next() {
		var si sessionInfo
		var token string
		var remember int
		if rows.Scan(&si.ID, &token, &si.CreatedAt, &si.LastUsedAt, &si.UserAgent, &si.IP, &remember, &si.ExpiresAt) == nil {
			si.Remember = remember == 1
			si.Current = current != "" && (token == current || token == sessionTokenHash(current))
			out = append(out, si)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) revokeSession(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, err := s.db.Exec(`DELETE FROM sessions WHERE rowid=? AND user_id=?`, id, user.ID)
	if err != nil {
		fail(w, 500, "could not revoke session")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "session not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// logoutAll revokes every session except optionally the current one
// (?keepCurrent=1), for "sign out other devices".
func (s *Server) logoutAll(w http.ResponseWriter, r *http.Request, user *User) {
	if r.URL.Query().Get("keepCurrent") == "1" {
		current := ""
		if c, err := r.Cookie(sessionCookie); err == nil {
			current = c.Value
		}
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND token NOT IN (?,?)`,
			user.ID, current, sessionTokenHash(current))
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, user.ID)
	s.clearSessionCookie(w, r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, user *User) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token IN (?,?)`, cookie.Value, sessionTokenHash(cookie.Value))
	}
	_, _ = s.db.Exec(`UPDATE users SET last_seen='' WHERE id=?`, user.ID)
	s.clearSessionCookie(w, r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- auth tokens (reset / verify) ---

// sendAuthEmail is the delivery plug-in point. No mail service is
// configured, so links go to the server log for the admin to pass on.
// Replace the body with an SMTP/API send when email is available.
func sendAuthEmail(to, subject, link string) {
	log.Printf("[auth-email] to=%s subject=%q link=%s", to, subject, link)
}

func (s *Server) issueAuthToken(userID int64, kind string, ttl time.Duration) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	_, _ = s.db.Exec(`UPDATE auth_tokens SET used_at=datetime('now') WHERE user_id=? AND kind=? AND used_at=''`, userID, kind)
	expires := time.Now().Add(ttl).UTC().Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`INSERT INTO auth_tokens(user_id,kind,token_hash,expires_at) VALUES(?,?,?,?)`,
		userID, kind, hashToken(kind+":"+token), expires); err != nil {
		return "", err
	}
	return token, nil
}

// consumeAuthToken validates and single-uses a token, returning the user ID.
func (s *Server) consumeAuthToken(kind, token string) (int64, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return 0, false
	}
	var id, userID int64
	err := s.db.QueryRow(`SELECT id,user_id FROM auth_tokens
WHERE kind=? AND token_hash=? AND used_at='' AND expires_at > datetime('now')`,
		kind, hashToken(kind+":"+token)).Scan(&id, &userID)
	if err != nil {
		return 0, false
	}
	res, err := s.db.Exec(`UPDATE auth_tokens SET used_at=datetime('now') WHERE id=? AND used_at=''`, id)
	if err != nil {
		return 0, false
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, false
	}
	return userID, true
}

func (s *Server) baseURL(r *http.Request) string {
	scheme := "http"
	if s.isSecureRequest(r) {
		scheme = "https"
	}
	if v := strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return scheme + "://" + r.Host
}

// --- signup / login ---

type captchaFields struct {
	CaptchaToken  string `json:"captchaToken"`
	CaptchaAnswer string `json:"captchaAnswer"`
	Honeypot      string `json:"website"` // honeypot: humans leave this empty
	FormStartedAt int64  `json:"formStartedAt"`
}

func (s *Server) usernameAvailable(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimitAuth("username:"+s.clientIP(r), 60, 10*time.Minute) {
		fail(w, 429, "too many checks, please wait a few minutes")
		return
	}
	username := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(r.URL.Query().Get("username"), "@")))
	if !usernameRe.MatchString(username) {
		writeJSON(w, 200, map[string]any{"available": false, "reason": "3-30 lowercase letters, numbers, or underscores"})
		return
	}
	if reservedUsernames[username] {
		writeJSON(w, 200, map[string]any{"available": false, "reason": "that username is reserved"})
		return
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE lower(username)=?`, username).Scan(&n)
	writeJSON(w, 200, map[string]any{"available": n == 0})
}

func (s *Server) signup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email           string `json:"email"`
		Name            string `json:"name"`
		Username        string `json:"username"`
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirmPassword"`
		RememberMe      *bool  `json:"rememberMe"`
		ReferralCode    string `json:"referralCode"`
		Ref             string `json:"ref"`
		captchaFields
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.rateLimitAuth("signup:"+s.clientIP(r), 10, time.Hour) {
		fail(w, 429, "too many signups from this connection, please try later")
		return
	}
	if msg := botSignals(in.Honeypot, in.FormStartedAt, in.Name, in.Username, in.Email); msg != "" {
		fail(w, 400, msg)
		return
	}
	if !s.verifyCaptcha(in.CaptchaToken, in.CaptchaAnswer) {
		writeJSON(w, 400, map[string]any{"error": "the security check answer was incorrect or expired — please try the new question", "captchaRequired": true})
		return
	}
	in.Email = normalizeEmail(in.Email)
	in.Name = strings.TrimSpace(in.Name)
	username := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in.Username, "@")))
	if in.Name == "" || len(in.Name) > 80 {
		fail(w, 400, "please enter your name (up to 80 characters)")
		return
	}
	if !validEmail(in.Email) {
		fail(w, 400, "please enter a valid email address")
		return
	}
	if in.ConfirmPassword != "" && in.ConfirmPassword != in.Password {
		fail(w, 400, "passwords do not match")
		return
	}
	if username != "" {
		if !usernameRe.MatchString(username) {
			fail(w, 400, "username must be 3-30 lowercase letters, numbers, or underscores")
			return
		}
		if reservedUsernames[username] {
			fail(w, 409, "that username is reserved")
			return
		}
		var taken int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE lower(username)=?`, username).Scan(&taken)
		if taken > 0 {
			fail(w, 409, "that username is taken")
			return
		}
	}
	if msg := passwordProblem(in.Password, in.Email, username); msg != "" {
		fail(w, 400, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		fail(w, 500, "could not create account")
		return
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count)
	isAdmin := 0
	if count == 0 {
		isAdmin = 1 // first account administers the instance
	}
	if username == "" {
		username = s.uniqueUsername(sanitizeUsername(strings.SplitN(in.Email, "@", 2)[0]), 0)
	}
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,is_admin,username,last_seen,email_verified)
VALUES(?,?,?,?,?,datetime('now'),0)`, in.Email, in.Name, string(hash), isAdmin, username)
	if err != nil {
		// Generic: do not confirm whether the email is registered.
		fail(w, 409, "could not create account with those details — try signing in, or use a different email or username")
		return
	}
	id, _ := res.LastInsertId()
	// Referrals (growth.go): an invalid code is ignored, never blocks
	// signup. Apply before assigning this user's own code so a code can
	// never resolve to the new account itself.
	referralCode := in.ReferralCode
	if referralCode == "" {
		referralCode = in.Ref
	}
	s.applyReferralCode(id, in.Name, referralCode)
	_, _ = s.ensureReferralCode(id)
	if token, err := s.issueAuthToken(id, "verify", verifyTTL); err == nil {
		sendAuthEmail(in.Email, "Verify your KudiCircle email",
			s.baseURL(r)+"/?verify="+token)
	}
	remember := in.RememberMe == nil || *in.RememberMe
	if err := s.startSession(w, r, id, remember); err != nil {
		fail(w, 500, "could not start session")
		return
	}
	writeJSON(w, 201, User{ID: id, Email: in.Email, Name: in.Name, Username: username, Online: true, IsAdmin: isAdmin == 1})
}

func (s *Server) failedLogins(identifier, ip string) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM login_attempts
WHERE success=0 AND created_at > datetime('now','-15 minutes') AND (identifier=? OR ip=?)`,
		identifier, ip).Scan(&n)
	return n
}

func (s *Server) recordLoginAttempt(identifier, ip string, success bool) {
	_, _ = s.db.Exec(`INSERT INTO login_attempts(identifier,ip,success) VALUES(?,?,?)`, identifier, ip, boolInt(success))
	_, _ = s.db.Exec(`DELETE FROM login_attempts WHERE created_at <= datetime('now','-1 day')`)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Identifier    string `json:"identifier"` // email or username
		Email         string `json:"email"`      // legacy field
		Password      string `json:"password"`
		RememberMe    *bool  `json:"rememberMe"`
		TwoFactorCode string `json:"twoFactorCode"`
		captchaFields
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	identifier := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in.Identifier, "@")))
	if identifier == "" {
		identifier = normalizeEmail(in.Email)
	}
	ip := s.clientIP(r)
	if identifier == "" || in.Password == "" {
		fail(w, 400, "enter your email or username and password")
		return
	}
	if msg := botSignals(in.Honeypot, 0, identifier, in.Email); msg != "" {
		fail(w, 400, msg)
		return
	}
	failures := s.failedLogins(identifier, ip)
	if failures >= lockoutAfter {
		writeJSON(w, 429, map[string]any{
			"error":           "too many failed sign-in attempts — please wait 15 minutes, then try again or reset your password",
			"captchaRequired": true,
		})
		return
	}
	if failures >= captchaAfter && !s.verifyCaptcha(in.CaptchaToken, in.CaptchaAnswer) {
		writeJSON(w, 400, map[string]any{
			"error":           "please solve the security check to continue",
			"captchaRequired": true,
		})
		return
	}
	var hash string
	var u User
	var admin, banned, online, verified int
	err := s.db.QueryRow(`SELECT `+userCols+`,u.password_hash FROM users u
WHERE lower(trim(u.email))=? OR lower(u.username)=? LIMIT 1`, identifier, identifier).
		Scan(&u.ID, &u.Email, &u.Name, &u.Bio, &u.Location, &u.Status, &u.AvatarURL,
			&admin, &banned, &u.Username, &online, &verified, &hash)
	if err != nil {
		// Equalise timing so response speed does not reveal registered emails.
		_ = bcrypt.CompareHashAndPassword([]byte(dummyBcryptHash), []byte(in.Password))
		s.recordLoginAttempt(identifier, ip, false)
		s.loginFailed(w, identifier, ip)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		s.recordLoginAttempt(identifier, ip, false)
		s.loginFailed(w, identifier, ip)
		return
	}
	if banned == 1 {
		fail(w, 403, "this account is banned")
		return
	}
	if s.accountDeactivated(u.ID) {
		writeJSON(w, 403, map[string]any{"error": "this account is deactivated", "deactivated": true})
		return
	}
	if s.totpEnabled(u.ID) && !s.verifySecondFactor(u.ID, in.TwoFactorCode) {
		writeJSON(w, 401, map[string]any{"error": "enter the 6-digit code from your authenticator app (or a recovery code)", "twoFactorRequired": true})
		return
	}
	s.recordLoginAttempt(identifier, ip, true)
	s.recordSecurityEventReq(r, u.ID, "login", "Signed in")
	_, _ = s.db.Exec(`DELETE FROM login_attempts WHERE identifier=? AND success=0`, identifier)
	u.IsAdmin, u.Online, u.EmailVerified = admin == 1, true, verified == 1
	_, _ = s.db.Exec(`UPDATE users SET last_seen=datetime('now') WHERE id=?`, u.ID)
	remember := in.RememberMe == nil || *in.RememberMe
	if err := s.startSession(w, r, u.ID, remember); err != nil {
		fail(w, 500, "could not start session")
		return
	}
	writeJSON(w, 200, u)
}

func (s *Server) loginFailed(w http.ResponseWriter, identifier, ip string) {
	writeJSON(w, 401, map[string]any{
		"error":           "invalid email/username or password",
		"captchaRequired": s.failedLogins(identifier, ip) >= captchaAfter,
	})
}

// --- forgot / reset / verify ---

func (s *Server) forgotPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Identifier string `json:"identifier"`
		Email      string `json:"email"`
		captchaFields
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	identifier := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in.Identifier, "@")))
	if identifier == "" {
		identifier = normalizeEmail(in.Email)
	}
	if !s.rateLimitAuth("forgot:"+s.clientIP(r), 5, time.Hour) {
		fail(w, 429, "too many reset requests, please try later")
		return
	}
	if msg := botSignals(in.Honeypot, in.FormStartedAt, in.Identifier, in.Email); msg != "" {
		fail(w, 400, msg)
		return
	}
	if !s.verifyCaptcha(in.CaptchaToken, in.CaptchaAnswer) {
		writeJSON(w, 400, map[string]any{"error": "the security check answer was incorrect or expired — please try the new question", "captchaRequired": true})
		return
	}
	// Always the same response, whether or not the account exists.
	var id int64
	var email string
	if err := s.db.QueryRow(`SELECT id,email FROM users WHERE lower(trim(email))=? OR lower(username)=? LIMIT 1`,
		identifier, identifier).Scan(&id, &email); err == nil {
		if token, err := s.issueAuthToken(id, "reset", resetTTL); err == nil {
			sendAuthEmail(email, "Reset your KudiCircle password",
				s.baseURL(r)+"/?reset="+token)
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok":      true,
		"message": "If an account matches, a password reset link has been created. It expires in 1 hour. (No email service is connected yet — the link is in the server log for the admin.)",
	})
}

func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token           string `json:"token"`
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirmPassword"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.rateLimitAuth("reset:"+s.clientIP(r), 10, time.Hour) {
		fail(w, 429, "too many attempts, please try later")
		return
	}
	if in.ConfirmPassword != "" && in.ConfirmPassword != in.Password {
		fail(w, 400, "passwords do not match")
		return
	}
	if msg := passwordProblem(in.Password, "", ""); msg != "" {
		fail(w, 400, msg)
		return
	}
	userID, ok := s.consumeAuthToken("reset", in.Token)
	if !ok {
		fail(w, 400, "this reset link is invalid or has expired — request a new one")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		fail(w, 500, "could not reset password")
		return
	}
	_, _ = s.db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, string(hash), userID)
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, userID) // sign out everywhere
	var username string
	_ = s.db.QueryRow(`SELECT username FROM users WHERE id=?`, userID).Scan(&username)
	_, _ = s.db.Exec(`DELETE FROM login_attempts WHERE identifier=? AND success=0`, username)
	writeJSON(w, 200, map[string]any{"ok": true, "message": "Password updated — please sign in with your new password."})
}

func (s *Server) verifyEmail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	userID, ok := s.consumeAuthToken("verify", in.Token)
	if !ok {
		fail(w, 400, "this verification link is invalid or has expired")
		return
	}
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1 WHERE id=?`, userID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) resendVerification(w http.ResponseWriter, r *http.Request, user *User) {
	if user.EmailVerified {
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Your email is already verified."})
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("verify:%d", user.ID), 3, time.Hour) {
		fail(w, 429, "too many verification requests, please try later")
		return
	}
	if token, err := s.issueAuthToken(user.ID, "verify", verifyTTL); err == nil {
		sendAuthEmail(user.Email, "Verify your KudiCircle email", s.baseURL(r)+"/?verify="+token)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": "Verification link created (check the server log until email is connected)."})
}

// adminPasswordResets lists pending reset requests (metadata only — the
// raw link is only in the server log, tokens are hashed at rest).
func (s *Server) adminPasswordResets(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	rows, err := s.db.Query(`SELECT t.id,u.email,u.username,t.created_at,t.expires_at
FROM auth_tokens t JOIN users u ON u.id=t.user_id
WHERE t.kind='reset' AND t.used_at='' AND t.expires_at > datetime('now') ORDER BY t.id DESC LIMIT 50`)
	if err != nil {
		fail(w, 500, "could not list reset requests")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var email, username, created, expires string
		if rows.Scan(&id, &email, &username, &created, &expires) == nil {
			out = append(out, map[string]any{"id": id, "email": email, "username": username, "createdAt": created, "expiresAt": expires})
		}
	}
	writeJSON(w, 200, out)
}
