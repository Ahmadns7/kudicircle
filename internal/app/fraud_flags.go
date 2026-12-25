package app

// Feature 4: fraud-pattern flags for admin review. Flag only — this
// file never bans, freezes, holds money, or contacts users. Signals:
//   (a) same bank account (HMAC hash only, never the number) shared by
//       >=2 distinct non-test accounts;
//   (b) rapid deposit -> cash-out cycle (>=80% of net credited amount
//       requested within 24h of the deposit crediting);
//   (c) referral integrity: >=2 referees of one referrer sharing a
//       bank-account hash, and available referral rewards whose
//       referee has no qualifying completed contract.
// A flag a human already reviewed/dismissed suppresses re-flagging
// the same user+reason for 30 days. Test accounts are never flagged.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"strings"
	"time"
)

// migrateFraudFlags adds bank_accounts.account_hash (nullable TEXT:
// NULL/” = not yet backfilled) plus a partial index. Idempotent;
// failures are logged and swallowed so boot never breaks on it.
func (s *Server) migrateFraudFlags() error {
	if err := s.migrateBank(); err != nil {
		log.Printf("fraud flags migrate: bank table: %v (continuing)", err)
	}
	// paystack_deposits is created lazily by migratePaystack (behind a
	// global sync.Once), so it may not exist yet when the scan runs.
	// Ensure the exact same table here; IF NOT EXISTS makes this a
	// no-op once Paystack's own migration has run.
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS paystack_deposits(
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
);`); err != nil {
		log.Printf("fraud flags migrate: paystack_deposits: %v (continuing)", err)
	}
	s.addColumn("bank_accounts", "account_hash", "TEXT")
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_bank_accounts_account_hash
		ON bank_accounts(account_hash)
		WHERE account_hash IS NOT NULL AND account_hash<>''`); err != nil {
		log.Printf("fraud flags migrate: index: %v (continuing)", err)
	}
	return nil
}

// startFraudFlagsLoop runs the scan ~4min after boot, then hourly.
// OPS_FRAUD=off disables it entirely.
func (s *Server) startFraudFlagsLoop() {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("OPS_FRAUD")), "off") {
		return
	}
	go func() {
		time.Sleep(4 * time.Minute)
		for {
			s.fraudFlagsScan()
			time.Sleep(time.Hour)
		}
	}()
}

// bankAccountHash is HMAC-SHA256 keyed by the bank encryption key over
// "bank_code:account_number". Keyed (not a plain hash) so the stored
// value cannot be brute-forced over the 10-digit account space by
// anyone who only obtains the database. Returns "" when no key is
// configured — callers must then skip hashing entirely rather than
// fall back to an unkeyed hash.
func bankAccountHash(bankCode, accountNumber string) string {
	key := bankKey()
	if len(key) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(strings.TrimSpace(bankCode) + ":" + strings.TrimSpace(accountNumber)))
	return hex.EncodeToString(mac.Sum(nil))
}

// fraudFlag raises one abuse flag unless an open flag already exists
// or a reviewed/dismissed flag for the same user+reason is <30 days
// old. Returns true only when a new flag row was created.
func (s *Server) fraudFlag(userID int64, reason, detail string) bool {
	var suppressed int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_flags
		WHERE user_id=? AND reason=? AND (
		  status='open'
		  OR (status IN ('reviewed','dismissed') AND reviewed_at<>''
		      AND reviewed_at >= datetime('now','-30 days')))`,
		userID, reason).Scan(&suppressed)
	if suppressed > 0 {
		return false
	}
	flagAbuseTx(s.db, userID, reason, detail)
	var open int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_flags
		WHERE user_id=? AND reason=? AND status='open'`, userID, reason).Scan(&open)
	return open > 0
}

// fraudBackfillAccountHashes fills account_hash for up to 200 rows
// that lack one. The decrypted number and the hash are never logged.
func (s *Server) fraudBackfillAccountHashes() {
	if len(bankKey()) == 0 {
		return
	}
	rows, err := s.db.Query(`SELECT id,bank_code,account_number_enc FROM bank_accounts
		WHERE account_hash IS NULL OR account_hash='' ORDER BY id LIMIT 200`)
	if err != nil {
		log.Printf("fraud flags: backfill query failed (continuing): %v", err)
		return
	}
	type pending struct {
		id       int64
		bankCode string
		enc      string
	}
	var todo []pending
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.bankCode, &p.enc) == nil {
			todo = append(todo, p)
		}
	}
	rows.Close()
	for _, p := range todo {
		number, err := decryptBankField(p.enc)
		if err != nil || strings.TrimSpace(number) == "" {
			continue // undecryptable legacy row: leave for a later run
		}
		hash := bankAccountHash(p.bankCode, number)
		if hash == "" {
			continue
		}
		_, _ = s.db.Exec(`UPDATE bank_accounts SET account_hash=?
			WHERE id=? AND (account_hash IS NULL OR account_hash='')`, hash, p.id)
	}
}

