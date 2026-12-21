package app

// Live Paystack escrow for KudiCircle contracts.
//
// Flow: client funds a contract -> Paystack hosted checkout -> webhook
// (HMAC-SHA512 signature) and/or verify endpoint confirm with Paystack
// -> ledger external -> escrow (FUNDED). Admin releases (escrow ->
// freelancer net + platform commission) or refunds (Paystack refund API,
// then escrow -> external). Either party can dispute, which freezes
// release/refund until an admin resolves via release or refund.
//
// Safety:
// - Feature flag: PAYSTACK_ENABLED=true AND PAYSTACK_SECRET_KEY set,
// otherwise every endpoint returns 503 and no money moves.
// - Keys come from the environment (VM paystack.env, mode 600, loaded
// by systemd EnvironmentFile). Never in git, chat, or the frontend.
// PAYSTACK_PUBLIC_KEY is exposed to the client for inline checkout.
// - Amounts are server-computed from the contract, integer kobo, NGN.
// - References are unique; funding/release/refund are idempotent via
// conditional status updates inside one transaction.
// - Webhook raw events are stored once (payload-hash unique) and
// re-verified against the Paystack API before any ledger movement.

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var paystackBaseURL = "https://api.paystack.co"

func paystackSecret() string { return strings.TrimSpace(os.Getenv("PAYSTACK_SECRET_KEY")) }
func paystackPublic() string { return strings.TrimSpace(os.Getenv("PAYSTACK_PUBLIC_KEY")) }

func paystackEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("PAYSTACK_ENABLED")), "true") && paystackSecret() != ""
}

var paystackMigrateOnce sync.Once
var paystackMigrateErr error

func (s *Server) migratePaystack() error {
	paystackMigrateOnce.Do(func() {
		_, paystackMigrateErr = s.db.Exec(`
CREATE TABLE IF NOT EXISTS paystack_payments(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 reference TEXT NOT NULL UNIQUE,
 contract_id INTEGER NOT NULL REFERENCES contracts(id),
 client_id INTEGER NOT NULL REFERENCES users(id),
 freelancer_id INTEGER NOT NULL REFERENCES users(id),
 amount_kobo INTEGER NOT NULL,
 fee_kobo INTEGER NOT NULL DEFAULT 0,
 currency TEXT NOT NULL DEFAULT 'NGN',
 status TEXT NOT NULL DEFAULT 'pending',
 authorization_url TEXT NOT NULL DEFAULT '',
 channel TEXT NOT NULL DEFAULT '',
 dispute_reason TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL DEFAULT (datetime('now')),
 updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_paystack_payments_contract ON paystack_payments(contract_id,status);
CREATE TABLE IF NOT EXISTS paystack_deposits(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 reference TEXT NOT NULL UNIQUE,
 user_id INTEGER NOT NULL REFERENCES users(id),
 amount_kobo INTEGER NOT NULL,
 fee_kobo INTEGER NOT NULL DEFAULT 0,
 currency TEXT NOT NULL DEFAULT 'NGN',
 status TEXT NOT NULL DEFAULT 'pending',
 authorization_url TEXT NOT NULL DEFAULT '',
 channel TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL DEFAULT (datetime('now')),
 updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS paystack_events(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 event_type TEXT NOT NULL DEFAULT '',
 reference TEXT NOT NULL DEFAULT '',
 payload_hash TEXT NOT NULL UNIQUE,
 signature_valid INTEGER NOT NULL DEFAULT 0,
 processed INTEGER NOT NULL DEFAULT 0,
 created_at TEXT NOT NULL DEFAULT (datetime('now'))
);`)
	})
	return paystackMigrateErr
}

