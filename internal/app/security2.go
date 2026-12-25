package app

// Batch A (features 1-20): account security & trust/safety.
// TOTP 2FA + recovery codes, security events, step-up password/email
// change, deactivation, data export, privacy settings, block/mute,
// reporting + admin moderation queue, common-password blocklist, session
// device labels, login-alert prefs, panic freeze, reserved/similar
// username guard, and a security checkup score.
//
// Coordinator integration (this file only adds migrateSecurity2 +
// registerSecurity2Routes; shared files are untouched):
//   - call s.migrateSecurity2() from migrate() and
//     s.registerSecurity2Routes(mux) from Handler().
//   - LOGIN 2FA: after password succeeds in login(), if
//     s.totpEnabled(u.ID) then require a code field and check
//     s.verifySecondFactor(u.ID, code) (TOTP or single-use recovery
//     code) before startSession; record events via
//     s.recordSecurityEventReq(r, u.ID, "login", "") /
//     "login_failed" / "login_2fa_failed", and honour login-alert prefs
//     (s.loginAlertsEnabled(u.ID)) by notifying/emailing on new device.
//   - DEACTIVATION: in login() and requireAuth(), reject when
//     s.accountDeactivated(userID) (sessions are already revoked at
//     deactivation time, so this mainly guards fresh logins).
//   - BLOCK/MUTE/PRIVACY enforcement in feed/messages/search:
//     s.eitherBlocked(a,b), s.isMuted(viewer,author),
//     s.privacyOf(userID) (visibility/discoverable/messagePolicy),
//     posts.moderation_hidden=1 and messages.moderation_hidden=1 must be
//     excluded from non-admin reads (admin remove-content sets them).
//   - WALLET: money routes should reject when s.walletFrozen(userID).
//   - SIGNUP/RESET: reject isCommonPassword(pw) (via passwordProblem) and usernames where
//     s.usernameGuardProblem(name, 0) != "". NOTE: the bundled list
//     contains "password123", which existing tests use as a fixture
//     password — update fixtures if wiring the blocklist into signup.
//
// Secrets: TOTP secrets are stored server-side only (needed to verify),
// recovery codes and email-change tokens only as SHA-256 hashes, and no
// secret/code/token/password is ever logged or returned after creation
// (recovery codes are shown exactly once, at generation).

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// --- migrations (additive only) ---

func (s *Server) migrateSecurity2() error {
	s.addColumn("users", "totp_secret", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "totp_pending_secret", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "totp_enabled", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "totp_last_counter", "INTEGER NOT NULL DEFAULT -1")
	s.addColumn("users", "deactivated_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "wallet_frozen", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "password_changed_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "privacy_visibility", "TEXT NOT NULL DEFAULT 'public'")
	s.addColumn("users", "privacy_discoverable", "INTEGER NOT NULL DEFAULT 1")
	s.addColumn("users", "privacy_message_policy", "TEXT NOT NULL DEFAULT 'everyone'")
	s.addColumn("users", "login_alerts", "INTEGER NOT NULL DEFAULT 1")
	s.addColumn("users", "login_alert_new_device_only", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("posts", "moderation_hidden", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("messages", "moderation_hidden", "INTEGER NOT NULL DEFAULT 0")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS security_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_security_events_user ON security_events(user_id,id DESC);
CREATE TABLE IF NOT EXISTS recovery_codes(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  code_hash TEXT NOT NULL UNIQUE,
  used_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_recovery_codes_user ON recovery_codes(user_id,used_at);
CREATE TABLE IF NOT EXISTS pending_email_changes(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  new_email TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  expires_at TEXT NOT NULL,
  used_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS user_blocks(
  blocker_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  blocked_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(blocker_id,blocked_id),
  CHECK(blocker_id <> blocked_id)
);
CREATE TABLE IF NOT EXISTS user_mutes(
  muter_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  muted_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(muter_id,muted_id),
  CHECK(muter_id <> muted_id)
);
CREATE TABLE IF NOT EXISTS reports(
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
);
CREATE INDEX IF NOT EXISTS idx_reports_status ON reports(status,id DESC);
CREATE INDEX IF NOT EXISTS idx_reports_reporter ON reports(reporter_id,id DESC);
CREATE TABLE IF NOT EXISTS user_warnings(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  admin_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  report_id INTEGER NOT NULL DEFAULT 0,
  message TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);`)
	return err
}

func (s *Server) registerSecurity2Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/security/status", s.requireAuth(s.secStatus))
	mux.HandleFunc("GET /api/security/checkup", s.requireAuth(s.secCheckup))
	mux.HandleFunc("POST /api/security/totp/setup", s.requireAuth(s.secTOTPSetup))
	mux.HandleFunc("POST /api/security/totp/enable", s.requireAuth(s.secTOTPEnable))
	mux.HandleFunc("POST /api/security/totp/disable", s.requireAuth(s.secTOTPDisable))
	mux.HandleFunc("POST /api/security/recovery-codes/regenerate", s.requireAuth(s.secRecoveryRegenerate))
	mux.HandleFunc("GET /api/security/events", s.requireAuth(s.secEvents))
	mux.HandleFunc("POST /api/security/change-password", s.requireAuth(s.secChangePassword))
	mux.HandleFunc("POST /api/security/change-email", s.requireAuth(s.secChangeEmail))
	mux.HandleFunc("POST /api/security/change-email/confirm", s.secConfirmEmailChange)
	mux.HandleFunc("POST /api/security/deactivate", s.requireAuth(s.secDeactivate))
	mux.HandleFunc("POST /api/security/reactivate", s.secReactivate)
	mux.HandleFunc("POST /api/security/export", s.requireAuth(s.secExport))
	mux.HandleFunc("GET /api/security/privacy", s.requireAuth(s.secGetPrivacy))
	mux.HandleFunc("PUT /api/security/privacy", s.requireAuth(s.secPutPrivacy))
	mux.HandleFunc("PATCH /api/security/privacy", s.requireAuth(s.secPutPrivacy))
	mux.HandleFunc("GET /api/security/blocks", s.requireAuth(s.secListBlocks))
	mux.HandleFunc("POST /api/security/blocks", s.requireAuth(s.secAddBlock))
	mux.HandleFunc("DELETE /api/security/blocks/{userId}", s.requireAuth(s.secRemoveBlock))
	mux.HandleFunc("GET /api/security/mutes", s.requireAuth(s.secListMutes))
	mux.HandleFunc("POST /api/security/mutes", s.requireAuth(s.secAddMute))
	mux.HandleFunc("DELETE /api/security/mutes/{userId}", s.requireAuth(s.secRemoveMute))
	mux.HandleFunc("POST /api/reports", s.requireAuth(s.secCreateReport))
	mux.HandleFunc("GET /api/reports/mine", s.requireAuth(s.secMyReports))
	mux.HandleFunc("GET /api/admin/reports", s.requireAuth(s.secAdminReports))
	mux.HandleFunc("POST /api/admin/reports/{id}/action", s.requireAuth(s.secAdminReportAction))
	mux.HandleFunc("POST /api/security/password-check", s.secPasswordCheck)
	mux.HandleFunc("GET /api/security/sessions", s.requireAuth(s.secSessions))
	mux.HandleFunc("GET /api/security/login-alerts", s.requireAuth(s.secGetLoginAlerts))
	mux.HandleFunc("PUT /api/security/login-alerts", s.requireAuth(s.secPutLoginAlerts))
	mux.HandleFunc("POST /api/security/panic-freeze", s.requireAuth(s.secPanicFreeze))
	mux.HandleFunc("POST /api/security/panic-freeze/release", s.requireAuth(s.secPanicFreezeRelease))
	mux.HandleFunc("GET /api/security/username-check", s.secUsernameCheck)
}

// --- shared helpers (also the coordinator integration surface) ---

func (s *Server) recordSecurityEvent(userID int64, kind, detail, ip, ua string) {
	if userID == 0 {
		return
	}
	if len(detail) > 300 {
		detail = detail[:300]
	}
	if len(ua) > 300 {
		ua = ua[:300]
	}
	_, _ = s.db.Exec(`INSERT INTO security_events(user_id,kind,detail,ip,user_agent) VALUES(?,?,?,?,?)`,
		userID, kind, detail, ip, ua)
}

func (s *Server) recordSecurityEventReq(r *http.Request, userID int64, kind, detail string) {
	s.recordSecurityEvent(userID, kind, detail, s.clientIP(r), r.UserAgent())
}

func (s *Server) verifyUserPassword(userID int64, pw string) bool {
	if pw == "" {
		return false
	}
	var hash string
	if err := s.db.QueryRow(`SELECT password_hash FROM users WHERE id=?`, userID).Scan(&hash); err != nil {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyBcryptHash), []byte(pw))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// stepUp verifies the current password for a sensitive action.
func (s *Server) stepUp(w http.ResponseWriter, r *http.Request, user *User, pw string) bool {
	if s.passkeyStepUpFresh(r, user.ID) {
		return true
	}
	limitKey := fmt.Sprintf("sec-stepup:%d", user.ID)
	if !s.rateLimitPeek(limitKey, 10, 15*time.Minute) {
		fail(w, 429, "too many attempts, please wait a few minutes")
		return false
	}
	if !s.verifyUserPassword(user.ID, pw) {
		s.rateLimitRecordFailure(limitKey)
		s.recordSecurityEventReq(r, user.ID, "step_up_failed", r.URL.Path)
		fail(w, 401, "current password is incorrect")
		return false
	}
	return true
}

func (s *Server) totpEnabled(userID int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT totp_enabled FROM users WHERE id=?`, userID).Scan(&n)
	return n == 1
}

func (s *Server) accountDeactivated(userID int64) bool {
	var at string
	_ = s.db.QueryRow(`SELECT deactivated_at FROM users WHERE id=?`, userID).Scan(&at)
	return at != ""
}

func (s *Server) walletFrozen(userID int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT wallet_frozen FROM users WHERE id=?`, userID).Scan(&n)
	return n == 1
}

func (s *Server) isBlocked(blockerID, blockedID int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM user_blocks WHERE blocker_id=? AND blocked_id=?`,
		blockerID, blockedID).Scan(&n)
	return n > 0
}

func (s *Server) eitherBlocked(a, b int64) bool {
	return a != b && (s.isBlocked(a, b) || s.isBlocked(b, a))
}

func (s *Server) isMuted(muterID, mutedID int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM user_mutes WHERE muter_id=? AND muted_id=?`,
		muterID, mutedID).Scan(&n)
	return n > 0
}

type privacySettings struct {
	Visibility    string `json:"visibility"`    // public|friends|private
	Discoverable  bool   `json:"discoverable"`  // appear in search/people lists
	MessagePolicy string `json:"messagePolicy"` // everyone|friends|none
}

func (s *Server) privacyOf(userID int64) privacySettings {
	p := privacySettings{Visibility: "public", Discoverable: true, MessagePolicy: "everyone"}
	var disc int
	if err := s.db.QueryRow(`SELECT privacy_visibility,privacy_discoverable,privacy_message_policy
FROM users WHERE id=?`, userID).Scan(&p.Visibility, &disc, &p.MessagePolicy); err == nil {
		p.Discoverable = disc == 1
	}
	return p
}

func (s *Server) loginAlertsEnabled(userID int64) (enabled, newDeviceOnly bool) {
	var a, b int
	_ = s.db.QueryRow(`SELECT login_alerts,login_alert_new_device_only FROM users WHERE id=?`, userID).Scan(&a, &b)
	return a == 1, b == 1
}

// revokeOtherSessions deletes every session except the caller's current one.
func (s *Server) revokeOtherSessions(r *http.Request, userID int64) {
	current := ""
	if c, err := r.Cookie(sessionCookie); err == nil {
		current = c.Value
	}
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND token NOT IN (?,?)`,
		userID, current, sessionTokenHash(current))
}

func (s *Server) revokeAllSessions(userID int64) {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
}

// --- 1. TOTP 2FA (RFC 6238, HMAC-SHA1, 30s step, 6 digits) ---

var totpBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func totpCodeForCounter(secret []byte, counter int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[offset])&0x7f)<<24 | uint32(sum[offset+1])<<16 |
		uint32(sum[offset+2])<<8 | uint32(sum[offset+3])
	return fmt.Sprintf("%06d", code%1000000)
}

