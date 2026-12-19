package app

// Full referral plan (test mode): expiring non-withdrawable Kudi Credit,
// cooling periods, tiers, caps, anti-fraud review/clawback, and test-mode
// product triggers. Credit lives in lots + a separate ledger account
// (credit:<user>) so it can never be cashed out or transferred.

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	referralPerRefereeCapKobo = 25000 * 100
	referralChampionCap       = 200
	creditExpiryDays          = 90
)

func creditAccount(userID int64) string { return fmt.Sprintf("credit:%d", userID) }

func (s *Server) migrateReferralPlan() error {
	s.addColumn("users", "business_verified", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("referrals", "first_contract_reward_id", "INTEGER NOT NULL DEFAULT 0")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS referral_rewards(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 referral_id INTEGER NOT NULL REFERENCES referrals(id),
 referrer_id INTEGER NOT NULL REFERENCES users(id),
 referee_id INTEGER NOT NULL REFERENCES users(id),
 trigger_kind TEXT NOT NULL,
 source_ref TEXT NOT NULL UNIQUE,
 referrer_credit_kobo INTEGER NOT NULL DEFAULT 0,
 referee_credit_kobo INTEGER NOT NULL DEFAULT 0,
 revenue_kobo INTEGER NOT NULL DEFAULT 0,
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','held','available','cancelled','clawed_back')),
 hold_reason TEXT NOT NULL DEFAULT '',
 release_at TEXT NOT NULL,
 released_at TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL DEFAULT (datetime('now')),
 CHECK(referrer_id<>referee_id)
);
CREATE INDEX IF NOT EXISTS idx_ref_rewards_status ON referral_rewards(status,release_at,id);
CREATE INDEX IF NOT EXISTS idx_ref_rewards_referrer ON referral_rewards(referrer_id,status,id);
CREATE INDEX IF NOT EXISTS idx_ref_rewards_referee ON referral_rewards(referee_id,status,id);
CREATE TABLE IF NOT EXISTS kudi_credit_lots(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 user_id INTEGER NOT NULL REFERENCES users(id),
 reward_id INTEGER REFERENCES referral_rewards(id),
 amount_kobo INTEGER NOT NULL,
 remaining_kobo INTEGER NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','available','spent','expired','clawed_back','cancelled')),
 source TEXT NOT NULL DEFAULT '',
 available_at TEXT NOT NULL DEFAULT '',
 expires_at TEXT NOT NULL DEFAULT '',
 expiry_notified INTEGER NOT NULL DEFAULT 0,
 created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_credit_lots_user ON kudi_credit_lots(user_id,status,expires_at,id);
CREATE TABLE IF NOT EXISTS referral_purchases(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 user_id INTEGER NOT NULL REFERENCES users(id),
 product TEXT NOT NULL,
 list_kobo INTEGER NOT NULL,
 discount_kobo INTEGER NOT NULL DEFAULT 0,
 credit_kobo INTEGER NOT NULL DEFAULT 0,
 wallet_kobo INTEGER NOT NULL DEFAULT 0,
 status TEXT NOT NULL DEFAULT 'completed',
 source_ref TEXT NOT NULL UNIQUE,
 created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS user_subscriptions(
 user_id INTEGER PRIMARY KEY REFERENCES users(id),
 plan TEXT NOT NULL CHECK(plan IN ('plus','pro')),
 status TEXT NOT NULL DEFAULT 'active',
 started_at TEXT NOT NULL DEFAULT (datetime('now')),
 current_period_end TEXT NOT NULL,
 renewals INTEGER NOT NULL DEFAULT 0,
 updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS verification_orders(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 user_id INTEGER NOT NULL REFERENCES users(id),
 kind TEXT NOT NULL CHECK(kind IN ('identity','business')),
 status TEXT NOT NULL DEFAULT 'pending_admin' CHECK(status IN ('pending_admin','approved','rejected','refunded')),
 purchase_id INTEGER REFERENCES referral_purchases(id),
 reviewed_by INTEGER NOT NULL DEFAULT 0,
 created_at TEXT NOT NULL DEFAULT (datetime('now')),
 reviewed_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS marketplace_orders(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 listing_id INTEGER NOT NULL REFERENCES listings(id),
 buyer_id INTEGER NOT NULL REFERENCES users(id),
 seller_id INTEGER NOT NULL REFERENCES users(id),
 amount_kobo INTEGER NOT NULL,
 commission_kobo INTEGER NOT NULL DEFAULT 0,
 commission_waived_kobo INTEGER NOT NULL DEFAULT 0,
 credit_kobo INTEGER NOT NULL DEFAULT 0,
 status TEXT NOT NULL DEFAULT 'completed' CHECK(status IN ('completed','refunded')),
 created_at TEXT NOT NULL DEFAULT (datetime('now')),
 CHECK(buyer_id<>seller_id)
);
CREATE TABLE IF NOT EXISTS protect_deals(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 creator_id INTEGER NOT NULL REFERENCES users(id),
 counterparty_id INTEGER NOT NULL REFERENCES users(id),
 description TEXT NOT NULL DEFAULT '',
 amount_kobo INTEGER NOT NULL,
 fee_kobo INTEGER NOT NULL,
 fee_discount_kobo INTEGER NOT NULL DEFAULT 0,
 credit_kobo INTEGER NOT NULL DEFAULT 0,
 status TEXT NOT NULL DEFAULT 'funded' CHECK(status IN ('funded','released','refunded')),
 created_at TEXT NOT NULL DEFAULT (datetime('now')),
 settled_at TEXT NOT NULL DEFAULT '',
 CHECK(creator_id<>counterparty_id)
);`)
	if err == nil {
		s.addColumn("marketplace_orders", "credit_kobo", "INTEGER NOT NULL DEFAULT 0")
	}
	return err
}

func (s *Server) registerReferralPlanRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me/referrals/qr.svg", s.requireAuth(s.referralQR))
	mux.HandleFunc("POST /api/referral/purchase", s.requireAuth(s.referralPurchase))
	mux.HandleFunc("POST /api/listings/{id}/buy", s.requireAuth(s.buyListing))
	mux.HandleFunc("POST /api/marketplace/orders/{id}/refund", s.requireAuth(s.refundMarketplaceOrder))
	mux.HandleFunc("POST /api/protect/deals", s.requireAuth(s.createProtectDeal))
	mux.HandleFunc("POST /api/protect/deals/{id}/release", s.requireAuth(s.settleProtectDeal))
	mux.HandleFunc("POST /api/protect/deals/{id}/refund", s.requireAuth(s.settleProtectDeal))
	mux.HandleFunc("GET /api/admin/referral-rewards", s.requireAuth(s.adminReferralRewards))
	mux.HandleFunc("POST /api/admin/referral-rewards/{id}/review", s.requireAuth(s.adminReviewReferralReward))
	mux.HandleFunc("GET /api/admin/verification-orders", s.requireAuth(s.adminVerificationOrders))
	mux.HandleFunc("POST /api/admin/verification-orders/{id}/review", s.requireAuth(s.adminReviewVerificationOrder))
}

func referralTier(rewarded int) (string, int, int) { // name, bonus bps, next threshold
	switch {
	case rewarded >= 50:
		return "👑 Circle Champion", 3000, 0
	case rewarded >= 25:
		return "📣 Community Builder", 2000, 50
	case rewarded >= 10:
		return "🔗 Ambassador", 1000, 25
	case rewarded >= 1:
		return "🌱 Connector", 0, 10
	default:
		return "🌱 Connector (start)", 0, 1
	}
}

func rewardedReferralCountTx(tx *sql.Tx, referrerID int64) int {
	var n int
	_ = tx.QueryRow(`SELECT COUNT(DISTINCT referee_id) FROM referral_rewards
		WHERE referrer_id=? AND status IN ('pending','held','available')`, referrerID).Scan(&n)
	var legacy int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM referrals WHERE referrer_id=? AND status='rewarded'`, referrerID).Scan(&legacy)
	if legacy > n {
		return legacy
	}
	return n
}

// createReferralRewardTx is the single trigger engine. Amounts are base
// credits; tier bonus applies to referrer only. Returns reward id (0 if
// no referral/capped/ineligible counterparty).
func createReferralRewardTx(tx *sql.Tx, refereeID int64, trigger, sourceRef string, referrerBase, refereeBase, revenueKobo int64, coolingDays int) (int64, error) {
	if sourceRef == "" || (referrerBase <= 0 && refereeBase <= 0) {
		return 0, nil
	}
	var referralID, referrerID int64
	var flagged int
	err := tx.QueryRow(`SELECT id,referrer_id,COALESCE(flagged,0) FROM referrals WHERE referee_id=?`, refereeID).
		Scan(&referralID, &referrerID, &flagged)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if referrerID == refereeID {
		return 0, nil
	}
	// Existing rewarded-referee cap: new referees stop at 50, Champions 200.
	rewarded := rewardedReferralCountTx(tx, referrerID)
	var alreadyForReferee int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM referral_rewards WHERE referee_id=? AND status IN ('pending','held','available')`, refereeID).Scan(&alreadyForReferee)
	capLimit := referralCap
	if rewarded >= 50 {
		capLimit = referralChampionCap
	}
	if alreadyForReferee == 0 && rewarded >= capLimit {
		_, _ = tx.Exec(`UPDATE referrals SET status='capped' WHERE id=? AND status='pending'`, referralID)
		return 0, nil
	}
	_, bonusBps, _ := referralTier(rewarded)
	referrerCredit := referrerBase + referrerBase*int64(bonusBps)/10000
	// ₦25k lifetime cap per referee (referrer earnings).
	var earned int64
	_ = tx.QueryRow(`SELECT COALESCE(SUM(referrer_credit_kobo),0) FROM referral_rewards
		WHERE referee_id=? AND status IN ('pending','held','available')`, refereeID).Scan(&earned)
	if earned >= referralPerRefereeCapKobo {
		referrerCredit = 0
	} else if earned+referrerCredit > referralPerRefereeCapKobo {
		referrerCredit = referralPerRefereeCapKobo - earned
	}
	if referrerCredit <= 0 && refereeBase <= 0 {
		return 0, nil
	}
	release := time.Now().UTC().Add(time.Duration(coolingDays) * 24 * time.Hour)
	// 24h account-age rule: never release before referee is 24h old.
	var created string
	_ = tx.QueryRow(`SELECT created_at FROM users WHERE id=?`, refereeID).Scan(&created)
	if t, e := time.Parse("2006-01-02 15:04:05", created); e == nil {
		if minRelease := t.Add(24 * time.Hour); release.Before(minRelease) {
			release = minRelease
		}
	}
	// Monthly programme budget: ≤15% of previous month platform revenue.
	// Test mode with no prior revenue: do not block measurement.
	var prevRevenue int64
	_ = tx.QueryRow(`SELECT COALESCE(SUM(fee_kobo),0) FROM ledger_transactions
		WHERE created_at>=datetime('now','start of month','-1 month')
		  AND created_at<datetime('now','start of month')`).Scan(&prevRevenue)
	if prevRevenue > 0 {
		var monthCost int64
		_ = tx.QueryRow(`SELECT COALESCE(SUM(referrer_credit_kobo+referee_credit_kobo),0)
			FROM referral_rewards WHERE created_at>=datetime('now','start of month')
			AND status IN ('pending','held','available')`).Scan(&monthCost)
		if monthCost+referrerCredit+refereeBase > prevRevenue*15/100 {
			now := time.Now().UTC()
			release = time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		}
	}
	status, hold := "pending", ""
	if h := referralRewardHoldTx(tx, referralID, referrerID); h != "" {
		status, hold = "held", h
		_, _ = tx.Exec(`UPDATE referrals SET flagged=1,flag_reason=? WHERE id=?`, h, referralID)
	} else if flagged == 1 {
		// Single shared signal is flag-only (households/NAT), not a hold.
		status = "pending"
	}
	res, err := tx.Exec(`INSERT INTO referral_rewards
		(referral_id,referrer_id,referee_id,trigger_kind,source_ref,referrer_credit_kobo,referee_credit_kobo,revenue_kobo,status,hold_reason,release_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(source_ref) DO NOTHING`,
		referralID, referrerID, refereeID, trigger, sourceRef, referrerCredit, refereeBase, revenueKobo,
		status, hold, release.Format("2006-01-02 15:04:05"))
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, nil // idempotent replay
	}
	rewardID, _ := res.LastInsertId()
	for _, lot := range []struct {
		user   int64
		amount int64
	}{{referrerID, referrerCredit}, {refereeID, refereeBase}} {
		if lot.amount <= 0 {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO kudi_credit_lots(user_id,reward_id,amount_kobo,remaining_kobo,status,source)
			VALUES(?,?,?,?,'pending',?)`, lot.user, rewardID, lot.amount, lot.amount, trigger); err != nil {
			return 0, err
		}
	}
	notifyTx(tx, referrerID, refereeID, "referral_bonus",
		fmt.Sprintf("Referral reward pending: %s Kudi Credit (%s), releases %s if no dispute/refund.", formatNaira(referrerCredit), trigger, release.Format("2006-01-02")), rewardID)
	if refereeBase > 0 {
		notifyTx(tx, refereeID, referrerID, "referral_bonus",
			fmt.Sprintf("Welcome credit pending: %s Kudi Credit (%s), releases %s.", formatNaira(refereeBase), trigger, release.Format("2006-01-02")), rewardID)
	}
	return rewardID, nil
}

func clawbackReferralRewardsTx(tx *sql.Tx, sourcePrefix, reason string) error {
	rows, err := tx.Query(`SELECT id FROM referral_rewards WHERE source_ref LIKE ? AND status IN ('pending','held','available')`, sourcePrefix+"%")
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err := clawbackRewardTx(tx, id, reason); err != nil {
			return err
		}
	}
	return nil
}

func clawbackRewardTx(tx *sql.Tx, rewardID int64, reason string) error {
	var status string
	var referrerID, refereeID int64
	if err := tx.QueryRow(`SELECT status,referrer_id,referee_id FROM referral_rewards WHERE id=?`, rewardID).
		Scan(&status, &referrerID, &refereeID); err != nil {
		return err
	}
	if status == "cancelled" || status == "clawed_back" {
		return nil
	}
	rows, err := tx.Query(`SELECT id,user_id,remaining_kobo,status FROM kudi_credit_lots WHERE reward_id=?`, rewardID)
	if err != nil {
		return err
	}
	type lot struct {
		id, user, remaining int64
		status              string
	}
	var lots []lot
	for rows.Next() {
		var l lot
		if rows.Scan(&l.id, &l.user, &l.remaining, &l.status) == nil {
			lots = append(lots, l)
		}
	}
	rows.Close()
	for _, l := range lots {
		if l.status == "available" && l.remaining > 0 {
			if _, err := postLedger(tx, "referral_credit_clawback", l.user, 0, l.remaining, 0,
				"Kudi Credit clawback: "+reason, []ledgerEntry{{creditAccount(l.user), -l.remaining}, {acctExternal, l.remaining}}); err != nil {
				return err
			}
		}
		// Spent portion becomes a negative lot (debt) offset by future credit.
		spent := int64(0)
		var amount int64
		_ = tx.QueryRow(`SELECT amount_kobo FROM kudi_credit_lots WHERE id=?`, l.id).Scan(&amount)
		if l.status == "available" || l.status == "spent" {
			spent = amount - l.remaining
		}
		if spent > 0 {
			if _, err := tx.Exec(`INSERT INTO kudi_credit_lots(user_id,reward_id,amount_kobo,remaining_kobo,status,source,available_at,expires_at)
				VALUES(?,?,?,?,'available','clawback_debt',datetime('now'),datetime('now','+3650 days'))`,
				l.user, rewardID, -spent, -spent); err != nil {
				return err
			}
			if _, err := postLedger(tx, "referral_credit_clawback", l.user, 0, spent, 0,
				"Kudi Credit clawback (spent): "+reason, []ledgerEntry{{creditAccount(l.user), -spent}, {acctExternal, spent}}); err != nil {
				return err
			}
		}
		_, _ = tx.Exec(`UPDATE kudi_credit_lots SET status='clawed_back',remaining_kobo=0 WHERE id=?`, l.id)
	}
	_, err = tx.Exec(`UPDATE referral_rewards SET status='clawed_back',hold_reason=? WHERE id=?`, reason, rewardID)
	if err == nil {
		notifyTx(tx, referrerID, refereeID, "referral_bonus", "A referral credit was clawed back: "+reason, rewardID)
		notifyTx(tx, refereeID, referrerID, "referral_bonus", "A referral credit was clawed back: "+reason, rewardID)
	}
	return err
}

// processReferralRewards releases due rewards and expires credit.
// Called lazily on referral/purchase reads and writes.
func (s *Server) processReferralRewards() {
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	processReferralRewardsTx(tx)
	_ = tx.Commit()
}

func processReferralRewardsTx(tx *sql.Tx) {
	// Expiry + 7-day reminder.
	rows, _ := tx.Query(`SELECT id,user_id,remaining_kobo FROM kudi_credit_lots
		WHERE status='available' AND remaining_kobo>0 AND expires_at<>'' AND expires_at<=datetime('now')`)
	type exp struct{ id, user, amt int64 }
	var expired []exp
	if rows != nil {
		for rows.Next() {
			var e exp
			if rows.Scan(&e.id, &e.user, &e.amt) == nil {
				expired = append(expired, e)
			}
		}
		rows.Close()
	}
	for _, e := range expired {
		if _, err := postLedger(tx, "referral_credit_expired", e.user, 0, e.amt, 0, "Kudi Credit expired",
			[]ledgerEntry{{creditAccount(e.user), -e.amt}, {acctExternal, e.amt}}); err == nil {
			_, _ = tx.Exec(`UPDATE kudi_credit_lots SET status='expired',remaining_kobo=0 WHERE id=?`, e.id)
		}
	}
	rows, _ = tx.Query(`SELECT id,user_id,remaining_kobo,expires_at FROM kudi_credit_lots
		WHERE status='available' AND remaining_kobo>0 AND expiry_notified=0
		  AND expires_at>datetime('now') AND expires_at<=datetime('now','+7 days')`)
	if rows != nil {
		type soon struct {
			id, user, amt int64
			expires       string
		}
		var list []soon
		for rows.Next() {
			var v soon
			if rows.Scan(&v.id, &v.user, &v.amt, &v.expires) == nil {
				list = append(list, v)
			}
		}
		rows.Close()
		for _, v := range list {
			notifyTx(tx, v.user, 0, "referral_bonus",
				fmt.Sprintf("Your %s Kudi Credit expires %s — spend it on KudiCircle before then.", formatNaira(v.amt), v.expires[:10]), v.id)
			_, _ = tx.Exec(`UPDATE kudi_credit_lots SET expiry_notified=1 WHERE id=?`, v.id)
		}
	}
	// Due releases.
	rows, err := tx.Query(`SELECT id,referral_id,referrer_id,referee_id,trigger_kind,source_ref
		FROM referral_rewards WHERE status='pending' AND release_at<=datetime('now') ORDER BY id LIMIT 200`)
	if err != nil {
		return
	}
	type due struct {
		id, referral, referrer, referee int64
		trigger, source                 string
	}
	var dues []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.id, &d.referral, &d.referrer, &d.referee, &d.trigger, &d.source) == nil {
			dues = append(dues, d)
		}
	}
	rows.Close()
	for _, d := range dues {
		hold := ""
		var emailVerified, banned, test int
		var created string
		_ = tx.QueryRow(`SELECT email_verified,is_banned,COALESCE(is_test,0),created_at FROM users WHERE id=?`, d.referee).
			Scan(&emailVerified, &banned, &test, &created)
		var referrerBanned, referrerTest int
		_ = tx.QueryRow(`SELECT is_banned,COALESCE(is_test,0) FROM users WHERE id=?`, d.referrer).Scan(&referrerBanned, &referrerTest)
		if emailVerified != 1 {
			hold = "referee email not verified"
		} else if banned == 1 || referrerBanned == 1 || test == 1 || referrerTest == 1 {
			hold = "account banned/test"
		} else if t, e := time.Parse("2006-01-02 15:04:05", created); e == nil && time.Since(t) < 24*time.Hour {
			hold = "referee account under 24 hours"
		}
		if hold == "" && strings.HasPrefix(d.source, "contract:") {
			parts := strings.Split(d.source, ":")
			if len(parts) >= 2 {
				cid, _ := strconv.ParseInt(parts[1], 10, 64)
				var cstatus string
				_ = tx.QueryRow(`SELECT status FROM contracts WHERE id=?`, cid).Scan(&cstatus)
				if cstatus != "completed" && cstatus != "resolved" {
					hold = "contract disputed/refunded/cancelled"
				}
			}
		}
		if hold == "" && strings.HasPrefix(d.trigger, "subscription") {
			var st string
			_ = tx.QueryRow(`SELECT status FROM user_subscriptions WHERE user_id=?`, d.referee).Scan(&st)
			if st != "active" {
				hold = "subscription not active"
			}
		}
		if hold == "" {
			if h := referralRewardHoldTx(tx, d.referral, d.referrer); h != "" {
				hold = h
			}
		}
		if hold != "" {
			_, _ = tx.Exec(`UPDATE referral_rewards SET status='held',hold_reason=? WHERE id=? AND status='pending'`, hold, d.id)
			_, _ = tx.Exec(`UPDATE referrals SET flagged=1,flag_reason=? WHERE id=?`, hold, d.referral)
			continue
		}
		res, err := tx.Exec(`UPDATE referral_rewards SET status='available',released_at=datetime('now'),hold_reason=''
			WHERE id=? AND status='pending'`, d.id)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n != 1 {
			continue
		}
		expires := time.Now().UTC().Add(creditExpiryDays * 24 * time.Hour).Format("2006-01-02 15:04:05")
		lrows, _ := tx.Query(`SELECT id,user_id,amount_kobo FROM kudi_credit_lots WHERE reward_id=? AND status='pending'`, d.id)
		type lot struct{ id, user, amt int64 }
		var lots []lot
		if lrows != nil {
			for lrows.Next() {
				var l lot
				if lrows.Scan(&l.id, &l.user, &l.amt) == nil {
					lots = append(lots, l)
				}
			}
			lrows.Close()
		}
		for _, l := range lots {
			_, _ = tx.Exec(`UPDATE kudi_credit_lots SET status='available',available_at=datetime('now'),expires_at=? WHERE id=?`, expires, l.id)
			if l.amt > 0 {
				_, _ = postLedger(tx, "referral_credit", l.user, 0, l.amt, 0,
					"Kudi Credit released ("+d.trigger+", test mode, expires in 90 days)",
					[]ledgerEntry{{acctExternal, -l.amt}, {creditAccount(l.user), l.amt}})
			}
			actor := d.referee
			if l.user == d.referee {
				actor = d.referrer
			}
			notifyTx(tx, l.user, actor, "referral_bonus",
				fmt.Sprintf("🎉 %s Kudi Credit is now available (expires in 90 days). Spend it on boosts, verification or subscription — it is not withdrawable cash.", formatNaira(l.amt)), d.id)
		}
		if d.trigger == "first_contract" {
			var bonus int64
			_ = tx.QueryRow(`SELECT referrer_credit_kobo FROM referral_rewards WHERE id=?`, d.id).Scan(&bonus)
			_, _ = tx.Exec(`UPDATE referrals SET status='rewarded',bonus_kobo=?,rewarded_at=datetime('now'),flagged=0,flag_reason='' WHERE id=?`, bonus, d.referral)
		}
	}
}