func (s *Server) registerPaystackRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/payments/config", s.requireAuth(s.paystackConfig))
	mux.HandleFunc("POST /api/contracts/{id}/paystack/fund", s.requireAuth(s.paystackFund))
	mux.HandleFunc("GET /api/payments/verify/{reference}", s.requireAuth(s.paystackVerify))
	mux.HandleFunc("POST /api/payments/{reference}/dispute", s.requireAuth(s.paystackDispute))
	mux.HandleFunc("POST /api/admin/payments/{reference}/release", s.requireAuth(s.paystackAdminRelease))
	mux.HandleFunc("POST /api/admin/payments/{reference}/refund", s.requireAuth(s.paystackAdminRefund))
	mux.HandleFunc("POST /webhooks/paystack", s.paystackWebhook)
}

func (s *Server) paystackConfig(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, map[string]any{
		"enabled":   paystackEnabled(),
		"publicKey": paystackPublic(),
		"currency":  "NGN",
	})
}

// --- Paystack API client (only place that talks to Paystack) ---

func paystackCall(method, path string, body any) (map[string]any, int, error) {
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, paystackBaseURL+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+paystackSecret())
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out, resp.StatusCode, nil
}

func paystackData(out map[string]any) map[string]any {
	if d, ok := out["data"].(map[string]any); ok {
		return d
	}
	return map[string]any{}
}

func newPaystackReference(contractID int64) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("kc_esc_%d_%s", contractID, hex.EncodeToString(b))
}

// --- fund ---

