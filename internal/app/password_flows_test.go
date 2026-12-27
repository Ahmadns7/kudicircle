package app

import "testing"

// Password set-up (social-only), change and reset hardening:
// confirm required everywhere, status exposes hasPassword, set/reset
// stamp password_changed_at and revoke sessions, reset proves email.
func TestPasswordFlowsSetChangeReset(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "pwflow@example.com", "Pw Flow")

	// Status reports hasPassword for a normal account.
	if st, body := user.do("GET", "/api/security/status", nil, ""); st != 200 || body["hasPassword"] != true {
		t.Fatalf("status hasPassword: %d %v", st, body)
	}
	// Change without confirm is rejected; with confirm works.
	if st, _ := user.do("POST", "/api/security/change-password", map[string]any{
		"currentPassword": "mango-tractor-42", "newPassword": "velvet-harbor-789",
	}, ""); st != 400 {
		t.Fatalf("change without confirm = %d, want 400", st)
	}

	// Simulate a social-only account: no password.
	if _, err := s.db.Exec(`UPDATE users SET has_password=0,password_hash='',email_verified=0 WHERE id=?`, user.userID); err != nil {
		t.Fatal(err)
	}
	if st, body := user.do("GET", "/api/security/status", nil, ""); st != 200 || body["hasPassword"] != false {
		t.Fatalf("social status hasPassword: %d %v", st, body)
	}
	// Change-password is the wrong door for social-only accounts.
	if st, _ := user.do("POST", "/api/security/change-password", map[string]any{
		"currentPassword": "x", "newPassword": "velvet-harbor-789", "confirmPassword": "velvet-harbor-789",
	}, ""); st != 400 {
		t.Fatalf("social change-password = %d, want 400", st)
	}
	// Set-password requires matching confirm.
	if st, _ := user.do("POST", "/api/auth/set-password", map[string]any{
		"password": "velvet-harbor-789",
	}, ""); st != 400 {
		t.Fatalf("set without confirm = %d, want 400", st)
	}
	if st, body := user.do("POST", "/api/auth/set-password", map[string]any{
		"password": "velvet-harbor-789", "confirmPassword": "velvet-harbor-789",
	}, ""); st != 200 || body["hasPassword"] != true {
		t.Fatalf("set-password: %d %v", st, body)
	}
	var changedAt string
	_ = s.db.QueryRow(`SELECT password_changed_at FROM users WHERE id=?`, user.userID).Scan(&changedAt)
	if changedAt == "" {
		t.Fatal("password_changed_at not stamped on set")
	}
	// Second set is refused; password login now works.
	if st, _ := user.do("POST", "/api/auth/set-password", map[string]any{
		"password": "another-pass-123", "confirmPassword": "another-pass-123",
	}, ""); st != 400 {
		t.Fatalf("second set = %d, want 400", st)
	}
	c := &testClient{t: t, server: ts}
	if st, _ := c.do("POST", "/api/auth/login", map[string]any{
		"identifier": "pwflow@example.com", "password": "velvet-harbor-789",
	}, ""); st != 200 {
		t.Fatalf("login with set password = %d", st)
	}

	// Reset: confirm required, token not burned by a bad confirm,
	// sessions revoked, email marked verified, event recorded.
	token, err := s.issueAuthToken(user.userID, "reset", resetTTL)
	if err != nil {
		t.Fatal(err)
	}
	anon := &testClient{t: t, server: ts}
	if st, _ := anon.do("POST", "/api/auth/reset-password", map[string]any{
		"token": token, "password": "copper-meadow-456",
	}, ""); st != 400 {
		t.Fatalf("reset without confirm = %d, want 400", st)
	}
	if st, _ := anon.do("POST", "/api/auth/reset-password", map[string]any{
		"token": token, "password": "copper-meadow-456", "confirmPassword": "copper-meadow-456",
	}, ""); st != 200 {
		t.Fatalf("reset after bad confirm = %d, want 200 (token must survive)", st)
	}
	// Guest probe: revoked session reads as 200 {user:null}, never a user.
	if st, body := user.do("GET", "/api/me", nil, ""); st != 200 || body["user"] != nil {
		t.Fatalf("session after reset = %d %v, want 200 {user:null}", st, body)
	}
	var verified, events int
	_ = s.db.QueryRow(`SELECT email_verified FROM users WHERE id=?`, user.userID).Scan(&verified)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM security_events WHERE user_id=? AND kind='password_reset'`, user.userID).Scan(&events)
	if verified != 1 || events != 1 {
		t.Fatalf("after reset verified=%d resetEvents=%d", verified, events)
	}
	c2 := &testClient{t: t, server: ts}
	if st, _ := c2.do("POST", "/api/auth/login", map[string]any{
		"identifier": "pwflow@example.com", "password": "copper-meadow-456",
	}, ""); st != 200 {
		t.Fatalf("login with reset password = %d", st)
	}
}
