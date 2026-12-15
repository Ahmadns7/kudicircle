package app

// Abuse batch (2026-12-15), items 10 + 14:
//
//  10. Rate-limit tuning + abuse signals + login anomaly alerts.
//      - Per-user content-creation limits (posts/comments/messages/jobs/
//        shouts/wall/stories) on top of the existing per-IP mutation
//        ceiling (hardening.go), auth limiters and money limiter.
//        Exceeding one returns 429 + Retry-After and records an
//        admin-visible abuse signal (abuse_events + an abuse_flags row
//        via the existing flagAbuseTx, so it shows in the admin queue).
//      - Duplicate-content burst detection (same normalized text many
//        times in 10 minutes) — blocked + flagged.
//      - Login anomalies beyond the existing new-device/IP alert
//        (engage.go): success after a failure burst, many distinct IPs
//        in 24h, several distinct IPs within an hour. Anomalies are
//        recorded as security events, flagged for admins, and the user
//        is notified in-app for the failure-burst case.
//      - GET /api/admin/abuse-signals aggregates flags/events/login
//        failures for admins (IPs masked).
//  14. Image hash blocklist + spam link filter.
//      - image_hash_blocklist: admin-managed SHA-256 and/or perceptual
//        dHash (64-bit, Hamming distance ≤6) entries. Checked on every
//        public image upload (original bytes, processed bytes, and
//        dHash of the decoded image) and on private delivery images.
//        WebP has no stdlib decoder, so WebP is SHA-256 only.
//      - Spam link filter on posts/comments/messages/jobs (plus wall,
//        shouts, stories, shares, post edits): admin-managed blocked
//        domains (seeded with URL shorteners, admin can deactivate),
//        link-flood caps that tighten for brand-new accounts, per-host
//        repeat-link limits, and simple obfuscation normalization
//        (hxxp, [.]/(.)/" dot ", zero-width characters). Admins bypass.
//        Blocks record abuse signals; the user sees a generic message.
//
// Migrations are additive only (new tables + indexes). Money stays
// test-mode; nothing here touches payment paths.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/bits"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// --- migration (additive, idempotent) ---

func (s *Server) migrateAbuse() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS abuse_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL DEFAULT 0,
  kind TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  ip_hash TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_abuse_events_kind_time ON abuse_events(kind,created_at);
