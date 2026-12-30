package app

// Provider-ready tiered verification (email / phone / NIN / business).
//
// Safety defaults: NO live identity collection. The provider is
// disabled unless IDENTITY_PROVIDER names one AND its credentials are
// present in the VM environment (never in chat/repo). Only a sandbox
// mock is implemented; real providers (Prembly/Dojah/Youverify/Smile
// ID) plug into identityProvider later and fail closed until then.
// Raw NIN / phone / CAC / TIN values are never stored or logged: only
// status, provider reference, an HMAC hash (for duplicate flagging),
// last-4, name-match result and consent metadata. Duplicate hashes go
// to admin review flag-only — never an auto-ban or auto-reject of the
// account. Verification is optional and never gates basic use.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const verificationConsentVersion = "2026-12-30"

type identityResult struct {
	Status    string // verified | rejected | review
	Reference string
	NameMatch *bool
	Reason    string
}

// identityProvider is the adapter a licensed provider implements.
// Implementations must not log the raw subject value.
type identityProvider interface {
	Name() string
	VerifyNIN(ctx context.Context, nin, fullName string) (identityResult, error)
	VerifyBusiness(ctx context.Context, businessName, regNumber, tin string) (identityResult, error)
	// StartPhoneCheck returns a challenge reference; in sandbox the
	// code is deterministic and returned to the caller for testing.
	StartPhoneCheck(ctx context.Context, phone string) (ref, devCode string, err error)
}

type mockIdentityProvider struct{}

func (mockIdentityProvider) Name() string { return "mock" }

func (mockIdentityProvider) VerifyNIN(_ context.Context, nin, fullName string) (identityResult, error) {
	switch {
	case strings.HasSuffix(nin, "0000"):
		return identityResult{Status: "rejected", Reference: "mock-nin-rejected", Reason: "mock_rejected"}, nil
	case strings.HasSuffix(nin, "1111"):
		return identityResult{Status: "review", Reference: "mock-nin-review", Reason: "mock_review"}, nil
	default:
		match := strings.TrimSpace(fullName) != ""
		return identityResult{Status: "verified", Reference: "mock-nin-ok", NameMatch: &match}, nil
	}
}

func (mockIdentityProvider) VerifyBusiness(_ context.Context, businessName, regNumber, _ string) (identityResult, error) {
	if strings.HasSuffix(regNumber, "0000") {
		return identityResult{Status: "rejected", Reference: "mock-biz-rejected", Reason: "mock_rejected"}, nil
	}
	if strings.HasSuffix(regNumber, "1111") {
		return identityResult{Status: "review", Reference: "mock-biz-review", Reason: "mock_review"}, nil
	}
	match := strings.TrimSpace(businessName) != ""
	return identityResult{Status: "verified", Reference: "mock-biz-ok", NameMatch: &match}, nil
}

func (mockIdentityProvider) StartPhoneCheck(_ context.Context, _ string) (string, string, error) {
	return "mock-phone", "123456", nil
}

// identityProviderFromEnv fails closed: disabled by default, mock only
// in an explicit sandbox, named real providers unavailable until an
// adapter + VM-env credentials exist.
func identityProviderFromEnv() (identityProvider, string) {
	name := strings.ToLower(strings.TrimSpace(os.Getenv("IDENTITY_PROVIDER")))
	switch name {
	case "", "disabled", "off", "none":
		return nil, "disabled"
	case "mock":
		if os.Getenv("IDENTITY_ENV") != "sandbox" || os.Getenv("IDENTITY_MOCK_ENABLED") != "true" {
			return nil, "disabled"
		}
		return mockIdentityProvider{}, "sandbox"
	default:
		// Provider named but no adapter/credentials wired yet.
		if strings.TrimSpace(os.Getenv("IDENTITY_API_KEY")) == "" {
			return nil, "unavailable"
		}
		return nil, "unavailable"
	}
}

