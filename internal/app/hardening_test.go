package app

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newHardeningServer builds a server with a small fake frontend build and
// a populated uploads directory, mirroring the real dist/ layout.
func newHardeningServer(t *testing.T) (*Server, *httptest.Server, string, string) {
	t.Helper()
	dataDir := t.TempDir()
	webDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("WEB_DIR", webDir)
	t.Setenv("DEMO_MODE", "")

	js := "console.log('kudicircle');" + strings.Repeat("// padding to exceed the gzip threshold\n", 40)
	index := "<!doctype html><html><head><title>KudiCircle</title>" +
		`<script type="module" crossorigin src="/assets/index-AbC123.js"></script>` +
		"</head><body><div id=\"root\">" + strings.Repeat("hello ", 80) + "</div></body></html>"
	write := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(webDir, "index.html"), index)
	write(filepath.Join(webDir, "assets", "index-AbC123.js"), js)
	write(filepath.Join(webDir, "assets", "index-AbC123.css"), strings.Repeat(".x{color:red}\n", 60))
	write(filepath.Join(webDir, "assets", "logo-AbC123.png"), "\x89PNG\r\n\x1a\n"+strings.Repeat("\x00", 600))
	write(filepath.Join(webDir, "favicon.svg"), "<svg xmlns='http://www.w3.org/2000/svg'></svg>")

	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	// Public uploads: one real image plus files that must never be served.
	uploads := filepath.Join(dataDir, "uploads")
	write(filepath.Join(uploads, "abc123.png"), "\x89PNG\r\n\x1a\n"+strings.Repeat("\x01", 100))
	write(filepath.Join(uploads, "evil.html"), "<script>alert(1)</script>")
	write(filepath.Join(uploads, "evil.svg"), "<svg onload=alert(1)></svg>")
	write(filepath.Join(uploads, "notes.txt"), "secret notes")
	write(filepath.Join(uploads, "sub", "nested.png"), "\x89PNG\r\n\x1a\nnested")

	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts, js, index
}

func get(t *testing.T, url string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	// Prevent transparent decompression so gzip headers/body are visible.
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, body
}

func TestSecurityHeaders(t *testing.T) {
	_, ts, _, _ := newHardeningServer(t)

	for _, path := range []string{"/healthz", "/", "/api/me"} {
		res, _ := get(t, ts.URL+path, nil)
		h := res.Header
		if got := h.Get("Content-Security-Policy"); got != contentSecurityPolicy {
			t.Errorf("%s CSP = %q", path, got)
		}
		for _, directive := range []string{
			"default-src 'self'", "img-src 'self' data: blob:",
			"style-src 'self' 'unsafe-inline'",
			"script-src 'self' https://www.googletagmanager.com",
			"connect-src 'self' https://www.google-analytics.com https://*.google-analytics.com https://*.analytics.google.com https://www.googletagmanager.com",
			"frame-ancestors 'none'",
			"base-uri 'self'", "form-action 'self'", "object-src 'none'",
		} {
			if !strings.Contains(h.Get("Content-Security-Policy"), directive) {
				t.Errorf("%s CSP missing %q", path, directive)
			}
		}
		if got := h.Get("Permissions-Policy"); got != permissionsPolicy {
			t.Errorf("%s Permissions-Policy = %q", path, got)
		}
		if h.Get("Cross-Origin-Opener-Policy") != "same-origin" ||
			h.Get("Cross-Origin-Resource-Policy") != "same-origin" ||
			h.Get("Referrer-Policy") != "same-origin" ||
			h.Get("X-Content-Type-Options") != "nosniff" ||
			h.Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s missing baseline headers: %v", path, h)
		}
		if got := h.Get("Strict-Transport-Security"); got != "" {
			t.Errorf("%s HSTS over plain HTTP = %q, want absent", path, got)
		}
	}

	// API responses are noindex (robots.txt only allows rendering fetches).
	res, _ := get(t, ts.URL+"/api/me", nil)
	if got := res.Header.Get("X-Robots-Tag"); got != "noindex" {
		t.Errorf("/api/me X-Robots-Tag = %q, want noindex", got)
	}
	res, _ = get(t, ts.URL+"/", nil)
	if got := res.Header.Get("X-Robots-Tag"); got != "" {
		t.Errorf("/ X-Robots-Tag = %q, want absent", got)
	}
	// Guest session probe: 200 {"user":null}, never a 401 resource error.
	res, body := get(t, ts.URL+"/api/me", nil)
	if res.StatusCode != 200 || !strings.Contains(string(body), `"user":null`) {
		t.Errorf("guest /api/me = %d %s, want 200 {user:null}", res.StatusCode, body)
	}

	// HSTS appears only when the request is HTTPS (here via proxy header).
	res, _ = get(t, ts.URL+"/healthz", map[string]string{"X-Forwarded-Proto": "https"})
	if got := res.Header.Get("Strict-Transport-Security"); got != "max-age=31536000" {
		t.Errorf("HSTS via X-Forwarded-Proto https = %q", got)
	}
	res, _ = get(t, ts.URL+"/healthz", map[string]string{"X-Forwarded-Proto": "http"})
	if got := res.Header.Get("Strict-Transport-Security"); got != "" {
		t.Errorf("HSTS via X-Forwarded-Proto http = %q, want absent", got)
	}
}