CREATE INDEX IF NOT EXISTS idx_abuse_events_user_time ON abuse_events(user_id,created_at);
CREATE TABLE IF NOT EXISTS image_hash_blocklist(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  sha256 TEXT NOT NULL DEFAULT '',
  phash TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1,
  created_by INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_image_blocklist_sha ON image_hash_blocklist(sha256) WHERE sha256<>'';
CREATE INDEX IF NOT EXISTS idx_image_blocklist_active ON image_hash_blocklist(active,id);
CREATE TABLE IF NOT EXISTS spam_domains(
  domain TEXT PRIMARY KEY,
  reason TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1,
  created_by INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);`); err != nil {
		return err
	}
	// Seed URL shorteners (they hide the real destination, the classic
	// spam/scam vector). INSERT OR IGNORE: an admin deactivation
	// (active=0) is never resurrected by a later migration run.
	for _, d := range builtinSpamDomains {
		_, _ = s.db.Exec(`INSERT OR IGNORE INTO spam_domains(domain,reason) VALUES(?,?)`,
			d, "url shortener (built-in seed)")
	}
	return nil
}

var builtinSpamDomains = []string{
	"bit.ly", "tinyurl.com", "cutt.ly", "rb.gy", "shorturl.at", "is.gd",
	"v.gd", "ow.ly", "buff.ly", "rebrand.ly", "bl.ink", "short.io",
	"s.id", "lnkd.in", "trib.al", "clck.ru", "qr.ae", "adf.ly",
	"shorte.st", "bc.vc", "x.co", "yourls.org", "v.ht", "u.to",
}

func (s *Server) registerAbuseRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/abuse-signals", s.requireAuth(s.adminAbuseSignals))
	mux.HandleFunc("GET /api/admin/image-blocklist", s.requireAuth(s.adminListImageBlocklist))
	mux.HandleFunc("POST /api/admin/image-blocklist", s.requireAuth(s.adminAddImageBlocklist))
	mux.HandleFunc("DELETE /api/admin/image-blocklist/{id}", s.requireAuth(s.adminRemoveImageBlocklist))
	mux.HandleFunc("GET /api/admin/spam-domains", s.requireAuth(s.adminListSpamDomains))
	mux.HandleFunc("POST /api/admin/spam-domains", s.requireAuth(s.adminAddSpamDomain))
	mux.HandleFunc("DELETE /api/admin/spam-domains/{domain}", s.requireAuth(s.adminRemoveSpamDomain))
}

// --- abuse signals ---

// recordAbuseEvent stores one admin-visible signal and (when a user is
// known) raises/keeps an open abuse_flags row for the admin queue.
// detail must never contain the blocked content itself beyond a host or
// a short reason — signals are for triage, not a content store.
func (s *Server) recordAbuseEvent(r *http.Request, userID int64, kind, detail string) {
	if len(detail) > 300 {
		detail = detail[:300]
	}
	ipHash := ""
	if r != nil {
		ipHash = signalHash("ip", s.clientIP(r))
	}
	_, _ = s.db.Exec(`INSERT INTO abuse_events(user_id,kind,detail,ip_hash) VALUES(?,?,?,?)`,
		userID, kind, detail, ipHash)
	if userID != 0 {
		flagAbuseTx(s.db, userID, kind, detail)
	}
}

func failTooMany(w http.ResponseWriter, retryAfterSeconds int, msg string) {
	if retryAfterSeconds > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds))
	}
	fail(w, http.StatusTooManyRequests, msg)
}

// --- item 10a: per-user content-creation limits ---

// Generous for humans (a busy legitimate user never hits these), tight
// enough to stop scripted flooding long before the per-IP ceiling.
// Windows are sliding, in-memory (single-instance deployment, same as
// the auth/money limiters).
var contentLimits = map[string]struct {
	limit  int
	window time.Duration
}{
	"post":    {30, 10 * time.Minute},
	"comment": {60, 10 * time.Minute},
	"message": {120, 10 * time.Minute},
	"job":     {20, time.Hour},
	"shout":   {30, 10 * time.Minute},
	"wall":    {30, 10 * time.Minute},
	"story":   {30, 10 * time.Minute},
}

// checkContentRate enforces the per-user limit for one content kind.
// Returns false after writing a 429 (with Retry-After) and recording an
// abuse signal. Admins are exempt (moderation/testing bursts).
func (s *Server) checkContentRate(w http.ResponseWriter, r *http.Request, user *User, kind string) bool {
	if user.IsAdmin {
		return true
	}
	lim, ok := contentLimits[kind]
	if !ok {
		return true
	}
	if s.rateLimitAuth(fmt.Sprintf("content:%s:%d", kind, user.ID), lim.limit, lim.window) {
		return true
	}
	s.recordAbuseEvent(r, user.ID, "rate_limit_"+kind,
		fmt.Sprintf("exceeded %d %ss per %s", lim.limit, kind, lim.window))
	failTooMany(w, int(lim.window.Seconds()),
		"you are posting too fast — please wait a few minutes and try again")
	return false
}

// checkDuplicateContent blocks copy-paste flooding: the same normalized
// text more than 8 times in 10 minutes from one account (any surface).
func (s *Server) checkDuplicateContent(w http.ResponseWriter, r *http.Request, user *User, kind, text string) bool {
	if user.IsAdmin {
		return true
	}
	normalized := strings.Join(strings.Fields(strings.ToLower(text)), " ")
	if len(normalized) < 12 {
		return true // short texts ("thanks!", "ok") repeat legitimately
	}
	sum := sha256.Sum256([]byte(normalized))
	key := fmt.Sprintf("dup:%d:%s", user.ID, hex.EncodeToString(sum[:8]))
	if s.rateLimitAuth(key, 8, 10*time.Minute) {
		return true
	}
	s.recordAbuseEvent(r, user.ID, "duplicate_content",
		"same "+kind+" text repeated more than 8 times in 10 minutes")
	failTooMany(w, 600, "that looks like a duplicate — please wait a few minutes before posting it again")
	return false
}

// --- item 10b: login anomaly detection (extends engage.go alerts) ---

// loginAnomalies inspects history BEFORE this login's failure rows are
// cleared (call from login() before the DELETE). Returns human-readable
// anomaly descriptions; empty means nothing unusual.
func (s *Server) loginAnomalies(r *http.Request, u *User, identifier, ip string) []string {
	var out []string
	// Success right after a failure burst against this identifier/IP:
	// classic credential-stuffing that eventually guessed right.
	var failures int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM login_attempts
		WHERE success=0 AND created_at > datetime('now','-1 hour')
		AND (identifier=? OR (ip=? AND ?<>''))`, identifier, ip, ip).Scan(&failures)
	if failures >= 5 {
		out = append(out, fmt.Sprintf("signed in after %d failed attempts in the last hour", failures))
	}
	// Many distinct IPs in 24h (prior logins; this one is already
	// recorded as a security event by the time we are called — see
	// login(): recordSecurityEventReq("login") runs before this).
	var distinctDay, distinctHour int
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT ip) FROM security_events
		WHERE user_id=? AND kind='login' AND ip<>''
		AND created_at > datetime('now','-1 day')`, u.ID).Scan(&distinctDay)
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT ip) FROM security_events
		WHERE user_id=? AND kind='login' AND ip<>''
		AND created_at > datetime('now','-1 hour')`, u.ID).Scan(&distinctHour)
	if distinctHour >= 3 {
		out = append(out, fmt.Sprintf("sign-ins from %d different IP addresses within an hour", distinctHour))
	} else if distinctDay >= 5 {
		out = append(out, fmt.Sprintf("sign-ins from %d different IP addresses in 24 hours", distinctDay))
	}
	return out
}

