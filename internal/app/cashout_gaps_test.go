package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Cash-out gaps 1-4 (100x receipt): stale-claim recovery, immutable
// bank snapshot, monotonic webhooks, approved-unpayable refund.

type mockPaystack struct {
	transfers     int
	lastRecipient string
	verifyCode    int
	verifyStatus  string
	transferCode  int
	transferState string
	finalized     int
}

func (m *mockPaystack) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := func(v map[string]any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case r.URL.Path == "/bank/resolve":
			enc(map[string]any{"status": true, "data": map[string]any{
				"account_name": "USER TEST", "account_number": r.URL.Query().Get("account_number")}})
		case r.URL.Path == "/transferrecipient":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			num, _ := in["account_number"].(string)
			enc(map[string]any{"status": true, "data": map[string]any{"recipient_code": "RCP_" + num}})
		case r.URL.Path == "/transfer":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			m.transfers++
			m.lastRecipient, _ = in["recipient"].(string)
			if m.transferCode >= 300 {
				w.WriteHeader(m.transferCode)
				enc(map[string]any{"status": false, "message": "transfer rejected"})
				return
			}
			st := m.transferState
			if st == "" {
				st = "success"
			}
			enc(map[string]any{"status": true, "data": map[string]any{
				"transfer_code": "TRF_test", "status": st, "reference": in["reference"]}})
		case r.URL.Path == "/transfer/finalize_transfer":
			m.finalized++
			enc(map[string]any{"status": true, "data": map[string]any{"status": "success"}})
		case strings.HasPrefix(r.URL.Path, "/transfer/verify/"):
			if m.verifyCode >= 300 {
				w.WriteHeader(m.verifyCode)
				enc(map[string]any{"status": false, "message": "Transfer not found"})
				return
			}
			enc(map[string]any{"status": true, "data": map[string]any{"status": m.verifyStatus}})
		default:
			w.WriteHeader(404)
			enc(map[string]any{"status": false})
		}
	}))
	t.Cleanup(srv.Close)
	old := paystackBaseURL
	paystackBaseURL = srv.URL
	t.Cleanup(func() { paystackBaseURL = old })
	t.Setenv("PAYSTACK_ENABLED", "true")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_test")
	return srv
}

