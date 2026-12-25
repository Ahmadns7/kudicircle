package app

import (
	"strings"
	"testing"
)

func ffUser(t *testing.T, s *Server, username string, isTest int) int64 {
	t.Helper()
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,is_test,is_banned)
		VALUES(?,?, 'x', ?, ?, 0)`, username+"@gmail.com", username, username, isTest)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func ffBank(t *testing.T, s *Server, userID int64, bankCode, number string) {
	t.Helper()
	enc, err := encryptBankField(number)
	if err != nil {
		t.Fatal(err)
	}
	nameEnc, err := encryptBankField("TEST NAME")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO bank_accounts(user_id,bank_code,bank_name,account_name_enc,account_number_enc,account_last4,verified)
		VALUES(?,?,'Test Bank',?,?,?,1)`, userID, bankCode, nameEnc, enc, number[len(number)-4:]); err != nil {
		t.Fatal(err)
	}
}

func ffFlagCount(t *testing.T, s *Server, userID int64, reason, status string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM abuse_flags WHERE user_id=? AND reason=? AND status=?`,
		userID, reason, status).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFraudSameBankFlagAndSuppression(t *testing.T) {
	t.Setenv("BANK_ENCRYPTION_KEY", "fraud-test-key")
	s, _ := newTestServer(t)
	if err := s.migrateFraudFlags(); err != nil {
		t.Fatal(err)
	}
	// Idempotent.
	if err := s.migrateFraudFlags(); err != nil {
		t.Fatal(err)
	}
	a := ffUser(t, s, "ffalice", 0)
	b := ffUser(t, s, "ffbob", 0)
	testSharer := ffUser(t, s, "fftestsharer", 1)
	ffBank(t, s, a, "058", "0123456789")
	ffBank(t, s, b, "058", "0123456789")
	ffBank(t, s, testSharer, "058", "0123456789")
	// All-test group: never flagged.
	t1 := ffUser(t, s, "fftestone", 1)
	t2 := ffUser(t, s, "fftesttwo", 1)
	ffBank(t, s, t1, "011", "9876543210")
	ffBank(t, s, t2, "011", "9876543210")
	// Same number, different bank: different hash, no flag.
	c := ffUser(t, s, "ffcarol", 0)
	ffBank(t, s, c, "011", "0123456789")

	if created := s.fraudFlagsScan(); created != 2 {
		t.Fatalf("scan created %d flags, want 2", created)
	}
	for _, id := range []int64{a, b} {
		if n := ffFlagCount(t, s, id, "same_bank_account", "open"); n != 1 {
			t.Fatalf("user %d open same_bank_account flags=%d want 1", id, n)
		}
	}
	for _, id := range []int64{testSharer, t1, t2, c} {
		if n := ffFlagCount(t, s, id, "same_bank_account", "open"); n != 0 {
			t.Fatalf("user %d must not be flagged, got %d", id, n)
		}
	}
	// Hash backfilled, keyed (not the number, not a plain hash of it),
	// equal for the sharers, different across banks. Detail has no
	// bank details.
	var hashA, hashB, hashC, detail string
	_ = s.db.QueryRow(`SELECT account_hash FROM bank_accounts WHERE user_id=?`, a).Scan(&hashA)
	_ = s.db.QueryRow(`SELECT account_hash FROM bank_accounts WHERE user_id=?`, b).Scan(&hashB)
	_ = s.db.QueryRow(`SELECT account_hash FROM bank_accounts WHERE user_id=?`, c).Scan(&hashC)
	_ = s.db.QueryRow(`SELECT detail FROM abuse_flags WHERE user_id=? AND reason='same_bank_account'`, a).Scan(&detail)
	if hashA == "" || hashA != hashB || hashA == hashC {
		t.Fatalf("hashes a=%q b=%q c=%q", hashA, hashB, hashC)
	}
	if strings.Contains(hashA, "0123456789") || strings.Contains(detail, "0123456789") ||
		strings.Contains(detail, "6789") || strings.Contains(detail, "058") {
		t.Fatalf("hash/detail leaks bank details: %q %q", hashA, detail)
	}
	if detail != "shares bank account with 2 other account(s)" {
		t.Fatalf("detail=%q", detail)
	}
	// Ops event emitted once for the scan's new flags.
	var ops int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM ops_events WHERE type='fraud_flags_new'
		AND severity=2 AND entity_type='system' AND entity_id='fraud'
		AND summary_code='scan_new_flags' AND needs='investigate'`).Scan(&ops)
	if ops != 1 {
		t.Fatalf("fraud ops events=%d want 1", ops)
	}
	// Re-scan: open flags dedupe, nothing new.
	if created := s.fraudFlagsScan(); created != 0 {
		t.Fatalf("rescan created %d, want 0", created)
	}
	// Suppression: dismissed within 30d -> no re-flag.
	if _, err := s.db.Exec(`UPDATE abuse_flags SET status='dismissed',reviewed_at=datetime('now')
		WHERE reason='same_bank_account'`); err != nil {
		t.Fatal(err)
	}
	if created := s.fraudFlagsScan(); created != 0 {
		t.Fatalf("suppressed scan created %d, want 0", created)
	}
	// After 30 days the pattern may flag again.
	if _, err := s.db.Exec(`UPDATE abuse_flags SET reviewed_at=datetime('now','-31 days')
		WHERE reason='same_bank_account'`); err != nil {
		t.Fatal(err)
	}
	if created := s.fraudFlagsScan(); created != 2 {
		t.Fatalf("post-suppression scan created %d, want 2", created)
	}
}

