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
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

var paystackBaseURL = "https://api.paystack.co"

func paystackSecret() string { return strings.TrimSpace(os.Getenv("PAYSTACK_SECRET_KEY")) }
func paystackPublic() string { return strings.TrimSpace(os.Getenv("PAYSTACK_PUBLIC_KEY")) }

func paystackEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("PAYSTACK_ENABLED")), "true") && paystackSecret() != ""
}

// migratePaystack is idempotent and safe to call per request: CREATE
// IF NOT EXISTS plus addColumn for the KC-01 admin-action columns on
// pre-existing tables. (It previously ran behind a process-global
// sync.Once, which silently skipped table creation for any second
// database in the same process — e.g. successive test servers.)
func (s *Server) migratePaystack() error {
	_, err := s.db.Exec(`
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
 admin_action TEXT NOT NULL DEFAULT '',
 admin_action_reason TEXT NOT NULL DEFAULT '',
 admin_action_by INTEGER NOT NULL DEFAULT 0,
 admin_action_at TEXT NOT NULL DEFAULT '',
 admin_action_state TEXT NOT NULL DEFAULT '',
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
	if err != nil {
		return err
	}
	// KC-01 durable admin-action intent on pre-existing tables.
	s.addColumn("paystack_payments", "admin_action", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("paystack_payments", "admin_action_reason", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("paystack_payments", "admin_action_by", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("paystack_payments", "admin_action_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("paystack_payments", "admin_action_state", "TEXT NOT NULL DEFAULT ''")
	// Index only after addColumn: on a pre-KC-01 table the column does
	// not exist yet when the CREATE TABLE above runs (no-op), and an
	// index on the missing column would abort the whole migration.
	_, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_paystack_payments_admin_pending
		ON paystack_payments(admin_action_state) WHERE admin_action_state='pending'`)
	return err
}

func (s *Server) registerPaystackRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/payments/config", s.requireAuth(s.paystackConfig))
	mux.HandleFunc("POST /api/contracts/{id}/paystack/fund", s.requireAuth(s.paystackFund))
	mux.HandleFunc("GET /api/payments/verify/{reference}", s.requireAuth(s.paystackVerify))
	mux.HandleFunc("POST /api/payments/{reference}/dispute", s.requireAuth(s.paystackDispute))
	mux.HandleFunc("POST /api/admin/payments/{reference}/release", s.requireAdmin(s.paystackAdminRelease))
	mux.HandleFunc("POST /api/admin/payments/{reference}/refund", s.requireAdmin(s.paystackAdminRefund))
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
	emitOpsEvent(s.db, "escrow_funded", 2, "contract", opsEntityID(contractID), "escrow_funded_paystack", "none")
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
			if _, derr := s.confirmPaystackDeposit(reference); derr != nil {
				// Signed webhook, money claimed by Paystack, but neither
				// escrow funding nor wallet deposit could be confirmed.
				emitOpsEvent(s.db, "deposit_webhook_failed", 2, "payment", reference, "charge_confirm_failed", "investigate")
			}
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
	emitOpsEvent(s.db, "escrow_dispute", 3, "payment", reference, "payment_disputed", "lee_approval")
	writeJSON(w, 200, map[string]any{"ok": true, "reference": reference, "status": "disputed"})
}