func (s *Server) paystackFund(w http.ResponseWriter, r *http.Request, user *User) {
	if !paystackEnabled() {
		fail(w, 503, "payments are not enabled yet")
		return
	}
	if !s.moneyGuard(w, r, user, "paystack_fund") {
		return
	}
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "payments unavailable")
		return
	}
	contractID, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var clientID, freelancerID, amount int64
	var status string
	if err := s.db.QueryRow(`SELECT client_id,freelancer_id,amount_kobo,status FROM contracts WHERE id=?`,
		contractID).Scan(&clientID, &freelancerID, &amount, &status); err != nil {
		fail(w, 404, "contract not found")
		return
	}
	if clientID != user.ID {
		fail(w, 403, "only the client can fund this contract")
		return
	}
	if amount <= 0 {
		fail(w, 400, "invalid contract amount")
		return
	}
	// Already funded? Return existing state, never double-charge.
	var existingRef, existingStatus string
	if err := s.db.QueryRow(`SELECT reference,status FROM paystack_payments
		WHERE contract_id=? AND status IN ('funded','released','disputed') ORDER BY id DESC LIMIT 1`,
		contractID).Scan(&existingRef, &existingStatus); err == nil {
		writeJSON(w, 200, map[string]any{"ok": true, "reference": existingRef, "status": existingStatus, "alreadyFunded": true})
		return
	}
	// Contracts created from wallet balance already hold escrow; never
	// charge again for the same contract.
	var escrowFunded int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM ledger_transactions WHERE contract_id=? AND kind IN ('escrow_fund','paystack_escrow_fund')`, contractID).Scan(&escrowFunded)
	if escrowFunded > 0 {
		writeJSON(w, 200, map[string]any{"ok": true, "status": "funded", "alreadyFunded": true})
		return
	}
	reference := newPaystackReference(contractID)
	fees := s.feeSettings()
	fee := feeFromBps(amount, fees.CommissionBps)
	if _, err := s.db.Exec(`INSERT INTO paystack_payments(reference,contract_id,client_id,freelancer_id,amount_kobo,fee_kobo)
		VALUES(?,?,?,?,?,?)`, reference, contractID, clientID, freelancerID, amount, fee); err != nil {
		fail(w, 500, "could not start payment")
		return
	}
	callback := strings.TrimSpace(os.Getenv("PAYSTACK_CALLBACK_URL"))
	out, code, err := paystackCall("POST", "/transaction/initialize", map[string]any{
		"email": user.Email, "amount": amount, "currency": "NGN",
		"reference": reference, "callback_url": callback,
		"metadata": map[string]any{"contract_id": contractID, "escrow": true},
	})
	data := paystackData(out)
	authURL, _ := data["authorization_url"].(string)
	if err != nil || code >= 300 || authURL == "" {
		_, _ = s.db.Exec(`UPDATE paystack_payments SET status='failed',updated_at=datetime('now') WHERE reference=?`, reference)
		fail(w, 502, "could not initialize payment with Paystack")
		return
	}
	_, _ = s.db.Exec(`UPDATE paystack_payments SET authorization_url=?,updated_at=datetime('now') WHERE reference=?`, authURL, reference)
	writeJSON(w, 201, map[string]any{"ok": true, "reference": reference, "authorizationUrl": authURL,
		"amountKobo": amount, "feeKobo": fee, "currency": "NGN", "status": "pending"})
}

// --- confirm funding (shared by webhook + verify) ---

// confirmPaystackFunding verifies with Paystack, then ledgers
// external -> escrow exactly once. Returns resulting status.
func (s *Server) confirmPaystackFunding(reference string) (string, error) {
	if err := s.migratePaystack(); err != nil {
		return "", err
	}
	var contractID, clientID, amount int64
	var status string
	if err := s.db.QueryRow(`SELECT contract_id,client_id,amount_kobo,status FROM paystack_payments WHERE reference=?`,
		reference).Scan(&contractID, &clientID, &amount, &status); err != nil {
		return "", fmt.Errorf("unknown reference")
	}
	if status == "funded" || status == "released" || status == "disputed" || status == "refunded" {
		return status, nil // idempotent
	}
	out, code, err := paystackCall("GET", "/transaction/verify/"+reference, nil)
	if err != nil || code >= 300 {
		return status, fmt.Errorf("paystack verify failed")
	}
	data := paystackData(out)
	payStatus, _ := data["status"].(string)
	paidAmount, _ := data["amount"].(float64)
	currency, _ := data["currency"].(string)
	channel, _ := data["channel"].(string)
	if payStatus != "success" {
		if payStatus == "failed" || payStatus == "abandoned" {
			_, _ = s.db.Exec(`UPDATE paystack_payments SET status='failed',updated_at=datetime('now') WHERE reference=? AND status='pending'`, reference)
			return "failed", nil
		}
		return status, nil
	}
	if int64(paidAmount) != amount || !strings.EqualFold(currency, "NGN") {
		// Amount mismatch: freeze for admin, never fund silently.
		_, _ = s.db.Exec(`UPDATE paystack_payments SET status='disputed',dispute_reason='amount mismatch',updated_at=datetime('now') WHERE reference=? AND status='pending'`, reference)
		return "disputed", fmt.Errorf("amount mismatch")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return status, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE paystack_payments SET status='funded',channel=?,updated_at=datetime('now')
		WHERE reference=? AND status='pending'`, channel, reference)
	if err != nil {
		return status, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "funded", nil // concurrent confirm won
	}
	if _, err := postLedger(tx, "paystack_escrow_fund", clientID, contractID, amount, 0,
		"Escrow funded via Paystack "+reference,
		[]ledgerEntry{{acctExternal, -amount}, {acctEscrow, amount}}); err != nil {
		return status, err
	}
	if err := tx.Commit(); err != nil {
		return status, err
	}
	return "funded", nil
}