func creditBalanceTx(tx *sql.Tx, userID int64) int64 {
	var n int64
	_ = tx.QueryRow(`SELECT COALESCE(SUM(remaining_kobo),0) FROM kudi_credit_lots
		WHERE user_id=? AND status='available' AND (expires_at='' OR expires_at>datetime('now'))`, userID).Scan(&n)
	if n < 0 {
		return 0
	}
	return n
}

// spendCreditTx consumes FIFO available credit up to amount; returns spent.
func spendCreditTx(tx *sql.Tx, userID, amount int64, memo string) (int64, error) {
	if amount <= 0 {
		return 0, nil
	}
	rows, err := tx.Query(`SELECT id,remaining_kobo FROM kudi_credit_lots
		WHERE user_id=? AND status='available' AND remaining_kobo>0
		  AND (expires_at='' OR expires_at>datetime('now'))
		ORDER BY expires_at,id`, userID)
	if err != nil {
		return 0, err
	}
	type lot struct{ id, rem int64 }
	var lots []lot
	for rows.Next() {
		var l lot
		if rows.Scan(&l.id, &l.rem) == nil {
			lots = append(lots, l)
		}
	}
	rows.Close()
	// Debt lots offset first.
	debt := int64(0)
	_ = tx.QueryRow(`SELECT COALESCE(-SUM(remaining_kobo),0) FROM kudi_credit_lots
		WHERE user_id=? AND status='available' AND remaining_kobo<0`, userID).Scan(&debt)
	available := creditBalanceTx(tx, userID)
	spend := amount
	if spend > available {
		spend = available
	}
	if spend <= 0 {
		return 0, nil
	}
	left := spend + debt // consume gross lots; debt lots cleared below
	for _, l := range lots {
		if left <= 0 {
			break
		}
		take := l.rem
		if take > left {
			take = left
		}
		rem := l.rem - take
		st := "available"
		if rem == 0 {
			st = "spent"
		}
		if _, err := tx.Exec(`UPDATE kudi_credit_lots SET remaining_kobo=?,status=? WHERE id=?`, rem, st, l.id); err != nil {
			return 0, err
		}
		left -= take
	}
	if debt > 0 {
		_, _ = tx.Exec(`UPDATE kudi_credit_lots SET remaining_kobo=0,status='spent'
			WHERE user_id=? AND status='available' AND remaining_kobo<0`, userID)
	}
	if _, err := postLedger(tx, "kudi_credit_spend", userID, 0, spend, 0, memo,
		[]ledgerEntry{{creditAccount(userID), -spend}, {acctPlatform, spend}}); err != nil {
		return 0, err
	}
	return spend, nil
}

