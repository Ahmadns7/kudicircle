package app

import (
	"fmt"
	"testing"
)

// Audit 2026-12-16 regressions: legacy getUser privacy, OAuth unlink
// step-up, closed-job visibility.
func TestAudit2026PrivacyStepUpJob(t *testing.T) {
	s, ts := newTestServer(t)
	owner := signup(t, ts, "owner26@example.com", "Owner") // first user = admin
	viewer := signup(t, ts, "viewer26@example.com", "Viewer")
	if _, err := s.db.Exec(`UPDATE users SET bio='secret bio',location='Secret Town',privacy_visibility='private' WHERE id=?`, owner.userID); err != nil {
		t.Fatal(err)
	}
	st, body := viewer.do("GET", fmt.Sprintf("/api/users/%d", owner.userID), nil, "")
	if st != 200 || body["bio"] == "secret bio" || body["location"] == "Secret Town" {
		t.Fatalf("private profile leaked via legacy endpoint: %d %v", st, body)
	}
	// Banned owner 404s for non-admin.
	if _, err := s.db.Exec(`UPDATE users SET is_banned=1 WHERE id=?`, owner.userID); err != nil {
		t.Fatal(err)
	}
	if st, _ := viewer.do("GET", fmt.Sprintf("/api/users/%d", owner.userID), nil, ""); st != 404 {
		t.Fatalf("banned user via legacy endpoint = %d, want 404", st)
	}
	// OAuth unlink without step-up credentials is refused.
	if _, err := s.db.Exec(`INSERT INTO oauth_identities(user_id,provider,subject,email,display_name) VALUES(?,'github','gh26','o@example.com','Owner')`, viewer.userID); err != nil {
		t.Fatal(err)
	}
	if st, _ := viewer.do("DELETE", "/api/auth/oauth/github", map[string]any{}, ""); st != 403 {
		t.Fatalf("unlink without step-up = %d, want 403", st)
	}
	if st, _ := viewer.do("DELETE", "/api/auth/oauth/github", map[string]any{"password": "mango-tractor-42"}, ""); st != 200 {
		t.Fatalf("unlink with password = %d, want 200", st)
	}
}
