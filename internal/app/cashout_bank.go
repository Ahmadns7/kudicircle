package app

// Cash-out bank details + Paystack transfers.
//
// - User saves one Nigerian bank account (bank, account name, 10-digit
//   account number) behind step-up auth. When Paystack is enabled the
//   account is resolved via Paystack (authoritative account name) and a
//   transfer recipient is created; unverifiable accounts are rejected.
// - Account name/number are stored AES-256-GCM encrypted (key from
//   BANK_ENCRYPTION_KEY, else derived from the Paystack secret which
//   already lives only in the VM env file, mode 600). Only last-4 is
//   ever returned to clients (masked display, incl. admin queue).
// - Cash-out requests snapshot the bank account. Money only leaves via
//   Paystack transfer AFTER an admin approves the cash-out (existing
//   review flow); approval auto-attempts the transfer, admins can retry
//   from the queue. Transfer reference is deterministic per cash-out
//   (kc_cash_<id>) and verified with Paystack before any re-attempt, so
//   a retry can never double-pay. Webhook transfer.* events reconcile
//   status; failures notify admins and never auto re-credit the wallet.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

func (s *Server) migrateBank() error {
	// Idempotent and safe to call repeatedly (also across test DBs).
	{
		if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS bank_accounts(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 user_id INTEGER NOT NULL UNIQUE REFERENCES users(id),
 bank_code TEXT NOT NULL,
 bank_name TEXT NOT NULL DEFAULT '',
 account_name_enc TEXT NOT NULL,
 account_number_enc TEXT NOT NULL,
 account_last4 TEXT NOT NULL,
 recipient_code TEXT NOT NULL DEFAULT '',
 verified INTEGER NOT NULL DEFAULT 0,
 created_at TEXT NOT NULL DEFAULT (datetime('now')),
 updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);`); err != nil {
			return err
		}
		// Snapshot + transfer tracking columns on cashout_requests.
		cols := map[string]string{
			"bank_account_id":    "INTEGER NOT NULL DEFAULT 0",
			"bank_name":          "TEXT NOT NULL DEFAULT ''",
			"account_last4":      "TEXT NOT NULL DEFAULT ''",
			"transfer_reference": "TEXT NOT NULL DEFAULT ''",
			"transfer_code":      "TEXT NOT NULL DEFAULT ''",
			"transfer_status":    "TEXT NOT NULL DEFAULT ''",
		}
		existing := map[string]bool{}
		rows, err := s.db.Query(`PRAGMA table_info(cashout_requests)`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var cid int
			var name, typ string
			var notnull, pk int
			var dflt any
			if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil {
				existing[name] = true
			}
		}
		rows.Close()
		for name, decl := range cols {
			if !existing[name] {
				if _, err := s.db.Exec(`ALTER TABLE cashout_requests ADD COLUMN ` + name + ` ` + decl); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *Server) registerBankRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/wallet/banks", s.requireAuth(s.listBanks))
	mux.HandleFunc("GET /api/wallet/bank-account", s.requireAuth(s.getBankAccount))
	mux.HandleFunc("PUT /api/wallet/bank-account", s.requireAuth(s.saveBankAccount))
	mux.HandleFunc("POST /api/admin/cashouts/{id}/pay", s.requireAuth(s.adminPayCashout))
}

// --- encryption at rest ---

func bankKey() []byte {
	secret := strings.TrimSpace(os.Getenv("BANK_ENCRYPTION_KEY"))
	if secret == "" {
		secret = paystackSecret()
	}
	if secret == "" {
		return nil
	}
	h := sha256.Sum256([]byte("kudicircle-bank:" + secret))
	return h[:]
}

func encryptBankField(plain string) (string, error) {
	key := bankKey()
	if key == nil {
		return "", fmt.Errorf("encryption key not configured")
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
	return base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil)), nil
}

func decryptBankField(enc string) (string, error) {
	key := bankKey()
	if key == nil {
		return "", fmt.Errorf("encryption key not configured")
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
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
		return "", fmt.Errorf("ciphertext too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	return string(plain), err
}

// --- bank list / account ---

func (s *Server) listBanks(w http.ResponseWriter, r *http.Request, user *User) {
	if !paystackEnabled() {
		fail(w, 503, "payments are not enabled yet")
		return
	}
	out, code, err := paystackCall("GET", "/bank?currency=NGN&perPage=100", nil)
	if err != nil || code >= 300 {
		fail(w, 502, "could not load bank list")
		return
	}
	banks := []map[string]any{}
	if list, ok := out["data"].([]any); ok {
		for _, item := range list {
			if b, ok := item.(map[string]any); ok {
				name, _ := b["name"].(string)
				codeStr, _ := b["code"].(string)
				if name != "" && codeStr != "" {
					banks = append(banks, map[string]any{"name": name, "code": codeStr})
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{"banks": banks})
}

type bankAccountView struct {
	BankCode     string `json:"bankCode"`
	BankName     string `json:"bankName"`
	AccountName  string `json:"accountName"`
	MaskedNumber string `json:"maskedNumber"`
	Verified     bool   `json:"verified"`
	UpdatedAt    string `json:"updatedAt"`
}

func (s *Server) bankAccountFor(userID int64) (*bankAccountView, int64, error) {
	if err := s.migrateBank(); err != nil {
		return nil, 0, err
	}
	var id int64
	var v bankAccountView
	var nameEnc, last4 string
	var verified int
	err := s.db.QueryRow(`SELECT id,bank_code,bank_name,account_name_enc,account_last4,verified,updated_at
		FROM bank_accounts WHERE user_id=?`, userID).
		Scan(&id, &v.BankCode, &v.BankName, &nameEnc, &last4, &verified, &v.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	v.AccountName, _ = decryptBankField(nameEnc)
	v.MaskedNumber = "••••••" + last4
	v.Verified = verified == 1
	return &v, id, nil
}

func (s *Server) getBankAccount(w http.ResponseWriter, r *http.Request, user *User) {
	v, _, err := s.bankAccountFor(user.ID)
	if err != nil {
		fail(w, 500, "could not load bank account")
		return
	}
	writeJSON(w, 200, map[string]any{"bankAccount": v})
}

func (s *Server) saveBankAccount(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "bank_account") {
		return
	}
	var in struct {
		BankCode      string `json:"bankCode"`
		BankName      string `json:"bankName"`
		AccountName   string `json:"accountName"`
		AccountNumber string `json:"accountNumber"`
		Password      string `json:"password"`
		TwoFactorCode string `json:"twoFactorCode"`
		TOTPCode      string `json:"totpCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.BankCode = strings.TrimSpace(in.BankCode)
	in.BankName = strings.TrimSpace(in.BankName)
	in.AccountName = strings.TrimSpace(in.AccountName)
	in.AccountNumber = strings.ReplaceAll(strings.TrimSpace(in.AccountNumber), " ", "")
	if in.BankCode == "" || len(in.BankCode) > 10 || in.AccountName == "" || len(in.AccountName) > 100 {
		fail(w, 400, "bank and account name are required")
		return
	}
	if len(in.AccountNumber) != 10 {
		fail(w, 400, "account number must be 10 digits")
		return
	}
	for _, c := range in.AccountNumber {
		if c < '0' || c > '9' {
			fail(w, 400, "account number must be 10 digits")
			return
		}
	}
	code := in.TwoFactorCode
	if code == "" {
		code = in.TOTPCode
	}
	if !s.checkStepUp(w, r, user, "wallet_bank_account", in.Password, code) {
		return
	}
	if err := s.migrateBank(); err != nil {
		fail(w, 500, "bank accounts unavailable")
		return
	}
	verified := 0
	recipientCode := ""
	if paystackEnabled() {
		// Resolve: Paystack returns the authoritative account name.
		q := url.Values{"account_number": {in.AccountNumber}, "bank_code": {in.BankCode}}
		out, httpCode, err := paystackCall("GET", "/bank/resolve?"+q.Encode(), nil)
		data := paystackData(out)
		resolved, _ := data["account_name"].(string)
		if err != nil || httpCode >= 300 || resolved == "" {
			fail(w, 400, "could not verify this account with the bank — check the number and bank")
			return
		}
		in.AccountName = resolved
		verified = 1
		// Transfer recipient for payouts.
		out, httpCode, err = paystackCall("POST", "/transferrecipient", map[string]any{
			"type": "nuban", "name": in.AccountName, "account_number": in.AccountNumber,
			"bank_code": in.BankCode, "currency": "NGN",
		})
		recipientCode, _ = paystackData(out)["recipient_code"].(string)
		if err != nil || httpCode >= 300 || recipientCode == "" {
			fail(w, 502, "account verified but payout setup failed — try again")
			return
		}
	}
	nameEnc, err := encryptBankField(in.AccountName)
	if err != nil {
		fail(w, 503, "secure storage is not configured yet")
		return
	}
	numEnc, err := encryptBankField(in.AccountNumber)
	if err != nil {
		fail(w, 503, "secure storage is not configured yet")
		return
	}
	last4 := in.AccountNumber[6:]
	if _, err := s.db.Exec(`INSERT INTO bank_accounts(user_id,bank_code,bank_name,account_name_enc,account_number_enc,account_last4,recipient_code,verified)
		VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET bank_code=excluded.bank_code,bank_name=excluded.bank_name,
		account_name_enc=excluded.account_name_enc,account_number_enc=excluded.account_number_enc,
		account_last4=excluded.account_last4,recipient_code=excluded.recipient_code,
		verified=excluded.verified,updated_at=datetime('now')`,
		user.ID, in.BankCode, in.BankName, nameEnc, numEnc, last4, recipientCode, verified); err != nil {
		fail(w, 500, "could not save bank account")
		return
	}
	v, _, _ := s.bankAccountFor(user.ID)
	writeJSON(w, 200, map[string]any{"ok": true, "bankAccount": v})
}

// --- payout (admin approval only) ---

// initiateCashoutTransfer pays an APPROVED cash-out via Paystack.
// Idempotent: deterministic reference, verified before re-attempt.
func (s *Server) initiateCashoutTransfer(cashoutID int64) (string, error) {
	if err := s.migrateBank(); err != nil {
		return "", err
	}
	var ownerID, amount, fee, bankAccountID int64
	var status, transferStatus, transferRef string
	if err := s.db.QueryRow(`SELECT user_id,amount_kobo,fee_kobo,status,bank_account_id,transfer_status,transfer_reference
		FROM cashout_requests WHERE id=?`, cashoutID).
		Scan(&ownerID, &amount, &fee, &status, &bankAccountID, &transferStatus, &transferRef); err != nil {
		return "", fmt.Errorf("cash-out not found")
	}
	if status != "approved" {
		return transferStatus, fmt.Errorf("cash-out is not approved")
	}
	if transferStatus == "success" {
		return "success", nil
	}
	if !paystackEnabled() {
		return transferStatus, fmt.Errorf("payments are not enabled")
	}
	if transferRef == "" {
		transferRef = fmt.Sprintf("kc_cash_%d", cashoutID)
	}
	// If a transfer may already exist at Paystack, verify before paying again.
	if transferStatus != "" {
		out, code, err := paystackCall("GET", "/transfer/verify/"+transferRef, nil)
		if err == nil && code < 300 {
			st, _ := paystackData(out)["status"].(string)
			if st == "success" || st == "pending" || st == "otp" || st == "processing" {
				_, _ = s.db.Exec(`UPDATE cashout_requests SET transfer_status=?,transfer_reference=?,updated_at=datetime('now') WHERE id=?`,
					st, transferRef, cashoutID)
				return st, nil
			}
		}
	}
	var recipientCode string
	if bankAccountID > 0 {
		_ = s.db.QueryRow(`SELECT recipient_code FROM bank_accounts WHERE id=?`, bankAccountID).Scan(&recipientCode)
	}
	if recipientCode == "" {
		// Recipient may be missing if bank was saved before Paystack was
		// enabled; create it now from the encrypted details.
		var bankCode, nameEnc, numEnc string
		if err := s.db.QueryRow(`SELECT bank_code,account_name_enc,account_number_enc FROM bank_accounts WHERE user_id=?`,
			ownerID).Scan(&bankCode, &nameEnc, &numEnc); err != nil {
			return transferStatus, fmt.Errorf("user has no bank account on file")
		}
		name, err1 := decryptBankField(nameEnc)
		number, err2 := decryptBankField(numEnc)
		if err1 != nil || err2 != nil {
			return transferStatus, fmt.Errorf("could not read bank details")
		}
		out, code, err := paystackCall("POST", "/transferrecipient", map[string]any{
			"type": "nuban", "name": name, "account_number": number, "bank_code": bankCode, "currency": "NGN",
		})
		recipientCode, _ = paystackData(out)["recipient_code"].(string)
		if err != nil || code >= 300 || recipientCode == "" {
			return transferStatus, fmt.Errorf("could not create payout recipient")
		}
		_, _ = s.db.Exec(`UPDATE bank_accounts SET recipient_code=?,updated_at=datetime('now') WHERE user_id=?`, recipientCode, ownerID)
	}
	// Claim the attempt so concurrent retries don't both call Paystack.
	res, err := s.db.Exec(`UPDATE cashout_requests SET transfer_status='initiating',transfer_reference=?,updated_at=datetime('now')
		WHERE id=? AND status='approved' AND transfer_status IN ('','failed','reversed')`, transferRef, cashoutID)
	if err != nil {
		return transferStatus, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return transferStatus, fmt.Errorf("transfer already in progress")
	}
	out, code, err := paystackCall("POST", "/transfer", map[string]any{
		"source": "balance", "amount": amount - fee, "recipient": recipientCode,
		"reason": "KudiCircle cash-out", "reference": transferRef,
	})
	data := paystackData(out)
	transferCode, _ := data["transfer_code"].(string)
	st, _ := data["status"].(string)
	if err != nil || code >= 300 || transferCode == "" {
		_, _ = s.db.Exec(`UPDATE cashout_requests SET transfer_status='failed',updated_at=datetime('now') WHERE id=?`, cashoutID)
		emitOpsEvent(s.db, "payout_failed", 3, "cashout", opsEntityID(cashoutID), "transfer_failed", "investigate")
		msg, _ := out["message"].(string)
		if msg == "" {
			msg = "Paystack transfer failed"
		}
		return "failed", fmt.Errorf("%s", msg)
	}
	if st == "" {
		st = "pending"
	}
	_, _ = s.db.Exec(`UPDATE cashout_requests SET transfer_status=?,transfer_code=?,updated_at=datetime('now') WHERE id=?`,
		st, transferCode, cashoutID)
	return st, nil
}

func (s *Server) adminPayCashout(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !s.moneyGuard(w, r, user, "cashout_pay") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Password      string `json:"password"`
		TotpCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	_ = readJSON(r, &in)
	if !s.masterStepUp(w, r, user, "admin.cashout.pay", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	st, err := s.initiateCashoutTransfer(id)
	if err != nil {
		s.recordAdminAudit(user.ID, "cashout.pay_failed", "cashout", id, err.Error(), r)
		fail(w, 502, err.Error())
		return
	}
	s.recordAdminAudit(user.ID, "cashout.pay", "cashout", id, "transfer status "+st, r)
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "transferStatus": st})
}

