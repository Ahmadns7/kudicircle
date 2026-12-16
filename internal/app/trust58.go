package app

// Items 5-8: 2FA step-up for sensitive actions, upload quotas + image
// compression, report/block surfaced everywhere (backend half: comment,
// wall-comment and marketplace-listing report targets), and the public
// verified-badge criteria page data.
//
// Security notes:
//   - Step-up: accounts with TOTP enabled must present a FRESH TOTP code
//     (replay-protected via totp_last_counter in verifyTOTPForUser) for
//     wallet cash-out, email change and password change. Accounts without
//     2FA must re-enter their password. Password/email change keep their
//     existing password check as well, so TOTP is an additional factor
//     there, never a replacement. Step-up failures are 403 (not 401) with
//     stepUpRequired/totpRequired flags so the web client can prompt
//     without treating it as a session expiry.
//   - Uploads: per-user daily count/size quota reserved atomically
//     (BEGIN IMMEDIATE) before any image processing, so parallel uploads
//     cannot race past it and over-quota users cannot burn CPU on
//     resizing. JPEG/PNG are fully decoded (dimension/pixel caps against
//     decompression bombs), downscaled and re-encoded with the stdlib,
//     which also strips EXIF/GPS metadata. GIF/WebP cannot be re-encoded
//     with the stdlib; they pass through under the same size/quota caps
//     (GIF dimensions are still checked) and are served nosniff+sandbox.
//   - Migrations are additive: new table/columns only, plus a
//     data-preserving rebuild of `reports` solely to widen its
//     target_type CHECK constraint (SQLite cannot alter a CHECK).

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"time"
)

// --- migrations (additive only) ---

