package app

// Regression tests for the audit fixes: common-password + username guard
// wiring, moderation-hidden reads, block/mute enforcement, panic freeze
// on money routes, admin separation of duties, group-role membership,
// edit-post audience preservation, TOTP failure throttling, API
// Cache-Control, and .map refusal.

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSignupRejectsCommonPasswordAndGuardedUsername(t *testing.T) {
	_, ts := newTestServer(t)
	c := &testClient{t: t, server: ts}
	// Common password (blocklist) is rejected at signup.
	status, body := c.do("POST", "/api/auth/signup", merge(map[string]any{
		"email": "common@example.com", "name": "Common", "password": "password123",
	}, captchaPayload(t, ts)), "")
	if status != 400 || !strings.Contains(fmt.Sprint(body["error"]), "too common") {
		t.Fatalf("common password signup: %d %v", status, body)
	}
	// Brand-impersonating username is rejected by the guard.
	status, body = c.do("POST", "/api/auth/signup", merge(map[string]any{
		"email": "brand@example.com", "name": "Brand", "username": "kudicircle_team",
		"password": "mango-tractor-42",
	}, captchaPayload(t, ts)), "")
	if status != 409 {
		t.Fatalf("brand username signup: %d %v", status, body)
	}
	// Reset also rejects common passwords via passwordProblem.
	if msg := passwordProblem("qwerty123", "", ""); msg == "" {
		t.Fatal("passwordProblem accepted a common password")
	}
}

func TestUpdateMeRenameUsesUsernameGuard(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "alice2@example.com", "Alice")
	bob := signup(t, ts, "bob2@example.com", "Bob")
	_ = s
	// Renaming onto a brand name is rejected.
	status, body := bob.do("PATCH", "/api/me", map[string]any{
		"name": "Bob", "username": "mercureal_official",
	}, "")
	if status != 409 {
		t.Fatalf("rename to brand: %d %v", status, body)
	}
	// Renaming to a name confusingly similar to Alice's is rejected.
	var aliceName string
	_ = s.db.QueryRow(`SELECT username FROM users WHERE id=?`, alice.userID).Scan(&aliceName)
	status, _ = bob.do("PATCH", "/api/me", map[string]any{
		"name": "Bob", "username": aliceName + "x",
	}, "")
	if status != 409 {
		t.Fatalf("rename to similar %q: %d", aliceName+"x", status)
	}
	// Keeping the current username while editing the profile works.
	var bobName string
	_ = s.db.QueryRow(`SELECT username FROM users WHERE id=?`, bob.userID).Scan(&bobName)
	status, body = bob.do("PATCH", "/api/me", map[string]any{
		"name": "Bob Updated", "username": bobName,
	}, "")
	if status != 200 {
		t.Fatalf("profile edit keeping username: %d %v", status, body)
	}
	// A fresh, dissimilar rename works.
	status, body = bob.do("PATCH", "/api/me", map[string]any{
		"name": "Bob Updated", "username": "zebra_fan_99",
	}, "")
	if status != 200 || body["username"] != "zebra_fan_99" {
		t.Fatalf("fresh rename: %d %v", status, body)
	}
}

