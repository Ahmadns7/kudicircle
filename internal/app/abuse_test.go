package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math/bits"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// makeNonAdmin demotes the first-signup account (which is auto-admin)
// so filter/permission tests exercise the regular-user path.
func makeNonAdmin(t *testing.T, s *Server, c *testClient) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE users SET is_admin=0 WHERE id=?`, c.userID); err != nil {
		t.Fatal(err)
	}
}

func makeAdmin(t *testing.T, s *Server, c *testClient) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE users SET is_admin=1 WHERE id=?`, c.userID); err != nil {
		t.Fatal(err)
	}
}

func TestSpamLinkFilter(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "spam@test.chat", "Spam Tester")
	makeNonAdmin(t, s, user)
	other := signup(t, ts, "spam-other@test.chat", "Other")
	befriend(user, other)

	post := func(body string) int {
		status, _ := user.do("POST", "/api/posts", map[string]any{"body": body}, "")
		return status
	}
	// Shortener blocked, including obfuscated spellings.
	if got := post("check this https://bit.ly/abc123 now please"); got != 400 {
		t.Fatalf("shortener post: %d, want 400", got)
	}
	if got := post("check this bit [.] ly/abc123 now please"); got != 400 {
		t.Fatalf("obfuscated shortener post: %d, want 400", got)
	}
	if got := post("visit hxxps://tinyurl.com/xyz today ok"); got != 400 {
		t.Fatalf("hxxp shortener post: %d, want 400", got)
	}
	// Fresh account (<24h): more than 2 links blocked.
	if got := post("links https://a.example.com https://b.example.com https://c.example.com here"); got != 400 {
		t.Fatalf("link flood post: %d, want 400", got)
	}
	// One legitimate link passes.
	if got := post("my portfolio is at https://example.com/work if anyone wants a look"); got != 201 {
		t.Fatalf("legit link post: %d, want 201", got)
	}
	// Code mentions are not links.
	if got := post("I built this with node.js and main.go today"); got != 201 {
		t.Fatalf("code mention post: %d, want 201", got)
	}
	// Messages, comments and jobs are filtered too.
	if status, _ := user.do("POST", fmt.Sprintf("/api/messages/%d", other.userID),
		map[string]any{"body": "hi see https://cutt.ly/abc"}, ""); status != 400 {
		t.Fatalf("shortener message: %d, want 400", status)
	}
	status, body := other.do("POST", "/api/posts", map[string]any{"body": "a normal post to comment on"}, "")
	if status != 201 {
		t.Fatalf("seed post: %d %v", status, body)
	}
	postID := int64(body["id"].(float64))
	if status, _ := user.do("POST", fmt.Sprintf("/api/posts/%d/comments", postID),
		map[string]any{"body": "see https://rb.gy/abc"}, ""); status != 400 {
		t.Fatalf("shortener comment: %d, want 400", status)
	}
	if status, _ := user.do("POST", "/api/jobs", map[string]any{
		"title": "Logo design", "description": "apply at https://is.gd/abc please",
		"budget": "4000", "skills": []string{"design"},
	}, ""); status != 400 {
		t.Fatalf("shortener job: %d, want 400", status)
	}
	// Blocks recorded as admin-visible signals.
	var events, flags int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_events WHERE user_id=? AND kind LIKE 'spam_link%'`, user.userID).Scan(&events)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_flags WHERE user_id=? AND status='open'`, user.userID).Scan(&flags)
	if events < 5 || flags == 0 {
		t.Fatalf("abuse signals: events=%d flags=%d", events, flags)
	}
	// Admins bypass the filter.
	makeAdmin(t, s, user)
	if got := post("admin sharing https://bit.ly/legit announcement"); got != 201 {
		t.Fatalf("admin shortener post: %d, want 201", got)
	}
}

