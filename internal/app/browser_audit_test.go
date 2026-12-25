package app

// Browser-audit fixes (16 Dec 2026): real 404 status for unknown
// routes (no soft-404), public /jobs data, emailed-code CAPTCHA
// alternative, remember-me opt-in only.

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestKnownSPARoutes(t *testing.T) {
	for _, path := range []string{"/", "/login", "/signup/", "/jobs", "/people", "/@ahmad_dev", "/profile/ahmad_dev", "/settings/profile", "/settings/profile/"} {
		if !isKnownSPARoute(path) {
			t.Errorf("%s should be a known SPA route", path)
		}
	}
	for _, path := range []string{"/nope", "/login/extra", "/jobs/123", "/@bad-name", "/admin", "/share/jobs/1", "/settings", "/settings/other"} {
		if isKnownSPARoute(path) {
			t.Errorf("%s should NOT be a known SPA route (must 404)", path)
		}
	}
}

func TestUnknownRouteServesShellWith404(t *testing.T) {
	s, ts := newTestServer(t)
	if err := os.WriteFile(filepath.Join(s.webDir, "index.html"),
		[]byte("<!doctype html><title>KudiCircle</title>shell"), 0o644); err != nil {
		t.Fatal(err)
	}
	get := func(path string) (int, http.Header, string) {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, string(body)
	}
	// Unknown extensionless path: SPA shell (renders NotFound) but a
	// real 404 status + noindex — never a soft-404 200.
	status, header, body := get("/definitely-not-a-page")
	if status != http.StatusNotFound {
		t.Fatalf("unknown route status = %d, want 404", status)
	}
	if !strings.Contains(body, "shell") {
		t.Fatalf("unknown route should serve the SPA shell, got %q", body)
	}
	if header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("404 shell must be noindex, got %q", header.Get("X-Robots-Tag"))
	}
	// Known deep links stay 200.
	for _, path := range []string{"/login", "/signup", "/jobs", "/people", "/@someone"} {
		if status, _, _ := get(path); status != http.StatusOK {
			t.Errorf("%s status = %d, want 200", path, status)
		}
	}
}

