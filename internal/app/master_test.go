package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const masterTestPassword = "mango-tractor-42" // signup() password

type masterFixture struct {
	s                  *Server
	master, admin, mod *testClient
	plain, target      *testClient
}

func setupMasterFixture(t *testing.T) masterFixture {
	t.Helper()
	s, ts := newTestServer(t)
	f := masterFixture{s: s}
	f.master = signup(t, ts, "master.staff@gmail.com", "Master Staff")
	f.admin = signup(t, ts, "admin.staff@gmail.com", "Admin Staff")
	f.mod = signup(t, ts, "mod.staff@gmail.com", "Mod Staff")
	f.plain = signup(t, ts, "plain.staff@gmail.com", "Plain Staff")
	f.target = signup(t, ts, "target.staff@gmail.com", "Target Staff")
	// Founder account + a legacy admin (is_admin, no role yet).
	if _, err := s.db.Exec(`UPDATE users SET username=?,is_admin=1 WHERE id=?`,
		founderUsername, f.master.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE users SET is_admin=1 WHERE id=?`, f.admin.userID); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateBadges(); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateMaster(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE users SET staff_role='moderator',is_admin=0 WHERE id=?`,
		f.mod.userID); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f masterFixture) roleOf(t *testing.T, userID int64) (string, int) {
	t.Helper()
	var role string
	var isAdmin int
	if err := f.s.db.QueryRow(`SELECT COALESCE(staff_role,''),is_admin FROM users WHERE id=?`, userID).
		Scan(&role, &isAdmin); err != nil {
		t.Fatal(err)
	}
	return role, isAdmin
}

func mustStatus(t *testing.T, got, want int, what string, body map[string]any) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %d, want %d: %v", what, got, want, body)
	}
}

func badgeListHas(body map[string]any, field, key string) (map[string]any, bool) {
	list, _ := body[field].([]any)
	for _, item := range list {
		m, _ := item.(map[string]any)
		if m != nil && m["key"] == key {
			return m, true
		}
	}
	return nil, false
}

func masterAuditCount(t *testing.T, s *Server, action string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM admin_audit_log WHERE action=?`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMasterSeedAndMe(t *testing.T) {
	f := setupMasterFixture(t)
	if role, isAdmin := f.roleOf(t, f.master.userID); role != "master" || isAdmin != 1 {
		t.Fatalf("founder role=%q isAdmin=%d, want master/1", role, isAdmin)
	}
	if role, isAdmin := f.roleOf(t, f.admin.userID); role != "admin" || isAdmin != 1 {
		t.Fatalf("legacy admin role=%q isAdmin=%d, want admin/1", role, isAdmin)
	}
	if role, _ := f.roleOf(t, f.plain.userID); role != "" {
		t.Fatalf("plain role=%q, want ''", role)
	}
	// Idempotent re-migration: still exactly one master.
	if err := f.s.migrateMaster(); err != nil {
		t.Fatal(err)
	}
	var masters int
	_ = f.s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE staff_role='master'`).Scan(&masters)
	if masters != 1 {
		t.Fatalf("masters=%d, want 1", masters)
	}
	// /api/me exposes staffRole.
	for client, want := range map[*testClient]string{
		f.master: "master", f.admin: "admin", f.mod: "moderator", f.plain: "",
	} {
		st, body := client.do("GET", "/api/me", nil, "")
		mustStatus(t, st, 200, "me", body)
		got, _ := body["staffRole"].(string)
		if got != want {
			t.Fatalf("me staffRole=%q, want %q (%v)", got, want, body)
		}
	}
	// Founder honours seeded system-source, idempotent, profile-visible.
	var systemBadges int
	_ = f.s.db.QueryRow(`SELECT COUNT(*) FROM user_badges WHERE user_id=? AND source='system'`,
		f.master.userID).Scan(&systemBadges)
	if systemBadges != len(founderSeedBadges) {
		t.Fatalf("founder system badges=%d, want %d", systemBadges, len(founderSeedBadges))
	}
	st, body := f.plain.do("GET", "/api/users/"+itoa(f.master.userID)+"/profile", nil, "")
	mustStatus(t, st, 200, "founder profile", body)
	for _, key := range []string{"founder", "admin", "guardian", "veteran_admin",
		"community_champion", "beta_tester", "mentor"} {
		b, ok := badgeListHas(body, "badges", key)
		if !ok {
			t.Fatalf("founder profile missing badge %s: %v", key, body["badges"])
		}
		if b["source"] != "system" {
			t.Fatalf("badge %s source=%v, want system", key, b["source"])
		}
	}
	if body["topFan"] == nil || body["socialStar"] == nil {
		t.Fatalf("profile missing topFan/socialStar: %v", body)
	}
	// Plain user gets none of the honours.
	keys := badgeKeys(t, f.master, f.plain.userID)
	for _, key := range []string{"founder", "admin", "guardian", "mentor", "community_champion"} {
		if keys[key] {
			t.Fatalf("plain user unexpectedly has %s", key)
		}
	}
}

