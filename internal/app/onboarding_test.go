package app

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func onboardingSteps(t *testing.T, body map[string]any) map[string]bool {
	t.Helper()
	steps, ok := body["steps"].([]any)
	if !ok || len(steps) != 5 { // 4 core + optional escrow_game (excluded from totals)
		t.Fatalf("steps missing/wrong: %v", body)
	}
	out := map[string]bool{}
	for _, raw := range steps {
		step := raw.(map[string]any)
		out[step["key"].(string)] = step["done"].(bool)
	}
	return out
}

func TestOnboardingChecklistRealState(t *testing.T) {
	s, ts := newTestServer(t)
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("GET", "/api/me/onboarding", nil, ""); status != 401 {
		t.Fatalf("anon onboarding = %d, want 401", status)
	}

	user := signup(t, ts, "new@test.chat", "New User")
	status, body := user.do("GET", "/api/me/onboarding", nil, "")
	if status != 200 {
		t.Fatalf("onboarding: %d %v", status, body)
	}
	done := onboardingSteps(t, body)
	for key, isDone := range done {
		if isDone {
			t.Fatalf("fresh user step %s already done: %v", key, body)
		}
	}
	if body["completed"].(float64) != 0 || body["total"].(float64) != 4 ||
		body["percent"].(float64) != 0 || body["allDone"].(bool) || body["dismissed"].(bool) {
		t.Fatalf("fresh onboarding state wrong: %v", body)
	}

	// Verify email + freelancer profile + active service flip three steps.
	if _, err := s.db.Exec(`UPDATE users SET email_verified=1 WHERE id=?`, user.userID); err != nil {
		t.Fatal(err)
	}
	makeFreelancerWithService(t, user, "50000")
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	done = onboardingSteps(t, body)
	if !done["verify_email"] || !done["freelancer_profile"] || !done["list_service"] || done["apply_job"] {
		t.Fatalf("steps after profile+service wrong: %v", done)
	}
	if body["completed"].(float64) != 3 || body["percent"].(float64) != 75 {
		t.Fatalf("progress wrong: %v", body)
	}

	// Applying to someone else's job completes the checklist; withdrawing
	// un-completes it (state is real, not a one-way flag).
	client := signup(t, ts, "client@test.chat", "Client")
	status, job := client.do("POST", "/api/jobs", map[string]any{
		"title": "Logo design", "description": "Need a logo", "skills": []string{"Design"},
		"budget": "80000", "deadline": "",
	}, "")
	if status != 201 {
		t.Fatalf("create job: %d %v", status, job)
	}
	jobID := int64(job["id"].(float64))
	status, prop := user.do("POST", "/api/jobs/"+itoa(jobID)+"/proposals", map[string]any{
		"message": "I can do this", "price": "70000", "deliveryDays": 3,
	}, "")
	if status != 201 {
		t.Fatalf("proposal: %d %v", status, prop)
	}
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	if !body["allDone"].(bool) || body["percent"].(float64) != 100 {
		t.Fatalf("allDone expected: %v", body)
	}
	propID := int64(prop["id"].(float64))
	if status, _ := user.do("PATCH", "/api/proposals/"+itoa(propID),
		map[string]any{"status": "withdrawn"}, ""); status != 200 {
		t.Fatalf("withdraw: %d", status)
	}
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	if onboardingSteps(t, body)["apply_job"] {
		t.Fatalf("withdrawn proposal still counts as applied: %v", body)
	}

	// Dismiss persists per-user and can be undone.
	if status, body := user.do("POST", "/api/me/onboarding/dismiss", map[string]any{}, ""); status != 200 || !body["dismissed"].(bool) {
		t.Fatalf("dismiss: %d %v", status, body)
	}
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	if !body["dismissed"].(bool) {
		t.Fatalf("dismissal did not persist: %v", body)
	}
	_, other := client.do("GET", "/api/me/onboarding", nil, "")
	if other["dismissed"].(bool) {
		t.Fatalf("dismissal leaked to another user: %v", other)
	}
	if status, body := user.do("POST", "/api/me/onboarding/dismiss",
		map[string]any{"dismissed": false}, ""); status != 200 || body["dismissed"].(bool) {
		t.Fatalf("un-dismiss: %d %v", status, body)
	}
}