func (s *Server) migrateVerification() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS verification_checks(
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			kind TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			provider TEXT NOT NULL DEFAULT '',
			provider_ref TEXT NOT NULL DEFAULT '',
			subject_hash TEXT NOT NULL DEFAULT '',
			subject_last4 TEXT NOT NULL DEFAULT '',
			name_match INTEGER NOT NULL DEFAULT -1,
			reason TEXT NOT NULL DEFAULT '',
			consent_at TEXT NOT NULL DEFAULT '',
			consent_version TEXT NOT NULL DEFAULT '',
			challenge_hash TEXT NOT NULL DEFAULT '',
			attempts INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT NOT NULL DEFAULT '',
			reviewed_by INTEGER NOT NULL DEFAULT 0,
			review_note TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_verification_user ON verification_checks(user_id,kind,id)`,
		`CREATE INDEX IF NOT EXISTS idx_verification_hash ON verification_checks(kind,subject_hash) WHERE subject_hash<>''`,
		`CREATE INDEX IF NOT EXISTS idx_verification_status ON verification_checks(status,id)`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			return err
		}
	}
	s.addColumn("users", "phone_verified", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "nin_verified", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "business_verified", "INTEGER NOT NULL DEFAULT 0")
	return nil
}

func (s *Server) registerVerificationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me/verification", s.requireAuth(s.myVerification))
	mux.HandleFunc("POST /api/me/verification/nin", s.requireAuth(s.verifyNIN))
	mux.HandleFunc("POST /api/me/verification/phone/start", s.requireAuth(s.verifyPhoneStart))
	mux.HandleFunc("POST /api/me/verification/phone/confirm", s.requireAuth(s.verifyPhoneConfirm))
	mux.HandleFunc("POST /api/me/verification/business", s.requireAuth(s.verifyBusinessProvider))
	mux.HandleFunc("GET /api/admin/verifications", s.requireStaff(staffRoleAdmin, s.adminVerifications))
	mux.HandleFunc("POST /api/admin/verifications/{id}/review", s.requireStaff(staffRoleAdmin, s.adminReviewVerification))
}

// decodeSensitiveJSON decodes without captureRequestBody, so raw
// identity values never enter request context / fingerprints / logs.
func decodeSensitiveJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 8192))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func verificationHash(kind, subject string) (string, error) {
	key := strings.TrimSpace(os.Getenv("IDENTITY_HASH_KEY"))
	if key == "" {
		key = strings.TrimSpace(os.Getenv("IDENTITY_HASH_SALT"))
	}
	if key == "" {
		return "", fmt.Errorf("identity hash key not configured")
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("kudicircle-verification:" + kind + ":" + subject))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func last4(s string) string {
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}

var (
	ninRe   = regexp.MustCompile(`^\d{11}$`)
	phoneRe = regexp.MustCompile(`^\+234[789][01]\d{8}$`)
)

func normalizePhone(raw string) string {
	p := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(strings.TrimSpace(raw))
	if strings.HasPrefix(p, "0") && len(p) == 11 {
		p = "+234" + p[1:]
	}
	if strings.HasPrefix(p, "234") && len(p) == 13 {
		p = "+" + p
	}
	return p
}

type verificationCheck struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Provider    string `json:"provider,omitempty"`
	Last4       string `json:"last4,omitempty"`
	NameMatch   *bool  `json:"nameMatch,omitempty"`
	Reason      string `json:"reason,omitempty"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
	ExpiresAt   string `json:"expiresAt,omitempty"`
	UserID      int64  `json:"userId,omitempty"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

func scanVerificationCheck(sc interface{ Scan(...any) error }, admin bool) (verificationCheck, error) {
	var c verificationCheck
	var nameMatch int
	var err error
	if admin {
		err = sc.Scan(&c.ID, &c.UserID, &c.Username, &c.DisplayName, &c.Kind, &c.Status,
			&c.Provider, &c.Last4, &nameMatch, &c.Reason, &c.CreatedAt, &c.UpdatedAt, &c.ExpiresAt)
	} else {
		err = sc.Scan(&c.ID, &c.Kind, &c.Status, &c.Provider, &c.Last4, &nameMatch,
			&c.Reason, &c.CreatedAt, &c.UpdatedAt, &c.ExpiresAt)
	}
	if nameMatch >= 0 {
		b := nameMatch == 1
		c.NameMatch = &b
	}
	return c, err
}

const verificationCols = `id,kind,status,provider,subject_last4,name_match,reason,created_at,updated_at,expires_at`

func (s *Server) latestCheck(userID int64, kind string) *verificationCheck {
	c, err := scanVerificationCheck(s.db.QueryRow(
		`SELECT `+verificationCols+` FROM verification_checks WHERE user_id=? AND kind=? ORDER BY id DESC LIMIT 1`,
		userID, kind), false)
	if err != nil {
		return nil
	}
	return &c
}

func (s *Server) verificationTier(user *User) (tier int, email, phone, nin, business bool) {
	var ev, pv, nv, bv, identity int
	_ = s.db.QueryRow(`SELECT email_verified,COALESCE(phone_verified,0),COALESCE(nin_verified,0),
		COALESCE(business_verified,0),
		COALESCE((SELECT identity_verified FROM freelancer_profiles WHERE user_id=users.id),0)
		FROM users WHERE id=?`, user.ID).Scan(&ev, &pv, &nv, &bv, &identity)
	email, phone, business = ev == 1, pv == 1, bv == 1
	nin = nv == 1 || identity == 1
	switch {
	case business:
		tier = 3
	case nin:
		tier = 2
	case phone:
		tier = 1
	default:
		tier = 0
	}
	return
}

func (s *Server) myVerification(w http.ResponseWriter, r *http.Request, user *User) {
	provider, mode := identityProviderFromEnv()
	tier, email, phone, nin, business := s.verificationTier(user)
	// Existing business document flow status (autopilot_trust.go).
	bizDocStatus := "none"
	var st string
	if err := s.db.QueryRow(`SELECT status FROM business_verifications WHERE user_id=? ORDER BY id DESC LIMIT 1`,
		user.ID).Scan(&st); err == nil {
		bizDocStatus = st
	}
	writeJSON(w, 200, map[string]any{
		"tier": tier, "optional": true, "consentVersion": verificationConsentVersion,
		"providerConfigured": provider != nil, "providerMode": mode,
		"providerName": func() string {
			if provider == nil {
				return ""
			}
			return provider.Name()
		}(),
		"tiers": []map[string]any{
			{"tier": 0, "kind": "email", "verified": email, "available": true},
			{"tier": 1, "kind": "phone", "verified": phone, "available": provider != nil, "check": s.latestCheck(user.ID, "phone")},
			{"tier": 2, "kind": "nin", "verified": nin, "available": provider != nil, "check": s.latestCheck(user.ID, "nin")},
			{"tier": 3, "kind": "business", "verified": business, "available": true,
				"providerAvailable": provider != nil, "documentStatus": bizDocStatus,
				"check": s.latestCheck(user.ID, "business")},
		},
	})
}

// recordCheck stores only hash/last4/metadata. A duplicate subject
// hash on another account forces status=review (flag-only).
func (s *Server) recordCheck(user *User, kind, subject string, provider identityProvider, res identityResult) (verificationCheck, error) {
	hash, err := verificationHash(kind, subject)
	if err != nil {
		return verificationCheck{}, err
	}
	status, reason := res.Status, res.Reason
	var dup int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM verification_checks
		WHERE kind=? AND subject_hash=? AND user_id<>? AND status IN ('verified','review','pending')`,
		kind, hash, user.ID).Scan(&dup)
	if dup > 0 && status == "verified" {
		status, reason = "review", "duplicate_subject"
	}
	nameMatch := -1
	if res.NameMatch != nil {
		nameMatch = boolInt(*res.NameMatch)
	}
	expires := ""
	if status == "verified" {
		expires = time.Now().UTC().AddDate(1, 0, 0).Format("2006-01-02 15:04:05")
	}
	out, err := s.db.Exec(`INSERT INTO verification_checks
		(user_id,kind,status,provider,provider_ref,subject_hash,subject_last4,name_match,reason,
		 consent_at,consent_version,expires_at)
		VALUES(?,?,?,?,?,?,?,?,?,datetime('now'),?,?)`,
		user.ID, kind, status, provider.Name(), res.Reference, hash, last4(subject),
		nameMatch, reason, verificationConsentVersion, expires)
	if err != nil {
		return verificationCheck{}, err
	}
	id, _ := out.LastInsertId()
	if status == "verified" {
		s.applyVerifiedTier(user.ID, kind)
	}
	c, err := scanVerificationCheck(s.db.QueryRow(
		`SELECT `+verificationCols+` FROM verification_checks WHERE id=?`, id), false)
	return c, err
}

