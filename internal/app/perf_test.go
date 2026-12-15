package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func getRaw(t *testing.T, url, cookie string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, body
}

func imageWidth(t *testing.T, data []byte) int {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode variant: %v", err)
	}
	return cfg.Width
}

func TestThumbVariantsAndCacheHeaders(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "thumbs@test.chat", "Thumbs")
	status, body := uploadBytes(t, user, "/api/upload", makeJPEG(t, 1200, 600))
	if status != 201 {
		t.Fatalf("upload: %d %v", status, body)
	}
	url := body["url"].(string)

	// Original: immutable + ETag.
	res, raw := getRaw(t, ts.URL+url, "", nil)
	if res.StatusCode != 200 || imageWidth(t, raw) != 1200 {
		t.Fatalf("original: %d width=%d", res.StatusCode, imageWidth(t, raw))
	}
	if cc := res.Header.Get("Cache-Control"); cc != uploadCacheHeader {
		t.Fatalf("original Cache-Control = %q", cc)
	}
	if res.Header.Get("ETag") == "" {
		t.Fatal("original missing ETag")
	}

	// ?w=320 variant: resized, immutable, ETag, conditional 304.
	res, raw = getRaw(t, ts.URL+url+"?w=320", "", nil)
	if res.StatusCode != 200 || imageWidth(t, raw) != 320 {
		t.Fatalf("thumb: %d width=%d", res.StatusCode, imageWidth(t, raw))
	}
	if res.Header.Get("Content-Type") != "image/jpeg" ||
		res.Header.Get("Cache-Control") != uploadCacheHeader ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("thumb headers: %v", res.Header)
	}
	etag := res.Header.Get("ETag")
	if etag == "" {
		t.Fatal("thumb missing ETag")
	}
	res, _ = getRaw(t, ts.URL+url+"?w=320", "", map[string]string{"If-None-Match": etag})
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("thumb If-None-Match: %d, want 304", res.StatusCode)
	}
	// Variant is cached on disk under thumbs/.
	name := strings.TrimPrefix(url, "/uploads/")
	thumbName := strings.TrimSuffix(name, ".jpg") + "_320.jpg"
	if _, err := os.Stat(filepath.Join(s.dataDir, "thumbs", thumbName)); err != nil {
		t.Fatalf("thumb not cached on disk: %v", err)
	}
	// ?w=300 snaps up to the 320 bucket (same ETag).
	res, raw = getRaw(t, ts.URL+url+"?w=300", "", nil)
	if imageWidth(t, raw) != 320 || res.Header.Get("ETag") != etag {
		t.Fatalf("snap: width=%d etag=%q want 320/%q", imageWidth(t, raw), res.Header.Get("ETag"), etag)
	}
	// Oversize/invalid w serves the original.
	for _, q := range []string{"?w=2000", "?w=abc", "?w=-5", "?w=0"} {
		_, raw = getRaw(t, ts.URL+url+q, "", nil)
		if imageWidth(t, raw) != 1200 {
			t.Fatalf("%s width=%d, want original 1200", q, imageWidth(t, raw))
		}
	}
}

func TestThumbPNGAndSmallOriginal(t *testing.T) {
	_, ts := newTestServer(t)
	user := signup(t, ts, "thumbpng@test.chat", "Thumb PNG")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 800, 400))); err != nil {
		t.Fatal(err)
	}
	status, body := uploadBytes(t, user, "/api/upload", buf.Bytes())
	if status != 201 {
		t.Fatalf("png upload: %d %v", status, body)
	}
	res, raw := getRaw(t, ts.URL+body["url"].(string)+"?w=192", "", nil)
	if res.Header.Get("Content-Type") != "image/png" || imageWidth(t, raw) != 192 {
		t.Fatalf("png thumb: %s width=%d", res.Header.Get("Content-Type"), imageWidth(t, raw))
	}
	// Source narrower than the bucket: original served, no upscale.
	status, body = uploadBytes(t, user, "/api/upload", makeJPEG(t, 100, 50))
	if status != 201 {
		t.Fatalf("small upload: %d %v", status, body)
	}
	_, raw = getRaw(t, ts.URL+body["url"].(string)+"?w=320", "", nil)
	if imageWidth(t, raw) != 100 {
		t.Fatalf("small original width=%d, want 100", imageWidth(t, raw))
	}
}