// --- share meta pages ---

const testIndexHTML = `<!doctype html><html><head>
<title>KudiCircle — Freelance Jobs, Hire Freelancers &amp; Escrow in Nigeria</title>
<meta name="description" content="static description" />
<link rel="canonical" href="https://kudicircle.example/" />
<meta property="og:title" content="static og title" />
<meta property="og:description" content="static og description" />
<meta property="og:image" content="https://kudicircle.example/icons/icon-512.png" />
<meta name="twitter:title" content="static twitter title" />
</head><body><div id="root"></div></body></html>`

func writeTestIndex(t *testing.T, s *Server) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.webDir, "index.html"), []byte(testIndexHTML), 0o644); err != nil {
		t.Fatal(err)
	}
}

func getPage(t *testing.T, url string) (int, string, http.Header) {
	t.Helper()
	res, err := http.Get(url) //nolint:bodyclose // closed below
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw), res.Header
}

func TestShareMetaJobServiceProfile(t *testing.T) {
	s, ts := newTestServer(t)
	writeTestIndex(t, s)

	freelancer := signup(t, ts, "free@test.chat", "Ada <script>alert(1)</script>")
	serviceID := makeFreelancerWithService(t, freelancer, "50000")
	client := signup(t, ts, "buyer@test.chat", "Buyer")
	status, job := client.do("POST", "/api/jobs", map[string]any{
		"title": `Build a "landing" page`, "description": "Fast & clean <b>site</b>",
		"skills": []string{"React"}, "budget": "120000", "deadline": "",
	}, "")
	if status != 201 {
		t.Fatalf("create job: %d %v", status, job)
	}
	jobID := int64(job["id"].(float64))

	// Job card: title/budget in og:title, escaped, static tags replaced.
	status, page, header := getPage(t, ts.URL+"/share/jobs/"+itoa(jobID))
	if status != 200 {
		t.Fatalf("share job: %d", status)
	}
	if !strings.Contains(page, `property="og:title" content="Build a &#34;landing&#34; page · ₦120,000 — KudiCircle Jobs"`) {
		t.Fatalf("job og:title wrong:\n%s", page)
	}
	if strings.Contains(page, "static og title") || strings.Contains(page, "kudicircle.example") {
		t.Fatalf("static meta not replaced:\n%s", page)
	}
	if strings.Count(page, `property="og:title"`) != 1 {
		t.Fatalf("duplicate og:title:\n%s", page)
	}
	if !strings.Contains(page, `property="og:url" content="`+ts.URL+"/share/jobs/"+itoa(jobID)+`"`) {
		t.Fatalf("job og:url wrong:\n%s", page)
	}
	if header.Get("Cache-Control") != "no-cache" || header.Get("ETag") == "" {
		t.Fatalf("share page cache headers wrong: %v", header)
	}

	// Service card.
	_, page, _ = getPage(t, ts.URL+"/share/services/"+itoa(serviceID))
	if !strings.Contains(page, "— KudiCircle Services") || !strings.Contains(page, "₦50,000") {
		t.Fatalf("service card wrong:\n%s", page)
	}

	// Profile card: name is escaped (no raw <script> from user data).
	_, page, _ = getPage(t, ts.URL+"/share/profile/"+itoa(freelancer.userID))
	if strings.Contains(page, "<script>alert(1)</script>") {
		t.Fatalf("profile card has unescaped user HTML:\n%s", page)
	}
	if !strings.Contains(page, "&lt;script&gt;") || !strings.Contains(page, "Web designer") {
		t.Fatalf("profile card wrong:\n%s", page)
	}
	// Email must never appear in a card.
	if strings.Contains(page, "free@test.chat") {
		t.Fatalf("profile card leaks email:\n%s", page)
	}

	// Private profile, closed job, paused service and missing ids all get
	// the generic card (no existence/privacy leak), still 200.
	if _, err := s.db.Exec(`UPDATE users SET privacy_visibility='private' WHERE id=?`, freelancer.userID); err != nil {
		t.Fatal(err)
	}
	_, page, _ = getPage(t, ts.URL+"/share/profile/"+itoa(freelancer.userID))
	if strings.Contains(page, "Web designer") || !strings.Contains(page, "Escrow in Nigeria") {
		t.Fatalf("private profile leaked into card:\n%s", page)
	}
	if _, err := s.db.Exec(`UPDATE jobs SET status='closed' WHERE id=?`, jobID); err != nil {
		t.Fatal(err)
	}
	_, page, _ = getPage(t, ts.URL+"/share/jobs/"+itoa(jobID))
	if strings.Contains(page, "landing") || !strings.Contains(page, "Escrow in Nigeria") {
		t.Fatalf("closed job leaked into card:\n%s", page)
	}
	if _, err := s.db.Exec(`UPDATE services SET status='paused' WHERE id=?`, serviceID); err != nil {
		t.Fatal(err)
	}
	_, page, _ = getPage(t, ts.URL+"/share/services/"+itoa(serviceID))
	if strings.Contains(page, "KudiCircle Services") {
		t.Fatalf("paused service leaked into card:\n%s", page)
	}
	status, page, _ = getPage(t, ts.URL+"/share/jobs/999999")
	if status != 200 || !strings.Contains(page, "Escrow in Nigeria") {
		t.Fatalf("missing job should be generic 200, got %d:\n%s", status, page)
	}
}

