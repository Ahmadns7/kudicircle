package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// platformTestClients signs up an admin (first account) and a normal
// user through the real handler, then serves ONLY the platform routes
// on a second test server sharing the same DB/sessions. This keeps
// the tests valid whether or not the coordinator has wired
// migratePlatform/registerPlatformRoutes into app.go yet (both are
// idempotent / route-registration is per-mux).
func platformTestClients(t *testing.T) (*Server, *testClient, *testClient, *testClient) {
	t.Helper()
	s, ts := newTestServer(t)
	admin := signup(t, ts, "platform-admin@test.chat", "Platform Admin")
	user := signup(t, ts, "platform-user@test.chat", "Platform User")
	if err := s.migratePlatform(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.registerPlatformRoutes(mux)
	pts := httptest.NewServer(mux)
	t.Cleanup(pts.Close)
	rebind := func(c *testClient) *testClient {
		return &testClient{t: t, server: pts, cookie: c.cookie, userID: c.userID}
	}
	return s, rebind(admin), rebind(user), &testClient{t: t, server: pts}
}

func platformList(t *testing.T, body map[string]any, key string) []any {
	t.Helper()
	list, ok := body[key].([]any)
	if !ok {
		t.Fatalf("%s missing/not a list in %v", key, body)
	}
	return list
}

func TestPlatformNotificationPrefsAndQuietHours(t *testing.T) {
	s, _, user, anon := platformTestClients(t)

	if status, _ := anon.do("GET", "/api/notifications/prefs", nil, ""); status != 401 {
		t.Fatalf("anon prefs = %d, want 401", status)
	}
	status, body := user.do("GET", "/api/notifications/prefs", nil, "")
	if status != 200 {
		t.Fatalf("get prefs = %d %v", status, body)
	}
	cats := platformList(t, body, "categories")
	if len(cats) != 5 {
		t.Fatalf("categories = %d, want 5", len(cats))
	}

	// Turn social off entirely, try (and fail) to turn security off,
	// set quiet hours 22:00-07:00 Africa/Lagos.
	status, body = user.do("PUT", "/api/notifications/prefs", map[string]any{
		"categories": []map[string]any{
			{"category": "social", "inApp": false, "push": false},
			{"category": "security", "inApp": false, "push": false},
		},
		"quietHours": map[string]any{
			"enabled": true, "start": "22:00", "end": "07:00", "timezone": "Africa/Lagos",
		},
	}, "")
	if status != 200 {
		t.Fatalf("put prefs = %d %v", status, body)
	}
	byCat := map[string]map[string]any{}
	for _, raw := range platformList(t, body, "categories") {
		c := raw.(map[string]any)
		byCat[c["category"].(string)] = c
	}
	if byCat["social"]["inApp"] != false || byCat["social"]["push"] != false {
		t.Fatalf("social pref not saved: %v", byCat["social"])
	}
	if byCat["security"]["inApp"] != true || byCat["security"]["push"] != true || byCat["security"]["locked"] != true {
		t.Fatalf("security must stay locked on: %v", byCat["security"])
	}

	lagos, _ := time.LoadLocation("Africa/Lagos")
	night := time.Date(2026, 12, 14, 23, 30, 0, 0, lagos)
	early := time.Date(2026, 12, 14, 6, 0, 0, 0, lagos)
	noon := time.Date(2026, 12, 14, 12, 0, 0, 0, lagos)
	if s.shouldNotify(user.userID, "like", "inapp", noon) {
		t.Fatal("social inapp should be off")
	}
	if s.shouldNotify(user.userID, "message", "push", night) || s.shouldNotify(user.userID, "message", "push", early) {
		t.Fatal("quiet hours should suppress push at night (wrapping window)")
	}
	if !s.shouldNotify(user.userID, "message", "inapp", night) {
		t.Fatal("quiet hours must not suppress in-app notifications")
	}
	if !s.shouldNotify(user.userID, "message", "push", noon) {
		t.Fatal("push should be allowed at noon")
	}
	if !s.shouldNotify(user.userID, "login_alert", "push", night) {
		t.Fatal("security notifications are always delivered")
	}

	for name, payload := range map[string]map[string]any{
		"bad category": {"categories": []map[string]any{{"category": "nope", "inApp": true, "push": true}}},
		"bad timezone": {"quietHours": map[string]any{"enabled": true, "start": "22:00", "end": "07:00", "timezone": "Mars/Olympus"}},
		"bad time":     {"quietHours": map[string]any{"enabled": true, "start": "25:00", "end": "07:00", "timezone": "UTC"}},
	} {
		if status, _ := user.do("PUT", "/api/notifications/prefs", payload, ""); status != 400 {
			t.Fatalf("%s = %d, want 400", name, status)
		}
	}
}

func TestPlatformGroupedArchiveDigest(t *testing.T) {
	s, admin, user, anon := platformTestClients(t)
	insert := func(kind, text string, ref int64, age string) int64 {
		res, err := s.db.Exec(`INSERT INTO notifications(user_id,actor_id,kind,text,ref_id,created_at)
			VALUES(?,?,?,?,?,datetime('now',?))`, user.userID, admin.userID, kind, text, ref, age)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	like1 := insert("like", "Admin liked your post", 42, "-1 hours")
	insert("like", "Admin liked your post", 42, "-1 hours")
	insert("like", "Admin liked your post", 42, "-2 hours")
	msg := insert("message", "Admin sent you a message", admin.userID, "-30 minutes")
	insert("like", "Admin liked your old post", 43, "-2 days")

	if status, _ := anon.do("GET", "/api/notifications/grouped", nil, ""); status != 401 {
		t.Fatalf("anon grouped = %d, want 401", status)
	}
	status, body := user.do("GET", "/api/notifications/grouped", nil, "")
	if status != 200 {
		t.Fatalf("grouped = %d %v", status, body)
	}
	groups := platformList(t, body, "groups")
	if len(groups) != 3 || body["unread"].(float64) != 5 {
		t.Fatalf("groups=%d unread=%v, want 3/5: %v", len(groups), body["unread"], body)
	}
	var likeGroup map[string]any
	for _, raw := range groups {
		g := raw.(map[string]any)
		if g["key"] == "like:42" {
			likeGroup = g
		}
	}
	if likeGroup == nil || likeGroup["count"].(float64) != 3 || likeGroup["category"] != "social" {
		t.Fatalf("like group wrong: %v", likeGroup)
	}

	// Single mark-read; another user cannot touch it.
	if status, _ := admin.do("POST", fmt.Sprintf("/api/notifications/%d/read", like1), nil, ""); status != 404 {
		t.Fatalf("non-owner mark-read = %d, want 404", status)
	}
	if status, _ := user.do("POST", fmt.Sprintf("/api/notifications/%d/read", like1), nil, ""); status != 200 {
		t.Fatalf("mark-read = %d, want 200", status)
	}
	// Archive the message, see it under archived=1, then unarchive.
	if status, _ := user.do("POST", fmt.Sprintf("/api/notifications/%d/archive", msg), nil, ""); status != 200 {
		t.Fatalf("archive = %d, want 200", status)
	}
	_, body = user.do("GET", "/api/notifications/grouped?archived=1", nil, "")
	if got := len(platformList(t, body, "groups")); got != 1 {
		t.Fatalf("archived groups = %d, want 1", got)
	}
	if status, _ := user.do("POST", fmt.Sprintf("/api/notifications/%d/unarchive", msg), nil, ""); status != 200 {
		t.Fatalf("unarchive = %d, want 200", status)
	}

	// Digest: last 24h only (old like excluded), grouped by category.
	status, body = user.do("GET", "/api/notifications/digest", nil, "")
	if status != 200 || body["total"].(float64) != 4 {
		t.Fatalf("digest = %d total=%v, want 200/4: %v", status, body["total"], body)
	}
	if got := len(platformList(t, body, "byCategory")); got != 2 {
		t.Fatalf("digest categories = %d, want 2 (social+messages)", got)
	}
}

func TestPlatformAdminUsersAuditAndAuthz(t *testing.T) {
	s, admin, user, anon := platformTestClients(t)

	if status, _ := anon.do("GET", "/api/admin/platform/users", nil, ""); status != 401 {
		t.Fatalf("anon admin users = %d, want 401", status)
	}
	if status, _ := user.do("GET", "/api/admin/platform/users", nil, ""); status != 403 {
		t.Fatalf("non-admin users = %d, want 403", status)
	}
	if status, _ := user.do("GET", "/api/admin/platform/audit-log", nil, ""); status != 403 {
		t.Fatalf("non-admin audit = %d, want 403", status)
	}
	if status, _ := user.do("POST", fmt.Sprintf("/api/admin/platform/users/%d/ban", admin.userID),
		map[string]any{"banned": true}, ""); status != 403 {
		t.Fatalf("non-admin ban = %d, want 403", status)
	}

	status, body := admin.do("GET", "/api/admin/platform/users?q=Platform+User", nil, "")
	if status != 200 {
		t.Fatalf("admin search = %d %v", status, body)
	}
	users := platformList(t, body, "users")
	if len(users) != 1 || users[0].(map[string]any)["email"] != "platform-user@test.chat" {
		t.Fatalf("search result wrong: %v", users)
	}
	if status, _ := admin.do("GET", fmt.Sprintf("/api/admin/platform/users/%d", user.userID), nil, ""); status != 200 {
		t.Fatalf("admin view user = %d, want 200", status)
	}
	if status, _ := admin.do("GET", "/api/admin/platform/users/999999", nil, ""); status != 404 {
		t.Fatalf("admin view missing user = %d, want 404", status)
	}

	// Verify email; identity verify without a freelancer profile 404s.
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/platform/users/%d/verify", user.userID),
		map[string]any{"emailVerified": true}, ""); status != 200 {
		t.Fatalf("verify email = %d, want 200", status)
	}
	var verified int
	_ = s.db.QueryRow(`SELECT email_verified FROM users WHERE id=?`, user.userID).Scan(&verified)
	if verified != 1 {
		t.Fatal("email_verified not set")
	}
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/platform/users/%d/verify", user.userID),
		map[string]any{"identityVerified": true}, ""); status != 404 {
		t.Fatalf("identity verify without profile = %d, want 404", status)
	}

	// Ban/unban reuses is_banned; self-ban refused.
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/platform/users/%d/ban", admin.userID),
		map[string]any{"banned": true}, ""); status != 400 {
		t.Fatalf("self-ban = %d, want 400", status)
	}
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/platform/users/%d/ban", user.userID),
		map[string]any{"banned": true}, ""); status != 200 {
		t.Fatalf("ban = %d, want 200", status)
	}
	var banned int
	_ = s.db.QueryRow(`SELECT is_banned FROM users WHERE id=?`, user.userID).Scan(&banned)
	if banned != 1 {
		t.Fatal("is_banned not set")
	}
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/platform/users/%d/ban", user.userID),
		map[string]any{"banned": false}, ""); status != 200 {
		t.Fatalf("unban = %d, want 200", status)
	}

	// Audit log recorded the actions.
	status, body = admin.do("GET", "/api/admin/platform/audit-log", nil, "")
	if status != 200 {
		t.Fatalf("audit log = %d %v", status, body)
	}
	actions := map[string]bool{}
	for _, raw := range platformList(t, body, "entries") {
		actions[raw.(map[string]any)["action"].(string)] = true
	}
	for _, want := range []string{"user.ban", "user.unban", "user.email_verified"} {
		if !actions[want] {
			t.Fatalf("audit log missing %s: %v", want, actions)
		}
	}
}

