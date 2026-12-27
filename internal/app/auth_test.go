package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// solveCaptcha fetches a challenge and answers it by decoding the
// line-drawn glyphs (template-matching each glyph's polyline vertices
// against the stroke font, the way a human reads the shapes). It also
// guards the regression that matters: the SVG must contain no <text>
// or other machine-readable copy of the question.
func solveCaptcha(t *testing.T, ts *httptest.Server) (string, string) {
	t.Helper()
	res, err := http.Get(ts.URL + "/api/auth/captcha")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body struct {
		Token string `json:"token"`
		Image string `json:"image"`
	}
	raw, _ := io.ReadAll(res.Body)
	if err := json.Unmarshal(raw, &body); err != nil || body.Token == "" {
		t.Fatalf("captcha fetch: %s", raw)
	}
	svgBytes, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(body.Image, "data:image/svg+xml;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	svg := string(svgBytes)
	if strings.Contains(svg, "<text") {
		t.Fatalf("captcha SVG contains machine-readable <text>: %s", svg)
	}
	groups := regexp.MustCompile(`(?s)<g [^>]*>(.*?)</g>`).FindAllStringSubmatch(svg, -1)
	if len(groups) == 0 {
		t.Fatalf("captcha SVG has no glyph groups: %s", svg)
	}
	scale := captchaGlyphScale(len(groups))
	pointRe := regexp.MustCompile(`points="([^"]*)"`)
	var q strings.Builder
	for _, g := range groups {
		var pts [][2]float64
		for _, m := range pointRe.FindAllStringSubmatch(g[1], -1) {
			for _, pair := range strings.Fields(m[1]) {
				xs, ys, _ := strings.Cut(pair, ",")
				x, errX := strconv.ParseFloat(xs, 64)
				y, errY := strconv.ParseFloat(ys, 64)
				if errX == nil && errY == nil {
					pts = append(pts, [2]float64{x / scale, y / scale})
				}
			}
		}
		if len(pts) == 0 {
			q.WriteByte(' ')
			continue
		}
		best, bestScore := rune(0), 1e18
		for c := range captchaGlyphs {
			var tmpl [][2]float64
			for _, stroke := range captchaGlyphStrokes(c) {
				tmpl = append(tmpl, stroke...)
			}
			if len(tmpl) == 0 {
				continue
			}
			// Symmetric chamfer distance between vertex sets.
			score := 0.0
			for _, a := range pts {
				d := 1e18
				for _, b := range tmpl {
					if v := (a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]); v < d {
						d = v
					}
				}
				score += d
			}
			for _, b := range tmpl {
				d := 1e18
				for _, a := range pts {
					if v := (a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]); v < d {
						d = v
					}
				}
				score += d
			}
			score /= float64(len(pts) + len(tmpl))
			if score < bestScore {
				best, bestScore = c, score
			}
		}
		q.WriteRune(best)
	}
	question := q.String() // e.g. "7 + 5 = ?" or "seven plus five = ?"
	fields := strings.Fields(strings.TrimSuffix(question, "= ?"))
	if len(fields) != 3 {
		t.Fatalf("unparseable captcha question %q", question)
	}
	num := func(s string) int {
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
		for i, w := range numberWords {
			if w == s {
				return i
			}
		}
		t.Fatalf("bad captcha number %q", s)
		return 0
	}
	a, b := num(fields[0]), num(fields[2])
	var answer int
	switch fields[1] {
	case "+", "plus":
		answer = a + b
	case "−", "-", "minus":
		answer = a - b
	case "×", "times":
		answer = a * b
	default:
		t.Fatalf("bad captcha operator %q", fields[1])
	}
	return body.Token, strconv.Itoa(answer)
}

func captchaPayload(t *testing.T, ts *httptest.Server) map[string]any {
	t.Helper()
	token, answer := solveCaptcha(t, ts)
	return map[string]any{
		"captchaToken":  token,
		"captchaAnswer": answer,
		"website":       "",
		"formStartedAt": time.Now().Add(-3 * time.Second).UnixMilli(),
	}
}