// normalizeTOTPSecret tolerates how authenticator apps and humans
// present base32 secrets: lower case, grouped with spaces or hyphens,
// and optional padding.
func normalizeTOTPSecret(secretB32 string) string {
	secretB32 = strings.ToUpper(strings.TrimSpace(secretB32))
	secretB32 = strings.NewReplacer(" ", "", "-", "", "=", "").Replace(secretB32)
	return secretB32
}

func decodeTOTPSecret(secretB32 string) ([]byte, error) {
	return totpBase32.DecodeString(normalizeTOTPSecret(secretB32))
}

func totpCodeAt(secretB32 string, t time.Time) (string, error) {
	secret, err := decodeTOTPSecret(secretB32)
	if err != nil {
		return "", err
	}
	return totpCodeForCounter(secret, t.Unix()/30), nil
}

// otpauthURL builds the standard Key URI (otpauth://) that every
// authenticator app understands — Google Authenticator, Microsoft
// Authenticator, Authy, 1Password, Bitwarden, FreeOTP, etc.
// SHA1 / 6 digits / 30s period is the universally supported profile;
// the label is "Issuer:account" with each part path-escaped (the
// colon separator stays literal) and issuer repeated as a parameter.
func otpauthURL(username, secret string) string {
	label := "KudiCircle:" + url.PathEscape(username)
	q := url.Values{}
	q.Set("secret", normalizeTOTPSecret(secret))
	q.Set("issuer", "KudiCircle")
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// verifyTOTPCode checks code against the ±1 step window and returns the
// matched counter (for replay prevention).
func verifyTOTPCode(secretB32, code string, now time.Time) (int64, bool) {
	// Apps display codes grouped ("123 456"); accept spaces/hyphens.
	code = strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(code))
	if len(code) != 6 {
		return 0, false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	secret, err := decodeTOTPSecret(secretB32)
	if err != nil || len(secret) == 0 {
		return 0, false
	}
	counter := now.Unix() / 30
	for _, delta := range []int64{0, -1, 1} {
		candidate := totpCodeForCounter(secret, counter+delta)
		if subtle.ConstantTimeCompare([]byte(candidate), []byte(code)) == 1 {
			return counter + delta, true
		}
	}
	return 0, false
}

// verifyTOTPForUser verifies a TOTP code for an enabled account and
// rejects replays of an already-used time step.
func (s *Server) verifyTOTPForUser(userID int64, code string) bool {
	var stored string
	var enabled int
	var last int64
	if err := s.db.QueryRow(`SELECT totp_secret,totp_enabled,totp_last_counter FROM users WHERE id=?`,
		userID).Scan(&stored, &enabled, &last); err != nil || enabled != 1 || stored == "" {
		return false
	}
	secret, err := decryptTOTPSecret(stored)
	if err != nil || secret == "" {
		return false
	}
	counter, ok := verifyTOTPCode(secret, code, time.Now())
	if !ok || counter <= last {
		return false
	}
	res, err := s.db.Exec(`UPDATE users SET totp_last_counter=? WHERE id=? AND totp_last_counter<?`,
		counter, userID, counter)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	if n == 1 && stored == secret {
		// Legacy plaintext: opportunistically encrypt at rest when a
		// key is configured (no-op otherwise). Best effort only.
		if enc, err := encryptTOTPSecret(secret); err == nil && enc != stored {
			_, _ = s.db.Exec(`UPDATE users SET totp_secret=? WHERE id=? AND totp_secret=?`,
				enc, userID, stored)
		}
	}
	return n == 1
}

// verifySecondFactor accepts a TOTP code or a single-use recovery code.
// This is the login-flow hook for the coordinator.
func (s *Server) verifySecondFactor(userID int64, code string) bool {
	code = strings.TrimSpace(code)
	if code == "" {
		return false
	}
	if s.verifyTOTPForUser(userID, code) {
		return true
	}
	return s.consumeRecoveryCode(userID, code)
}

func (s *Server) secTOTPSetup(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if s.totpEnabled(user.ID) {
		fail(w, 409, "two-factor authentication is already enabled — disable it first to set up a new authenticator")
		return
	}
	var hasPassword int
	_ = s.db.QueryRow(`SELECT has_password FROM users WHERE id=?`, user.ID).Scan(&hasPassword)
	if hasPassword != 1 {
		// Social-only accounts have no password to step up with yet;
		// setting one is Getting Started step 5 and unlocks 2FA setup.
		fail(w, 409, "set up a password first (Settings → Security → Password), then turn on 2FA")
		return
	}
	if !s.stepUp(w, r, user, in.Password) {
		return
	}
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		fail(w, 500, "could not start 2FA setup")
		return
	}
	secret := totpBase32.EncodeToString(raw)
	storedPending, encErr := encryptTOTPSecret(secret)
	if encErr != nil {
		fail(w, 500, "could not start 2FA setup")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET totp_pending_secret=?,totp_pending_at=datetime('now') WHERE id=?`, storedPending, user.ID); err != nil {
		fail(w, 500, "could not start 2FA setup")
		return
	}
	otpauth := otpauthURL(user.Username, secret)
	qrSVG, qrErr := qrCodeSVGLabeled(otpauth, "KudiCircle two-factor authentication QR code")
	if qrErr != nil {
		qrSVG = "" // manual secret entry below still works
	}
	s.recordSecurityEventReq(r, user.ID, "totp_setup_started", "")
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{
		"secret": secret, "otpauthUrl": otpauth, "qrSvg": qrSVG,
		"issuer": "KudiCircle", "account": user.Username,
		"algorithm": "SHA1", "digits": 6, "period": 30,
		"message": "Scan the QR code with your authenticator app (or enter the secret manually), then confirm with a 6-digit code to enable 2FA.",
	})
}

func (s *Server) secTOTPEnable(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Code string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("sec-totp-enable:%d", user.ID), 10, 15*time.Minute) {
		fail(w, 429, "too many attempts, please wait a few minutes")
		return
	}
	if s.totpEnabled(user.ID) {
		fail(w, 409, "two-factor authentication is already enabled")
		return
	}
	var storedPending, pendingAt string
	_ = s.db.QueryRow(`SELECT totp_pending_secret,COALESCE(totp_pending_at,'') FROM users WHERE id=?`, user.ID).
		Scan(&storedPending, &pendingAt)
	if storedPending == "" {
		fail(w, 400, "start 2FA setup first")
		return
	}
	// Pending secrets expire after 15 minutes (a leaked setup secret
	// must not stay enrolable forever).
	if pendingAt == "" || pendingAt <= time.Now().UTC().Add(-15*time.Minute).Format("2006-01-02 15:04:05") {
		_, _ = s.db.Exec(`UPDATE users SET totp_pending_secret='',totp_pending_at='' WHERE id=?`, user.ID)
		fail(w, 400, "this 2FA setup has expired — start setup again")
		return
	}
	pending, decErr := decryptTOTPSecret(storedPending)
	if decErr != nil || pending == "" {
		fail(w, 500, "could not enable 2FA")
		return
	}
	counter, ok := verifyTOTPCode(pending, in.Code, time.Now())
	if !ok {
		s.recordSecurityEventReq(r, user.ID, "totp_enable_failed", "")
		fail(w, 401, "that code is incorrect or expired — check your authenticator app and try again")
		return
	}
	storedSecret, encErr := encryptTOTPSecret(pending)
	if encErr != nil {
		fail(w, 500, "could not enable 2FA")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET totp_secret=?,totp_pending_secret='',totp_pending_at='',totp_enabled=1,totp_last_counter=? WHERE id=?`,
		storedSecret, counter, user.ID); err != nil {
		fail(w, 500, "could not enable 2FA")
		return
	}
	codes, err := s.generateRecoveryCodes(user.ID)
	if err != nil {
		fail(w, 500, "2FA enabled but recovery codes could not be created — regenerate them from Security")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "totp_enabled", "")
	writeJSON(w, 200, map[string]any{
		"ok": true, "totpEnabled": true, "recoveryCodes": codes,
		"message": "2FA is on. Save these recovery codes somewhere safe — they are shown only once.",
	})
}

