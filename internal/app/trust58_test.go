package app

// Items 5-8: step-up, upload quota/compression, report targets,
// verified-badge criteria.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"testing"
	"time"
)

// enableTOTP runs the real setup/enable flow and returns the secret.
// Enabling consumes the current time-step, so the next fresh code is
// the +30s one (inside the ±1 window).
func enableTOTP(t *testing.T, c *testClient) string {
	t.Helper()
	status, body := c.do("POST", "/api/security/totp/setup",
		map[string]any{"password": "mango-tractor-42"}, "")
	if status != 200 {
		t.Fatalf("totp setup: %d %v", status, body)
	}
	secret := body["secret"].(string)
	code, err := totpCodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if status, body := c.do("POST", "/api/security/totp/enable",
		map[string]any{"code": code}, ""); status != 200 {
		t.Fatalf("totp enable: %d %v", status, body)
	}
	return secret
}

func freshTOTP(t *testing.T, s *Server, userID int64, secret string) string {
	t.Helper()
	// Simulate time passing so each step-up in a test gets a fresh
	// time-step (real codes are single-use per 30s window).
	_, _ = s.db.Exec(`UPDATE users SET totp_last_counter=-1 WHERE id=?`, userID)
	code, err := totpCodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestStepUpCashoutPasswordThenTOTP(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "stepup@test.chat", "Step Up")
	// Pass the cash-out eligibility gates (verified email, account age).
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1,created_at=datetime('now','-2 days') WHERE id=?`, user.userID)
	if status, body := user.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "10000"}, "dep-stepup"); status != 201 {
		t.Fatalf("deposit: %d %v", status, body)
	}
	// No password re-entry: refused with step-up flags, no money moves.
	status, body := user.do("POST", "/api/wallet/cashout",
		map[string]any{"amount": "2000"}, "cash-stepup-1")
	if status != 403 || body["stepUpRequired"] != true || body["totpRequired"] != false {
		t.Fatalf("cashout without password: %d %v", status, body)
	}
	status, _ = user.do("POST", "/api/wallet/cashout",
		map[string]any{"amount": "2000", "password": "wrong-password"}, "cash-stepup-1")
	if status != 403 {
		t.Fatalf("cashout wrong password: %d", status)
	}
	status, body = user.do("POST", "/api/wallet/cashout",
		map[string]any{"amount": "2000", "password": "mango-tractor-42"}, "cash-stepup-1")
	if status != 201 {
		t.Fatalf("cashout with password: %d %v", status, body)
	}
	cashoutID := int64(body["id"].(float64))
	// Idempotent replay needs no fresh step-up and moves nothing.
	status, body = user.do("POST", "/api/wallet/cashout",
		map[string]any{"amount": "2000"}, "cash-stepup-1")
	if status != 201 || int64(body["id"].(float64)) != cashoutID {
		t.Fatalf("cashout replay: %d %v", status, body)
	}
	if status, _ := user.do("POST", fmt.Sprintf("/api/wallet/cashout/%d/cancel", cashoutID),
		map[string]any{}, "cash-stepup-cancel"); status != 200 {
		t.Fatalf("cancel: %d", status)
	}

	// With 2FA on, the password alone no longer suffices.
	secret := enableTOTP(t, user)
	status, body = user.do("POST", "/api/wallet/cashout",
		map[string]any{"amount": "2000", "password": "mango-tractor-42"}, "cash-stepup-2")
	if status != 403 || body["totpRequired"] != true {
		t.Fatalf("cashout password-only with 2FA: %d %v", status, body)
	}
	code := freshTOTP(t, s, user.userID, secret)
	status, body = user.do("POST", "/api/wallet/cashout",
		map[string]any{"amount": "2000", "twoFactorCode": code}, "cash-stepup-2")
	if status != 201 {
		t.Fatalf("cashout with TOTP: %d %v", status, body)
	}
	// The same code cannot be replayed for a second cash-out.
	status, _ = user.do("POST", "/api/wallet/cashout",
		map[string]any{"amount": "1000", "twoFactorCode": code}, "cash-stepup-3")
	if status != 403 {
		t.Fatalf("cashout TOTP replay: %d, want 403", status)
	}
}

func TestStepUpPasswordAndEmailChangeRequireTOTP(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "stepup2@test.chat", "Step Two")
	secret := enableTOTP(t, user)

	// Correct current password but no TOTP code: refused.
	status, body := user.do("POST", "/api/security/change-password", map[string]any{
		"currentPassword": "mango-tractor-42", "newPassword": "Str0ng!Pass99",
		"confirmPassword": "Str0ng!Pass99",
	}, "")
	if status != 403 || body["totpRequired"] != true {
		t.Fatalf("change pw without TOTP: %d %v", status, body)
	}
	status, body = user.do("POST", "/api/security/change-password", map[string]any{
		"currentPassword": "mango-tractor-42", "newPassword": "Str0ng!Pass99",
		"confirmPassword": "Str0ng!Pass99",
		"twoFactorCode":   freshTOTP(t, s, user.userID, secret),
	}, "")
	if status != 200 {
		t.Fatalf("change pw with TOTP: %d %v", status, body)
	}

	// Email change: same rule (password is now the new one).
	status, body = user.do("POST", "/api/security/change-email", map[string]any{
		"password": "Str0ng!Pass99", "newEmail": "stepup2-new@test.chat",
	}, "")
	if status != 403 || body["totpRequired"] != true {
		t.Fatalf("change email without TOTP: %d %v", status, body)
	}
	status, body = user.do("POST", "/api/security/change-email", map[string]any{
		"password": "Str0ng!Pass99", "newEmail": "stepup2-new@test.chat",
		"twoFactorCode": freshTOTP(t, s, user.userID, secret),
	}, "")
	if status != 200 {
		t.Fatalf("change email with TOTP: %d %v", status, body)
	}
}

func uploadBytes(t *testing.T, c *testClient, path string, data []byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("image", "photo.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()
	req, err := http.NewRequest("POST", c.server.URL+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", c.server.URL) // KC-02: like a browser
	req.Header.Set("Cookie", c.cookie)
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

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x % 251), uint8(y % 241), uint8((x + y) % 239), 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUploadCompressionQuotaAndRejection(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "uploads@test.chat", "Uploader")

	// 3200x1600 JPEG is downscaled to <=1600 and recompressed.
	big := makeJPEG(t, 3200, 1600)
	status, body := uploadBytes(t, user, "/api/upload", big)
	if status != 201 || body["url"] == "" {
		t.Fatalf("upload: %d %v", status, body)
	}
	quota, _ := body["quota"].(map[string]any)
	if quota["usedToday"] != float64(1) || quota["dailyLimit"] != float64(dailyUploadCount) {
		t.Fatalf("quota in response: %v", quota)
	}
	var storedBytes, width, height int64
	if err := s.db.QueryRow(`SELECT stored_bytes,width,height FROM upload_events WHERE user_id=?`,
		user.userID).Scan(&storedBytes, &width, &height); err != nil {
		t.Fatal(err)
	}
	if width > 1600 || height > 1600 {
		t.Fatalf("stored dimensions %dx%d, want <=1600", width, height)
	}
	if storedBytes >= int64(len(big)) {
		t.Fatalf("stored %d bytes, original %d — not compressed", storedBytes, len(big))
	}

	// Non-image and over-dimension images are rejected, quota untouched.
	if status, _ := uploadBytes(t, user, "/api/upload", []byte("not an image at all")); status != 400 {
		t.Fatalf("text upload: %d, want 400", status)
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, maxImageDimension+1, 4))); err != nil {
		t.Fatal(err)
	}
	if status, body := uploadBytes(t, user, "/api/upload", pngBuf.Bytes()); status != 400 {
		t.Fatalf("over-dimension upload: %d %v, want 400", status, body)
	}

	// Daily count quota: fill today's allowance, next upload is 429.
	for i := 1; i < dailyUploadCount; i++ {
		if _, err := s.db.Exec(`INSERT INTO upload_events(user_id,kind,original_bytes) VALUES(?,'image',100)`,
			user.userID); err != nil {
			t.Fatal(err)
		}
	}
	small := makeJPEG(t, 64, 64)
	if status, body := uploadBytes(t, user, "/api/upload", small); status != 429 {
		t.Fatalf("over-quota upload: %d %v, want 429", status, body)
	}
	status, body = user.do("GET", "/api/me/upload-quota", nil, "")
	if status != 200 || body["usedToday"] != float64(dailyUploadCount) {
		t.Fatalf("quota endpoint: %d %v", status, body)
	}
}

func TestProcessImageUnits(t *testing.T) {
	if _, problem := processImage([]byte("hello"), 1600, 82); problem == "" {
		t.Fatal("text accepted as image")
	}
	// GIF passes through (animation preserved) with dimensions checked.
	gifHeader := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")
	img, problem := processImage(gifHeader, 1600, 82)
	if problem != "" || img.ext != ".gif" || img.width != 1 {
		t.Fatalf("gif: %v %+v", problem, img)
	}
	// Oversized byte count rejected before decode.
	if _, problem := processImage(make([]byte, maxUploadBytes+1), 1600, 82); problem == "" {
		t.Fatal("oversized accepted")
	}
}

func TestReportCommentWallAndListing(t *testing.T) {
	_, ts := newTestServer(t)
	admin := signup(t, ts, "admin58@test.chat", "Admin58") // first user = admin
	alice := signup(t, ts, "alice58@test.chat", "Alice58")
	bob := signup(t, ts, "bob58@test.chat", "Bob58")

	_, post := alice.do("POST", "/api/posts", map[string]any{"body": "hello"}, "")
	postID := int64(post["id"].(float64))
	if status, body := bob.do("POST", fmt.Sprintf("/api/posts/%d/comments", postID),
		map[string]any{"body": "spammy comment"}, ""); status != 201 {
		t.Fatalf("comment: %d %v", status, body)
	}
	_, comments := alice.doList("GET", fmt.Sprintf("/api/posts/%d/comments", postID))
	commentID := int64(comments[0].(map[string]any)["id"].(float64))

	_, listing := bob.do("POST", "/api/listings", map[string]any{
		"title": "Suspicious phone", "description": "pay outside", "priceNaira": 5000, "category": "electronics",
	}, "")
	listingID := int64(listing["id"].(float64))

	if status, _ := bob.do("POST", fmt.Sprintf("/api/users/%d/wall", alice.userID),
		map[string]any{"body": "wall spam"}, ""); status != 201 {
		t.Fatalf("wall: %d", status)
	}
	_, wall := alice.doList("GET", fmt.Sprintf("/api/users/%d/wall", alice.userID))
	wallID := int64(wall[0].(map[string]any)["id"].(float64))

	report := func(c *testClient, targetType string, id int64) (int, map[string]any) {
		return c.do("POST", "/api/reports", map[string]any{
			"targetType": targetType, "targetId": id, "reason": "spam", "details": "test",
		}, "")
	}
	var commentReportID, listingReportID int64
	for _, tc := range []struct {
		targetType string
		id         int64
	}{
		{"comment", commentID}, {"wall_comment", wallID}, {"listing", listingID},
	} {
		status, body := report(alice, tc.targetType, tc.id)
		if status != 201 {
			t.Fatalf("report %s: %d %v", tc.targetType, status, body)
		}
		switch tc.targetType {
		case "comment":
			commentReportID = int64(body["id"].(float64))
		case "listing":
			listingReportID = int64(body["id"].(float64))
		}
		// Duplicate open report is a conflict; own content is refused.
		if status, _ := report(alice, tc.targetType, tc.id); status != 409 {
			t.Fatalf("duplicate report %s: %d, want 409", tc.targetType, status)
		}
		if status, _ := report(bob, tc.targetType, tc.id); status != 400 {
			t.Fatalf("own-content report %s: %d, want 400", tc.targetType, status)
		}
	}

	// Admin remove_content hides the comment and the listing.
	for _, id := range []int64{commentReportID, listingReportID} {
		if status, body := admin.do("POST", fmt.Sprintf("/api/admin/reports/%d/action", id),
			map[string]any{"action": "remove_content"}, ""); status != 200 {
			t.Fatalf("remove_content %d: %d %v", id, status, body)
		}
	}
	if _, comments := alice.doList("GET", fmt.Sprintf("/api/posts/%d/comments", postID)); len(comments) != 0 {
		t.Fatalf("hidden comment still listed: %v", comments)
	}
	if _, listings := alice.doList("GET", "/api/listings"); len(listings) != 0 {
		t.Fatalf("hidden listing still listed: %v", listings)
	}
}

func TestVerifiedBadgeCriteriaAndProgress(t *testing.T) {
	s, ts := newTestServer(t)
	anon := &testClient{t: t, server: ts}
	status, body := anon.do("GET", "/api/public/verified-badge", nil, "")
	if status != 200 {
		t.Fatalf("public criteria: %d %v", status, body)
	}
	criteria, _ := body["criteria"].([]any)
	if len(criteria) != 7 {
		t.Fatalf("criteria = %v", criteria)
	}
	if _, hasProgress := body["progress"]; hasProgress {
		t.Fatal("anonymous response leaked progress")
	}
	if _, hasDone := criteria[0].(map[string]any)["done"]; hasDone {
		t.Fatal("anonymous criteria carry done flags")
	}

	user := signup(t, ts, "badge@test.chat", "Badge User")
	status, body = user.do("GET", "/api/public/verified-badge", nil, "")
	if status != 200 {
		t.Fatalf("signed-in criteria: %d %v", status, body)
	}
	progress, _ := body["progress"].(map[string]any)
	if progress["hasBadge"] != false || progress["eligible"] != false {
		t.Fatalf("fresh progress: %v", progress)
	}

	// Meet every self-service criterion except 2FA + identity review.
	if _, err := s.db.Exec(`UPDATE users SET email_verified=1,avatar_url='/uploads/x.jpg',
bio='Designer',location='Kano',created_at=datetime('now','-40 days') WHERE id=?`, user.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO freelancer_profiles(user_id,headline) VALUES(?,'Designer')`,
		user.userID); err != nil {
		t.Fatal(err)
	}
	_, body = user.do("GET", "/api/public/verified-badge", nil, "")
	progress = body["progress"].(map[string]any)
	if progress["eligible"] != false {
		t.Fatalf("eligible without 2FA: %v", progress)
	}
	enableTOTP(t, user)
	_, body = user.do("GET", "/api/public/verified-badge", nil, "")
	progress = body["progress"].(map[string]any)
	if progress["eligible"] != true || progress["hasBadge"] != false {
		t.Fatalf("eligible progress: %v", progress)
	}
	// Admin identity review is the final step.
	if _, err := s.db.Exec(`UPDATE freelancer_profiles SET identity_verified=1 WHERE user_id=?`,
		user.userID); err != nil {
		t.Fatal(err)
	}
	_, body = user.do("GET", "/api/public/verified-badge", nil, "")
	progress = body["progress"].(map[string]any)
	if progress["hasBadge"] != true || progress["completed"] != float64(7) {
		t.Fatalf("badged progress: %v", progress)
	}
}