func seedBalance(t *testing.T, s *Server, userID, kobo int64) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO ledger_accounts(id,kind) VALUES(?, 'user') ON CONFLICT(id) DO NOTHING`,
		userAccount(userID)); err != nil {
		t.Fatal(err)
	}
	tx, _ := s.db.Begin()
	if _, err := postLedger(tx, "deposit", userID, 0, kobo, 0, "seed",
		[]ledgerEntry{{acctExternal, -kobo}, {userAccount(userID), kobo}}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
}

func saveBank(t *testing.T, user *testClient, number string) {
	t.Helper()
	status, body := user.do("PUT", "/api/wallet/bank-account", map[string]any{
		"bankCode": "058", "bankName": "GTBank", "accountName": "User Test",
		"accountNumber": number, "password": "mango-tractor-42",
	}, "")
	if status != 200 {
		t.Fatalf("save bank %s: %d %v", number, status, body)
	}
}

func requestCashout(t *testing.T, s *Server, user *testClient, key string) int64 {
	t.Helper()
	makeCashoutEligible(t, s, user.userID)
	status, body := user.do("POST", "/api/wallet/cashout", cashoutPayload("2000"), key)
	if status != 201 {
		t.Fatalf("cashout: %d %v", status, body)
	}
	return int64(body["id"].(float64))
}

// Gap 2: changing bank after requesting must not move the payout.
func TestCashoutBankSnapshotImmutable(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@snap.chat", "Admin")
	user := signup(t, ts, "user@snap.chat", "User")
	m := &mockPaystack{verifyCode: 404}
	m.server(t)
	seedBalance(t, s, user.userID, 500000)
	saveBank(t, user, "0123456789")
	id := requestCashout(t, s, user, "snap-1")
	saveBank(t, user, "9876543210") // user changes bank before approval
	status, body := admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", id),
		map[string]any{"approve": true, "password": "mango-tractor-42"}, "snap-review")
	if status != 200 {
		t.Fatalf("approve: %d %v", status, body)
	}
	if m.lastRecipient != "RCP_0123456789" {
		t.Fatalf("payout went to %q, want snapshot recipient RCP_0123456789", m.lastRecipient)
	}
	var last4, snapRecipient string
	_ = s.db.QueryRow(`SELECT account_last4,recipient_code FROM cashout_requests WHERE id=?`, id).
		Scan(&last4, &snapRecipient)
	if last4 != "6789" || snapRecipient != "RCP_0123456789" {
		t.Fatalf("snapshot row: last4=%q recipient=%q", last4, snapRecipient)
	}
}

// Gap 1: stale initiating claim recovers only after verify proves no
// live transfer; fresh claim and inconclusive verify never re-pay.
func TestCashoutStaleInitiatingRecovery(t *testing.T) {
	s, ts := newTestServer(t)
	_ = signup(t, ts, "admin@stale.chat", "Admin")
	user := signup(t, ts, "user@stale.chat", "User")
	m := &mockPaystack{verifyCode: 404}
	m.server(t)
	seedBalance(t, s, user.userID, 500000)
	saveBank(t, user, "0123456789")
	id := requestCashout(t, s, user, "stale-1")
	approve := func(claimedAgo string) {
		if _, err := s.db.Exec(`UPDATE cashout_requests SET status='approved',transfer_status='initiating',
			transfer_reference=?,transfer_claimed_at=datetime('now',?) WHERE id=?`,
			fmt.Sprintf("kc_cash_%d", id), claimedAgo, id); err != nil {
			t.Fatal(err)
		}
	}
	// Fresh claim: another attempt may be in flight — refuse.
	approve("-1 minutes")
	if _, err := s.initiateCashoutTransfer(id); err == nil || m.transfers != 0 {
		t.Fatalf("fresh claim: err=%v transfers=%d, want refusal/0", err, m.transfers)
	}
	// Stale claim but verify inconclusive (500): refuse, never double-pay.
	approve("-30 minutes")
	m.verifyCode = 500
	if _, err := s.initiateCashoutTransfer(id); err == nil || m.transfers != 0 {
		t.Fatalf("inconclusive verify: err=%v transfers=%d, want refusal/0", err, m.transfers)
	}
	// Stale claim + verify not-found: recover and pay exactly once.
	m.verifyCode = 404
	st, err := s.initiateCashoutTransfer(id)
	if err != nil || st != "success" || m.transfers != 1 {
		t.Fatalf("stale recovery: st=%q err=%v transfers=%d", st, err, m.transfers)
	}
}

// Gap 1b: transfer POST result unknown stays 'initiating', not failed.
func TestCashoutTransferUnknownStaysInitiating(t *testing.T) {
	s, ts := newTestServer(t)
	_ = signup(t, ts, "admin@unk.chat", "Admin")
	user := signup(t, ts, "user@unk.chat", "User")
	m := &mockPaystack{verifyCode: 500, transferCode: 500}
	m.server(t)
	seedBalance(t, s, user.userID, 500000)
	saveBank(t, user, "0123456789")
	id := requestCashout(t, s, user, "unk-1")
	if _, err := s.db.Exec(`UPDATE cashout_requests SET status='approved' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.initiateCashoutTransfer(id); err == nil {
		t.Fatal("unknown transfer result must error")
	}
	var tsStatus string
	_ = s.db.QueryRow(`SELECT transfer_status FROM cashout_requests WHERE id=?`, id).Scan(&tsStatus)
	if tsStatus != "initiating" {
		t.Fatalf("transfer_status=%q, want initiating (not failed)", tsStatus)
	}
}

// Gap 1c: OTP-held transfer finalizes via admin endpoint, OTP not stored.
func TestCashoutFinalizeOTP(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@otp.chat", "Admin")
	user := signup(t, ts, "user@otp.chat", "User")
	m := &mockPaystack{verifyCode: 404}
	m.server(t)
	seedBalance(t, s, user.userID, 500000)
	saveBank(t, user, "0123456789")
	id := requestCashout(t, s, user, "otp-1")
	if _, err := s.db.Exec(`UPDATE cashout_requests SET status='approved',transfer_status='otp',
		transfer_code='TRF_otp',transfer_reference=? WHERE id=?`, fmt.Sprintf("kc_cash_%d", id), id); err != nil {
		t.Fatal(err)
	}
	status, body := admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/finalize", id),
		map[string]any{"otp": "123456", "password": "mango-tractor-42"}, "")
	if status != 200 || m.finalized != 1 {
		t.Fatalf("finalize: %d %v finalized=%d", status, body, m.finalized)
	}
	var tsStatus string
	_ = s.db.QueryRow(`SELECT transfer_status FROM cashout_requests WHERE id=?`, id).Scan(&tsStatus)
	if tsStatus != "success" {
		t.Fatalf("transfer_status=%q, want success", tsStatus)
	}
	// Second finalize: nothing OTP-held anymore.
	status, _ = admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/finalize", id),
		map[string]any{"otp": "123456", "password": "mango-tractor-42"}, "")
	if status != 409 {
		t.Fatalf("re-finalize: %d, want 409", status)
	}
}