func (s *Server) secTOTPDisable(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password      string `json:"password"`
		Code          string `json:"code"`
		TOTPCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.totpEnabled(user.ID) {
		fail(w, 409, "two-factor authentication is not enabled")
		return
	}
	if !s.stepUp(w, r, user, in.Password) {
		return
	}
	// Password alone must not strip 2FA (stolen password + session):
	// a fresh TOTP or recovery code is required while 2FA is on.
	code := in.Code
	if code == "" {
		code = in.TOTPCode
	}
	if code == "" {
		code = in.TwoFactorCode
	}
	if !s.checkTOTPIfEnabled(w, r, user, "totp_disable", code) {
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET totp_secret='',totp_pending_secret='',totp_pending_at='',totp_enabled=0,totp_last_counter=-1 WHERE id=?`,
		user.ID); err != nil {
		fail(w, 500, "could not disable 2FA")
		return
	}
	_, _ = s.db.Exec(`DELETE FROM recovery_codes WHERE user_id=?`, user.ID)
	s.revokeOtherSessions(r, user.ID)
	s.invalidateAuthTokens(user.ID)
	s.recordSecurityEventReq(r, user.ID, "totp_disabled", "other sessions signed out")
	writeJSON(w, 200, map[string]any{"ok": true, "totpEnabled": false})
}

// --- 2. Recovery codes (hashed, single-use, shown once) ---

const recoveryAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func normalizeRecoveryCode(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	code = strings.ReplaceAll(code, "-", "")
	code = strings.ReplaceAll(code, " ", "")
	return code
}

func recoveryCodeHash(userID int64, code string) string {
	return hashToken(fmt.Sprintf("recovery:%d:%s", userID, normalizeRecoveryCode(code)))
}

func (s *Server) generateRecoveryCodes(userID int64) ([]string, error) {
	if _, err := s.db.Exec(`DELETE FROM recovery_codes WHERE user_id=?`, userID); err != nil {
		return nil, err
	}
	codes := make([]string, 0, 10)
	for len(codes) < 10 {
		raw := make([]byte, 12)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		chars := make([]byte, 12)
		for i, b := range raw {
			chars[i] = recoveryAlphabet[int(b)%len(recoveryAlphabet)]
		}
		code := string(chars[0:4]) + "-" + string(chars[4:8]) + "-" + string(chars[8:12])
		if _, err := s.db.Exec(`INSERT INTO recovery_codes(user_id,code_hash) VALUES(?,?)`,
			userID, recoveryCodeHash(userID, code)); err != nil {
			continue // hash collision: regenerate
		}
		codes = append(codes, code)
	}
	return codes, nil
}

func (s *Server) consumeRecoveryCode(userID int64, code string) bool {
	if len(normalizeRecoveryCode(code)) != 12 {
		return false
	}
	res, err := s.db.Exec(`UPDATE recovery_codes SET used_at=datetime('now')
WHERE user_id=? AND code_hash=? AND used_at=''`, userID, recoveryCodeHash(userID, code))
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

func (s *Server) recoveryCodesRemaining(userID int64) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE user_id=? AND used_at=''`, userID).Scan(&n)
	return n
}

func (s *Server) secRecoveryRegenerate(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password      string `json:"password"`
		Code          string `json:"code"`
		TOTPCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.totpEnabled(user.ID) {
		fail(w, 409, "enable two-factor authentication first")
		return
	}
	if !s.stepUp(w, r, user, in.Password) {
		return
	}
	code := in.Code
	if code == "" {
		code = in.TOTPCode
	}
	if code == "" {
		code = in.TwoFactorCode
	}
	if !s.checkTOTPIfEnabled(w, r, user, "recovery_regenerate", code) {
		return
	}
	codes, err := s.generateRecoveryCodes(user.ID)
	if err != nil {
		fail(w, 500, "could not create recovery codes")
		return
	}
	s.revokeOtherSessions(r, user.ID)
	s.recordSecurityEventReq(r, user.ID, "recovery_codes_regenerated", "previous codes invalidated; other sessions signed out")
	writeJSON(w, 200, map[string]any{
		"ok": true, "recoveryCodes": codes,
		"message": "New recovery codes created; your old codes no longer work. They are shown only once.",
	})
}

// --- status, 3. security events, 20. checkup ---

func (s *Server) secStatus(w http.ResponseWriter, r *http.Request, user *User) {
	alerts, newDeviceOnly := s.loginAlertsEnabled(user.ID)
	var hasPassword int
	_ = s.db.QueryRow(`SELECT has_password FROM users WHERE id=?`, user.ID).Scan(&hasPassword)
	writeJSON(w, 200, map[string]any{
		"hasPassword":            hasPassword == 1,
		"totpEnabled":            s.totpEnabled(user.ID),
		"passkeyCount":           s.passkeyCount(user.ID),
		"recoveryCodesRemaining": s.recoveryCodesRemaining(user.ID),
		"emailVerified":          user.EmailVerified,
		"email":                  user.Email,
		"deactivated":            s.accountDeactivated(user.ID),
		"walletFrozen":           s.walletFrozen(user.ID),
		"privacy":                s.privacyOf(user.ID),
		"loginAlerts":            map[string]any{"enabled": alerts, "newDeviceOnly": newDeviceOnly},
	})
}

func (s *Server) secEvents(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT id,kind,detail,ip,user_agent,created_at
FROM security_events WHERE user_id=? ORDER BY id DESC LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not list security events")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var kind, detail, ip, ua, created string
		if rows.Scan(&id, &kind, &detail, &ip, &ua, &created) == nil {
			out = append(out, map[string]any{
				"id": id, "kind": kind, "detail": detail, "ip": ip,
				"device": deviceLabel(ua), "userAgent": ua, "createdAt": created,
			})
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) secCheckup(w http.ResponseWriter, r *http.Request, user *User) {
	type item struct {
		Key       string `json:"key"`
		Label     string `json:"label"`
		Done      bool   `json:"done"`
		Points    int    `json:"points"`
		MaxPoints int    `json:"maxPoints"`
		Hint      string `json:"hint"`
		// Target is the Security Center section anchor this milestone
		// deep-links to (tappable rows scroll + highlight it).
		Target string `json:"target"`
	}
	alerts, _ := s.loginAlertsEnabled(user.ID)
	privacy := s.privacyOf(user.ID)
	privacyHardened := privacy.Visibility != "public" || !privacy.Discoverable || privacy.MessagePolicy != "everyone"
	var pwChanged string
	_ = s.db.QueryRow(`SELECT password_changed_at FROM users WHERE id=?`, user.ID).Scan(&pwChanged)
	pwRecent := false
	if t, err := time.Parse("2006-01-02 15:04:05", pwChanged); err == nil {
		pwRecent = time.Since(t) < 180*24*time.Hour
	}
	var sessions int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id=? AND expires_at > datetime('now')`,
		user.ID).Scan(&sessions)
	// Connected accounts only count when a provider is actually
	// configured (or already linked) — otherwise the milestone could
	// never be completed and its section is hidden in the UI.
	var linkedAccounts int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM oauth_identities WHERE user_id=?`, user.ID).Scan(&linkedAccounts)
	anyProvider := linkedAccounts > 0
	for _, key := range oauthProviderOrder {
		if _, _, configured := oauthCredentials(key); configured {
			anyProvider = true
		}
	}
	items := []item{
		{"email_verified", "Email verified", user.EmailVerified, 0, 15, "Verify your email so you can recover your account.", "security-email"},
		{"password_recent", "Password changed in the last 6 months", pwRecent, 0, 10, "Change your password if it is old or reused elsewhere.", "security-password"},
		{"totp", "Two-factor authentication (2FA) on", s.totpEnabled(user.ID), 0, 25, "Add an authenticator app code at sign-in.", "security-2fa"},
		{"recovery_codes", "Recovery codes available", s.recoveryCodesRemaining(user.ID) > 0, 0, 10, "Save recovery codes in case you lose your authenticator.", "security-recovery"},
		{"passkey", "Passkey added (fingerprint, face or PIN)", s.passkeyCount(user.ID) > 0, 0, 10, "Add a passkey for phishing-proof sign-in.", "security-passkeys"},
		{"login_alerts", "Login alerts on", alerts, 0, 10, "Get told about new sign-ins.", "security-login-alerts"},
		{"privacy", "Privacy tightened beyond defaults", privacyHardened, 0, 5, "Limit who can find you or message you.", "security-privacy"},
		{"sessions", "Few active sessions (3 or fewer)", sessions <= 3, 0, 5, "Sign out devices you no longer use.", "security-sessions"},
	}
	if anyProvider {
		items = append(items, item{"connected_accounts", "Connected account linked (Google, GitHub…)",
			linkedAccounts > 0, 0, 10, "Link Google or GitHub for another way to sign in.", "security-connected"})
	}
	score, max := 0, 0
	for i := range items {
		max += items[i].MaxPoints
		if items[i].Done {
			items[i].Points = items[i].MaxPoints
			score += items[i].Points
		}
	}
	// Grade by percentage so it stays fair when the connected-accounts
	// milestone is omitted (max 90 instead of 100).
	pct := 0
	if max > 0 {
		pct = score * 100 / max
	}
	grade := "needs attention"
	switch {
	case pct >= 85:
		grade = "strong"
	case pct >= 60:
		grade = "good"
	case pct >= 35:
		grade = "fair"
	}
	writeJSON(w, 200, map[string]any{
		"score": score, "maxScore": max, "grade": grade, "items": items,
		"walletFrozen": s.walletFrozen(user.ID), "deactivated": s.accountDeactivated(user.ID),
	})
}

// --- 4. Change password (step-up + revoke other sessions) ---