// reportLoginAnomalies records anomalies for admins and notifies the
// user in-app. Called after the session starts (like deliverLoginAlert).
func (s *Server) reportLoginAnomalies(r *http.Request, u *User, anomalies []string) {
	if len(anomalies) == 0 {
		return
	}
	detail := strings.Join(anomalies, "; ")
	s.recordSecurityEventReq(r, u.ID, "login_anomaly", detail)
	s.recordAbuseEvent(r, u.ID, "login_anomaly", detail)
	s.notifySelf(u.ID, "login_alert",
		"Unusual sign-in activity on your account: "+detail+
			". If this wasn't you, change your password and sign out other devices in Security.", 0)
}

// --- item 10c: admin abuse-signals summary ---

func maskIP(ip string) string {
	if parsed := net.ParseIP(ip); parsed != nil {
		if v4 := parsed.To4(); v4 != nil {
			return fmt.Sprintf("%d.%d.%d.x", v4[0], v4[1], v4[2])
		}
		parts := strings.Split(ip, ":")
		if len(parts) > 2 {
			return strings.Join(parts[:2], ":") + ":…"
		}
	}
	return "unknown"
}

func (s *Server) adminAbuseSignals(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	scalar := func(q string, args ...any) int64 {
		var n int64
		_ = s.db.QueryRow(q, args...).Scan(&n)
		return n
	}
	byReason := map[string]int64{}
	if rows, err := s.db.Query(`SELECT reason,COUNT(*) FROM abuse_flags
		WHERE status='open' GROUP BY reason ORDER BY COUNT(*) DESC`); err == nil {
		for rows.Next() {
			var reason string
			var n int64
			if rows.Scan(&reason, &n) == nil {
				byReason[reason] = n
			}
		}
		rows.Close()
	}
	events24h := map[string]int64{}
	if rows, err := s.db.Query(`SELECT kind,COUNT(*) FROM abuse_events
		WHERE created_at > datetime('now','-1 day') GROUP BY kind ORDER BY COUNT(*) DESC`); err == nil {
		for rows.Next() {
			var kind string
			var n int64
			if rows.Scan(&kind, &n) == nil {
				events24h[kind] = n
			}
		}
		rows.Close()
	}
	recent := []map[string]any{}
	if rows, err := s.db.Query(`SELECT e.id,e.user_id,COALESCE(u.username,''),e.kind,e.detail,e.created_at
		FROM abuse_events e LEFT JOIN users u ON u.id=e.user_id
		ORDER BY e.id DESC LIMIT 50`); err == nil {
		for rows.Next() {
			var id, uid int64
			var username, kind, detail, created string
			if rows.Scan(&id, &uid, &username, &kind, &detail, &created) == nil {
				recent = append(recent, map[string]any{
					"id": id, "userId": uid, "username": username, "kind": kind,
					"detail": detail, "createdAt": created,
				})
			}
		}
		rows.Close()
	}
	// Top login-failure sources (masked IPs; raw IPs stay in
	// login_attempts/security_events where they already were).
	topFailureIPs := []map[string]any{}
	if rows, err := s.db.Query(`SELECT ip,COUNT(*) FROM login_attempts
		WHERE success=0 AND created_at > datetime('now','-1 day') AND ip<>''
		GROUP BY ip ORDER BY COUNT(*) DESC LIMIT 10`); err == nil {
		for rows.Next() {
			var ip string
			var n int64
			if rows.Scan(&ip, &n) == nil {
				topFailureIPs = append(topFailureIPs, map[string]any{"ip": maskIP(ip), "failures": n})
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{
		"openFlags":    scalar(`SELECT COUNT(*) FROM abuse_flags WHERE status='open'`),
		"openByReason": byReason,
		"events24h":    events24h,
		"recentEvents": recent,
		"loginFailures24h": scalar(`SELECT COUNT(*) FROM login_attempts
			WHERE success=0 AND created_at > datetime('now','-1 day')`),
		"topFailureIps":        topFailureIPs,
		"imageBlocklistActive": scalar(`SELECT COUNT(*) FROM image_hash_blocklist WHERE active=1`),
		"spamDomainsActive":    scalar(`SELECT COUNT(*) FROM spam_domains WHERE active=1`),
	})
}

// --- item 14a: image hash blocklist ---

const phashMaxDistance = 6 // Hamming distance for a perceptual match

// dHash computes a 64-bit difference hash: grayscale-resize to 9x8 and
// record, per row, whether each pixel is brighter than its right
// neighbour. Robust to re-encoding/resizing, which is exactly how a
// blocked image would be re-uploaded.
// resizeExact area-averages src to exactly dw x dh (aspect ignored, as
// dHash requires a fixed 9x8 grid).
func resizeExact(src image.Image, dw, dh int) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		y0, y1 := y*h/dh, max(y*h/dh+1, (y+1)*h/dh)
		for x := 0; x < dw; x++ {
			x0, x1 := x*w/dw, max(x*w/dw+1, (x+1)*w/dw)
			var r, g, bl, a, n int64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					r += int64(cr >> 8)
					g += int64(cg >> 8)
					bl += int64(cb >> 8)
					a += int64(ca >> 8)
					n++
				}
			}
			p := dst.Pix[y*dst.Stride+x*4:]
			p[0], p[1], p[2], p[3] = uint8(r/n), uint8(g/n), uint8(bl/n), uint8(a/n)
		}
	}
	return dst
}

