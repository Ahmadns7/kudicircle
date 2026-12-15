package app

import (
	"fmt"
	"net/http/httptest"
	"testing"
)

// Scoped group admin rights (groups.go). The first signup is the site
// admin, so every test burns that account first: the group owner/admin
// under test must be ordinary users whose only power is their group role.

type groupFixture struct {
	s        *Server
	ts       *httptest.Server
	owner    *testClient
	gadmin   *testClient
	gadmin2  *testClient
	mod      *testClient
	member   *testClient
	member2  *testClient
	outsider *testClient
	groupID  int64
}

func newGroupFixture(t *testing.T) *groupFixture {
	t.Helper()
	s, ts := newTestServer(t)
	signup(t, ts, "siteadmin@groups.chat", "Site Admin") // first user = site admin
	f := &groupFixture{s: s, ts: ts}
	f.owner = signup(t, ts, "owner@groups.chat", "Owner")
	f.gadmin = signup(t, ts, "gadmin@groups.chat", "Group Admin")
	f.gadmin2 = signup(t, ts, "gadmin2@groups.chat", "Group Admin Two")
	f.mod = signup(t, ts, "mod@groups.chat", "Moderator")
	f.member = signup(t, ts, "member@groups.chat", "Member")
	f.member2 = signup(t, ts, "member2@groups.chat", "Member Two")
	f.outsider = signup(t, ts, "outsider@groups.chat", "Outsider")

	status, body := f.owner.do("POST", "/api/groups",
		map[string]any{"name": "Builders", "description": "d"}, "")
	if status != 201 {
		t.Fatalf("create group: %d %v", status, body)
	}
	f.groupID = int64(body["id"].(float64))
	for _, c := range []*testClient{f.gadmin, f.gadmin2, f.mod, f.member, f.member2} {
		if status, body := c.do("POST", fmt.Sprintf("/api/groups/%d/join", f.groupID),
			map[string]any{}, ""); status != 200 || body["status"] != "joined" {
			t.Fatalf("join: %d %v", status, body)
		}
	}
	f.setRole(t, f.owner, f.gadmin, "admin", 200)
	f.setRole(t, f.owner, f.gadmin2, "admin", 200)
	f.setRole(t, f.owner, f.mod, "moderator", 200)
	return f
}

func (f *groupFixture) setRole(t *testing.T, actor, target *testClient, role string, want int) {
	t.Helper()
	status, body := actor.do("PUT",
		fmt.Sprintf("/api/groups/%d/roles/%d", f.groupID, target.userID),
		map[string]any{"role": role}, "")
	if status != want {
		t.Fatalf("set role %s by %d on %d = %d (%v), want %d",
			role, actor.userID, target.userID, status, body, want)
	}
}

func (f *groupFixture) groupPost(t *testing.T, author *testClient, body string) int64 {
	t.Helper()
	status, resp := author.do("POST", "/api/posts",
		map[string]any{"body": body, "groupId": f.groupID}, "")
	if status != 201 {
		t.Fatalf("group post: %d %v", status, resp)
	}
	return int64(resp["id"].(float64))
}

func wantStatus(t *testing.T, what string, got, want int, body map[string]any) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %d (%v), want %d", what, got, body, want)
	}
}