func (s *Server) paystackVerify(w http.ResponseWriter, r *http.Request, user *User) {
	if !paystackEnabled() {
		fail(w, 503, "payments are not enabled yet")
		return
	}
	reference := r.PathValue("reference")
	var clientID, freelancerID int64
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "payments unavailable")
		return
	}
	if err := s.db.QueryRow(`SELECT client_id,freelancer_id FROM paystack_payments WHERE reference=?`,
		reference).Scan(&clientID, &freelancerID); err != nil {
		var ownerID int64
		if derr := s.db.QueryRow(`SELECT user_id FROM paystack_deposits WHERE reference=?`, reference).Scan(&ownerID); derr != nil {
			fail(w, 404, "payment not found")
			return
		}
		if user.ID != ownerID && !user.IsAdmin {
			fail(w, 403, "not your payment")
			return
		}
		status, err := s.confirmPaystackDeposit(reference)
		if err != nil && status == "" {
			fail(w, 502, "could not verify payment")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "reference": reference, "status": status})
		return
	}
	if user.ID != clientID && user.ID != freelancerID && !user.IsAdmin {
		fail(w, 403, "not your payment")
		return
	}
	status, err := s.confirmPaystackFunding(reference)
	if err != nil && status == "" {
		fail(w, 502, "could not verify payment")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "reference": reference, "status": status})
}

// --- webhook ---

func validPaystackSignature(raw []byte, signature, secret string) bool {
	if signature == "" || secret == "" {
		return false
	}
	mac := hmac.New(sha512.New, []byte(secret))
	mac.Write(raw)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(signature)), []byte(expected))
}

func (s *Server) paystackWebhook(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		fail(w, 400, "bad body")
		return
	}
	if !validPaystackSignature(raw, r.Header.Get("x-paystack-signature"), paystackSecret()) {
		fail(w, 400, "invalid signature")
		return
	}
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "unavailable")
		return
	}
	var event struct {
		Event string         `json:"event"`
		Data  map[string]any `json:"data"`
	}
	_ = json.Unmarshal(raw, &event)
	reference, _ := event.Data["reference"].(string)
	hash := sha256.Sum256(raw)
	// Store once; duplicate delivery is a no-op but still 200.
	res, err := s.db.Exec(`INSERT OR IGNORE INTO paystack_events(event_type,reference,payload_hash,signature_valid)
		VALUES(?,?,?,1)`, event.Event, reference, hex.EncodeToString(hash[:]))
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			writeJSON(w, 200, map[string]any{"ok": true, "duplicate": true})
			return
		}
	}
	if strings.HasPrefix(event.Event, "transfer.") {
		s.handleTransferWebhook(event.Event, event.Data)
	}
	if event.Event == "charge.success" && reference != "" {
		if _, err := s.confirmPaystackFunding(reference); err != nil {
			_, _ = s.confirmPaystackDeposit(reference)
		}
	}
	_, _ = s.db.Exec(`UPDATE paystack_events SET processed=1 WHERE payload_hash=?`, hex.EncodeToString(hash[:]))
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- dispute / release / refund ---

func (s *Server) paystackDispute(w http.ResponseWriter, r *http.Request, user *User) {
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "payments unavailable")
		return
	}
	reference := r.PathValue("reference")
	var in struct {
		Reason string `json:"reason"`
	}
	_ = readJSON(r, &in)
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.Reason) > 500 {
		fail(w, 400, "reason too long")
		return
	}
	res, err := s.db.Exec(`UPDATE paystack_payments SET status='disputed',dispute_reason=?,updated_at=datetime('now')
		WHERE reference=? AND status='funded' AND (client_id=? OR freelancer_id=?)`,
		in.Reason, reference, user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not open dispute")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "payment is not in a disputable state")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "reference": reference, "status": "disputed"})
}