func dHash(img image.Image) uint64 {
	small := resizeExact(img, 9, 8)
	gray := func(x, y int) int {
		r, g, bl, _ := small.At(x, y).RGBA()
		return int(r>>8)*299 + int(g>>8)*587 + int(bl>>8)*114
	}
	var hash uint64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			hash <<= 1
			if gray(x, y) > gray(x+1, y) {
				hash |= 1
			}
		}
	}
	return hash
}

func decodeImageBytes(data []byte) (image.Image, bool) {
	switch http.DetectContentType(data) {
	case "image/jpeg":
		img, err := jpeg.Decode(bytes.NewReader(data))
		return img, err == nil
	case "image/png":
		img, err := png.Decode(bytes.NewReader(data))
		return img, err == nil
	case "image/gif":
		img, err := gif.Decode(bytes.NewReader(data)) // first frame
		return img, err == nil
	}
	return nil, false // WebP: no stdlib decoder, SHA-256 only
}

func imageHashes(original, processed []byte) (shaOriginal, shaProcessed, phash string) {
	sum := sha256.Sum256(original)
	shaOriginal = hex.EncodeToString(sum[:])
	sum = sha256.Sum256(processed)
	shaProcessed = hex.EncodeToString(sum[:])
	if img, ok := decodeImageBytes(processed); ok {
		phash = fmt.Sprintf("%016x", dHash(img))
	}
	return shaOriginal, shaProcessed, phash
}