func (s *Server) applyVerifiedTier(userID int64, kind string) {
	switch kind {
	case "phone":
		_, _ = s.db.Exec(`UPDATE users SET phone_verified=1 WHERE id=?`, userID)
	case "nin":
		_, _ = s.db.Exec(`UPDATE users SET nin_verified=1 WHERE id=?`, userID)
		_, _ = s.db.Exec(`INSERT INTO freelancer_profiles(user_id,identity_verified) VALUES(?,1)
			ON CONFLICT(user_id) DO UPDATE SET identity_verified=1`, userID)
	case "business":
		_, _ = s.db.Exec(`UPDATE users SET business_verified=1 WHERE id=?`, userID)
	}
}

func providerUnavailable(w http.ResponseWriter) {
	fail(w, 503, "identity verification is not available yet — no details were collected or stored")
}

func (s *Server) verifyNIN(w http.ResponseWriter, r *http.Request, user *User) {
	provider, _ := identityProviderFromEnv()
	if provider == nil {
		providerUnavailable(w) // reject before reading/storing any NIN
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("verify-nin:%d", user.ID), 5, time.Hour) {
		fail(w, 429, "too many verification attempts, please try later")
		return
	}
	var in struct {
		NIN     string `json:"nin"`
		Consent bool   `json:"consent"`
	}
	if err := decodeSensitiveJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	nin := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(in.NIN))
	if !in.Consent {
		fail(w, 400, "consent is required for identity verification")
		return
	}
	if !ninRe.MatchString(nin) {
		fail(w, 400, "enter a valid 11-digit NIN")
		return
	}
	res, err := provider.VerifyNIN(r.Context(), nin, user.Name)
	if err != nil {
		fail(w, 502, "verification provider unavailable, please try later")
		return
	}
	check, err := s.recordCheck(user, "nin", nin, provider, res)
	if err != nil {
		fail(w, 500, "could not record verification")
		return
	}
	writeJSON(w, 200, map[string]any{"check": check})
}