// fraudScanSameBank flags every non-test user in an account_hash
// group of >=2 distinct users. Groups made only of test accounts are
// skipped; a mixed group flags only its non-test members (detail
// counts the other accounts in the group, test ones included, since
// the sharing itself is the signal — no bank details are recorded).
func (s *Server) fraudScanSameBank() int {
	rows, err := s.db.Query(`SELECT b.account_hash,b.user_id,COALESCE(u.is_test,0)
		FROM bank_accounts b JOIN users u ON u.id=b.user_id
		WHERE b.account_hash IS NOT NULL AND b.account_hash<>''
		  AND b.account_hash IN (
		    SELECT account_hash FROM bank_accounts
		    WHERE account_hash IS NOT NULL AND account_hash<>''
		    GROUP BY account_hash HAVING COUNT(DISTINCT user_id)>=2)
		ORDER BY b.account_hash,b.user_id`)
	if err != nil {
		log.Printf("fraud flags: same-bank query failed (continuing): %v", err)
		return 0
	}
	defer rows.Close()
	type member struct {
		userID int64
		isTest bool
	}
	groups := map[string][]member{}
	var order []string
	for rows.Next() {
		var hash string
		var m member
		var isTest int
		if rows.Scan(&hash, &m.userID, &isTest) != nil {
			continue
		}
		m.isTest = isTest == 1
		if _, seen := groups[hash]; !seen {
			order = append(order, hash)
		}
		groups[hash] = append(groups[hash], m)
	}
	created := 0
	for _, hash := range order {
		members := groups[hash]
		nonTest := 0
		for _, m := range members {
			if !m.isTest {
				nonTest++
			}
		}
		if nonTest == 0 {
			continue // all-test group
		}
		for _, m := range members {
			if m.isTest {
				continue
			}
			detail := fmt.Sprintf("shares bank account with %d other account(s)", len(members)-1)
			if s.fraudFlag(m.userID, "same_bank_account", detail) {
				created++
			}
		}
	}
	return created
}

// fraudScanRapidCycle flags users whose cash-out request (last 30
// days, so the first scan does not flood admins with ancient
// history) is >=80% of a deposit's net credited amount and was
// created within 24h after that deposit credited. Pending matching
// cash-outs also get the idempotent risk_flags token so the admin
// cash-out queue shows it inline. Flag/token only — no hold.
func (s *Server) fraudScanRapidCycle() int {
	rows, err := s.db.Query(`SELECT DISTINCT c.id,c.user_id,COALESCE(c.risk_flags,''),c.status
		FROM cashout_requests c
		JOIN paystack_deposits d ON d.user_id=c.user_id AND d.status='credited'
		JOIN users u ON u.id=c.user_id AND COALESCE(u.is_test,0)=0
		WHERE c.created_at >= datetime('now','-30 days')
		  AND c.status<>'cancelled'
		  AND (d.amount_kobo-d.fee_kobo) > 0
		  AND c.amount_kobo*5 >= (d.amount_kobo-d.fee_kobo)*4
		  AND c.created_at >= d.updated_at
		  AND c.created_at <= datetime(d.updated_at,'+24 hours')
		ORDER BY c.id LIMIT 500`)
	if err != nil {
		log.Printf("fraud flags: rapid-cycle query failed (continuing): %v", err)
		return 0
	}
	defer rows.Close()
	type hit struct {
		cashoutID int64
		userID    int64
		riskFlags string
		status    string
	}
	var hits []hit
	for rows.Next() {
		var h hit
		if rows.Scan(&h.cashoutID, &h.userID, &h.riskFlags, &h.status) == nil {
			hits = append(hits, h)
		}
	}
	created := 0
	flaggedUser := map[int64]bool{}
	for _, h := range hits {
		if h.status == "pending" && !riskFlagHas(h.riskFlags, "rapid_deposit_cashout") {
			next := "rapid_deposit_cashout"
			if strings.TrimSpace(h.riskFlags) != "" {
				next = h.riskFlags + "," + next
			}
			_, _ = s.db.Exec(`UPDATE cashout_requests SET risk_flags=?
				WHERE id=? AND status='pending' AND COALESCE(risk_flags,'')=?`,
				next, h.cashoutID, h.riskFlags)
		}
		if flaggedUser[h.userID] {
			continue
		}
		flaggedUser[h.userID] = true
		if s.fraudFlag(h.userID, "rapid_deposit_cashout",
			"cash-out of >=80% of a credited deposit within 24h of it crediting") {
			created++
		}
	}
	return created
}

func riskFlagHas(flags, token string) bool {
	for _, f := range strings.Split(flags, ",") {
		if strings.TrimSpace(f) == token {
			return true
		}
	}
	return false
}

