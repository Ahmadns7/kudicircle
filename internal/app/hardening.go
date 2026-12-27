package app

// Security + performance hardening: response headers, CSRF/Origin checks on
// every mutating API route, a general mutation rate limit, static-asset
// caching/gzip, safe public-upload serving, and additive DB indexes.
//
// Nothing here changes money or auth rules: the money routes keep their own
// origin check + per-user limiter + idempotency (money.go), and auth keeps
// its per-route limiters and login lockout (auth.go). This layer only adds
// defence in depth in front of them.

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// contentSecurityPolicy is deliberately strict: the built frontend loads
// only same-origin scripts/styles (no inline <script> in index.html), so
// script-src needs no 'unsafe-inline'. style-src keeps 'unsafe-inline'
// because React style={{...}} props render as inline style attributes.
// img-src allows data: for the CAPTCHA SVG data URI and blob: for any
// object-URL previews; uploaded/delivery images are same-origin.
// Trade-off: user-supplied external image URLs (e.g. a portfolio image_url
// pointing at another host) will be blocked by img-src.
// The only third-party origins allowed are Google Analytics 4
// (G-DMEPMC1033): gtag.js from googletagmanager.com, beacons to
// google-analytics.com / analytics.google.com, and the img pixel
// fallback. GA init lives in web/public/analytics-ga.js (external,
// same-origin) so no inline script is needed.
const contentSecurityPolicy = "default-src 'self'; " +
	"img-src 'self' data: blob: https://www.google-analytics.com https://*.google-analytics.com https://www.googletagmanager.com; " +
	"style-src 'self' 'unsafe-inline'; " +
	"script-src 'self' https://www.googletagmanager.com; " +
	"connect-src 'self' https://www.google-analytics.com https://*.google-analytics.com https://*.analytics.google.com https://www.googletagmanager.com; " +
	"font-src 'self' data:; media-src 'self' blob:; worker-src 'self' blob:; " +
	"manifest-src 'self'; frame-src 'none'; " +
	"frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"

// Only features Chrome recognises: bluetooth/browsing-topics/interest-cohort
// are unrecognized and logged console warnings (Search Console, 27 Dec 2026).
const permissionsPolicy = "camera=(), microphone=(), geolocation=(), payment=(), " +
	"usb=(), serial=(), hid=(), midi=(), display-capture=()"

// requestIsHTTPS reports whether this request arrived over HTTPS, directly
// or via a TLS-terminating proxy/tunnel that sets X-Forwarded-Proto. Used
// only for HSTS: a spoofed header merely adds HSTS to the caller's own
// response, so honouring it unconditionally is safe (same reasoning as
// isSecureRequest for the cookie Secure flag). Unlike isSecureRequest it
// ignores SECURE_COOKIES, so HSTS is never sent over plain HTTP.
func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("X-Forwarded-Proto"), ",", 2)[0]))
	return proto == "https"
}