// restoreCreditTx returns spent credit as a fresh 90-day lot so refunds
// can never convert non-withdrawable credit into wallet cash.
func restoreCreditTx(tx *sql.Tx, userID, amount int64, source string) error {
	if amount <= 0 {
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO kudi_credit_lots(user_id,amount_kobo,remaining_kobo,status,source,available_at,expires_at)
		VALUES(?,?,?,'available',?,datetime('now'),datetime('now','+90 days'))`, userID, amount, amount, source); err != nil {
		return err
	}
	_, err := postLedger(tx, "kudi_credit_restore", userID, 0, amount, 0,
		"Kudi Credit restored after refund (test mode)",
		[]ledgerEntry{{acctPlatform, -amount}, {creditAccount(userID), amount}})
	return err
}

func (s *Server) referralQR(w http.ResponseWriter, r *http.Request, user *User) {
	kind := r.URL.Query().Get("kind")
	target, label, filename := "", "KudiCircle referral QR code", "kudicircle-referral-qr.svg"
	switch kind {
	case "", "referral":
		code, err := s.ensureReferralCode(user.ID)
		if err != nil {
			fail(w, 500, "could not load referral code")
			return
		}
		target = s.baseURL(r) + "/?ref=" + code
	case "profile":
		username := strings.TrimSpace(user.Username)
		if username == "" {
			_ = s.db.QueryRow(`SELECT username FROM users WHERE id=?`, user.ID).Scan(&username)
		}
		if username == "" {
			fail(w, 404, "profile not found")
			return
		}
		target = s.baseURL(r) + "/share/profile/" + url.PathEscape(username)
		label, filename = "KudiCircle profile QR code", "kudicircle-profile-qr.svg"
	default:
		fail(w, 400, "unknown QR kind")
		return
	}
	svg, err := qrCodeSVGLabeled(target, label)
	if err != nil {
		fail(w, 500, "could not generate QR code")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Disposition", `inline; filename="`+filename+`"`)
	_, _ = w.Write([]byte(svg))
}

type referralProduct struct {
	Key, Name       string
	ListKobo        int64
	RefereeDiscount int64
	ReferrerCredit  int64
	CoolingDays     int
}

var referralProducts = map[string]referralProduct{
	"identity_verification": {"identity_verification", "Identity Verified", 150000, 30000, 30000, 7},
	"business_verification": {"business_verification", "Business Verified", 500000, 50000, 50000, 7},
	"plus":                  {"plus", "KudiCircle Plus (1 month)", 199900, 100000, 50000, 30},
	"pro":                   {"pro", "KudiCircle Pro (1 month)", 499900, 200000, 100000, 30},
}

func hasReferrerTx(tx *sql.Tx, userID int64) bool {
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM referrals WHERE referee_id=?`, userID).Scan(&n)
	return n > 0
}

