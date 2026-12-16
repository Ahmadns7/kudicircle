package app

import (
	"strings"
	"testing"
)

func badgeKeys(t *testing.T, c *testClient, userID int64) map[string]bool {
	t.Helper()
	status, body := c.do("GET", "/api/users/"+itoa(userID)+"/badges", nil, "")
	if status != 200 {
		t.Fatalf("badges %d: %d %v", userID, status, body)
	}
	out := map[string]bool{}
	for _, b := range body["badges"].([]any) {
		out[b.(map[string]any)["key"].(string)] = true
	}
	return out
}

func TestBadgeSystem(t *testing.T) {
	s, ts := newTestServer(t)
	founder := signup(t, ts, "founder.badges@gmail.com", "Founder Test")
	plain := signup(t, ts, "plain.badges@gmail.com", "Plain User")
	// Simulate Lee's account + a future admin.
	if _, err := s.db.Exec(`UPDATE users SET username=?,is_admin=1,admin_since=datetime('now','-400 days') WHERE id=?`,
		founderUsername, founder.userID); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateBadges(); err != nil {
		t.Fatal(err)
	}
	keys := badgeKeys(t, plain, founder.userID)
	// Founder honours are system-seeded: admin tier + manual honours.
	for _, want := range []string{"founder", "admin", "guardian", "veteran_admin",
		"community_champion", "beta_tester", "mentor", "early_adopter"} {
		if !keys[want] {
			t.Fatalf("founder missing %s: %v", want, keys)
		}
	}
	// Engagement/stats badges are never seeded.
	for _, unwanted := range []string{"top_fan", "social_star", "verified", "top_rated"} {
		if keys[unwanted] {
			t.Fatalf("founder has unseeded stats badge %s: %v", unwanted, keys)
		}
	}
	// 25 audited actions -> Guardian earned.
	for i := 0; i < 25; i++ {
		s.recordAdminAudit(founder.userID, "test.action", "user", plain.userID, "x")
	}
	if !badgeKeys(t, plain, founder.userID)["guardian"] {
		t.Fatal("guardian not earned after tenure+actions")
	}
	// Plain user: no admin badges; losing admin removes them.
	if badgeKeys(t, founder, plain.userID)["admin"] {
		t.Fatal("plain user has admin badge")
	}
	// Manual award: non-admin forbidden, admin ok, auto/founder protected.
	if st, _ := plain.do("POST", "/api/admin/users/"+itoa(plain.userID)+"/badges",
		map[string]any{"key": "mentor"}, ""); st != 403 {
		t.Fatalf("non-admin award = %d, want 403", st)
	}
	if st, body := founder.do("POST", "/api/admin/users/"+itoa(plain.userID)+"/badges",
		map[string]any{"key": "mentor", "note": "helps newcomers"}, ""); st != 200 {
		t.Fatalf("award = %d %v", st, body)
	}
	if !badgeKeys(t, founder, plain.userID)["mentor"] {
		t.Fatal("mentor not shown after award")
	}
	if st, _ := founder.do("POST", "/api/admin/users/"+itoa(plain.userID)+"/badges",
		map[string]any{"key": "founder"}, ""); st != 403 {
		t.Fatalf("award founder = %d, want 403", st)
	}
	if st, _ := founder.do("POST", "/api/admin/users/"+itoa(plain.userID)+"/badges",
		map[string]any{"key": "top_rated"}, ""); st != 400 {
		t.Fatalf("award auto badge = %d, want 400", st)
	}
	if st, _ := founder.do("DELETE", "/api/admin/users/"+itoa(founder.userID)+"/badges/founder", nil, ""); st != 403 {
		t.Fatalf("revoke founder = %d, want 403", st)
	}
	if st, _ := founder.do("DELETE", "/api/admin/users/"+itoa(plain.userID)+"/badges/mentor", nil, ""); st != 200 {
		t.Fatalf("revoke mentor = %d", st)
	}
	if badgeKeys(t, founder, plain.userID)["mentor"] {
		t.Fatal("mentor still shown after revoke")
	}
	// Catalog carries criteria + progress.
	st, body := plain.do("GET", "/api/badges", nil, "")
	if st != 200 || len(body["catalog"].([]any)) != len(badgeCatalogDefs) {
		t.Fatalf("catalog = %d %v", st, body)
	}
	// Batch caps and returns chips.
	st, body = plain.do("POST", "/api/badges/batch", map[string]any{"userIds": []int64{founder.userID, plain.userID}}, "")
	if st != 200 || body["badges"].(map[string]any)[itoa(founder.userID)] == nil {
		t.Fatalf("batch = %d %v", st, body)
	}
}

func TestProfileReadmeXSS(t *testing.T) {
	_, ts := newTestServer(t)
	me := signup(t, ts, "readme.me@gmail.com", "Readme Me")
	other := signup(t, ts, "readme.other@gmail.com", "Readme Other")
	evil := "# Hi <script>alert(1)</script>\n<img src=x onerror=alert(2)>\n[click](javascript:alert(3))\n[ok](https://example.org)\n**bold**"
	st, body := me.do("PUT", "/api/me/readme", map[string]any{"markdown": evil}, "")
	if st != 200 {
		t.Fatalf("put readme = %d %v", st, body)
	}
	stored := body["markdown"].(string)
	for _, bad := range []string{"<script", "onerror", "<img", "javascript:"} {
		if strings.Contains(strings.ToLower(stored), bad) {
			t.Fatalf("stored readme contains %q: %s", bad, stored)
		}
	}
	if !strings.Contains(stored, "https://example.org") || !strings.Contains(stored, "**bold**") {
		t.Fatalf("good markdown lost: %s", stored)
	}
	// Other user can read public readme; earns readme_creator.
	st, body = other.do("GET", "/api/users/"+itoa(me.userID)+"/readme", nil, "")
	if st != 200 || body["markdown"].(string) == "" {
		t.Fatalf("get readme = %d %v", st, body)
	}
	if !badgeKeys(t, other, me.userID)["readme_creator"] {
		t.Fatal("readme_creator badge not earned")
	}
	// Over-length rejected.
	if st, _ := me.do("PUT", "/api/me/readme",
		map[string]any{"markdown": strings.Repeat("a", readmeMaxChars+1)}, ""); st != 400 {
		t.Fatalf("overlong readme = %d, want 400", st)
	}
}

func TestSanitizeReadme(t *testing.T) {
	cases := map[string]string{
		`<iframe src="https://evil"></iframe>hello`: "hello",
		`[x](data:text/html;base64,AAAA)`:           "[x](#)",
		`![x](vbscript:msgbox)`:                     "![x](#)",
		"# Title\n\n- a\n- b":                       "# Title\n\n- a\n- b",
	}
	for in, want := range cases {
		if got := sanitizeReadmeMarkdown(in); got != want {
			t.Fatalf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}
