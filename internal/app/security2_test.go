package app

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// newSecurity2TestServer builds the full app (for signup/sessions), then
// mounts only the Batch A routes on a second mux sharing the same DB, so
// these tests pass whether or not the coordinator has wired
// migrateSecurity2/registerSecurity2Routes into migrate()/Handler() yet.
func newSecurity2TestServer(t *testing.T) (*Server, *httptest.Server, *httptest.Server) {
	t.Helper()
	s, mainTS := newTestServer(t)
	if err := s.migrateSecurity2(); err != nil {
		t.Fatal(err)
	}
	// Idempotent: a second run (as after coordinator wiring) must not fail.
	if err := s.migrateSecurity2(); err != nil {
		t.Fatalf("migrateSecurity2 not idempotent: %v", err)
	}
	mux := http.NewServeMux()
	s.registerSecurity2Routes(mux)
	secTS := httptest.NewServer(mux)
	t.Cleanup(secTS.Close)
	return s, mainTS, secTS
}

func secSignup(t *testing.T, mainTS, secTS *httptest.Server, email, name string) *testClient {
	t.Helper()
	c := signup(t, mainTS, email, name)
	c.server = secTS
	return c
}

func TestSecTOTPAndRecoveryCodes(t *testing.T) {
	s, mainTS, secTS := newSecurity2TestServer(t)
	user := secSignup(t, mainTS, secTS, "totp@test.chat", "Totp User")

	anon := &testClient{t: t, server: secTS}
	if status, _ := anon.do("GET", "/api/security/status", nil, ""); status != 401 {
		t.Fatalf("anon status = %d, want 401", status)
	}
	if status, _ := user.do("POST", "/api/security/totp/setup",
		map[string]any{"password": "wrongpass1"}, ""); status != 401 {
		t.Fatalf("setup with wrong password = %d, want 401", status)
	}
	status, body := user.do("POST", "/api/security/totp/setup",
		map[string]any{"password": "mango-tractor-42"}, "")
	if status != 200 || body["secret"] == "" || body["otpauthUrl"] == "" {
		t.Fatalf("setup: %d %v", status, body)
	}
	secret := body["secret"].(string)
	if status, _ := user.do("POST", "/api/security/totp/enable",
		map[string]any{"code": "000000"}, ""); status != 401 && status != 200 {
		t.Fatalf("enable wrong code = %d, want 401", status)
	} else if status == 200 {
		t.Skip("000000 happened to be the valid code this window")
	}
	code, err := totpCodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	status, body = user.do("POST", "/api/security/totp/enable", map[string]any{"code": code}, "")
	if status != 200 {
		t.Fatalf("enable: %d %v", status, body)
	}
	codes, ok := body["recoveryCodes"].([]any)
	if !ok || len(codes) != 10 {
		t.Fatalf("recovery codes = %v, want 10", body["recoveryCodes"])
	}
	if !s.totpEnabled(user.userID) {
		t.Fatal("totpEnabled false after enable")
	}
	// Replay of the just-used TOTP step must fail.
	if s.verifySecondFactor(user.userID, code) {
		t.Fatal("TOTP replay accepted")
	}
	// Recovery code: works exactly once.
	recovery := codes[0].(string)
	if !s.verifySecondFactor(user.userID, recovery) {
		t.Fatal("recovery code rejected")
	}
	if s.verifySecondFactor(user.userID, recovery) {
		t.Fatal("recovery code accepted twice")
	}
	if got := s.recoveryCodesRemaining(user.userID); got != 9 {
		t.Fatalf("recovery remaining = %d, want 9", got)
	}
	// Next time-step TOTP verifies (simulate via direct counter check).
	nextCode, _ := totpCodeAt(secret, time.Now().Add(31*time.Second))
	if _, ok := verifyTOTPCode(secret, nextCode, time.Now().Add(31*time.Second)); !ok {
		t.Fatal("next-step TOTP did not verify")
	}
	// Regenerate requires password AND a second factor while 2FA is on.
	if status, body := user.do("POST", "/api/security/recovery-codes/regenerate",
		map[string]any{"password": "mango-tractor-42"}, ""); status != 403 || body["totpRequired"] != true {
		t.Fatalf("regenerate password-only = %d %v, want 403 totpRequired", status, body)
	}
	status, body = user.do("POST", "/api/security/recovery-codes/regenerate",
		map[string]any{"password": "mango-tractor-42", "code": codes[2].(string)}, "")
	if status != 200 {
		t.Fatalf("regenerate: %d %v", status, body)
	}
	newCodes, ok := body["recoveryCodes"].([]any)
	if !ok || len(newCodes) != 10 {
		t.Fatalf("regenerated codes = %v, want 10", body["recoveryCodes"])
	}
	if s.verifySecondFactor(user.userID, codes[1].(string)) {
		t.Fatal("old recovery code still works after regenerate")
	}
	// Disable requires the password and a second factor.
	if status, _ := user.do("POST", "/api/security/totp/disable",
		map[string]any{"password": "wrongpass1", "code": newCodes[0].(string)}, ""); status != 401 {
		t.Fatalf("disable wrong password = %d, want 401", status)
	}
	if status, body := user.do("POST", "/api/security/totp/disable",
		map[string]any{"password": "mango-tractor-42"}, ""); status != 403 || body["totpRequired"] != true {
		t.Fatalf("disable password-only = %d %v, want 403 totpRequired", status, body)
	}
	if status, body := user.do("POST", "/api/security/totp/disable",
		map[string]any{"password": "mango-tractor-42", "code": newCodes[0].(string)}, ""); status != 200 || body["totpEnabled"] != false {
		t.Fatalf("disable: %d %v", status, body)
	}
	if s.totpEnabled(user.userID) || s.recoveryCodesRemaining(user.userID) != 0 {
		t.Fatal("2FA/recovery codes not cleared after disable")
	}
}