func TestMasterAuthzMatrix(t *testing.T) {
	f := setupMasterFixture(t)
	// Fixtures: a custom badge, posts and groups to delete.
	st, body := f.master.do("POST", "/api/master/badges",
		map[string]any{"key": "matrix_badge", "name": "Matrix Badge"}, "")
	mustStatus(t, st, 201, "create matrix badge", body)
	mkPost := func() int64 {
		res, err := f.s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`, f.plain.userID, "matrix post")
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	mkGroup := func() int64 {
		res, err := f.s.db.Exec(`INSERT INTO groups(name,owner_id) VALUES(?,?)`, "Matrix Group", f.plain.userID)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	postMod, postAdmin, postMaster := mkPost(), mkPost(), mkPost()
	groupMod, groupAdmin := mkGroup(), mkGroup()

	cases := []struct {
		what    string
		method  string
		path    string
		payload any
		want    map[*testClient]int
	}{
		{"overview", "GET", "/api/master/overview", nil,
			map[*testClient]int{f.plain: 403, f.mod: 200, f.admin: 200, f.master: 200}},
		{"users", "GET", "/api/master/users", nil,
			map[*testClient]int{f.plain: 403, f.mod: 200, f.admin: 200, f.master: 200}},
		{"badges list", "GET", "/api/master/badges", nil,
			map[*testClient]int{f.plain: 403, f.mod: 200, f.admin: 200, f.master: 200}},
		{"badge holders", "GET", "/api/master/badges/mentor/holders", nil,
			map[*testClient]int{f.plain: 403, f.mod: 200, f.admin: 200, f.master: 200}},
		{"badge create", "POST", "/api/master/badges",
			map[string]any{"key": "matrix_badge_2", "name": "Matrix Badge 2"},
			map[*testClient]int{f.plain: 403, f.mod: 403, f.admin: 403, f.master: 201}},
		{"badge edit", "PUT", "/api/master/badges/matrix_badge",
			map[string]any{"description": "edited"},
			map[*testClient]int{f.plain: 403, f.mod: 403, f.admin: 403, f.master: 200}},
		{"badge award", "POST", "/api/master/badges/mentor/award",
			map[string]any{"userId": f.target.userID},
			map[*testClient]int{f.plain: 403, f.mod: 403, f.admin: 200, f.master: 200}},
		{"badge revoke", "POST", "/api/master/badges/mentor/revoke",
			map[string]any{"userId": f.target.userID},
			map[*testClient]int{f.plain: 403, f.mod: 403, f.admin: 200}},
		{"content list", "GET", "/api/master/content?type=posts", nil,
			map[*testClient]int{f.plain: 403, f.mod: 200, f.admin: 200, f.master: 200}},
		{"role change", "POST", "/api/master/users/" + itoa(f.target.userID) + "/role",
			map[string]any{"role": "moderator", "password": masterTestPassword},
			map[*testClient]int{f.plain: 403, f.mod: 403, f.admin: 403}},
		{"badge settings get", "GET", "/api/master/badge-settings", nil,
			map[*testClient]int{f.plain: 403, f.mod: 403, f.admin: 403, f.master: 200}},
		{"badge settings put", "PUT", "/api/master/badge-settings",
			map[string]any{"topFanMinPoints": 10},
			map[*testClient]int{f.plain: 403, f.mod: 403, f.admin: 403, f.master: 200}},
	}
	for _, c := range cases {
		for client, want := range c.want {
			st, body := client.do(c.method, c.path, c.payload, "")
			if st != want {
				t.Fatalf("%s as user %d = %d, want %d: %v", c.what, client.userID, st, want, body)
			}
		}
	}
	// Content delete: moderator soft-deletes posts; group delete is admin+.
	st, body = f.plain.do("POST", "/api/master/content/posts/"+itoa(postMod)+"/delete", nil, "")
	mustStatus(t, st, 403, "plain delete post", body)
	st, body = f.mod.do("POST", "/api/master/content/posts/"+itoa(postMod)+"/delete", nil, "")
	mustStatus(t, st, 200, "mod delete post", body)
	st, body = f.admin.do("POST", "/api/master/content/posts/"+itoa(postAdmin)+"/delete", nil, "")
	mustStatus(t, st, 200, "admin delete post", body)
	st, body = f.master.do("POST", "/api/master/content/posts/"+itoa(postMaster)+"/delete", nil, "")
	mustStatus(t, st, 200, "master delete post", body)
	st, body = f.mod.do("POST", "/api/master/content/groups/"+itoa(groupMod)+"/delete", nil, "")
	mustStatus(t, st, 403, "mod delete group", body)
	st, body = f.admin.do("POST", "/api/master/content/groups/"+itoa(groupAdmin)+"/delete",
		map[string]any{"password": masterTestPassword}, "")
	mustStatus(t, st, 200, "admin delete group", body)

	// Moderator user list hides emails; admin sees them.
	_, modBody := f.mod.do("GET", "/api/master/users?q=Target", nil, "")
	_, adminBody := f.admin.do("GET", "/api/master/users?q=Target", nil, "")
	findRow := func(body map[string]any) map[string]any {
		for _, item := range body["users"].([]any) {
			if row := item.(map[string]any); int64(row["id"].(float64)) == f.target.userID {
				return row
			}
		}
		return nil
	}
	if row := findRow(modBody); row == nil || row["email"] != nil {
		t.Fatalf("moderator users row leaks email: %v", row)
	}
	if row := findRow(adminBody); row == nil || row["email"] != "target.staff@gmail.com" {
		t.Fatalf("admin users row missing email: %v", row)
	}
	// Overview shape.
	st, body = f.mod.do("GET", "/api/master/overview", nil, "")
	mustStatus(t, st, 200, "overview", body)
	counts, _ := body["counts"].(map[string]any)
	for _, key := range []string{"users", "groups", "posts", "jobs", "services",
		"contracts", "market", "reportsOpen", "escrowHeldCount"} {
		if counts[key] == nil {
			t.Fatalf("overview counts missing %s: %v", key, body)
		}
	}
	if body["maintenance"] == nil || body["uptimeSeconds"] == nil || body["backup"] == nil {
		t.Fatalf("overview missing maintenance/uptime/backup: %v", body)
	}
}

func TestMasterRoleStepUpAndProtection(t *testing.T) {
	f := setupMasterFixture(t)
	rolePath := "/api/master/users/" + itoa(f.target.userID) + "/role"
	// Wrong / missing password -> 401, role unchanged.
	st, body := f.master.do("POST", rolePath,
		map[string]any{"role": "moderator", "password": "wrong-password"}, "")
	mustStatus(t, st, 403, "role wrong password", body)
	st, body = f.master.do("POST", rolePath, map[string]any{"role": "moderator"}, "")
	mustStatus(t, st, 403, "role missing password", body)
	if role, _ := f.roleOf(t, f.target.userID); role != "" {
		t.Fatalf("role changed without step-up: %q", role)
	}
	// Correct step-up promotes; is_admin stays 0 for moderator.
	st, body = f.master.do("POST", rolePath,
		map[string]any{"role": "moderator", "password": masterTestPassword}, "")
	mustStatus(t, st, 200, "promote moderator", body)
	if role, isAdmin := f.roleOf(t, f.target.userID); role != "moderator" || isAdmin != 0 {
		t.Fatalf("after promote role=%q isAdmin=%d", role, isAdmin)
	}
	st, body = f.target.do("GET", "/api/master/overview", nil, "")
	mustStatus(t, st, 200, "new moderator overview", body)
	// Promote to admin syncs is_admin + admin_since; demote clears both.
	st, body = f.master.do("POST", rolePath,
		map[string]any{"role": "admin", "password": masterTestPassword}, "")
	mustStatus(t, st, 200, "promote admin", body)
	var adminSince string
	_ = f.s.db.QueryRow(`SELECT admin_since FROM users WHERE id=?`, f.target.userID).Scan(&adminSince)
	if role, isAdmin := f.roleOf(t, f.target.userID); role != "admin" || isAdmin != 1 || adminSince == "" {
		t.Fatalf("admin sync role=%q isAdmin=%d since=%q", role, isAdmin, adminSince)
	}
	st, body = f.master.do("POST", rolePath,
		map[string]any{"role": "", "password": masterTestPassword}, "")
	mustStatus(t, st, 200, "demote to none", body)
	_ = f.s.db.QueryRow(`SELECT admin_since FROM users WHERE id=?`, f.target.userID).Scan(&adminSince)
	if role, isAdmin := f.roleOf(t, f.target.userID); role != "" || isAdmin != 0 || adminSince != "" {
		t.Fatalf("demote sync role=%q isAdmin=%d since=%q", role, isAdmin, adminSince)
	}
	// Master cannot be granted, demoted, or self-changed.
	st, body = f.master.do("POST", rolePath,
		map[string]any{"role": "master", "password": masterTestPassword}, "")
	mustStatus(t, st, 400, "grant master", body)
	st, body = f.master.do("POST", "/api/master/users/"+itoa(f.master.userID)+"/role",
		map[string]any{"role": "admin", "password": masterTestPassword}, "")
	if st != 400 && st != 403 {
		t.Fatalf("demote/self master = %d, want 400/403: %v", st, body)
	}
	if role, _ := f.roleOf(t, f.master.userID); role != "master" {
		t.Fatalf("master role changed: %q", role)
	}
	st, body = f.master.do("POST", rolePath,
		map[string]any{"role": "superuser", "password": masterTestPassword}, "")
	mustStatus(t, st, 400, "invalid role", body)
	if masterAuditCount(t, f.s, "master.user.role") < 3 {
		t.Fatal("role changes not audited")
	}
}

func TestMasterCustomBadgeCRUDAndAward(t *testing.T) {
	f := setupMasterFixture(t)
	// Create with slugified key.
	st, body := f.master.do("POST", "/api/master/badges", map[string]any{
		"name": "Hausa Hero", "icon": "🦸", "description": "Helps in Hausa",
		"category": "community", "tier": "gold",
	}, "")
	mustStatus(t, st, 201, "create custom badge", body)
	if badge := body["badge"].(map[string]any); badge["key"] != "hausa_hero" || badge["custom"] != true {
		t.Fatalf("created badge = %v", badge)
	}
	// Duplicates / built-in keys / bad keys refused.
	st, _ = f.master.do("POST", "/api/master/badges",
		map[string]any{"key": "hausa_hero", "name": "Again"}, "")
	mustStatus(t, st, 409, "duplicate custom key", nil)
	st, _ = f.master.do("POST", "/api/master/badges",
		map[string]any{"key": "mentor", "name": "Fake Mentor"}, "")
	mustStatus(t, st, 409, "built-in key", nil)
	st, _ = f.master.do("POST", "/api/master/badges",
		map[string]any{"key": "founder", "name": "Fake Founder"}, "")
	mustStatus(t, st, 409, "founder key", nil)
	st, _ = f.master.do("POST", "/api/master/badges",
		map[string]any{"key": "Bad Key!", "name": "Bad"}, "")
	mustStatus(t, st, 400, "invalid key", nil)

	// Admin awards; badge shows in user badges, catalog, holders, chips.
	st, body = f.admin.do("POST", "/api/master/badges/hausa_hero/award",
		map[string]any{"userId": f.plain.userID, "note": "great help"}, "")
	mustStatus(t, st, 200, "award custom", body)
	if !badgeKeys(t, f.admin, f.plain.userID)["hausa_hero"] {
		t.Fatal("custom badge not in user badges after award")
	}
	st, body = f.plain.do("GET", "/api/badges", nil, "")
	mustStatus(t, st, 200, "catalog", body)
	if _, ok := badgeListHas(body, "catalog", "hausa_hero"); !ok {
		t.Fatal("custom badge not in catalog")
	}
	if _, ok := badgeListHas(body, "mine", "hausa_hero"); !ok {
		t.Fatal("custom badge not in mine")
	}
	st, body = f.mod.do("GET", "/api/master/badges/hausa_hero/holders", nil, "")
	mustStatus(t, st, 200, "holders", body)
	if holders := body["holders"].([]any); len(holders) != 1 ||
		int64(holders[0].(map[string]any)["userId"].(float64)) != f.plain.userID {
		t.Fatalf("holders = %v", holders)
	}
	// Founder/auto badges cannot be awarded by hand.
	st, _ = f.admin.do("POST", "/api/master/badges/founder/award",
		map[string]any{"userId": f.plain.userID}, "")
	mustStatus(t, st, 403, "award founder", nil)
	st, _ = f.admin.do("POST", "/api/master/badges/top_rated/award",
		map[string]any{"userId": f.plain.userID}, "")
	mustStatus(t, st, 400, "award auto badge", nil)
	st, _ = f.admin.do("POST", "/api/master/badges/nope_badge/award",
		map[string]any{"userId": f.plain.userID}, "")
	mustStatus(t, st, 404, "award unknown badge", nil)

	// Edit custom; built-ins protected.
	st, body = f.master.do("PUT", "/api/master/badges/hausa_hero",
		map[string]any{"name": "Hausa Champion", "icon": "🏅"}, "")
	mustStatus(t, st, 200, "edit custom", body)
	if body["badge"].(map[string]any)["name"] != "Hausa Champion" {
		t.Fatalf("edited badge = %v", body["badge"])
	}
	st, _ = f.master.do("PUT", "/api/master/badges/mentor",
		map[string]any{"name": "Hacked"}, "")
	mustStatus(t, st, 403, "edit built-in", nil)
	st, _ = f.master.do("PUT", "/api/master/badges/founder",
		map[string]any{"name": "Hacked"}, "")
	mustStatus(t, st, 403, "edit founder", nil)

	// Revoke, re-award, then delete with step-up.
	st, body = f.admin.do("POST", "/api/master/badges/hausa_hero/revoke",
		map[string]any{"userId": f.plain.userID}, "")
	mustStatus(t, st, 200, "revoke custom", body)
	if badgeKeys(t, f.admin, f.plain.userID)["hausa_hero"] {
		t.Fatal("custom badge still present after revoke")
	}
	st, _ = f.admin.do("POST", "/api/master/badges/hausa_hero/award",
		map[string]any{"userId": f.plain.userID}, "")
	mustStatus(t, st, 200, "re-award custom", nil)
	st, _ = f.master.do("DELETE", "/api/master/badges/hausa_hero",
		map[string]any{"password": "wrong-password"}, "")
	mustStatus(t, st, 403, "delete custom wrong password", nil)
	st, body = f.master.do("DELETE", "/api/master/badges/hausa_hero",
		map[string]any{"password": masterTestPassword}, "")
	mustStatus(t, st, 200, "delete custom", body)
	if body["holdersRemoved"].(float64) != 1 {
		t.Fatalf("holdersRemoved = %v", body)
	}
	if badgeKeys(t, f.admin, f.plain.userID)["hausa_hero"] {
		t.Fatal("custom badge still present after delete")
	}
	st, _ = f.master.do("DELETE", "/api/master/badges/mentor",
		map[string]any{"password": masterTestPassword}, "")
	mustStatus(t, st, 403, "delete built-in", nil)
	for _, action := range []string{"master.badge.create", "master.badge.award",
		"master.badge.update", "master.badge.delete"} {
		if masterAuditCount(t, f.s, action) == 0 {
			t.Fatalf("missing audit action %s", action)
		}
	}
}

func TestMasterContentModeration(t *testing.T) {
	f := setupMasterFixture(t)
	insert := func(query string, args ...any) int64 {
		res, err := f.s.db.Exec(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	postID := insert(`INSERT INTO posts(author_id,title,body) VALUES(?,?,?)`,
		f.plain.userID, "Spammy post", "buy followers now")
	groupID := insert(`INSERT INTO groups(name,description,owner_id) VALUES(?,?,?)`,
		"Spam Group", "spammy group", f.plain.userID)
	jobID := insert(`INSERT INTO jobs(client_id,title,description,budget_kobo) VALUES(?,?,?,?)`,
		f.plain.userID, "Spammy job", "spam", 1000)
	serviceID := insert(`INSERT INTO services(freelancer_id,title,description,price_kobo,delivery_days)
		VALUES(?,?,?,?,?)`, f.plain.userID, "Spammy service", "spam", 1000, 3)
	listingID := insert(`INSERT INTO listings(seller_id,title,description,price_naira) VALUES(?,?,?,?)`,
		f.plain.userID, "Spammy listing", "spam", 500)
	reportID := insert(`INSERT INTO reports(reporter_id,target_type,target_id,target_user_id,reason)
		VALUES(?,?,?,?,?)`, f.target.userID, "post", postID, f.plain.userID, "spam")
	report2ID := insert(`INSERT INTO reports(reporter_id,target_type,target_id,target_user_id,reason)
		VALUES(?,?,?,?,?)`, f.target.userID, "user", f.plain.userID, f.plain.userID, "abuse")

	for typ, wantID := range map[string]int64{
		"posts": postID, "groups": groupID, "jobs": jobID,
		"services": serviceID, "market": listingID, "reports": reportID,
	} {
		st, body := f.mod.do("GET", "/api/master/content?type="+typ+"&q=spam", nil, "")
		mustStatus(t, st, 200, "content "+typ, body)
		found := false
		for _, item := range body["items"].([]any) {
			if int64(item.(map[string]any)["id"].(float64)) == wantID {
				found = true
			}
		}
		if !found {
			t.Fatalf("content %s search missed %d: %v", typ, wantID, body["items"])
		}
	}
	st, _ := f.mod.do("GET", "/api/master/content?type=widgets", nil, "")
	mustStatus(t, st, 400, "content bad type", nil)

	// Moderator soft-deletes each type; verify stored state.
	for _, tc := range []struct {
		typ string
		id  int64
	}{
		{"posts", postID}, {"jobs", jobID}, {"services", serviceID}, {"market", listingID},
	} {
		st, body := f.mod.do("POST",
			"/api/master/content/"+tc.typ+"/"+itoa(tc.id)+"/delete",
			map[string]any{"reason": "spam"}, "")
		mustStatus(t, st, 200, "delete "+tc.typ, body)
	}
	var hidden int
	_ = f.s.db.QueryRow(`SELECT moderation_hidden FROM posts WHERE id=?`, postID).Scan(&hidden)
	if hidden != 1 {
		t.Fatal("post not hidden after moderator delete")
	}
	_ = f.s.db.QueryRow(`SELECT moderation_hidden FROM listings WHERE id=?`, listingID).Scan(&hidden)
	if hidden != 1 {
		t.Fatal("listing not hidden after moderator delete")
	}
	var status string
	_ = f.s.db.QueryRow(`SELECT status FROM jobs WHERE id=?`, jobID).Scan(&status)
	if status != "removed" {
		t.Fatalf("job status=%q, want removed", status)
	}
	_ = f.s.db.QueryRow(`SELECT status FROM services WHERE id=?`, serviceID).Scan(&status)
	if status != "removed" {
		t.Fatalf("service status=%q, want removed", status)
	}
	st, _ = f.mod.do("POST", "/api/master/content/posts/999999/delete", nil, "")
	mustStatus(t, st, 404, "delete missing post", nil)

	// Report resolve + delete-as-dismiss.
	st, body := f.mod.do("POST", "/api/master/content/reports/"+itoa(reportID)+"/resolve",
		map[string]any{"action": "actioned", "note": "removed"}, "")
	mustStatus(t, st, 200, "resolve report", body)
	st, _ = f.mod.do("POST", "/api/master/content/reports/"+itoa(reportID)+"/resolve",
		map[string]any{"action": "dismiss"}, "")
	mustStatus(t, st, 409, "resolve resolved report", nil)
	st, body = f.mod.do("POST", "/api/master/content/reports/"+itoa(report2ID)+"/delete", nil, "")
	mustStatus(t, st, 200, "delete report", body)
	_ = f.s.db.QueryRow(`SELECT status FROM reports WHERE id=?`, report2ID).Scan(&status)
	if status != "dismissed" {
		t.Fatalf("report status=%q, want dismissed", status)
	}
	if masterAuditCount(t, f.s, "master.content.delete") < 5 ||
		masterAuditCount(t, f.s, "master.report.resolve") != 1 {
		t.Fatal("content moderation not audited")
	}
}

func TestEngagementTopFanAndSocialStar(t *testing.T) {
	f := setupMasterFixture(t)
	s := f.s
	creator, fan, rival := f.plain, f.target, f.mod
	// mod is staff; engagement counts regardless of staff role.
	insert := func(query string, args ...any) int64 {
		res, err := s.db.Exec(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	creatorPosts := []int64{}
	for i := 0; i < 10; i++ {
		creatorPosts = append(creatorPosts,
			insert(`INSERT INTO posts(author_id,body) VALUES(?,?)`, creator.userID, "creator post"))
	}
	fanPost := insert(`INSERT INTO posts(author_id,body) VALUES(?,?)`, fan.userID, "fan post")
	like := func(postID, userID int64, when string) {
		insert(`INSERT INTO likes(post_id,user_id,created_at) VALUES(?,?,`+when+`)`, postID, userID)
	}
	comment := func(postID, userID int64, when string) {
		insert(`INSERT INTO comments(post_id,author_id,body,created_at) VALUES(?,?,?,`+when+`)`,
			postID, userID, "nice")
	}
	// Fan today: 5 likes (5) + 2 comments (4) + 1 share (3) = 12 raw,
	// capped at 10/day. Rival today: 5 likes + 1 comment = 7, plus an
	// old comment 40 days ago (+2 all-time only).
	for i := 0; i < 5; i++ {
		like(creatorPosts[i], fan.userID, "datetime('now')")
		like(creatorPosts[i], rival.userID, "datetime('now')")
	}
	comment(creatorPosts[0], fan.userID, "datetime('now')")
	comment(creatorPosts[1], fan.userID, "datetime('now')")
	comment(creatorPosts[0], rival.userID, "datetime('now')")
	comment(creatorPosts[2], rival.userID, "datetime('now','-40 days')")
	insert(`INSERT INTO posts(author_id,body,type,shared_post_id,created_at)
		VALUES(?,?,'share',?,datetime('now'))`, fan.userID, "share", creatorPosts[3])
	// Creator engages back with fan: like + comment = 3 given.
	like(fanPost, creator.userID, "datetime('now')")
	comment(fanPost, creator.userID, "datetime('now')")
	// Anti-gaming: self-interactions, test/demo/banned actors, and a
	// blocked would-be top fan must not move the ranking.
	for i := 0; i < 10; i++ {
		like(creatorPosts[i], creator.userID, "datetime('now')")
	}
	mkUser := func(email, username string, test, banned int) int64 {
		return insert(`INSERT INTO users(email,name,password_hash,username,is_test,is_banned)
			VALUES(?,?,'x',?,?,?)`, email, username, username, test, banned)
	}
	for _, actor := range []int64{
		mkUser("bot1@example.com", "bot_one", 1, 0),
		mkUser("demo_fan@demo.kudicircle.local", "demo_fan", 0, 0),
		mkUser("banned.fan@gmail.com", "banned_fan", 0, 1),
	} {
		for i := 0; i < 5; i++ {
			like(creatorPosts[i], actor, "datetime('now')")
			comment(creatorPosts[i], actor, "datetime('now')")
		}
	}
	blockedFan := mkUser("blocked.fan@gmail.com", "blocked_fan", 0, 0)
	for i := 0; i < 5; i++ {
		like(creatorPosts[i], blockedFan, "datetime('now')")
		comment(creatorPosts[i], blockedFan, "datetime('now','-1 day')")
	}
	insert(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`, creator.userID, blockedFan)

	// Fan is Top Fan of creator: capped 10 points, rank 1.
	st, body := fan.do("GET", "/api/users/"+itoa(creator.userID)+"/badges", nil, "")
	mustStatus(t, st, 200, "creator badges as fan", body)
	topFan, _ := body["topFan"].(map[string]any)
	if topFan == nil || topFan["isTopFan"] != true || topFan["points"].(float64) != 10 ||
		topFan["rank"].(float64) != 1 || topFan["likes"].(float64) != 5 ||
		topFan["comments"].(float64) != 2 || topFan["shares"].(float64) != 1 {
		t.Fatalf("topFan = %v", topFan)
	}
	topFans, _ := body["topFans"].([]any)
	if len(topFans) == 0 || int64(topFans[0].(map[string]any)["userId"].(float64)) != fan.userID {
		t.Fatalf("topFans = %v", topFans)
	}
	for _, entry := range topFans {
		if int64(entry.(map[string]any)["userId"].(float64)) == blockedFan {
			t.Fatal("blocked fan appears in topFans")
		}
	}
	if !badgeKeys(t, creator, fan.userID)["top_fan"] {
		t.Fatal("fan missing top_fan badge")
	}
	if badgeKeys(t, creator, rival.userID)["top_fan"] {
		t.Fatal("rival wrongly has top_fan badge")
	}
	// Profile + batch chips carry the relationship/badges.
	st, body = fan.do("GET", "/api/users/"+itoa(creator.userID)+"/profile", nil, "")
	mustStatus(t, st, 200, "creator profile as fan", body)
	if tf, _ := body["topFan"].(map[string]any); tf == nil || tf["isTopFan"] != true {
		t.Fatalf("profile topFan = %v", body["topFan"])
	}
	st, body = creator.do("POST", "/api/badges/batch",
		map[string]any{"userIds": []int64{fan.userID}}, "")
	mustStatus(t, st, 200, "badges batch", body)
	chips, _ := body["badges"].(map[string]any)[itoa(fan.userID)].([]any)
	foundTopFan := false
	for _, chip := range chips {
		if chip.(map[string]any)["key"] == "top_fan" {
			foundTopFan = true
		}
	}
	if !foundTopFan {
		t.Fatalf("batch chips missing top_fan: %v", chips)
	}

	// Social Star windows: creator given 3, received fan 10 + rival 7
	// weekly/monthly and +2 old rival all-time.
	st, body = creator.do("GET", "/api/users/"+itoa(creator.userID)+"/badges", nil, "")
	mustStatus(t, st, 200, "creator badges", body)
	social, _ := body["socialStar"].(map[string]any)
	if social["weeklyPoints"].(float64) != 20 || social["monthlyPoints"].(float64) != 20 ||
		social["allTimePoints"].(float64) != 22 {
		t.Fatalf("creator socialStar = %v", social)
	}
	st, body = rival.do("GET", "/api/users/"+itoa(rival.userID)+"/badges", nil, "")
	mustStatus(t, st, 200, "rival badges", body)
	social, _ = body["socialStar"].(map[string]any)
	if social["weeklyPoints"].(float64) != 7 || social["allTimePoints"].(float64) != 9 {
		t.Fatalf("rival socialStar = %v", social)
	}

	// Master tunes thresholds: creator earns all three tiers exactly.
	st, body = f.admin.do("PUT", "/api/master/badge-settings",
		map[string]any{"socialStarWeeklyPoints": 20}, "")
	mustStatus(t, st, 403, "admin tune settings", body)
	st, body = f.master.do("PUT", "/api/master/badge-settings",
		map[string]any{"socialStarWeeklyPoints": 50, "socialStarMonthlyPoints": 10}, "")
	mustStatus(t, st, 400, "invalid thresholds order", body)
	st, body = f.master.do("PUT", "/api/master/badge-settings", map[string]any{
		"socialStarWeeklyPoints": 20, "socialStarMonthlyPoints": 20,
		"socialStarAllTimePoints": 22,
	}, "")
	mustStatus(t, st, 200, "tune settings", body)
	keys := badgeKeys(t, fan, creator.userID)
	for _, key := range []string{"social_star_weekly", "social_star_monthly", "social_star"} {
		if !keys[key] {
			t.Fatalf("creator missing %s after tuning: %v", key, keys)
		}
	}
	st, body = f.master.do("GET", "/api/master/badge-settings", nil, "")
	mustStatus(t, st, 200, "get settings", body)
	if body["settings"].(map[string]any)["socialStarWeeklyPoints"].(float64) != 20 {
		t.Fatalf("settings = %v", body["settings"])
	}
	if masterAuditCount(t, s, "master.badge_settings.update") != 1 {
		t.Fatal("badge settings change not audited")
	}
	// Raising thresholds removes the auto badge again.
	st, _ = f.master.do("PUT", "/api/master/badge-settings", map[string]any{
		"socialStarWeeklyPoints": 100, "socialStarMonthlyPoints": 100,
		"socialStarAllTimePoints": 100,
	}, "")
	mustStatus(t, st, 200, "raise settings", nil)
	if badgeKeys(t, fan, creator.userID)["social_star_weekly"] {
		t.Fatal("social_star_weekly kept after threshold raise")
	}
}