func TestLandingCacheETagAndInvalidation(t *testing.T) {
	_, ts := newTestServer(t)
	res, raw := getRaw(t, ts.URL+"/api/public/landing", "", nil)
	if res.StatusCode != 200 {
		t.Fatalf("landing: %d", res.StatusCode)
	}
	if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "public") {
		t.Fatalf("landing Cache-Control = %q", cc)
	}
	etag := res.Header.Get("ETag")
	if etag == "" {
		t.Fatal("landing missing ETag")
	}
	var before struct {
		Stats struct{ Users int } `json:"stats"`
	}
	_ = json.Unmarshal(raw, &before)

	res, _ = getRaw(t, ts.URL+"/api/public/landing", "", map[string]string{"If-None-Match": etag})
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("landing If-None-Match: %d, want 304", res.StatusCode)
	}

	// A mutation (signup) invalidates the cache: fresh stats + ETag.
	signup(t, ts, "landing-new@test.chat", "Landing New")
	res, raw = getRaw(t, ts.URL+"/api/public/landing", "", map[string]string{"If-None-Match": etag})
	if res.StatusCode != 200 || res.Header.Get("ETag") == etag {
		t.Fatalf("landing after signup: %d etag=%q (stale cache served)", res.StatusCode, res.Header.Get("ETag"))
	}
	var after struct {
		Stats struct{ Users int } `json:"stats"`
	}
	_ = json.Unmarshal(raw, &after)
	if after.Stats.Users != before.Stats.Users+1 {
		t.Fatalf("landing users %d -> %d, want +1", before.Stats.Users, after.Stats.Users)
	}
}

func TestFeedCachePerUserAndInvalidation(t *testing.T) {
	_, ts := newTestServer(t)
	a := signup(t, ts, "feed-a@test.chat", "Feed A")
	b := signup(t, ts, "feed-b@test.chat", "Feed B")
	if status, body := a.do("POST", "/api/posts", map[string]any{"body": "first feed post"}, ""); status != 201 {
		t.Fatalf("post: %d %v", status, body)
	}
	res, _ := getRaw(t, ts.URL+"/api/posts", a.cookie, nil)
	if res.Header.Get("X-Cache") != "MISS" {
		t.Fatalf("first feed X-Cache=%q, want MISS", res.Header.Get("X-Cache"))
	}
	if cc := res.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("feed Cache-Control=%q, want private, no-store", cc)
	}
	res, _ = getRaw(t, ts.URL+"/api/posts", a.cookie, nil)
	if res.Header.Get("X-Cache") != "HIT" {
		t.Fatalf("second feed X-Cache=%q, want HIT", res.Header.Get("X-Cache"))
	}
	// Another user never gets A's cached entry.
	res, _ = getRaw(t, ts.URL+"/api/posts", b.cookie, nil)
	if res.Header.Get("X-Cache") != "MISS" {
		t.Fatalf("other user feed X-Cache=%q, want MISS (per-user cache)", res.Header.Get("X-Cache"))
	}
	// A write invalidates: A's next feed is fresh and contains B's post.
	if status, body := b.do("POST", "/api/posts", map[string]any{"body": "second feed post"}, ""); status != 201 {
		t.Fatalf("post b: %d %v", status, body)
	}
	res, raw := getRaw(t, ts.URL+"/api/posts", a.cookie, nil)
	if res.Header.Get("X-Cache") != "MISS" || !strings.Contains(string(raw), "second feed post") {
		t.Fatalf("feed after write: X-Cache=%q body=%s", res.Header.Get("X-Cache"), raw)
	}
}

func TestEnrichPostsBatchedOutput(t *testing.T) {
	_, ts := newTestServer(t)
	a := signup(t, ts, "enrich-a@test.chat", "Enrich A")
	b := signup(t, ts, "enrich-b@test.chat", "Enrich B")
	status, body := a.do("POST", "/api/posts", map[string]any{
		"body": "poll post", "pollOptions": []string{"Yes", "No"},
	}, "")
	if status != 201 {
		t.Fatalf("poll post: %d %v", status, body)
	}
	pollID := int64(body["id"].(float64))
	// B reacts + votes; A shares the poll post.
	if status, _ := b.do("POST", fmt.Sprintf("/api/posts/%d/react", pollID), map[string]any{"kind": "love"}, ""); status != 200 {
		t.Fatalf("react: %d", status)
	}
	_, list := b.doList("GET", "/api/posts")
	var optionID float64
	for _, item := range list {
		post := item.(map[string]any)
		if int64(post["id"].(float64)) == pollID {
			optionID = post["poll"].(map[string]any)["options"].([]any)[0].(map[string]any)["id"].(float64)
		}
	}
	if optionID == 0 {
		t.Fatal("poll option not found in feed")
	}
	if status, _ := b.do("POST", fmt.Sprintf("/api/posts/%d/poll/vote", pollID), map[string]any{"optionId": int64(optionID)}, ""); status != 200 {
		t.Fatalf("vote: %d", status)
	}
	if status, body := a.do("POST", fmt.Sprintf("/api/posts/%d/share", pollID), map[string]any{"body": "sharing this"}, ""); status != 201 {
		t.Fatalf("share: %d %v", status, body)
	}

	_, list = b.doList("GET", "/api/posts")
	var sawPoll, sawShare bool
	for _, item := range list {
		post := item.(map[string]any)
		if int64(post["id"].(float64)) == pollID {
			sawPoll = true
			reactions := post["reactions"].(map[string]any)
			if reactions["love"] != float64(1) || post["myReaction"] != "love" {
				t.Fatalf("reactions: %v my=%v", reactions, post["myReaction"])
			}
			poll := post["poll"].(map[string]any)
			if poll["totalVotes"] != float64(1) || poll["myVote"] != optionID {
				t.Fatalf("poll: %v", poll)
			}
		}
		if shared, ok := post["sharedPost"].(map[string]any); ok && shared != nil {
			sawShare = true
			if int64(shared["id"].(float64)) != pollID {
				t.Fatalf("shared original id=%v, want %d", shared["id"], pollID)
			}
			if shared["poll"] == nil {
				t.Fatal("shared original missing poll enrichment")
			}
		}
	}
	if !sawPoll || !sawShare {
		t.Fatalf("sawPoll=%v sawShare=%v", sawPoll, sawShare)
	}
}

