package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Item 12: admin audit-log viewer + session device list/revoke.
// The routes are mounted on a test mux here because app.go wiring
// (s.registerAuditLogRoutes) is the coordinator's one line; handlers
// and requireAuth are the real ones, and session cookies come from
// real signups against the full Handler.

func auditLogTestClients(t *testing.T) (*Server, *testClient, *testClient, *testClient) {
	t.Helper()
	s, ts := newTestServer(t)
	admin := signup(t, ts, "audit-admin@example.com", "Audit Admin")
	user := signup(t, ts, "audit-user@example.com", "Audit User")
	victim := signup(t, ts, "audit-victim@example.com", "Audit Victim")
	if _, err := s.db.Exec(`UPDATE users SET is_admin=1 WHERE id=?`, admin.userID); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.registerAuditLogRoutes(mux)
	routes := httptest.NewServer(mux)
	t.Cleanup(routes.Close)
	clone := func(c *testClient) *testClient {
		return &testClient{t: t, server: routes, cookie: c.cookie, userID: c.userID}
	}
	return s, clone(admin), clone(user), clone(victim)
}

func TestAdminAuditLogViewerAuthzAndFilters(t *testing.T) {
	s, admin, user, _ := auditLogTestClients(t)

	s.recordAdminAudit(admin.userID, "user.banned", "user", user.userID, "spam ring")
	s.recordAdminAudit(admin.userID, "cashout.approved", "cashout", 7, "looks fine")
	s.recordAdminAudit(admin.userID, "user.banned", "user", 999, "second ban")

	// Non-admin: 403, and no entries leak.
	if status, body := user.do("GET", "/api/admin/audit-log", nil, ""); status != 403 {
		t.Fatalf("non-admin audit log = %d %v, want 403", status, body)
	}
	// Signed out: 401.
	anon := &testClient{t: t, server: admin.server}
	if status, _ := anon.do("GET", "/api/admin/audit-log", nil, ""); status != 401 {
		t.Fatalf("anon audit log = %d, want 401", status)
	}

	// Admin sees everything, newest first, with a total.
	status, body := admin.do("GET", "/api/admin/audit-log", nil, "")
	if status != 200 {
		t.Fatalf("admin audit log = %d %v", status, body)
	}
	if body["total"].(float64) != 3 || len(body["entries"].([]any)) != 3 {
		t.Fatalf("audit log total/entries wrong: %v", body)
	}
	first := body["entries"].([]any)[0].(map[string]any)
	if first["action"] != "user.banned" || first["detail"] != "second ban" ||
		first["adminName"] != "Audit Admin" {
		t.Fatalf("newest entry wrong: %v", first)
	}

	// Exact-action filter.
	_, body = admin.do("GET", "/api/admin/audit-log?action=user.banned", nil, "")
	if body["total"].(float64) != 2 {
		t.Fatalf("action filter total = %v, want 2", body["total"])
	}
	// Substring search over detail.
	_, body = admin.do("GET", "/api/admin/audit-log?q=spam", nil, "")
	if body["total"].(float64) != 1 {
		t.Fatalf("q filter total = %v, want 1", body["total"])
	}
	// LIKE wildcards in q are literal, not pattern magic.
	_, body = admin.do("GET", "/api/admin/audit-log?q=%25", nil, "")
	if body["total"].(float64) != 0 {
		t.Fatalf("q=%% must match literally, total = %v", body["total"])
	}
	// targetType + targetId + adminId filters.
	_, body = admin.do("GET",
		fmt.Sprintf("/api/admin/audit-log?targetType=cashout&targetId=7&adminId=%d", admin.userID),
		nil, "")
	if body["total"].(float64) != 1 {
		t.Fatalf("target/admin filter total = %v, want 1", body["total"])
	}
	// Date range: today includes, tomorrow excludes.
	_, body = admin.do("GET", "/api/admin/audit-log?from=2000-01-01&to=2999-01-01", nil, "")
	if body["total"].(float64) != 3 {
		t.Fatalf("wide date range total = %v, want 3", body["total"])
	}
	_, body = admin.do("GET", "/api/admin/audit-log?from=2999-01-01", nil, "")
	if body["total"].(float64) != 0 {
		t.Fatalf("future from total = %v, want 0", body["total"])
	}
	// Bad filters are 400, not 500.
	for _, path := range []string{
		"/api/admin/audit-log?from=yesterday",
		"/api/admin/audit-log?to=15-12-2026",
		"/api/admin/audit-log?adminId=abc",
		"/api/admin/audit-log?offset=-1",
	} {
		if status, _ := admin.do("GET", path, nil, ""); status != 400 {
			t.Fatalf("%s = %d, want 400", path, status)
		}
	}
	// Pagination: limit=2 then offset=2 covers all 3 without overlap.
	_, page1 := admin.do("GET", "/api/admin/audit-log?limit=2", nil, "")
	_, page2 := admin.do("GET", "/api/admin/audit-log?limit=2&offset=2", nil, "")
	e1 := page1["entries"].([]any)
	e2 := page2["entries"].([]any)
	if len(e1) != 2 || len(e2) != 1 || e1[0].(map[string]any)["id"] == e2[0].(map[string]any)["id"] {
		t.Fatalf("pagination wrong: %v / %v", e1, e2)
	}
}