func (s *Server) migrateTrust58() error {
	s.addColumn("comments", "moderation_hidden", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("wall_comments", "moderation_hidden", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("listings", "moderation_hidden", "INTEGER NOT NULL DEFAULT 0")
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS upload_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL DEFAULT 'image',
  stored_name TEXT NOT NULL DEFAULT '',
  original_bytes INTEGER NOT NULL DEFAULT 0,
  stored_bytes INTEGER NOT NULL DEFAULT 0,
  content_type TEXT NOT NULL DEFAULT '',
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_upload_events_user_day ON upload_events(user_id,created_at);`); err != nil {
		return err
	}
	return s.expandReportsTargetTypes()
}

// expandReportsTargetTypes widens reports.target_type to include
// comment/wall_comment/listing on databases created before item 7.
// Data-preserving: copy every row into a new table with the wider CHECK,
// then swap. No-op when the constraint already allows the new types.
func (s *Server) expandReportsTargetTypes() error {
	var schema string
	err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='reports'`).Scan(&schema)
	if err != nil {
		return nil // reports table not created yet (migrateSecurity2 runs first in migrate())
	}
	if strings.Contains(schema, "'listing'") {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`CREATE TABLE reports_trust58(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  reporter_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  target_type TEXT NOT NULL,
  target_id INTEGER NOT NULL,
  target_user_id INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL,
  details TEXT NOT NULL DEFAULT '',
  snapshot TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',
  admin_note TEXT NOT NULL DEFAULT '',
  resolved_by INTEGER NOT NULL DEFAULT 0,
  resolved_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  CHECK(target_type IN ('user','post','comment','wall_comment','message','service','job','listing')),
  CHECK(status IN ('open','actioned','dismissed'))
)`,
		`INSERT INTO reports_trust58(id,reporter_id,target_type,target_id,target_user_id,reason,details,snapshot,status,admin_note,resolved_by,resolved_at,created_at,updated_at)
SELECT id,reporter_id,target_type,target_id,target_user_id,reason,details,snapshot,status,admin_note,resolved_by,resolved_at,created_at,updated_at FROM reports`,
		`DROP TABLE reports`,
		`ALTER TABLE reports_trust58 RENAME TO reports`,
		`CREATE INDEX IF NOT EXISTS idx_reports_status ON reports(status,id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_reports_reporter ON reports(reporter_id,id DESC)`,
	}
	for _, q := range stmts {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Server) registerTrust58Routes(mux *http.ServeMux) {
	// Public: criteria for everyone, plus the caller's own progress when
	// a valid session cookie is present.
	mux.HandleFunc("GET /api/public/verified-badge", s.verifiedBadge)
	mux.HandleFunc("GET /api/me/upload-quota", s.requireAuth(s.uploadQuota))
}

// --- item 5: 2FA / password step-up ---

func failStepUp(w http.ResponseWriter, msg string, totpRequired bool) {
	writeJSON(w, 403, map[string]any{
		"error":          msg,
		"stepUpRequired": true,
		"totpRequired":   totpRequired,
	})
}

// checkStepUp enforces the item-5 rule for an action that does not
// otherwise collect a password (wallet cash-out): TOTP accounts must
// give a fresh authenticator code, other accounts re-enter their
// password. Returns false after writing the error response.
func (s *Server) checkStepUp(w http.ResponseWriter, r *http.Request, user *User, action, password, code string) bool {
	// Failure-only limiting: successes must not burn the allowance.
	// A passkey confirmation on this session within the last few
	// minutes satisfies step-up (device + fingerprint/face/PIN).
	if s.passkeyStepUpFresh(r, user.ID) {
		s.recordSecurityEventReq(r, user.ID, "step_up_verified", action+" (passkey)")
		return true
	}
	limitKey := fmt.Sprintf("sec-stepup:%d", user.ID)
	if !s.rateLimitPeek(limitKey, 10, 15*time.Minute) {
		fail(w, 429, "too many attempts, please wait a few minutes")
		return false
	}
	if s.totpEnabled(user.ID) {
		if !s.verifySecondFactor(user.ID, code) {
			s.rateLimitRecordFailure(limitKey)
			s.recordSecurityEventReq(r, user.ID, "step_up_failed", action+": totp")
			failStepUp(w, "enter a fresh 6-digit code from your authenticator app to confirm this", true)
			return false
		}
	} else if !s.verifyUserPassword(user.ID, password) {
		s.rateLimitRecordFailure(limitKey)
		s.recordSecurityEventReq(r, user.ID, "step_up_failed", action+": password")
		failStepUp(w, "re-enter your password to confirm this", false)
		return false
	}
	s.recordSecurityEventReq(r, user.ID, "step_up_verified", action)
	return true
}

// checkTOTPIfEnabled is for actions that already verified the current
// password (password/email change): TOTP accounts must ALSO give a
// fresh code. No-op for accounts without 2FA.
func (s *Server) checkTOTPIfEnabled(w http.ResponseWriter, r *http.Request, user *User, action, code string) bool {
	if s.passkeyStepUpFresh(r, user.ID) {
		s.recordSecurityEventReq(r, user.ID, "step_up_verified", action+" (passkey)")
		return true
	}
	if !s.totpEnabled(user.ID) {
		return true
	}
	limitKey := fmt.Sprintf("sec-stepup:%d", user.ID)
	if !s.rateLimitPeek(limitKey, 10, 15*time.Minute) {
		fail(w, 429, "too many attempts, please wait a few minutes")
		return false
	}
	if !s.verifySecondFactor(user.ID, code) {
		s.rateLimitRecordFailure(limitKey)
		s.recordSecurityEventReq(r, user.ID, "step_up_failed", action+": totp")
		failStepUp(w, "enter a fresh 6-digit code from your authenticator app to confirm this", true)
		return false
	}
	s.recordSecurityEventReq(r, user.ID, "step_up_verified", action)
	return true
}

// --- item 6: upload quotas + image compression ---

const (
	maxUploadBytes    = 5 << 20  // per file, as before
	dailyUploadCount  = 30       // accepted uploads per user per day (UTC)
	dailyUploadBytes  = 30 << 20 // original bytes per user per day (UTC)
	maxImageDimension = 8000     // px per side, pre-decode
	maxImagePixels    = 25_000_000
)

// reserveUploadQuota atomically checks today's quota and records a
// reservation (released by the caller if the upload then fails).
// Returns the event id, or a user-facing problem message.
func (s *Server) reserveUploadQuota(userID int64, kind string, originalBytes int64) (int64, string) {
	tx, err := s.db.Begin() // BEGIN IMMEDIATE: writers serialize
	if err != nil {
		return 0, "upload failed"
	}
	defer tx.Rollback()
	var count int
	var bytesUsed int64
	if kind == "video" {
		if err := tx.QueryRow(`SELECT COUNT(*),COALESCE(SUM(original_bytes),0) FROM upload_events
WHERE user_id=? AND kind='video' AND date(created_at)=date('now')`, userID).Scan(&count, &bytesUsed); err != nil {
			return 0, "upload failed"
		}
		if count >= dailyVideoCount {
			return 0, fmt.Sprintf("daily video limit reached (%d videos a day) — try again tomorrow", dailyVideoCount)
		}
		if bytesUsed+originalBytes > dailyVideoBytes {
			return 0, "daily video size limit reached (100MB a day) — try again tomorrow"
		}
	} else {
		if err := tx.QueryRow(`SELECT COUNT(*),COALESCE(SUM(original_bytes),0) FROM upload_events
WHERE user_id=? AND kind<>'video' AND date(created_at)=date('now')`, userID).Scan(&count, &bytesUsed); err != nil {
			return 0, "upload failed"
		}
		if count >= dailyUploadCount {
			return 0, fmt.Sprintf("daily upload limit reached (%d images a day) — try again tomorrow", dailyUploadCount)
		}
		if bytesUsed+originalBytes > dailyUploadBytes {
			return 0, "daily upload size limit reached (30MB a day) — try again tomorrow"
		}
	}
	res, err := tx.Exec(`INSERT INTO upload_events(user_id,kind,original_bytes,stored_bytes) VALUES(?,?,?,?)`,
		userID, kind, originalBytes, originalBytes)
	if err != nil {
		return 0, "upload failed"
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return 0, "upload failed"
	}
	return id, ""
}

func (s *Server) finishUploadQuota(id int64, storedName string, img processedImage) {
	_, _ = s.db.Exec(`UPDATE upload_events SET stored_name=?,stored_bytes=?,content_type=?,width=?,height=? WHERE id=?`,
		storedName, len(img.data), img.contentType, img.width, img.height, id)
}

func (s *Server) releaseUploadQuota(id int64) {
	if id != 0 {
		_, _ = s.db.Exec(`DELETE FROM upload_events WHERE id=?`, id)
	}
}

func (s *Server) uploadQuotaView(userID int64) map[string]any {
	var count int
	var bytesUsed int64
	_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(original_bytes),0) FROM upload_events
WHERE user_id=? AND kind<>'video' AND date(created_at)=date('now')`, userID).Scan(&count, &bytesUsed)
	var vCount int
	var vBytes int64
	_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(original_bytes),0) FROM upload_events
WHERE user_id=? AND kind='video' AND date(created_at)=date('now')`, userID).Scan(&vCount, &vBytes)
	return map[string]any{
		"usedToday": count, "dailyLimit": dailyUploadCount,
		"bytesUsedToday": bytesUsed, "dailyByteLimit": int64(dailyUploadBytes),
		"maxFileBytes":    int64(maxUploadBytes),
		"videosUsedToday": vCount, "dailyVideoLimit": dailyVideoCount,
		"videoBytesUsedToday": vBytes, "dailyVideoByteLimit": int64(dailyVideoBytes),
		"maxVideoBytes": int64(maxVideoBytes), "maxVideoSeconds": maxVideoSeconds,
	}
}