func TestShareMetaReferralRoot(t *testing.T) {
	s, ts := newTestServer(t)
	writeTestIndex(t, s)
	inviter := signup(t, ts, "inviter@test.chat", "Inviter")
	_, refs := inviter.do("GET", "/api/me/referrals", nil, "")
	code, _ := refs["code"].(string)
	if code == "" {
		t.Fatalf("no referral code: %v", refs)
	}

	_, page, _ := getPage(t, ts.URL+"/?ref="+code)
	if !strings.Contains(page, "Inviter invited you to KudiCircle") ||
		!strings.Contains(page, "both earn ₦500") {
		t.Fatalf("referral card wrong:\n%s", page)
	}
	if !strings.Contains(page, `<div id="root"></div>`) {
		t.Fatalf("SPA shell missing:\n%s", page)
	}

	// Unknown code and plain root both serve the generic shell.
	for _, path := range []string{"/?ref=NOPE1234", "/"} {
		status, page, _ := getPage(t, ts.URL+path)
		if status != 200 || !strings.Contains(page, "Escrow in Nigeria") ||
			strings.Contains(page, "invited you") {
			t.Fatalf("root %s wrong: %d\n%s", path, status, page)
		}
	}

	// A private inviter's name is not put on the card.
	if _, err := s.db.Exec(`UPDATE users SET privacy_visibility='friends' WHERE id=?`, inviter.userID); err != nil {
		t.Fatal(err)
	}
	_, page, _ = getPage(t, ts.URL+"/?ref="+code)
	if strings.Contains(page, "Inviter invited") {
		t.Fatalf("private inviter leaked:\n%s", page)
	}
}

