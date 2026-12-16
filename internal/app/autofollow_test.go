package app

import "testing"

func followCount(t *testing.T, s *Server, follower, followee int64) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM follows
		WHERE follower_id=? AND followee_id=?`, follower, followee).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAutoFollowAdminOnSignup(t *testing.T) {
	s, ts := newTestServer(t)

	// Admin account with the founder username.
	admin := &testClient{t: t, server: ts}
	status, body := admin.do("POST", "/api/auth/signup", merge(map[string]any{
		"email": "lee.admin@gmail.com", "name": "Ahmad Nasir Sadiq",
		"username": founderUsername, "password": "mango-tractor-42",
	}, captchaPayload(t, ts)), "")
	if status != 201 {
		t.Fatalf("admin signup: %d %v", status, body)
	}
	admin.userID = int64(body["id"].(float64))
	if n := followCount(t, s, admin.userID, admin.userID); n != 0 {
		t.Fatal("admin follows himself")
	}

	// New real signup auto-follows the admin.
	member := signup(t, ts, "new.member@gmail.com", "New Member")
	if n := followCount(t, s, member.userID, admin.userID); n != 1 {
		t.Fatalf("new signup follow rows = %d, want 1", n)
	}
	// Admin got exactly one follow notification for the signup.
	var notifs int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications
		WHERE user_id=? AND kind='follow'`, admin.userID).Scan(&notifs)
	if notifs != 1 {
		t.Fatalf("admin follow notifications = %d, want 1", notifs)
	}

	// Test-account signup does not auto-follow.
	throwaway := signup(t, ts, "someone@example.com", "Throwaway")
	if n := followCount(t, s, throwaway.userID, admin.userID); n != 0 {
		t.Fatal("test account auto-followed admin")
	}

	// Unfollow works and sticks: one-time backfill re-adds existing
	// users once, but after the marker is set an unfollow is final.
	if _, err := s.db.Exec(`DELETE FROM follows WHERE follower_id=?`, member.userID); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateAutoFollow(); err != nil {
		t.Fatal(err)
	}
	if n := followCount(t, s, member.userID, admin.userID); n != 1 {
		t.Fatal("backfill did not add existing real user")
	}
	if n := followCount(t, s, throwaway.userID, admin.userID); n != 0 {
		t.Fatal("backfill added test account")
	}
	status, out := member.do("POST", "/api/users/"+itoa(admin.userID)+"/follow", nil, "")
	if status != 200 || out["following"] != false {
		t.Fatalf("unfollow: %d %v", status, out)
	}
	if err := s.migrateAutoFollow(); err != nil {
		t.Fatal(err)
	}
	if n := followCount(t, s, member.userID, admin.userID); n != 0 {
		t.Fatal("unfollow was re-added by backfill")
	}

	// Blocked users are never auto-followed.
	blocked := signup(t, ts, "blocked.member@gmail.com", "Blocked Member")
	if _, err := s.db.Exec(`DELETE FROM follows WHERE follower_id=?`, blocked.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`,
		admin.userID, blocked.userID); err != nil {
		t.Fatal(err)
	}
	if s.autoFollowAdmin(blocked.userID) {
		t.Fatal("blocked user auto-followed admin")
	}
}