func TestPlatformAnnouncementMaintenanceFlags(t *testing.T) {
	_, admin, user, anon := platformTestClients(t)

	_, body := anon.do("GET", "/api/public/announcement", nil, "")
	if body["announcement"] != nil {
		t.Fatalf("announcement should start empty: %v", body)
	}
	if status, _ := user.do("PUT", "/api/admin/platform/announcement",
		map[string]any{"text": "hi", "level": "info"}, ""); status != 403 {
		t.Fatalf("non-admin announcement = %d, want 403", status)
	}
	if status, _ := admin.do("PUT", "/api/admin/platform/announcement",
		map[string]any{"text": "hi", "level": "loud"}, ""); status != 400 {
		t.Fatalf("bad level = %d, want 400", status)
	}
	if status, _ := admin.do("PUT", "/api/admin/platform/announcement",
		map[string]any{"text": "Scheduled maintenance Sunday", "level": "warning"}, ""); status != 200 {
		t.Fatalf("set announcement = %d, want 200", status)
	}
	_, body = anon.do("GET", "/api/public/announcement", nil, "")
	ann, _ := body["announcement"].(map[string]any)
	if ann["text"] != "Scheduled maintenance Sunday" || ann["level"] != "warning" {
		t.Fatalf("public announcement wrong: %v", body)
	}
	if status, _ := admin.do("PUT", "/api/admin/platform/announcement",
		map[string]any{"text": "", "level": "info"}, ""); status != 200 {
		t.Fatalf("clear announcement = %d, want 200", status)
	}
	_, body = anon.do("GET", "/api/public/announcement", nil, "")
	if body["announcement"] != nil {
		t.Fatalf("announcement not cleared: %v", body)
	}

	if status, _ := user.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": true, "message": "x"}, ""); status != 403 {
		t.Fatalf("non-admin maintenance = %d, want 403", status)
	}
	if status, _ := admin.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": true, "message": "Back in 30 minutes", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("set maintenance = %d, want 200", status)
	}
	_, body = anon.do("GET", "/api/public/maintenance", nil, "")
	if body["enabled"] != true || body["message"] != "Back in 30 minutes" {
		t.Fatalf("public maintenance wrong: %v", body)
	}
	if status, _ := admin.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": false, "message": "", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("clear maintenance = %d, want 200", status)
	}
	_, body = anon.do("GET", "/api/public/maintenance", nil, "")
	if body["enabled"] != false || body["message"] != "" {
		t.Fatalf("maintenance not cleared: %v", body)
	}

	if status, _ := user.do("PUT", "/api/admin/platform/feature-flags/beta_x",
		map[string]any{"enabled": true}, ""); status != 403 {
		t.Fatalf("non-admin flag = %d, want 403", status)
	}
	if status, _ := admin.do("PUT", "/api/admin/platform/feature-flags/BAD",
		map[string]any{"enabled": true}, ""); status != 400 {
		t.Fatalf("bad flag key = %d, want 400", status)
	}
	if status, _ := admin.do("PUT", "/api/admin/platform/feature-flags/beta_x",
		map[string]any{"enabled": true, "description": "Beta X"}, ""); status != 200 {
		t.Fatalf("set flag = %d, want 200", status)
	}
	_, body = anon.do("GET", "/api/public/feature-flags", nil, "")
	flags := platformList(t, body, "flags")
	if len(flags) != 1 || flags[0] != "beta_x" {
		t.Fatalf("public flags wrong: %v", flags)
	}
	if status, _ := admin.do("PUT", "/api/admin/platform/feature-flags/beta_x",
		map[string]any{"enabled": false, "description": "Beta X"}, ""); status != 200 {
		t.Fatalf("disable flag = %d, want 200", status)
	}
	_, body = anon.do("GET", "/api/public/feature-flags", nil, "")
	if len(platformList(t, body, "flags")) != 0 {
		t.Fatalf("disabled flag leaked publicly: %v", body)
	}
	if status, _ := admin.do("DELETE", "/api/admin/platform/feature-flags/beta_x", nil, ""); status != 200 {
		t.Fatalf("delete flag = %d, want 200", status)
	}
	if status, _ := admin.do("DELETE", "/api/admin/platform/feature-flags/beta_x", nil, ""); status != 404 {
		t.Fatalf("re-delete flag = %d, want 404", status)
	}
}