func (s *Server) referralPurchase(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "referral_purchase") {
		return
	}
	s.processReferralRewards()
	var in struct {
		Product        string `json:"product"`
		UseCredit      bool   `json:"useCredit"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if in.Product == "identity" {
		in.Product = "identity_verification"
	}
	if in.Product == "business" {
		in.Product = "business_verification"
	}
	p, ok := referralProducts[in.Product]
	if !ok {
		fail(w, 400, "unknown product")
		return
	}
	s.runMoney(w, r, user, "referral_purchase", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			referred := hasReferrerTx(tx, user.ID)
			// First-purchase discount only.
			var prior int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM referral_purchases WHERE user_id=? AND product=? AND status='completed'`, user.ID, p.Key).Scan(&prior)
			discount := int64(0)
			if referred && prior == 0 {
				discount = p.RefereeDiscount
			}
			price := p.ListKobo - discount
			// Free Plus/Pro for active top referrers.
			if (p.Key == "plus" || p.Key == "pro") && prior == 0 {
				rewarded := rewardedReferralCountTx(tx, user.ID)
				var recent int
				_ = tx.QueryRow(`SELECT COUNT(DISTINCT referee_id) FROM referral_rewards
					WHERE referrer_id=? AND created_at>=datetime('now','-90 days') AND status IN ('pending','held','available')`, user.ID).Scan(&recent)
				if (p.Key == "plus" && rewarded >= 25 && recent >= 5) || (p.Key == "pro" && rewarded >= 50) {
					price, discount = 0, p.ListKobo
				}
			}
			creditSpent := int64(0)
			if in.UseCredit && price > 0 {
				var err error
				creditSpent, err = spendCreditTx(tx, user.ID, price, "Kudi Credit spent on "+p.Name)
				if err != nil {
					return nil, 500, "credit spend failed"
				}
			}
			walletDue := price - creditSpent
			if balanceTx(tx, userAccount(user.ID)) < walletDue {
				return nil, 400, "insufficient wallet balance (test mode) — deposit test funds or use Kudi Credit"
			}
			if walletDue > 0 {
				if _, err := postLedger(tx, "referral_product_purchase", user.ID, 0, walletDue, walletDue,
					p.Name+" (test mode)", []ledgerEntry{{userAccount(user.ID), -walletDue}, {acctPlatform, walletDue}}); err != nil {
					return nil, 400, "insufficient balance"
				}
			}
			sourceRef := fmt.Sprintf("purchase:%s:%d:%s", p.Key, user.ID, idempotencyKey(r, in.IdempotencyKey))
			res, err := tx.Exec(`INSERT INTO referral_purchases(user_id,product,list_kobo,discount_kobo,credit_kobo,wallet_kobo,source_ref)
				VALUES(?,?,?,?,?,?,?)`, user.ID, p.Key, p.ListKobo, discount, creditSpent, walletDue, sourceRef)
			if err != nil {
				return nil, 500, "could not record purchase"
			}
			purchaseID, _ := res.LastInsertId()
			switch p.Key {
			case "identity_verification", "business_verification":
				kind := "identity"
				if p.Key == "business_verification" {
					kind = "business"
				}
				if _, err := tx.Exec(`INSERT INTO verification_orders(user_id,kind,purchase_id) VALUES(?,?,?)`, user.ID, kind, purchaseID); err != nil {
					return nil, 500, "could not create verification order"
				}
			case "plus", "pro":
				end := time.Now().UTC().Add(30 * 24 * time.Hour).Format("2006-01-02 15:04:05")
				var curEnd, curPlan string
				if err := tx.QueryRow(`SELECT plan,current_period_end FROM user_subscriptions WHERE user_id=?`, user.ID).Scan(&curPlan, &curEnd); err == nil {
					if t, e := time.Parse("2006-01-02 15:04:05", curEnd); e == nil && t.After(time.Now().UTC()) {
						end = t.Add(30 * 24 * time.Hour).Format("2006-01-02 15:04:05")
					}
					_, _ = tx.Exec(`UPDATE user_subscriptions SET plan=?,status='active',current_period_end=?,renewals=renewals+1,updated_at=datetime('now') WHERE user_id=?`, p.Key, end, user.ID)
				} else {
					_, _ = tx.Exec(`INSERT INTO user_subscriptions(user_id,plan,current_period_end) VALUES(?,?,?)`, user.ID, p.Key, end)
				}
			}
			if referred && prior == 0 && price > 0 {
				trigger := p.Key
				if _, err := createReferralRewardTx(tx, user.ID, trigger, sourceRef+":reward",
					p.ReferrerCredit, 0, price, p.CoolingDays); err != nil {
					return nil, 500, "referral reward failed"
				}
				if p.Key == "plus" || p.Key == "pro" {
					// 10% subscription share for 6 months.
					for m := 1; m <= 6; m++ {
						if _, err := createReferralRewardTx(tx, user.ID, "subscription_share",
							fmt.Sprintf("%s:share:%d", sourceRef, m), p.ListKobo/10, 0, p.ListKobo, 30*m); err != nil {
							return nil, 500, "referral share failed"
						}
					}
				}
				_ = recordAffiliateCommissionTx(tx, user.ID, "purchase", trigger, price, sourceRef+":affiliate")
			}
			return map[string]any{"ok": true, "product": p.Key, "listKobo": p.ListKobo,
				"discountKobo": discount, "creditKobo": creditSpent, "walletKobo": walletDue,
				"testMode": true}, 200, ""
		})
}