func TestModerationHiddenPostAndMessageReads(t *testing.T) {
	s, ts := newTestServer(t)
	author := signup(t, ts, "author@example.com", "Author")
	viewer := signup(t, ts, "viewer@example.com", "Viewer")
	befriend(author, viewer)
	status, body := author.do("POST", "/api/posts", map[string]any{"body": "visible post"}, "")
	if status != 201 {
		t.Fatalf("create post: %d %v", status, body)
	}
	postID := int64(body["id"].(float64))
	if _, list := viewer.doList("GET", "/api/posts"); len(list) != 1 {
		t.Fatalf("feed before hide: %d posts", len(list))
	}
	_, _ = s.db.Exec(`UPDATE posts SET moderation_hidden=1 WHERE id=?`, postID)
	if _, list := viewer.doList("GET", "/api/posts"); len(list) != 0 {
		t.Fatalf("feed after hide: %d posts, want 0", len(list))
	}
	if _, list := author.doList("GET", "/api/posts"); len(list) != 0 {
		t.Fatalf("author feed after hide: %d posts, want 0", len(list))
	}
	if status, _ := viewer.doList("GET", fmt.Sprintf("/api/posts/%d/comments", postID)); status != 404 {
		t.Fatalf("comments on hidden post: %d, want 404", status)
	}
	// Messages: hidden message disappears from both conversation reads.
	status, _ = author.do("POST", fmt.Sprintf("/api/messages/%d", viewer.userID),
		map[string]any{"body": "hello there"}, "")
	if status != 201 {
		t.Fatalf("send message: %d", status)
	}
	if _, list := viewer.doList("GET", fmt.Sprintf("/api/messages/%d", author.userID)); len(list) != 1 {
		t.Fatalf("messages before hide: %d", len(list))
	}
	_, _ = s.db.Exec(`UPDATE messages SET moderation_hidden=1`)
	if _, list := viewer.doList("GET", fmt.Sprintf("/api/messages/%d", author.userID)); len(list) != 0 {
		t.Fatalf("messages after hide: %d, want 0", len(list))
	}
	if _, list := viewer.doList("GET", fmt.Sprintf("/api/conversations/%d/messages", author.userID)); len(list) != 0 {
		t.Fatalf("conversation after hide: %d, want 0", len(list))
	}
}