func TestFraudRapidDepositCashout(t *testing.T) {
	t.Setenv("BANK_ENCRYPTION_KEY", "fraud-test-key")
	s, _ := newTestServer(t)
	if err := s.migrateFraudFlags(); err != nil {
		t.Fatal(err)
	}
	u := ffUser(t, s, "ffrapid", 0)
	// Net credited 99_000 kobo 2h ago; cash-out 85_000 (>=80%) 1h ago.
	if _, err := s.db.Exec(`INSERT INTO paystack_deposits(reference,user_id,amount_kobo,fee_kobo,status,created_at,updated_at)
		VALUES('ff-dep-1',?,100000,1000,'credited',datetime('now','-2 hours'),datetime('now','-2 hours'))`, u); err != nil {
		t.Fatal(err)
	}
	res, err := s.db.Exec(`INSERT INTO cashout_requests(user_id,amount_kobo,fee_kobo,status,risk_flags,created_at)
		VALUES(?,85000,0,'pending','first_cashout',datetime('now','-1 hours'))`, u)
	if err != nil {
		t.Fatal(err)
	}
	cashoutID, _ := res.LastInsertId()
	// Below 80%: not flagged.
	slow := ffUser(t, s, "ffslow", 0)
	if _, err := s.db.Exec(`INSERT INTO paystack_deposits(reference,user_id,amount_kobo,fee_kobo,status,created_at,updated_at)
		VALUES('ff-dep-2',?,100000,1000,'credited',datetime('now','-2 hours'),datetime('now','-2 hours'))`, slow); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO cashout_requests(user_id,amount_kobo,fee_kobo,status,risk_flags,created_at)
		VALUES(?,50000,0,'pending','',datetime('now','-1 hours'))`, slow); err != nil {
		t.Fatal(err)
	}
	// >=80% but cash-out 48h after credit: not flagged.
	late := ffUser(t, s, "fflate", 0)
	if _, err := s.db.Exec(`INSERT INTO paystack_deposits(reference,user_id,amount_kobo,fee_kobo,status,created_at,updated_at)
		VALUES('ff-dep-3',?,100000,1000,'credited',datetime('now','-72 hours'),datetime('now','-72 hours'))`, late); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO cashout_requests(user_id,amount_kobo,fee_kobo,status,risk_flags,created_at)
		VALUES(?,90000,0,'pending','',datetime('now','-24 hours'))`, late); err != nil {
		t.Fatal(err)
	}

	if created := s.fraudFlagsScan(); created != 1 {
		t.Fatalf("scan created %d, want 1", created)
	}
	if n := ffFlagCount(t, s, u, "rapid_deposit_cashout", "open"); n != 1 {
		t.Fatalf("rapid user flags=%d want 1", n)
	}
	for _, id := range []int64{slow, late} {
		if n := ffFlagCount(t, s, id, "rapid_deposit_cashout", "open"); n != 0 {
			t.Fatalf("user %d must not be flagged", id)
		}
	}
	var risk string
	_ = s.db.QueryRow(`SELECT risk_flags FROM cashout_requests WHERE id=?`, cashoutID).Scan(&risk)
	if risk != "first_cashout,rapid_deposit_cashout" {
		t.Fatalf("risk_flags=%q", risk)
	}
	// Idempotent token + flag on rescan.
	if created := s.fraudFlagsScan(); created != 0 {
		t.Fatalf("rescan created %d, want 0", created)
	}
	_ = s.db.QueryRow(`SELECT risk_flags FROM cashout_requests WHERE id=?`, cashoutID).Scan(&risk)
	if strings.Count(risk, "rapid_deposit_cashout") != 1 {
		t.Fatalf("risk_flags token duplicated: %q", risk)
	}
	// Flag only: cash-out untouched (still pending, same amount).
	var status string
	var amount int64
	_ = s.db.QueryRow(`SELECT status,amount_kobo FROM cashout_requests WHERE id=?`, cashoutID).Scan(&status, &amount)
	if status != "pending" || amount != 85000 {
		t.Fatalf("cashout mutated: %s %d", status, amount)
	}
}