// securityHeaders sets the baseline response headers on every response,
// including API JSON, static files, uploads and error responses. Handlers
// that need a different CSP (public uploads, private delivery files)
// override Content-Security-Policy with their own sandbox policy.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("Permissions-Policy", permissionsPolicy)
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Permitted-Cross-Domain-Policies", "none")
		if strings.HasPrefix(r.URL.Path, "/uploads/") {
			// robots.txt allows crawling public uploads so Googlebot
			// can render pages embedding them; noindex keeps user
			// media itself out of image/web search (friends/only-me
			// post images share this public folder; truly private
			// files live in private_uploads/ and are auth-served).
			h.Set("X-Robots-Tag", "noindex")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			// API responses carry per-user (authenticated) data and
			// must never be stored by shared/browser caches. Handlers
			// with a deliberate public policy (the landing payload)
			// override this with their own Cache-Control.
			h.Set("Cache-Control", "private, no-store")
			// robots.txt allows the public landing/testimonials and
			// guest /api/me fetches so Googlebot can render the page;
			// noindex keeps every API response out of the index itself.
			h.Set("X-Robots-Tag", "noindex")
		}
		if requestIsHTTPS(r) {
			// No includeSubDomains/preload: this may be served from a
			// tunnel/shared hostname whose subdomains we do not control.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// --- CSRF / origin check + general rate limit for mutating API routes ---

const (
	// Per-IP ceilings for mutating /api requests. Auth routes already have
	// much stricter per-route limits (signup/forgot/reset/captcha) plus
	// login lockout, and money routes have a per-user limiter; these are
	// flood ceilings, set high enough for shared-NAT users and the SPA's
	// normal mutation rate.
	apiMutationLimit  = 600 // per minute per IP, all mutating /api routes
	authMutationLimit = 120 // per minute per IP, mutating /api/auth routes
	// Read ceiling: generous for the SPA's polling (and shared NAT),
	// stops scripted scraping loops. Per-user content limits and the
	// feed/landing caches (perf.go/abuse.go) do the finer work.
	apiGetLimit = 3000 // per minute per IP, GET /api routes
	// Blanket request-body ceiling for mutating /api routes. The largest
	// legitimate body is a contract delivery (16MB cap in the handler);
	// JSON bodies are capped at 1MB by readJSON and image uploads at 6MB
	// by saveUpload, both of which still apply inside this ceiling.
	apiMaxBodyBytes = 17 << 20
)

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	}
	return false
}

// allowAPIMutation applies the general per-IP mutation ceilings, reusing
// the in-memory limiter from auth.go.
func (s *Server) allowAPIMutation(r *http.Request) bool {
	ip := s.clientIP(r)
	if strings.HasPrefix(r.URL.Path, "/api/auth/") &&
		!s.rateLimitAuth("api-auth:"+ip, authMutationLimit, time.Minute) {
		return false
	}
	return s.rateLimitAuth("api-mut:"+ip, apiMutationLimit, time.Minute)
}

// originExemptMachineRoute reports whether a mutating /api route is a
// machine/capability endpoint with its own non-cookie authentication,
// exempt from the strict Origin/Referer requirement (KC-02). Each
// handler still enforces its own auth; exemption only skips the
// browser-origin rule, which these callers cannot satisfy:
//   - POST /api/telegram/webhook — X-Telegram-Bot-Api-Secret-Token
//     header, constant-time compared (telegram.go).
//   - POST /api/cron/email-digests — X-Cron-Secret header (404 when
//     DIGEST_CRON_SECRET is unset) (engage.go).
//   - POST /api/email-digest/unsubscribe — HMAC capability token in
//     query/form; mail providers' one-click unsubscribe POSTs carry
//     no Origin and may carry the session cookie (engage.go).
//   - POST /api/telegram/miniapp/auth — Telegram initData HMAC; the
//     handler itself still rejects a present cross-origin Origin
//     (telegram2.go). A forged request cannot mint a session without
//     a validly signed initData payload.
//
// POST /webhooks/paystack needs no entry: it is outside /api/ and is
// authenticated by HMAC-SHA512 signature (paystack.go). The OAuth
// callback is a GET. No bearer-token API auth exists — the session
// cookie is the only ambient credential, which is exactly what the
// strict rule below protects.
func originExemptMachineRoute(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/api/telegram/webhook", "/api/cron/email-digests",
		"/api/email-digest/unsubscribe", "/api/telegram/miniapp/auth":
		return true
	}
	return false
}

// hasSessionCookie reports whether the request carries a non-empty
// session cookie. apiGuard runs before auth, so this is presence only
// (validity is requireAuth's job); a forged/expired cookie value still
// triggers the strict origin rule, which is the safe direction.
func hasSessionCookie(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	return err == nil && strings.TrimSpace(c.Value) != ""
}