func TestBlockAndMuteEnforcement(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "alice3@example.com", "Alice")
	bob := signup(t, ts, "bob3@example.com", "Bob")
	// Bob posts; Alice mutes Bob -> feed hides him, profile posts do not.
	status, body := bob.do("POST", "/api/posts", map[string]any{"body": "bob post"}, "")
	if status != 201 {
		t.Fatalf("bob post: %d %v", status, body)
	}
	postID := int64(body["id"].(float64))
	_, _ = s.db.Exec(`INSERT INTO user_mutes(muter_id,muted_id) VALUES(?,?)`, alice.userID, bob.userID)
	if _, list := alice.doList("GET", "/api/posts"); len(list) != 0 {
		t.Fatalf("muted author in feed: %d posts", len(list))
	}
	// Alice blocks Bob: every direct interaction from Bob is refused.
	_, _ = s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`, alice.userID, bob.userID)
	checks := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"message", "POST", fmt.Sprintf("/api/messages/%d", alice.userID), map[string]any{"body": "hi"}},
		{"follow", "POST", fmt.Sprintf("/api/users/%d/follow", alice.userID), nil},
		{"poke", "POST", fmt.Sprintf("/api/users/%d/poke", alice.userID), nil},
		{"friend", "POST", fmt.Sprintf("/api/friends/%d", alice.userID), nil},
	}
	for _, tc := range checks {
		if status, body := bob.do(tc.method, tc.path, tc.body, ""); status != 403 {
			t.Errorf("blocked %s: %d %v, want 403", tc.name, status, body)
		}
	}
	// Commenting on the blocker's post is refused too. (Alice needs a post.)
	status, body = alice.do("POST", "/api/posts", map[string]any{"body": "alice post"}, "")
	if status != 201 {
		t.Fatalf("alice post: %d %v", status, body)
	}
	alicePost := int64(body["id"].(float64))
	if status, _ := bob.do("POST", fmt.Sprintf("/api/posts/%d/comments", alicePost),
		map[string]any{"body": "nice"}, ""); status != 403 {
		t.Errorf("blocked comment: %d, want 403", status)
	}
	// And the blocker cannot comment on the blocked user's post either.
	if status, _ := alice.do("POST", fmt.Sprintf("/api/posts/%d/comments", postID),
		map[string]any{"body": "nice"}, ""); status != 403 {
		t.Errorf("blocker comment: %d, want 403", status)
	}
}

func TestPanicFreezeBlocksMoneyGuard(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "frozen@example.com", "Frozen")
	_, _ = s.db.Exec(`UPDATE users SET wallet_frozen=1 WHERE id=?`, user.userID)
	status, body := user.do("POST", "/api/wallet/deposit", map[string]any{"amount": "1000"}, "dep-frozen-1")
	if status != 403 || !strings.Contains(fmt.Sprint(body["error"]), "panic-frozen") {
		t.Fatalf("frozen deposit: %d %v", status, body)
	}
	_, _ = s.db.Exec(`UPDATE users SET wallet_frozen=0 WHERE id=?`, user.userID)
	status, body = user.do("POST", "/api/wallet/deposit", map[string]any{"amount": "1000"}, "dep-frozen-2")
	if status != 201 {
		t.Fatalf("unfrozen deposit: %d %v", status, body)
	}
}

func TestAdminCannotBanAdminOrReviewOwnCashout(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin1@example.com", "Admin One") // first user = admin
	other := signup(t, ts, "other@example.com", "Other")
	_, _ = s.db.Exec(`UPDATE users SET is_admin=1 WHERE id=?`, other.userID)
	if status, body := admin.do("POST", fmt.Sprintf("/api/admin/users/%d/ban", other.userID),
		map[string]any{"banned": true}, ""); status != 403 {
		t.Fatalf("ban admin: %d %v, want 403", status, body)
	}
	// Admin funds own wallet, cashes out, and must not review it.
	if status, body := admin.do("POST", "/api/wallet/deposit", map[string]any{"amount": "5000"}, "dep-admin-1"); status != 201 {
		t.Fatalf("admin deposit: %d %v", status, body)
	}
	makeCashoutEligible(t, s, admin.userID)
	status, body := admin.do("POST", "/api/wallet/cashout", map[string]any{"amount": "1000", "password": "mango-tractor-42"}, "cash-admin-1")
	if status != 201 {
		t.Fatalf("admin cashout: %d %v", status, body)
	}
	cashoutID := int64(body["id"].(float64))
	if status, body := admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", cashoutID),
		map[string]any{"approve": true, "password": "mango-tractor-42"}, "rev-own-1"); status != 403 {
		t.Fatalf("review own cashout: %d %v, want 403", status, body)
	}
	// The other admin can review it.
	if status, body := other.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", cashoutID),
		map[string]any{"approve": true, "password": "mango-tractor-42"}, "rev-other-1"); status != 200 {
		t.Fatalf("review by other admin: %d %v", status, body)
	}
}

func TestGroupRoleRequiresMembershipAndLeaveClearsRole(t *testing.T) {
	s, ts := newTestServer(t)
	owner := signup(t, ts, "owner@example.com", "Owner")
	member := signup(t, ts, "member@example.com", "Member")
	status, body := owner.do("POST", "/api/groups", map[string]any{"name": "Builders"}, "")
	if status != 201 {
		t.Fatalf("create group: %d %v", status, body)
	}
	groupID := int64(body["id"].(float64))
	if status, _ := member.do("POST", fmt.Sprintf("/api/groups/%d/join", groupID), nil, ""); status != 200 {
		t.Fatalf("join: %d", status)
	}
	_, _ = s.db.Exec(`INSERT INTO s2_group_roles(group_id,user_id,role,granted_by) VALUES(?,?,'admin',?)`,
		groupID, member.userID, owner.userID)
	if got := s.s2GroupRole(groupID, member.userID); got != "admin" {
		t.Fatalf("role while member = %q, want admin", got)
	}
	// Leaving deletes the role row and the effective role.
	if status, _ := member.do("POST", fmt.Sprintf("/api/groups/%d/leave", groupID), nil, ""); status != 200 {
		t.Fatalf("leave: %d", status)
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM s2_group_roles WHERE group_id=? AND user_id=?`,
		groupID, member.userID).Scan(&n)
	if n != 0 {
		t.Fatal("role row survived leaving the group")
	}
	if got := s.s2GroupRole(groupID, member.userID); got != "" {
		t.Fatalf("role after leave = %q, want empty", got)
	}
	// Even a stale role row (pre-fix data) grants nothing to a non-member.
	_, _ = s.db.Exec(`INSERT INTO s2_group_roles(group_id,user_id,role,granted_by) VALUES(?,?,'admin',?)`,
		groupID, member.userID, owner.userID)
	if got := s.s2GroupRole(groupID, member.userID); got != "" {
		t.Fatalf("stale role for non-member = %q, want empty", got)
	}
}

func TestEditPostPreservesAudienceWhenOmitted(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "editor@example.com", "Editor")
	status, body := user.do("POST", "/api/posts", map[string]any{
		"body": "private note", "audience": "only_me",
	}, "")
	if status != 201 {
		t.Fatalf("create: %d %v", status, body)
	}
	postID := int64(body["id"].(float64))
	status, body = user.do("PATCH", fmt.Sprintf("/api/posts/%d", postID),
		map[string]any{"body": "private note edited"}, "")
	if status != 200 {
		t.Fatalf("edit: %d %v", status, body)
	}
	var audience string
	_ = s.db.QueryRow(`SELECT audience FROM posts WHERE id=?`, postID).Scan(&audience)
	if audience != "only_me" {
		t.Fatalf("audience after edit = %q, want only_me preserved", audience)
	}
}

