package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// profileTestServer closes the DB at test end: otherwise the deleted
// temp DB/WAL files stay alive on tmpfs via the open connection and a
// full-suite run can hit "database or disk is full" in unrelated tests.
func profileTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s, ts := newTestServer(t)
	t.Cleanup(func() { _ = s.db.Close() })
	return s, ts
}

func befriendProfile(t *testing.T, a, b *testClient) {
	t.Helper()
	if status, body := a.do("POST", "/api/friends/"+itoa(b.userID), nil, ""); status != 201 {
		t.Fatalf("friend request: %d %v", status, body)
	}
	if status, body := b.do("POST", "/api/friends/"+itoa(a.userID)+"/accept", nil, ""); status != 200 {
		t.Fatalf("friend accept: %d %v", status, body)
	}
}

func profileStringList(t *testing.T, body map[string]any, key string) []string {
	t.Helper()
	raw, ok := body[key].([]any)
	if !ok {
		t.Fatalf("%s missing/not a list: %v", key, body)
	}
	out := []string{}
	for _, item := range raw {
		out = append(out, item.(string))
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func uploadProfileImage(t *testing.T, c *testClient, path string) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("image", "pic.png")
	_ = png.Encode(part, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	_ = mw.Close()
	req, _ := http.NewRequest("POST", c.server.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", c.server.URL) // KC-02: like a browser
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func TestProfileRichFetchByUsernameAndID(t *testing.T) {
	_, ts := profileTestServer(t)
	owner := signup(t, ts, "ada@test.chat", "Ada Lovelace")
	visitor := signup(t, ts, "visitor@test.chat", "Visitor")

	status, body := owner.do("PATCH", "/api/me/profile", map[string]any{
		"bio": "Building things", "location": "Kano, Nigeria", "status": "Open to work",
		"headline": "Product engineer", "website": "https://ada.example.com",
		"skills": []string{"Go", "go", "React"}, "languages": []string{"English", "Hausa", "english"},
		"socialLinks": map[string]any{"github": "https://github.com/ada", "x": "https://x.com/ada"},
		"pronouns":    "she/her", "work": "Engineer at MercuReal", "education": "BSc Computer Science",
	}, "")
	if status != 200 {
		t.Fatalf("patch profile: %d %v", status, body)
	}
	if got := profileStringList(t, body, "skills"); len(got) != 2 || got[0] != "Go" || got[1] != "React" {
		t.Fatalf("skills not deduped: %v", got)
	}
	if got := profileStringList(t, body, "languages"); len(got) != 2 {
		t.Fatalf("languages not deduped: %v", got)
	}
	if body["email"] != "ada@test.chat" || body["isMe"] != true {
		t.Fatalf("own profile should include email/isMe: %v", body)
	}
	username := body["username"].(string)

	makeFreelancerWithService(t, owner, "50000")
	if status, job := owner.do("POST", "/api/jobs", map[string]any{
		"title": "Need a designer", "description": "Logo work", "skills": []string{"Design"},
		"budget": "80000", "deadline": "2027-01-01",
	}, ""); status != 201 {
		t.Fatalf("create job: %d %v", status, job)
	}
	if status, post := owner.do("POST", "/api/posts", map[string]any{
		"body": "public pic", "imageUrl": "/uploads/public.jpg", "audience": "public",
	}, ""); status != 201 {
		t.Fatalf("public post: %d %v", status, post)
	}
	if status, post := owner.do("POST", "/api/posts", map[string]any{
		"body": "secret pic", "imageUrl": "/uploads/secret.jpg", "audience": "only_me",
	}, ""); status != 201 {
		t.Fatalf("only_me post: %d %v", status, post)
	}
	if status, _ := visitor.do("POST", "/api/users/"+itoa(owner.userID)+"/follow", nil, ""); status != 200 {
		t.Fatalf("follow: %d", status)
	}

	for _, path := range []string{"/api/profiles/@" + strings.ToUpper(username), "/api/users/" + itoa(owner.userID) + "/profile"} {
		status, body := visitor.do("GET", path, nil, "")
		if status != 200 {
			t.Fatalf("GET %s: %d %v", path, status, body)
		}
		if _, leaked := body["email"]; leaked {
			t.Fatalf("visitor profile leaks email: %v", body)
		}
		if body["name"] != "Ada Lovelace" || body["headline"] != "Product engineer" ||
			body["website"] != "https://ada.example.com" || body["pronouns"] != "she/her" ||
			body["work"] != "Engineer at MercuReal" || body["joinedAt"] == "" ||
			body["isMe"] != false || body["restricted"] != false || body["friendStatus"] != "none" {
			t.Fatalf("rich profile fields wrong: %v", body)
		}
		if body["followers"].(float64) != 1 || body["isFollowing"] != true || body["friends"].(float64) != 0 {
			t.Fatalf("social counts wrong: %v", body)
		}
		if body["postsCount"].(float64) != 1 || body["mediaCount"].(float64) != 1 {
			t.Fatalf("visible counts wrong (only_me post must not count): %v", body)
		}
		media := body["media"].([]any)
		if len(media) != 1 || media[0].(map[string]any)["imageUrl"] != "/uploads/public.jpg" {
			t.Fatalf("media wrong: %v", media)
		}
		services := body["services"].([]any)
		if len(services) != 1 || services[0].(map[string]any)["priceKobo"].(float64) != 5000000 ||
			services[0].(map[string]any)["status"] != "active" {
			t.Fatalf("services wrong: %v", services)
		}
		jobs := body["jobs"].([]any)
		if len(jobs) != 1 || jobs[0].(map[string]any)["budgetKobo"].(float64) != 8000000 ||
			jobs[0].(map[string]any)["deadline"] != "2027-01-01" {
			t.Fatalf("jobs wrong: %v", jobs)
		}
		if body["isFreelancer"] != true {
			t.Fatalf("isFreelancer wrong: %v", body)
		}
		freelancer := body["freelancer"].(map[string]any)
		if freelancer["headline"] != "Web designer" || freelancer["ratingCount"].(float64) != 0 {
			t.Fatalf("freelancer block wrong: %v", freelancer)
		}
		if body["verified"] != false || body["emailVerified"] != false {
			t.Fatalf("verified flags wrong: %v", body)
		}
		// 9 of 12 completion items done (missing avatar, cover, emailVerified).
		completion := body["completion"].(map[string]any)
		if completion["percent"].(float64) != 75 {
			t.Fatalf("completion percent wrong: %v", completion)
		}
		missing := profileStringList(t, completion, "missing")
		if len(missing) != 3 || !containsString(missing, "avatar") ||
			!containsString(missing, "cover") || !containsString(missing, "emailVerified") {
			t.Fatalf("completion missing wrong: %v", missing)
		}
		if hidden := profileStringList(t, body, "hiddenSections"); len(hidden) != 0 {
			t.Fatalf("nothing should be hidden by default: %v", hidden)
		}
	}

	if status, _ := visitor.do("GET", "/api/profiles/no_such_user_xyz", nil, ""); status != 404 {
		t.Fatalf("unknown username = %d, want 404", status)
	}
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("GET", "/api/profiles/"+username, nil, ""); status != 401 {
		t.Fatalf("anon profile = %d, want 401", status)
	}
}

func TestProfilePrivacySectionEnforcement(t *testing.T) {
	_, ts := profileTestServer(t)
	owner := signup(t, ts, "owner@test.chat", "Owner")
	friend := signup(t, ts, "friend@test.chat", "Friend")
	stranger := signup(t, ts, "stranger@test.chat", "Stranger")
	befriendProfile(t, owner, friend)
	makeFreelancerWithService(t, owner, "50000")
	if status, post := owner.do("POST", "/api/posts", map[string]any{
		"body": "pic", "imageUrl": "/uploads/pic.jpg", "audience": "public",
	}, ""); status != 201 {
		t.Fatalf("post: %d %v", status, post)
	}
	status, body := owner.do("PATCH", "/api/me/profile", map[string]any{
		"bio": "secret bio", "headline": "secret headline", "website": "https://owner.example.com",
		"skills": []string{"Go"}, "work": "secret work",
		"socialLinks": map[string]any{"github": "https://github.com/owner"},
		"privacy": map[string]any{
			"about": "only_me", "links": "friends", "skills": "only_me",
			"work": "friends", "media": "only_me", "services": "friends", "wall": "only_me",
		},
	}, "")
	if status != 200 {
		t.Fatalf("patch privacy: %d %v", status, body)
	}

	// Stranger: every section hidden and blanked server-side.
	_, body = stranger.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, "")
	if body["bio"] != "" || body["headline"] != "" || body["website"] != "" || body["work"] != "" ||
		len(profileStringList(t, body, "skills")) != 0 ||
		len(body["socialLinks"].(map[string]any)) != 0 ||
		len(body["services"].([]any)) != 0 || len(body["media"].([]any)) != 0 ||
		body["isFreelancer"] != false || body["postsCount"].(float64) != 0 || body["mediaCount"].(float64) != 0 {
		t.Fatalf("stranger sees hidden sections: %v", body)
	}
	if _, present := body["freelancer"]; present {
		t.Fatalf("stranger sees freelancer block behind services privacy: %v", body)
	}
	hidden := profileStringList(t, body, "hiddenSections")
	for _, section := range profileSections {
		if !containsString(hidden, section) {
			t.Fatalf("hiddenSections missing %s: %v", section, hidden)
		}
	}

	// Friend: friends-sections visible, only_me sections still blank.
	_, body = friend.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, "")
	if body["website"] != "https://owner.example.com" || body["work"] != "secret work" ||
		len(body["services"].([]any)) != 1 || body["isFreelancer"] != true {
		t.Fatalf("friend cannot see friends-sections: %v", body)
	}
	if body["bio"] != "" || len(profileStringList(t, body, "skills")) != 0 ||
		len(body["media"].([]any)) != 0 || body["postsCount"].(float64) != 0 {
		t.Fatalf("friend sees only_me sections: %v", body)
	}
	hidden = profileStringList(t, body, "hiddenSections")
	if len(hidden) != 4 || containsString(hidden, "links") || containsString(hidden, "services") {
		t.Fatalf("friend hiddenSections wrong: %v", hidden)
	}
	if body["friendStatus"] != "accepted" || body["friends"].(float64) != 1 {
		t.Fatalf("friend status/count wrong: %v", body)
	}

	// Owner sees everything, nothing hidden.
	_, body = owner.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, "")
	if body["bio"] != "secret bio" || len(body["media"].([]any)) != 1 ||
		len(profileStringList(t, body, "hiddenSections")) != 0 {
		t.Fatalf("owner profile incomplete: %v", body)
	}
	if privacy := body["privacy"].(map[string]any); privacy["about"] != "only_me" || privacy["links"] != "friends" {
		t.Fatalf("owner privacy map wrong: %v", privacy)
	}
}

func TestProfilePrivateBlockedBanned(t *testing.T) {
	s, ts := profileTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin") // first user = admin
	owner := signup(t, ts, "private@test.chat", "Private Owner")
	friend := signup(t, ts, "pal@test.chat", "Pal")
	stranger := signup(t, ts, "outsider@test.chat", "Outsider")
	befriendProfile(t, owner, friend)
	if _, err := s.db.Exec(`UPDATE users SET bio='hidden bio',cover_url='/uploads/cover.jpg',
		privacy_visibility='private' WHERE id=?`, owner.userID); err != nil {
		t.Fatal(err)
	}

	// Private visibility: stranger gets minimal restricted profile.
	status, body := stranger.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, "")
	if status != 200 || body["restricted"] != true || body["name"] != "Private Owner" ||
		body["username"] == "" {
		t.Fatalf("private stranger profile wrong: %d %v", status, body)
	}
	if body["bio"] != "" || body["coverUrl"] != "" || body["joinedAt"] != "" ||
		body["friends"].(float64) != 0 || len(body["media"].([]any)) != 0 {
		t.Fatalf("restricted profile leaks data: %v", body)
	}
	// Accepted friend still sees the rich profile.
	_, body = friend.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, "")
	if body["restricted"] != false || body["bio"] != "hidden bio" || body["coverUrl"] != "/uploads/cover.jpg" {
		t.Fatalf("friend blocked from private profile: %v", body)
	}

	// Block in either direction -> restricted, even for a friend.
	if _, err := s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`,
		owner.userID, friend.userID); err != nil {
		t.Fatal(err)
	}
	_, body = friend.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, "")
	if body["restricted"] != true || body["bio"] != "" {
		t.Fatalf("blocked friend sees rich profile: %v", body)
	}
	if _, err := s.db.Exec(`DELETE FROM user_blocks WHERE blocker_id=? AND blocked_id=?`,
		owner.userID, friend.userID); err != nil {
		t.Fatal(err)
	}

	// Banned: 404 for stranger, still visible to admin.
	if _, err := s.db.Exec(`UPDATE users SET is_banned=1,privacy_visibility='public' WHERE id=?`, owner.userID); err != nil {
		t.Fatal(err)
	}
	if status, _ := stranger.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, ""); status != 404 {
		t.Fatalf("banned profile for stranger = %d, want 404", status)
	}
	if status, body := admin.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, ""); status != 200 || body["isBanned"] != true {
		t.Fatalf("banned profile for admin: %d %v", status, body)
	}
	// Deactivated: same 404 rule.
	if _, err := s.db.Exec(`UPDATE users SET is_banned=0,deactivated_at=datetime('now') WHERE id=?`, owner.userID); err != nil {
		t.Fatal(err)
	}
	if status, _ := stranger.do("GET", "/api/users/"+itoa(owner.userID)+"/profile", nil, ""); status != 404 {
		t.Fatalf("deactivated profile for stranger = %d, want 404", status)
	}
}

func TestProfilePatchValidation(t *testing.T) {
	_, ts := profileTestServer(t)
	user := signup(t, ts, "valid@test.chat", "Valid User")

	bad := []map[string]any{
		{"website": "javascript:alert(1)"},
		{"website": "data:text/html;base64,AAAA"},
		{"website": "https://user:pass@example.com"},
		{"website": "https://example"},
		{"website": "https://exa mple.com"},
		{"website": "//example.com"},
		{"website": "ftp://example.com"},
		{"socialLinks": map[string]any{"myspace": "https://myspace.com/x"}},
		{"socialLinks": map[string]any{"website": "https://example.com"}},
		{"socialLinks": map[string]any{"github": "javascript:alert(1)"}},
		{"privacy": map[string]any{"photos": "public"}},
		{"privacy": map[string]any{"about": "everyone"}},
		{"name": "   "},
		{"headline": strings.Repeat("x", 121)},
		{"skills": []string{""}},
	}
	for _, payload := range bad {
		if status, body := user.do("PATCH", "/api/me/profile", payload, ""); status != 400 {
			t.Fatalf("PATCH %v = %d %v, want 400", payload, status, body)
		}
	}
	manySkills := make([]string, 21)
	for i := range manySkills {
		manySkills[i] = "skill" + itoa(int64(i))
	}
	if status, _ := user.do("PATCH", "/api/me/profile", map[string]any{"skills": manySkills}, ""); status != 400 {
		t.Fatalf("21 skills = %d, want 400", status)
	}
	// Reserved username rename is refused by the shared guard.
	if status, _ := user.do("PATCH", "/api/me/profile", map[string]any{"username": "admin"}, ""); status != 409 {
		t.Fatalf("reserved username = %d, want 409", status)
	}

	// Partial patch preserves untouched fields; empty social value clears.
	if status, body := user.do("PATCH", "/api/me/profile", map[string]any{
		"headline": "First headline", "website": "https://valid.example.com",
		"socialLinks": map[string]any{"github": "https://github.com/valid", "x": ""},
	}, ""); status != 200 || body["headline"] != "First headline" {
		t.Fatalf("valid patch: %d %v", status, body)
	}
	status, body := user.do("PATCH", "/api/me/profile", map[string]any{"bio": "new bio"}, "")
	if status != 200 || body["bio"] != "new bio" || body["headline"] != "First headline" ||
		body["website"] != "https://valid.example.com" {
		t.Fatalf("partial patch clobbered fields: %d %v", status, body)
	}
	if links := body["socialLinks"].(map[string]any); len(links) != 1 || links["github"] == nil {
		t.Fatalf("socialLinks wrong: %v", links)
	}

	// Old PATCH /api/me still works unchanged.
	if status, body := user.do("PATCH", "/api/me", map[string]any{
		"name": "Valid User", "bio": "old route bio", "location": "", "status": "", "username": "",
	}, ""); status != 200 || body["bio"] != "old route bio" {
		t.Fatalf("legacy PATCH /api/me broken: %d %v", status, body)
	}
}

func TestValidateProfileURL(t *testing.T) {
	cases := map[string]bool{
		"": true, "https://example.com": true, "http://sub.example.co.uk/path?q=1": true,
		"https://wa.me/2347000000000": true, "https://example.com:8443/x": true,
		"javascript:alert(1)": false, "data:text/plain,hi": false,
		"https://user@example.com": false, "https://example": false,
		"https://.example.com": false, "https://example.c": false,
		"https://exa_mple.com": false, "example.com": false,
		"https://example.com:99999": false, "https://exam ple.com": false,
	}
	for raw, want := range cases {
		if _, ok := validateProfileURL(raw); ok != want {
			t.Errorf("validateProfileURL(%q) ok=%v, want %v", raw, ok, want)
		}
	}
}

func TestProfileCoverAvatarAndAuth(t *testing.T) {
	s, ts := profileTestServer(t)
	user := signup(t, ts, "cover@test.chat", "Cover User")
	anon := &testClient{t: t, server: ts}

	if status, _ := uploadProfileImage(t, anon, "/api/me/cover"); status != 401 {
		t.Fatalf("anon cover upload = %d, want 401", status)
	}
	if status, _ := anon.do("DELETE", "/api/me/cover", nil, ""); status != 401 {
		t.Fatalf("anon cover delete = %d, want 401", status)
	}
	if status, _ := anon.do("DELETE", "/api/me/avatar", nil, ""); status != 401 {
		t.Fatalf("anon avatar delete = %d, want 401", status)
	}

	status, body := uploadProfileImage(t, user, "/api/me/cover")
	if status != 200 || !strings.HasPrefix(body["coverUrl"].(string), "/uploads/") {
		t.Fatalf("cover upload: %d %v", status, body)
	}
	var coverEvents int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM upload_events WHERE user_id=? AND kind='cover'`, user.userID).Scan(&coverEvents)
	if coverEvents != 1 {
		t.Fatalf("cover upload quota event missing: %d", coverEvents)
	}
	if status, body := user.do("DELETE", "/api/me/cover", nil, ""); status != 200 || body["coverUrl"] != "" {
		t.Fatalf("cover delete: %d %v", status, body)
	}

	status, body = uploadProfileImage(t, user, "/api/me/avatar")
	if status != 200 || !strings.HasPrefix(body["avatarUrl"].(string), "/uploads/") {
		t.Fatalf("avatar upload: %d %v", status, body)
	}
	if status, body := user.do("DELETE", "/api/me/avatar", nil, ""); status != 200 || body["avatarUrl"] != "" {
		t.Fatalf("avatar delete: %d %v", status, body)
	}
}