func merge(dst, src map[string]any) map[string]any {
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func TestSignupLoginUsernameAndCaseVariants(t *testing.T) {
	_, ts := newTestServer(t)
	c := &testClient{t: t, server: ts}
	status, body := c.do("POST", "/api/auth/signup", merge(map[string]any{
		"email": "  Alice@Example.COM ", "name": " Alice ", "username": "Alice_Dev",
		"password": "mango-tractor-42", "confirmPassword": "mango-tractor-42",
	}, captchaPayload(t, ts)), "")
	if status != 201 {
		t.Fatalf("signup: %d %v", status, body)
	}
	if body["email"] != "alice@example.com" || body["username"] != "alice_dev" {
		t.Fatalf("not normalized: %v", body)
	}
	// login by username, email case variant, and @username
	for _, id := range []string{"alice_dev", "ALICE@example.com", "@Alice_Dev", " alice@example.com "} {
		c2 := &testClient{t: t, server: ts}
		status, body := c2.do("POST", "/api/auth/login", map[string]any{
			"identifier": id, "password": "mango-tractor-42",
		}, "")
		if status != 200 {
			t.Fatalf("login %q: %d %v", id, status, body)
		}
		if st, _ := c2.do("GET", "/api/me", nil, ""); st != 200 {
			t.Fatalf("me after login %q: %d", id, st)
		}
	}
	// wrong password and unknown user: same generic error
	for _, id := range []string{"alice_dev", "nobody@example.com"} {
		c3 := &testClient{t: t, server: ts}
		status, body := c3.do("POST", "/api/auth/login", map[string]any{
			"identifier": id, "password": "wrongpass1",
		}, "")
		if status != 401 || body["error"] != "invalid email/username or password" {
			t.Fatalf("bad login %q: %d %v", id, status, body)
		}
	}
	// duplicate username / reserved / weak password / mismatch rejected
	for name, payload := range map[string]map[string]any{
		"taken username": {"email": "b@example.com", "name": "B", "username": "alice_dev", "password": "mango-tractor-42"},
		"reserved":       {"email": "b@example.com", "name": "B", "username": "admin", "password": "mango-tractor-42"},
		"weak":           {"email": "b@example.com", "name": "B", "username": "bob_dev", "password": "short1"},
		"no digit":       {"email": "b@example.com", "name": "B", "username": "bob_dev", "password": "onlyletters"},
		"mismatch":       {"email": "b@example.com", "name": "B", "username": "bob_dev", "password": "mango-tractor-42", "confirmPassword": "mango-tractor-43"},
		"bad email":      {"email": "not-an-email", "name": "B", "username": "bob_dev", "password": "mango-tractor-42"},
	} {
		c4 := &testClient{t: t, server: ts}
		status, body := c4.do("POST", "/api/auth/signup", merge(payload, captchaPayload(t, ts)), "")
		if status < 400 {
			t.Fatalf("%s: expected rejection, got %d %v", name, status, body)
		}
	}
}

func TestLegacyMixedCaseEmailCanLogin(t *testing.T) {
	s, ts := newTestServer(t)
	// Simulate a pre-normalization account row.
	hashBytes, _ := bcrypt.GenerateFromPassword([]byte("mango-tractor-42"), bcrypt.DefaultCost)
	hash := string(hashBytes)
	if _, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username) VALUES(?,?,?,?)`,
		"MixedCase@Example.com", "Legacy", hash, "legacy_user"); err != nil {
		t.Fatal(err)
	}
	// Re-run migration normalization as a restart would.
	s.normalizeStoredEmails()
	c := &testClient{t: t, server: ts}
	status, body := c.do("POST", "/api/auth/login", map[string]any{
		"identifier": "mixedcase@example.com", "password": "mango-tractor-42",
	}, "")
	if status != 200 {
		t.Fatalf("legacy login: %d %v", status, body)
	}
}

func TestCaptchaFailExpiredReuseAndHoneypot(t *testing.T) {
	s, ts := newTestServer(t)
	// wrong answer
	token, _ := solveCaptcha(t, ts)
	c := &testClient{t: t, server: ts}
	status, _ := c.do("POST", "/api/auth/signup", map[string]any{
		"email": "x@example.com", "name": "X", "password": "mango-tractor-42",
		"captchaToken": token, "captchaAnswer": "9999",
		"formStartedAt": time.Now().Add(-3 * time.Second).UnixMilli(),
	}, "")
	if status != 400 {
		t.Fatalf("wrong captcha: %d", status)
	}
	// reuse of a correctly solved token fails the second time
	token, answer := solveCaptcha(t, ts)
	payload := map[string]any{
		"email": "y@example.com", "name": "Y", "password": "mango-tractor-42",
		"captchaToken": token, "captchaAnswer": answer,
		"formStartedAt": time.Now().Add(-3 * time.Second).UnixMilli(),
	}
	if status, _ := c.do("POST", "/api/auth/signup", payload, ""); status != 201 {
		t.Fatalf("first use: %d", status)
	}
	payload["email"] = "z@example.com"
	if status, _ := c.do("POST", "/api/auth/signup", payload, ""); status != 400 {
		t.Fatalf("captcha reuse: %d", status)
	}
	// expired
	token, answer = solveCaptcha(t, ts)
	_, _ = s.db.Exec(`UPDATE captchas SET expires_at=datetime('now','-1 minute') WHERE nonce=?`, token)
	if s.verifyCaptcha(token, answer) {
		t.Fatal("expired captcha verified")
	}
	// honeypot filled
	status, _ = c.do("POST", "/api/auth/signup", merge(map[string]any{
		"email": "bot@example.com", "name": "Bot", "password": "mango-tractor-42", "website": "http://spam.example",
	}, captchaPayload(t, ts)), "")
	// captchaPayload sets website="" after merge order: rebuild explicitly
	p := merge(map[string]any{"email": "bot@example.com", "name": "Bot", "password": "mango-tractor-42"}, captchaPayload(t, ts))
	p["website"] = "http://spam.example"
	status, _ = c.do("POST", "/api/auth/signup", p, "")
	if status != 400 {
		t.Fatalf("honeypot: %d", status)
	}
	// honeypot repeating an identity field = browser autofill, not a bot
	p = merge(map[string]any{"email": "autofill@example.com", "name": "Auto Fill", "password": "mango-tractor-42"}, captchaPayload(t, ts))
	p["website"] = "Auto Fill"
	if status, _ := c.do("POST", "/api/auth/signup", p, ""); status != 201 {
		t.Fatalf("autofilled honeypot signup: %d", status)
	}
	// too-fast form fill
	p = merge(map[string]any{"email": "fast@example.com", "name": "Fast", "password": "mango-tractor-42"}, captchaPayload(t, ts))
	p["formStartedAt"] = time.Now().UnixMilli()
	if status, _ := c.do("POST", "/api/auth/signup", p, ""); status != 400 {
		t.Fatalf("too-fast form: %d", status)
	}
}

func TestLoginCaptchaAfterFailuresAndLockout(t *testing.T) {
	s, ts := newTestServer(t)
	signup(t, ts, "lock@example.com", "Lock")
	c := &testClient{t: t, server: ts}
	// 3 failures -> captcha required even with correct password
	for i := 0; i < 3; i++ {
		status, body := c.do("POST", "/api/auth/login", map[string]any{
			"identifier": "lock@example.com", "password": "wrongpass1",
		}, "")
		if status != 401 {
			t.Fatalf("failure %d: %d %v", i, status, body)
		}
	}
	status, body := c.do("POST", "/api/auth/login", map[string]any{
		"identifier": "lock@example.com", "password": "mango-tractor-42",
	}, "")
	if status != 400 || body["captchaRequired"] != true {
		t.Fatalf("captcha gate: %d %v", status, body)
	}
	// with captcha, correct password works and clears failures
	status, _ = c.do("POST", "/api/auth/login", merge(map[string]any{
		"identifier": "lock@example.com", "password": "mango-tractor-42",
	}, captchaPayload(t, ts)), "")
	if status != 200 {
		t.Fatalf("login with captcha: %d", status)
	}
	// lockout after 10 failures
	_, _ = s.db.Exec(`DELETE FROM login_attempts`)
	for i := 0; i < 10; i++ {
		_, _ = s.db.Exec(`INSERT INTO login_attempts(identifier,ip,success) VALUES('lock@example.com','203.0.113.9',0)`)
	}
	status, _ = c.do("POST", "/api/auth/login", merge(map[string]any{
		"identifier": "lock@example.com", "password": "mango-tractor-42",
	}, captchaPayload(t, ts)), "")
	if status != 429 {
		t.Fatalf("lockout: %d", status)
	}
}

func TestRememberMeAndSessions(t *testing.T) {
	_, ts := newTestServer(t)
	signup(t, ts, "sess@example.com", "Sess")
	login := func(remember bool) (*http.Response, string) {
		raw := fmt.Sprintf(`{"identifier":"sess@example.com","password":"mango-tractor-42","rememberMe":%v}`, remember)
		res, err := http.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.ReadAll(res.Body)
		for _, cookie := range res.Cookies() {
			if cookie.Name == sessionCookie {
				return res, cookie.Raw
			}
		}
		t.Fatal("no session cookie")
		return res, ""
	}
	_, rawRemember := login(true)
	if !strings.Contains(rawRemember, "Max-Age=") {
		t.Fatalf("remember-me cookie should persist: %s", rawRemember)
	}
	res, rawSession := login(false)
	if strings.Contains(rawSession, "Max-Age=") || strings.Contains(rawSession, "Expires=") {
		t.Fatalf("session cookie should not persist: %s", rawSession)
	}
	_ = res
	// list + revoke sessions, logout-all keep current
	c := &testClient{t: t, server: ts}
	status, _ := c.do("POST", "/api/auth/login", map[string]any{
		"identifier": "sess@example.com", "password": "mango-tractor-42",
	}, "")
	if status != 200 {
		t.Fatalf("login: %d", status)
	}
	st, sessions := c.doList("GET", "/api/auth/sessions")
	if st != 200 || len(sessions) < 3 {
		t.Fatalf("sessions: %d %v", st, sessions)
	}
	current := 0
	var otherID float64
	for _, raw := range sessions {
		m := raw.(map[string]any)
		if m["current"] == true {
			current++
		} else {
			otherID = m["id"].(float64)
		}
	}
	if current != 1 {
		t.Fatalf("exactly one current session, got %d", current)
	}
	if st, _ := c.do("DELETE", fmt.Sprintf("/api/auth/sessions/%d", int64(otherID)), nil, ""); st != 200 {
		t.Fatalf("revoke: %d", st)
	}
	if st, _ := c.do("POST", "/api/auth/logout-all?keepCurrent=1", nil, ""); st != 200 {
		t.Fatalf("logout-all keep: %d", st)
	}
	_, sessions = c.doList("GET", "/api/auth/sessions")
	if len(sessions) != 1 {
		t.Fatalf("after logout-all keepCurrent: %d sessions", len(sessions))
	}
	if st, _ := c.do("POST", "/api/auth/logout-all", nil, ""); st != 200 {
		t.Fatalf("logout-all: %d", st)
	}
	if st, body := c.do("GET", "/api/me", nil, ""); st != 200 || body["user"] != nil {
		t.Fatalf("me after logout-all: %d %v, want guest probe 200 {user:null}", st, body)
	}
}

func TestPasswordResetAndVerifyFlow(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "reset@example.com", "Reset")
	// forgot: generic response for known and unknown identifiers
	c := &testClient{t: t, server: ts}
	for _, id := range []string{"reset@example.com", "ghost@example.com"} {
		status, body := c.do("POST", "/api/auth/forgot-password", merge(map[string]any{
			"identifier": id,
		}, captchaPayload(t, ts)), "")
		if status != 200 || body["ok"] != true {
			t.Fatalf("forgot %s: %d %v", id, status, body)
		}
	}
	// token was issued (hash at rest); grab a fresh one directly to complete flow
	token, err := s.issueAuthToken(user.userID, "reset", resetTTL)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	_ = s.db.QueryRow(`SELECT token_hash FROM auth_tokens WHERE kind='reset' ORDER BY id DESC LIMIT 1`).Scan(&stored)
	if stored == token || stored == "" {
		t.Fatal("reset token not hashed at rest")
	}
	status, _ := c.do("POST", "/api/auth/reset-password", map[string]any{
		"token": token, "password": "velvet-harbor-789", "confirmPassword": "velvet-harbor-789",
	}, "")
	if status != 200 {
		t.Fatalf("reset: %d", status)
	}
	// single use
	status, _ = c.do("POST", "/api/auth/reset-password", map[string]any{
		"token": token, "password": "anotherpass789", "confirmPassword": "anotherpass789",
	}, "")
	if status != 400 {
		t.Fatalf("reset reuse: %d", status)
	}
	// old sessions revoked, old password dead, new password works
	if st, body := user.do("GET", "/api/me", nil, ""); st != 200 || body["user"] != nil {
		t.Fatalf("session after reset: %d %v, want guest probe 200 {user:null}", st, body)
	}
	c2 := &testClient{t: t, server: ts}
	if st, _ := c2.do("POST", "/api/auth/login", map[string]any{
		"identifier": "reset@example.com", "password": "mango-tractor-42",
	}, ""); st != 401 {
		t.Fatalf("old password: %d", st)
	}
	if st, _ := c2.do("POST", "/api/auth/login", map[string]any{
		"identifier": "reset@example.com", "password": "velvet-harbor-789",
	}, ""); st != 200 {
		t.Fatalf("new password: %d", st)
	}
	// email verification token
	vtoken, err := s.issueAuthToken(user.userID, "verify", verifyTTL)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := c.do("POST", "/api/auth/verify-email", map[string]any{"token": vtoken}, ""); st != 200 {
		t.Fatalf("verify: %d", st)
	}
	var verified int
	_ = s.db.QueryRow(`SELECT email_verified FROM users WHERE id=?`, user.userID).Scan(&verified)
	if verified != 1 {
		t.Fatal("email not marked verified")
	}
}

func TestSecureCookieBehindTunnel(t *testing.T) {
	_, ts := newTestServer(t)
	signup(t, ts, "tunnel@example.com", "Tunnel")
	req, _ := http.NewRequest("POST", ts.URL+"/api/auth/login",
		strings.NewReader(`{"identifier":"tunnel@example.com","password":"mango-tractor-42"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-Proto", "https")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_, _ = io.ReadAll(res.Body)
	found := false
	for _, cookie := range res.Cookies() {
		if cookie.Name == sessionCookie {
			found = true
			if !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" {
				t.Fatalf("cookie flags behind tunnel: %+v raw=%s", cookie, cookie.Raw)
			}
		}
	}
	if !found {
		t.Fatal("no session cookie")
	}
}