func TestGroupPermissionMatrix(t *testing.T) {
	f := newGroupFixture(t)
	g := fmt.Sprintf("/api/groups/%d", f.groupID)

	// --- member: post/comment only ---
	postID := f.groupPost(t, f.member, "member post")
	if status, body := f.member2.do("POST", fmt.Sprintf("/api/posts/%d/comments", postID),
		map[string]any{"body": "nice"}, ""); status != 201 {
		t.Fatalf("member comment: %d %v", status, body)
	}
	// Non-members can neither post nor comment in the group.
	if status, _ := f.outsider.do("POST", "/api/posts",
		map[string]any{"body": "hi", "groupId": f.groupID}, ""); status != 403 {
		t.Fatalf("outsider group post = %d, want 403", status)
	}
	if status, _ := f.outsider.do("POST", fmt.Sprintf("/api/posts/%d/comments", postID),
		map[string]any{"body": "hi"}, ""); status != 403 {
		t.Fatalf("outsider group comment = %d, want 403", status)
	}
	for _, tc := range []struct {
		what, method, path string
		payload            any
	}{
		{"member rules", "PUT", g + "/rules", map[string]any{"rules": "x"}},
		{"member settings", "PUT", g, map[string]any{"description": "x"}},
		{"member pin", "PUT", g + "/pinned-post", map[string]any{"postId": postID}},
		{"member remove other post", "DELETE", fmt.Sprintf("%s/posts/%d", g, postID), nil},
		{"member remove member", "DELETE", fmt.Sprintf("%s/members/%d", g, f.member2.userID), nil},
		{"member list requests", "GET", g + "/requests", nil},
		{"member delete group", "DELETE", g, nil},
	} {
		// The member authored postID, so use member2 for that row.
		actor := f.member
		if tc.what == "member remove other post" {
			actor = f.member2
		}
		status, body := actor.do(tc.method, tc.path, tc.payload, "")
		wantStatus(t, tc.what, status, 403, body)
	}
	f.setRole(t, f.member, f.member, "moderator", 403)

	// --- moderator: pin/unpin, remove posts; no rules/settings/members/roles ---
	if status, body := f.mod.do("PUT", g+"/pinned-post",
		map[string]any{"postId": postID}, ""); status != 200 {
		t.Fatalf("mod pin: %d %v", status, body)
	}
	if status, body := f.mod.do("DELETE", g+"/pinned-post", nil, ""); status != 200 {
		t.Fatalf("mod unpin: %d %v", status, body)
	}
	for _, tc := range []struct {
		what, method, path string
		payload            any
	}{
		{"mod rules", "PUT", g + "/rules", map[string]any{"rules": "x"}},
		{"mod settings", "PUT", g, map[string]any{"description": "x"}},
		{"mod remove member", "DELETE", fmt.Sprintf("%s/members/%d", g, f.member.userID), nil},
		{"mod delete group", "DELETE", g, nil},
	} {
		status, body := f.mod.do(tc.method, tc.path, tc.payload, "")
		wantStatus(t, tc.what, status, 403, body)
	}
	f.setRole(t, f.mod, f.member, "moderator", 403)
	spamID := f.groupPost(t, f.member, "spam")
	if status, body := f.mod.do("DELETE", fmt.Sprintf("%s/posts/%d", g, spamID), nil, ""); status != 200 {
		t.Fatalf("mod remove post: %d %v", status, body)
	}
	// A post from outside the group is out of the moderator's reach.
	_, outside := f.member.do("POST", "/api/posts", map[string]any{"body": "feed post"}, "")
	outsideID := int64(outside["id"].(float64))
	if status, _ := f.mod.do("DELETE", fmt.Sprintf("%s/posts/%d", g, outsideID), nil, ""); status != 404 {
		t.Fatalf("mod removing non-group post via group route = %d, want 404", status)
	}
	if status, _ := f.mod.do("DELETE", fmt.Sprintf("/api/posts/%d", outsideID), nil, ""); status != 404 {
		t.Fatalf("mod removing other's post via generic route = %d, want 404", status)
	}

	// --- admin: rules/settings/pin/remove posts+members, set moderator ---
	if status, body := f.gadmin.do("PUT", g+"/rules",
		map[string]any{"rules": "Be kind"}, ""); status != 200 {
		t.Fatalf("admin rules: %d %v", status, body)
	}
	if status, body := f.gadmin.do("PUT", g,
		map[string]any{"description": "admin edited"}, ""); status != 200 ||
		body["description"] != "admin edited" || body["myRole"] != "admin" {
		t.Fatalf("admin settings: %d %v", status, body)
	}
	// Admin sets moderator, and demotes that moderator again...
	f.setRole(t, f.gadmin, f.member2, "moderator", 200)
	if role := f.s.s2GroupRole(f.groupID, f.member2.userID); role != "moderator" {
		t.Fatalf("member2 role = %q, want moderator", role)
	}
	f.setRole(t, f.gadmin, f.member2, "member", 200)
	// ...but never grants admin, never touches another admin or the owner.
	f.setRole(t, f.gadmin, f.member2, "admin", 403)
	f.setRole(t, f.gadmin, f.gadmin, "admin", 403) // self-escalation path stays shut
	f.setRole(t, f.gadmin, f.gadmin2, "member", 403)
	f.setRole(t, f.gadmin, f.owner, "member", 400)
	if status, _ := f.gadmin.do("DELETE",
		fmt.Sprintf("%s/roles/%d", g, f.gadmin2.userID), nil, ""); status != 403 {
		t.Fatalf("admin removing admin role = %d, want 403", status)
	}
	// Admin removes a moderator and a member, not owner/other admin.
	if status, body := f.gadmin.do("DELETE",
		fmt.Sprintf("%s/members/%d", g, f.owner.userID), nil, ""); status != 403 {
		t.Fatalf("admin remove owner = %d (%v), want 403", status, body)
	}
	if status, _ := f.gadmin.do("DELETE",
		fmt.Sprintf("%s/members/%d", g, f.gadmin2.userID), nil, ""); status != 403 {
		t.Fatalf("admin remove other admin = %d, want 403", status)
	}
	if status, body := f.gadmin.do("DELETE",
		fmt.Sprintf("%s/members/%d", g, f.mod.userID), nil, ""); status != 200 {
		t.Fatalf("admin remove moderator: %d %v", status, body)
	}
	if role := f.s.s2GroupRole(f.groupID, f.mod.userID); role != "" {
		t.Fatalf("removed moderator role = %q, want none", role)
	}
	// Removed moderator's powers are gone immediately.
	if status, _ := f.mod.do("PUT", g+"/pinned-post",
		map[string]any{"postId": postID}, ""); status != 403 {
		t.Fatalf("removed mod pin = %d, want 403", status)
	}
	adminSpam := f.groupPost(t, f.member, "more spam")
	if status, body := f.gadmin.do("DELETE",
		fmt.Sprintf("%s/posts/%d", g, adminSpam), nil, ""); status != 200 {
		t.Fatalf("admin remove post: %d %v", status, body)
	}
	if status, _ := f.gadmin.do("DELETE", g, nil, ""); status != 403 {
		t.Fatalf("admin delete group = %d, want 403", status)
	}

	// Author can always remove their own group post.
	ownID := f.groupPost(t, f.member, "mine to delete")
	if status, body := f.member.do("DELETE",
		fmt.Sprintf("%s/posts/%d", g, ownID), nil, ""); status != 200 {
		t.Fatalf("author remove own post: %d %v", status, body)
	}

	// --- owner: grants admin, removes admin, deletes group ---
	f.setRole(t, f.owner, f.member2, "admin", 200)
	if status, body := f.owner.do("DELETE",
		fmt.Sprintf("%s/members/%d", g, f.gadmin2.userID), nil, ""); status != 200 {
		t.Fatalf("owner remove admin: %d %v", status, body)
	}
	// Owner cannot leave (would orphan the group).
	if status, _ := f.owner.do("POST", g+"/leave", map[string]any{}, ""); status != 400 {
		t.Fatalf("owner leave = %d, want 400", status)
	}
	// Audit trail recorded the group-admin actions.
	var audits int
	_ = f.s.db.QueryRow(`SELECT COUNT(*) FROM admin_audit_log
		WHERE target_type='group' AND target_id=? AND action LIKE 'group.%'`,
		f.groupID).Scan(&audits)
	if audits < 5 {
		t.Fatalf("group audit rows = %d, want >= 5", audits)
	}
	if status, body := f.owner.do("DELETE", g, nil, ""); status != 200 {
		t.Fatalf("owner delete group: %d %v", status, body)
	}
	if status, _ := f.owner.do("GET", g, nil, ""); status != 404 {
		t.Fatalf("deleted group GET = %d, want 404", status)
	}
	var posts int
	_ = f.s.db.QueryRow(`SELECT COUNT(*) FROM posts WHERE group_id=?`, f.groupID).Scan(&posts)
	if posts != 0 {
		t.Fatalf("group posts left after delete = %d, want 0", posts)
	}
}