func TestSecBlockMuteReportAndAdminQueue(t *testing.T) {
	s, mainTS, secTS := newSecurity2TestServer(t)
	admin := secSignup(t, mainTS, secTS, "admin2@test.chat", "Admin")
	user := secSignup(t, mainTS, secTS, "reporter@test.chat", "Reporter")
	target := secSignup(t, mainTS, secTS, "target@test.chat", "Target")

	// Block + mute round-trips and helpers.
	if status, body := user.do("POST", "/api/security/blocks",
		map[string]any{"userId": target.userID}, ""); status != 200 {
		t.Fatalf("block: %d %v", status, body)
	}
	if !s.isBlocked(user.userID, target.userID) || !s.eitherBlocked(target.userID, user.userID) {
		t.Fatal("block helpers disagree with API")
	}
	if status, list := user.doList("GET", "/api/security/blocks"); status != 200 || len(list) != 1 {
		t.Fatalf("list blocks: %d %v", status, list)
	}
	if status, _ := user.do("POST", "/api/security/blocks",
		map[string]any{"userId": user.userID}, ""); status != 400 {
		t.Fatalf("block self = %d, want 400", status)
	}
	if status, _ := user.do("DELETE", "/api/security/blocks/999999", nil, ""); status != 404 {
		t.Fatalf("unblock missing = %d, want 404", status)
	}
	if status, _ := user.do("DELETE", "/api/security/blocks/"+itoa(target.userID), nil, ""); status != 200 {
		t.Fatalf("unblock = %d, want 200", status)
	}
	if s.isBlocked(user.userID, target.userID) {
		t.Fatal("still blocked after unblock")
	}
	if status, _ := user.do("POST", "/api/security/mutes",
		map[string]any{"username": "@" + usernameOf(t, s, target.userID)}, ""); status != 200 {
		t.Fatalf("mute by username = %d, want 200", status)
	}
	if !s.isMuted(user.userID, target.userID) {
		t.Fatal("mute helper disagrees")
	}
	if status, _ := user.do("DELETE", "/api/security/mutes/"+itoa(target.userID), nil, ""); status != 200 {
		t.Fatalf("unmute = %d, want 200", status)
	}

	// Reporting: validation, self-report, duplicate.
	if status, _ := user.do("POST", "/api/reports", map[string]any{
		"targetType": "user", "targetId": target.userID, "reason": "bogus"}, ""); status != 400 {
		t.Fatalf("bad reason = %d, want 400", status)
	}
	if status, _ := user.do("POST", "/api/reports", map[string]any{
		"targetType": "user", "targetId": user.userID, "reason": "spam"}, ""); status != 400 {
		t.Fatalf("self report = %d, want 400", status)
	}
	status, body := user.do("POST", "/api/reports", map[string]any{
		"targetType": "user", "targetId": target.userID, "reason": "scam_fraud",
		"details": "asked for payment off-platform"}, "")
	if status != 201 {
		t.Fatalf("report user: %d %v", status, body)
	}
	reportID := int64(body["id"].(float64))
	if status, _ := user.do("POST", "/api/reports", map[string]any{
		"targetType": "user", "targetId": target.userID, "reason": "spam"}, ""); status != 409 {
		t.Fatalf("duplicate report = %d, want 409", status)
	}
	// Message report by a non-participant must 404.
	res, err := s.db.Exec(`INSERT INTO messages(from_id,to_id,body) VALUES(?,?,?)`,
		target.userID, admin.userID, "secret message body")
	if err != nil {
		t.Fatal(err)
	}
	msgID, _ := res.LastInsertId()
	if status, _ := user.do("POST", "/api/reports", map[string]any{
		"targetType": "message", "targetId": msgID, "reason": "harassment"}, ""); status != 404 {
		t.Fatalf("non-participant message report = %d, want 404", status)
	}

	// Admin queue authz + warn action.
	if status, _ := user.do("GET", "/api/admin/reports", nil, ""); status != 403 {
		t.Fatalf("non-admin queue = %d, want 403", status)
	}
	anon := &testClient{t: t, server: secTS}
	if status, _ := anon.do("GET", "/api/admin/reports", nil, ""); status != 401 {
		t.Fatalf("anon queue = %d, want 401", status)
	}
	if status, _ := user.do("POST", "/api/admin/reports/"+itoa(reportID)+"/action",
		map[string]any{"action": "dismiss"}, ""); status != 403 {
		t.Fatalf("non-admin action = %d, want 403", status)
	}
	status, body = admin.do("GET", "/api/admin/reports?status=open", nil, "")
	if status != 200 || body["openCount"].(float64) != 1 {
		t.Fatalf("admin queue: %d %v", status, body)
	}
	reports := body["reports"].([]any)
	snapshot := reports[0].(map[string]any)["snapshot"].(string)
	if !strings.Contains(snapshot, "Target") {
		t.Fatalf("snapshot missing target identity: %q", snapshot)
	}
	if status, body := admin.do("POST", "/api/admin/reports/"+itoa(reportID)+"/action",
		map[string]any{"action": "warn", "note": "First warning"}, ""); status != 200 || body["status"] != "actioned" {
		t.Fatalf("warn action: %d %v", status, body)
	}
	var warnings int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM user_warnings WHERE user_id=?`, target.userID).Scan(&warnings)
	if warnings != 1 {
		t.Fatalf("warnings = %d, want 1", warnings)
	}
	if status, _ := admin.do("POST", "/api/admin/reports/"+itoa(reportID)+"/action",
		map[string]any{"action": "dismiss"}, ""); status != 409 {
		t.Fatalf("re-resolve = %d, want 409", status)
	}
	// Reporter sees the status.
	if status, list := user.doList("GET", "/api/reports/mine"); status != 200 ||
		len(list) != 1 || list[0].(map[string]any)["status"] != "actioned" {
		t.Fatalf("my reports: %d %v", status, list)
	}

	// remove_content hides a reported post.
	res, err = s.db.Exec(`INSERT INTO posts(author_id,body,audience) VALUES(?,?,'public')`,
		target.userID, "buy followers cheap")
	if err != nil {
		t.Fatal(err)
	}
	postID, _ := res.LastInsertId()
	status, body = user.do("POST", "/api/reports", map[string]any{
		"targetType": "post", "targetId": postID, "reason": "spam"}, "")
	if status != 201 {
		t.Fatalf("report post: %d %v", status, body)
	}
	postReport := int64(body["id"].(float64))
	if status, _ := admin.do("POST", "/api/admin/reports/"+itoa(postReport)+"/action",
		map[string]any{"action": "remove_content"}, ""); status != 200 {
		t.Fatalf("remove_content = %d, want 200", status)
	}
	var hidden int
	_ = s.db.QueryRow(`SELECT moderation_hidden FROM posts WHERE id=?`, postID).Scan(&hidden)
	if hidden != 1 {
		t.Fatal("post not moderation-hidden after remove_content")
	}

	// ban_user bans + revokes the target's sessions.
	res, err = s.db.Exec(`INSERT INTO services(freelancer_id,title,description,price_kobo,delivery_days)
VALUES(?,?,?,?,?)`, target.userID, "Guaranteed income", "scammy", 100000, 1)
	if err != nil {
		t.Fatal(err)
	}
	serviceID, _ := res.LastInsertId()
	status, body = user.do("POST", "/api/reports", map[string]any{
		"targetType": "service", "targetId": serviceID, "reason": "scam_fraud"}, "")
	if status != 201 {
		t.Fatalf("report service: %d %v", status, body)
	}
	svcReport := int64(body["id"].(float64))
	if status, body := admin.do("POST", "/api/admin/reports/"+itoa(svcReport)+"/action",
		map[string]any{"action": "ban_user"}, ""); status != 403 || body["stepUpRequired"] != true {
		t.Fatalf("ban_user without step-up = %d %v, want 403 stepUpRequired", status, body)
	}
	if status, _ := admin.do("POST", "/api/admin/reports/"+itoa(svcReport)+"/action",
		map[string]any{"action": "ban_user", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("ban_user = %d, want 200", status)
	}
	// Atomic claim: the same report cannot be actioned twice.
	if status, _ := admin.do("POST", "/api/admin/reports/"+itoa(svcReport)+"/action",
		map[string]any{"action": "dismiss"}, ""); status != 409 {
		t.Fatalf("second action on claimed report = %d, want 409", status)
	}
	var banned, targetSessions int
	_ = s.db.QueryRow(`SELECT is_banned FROM users WHERE id=?`, target.userID).Scan(&banned)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id=?`, target.userID).Scan(&targetSessions)
	if banned != 1 || targetSessions != 0 {
		t.Fatalf("banned=%d sessions=%d, want 1/0", banned, targetSessions)
	}
}

