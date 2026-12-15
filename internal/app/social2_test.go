package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Batch D tests. The shared Handler() wiring (migrateSocial2 +
// registerSocial2Routes in app.go) is done by the integrator, so these
// tests mount the Batch D routes on their own mux over the same server/DB
// and reuse the existing signup/session helpers. Once wired into
// Handler(), migrateSocial2 stays idempotent and this setup still works.

func newSocial2TestServer(t *testing.T) (*Server, *httptest.Server, *httptest.Server) {
	t.Helper()
	s, ts := newTestServer(t)
	if err := s.migrateSocial2(); err != nil {
		t.Fatal(err)
	}
	// Idempotent: a second run (as Handler wiring would cause) is fine.
	if err := s.migrateSocial2(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.registerSocial2Routes(mux)
	ts2 := httptest.NewServer(mux)
	t.Cleanup(ts2.Close)
	return s, ts, ts2
}

// social2Client signs up through the main handler, then points the client
// at the Batch D mux (same DB, so the session cookie is valid there).
func social2Client(t *testing.T, ts, ts2 *httptest.Server, email, name string) *testClient {
	t.Helper()
	c := signup(t, ts, email, name)
	c.server = ts2
	return c
}

func TestS2ExtractHashtags(t *testing.T) {
	got := s2ExtractHashtags("Loving #Kano and #web_design! #2026 #500 #kano #a #NG")
	want := []string{"kano", "web_design", "ng"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("extract = %v, want %v", got, want)
	}
	if tags := s2ExtractHashtags("no tags here"); len(tags) != 0 {
		t.Fatalf("expected no tags, got %v", tags)
	}
	many := s2ExtractHashtags("#a1 #b1 #c1 #d1 #e1 #f1 #g1 #h1 #i1 #j1 #k1 #l1")
	if len(many) != 10 {
		t.Fatalf("cap = %d tags, want 10", len(many))
	}
}

func TestS2HashtagsTrendingAndByTag(t *testing.T) {
	_, ts, ts2 := newSocial2TestServer(t)
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice")
	bob := social2Client(t, ts, ts2, "bob@s2.chat", "Bob")

	// Posts are created through the main handler (shared createPost).
	aliceMain := &testClient{t: t, server: ts, cookie: alice.cookie, userID: alice.userID}
	bobMain := &testClient{t: t, server: ts, cookie: bob.cookie, userID: bob.userID}
	if status, body := aliceMain.do("POST", "/api/posts",
		map[string]any{"body": "Building in #Kano today #BuildInPublic"}, ""); status != 201 {
		t.Fatalf("alice post: %d %v", status, body)
	}
	if status, body := bobMain.do("POST", "/api/posts",
		map[string]any{"body": "Also #kano! And a private #SecretTag", "audience": "only_me"}, ""); status != 201 {
		t.Fatalf("bob post: %d %v", status, body)
	}

	status, body := alice.do("GET", "/api/hashtags/trending", nil, "")
	if status != 200 {
		t.Fatalf("trending: %d %v", status, body)
	}
	tags, _ := body["tags"].([]any)
	found := map[string]float64{}
	for _, raw := range tags {
		entry := raw.(map[string]any)
		found[entry["tag"].(string)] = entry["posts"].(float64)
	}
	// Bob's only-me post must not count toward trending or leak its tag.
	if found["kano"] != 1 || found["buildinpublic"] != 1 {
		t.Fatalf("trending counts wrong: %v", found)
	}
	if _, leaked := found["secrettag"]; leaked {
		t.Fatalf("only-me hashtag leaked into trending: %v", found)
	}

	// Posts by tag respect audience: Alice sees only her #kano post.
	status, body = alice.do("GET", "/api/hashtags/Kano/posts", nil, "")
	if status != 200 || len(body["posts"].([]any)) != 1 {
		t.Fatalf("posts by tag for alice: %d %v", status, body)
	}
	// Bob sees both (his own only-me post is visible to him).
	status, body = bob.do("GET", "/api/hashtags/kano/posts", nil, "")
	if status != 200 || len(body["posts"].([]any)) != 2 {
		t.Fatalf("posts by tag for bob: %d %v", status, body)
	}
	if status, _ := alice.do("GET", "/api/hashtags/2026/posts", nil, ""); status != 400 {
		t.Fatalf("numeric tag = %d, want 400", status)
	}
	anon := &testClient{t: t, server: ts2}
	if status, _ := anon.do("GET", "/api/hashtags/trending", nil, ""); status != 401 {
		t.Fatalf("anon trending = %d, want 401", status)
	}
}

func TestS2DraftsOwnOnlyAndPublish(t *testing.T) {
	_, ts, ts2 := newSocial2TestServer(t)
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice")
	bob := social2Client(t, ts, ts2, "bob@s2.chat", "Bob")

	status, body := alice.do("POST", "/api/me/drafts",
		map[string]any{"body": "Draft about #Design"}, "")
	if status != 201 {
		t.Fatalf("create draft: %d %v", status, body)
	}
	draftID := int64(body["id"].(float64))

	// Bob cannot read, edit, publish or delete Alice's draft.
	path := fmt.Sprintf("/api/me/drafts/%d", draftID)
	if status, _ := bob.do("GET", path, nil, ""); status != 404 {
		t.Fatalf("bob read draft = %d, want 404", status)
	}
	if status, _ := bob.do("PATCH", path, map[string]any{"body": "hijacked"}, ""); status != 404 {
		t.Fatalf("bob edit draft = %d, want 404", status)
	}
	if status, _ := bob.do("POST", path+"/publish", map[string]any{}, ""); status != 404 {
		t.Fatalf("bob publish draft = %d, want 404", status)
	}
	if status, _ := bob.do("DELETE", path, nil, ""); status != 404 {
		t.Fatalf("bob delete draft = %d, want 404", status)
	}
	if status, body := bob.do("GET", "/api/me/drafts", nil, ""); status != 200 ||
		len(body["_list"].([]any)) != 0 {
		t.Fatalf("bob draft list should be empty: %d %v", status, body)
	}

	// Alice publishes; a second publish conflicts.
	status, body = alice.do("POST", path+"/publish", map[string]any{}, "")
	if status != 201 || body["postId"].(float64) == 0 {
		t.Fatalf("publish draft: %d %v", status, body)
	}
	if status, _ := alice.do("POST", path+"/publish", map[string]any{}, ""); status != 409 {
		t.Fatalf("re-publish = %d, want 409", status)
	}
	// The published post is hashtag-indexed immediately.
	status, body = alice.do("GET", "/api/hashtags/design/posts", nil, "")
	if status != 200 || len(body["posts"].([]any)) != 1 {
		t.Fatalf("published draft not indexed: %d %v", status, body)
	}
}

func TestS2ScheduledPostPublishesOnPoll(t *testing.T) {
	s, ts, ts2 := newSocial2TestServer(t)
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice")

	// Past times are rejected at create.
	if status, _ := alice.do("POST", "/api/me/drafts", map[string]any{
		"body": "too late", "scheduledAt": "2020-01-01T10:00:00Z",
	}, ""); status != 400 {
		t.Fatalf("past schedule = %d, want 400", status)
	}
	future := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	status, body := alice.do("POST", "/api/me/drafts", map[string]any{
		"body": "Scheduled hello #Later", "scheduledAt": future,
	}, "")
	if status != 201 || body["status"] != "scheduled" {
		t.Fatalf("create scheduled: %d %v", status, body)
	}
	draftID := int64(body["id"].(float64))

	// Not due yet: poll publishes nothing.
	status, body = alice.do("POST", "/api/me/scheduled-posts/publish-due", map[string]any{}, "")
	if status != 200 || body["published"].(float64) != 0 {
		t.Fatalf("early poll: %d %v", status, body)
	}
	// Move it due directly in the DB (simulating time passing), then poll.
	if _, err := s.db.Exec(`UPDATE s2_post_drafts SET scheduled_at=datetime('now','-1 minute')
		WHERE id=?`, draftID); err != nil {
		t.Fatal(err)
	}
	status, body = alice.do("POST", "/api/me/scheduled-posts/publish-due", map[string]any{}, "")
	if status != 200 || body["published"].(float64) != 1 ||
		len(body["myPublishedPostIds"].([]any)) != 1 {
		t.Fatalf("due poll: %d %v", status, body)
	}
	// Idempotent: polling again publishes nothing new.
	status, body = alice.do("POST", "/api/me/scheduled-posts/publish-due", map[string]any{}, "")
	if status != 200 || body["published"].(float64) != 0 {
		t.Fatalf("second poll: %d %v", status, body)
	}
	var posts int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM posts WHERE body LIKE 'Scheduled hello%'`).Scan(&posts)
	if posts != 1 {
		t.Fatalf("scheduled post count = %d, want 1", posts)
	}
}

func TestS2WalletTransactionsAndCSVOwnOnly(t *testing.T) {
	_, ts, ts2 := newSocial2TestServer(t)
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice")
	bob := social2Client(t, ts, ts2, "bob@s2.chat", "Bob")

	// Deposits go through the main handler's money route.
	aliceMain := &testClient{t: t, server: ts, cookie: alice.cookie, userID: alice.userID}
	bobMain := &testClient{t: t, server: ts, cookie: bob.cookie, userID: bob.userID}
	if status, body := aliceMain.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "10000"}, "s2-dep-a"); status != 201 {
		t.Fatalf("alice deposit: %d %v", status, body)
	}
	if status, body := bobMain.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "20000"}, "s2-dep-b"); status != 201 {
		t.Fatalf("bob deposit: %d %v", status, body)
	}

	// Alice sees exactly her own deposit entry (net ₦9,900 after 1% fee).
	status, body := alice.do("GET", "/api/wallet/transactions?kind=deposit", nil, "")
	if status != 200 {
		t.Fatalf("alice txs: %d %v", status, body)
	}
	txs := body["transactions"].([]any)
	if len(txs) != 1 || txs[0].(map[string]any)["amountKobo"].(float64) != 990000 {
		t.Fatalf("alice txs wrong (want only her ₦9,900 net deposit): %v", txs)
	}
	// Direction + search filters.
	if status, body := alice.do("GET", "/api/wallet/transactions?direction=out", nil, ""); status != 200 ||
		len(body["transactions"].([]any)) != 0 {
		t.Fatalf("alice out txs: %d %v", status, body)
	}
	if status, _ := alice.do("GET", "/api/wallet/transactions?direction=sideways", nil, ""); status != 400 {
		t.Fatalf("bad direction = %d, want 400", status)
	}

	// CSV export contains only the caller's rows.
	csvText := s2GetCSV(t, alice)
	if !strings.Contains(csvText, "990000") || strings.Contains(csvText, "1980000") {
		t.Fatalf("alice CSV leaked or missing rows:\n%s", csvText)
	}
	if !strings.Contains(csvText, "test_mode") {
		t.Fatalf("CSV missing test-mode labelling:\n%s", csvText)
	}
	bobCSV := s2GetCSV(t, bob)
	if !strings.Contains(bobCSV, "1980000") || strings.Contains(bobCSV, "990000") {
		t.Fatalf("bob CSV leaked or missing rows:\n%s", bobCSV)
	}

	// Monthly statement agrees with the ledger for the current month.
	month := time.Now().UTC().Format("2006-01")
	status, body = alice.do("GET", "/api/wallet/statement?month="+month, nil, "")
	if status != 200 || body["totalInKobo"].(float64) != 990000 ||
		body["closingBalanceKobo"].(float64) != 990000 ||
		body["feesKobo"].(float64) != 10000 {
		t.Fatalf("alice statement: %d %v", status, body)
	}
	if status, _ := alice.do("GET", "/api/wallet/statement?month=nope", nil, ""); status != 400 {
		t.Fatalf("bad month = %d, want 400", status)
	}
}

func s2GetCSV(t *testing.T, c *testClient) string {
	t.Helper()
	req, err := http.NewRequest("GET", c.server.URL+"/api/wallet/transactions.csv", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", c.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("CSV status = %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("CSV content type = %q", ct)
	}
	raw, _ := io.ReadAll(res.Body)
	return string(raw)
}

func TestS2ScamDetector(t *testing.T) {
	cases := []struct {
		name, text, wantLevel, wantCode string
	}{
		{"clean", "Hi, I liked your portfolio. Can we discuss the landing page scope and timeline here?",
			"none", ""},
		{"activation fee", "Congratulations! Pay the activation fee of 5000 to start the job.",
			"high", "activation_fee"},
		{"gift card", "I will pay you with a Steam gift card once you finish.",
			"high", "gift_card_payment"},
		{"off platform", "Let's avoid the platform fees, pay directly to my bank account outside KudiCircle.",
			"high", "off_platform_payment"},
		{"whatsapp + phone", "Message me on WhatsApp at 0803 123 4567 to continue.",
			"medium", "off_platform_chat"},
		{"credential", "Please send me the OTP code we just sent you to confirm your account.",
			"high", "credential_request"},
		{"short link", "Apply here: bit.ly/abc123 to get started",
			"low", "shortened_link"},
		{"external link only", "My portfolio is at https://example.com/work if you want to see samples.",
			"low", "external_link"},
	}
	for _, tc := range cases {
		warnings, _, level := s2ScanScamText(tc.text)
		if level != tc.wantLevel {
			t.Errorf("%s: level = %q, want %q (warnings %v)", tc.name, level, tc.wantLevel, warnings)
		}
		if tc.wantCode != "" {
			found := false
			for _, w := range warnings {
				if w.Code == tc.wantCode {
					found = true
				}
				// The detector must never echo the phone number back.
				if strings.Contains(w.Message, "0803") {
					t.Errorf("%s: warning echoes phone number: %q", tc.name, w.Message)
				}
			}
			if !found {
				t.Errorf("%s: missing warning %q in %v", tc.name, tc.wantCode, warnings)
			}
		}
		if tc.wantLevel == "none" && len(warnings) != 0 {
			t.Errorf("clean text produced warnings: %v", warnings)
		}
	}
}

func TestS2ScamScanEndpointAndValidation(t *testing.T) {
	_, ts, ts2 := newSocial2TestServer(t)
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice")
	status, body := alice.do("POST", "/api/trust/scam-scan",
		map[string]any{"text": "Pay the registration fee first, then we chat on WhatsApp"}, "")
	if status != 200 || body["riskLevel"] != "high" {
		t.Fatalf("scam scan: %d %v", status, body)
	}
	if status, _ := alice.do("POST", "/api/trust/scam-scan",
		map[string]any{"text": "  "}, ""); status != 400 {
		t.Fatalf("empty scan = %d, want 400", status)
	}
	anon := &testClient{t: t, server: ts2}
	if status, _ := anon.do("POST", "/api/trust/scam-scan",
		map[string]any{"text": "hello"}, ""); status != 401 {
		t.Fatalf("anon scan = %d, want 401", status)
	}
}

func TestS2BookmarksPinQuoteAndGroupRoles(t *testing.T) {
	_, ts, ts2 := newSocial2TestServer(t)
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice")
	bob := social2Client(t, ts, ts2, "bob@s2.chat", "Bob")
	aliceMain := &testClient{t: t, server: ts, cookie: alice.cookie, userID: alice.userID}
	bobMain := &testClient{t: t, server: ts, cookie: bob.cookie, userID: bob.userID}

	_, body := aliceMain.do("POST", "/api/posts", map[string]any{"body": "Original post"}, "")
	postID := int64(body["id"].(float64))

	// Bob files Alice's post into his own collection; Alice cannot see it.
	status, body := bob.do("POST", "/api/me/bookmark-collections",
		map[string]any{"name": "Inspiration"}, "")
	if status != 201 {
		t.Fatalf("create collection: %d %v", status, body)
	}
	colID := int64(body["id"].(float64))
	if status, _ := bob.do("POST", fmt.Sprintf("/api/me/bookmark-collections/%d/posts", colID),
		map[string]any{"postId": postID}, ""); status != 200 {
		t.Fatalf("add to collection = %d", status)
	}
	if status, _ := alice.do("GET",
		fmt.Sprintf("/api/me/bookmark-collections/%d/posts", colID), nil, ""); status != 404 {
		t.Fatalf("alice reading bob collection = %d, want 404", status)
	}
	if status, body := bob.do("GET",
		fmt.Sprintf("/api/me/bookmark-collections/%d/posts", colID), nil, ""); status != 200 ||
		len(body["_list"].([]any)) != 1 {
		t.Fatalf("bob collection posts: %d %v", status, body)
	}

	// Only the author can pin a post to their profile.
	if status, _ := bob.do("PUT", "/api/me/pinned-post",
		map[string]any{"postId": postID}, ""); status != 403 {
		t.Fatalf("bob pinning alice post = %d, want 403", status)
	}
	if status, _ := alice.do("PUT", "/api/me/pinned-post",
		map[string]any{"postId": postID}, ""); status != 200 {
		t.Fatalf("alice pin = %d", status)
	}
	status, body = bob.do("GET", fmt.Sprintf("/api/users/%d/pinned-post", alice.userID), nil, "")
	if status != 200 || body["post"] == nil {
		t.Fatalf("pinned post view: %d %v", status, body)
	}

	// Quote share requires a comment and references the original.
	if status, _ := bob.do("POST", fmt.Sprintf("/api/posts/%d/quote", postID),
		map[string]any{"body": ""}, ""); status != 400 {
		t.Fatalf("empty quote = %d, want 400", status)
	}
	status, body = bob.do("POST", fmt.Sprintf("/api/posts/%d/quote", postID),
		map[string]any{"body": "Great point #Agree"}, "")
	if status != 201 || int64(body["quotedPostId"].(float64)) != postID {
		t.Fatalf("quote: %d %v", status, body)
	}

	// Group roles: owner grants moderator; moderator cannot set rules
	// (owner/admin only) and cannot grant roles.
	_, body = aliceMain.do("POST", "/api/groups",
		map[string]any{"name": "Designers", "description": "d"}, "")
	groupID := int64(body["id"].(float64))
	if status, _ := bobMain.do("POST", fmt.Sprintf("/api/groups/%d/join", groupID),
		map[string]any{}, ""); status != 200 {
		t.Fatalf("bob join group = %d", status)
	}
	if status, _ := bob.do("PUT", fmt.Sprintf("/api/groups/%d/rules", groupID),
		map[string]any{"rules": "be nice"}, ""); status != 403 {
		t.Fatalf("member setting rules = %d, want 403", status)
	}
	if status, body := alice.do("PUT",
		fmt.Sprintf("/api/groups/%d/roles/%d", groupID, bob.userID),
		map[string]any{"role": "moderator"}, ""); status != 200 {
		t.Fatalf("grant moderator: %d %v", status, body)
	}
	if status, _ := bob.do("PUT", fmt.Sprintf("/api/groups/%d/rules", groupID),
		map[string]any{"rules": "mod rules"}, ""); status != 403 {
		t.Fatalf("moderator setting rules = %d, want 403 (owner/admin only)", status)
	}
	if status, _ := bob.do("PUT",
		fmt.Sprintf("/api/groups/%d/roles/%d", groupID, bob.userID),
		map[string]any{"role": "admin"}, ""); status != 403 {
		t.Fatalf("moderator self-promoting = %d, want 403", status)
	}
	if status, _ := alice.do("PUT", fmt.Sprintf("/api/groups/%d/rules", groupID),
		map[string]any{"rules": "Be kind. No spam."}, ""); status != 200 {
		t.Fatalf("owner setting rules = %d", status)
	}
	status, body = bob.do("GET", fmt.Sprintf("/api/groups/%d/info", groupID), nil, "")
	if status != 200 || body["rules"] != "Be kind. No spam." || body["myRole"] != "moderator" {
		t.Fatalf("group info: %d %v", status, body)
	}
}

func TestS2CommentReactionsEditDelete(t *testing.T) {
	_, ts, ts2 := newSocial2TestServer(t)
	// Bob signs up first (first account is admin), so Alice is a plain
	// user for the own-only edit/delete checks below.
	bob := social2Client(t, ts, ts2, "bob@s2.chat", "Bob")
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice")
	aliceMain := &testClient{t: t, server: ts, cookie: alice.cookie, userID: alice.userID}
	bobMain := &testClient{t: t, server: ts, cookie: bob.cookie, userID: bob.userID}

	_, body := aliceMain.do("POST", "/api/posts", map[string]any{"body": "Post"}, "")
	postID := int64(body["id"].(float64))
	if status, _ := bobMain.do("POST", fmt.Sprintf("/api/posts/%d/comments", postID),
		map[string]any{"body": "Nice work"}, ""); status != 201 {
		t.Fatalf("comment = %d", status)
	}
	_, comments := bobMain.doList("GET", fmt.Sprintf("/api/posts/%d/comments", postID))
	commentID := int64(comments[0].(map[string]any)["id"].(float64))

	// Alice reacts; toggling the same kind removes it.
	status, body := alice.do("POST", fmt.Sprintf("/api/comments/%d/react", commentID),
		map[string]any{"kind": "love"}, "")
	if status != 200 || body["myReaction"] != "love" {
		t.Fatalf("react: %d %v", status, body)
	}
	status, body = alice.do("GET", fmt.Sprintf("/api/posts/%d/comment-reactions", postID), nil, "")
	if status != 200 {
		t.Fatalf("comment reactions: %d %v", status, body)
	}
	entry := body[fmt.Sprint(commentID)].(map[string]any)
	if entry["reactions"].(map[string]any)["love"].(float64) != 1 {
		t.Fatalf("reaction counts wrong: %v", entry)
	}
	if status, _ := alice.do("POST", fmt.Sprintf("/api/comments/%d/react", commentID),
		map[string]any{"kind": "bogus"}, ""); status != 400 {
		t.Fatalf("bogus reaction = %d, want 400", status)
	}

	// Only Bob can edit/delete his comment.
	if status, _ := alice.do("PATCH", fmt.Sprintf("/api/comments/%d", commentID),
		map[string]any{"body": "edited by alice"}, ""); status != 404 {
		t.Fatalf("alice editing bob comment = %d, want 404", status)
	}
	if status, _ := bob.do("PATCH", fmt.Sprintf("/api/comments/%d", commentID),
		map[string]any{"body": "Nice work!"}, ""); status != 200 {
		t.Fatalf("bob edit own comment = %d", status)
	}
	if status, _ := alice.do("DELETE", fmt.Sprintf("/api/comments/%d", commentID),
		nil, ""); status != 404 {
		t.Fatalf("alice deleting bob comment = %d, want 404", status)
	}
	if status, _ := bob.do("DELETE", fmt.Sprintf("/api/comments/%d", commentID),
		nil, ""); status != 200 {
		t.Fatalf("bob delete own comment = %d", status)
	}
}

func TestS2FeeCalculatorGoalsPaymentRequestInvoiceTrust(t *testing.T) {
	s, ts, ts2 := newSocial2TestServer(t)
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice")
	bob := social2Client(t, ts, ts2, "bob@s2.chat", "Bob")

	// Fee calculator uses live settings (defaults: 5% / 1% / ₦100).
	status, body := alice.do("GET", "/api/wallet/fee-calculator?amount=10000", nil, "")
	if status != 200 {
		t.Fatalf("fee calc: %d %v", status, body)
	}
	if body["deposit"].(map[string]any)["feeKobo"].(float64) != 10000 ||
		body["contract"].(map[string]any)["commissionKobo"].(float64) != 50000 ||
		body["contract"].(map[string]any)["freelancerReceivesKobo"].(float64) != 950000 ||
		body["cashout"].(map[string]any)["netKobo"].(float64) != 990000 {
		t.Fatalf("fee calc wrong: %v", body)
	}
	if status, _ := alice.do("GET", "/api/wallet/fee-calculator?amount=-5", nil, ""); status != 400 {
		t.Fatalf("negative fee calc = %d, want 400", status)
	}

	// Savings goal: tracking only, wallet balance untouched.
	balanceBefore := s.balance(userAccount(alice.userID))
	status, body = alice.do("POST", "/api/me/savings-goals",
		map[string]any{"name": "New laptop", "target": "500000"}, "")
	if status != 201 {
		t.Fatalf("create goal: %d %v", status, body)
	}
	goalID := int64(body["id"].(float64))
	status, body = alice.do("POST", fmt.Sprintf("/api/me/savings-goals/%d/contribute", goalID),
		map[string]any{"amount": "125000"}, "")
	if status != 200 || body["ledgerMoved"] != false ||
		body["goal"].(map[string]any)["percent"].(float64) != 25 {
		t.Fatalf("contribute: %d %v", status, body)
	}
	if got := s.balance(userAccount(alice.userID)); got != balanceBefore {
		t.Fatalf("savings goal moved wallet money: %d -> %d", balanceBefore, got)
	}
	if status, _ := bob.do("DELETE", fmt.Sprintf("/api/me/savings-goals/%d", goalID),
		nil, ""); status != 404 {
		t.Fatalf("bob deleting alice goal = %d, want 404", status)
	}

	// Payment request: addressed to Bob, simulation-only payment.
	status, body = alice.do("POST", "/api/me/payment-requests",
		map[string]any{"amount": "5000", "note": "Logo work", "payerId": bob.userID}, "")
	if status != 201 {
		t.Fatalf("create payment request: %d %v", status, body)
	}
	req := body["request"].(map[string]any)
	code := req["code"].(string)
	if status, _ := alice.do("POST", "/api/payment-requests/"+code+"/pay",
		map[string]any{}, ""); status != 400 {
		t.Fatalf("paying own request = %d, want 400", status)
	}
	bobBalance := s.balance(userAccount(bob.userID))
	status, body = bob.do("POST", "/api/payment-requests/"+code+"/pay", map[string]any{}, "")
	if status != 200 || body["simulated"] != true || body["ledgerMoved"] != false {
		t.Fatalf("pay request: %d %v", status, body)
	}
	if got := s.balance(userAccount(bob.userID)); got != bobBalance {
		t.Fatalf("payment request simulation moved money: %d -> %d", bobBalance, got)
	}
	if status, _ := bob.do("POST", "/api/payment-requests/"+code+"/pay",
		map[string]any{}, ""); status != 409 {
		t.Fatalf("double pay = %d, want 409", status)
	}

	// Invoice totals are computed server-side.
	status, body = alice.do("POST", "/api/me/invoices", map[string]any{
		"clientName": "Acme Ltd", "taxBps": 750,
		"items": []any{
			map[string]any{"description": "Landing page", "quantity": 1, "unit": "150000"},
			map[string]any{"description": "Revisions", "quantity": 2, "unitKobo": 1000000},
		},
	}, "")
	if status != 201 {
		t.Fatalf("create invoice: %d %v", status, body)
	}
	// Subtotal ₦170,000; 7.5% tax ₦12,750; total ₦182,750.
	if body["subtotalKobo"].(float64) != 17000000 ||
		body["taxKobo"].(float64) != 1275000 ||
		body["totalKobo"].(float64) != 18275000 ||
		!strings.HasPrefix(body["number"].(string), "KC-INV-") {
		t.Fatalf("invoice totals wrong: %v", body)
	}
	invID := int64(body["id"].(float64))
	if status, _ := bob.do("GET", fmt.Sprintf("/api/me/invoices/%d", invID), nil, ""); status != 404 {
		t.Fatalf("bob reading alice invoice = %d, want 404", status)
	}

	// Trust score breakdown shape.
	status, body = bob.do("GET", fmt.Sprintf("/api/users/%d/trust-score", alice.userID), nil, "")
	if status != 200 || body["maxScore"].(float64) != 100 ||
		len(body["components"].([]any)) != 5 {
		t.Fatalf("trust score: %d %v", status, body)
	}
	if status, _ := bob.do("GET", "/api/users/999999/trust-score", nil, ""); status != 404 {
		t.Fatalf("trust score missing user = %d, want 404", status)
	}
}

func TestS2EscrowTimelinePartyOnlyAndEventReminder(t *testing.T) {
	s, ts, ts2 := newSocial2TestServer(t)
	alice := social2Client(t, ts, ts2, "alice@s2.chat", "Alice") // first user = admin
	bob := social2Client(t, ts, ts2, "bob@s2.chat", "Bob")
	carol := social2Client(t, ts, ts2, "carol@s2.chat", "Carol")

	// Insert a contract directly (money flow itself is covered elsewhere).
	res, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,
		amount_kobo,commission_bps,status) VALUES('service',?,?,'Logo',500000,500,'in_progress')`,
		bob.userID, carol.userID)
	if err != nil {
		t.Fatal(err)
	}
	contractID, _ := res.LastInsertId()
	path := fmt.Sprintf("/api/contracts/%d/escrow-timeline", contractID)

	status, body := bob.do("GET", path, nil, "")
	if status != 200 || body["yourRole"] != "client" ||
		body["remainingInEscrowKobo"].(float64) != 500000 ||
		body["freelancerWouldReceiveKobo"].(float64) != 475000 {
		t.Fatalf("client timeline: %d %v", status, body)
	}
	if len(body["steps"].([]any)) != 4 {
		t.Fatalf("timeline steps: %v", body["steps"])
	}
	// A non-party (non-admin) cannot see it. Alice is admin, so use a
	// fourth user as the outsider.
	dave := social2Client(t, ts, ts2, "dave@s2.chat", "Dave")
	if status, _ := dave.do("GET", path, nil, ""); status != 404 {
		t.Fatalf("outsider timeline = %d, want 404", status)
	}
	if status, body := alice.do("GET", path, nil, ""); status != 200 || body["yourRole"] != "admin" {
		t.Fatalf("admin timeline: %d %v", status, body)
	}

	// Event reminders: opt in, list upcoming, opt out.
	aliceMain := &testClient{t: t, server: ts, cookie: alice.cookie, userID: alice.userID}
	starts := time.Now().UTC().Add(3 * time.Hour).Format(time.RFC3339)
	status, body = aliceMain.do("POST", "/api/events",
		map[string]any{"title": "Meetup", "startsAt": starts}, "")
	if status != 201 {
		t.Fatalf("create event: %d %v", status, body)
	}
	eventID := int64(body["id"].(float64))
	if status, _ := bob.do("PUT", fmt.Sprintf("/api/events/%d/reminder", eventID),
		map[string]any{"minutesBefore": 60}, ""); status != 200 {
		t.Fatalf("set reminder = %d", status)
	}
	if status, _ := bob.do("PUT", fmt.Sprintf("/api/events/%d/reminder", eventID),
		map[string]any{"minutesBefore": 2}, ""); status != 400 {
		t.Fatalf("too-small reminder = %d, want 400", status)
	}
	status, list := bob.doList("GET", "/api/me/event-reminders")
	if status != 200 || len(list) != 1 ||
		list[0].(map[string]any)["title"] != "Meetup" {
		t.Fatalf("my reminders: %d %v", status, list)
	}
	if status, _ := bob.do("DELETE", fmt.Sprintf("/api/events/%d/reminder", eventID),
		nil, ""); status != 200 {
		t.Fatalf("clear reminder = %d", status)
	}
	if _, list := bob.doList("GET", "/api/me/event-reminders"); len(list) != 0 {
		t.Fatalf("reminders after clear: %v", list)
	}
}