func (s *Server) secChangePassword(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
		ConfirmPassword string `json:"confirmPassword"`
		// Step-up (item 5): fresh TOTP code, required when 2FA is on.
		TwoFactorCode string `json:"twoFactorCode"`
		TOTPCode      string `json:"totpCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if in.ConfirmPassword == "" || in.ConfirmPassword != in.NewPassword {
		fail(w, 400, "passwords do not match")
		return
	}
	// Social-only accounts have no current password to step up with.
	var hasPassword int
	_ = s.db.QueryRow(`SELECT has_password FROM users WHERE id=?`, user.ID).Scan(&hasPassword)
	if hasPassword == 0 {
		fail(w, 400, "you have no password yet — set one up first under Password in Security settings")
		return
	}
	if in.NewPassword == in.CurrentPassword {
		fail(w, 400, "new password must be different from your current password")
		return
	}
	if msg := passwordProblem(in.NewPassword, user.Email, user.Username); msg != "" {
		fail(w, 400, msg)
		return
	}
	if isCommonPassword(in.NewPassword) {
		fail(w, 400, "that password is too common — choose something less guessable")
		return
	}
	if !s.stepUp(w, r, user, in.CurrentPassword) {
		return
	}
	code := in.TwoFactorCode
	if code == "" {
		code = in.TOTPCode
	}
	if !s.checkTOTPIfEnabled(w, r, user, "password_change", code) {
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		fail(w, 500, "could not change password")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET password_hash=?,has_password=1,password_changed_at=datetime('now') WHERE id=?`,
		string(hash), user.ID); err != nil {
		fail(w, 500, "could not change password")
		return
	}
	s.revokeOtherSessions(r, user.ID)
	s.invalidateAuthTokens(user.ID)
	s.recordSecurityEventReq(r, user.ID, "password_changed", "other sessions signed out")
	writeJSON(w, 200, map[string]any{"ok": true, "message": "Password changed. Other devices have been signed out."})
}

// --- 5. Change email (confirmation token, hashed, expiring) ---

const emailChangeTTL = 24 * time.Hour

func (s *Server) secChangeEmail(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password string `json:"password"`
		NewEmail string `json:"newEmail"`
		// Step-up (item 5): fresh TOTP code, required when 2FA is on.
		TwoFactorCode string `json:"twoFactorCode"`
		TOTPCode      string `json:"totpCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	newEmail := normalizeEmail(in.NewEmail)
	if !validEmail(newEmail) {
		fail(w, 400, "please enter a valid email address")
		return
	}
	if newEmail == normalizeEmail(user.Email) {
		fail(w, 400, "that is already your email address")
		return
	}
	base, baseOK := s.authLinkBase(r)
	if !baseOK {
		fail(w, 503, "email links are not configured correctly on the server — please contact support")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("sec-email-change:%d", user.ID), 5, time.Hour) {
		fail(w, 429, "too many email-change requests, please try later")
		return
	}
	if !s.stepUp(w, r, user, in.Password) {
		return
	}
	var taken int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE lower(trim(email))=? AND id<>?`,
		newEmail, user.ID).Scan(&taken)
	if taken > 0 {
		fail(w, 409, "that email address is already in use")
		return
	}
	code := in.TwoFactorCode
	if code == "" {
		code = in.TOTPCode
	}
	if !s.checkTOTPIfEnabled(w, r, user, "email_change", code) {
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		fail(w, 500, "could not start email change")
		return
	}
	token := fmt.Sprintf("%x", raw)
	_, _ = s.db.Exec(`UPDATE pending_email_changes SET used_at=datetime('now') WHERE user_id=? AND used_at=''`, user.ID)
	expires := time.Now().Add(emailChangeTTL).UTC().Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`INSERT INTO pending_email_changes(user_id,new_email,token_hash,expires_at) VALUES(?,?,?,?)`,
		user.ID, newEmail, hashToken("email_change:"+token), expires); err != nil {
		fail(w, 500, "could not start email change")
		return
	}
	// Same delivery plug-in as reset/verify: server log until SMTP exists.
	sendAuthEmail(newEmail, "Confirm your new KudiCircle email",
		base+"/?emailChange="+token)
	sendAuthEmail(user.Email, "KudiCircle email change requested",
		base+"/")
	s.recordSecurityEventReq(r, user.ID, "email_change_requested", "confirmation sent to new address")
	writeJSON(w, 200, map[string]any{
		"ok":      true,
		"message": "Confirmation link sent to the new address — check its inbox (and spam). It expires in 24 hours; your email does not change until you confirm.",
	})
}

func (s *Server) secConfirmEmailChange(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Token) == "" {
		fail(w, 400, "invalid request")
		return
	}
	if !s.rateLimitAuth("sec-email-confirm:"+s.clientIP(r), 20, time.Hour) {
		fail(w, 429, "too many attempts, please try later")
		return
	}
	var id, userID int64
	var newEmail string
	err := s.db.QueryRow(`SELECT id,user_id,new_email FROM pending_email_changes
WHERE token_hash=? AND used_at='' AND expires_at > datetime('now')`,
		hashToken("email_change:"+strings.TrimSpace(in.Token))).Scan(&id, &userID, &newEmail)
	if err != nil {
		fail(w, 400, "this confirmation link is invalid or has expired — request a new one")
		return
	}
	var taken int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE lower(trim(email))=? AND id<>?`,
		newEmail, userID).Scan(&taken)
	if taken > 0 {
		fail(w, 409, "that email address is now in use by another account")
		return
	}
	res, err := s.db.Exec(`UPDATE pending_email_changes SET used_at=datetime('now') WHERE id=? AND used_at=''`, id)
	if err != nil {
		fail(w, 500, "could not confirm email change")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		fail(w, 400, "this confirmation link is invalid or has expired — request a new one")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET email=?,email_verified=1 WHERE id=?`, newEmail, userID); err != nil {
		fail(w, 409, "that email address is already in use")
		return
	}
	// Credential change: every existing session and outstanding
	// auth token dies; the user signs in fresh with the new email.
	s.revokeAllSessions(userID)
	s.invalidateAuthTokens(userID)
	s.recordSecurityEventReq(r, userID, "email_changed", "email address updated and verified; sessions revoked")
	writeJSON(w, 200, map[string]any{"ok": true, "email": newEmail,
		"message": "Email updated. Use the new address (or your username) to sign in."})
}

// --- 6. Deactivate / reactivate ---