func TestCSRFOriginCheckOnMutatingAPIRoutes(t *testing.T) {
	_, ts, _, _ := newHardeningServer(t)
	host := strings.TrimPrefix(ts.URL, "http://")

	do := func(method, path string, headers map[string]string) int {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}

	// Cross-origin mutations are rejected before auth (403, not 401),
	// on social, auth and money routes alike, for every mutating method.
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/posts"},
		{"PATCH", "/api/me"},
		{"PUT", "/api/me/freelancer"},
		{"DELETE", "/api/posts/1"},
		{"POST", "/api/auth/login"},
		{"POST", "/api/wallet/deposit"},
	} {
		if got := do(tc.method, tc.path, map[string]string{"Origin": "https://evil.example"}); got != http.StatusForbidden {
			t.Errorf("%s %s cross-origin Origin: %d, want 403", tc.method, tc.path, got)
		}
	}
	if got := do("POST", "/api/posts", map[string]string{"Referer": "https://evil.example/page"}); got != http.StatusForbidden {
		t.Errorf("cross-origin Referer: %d, want 403", got)
	}
	if got := do("POST", "/api/posts", map[string]string{"Origin": "null"}); got != http.StatusForbidden {
		t.Errorf("Origin null: %d, want 403", got)
	}
	if got := do("POST", "/api/posts", map[string]string{"Sec-Fetch-Site": "cross-site"}); got != http.StatusForbidden {
		t.Errorf("Sec-Fetch-Site cross-site: %d, want 403", got)
	}

	// Same-origin and no-Origin (non-browser / test) clients pass the
	// guard and reach auth, which answers 401 for these unauthenticated
	// calls. Safe methods are never blocked by the guard.
	if got := do("POST", "/api/posts", map[string]string{"Origin": "http://" + host}); got != http.StatusUnauthorized {
		t.Errorf("same-origin Origin: %d, want 401 (guard passed)", got)
	}
	if got := do("POST", "/api/posts", map[string]string{"Referer": "http://" + host + "/feed"}); got != http.StatusUnauthorized {
		t.Errorf("same-origin Referer: %d, want 401 (guard passed)", got)
	}
	if got := do("POST", "/api/posts", nil); got != http.StatusUnauthorized {
		t.Errorf("no Origin: %d, want 401 (guard passed)", got)
	}
	if got := do("GET", "/api/posts", map[string]string{"Origin": "https://evil.example"}); got != http.StatusUnauthorized {
		t.Errorf("cross-origin GET: %d, want 401 (guard passed)", got)
	}
}