func TestPublicJobsExcludesPrivateAndClosed(t *testing.T) {
	s, ts := newTestServer(t)
	mkUser := func(email, username string, banned, test int, deactivated string) int64 {
		res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,is_banned,is_test,deactivated_at)
VALUES(?,?, 'x', ?, ?, ?, ?)`, email, "Client "+username, username, banned, test, deactivated)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	good := mkUser("good@client.ng", "goodclient", 0, 0, "")
	banned := mkUser("banned@client.ng", "bannedclient", 1, 0, "")
	testU := mkUser("test@client.ng", "testclient", 0, 1, "")
	deact := mkUser("gone@client.ng", "goneclient", 0, 0, "2026-12-01 00:00:00")
	mkJob := func(client int64, title, status string) {
		if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,status)
VALUES(?,?, 'desc', '["React"]', 5000000, ?)`, client, title, status); err != nil {
			t.Fatal(err)
		}
	}
	mkJob(good, "Open public job", "open")
	mkJob(good, "Closed job", "closed")
	mkJob(banned, "Banned client job", "open")
	mkJob(testU, "Test client job", "open")
	mkJob(deact, "Deactivated client job", "open")

	res, err := http.Get(ts.URL + "/api/public/jobs")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("public jobs status %d: %s", res.StatusCode, raw)
	}
	var out struct {
		Jobs []map[string]any `json:"jobs"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Jobs) != 1 || out.Jobs[0]["title"] != "Open public job" {
		t.Fatalf("expected only the open job from a client in good standing, got %s", raw)
	}
	if strings.Contains(string(raw), "@client.ng") || strings.Contains(string(raw), "email") {
		t.Fatalf("public jobs must never leak emails: %s", raw)
	}
}

func TestCaptchaEmailCodeSignupAlternative(t *testing.T) {
	s, ts := newTestServer(t)
	email := "screenreader@user.ng"
	code := "123456"
	expires := time.Now().Add(10 * time.Minute).UTC().Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`INSERT INTO captcha_email_codes(purpose,email_hash,code_hash,expires_at)
VALUES('signup', ?, ?, ?)`,
		hashToken("captcha-email:"+email), hashToken("signup:"+email+":"+code), expires); err != nil {
		t.Fatal(err)
	}
	c := &testClient{t: t, server: ts}
	// Wrong code first: rejected, attempt counted.
	status, _ := c.do("POST", "/api/auth/signup", map[string]any{
		"email": email, "name": "Screen Reader", "username": "screen_reader",
		"password": "mango-tractor-42", "captchaEmailCode": "000000",
		"website": "", "formStartedAt": time.Now().Add(-3 * time.Second).UnixMilli(),
	}, "")
	if status != 400 {
		t.Fatalf("wrong email code: status %d, want 400", status)
	}
	// Correct code replaces the visual CAPTCHA entirely.
	status, body := c.do("POST", "/api/auth/signup", map[string]any{
		"email": email, "name": "Screen Reader", "username": "screen_reader",
		"password": "mango-tractor-42", "captchaEmailCode": code,
		"website": "", "formStartedAt": time.Now().Add(-3 * time.Second).UnixMilli(),
	}, "")
	if status != 201 {
		t.Fatalf("signup with email code: status %d body %v", status, body)
	}
	// Single-use: the same code cannot sign up a second account.
	status, _ = c.do("POST", "/api/auth/signup", map[string]any{
		"email": email, "name": "Again", "username": "screen_reader2",
		"password": "mango-tractor-42", "captchaEmailCode": code,
		"website": "", "formStartedAt": time.Now().Add(-3 * time.Second).UnixMilli(),
	}, "")
	if status != 400 {
		t.Fatalf("reused email code: status %d, want 400", status)
	}
	// Purpose binding: a signup code never verifies for login.
	if s.verifyCaptchaEmailCode("login", email, code) {
		t.Fatal("signup code verified for login purpose")
	}
	// Issuing endpoint is generic for unknown login identifiers
	// (no account oracle) and rejects bad purposes.
	status, body = c.do("POST", "/api/auth/captcha/email-code", map[string]any{
		"purpose": "login", "identifier": "nobody@nowhere.ng",
	}, "")
	if status != 200 || body["ok"] != true {
		t.Fatalf("generic issue response: %d %v", status, body)
	}
	status, _ = c.do("POST", "/api/auth/captcha/email-code", map[string]any{
		"purpose": "bogus", "identifier": email,
	}, "")
	if status != 400 {
		t.Fatalf("bad purpose: status %d, want 400", status)
	}
}

func TestRememberMeDefaultsOff(t *testing.T) {
	s, ts := newTestServer(t)
	c := signup(t, ts, "remember@user.ng", "Remember User")
	_ = c
	var remember int
	if err := s.db.QueryRow(`SELECT remember FROM sessions ORDER BY rowid DESC LIMIT 1`).Scan(&remember); err != nil {
		t.Fatal(err)
	}
	if remember != 0 {
		t.Fatal("signup without rememberMe must not create a remembered (30-day) session")
	}
	// Explicit opt-in still remembers.
	client := &testClient{t: t, server: ts}
	status, _ := client.do("POST", "/api/auth/login", map[string]any{
		"identifier": "remember@user.ng", "password": "mango-tractor-42", "rememberMe": true,
	}, "")
	if status != 200 {
		t.Fatalf("login status %d", status)
	}
	if err := s.db.QueryRow(`SELECT remember FROM sessions ORDER BY rowid DESC LIMIT 1`).Scan(&remember); err != nil {
		t.Fatal(err)
	}
	if remember != 1 {
		t.Fatal("explicit rememberMe=true should create a remembered session")
	}
}