func TestPlatformFeedbackHelpTransparency(t *testing.T) {
	_, admin, user, anon := platformTestClients(t)

	if status, _ := anon.do("POST", "/api/feedback",
		map[string]any{"kind": "bug", "subject": "Broken page", "body": "It broke when I clicked save"}, ""); status != 401 {
		t.Fatalf("anon feedback = %d, want 401", status)
	}
	if status, _ := user.do("POST", "/api/feedback",
		map[string]any{"kind": "spam", "subject": "Broken page", "body": "It broke when I clicked save"}, ""); status != 400 {
		t.Fatalf("bad kind = %d, want 400", status)
	}
	if status, _ := user.do("POST", "/api/feedback",
		map[string]any{"kind": "bug", "subject": "Broken", "body": "short"}, ""); status != 400 {
		t.Fatalf("short body = %d, want 400", status)
	}
	status, body := user.do("POST", "/api/feedback", map[string]any{
		"kind": "bug", "subject": "Save button broken", "body": "It broke when I clicked save on my profile", "page": "profile",
	}, "")
	if status != 201 {
		t.Fatalf("submit feedback = %d %v", status, body)
	}
	id := int64(body["id"].(float64))

	_, body = user.do("GET", "/api/feedback/mine", nil, "")
	mine := platformList(t, body, "feedback")
	if len(mine) != 1 || mine[0].(map[string]any)["status"] != "open" {
		t.Fatalf("my feedback wrong: %v", mine)
	}
	if status, _ := user.do("GET", "/api/admin/platform/feedback", nil, ""); status != 403 {
		t.Fatalf("non-admin feedback list = %d, want 403", status)
	}
	if status, _ := admin.do("PATCH", fmt.Sprintf("/api/admin/platform/feedback/%d", id),
		map[string]any{"status": "done"}, ""); status != 400 {
		t.Fatalf("bad triage status = %d, want 400", status)
	}
	if status, _ := admin.do("PATCH", fmt.Sprintf("/api/admin/platform/feedback/%d", id),
		map[string]any{"status": "resolved", "adminNote": "Fixed in deploy"}, ""); status != 200 {
		t.Fatalf("triage = %d, want 200", status)
	}
	_, body = user.do("GET", "/api/feedback/mine", nil, "")
	mine = platformList(t, body, "feedback")
	if mine[0].(map[string]any)["status"] != "resolved" {
		t.Fatalf("triage not visible to reporter: %v", mine)
	}
	if note, _ := mine[0].(map[string]any)["adminNote"].(string); note != "" {
		t.Fatalf("admin note leaked to reporter: %q", note)
	}

	// Public content: help search, rules, transparency (anon, no PII).
	_, body = anon.do("GET", "/api/public/help?q=escrow", nil, "")
	if len(platformList(t, body, "articles")) == 0 {
		t.Fatal("help search for escrow returned nothing")
	}
	_, body = anon.do("GET", "/api/public/help?q=zzzzqqqq", nil, "")
	if len(platformList(t, body, "articles")) != 0 {
		t.Fatal("help search for nonsense should be empty")
	}
	_, body = anon.do("GET", "/api/public/rules", nil, "")
	if len(platformList(t, body, "rules")) < 5 {
		t.Fatalf("rules too short: %v", body)
	}
	status, body = anon.do("GET", "/api/public/transparency", nil, "")
	if status != 200 {
		t.Fatalf("transparency = %d", status)
	}
	stats, _ := body["stats"].(map[string]any)
	if stats["users"].(float64) < 2 {
		t.Fatalf("transparency users wrong: %v", stats)
	}
	for _, bannedKey := range []string{"email", "emails", "balanceKobo", "platformBalanceKobo"} {
		if _, ok := stats[bannedKey]; ok {
			t.Fatalf("transparency leaks %s", bannedKey)
		}
	}
}