func (s *Server) secDeactivate(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password string `json:"password"`
		TOTPCode string `json:"totpCode"`
		Code     string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if in.TOTPCode == "" {
		in.TOTPCode = in.Code
	}
	if !s.stepUp(w, r, user, in.Password) {
		return
	}
	if !s.checkTOTPIfEnabled(w, r, user, "deactivate", in.TOTPCode) {
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET deactivated_at=datetime('now'),last_seen='' WHERE id=?`, user.ID); err != nil {
		fail(w, 500, "could not deactivate account")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "account_deactivated", "all sessions revoked")
	s.revokeAllSessions(user.ID)
	s.clearSessionCookie(w, r)
	writeJSON(w, 200, map[string]any{"ok": true,
		"message": "Account deactivated and signed out everywhere. Reactivate any time with your email/username and password."})
}

func (s *Server) secReactivate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Identifier    string `json:"identifier"`
		Password      string `json:"password"`
		TwoFactorCode string `json:"twoFactorCode"`
		TOTPCode      string `json:"totpCode"`
		captchaFields
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	identifier := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in.Identifier, "@")))
	if identifier == "" || in.Password == "" {
		fail(w, 400, "enter your email or username and password")
		return
	}
	if msg := botSignals(in.Honeypot, 0, identifier); msg != "" {
		fail(w, 400, msg)
		return
	}
	// Same lockout + captcha throttling as login, sharing the same
	// failure counter, so reactivate cannot be used to brute-force
	// passwords around the login limits.
	ip := s.clientIP(r)
	failures := s.failedLogins(identifier, ip)
	if failures >= lockoutAfter {
		writeJSON(w, 429, map[string]any{
			"error":           "too many failed sign-in attempts — please wait 15 minutes, then try again or reset your password",
			"captchaRequired": true,
		})
		return
	}
	if failures >= captchaAfter && !s.verifyCaptchaOrEmail("login", identifier, in.captchaFields) {
		writeJSON(w, 400, map[string]any{
			"error":           "please solve the security check to continue",
			"captchaRequired": true,
		})
		return
	}
	var userID int64
	var hash, deactivatedAt string
	var banned int
	err := s.db.QueryRow(`SELECT id,password_hash,deactivated_at,is_banned FROM users
WHERE lower(trim(email))=? OR lower(username)=? LIMIT 1`, identifier, identifier).
		Scan(&userID, &hash, &deactivatedAt, &banned)
	if err != nil {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyBcryptHash), []byte(in.Password))
		s.recordLoginAttempt(identifier, ip, false)
		s.loginFailed(w, identifier, ip)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		s.recordLoginAttempt(identifier, ip, false)
		s.recordSecurityEventReq(r, userID, "login_failed", "reactivate: wrong password")
		s.loginFailed(w, identifier, ip)
		return
	}
	// 2FA accounts must prove the second factor too, exactly as at
	// login. An empty code is the first leg (prompt), a wrong
	// supplied code counts toward lockout.
	code := in.TwoFactorCode
	if code == "" {
		code = in.TOTPCode
	}
	if s.totpEnabled(userID) && !s.verifySecondFactor(userID, code) {
		if strings.TrimSpace(code) != "" {
			s.recordLoginAttempt(identifier, ip, false)
			s.recordSecurityEventReq(r, userID, "login_2fa_failed", "reactivate: second-factor check failed")
		}
		writeJSON(w, 401, map[string]any{
			"error":             "enter the 6-digit code from your authenticator app (or a recovery code)",
			"twoFactorRequired": true,
			"captchaRequired":   s.failedLogins(identifier, ip) >= captchaAfter,
		})
		return
	}
	s.recordLoginAttempt(identifier, ip, true)
	_, _ = s.db.Exec(`DELETE FROM login_attempts WHERE identifier=? AND success=0`, identifier)
	// Generic response whether the account was deactivated, already
	// active, or banned (banned accounts are not reactivated and are
	// not revealed as banned here).
	if banned == 0 && deactivatedAt != "" {
		if _, err := s.db.Exec(`UPDATE users SET deactivated_at='' WHERE id=?`, userID); err != nil {
			fail(w, 500, "could not reactivate account")
			return
		}
		s.recordSecurityEventReq(r, userID, "account_reactivated", "")
	}
	writeJSON(w, 200, map[string]any{"ok": true,
		"message": "If that account was deactivated, it has been reactivated — please sign in."})
}

// --- 7. Data export (own data only, JSON download) ---

func (s *Server) secExportRows(query string, args ...any) []map[string]any {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return []map[string]any{}
	}
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if rows.Scan(ptrs...) != nil {
			continue
		}
		row := map[string]any{}
		for i, col := range cols {
			switch v := vals[i].(type) {
			case []byte:
				row[col] = string(v)
			default:
				row[col] = v
			}
		}
		out = append(out, row)
	}
	return out
}

func (s *Server) secExport(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	// Step-up: a stolen session alone must not exfiltrate the full
	// account export (messages, wallet, security events).
	var in struct {
		Password      string `json:"password"`
		TOTPCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	_ = readJSON(r, &in)
	code := in.TOTPCode
	if code == "" {
		code = in.TwoFactorCode
	}
	if !s.checkStepUp(w, r, user, "data_export", in.Password, code) {
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("sec-export:%d", user.ID), 5, time.Hour) {
		fail(w, 429, "too many exports, please try later")
		return
	}
	id := user.ID
	export := map[string]any{
		"exportedAt": time.Now().UTC().Format(time.RFC3339),
		"note":       "Your KudiCircle data. Password hashes, 2FA secrets, recovery-code hashes and session tokens are never exported. Lists are capped at 5000 rows each.",
		"profile": s.secExportRows(`SELECT id,email,name,username,bio,location,status,avatar_url,
email_verified,created_at,deactivated_at,wallet_frozen FROM users WHERE id=?`, id),
		"privacy":         s.privacyOf(id),
		"security":        map[string]any{"totpEnabled": s.totpEnabled(id), "recoveryCodesRemaining": s.recoveryCodesRemaining(id)},
		"securityEvents":  s.secExportRows(`SELECT kind,detail,ip,created_at FROM security_events WHERE user_id=? ORDER BY id DESC LIMIT 5000`, id),
		"posts":           s.secExportRows(`SELECT * FROM posts WHERE author_id=? ORDER BY id DESC LIMIT 5000`, id),
		"comments":        s.secExportRows(`SELECT * FROM comments WHERE author_id=? ORDER BY id DESC LIMIT 5000`, id),
		"messages":        s.secExportRows(`SELECT * FROM messages WHERE from_id=? OR to_id=? ORDER BY id DESC LIMIT 5000`, id, id),
		"notifications":   s.secExportRows(`SELECT * FROM notifications WHERE user_id=? ORDER BY id DESC LIMIT 5000`, id),
		"friendships":     s.secExportRows(`SELECT * FROM friendships WHERE requester_id=? OR addressee_id=? LIMIT 5000`, id, id),
		"follows":         s.secExportRows(`SELECT * FROM follows WHERE follower_id=? OR followee_id=? LIMIT 5000`, id, id),
		"groupsJoined":    s.secExportRows(`SELECT g.* FROM groups g JOIN group_members m ON m.group_id=g.id WHERE m.user_id=? LIMIT 5000`, id),
		"services":        s.secExportRows(`SELECT * FROM services WHERE freelancer_id=? ORDER BY id DESC LIMIT 5000`, id),
		"jobs":            s.secExportRows(`SELECT * FROM jobs WHERE client_id=? ORDER BY id DESC LIMIT 5000`, id),
		"proposals":       s.secExportRows(`SELECT * FROM proposals WHERE freelancer_id=? ORDER BY id DESC LIMIT 5000`, id),
		"contracts":       s.secExportRows(`SELECT * FROM contracts WHERE client_id=? OR freelancer_id=? ORDER BY id DESC LIMIT 5000`, id, id),
		"walletEntries":   s.secExportRows(`SELECT * FROM ledger_entries WHERE account_id=? ORDER BY id DESC LIMIT 5000`, userAccount(id)),
		"reportsMade":     s.secExportRows(`SELECT id,target_type,target_id,reason,details,status,created_at FROM reports WHERE reporter_id=? ORDER BY id DESC LIMIT 5000`, id),
		"blockedUsers":    s.secExportRows(`SELECT blocked_id,created_at FROM user_blocks WHERE blocker_id=? LIMIT 5000`, id),
		"mutedUsers":      s.secExportRows(`SELECT muted_id,created_at FROM user_mutes WHERE muter_id=? LIMIT 5000`, id),
		"warningsAgainst": s.secExportRows(`SELECT message,created_at FROM user_warnings WHERE user_id=? ORDER BY id DESC LIMIT 5000`, id),
	}
	s.recordSecurityEventReq(r, id, "data_exported", "")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="kudicircle-export.json"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(200)
	_ = json.NewEncoder(w).Encode(export)
}

// --- 8. Privacy settings ---

func (s *Server) secGetPrivacy(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, s.privacyOf(user.ID))
}

func (s *Server) secPutPrivacy(w http.ResponseWriter, r *http.Request, user *User) {
	var in privacySettings
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if in.Visibility != "public" && in.Visibility != "friends" && in.Visibility != "private" {
		fail(w, 400, "visibility must be public, friends, or private")
		return
	}
	if in.MessagePolicy != "everyone" && in.MessagePolicy != "friends" && in.MessagePolicy != "none" {
		fail(w, 400, "messagePolicy must be everyone, friends, or none")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET privacy_visibility=?,privacy_discoverable=?,privacy_message_policy=? WHERE id=?`,
		in.Visibility, boolInt(in.Discoverable), in.MessagePolicy, user.ID); err != nil {
		fail(w, 500, "could not save privacy settings")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "privacy_updated",
		fmt.Sprintf("visibility=%s discoverable=%v messages=%s", in.Visibility, in.Discoverable, in.MessagePolicy))
	writeJSON(w, 200, in)
}

// --- 9. Block users / 10. Mute users ---

func (s *Server) secResolveTargetUser(w http.ResponseWriter, user *User, userID int64, username string) (int64, bool) {
	target := userID
	if target == 0 && strings.TrimSpace(username) != "" {
		name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(username, "@")))
		_ = s.db.QueryRow(`SELECT id FROM users WHERE lower(username)=?`, name).Scan(&target)
	}
	if target == 0 {
		fail(w, 404, "user not found")
		return 0, false
	}
	if target == user.ID {
		fail(w, 400, "you cannot do that to yourself")
		return 0, false
	}
	var exists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id=?`, target).Scan(&exists)
	if exists == 0 {
		fail(w, 404, "user not found")
		return 0, false
	}
	return target, true
}

func (s *Server) secListRelations(w http.ResponseWriter, table, selfCol, otherCol string, user *User) {
	rows, err := s.db.Query(`SELECT u.id,u.name,u.username,u.avatar_url,r.created_at
FROM `+table+` r JOIN users u ON u.id=r.`+otherCol+`
WHERE r.`+selfCol+`=? ORDER BY r.created_at DESC LIMIT 500`, user.ID)
	if err != nil {
		fail(w, 500, "could not list users")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var name, username, avatar, created string
		if rows.Scan(&id, &name, &username, &avatar, &created) == nil {
			out = append(out, map[string]any{
				"userId": id, "name": name, "username": username,
				"avatarUrl": avatar, "createdAt": created,
			})
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) secListBlocks(w http.ResponseWriter, r *http.Request, user *User) {
	s.secListRelations(w, "user_blocks", "blocker_id", "blocked_id", user)
}

func (s *Server) secListMutes(w http.ResponseWriter, r *http.Request, user *User) {
	s.secListRelations(w, "user_mutes", "muter_id", "muted_id", user)
}

type secTargetInput struct {
	UserID   int64  `json:"userId"`
	Username string `json:"username"`
}

func (s *Server) secAddBlock(w http.ResponseWriter, r *http.Request, user *User) {
	var in secTargetInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	target, ok := s.secResolveTargetUser(w, user, in.UserID, in.Username)
	if !ok {
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`,
		user.ID, target); err != nil {
		fail(w, 500, "could not block user")
		return
	}
	// Blocking also severs the social graph edges between the two users.
	_, _ = s.db.Exec(`DELETE FROM friendships WHERE (requester_id=? AND addressee_id=?) OR (requester_id=? AND addressee_id=?)`,
		user.ID, target, target, user.ID)
	_, _ = s.db.Exec(`DELETE FROM follows WHERE (follower_id=? AND followee_id=?) OR (follower_id=? AND followee_id=?)`,
		user.ID, target, target, user.ID)
	s.recordSecurityEventReq(r, user.ID, "user_blocked", fmt.Sprintf("user %d", target))
	writeJSON(w, 200, map[string]any{"ok": true, "blockedUserId": target})
}