// apiGuard runs in front of the mux. For every mutating /api request it
// rejects cross-origin browser requests (Origin/Referer host mismatch,
// malformed Origin/Referer, or Sec-Fetch-Site: cross-site), applies the
// general rate limit, and caps the request body.
//
// KC-02: a mutating /api request carrying the session cookie must
// present a well-formed same-host Origin or Referer — neither header
// is rejected (403). Browsers always send Origin on mutating
// fetch/form requests (the SPA's same-origin fetch included), so this
// only blocks non-browser cookie replay and origin-stripping CSRF
// shapes; the SameSite=Lax cookie remains a second layer.
//
// Mutating requests WITHOUT the session cookie keep the legacy rule
// (present-but-cross-origin/malformed rejected, absent allowed):
// login/signup/forgot/reset/passkey-login/analytics carry no ambient
// authority to ride, and rejecting origin-less calls would break
// legitimate non-browser clients of those public endpoints. Residual
// login-CSRF risk is bounded by captcha, login lockout/rate limits,
// and the SameSite session cookie issued on success. Machine routes
// with their own auth are exempt via originExemptMachineRoute.
// Safe methods and non-API paths pass through.
func (s *Server) apiGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Admin/master surfaces get much tighter per-IP ceilings than
		// the general API (scraping/enumeration defence in depth;
		// master routes also have per-user limits in requireStaff).
		if strings.HasPrefix(r.URL.Path, "/api/admin/") || strings.HasPrefix(r.URL.Path, "/api/master/") {
			limit, class := 600, "admin-get"
			if isMutatingMethod(r.Method) {
				limit, class = 180, "admin-write"
			}
			if !s.rateLimitAuth(class+":"+s.clientIP(r), limit, time.Minute) {
				failTooMany(w, 60, "too many requests, slow down")
				return
			}
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/") &&
			!s.rateLimitAuth("api-get:"+s.clientIP(r), apiGetLimit, time.Minute) {
			failTooMany(w, 60, "too many requests, slow down")
			return
		}
		if isMutatingMethod(r.Method) && strings.HasPrefix(r.URL.Path, "/api/") {
			originOK := checkOrigin(r)
			if hasSessionCookie(r) && !originExemptMachineRoute(r.Method, r.URL.Path) {
				originOK = checkOriginStrict(r)
			}
			if !originOK || strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
				fail(w, http.StatusForbidden, "cross-origin request blocked")
				return
			}
			if !s.allowAPIMutation(r) {
				failTooMany(w, 60, "too many requests, slow down")
				return
			}
			if r.Body != nil {
				// Media routes carry their own tighter per-kind caps in
				// the handler; the blanket ceiling must not undercut
				// them (it silently broke >17MB showcase videos).
				limit := int64(apiMaxBodyBytes)
				switch {
				case r.URL.Path == "/api/upload/video":
					limit = maxVideoBytes + maxVideoPosterByte + (1 << 20)
				case strings.HasPrefix(r.URL.Path, "/api/messages/") &&
					strings.HasSuffix(r.URL.Path, "/media"):
					limit = dmBodyMaxBytes
				}
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
		}
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		// A successful write invalidates the landing/feed response
		// caches (perf.go) so no read serves pre-write data.
		if isMutatingMethod(r.Method) && strings.HasPrefix(r.URL.Path, "/api/") &&
			rec.status != 0 && rec.status < 400 {
			s.invalidateResponseCaches()
		}
		// Flush Web Push queued by notifications created in this request
		// (notifyTx rows commit with their handler transaction).
		if isMutatingMethod(r.Method) && strings.HasPrefix(r.URL.Path, "/api/") {
			go s.dispatchPushQueue()
			go s.dispatchTelegramQueue()
		}
	})
}

// --- static assets: caching, gzip, conditional requests ---

var staticContentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json",
	".webmanifest": "application/manifest+json",
	".svg":         "image/svg+xml",
	".txt":         "text/plain; charset=utf-8",
	".xml":         "application/xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".gif":         "image/gif",
	".webp":        "image/webp",
	".ico":         "image/x-icon",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
}

// compressibleExts are text formats worth gzipping. Already-compressed
// images/fonts (png/jpg/gif/webp/woff2) are deliberately excluded.
var compressibleExts = map[string]bool{
	".html": true, ".js": true, ".mjs": true, ".css": true,
	".json": true, ".svg": true, ".txt": true, ".xml": true,
}

const (
	gzipMinBytes   = 256     // below this, gzip framing eats the saving
	gzipMaxBytes   = 8 << 20 // larger files are served identity via ServeContent
	gzipCacheMax   = 4 << 20 // only cache compressed bodies up to this size
	gzipCacheItems = 64      // hard cap on cached entries (small VM)
)