func (s *Server) buyListing(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "marketplace_buy") {
		return
	}
	s.processReferralRewards()
	id := pathID(r, "id")
	var in struct {
		UseCredit      bool   `json:"useCredit"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "marketplace_buy", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var sellerID, priceNaira int64
			var sold int
			if err := tx.QueryRow(`SELECT seller_id,price_naira,sold FROM listings WHERE id=?`, id).
				Scan(&sellerID, &priceNaira, &sold); err != nil {
				return nil, 404, "listing not found"
			}
			if sellerID == user.ID {
				return nil, 400, "you cannot buy your own listing"
			}
			if sold == 1 || priceNaira <= 0 {
				return nil, 409, "listing is sold or has no price"
			}
			amount := priceNaira * 100
			commission := amount * 3 / 100
			waived := int64(0)
			var priorSales int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM marketplace_orders WHERE seller_id=? AND status='completed'`, sellerID).Scan(&priorSales)
			firstSale := priorSales == 0
			if firstSale && hasReferrerTx(tx, sellerID) {
				waived = commission
				if waived > 100000 {
					waived = 100000
				}
			}
			creditSpent := int64(0)
			if in.UseCredit {
				var err error
				creditSpent, err = spendCreditTx(tx, user.ID, amount, "Kudi Credit spent on marketplace purchase")
				if err != nil {
					return nil, 500, "credit spend failed"
				}
			}
			walletDue := amount - creditSpent
			if balanceTx(tx, userAccount(user.ID)) < walletDue {
				return nil, 400, "insufficient wallet balance (test mode)"
			}
			entries := []ledgerEntry{{userAccount(sellerID), amount - (commission - waived)}}
			if walletDue > 0 {
				entries = append(entries, ledgerEntry{userAccount(user.ID), -walletDue})
			}
			if creditSpent > 0 {
				// spendCreditTx already moved credit->platform; platform
				// now funds seller share of that portion.
				entries = append(entries, ledgerEntry{acctPlatform, -creditSpent})
			}
			if commission-waived > 0 {
				entries = append(entries, ledgerEntry{acctPlatform, commission - waived})
			}
			if _, err := postLedger(tx, "marketplace_sale", user.ID, 0, amount, commission-waived,
				"Marketplace sale (test mode)", entries); err != nil {
				return nil, 400, "payment failed"
			}
			res, err := tx.Exec(`INSERT INTO marketplace_orders(listing_id,buyer_id,seller_id,amount_kobo,commission_kobo,commission_waived_kobo,credit_kobo)
				VALUES(?,?,?,?,?,?,?)`, id, user.ID, sellerID, amount, commission-waived, waived, creditSpent)
			if err != nil {
				return nil, 500, "could not record order"
			}
			orderID, _ := res.LastInsertId()
			_, _ = tx.Exec(`UPDATE listings SET sold=1 WHERE id=?`, id)
			if firstSale && amount >= 1000000 {
				if _, err := createReferralRewardTx(tx, sellerID, "marketplace_first_sale",
					fmt.Sprintf("marketplace:%d:reward", orderID), 25000, 0, commission, 7); err != nil {
					return nil, 500, "referral reward failed"
				}
			}
			notifyTx(tx, sellerID, user.ID, "marketplace_sale", "Your marketplace listing sold (test mode).", orderID)
			return map[string]any{"ok": true, "orderId": orderID, "amountKobo": amount,
				"commissionKobo": commission - waived, "commissionWaivedKobo": waived,
				"creditKobo": creditSpent, "testMode": true}, 200, ""
		})
}