func rawMasterRequest(t *testing.T, c *testClient, method, path string, payload any, headers map[string]string) (int, http.Header, string) {
	t.Helper()
	var reader io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.server.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.server.URL) // KC-02: like a browser; headers may override
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(raw)
}

func TestMasterSecurityHardening(t *testing.T) {
	f := setupMasterFixture(t)

	// Privilege escalation: member and moderator get nothing from the
	// existing admin surface (server-side, not client-only hiding).
	adminRoutes := []struct {
		method, path string
		payload      any
	}{
		{"GET", "/api/admin/dashboard", nil},
		{"GET", "/api/admin/cashouts", nil},
		{"GET", "/api/admin/platform/users", nil},
		{"GET", "/api/admin/audit-log", nil},
		{"GET", "/api/admin/reports", nil},
		{"GET", "/api/admin/password-resets", nil},
		{"POST", "/api/admin/backup/latest", map[string]any{"password": masterTestPassword}},
		{"GET", "/api/admin/escrow", nil},
		{"GET", "/api/admin/fees", nil},
		{"POST", "/api/admin/users/" + itoa(f.target.userID) + "/ban", map[string]any{"banned": true}},
		{"PUT", "/api/admin/fees", map[string]any{}},
		{"PUT", "/api/admin/platform/maintenance", map[string]any{"enabled": true}},
	}
	for _, client := range []*testClient{f.plain, f.mod} {
		for _, route := range adminRoutes {
			st, body := client.do(route.method, route.path, route.payload, "")
			if st != 403 {
				t.Fatalf("user %d %s %s = %d, want 403: %v", client.userID, route.method, route.path, st, body)
			}
		}
	}
	// Admin (non-master) cannot export the DB backup or use master routes.
	st, _ := f.admin.do("POST", "/api/admin/backup/latest", map[string]any{"password": masterTestPassword}, "")
	mustStatus(t, st, 403, "admin backup download", nil)
	// Dangerous admin actions need step-up even for admins.
	st, body := f.admin.do("PUT", "/api/admin/fees", map[string]any{
		"commissionBps": 500, "depositBps": 100, "cashoutFlatKobo": 10000,
		"featuredFlatKobo": 100000, "featuredDays": 7,
	}, "")
	mustStatus(t, st, 403, "fees without step-up", body)
	if body["stepUpRequired"] != true {
		t.Fatalf("fees step-up body = %v", body)
	}
	st, body = f.admin.do("PUT", "/api/admin/platform/maintenance",
		map[string]any{"enabled": true, "mode": "test"}, "")
	mustStatus(t, st, 403, "maintenance without step-up", body)
	// Self-promotion attempts by mod/admin are refused server-side.
	for _, client := range []*testClient{f.mod, f.admin} {
		st, _ := client.do("POST", "/api/master/users/"+itoa(client.userID)+"/role",
			map[string]any{"role": "master", "password": masterTestPassword}, "")
		mustStatus(t, st, 403, "self-promote", nil)
	}

	// CSRF: cross-origin / cross-site mutations blocked even for master.
	st, _, _ = rawMasterRequest(t, f.master, "POST", "/api/master/badges",
		map[string]any{"key": "csrf_badge", "name": "CSRF"},
		map[string]string{"Origin": "https://evil.example"})
	mustStatus(t, st, 403, "cross-origin master mutation", nil)
	st, _, _ = rawMasterRequest(t, f.master, "POST", "/api/master/badges",
		map[string]any{"key": "csrf_badge", "name": "CSRF"},
		map[string]string{"Sec-Fetch-Site": "cross-site"})
	mustStatus(t, st, 403, "cross-site master mutation", nil)

	// Security headers + no-store on master API.
	st, header, rawBody := rawMasterRequest(t, f.master, "GET", "/api/master/overview", nil, nil)
	mustStatus(t, st, 200, "overview raw", nil)
	csp := header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "frame-ancestors 'none'", "object-src 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP missing %q: %s", want, csp)
		}
	}
	if header.Get("X-Frame-Options") != "DENY" || header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(header.Get("Cache-Control"), "no-store") {
		t.Fatalf("headers = %v", header)
	}
	for _, secret := range []string{"password_hash", "passwordHash", "totp_secret", "token_hash"} {
		if strings.Contains(rawBody, secret) {
			t.Fatalf("overview leaks %s", secret)
		}
	}
	// Password-resets list never carries token material.
	st, _, rawBody = rawMasterRequest(t, f.admin, "GET", "/api/admin/password-resets", nil, nil)
	mustStatus(t, st, 200, "password resets admin", nil)
	if strings.Contains(rawBody, "token") {
		t.Fatalf("password-resets leaks token field: %s", rawBody)
	}

	// Audit log is append-only: no API mutation, DB triggers block it.
	st, _ = f.master.do("POST", "/api/master/badges",
		map[string]any{"key": "audit_badge", "name": "Audit Badge"}, "")
	mustStatus(t, st, 201, "create audit badge", nil)
	if _, err := f.s.db.Exec(`UPDATE admin_audit_log SET detail='tampered'`); err == nil {
		t.Fatal("audit log UPDATE was allowed")
	}
	if _, err := f.s.db.Exec(`DELETE FROM admin_audit_log`); err == nil {
		t.Fatal("audit log DELETE was allowed")
	}
	st, _, _ = rawMasterRequest(t, f.master, "DELETE", "/api/admin/audit-log/1", nil, nil)
	if st != 404 && st != 405 {
		t.Fatalf("DELETE audit-log = %d, want 404/405", st)
	}

	// Session checks: expired session 401; banned staff 403.
	if _, err := f.s.db.Exec(`INSERT INTO sessions(token,user_id,expires_at)
		VALUES('expired-master-token',?,datetime('now','-1 hour'))`, f.master.userID); err != nil {
		t.Fatal(err)
	}
	expired := &testClient{t: t, server: f.master.server, cookie: "circle_session=expired-master-token"}
	st, _, _ = rawMasterRequest(t, expired, "GET", "/api/master/overview", nil, nil)
	mustStatus(t, st, 401, "expired session", nil)
	if _, err := f.s.db.Exec(`UPDATE users SET is_banned=1 WHERE id=?`, f.mod.userID); err != nil {
		t.Fatal(err)
	}
	st, _ = f.mod.do("GET", "/api/master/overview", nil, "")
	mustStatus(t, st, 403, "banned moderator", nil)
	if _, err := f.s.db.Exec(`UPDATE users SET is_banned=0 WHERE id=?`, f.mod.userID); err != nil {
		t.Fatal(err)
	}

	// TOTP step-up: password alone must not confirm a role change
	// when the master account has 2FA enabled.
	const totpSecret = "JBSWY3DPEHPK3PXP"
	if _, err := f.s.db.Exec(`UPDATE users SET totp_secret=?,totp_enabled=1,totp_last_counter=-1 WHERE id=?`,
		totpSecret, f.master.userID); err != nil {
		t.Fatal(err)
	}
	rolePath := "/api/master/users/" + itoa(f.target.userID) + "/role"
	st, body = f.master.do("POST", rolePath,
		map[string]any{"role": "moderator", "password": masterTestPassword}, "")
	mustStatus(t, st, 403, "role change password-only with TOTP", body)
	if body["totpRequired"] != true {
		t.Fatalf("totp step-up body = %v", body)
	}
	code, err := totpCodeAt(totpSecret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	st, body = f.master.do("POST", rolePath,
		map[string]any{"role": "moderator", "totpCode": code}, "")
	mustStatus(t, st, 200, "role change with TOTP", body)
	if _, err := f.s.db.Exec(`UPDATE users SET totp_enabled=0,totp_secret='' WHERE id=?`,
		f.master.userID); err != nil {
		t.Fatal(err)
	}

	// Per-user rate limit on master mutations (60/min).
	saw429 := false
	for i := 0; i < 70; i++ {
		st, _ := f.master.do("POST", "/api/master/badges",
			map[string]any{"key": "audit_badge", "name": "Audit Badge"}, "")
		if st == 429 {
			saw429 = true
			break
		}
	}
	if !saw429 {
		t.Fatal("master mutation rate limit never triggered")
	}
}