// --- admin release / refund (KC-01) ---
//
// Parity with admin escrow actions (escrow_admin.go): admin-only
// (requireAdmin wrapper AND IsAdmin re-checked in the handler),
// moneyGuard (origin + panic-freeze + per-user rate limit), a written
// reason, step-up via checkStepUp with the same payload fields the
// escrow admin UI sends ({reason,password,twoFactorCode|totpCode} —
// no web caller of /api/admin/payments/ exists yet, so requiring them
// breaks no UI), and an admin_audit_log row written inside the same
// transaction as the ledger posting.
//
// Durable intent / idempotent reconciliation: before any external
// Paystack call the handler claims the row (admin_action* columns,
// admin_action_state='pending') with a compare-and-swap UPDATE, so a
// concurrent second request can never also call Paystack. Release is
// local-ledger only; refund calls POST /refund after the claim. If
// the external refund succeeds but the local completion fails, the
// row stays 'pending', a sev-3 paystack_admin_desync ops event is
// emitted, and the caller gets 502 with the pending state. A retry
// (or reconcilePaystackAdminPending from a coordinator loop)
// re-checks Paystack read-only (GET /refund?transaction=…) and
// completes the local transition idempotently: status-guarded UPDATE,
// ledger posted only if no identical kind+contract+memo row exists,
// contract released/refunded kobo + status updated in the same tx
// (fixing the old desync where contracts.* never moved).
//
// A pending claim younger than paystackAdminPendingFresh is treated
// as in-flight (409 unless read-only reconcile already shows the
// refund); an older claim may be re-driven, because paystackCall
// times out at 20s and Paystack itself rejects a duplicate full
// refund, which we treat as success-reconcile.

const paystackAdminPendingFresh = 90 * time.Second

// paystackAdminCompleteHook is a test seam: when non-nil and it
// returns an error, local completion fails after any external call,
// simulating the external-success/local-failure desync. Nil in prod.
var paystackAdminCompleteHook func() error

type paystackAdminRow struct {
	Reference, Status                    string
	ContractID, ClientID, FreelancerID   int64
	AmountKobo, FeeKobo                  int64
	AdminAction, AdminReason, AdminState string
	AdminBy                              int64
	AdminAt                              string
}

func (s *Server) loadPaystackAdminRow(reference string) (paystackAdminRow, error) {
	var row paystackAdminRow
	err := s.db.QueryRow(`SELECT reference,contract_id,client_id,freelancer_id,amount_kobo,fee_kobo,status,
		COALESCE(admin_action,''),COALESCE(admin_action_reason,''),COALESCE(admin_action_by,0),
		COALESCE(admin_action_at,''),COALESCE(admin_action_state,'')
		FROM paystack_payments WHERE reference=?`, reference).
		Scan(&row.Reference, &row.ContractID, &row.ClientID, &row.FreelancerID,
			&row.AmountKobo, &row.FeeKobo, &row.Status, &row.AdminAction,
			&row.AdminReason, &row.AdminBy, &row.AdminAt, &row.AdminState)
	return row, err
}

func paystackAdminTerminal(action string) string {
	if action == "release" {
		return "released"
	}
	return "refunded"
}

// paystackAdminClaimFresh reports whether a pending claim is young
// enough that its owner may still be mid-external-call. An empty or
// unparseable timestamp (e.g. a manually seeded pending row) is stale.
func paystackAdminClaimFresh(adminAt string) bool {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(adminAt), time.UTC)
	if err != nil {
		return false
	}
	return time.Since(t) < paystackAdminPendingFresh
}