func TestShareImageURLAllowlist(t *testing.T) {
	s, _ := newTestServer(t)
	req, _ := http.NewRequest("GET", "https://kudi.example/share/jobs/1", nil)
	req.Host = "kudi.example"
	req.Header.Set("X-Forwarded-Proto", "https")
	cases := map[string]string{
		"/uploads/abc.png":            "https://kudi.example/uploads/abc.png",
		"/icons/icon-192.png":         "https://kudi.example/icons/icon-192.png",
		"https://cdn.example/x.png":   "https://cdn.example/x.png",
		"":                            "https://kudi.example/icons/icon-512.png",
		"javascript:alert(1)":         "https://kudi.example/icons/icon-512.png",
		"data:image/png;base64,AAAA":  "https://kudi.example/icons/icon-512.png",
		"//evil.example/x.png":        "https://kudi.example/icons/icon-512.png",
		"/uploads/x.png\" onerror=\"": "https://kudi.example/icons/icon-512.png",
		"/etc/passwd":                 "https://kudi.example/icons/icon-512.png",
	}
	for in, want := range cases {
		if got := s.shareImageURL(req, in); got != want {
			t.Errorf("shareImageURL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := formatNairaOG(123456789); got != "₦1,234,567.89" {
		t.Errorf("formatNairaOG = %q", got)
	}
	if got := formatNairaOG(5000000); got != "₦50,000" {
		t.Errorf("formatNairaOG = %q", got)
	}
}

// Social sign-ups (has_password=0) get step 5 "set_password" on the
// Getting Started card; it disappears once a password is set or skipped,
// and password sign-ups never see it.
func TestOnboardingSetPasswordStep(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "social@test.chat", "Social User")

	// Password sign-up: only the original four steps.
	_, body := user.do("GET", "/api/me/onboarding", nil, "")
	if body["total"].(float64) != 4 {
		t.Fatalf("password user total = %v, want 4", body["total"])
	}

	// Simulate a GitHub/Google sign-up: no password yet.
	if _, err := s.db.Exec(`UPDATE users SET has_password=0,password_hash='',email_verified=1 WHERE id=?`, user.userID); err != nil {
		t.Fatal(err)
	}
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	steps := body["steps"].([]any)
	if len(steps) != 6 || body["total"].(float64) != 5 {
		t.Fatalf("social user steps = %d total %v, want 6 steps / total 5 (game excluded)", len(steps), body["total"])
	}
	last := steps[5].(map[string]any)
	if last["key"] != "set_password" || last["target"] != "set_password" || last["done"].(bool) {
		t.Fatalf("step 5 wrong: %v", last)
	}
	if body["allDone"].(bool) {
		t.Fatalf("allDone with password step pending: %v", body)
	}

	// Setting a password via the secure endpoint removes the step.
	if status, resp := user.do("POST", "/api/auth/set-password", map[string]any{
		"password": "NewPass123", "confirmPassword": "NewPass123",
	}, ""); status != 200 {
		t.Fatalf("set-password: %d %v", status, resp)
	}
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	if body["total"].(float64) != 4 {
		t.Fatalf("after set-password total = %v, want 4 (step gone)", body["total"])
	}
	for _, raw := range body["steps"].([]any) {
		if raw.(map[string]any)["key"] == "set_password" {
			t.Fatalf("set_password step still shown after password set: %v", body)
		}
	}

	// Skip path: another social user skips; step gone, still no password.
	skipper := signup(t, ts, "skipper@test.chat", "Skipper")
	if _, err := s.db.Exec(`UPDATE users SET has_password=0,password_hash='' WHERE id=?`, skipper.userID); err != nil {
		t.Fatal(err)
	}
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("POST", "/api/me/onboarding/skip-password", nil, ""); status != 401 {
		t.Fatalf("anon skip-password = %d, want 401", status)
	}
	if status, body := skipper.do("POST", "/api/me/onboarding/skip-password", nil, ""); status != 200 || body["total"].(float64) != 4 {
		t.Fatalf("skip-password: %d %v", status, body)
	}
	var hasPassword int
	if err := s.db.QueryRow(`SELECT has_password FROM users WHERE id=?`, skipper.userID).Scan(&hasPassword); err != nil || hasPassword != 0 {
		t.Fatalf("skip must not create a password: has_password=%d err=%v", hasPassword, err)
	}
	_, body = skipper.do("GET", "/api/me/onboarding", nil, "")
	if body["total"].(float64) != 4 {
		t.Fatalf("skipped step reappeared: %v", body)
	}
}