func (s *Server) paystackAdminRelease(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "payments unavailable")
		return
	}
	reference := r.PathValue("reference")
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "transaction failed")
		return
	}
	defer tx.Rollback()
	var contractID, freelancerID, amount, fee int64
	var status string
	if err := tx.QueryRow(`SELECT contract_id,freelancer_id,amount_kobo,fee_kobo,status FROM paystack_payments WHERE reference=?`,
		reference).Scan(&contractID, &freelancerID, &amount, &fee, &status); err != nil {
		fail(w, 404, "payment not found")
		return
	}
	if status == "released" {
		writeJSON(w, 200, map[string]any{"ok": true, "reference": reference, "status": "released", "alreadyReleased": true})
		return
	}
	if status != "funded" && status != "disputed" {
		fail(w, 409, "payment is not funded")
		return
	}
	res, err := tx.Exec(`UPDATE paystack_payments SET status='released',updated_at=datetime('now')
		WHERE reference=? AND status IN ('funded','disputed')`, reference)
	if err != nil {
		fail(w, 500, "release failed")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "payment state changed")
		return
	}
	if _, err := postLedger(tx, "paystack_escrow_release", user.ID, contractID, amount, fee,
		"Escrow released "+reference,
		[]ledgerEntry{{acctEscrow, -amount}, {userAccount(freelancerID), amount - fee}, {acctPlatform, fee}}); err != nil {
		fail(w, 500, "release failed")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "transaction failed")
		return
	}
	s.recordAdminAudit(user.ID, "paystack.release", "paystack_payment", contractID, reference, r)
	writeJSON(w, 200, map[string]any{"ok": true, "reference": reference, "status": "released",
		"netKobo": amount - fee, "feeKobo": fee})
}

