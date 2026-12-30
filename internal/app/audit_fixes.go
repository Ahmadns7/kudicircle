package app

// Security-audit fixes (16 Dec 2026): shared helpers + additive
// migrations for the escrow-freeze, step-up, token-link, TOTP-at-rest,
// idempotency-fingerprint and notification-block fixes. Handler-level
// changes live in the files that own each route; this file only adds
// the common primitives so those edits stay small.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// migrateAuditFixes is additive only. It runs after every other
// migration (see migrate() in app.go) so all referenced tables exist.
func (s *Server) migrateAuditFixes() error {
	s.addColumn("idempotency_keys", "fingerprint", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "totp_pending_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("custom_offers", "expires_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("skill_test_results", "attempts", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("skill_test_results", "last_attempt_at", "TEXT NOT NULL DEFAULT ''")
	return nil
}

// --- 1. escrow freeze (central enforcement) ---

// errEscrowFrozen is returned by releaseEscrow / partialRelease /
// refundEscrow when an admin freeze is in force. Callers map it to a
// 409. The only way money moves on a frozen contract is the admin
// escrow settle path, which deliberately clears the freeze inside the
// same transaction before calling the release/refund helpers (and
// still refuses release/split while frozen — refund is the admin's
// escape hatch).
var errEscrowFrozen = errors.New("escrow is frozen for this contract")

func escrowFrozenTx(tx *sql.Tx, contractID int64) bool {
	var frozen int
	_ = tx.QueryRow(`SELECT COALESCE(escrow_frozen,0) FROM contracts WHERE id=?`,
		contractID).Scan(&frozen)
	return frozen == 1
}

// --- 19. step-up limiter: count failures only ---

// rateLimitPeek reports whether key is under limit without recording
// a hit. Paired with rateLimitRecordFailure so successful step-ups do
// not burn the allowance (previously 10 successful confirmations in
// 15 minutes locked the account out of further step-ups).
func (s *Server) rateLimitPeek(key string, limit int, window time.Duration) bool {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	now := time.Now()
	hits := s.authHits[key][:0]
	for _, t := range s.authHits[key] {
		if now.Sub(t) < window {
			hits = append(hits, t)
		}
	}
	s.authHits[key] = hits
	return len(hits) < limit
}

func (s *Server) rateLimitRecordFailure(key string) {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	if s.authHits == nil {
		s.authHits = map[string][]time.Time{}
	}
	s.authHits[key] = append(s.authHits[key], time.Now())
}

// --- 4. token email links: fail-closed base URL ---

// authLinkHostAllowed is the allowlist for hosts that may appear in
// emailed auth-token links (reset / verify / email-change). A spoofed
// Host header must never turn a reset email into a link to an
// attacker site, so anything else fails closed.
func authLinkHostAllowed(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	switch host {
	case "kudicircle.qd.je", "www.kudicircle.qd.je",
		"kudicircle.duckdns.org", "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func authLinkIsLocal(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	switch strings.ToLower(strings.Trim(host, "[]")) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// validAuthBaseURL validates an operator/request supplied base for
// auth-token links: https only (http allowed for localhost dev), no
// credentials/query/fragment, allowlisted host.
func validAuthBaseURL(raw string) (string, bool) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if u.Path != "" && u.Path != "/" {
		return "", false
	}
	if !authLinkHostAllowed(u.Host) {
		return "", false
	}
	if u.Scheme == "https" {
		return raw, true
	}
	if u.Scheme == "http" && authLinkIsLocal(u.Host) {
		return raw, true
	}
	return "", false
}

// authLinkBase resolves the base for an emailed token link, failing
// closed (ok=false) when PUBLIC_BASE_URL is set-but-invalid or the
// request host is not allowlisted. Callers must not issue/send the
// token when ok is false.
func (s *Server) authLinkBase(r *http.Request) (string, bool) {
	if v := strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")); v != "" {
		return validAuthBaseURL(v)
	}
	scheme := "http"
	if s.isSecureRequest(r) {
		scheme = "https"
	}
	return validAuthBaseURL(scheme + "://" + r.Host)
}

// authLinkAllowed re-validates a fully-built auth link (defence in
// depth inside sendAuthEmail, covering callers that still build links
// from baseURL, e.g. oauth.go).
func authLinkAllowed(link string) bool {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if !authLinkHostAllowed(u.Host) {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && authLinkIsLocal(u.Host))
}

// --- 11. credential-change invalidation ---

// invalidateAuthTokens kills every outstanding reset/verify token and
// pending email change for the user. Called on password change/reset
// and email-change confirmation so a leaked older link dies with the
// credential change.
func (s *Server) invalidateAuthTokens(userID int64) {
	_, _ = s.db.Exec(`UPDATE auth_tokens SET used_at=datetime('now')
		WHERE user_id=? AND used_at=''`, userID)
	_, _ = s.db.Exec(`UPDATE pending_email_changes SET used_at=datetime('now')
		WHERE user_id=? AND used_at=''`, userID)
}

// --- 15. blocked-pair notification suppression ---

// notificationBlockedTx reports whether a non-security notification
// from actorID to userID must be suppressed because either side has
// blocked the other. Security-category kinds always pass. A zero
// actor (system) never suppresses.
func notificationBlockedTx(tx *sql.Tx, userID, actorID int64, kind string) bool {
	if actorID == 0 || actorID == userID {
		return false
	}
	if notificationCategory(kind) == "security" {
		return false
	}
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM user_blocks
		WHERE (blocker_id=? AND blocked_id=?) OR (blocker_id=? AND blocked_id=?)`,
		userID, actorID, actorID, userID).Scan(&n)
	return n > 0
}

// --- 2. TOTP secret encryption at rest (optional, env-keyed) ---
//
// When TOTP_ENCRYPTION_KEY is set (32 bytes, base64 or hex), TOTP
// secrets (pending + active) are stored AES-256-GCM encrypted with an
// "enc:v1:" prefix. Legacy plaintext rows keep working and are
// opportunistically re-encrypted on successful verification, so
// enabling the key never breaks existing 2FA. Losing/rotating the key
// makes encrypted secrets unreadable (users would need recovery codes
// / admin reset), so the key must be backed up with the DB backups.
// With no key set, behaviour is exactly as before (plaintext).

const totpEncPrefix = "enc:v1:"

func totpEncryptionKey() ([]byte, bool, error) {
	raw := strings.TrimSpace(os.Getenv("TOTP_ENCRYPTION_KEY"))
	if raw == "" {
		return nil, false, nil
	}
	for _, decode := range []func(string) ([]byte, error){
		base64.StdEncoding.DecodeString,
		base64.RawStdEncoding.DecodeString,
		hex.DecodeString,
	} {
		if key, err := decode(raw); err == nil && len(key) == 32 {
			return key, true, nil
		}
	}
	if len(raw) == 32 {
		return []byte(raw), true, nil
	}
	return nil, true, errors.New("TOTP_ENCRYPTION_KEY must be 32 bytes (base64 or hex)")
}

func encryptTOTPSecret(plain string) (string, error) {
	if plain == "" || strings.HasPrefix(plain, totpEncPrefix) {
		return plain, nil
	}
	key, configured, err := totpEncryptionKey()
	if err != nil {
		return "", err
	}
	if !configured {
		return plain, nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return totpEncPrefix + base64.RawStdEncoding.EncodeToString(sealed), nil
}

func decryptTOTPSecret(stored string) (string, error) {
	if !strings.HasPrefix(stored, totpEncPrefix) {
		return stored, nil // legacy plaintext / no key configured
	}
	key, configured, err := totpEncryptionKey()
	if err != nil {
		return "", err
	}
	if !configured {
		return "", errors.New("TOTP secret is encrypted but TOTP_ENCRYPTION_KEY is not set")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(stored, totpEncPrefix))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("encrypted TOTP secret is truncated")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// --- 14. spam-link check without an HTTP request (scheduled posts) ---

// spamLinkProblem returns a rejection reason when text breaks the
// spam-link policy for this author, or "". Unlike checkSpamLinks it
// writes no response and records no rate hits, so the scheduled-post
// publisher (no request, possibly a different user polling) can use
// it. Blocked domains and link-count limits still apply.
func (s *Server) spamLinkProblem(userID int64, isAdmin bool, kind, text string) string {
	if isAdmin || text == "" {
		return ""
	}
	hosts := extractLinkHosts(text, "")
	if len(hosts) == 0 {
		return ""
	}
	for _, host := range hosts {
		if s.blockedDomain(host) {
			return "links to that site aren't allowed here"
		}
	}
	limit := 5
	if kind == "message" {
		limit = 3
	}
	if s.accountAgeHours(userID) < 24 && limit > 2 {
		limit = 2
	}
	if countLinks(text) > limit {
		return "too many links in one " + kind
	}
	return ""
}

// --- 10. idempotency fingerprint ---
//
// runMoney stores a fingerprint of (method, path, query, canonical
// JSON body minus credentials/volatile fields) with each idempotency
// key. Reusing a key for a different request (different contract,
// amount, outcome…) is a 409 instead of silently replaying the first
// response. readJSON captures the raw body into the request context
// so handlers that already parsed it still fingerprint correctly.

type auditCtxKey string

const auditBodyCtxKey auditCtxKey = "audit-raw-body"

func captureRequestBody(r *http.Request, raw []byte) {
	*r = *r.WithContext(context.WithValue(r.Context(), auditBodyCtxKey, raw))
}

var fingerprintStripKeys = map[string]bool{
	"password": true, "currentpassword": true, "newpassword": true,
	"confirmpassword": true, "totpcode": true, "twofactorcode": true,
	"code": true, "idempotencykey": true, "captchatoken": true,
	"captchaanswer": true, "formstartedat": true,
	"nin": true, "phone": true, "regnumber": true, "tin": true,
}

func stripFingerprintValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if fingerprintStripKeys[strings.ToLower(k)] {
				continue
			}
			out[k] = stripFingerprintValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = stripFingerprintValue(val)
		}
		return out
	default:
		return v
	}
}

func requestFingerprint(r *http.Request) string {
	raw, _ := r.Context().Value(auditBodyCtxKey).([]byte)
	body := strings.TrimSpace(string(raw))
	if body != "" {
		dec := json.NewDecoder(strings.NewReader(body))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err == nil {
			if canon, err := json.Marshal(stripFingerprintValue(v)); err == nil {
				body = string(canon)
			}
		}
	}
	sum := sha256.Sum256([]byte(r.Method + " " + r.URL.Path + "?" + r.URL.RawQuery + "\n" + body))
	return hex.EncodeToString(sum[:])
}

// eitherBlockedTx is eitherBlocked inside a transaction.
func (s *Server) eitherBlockedTx(tx *sql.Tx, a, b int64) bool {
	if a == b {
		return false
	}
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM user_blocks
		WHERE (blocker_id=? AND blocked_id=?) OR (blocker_id=? AND blocked_id=?)`,
		a, b, b, a).Scan(&n)
	return n > 0
}