func TestStaticAssetCachingAndGzip(t *testing.T) {
	_, ts, js, index := newHardeningServer(t)
	asset := ts.URL + "/assets/index-AbC123.js"

	// Identity response: immutable cache, ETag, Vary, no encoding.
	res, body := get(t, asset, nil)
	if res.StatusCode != 200 || string(body) != js {
		t.Fatalf("asset identity: %d, body match=%v", res.StatusCode, string(body) == js)
	}
	if got := res.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("asset Cache-Control = %q", got)
	}
	if got := res.Header.Get("Content-Encoding"); got != "" {
		t.Errorf("identity Content-Encoding = %q", got)
	}
	if got := res.Header.Get("Vary"); got != "Accept-Encoding" {
		t.Errorf("asset Vary = %q", got)
	}
	identityETag := res.Header.Get("ETag")
	if identityETag == "" {
		t.Fatal("asset missing ETag")
	}

	// Conditional request with the identity ETag -> 304, empty body.
	res, body = get(t, asset, map[string]string{"If-None-Match": identityETag})
	if res.StatusCode != http.StatusNotModified || len(body) != 0 {
		t.Errorf("identity If-None-Match: %d, %d bytes", res.StatusCode, len(body))
	}

	// Gzip response: encoding, distinct ETag, body round-trips.
	res, body = get(t, asset, map[string]string{"Accept-Encoding": "gzip"})
	if res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip Content-Encoding = %q", res.Header.Get("Content-Encoding"))
	}
	if got := res.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("gzip Cache-Control = %q", got)
	}
	gzipETag := res.Header.Get("ETag")
	if gzipETag == "" || gzipETag == identityETag || !strings.HasSuffix(gzipETag, `-gzip"`) {
		t.Errorf("gzip ETag = %q (identity %q)", gzipETag, identityETag)
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil || string(plain) != js {
		t.Fatalf("gunzipped body mismatch: err=%v match=%v", err, string(plain) == js)
	}
	if len(body) >= len(js) {
		t.Errorf("gzip body %d bytes not smaller than identity %d", len(body), len(js))
	}

	// Conditional gzip request -> 304; identity ETag must not match gzip.
	res, body = get(t, asset, map[string]string{
		"Accept-Encoding": "gzip", "If-None-Match": gzipETag,
	})
	if res.StatusCode != http.StatusNotModified || len(body) != 0 {
		t.Errorf("gzip If-None-Match: %d, %d bytes", res.StatusCode, len(body))
	}
	res, _ = get(t, asset, map[string]string{
		"Accept-Encoding": "gzip", "If-None-Match": identityETag,
	})
	if res.StatusCode != 200 {
		t.Errorf("identity ETag against gzip variant: %d, want 200", res.StatusCode)
	}
	// gzip;q=0 means no gzip.
	res, _ = get(t, asset, map[string]string{"Accept-Encoding": "gzip;q=0"})
	if res.Header.Get("Content-Encoding") != "" {
		t.Errorf("gzip;q=0 still gzipped")
	}

	// index.html: no-cache, gzipped when accepted, known SPA route
	// fallback same. Unknown routes are a real 404 (browser-audit
	// soft-404 fix), covered by TestUnknownRouteServesShellWith404.
	for _, path := range []string{"/", "/index.html", "/jobs"} {
		res, body = get(t, ts.URL+path, map[string]string{"Accept-Encoding": "gzip"})
		if res.StatusCode != 200 {
			t.Errorf("%s: %d", path, res.StatusCode)
			continue
		}
		if got := res.Header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s Cache-Control = %q, want no-cache", path, got)
		}
		if res.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("%s not gzipped", path)
		}
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		plain, _ := io.ReadAll(zr)
		// "/" and "/jobs" go through share-meta injection (OG tags),
		// so their bodies are index.html plus injected meta;
		// "/index.html" is exact.
		if path == "/" || path == "/jobs" {
			if !strings.Contains(string(plain), "og:title") {
				t.Errorf("%s body missing injected og:title", path)
			}
		} else if string(plain) != index {
			t.Errorf("%s body is not index.html", path)
		}
	}

	// Already-compressed images are never gzipped; unhashed files get a
	// short cache; missing assets 404 instead of SPA HTML.
	res, _ = get(t, ts.URL+"/assets/logo-AbC123.png", map[string]string{"Accept-Encoding": "gzip"})
	if res.Header.Get("Content-Encoding") != "" || res.Header.Get("Content-Type") != "image/png" {
		t.Errorf("png asset: encoding=%q type=%q", res.Header.Get("Content-Encoding"), res.Header.Get("Content-Type"))
	}
	res, _ = get(t, ts.URL+"/favicon.svg", nil)
	if got := res.Header.Get("Cache-Control"); got != "public, max-age=3600" {
		t.Errorf("favicon Cache-Control = %q", got)
	}
	res, _ = get(t, ts.URL+"/assets/missing-AbC123.js", nil)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("missing asset: %d, want 404", res.StatusCode)
	}
}