func TestSecExportPasswordPrivacyAndChecks(t *testing.T) {
	s, mainTS, secTS := newSecurity2TestServer(t)
	user := secSignup(t, mainTS, secTS, "exporter@test.chat", "Exporter")
	other := secSignup(t, mainTS, secTS, "other@test.chat", "Other")
	if _, err := s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`, user.userID, "MY-OWN-POST-MARKER"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`, other.userID, "OTHER-POST-MARKER"); err != nil {
		t.Fatal(err)
	}
	if status, body := user.do("POST", "/api/security/export", map[string]any{}, ""); status != 403 || body["stepUpRequired"] != true {
		t.Fatalf("export without step-up = %d %v, want 403 stepUpRequired", status, body)
	}
	status, body := user.do("POST", "/api/security/export",
		map[string]any{"password": "mango-tractor-42"}, "")
	if status != 200 {
		t.Fatalf("export: %d %v", status, body)
	}
	posts, _ := body["posts"].([]any)
	foundOwn, foundOther := false, false
	for _, p := range posts {
		b, _ := p.(map[string]any)["body"].(string)
		foundOwn = foundOwn || b == "MY-OWN-POST-MARKER"
		foundOther = foundOther || b == "OTHER-POST-MARKER"
	}
	if !foundOwn || foundOther {
		t.Fatalf("export own=%v other=%v, want true/false", foundOwn, foundOther)
	}
	profile := body["profile"].([]any)[0].(map[string]any)
	for _, secretKey := range []string{"password_hash", "totp_secret", "totp_pending_secret"} {
		if _, leaked := profile[secretKey]; leaked {
			t.Fatalf("export leaked %s", secretKey)
		}
	}
	anon := &testClient{t: t, server: secTS}
	if status, _ := anon.do("POST", "/api/security/export", map[string]any{"password": "mango-tractor-42"}, ""); status != 401 {
		t.Fatalf("anon export = %d, want 401", status)
	}

	// Password change: step-up, common blocklist, other-session revoke.
	second := &testClient{t: t, server: mainTS}
	if status, _ := second.do("POST", "/api/auth/login", map[string]any{
		"identifier": "exporter@test.chat", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("second login = %d", status)
	}
	if status, _ := user.do("POST", "/api/security/change-password", map[string]any{
		"currentPassword": "wrongpass1", "newPassword": "Str0ng!Pass99", "confirmPassword": "Str0ng!Pass99"}, ""); status != 401 {
		t.Fatalf("change pw wrong current = %d, want 401", status)
	}
	if status, _ := user.do("POST", "/api/security/change-password", map[string]any{
		"currentPassword": "mango-tractor-42", "newPassword": "Password123!", "confirmPassword": "Password123!"}, ""); status != 400 {
		t.Fatalf("change pw to common = %d, want 400", status)
	}
	if status, body := user.do("POST", "/api/security/change-password", map[string]any{
		"currentPassword": "mango-tractor-42", "newPassword": "Str0ng!Pass99",
		"confirmPassword": "Str0ng!Pass99"}, ""); status != 200 {
		t.Fatalf("change pw: %d %v", status, body)
	}
	if status, body := second.do("GET", "/api/me", nil, ""); status != 200 || body["user"] != nil {
		t.Fatalf("other session after pw change = %d %v, want guest probe 200 {user:null}", status, body)
	}
	userMain := &testClient{t: t, server: mainTS, cookie: user.cookie}
	if status, _ := userMain.do("GET", "/api/me", nil, ""); status != 200 {
		t.Fatalf("current session after pw change = %d, want 200", status)
	}

	// Privacy + login alerts validation and round-trip.
	if status, _ := user.do("PUT", "/api/security/privacy", map[string]any{
		"visibility": "everybody", "discoverable": true, "messagePolicy": "everyone"}, ""); status != 400 {
		t.Fatalf("bad privacy = %d, want 400", status)
	}
	if status, _ := user.do("PUT", "/api/security/privacy", map[string]any{
		"visibility": "friends", "discoverable": false, "messagePolicy": "friends"}, ""); status != 200 {
		t.Fatalf("put privacy = %d, want 200", status)
	}
	if p := s.privacyOf(user.userID); p.Visibility != "friends" || p.Discoverable || p.MessagePolicy != "friends" {
		t.Fatalf("privacyOf = %+v", p)
	}
	if status, _ := user.do("PUT", "/api/security/login-alerts", map[string]any{
		"enabled": true, "newDeviceOnly": true}, ""); status != 200 {
		t.Fatalf("put login alerts = %d, want 200", status)
	}
	if enabled, newOnly := s.loginAlertsEnabled(user.userID); !enabled || !newOnly {
		t.Fatal("login alert prefs not saved")
	}

	// Common-password + username checks (public, rate-limited).
	anon2 := &testClient{t: t, server: secTS}
	if status, body := anon2.do("POST", "/api/security/password-check",
		map[string]any{"password": "qwerty123"}, ""); status != 200 || body["common"] != true {
		t.Fatalf("password-check common: %d %v", status, body)
	}
	if status, body := anon2.do("POST", "/api/security/password-check",
		map[string]any{"password": "Str0ng!Pass99"}, ""); status != 200 || body["common"] != false || body["ok"] != true {
		t.Fatalf("password-check strong: %d %v", status, body)
	}
	for _, name := range []string{"admin", "adm1n", "kudicircle_official", "a_d_m_i_n"} {
		if status, body := anon2.do("GET", "/api/security/username-check?username="+name, nil, ""); status != 200 || body["available"] != false {
			t.Fatalf("username-check %q: %d %v, want unavailable", name, status, body)
		}
	}
	existing := usernameOf(t, s, user.userID)
	if status, body := anon2.do("GET", "/api/security/username-check?username="+existing, nil, ""); status != 200 || body["available"] != false {
		t.Fatalf("username-check taken %q: %d %v", existing, status, body)
	}
	if status, body := anon2.do("GET", "/api/security/username-check?username=brand_new_name_42", nil, ""); status != 200 || body["available"] != true {
		t.Fatalf("username-check fresh: %d %v", status, body)
	}

	// Device labels + sessions list.
	if got := deviceLabel("Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/120 Mobile Safari/537.36"); got != "Chrome on Android (Mobile)" {
		t.Fatalf("deviceLabel android = %q", got)
	}
	if got := deviceLabel("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120 Safari/537.36 Edg/120"); got != "Edge on Windows (Desktop)" {
		t.Fatalf("deviceLabel edge = %q", got)
	}
	if status, list := user.doList("GET", "/api/security/sessions"); status != 200 || len(list) == 0 ||
		list[0].(map[string]any)["device"] == "" {
		t.Fatalf("sessions: %d %v", status, list)
	}
}

