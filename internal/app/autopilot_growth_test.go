package app

// Tests for autopilot_growth.go. The routes are not wired into
// Handler() yet (the caller registers them), so each test mounts
// registerAutopilotGrowthRoutes on its own mux against the same
// Server/DB; session cookies from signup work across both servers.

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func agMuxServer(t *testing.T, s *Server) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	s.registerAutopilotGrowthRoutes(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// agClient rebinds a signed-up testClient to the growth-routes server,
// keeping its session cookie.
func agClient(c *testClient, ts *httptest.Server) *testClient {
	return &testClient{t: c.t, server: ts, cookie: c.cookie, userID: c.userID}
}

func agGetRaw(t *testing.T, url string) (int, string) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func agExec(t *testing.T, s *Server, query string, args ...any) int64 {
	t.Helper()
	res, err := s.db.Exec(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func agMakePublicFreelancer(t *testing.T, s *Server, userID int64, username, serviceTitle string) int64 {
	t.Helper()
	agExec(t, s, `UPDATE users SET username=? WHERE id=?`, username, userID)
	agExec(t, s, `INSERT INTO freelancer_profiles(user_id,headline,about,skills_json,availability)
		VALUES(?, 'Go developer', 'I build things', '["Go","React"]', 'available')`, userID)
	return agExec(t, s, `INSERT INTO services(freelancer_id,title,description,skills_json,price_kobo,delivery_days,status)
		VALUES(?, ?, 'A service', '["Go"]', 500000, 3, 'active')`, userID, serviceTitle)
}

// Public surfaces must exclude test, demo, banned and non-discoverable
// accounts, never leak emails, and testimonials must be real contract
// reviews (stars>=4, both parties public) only.
func TestAutopilotPublicPrivacy(t *testing.T) {
	s, ts := newTestServer(t)
	_ = signup(t, ts, "admin@gmail.com", "Admin") // first user = admin
	real := signup(t, ts, "real.user@gmail.com", "Real User")
	throwaway := signup(t, ts, "verify123@example.com", "Verify Test") // is_test=1
	banned := signup(t, ts, "banned@gmail.com", "Banned User")
	private := signup(t, ts, "private@gmail.com", "Private User")
	client := signup(t, ts, "client@gmail.com", "Client One")
	agExec(t, s, `UPDATE users SET username='clientone' WHERE id=?`, client.userID)

	realService := agMakePublicFreelancer(t, s, real.userID, "realdev", "Real Service")
	testService := agMakePublicFreelancer(t, s, throwaway.userID, "throwaway", "Test Service")
	agMakePublicFreelancer(t, s, banned.userID, "banneddev", "Banned Service")
	agMakePublicFreelancer(t, s, private.userID, "privatedev", "Private Service")
	agExec(t, s, `UPDATE users SET is_banned=1 WHERE id=?`, banned.userID)
	agExec(t, s, `UPDATE users SET privacy_visibility='private' WHERE id=?`, private.userID)

	// Demo seed account (seed.go shape): demo_* username + demo domain.
	demoID := agExec(t, s, `INSERT INTO users(email,name,password_hash,username,email_verified)
		VALUES('demo_growth@demo.kudicircle.local','Demo Growth (Demo)','x','demo_growth',1)`)
	demoService := agMakePublicFreelancer(t, s, demoID, "demo_growth", "Demo Service")

	agExec(t, s, `INSERT INTO portfolio_items(user_id,title,description) VALUES(?, 'Site', 'A site')`, real.userID)
	agExec(t, s, `INSERT INTO service_images(service_id,image_url,sort) VALUES(?, '/uploads/real.png', 0)`, realService)
	realJob := agExec(t, s, `INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,status)
		VALUES(?, 'Real Job', 'Desc', '["Go"]', 500000, 'open')`, real.userID)
	agExec(t, s, `INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,status)
		VALUES(?, 'Test Job', 'Desc', '["Go"]', 500000, 'open')`, throwaway.userID)

	// Reviews: one genuine 5-star, one 2-star (below testimonial bar),
	// one 5-star from a test reviewer (must never surface).
	mkReview := func(reviewerID int64, stars int, body string) {
		contractID := agExec(t, s, `INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status)
			VALUES('job', ?, ?, 'Work', 500000, 1000, 'completed')`, reviewerID, real.userID)
		agExec(t, s, `INSERT INTO contract_reviews(contract_id,reviewer_id,reviewee_id,stars,body)
			VALUES(?, ?, ?, ?, ?)`, contractID, reviewerID, real.userID, stars, body)
	}
	mkReview(client.userID, 5, "Great work, delivered early.")
	mkReview(client.userID, 2, "Meh, quite slow.")
	mkReview(throwaway.userID, 5, "Fake praise from a test account.")

	gts := agMuxServer(t, s)

	status, body := agGetRaw(t, gts.URL+"/api/public/freelancers")
	if status != 200 {
		t.Fatalf("public freelancers = %d %s", status, body)
	}
	if !strings.Contains(body, `"username":"realdev"`) {
		t.Fatalf("real freelancer missing: %s", body)
	}
	for _, leak := range []string{"throwaway", "demo_growth", "banneddev", "privatedev",
		"real.user@gmail.com", "example.com", `"email"`} {
		if strings.Contains(body, leak) {
			t.Fatalf("public freelancers leaked %q: %s", leak, body)
		}
	}

	status, body = agGetRaw(t, gts.URL+"/api/public/freelancers/realdev")
	if status != 200 || !strings.Contains(body, `"portfolioCount":1`) ||
		!strings.Contains(body, `"completedCount":3`) ||
		!strings.Contains(body, "/uploads/real.png") ||
		!strings.Contains(body, "Great work, delivered early.") {
		t.Fatalf("public freelancer detail = %d %s", status, body)
	}
	if strings.Contains(body, "Fake praise") || strings.Contains(body, `"email"`) {
		t.Fatalf("detail leaked test review/email: %s", body)
	}
	for _, username := range []string{"throwaway", "demo_growth", "banneddev", "privatedev", "nosuchuser"} {
		if status, _ := agGetRaw(t, gts.URL+"/api/public/freelancers/"+username); status != 404 {
			t.Fatalf("public freelancer %s = %d, want 404", username, status)
		}
	}

	status, body = agGetRaw(t, gts.URL+"/api/public/services")
	if status != 200 || !strings.Contains(body, "Real Service") {
		t.Fatalf("public services = %d %s", status, body)
	}
	for _, leak := range []string{"Test Service", "Demo Service", "Banned Service", "Private Service", `"email"`} {
		if strings.Contains(body, leak) {
			t.Fatalf("public services leaked %q: %s", leak, body)
		}
	}
	if status, body := agGetRaw(t, fmt.Sprintf("%s/api/public/services/%d", gts.URL, realService)); status != 200 ||
		!strings.Contains(body, `"username":"realdev"`) {
		t.Fatalf("public service detail = %d %s", status, body)
	}
	for _, id := range []int64{testService, demoService, 999999} {
		if status, _ := agGetRaw(t, fmt.Sprintf("%s/api/public/services/%d", gts.URL, id)); status != 404 {
			t.Fatalf("public service %d = %d, want 404", id, status)
		}
	}

	status, body = agGetRaw(t, gts.URL+"/api/public/testimonials")
	if status != 200 || !strings.Contains(body, "Great work, delivered early.") ||
		!strings.Contains(body, `"source":"contract"`) {
		t.Fatalf("testimonials = %d %s", status, body)
	}
	if strings.Contains(body, "Fake praise") || strings.Contains(body, "Meh, quite slow.") {
		t.Fatalf("testimonials included ineligible review: %s", body)
	}

	status, body = agGetRaw(t, gts.URL+"/api/public/sitemap-data")
	if status != 200 ||
		!strings.Contains(body, `"/freelancers/realdev"`) ||
		!strings.Contains(body, fmt.Sprintf(`"/services/%d"`, realService)) ||
		!strings.Contains(body, fmt.Sprintf(`"/share/jobs/%d"`, realJob)) {
		t.Fatalf("sitemap-data = %d %s", status, body)
	}
	for _, leak := range []string{"throwaway", "demo_growth", "privatedev", "banneddev"} {
		if strings.Contains(body, leak) {
			t.Fatalf("sitemap-data leaked %q: %s", leak, body)
		}
	}
}

// SEO HTML must escape user content everywhere (including JSON-LD),
// carry meta/OG/canonical, and 404 for unknown/test accounts.
func TestAutopilotSEOHTMLEscaping(t *testing.T) {
	s, ts := newTestServer(t)
	evil := signup(t, ts, "evil@gmail.com", "Evil User")
	throwaway := signup(t, ts, "seo-test@example.com", "Seo Test")
	serviceID := agMakePublicFreelancer(t, s, evil.userID, "evildev", "Real Service")
	agMakePublicFreelancer(t, s, throwaway.userID, "seotest", "Test Service")
	agExec(t, s, `UPDATE users SET name=? WHERE id=?`,
		`Eve <script>alert(1)</script> "Quotes"`, evil.userID)
	agExec(t, s, `UPDATE freelancer_profiles SET headline=?,about=? WHERE user_id=?`,
		`Dev <img src=x onerror=alert(2)>`, `About </script><script>alert(3)</script> & more`, evil.userID)
	agExec(t, s, `UPDATE services SET title=?,description=? WHERE id=?`,
		`Logo <script>alert(4)</script> pack`, `Desc with "quotes" & <tags>`, serviceID)

	gts := agMuxServer(t, s)

	status, body := agGetRaw(t, gts.URL+"/freelancers/evildev")
	if status != 200 {
		t.Fatalf("seo freelancer = %d %s", status, body)
	}
	for _, want := range []string{"&lt;script&gt;alert(1)&lt;/script&gt;",
		`property="og:title"`, `rel="canonical"`, "application/ld+json",
		`"@type":"Person"`, "/@evildev"} {
		if !strings.Contains(body, want) {
			t.Fatalf("seo freelancer missing %q: %s", want, body)
		}
	}
	for _, leak := range []string{"<script>alert(1)", "<script>alert(3)",
		"onerror=alert(2)>", "</script><script>"} {
		if strings.Contains(body, leak) {
			t.Fatalf("seo freelancer leaked unescaped %q: %s", leak, body)
		}
	}

	status, body = agGetRaw(t, fmt.Sprintf("%s/services/%d", gts.URL, serviceID))
	if status != 200 {
		t.Fatalf("seo service = %d %s", status, body)
	}
	for _, want := range []string{"&lt;script&gt;alert(4)&lt;/script&gt;",
		`"@type":"Service"`, `"priceCurrency":"NGN"`, `"price":"5000.00"`,
		fmt.Sprintf("/share/services/%d", serviceID), "/freelancers/evildev"} {
		if !strings.Contains(body, want) {
			t.Fatalf("seo service missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, "<script>alert(4)") {
		t.Fatalf("seo service leaked unescaped title: %s", body)
	}

	for _, path := range []string{"/freelancers/nosuchuser", "/freelancers/seotest",
		"/services/999999", "/services/notanumber"} {
		if status, body := agGetRaw(t, gts.URL+path); status != 404 ||
			!strings.Contains(body, "noindex") {
			t.Fatalf("seo %s = %d, want 404 noindex: %s", path, status, body)
		}
	}
}

// Digest: opt-in only, verified only, 6-day skip unless force, and an
// SMTP-unconfigured send counts as skipped without stamping last_sent_at.
func TestAutopilotJobsDigest(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "digest-admin@gmail.com", "Digest Admin")
	opted := signup(t, ts, "opted@gmail.com", "Opted User")
	_ = signup(t, ts, "notopted@gmail.com", "Not Opted")
	unverified := signup(t, ts, "unverified@gmail.com", "Unverified User")
	agExec(t, s, `UPDATE users SET email_verified=1 WHERE id=?`, opted.userID)
	agExec(t, s, `UPDATE users SET email_verified=0 WHERE id=?`, unverified.userID)
	agExec(t, s, `INSERT INTO freelancer_profiles(user_id,headline,skills_json)
		VALUES(?, 'Go dev', '["Go"]')`, opted.userID)
	agExec(t, s, `INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,status)
		VALUES(?, 'Build a Go API', 'Desc', '["Go"]', 750000, 'open')`, admin.userID)

	gts := agMuxServer(t, s)
	adminC, optedC, unverifiedC := agClient(admin, gts), agClient(opted, gts), agClient(unverified, gts)

	if status, body := optedC.do("GET", "/api/me/jobs-digest", nil, ""); status != 200 || body["enabled"] != false {
		t.Fatalf("digest pref default = %d %v, want enabled=false", status, body)
	}
	if status, body := optedC.do("PUT", "/api/me/jobs-digest", map[string]any{"enabled": true}, ""); status != 200 || body["enabled"] != true {
		t.Fatalf("digest opt-in = %d %v", status, body)
	}
	if status, _ := unverifiedC.do("PUT", "/api/me/jobs-digest", map[string]any{"enabled": true}, ""); status != 200 {
		t.Fatalf("unverified opt-in = %d", status)
	}
	// Non-admins cannot trigger a run.
	if status, _ := optedC.do("POST", "/api/admin/jobs-digest/run", map[string]any{}, ""); status != 403 {
		t.Fatalf("non-admin digest run = %d, want 403", status)
	}

	var mu sync.Mutex
	var mails []string
	sendOK := true
	old := sendPlainEmailFn
	sendPlainEmailFn = func(to, subject, body string, extra map[string]string) (bool, error) {
		mu.Lock()
		mails = append(mails, to+"|"+subject+"|"+body)
		mu.Unlock()
		return sendOK, nil
	}
	defer func() { sendPlainEmailFn = old }()

	status, body := adminC.do("POST", "/api/admin/jobs-digest/run", map[string]any{"force": false}, "")
	if status != 200 || body["sent"] != float64(1) {
		t.Fatalf("digest run = %d %v, want sent=1 (opted+verified only)", status, body)
	}
	mu.Lock()
	if len(mails) != 1 || !strings.HasPrefix(mails[0], "opted@gmail.com|") ||
		!strings.Contains(mails[0], "Build a Go API") ||
		!strings.Contains(mails[0], "matches your skills: Go") ||
		!strings.Contains(mails[0], "unsubscribe") {
		t.Fatalf("digest mails = %v", mails)
	}
	mu.Unlock()
	var lastSent string
	if err := s.db.QueryRow(`SELECT last_sent_at FROM jobs_digest_prefs WHERE user_id=?`, opted.userID).
		Scan(&lastSent); err != nil || lastSent == "" {
		t.Fatalf("last_sent_at = %q err=%v, want stamped", lastSent, err)
	}

	// Sent <6 days ago: skipped without force, sent with force.
	if _, body := adminC.do("POST", "/api/admin/jobs-digest/run", map[string]any{"force": false}, ""); body["sent"] != float64(0) {
		t.Fatalf("digest re-run = %v, want sent=0 (too recent)", body)
	}
	if _, body := adminC.do("POST", "/api/admin/jobs-digest/run", map[string]any{"force": true}, ""); body["sent"] != float64(1) {
		t.Fatalf("digest force run = %v, want sent=1", body)
	}

	// SMTP unconfigured: sent=false counts as skipped and must NOT
	// stamp last_sent_at, so the next run retries.
	agExec(t, s, `UPDATE jobs_digest_prefs SET last_sent_at='' WHERE user_id=?`, opted.userID)
	mu.Lock()
	mails = nil
	mu.Unlock()
	sendOK = false
	if _, body := adminC.do("POST", "/api/admin/jobs-digest/run", map[string]any{"force": true}, ""); body["sent"] != float64(0) ||
		body["skipped"] == float64(0) {
		t.Fatalf("digest no-SMTP run = %v, want sent=0 skipped>0", body)
	}
	if err := s.db.QueryRow(`SELECT last_sent_at FROM jobs_digest_prefs WHERE user_id=?`, opted.userID).
		Scan(&lastSent); err != nil || lastSent != "" {
		t.Fatalf("last_sent_at after no-SMTP = %q err=%v, want untouched ''", lastSent, err)
	}
	// The cron entry point agrees.
	if sent, skipped := s.runJobsDigest(true); sent != 0 || skipped == 0 {
		t.Fatalf("runJobsDigest = (%d,%d), want (0,>0) without SMTP", sent, skipped)
	}
}

// Job matches: scored by skill overlap, own/closed/non-matching jobs
// excluded; scan respects the opt-in pref and dedupes notifications.
func TestAutopilotJobMatches(t *testing.T) {
	s, ts := newTestServer(t)
	freelancer := signup(t, ts, "matcher@gmail.com", "Matcher")
	client := signup(t, ts, "poster@gmail.com", "Poster")
	agExec(t, s, `INSERT INTO freelancer_profiles(user_id,headline,skills_json)
		VALUES(?, 'Dev', '["Go","React"]')`, freelancer.userID)
	mkJob := func(clientID int64, title, skills, status string) int64 {
		return agExec(t, s, `INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,status)
			VALUES(?, ?, 'Desc', ?, 500000, ?)`, clientID, title, skills, status)
	}
	jobA := mkJob(client.userID, "Go and React app", `["go","React","SQL"]`, "open") // score 2
	jobB := mkJob(client.userID, "React landing", `["React"]`, "open")               // score 1
	mkJob(client.userID, "Python script", `["Python"]`, "open")                      // no overlap
	mkJob(freelancer.userID, "My own Go job", `["Go"]`, "open")                      // own job
	mkJob(client.userID, "Closed Go job", `["Go"]`, "closed")                        // not open

	gts := agMuxServer(t, s)
	fc := agClient(freelancer, gts)

	status, body := fc.do("GET", "/api/me/job-matches", nil, "")
	if status != 200 {
		t.Fatalf("job matches = %d %v", status, body)
	}
	matches, _ := body["matches"].([]any)
	if len(matches) != 2 {
		t.Fatalf("matches = %v, want exactly jobA and jobB", matches)
	}
	first, _ := matches[0].(map[string]any)
	second, _ := matches[1].(map[string]any)
	if first["jobId"] != float64(jobA) || first["score"] != float64(2) ||
		second["jobId"] != float64(jobB) || second["score"] != float64(1) {
		t.Fatalf("match order/scores = %v, want A(2) then B(1)", matches)
	}

	// Alerts default off: scan creates nothing.
	if status, body := fc.do("GET", "/api/me/job-alerts", nil, ""); status != 200 || body["enabled"] != false {
		t.Fatalf("job alerts default = %d %v, want enabled=false", status, body)
	}
	if status, body := fc.do("POST", "/api/me/job-matches/scan", map[string]any{}, ""); status != 200 ||
		body["created"] != float64(0) || body["enabled"] != false {
		t.Fatalf("scan while off = %d %v, want created=0", status, body)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='job_alert'`, freelancer.userID); n != 0 {
		t.Fatalf("job_alert notifications while off = %d, want 0", n)
	}

	// Opt in: first scan notifies both, second scan dedupes.
	if status, body := fc.do("PUT", "/api/me/job-alerts", map[string]any{"enabled": true}, ""); status != 200 || body["enabled"] != true {
		t.Fatalf("job alerts opt-in = %d %v", status, body)
	}
	if status, body := fc.do("POST", "/api/me/job-matches/scan", map[string]any{}, ""); status != 200 ||
		body["created"] != float64(2) {
		t.Fatalf("first scan = %d %v, want created=2", status, body)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='job_alert'`, freelancer.userID); n != 2 {
		t.Fatalf("job_alert notifications = %d, want 2", n)
	}
	if status, body := fc.do("POST", "/api/me/job-matches/scan", map[string]any{}, ""); status != 200 ||
		body["created"] != float64(0) {
		t.Fatalf("second scan = %d %v, want created=0 (deduped)", status, body)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='job_alert'`, freelancer.userID); n != 2 {
		t.Fatalf("job_alert notifications after rescan = %d, want still 2", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM job_match_alerts WHERE user_id=?`, freelancer.userID); n != 2 {
		t.Fatalf("job_match_alerts rows = %d, want 2", n)
	}
}