// safeJoin joins rel onto root and verifies the result stays inside root,
// resolving symlinks when the target exists. Returns false on any escape.
func safeJoin(root, rel string) (string, bool) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	full := filepath.Join(rootAbs, rel)
	if full != rootAbs && !strings.HasPrefix(full, rootAbs+string(os.PathSeparator)) {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(full); err == nil {
		rootResolved, err := filepath.EvalSymlinks(rootAbs)
		if err != nil {
			return "", false
		}
		if resolved != rootResolved &&
			!strings.HasPrefix(resolved, rootResolved+string(os.PathSeparator)) {
			return "", false
		}
		return resolved, true
	}
	return full, true
}

var spaRouteRe = regexp.MustCompile(`^/(login|signup|jobs|people|freelancers|services|escrow-game)/?$|^/settings/profile/?$|^/@[A-Za-z0-9_]+/?$|^/profile/[A-Za-z0-9_]+/?$`)

// isKnownSPARoute reports whether path is a real client-side route.
// Everything else extensionless is a genuine 404 (the SPA renders its
// NotFound view, but with a real 404 status — no soft-404 for crawlers).
func isKnownSPARoute(path string) bool {
	return path == "/" || spaRouteRe.MatchString(path)
}

// static serves the built frontend. Real files are served with cache
// headers; known SPA routes fall back to index.html with 200; unknown
// extensionless paths serve the same shell (so the SPA can render its
// 404 view) but with a real 404 status; missing asset-like paths
// (under /assets/ or with an extension) 404 as JSON instead of
// returning HTML that nosniff would block anyway.
func (s *Server) static() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			fail(w, http.StatusNotFound, "not found")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			fail(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		// Source maps are never served: they would hand out the
		// original frontend source. Refuse even if a build left one
		// in the web directory.
		if strings.HasSuffix(strings.ToLower(r.URL.Path), ".map") {
			fail(w, http.StatusNotFound, "not found")
			return
		}
		// Clean("/../x") == "/x", so rel can never contain ".." segments;
		// safeJoin double-checks containment including symlinks.
		rel := strings.TrimPrefix(filepath.Clean("/"+r.URL.Path), "/")
		if rel == "." {
			rel = ""
		}
		if rel != "" {
			if full, ok := safeJoin(s.webDir, rel); ok {
				if info, err := os.Stat(full); err == nil && !info.IsDir() {
					s.serveStaticFile(w, r, full, info)
					return
				}
			}
			if strings.HasPrefix(r.URL.Path, "/assets/") || filepath.Ext(rel) != "" {
				fail(w, http.StatusNotFound, "not found")
				return
			}
		}
		index := filepath.Join(s.webDir, "index.html")
		info, err := os.Stat(index)
		if err != nil || info.IsDir() {
			fail(w, http.StatusNotFound, "not found")
			return
		}
		if isKnownSPARoute(r.URL.Path) {
			s.serveStaticFile(w, r, index, info)
			return
		}
		s.serveIndex404(w, r, index)
	})
}

// serveIndex404 serves the SPA shell with a real 404 status for
// unknown routes: browsers render the in-app NotFound view, crawlers
// and link checkers see an honest 404 (no soft-404). Never cached as
// a success and marked noindex.
func (s *Server) serveIndex404(w http.ResponseWriter, r *http.Request, index string) {
	body, err := os.ReadFile(index)
	if err != nil {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// staticCacheControl: Vite emits content-hashed files under /assets/, so
// they can be cached forever; index.html must revalidate so new deploys
// are picked up; anything else (favicon etc.) gets a short cache.
func staticCacheControl(urlPath, name string) string {
	switch {
	case strings.HasPrefix(urlPath, "/assets/"):
		return "public, max-age=31536000, immutable"
	case name == "theme-init.js" || name == "analytics-ga.js":
		// Unhashed synchronous head scripts: serve from cache
		// instantly (pre-paint theme), refresh in background.
		return "public, max-age=3600, stale-while-revalidate=86400"
	case name == "index.html" || name == "sw.js" || name == "manifest.webmanifest":
		// sw.js/manifest must revalidate so PWA updates land promptly.
		return "no-cache"
	default:
		return "public, max-age=3600"
	}
}

func acceptsGzip(r *http.Request) bool {
	star := false
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		token, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		for _, p := range strings.Split(params, ";") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(p), "q="); ok {
				if parsed, err := strconv.ParseFloat(v, 64); err == nil {
					q = parsed
				}
			}
		}
		switch strings.ToLower(strings.TrimSpace(token)) {
		case "gzip":
			return q > 0 // explicit gzip entry wins over *
		case "*":
			star = q > 0
		}
	}
	return star
}