func insertTestSession(t *testing.T, s *Server, userID int64, token, ua, ip string) int64 {
	t.Helper()
	res, err := s.db.Exec(`INSERT INTO sessions(token,user_id,expires_at,created_at,last_used_at,user_agent,ip,remember)
		VALUES(?,?,datetime('now','+1 day'),datetime('now','-2 hours'),datetime('now','-1 hour'),?,?,1)`,
		sessionTokenHash(token), userID, ua, ip)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func sessionExists(t *testing.T, s *Server, id int64) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE rowid=?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func TestMyDevicesListAndRevokeAuthz(t *testing.T) {
	s, _, user, victim := auditLogTestClients(t)

	ownExtra := insertTestSession(t, s, user.userID, "own-extra-token",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1",
		"203.0.113.9")
	victimSession := insertTestSession(t, s, victim.userID, "victim-token",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0", "198.51.100.4")

	// List: only own sessions (signup session + extra), current flagged,
	// device/IP/last-seen present, victim's session absent.
	status, body := user.do("GET", "/api/me/devices", nil, "")
	if status != 200 {
		t.Fatalf("list devices = %d %v", status, body)
	}
	sessions := body["sessions"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("want 2 own sessions, got %v", sessions)
	}
	var sawCurrent, sawExtra bool
	for _, raw := range sessions {
		row := raw.(map[string]any)
		if int64(row["id"].(float64)) == victimSession {
			t.Fatalf("victim session leaked into list: %v", row)
		}
		if row["current"] == true {
			sawCurrent = true
		}
		if int64(row["id"].(float64)) == ownExtra {
			sawExtra = true
			if row["ip"] != "203.0.113.9" || row["device"] == "" || row["lastSeenAt"] == "" {
				t.Fatalf("extra session missing device/ip/lastSeen: %v", row)
			}
		}
	}
	if !sawCurrent || !sawExtra {
		t.Fatalf("current/extra flags wrong: %v", sessions)
	}

	// Cannot revoke another user's session: 404 (same as nonexistent)
	// and the victim's row survives.
	if status, _ := user.do("DELETE", fmt.Sprintf("/api/me/devices/%d", victimSession), nil, ""); status != 404 {
		t.Fatalf("revoke victim session = %d, want 404", status)
	}
	if !sessionExists(t, s, victimSession) {
		t.Fatal("victim session was deleted by another user")
	}
	if status, _ := user.do("DELETE", "/api/me/devices/999999", nil, ""); status != 404 {
		t.Fatalf("revoke nonexistent = %d, want 404", status)
	}
	if status, _ := user.do("DELETE", "/api/me/devices/abc", nil, ""); status != 400 {
		t.Fatalf("revoke bad id = %d, want 400", status)
	}
	// Signed out cannot list or revoke.
	anon := &testClient{t: t, server: user.server}
	if status, _ := anon.do("GET", "/api/me/devices", nil, ""); status != 401 {
		t.Fatalf("anon devices = %d, want 401", status)
	}
	if status, _ := anon.do("DELETE", fmt.Sprintf("/api/me/devices/%d", ownExtra), nil, ""); status != 401 {
		t.Fatalf("anon revoke = %d, want 401", status)
	}

	// Revoke own extra session: gone, current untouched.
	status, body = user.do("DELETE", fmt.Sprintf("/api/me/devices/%d", ownExtra), nil, "")
	if status != 200 || body["current"] != false {
		t.Fatalf("revoke own extra = %d %v", status, body)
	}
	if sessionExists(t, s, ownExtra) {
		t.Fatal("own extra session still present after revoke")
	}

	// Revoke-others: removes a fresh extra, keeps current + victim's.
	another := insertTestSession(t, s, user.userID, "own-another-token", "curl/8.0", "192.0.2.1")
	status, body = user.do("POST", "/api/me/devices/revoke-others", map[string]any{}, "")
	if status != 200 || body["revoked"].(float64) != 1 {
		t.Fatalf("revoke-others = %d %v, want revoked=1", status, body)
	}
	if sessionExists(t, s, another) {
		t.Fatal("other session survived revoke-others")
	}
	if !sessionExists(t, s, victimSession) {
		t.Fatal("revoke-others touched another user's session")
	}
	// Current session still works after revoke-others.
	if status, body := user.do("GET", "/api/me/devices", nil, ""); status != 200 ||
		len(body["sessions"].([]any)) != 1 {
		t.Fatalf("after revoke-others = %d %v, want 1 session", status, body)
	}
}