// fraudScanReferralSharedBank flags a referrer (and the referees
// involved) when >=2 of that referrer's referees share one
// bank-account hash with each other. A single referee sharing the
// referrer's own account is already covered by same_bank_account;
// this adds the cluster signal. Test accounts are never flagged.
func (s *Server) fraudScanReferralSharedBank() int {
	rows, err := s.db.Query(`SELECT r.referrer_id,r.referee_id,COALESCE(u.is_test,0)
		FROM referrals r
		JOIN bank_accounts b ON b.user_id=r.referee_id
		  AND b.account_hash IS NOT NULL AND b.account_hash<>''
		JOIN users u ON u.id=r.referee_id
		WHERE (r.referrer_id,b.account_hash) IN (
		    SELECT r2.referrer_id,b2.account_hash
		    FROM referrals r2
		    JOIN bank_accounts b2 ON b2.user_id=r2.referee_id
		      AND b2.account_hash IS NOT NULL AND b2.account_hash<>''
		    GROUP BY r2.referrer_id,b2.account_hash
		    HAVING COUNT(DISTINCT r2.referee_id)>=2)
		ORDER BY r.referrer_id,r.referee_id LIMIT 500`)
	if err != nil {
		log.Printf("fraud flags: referral-shared-bank query failed (continuing): %v", err)
		return 0
	}
	defer rows.Close()
	type pair struct {
		referrerID, refereeID int64
		refereeTest           bool
	}
	var pairs []pair
	for rows.Next() {
		var p pair
		var isTest int
		if rows.Scan(&p.referrerID, &p.refereeID, &isTest) == nil {
			p.refereeTest = isTest == 1
			pairs = append(pairs, p)
		}
	}
	created := 0
	seen := map[string]bool{}
	flag := func(userID int64, detail string) {
		key := fmt.Sprintf("%d", userID)
		if seen[key] {
			return
		}
		seen[key] = true
		var isTest int
		_ = s.db.QueryRow(`SELECT COALESCE(is_test,0) FROM users WHERE id=?`, userID).Scan(&isTest)
		if isTest == 1 {
			return
		}
		if s.fraudFlag(userID, "referral_shared_bank", detail) {
			created++
		}
	}
	refereesPerReferrer := map[int64]map[int64]bool{}
	for _, p := range pairs {
		if refereesPerReferrer[p.referrerID] == nil {
			refereesPerReferrer[p.referrerID] = map[int64]bool{}
		}
		refereesPerReferrer[p.referrerID][p.refereeID] = true
	}
	for _, p := range pairs {
		n := len(refereesPerReferrer[p.referrerID])
		flag(p.referrerID, fmt.Sprintf("%d referees share one bank account", n))
		if !p.refereeTest {
			flag(p.refereeID, "shares a bank account with another referee of the same referrer")
		}
	}
	return created
}

// fraudScanReferralUnearned flags the referrer when a referral
// reward is 'available' but the referee has no completed/resolved
// contract (as client or freelancer, matching the qualifying rule in
// maybeRewardReferralTx) with released_kobo >= referralMinReleasedKobo.
// Column is trigger_kind (not trigger_type). Flag only: the reward
// itself is never clawed back or held by this scan.
func (s *Server) fraudScanReferralUnearned() int {
	rows, err := s.db.Query(`SELECT DISTINCT rr.referrer_id
		FROM referral_rewards rr
		JOIN users u ON u.id=rr.referrer_id AND COALESCE(u.is_test,0)=0
		WHERE rr.status='available'
		  AND NOT EXISTS (
		    SELECT 1 FROM contracts c
		    WHERE (c.client_id=rr.referee_id OR c.freelancer_id=rr.referee_id)
		      AND c.status IN ('completed','resolved')
		      AND COALESCE(c.released_kobo,0)>=?)
		ORDER BY rr.referrer_id LIMIT 500`, referralMinReleasedKobo)
	if err != nil {
		log.Printf("fraud flags: referral-unearned query failed (continuing): %v", err)
		return 0
	}
	defer rows.Close()
	var referrers []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			referrers = append(referrers, id)
		}
	}
	created := 0
	for _, id := range referrers {
		if s.fraudFlag(id, "referral_reward_unearned",
			"available referral reward where the referee has no qualifying completed contract") {
			created++
		}
	}
	return created
}

// fraudFlagsScan runs one full pass and returns how many NEW flags
// were created. Emits one sev2 ops event (6h dedupe window) only
// when new flags appeared.
func (s *Server) fraudFlagsScan() int {
	_ = s.migrateFraudFlags()
	s.fraudBackfillAccountHashes()
	created := 0
	created += s.fraudScanSameBank()
	created += s.fraudScanRapidCycle()
	created += s.fraudScanReferralSharedBank()
	created += s.fraudScanReferralUnearned()
	if created > 0 {
		emitOpsEventWindow(s.db, "fraud_flags_new", 2, "system", "fraud",
			"scan_new_flags", "investigate", 6*time.Hour)
		log.Printf("fraud flags scan: %d new flag(s) for admin review", created)
	}
	return created
}