// imageBlocked reports whether an upload matches the admin blocklist by
// SHA-256 (original or processed bytes) or perceptual hash. Fails open
// on DB errors (an unavailable blocklist must not break all uploads),
// but a match is a hard block. The caller records the abuse signal.
func (s *Server) imageBlocked(original, processed []byte) bool {
	shaOriginal, shaProcessed, phash := imageHashes(original, processed)
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM image_hash_blocklist
		WHERE active=1 AND sha256<>'' AND sha256 IN (?,?)`,
		shaOriginal, shaProcessed).Scan(&n)
	if n > 0 {
		return true
	}
	if phash == "" {
		return false
	}
	candidate, err := strconv.ParseUint(phash, 16, 64)
	if err != nil {
		return false
	}
	rows, err := s.db.Query(`SELECT phash FROM image_hash_blocklist
		WHERE active=1 AND phash<>'' LIMIT 10000`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var stored string
		if rows.Scan(&stored) != nil {
			continue
		}
		if v, err := strconv.ParseUint(stored, 16, 64); err == nil &&
			bits.OnesCount64(v^candidate) <= phashMaxDistance {
			return true
		}
	}
	return false
}

// posterBlocked is imageBlocked for video posters: a blocked poster is
// dropped silently (the video itself still uploads), but the signal is
// recorded for admins.
func (s *Server) posterBlocked(r *http.Request, user *User, original, processed []byte) bool {
	if !s.imageBlocked(original, processed) {
		return false
	}
	s.recordAbuseEvent(r, user.ID, "image_blocklisted", "video poster matched the image hash blocklist")
	return true
}

func validHex(s string, length int) bool {
	if len(s) != length {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (s *Server) adminListImageBlocklist(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	rows, err := s.db.Query(`SELECT id,sha256,phash,reason,active,created_by,created_at
		FROM image_hash_blocklist ORDER BY id DESC LIMIT 500`)
	if err != nil {
		fail(w, 500, "could not load blocklist")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, createdBy int64
		var sha, phash, reason, created string
		var active int
		if rows.Scan(&id, &sha, &phash, &reason, &active, &createdBy, &created) == nil {
			out = append(out, map[string]any{
				"id": id, "sha256": sha, "phash": phash, "reason": reason,
				"active": active == 1, "createdBy": createdBy, "createdAt": created,
			})
		}
	}
	writeJSON(w, 200, out)
}

// adminAddImageBlocklist accepts either explicit hashes
// {sha256?, phash?, reason} or {imageUrl: "/uploads/<name>", reason} to
// blocklist an image already on the site (hashes computed server-side
// from the stored file, so re-uploads of it are caught perceptually).
func (s *Server) adminAddImageBlocklist(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	var in struct {
		SHA256   string `json:"sha256"`
		PHash    string `json:"phash"`
		ImageURL string `json:"imageUrl"`
		Reason   string `json:"reason"`
	}
	if err := readJSON(r, &in); err != nil || len(in.Reason) > 300 {
		fail(w, 400, "invalid request")
		return
	}
	in.SHA256 = strings.ToLower(strings.TrimSpace(in.SHA256))
	in.PHash = strings.ToLower(strings.TrimSpace(in.PHash))
	if in.ImageURL != "" {
		name := strings.TrimPrefix(in.ImageURL, "/uploads/")
		if name == in.ImageURL || !validUploadName(name) || filepath.Base(name) != name {
			fail(w, 400, "imageUrl must be an /uploads/ path")
			return
		}
		full, ok := safeJoin(filepath.Join(s.dataDir, "uploads"), name)
		if !ok {
			fail(w, 404, "image not found")
			return
		}
		data, err := os.ReadFile(full)
		if err != nil || len(data) > thumbMaxSource {
			fail(w, 404, "image not found")
			return
		}
		in.SHA256, _, in.PHash = imageHashes(data, data)
	}
	if in.SHA256 != "" && !validHex(in.SHA256, 64) {
		fail(w, 400, "sha256 must be 64 hex characters")
		return
	}
	if in.PHash != "" && !validHex(in.PHash, 16) {
		fail(w, 400, "phash must be 16 hex characters")
		return
	}
	if in.SHA256 == "" && in.PHash == "" {
		fail(w, 400, "provide sha256, phash, or imageUrl")
		return
	}
	res, err := s.db.Exec(`INSERT INTO image_hash_blocklist(sha256,phash,reason,created_by)
		VALUES(?,?,?,?)
		ON CONFLICT(sha256) WHERE sha256<>'' DO UPDATE SET
		  phash=excluded.phash, reason=excluded.reason, active=1`,
		in.SHA256, in.PHash, strings.TrimSpace(in.Reason), user.ID)
	if err != nil {
		fail(w, 500, "could not add to blocklist")
		return
	}
	id, _ := res.LastInsertId()
	s.recordAdminAudit(user.ID, "image_blocklist_add", "image_hash", id, strings.TrimSpace(in.Reason), r)
	writeJSON(w, 201, map[string]any{"id": id, "sha256": in.SHA256, "phash": in.PHash})
}

func (s *Server) adminRemoveImageBlocklist(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	// Soft-remove: keeps the audit trail of what was once blocked.
	res, err := s.db.Exec(`UPDATE image_hash_blocklist SET active=0 WHERE id=? AND active=1`, id)
	if err != nil {
		fail(w, 500, "could not update blocklist")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "blocklist entry not found")
		return
	}
	s.recordAdminAudit(user.ID, "image_blocklist_remove", "image_hash", id, "", r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- item 14b: spam link filter ---

var (
	// scheme://host, www.host, and bare host.tld with a real-looking TLD.
	// Bare-domain matching is restricted to common TLDs so code mentions
	// like "node.js" or "main.go" are not treated as links.
	linkRe = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s<>"')\]]+|\b[a-z0-9][a-z0-9-]*\.(?:com|net|org|io|co|ng|xyz|top|click|link|site|online|info|biz|me|tv|cc|ru|su|vip|live|store|shop|fun|icu|buzz|work|life|world|today|pro|app|dev|ai|gg|ly|gl|gd|at|to|ht|vc|ae|st)\b(?:/[^\s<>"')\]]*)?`)
)