// completePaystackAdminAction performs the local transition for a
// claimed (pending) or legacy terminal row in ONE transaction:
// payment status + admin_action_state='done', ledger (once), contract
// kobo/status, audit row. Returns already=true when the payment was
// already in the terminal state (legacy contract desync is still
// repaired in that case). actorID/reason come from the stored intent
// when reconciling, so the audit trail names the deciding admin.
func (s *Server) completePaystackAdminAction(row paystackAdminRow, action string, actorID int64, reason string) (already bool, err error) {
	if paystackAdminCompleteHook != nil {
		if herr := paystackAdminCompleteHook(); herr != nil {
			return false, herr
		}
	}
	terminal := paystackAdminTerminal(action)
	kind, memo := "paystack_escrow_release", "Escrow released "+row.Reference
	if action == "refund" {
		kind, memo = "paystack_escrow_refund", "Escrow refunded via Paystack "+row.Reference
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var status, state string
	if err := tx.QueryRow(`SELECT status,COALESCE(admin_action_state,'') FROM paystack_payments WHERE reference=?`,
		row.Reference).Scan(&status, &state); err != nil {
		return false, err
	}
	already = status == terminal
	changed := !already
	if !already {
		if status != "funded" && status != "disputed" {
			return false, fmt.Errorf("payment is %s, cannot %s", status, action)
		}
		res, err := tx.Exec(`UPDATE paystack_payments SET status=?,admin_action_state='done',updated_at=datetime('now')
			WHERE reference=? AND status IN ('funded','disputed') AND COALESCE(admin_action_state,'')='pending'`,
			terminal, row.Reference)
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false, fmt.Errorf("payment state changed during %s", action)
		}
	} else {
		// Terminal already. state='done' means a KC-01 completion
		// committed ledger+contract+audit atomically: pure replay,
		// change nothing (re-applying contract kobo would
		// double-count on partial-amount contracts). Any other
		// state is a legacy/pre-KC-01 row: fall through to repair
		// ledger/contract exactly once, then mark done.
		if state == "done" {
			return true, nil
		}
		changed = true
		if _, err := tx.Exec(`UPDATE paystack_payments SET admin_action_state='done',updated_at=datetime('now')
			WHERE reference=?`, row.Reference); err != nil {
			return false, err
		}
	}
	// Ledger exactly once: an identical kind+contract+memo row means a
	// previous completion (or the pre-KC-01 code) already posted it.
	var ledgerCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM ledger_transactions WHERE kind=? AND contract_id=? AND memo=?`,
		kind, row.ContractID, memo).Scan(&ledgerCount); err != nil {
		return false, err
	}
	ledgerExisted := ledgerCount > 0
	if !ledgerExisted {
		changed = true
		var entries []ledgerEntry
		fee := int64(0)
		if action == "release" {
			fee = row.FeeKobo
			entries = []ledgerEntry{{acctEscrow, -row.AmountKobo},
				{userAccount(row.FreelancerID), row.AmountKobo - row.FeeKobo}, {acctPlatform, row.FeeKobo}}
		} else {
			entries = []ledgerEntry{{acctEscrow, -row.AmountKobo}, {acctExternal, row.AmountKobo}}
		}
		if _, err := postLedger(tx, kind, actorID, row.ContractID, row.AmountKobo, fee, memo, entries); err != nil {
			return false, err
		}
	}
	// Contract row in the same tx (mirror releaseEscrow/refundEscrow
	// accounting + escrow_admin status mapping). Only account the
	// kobo if the contract still holds at least this payment's
	// amount; if it holds less and the ledger already existed, the
	// kobo were already accounted — never double-count. Less-but-
	// nonzero with no ledger is a genuine desync: roll back, stay
	// pending, let the ops event surface it.
	if row.ContractID > 0 {
		var cStatus string
		var cAmount, cReleased, cRefunded int64
		cerr := tx.QueryRow(`SELECT status,amount_kobo,COALESCE(released_kobo,0),COALESCE(refunded_kobo,0)
			FROM contracts WHERE id=?`, row.ContractID).Scan(&cStatus, &cAmount, &cReleased, &cRefunded)
		if cerr != nil {
			return false, cerr
		}
		remaining := cAmount - cReleased - cRefunded
		switch {
		case remaining >= row.AmountKobo:
			changed = true
			to := cStatus
			switch {
			case cStatus == "disputed":
				to = "resolved"
			case remaining == row.AmountKobo && action == "release" && escrowIsHeld(cStatus):
				to = "completed"
			case remaining == row.AmountKobo && action == "refund" && escrowIsHeld(cStatus):
				to = "cancelled"
			}
			releasedDelta, refundedDelta := int64(0), int64(0)
			if action == "release" {
				releasedDelta = row.AmountKobo
			} else {
				refundedDelta = row.AmountKobo
			}
			if _, err := tx.Exec(`UPDATE contracts SET status=?,
				released_kobo=COALESCE(released_kobo,0)+?,refunded_kobo=COALESCE(refunded_kobo,0)+?,
				escrow_frozen=0,escrow_frozen_at='',escrow_frozen_by=0,escrow_freeze_reason='',
				resolution=CASE WHEN status='disputed' THEN ? ELSE resolution END,
				updated_at=datetime('now') WHERE id=?`,
				to, releasedDelta, refundedDelta, reason, row.ContractID); err != nil {
				return false, err
			}
		case ledgerExisted && remaining <= 0:
			// Already fully accounted by the earlier posting.
		default:
			return false, fmt.Errorf("contract remaining %d kobo cannot cover %s of %d kobo (desync)",
				remaining, action, row.AmountKobo)
		}
	}
	if changed {
		recordAdminAuditTx(tx, actorID, "paystack."+action, "paystack_payment", row.ContractID,
			fmt.Sprintf("reference=%s amountKobo=%d reason=%s", row.Reference, row.AmountKobo, reason))
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return already, nil
}

// paystackRefundAlreadyDone checks Paystack read-only for an existing
// refund on this transaction. A list item only counts when it can be
// tied to this reference (transaction_reference / reference / nested
// transaction.reference) and, when an amount is present, to the full
// payment amount — Paystack's list filter is ID-based and may be
// ignored, so an unrelated processed refund must never complete this
// payment. found=false with err=nil means no tied refund was shown;
// err!=nil means unknown. Either way a stale claim may re-drive the
// POST, where Paystack's duplicate-full-refund rejection (treated as
// success-reconcile) is the backstop.
func paystackRefundAlreadyDone(reference string, amountKobo int64) (found bool, err error) {
	out, code, err := paystackCall("GET", "/refund?transaction="+url.QueryEscape(reference), nil)
	if err != nil || code >= 300 {
		return false, fmt.Errorf("paystack refund lookup failed (code %d)", code)
	}
	data, _ := out["data"].([]any)
	for _, item := range data {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		switch strings.ToLower(fmt.Sprint(m["status"])) {
		case "processed", "pending", "processing":
		default:
			continue
		}
		tied := fmt.Sprint(m["transaction_reference"]) == reference ||
			fmt.Sprint(m["reference"]) == reference
		if txn, ok := m["transaction"].(map[string]any); ok &&
			fmt.Sprint(txn["reference"]) == reference {
			tied = true
		}
		if !tied {
			continue
		}
		if amt, ok := m["amount"].(float64); ok && int64(amt) != amountKobo {
			continue // partial refund: not this full-refund intent
		}
		return true, nil
	}
	return false, nil
}

// drivePaystackAdminRefund performs the external refund for an
// already-claimed pending row, then completes locally. Outcome:
//   - done: local transition committed (or already terminal).
//   - pending=true: external outcome unknown or local completion
//     failed after external success — row stays pending for reconcile.
//   - rejected=true: Paystack definitively refused (4xx, not
//     already-refunded); claim marked failed so a fresh attempt may
//     re-claim.
func (s *Server) drivePaystackAdminRefund(row paystackAdminRow, actorID int64, reason string) (done, pending, rejected bool) {
	out, code, err := paystackCall("POST", "/refund", map[string]any{"transaction": row.Reference})
	msg := strings.ToLower(fmt.Sprint(out["message"]))
	alreadyRefunded := strings.Contains(msg, "already refunded") ||
		strings.Contains(msg, "fully refunded") || strings.Contains(msg, "already been refunded")
	switch {
	case err == nil && code < 300, alreadyRefunded:
		// External success (or Paystack says it already happened):
		// complete locally; failure here is the desync case.
		if _, cerr := s.completePaystackAdminAction(row, "refund", actorID, reason); cerr != nil {
			log.Printf("paystack admin refund completion pending ref=%s: %v", row.Reference, cerr)
			emitOpsEventWindow(s.db, "paystack_admin_desync", 3, "payment", row.Reference,
				"paystack_admin_refund_pending", "investigate", time.Hour)
			return false, true, false
		}
		return true, false, false
	case err == nil && code >= 400 && code < 500 && code != 408 && code != 429:
		_, _ = s.db.Exec(`UPDATE paystack_payments SET admin_action_state='failed',updated_at=datetime('now')
			WHERE reference=? AND admin_action_state='pending'`, row.Reference)
		return false, false, true
	default: // transport error or 5xx: outcome unknown, stay pending
		emitOpsEventWindow(s.db, "paystack_admin_desync", 3, "payment", row.Reference,
			"paystack_admin_refund_unknown", "investigate", time.Hour)
		return false, true, false
	}
}

// reconcilePaystackAdminRow attempts to finish one pending row
// without a new admin decision: release completes locally; refund
// first checks Paystack read-only and only re-drives the POST when
// the claim is stale and Paystack shows no refund. Returns true when
// the row reached its terminal state.
func (s *Server) reconcilePaystackAdminRow(row paystackAdminRow) bool {
	actorID, reason := row.AdminBy, row.AdminReason
	if actorID == 0 {
		actorID = row.ClientID // audit actor fallback; intent predates KC-01 columns
	}
	switch row.AdminAction {
	case "release":
		_, err := s.completePaystackAdminAction(row, "release", actorID, reason)
		if err != nil {
			log.Printf("paystack admin release completion pending ref=%s: %v", row.Reference, err)
			emitOpsEventWindow(s.db, "paystack_admin_desync", 3, "payment", row.Reference,
				"paystack_admin_release_pending", "investigate", time.Hour)
		}
		return err == nil
	case "refund":
		if !paystackEnabled() {
			return false
		}
		found, err := paystackRefundAlreadyDone(row.Reference, row.AmountKobo)
		if err == nil && found {
			if _, cerr := s.completePaystackAdminAction(row, "refund", actorID, reason); cerr != nil {
				emitOpsEventWindow(s.db, "paystack_admin_desync", 3, "payment", row.Reference,
					"paystack_admin_refund_pending", "investigate", time.Hour)
				return false
			}
			return true
		}
		if paystackAdminClaimFresh(row.AdminAt) {
			return false // owner may still be mid-call; never double-call
		}
		// Stale claim and no confirmed refund: re-drive under a CAS
		// on the old timestamp so two reconcilers cannot both POST.
		res, cerr := s.db.Exec(`UPDATE paystack_payments SET admin_action_at=datetime('now'),updated_at=datetime('now')
			WHERE reference=? AND admin_action_state='pending' AND COALESCE(admin_action_at,'')=?`,
			row.Reference, row.AdminAt)
		if cerr != nil {
			return false
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false
		}
		done, _, _ := s.drivePaystackAdminRefund(row, actorID, reason)
		return done
	}
	return false
}

// reconcilePaystackAdminPending finishes every pending admin action
// it safely can and returns how many reached a terminal state. It is
// safe to call repeatedly/concurrently (CAS claims + status-guarded
// completion). Coordinator: wire into a periodic loop; handler
// retries also reconcile their own row inline.
func (s *Server) reconcilePaystackAdminPending() (int, error) {
	if err := s.migratePaystack(); err != nil {
		return 0, err
	}
	rows, err := s.db.Query(`SELECT reference FROM paystack_payments
		WHERE admin_action_state='pending' ORDER BY id LIMIT 100`)
	if err != nil {
		return 0, err
	}
	var refs []string
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) == nil {
			refs = append(refs, ref)
		}
	}
	rows.Close()
	done := 0
	for _, ref := range refs {
		row, err := s.loadPaystackAdminRow(ref)
		if err == nil && row.AdminState == "pending" && s.reconcilePaystackAdminRow(row) {
			done++
		}
	}
	return done, nil
}

func (s *Server) paystackAdminRelease(w http.ResponseWriter, r *http.Request, user *User) {
	s.paystackAdminAction(w, r, user, "release")
}

func (s *Server) paystackAdminRefund(w http.ResponseWriter, r *http.Request, user *User) {
	s.paystackAdminAction(w, r, user, "refund")
}

func (s *Server) paystackAdminAction(w http.ResponseWriter, r *http.Request, user *User, action string) {
	// Admin-only in the handler regardless of the route wrapper.
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !s.moneyGuard(w, r, user, "paystack_admin_"+action) {
		return
	}
	var in struct {
		Reason        string `json:"reason"`
		Password      string `json:"password"`
		TwoFactorCode string `json:"twoFactorCode"`
		TOTPCode      string `json:"totpCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" {
		fail(w, 400, "a written reason is required to "+action+" this payment")
		return
	}
	if len(in.Reason) > 2000 {
		fail(w, 400, "reason max 2,000 chars")
		return
	}
	if action == "refund" && !paystackEnabled() {
		fail(w, 503, "payments are not enabled yet")
		return
	}
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "payments unavailable")
		return
	}
	reference := r.PathValue("reference")
	row, err := s.loadPaystackAdminRow(reference)
	if err != nil {
		fail(w, 404, "payment not found")
		return
	}
	if user.ID == row.ClientID || user.ID == row.FreelancerID {
		fail(w, 403, "admins cannot manage escrow on their own contracts")
		return
	}
	terminal := paystackAdminTerminal(action)
	respondDone := func(already bool) {
		body := map[string]any{"ok": true, "reference": reference, "status": terminal,
			"adminActionState": "done"}
		if already {
			body["already"+strings.ToUpper(terminal[:1])+terminal[1:]] = true
		}
		if action == "release" {
			body["netKobo"] = row.AmountKobo - row.FeeKobo
			body["feeKobo"] = row.FeeKobo
		}
		writeJSON(w, 200, body)
	}
	// Idempotent replay of a settled payment moves nothing: no
	// step-up burned (escrow-admin replay pattern), but a legacy
	// contract/ledger desync is still repaired.
	if row.Status == terminal && row.AdminState != "pending" {
		if _, cerr := s.completePaystackAdminAction(row, action, user.ID, in.Reason); cerr != nil {
			emitOpsEventWindow(s.db, "paystack_admin_desync", 3, "payment", reference,
				"paystack_admin_repair_failed", "investigate", time.Hour)
			fail(w, 502, "payment is "+terminal+" but local records need reconciliation")
			return
		}
		respondDone(true)
		return
	}
	if row.Status != "funded" && row.Status != "disputed" {
		fail(w, 409, "payment is not funded")
		return
	}
	if row.AdminState == "pending" && row.AdminAction != action {
		fail(w, 409, "another admin action ("+row.AdminAction+") is already in progress for this payment")
		return
	}
	// Pre-flight contract checks BEFORE any external call, so we
	// never refund/release money the contract ledger already settled
	// through the escrow-admin path (double-pay guard).
	var cStatus string
	var cAmount, cReleased, cRefunded int64
	var cFrozen int
	if err := s.db.QueryRow(`SELECT status,amount_kobo,COALESCE(released_kobo,0),COALESCE(refunded_kobo,0),
		COALESCE(escrow_frozen,0) FROM contracts WHERE id=?`, row.ContractID).
		Scan(&cStatus, &cAmount, &cReleased, &cRefunded, &cFrozen); err != nil {
		fail(w, 409, "contract for this payment not found — manual reconciliation required")
		return
	}
	if action == "release" && cFrozen == 1 {
		fail(w, 409, "escrow is frozen for this contract — unfreeze it before releasing")
		return
	}
	if remaining := cAmount - cReleased - cRefunded; remaining < row.AmountKobo || escrowIsSettled(cStatus) {
		fail(w, 409, "contract escrow already settled or partially settled — manual reconciliation required")
		return
	}
	// Step-up (same mechanism/fields as admin escrow actions) before
	// claiming or moving anything. A pending retry also requires it:
	// money may still move on this request.
	code := in.TwoFactorCode
	if code == "" {
		code = in.TOTPCode
	}
	if !s.checkStepUp(w, r, user, "paystack_admin_"+action, in.Password, code) {
		return
	}
	if row.AdminState == "pending" {
		// Retry of a durable intent: reconcile, never blindly
		// re-call. Fresh claim = owner may be mid-call.
		if s.reconcilePaystackAdminRow(row) {
			respondDone(false)
			return
		}
		// Re-read: reconcile may have marked it failed (definitive
		// Paystack rejection), in which case fall through to a
		// fresh claim below.
		row, err = s.loadPaystackAdminRow(reference)
		if err != nil {
			fail(w, 500, "payment unavailable")
			return
		}
		if row.Status == terminal {
			respondDone(true)
			return
		}
		if row.AdminState == "pending" {
			writeJSON(w, 409, map[string]any{"ok": false, "reference": reference,
				"status": row.Status, "adminActionState": "pending",
				"error": "admin " + action + " already in progress for this payment"})
			return
		}
		if row.AdminState == "failed" {
			// Reconcile just re-drove and Paystack definitively
			// rejected it; do not POST again in this request.
			fail(w, 502, "Paystack refund failed")
			return
		}
	}
	// Claim the intent durably (CAS): exactly one concurrent request
	// wins and may call Paystack; the loser gets 409.
	res, err := s.db.Exec(`UPDATE paystack_payments SET admin_action=?,admin_action_reason=?,
		admin_action_by=?,admin_action_at=datetime('now'),admin_action_state='pending',updated_at=datetime('now')
		WHERE reference=? AND status IN ('funded','disputed')
		AND COALESCE(admin_action_state,'') IN ('','failed')`,
		action, in.Reason, user.ID, reference)
	if err != nil {
		fail(w, 500, "could not record admin action")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeJSON(w, 409, map[string]any{"ok": false, "reference": reference,
			"adminActionState": "pending",
			"error":            "admin " + action + " already in progress for this payment"})
		return
	}
	row.AdminAction, row.AdminReason, row.AdminBy, row.AdminState = action, in.Reason, user.ID, "pending"
	if action == "release" {
		// Local ledger only — no external call — but the same
		// claim/pending discipline applies if completion fails.
		if _, cerr := s.completePaystackAdminAction(row, action, user.ID, in.Reason); cerr != nil {
			log.Printf("paystack admin release completion pending ref=%s: %v", reference, cerr)
			emitOpsEventWindow(s.db, "paystack_admin_desync", 3, "payment", reference,
				"paystack_admin_release_pending", "investigate", time.Hour)
			writeJSON(w, 502, map[string]any{"ok": false, "reference": reference,
				"status": row.Status, "adminActionState": "pending",
				"error": "release recorded but local completion failed — retry to reconcile"})
			return
		}
		respondDone(false)
		return
	}
	done, pending, _ := s.drivePaystackAdminRefund(row, user.ID, in.Reason)
	switch {
	case done:
		respondDone(false)
	case pending:
		writeJSON(w, 502, map[string]any{"ok": false, "reference": reference,
			"status": row.Status, "adminActionState": "pending",
			"error": "refund outcome pending reconciliation — retry to reconcile, do not refund again elsewhere"})
	default:
		fail(w, 502, "Paystack refund failed")
	}
}

// --- wallet deposit via Paystack ---

func (s *Server) paystackWalletDeposit(w http.ResponseWriter, r *http.Request, user *User, amount int64) {
	if err := s.migratePaystack(); err != nil {
		fail(w, 500, "payments unavailable")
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