func (s *Server) refundMarketplaceOrder(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "marketplace_refund") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "marketplace_refund", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var listingID, buyerID, sellerID, amount, commission, creditAmt int64
			var status string
			if err := tx.QueryRow(`SELECT listing_id,buyer_id,seller_id,amount_kobo,commission_kobo,COALESCE(credit_kobo,0),status FROM marketplace_orders WHERE id=?`, id).
				Scan(&listingID, &buyerID, &sellerID, &amount, &commission, &creditAmt, &status); err != nil {
				return nil, 404, "order not found"
			}
			if !user.IsAdmin && user.ID != sellerID {
				return nil, 403, "only the seller or an admin can refund"
			}
			if status != "completed" {
				return nil, 409, "order is not completed"
			}
			if _, err := postLedger(tx, "marketplace_refund", user.ID, 0, amount, 0, "Marketplace refund (test mode)",
				[]ledgerEntry{{userAccount(sellerID), -(amount - commission)}, {acctPlatform, -commission + creditAmt}, {userAccount(buyerID), amount - creditAmt}}); err != nil {
				return nil, 400, "refund failed — seller/platform balance insufficient"
			}
			if err := restoreCreditTx(tx, buyerID, creditAmt, "marketplace_refund"); err != nil {
				return nil, 500, "credit restore failed"
			}
			_, _ = tx.Exec(`UPDATE marketplace_orders SET status='refunded' WHERE id=?`, id)
			_, _ = tx.Exec(`UPDATE listings SET sold=0 WHERE id=?`, listingID)
			if err := clawbackReferralRewardsTx(tx, fmt.Sprintf("marketplace:%d:", id), "marketplace sale refunded"); err != nil {
				return nil, 500, "clawback failed"
			}
			return map[string]any{"ok": true, "status": "refunded", "testMode": true}, 200, ""
		})
}