// normalizeForSpam undoes the cheap obfuscations spammers use, so the
// host extraction below sees the real destination.
func normalizeForSpam(text string) string {
	t := strings.ToLower(text)
	t = strings.ReplaceAll(t, "hxxps://", "https://")
	t = strings.ReplaceAll(t, "hxxp://", "http://")
	for _, sep := range []string{"[.]", "(.)", "{.}", "[dot]", "(dot)"} {
		t = strings.ReplaceAll(t, sep, ".")
	}
	// "bit dot ly" / "example . com" between word characters.
	t = regexp.MustCompile(`([a-z0-9])\s+dot\s+([a-z0-9])`).ReplaceAllString(t, "$1.$2")
	t = regexp.MustCompile(`([a-z0-9])\s*\.\s+([a-z]{2,})`).ReplaceAllString(t, "$1.$2")
	// Zero-width / soft-hyphen characters hidden inside hosts.
	t = strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff', '\u00ad':
			return -1
		}
		return r
	}, t)
	return t
}

// extractLinkHosts returns the distinct external hosts linked in text.
// Same-host links (the site's own domain) are not external.
func extractLinkHosts(text, ownHost string) []string {
	normalized := normalizeForSpam(text)
	seen := map[string]bool{}
	hosts := []string{}
	for _, match := range linkRe.FindAllString(normalized, -1) {
		raw := strings.TrimRight(match, ".,;:!?")
		if !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			continue
		}
		host := strings.ToLower(u.Hostname())
		host = strings.TrimPrefix(host, "www.")
		if host == "" || host == strings.ToLower(ownHost) ||
			host == "kudicircle.qd.je" || host == "kudicircle.duckdns.org" || host == "localhost" {
			continue
		}
		if !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func countLinks(text string) int {
	return len(linkRe.FindAllString(normalizeForSpam(text), -1))
}

// blockedDomain reports whether host (or a parent domain of it) is an
// active spam domain.
func (s *Server) blockedDomain(host string) bool {
	parts := strings.Split(host, ".")
	candidates := []string{}
	for i := 0; i+1 < len(parts); i++ {
		candidates = append(candidates, strings.Join(parts[i:], "."))
	}
	if len(candidates) == 0 {
		return false
	}
	args := make([]any, len(candidates))
	for i, c := range candidates {
		args[i] = c
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM spam_domains
		WHERE active=1 AND domain IN (`+inPlaceholders(len(candidates))+`)`, args...).Scan(&n)
	return n > 0
}

func (s *Server) accountAgeHours(userID int64) float64 {
	var age float64
	_ = s.db.QueryRow(`SELECT (julianday('now')-julianday(created_at))*24
		FROM users WHERE id=?`, userID).Scan(&age)
	return age
}

// checkSpamLinks enforces the link policy for one piece of content.
// kind is post|comment|message|job|wall|shout|story. Returns false
// after writing the rejection and recording an abuse signal. Policy:
//   - blocked domains (incl. seeded shorteners): always blocked;
//   - link flood: >5 links blocked for everyone; >2 for accounts
//     under 24h old; messages >3 (DM spam is the main vector);
//   - the same host linked >10 times/hour by one account: blocked.
//
// Legitimate portfolio/service links from established accounts pass.
func (s *Server) checkSpamLinks(w http.ResponseWriter, r *http.Request, user *User, kind, text string) bool {
	if user.IsAdmin || text == "" {
		return true
	}
	hosts := extractLinkHosts(text, r.Host)
	if len(hosts) == 0 {
		return true
	}
	block := func(reason, detail string) bool {
		s.recordAbuseEvent(r, user.ID, "spam_link_"+kind, detail)
		fail(w, 400, reason)
		return false
	}
	for _, host := range hosts {
		if s.blockedDomain(host) {
			return block("links to that site aren't allowed here — please link directly to the destination instead",
				"blocked domain "+host+" in "+kind)
		}
	}
	links := countLinks(text)
	limit := 5
	if kind == "message" {
		limit = 3
	}
	if s.accountAgeHours(user.ID) < 24 && limit > 2 {
		limit = 2
	}
	if links > limit {
		return block("too many links in one "+kind+" — please trim them down",
			fmt.Sprintf("%d links in one %s (limit %d)", links, kind, limit))
	}
	for _, host := range hosts {
		if !s.rateLimitAuth(fmt.Sprintf("linkhost:%d:%s", user.ID, host), 10, time.Hour) {
			return block("you've shared that link a lot recently — please wait a bit",
				"repeat links to "+host)
		}
	}
	return true
}

// checkContentGuards bundles the three content checks for handlers:
// rate limit, duplicate burst, spam links. text may be "" to skip the
// text checks (e.g. image-only posts still get the rate limit).
func (s *Server) checkContentGuards(w http.ResponseWriter, r *http.Request, user *User, kind, text string) bool {
	if !s.checkContentRate(w, r, user, kind) {
		return false
	}
	if text != "" && !s.checkDuplicateContent(w, r, user, kind, text) {
		return false
	}
	return s.checkSpamLinks(w, r, user, kind, text)
}

func normalizeDomainInput(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimPrefix(d, "https://")
	d = strings.TrimPrefix(d, "http://")
	d = strings.TrimPrefix(d, "www.")
	if i := strings.IndexAny(d, "/?#"); i >= 0 {
		d = d[:i]
	}
	return strings.TrimSuffix(d, ".")
}

var domainRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*)+$`)

func (s *Server) adminListSpamDomains(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	rows, err := s.db.Query(`SELECT domain,reason,active,created_by,created_at
		FROM spam_domains ORDER BY active DESC,domain LIMIT 1000`)
	if err != nil {
		fail(w, 500, "could not load spam domains")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var domain, reason, created string
		var active int
		var createdBy int64
		if rows.Scan(&domain, &reason, &active, &createdBy, &created) == nil {
			out = append(out, map[string]any{
				"domain": domain, "reason": reason, "active": active == 1,
				"createdBy": createdBy, "createdAt": created,
			})
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminAddSpamDomain(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	var in struct {
		Domain string `json:"domain"`
		Reason string `json:"reason"`
	}
	if err := readJSON(r, &in); err != nil || len(in.Reason) > 300 {
		fail(w, 400, "invalid request")
		return
	}
	domain := normalizeDomainInput(in.Domain)
	if !domainRe.MatchString(domain) || len(domain) > 253 {
		fail(w, 400, "domain must look like example.com")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO spam_domains(domain,reason,created_by) VALUES(?,?,?)
		ON CONFLICT(domain) DO UPDATE SET reason=excluded.reason, active=1, created_by=excluded.created_by`,
		domain, strings.TrimSpace(in.Reason), user.ID); err != nil {
		fail(w, 500, "could not add spam domain")
		return
	}
	s.recordAdminAudit(user.ID, "spam_domain_add", "spam_domain", 0, domain, r)
	writeJSON(w, 201, map[string]any{"domain": domain, "active": true})
}

func (s *Server) adminRemoveSpamDomain(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	domain := normalizeDomainInput(r.PathValue("domain"))
	res, err := s.db.Exec(`UPDATE spam_domains SET active=0 WHERE domain=? AND active=1`, domain)
	if err != nil {
		fail(w, 500, "could not update spam domains")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "spam domain not found")
		return
	}
	s.recordAdminAudit(user.ID, "spam_domain_remove", "spam_domain", 0, domain, r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
