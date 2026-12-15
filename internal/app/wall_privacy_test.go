package app

import "testing"

// Wall comments (GET|POST /api/users/{id}/wall) must enforce the same
// privacy gates as the rich profile's wall section: per-section wall
// privacy, privacy_visibility, blocks in either direction, and the
// banned/deactivated 404 rule. Posting requires the same access as
// reading.

func wallPath(owner *testClient) string {
	return "/api/users/" + itoa(owner.userID) + "/wall"
}

func setWallPrivacy(t *testing.T, owner *testClient, level string) {
	t.Helper()
	if status, body := owner.do("PATCH", "/api/me/profile", map[string]any{
		"privacy": map[string]any{"wall": level},
	}, ""); status != 200 {
		t.Fatalf("set wall privacy %s: %d %v", level, status, body)
	}
}

func expectWall(t *testing.T, c *testClient, owner *testClient, wantRead, wantPost int) {
	t.Helper()
	if status, _ := c.doList("GET", wallPath(owner)); status != wantRead {
		t.Fatalf("GET wall as user %d = %d, want %d", c.userID, status, wantRead)
	}
	if status, body := c.do("POST", wallPath(owner), map[string]any{"body": "hello wall"}, ""); status != wantPost {
		t.Fatalf("POST wall as user %d = %d %v, want %d", c.userID, status, body, wantPost)
	}
}

func TestWallPublicStrangerAndOwner(t *testing.T) {
	_, ts := profileTestServer(t)
	owner := signup(t, ts, "wall-owner@test.chat", "Wall Owner")
	stranger := signup(t, ts, "wall-stranger@test.chat", "Wall Stranger")

	// Default wall privacy is public: stranger may read and post.
	expectWall(t, stranger, owner, 200, 201)
	expectWall(t, owner, owner, 200, 201)

	status, list := stranger.doList("GET", wallPath(owner))
	if status != 200 || len(list) != 2 {
		t.Fatalf("public wall list: %d %v", status, list)
	}

	// Nonexistent owner 404s for both verbs (no empty-list leak).
	if status, _ := stranger.doList("GET", "/api/users/999999/wall"); status != 404 {
		t.Fatalf("GET wall of missing user = %d, want 404", status)
	}
	if status, _ := stranger.do("POST", "/api/users/999999/wall",
		map[string]any{"body": "hi"}, ""); status != 404 {
		t.Fatalf("POST wall of missing user = %d, want 404", status)
	}
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.doList("GET", wallPath(owner)); status != 401 {
		t.Fatalf("anon GET wall = %d, want 401", status)
	}
}

func TestWallOnlyMe(t *testing.T) {
	_, ts := profileTestServer(t)
	owner := signup(t, ts, "onlyme-owner@test.chat", "Only Me Owner")
	friend := signup(t, ts, "onlyme-friend@test.chat", "Only Me Friend")
	stranger := signup(t, ts, "onlyme-stranger@test.chat", "Only Me Stranger")
	befriendProfile(t, owner, friend)
	setWallPrivacy(t, owner, "only_me")

	expectWall(t, stranger, owner, 403, 403)
	// Accepted friends are still shut out of an only_me wall.
	expectWall(t, friend, owner, 403, 403)
	expectWall(t, owner, owner, 200, 201)

	// The denied posts must not have landed: owner sees only their own.
	_, list := owner.doList("GET", wallPath(owner))
	if len(list) != 1 || list[0].(map[string]any)["authorId"].(float64) != float64(owner.userID) {
		t.Fatalf("denied wall posts leaked in: %v", list)
	}
}