func TestEXIFOrientationAndWebPDimensions(t *testing.T) {
	// Craft a JPEG with an EXIF orientation=6 (rotate 90 CW) APP1 segment.
	base := makeJPEG(t, 40, 20)
	exif := []byte("Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	segLen := len(exif) + 2
	withEXIF := append([]byte{0xff, 0xd8, 0xff, 0xe1, byte(segLen >> 8), byte(segLen)}, exif...)
	withEXIF = append(withEXIF, base[2:]...)
	if got := jpegEXIFOrientation(withEXIF); got != 6 {
		t.Fatalf("orientation = %d, want 6", got)
	}
	img, problem := processImage(withEXIF, 1600, 82)
	if problem != "" || img.width != 20 || img.height != 40 {
		t.Fatalf("oriented image: %q %dx%d, want 20x40", problem, img.width, img.height)
	}
	if got := jpegEXIFOrientation(base); got != 1 {
		t.Fatalf("no-EXIF orientation = %d, want 1", got)
	}
	// VP8X header: canvas 8000x8000 must be rejected on pixel cap.
	webp := make([]byte, 30)
	copy(webp, "RIFF\x16\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00")
	webp[24], webp[25], webp[26] = 0x3f, 0x1f, 0x00 // 7999+1
	webp[27], webp[28], webp[29] = 0x3f, 0x1f, 0x00
	if w, h, ok := webpDimensions(webp); !ok || w != 8000 || h != 8000 {
		t.Fatalf("webp dims %dx%d ok=%v", w, h, ok)
	}
	// DetectContentType needs the RIFF/WEBP signature only.
	if _, problem := processImage(webp, 1600, 82); problem == "" {
		t.Fatal("oversized webp accepted")
	}
}

func TestReportsMigrationWidensTargetTypes(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "migrate58@test.chat", "Migrate58")
	// Recreate the pre-item-7 reports table with a row in it.
	if _, err := s.db.Exec(`DROP TABLE reports`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TABLE reports(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  reporter_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  target_type TEXT NOT NULL, target_id INTEGER NOT NULL,
  target_user_id INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL,
  details TEXT NOT NULL DEFAULT '', snapshot TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open', admin_note TEXT NOT NULL DEFAULT '',
  resolved_by INTEGER NOT NULL DEFAULT 0, resolved_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  CHECK(target_type IN ('user','post','message','service','job')),
  CHECK(status IN ('open','actioned','dismissed')))`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO reports(reporter_id,target_type,target_id,reason,snapshot)
VALUES(?,'post',42,'spam','old snapshot')`, user.userID); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateTrust58(); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateTrust58(); err != nil {
		t.Fatalf("migrateTrust58 not idempotent: %v", err)
	}
	var snapshot string
	if err := s.db.QueryRow(`SELECT snapshot FROM reports WHERE target_id=42`).Scan(&snapshot); err != nil || snapshot != "old snapshot" {
		t.Fatalf("row lost in migration: %q %v", snapshot, err)
	}
	if _, err := s.db.Exec(`INSERT INTO reports(reporter_id,target_type,target_id,reason)
VALUES(?,'listing',7,'scam_fraud')`, user.userID); err != nil {
		t.Fatalf("listing report after migration: %v", err)
	}
}