func ifNoneMatch(r *http.Request, etag string) bool {
	for _, part := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		candidate := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "W/"))
		if candidate == "*" || candidate == etag {
			return true
		}
	}
	return false
}

func notModifiedSince(r *http.Request, mod time.Time) bool {
	if r.Header.Get("If-None-Match") != "" {
		return false // If-None-Match takes precedence (RFC 9110 §13.2.2)
	}
	since, err := http.ParseTime(r.Header.Get("If-Modified-Since"))
	return err == nil && !mod.Truncate(time.Second).After(since)
}

// gzippedFile returns the gzip-compressed contents of a static file,
// caching small results (hashed assets are immutable, and the cache key
// includes size+mtime so a replaced file is never served stale).
func (s *Server) gzippedFile(full string, info os.FileInfo) ([]byte, error) {
	key := fmt.Sprintf("%s|%d|%d", full, info.Size(), info.ModTime().UnixNano())
	s.gzipMu.Lock()
	if body, ok := s.gzipCache[key]; ok {
		s.gzipMu.Unlock()
		return body, nil
	}
	s.gzipMu.Unlock()

	raw, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gw.Write(raw); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	body := buf.Bytes()

	if len(body) <= gzipCacheMax {
		s.gzipMu.Lock()
		if s.gzipCache == nil || len(s.gzipCache) >= gzipCacheItems {
			s.gzipCache = map[string][]byte{}
		}
		s.gzipCache[key] = body
		s.gzipMu.Unlock()
	}
	return body, nil
}

func (s *Server) serveStaticFile(w http.ResponseWriter, r *http.Request, full string, info os.FileInfo) {
	ext := strings.ToLower(filepath.Ext(info.Name()))
	contentType, ok := staticContentTypes[ext]
	if !ok {
		contentType = "application/octet-stream"
	}
	etag := fmt.Sprintf(`"%x-%x"`, info.Size(), info.ModTime().UnixNano())
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", staticCacheControl(r.URL.Path, info.Name()))
	if compressibleExts[ext] {
		h.Set("Vary", "Accept-Encoding")
	}

	// Gzip variant: text assets only, no Range requests (ServeContent
	// handles those against the identity representation).
	if compressibleExts[ext] && info.Size() >= gzipMinBytes && info.Size() <= gzipMaxBytes &&
		r.Header.Get("Range") == "" && acceptsGzip(r) {
		if body, err := s.gzippedFile(full, info); err == nil {
			gzipETag := strings.TrimSuffix(etag, `"`) + `-gzip"`
			h.Set("ETag", gzipETag)
			h.Set("Content-Encoding", "gzip")
			if ifNoneMatch(r, gzipETag) || notModifiedSince(r, info.ModTime()) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			h.Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(body)
			}
			return
		}
		// Compression failed (file vanished mid-request etc.): fall
		// through to the identity path, which will surface the error.
	}

	// Identity variant: ServeContent handles If-None-Match (against the
	// ETag set here), If-Modified-Since, Range and HEAD.
	h.Set("ETag", etag)
	f, err := os.Open(full)
	if err != nil {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// --- public uploads ---

// uploadContentTypes is the allowlist for /uploads/: exactly the image
// types saveUpload can produce. SVG/HTML/etc. are never served from the
// uploads directory, so a stray or planted file cannot become stored XSS.
var uploadContentTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
	".mp4":  "video/mp4",
	".webm": "video/webm",
}