// Gap 3: webhooks are monotonic; late failed after success is ignored.
func TestTransferWebhookMonotonic(t *testing.T) {
	s, ts := newTestServer(t)
	_ = signup(t, ts, "admin@hook.chat", "Admin")
	user := signup(t, ts, "user@hook.chat", "User")
	m := &mockPaystack{verifyCode: 404}
	m.server(t)
	seedBalance(t, s, user.userID, 500000)
	saveBank(t, user, "0123456789")
	id := requestCashout(t, s, user, "hook-1")
	ref := fmt.Sprintf("kc_cash_%d", id)
	if _, err := s.db.Exec(`UPDATE cashout_requests SET status='approved',transfer_status='pending',
		transfer_reference=? WHERE id=?`, ref, id); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		var v string
		_ = s.db.QueryRow(`SELECT transfer_status FROM cashout_requests WHERE id=?`, id).Scan(&v)
		return v
	}
	s.handleTransferWebhook("transfer.success", map[string]any{"reference": ref})
	if state() != "success" {
		t.Fatalf("after success: %q", state())
	}
	s.handleTransferWebhook("transfer.failed", map[string]any{"reference": ref}) // out of order
	if state() != "success" {
		t.Fatalf("late failed regressed state to %q", state())
	}
	s.handleTransferWebhook("transfer.success", map[string]any{"reference": ref}) // duplicate
	if state() != "success" {
		t.Fatalf("duplicate success changed state to %q", state())
	}
	s.handleTransferWebhook("transfer.reversed", map[string]any{"reference": ref}) // genuine reversal
	if state() != "reversed" {
		t.Fatalf("reversal after success: %q", state())
	}
	s.handleTransferWebhook("transfer.failed", map[string]any{"reference": ref})
	if state() != "reversed" {
		t.Fatalf("failed after reversed changed state to %q", state())
	}
}

// Gap 4: approved-but-unpayable refunds in full (fee reversed), only
// when Paystack proves the transfer did not / will not pay.
func TestCashoutRefundApprovedUnpayable(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@refund.chat", "Admin")
	user := signup(t, ts, "user@refund.chat", "User")
	m := &mockPaystack{verifyCode: 404, transferCode: 400}
	m.server(t)
	seedBalance(t, s, user.userID, 500000)
	saveBank(t, user, "0123456789")
	id := requestCashout(t, s, user, "refund-1") // ₦2,000, fee ₦100
	status, body := admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", id),
		map[string]any{"approve": true, "password": "mango-tractor-42"}, "refund-review")
	if status != 200 {
		t.Fatalf("approve: %d %v", status, body)
	}
	var tsStatus string
	_ = s.db.QueryRow(`SELECT transfer_status FROM cashout_requests WHERE id=?`, id).Scan(&tsStatus)
	if tsStatus != "failed" {
		t.Fatalf("transfer_status=%q, want failed", tsStatus)
	}
	if got := s.balance(userAccount(user.userID)); got != 300000 {
		t.Fatalf("user balance after approve=%d, want 300000", got)
	}
	// Refund refused while Paystack says the transfer is live.
	m.verifyCode, m.verifyStatus = 200, "success"
	status, body = admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/refund", id),
		map[string]any{"reason": "bank rejected payout", "password": "mango-tractor-42"}, "refund-try-1")
	if status != 409 || s.balance(userAccount(user.userID)) != 300000 {
		t.Fatalf("refund while live: %d %v balance=%d", status, body, s.balance(userAccount(user.userID)))
	}
	// Verify proves not found: refund in full, fee reversed, balanced.
	m.verifyCode = 404
	platformBefore := s.balance(acctPlatform)
	status, body = admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/refund", id),
		map[string]any{"reason": "bank rejected payout", "password": "mango-tractor-42"}, "refund-try-2")
	if status != 200 {
		t.Fatalf("refund: %d %v", status, body)
	}
	if got := s.balance(userAccount(user.userID)); got != 500000 {
		t.Fatalf("user balance after refund=%d, want 500000 (full, fee included)", got)
	}
	if got := s.balance(acctPlatform); got != platformBefore-10000 {
		t.Fatalf("platform balance=%d, want fee reversed to %d", got, platformBefore-10000)
	}
	if got := s.balance(acctPaidOut); got != 0 {
		t.Fatalf("paidOut=%d, want 0", got)
	}
	var rowStatus string
	_ = s.db.QueryRow(`SELECT status FROM cashout_requests WHERE id=?`, id).Scan(&rowStatus)
	if rowStatus != "refunded" {
		t.Fatalf("status=%q, want refunded", rowStatus)
	}
	// Second refund (new key) refused; ledger still balanced.
	status, _ = admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/refund", id),
		map[string]any{"reason": "again", "password": "mango-tractor-42"}, "refund-try-3")
	if status != 409 {
		t.Fatalf("second refund: %d, want 409", status)
	}
	var entrySum int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM ledger_entries`).Scan(&entrySum)
	if entrySum != 0 {
		t.Fatalf("ledger entries sum=%d, want 0", entrySum)
	}
}