func (s *Server) verifyPhoneStart(w http.ResponseWriter, r *http.Request, user *User) {
	provider, _ := identityProviderFromEnv()
	if provider == nil {
		providerUnavailable(w)
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("verify-phone:%d", user.ID), 5, time.Hour) {
		fail(w, 429, "too many verification attempts, please try later")
		return
	}
	var in struct {
		Phone   string `json:"phone"`
		Consent bool   `json:"consent"`
	}
	if err := decodeSensitiveJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	phone := normalizePhone(in.Phone)
	if !in.Consent {
		fail(w, 400, "consent is required for phone verification")
		return
	}
	if !phoneRe.MatchString(phone) {
		fail(w, 400, "enter a valid Nigerian mobile number")
		return
	}
	ref, devCode, err := provider.StartPhoneCheck(r.Context(), phone)
	if err != nil || devCode == "" {
		fail(w, 502, "verification provider unavailable, please try later")
		return
	}
	hash, err := verificationHash("phone", phone)
	if err != nil {
		fail(w, 500, "could not record verification")
		return
	}
	codeHash, err := verificationHash("phone-code", strconv.FormatInt(user.ID, 10)+":"+devCode)
	if err != nil {
		fail(w, 500, "could not record verification")
		return
	}
	expires := time.Now().UTC().Add(10 * time.Minute).Format("2006-01-02 15:04:05")
	out, err := s.db.Exec(`INSERT INTO verification_checks
		(user_id,kind,status,provider,provider_ref,subject_hash,subject_last4,consent_at,consent_version,challenge_hash,expires_at)
		VALUES(?,'phone','pending',?,?,?,?,datetime('now'),?,?,?)`,
		user.ID, provider.Name(), ref, hash, last4(phone), verificationConsentVersion, codeHash, expires)
	if err != nil {
		fail(w, 500, "could not record verification")
		return
	}
	id, _ := out.LastInsertId()
	resp := map[string]any{"checkId": id, "status": "pending", "last4": last4(phone)}
	if provider.Name() == "mock" {
		resp["devCode"] = devCode // sandbox only; mock cannot run outside it
	}
	writeJSON(w, 200, resp)
}