func TestProfileLikedPostsIsolation(t *testing.T) {
	s, ts := profileTestServer(t)
	alice := signup(t, ts, "alice@test.chat", "Alice")
	bob := signup(t, ts, "bob@test.chat", "Bob")

	mkPost := func(c *testClient, body, audience string) int64 {
		t.Helper()
		status, post := c.do("POST", "/api/posts", map[string]any{"body": body, "audience": audience}, "")
		if status != 201 {
			t.Fatalf("post %q: %d %v", body, status, post)
		}
		return int64(post["id"].(float64))
	}
	like := func(c *testClient, postID int64) {
		t.Helper()
		if status, body := c.do("POST", "/api/posts/"+itoa(postID)+"/like", nil, ""); status != 200 {
			t.Fatalf("like %d: %d %v", postID, status, body)
		}
	}
	alicePublic := mkPost(alice, "alice public", "public")
	bobPublic := mkPost(bob, "bob public", "public")
	aliceSecret := mkPost(alice, "alice secret", "only_me")
	aliceFriends := mkPost(alice, "alice friends", "friends")
	like(bob, alicePublic)
	like(alice, bobPublic)
	like(alice, aliceSecret)
	// Bob somehow has a like row on a friends-only post he cannot see
	// (e.g. liked before unfriending): it must not surface.
	if _, err := s.db.Exec(`INSERT INTO likes(post_id,user_id) VALUES(?,?)`, aliceFriends, bob.userID); err != nil {
		t.Fatal(err)
	}

	likedIDs := func(c *testClient) map[int64]bool {
		t.Helper()
		status, list := c.doList("GET", "/api/me/liked-posts")
		if status != 200 {
			t.Fatalf("liked-posts: %d", status)
		}
		out := map[int64]bool{}
		for _, item := range list {
			out[int64(item.(map[string]any)["id"].(float64))] = true
		}
		return out
	}
	aliceLiked := likedIDs(alice)
	if len(aliceLiked) != 2 || !aliceLiked[bobPublic] || !aliceLiked[aliceSecret] || aliceLiked[alicePublic] {
		t.Fatalf("alice liked posts wrong: %v", aliceLiked)
	}
	bobLiked := likedIDs(bob)
	if len(bobLiked) != 1 || !bobLiked[alicePublic] || bobLiked[aliceFriends] {
		t.Fatalf("bob liked posts wrong (invisible liked post leaked): %v", bobLiked)
	}
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("GET", "/api/me/liked-posts", nil, ""); status != 401 {
		t.Fatalf("anon liked-posts = %d, want 401", status)
	}
}