func TestPerfIndexesExist(t *testing.T) {
	s, _ := newTestServer(t)
	for _, name := range []string{
		"idx_posts_feed", "idx_reactions_post_kind", "idx_security_events_user_kind",
		"idx_users_public", "idx_reviews_reviewee_stars", "idx_sessions_expires",
		"idx_abuse_events_kind_time", "idx_image_blocklist_sha",
	} {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&n)
		if n != 1 {
			t.Errorf("index %s missing", name)
		}
	}
}

func TestHeadersTightenedAndCookieFlags(t *testing.T) {
	_, ts := newTestServer(t)
	res, _ := getRaw(t, ts.URL+"/healthz", "", map[string]string{"X-Forwarded-Proto": "https"})
	csp := res.Header.Get("Content-Security-Policy")
	for _, directive := range []string{
		"font-src 'self' data:", "media-src 'self' blob:", "worker-src 'self' blob:",
		"manifest-src 'self'", "frame-src 'none'",
	} {
		if !strings.Contains(csp, directive) {
			t.Errorf("CSP missing %q: %s", directive, csp)
		}
	}
	pp := res.Header.Get("Permissions-Policy")
	for _, feature := range []string{"camera=()", "usb=()", "bluetooth=()", "display-capture=()"} {
		if !strings.Contains(pp, feature) {
			t.Errorf("Permissions-Policy missing %q: %s", feature, pp)
		}
	}
	if res.Header.Get("X-Permitted-Cross-Domain-Policies") != "none" {
		t.Errorf("X-Permitted-Cross-Domain-Policies = %q", res.Header.Get("X-Permitted-Cross-Domain-Policies"))
	}
	if res.Header.Get("Strict-Transport-Security") != "max-age=31536000" {
		t.Errorf("HSTS = %q", res.Header.Get("Strict-Transport-Security"))
	}

	// Session cookie flags on login.
	signup(t, ts, "cookie@test.chat", "Cookie")
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/login",
		strings.NewReader(`{"identifier":"cookie@test.chat","password":"mango-tractor-42"}`))
	req.Header.Set("Content-Type", "application/json")
	loginRes, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer loginRes.Body.Close()
	_, _ = io.ReadAll(loginRes.Body)
	var setCookie string
	for _, h := range loginRes.Header.Values("Set-Cookie") {
		if strings.HasPrefix(h, "circle_session=") {
			setCookie = h
		}
	}
	for _, want := range []string{"HttpOnly", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(setCookie, want) {
			t.Errorf("session cookie %q missing %q", setCookie, want)
		}
	}
}

func TestFindPeopleBatchedEnrichment(t *testing.T) {
	_, ts := newTestServer(t)
	a := signup(t, ts, "people-a@test.chat", "People A")
	b := signup(t, ts, "people-b@test.chat", "People B")
	if status, _ := a.do("POST", fmt.Sprintf("/api/friends/%d", b.userID), nil, ""); status != 201 {
		t.Fatalf("friend request: %d", status)
	}
	if status, _ := b.do("POST", fmt.Sprintf("/api/friends/%d/accept", a.userID), nil, ""); status != 200 {
		t.Fatalf("friend accept: %d", status)
	}
	if status, _ := a.do("POST", fmt.Sprintf("/api/users/%d/follow", b.userID), nil, ""); status != 200 {
		t.Fatalf("follow: %d", status)
	}
	_, list := a.doList("GET", "/api/users")
	found := false
	for _, item := range list {
		u := item.(map[string]any)
		if int64(u["id"].(float64)) == b.userID {
			found = true
			if u["friendStatus"] != "accepted" || u["followers"] != float64(1) || u["isFollowing"] != true {
				t.Fatalf("people card: %v", u)
			}
			if u["email"] != nil && u["email"] != "" {
				t.Fatalf("email leaked: %v", u["email"])
			}
		}
	}
	if !found {
		t.Fatal("B not in Find People")
	}
}