func TestSecEmailChangeDeactivatePanicAndCheckup(t *testing.T) {
	s, mainTS, secTS := newSecurity2TestServer(t)
	user := secSignup(t, mainTS, secTS, "life@test.chat", "Life")

	// Checkup shape: 8 milestones, plus connected-accounts (9) when an
	// OAuth provider is configured. Every milestone deep-links to a
	// Security Center section via its target anchor.
	status, body := user.do("GET", "/api/security/checkup", nil, "")
	if status != 200 {
		t.Fatalf("checkup: %d %v", status, body)
	}
	items, _ := body["items"].([]any)
	maxScore, _ := body["maxScore"].(float64)
	if !((len(items) == 8 && maxScore == 90) || (len(items) == 9 && maxScore == 100)) {
		t.Fatalf("checkup items=%d maxScore=%v, want 8/90 or 9/100: %v", len(items), maxScore, body)
	}
	wantTargets := map[string]string{
		"email_verified": "security-email", "password_recent": "security-password",
		"totp": "security-2fa", "recovery_codes": "security-recovery",
		"passkey": "security-passkeys", "login_alerts": "security-login-alerts",
		"privacy": "security-privacy", "sessions": "security-sessions",
		"connected_accounts": "security-connected",
	}
	seen := map[string]bool{}
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		key, _ := it["key"].(string)
		if wantTargets[key] == "" || it["target"] != wantTargets[key] {
			t.Fatalf("checkup item %q target=%v, want %q", key, it["target"], wantTargets[key])
		}
		seen[key] = true
	}
	for _, key := range []string{"email_verified", "password_recent", "totp", "recovery_codes",
		"passkey", "login_alerts", "privacy", "sessions"} {
		if !seen[key] {
			t.Fatalf("checkup missing milestone %q: %v", key, body)
		}
	}

	// Email change: request endpoint + confirm with a known token row
	// (the real token only goes to the server log, like reset links).
	if status, _ := user.do("POST", "/api/security/change-email", map[string]any{
		"password": "wrongpass1", "newEmail": "new@test.chat"}, ""); status != 401 {
		t.Fatalf("email change wrong pw = %d, want 401", status)
	}
	if status, body := user.do("POST", "/api/security/change-email", map[string]any{
		"password": "mango-tractor-42", "newEmail": "New@Test.chat"}, ""); status != 200 {
		t.Fatalf("email change request: %d %v", status, body)
	}
	const confirmToken = "test-confirm-token-0123456789"
	if _, err := s.db.Exec(`INSERT INTO pending_email_changes(user_id,new_email,token_hash,expires_at)
VALUES(?,?,?,datetime('now','+1 hour'))`,
		user.userID, "new@test.chat", hashToken("email_change:"+confirmToken)); err != nil {
		t.Fatal(err)
	}
	anon := &testClient{t: t, server: secTS}
	if status, body := anon.do("POST", "/api/security/change-email/confirm",
		map[string]any{"token": confirmToken}, ""); status != 200 || body["email"] != "new@test.chat" {
		t.Fatalf("confirm email: %d %v", status, body)
	}
	if status, _ := anon.do("POST", "/api/security/change-email/confirm",
		map[string]any{"token": confirmToken}, ""); status != 400 {
		t.Fatalf("confirm token reuse = %d, want 400", status)
	}
	var email string
	var verified int
	_ = s.db.QueryRow(`SELECT email,email_verified FROM users WHERE id=?`, user.userID).Scan(&email, &verified)
	if email != "new@test.chat" || verified != 1 {
		t.Fatalf("email=%q verified=%d", email, verified)
	}

	// Email-change confirmation is a credential change: it revokes
	// all sessions, so sign in again before continuing.
	if status, _ := user.do("GET", "/api/security/status", nil, ""); status != 401 {
		t.Fatalf("status after email confirm = %d, want 401 (sessions revoked)", status)
	}
	user = &testClient{t: t, server: mainTS, userID: user.userID}
	if status, _ := user.do("POST", "/api/auth/login", map[string]any{
		"identifier": "new@test.chat", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("relogin after email confirm = %d", status)
	}
	user.server = secTS

	// Panic freeze revokes everything; release after fresh login.
	if status, _ := user.do("POST", "/api/security/panic-freeze",
		map[string]any{"password": "wrongpass1"}, ""); status != 401 {
		t.Fatalf("panic wrong pw = %d, want 401", status)
	}
	if status, body := user.do("POST", "/api/security/panic-freeze",
		map[string]any{"password": "mango-tractor-42"}, ""); status != 200 || body["walletFrozen"] != true {
		t.Fatalf("panic freeze: %d %v", status, body)
	}
	if !s.walletFrozen(user.userID) {
		t.Fatal("walletFrozen helper false after panic freeze")
	}
	if status, _ := user.do("GET", "/api/security/status", nil, ""); status != 401 {
		t.Fatalf("status after panic freeze = %d, want 401 (sessions revoked)", status)
	}
	relogin := &testClient{t: t, server: mainTS}
	if status, _ := relogin.do("POST", "/api/auth/login", map[string]any{
		"identifier": "new@test.chat", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("relogin after freeze = %d", status)
	}
	relogin.server = secTS
	if status, body := relogin.do("POST", "/api/security/panic-freeze/release",
		map[string]any{"password": "mango-tractor-42"}, ""); status != 200 || body["walletFrozen"] != false {
		t.Fatalf("release freeze: %d %v", status, body)
	}

	// Deactivate blocks the session; reactivate with credentials.
	if status, _ := relogin.do("POST", "/api/security/deactivate",
		map[string]any{"password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("deactivate = %d, want 200", status)
	}
	if !s.accountDeactivated(user.userID) {
		t.Fatal("accountDeactivated false after deactivate")
	}
	if status, _ := relogin.do("GET", "/api/security/status", nil, ""); status != 401 {
		t.Fatalf("status after deactivate = %d, want 401", status)
	}
	anon2 := &testClient{t: t, server: secTS}
	if status, _ := anon2.do("POST", "/api/security/reactivate", map[string]any{
		"identifier": "new@test.chat", "password": "wrongpass1"}, ""); status != 401 {
		t.Fatalf("reactivate wrong pw = %d, want 401", status)
	}
	if status, _ := anon2.do("POST", "/api/security/reactivate", map[string]any{
		"identifier": "new@test.chat", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("reactivate = %d, want 200", status)
	}
	if s.accountDeactivated(user.userID) {
		t.Fatal("still deactivated after reactivate")
	}

	// Security events recorded the journey.
	back := &testClient{t: t, server: mainTS}
	if status, _ := back.do("POST", "/api/auth/login", map[string]any{
		"identifier": "new@test.chat", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("login after reactivate = %d", status)
	}
	back.server = secTS
	status, list := back.doList("GET", "/api/security/events")
	if status != 200 || len(list) == 0 {
		t.Fatalf("events: %d %v", status, list)
	}
	kinds := map[string]bool{}
	for _, e := range list {
		kinds[e.(map[string]any)["kind"].(string)] = true
	}
	for _, want := range []string{"email_changed", "panic_freeze", "panic_freeze_released",
		"account_deactivated", "account_reactivated"} {
		if !kinds[want] {
			t.Fatalf("security event %q missing from %v", want, kinds)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func usernameOf(t *testing.T, s *Server, userID int64) string {
	t.Helper()
	var username string
	if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, userID).Scan(&username); err != nil {
		t.Fatal(err)
	}
	return username
}