func (s *Server) createProtectDeal(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "protect_create") {
		return
	}
	s.processReferralRewards()
	var in struct {
		CounterpartyUsername string `json:"counterpartyUsername"`
		Amount               string `json:"amount"`
		AmountKobo           *int64 `json:"amountKobo"`
		Description          string `json:"description"`
		UseCredit            bool   `json:"useCredit"`
		IdempotencyKey       string `json:"idempotencyKey"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	amount, err := amountInput{Amount: in.Amount, AmountKobo: in.AmountKobo}.kobo()
	if err != nil || amount < 10000 || amount > 100_000_000 {
		fail(w, 400, "amount must be ₦100–₦1,000,000 (test mode)")
		return
	}
	s.runMoney(w, r, user, "protect_create", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var counterpartyID int64
			var banned int
			if err := tx.QueryRow(`SELECT id,is_banned FROM users WHERE username=?`,
				strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in.CounterpartyUsername, "@")))).
				Scan(&counterpartyID, &banned); err != nil || banned == 1 {
				return nil, 404, "counterparty not found"
			}
			if counterpartyID == user.ID {
				return nil, 400, "counterparty cannot be yourself"
			}
			fee := amount * 25 / 1000 // 2.5%
			if fee < 50000 {
				fee = 50000
			}
			discount := int64(0)
			var prior int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM protect_deals WHERE creator_id=?`, user.ID).Scan(&prior)
			if prior == 0 && hasReferrerTx(tx, user.ID) {
				discount = fee / 2
			}
			total := amount + fee - discount
			creditSpent := int64(0)
			if in.UseCredit {
				var err error
				creditSpent, err = spendCreditTx(tx, user.ID, total, "Kudi Credit spent on Protect escrow")
				if err != nil {
					return nil, 500, "credit spend failed"
				}
			}
			walletDue := total - creditSpent
			if balanceTx(tx, userAccount(user.ID)) < walletDue {
				return nil, 400, "insufficient wallet balance (test mode)"
			}
			entries := []ledgerEntry{{acctEscrow, amount}, {acctPlatform, fee - discount}}
			if walletDue > 0 {
				entries = append(entries, ledgerEntry{userAccount(user.ID), -walletDue})
			}
			if creditSpent > 0 {
				entries = append(entries, ledgerEntry{acctPlatform, -creditSpent})
			}
			if _, err := postLedger(tx, "protect_escrow_fund", user.ID, 0, total, fee-discount,
				"KudiCircle Protect escrow funded (test mode)", entries); err != nil {
				return nil, 400, "funding failed"
			}
			desc := strings.TrimSpace(in.Description)
			if len(desc) > 500 {
				desc = desc[:500]
			}
			res, err := tx.Exec(`INSERT INTO protect_deals(creator_id,counterparty_id,description,amount_kobo,fee_kobo,fee_discount_kobo,credit_kobo)
				VALUES(?,?,?,?,?,?,?)`, user.ID, counterpartyID, desc, amount, fee-discount, discount, creditSpent)
			if err != nil {
				return nil, 500, "could not create Protect deal"
			}
			dealID, _ := res.LastInsertId()
			notifyTx(tx, counterpartyID, user.ID, "protect_escrow",
				fmt.Sprintf("A KudiCircle Protect escrow of %s was funded for you (test mode).", formatNaira(amount)), dealID)
			return map[string]any{"ok": true, "dealId": dealID, "amountKobo": amount,
				"feeKobo": fee - discount, "feeDiscountKobo": discount, "creditKobo": creditSpent,
				"status": "funded", "testMode": true}, 201, ""
		})
}

func (s *Server) settleProtectDeal(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "protect_settle") {
		return
	}
	id := pathID(r, "id")
	release := strings.HasSuffix(r.URL.Path, "/release")
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "protect_settle", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var creatorID, counterpartyID, amount, fee, creditAmt int64
			var status string
			if err := tx.QueryRow(`SELECT creator_id,counterparty_id,amount_kobo,fee_kobo,COALESCE(credit_kobo,0),status FROM protect_deals WHERE id=?`, id).
				Scan(&creatorID, &counterpartyID, &amount, &fee, &creditAmt, &status); err != nil {
				return nil, 404, "Protect deal not found"
			}
			if status != "funded" {
				return nil, 409, "deal already settled"
			}
			if release {
				if user.ID != creatorID && !user.IsAdmin {
					return nil, 403, "only the creator or an admin can release"
				}
				if _, err := postLedger(tx, "protect_escrow_release", user.ID, 0, amount, 0,
					"KudiCircle Protect released (test mode)",
					[]ledgerEntry{{acctEscrow, -amount}, {userAccount(counterpartyID), amount}}); err != nil {
					return nil, 500, "release failed"
				}
				_, _ = tx.Exec(`UPDATE protect_deals SET status='released',settled_at=datetime('now') WHERE id=?`, id)
				var prior int
				_ = tx.QueryRow(`SELECT COUNT(*) FROM protect_deals WHERE creator_id=? AND status='released' AND id<>?`, creatorID, id).Scan(&prior)
				if prior == 0 {
					if _, err := createReferralRewardTx(tx, creatorID, "protect_first",
						fmt.Sprintf("protect:%d:reward", id), 25000, 0, fee, 7); err != nil {
						return nil, 500, "referral reward failed"
					}
				}
				return map[string]any{"ok": true, "status": "released", "testMode": true}, 200, ""
			}
			if user.ID != counterpartyID && !user.IsAdmin {
				return nil, 403, "only the counterparty or an admin can refund"
			}
			if _, err := postLedger(tx, "protect_escrow_refund", user.ID, 0, amount+fee, 0,
				"KudiCircle Protect refunded (test mode)",
				[]ledgerEntry{{acctEscrow, -amount}, {acctPlatform, -fee + creditAmt}, {userAccount(creatorID), amount + fee - creditAmt}}); err != nil {
				return nil, 500, "refund failed"
			}
			if err := restoreCreditTx(tx, creatorID, creditAmt, "protect_refund"); err != nil {
				return nil, 500, "credit restore failed"
			}
			_, _ = tx.Exec(`UPDATE protect_deals SET status='refunded',settled_at=datetime('now') WHERE id=?`, id)
			if err := clawbackReferralRewardsTx(tx, fmt.Sprintf("protect:%d:", id), "Protect deal refunded"); err != nil {
				return nil, 500, "clawback failed"
			}
			return map[string]any{"ok": true, "status": "refunded", "testMode": true}, 200, ""
		})
}