func TestTOTPFailuresRecordedAsLoginAttempts(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "totp@example.com", "Totp")
	// Enable 2FA directly (secret value is irrelevant; wrong codes fail).
	_, _ = s.db.Exec(`UPDATE users SET totp_enabled=1, totp_secret='JBSWY3DPEHPK3PXP' WHERE id=?`, user.userID)
	c := &testClient{t: t, server: ts}
	// Empty code = first leg, not a failure.
	status, body := c.do("POST", "/api/auth/login", map[string]any{
		"identifier": "totp@example.com", "password": "mango-tractor-42",
	}, "")
	if status != 401 || body["twoFactorRequired"] != true {
		t.Fatalf("first leg: %d %v", status, body)
	}
	if n := s.failedLogins("totp@example.com", "127.0.0.1"); n != 0 {
		t.Fatalf("empty code recorded %d failures, want 0", n)
	}
	// Wrong codes count toward throttling. Pick a code that is
	// definitely not the current TOTP value.
	wrongCode := "000000"
	if valid, err := totpCodeAt("JBSWY3DPEHPK3PXP", time.Now()); err == nil && valid == wrongCode {
		wrongCode = "111111"
	}
	for i := 0; i < 3; i++ {
		status, _ = c.do("POST", "/api/auth/login", map[string]any{
			"identifier": "totp@example.com", "password": "mango-tractor-42",
			"twoFactorCode": wrongCode,
		}, "")
		if status != 401 {
			t.Fatalf("wrong code %d: %d", i, status)
		}
	}
	var failures int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM login_attempts WHERE identifier='totp@example.com' AND success=0`).Scan(&failures)
	if failures != 3 {
		t.Fatalf("recorded TOTP failures = %d, want 3", failures)
	}
	// Now the captcha gate applies to the next attempt.
	status, body = c.do("POST", "/api/auth/login", map[string]any{
		"identifier": "totp@example.com", "password": "mango-tractor-42",
		"twoFactorCode": wrongCode,
	}, "")
	if status != 400 || body["captchaRequired"] != true {
		t.Fatalf("captcha gate after TOTP failures: %d %v", status, body)
	}
}

func TestAPIResponsesNoStoreAndMapRefused(t *testing.T) {
	_, ts, _, _ := newHardeningServer(t)
	// Authenticated-API-shaped response (401 here) is private, no-store.
	res, _ := get(t, ts.URL+"/api/me", nil)
	if got := res.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("/api/me Cache-Control = %q, want private, no-store", got)
	}
	// Static assets keep their public caching (handler overrides).
	res, _ = get(t, ts.URL+"/assets/index-AbC123.js", nil)
	if got := res.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("asset Cache-Control = %q", got)
	}
	// A .map file present in the web dir is still refused.
	webDir := os.Getenv("WEB_DIR")
	if err := os.WriteFile(filepath.Join(webDir, "assets", "index-AbC123.js.map"),
		[]byte(`{"version":3,"sources":["secret.ts"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res, body := get(t, ts.URL+"/assets/index-AbC123.js.map", nil)
	if res.StatusCode != http.StatusNotFound || strings.Contains(string(body), "secret.ts") {
		t.Errorf(".map served: %d %s", res.StatusCode, body)
	}
}

func TestFirstUserIsAdminSecondIsNot(t *testing.T) {
	s, ts := newTestServer(t)
	first := signup(t, ts, "first@example.com", "First")
	second := signup(t, ts, "second@example.com", "Second")
	var a1, a2 int
	_ = s.db.QueryRow(`SELECT is_admin FROM users WHERE id=?`, first.userID).Scan(&a1)
	_ = s.db.QueryRow(`SELECT is_admin FROM users WHERE id=?`, second.userID).Scan(&a2)
	if a1 != 1 || a2 != 0 {
		t.Fatalf("is_admin first=%d second=%d, want 1/0", a1, a2)
	}
}