func (s *Server) paystackAdminRefund(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !paystackEnabled() {
		fail(w, 503, "payments are not enabled yet")
		return
	}
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "payments unavailable")
		return
	}
	reference := r.PathValue("reference")
	var contractID, amount int64
	var status string
	if err := s.db.QueryRow(`SELECT contract_id,amount_kobo,status FROM paystack_payments WHERE reference=?`,
		reference).Scan(&contractID, &amount, &status); err != nil {
		fail(w, 404, "payment not found")
		return
	}
	if status == "refunded" {
		writeJSON(w, 200, map[string]any{"ok": true, "reference": reference, "status": "refunded", "alreadyRefunded": true})
		return
	}
	if status != "funded" && status != "disputed" {
		fail(w, 409, "payment is not funded")
		return
	}
	// Refund to original payment method via Paystack first; ledger only
	// after Paystack accepts, so books never claim a refund that failed.
	_, code, err := paystackCall("POST", "/refund", map[string]any{"transaction": reference})
	if err != nil || code >= 300 {
		fail(w, 502, "Paystack refund failed")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "transaction failed")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE paystack_payments SET status='refunded',updated_at=datetime('now')
		WHERE reference=? AND status IN ('funded','disputed')`, reference)
	if err != nil {
		fail(w, 500, "refund failed")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "payment state changed")
		return
	}
	if _, err := postLedger(tx, "paystack_escrow_refund", user.ID, contractID, amount, 0,
		"Escrow refunded via Paystack "+reference,
		[]ledgerEntry{{acctEscrow, -amount}, {acctExternal, amount}}); err != nil {
		fail(w, 500, "refund failed")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "transaction failed")
		return
	}
	s.recordAdminAudit(user.ID, "paystack.refund", "paystack_payment", contractID, reference, r)
	writeJSON(w, 200, map[string]any{"ok": true, "reference": reference, "status": "refunded"})
}

// --- wallet deposit via Paystack ---

func (s *Server) paystackWalletDeposit(w http.ResponseWriter, r *http.Request, user *User, amount int64) {
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "payments unavailable")
		return
	}
	// Velocity + daily caps count credited deposits and pending checkouts.
	var hourCount, hourSum, daySum int64
	_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(amount_kobo),0) FROM paystack_deposits
		WHERE user_id=? AND status IN ('pending','credited') AND created_at >= datetime('now','-1 hour')`, user.ID).Scan(&hourCount, &hourSum)
	if hourCount >= depositMaxPerHour || hourSum+amount > depositMaxHourKobo {
		fail(w, 429, "hourly deposit limit reached — please wait a bit")
		return
	}
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM paystack_deposits
		WHERE user_id=? AND status IN ('pending','credited') AND date(created_at)=date('now')`, user.ID).Scan(&daySum)
	if daySum+amount > depositMaxDay {
		fail(w, 400, "daily deposit limit is ₦100,000")
		return
	}
	fees := s.feeSettings()
	fee := feeFromBps(amount, fees.DepositBps)
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	reference := "kc_dep_" + hex.EncodeToString(b)
	if _, err := s.db.Exec(`INSERT INTO paystack_deposits(reference,user_id,amount_kobo,fee_kobo) VALUES(?,?,?,?)`,
		reference, user.ID, amount, fee); err != nil {
		fail(w, 500, "could not start deposit")
		return
	}
	callback := strings.TrimSpace(os.Getenv("PAYSTACK_CALLBACK_URL"))
	out, code, err := paystackCall("POST", "/transaction/initialize", map[string]any{
		"email": user.Email, "amount": amount, "currency": "NGN",
		"reference": reference, "callback_url": callback,
		"metadata": map[string]any{"wallet_deposit": true, "user_id": user.ID},
	})
	data := paystackData(out)
	authURL, _ := data["authorization_url"].(string)
	if err != nil || code >= 300 || authURL == "" {
		_, _ = s.db.Exec(`UPDATE paystack_deposits SET status='failed',updated_at=datetime('now') WHERE reference=?`, reference)
		fail(w, 502, "could not initialize payment with Paystack")
		return
	}
	_, _ = s.db.Exec(`UPDATE paystack_deposits SET authorization_url=?,updated_at=datetime('now') WHERE reference=?`, authURL, reference)
	writeJSON(w, 201, map[string]any{"ok": true, "reference": reference, "authorizationUrl": authURL,
		"amountKobo": amount, "feeKobo": fee, "netKobo": amount - fee, "currency": "NGN", "status": "pending"})
}

func (s *Server) confirmPaystackDeposit(reference string) (string, error) {
	if err := s.migratePaystack(); err != nil {
		return "", err
	}
	var userID, amount, fee int64
	var status string
	if err := s.db.QueryRow(`SELECT user_id,amount_kobo,fee_kobo,status FROM paystack_deposits WHERE reference=?`,
		reference).Scan(&userID, &amount, &fee, &status); err != nil {
		return "", fmt.Errorf("unknown reference")
	}
	if status == "credited" || status == "failed" {
		return status, nil
	}
	out, code, err := paystackCall("GET", "/transaction/verify/"+reference, nil)
	if err != nil || code >= 300 {
		return status, fmt.Errorf("paystack verify failed")
	}
	data := paystackData(out)
	payStatus, _ := data["status"].(string)
	paidAmount, _ := data["amount"].(float64)
	currency, _ := data["currency"].(string)
	channel, _ := data["channel"].(string)
	if payStatus != "success" {
		if payStatus == "failed" || payStatus == "abandoned" {
			_, _ = s.db.Exec(`UPDATE paystack_deposits SET status='failed',updated_at=datetime('now') WHERE reference=? AND status='pending'`, reference)
			return "failed", nil
		}
		return status, nil
	}
	if int64(paidAmount) != amount || !strings.EqualFold(currency, "NGN") {
		_, _ = s.db.Exec(`UPDATE paystack_deposits SET status='failed',updated_at=datetime('now') WHERE reference=? AND status='pending'`, reference)
		return "failed", fmt.Errorf("amount mismatch")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return status, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE paystack_deposits SET status='credited',channel=?,updated_at=datetime('now')
		WHERE reference=? AND status='pending'`, channel, reference)
	if err != nil {
		return status, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "credited", nil
	}
	if _, err := postLedger(tx, "deposit", userID, 0, amount, fee,
		"Wallet deposit via Paystack "+reference, []ledgerEntry{
			{acctExternal, -amount},
			{userAccount(userID), amount - fee},
			{acctPlatform, fee},
		}); err != nil {
		return status, err
	}
	if err := tx.Commit(); err != nil {
		return status, err
	}
	return "credited", nil
}
