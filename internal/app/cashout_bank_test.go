package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBankEncryptionRoundTrip(t *testing.T) {
	t.Setenv("BANK_ENCRYPTION_KEY", "test-key")
	enc, err := encryptBankField("0123456789")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "0123456789") {
		t.Fatal("ciphertext leaks account number")
	}
	dec, err := decryptBankField(enc)
	if err != nil || dec != "0123456789" {
		t.Fatalf("round trip: %q %v", dec, err)
	}
}

func TestCashoutBankAndTransferOnce(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@bank.chat", "Admin")
	user := signup(t, ts, "user@bank.chat", "User")
	t.Setenv("PAYSTACK_ENABLED", "true")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_test")
	transfers := 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/bank/resolve":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "data": map[string]any{"account_name": "USER TEST", "account_number": "0123456789"}})
		case r.URL.Path == "/transferrecipient":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "data": map[string]any{"recipient_code": "RCP_test"}})
		case r.URL.Path == "/transfer":
			transfers++
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "data": map[string]any{"transfer_code": "TRF_test", "status": "success", "reference": "kc_cash_1"}})
		case strings.HasPrefix(r.URL.Path, "/transfer/verify/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "data": map[string]any{"status": "success"}})
		default:
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": false})
		}
	}))
	defer mock.Close()
	old := paystackBaseURL
	paystackBaseURL = mock.URL
	defer func() { paystackBaseURL = old }()

	// Cash-out without bank details is blocked when Paystack is live.
	makeCashoutEligible(t, s, user.userID)
	if _, err := s.db.Exec(`INSERT INTO ledger_accounts(id,kind) VALUES(?, 'user') ON CONFLICT(id) DO NOTHING`, userAccount(user.userID)); err != nil {
		t.Fatal(err)
	}
	tx, _ := s.db.Begin()
	if _, err := postLedger(tx, "deposit", user.userID, 0, 500000, 0, "seed", []ledgerEntry{{acctExternal, -500000}, {userAccount(user.userID), 500000}}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	if status, body := user.do("POST", "/api/wallet/cashout", cashoutPayload("2000"), "bank-cash-0"); status != 400 {
		t.Fatalf("cashout without bank: %d %v", status, body)
	}
	// Save bank: resolved name wins, number masked, stored encrypted.
	status, body := user.do("PUT", "/api/wallet/bank-account", map[string]any{
		"bankCode": "058", "bankName": "GTBank", "accountName": "Wrong Name",
		"accountNumber": "0123456789", "password": "mango-tractor-42",
	}, "")
	if status != 200 {
		t.Fatalf("save bank: %d %v", status, body)
	}
	ba := body["bankAccount"].(map[string]any)
	if ba["accountName"] != "USER TEST" || ba["maskedNumber"] != "••••••6789" || ba["verified"] != true {
		t.Fatalf("bank view: %v", ba)
	}
	var enc string
	_ = s.db.QueryRow(`SELECT account_number_enc FROM bank_accounts WHERE user_id=?`, user.userID).Scan(&enc)
	if strings.Contains(enc, "0123456789") {
		t.Fatal("account number stored in plaintext")
	}
	// Cash-out snapshots bank; admin approval triggers exactly one transfer.
	status, body = user.do("POST", "/api/wallet/cashout", cashoutPayload("2000"), "bank-cash-1")
	if status != 201 {
		t.Fatalf("cashout: %d %v", status, body)
	}
	id := int64(body["id"].(float64))
	status, body = admin.do("POST", "/api/admin/cashouts/1/review", map[string]any{
		"approve": true, "password": "mango-tractor-42",
	}, "bank-review-1")
	_ = id
	if status != 200 {
		t.Fatalf("approve: %d %v", status, body)
	}
	if transfers != 1 {
		t.Fatalf("transfers = %d, want 1", transfers)
	}
	var tsStatus, bankName, last4 string
	_ = s.db.QueryRow(`SELECT transfer_status,bank_name,account_last4 FROM cashout_requests WHERE id=?`, id).
		Scan(&tsStatus, &bankName, &last4)
	if tsStatus != "success" || bankName != "GTBank" || last4 != "6789" {
		t.Fatalf("cashout row: %q %q %q", tsStatus, bankName, last4)
	}
	// Retry pay: idempotent, no second transfer.
	if st, err := s.initiateCashoutTransfer(id); err != nil || st != "success" || transfers != 1 {
		t.Fatalf("retry: %q %v transfers=%d", st, err, transfers)
	}
}
