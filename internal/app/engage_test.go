package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// loginAs posts a real login with a chosen user-agent (device) and
// returns the status. RemoteAddr is the httptest default for all
// calls, so device changes are what vary here.
func loginAs(t *testing.T, ts *httptest.Server, email, ua string) int {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{
		"identifier": email, "password": "mango-tractor-42",
	})
	req, err := http.NewRequest("POST", ts.URL+"/api/auth/login", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ua)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode
}

func countRows(t *testing.T, s *Server, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Item 9: login alert fires on a new device (in-app + email when
// verified), not on the first login, not again from the same device
// in new-device-only mode, and not when alerts are off.
func TestLoginAlertNewDevice(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "alert@test.chat", "Alert User")
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1 WHERE id=?`, user.userID)
	// New-device-only mode.
	if status, body := user.do("PUT", "/api/security/login-alerts",
		map[string]any{"enabled": true, "newDeviceOnly": true}, ""); status != 200 {
		t.Fatalf("put login alerts = %d %v", status, body)
	}

	var mu sync.Mutex
	var mails []string
	old := sendPlainEmailFn
	sendPlainEmailFn = func(to, subject, body string, extra map[string]string) (bool, error) {
		mu.Lock()
		mails = append(mails, to+"|"+subject+"|"+body)
		mu.Unlock()
		return true, nil
	}
	defer func() { sendPlainEmailFn = old }()

	const phoneUA = "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/120 Mobile Safari/537.36"
	const laptopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120 Safari/537.36"

	if status := loginAs(t, ts, "alert@test.chat", phoneUA); status != 200 {
		t.Fatalf("first login = %d", status)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='login_alert'`, user.userID); n != 0 {
		t.Fatalf("first-ever login alerted (%d), want no baseline alert", n)
	}
	if status := loginAs(t, ts, "alert@test.chat", laptopUA); status != 200 {
		t.Fatalf("new-device login = %d", status)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='login_alert'`, user.userID); n != 1 {
		t.Fatalf("new-device login alerts = %d, want 1", n)
	}
	// Same device again: known now, no second alert.
	if status := loginAs(t, ts, "alert@test.chat", laptopUA); status != 200 {
		t.Fatalf("repeat login = %d", status)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='login_alert'`, user.userID); n != 1 {
		t.Fatalf("repeat known-device alerts = %d, want still 1", n)
	}
	// Alerts off: another new device stays quiet.
	if status, _ := user.do("PUT", "/api/security/login-alerts",
		map[string]any{"enabled": false, "newDeviceOnly": false}, ""); status != 200 {
		t.Fatalf("disable login alerts = %d", status)
	}
	if status := loginAs(t, ts, "alert@test.chat", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) Safari/605"); status != 200 {
		t.Fatalf("alerts-off login = %d", status)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='login_alert'`, user.userID); n != 1 {
		t.Fatalf("alerts-off alerts = %d, want still 1", n)
	}
	// Email went out for the one alert (async; poll briefly).
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(mails)
		mu.Unlock()
		if n >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(mails) != 1 || !strings.Contains(mails[0], "alert@test.chat") ||
		!strings.Contains(mails[0], "new device") {
		t.Fatalf("login alert emails = %v, want one new-device email", mails)
	}
}

// Item 9: push delivery honours per-category push prefs (and the
// in-app pref gates notifyTx), while security push still goes out.
func TestPushPrefsEnforcedAtDelivery(t *testing.T) {
	s, ts := newTestServer(t)
	s.pushAllowLocal = true
	var mu sync.Mutex
	captured := 0
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		captured++
		mu.Unlock()
		w.WriteHeader(201)
	}))
	defer capture.Close()

	subscriber := signup(t, ts, "pushpref@test.chat", "Push Pref")
	actor := signup(t, ts, "pushactor@test.chat", "Push Actor")
	receiver := newPushReceiver(t)
	if status, body := subscriber.do("POST", "/api/push/subscriptions",
		receiver.payload(capture.URL+"/push/1"), ""); status != 201 {
		t.Fatalf("subscribe = %d %v", status, body)
	}
	// Social push off, in-app on.
	if status, body := subscriber.do("PUT", "/api/notifications/prefs", map[string]any{
		"categories": []map[string]any{{"category": "social", "inApp": true, "push": false}},
	}, ""); status != 200 {
		t.Fatalf("put prefs = %d %v", status, body)
	}
	if status, _ := actor.do("POST", fmt.Sprintf("/api/users/%d/poke", subscriber.userID), nil, ""); status != 201 {
		t.Fatalf("poke = %d", status)
	}
	s.dispatchPushQueue()
	mu.Lock()
	if captured != 0 {
		t.Fatalf("push sent despite social push pref off (captured=%d)", captured)
	}
	mu.Unlock()
	// In-app notification still recorded.
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='poke'`, subscriber.userID); n != 1 {
		t.Fatalf("in-app poke notifications = %d, want 1", n)
	}
	// Security kind ignores prefs: login_alert push is delivered.
	s.notifySelf(subscriber.userID, "login_alert", "New sign-in test", 0)
	s.dispatchPushQueue()
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := captured
		mu.Unlock()
		if n >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if captured != 1 {
		t.Fatalf("security push captured = %d, want 1", captured)
	}
}