func (s *Server) secRemoveBlock(w http.ResponseWriter, r *http.Request, user *User) {
	target, _ := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	res, err := s.db.Exec(`DELETE FROM user_blocks WHERE blocker_id=? AND blocked_id=?`, user.ID, target)
	if err != nil {
		fail(w, 500, "could not unblock user")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "that user is not blocked")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "user_unblocked", fmt.Sprintf("user %d", target))
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) secAddMute(w http.ResponseWriter, r *http.Request, user *User) {
	var in secTargetInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	target, ok := s.secResolveTargetUser(w, user, in.UserID, in.Username)
	if !ok {
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO user_mutes(muter_id,muted_id) VALUES(?,?)`,
		user.ID, target); err != nil {
		fail(w, 500, "could not mute user")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "user_muted", fmt.Sprintf("user %d", target))
	writeJSON(w, 200, map[string]any{"ok": true, "mutedUserId": target})
}

func (s *Server) secRemoveMute(w http.ResponseWriter, r *http.Request, user *User) {
	target, _ := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	res, err := s.db.Exec(`DELETE FROM user_mutes WHERE muter_id=? AND muted_id=?`, user.ID, target)
	if err != nil {
		fail(w, 500, "could not unmute user")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "that user is not muted")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "user_unmuted", fmt.Sprintf("user %d", target))
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- 11. Report user/post/message/service/job, 12. my reports ---

var reportReasons = map[string]bool{
	"spam": true, "scam_fraud": true, "harassment": true, "hate": true,
	"sexual_content": true, "violence": true, "impersonation": true,
	"copyright": true, "off_platform_payment": true, "other": true,
}

func truncateSnapshot(s string) string {
	if len(s) > 2000 {
		return s[:2000] + "…"
	}
	return s
}

// secReportSnapshot resolves the target, returning its owner and a frozen
// copy of the content (so later edits/deletes don't erase the evidence).
// ok=false means "not found or not visible to the reporter".
func (s *Server) secReportSnapshot(reporter *User, targetType string, targetID int64) (ownerID int64, snapshot string, ok bool) {
	switch targetType {
	case "user":
		var name, username, bio string
		if err := s.db.QueryRow(`SELECT name,username,bio FROM users WHERE id=?`, targetID).
			Scan(&name, &username, &bio); err != nil {
			return 0, "", false
		}
		return targetID, truncateSnapshot(fmt.Sprintf("user @%s (%s): %s", username, name, bio)), true
	case "post":
		authorID, _, visible := s.canViewPost(reporter, targetID)
		if !visible {
			return 0, "", false
		}
		var title, body string
		if err := s.db.QueryRow(`SELECT title,body FROM posts WHERE id=?`, targetID).Scan(&title, &body); err != nil {
			return 0, "", false
		}
		return authorID, truncateSnapshot(strings.TrimSpace(title + "\n" + body)), true
	case "message":
		var fromID, toID int64
		var body string
		if err := s.db.QueryRow(`SELECT from_id,to_id,body FROM messages WHERE id=?`, targetID).
			Scan(&fromID, &toID, &body); err != nil {
			return 0, "", false
		}
		if reporter.ID != fromID && reporter.ID != toID {
			return 0, "", false // only conversation participants may report
		}
		owner := fromID
		if owner == reporter.ID {
			owner = toID
		}
		return owner, truncateSnapshot(body), true
	case "comment":
		var postID int64
		var body string
		var hidden int
		if err := s.db.QueryRow(`SELECT post_id,author_id,body,moderation_hidden FROM comments WHERE id=?`, targetID).
			Scan(&postID, &ownerID, &body, &hidden); err != nil {
			return 0, "", false
		}
		if hidden == 1 && !reporter.IsAdmin {
			return 0, "", false
		}
		if _, _, visible := s.canViewPost(reporter, postID); !visible {
			return 0, "", false
		}
		return ownerID, truncateSnapshot(body), true
	case "wall_comment":
		var body string
		var hidden int
		if err := s.db.QueryRow(`SELECT author_id,body,moderation_hidden FROM wall_comments WHERE id=?`, targetID).
			Scan(&ownerID, &body, &hidden); err != nil {
			return 0, "", false
		}
		if hidden == 1 && !reporter.IsAdmin {
			return 0, "", false
		}
		return ownerID, truncateSnapshot(body), true
	case "listing":
		var title, desc, category string
		var priceNaira int64
		var hidden, sellerBanned int
		if err := s.db.QueryRow(`SELECT l.seller_id,l.title,l.description,l.category,l.price_naira,l.moderation_hidden,u.is_banned
FROM listings l JOIN users u ON u.id=l.seller_id WHERE l.id=?`, targetID).
			Scan(&ownerID, &title, &desc, &category, &priceNaira, &hidden, &sellerBanned); err != nil {
			return 0, "", false
		}
		if (hidden == 1 || sellerBanned == 1) && !reporter.IsAdmin {
			return 0, "", false
		}
		return ownerID, truncateSnapshot(fmt.Sprintf("%s\n%s\n(%s, ₦%d)", title, desc, category, priceNaira)), true
	case "service":
		var title, desc string
		if err := s.db.QueryRow(`SELECT freelancer_id,title,description FROM services WHERE id=?`, targetID).
			Scan(&ownerID, &title, &desc); err != nil {
			return 0, "", false
		}
		return ownerID, truncateSnapshot(title + "\n" + desc), true
	case "job":
		var title, desc string
		if err := s.db.QueryRow(`SELECT client_id,title,description FROM jobs WHERE id=?`, targetID).
			Scan(&ownerID, &title, &desc); err != nil {
			return 0, "", false
		}
		return ownerID, truncateSnapshot(title + "\n" + desc), true
	}
	return 0, "", false
}

func (s *Server) secCreateReport(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		TargetType string `json:"targetType"`
		TargetID   int64  `json:"targetId"`
		Reason     string `json:"reason"`
		Details    string `json:"details"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.TargetType = strings.ToLower(strings.TrimSpace(in.TargetType))
	in.Reason = strings.ToLower(strings.TrimSpace(in.Reason))
	in.Details = strings.TrimSpace(in.Details)
	if in.TargetID <= 0 || !reportReasons[in.Reason] || len(in.Details) > 1000 {
		fail(w, 400, "choose a valid target and reason; details up to 1000 characters")
		return
	}
	// Friendly aliases from the UI surfaces.
	switch in.TargetType {
	case "profile":
		in.TargetType = "user"
	case "marketplace", "marketplace_listing":
		in.TargetType = "listing"
	}
	switch in.TargetType {
	case "user", "post", "comment", "wall_comment", "message", "service", "job", "listing":
	default:
		fail(w, 400, "targetType must be user, post, comment, wall_comment, message, service, job, or listing")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("sec-report:%d", user.ID), 20, 24*time.Hour) {
		fail(w, 429, "too many reports today, please try tomorrow")
		return
	}
	ownerID, snapshot, ok := s.secReportSnapshot(user, in.TargetType, in.TargetID)
	if !ok {
		fail(w, 404, "that content was not found")
		return
	}
	if ownerID == user.ID {
		fail(w, 400, "you cannot report your own content")
		return
	}
	var dup int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM reports
WHERE reporter_id=? AND target_type=? AND target_id=? AND status='open'`,
		user.ID, in.TargetType, in.TargetID).Scan(&dup)
	if dup > 0 {
		fail(w, 409, "you already have an open report about this — we will update you on its status")
		return
	}
	res, err := s.db.Exec(`INSERT INTO reports(reporter_id,target_type,target_id,target_user_id,reason,details,snapshot)
VALUES(?,?,?,?,?,?,?)`, user.ID, in.TargetType, in.TargetID, ownerID, in.Reason, in.Details, snapshot)
	if err != nil {
		fail(w, 500, "could not submit report")
		return
	}
	id, _ := res.LastInsertId()
	s.recordSecurityEventReq(r, user.ID, "report_submitted", fmt.Sprintf("%s %d (%s)", in.TargetType, in.TargetID, in.Reason))
	emitOpsEvent(s.db, "user_report", 2, "report", opsEntityID(id), "report_"+in.Reason, "investigate")
	writeJSON(w, 201, map[string]any{
		"ok": true, "id": id, "status": "open",
		"message": "Thanks — our team will review this. You can track it under My reports.",
	})
}

type secReportView struct {
	ID           int64  `json:"id"`
	ReporterID   int64  `json:"reporterId,omitempty"`
	Reporter     string `json:"reporter,omitempty"`
	TargetType   string `json:"targetType"`
	TargetID     int64  `json:"targetId"`
	TargetUserID int64  `json:"targetUserId"`
	TargetUser   string `json:"targetUser,omitempty"`
	Reason       string `json:"reason"`
	Details      string `json:"details"`
	Snapshot     string `json:"snapshot,omitempty"`
	Status       string `json:"status"`
	AdminNote    string `json:"adminNote,omitempty"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
}

func (s *Server) secMyReports(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT id,target_type,target_id,target_user_id,reason,details,status,admin_note,created_at,updated_at
FROM reports WHERE reporter_id=? ORDER BY id DESC LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not list your reports")
		return
	}
	defer rows.Close()
	out := []secReportView{}
	for rows.Next() {
		var v secReportView
		if rows.Scan(&v.ID, &v.TargetType, &v.TargetID, &v.TargetUserID, &v.Reason,
			&v.Details, &v.Status, &v.AdminNote, &v.CreatedAt, &v.UpdatedAt) == nil {
			out = append(out, v)
		}
	}
	writeJSON(w, 200, out)
}

// --- 13. Admin moderation queue, 14. admin report actions ---