func TestFraudReferralIntegrity(t *testing.T) {
	t.Setenv("BANK_ENCRYPTION_KEY", "fraud-test-key")
	s, _ := newTestServer(t)
	if err := s.migrateFraudFlags(); err != nil {
		t.Fatal(err)
	}
	referrer := ffUser(t, s, "ffreferrer", 0)
	r1 := ffUser(t, s, "ffreferee1", 0)
	r2 := ffUser(t, s, "ffreferee2", 0)
	ffBank(t, s, r1, "058", "1112223334")
	ffBank(t, s, r2, "058", "1112223334")
	var referralID int64
	for _, referee := range []int64{r1, r2} {
		res, err := s.db.Exec(`INSERT INTO referrals(referrer_id,referee_id,code,status)
			VALUES(?,?,'FFCODE12','pending')`, referrer, referee)
		if err != nil {
			t.Fatal(err)
		}
		referralID, _ = res.LastInsertId()
	}
	// Available reward for r2, who has no qualifying contract.
	if _, err := s.db.Exec(`INSERT INTO referral_rewards(referral_id,referrer_id,referee_id,trigger_kind,source_ref,status,release_at)
		VALUES(?,?,?,'first_contract','ff-src-1','available',datetime('now'))`,
		referralID, referrer, r2); err != nil {
		t.Fatal(err)
	}
	// Earned counterpart: referee with qualifying completed contract.
	referrer2 := ffUser(t, s, "ffreferrer2", 0)
	r3 := ffUser(t, s, "ffreferee3", 0)
	res, err := s.db.Exec(`INSERT INTO referrals(referrer_id,referee_id,code,status)
		VALUES(?,?,'FFCODE34','pending')`, referrer2, r3)
	if err != nil {
		t.Fatal(err)
	}
	referral2ID, _ := res.LastInsertId()
	client := ffUser(t, s, "ffclient", 0)
	if _, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status,released_kobo)
		VALUES('job',?,?,'work',200000,1000,'completed',?)`, client, r3, referralMinReleasedKobo); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO referral_rewards(referral_id,referrer_id,referee_id,trigger_kind,source_ref,status,release_at)
		VALUES(?,?,?,'first_contract','ff-src-2','available',datetime('now'))`,
		referral2ID, referrer2, r3); err != nil {
		t.Fatal(err)
	}

	s.fraudFlagsScan()
	if n := ffFlagCount(t, s, referrer, "referral_shared_bank", "open"); n != 1 {
		t.Fatalf("referrer referral_shared_bank=%d want 1", n)
	}
	for _, id := range []int64{r1, r2} {
		if n := ffFlagCount(t, s, id, "referral_shared_bank", "open"); n != 1 {
			t.Fatalf("referee %d referral_shared_bank=%d want 1", id, n)
		}
	}
	if n := ffFlagCount(t, s, referrer, "referral_reward_unearned", "open"); n != 1 {
		t.Fatalf("referrer referral_reward_unearned=%d want 1", n)
	}
	if n := ffFlagCount(t, s, referrer2, "referral_reward_unearned", "open"); n != 0 {
		t.Fatalf("earned referrer flagged %d times", n)
	}
	// Flag only: reward status untouched.
	var rewardStatus string
	_ = s.db.QueryRow(`SELECT status FROM referral_rewards WHERE source_ref='ff-src-1'`).Scan(&rewardStatus)
	if rewardStatus != "available" {
		t.Fatalf("reward mutated to %q", rewardStatus)
	}
}