func (s *Server) uploadQuota(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, s.uploadQuotaView(user.ID))
}

type processedImage struct {
	data        []byte
	ext         string
	contentType string
	width       int
	height      int
}

// processImage validates and (for JPEG/PNG) downscales/re-encodes an
// uploaded image. maxDim caps the longest side; jpegQuality is the
// re-encode quality. Returns a user-facing problem string on rejection.
func processImage(data []byte, maxDim, jpegQuality int) (processedImage, string) {
	if len(data) == 0 || len(data) > maxUploadBytes {
		return processedImage{}, "image must be 5MB or smaller"
	}
	ct := http.DetectContentType(data)
	switch ct {
	case "image/webp":
		// No stdlib WebP codec: pass through under the size/quota caps,
		// but still enforce dimension/pixel caps from the header.
		w, h, ok := webpDimensions(data)
		if !ok {
			return processedImage{}, "that image could not be read — try a different file"
		}
		if w > maxImageDimension || h > maxImageDimension || int64(w)*int64(h) > maxImagePixels {
			return processedImage{}, "image dimensions are too large — please resize it and try again"
		}
		return processedImage{data: data, ext: ".webp", contentType: ct, width: w, height: h}, ""
	case "image/jpeg", "image/png", "image/gif":
	default:
		return processedImage{}, "only jpg, png, gif, or webp images are allowed"
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return processedImage{}, "that image could not be read — try a different file"
	}
	// The sniffed type and the decoded format must agree (no polyglots
	// smuggled under a friendlier extension).
	if "image/"+format != ct {
		return processedImage{}, "only jpg, png, gif, or webp images are allowed"
	}
	if cfg.Width > maxImageDimension || cfg.Height > maxImageDimension ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return processedImage{}, "image dimensions are too large — please resize it and try again"
	}
	if ct == "image/gif" {
		// Preserve animation; stdlib re-encode would flatten it.
		return processedImage{data: data, ext: ".gif", contentType: ct, width: cfg.Width, height: cfg.Height}, ""
	}
	var src image.Image
	if ct == "image/jpeg" {
		src, err = jpeg.Decode(bytes.NewReader(data))
	} else {
		src, err = png.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return processedImage{}, "that image could not be read — try a different file"
	}
	if ct == "image/jpeg" {
		// Re-encoding strips EXIF, so bake the EXIF orientation into
		// the pixels first or portrait phone photos would rotate.
		src = applyEXIFOrientation(src, jpegEXIFOrientation(data))
	}
	img := downscaleImage(src, maxDim)
	var buf bytes.Buffer
	if ct == "image/jpeg" {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return processedImage{}, "upload failed"
		}
		return processedImage{data: buf.Bytes(), ext: ".jpg", contentType: ct,
			width: img.Bounds().Dx(), height: img.Bounds().Dy()}, ""
	}
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return processedImage{}, "upload failed"
	}
	return processedImage{data: buf.Bytes(), ext: ".png", contentType: ct,
		width: img.Bounds().Dx(), height: img.Bounds().Dy()}, ""
}

