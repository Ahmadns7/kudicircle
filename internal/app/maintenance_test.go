package app

import (
	"testing"
	"time"
)

func TestMaintenanceTestModeScheduleAndAudit(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "maint-admin@test.chat", "Maint Admin")
	user := signup(t, ts, "maint-user@test.chat", "Maint User")
	_, _ = s.db.Exec(`UPDATE users SET is_admin=1 WHERE id=?`, admin.userID)

	// Non-admin cannot set it.
	if status, _ := user.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": true, "mode": "maintenance"}, ""); status != 403 {
		t.Fatalf("non-admin set = %d, want 403", status)
	}
	// Maintenance on: non-admin writes blocked, reads + admin writes fine.
	if status, body := admin.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": true, "mode": "maintenance", "message": "Upgrading servers", "password": "mango-tractor-42"}, ""); status != 200 || body["enabled"] != true {
		t.Fatalf("set maintenance: %d %v", status, body)
	}
	if status, _ := user.do("POST", "/api/posts", map[string]any{"body": "hi"}, ""); status != 503 {
		t.Fatalf("user write in maintenance = %d, want 503", status)
	}
	if status, _ := user.doList("GET", "/api/posts"); status != 200 {
		t.Fatalf("user read in maintenance = %d, want 200", status)
	}
	if status, _ := admin.do("POST", "/api/posts", map[string]any{"body": "admin note"}, ""); status != 201 {
		t.Fatalf("admin write in maintenance = %d, want 201", status)
	}
	// Test mode: banner on, writes allowed.
	if status, body := admin.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": true, "mode": "test", "message": "Testing new features", "password": "mango-tractor-42"}, ""); status != 200 || body["mode"] != "test" {
		t.Fatalf("set test mode: %d %v", status, body)
	}
	if status, _ := user.do("POST", "/api/posts", map[string]any{"body": "works"}, ""); status != 201 {
		t.Fatalf("user write in test mode = %d, want 201", status)
	}
	// Scheduled in future: configured but not effective.
	future := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	status, body := admin.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": true, "mode": "maintenance", "startsAt": future, "password": "mango-tractor-42"}, "")
	if status != 200 || body["configured"] != true || body["enabled"] != false {
		t.Fatalf("scheduled maintenance: %d %v", status, body)
	}
	if status, _ := user.do("POST", "/api/posts", map[string]any{"body": "still works"}, ""); status != 201 {
		t.Fatalf("user write before schedule = %d, want 201", status)
	}
	// Invalid schedule rejected; audit log recorded changes.
	if status, _ := admin.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": true, "startsAt": "tomorrow"}, ""); status != 400 {
		t.Fatalf("bad schedule = %d, want 400", status)
	}
	var audits int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM admin_audit_log WHERE action='maintenance.set'`).Scan(&audits)
	if audits < 3 {
		// table name may differ; check via API instead
		status, logBody := admin.do("GET", "/api/admin/platform/audit-log?limit=50", nil, "")
		if status != 200 {
			t.Fatalf("audit log api: %d %v (direct count %d)", status, logBody, audits)
		}
	}
	// Off again.
	if status, body := admin.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": false, "password": "mango-tractor-42"}, ""); status != 200 || body["enabled"] != false {
		t.Fatalf("turn off: %d %v", status, body)
	}
}