func (s *Server) verifyPhoneConfirm(w http.ResponseWriter, r *http.Request, user *User) {
	provider, _ := identityProviderFromEnv()
	if provider == nil {
		providerUnavailable(w)
		return
	}
	var in struct {
		CheckID int64  `json:"checkId"`
		Code    string `json:"code"`
	}
	if err := decodeSensitiveJSON(r, &in); err != nil || in.CheckID <= 0 {
		fail(w, 400, "invalid request")
		return
	}
	var status, challengeHash, expiresAt, subjectHash string
	var attempts int
	err := s.db.QueryRow(`SELECT status,challenge_hash,expires_at,attempts,subject_hash
		FROM verification_checks WHERE id=? AND user_id=? AND kind='phone'`, in.CheckID, user.ID).
		Scan(&status, &challengeHash, &expiresAt, &attempts, &subjectHash)
	if err != nil {
		fail(w, 404, "verification not found")
		return
	}
	if status != "pending" {
		fail(w, 409, "this verification is no longer pending")
		return
	}
	if exp, e := time.Parse("2006-01-02 15:04:05", expiresAt); e == nil && time.Now().UTC().After(exp) {
		_, _ = s.db.Exec(`UPDATE verification_checks SET status='expired',updated_at=datetime('now') WHERE id=?`, in.CheckID)
		fail(w, 400, "code expired — start again")
		return
	}
	if attempts >= 5 {
		fail(w, 429, "too many attempts — start again")
		return
	}
	given, err := verificationHash("phone-code", strconv.FormatInt(user.ID, 10)+":"+strings.TrimSpace(in.Code))
	if err != nil {
		fail(w, 500, "could not verify")
		return
	}
	if !hmac.Equal([]byte(given), []byte(challengeHash)) {
		_, _ = s.db.Exec(`UPDATE verification_checks SET attempts=attempts+1,updated_at=datetime('now') WHERE id=?`, in.CheckID)
		fail(w, 400, "incorrect code")
		return
	}
	// Duplicate phone on another account -> review, flag-only.
	finalStatus, reason := "verified", ""
	var dup int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM verification_checks
		WHERE kind='phone' AND subject_hash=? AND user_id<>? AND status IN ('verified','review')`,
		subjectHash, user.ID).Scan(&dup)
	if dup > 0 {
		finalStatus, reason = "review", "duplicate_subject"
	}
	expires := time.Now().UTC().AddDate(1, 0, 0).Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`UPDATE verification_checks SET status=?,reason=?,challenge_hash='',
		expires_at=?,updated_at=datetime('now') WHERE id=? AND status='pending'`,
		finalStatus, reason, expires, in.CheckID); err != nil {
		fail(w, 500, "could not verify")
		return
	}
	if finalStatus == "verified" {
		s.applyVerifiedTier(user.ID, "phone")
	}
	check, _ := scanVerificationCheck(s.db.QueryRow(
		`SELECT `+verificationCols+` FROM verification_checks WHERE id=?`, in.CheckID), false)
	writeJSON(w, 200, map[string]any{"check": check})
}

func (s *Server) verifyBusinessProvider(w http.ResponseWriter, r *http.Request, user *User) {
	provider, _ := identityProviderFromEnv()
	if provider == nil {
		providerUnavailable(w)
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("verify-biz:%d", user.ID), 5, time.Hour) {
		fail(w, 429, "too many verification attempts, please try later")
		return
	}
	var in struct {
		BusinessName string `json:"businessName"`
		RegNumber    string `json:"regNumber"`
		TIN          string `json:"tin"`
		Address      string `json:"address"`
		Consent      bool   `json:"consent"`
	}
	if err := decodeSensitiveJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	reg := strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(in.RegNumber)))
	if !in.Consent {
		fail(w, 400, "consent is required for business verification")
		return
	}
	if len(strings.TrimSpace(in.BusinessName)) < 2 || len(reg) < 5 || len(reg) > 32 {
		fail(w, 400, "enter the registered business name and CAC registration number")
		return
	}
	res, err := provider.VerifyBusiness(r.Context(), strings.TrimSpace(in.BusinessName), reg, strings.TrimSpace(in.TIN))
	if err != nil {
		fail(w, 502, "verification provider unavailable, please try later")
		return
	}
	check, err := s.recordCheck(user, "business", reg, provider, res)
	if err != nil {
		fail(w, 500, "could not record verification")
		return
	}
	writeJSON(w, 200, map[string]any{"check": check})
}

func (s *Server) adminVerifications(w http.ResponseWriter, r *http.Request, user *User) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status == "" {
		status = "review"
	}
	q := `SELECT vc.id,vc.user_id,u.username,u.name,vc.kind,vc.status,vc.provider,
		vc.subject_last4,vc.name_match,vc.reason,vc.created_at,vc.updated_at,vc.expires_at
		FROM verification_checks vc JOIN users u ON u.id=vc.user_id`
	args := []any{}
	if status != "all" {
		q += ` WHERE vc.status=?`
		args = append(args, status)
	}
	q += ` ORDER BY vc.id DESC LIMIT 200`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		fail(w, 500, "could not load verifications")
		return
	}
	defer rows.Close()
	out := []verificationCheck{}
	for rows.Next() {
		c, err := scanVerificationCheck(rows, true)
		if err == nil {
			out = append(out, c)
		}
	}
	writeJSON(w, 200, map[string]any{"verifications": out})
}

// Admin review is flag-only decision on the check itself: approve sets
// the tier flag, reject clears nothing else. No ban/freeze/money action.
func (s *Server) adminReviewVerification(w http.ResponseWriter, r *http.Request, user *User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "invalid verification id")
		return
	}
	var in struct {
		Decision string `json:"decision"` // approve | reject
		Note     string `json:"note"`
	}
	if err := decodeSensitiveJSON(r, &in); err != nil ||
		(in.Decision != "approve" && in.Decision != "reject") {
		fail(w, 400, "decision must be approve or reject")
		return
	}
	var ownerID int64
	var kind, status string
	err = s.db.QueryRow(`SELECT user_id,kind,status FROM verification_checks WHERE id=?`, id).
		Scan(&ownerID, &kind, &status)
	if err == sql.ErrNoRows {
		fail(w, 404, "verification not found")
		return
	}
	if err != nil {
		fail(w, 500, "could not load verification")
		return
	}
	if status != "review" && status != "pending" {
		fail(w, 409, "this verification has already been decided")
		return
	}
	final := "rejected"
	if in.Decision == "approve" {
		final = "verified"
	}
	expires := ""
	if final == "verified" {
		expires = time.Now().UTC().AddDate(1, 0, 0).Format("2006-01-02 15:04:05")
	}
	res, err := s.db.Exec(`UPDATE verification_checks SET status=?,reviewed_by=?,review_note=?,
		expires_at=?,updated_at=datetime('now') WHERE id=? AND status IN ('review','pending')`,
		final, user.ID, strings.TrimSpace(in.Note), expires, id)
	if err != nil {
		fail(w, 500, "could not review verification")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "this verification has already been decided")
		return
	}
	if final == "verified" {
		s.applyVerifiedTier(ownerID, kind)
	}
	s.recordAdminAudit(user.ID, "verification.review", "verification_check", id, kind+":"+final, r)
	s.notify(ownerID, user.ID, "verified",
		"Your "+kind+" verification was "+final+".", id)
	check, _ := scanVerificationCheck(s.db.QueryRow(
		`SELECT `+verificationCols+` FROM verification_checks WHERE id=?`, id), false)
	writeJSON(w, 200, map[string]any{"check": check})
}

// randomVerificationRef is for future provider adapters.
func randomVerificationRef() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var _ = randomVerificationRef