func (s *Server) secAdminReports(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if status == "" {
		status = "open"
	}
	if status != "open" && status != "actioned" && status != "dismissed" && status != "all" {
		fail(w, 400, "status must be open, actioned, dismissed, or all")
		return
	}
	rows, err := s.db.Query(`SELECT rp.id,rp.reporter_id,COALESCE(ru.username,''),rp.target_type,rp.target_id,
rp.target_user_id,COALESCE(tu.username,''),rp.reason,rp.details,rp.snapshot,rp.status,rp.admin_note,
rp.created_at,rp.updated_at
FROM reports rp
LEFT JOIN users ru ON ru.id=rp.reporter_id
LEFT JOIN users tu ON tu.id=rp.target_user_id
WHERE (?='all' OR rp.status=?) ORDER BY rp.id DESC LIMIT 200`, status, status)
	if err != nil {
		fail(w, 500, "could not list reports")
		return
	}
	defer rows.Close()
	out := []secReportView{}
	for rows.Next() {
		var v secReportView
		if rows.Scan(&v.ID, &v.ReporterID, &v.Reporter, &v.TargetType, &v.TargetID,
			&v.TargetUserID, &v.TargetUser, &v.Reason, &v.Details, &v.Snapshot,
			&v.Status, &v.AdminNote, &v.CreatedAt, &v.UpdatedAt) == nil {
			out = append(out, v)
		}
	}
	var open int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM reports WHERE status='open'`).Scan(&open)
	writeJSON(w, 200, map[string]any{"reports": out, "openCount": open})
}

func (s *Server) secAdminReportAction(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Action        string `json:"action"` // dismiss|warn|remove_content|ban_user
		Note          string `json:"note"`
		Password      string `json:"password"`
		TOTPCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Action = strings.ToLower(strings.TrimSpace(in.Action))
	in.Note = strings.TrimSpace(in.Note)
	if len(in.Note) > 1000 {
		fail(w, 400, "note is too long")
		return
	}
	var reporterID, targetID, targetUserID int64
	var targetType, status string
	err := s.db.QueryRow(`SELECT reporter_id,target_type,target_id,target_user_id,status FROM reports WHERE id=?`, id).
		Scan(&reporterID, &targetType, &targetID, &targetUserID, &status)
	if err != nil {
		fail(w, 404, "report not found")
		return
	}
	if status != "open" {
		fail(w, 409, "this report has already been resolved")
		return
	}
	newStatus := "actioned"
	if in.Action == "dismiss" {
		newStatus = "dismissed"
	}
	// Validate + step-up BEFORE claiming, so a rejected request
	// leaves the report open.
	switch in.Action {
	case "dismiss":
	case "warn":
		if targetUserID == 0 {
			fail(w, 400, "this report has no user to warn")
			return
		}
	case "remove_content":
		switch targetType {
		case "post", "message", "comment", "wall_comment", "listing", "service", "job":
		default:
			fail(w, 400, "a user report cannot remove content — use warn or ban_user")
			return
		}
	case "ban_user":
		if targetUserID == 0 {
			fail(w, 400, "this report has no user to ban")
			return
		}
		if targetUserID == user.ID {
			fail(w, 400, "you cannot ban yourself")
			return
		}
		var targetAdmin int
		_ = s.db.QueryRow(`SELECT is_admin FROM users WHERE id=?`, targetUserID).Scan(&targetAdmin)
		if targetAdmin == 1 {
			fail(w, 403, "admins cannot be banned through reports")
			return
		}
		// Banning is destructive: fresh step-up confirmation.
		code := in.TOTPCode
		if code == "" {
			code = in.TwoFactorCode
		}
		if !s.checkStepUp(w, r, user, "report_ban_user", in.Password, code) {
			return
		}
	default:
		fail(w, 400, "action must be dismiss, warn, remove_content, or ban_user")
		return
	}
	// Atomic claim BEFORE any side effect: two admins acting at once
	// cannot both warn/remove/ban — only the claim winner proceeds.
	claim, err := s.db.Exec(`UPDATE reports SET status=?,admin_note=?,resolved_by=?,
resolved_at=datetime('now'),updated_at=datetime('now') WHERE id=? AND status='open'`,
		newStatus, in.Note, user.ID, id)
	if err != nil {
		fail(w, 500, "could not resolve report")
		return
	}
	if n, _ := claim.RowsAffected(); n != 1 {
		fail(w, 409, "this report has already been resolved")
		return
	}
	revertClaim := func() {
		_, _ = s.db.Exec(`UPDATE reports SET status='open',admin_note='',resolved_by=0,
resolved_at='',updated_at=datetime('now') WHERE id=? AND status=? AND resolved_by=?`,
			id, newStatus, user.ID)
	}
	switch in.Action {
	case "dismiss":
		newStatus = "dismissed"
	case "warn":
		if targetUserID == 0 {
			fail(w, 400, "this report has no user to warn")
			return
		}
		msg := in.Note
		if msg == "" {
			msg = "Please review the KudiCircle community rules — a report about your content was upheld."
		}
		if _, err := s.db.Exec(`INSERT INTO user_warnings(user_id,admin_id,report_id,message) VALUES(?,?,?,?)`,
			targetUserID, user.ID, id, msg); err != nil {
			revertClaim()
			fail(w, 500, "could not record warning")
			return
		}
		s.notify(targetUserID, user.ID, "warning", "⚠️ Moderator warning: "+msg, id)
		s.recordSecurityEvent(targetUserID, "moderator_warning", fmt.Sprintf("report %d", id), s.clientIP(r), r.UserAgent())
	case "remove_content":
		var execErr error
		switch targetType {
		case "post":
			_, execErr = s.db.Exec(`UPDATE posts SET moderation_hidden=1 WHERE id=?`, targetID)
		case "message":
			_, execErr = s.db.Exec(`UPDATE messages SET moderation_hidden=1 WHERE id=?`, targetID)
		case "comment":
			_, execErr = s.db.Exec(`UPDATE comments SET moderation_hidden=1 WHERE id=?`, targetID)
		case "wall_comment":
			_, execErr = s.db.Exec(`UPDATE wall_comments SET moderation_hidden=1 WHERE id=?`, targetID)
		case "listing":
			_, execErr = s.db.Exec(`UPDATE listings SET moderation_hidden=1 WHERE id=?`, targetID)
		case "service":
			_, execErr = s.db.Exec(`UPDATE services SET status='removed',updated_at=datetime('now') WHERE id=?`, targetID)
		case "job":
			_, execErr = s.db.Exec(`UPDATE jobs SET status='removed',updated_at=datetime('now') WHERE id=?`, targetID)
		default:
			fail(w, 400, "a user report cannot remove content — use warn or ban_user")
			return
		}
		if execErr != nil {
			revertClaim()
			fail(w, 500, "could not remove content")
			return
		}
		if targetUserID != 0 {
			s.notify(targetUserID, user.ID, "moderation",
				"Your "+targetType+" was removed by a moderator after a report.", id)
			s.recordSecurityEvent(targetUserID, "content_removed",
				fmt.Sprintf("%s %d (report %d)", targetType, targetID, id), s.clientIP(r), r.UserAgent())
		}
	case "ban_user":
		if targetUserID == 0 {
			fail(w, 400, "this report has no user to ban")
			return
		}
		if targetUserID == user.ID {
			fail(w, 400, "you cannot ban yourself")
			return
		}
		var targetAdmin int
		_ = s.db.QueryRow(`SELECT is_admin FROM users WHERE id=?`, targetUserID).Scan(&targetAdmin)
		if targetAdmin == 1 {
			fail(w, 403, "admins cannot be banned through reports")
			return
		}
		if _, err := s.db.Exec(`UPDATE users SET is_banned=1 WHERE id=?`, targetUserID); err != nil {
			revertClaim()
			fail(w, 500, "could not ban user")
			return
		}
		s.revokeAllSessions(targetUserID)
		s.recordSecurityEvent(targetUserID, "account_banned",
			fmt.Sprintf("report %d", id), s.clientIP(r), r.UserAgent())
	default:
		fail(w, 400, "action must be dismiss, warn, remove_content, or ban_user")
		return
	}
	s.recordAdminAudit(user.ID, "report."+in.Action, "report", id,
		fmt.Sprintf("%s %d -> %s: %s", targetType, targetID, newStatus, in.Note), r)
	s.notify(reporterID, user.ID, "report_update",
		"Your report was reviewed: "+newStatus+".", id)
	s.recordSecurityEventReq(r, user.ID, "report_"+in.Action, fmt.Sprintf("report %d", id))
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "status": newStatus, "action": in.Action})
}

// --- 15. Common-password blocklist ---

// Bundled starter blocklist (top breached/guessable passwords + local
// context words). Checked against the password and its "base" form with
// trailing digits/symbols stripped, so Password123! is caught too.
var commonPasswords = map[string]bool{
	"password": true, "password1": true, "password12": true, "password123": true,
	"passw0rd": true, "p@ssw0rd": true, "123456": true, "1234567": true,
	"12345678": true, "123456789": true, "1234567890": true, "12345": true,
	"123123": true, "111111": true, "000000": true, "654321": true,
	"qwerty": true, "qwerty123": true, "qwertyuiop": true, "abc123": true,
	"abcd1234": true, "1q2w3e4r": true, "1qaz2wsx": true, "zxcvbnm": true,
	"letmein": true, "welcome": true, "welcome1": true, "welcome123": true,
	"admin": true, "admin123": true, "administrator": true, "login": true,
	"guest": true, "user": true, "test": true, "test123": true,
	"changeme": true, "default": true, "secret": true, "master": true,
	"sunshine": true, "monkey": true, "dragon": true, "football": true,
	"baseball": true, "iloveyou": true, "trustno1": true, "starwars": true,
	"whatever": true, "freedom": true, "hello123": true, "world123": true,
	"computer": true, "internet": true, "samsung": true, "google": true,
	"facebook": true, "whatsapp": true, "instagram": true, "twitter": true,
	"nigeria": true, "nigeria123": true, "lagos123": true, "abuja123": true,
	"kano123": true, "africa": true, "africa123": true, "naija123": true,
	"kudicircle": true, "kudi123": true, "kudicircle123": true,
	"mercureal": true, "mercureal123": true, "circle123": true,
	"money123": true, "rich123": true, "business": true, "business123": true,
	"freelance": true, "freelancer": true, "hustle123": true,
	"qwerty1": true, "asdfgh": true, "asdf1234": true, "zxcv1234": true,
	"aaaaaa": true, "abc1234": true, "a123456": true, "aa123456": true,
	"123qwe": true, "qwe123": true, "qweasdzxc": true, "0987654321": true,
	"112233": true, "121212": true, "123321": true, "11111111": true,
	"123456a": true, "123456789a": true, "password2024": true,
	"password2025": true, "password2026": true, "summer123": true,
	"winter123": true, "spring123": true, "autumn123": true,
	"princess": true, "superman": true, "batman": true, "charlie": true,
	"jordan": true, "michael": true, "jennifer": true, "michelle": true,
	"shadow": true, "ashley": true, "bailey": true, "pepper": true,
	"daniel": true, "hannah": true, "thomas": true, "summer": true,
	"george": true, "snoopy": true, "buster": true, "soccer": true,
	"hockey": true, "killer": true, "andrew": true, "joshua": true,
	"matthew": true, "robert": true, "access": true, "flower": true,
	"hottie": true, "loveme": true, "zaq1zaq1": true, "baseball1": true,
}

func isCommonPassword(pw string) bool {
	lower := strings.ToLower(strings.TrimSpace(pw))
	if lower == "" {
		return false
	}
	if commonPasswords[lower] {
		return true
	}
	// Base form: strip trailing digits/symbols (password123! -> password).
	base := strings.TrimRight(lower, "0123456789!@#$%^&*._-")
	if base != lower && len(base) >= 4 && commonPasswords[base] {
		return true
	}
	// Brand/context words anywhere, and trivial patterns.
	for _, word := range []string{"kudicircle", "mercureal", "password", "qwerty", "letmein"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	allSame := true
	for i := 1; i < len(lower); i++ {
		if lower[i] != lower[0] {
			allSame = false
			break
		}
	}
	if allSame && len(lower) >= 6 {
		return true
	}
	// Straight keyboard/number sequences.
	for _, seq := range []string{"0123456789", "9876543210", "abcdefghijklmnopqrstuvwxyz", "qwertyuiop", "asdfghjkl", "zxcvbnm"} {
		if len(lower) >= 6 && strings.Contains(seq, lower) {
			return true
		}
	}
	return false
}

func (s *Server) secPasswordCheck(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.rateLimitAuth("sec-pwcheck:"+s.clientIP(r), 60, 10*time.Minute) {
		fail(w, 429, "too many checks, please wait a few minutes")
		return
	}
	common := isCommonPassword(in.Password)
	problem := passwordProblem(in.Password, "", "")
	writeJSON(w, 200, map[string]any{
		"common":  common,
		"ok":      !common && problem == "",
		"problem": problem,
		"message": map[bool]string{
			true:  "That password is too common — choose something less guessable.",
			false: "",
		}[common],
	})
}

// --- 16. Session device labels ---

func deviceLabel(ua string) string {
	if strings.TrimSpace(ua) == "" {
		return "Unknown device"
	}
	lower := strings.ToLower(ua)
	browser := ""
	switch {
	case strings.Contains(lower, "edg/") || strings.Contains(lower, "edge"):
		browser = "Edge"
	case strings.Contains(lower, "opr/") || strings.Contains(lower, "opera"):
		browser = "Opera"
	case strings.Contains(lower, "samsungbrowser"):
		browser = "Samsung Internet"
	case strings.Contains(lower, "firefox") || strings.Contains(lower, "fxios"):
		browser = "Firefox"
	case strings.Contains(lower, "crios") || strings.Contains(lower, "chrome") || strings.Contains(lower, "chromium"):
		browser = "Chrome"
	case strings.Contains(lower, "safari"):
		browser = "Safari"
	case strings.Contains(lower, "curl"):
		browser = "curl"
	default:
		browser = "Browser"
	}
	osName := ""
	switch {
	case strings.Contains(lower, "android"):
		osName = "Android"
	case strings.Contains(lower, "iphone") || strings.Contains(lower, "ipad") || strings.Contains(lower, "ios"):
		osName = "iOS"
	case strings.Contains(lower, "windows"):
		osName = "Windows"
	case strings.Contains(lower, "macintosh") || strings.Contains(lower, "mac os"):
		osName = "macOS"
	case strings.Contains(lower, "cros"):
		osName = "ChromeOS"
	case strings.Contains(lower, "linux"):
		osName = "Linux"
	default:
		osName = "unknown OS"
	}
	form := "Desktop"
	switch {
	case strings.Contains(lower, "ipad") || strings.Contains(lower, "tablet"):
		form = "Tablet"
	case strings.Contains(lower, "mobile") || strings.Contains(lower, "iphone") || strings.Contains(lower, "android"):
		form = "Mobile"
	}
	return fmt.Sprintf("%s on %s (%s)", browser, osName, form)
}

func (s *Server) secSessions(w http.ResponseWriter, r *http.Request, user *User) {
	current := ""
	if c, err := r.Cookie(sessionCookie); err == nil {
		current = c.Value
	}
	rows, err := s.db.Query(`SELECT rowid,token,created_at,last_used_at,user_agent,ip,remember,expires_at
FROM sessions WHERE user_id=? AND expires_at > datetime('now') ORDER BY rowid DESC`, user.ID)
	if err != nil {
		fail(w, 500, "could not list sessions")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var token, created, lastUsed, ua, ip, expires string
		var remember int
		if rows.Scan(&id, &token, &created, &lastUsed, &ua, &ip, &remember, &expires) == nil {
			out = append(out, map[string]any{
				"id": id, "device": deviceLabel(ua), "userAgent": ua, "ip": ip,
				"createdAt": created, "lastUsedAt": lastUsed, "expiresAt": expires,
				"remember": remember == 1,
				"current":  current != "" && (token == current || token == sessionTokenHash(current)),
			})
		}
	}
	writeJSON(w, 200, out)
}

// --- 17. Login-alert preferences ---

func (s *Server) secGetLoginAlerts(w http.ResponseWriter, r *http.Request, user *User) {
	enabled, newDeviceOnly := s.loginAlertsEnabled(user.ID)
	writeJSON(w, 200, map[string]any{"enabled": enabled, "newDeviceOnly": newDeviceOnly})
}

func (s *Server) secPutLoginAlerts(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Enabled       bool `json:"enabled"`
		NewDeviceOnly bool `json:"newDeviceOnly"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET login_alerts=?,login_alert_new_device_only=? WHERE id=?`,
		boolInt(in.Enabled), boolInt(in.NewDeviceOnly), user.ID); err != nil {
		fail(w, 500, "could not save login-alert preferences")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "login_alerts_updated",
		fmt.Sprintf("enabled=%v newDeviceOnly=%v", in.Enabled, in.NewDeviceOnly))
	writeJSON(w, 200, map[string]any{"enabled": in.Enabled, "newDeviceOnly": in.NewDeviceOnly})
}

// --- 18. Panic freeze ---

func (s *Server) secPanicFreeze(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.stepUp(w, r, user, in.Password) {
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET wallet_frozen=1 WHERE id=?`, user.ID); err != nil {
		fail(w, 500, "could not freeze account")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "panic_freeze", "wallet frozen, all sessions revoked")
	s.revokeAllSessions(user.ID)
	s.clearSessionCookie(w, r)
	writeJSON(w, 200, map[string]any{"ok": true, "walletFrozen": true,
		"message": "Account frozen: wallet locked and every device signed out. Sign in again and release the freeze from Security when you are ready."})
}