func TestGroupJoinApproval(t *testing.T) {
	f := newGroupFixture(t)
	applicant := signup(t, f.ts, "applicant@groups.chat", "Applicant")
	applicant2 := signup(t, f.ts, "applicant2@groups.chat", "Applicant Two")

	status, body := f.owner.do("POST", "/api/groups", map[string]any{
		"name": "Approval Club", "description": "ask first", "joinApproval": true,
	}, "")
	if status != 201 {
		t.Fatalf("create approval group: %d %v", status, body)
	}
	gid := int64(body["id"].(float64))
	g := fmt.Sprintf("/api/groups/%d", gid)
	// Owner staffs it: gadmin = admin, mod = moderator, member = member.
	for _, c := range []*testClient{f.gadmin, f.mod, f.member} {
		if status, _ := c.do("POST", g+"/join", map[string]any{}, ""); status != 200 {
			t.Fatalf("staff join request = %d", status)
		}
		if status, body := f.owner.do("POST",
			fmt.Sprintf("%s/requests/%d/approve", g, c.userID), map[string]any{}, ""); status != 200 {
			t.Fatalf("owner approve staff: %d %v", status, body)
		}
	}
	for target, role := range map[*testClient]string{f.gadmin: "admin", f.mod: "moderator"} {
		if status, body := f.owner.do("PUT",
			fmt.Sprintf("%s/roles/%d", g, target.userID),
			map[string]any{"role": role}, ""); status != 200 {
			t.Fatalf("owner set %s: %d %v", role, status, body)
		}
	}

	// Joining files a pending request instead of membership.
	status, body = applicant.do("POST", g+"/join", map[string]any{}, "")
	if status != 200 || body["status"] != "pending" || body["joined"] != false {
		t.Fatalf("applicant join: %d %v, want pending", status, body)
	}
	if status, body := applicant.do("GET", g, nil, ""); status != 200 ||
		body["joined"] != false || body["joinPending"] != true || body["joinApproval"] != true {
		t.Fatalf("applicant group view: %d %v", status, body)
	}
	if status, _ := applicant.do("POST", "/api/posts",
		map[string]any{"body": "let me in", "groupId": gid}, ""); status != 403 {
		t.Fatalf("pending applicant post = %d, want 403", status)
	}
	// Members cannot see or decide requests; moderator can do both.
	if status, _ := f.member.do("GET", g+"/requests", nil, ""); status != 403 {
		t.Fatalf("member list requests = %d, want 403", status)
	}
	if status, _ := f.member.do("POST",
		fmt.Sprintf("%s/requests/%d/approve", g, applicant.userID),
		map[string]any{}, ""); status != 403 {
		t.Fatalf("member approve = %d, want 403", status)
	}
	status, body = f.mod.do("GET", g+"/requests", nil, "")
	if status != 200 || len(body["requests"].([]any)) != 1 {
		t.Fatalf("mod list requests: %d %v", status, body)
	}
	if status, body := f.mod.do("POST",
		fmt.Sprintf("%s/requests/%d/approve", g, applicant.userID),
		map[string]any{}, ""); status != 200 {
		t.Fatalf("mod approve: %d %v", status, body)
	}
	if role := f.s.s2GroupRole(gid, applicant.userID); role != "member" {
		t.Fatalf("approved applicant role = %q, want member", role)
	}
	// Double-decide is a 404, not a silent success.
	if status, _ := f.mod.do("POST",
		fmt.Sprintf("%s/requests/%d/approve", g, applicant.userID),
		map[string]any{}, ""); status != 404 {
		t.Fatalf("re-approve = %d, want 404", status)
	}

	// Admin denies the second applicant; they may re-request, then
	// cancel by leaving (which clears the pending request).
	if status, _ := applicant2.do("POST", g+"/join", map[string]any{}, ""); status != 200 {
		t.Fatalf("applicant2 join = %d", status)
	}
	if status, body := f.gadmin.do("POST",
		fmt.Sprintf("%s/requests/%d/deny", g, applicant2.userID),
		map[string]any{}, ""); status != 200 {
		t.Fatalf("admin deny: %d %v", status, body)
	}
	if role := f.s.s2GroupRole(gid, applicant2.userID); role != "" {
		t.Fatalf("denied applicant role = %q, want none", role)
	}
	if status, body := applicant2.do("POST", g+"/join", map[string]any{}, ""); status != 200 ||
		body["status"] != "pending" {
		t.Fatalf("re-request after deny: %d %v", status, body)
	}
	if status, _ := applicant2.do("POST", g+"/leave", map[string]any{}, ""); status != 200 {
		t.Fatalf("cancel request via leave = %d", status)
	}
	if _, body := f.mod.do("GET", g+"/requests", nil, ""); len(body["requests"].([]any)) != 0 {
		t.Fatalf("requests after cancel: %v", body)
	}

	// Admin turns approval off: joining is immediate again.
	if status, body := f.gadmin.do("PUT", g,
		map[string]any{"joinApproval": false}, ""); status != 200 || body["joinApproval"] != false {
		t.Fatalf("admin disable approval: %d %v", status, body)
	}
	if status, body := applicant2.do("POST", g+"/join", map[string]any{}, ""); status != 200 ||
		body["status"] != "joined" {
		t.Fatalf("join after approval off: %d %v", status, body)
	}
}