// downscaleImage shrinks src so its longest side is at most maxDim,
// using area-averaging (each destination pixel averages the source
// rectangle it covers) for clean results on big reductions. Images
// already within bounds are returned converted to NRGBA (which also
// drops any embedded metadata on re-encode).
func downscaleImage(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	nrgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(nrgba, nrgba.Bounds(), src, b.Min, draw.Src)
	if maxDim <= 0 || (w <= maxDim && h <= maxDim) {
		return nrgba
	}
	scale := float64(maxDim) / float64(max(w, h))
	dw := max(1, int(float64(w)*scale+0.5))
	dh := max(1, int(float64(h)*scale+0.5))
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		y0 := y * h / dh
		y1 := max(y0+1, (y+1)*h/dh)
		for x := 0; x < dw; x++ {
			x0 := x * w / dw
			x1 := max(x0+1, (x+1)*w/dw)
			var r, g, bl, a, n int64
			for sy := y0; sy < y1; sy++ {
				row := nrgba.Pix[sy*nrgba.Stride:]
				for sx := x0; sx < x1; sx++ {
					p := row[sx*4:]
					r += int64(p[0])
					g += int64(p[1])
					bl += int64(p[2])
					a += int64(p[3])
					n++
				}
			}
			p := dst.Pix[y*dst.Stride+x*4:]
			p[0], p[1], p[2], p[3] = uint8(r/n), uint8(g/n), uint8(bl/n), uint8(a/n)
		}
	}
	return dst
}

var _ = gif.DecodeConfig // registers the GIF decoder for DecodeConfig