func TestProfileCompletionFreshUser(t *testing.T) {
	_, ts := profileTestServer(t)
	user := signup(t, ts, "fresh@test.chat", "Fresh User")
	status, body := user.do("GET", "/api/users/"+itoa(user.userID)+"/profile", nil, "")
	if status != 200 {
		t.Fatalf("fresh profile: %d %v", status, body)
	}
	completion := body["completion"].(map[string]any)
	if completion["percent"].(float64) != 0 || len(profileStringList(t, completion, "missing")) != 12 {
		t.Fatalf("fresh completion wrong: %v", completion)
	}
	if body["skills"] == nil || body["socialLinks"] == nil || body["services"] == nil ||
		body["jobs"] == nil || body["media"] == nil || body["hiddenSections"] == nil {
		t.Fatalf("empty collections must be []/{} not null: %v", body)
	}
	if _, present := body["freelancer"]; present || body["isFreelancer"] != false {
		t.Fatalf("non-freelancer should omit freelancer block: %v", body)
	}
}

func TestFindPeopleListExclusionsAndFields(t *testing.T) {
	s, ts := profileTestServer(t)
	viewer := signup(t, ts, "viewer@test.chat", "Viewer")

	insert := func(email, name, username string) int64 {
		t.Helper()
		res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,bio,headline,location)
			VALUES(?,?, 'x', ?, 'a bio', 'a headline', 'Kano')`, email, name, username)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	visible := insert("visible@test.chat", "Visible Vera", "visible_vera")
	demoByEmail := insert("someone@demo.kudicircle.local", "Demo By Email", "plain_name")
	demoByUsername := insert("real@test.chat", "Demo By Username", "demo_real")
	banned := insert("banned@test.chat", "Banned Bob", "banned_bob")
	deactivated := insert("gone@test.chat", "Gone Gail", "gone_gail")
	blockedByViewer := insert("blocked@test.chat", "Blocked Ben", "blocked_ben")
	blockerOfViewer := insert("blocker@test.chat", "Blocker Bea", "blocker_bea")
	nonDiscoverable := insert("hidden@test.chat", "Hidden Hana", "hidden_hana")
	privateUser := insert("private2@test.chat", "Private Pam", "private_pam")
	privateFriend := insert("pfriend@test.chat", "Private Friend", "private_friend")
	hiddenFriend := insert("hfriend@test.chat", "Hidden Friend", "hidden_friend")
	pending := insert("pending@test.chat", "Pending Pete", "pending_pete")
	shy := insert("shy@test.chat", "Shy Sara", "shy_sara")

	updates := []struct {
		query string
		id    int64
	}{
		{`UPDATE users SET is_banned=1 WHERE id=?`, banned},
		{`UPDATE users SET deactivated_at=datetime('now') WHERE id=?`, deactivated},
		{`UPDATE users SET privacy_discoverable=0 WHERE id=?`, nonDiscoverable},
		{`UPDATE users SET privacy_discoverable=0 WHERE id=?`, hiddenFriend},
		{`UPDATE users SET privacy_visibility='private' WHERE id=?`, privateUser},
		{`UPDATE users SET privacy_visibility='private' WHERE id=?`, privateFriend},
		{`UPDATE users SET profile_privacy_json='{"about":"only_me"}' WHERE id=?`, shy},
	}
	for _, u := range updates {
		if _, err := s.db.Exec(u.query, u.id); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]int64{{viewer.userID, blockedByViewer}, {blockerOfViewer, viewer.userID}} {
		if _, err := s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`, pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	for _, friendID := range []int64{privateFriend, hiddenFriend} {
		if _, err := s.db.Exec(`INSERT INTO friendships(requester_id,addressee_id,status) VALUES(?,?,'accepted')`,
			viewer.userID, friendID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO friendships(requester_id,addressee_id,status) VALUES(?,?,'pending')`,
		pending, viewer.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO follows(follower_id,followee_id) VALUES(?,?)`, viewer.userID, visible); err != nil {
		t.Fatal(err)
	}

	status, list := viewer.doList("GET", "/api/users")
	if status != 200 {
		t.Fatalf("GET /api/users = %d", status)
	}
	byID := map[int64]map[string]any{}
	for _, item := range list {
		entry := item.(map[string]any)
		if _, leaked := entry["email"]; leaked {
			t.Fatalf("people list leaks email: %v", entry)
		}
		byID[int64(entry["id"].(float64))] = entry
	}
	for _, excluded := range []int64{viewer.userID, banned, deactivated, blockedByViewer,
		blockerOfViewer, nonDiscoverable, privateUser} {
		if _, present := byID[excluded]; present {
			t.Fatalf("user %d should be excluded from Find People: %v", excluded, byID[excluded])
		}
	}
	for _, included := range []int64{visible, demoByEmail, demoByUsername,
		privateFriend, hiddenFriend, pending, shy} {
		if _, present := byID[included]; !present {
			t.Fatalf("user %d should be included in Find People", included)
		}
	}
	if entry := byID[visible]; entry["headline"] != "a headline" || entry["isDemo"] != false ||
		entry["friendStatus"] != "none" || entry["isFollowing"] != true || entry["followers"].(float64) != 1 {
		t.Fatalf("visible card wrong: %v", entry)
	}
	if byID[demoByEmail]["isDemo"] != true || byID[demoByUsername]["isDemo"] != true {
		t.Fatalf("isDemo not set: %v / %v", byID[demoByEmail], byID[demoByUsername])
	}
	if byID[privateFriend]["friendStatus"] != "accepted" || byID[hiddenFriend]["friendStatus"] != "accepted" {
		t.Fatalf("friend exception cards wrong: %v / %v", byID[privateFriend], byID[hiddenFriend])
	}
	if byID[pending]["friendStatus"] != "pending_in" {
		t.Fatalf("pending friend state wrong: %v", byID[pending])
	}
	if entry := byID[shy]; entry["headline"] != "" || entry["bio"] != "" || entry["location"] != "" {
		t.Fatalf("about only_me leaked on people card: %v", entry)
	}
}