func (s *Server) secPanicFreezeRelease(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.walletFrozen(user.ID) {
		writeJSON(w, 200, map[string]any{"ok": true, "walletFrozen": false, "message": "Your wallet is not frozen."})
		return
	}
	if !s.stepUp(w, r, user, in.Password) {
		return
	}
	if s.totpEnabled(user.ID) && !s.verifySecondFactor(user.ID, in.Code) {
		s.recordSecurityEventReq(r, user.ID, "panic_freeze_release_failed", "2FA check failed")
		fail(w, 401, "enter a valid 2FA or recovery code to release the freeze")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET wallet_frozen=0 WHERE id=?`, user.ID); err != nil {
		fail(w, 500, "could not release freeze")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "panic_freeze_released", "")
	writeJSON(w, 200, map[string]any{"ok": true, "walletFrozen": false, "message": "Freeze released — your wallet is usable again."})
}

// --- 19. Reserved / similar username guard ---

var secReservedUsernames = map[string]bool{
	"kudicircle": true, "kudi": true, "mercureal": true, "mercurealtech": true,
	"official": true, "staff": true, "team": true, "verified": true,
	"billing": true, "payments": true, "wallet": true, "escrow": true,
	"disputes": true, "security": true, "safety": true, "trust": true,
	"abuse": true, "legal": true, "privacy": true, "terms": true,
	"noreply": true, "no_reply": true, "postmaster": true, "webmaster": true,
	"owner": true, "founder": true, "ceo": true, "god": true,
	"everyone": true, "here": true, "channel": true, "group": true,
	"marketplace": true, "freelance": true, "jobs": true, "services": true,
	"demo": true, "test": true, "null": true, "undefined": true,
}

// normalizeUsernameForGuard folds lookalikes (0->o, 1->i, 3->e, 4->a,
// 5->s, 7->t, underscores dropped) so adm1n / a_d_m_i_n compare equal
// to admin.
func normalizeUsernameForGuard(name string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(strings.TrimSpace(name)) {
		switch c {
		case '_', '-', '.', ' ':
			continue
		case '0':
			b.WriteRune('o')
		case '1':
			b.WriteRune('i')
		case '3':
			b.WriteRune('e')
		case '4':
			b.WriteRune('a')
		case '5':
			b.WriteRune('s')
		case '7':
			b.WriteRune('t')
		case '8':
			b.WriteRune('b')
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, min(cur[j-1]+1, prev[j-1]+cost))
		}
		prev = cur
	}
	return prev[len(rb)]
}

// usernameGuardProblem returns "" or why the name must not be used:
// reserved, brand-impersonating, already taken, or confusingly similar
// to an existing username (lookalike-normalized equal, or edit distance
// 1 for names of 5+ chars). excludeID is the caller's own ID on rename.
func (s *Server) usernameGuardProblem(username string, excludeID int64) string {
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(username, "@")))
	if !usernameRe.MatchString(name) {
		return "username must be 3-30 lowercase letters, numbers, or underscores"
	}
	normalized := normalizeUsernameForGuard(name)
	if reservedUsernames[name] || secReservedUsernames[name] ||
		reservedUsernames[normalized] || secReservedUsernames[normalized] {
		return "that username is reserved"
	}
	for _, brand := range []string{"kudicircle", "mercureal", "admin", "support", "official", "moderator"} {
		if strings.Contains(normalized, brand) {
			return "that username could be mistaken for an official KudiCircle account"
		}
	}
	rows, err := s.db.Query(`SELECT id,username FROM users
WHERE username<>'' AND id<>? AND length(username) BETWEEN ? AND ? LIMIT 5000`,
		excludeID, len(name)-2, len(name)+2)
	if err != nil {
		return ""
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var existing string
		if rows.Scan(&id, &existing) != nil {
			continue
		}
		existing = strings.ToLower(existing)
		if existing == name {
			return "that username is taken"
		}
		if normalizeUsernameForGuard(existing) == normalized {
			return "that username is too similar to an existing account"
		}
		if len(name) >= 5 && editDistance(name, existing) <= 1 {
			return "that username is too similar to an existing account"
		}
	}
	return ""
}

func (s *Server) secUsernameCheck(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimitAuth("sec-username-check:"+s.clientIP(r), 60, 10*time.Minute) {
		fail(w, 429, "too many checks, please wait a few minutes")
		return
	}
	username := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(r.URL.Query().Get("username"), "@")))
	problem := s.usernameGuardProblem(username, 0)
	writeJSON(w, 200, map[string]any{
		"username":  username,
		"available": problem == "",
		"reason":    problem,
	})
}