func TestSpamDomainAdminCRUD(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "domains@test.chat", "Domains")
	makeNonAdmin(t, s, user)
	admin := signup(t, ts, "domains-admin@test.chat", "Domains Admin")
	makeAdmin(t, s, admin)

	if status, _ := user.do("GET", "/api/admin/spam-domains", nil, ""); status != 403 {
		t.Fatalf("non-admin list: %d, want 403", status)
	}
	if status, _ := admin.do("POST", "/api/admin/spam-domains",
		map[string]any{"domain": "https://www.evil.example.com/path", "reason": "scam"}, ""); status != 201 {
		t.Fatalf("admin add: %d", status)
	}
	// Subdomains of a blocked domain are blocked too.
	if status, _ := user.do("POST", "/api/posts",
		map[string]any{"body": "see https://sub.evil.example.com/x now"}, ""); status != 400 {
		t.Fatalf("subdomain post: %d, want 400", status)
	}
	if status, _ := admin.do("DELETE", "/api/admin/spam-domains/evil.example.com", nil, ""); status != 200 {
		t.Fatalf("admin remove: %d", status)
	}
	if status, _ := user.do("POST", "/api/posts",
		map[string]any{"body": "see https://sub.evil.example.com/x now"}, ""); status != 201 {
		t.Fatalf("post after unblock: %d, want 201", status)
	}
	// Built-in shortener can be deactivated and re-activated.
	if status, _ := admin.do("DELETE", "/api/admin/spam-domains/bit.ly", nil, ""); status != 200 {
		t.Fatalf("deactivate builtin: %d", status)
	}
	if status, _ := user.do("POST", "/api/posts",
		map[string]any{"body": "see https://bit.ly/now-allowed please"}, ""); status != 201 {
		t.Fatalf("post with deactivated shortener: %d, want 201", status)
	}
	if status, _ := admin.do("POST", "/api/admin/spam-domains",
		map[string]any{"domain": "bit.ly", "reason": "shortener"}, ""); status != 201 {
		t.Fatalf("reactivate builtin: %d", status)
	}
}

// patternJPEG builds a distinctive image (dark left, bright right, band)
// whose dHash survives resizing/re-encoding.
func patternJPEG(t *testing.T, w, h int, invert bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(x * 255 / w)
			if y > h/3 && y < 2*h/3 {
				v = 255 - v
			}
			if invert {
				v = 255 - v
			}
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDHashStability(t *testing.T) {
	big, ok := decodeImageBytes(patternJPEG(t, 800, 600, false))
	if !ok {
		t.Fatal("decode big")
	}
	small, ok := decodeImageBytes(patternJPEG(t, 320, 240, false))
	if !ok {
		t.Fatal("decode small")
	}
	inverted, ok := decodeImageBytes(patternJPEG(t, 800, 600, true))
	if !ok {
		t.Fatal("decode inverted")
	}
	if d := bits.OnesCount64(dHash(big) ^ dHash(small)); d > phashMaxDistance {
		t.Fatalf("resized dHash distance %d, want <= %d", d, phashMaxDistance)
	}
	if d := bits.OnesCount64(dHash(big) ^ dHash(inverted)); d <= phashMaxDistance {
		t.Fatalf("inverted dHash distance %d, want > %d", d, phashMaxDistance)
	}
}

func TestImageBlocklist(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "blockimg@test.chat", "Block Img")
	makeNonAdmin(t, s, user)
	admin := signup(t, ts, "blockimg-admin@test.chat", "Block Admin")
	makeAdmin(t, s, admin)

	original := patternJPEG(t, 800, 600, false)
	status, body := uploadBytes(t, user, "/api/upload", original)
	if status != 201 {
		t.Fatalf("first upload: %d %v", status, body)
	}
	url := body["url"].(string)

	// Non-admin cannot manage the blocklist.
	if status, _ := user.do("POST", "/api/admin/image-blocklist",
		map[string]any{"imageUrl": url}, ""); status != 403 {
		t.Fatalf("non-admin blocklist add: %d, want 403", status)
	}
	// Admin blocklists the stored image (hashes computed server-side).
	status, body = admin.do("POST", "/api/admin/image-blocklist",
		map[string]any{"imageUrl": url, "reason": "test"}, "")
	if status != 201 || body["sha256"] == "" || body["phash"] == "" {
		t.Fatalf("admin blocklist add: %d %v", status, body)
	}
	entryID := int64(body["id"].(float64))

	// Exact re-upload blocked; resized/re-encoded copy blocked by dHash.
	if status, _ := uploadBytes(t, user, "/api/upload", original); status != 400 {
		t.Fatalf("exact re-upload: %d, want 400", status)
	}
	if status, _ := uploadBytes(t, user, "/api/upload", patternJPEG(t, 400, 300, false)); status != 400 {
		t.Fatalf("resized re-upload: %d, want 400 (perceptual)", status)
	}
	// A different image still uploads fine.
	if status, _ := uploadBytes(t, user, "/api/upload", patternJPEG(t, 800, 600, true)); status != 201 {
		t.Fatalf("different image: %d, want 201", status)
	}
	var events int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_events WHERE kind='image_blocklisted'`).Scan(&events)
	if events < 2 {
		t.Fatalf("image_blocklisted events=%d, want >=2", events)
	}
	// Removing the entry unblocks.
	if status, _ := admin.do("DELETE", fmt.Sprintf("/api/admin/image-blocklist/%d", entryID), nil, ""); status != 200 {
		t.Fatalf("admin remove: %d", status)
	}
	if status, _ := uploadBytes(t, user, "/api/upload", original); status != 201 {
		t.Fatalf("upload after unblock: %d, want 201", status)
	}
}

func TestDuplicateContentAndRateLimit(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "dup@test.chat", "Dup")
	makeNonAdmin(t, s, user)
	for i := 0; i < 8; i++ {
		if status, body := user.do("POST", "/api/posts",
			map[string]any{"body": "the same promotional message again"}, ""); status != 201 {
			t.Fatalf("duplicate %d: %d %v", i, status, body)
		}
	}
	if status, _ := user.do("POST", "/api/posts",
		map[string]any{"body": "the same promotional message again"}, ""); status != 429 {
		t.Fatalf("9th duplicate: %d, want 429", status)
	}

	// Per-user content rate limit (unit-level, no need for 31 posts).
	u := &User{ID: user.userID}
	allowed := 0
	for i := 0; i < contentLimits["post"].limit+5; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://example.test/api/posts", nil)
		if s.checkContentRate(rec, req, u, "post") {
			allowed++
		} else if rec.Header().Get("Retry-After") == "" {
			t.Fatal("429 without Retry-After")
		}
	}
	// The 9 duplicate posts above already consumed 9 slots of the window.
	if want := contentLimits["post"].limit - 9; allowed != want {
		t.Fatalf("allowed %d, want %d", allowed, want)
	}
	var events int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_events WHERE kind='rate_limit_post'`).Scan(&events)
	if events == 0 {
		t.Fatal("no rate_limit_post abuse event")
	}
}