func TestUploadsServing(t *testing.T) {
	s, ts, _, _ := newHardeningServer(t)

	res, body := get(t, ts.URL+"/uploads/abc123.png", nil)
	if res.StatusCode != 200 || !bytes.HasPrefix(body, []byte("\x89PNG")) {
		t.Fatalf("upload image: %d", res.StatusCode)
	}
	if res.Header.Get("X-Robots-Tag") != "noindex" {
		t.Errorf("upload X-Robots-Tag = %q, want noindex (crawl for rendering, never index user media)", res.Header.Get("X-Robots-Tag"))
	}
	if res.Header.Get("Content-Type") != "image/png" ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" ||
		res.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		res.Header.Get("Cache-Control") != uploadCacheHeader {
		t.Errorf("upload headers: %v", res.Header)
	}
	if etag := res.Header.Get("ETag"); etag != "" {
		res, body = get(t, ts.URL+"/uploads/abc123.png", map[string]string{"If-None-Match": etag})
		if res.StatusCode != http.StatusNotModified || len(body) != 0 {
			t.Errorf("upload If-None-Match: %d, %d bytes", res.StatusCode, len(body))
		}
	} else {
		t.Error("upload missing ETag")
	}

	// No directory listing, no non-image types, no nested paths.
	for _, path := range []string{
		"/uploads/", "/uploads/evil.html", "/uploads/evil.svg",
		"/uploads/notes.txt", "/uploads/sub/nested.png",
		"/uploads/sub/", "/uploads/missing.png",
	} {
		res, body = get(t, ts.URL+path, nil)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", path, res.StatusCode)
		}
		if strings.Contains(string(body), "abc123.png") || strings.Contains(string(body), "alert(1)") {
			t.Errorf("GET %s leaked directory/file contents", path)
		}
	}

	// Traversal attempts, exercised directly against the handler so the
	// mux's path cleaning cannot mask a handler bug (encoded separators
	// arrive decoded in URL.Path in real requests too).
	for _, path := range []string{
		"/uploads/../circle.db",
		"/uploads/../../etc/passwd",
		"/uploads/%2e%2e/circle.db",
		"/uploads/..\\circle.db",
		"/uploads/.hidden.png",
		"/uploads/abc123.png/extra",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil)
		req.URL.Path = strings.ReplaceAll(path, "%2e", ".") // as decoded by net/http
		rec := httptest.NewRecorder()
		s.serveUpload(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("serveUpload %s: %d, want 404", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "SQLite") {
			t.Errorf("serveUpload %s leaked the database", path)
		}
	}
}

func TestGeneralMutationRateLimit(t *testing.T) {
	s, _, _, _ := newHardeningServer(t)
	mkReq := func(path string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "http://example.test"+path, nil)
		req.RemoteAddr = "203.0.113.7:12345"
		return req
	}
	// Auth mutations hit their stricter ceiling first.
	for i := 0; i < authMutationLimit; i++ {
		if !s.allowAPIMutation(mkReq("/api/auth/login")) {
			t.Fatalf("auth mutation %d blocked early", i)
		}
	}
	if s.allowAPIMutation(mkReq("/api/auth/login")) {
		t.Fatal("auth mutation over limit allowed")
	}
	// A different IP is unaffected; general mutations have their own,
	// higher ceiling.
	other := mkReq("/api/auth/login")
	other.RemoteAddr = "203.0.113.8:12345"
	if !s.allowAPIMutation(other) {
		t.Fatal("different IP blocked by another IP's limit")
	}
	for i := authMutationLimit; i < apiMutationLimit; i++ {
		if !s.allowAPIMutation(mkReq("/api/posts")) {
			t.Fatalf("general mutation %d blocked early", i)
		}
	}
	if s.allowAPIMutation(mkReq("/api/posts")) {
		t.Fatal("general mutation over limit allowed")
	}
}

func TestHardeningIndexesExist(t *testing.T) {
	s, _, _, _ := newHardeningServer(t)
	want := []string{
		"idx_posts_author", "idx_posts_group", "idx_posts_created",
		"idx_comments_post", "idx_notifications_user_read",
		"idx_messages_from_to", "idx_messages_to_from",
		"idx_follows_followee", "idx_likes_user", "idx_reactions_user",
		"idx_contracts_client", "idx_contracts_freelancer", "idx_contracts_status",
		"idx_jobs_status_featured", "idx_services_status_featured",
		"idx_ledger_entries_account", "idx_ledger_entries_account_created",
		"idx_sessions_user",
	}
	for _, name := range want {
		var count int
		err := s.db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&count)
		if err != nil || count != 1 {
			t.Errorf("index %s: count=%d err=%v", name, count, err)
		}
	}
	// Migrations are idempotent: running them again must not error
	// (existing production DBs upgrade in place).
	if err := s.migrate(); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}