// Item 10: opt-in digest — default off, content, send, empty skip,
// due logic, signed unsubscribe, cron/admin guards.
func TestEmailDigestFlow(t *testing.T) {
	t.Setenv("DIGEST_CRON_SECRET", "cron-secret-123")
	s, ts := newTestServer(t)
	admin := signup(t, ts, "digest-admin@test.chat", "Digest Admin")
	user := signup(t, ts, "digest@test.chat", "Digest User")
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1 WHERE id=?`, user.userID)

	// Default off.
	status, body := user.do("GET", "/api/me/email-digest", nil, "")
	if status != 200 || body["frequency"] != "off" {
		t.Fatalf("default digest = %d %v, want off", status, body)
	}
	if status, _ := user.do("POST", "/api/me/email-digest/send-now", nil, ""); status != 400 {
		t.Fatalf("send-now while off = %d, want 400", status)
	}
	if status, _ := user.do("PUT", "/api/me/email-digest",
		map[string]any{"frequency": "hourly"}, ""); status != 400 {
		t.Fatalf("bad frequency = %d, want 400", status)
	}
	if status, body := user.do("PUT", "/api/me/email-digest",
		map[string]any{"frequency": "daily"}, ""); status != 200 || body["frequency"] != "daily" {
		t.Fatalf("opt in = %d %v", status, body)
	}

	// Seed a notification + a matching saved search + open job.
	_, _ = s.db.Exec(`INSERT INTO notifications(user_id,actor_id,kind,text,ref_id) VALUES(?,?,'like','Digest Admin liked your post',1)`,
		user.userID, admin.userID)
	if status, body := user.do("POST", "/api/saved-searches", map[string]any{
		"keyword": "logo", "skills": []string{"Design"}, "alerts": true,
	}, ""); status != 201 {
		t.Fatalf("save search = %d %v", status, body)
	}
	if status, body := admin.do("POST", "/api/jobs", map[string]any{
		"title": "Logo design for bakery", "description": "Need a logo",
		"skills": []string{"Design"}, "budget": "50000",
	}, ""); status != 201 {
		t.Fatalf("post job = %d %v", status, body)
	}

	var mu sync.Mutex
	var mails []struct {
		to, subject, body string
		extra             map[string]string
	}
	old := sendPlainEmailFn
	sendPlainEmailFn = func(to, subject, body string, extra map[string]string) (bool, error) {
		mu.Lock()
		mails = append(mails, struct {
			to, subject, body string
			extra             map[string]string
		}{to, subject, body, extra})
		mu.Unlock()
		return true, nil
	}
	defer func() { sendPlainEmailFn = old }()

	// SMTP env only after signup, so verification mail is not
	// attempted against a real host; sending itself is stubbed above.
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_USER", "me@example.com")
	t.Setenv("SMTP_PASS", "app-password")
	res := s.runEmailDigests(false, 0, "https://example.test")
	if res.Sent != 1 {
		t.Fatalf("digest run = %+v, want 1 sent", res)
	}
	mu.Lock()
	if len(mails) != 1 || mails[0].to != "digest@test.chat" ||
		!strings.Contains(mails[0].subject, "daily digest") ||
		!strings.Contains(mails[0].body, "liked your post") ||
		!strings.Contains(mails[0].body, "Logo design for bakery") ||
		!strings.Contains(mails[0].body, "/api/email-digest/unsubscribe?token=v1.") ||
		!strings.Contains(mails[0].extra["List-Unsubscribe"], "unsubscribe?token=") {
		t.Fatalf("digest mail wrong: %+v", mails)
	}
	mu.Unlock()
	// Not due again immediately.
	if res := s.runEmailDigests(false, 0, "https://example.test"); res.Sent != 0 || res.SkippedNotDue != 1 {
		t.Fatalf("second run = %+v, want not-due skip", res)
	}
	// Forced but empty (window now starts at last send): no spam.
	if res := s.runEmailDigests(true, user.userID, "https://example.test"); res.Sent != 0 || res.SkippedEmpty != 1 {
		t.Fatalf("forced empty run = %+v, want empty skip", res)
	}

	// Unsubscribe: tampered token rejected, real token turns it off.
	token := s.digestUnsubscribeToken(user.userID)
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("GET", "/api/email-digest/unsubscribe?token="+token+"x", nil, ""); status != 400 {
		t.Fatalf("tampered unsubscribe = %d, want 400", status)
	}
	if status, _ := anon.do("GET", "/api/email-digest/unsubscribe?token="+token, nil, ""); status != 200 {
		t.Fatalf("unsubscribe = %d, want 200", status)
	}
	if got := s.loadDigestPrefs(user.userID).Frequency; got != "off" {
		t.Fatalf("frequency after unsubscribe = %q, want off", got)
	}

	// Admin trigger: non-admin forbidden, admin allowed.
	if status, _ := user.do("POST", "/api/admin/email-digests/run", map[string]any{}, ""); status != 403 {
		t.Fatalf("non-admin digest run = %d, want 403", status)
	}
	if status, _ := admin.do("POST", "/api/admin/email-digests/run", map[string]any{}, ""); status != 200 {
		t.Fatalf("admin digest run = %d, want 200", status)
	}
	// Cron endpoint: secret required.
	req, _ := http.NewRequest("POST", ts.URL+"/api/cron/email-digests", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	res2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != 403 {
		t.Fatalf("cron without secret = %d, want 403", res2.StatusCode)
	}
	req, _ = http.NewRequest("POST", ts.URL+"/api/cron/email-digests", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cron-Secret", "cron-secret-123")
	res2, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != 200 {
		t.Fatalf("cron with secret = %d, want 200", res2.StatusCode)
	}
}

// Item 11: language preference round-trip + validation.
func TestLanguagePreference(t *testing.T) {
	_, ts := newTestServer(t)
	user := signup(t, ts, "lang@test.chat", "Lang User")
	status, body := user.do("GET", "/api/me/language", nil, "")
	if status != 200 || body["language"] != "en" {
		t.Fatalf("default language = %d %v, want en", status, body)
	}
	if status, body := user.do("PUT", "/api/me/language",
		map[string]any{"language": "ha"}, ""); status != 200 || body["language"] != "ha" {
		t.Fatalf("set ha = %d %v", status, body)
	}
	if status, body := user.do("GET", "/api/me/language", nil, ""); status != 200 || body["language"] != "ha" {
		t.Fatalf("get ha = %d %v", status, body)
	}
	if status, _ := user.do("PUT", "/api/me/language",
		map[string]any{"language": "fr"}, ""); status != 400 {
		t.Fatalf("bad language = %d, want 400", status)
	}
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("GET", "/api/me/language", nil, ""); status != 401 {
		t.Fatalf("anon language = %d, want 401", status)
	}
}

// Item 12: dedupe, PATCH pause/edit, match preview, and job alerts
// reaching a saver with no freelancer profile (keyword+skills both).
func TestSavedSearchPolish(t *testing.T) {
	s, ts := newTestServer(t)
	client := signup(t, ts, "ss-client@test.chat", "SS Client")
	saver := signup(t, ts, "ss-saver@test.chat", "SS Saver")

	status, body := saver.do("POST", "/api/saved-searches", map[string]any{
		"keyword": "logo", "skills": []string{"Design"}, "alerts": true,
	}, "")
	if status != 201 {
		t.Fatalf("create search = %d %v", status, body)
	}
	searchID := int64(body["id"].(float64))
	// Same search again: deduped.
	status, body = saver.do("POST", "/api/saved-searches", map[string]any{
		"keyword": "Logo", "skills": []string{"Design"}, "alerts": true,
	}, "")
	if status != 200 || body["existed"] != true || int64(body["id"].(float64)) != searchID {
		t.Fatalf("dedupe = %d %v", status, body)
	}
	// Matching job (keyword in title, skill matches): saver has no
	// freelancer profile but must still be alerted.
	if status, body := client.do("POST", "/api/jobs", map[string]any{
		"title": "Logo for a cafe", "description": "Warm colours",
		"skills": []string{"Design"}, "budget": "30000",
	}, ""); status != 201 {
		t.Fatalf("post matching job = %d %v", status, body)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='job_alert'`, saver.userID); n != 1 {
		t.Fatalf("job alerts = %d, want 1", n)
	}
	// Skill matches but keyword does not: no alert (both apply).
	if status, _ := client.do("POST", "/api/jobs", map[string]any{
		"title": "Flyer for a cafe", "description": "Warm colours",
		"skills": []string{"Design"}, "budget": "30000",
	}, ""); status != 201 {
		t.Fatalf("post non-matching job = %d", status)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='job_alert'`, saver.userID); n != 1 {
		t.Fatalf("job alerts after keyword miss = %d, want still 1", n)
	}
	// Match bookkeeping + preview endpoint.
	status, body = saver.do("GET", fmt.Sprintf("/api/saved-searches/%d/matches", searchID), nil, "")
	if status != 200 {
		t.Fatalf("matches = %d %v", status, body)
	}
	search, _ := body["search"].(map[string]any)
	matches, _ := body["matches"].([]any)
	if search["matchCount"].(float64) != 1 || search["lastMatchedAt"] == "" || len(matches) != 1 {
		t.Fatalf("match preview wrong: %v", body)
	}
	// Pause via PATCH, then a matching job must not alert.
	status, body = saver.do("PATCH", fmt.Sprintf("/api/saved-searches/%d", searchID),
		map[string]any{"alerts": false}, "")
	if status != 200 || body["alerts"] != false {
		t.Fatalf("pause = %d %v", status, body)
	}
	if status, _ := client.do("POST", "/api/jobs", map[string]any{
		"title": "Logo refresh", "description": "Modernise it",
		"skills": []string{"Design"}, "budget": "30000",
	}, ""); status != 201 {
		t.Fatalf("post paused job = %d", status)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='job_alert'`, saver.userID); n != 1 {
		t.Fatalf("job alerts while paused = %d, want still 1", n)
	}
	// Someone else's search cannot be patched or previewed.
	if status, _ := client.do("PATCH", fmt.Sprintf("/api/saved-searches/%d", searchID),
		map[string]any{"alerts": true}, ""); status != 404 {
		t.Fatalf("patch other's search = %d, want 404", status)
	}
	if status, _ := client.do("GET", fmt.Sprintf("/api/saved-searches/%d/matches", searchID), nil, ""); status != 404 {
		t.Fatalf("preview other's search = %d, want 404", status)
	}
}