func TestLoginAnomalyAndAdminSignals(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "anomaly@test.chat", "Anomaly")
	makeNonAdmin(t, s, user)
	admin := signup(t, ts, "anomaly-admin@test.chat", "Anomaly Admin")
	makeAdmin(t, s, admin)

	// Simulate a credential-stuffing burst, then a successful login.
	for i := 0; i < 6; i++ {
		if _, err := s.db.Exec(`INSERT INTO login_attempts(identifier,ip,success)
			VALUES('anomaly@test.chat','203.0.113.9',0)`); err != nil {
			t.Fatal(err)
		}
	}
	// Same source stuffing other accounts (these rows survive the
	// successful login's per-identifier failure cleanup).
	for i := 0; i < 4; i++ {
		if _, err := s.db.Exec(`INSERT INTO login_attempts(identifier,ip,success)
			VALUES('someone-else@test.chat','203.0.113.9',0)`); err != nil {
			t.Fatal(err)
		}
	}
	c := &testClient{t: t, server: ts}
	status, body := c.do("POST", "/api/auth/login", merge(map[string]any{
		"identifier": "anomaly@test.chat", "password": "mango-tractor-42",
	}, captchaPayload(t, ts)), "")
	if status != 200 {
		t.Fatalf("login after failures: %d %v", status, body)
	}
	var flags, events, notes int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_flags WHERE user_id=? AND reason='login_anomaly' AND status='open'`, user.userID).Scan(&flags)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_events WHERE user_id=? AND kind='login_anomaly'`, user.userID).Scan(&events)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='login_alert'`, user.userID).Scan(&notes)
	if flags != 1 || events != 1 || notes == 0 {
		t.Fatalf("anomaly signals: flags=%d events=%d notifications=%d", flags, events, notes)
	}

	// Admin signals summary: non-admin forbidden, admin sees aggregates
	// with masked IPs.
	if status, _ := user.do("GET", "/api/admin/abuse-signals", nil, ""); status != 403 {
		t.Fatalf("non-admin signals: %d, want 403", status)
	}
	status, body = admin.do("GET", "/api/admin/abuse-signals", nil, "")
	if status != 200 {
		t.Fatalf("admin signals: %d %v", status, body)
	}
	if body["openFlags"].(float64) < 1 {
		t.Fatalf("openFlags=%v", body["openFlags"])
	}
	top := body["topFailureIps"].([]any)
	foundMasked := false
	for _, item := range top {
		if item.(map[string]any)["ip"] == "203.0.113.x" {
			foundMasked = true
		}
		if strings.Contains(fmt.Sprint(item), "203.0.113.9") {
			t.Fatalf("raw IP leaked in signals: %v", item)
		}
	}
	if !foundMasked {
		t.Fatalf("masked failure IP not in %v", top)
	}
}

func TestExtractLinkHosts(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"see https://www.Example.com/path and bit.ly/x", []string{"example.com", "bit.ly"}},
		{"built with node.js and main.go", nil},
		{"own link https://kudicircle.qd.je/posts/1 here", nil},
		{"obfuscated example [.] com and hxxp://foo.example.org", []string{"example.com", "foo.example.org"}},
		{"no links at all", nil},
	}
	for _, tc := range cases {
		got := extractLinkHosts(tc.text, "kudicircle.qd.je")
		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("extractLinkHosts(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}
