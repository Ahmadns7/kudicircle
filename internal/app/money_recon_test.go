package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func reconAdminClient(t *testing.T, s *Server, ts *httptest.Server) *testClient {
	t.Helper()
	c := signup(t, ts, "recon-admin@kudicircle.ng", "Recon Admin")
	if _, err := s.db.Exec(`UPDATE users SET is_admin=1 WHERE id=?`, c.userID); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.registerMoneyReconRoutes(mux)
	s.registerStuckMoneyRoutes(mux)
	adminTS := httptest.NewServer(mux)
	t.Cleanup(adminTS.Close)
	c.server = adminTS
	return c
}

func TestMoneyReconInvariantDetection(t *testing.T) {
	s, _ := newTestServer(t)
	if err := s.migrateMoneyRecon(); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateMoneyRecon(); err != nil { // idempotent
		t.Fatal(err)
	}
	// Tamper: stored balances no longer match ledger entries, and
	// escrow goes negative. No entries exist, so entries still sum 0.
	if _, err := s.db.Exec(`UPDATE ledger_accounts SET balance_kobo=12345 WHERE id='platform'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE ledger_accounts SET balance_kobo=-500 WHERE id='escrow'`); err != nil {
		t.Fatal(err)
	}
	snap, err := s.runMoneyRecon(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]bool{}
	for _, p := range snap.Problems {
		codes[p.Code] = true
	}
	if !codes["stored_balance_mismatch"] || !codes["negative_balance"] {
		t.Fatalf("problems=%v want stored_balance_mismatch + negative_balance", snap.Problems)
	}
	if snap.InvariantProblems != len(snap.Problems) || snap.InvariantProblems == 0 {
		t.Fatalf("invariantProblems=%d problems=%v", snap.InvariantProblems, snap.Problems)
	}
	// No balance fetch: NULL balance/unexplained, gap noted.
	if snap.PaystackBalanceKobo != nil || snap.UnexplainedKobo != nil || snap.PaystackGap == "" {
		t.Fatalf("snapshot without fetch: %+v", snap)
	}
	var nullBalance int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM recon_snapshots
		WHERE id=? AND paystack_balance_kobo IS NULL AND unexplained_kobo IS NULL`, snap.ID).
		Scan(&nullBalance); err != nil || nullBalance != 1 {
		t.Fatalf("stored snapshot nulls: count=%d err=%v", nullBalance, err)
	}
	// Sev3 ops event, deduped on a second run within 24h.
	if _, err := s.runMoneyRecon(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if n := opsCount(t, s, `type='money_recon_mismatch' AND severity=3 AND summary_code='invariant_break'`); n != 1 {
		t.Fatalf("invariant_break events=%d want 1 (deduped)", n)
	}
}

func TestMoneyReconLiabilitiesAndUnexplainedMath(t *testing.T) {
	s, ts := newTestServer(t)
	admin := reconAdminClient(t, s, ts)

	// Liabilities: user wallets 10000+5000, escrow 3000, pending 2000,
	// platform 1000 = 21000. Excluded: paid_out, external:*, credit:*.
	for _, q := range []string{
		`UPDATE ledger_accounts SET balance_kobo=3000 WHERE id='escrow'`,
		`UPDATE ledger_accounts SET balance_kobo=2000 WHERE id='pending_cashouts'`,
		`UPDATE ledger_accounts SET balance_kobo=1000 WHERE id='platform'`,
		`UPDATE ledger_accounts SET balance_kobo=99999 WHERE id='paid_out'`,
		`INSERT INTO ledger_accounts(id,kind,balance_kobo) VALUES('user:101','user',10000)`,
		`INSERT INTO ledger_accounts(id,kind,balance_kobo) VALUES('user:102','user',5000)`,
		`INSERT INTO ledger_accounts(id,kind,balance_kobo) VALUES('credit:101','credit',7777)`,
		`INSERT INTO ledger_accounts(id,kind,balance_kobo) VALUES('external:paystack','external',-50000)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.reconLiabilitiesKobo(); got != 21000 {
		t.Fatalf("liabilities=%d want 21000", got)
	}

	// Non-admin is refused; admin records a +4000 explainer.
	plain := signup(t, ts, "recon-plain@kudicircle.ng", "Plain")
	plain.server = admin.server
	if status, _ := plain.do("GET", "/api/admin/recon", nil, ""); status != 403 {
		t.Fatalf("non-admin GET recon status=%d want 403", status)
	}
	if status, body := admin.do("POST", "/api/admin/recon/adjustments",
		map[string]any{"kind": "bogus", "amountKobo": 100, "note": "x"}, ""); status != 400 {
		t.Fatalf("bad kind status=%d body=%v want 400", status, body)
	}
	if status, body := admin.do("POST", "/api/admin/recon/adjustments",
		map[string]any{"kind": "bank_withdrawal", "amountKobo": 4000, "note": "withdrew to bank"}, ""); status != 201 {
		t.Fatalf("adjustment status=%d body=%v want 201", status, body)
	}

	// Fake Paystack GET /balance (array data; NGN entry wins).
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/balance" {
			t.Errorf("unexpected paystack call %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"message":"Balances retrieved","data":[` +
			`{"currency":"USD","balance":999},{"currency":"NGN","balance":30000}]}`))
	}))
	defer fake.Close()
	oldBase := paystackBaseURL
	paystackBaseURL = fake.URL
	t.Cleanup(func() { paystackBaseURL = oldBase })
	t.Setenv("PAYSTACK_ENABLED", "true")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_test_recon")

	snap, err := s.runMoneyRecon(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	// unexplained = 30000 - 21000 + 4000 = 13000.
	if snap.PaystackBalanceKobo == nil || *snap.PaystackBalanceKobo != 30000 ||
		snap.UnexplainedKobo == nil || *snap.UnexplainedKobo != 13000 ||
		snap.LiabilitiesKobo != 21000 || snap.AdjustmentsSumKobo != 4000 {
		t.Fatalf("snapshot math: %+v", snap)
	}

	if status, body := admin.do("GET", "/api/admin/recon?live=1", nil, ""); status != 200 {
		t.Fatalf("GET recon?live=1 status=%d body=%v", status, body)
	} else if live, _ := body["snapshot"].(map[string]any); live == nil ||
		live["unexplainedKobo"] != float64(13000) {
		t.Fatalf("live snapshot=%v", body["snapshot"])
	}
	status, body := admin.do("GET", "/api/admin/recon", nil, "")
	if status != 200 {
		t.Fatalf("GET recon status=%d body=%v", status, body)
	}
	stored, _ := body["snapshot"].(map[string]any)
	if stored == nil || stored["unexplainedKobo"] != float64(13000) ||
		body["adjustmentsSumKobo"] != float64(4000) {
		t.Fatalf("GET recon body=%v", body)
	}
}

