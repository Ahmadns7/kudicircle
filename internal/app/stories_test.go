package app

import "testing"

func postStory(t *testing.T, c *testClient, audience string) int64 {
	t.Helper()
	status, body := c.do("POST", "/api/stories", map[string]any{
		"body": "hello story", "audience": audience, "bgColor": "violet", "caption": "cap",
	}, "")
	if status != 201 {
		t.Fatalf("post story %s: %d %v", audience, status, body)
	}
	return int64(body["id"].(float64))
}

func storyIDs(t *testing.T, c *testClient) map[int64]bool {
	t.Helper()
	status, list := c.doList("GET", "/api/stories")
	if status != 200 {
		t.Fatalf("list stories: %d", status)
	}
	out := map[int64]bool{}
	for _, item := range list {
		out[int64(item.(map[string]any)["id"].(float64))] = true
	}
	return out
}

func TestStoryAudiencesAndCloseFriends(t *testing.T) {
	_, ts := newTestServer(t)
	author := signup(t, ts, "st-author@test.chat", "Story Author")
	friend := signup(t, ts, "st-friend@test.chat", "Story Friend")
	stranger := signup(t, ts, "st-stranger@test.chat", "Story Stranger")
	befriendProfile(t, author, friend)

	pub := postStory(t, author, "public")
	friends := postStory(t, author, "friends")
	closeID := postStory(t, author, "close_friends")
	onlyMe := postStory(t, author, "only_me")

	if ids := storyIDs(t, stranger); !ids[pub] || ids[friends] || ids[closeID] || ids[onlyMe] {
		t.Fatalf("stranger sees wrong stories: %v", ids)
	}
	if ids := storyIDs(t, friend); !ids[pub] || !ids[friends] || ids[closeID] || ids[onlyMe] {
		t.Fatalf("friend sees wrong stories before close-friends: %v", ids)
	}
	// Non-friend cannot be added as close friend.
	if status, _ := author.do("PUT", "/api/close-friends",
		map[string]any{"userIds": []int64{friend.userID, stranger.userID}}, ""); status != 200 {
		t.Fatalf("put close friends: %d", status)
	}
	if ids := storyIDs(t, friend); !ids[closeID] {
		t.Fatalf("close friend should see close story: %v", ids)
	}
	if ids := storyIDs(t, stranger); ids[closeID] {
		t.Fatalf("stranger must not see close story")
	}
	// Direct view/react/reply on hidden story 404s.
	if status, _ := stranger.do("POST", "/api/stories/"+itoa(onlyMe)+"/view", nil, ""); status != 404 {
		t.Fatalf("view only-me as stranger = %d, want 404", status)
	}
	if status, _ := stranger.do("POST", "/api/stories/"+itoa(closeID)+"/react",
		map[string]any{"kind": "love"}, ""); status != 404 {
		t.Fatalf("react close as stranger = %d, want 404", status)
	}
}

func TestStoryReactReplyMuteHighlight(t *testing.T) {
	s, ts := newTestServer(t)
	author := signup(t, ts, "st2-author@test.chat", "Author Two")
	viewer := signup(t, ts, "st2-viewer@test.chat", "Viewer Two")
	befriend(author, viewer)
	id := postStory(t, author, "public")
	path := "/api/stories/" + itoa(id)

	if status, body := viewer.do("POST", path+"/react", map[string]any{"kind": "fire"}, ""); status != 200 || body["myReaction"] != "fire" {
		t.Fatalf("react: %d %v", status, body)
	}
	if status, body := viewer.do("POST", path+"/react", map[string]any{"kind": "fire"}, ""); status != 200 || body["myReaction"] != "" {
		t.Fatalf("react toggle off: %d %v", status, body)
	}
	_, _ = viewer.do("POST", path+"/react", map[string]any{"kind": "love"}, "")
	if status, _ := viewer.do("POST", path+"/reply", map[string]any{"body": "nice one"}, ""); status != 201 {
		t.Fatalf("reply: %d", status)
	}
	var msgCount int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE from_id=? AND to_id=? AND body LIKE '%Replied to your story: nice one%'`,
		viewer.userID, author.userID).Scan(&msgCount)
	if msgCount != 1 {
		t.Fatalf("story reply DM count = %d, want 1", msgCount)
	}
	// Viewers list (author only) carries the reaction.
	if status, _ := viewer.doList("GET", path+"/views"); status != 404 {
		t.Fatalf("views as non-author = %d, want 404", status)
	}
	status, viewers := author.doList("GET", path+"/views")
	if status != 200 || len(viewers) != 1 || viewers[0].(map[string]any)["reaction"] != "love" {
		t.Fatalf("viewers: %d %v", status, viewers)
	}
	// Highlight survives expiry and shows on profile endpoint.
	if status, _ := author.do("PATCH", path, map[string]any{"isHighlight": true, "highlightTitle": "Best"}, ""); status != 200 {
		t.Fatalf("highlight patch: %d", status)
	}
	_, _ = s.db.Exec(`UPDATE stories SET expires_at=datetime('now','-1 hour') WHERE id=?`, id)
	if ids := storyIDs(t, viewer); ids[id] {
		t.Fatalf("expired story still in tray")
	}
	status, highlights := viewer.doList("GET", "/api/users/"+itoa(author.userID)+"/highlights")
	if status != 200 || len(highlights) != 1 || highlights[0].(map[string]any)["highlightTitle"] != "Best" {
		t.Fatalf("highlights: %d %v", status, highlights)
	}
	// Mute hides author's new stories from tray; unmute restores.
	id2 := postStory(t, author, "public")
	if status, body := viewer.do("POST", "/api/story-mutes/"+itoa(author.userID), nil, ""); status != 200 || body["muted"] != true {
		t.Fatalf("mute: %d %v", status, body)
	}
	if ids := storyIDs(t, viewer); ids[id2] {
		t.Fatalf("muted author's story visible")
	}
	if status, body := viewer.do("POST", "/api/story-mutes/"+itoa(author.userID), nil, ""); status != 200 || body["muted"] != false {
		t.Fatalf("unmute: %d %v", status, body)
	}
	if ids := storyIDs(t, viewer); !ids[id2] {
		t.Fatalf("unmuted author's story missing")
	}
	// Owner delete still works; non-owner cannot patch.
	if status, _ := viewer.do("PATCH", "/api/stories/"+itoa(id2), map[string]any{"isHighlight": true}, ""); status != 404 {
		t.Fatalf("patch as non-owner = %d, want 404", status)
	}
	if status, _ := author.do("DELETE", "/api/stories/"+itoa(id2), nil, ""); status != 200 {
		t.Fatalf("delete own: %d", status)
	}
}