// handleTransferWebhook reconciles transfer.success/failed/reversed.
func (s *Server) handleTransferWebhook(event string, data map[string]any) {
	reference, _ := data["reference"].(string)
	if reference == "" {
		return
	}
	if err := s.migrateBank(); err != nil {
		return
	}
	st := strings.TrimPrefix(event, "transfer.")
	if st != "success" && st != "failed" && st != "reversed" {
		return
	}
	var id, ownerID int64
	if err := s.db.QueryRow(`SELECT id,user_id FROM cashout_requests WHERE transfer_reference=?`, reference).
		Scan(&id, &ownerID); err != nil {
		return
	}
	_, _ = s.db.Exec(`UPDATE cashout_requests SET transfer_status=?,updated_at=datetime('now') WHERE id=?`, st, id)
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	if st == "success" {
		notifyTx(tx, ownerID, 0, "cashout_paid", "Your cash-out was sent to your bank account", id)
	} else {
		emitOpsEvent(tx, "payout_failed", 3, "cashout", opsEntityID(id), "transfer_"+st, "investigate")
		notifyAdminsTx(tx, ownerID, "cashout_transfer_"+st,
			fmt.Sprintf("Cash-out #%d transfer %s — check Paystack balance/details, then retry from the queue", id, st), id)
		notifyTx(tx, ownerID, 0, "cashout_transfer_"+st, "Your cash-out payout hit a problem — support is on it", id)
	}
	_ = tx.Commit()
}