func validUploadName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// serveUpload replaces http.FileServer for /uploads/: single-segment image
// filenames only, no directory listing, no traversal (including encoded
// separators, which arrive decoded in URL.Path), nosniff + CSP sandbox so
// even a polyglot image cannot execute as a document, and cache headers
// (upload names are random and content never changes under a name).
func (s *Server) serveUpload(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/uploads/")
	contentType, ok := uploadContentTypes[strings.ToLower(filepath.Ext(name))]
	if !ok || !validUploadName(name) || filepath.Base(name) != name ||
		strings.ContainsAny(name, `/\`) {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	full, ok := safeJoin(filepath.Join(s.dataDir, "uploads"), name)
	if !ok {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	// Responsive variant (?w=320 etc., perf.go). Falls through to the
	// original for GIF/WebP/video or when the source is already small.
	if s.serveThumb(w, r, name, full, info) {
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// Random upload names never change content: cache forever.
	h.Set("Cache-Control", uploadCacheHeader)
	h.Set("Content-Disposition", `inline; filename="`+name+`"`)
	h.Set("ETag", fmt.Sprintf(`"%x-%x"`, info.Size(), info.ModTime().UnixNano()))
	f, err := os.Open(full)
	if err != nil {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// --- additive indexes ---

// migrateIndexes adds indexes for the common query shapes. Additive only
// (CREATE INDEX IF NOT EXISTS); existing indexes from the freelance/market/
// auth migrations (contracts client/freelancer, services/jobs status,
// ledger account, milestones, offers, ...) are left as they are. Runs last
// in migrate(), after every table/column exists.
func (s *Server) migrateIndexes() error {
	_, err := s.db.Exec(`
CREATE INDEX IF NOT EXISTS idx_posts_author ON posts(author_id,id);
CREATE INDEX IF NOT EXISTS idx_posts_group ON posts(group_id,id);
CREATE INDEX IF NOT EXISTS idx_posts_created ON posts(created_at,id);
CREATE INDEX IF NOT EXISTS idx_posts_shared ON posts(shared_post_id);
CREATE INDEX IF NOT EXISTS idx_comments_post ON comments(post_id,id);
CREATE INDEX IF NOT EXISTS idx_comments_author ON comments(author_id,id);
CREATE INDEX IF NOT EXISTS idx_likes_user ON likes(user_id,post_id);
CREATE INDEX IF NOT EXISTS idx_saved_posts_user ON saved_posts(user_id,post_id);
CREATE INDEX IF NOT EXISTS idx_reactions_user ON reactions(user_id,post_id);
CREATE INDEX IF NOT EXISTS idx_notifications_user_read ON notifications(user_id,is_read,id);
CREATE INDEX IF NOT EXISTS idx_messages_from_to ON messages(from_id,to_id,id);
CREATE INDEX IF NOT EXISTS idx_messages_to_from ON messages(to_id,from_id,id);
CREATE INDEX IF NOT EXISTS idx_follows_followee ON follows(followee_id,follower_id);
CREATE INDEX IF NOT EXISTS idx_friendships_addressee ON friendships(addressee_id,status,requester_id);
CREATE INDEX IF NOT EXISTS idx_group_members_user ON group_members(user_id,group_id);
CREATE INDEX IF NOT EXISTS idx_wall_comments_profile ON wall_comments(profile_id,id);
CREATE INDEX IF NOT EXISTS idx_stories_expires ON stories(expires_at,id);
CREATE INDEX IF NOT EXISTS idx_stories_author ON stories(author_id,expires_at);
CREATE INDEX IF NOT EXISTS idx_story_views_user ON story_views(user_id,story_id);
CREATE INDEX IF NOT EXISTS idx_events_starts ON events(starts_at,id);
CREATE INDEX IF NOT EXISTS idx_event_rsvps_user ON event_rsvps(user_id,event_id);
CREATE INDEX IF NOT EXISTS idx_listings_seller ON listings(seller_id,id);
CREATE INDEX IF NOT EXISTS idx_listings_category_sold ON listings(category,sold,id);
CREATE INDEX IF NOT EXISTS idx_poll_options_post ON poll_options(post_id,sort,id);
CREATE INDEX IF NOT EXISTS idx_poll_votes_option ON poll_votes(option_id);
CREATE INDEX IF NOT EXISTS idx_shouts_author ON shouts(author_id,id);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_users_banned_name ON users(is_banned,name);
CREATE INDEX IF NOT EXISTS idx_auth_tokens_expires ON auth_tokens(expires_at);
CREATE INDEX IF NOT EXISTS idx_captchas_expires ON captchas(expires_at);
CREATE INDEX IF NOT EXISTS idx_login_attempts_ip ON login_attempts(ip,created_at);
CREATE INDEX IF NOT EXISTS idx_login_attempts_created ON login_attempts(created_at);
CREATE INDEX IF NOT EXISTS idx_services_freelancer ON services(freelancer_id,status,id);
CREATE INDEX IF NOT EXISTS idx_jobs_client ON jobs(client_id,status,id);
CREATE INDEX IF NOT EXISTS idx_proposals_job_status ON proposals(job_id,status,id);
CREATE INDEX IF NOT EXISTS idx_proposals_freelancer ON proposals(freelancer_id,status,id);
CREATE INDEX IF NOT EXISTS idx_contracts_status ON contracts(status,updated_at,id);
CREATE INDEX IF NOT EXISTS idx_contracts_service ON contracts(service_id);
CREATE INDEX IF NOT EXISTS idx_contracts_job ON contracts(job_id);
CREATE INDEX IF NOT EXISTS idx_portfolio_items_user ON portfolio_items(user_id,sort,id);
CREATE INDEX IF NOT EXISTS idx_service_images_service ON service_images(service_id,sort);
CREATE INDEX IF NOT EXISTS idx_contract_deliveries_contract ON contract_deliveries(contract_id,id);
CREATE INDEX IF NOT EXISTS idx_delivery_files_contract ON delivery_files(contract_id,id);
CREATE INDEX IF NOT EXISTS idx_delivery_files_delivery ON delivery_files(delivery_id,id);
CREATE INDEX IF NOT EXISTS idx_contract_statements_contract ON contract_statements(contract_id,id);
CREATE INDEX IF NOT EXISTS idx_cashouts_status ON cashout_requests(status,created_at,id);
CREATE INDEX IF NOT EXISTS idx_ledger_tx_contract ON ledger_transactions(contract_id,id);
CREATE INDEX IF NOT EXISTS idx_ledger_tx_created ON ledger_transactions(created_at,id);
CREATE INDEX IF NOT EXISTS idx_ledger_entries_account_created ON ledger_entries(account_id,created_at,id);
CREATE INDEX IF NOT EXISTS idx_service_packages_service ON service_packages(service_id,sort,id);
CREATE INDEX IF NOT EXISTS idx_service_addons_service ON service_addons(service_id,id);
CREATE INDEX IF NOT EXISTS idx_service_faqs_service ON service_faqs(service_id,sort,id);
CREATE INDEX IF NOT EXISTS idx_contests_status ON contests(status,id);
CREATE INDEX IF NOT EXISTS idx_contests_client ON contests(client_id,status,id);
CREATE INDEX IF NOT EXISTS idx_contest_entries_contest ON contest_entries(contest_id,status,id);
CREATE INDEX IF NOT EXISTS idx_contest_entries_freelancer ON contest_entries(freelancer_id,id);
CREATE INDEX IF NOT EXISTS idx_favorite_freelancers_freelancer ON favorite_freelancers(freelancer_id,user_id);
CREATE INDEX IF NOT EXISTS idx_job_invites_freelancer ON job_invites(freelancer_id,status,id);
CREATE INDEX IF NOT EXISTS idx_saved_searches_user ON saved_searches(user_id,id);
CREATE INDEX IF NOT EXISTS idx_offers_client ON custom_offers(client_id,status,id);
CREATE INDEX IF NOT EXISTS idx_offers_freelancer ON custom_offers(freelancer_id,status,id);
CREATE INDEX IF NOT EXISTS idx_freelancer_profiles_availability ON freelancer_profiles(availability,updated_at);
`)
	return err
}