func TestMoneyReconUnexplainedAlertGrace(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	pt := func(hoursAgo int, unexplained int64) reconHistoryPoint {
		return reconHistoryPoint{takenAt: now.Add(-time.Duration(hoursAgo) * time.Hour), unexplained: unexplained}
	}
	cases := []struct {
		name    string
		current int64
		history []reconHistoryPoint
		want    bool
	}{
		{"no history", 50000, nil, false},
		{"fresh jump inside grace", 50000, []reconHistoryPoint{pt(1, 0)}, false},
		{"jump vs 49h-old snapshot", 50000, []reconHistoryPoint{pt(49, 0)}, true},
		{"small move vs old snapshot", 5000, []reconHistoryPoint{pt(72, 0)}, false},
		{"shift persisted two snapshots", 51000, []reconHistoryPoint{pt(24, 50000), pt(48, 0)}, true},
		{"blip reverted", 1000, []reconHistoryPoint{pt(24, 50000), pt(48, 0)}, false},
		{"negative shift persisted", -51000, []reconHistoryPoint{pt(24, -50000), pt(48, 0)}, true},
	}
	for _, tc := range cases {
		if got := reconUnexplainedShouldAlert(now, tc.current, tc.history); got != tc.want {
			t.Errorf("%s: alert=%v want %v", tc.name, got, tc.want)
		}
	}
}