// Group roles are scoped: a group admin is still an ordinary user for
// every site-admin and wallet surface.
func TestGroupAdminIsNotSiteAdmin(t *testing.T) {
	f := newGroupFixture(t)
	victim := f.member

	// Victim has money; the group admin must not see or move it.
	if status, body := victim.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "10000"}, "group-admin-test-dep"); status != 201 {
		t.Fatalf("victim deposit: %d %v", status, body)
	}
	victimBalance := f.s.balance(userAccount(victim.userID))
	if victimBalance <= 0 {
		t.Fatalf("victim balance = %d, want > 0", victimBalance)
	}

	for _, tc := range []struct {
		what, method, path string
		payload            any
	}{
		{"admin dashboard", "GET", "/api/admin/dashboard", nil},
		{"admin platform users", "GET", "/api/admin/platform/users", nil},
		{"admin audit log", "GET", "/api/admin/audit-log", nil},
		{"ban site user", "POST", fmt.Sprintf("/api/admin/users/%d/ban", victim.userID),
			map[string]any{"banned": true}},
		{"platform ban", "POST", fmt.Sprintf("/api/admin/platform/users/%d/ban", victim.userID),
			map[string]any{"banned": true}},
		{"platform wallet", "GET", "/api/admin/platform-wallet", nil},
		{"cashouts list", "GET", "/api/admin/cashouts", nil},
		{"cashout review", "POST", "/api/admin/cashouts/1/review",
			map[string]any{"approve": true}},
		{"fee settings write", "PUT", "/api/admin/fees", map[string]any{}},
		{"maintenance write", "PUT", "/api/admin/platform/maintenance",
			map[string]any{"enabled": true}},
	} {
		status, body := f.gadmin.do(tc.method, tc.path, tc.payload, "")
		wantStatus(t, "group admin "+tc.what, status, 403, body)
	}
	// Same for the group owner and moderator: group power only.
	for _, actor := range []*testClient{f.owner, f.mod} {
		if status, _ := actor.do("GET", "/api/admin/dashboard", nil, ""); status != 403 {
			t.Fatalf("group role %d admin dashboard = %d, want 403", actor.userID, status)
		}
		if status, _ := actor.do("POST",
			fmt.Sprintf("/api/admin/users/%d/ban", victim.userID),
			map[string]any{"banned": true}, ""); status != 403 {
			t.Fatalf("group role %d ban = %d, want 403", actor.userID, status)
		}
	}

	// Victim is unbanned and their balance is untouched; the group
	// admin's own wallet view shows only their own (empty) wallet.
	var banned, isAdmin int
	_ = f.s.db.QueryRow(`SELECT is_banned FROM users WHERE id=?`, victim.userID).Scan(&banned)
	_ = f.s.db.QueryRow(`SELECT is_admin FROM users WHERE id=?`, f.gadmin.userID).Scan(&isAdmin)
	if banned != 0 || isAdmin != 0 {
		t.Fatalf("banned=%d groupAdminIsSiteAdmin=%d, want 0/0", banned, isAdmin)
	}
	if got := f.s.balance(userAccount(victim.userID)); got != victimBalance {
		t.Fatalf("victim balance changed: %d -> %d", victimBalance, got)
	}
	status, body := f.gadmin.do("GET", "/api/wallet", nil, "")
	if status != 200 {
		t.Fatalf("group admin own wallet: %d %v", status, body)
	}
	if bal, _ := body["availableKobo"].(float64); int64(bal) != f.s.balance(userAccount(f.gadmin.userID)) ||
		int64(bal) == victimBalance {
		t.Fatalf("group admin wallet balance = %v, want own only", body["availableKobo"])
	}
}