func TestWallFriendsOnly(t *testing.T) {
	_, ts := profileTestServer(t)
	owner := signup(t, ts, "friends-owner@test.chat", "Friends Owner")
	friend := signup(t, ts, "friends-friend@test.chat", "Friends Friend")
	pending := signup(t, ts, "friends-pending@test.chat", "Friends Pending")
	stranger := signup(t, ts, "friends-stranger@test.chat", "Friends Stranger")
	befriendProfile(t, owner, friend)
	if status, body := pending.do("POST", "/api/friends/"+itoa(owner.userID), nil, ""); status != 201 {
		t.Fatalf("pending friend request: %d %v", status, body)
	}
	setWallPrivacy(t, owner, "friends")

	expectWall(t, stranger, owner, 403, 403)
	// A pending request does not count as friendship.
	expectWall(t, pending, owner, 403, 403)
	expectWall(t, friend, owner, 200, 201)
	expectWall(t, owner, owner, 200, 201)
}

func TestWallBlockedEitherDirection(t *testing.T) {
	s, ts := profileTestServer(t)
	owner := signup(t, ts, "blocked-owner@test.chat", "Blocked Owner")
	blockedByOwner := signup(t, ts, "blocked-a@test.chat", "Blocked A")
	blockerOfOwner := signup(t, ts, "blocked-b@test.chat", "Blocked B")
	friend := signup(t, ts, "blocked-friend@test.chat", "Blocked Friend")
	befriendProfile(t, owner, friend)
	// Wall stays public; the block alone must deny access.
	for _, pair := range [][2]int64{
		{owner.userID, blockedByOwner.userID},
		{blockerOfOwner.userID, owner.userID},
		{owner.userID, friend.userID}, // even an accepted friend
	} {
		if _, err := s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`,
			pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}

	expectWall(t, blockedByOwner, owner, 403, 403)
	expectWall(t, blockerOfOwner, owner, 403, 403)
	expectWall(t, friend, owner, 403, 403)
	expectWall(t, owner, owner, 200, 201)
}

func TestWallVisibilityGate(t *testing.T) {
	s, ts := profileTestServer(t)
	owner := signup(t, ts, "vis-owner@test.chat", "Visibility Owner")
	friend := signup(t, ts, "vis-friend@test.chat", "Visibility Friend")
	stranger := signup(t, ts, "vis-stranger@test.chat", "Visibility Stranger")
	befriendProfile(t, owner, friend)
	// Wall section stays public; profile visibility alone must gate it.
	for _, visibility := range []string{"private", "friends"} {
		if _, err := s.db.Exec(`UPDATE users SET privacy_visibility=? WHERE id=?`,
			visibility, owner.userID); err != nil {
			t.Fatal(err)
		}
		expectWall(t, stranger, owner, 403, 403)
		expectWall(t, friend, owner, 200, 201)
		expectWall(t, owner, owner, 200, 201)
	}

	// Both gates apply together: a friend passes private visibility but
	// not an only_me wall section.
	setWallPrivacy(t, owner, "only_me")
	expectWall(t, friend, owner, 403, 403)
	expectWall(t, owner, owner, 200, 201)
}

func TestWallBannedDeactivatedOwner(t *testing.T) {
	s, ts := profileTestServer(t)
	admin := signup(t, ts, "wall-admin@test.chat", "Wall Admin") // first user = admin
	owner := signup(t, ts, "wall-banned@test.chat", "Wall Banned")
	stranger := signup(t, ts, "wall-outsider@test.chat", "Wall Outsider")

	// Banned owner: 404 for strangers (existence not leaked, matching
	// the profile), still readable by an admin on a public wall.
	if _, err := s.db.Exec(`UPDATE users SET is_banned=1 WHERE id=?`, owner.userID); err != nil {
		t.Fatal(err)
	}
	expectWall(t, stranger, owner, 404, 404)
	if status, _ := admin.doList("GET", wallPath(owner)); status != 200 {
		t.Fatalf("admin GET banned owner's wall = %d, want 200", status)
	}

	// Deactivated owner: same 404 rule.
	if _, err := s.db.Exec(`UPDATE users SET is_banned=0,deactivated_at=datetime('now') WHERE id=?`,
		owner.userID); err != nil {
		t.Fatal(err)
	}
	expectWall(t, stranger, owner, 404, 404)
	if status, _ := admin.doList("GET", wallPath(owner)); status != 200 {
		t.Fatalf("admin GET deactivated owner's wall = %d, want 200", status)
	}
}