// --- admin review ---

func (s *Server) adminReferralRewards(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	s.processReferralRewards()
	rows, err := s.db.Query(`SELECT rr.id,rr.trigger_kind,rr.status,rr.hold_reason,rr.referrer_credit_kobo,
		rr.referee_credit_kobo,rr.release_at,rr.created_at,ru.username,eu.username
		FROM referral_rewards rr JOIN users ru ON ru.id=rr.referrer_id JOIN users eu ON eu.id=rr.referee_id
		ORDER BY CASE rr.status WHEN 'held' THEN 0 WHEN 'pending' THEN 1 ELSE 2 END,rr.id DESC LIMIT 200`)
	if err != nil {
		fail(w, 500, "could not load referral rewards")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, refCredit, refereeCredit int64
		var trigger, status, hold, release, created, referrer, referee string
		if rows.Scan(&id, &trigger, &status, &hold, &refCredit, &refereeCredit, &release, &created, &referrer, &referee) == nil {
			out = append(out, map[string]any{"id": id, "trigger": trigger, "status": status,
				"holdReason": hold, "referrerCreditKobo": refCredit, "refereeCreditKobo": refereeCredit,
				"releaseAt": release, "createdAt": created, "referrer": referrer, "referee": referee})
		}
	}
	writeJSON(w, 200, map[string]any{"rewards": out, "testMode": true})
}

func (s *Server) adminReviewReferralReward(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !s.moneyGuard(w, r, user, "referral_reward_review") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		Action         string `json:"action"` // release|reject|clawback
		Reason         string `json:"reason"`
		Password       string `json:"password"`
		TotpCode       string `json:"totpCode"`
		TwoFactorCode  string `json:"twoFactorCode"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.idempotentReplay(user.ID, "referral_reward_review", idempotencyKey(r, in.IdempotencyKey)) &&
		!s.masterStepUp(w, r, user, "admin.referral.reward_review", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	s.runMoney(w, r, user, "referral_reward_review", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var referrerID, refereeID int64
			var status string
			if err := tx.QueryRow(`SELECT referrer_id,referee_id,status FROM referral_rewards WHERE id=?`, id).
				Scan(&referrerID, &refereeID, &status); err != nil {
				return nil, 404, "reward not found"
			}
			if referrerID == user.ID || refereeID == user.ID {
				return nil, 403, "another admin must review your own referral reward"
			}
			reason := strings.TrimSpace(in.Reason)
			if reason == "" {
				reason = "admin review"
			}
			switch in.Action {
			case "release":
				if status != "held" && status != "pending" {
					return nil, 409, "reward is not pending/held"
				}
				_, _ = tx.Exec(`UPDATE referral_rewards SET status='pending',hold_reason='',release_at=datetime('now') WHERE id=?`, id)
				_, _ = tx.Exec(`UPDATE referrals SET flagged=0,flag_reason='',flag_cleared_at=datetime('now')
					WHERE referee_id=?`, refereeID)
			case "reject", "clawback":
				if err := clawbackRewardTx(tx, id, reason); err != nil {
					return nil, 500, "clawback failed"
				}
			default:
				return nil, 400, "action must be release, reject or clawback"
			}
			recordAdminAuditTx(tx, user.ID, "referral.reward_"+in.Action, "referral_reward", id, reason)
			return map[string]any{"ok": true, "id": id, "action": in.Action, "testMode": true}, 200, ""
		})
	if in.Action == "release" {
		s.processReferralRewards()
	}
}

func (s *Server) adminVerificationOrders(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	rows, err := s.db.Query(`SELECT vo.id,vo.kind,vo.status,vo.created_at,u.name,u.username
		FROM verification_orders vo JOIN users u ON u.id=vo.user_id ORDER BY vo.id DESC LIMIT 200`)
	if err != nil {
		fail(w, 500, "could not load verification orders")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var kind, status, created, name, username string
		if rows.Scan(&id, &kind, &status, &created, &name, &username) == nil {
			out = append(out, map[string]any{"id": id, "kind": kind, "status": status,
				"createdAt": created, "name": name, "username": username})
		}
	}
	writeJSON(w, 200, map[string]any{"orders": out, "testMode": true})
}

func (s *Server) adminReviewVerificationOrder(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	var in struct {
		Approve bool `json:"approve"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not start transaction")
		return
	}
	defer tx.Rollback()
	var userID int64
	var kind, status string
	if err := tx.QueryRow(`SELECT user_id,kind,status FROM verification_orders WHERE id=?`, id).
		Scan(&userID, &kind, &status); err != nil {
		fail(w, 404, "order not found")
		return
	}
	if status != "pending_admin" {
		fail(w, 409, "order already reviewed")
		return
	}
	if in.Approve {
		if kind == "identity" {
			_, _ = tx.Exec(`INSERT INTO freelancer_profiles(user_id,identity_verified) VALUES(?,1)
				ON CONFLICT(user_id) DO UPDATE SET identity_verified=1`, userID)
		} else {
			_, _ = tx.Exec(`UPDATE users SET business_verified=1 WHERE id=?`, userID)
		}
		_, _ = tx.Exec(`UPDATE verification_orders SET status='approved',reviewed_by=?,reviewed_at=datetime('now') WHERE id=?`, user.ID, id)
	} else {
		_, _ = tx.Exec(`UPDATE verification_orders SET status='rejected',reviewed_by=?,reviewed_at=datetime('now') WHERE id=?`, user.ID, id)
		// Refund purchase wallet+credit and claw back referral reward.
		var purchaseID int64
		_ = tx.QueryRow(`SELECT COALESCE(purchase_id,0) FROM verification_orders WHERE id=?`, id).Scan(&purchaseID)
		var walletAmt, creditAmt int64
		var sourceRef string
		_ = tx.QueryRow(`SELECT wallet_kobo,credit_kobo,source_ref FROM referral_purchases WHERE id=?`, purchaseID).
			Scan(&walletAmt, &creditAmt, &sourceRef)
		if walletAmt > 0 {
			_, _ = postLedger(tx, "verification_refund", userID, 0, walletAmt, 0,
				"Verification order rejected — refund (test mode)",
				[]ledgerEntry{{acctPlatform, -walletAmt}, {userAccount(userID), walletAmt}})
		}
		_ = restoreCreditTx(tx, userID, creditAmt, "verification_refund")
		_ = clawbackReferralRewardsTx(tx, sourceRef+":", "verification order rejected/refunded")
	}
	recordAdminAuditTx(tx, user.ID, "verification.order_review", "verification_order", id, kind)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "transaction failed")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "approved": in.Approve, "testMode": true})
}