// webpDimensions reads canvas dimensions from a WebP header
// (VP8X / VP8L / lossy VP8) without a full codec.
func webpDimensions(data []byte) (int, int, bool) {
	if len(data) < 30 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	le24 := func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }
	switch string(data[12:16]) {
	case "VP8X":
		return le24(data[24:27]) + 1, le24(data[27:30]) + 1, true
	case "VP8L":
		if data[20] != 0x2f {
			return 0, 0, false
		}
		bits := uint32(data[21]) | uint32(data[22])<<8 | uint32(data[23])<<16 | uint32(data[24])<<24
		return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, true
	case "VP8 ":
		if len(data) < 30 || data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, false
		}
		w := int(data[26]) | int(data[27]&0x3f)<<8
		h := int(data[28]) | int(data[29]&0x3f)<<8
		return w, h, w > 0 && h > 0
	}
	return 0, 0, false
}

// jpegEXIFOrientation extracts the EXIF orientation tag (0x0112) from
// a JPEG APP1 segment. Returns 1 (normal) when absent/unparseable.
func jpegEXIFOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xff {
			return 1
		}
		marker := data[i+1]
		if marker == 0xda || marker == 0xd9 { // start of scan / EOI
			return 1
		}
		size := int(data[i+2])<<8 | int(data[i+3])
		if size < 2 || i+2+size > len(data) {
			return 1
		}
		seg := data[i+4 : i+2+size]
		if marker == 0xe1 && len(seg) >= 14 && string(seg[:6]) == "Exif\x00\x00" {
			return exifOrientation(seg[6:])
		}
		i += 2 + size
	}
	return 1
}

func exifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var bo func([]byte) uint32
	switch string(tiff[:2]) {
	case "II":
		bo = func(b []byte) uint32 {
			v := uint32(0)
			for i := len(b) - 1; i >= 0; i-- {
				v = v<<8 | uint32(b[i])
			}
			return v
		}
	case "MM":
		bo = func(b []byte) uint32 {
			v := uint32(0)
			for _, c := range b {
				v = v<<8 | uint32(c)
			}
			return v
		}
	default:
		return 1
	}
	if bo(tiff[2:4]) != 42 {
		return 1
	}
	ifd := int(bo(tiff[4:8]))
	if ifd+2 > len(tiff) {
		return 1
	}
	count := int(bo(tiff[ifd : ifd+2]))
	for n := 0; n < count; n++ {
		entry := ifd + 2 + n*12
		if entry+12 > len(tiff) {
			return 1
		}
		e := tiff[entry : entry+12]
		if bo(e[0:2]) == 0x0112 && bo(e[2:4]) == 3 && bo(e[4:8]) == 1 {
			if v := int(bo(e[8:10])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// applyEXIFOrientation returns src transformed to display orientation.
func applyEXIFOrientation(src image.Image, orientation int) image.Image {
	if orientation <= 1 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	nrgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(nrgba, nrgba.Bounds(), src, b.Min, draw.Src)
	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch orientation {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(dst.Pix[y*dst.Stride+x*4:], nrgba.Pix[sy*nrgba.Stride+sx*4:sy*nrgba.Stride+sx*4+4])
		}
	}
	return dst
}

// --- item 8: verified badge criteria + progress ---

type badgeCriterion struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
	Done   *bool  `json:"done,omitempty"` // nil for anonymous callers
}

// verifiedBadge is public: anyone can read the criteria. When the
// caller is signed in, each criterion also carries their progress and
// the response says whether they already hold the badge / are eligible
// to request the final identity review. The badge itself remains an
// admin-granted identity_verified flag (market.go/platform.go) —
// meeting the self-service criteria never grants it automatically.
func (s *Server) verifiedBadge(w http.ResponseWriter, r *http.Request) {
	criteria := []badgeCriterion{
		{"email_verified", "Verified email address",
			"Confirm the email on your account so we can reach you and you can recover access.", nil},
		{"freelancer_profile", "Freelancer profile",
			"The badge is shown on freelancer profiles, so create yours in the Freelance section.", nil},
		{"profile_complete", "Complete profile",
			"Profile photo, bio, location and a username, so clients can tell who they are hiring.", nil},
		{"account_age", "Account at least 30 days old",
			"New accounts wait 30 days before they can be verified.", nil},
		{"two_factor", "Two-factor authentication on",
			"Protect the verified account with an authenticator-app code (Security settings).", nil},
		{"good_standing", "Good standing",
			"No upheld reports against your account and not banned.", nil},
		{"identity_review", "Identity review by the KudiCircle team",
			"Final step: an admin reviews your identity details and adds the badge. It is a trust signal, not a guarantee of work quality.", nil},
	}
	out := map[string]any{
		"title": "Verified badge",
		"about": "The verified badge means the KudiCircle team reviewed this freelancer's identity. " +
			"Meet every criterion below, then request a review via Settings → Feedback. " +
			"Still check reviews, agree scope in writing, and keep payment in escrow.",
		"criteria": criteria,
	}
	user, err := s.currentUser(r)
	if err != nil || user.IsBanned || s.accountDeactivated(user.ID) {
		writeJSON(w, 200, out)
		return
	}
	var avatar, bio, location, username, createdAt string
	var emailVerified, banned int
	_ = s.db.QueryRow(`SELECT avatar_url,bio,location,username,created_at,email_verified,is_banned
FROM users WHERE id=?`, user.ID).
		Scan(&avatar, &bio, &location, &username, &createdAt, &emailVerified, &banned)
	var hasProfile, identityVerified int
	_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(MAX(identity_verified),0) FROM freelancer_profiles WHERE user_id=?`,
		user.ID).Scan(&hasProfile, &identityVerified)
	var upheld int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM reports WHERE target_user_id=? AND status='actioned'`,
		user.ID).Scan(&upheld)
	ageDays := 0
	if t, perr := time.Parse("2006-01-02 15:04:05", createdAt); perr == nil {
		ageDays = int(time.Since(t).Hours() / 24)
	}
	missing := []string{}
	if avatar == "" {
		missing = append(missing, "profile photo")
	}
	if strings.TrimSpace(bio) == "" {
		missing = append(missing, "bio")
	}
	if strings.TrimSpace(location) == "" {
		missing = append(missing, "location")
	}
	if username == "" {
		missing = append(missing, "username")
	}
	done := map[string]bool{
		"email_verified":     emailVerified == 1,
		"freelancer_profile": hasProfile > 0,
		"profile_complete":   len(missing) == 0,
		"account_age":        ageDays >= 30,
		"two_factor":         s.totpEnabled(user.ID),
		"good_standing":      banned == 0 && upheld == 0,
		"identity_review":    identityVerified == 1,
	}
	eligible := true
	completed := 0
	for i := range criteria {
		d := done[criteria[i].Key]
		criteria[i].Done = &d
		if d {
			completed++
		} else if criteria[i].Key != "identity_review" {
			eligible = false
		}
		switch criteria[i].Key {
		case "profile_complete":
			if len(missing) > 0 {
				criteria[i].Detail += " Still missing: " + strings.Join(missing, ", ") + "."
			}
		case "account_age":
			criteria[i].Detail += fmt.Sprintf(" Your account is %d day(s) old.", ageDays)
		case "good_standing":
			if upheld > 0 {
				criteria[i].Detail += fmt.Sprintf(" You have %d upheld report(s).", upheld)
			}
		}
	}
	out["criteria"] = criteria
	out["progress"] = map[string]any{
		"signedIn":       true,
		"hasBadge":       identityVerified == 1,
		"eligible":       eligible && identityVerified == 0,
		"completed":      completed,
		"total":          len(criteria),
		"accountAgeDays": ageDays,
		"nextStep": func() string {
			switch {
			case identityVerified == 1:
				return "You already have the verified badge."
			case eligible:
				return "You meet every self-service criterion — request your identity review via Settings → Feedback."
			default:
				return "Finish the unchecked criteria above, then request a review via Settings → Feedback."
			}
		}(),
	}
	writeJSON(w, 200, out)
}
