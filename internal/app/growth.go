package app

// Growth features: admin analytics, Web Push (RFC 8291 aes128gcm payload
// encryption + RFC 8292 VAPID, standard library only), and referrals with
// a test-mode ledger bonus. All migrations are additive.
//
// Push delivery model: every notification (notify in app.go, notifyTx in
// money.go) enqueues one push_queue row in the same transaction as the
// notification insert. A single-flight dispatcher claims pending rows
// atomically (pending -> sending), encrypts the payload per subscription,
// and POSTs to the push service. Dispatch is triggered after mutating API
// requests (apiGuard in hardening.go), directly from notify(), and once at
// startup so rows queued before a restart still go out. Transient failures
// are re-queued (attempts capped); subscriptions the push service reports
// gone (404/410) are deleted.
//
// SSRF guard: subscription endpoints are only accepted for known push
// service hosts (suffix allowlist, https only). PUSH_ALLOW_LOCAL_ENDPOINTS
// additionally allows http://127.0.0.1 / localhost endpoints for local
// testing. Endpoints are re-validated at send time and redirects are not
// followed, so a tampered DB row cannot turn the server into a proxy.
//
// Referrals: each user has an 8-char referral code. Signing up with a
// valid code creates a pending referral; when the referee completes their
// FIRST contract (completed, or resolved with a freelancer share > 0),
// both sides receive ₦500 of test money from external:test-funding via
// the ledger (kind referral_bonus), capped at 50 rewarded referrals per
// referrer. Payment is idempotent via a conditional status transition
// inside the contract-completion transaction.

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	referralBonusKobo = 500 * 100 // ₦500 to EACH side
	referralCap       = 50        // max rewarded referrals per referrer
	// A contract only qualifies for the referral bonus when at least
	// this much escrow was actually released to the freelancer
	// (₦1,000 = the total bonus paid out). Zero-release completions
	// (full refund / hourly ended unused) and tiny wash contracts
	// never qualify and do not burn the referee's first-contract slot.
	referralMinReleasedKobo = 1000 * 100
	pushMaxAttempts         = 5
	pushRecordSize          = 4096 // RFC 8188 record size (rs) for aes128gcm
	pushTTLSeconds          = 86400
	maxPushSubsPerUser      = 20
	defaultVAPIDSubject     = "mailto:sadiqahmadnasir7@gmail.com"
)

// pushHostSuffixes are the known Web Push service hosts. An endpoint host
// must equal a suffix or be a subdomain of it.
var pushHostSuffixes = []string{
	"fcm.googleapis.com",        // Chrome / FCM
	"push.services.mozilla.com", // Firefox (updates.push.services.mozilla.com)
	"web.push.apple.com",        // Safari / APNs web push
	"notify.windows.com",        // Edge / WNS (*.notify.windows.com)
}

// --- migrations (additive only) ---

func (s *Server) migrateGrowth() error {
	s.addColumn("users", "referral_code", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_referral_code ON users(referral_code) WHERE referral_code<>'';
CREATE TABLE IF NOT EXISTS app_settings(
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS push_subscriptions(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  endpoint TEXT NOT NULL UNIQUE,
  p256dh TEXT NOT NULL,
  auth TEXT NOT NULL,
  user_agent TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_push_subs_user ON push_subscriptions(user_id,id);
CREATE TABLE IF NOT EXISTS push_queue(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  notification_id INTEGER NOT NULL UNIQUE REFERENCES notifications(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  text TEXT NOT NULL,
  ref_id INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'pending',
  attempts INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  claimed_at TEXT NOT NULL DEFAULT '',
  sent_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_push_queue_status ON push_queue(status,id);
CREATE TABLE IF NOT EXISTS referrals(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  referrer_id INTEGER NOT NULL REFERENCES users(id),
  referee_id INTEGER NOT NULL UNIQUE REFERENCES users(id),
  code TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  contract_id INTEGER REFERENCES contracts(id),
  bonus_kobo INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  rewarded_at TEXT NOT NULL DEFAULT '',
  CHECK(referrer_id <> referee_id),
  CHECK(status IN ('pending','rewarded','capped'))
);
CREATE INDEX IF NOT EXISTS idx_referrals_referrer ON referrals(referrer_id,status,id);
`)
	if err != nil {
		return err
	}
	if err := s.backfillReferralCodes(); err != nil {
		return err
	}
	return s.loadVAPIDKeys()
}

func (s *Server) registerGrowthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/analytics", s.requireAuth(s.adminAnalytics))
	mux.HandleFunc("GET /api/push/vapid-public-key", s.requireAuth(s.pushVAPIDPublicKey))
	mux.HandleFunc("GET /api/push/subscriptions", s.requireAuth(s.listPushSubscriptions))
	mux.HandleFunc("POST /api/push/subscriptions", s.requireAuth(s.createPushSubscription))
	mux.HandleFunc("DELETE /api/push/subscriptions", s.requireAuth(s.deletePushSubscription))
	mux.HandleFunc("GET /api/me/referrals", s.requireAuth(s.myReferrals))
}

// --- referral codes ---

// Unambiguous alphabet: no 0/O, 1/I/L.
const referralCodeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func randomReferralCode() (string, error) {
	out := make([]byte, 8)
	buf := make([]byte, 16)
	filled := 0
	for filled < len(out) {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			// Rejection sampling: 248 = 31*8 is the largest multiple of
			// len(alphabet)=31 below 256, keeping every char equiprobable.
			if int(b) >= 248 {
				continue
			}
			out[filled] = referralCodeAlphabet[int(b)%len(referralCodeAlphabet)]
			filled++
			if filled == len(out) {
				break
			}
		}
	}
	return string(out), nil
}

// ensureReferralCode returns the user's referral code, generating and
// storing one if they do not have one yet (seed/demo/legacy users).
func (s *Server) ensureReferralCode(userID int64) (string, error) {
	for attempt := 0; attempt < 20; attempt++ {
		var code string
		if err := s.db.QueryRow(`SELECT referral_code FROM users WHERE id=?`, userID).Scan(&code); err != nil {
			return "", err
		}
		if code != "" {
			return code, nil
		}
		code, err := randomReferralCode()
		if err != nil {
			return "", err
		}
		res, err := s.db.Exec(`UPDATE users SET referral_code=? WHERE id=? AND referral_code=''`, code, userID)
		if err != nil {
			continue // unique-index collision with another code: retry
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return code, nil
		}
		// Someone else set it concurrently: loop and read theirs.
	}
	return "", errors.New("could not assign referral code")
}

func (s *Server) backfillReferralCodes() error {
	rows, err := s.db.Query(`SELECT id FROM users WHERE referral_code=''`)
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
		if _, err := s.ensureReferralCode(id); err != nil {
			return err
		}
	}
	return nil
}

// applyReferralCode records a pending referral for a just-created account.
// Invalid/unknown/banned-referrer codes are ignored: they never block
// signup. Called from signup in auth.go.
func (s *Server) applyReferralCode(newUserID int64, newUserName, rawCode string) {
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if code == "" {
		// Default referrer: founder/admin, so organic signups are
		// attributed to Lee. Self/banned/cap checks below still apply.
		var founderID int64
		if err := s.db.QueryRow(`SELECT id FROM users WHERE username=? AND is_banned=0 AND deactivated_at=''`, founderUsername).Scan(&founderID); err != nil || founderID == newUserID {
			return
		}
		c, err := s.ensureReferralCode(founderID)
		if err != nil {
			return
		}
		code = c
	}
	if len(code) != 8 {
		return
	}
	var referrerID int64
	var banned int
	if err := s.db.QueryRow(`SELECT id,is_banned FROM users WHERE referral_code=?`, code).
		Scan(&referrerID, &banned); err != nil {
		return
	}
	if banned == 1 || referrerID == newUserID {
		return
	}
	if !s.referralSignupAllowed(referrerID) {
		return // velocity cap (adminops.go); referrer flagged for review
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO referrals(referrer_id,referee_id,code) VALUES(?,?,?)`,
		referrerID, newUserID, code)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 1 {
		referralID, _ := res.LastInsertId()
		s.flagReferralIfShared(referralID, referrerID, newUserID)
		s.notify(referrerID, newUserID, "referral_signup",
			newUserName+" joined KudiCircle with your referral code. You both earn ₦500 when they complete their first contract.",
			referralID)
	}
}

// maybeRewardReferralTx creates pending Kudi Credit rewards when a
// contract completes: scaled first-contract reward (7-day cooling) plus
// 5%-of-commission lifetime share for 12 months. Credit is released by
// processReferralRewards (referral_plan.go), never as withdrawable wallet.
func maybeRewardReferralTx(tx *sql.Tx, contractID, clientID, freelancerID int64) error {
	var status string
	var released, amount int64
	if err := tx.QueryRow(`SELECT status,COALESCE(released_kobo,0),amount_kobo FROM contracts WHERE id=?`, contractID).
		Scan(&status, &released, &amount); err != nil {
		return err
	}
	if (status != "completed" && status != "resolved") || released < referralMinReleasedKobo {
		return nil
	}
	parties := []int64{clientID}
	if freelancerID != clientID {
		parties = append(parties, freelancerID)
	}
	commission := amount - released
	if commission < 0 {
		commission = 0
	}
	for _, refereeID := range parties {
		other := clientID
		if refereeID == clientID {
			other = freelancerID
		}
		var referrerID int64
		err := tx.QueryRow(`SELECT referrer_id FROM referrals WHERE referee_id=?`, refereeID).Scan(&referrerID)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if referrerID == other {
			// Fake-contract guard: no reward when counterparty is referrer.
			_, _ = tx.Exec(`UPDATE referrals SET flagged=1,flag_reason='first contract counterparty is referrer' WHERE referee_id=?`, refereeID)
			continue
		}
		var qualifying int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM contracts
			WHERE (client_id=? OR freelancer_id=?)
			  AND status IN ('completed','resolved')
			  AND COALESCE(released_kobo,0)>=?`,
			refereeID, refereeID, referralMinReleasedKobo).Scan(&qualifying); err != nil {
			return err
		}
		if qualifying == 1 {
			reward := int64(referralBonusKobo)
			if amount < 20000*100 {
				reward = amount / 10
				if reward < 100*100 {
					reward = 100 * 100
				}
				if reward > referralBonusKobo {
					reward = referralBonusKobo
				}
			}
			rewardID, err := createReferralRewardTx(tx, refereeID, "first_contract",
				fmt.Sprintf("contract:%d:referee:%d:first", contractID, refereeID),
				reward, reward, commission, 7)
			if err != nil {
				return err
			}
			if rewardID > 0 {
				_, _ = tx.Exec(`UPDATE referrals SET contract_id=?,first_contract_reward_id=? WHERE referee_id=?`,
					contractID, rewardID, refereeID)
			}
			if err := recordAffiliateCommissionTx(tx, refereeID, "contract", "referral_first_contract",
				commission, fmt.Sprintf("contract:%d:referee:%d", contractID, refereeID)); err != nil {
				return err
			}
		}
		// Lifetime commission share: 5% of commission, 12 months.
		var referralCreated string
		_ = tx.QueryRow(`SELECT created_at FROM referrals WHERE referee_id=?`, refereeID).Scan(&referralCreated)
		if t, e := time.Parse("2006-01-02 15:04:05", referralCreated); e == nil && time.Since(t) <= 365*24*time.Hour && commission > 0 {
			if _, err := createReferralRewardTx(tx, refereeID, "commission_share",
				fmt.Sprintf("contract:%d:referee:%d:commission", contractID, refereeID),
				commission*5/100, 0, commission, 30); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) myReferrals(w http.ResponseWriter, r *http.Request, user *User) {
	s.processReferralRewards()
	code, err := s.ensureReferralCode(user.ID)
	if err != nil {
		fail(w, 500, "could not load your referral code")
		return
	}
	counts := map[string]int64{"pending": 0, "rewarded": 0, "capped": 0, "total": 0}
	if rows, err := s.db.Query(`SELECT status,COUNT(*) FROM referrals WHERE referrer_id=? GROUP BY status`, user.ID); err == nil {
		for rows.Next() {
			var status string
			var n int64
			if rows.Scan(&status, &n) == nil {
				counts[status] = n
				counts["total"] += n
			}
		}
		rows.Close()
	}
	var earned int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(bonus_kobo),0) FROM referrals
		WHERE referrer_id=? AND status='rewarded'`, user.ID).Scan(&earned)
	type referralView struct {
		Name       string `json:"name"`
		Username   string `json:"username"`
		Status     string `json:"status"`
		CreatedAt  string `json:"createdAt"`
		RewardedAt string `json:"rewardedAt"`
	}
	list := []referralView{}
	if rows, err := s.db.Query(`SELECT u.name,u.username,r.status,r.created_at,r.rewarded_at
		FROM referrals r JOIN users u ON u.id=r.referee_id
		WHERE r.referrer_id=? ORDER BY r.id DESC LIMIT 200`, user.ID); err == nil {
		for rows.Next() {
			var v referralView
			if rows.Scan(&v.Name, &v.Username, &v.Status, &v.CreatedAt, &v.RewardedAt) == nil {
				list = append(list, v)
			}
		}
		rows.Close()
	}
	// Full-plan extension: credit, tier, leaderboard, rewards, products.
	var creditAvailable, creditPending, creditExpired int64
	_ = s.db.QueryRow(`SELECT
		COALESCE(SUM(CASE WHEN status='available' AND remaining_kobo>0 THEN remaining_kobo ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='pending' THEN remaining_kobo ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='expired' THEN amount_kobo ELSE 0 END),0)
		FROM kudi_credit_lots WHERE user_id=?`, user.ID).Scan(&creditAvailable, &creditPending, &creditExpired)
	lots := []map[string]any{}
	if rows, err := s.db.Query(`SELECT amount_kobo,remaining_kobo,status,source,available_at,expires_at
		FROM kudi_credit_lots WHERE user_id=? ORDER BY id DESC LIMIT 50`, user.ID); err == nil {
		for rows.Next() {
			var amt, rem int64
			var st, src, avail, exp string
			if rows.Scan(&amt, &rem, &st, &src, &avail, &exp) == nil {
				lots = append(lots, map[string]any{"amountKobo": amt, "remainingKobo": rem,
					"status": st, "source": src, "availableAt": avail, "expiresAt": exp})
			}
		}
		rows.Close()
	}
	rewards := []map[string]any{}
	if rows, err := s.db.Query(`SELECT trigger_kind,status,referrer_credit_kobo,referee_credit_kobo,release_at,hold_reason,created_at
		FROM referral_rewards WHERE referrer_id=? OR referee_id=? ORDER BY id DESC LIMIT 50`, user.ID, user.ID); err == nil {
		for rows.Next() {
			var trig, st, rel, hold, created string
			var rc, ec int64
			if rows.Scan(&trig, &st, &rc, &ec, &rel, &hold, &created) == nil {
				rewards = append(rewards, map[string]any{"trigger": trig, "status": st,
					"referrerCreditKobo": rc, "refereeCreditKobo": ec, "releaseAt": rel,
					"holdReason": hold, "createdAt": created})
			}
		}
		rows.Close()
	}
	leaderboard := []map[string]any{}
	if rows, err := s.db.Query(`SELECT u.name,u.username,COUNT(DISTINCT rr.referee_id) AS rewarded,
		COALESCE(SUM(rr.referrer_credit_kobo),0)
		FROM referral_rewards rr JOIN users u ON u.id=rr.referrer_id
		WHERE rr.status IN ('pending','held','available') AND COALESCE(u.is_test,0)=0 AND u.is_banned=0
		GROUP BY rr.referrer_id ORDER BY rewarded DESC,rr.id LIMIT 10`); err == nil {
		for rows.Next() {
			var name, username string
			var rewarded, earnedCredit int64
			if rows.Scan(&name, &username, &rewarded, &earnedCredit) == nil {
				leaderboard = append(leaderboard, map[string]any{"name": name, "username": username,
					"rewarded": rewarded, "earnedKobo": earnedCredit})
			}
		}
		rows.Close()
	}
	products := []map[string]any{}
	for _, key := range []string{"identity_verification", "business_verification", "plus", "pro"} {
		p := referralProducts[key]
		products = append(products, map[string]any{"key": p.Key, "name": p.Name,
			"listKobo": p.ListKobo, "refereeDiscountKobo": p.RefereeDiscount,
			"referrerCreditKobo": p.ReferrerCredit})
	}
	var subPlan, subStatus, subEnd string
	_ = s.db.QueryRow(`SELECT plan,status,current_period_end FROM user_subscriptions WHERE user_id=?`, user.ID).
		Scan(&subPlan, &subStatus, &subEnd)
	var identityVerified, businessVerified int
	_ = s.db.QueryRow(`SELECT COALESCE((SELECT identity_verified FROM freelancer_profiles WHERE user_id=?),0),
		COALESCE(business_verified,0) FROM users WHERE id=?`, user.ID, user.ID).
		Scan(&identityVerified, &businessVerified)
	protectDeals := []map[string]any{}
	if rows, err := s.db.Query(`SELECT pd.id,pd.amount_kobo,pd.fee_kobo,pd.status,pd.description,pd.created_at,
		cu.username,pu.username FROM protect_deals pd
		JOIN users cu ON cu.id=pd.creator_id JOIN users pu ON pu.id=pd.counterparty_id
		WHERE pd.creator_id=? OR pd.counterparty_id=? ORDER BY pd.id DESC LIMIT 20`, user.ID, user.ID); err == nil {
		for rows.Next() {
			var id, amt, fee int64
			var st, desc, created, creator, counterparty string
			if rows.Scan(&id, &amt, &fee, &st, &desc, &created, &creator, &counterparty) == nil {
				protectDeals = append(protectDeals, map[string]any{"id": id, "amountKobo": amt,
					"feeKobo": fee, "status": st, "description": desc, "createdAt": created,
					"creator": creator, "counterparty": counterparty})
			}
		}
		rows.Close()
	}
	rewardedCount := int(counts["rewarded"])
	var distinctRewarded int
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT referee_id) FROM referral_rewards
		WHERE referrer_id=? AND status IN ('pending','held','available')`, user.ID).Scan(&distinctRewarded)
	if distinctRewarded > rewardedCount {
		rewardedCount = distinctRewarded
	}
	tierName, tierBonusBps, tierNext := referralTier(rewardedCount)
	writeJSON(w, 200, map[string]any{
		"code": code, "link": "/?ref=" + code, "qrUrl": "/api/me/referrals/qr.svg", "profileLink": "/share/profile/" + user.Username, "profileQrUrl": "/api/me/referrals/qr.svg?kind=profile",
		"bonusKobo": referralBonusKobo, "cap": referralCap,
		"counts": counts, "earnedKobo": earned, "referrals": list,
		"credit": map[string]any{"availableKobo": creditAvailable, "pendingKobo": creditPending,
			"expiredKobo": creditExpired, "lots": lots, "expiryDays": creditExpiryDays,
			"nonWithdrawable": true},
		"tier": map[string]any{"name": tierName, "rewarded": rewardedCount,
			"nextAt": tierNext, "bonusBps": tierBonusBps},
		"leaderboard": leaderboard, "rewards": rewards, "products": products,
		"subscription": map[string]any{"plan": subPlan, "status": subStatus, "currentPeriodEnd": subEnd},
		"verification": map[string]any{"identityVerified": identityVerified == 1, "businessVerified": businessVerified == 1},
		"protectDeals": protectDeals, "testMode": true,
	})
}

// --- admin analytics ---

func (s *Server) adminAnalytics(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	scalar := func(query string, args ...any) int64 {
		var n int64
		_ = s.db.QueryRow(query, args...).Scan(&n)
		return n
	}
	disputesOpen := scalar(`SELECT COUNT(*) FROM contracts WHERE status='disputed'`)
	cashoutsPending := scalar(`SELECT COUNT(*) FROM cashout_requests WHERE status='pending'`)
	passwordResets := scalar(`SELECT COUNT(*) FROM auth_tokens
		WHERE kind='reset' AND used_at='' AND expires_at > datetime('now')`)
	totals := map[string]int64{
		"users":               scalar(`SELECT COUNT(*) FROM users`),
		"freelancers":         scalar(`SELECT COUNT(*) FROM freelancer_profiles`),
		"services":            scalar(`SELECT COUNT(*) FROM services`),
		"jobs":                scalar(`SELECT COUNT(*) FROM jobs`),
		"disputesOpen":        disputesOpen,
		"cashoutsPending":     cashoutsPending,
		"platformBalanceKobo": s.balance(acctPlatform),
		"escrowKobo":          s.balance(acctEscrow),
		"paidOutKobo":         s.balance(acctPaidOut),
		"gmvKobo":             scalar(`SELECT COALESCE(SUM(amount_kobo),0) FROM contracts WHERE status IN ('in_progress','delivered','completed','disputed','resolved')`),
		"completedGmvKobo":    scalar(`SELECT COALESCE(SUM(amount_kobo),0) FROM contracts WHERE status IN ('completed','resolved')`),
		"referrals":           scalar(`SELECT COUNT(*) FROM referrals`),
		"referralBonusesKobo": scalar(`SELECT COALESCE(SUM(amount_kobo),0) FROM kudi_credit_lots WHERE status IN ('available','spent') AND amount_kobo>0`),
		"pushSubscriptions":   scalar(`SELECT COUNT(*) FROM push_subscriptions`),
	}
	contractsByState := map[string]int64{
		"pending_acceptance": 0, "in_progress": 0, "delivered": 0,
		"completed": 0, "disputed": 0, "resolved": 0, "cancelled": 0,
	}
	if rows, err := s.db.Query(`SELECT status,COUNT(*) FROM contracts GROUP BY status`); err == nil {
		for rows.Next() {
			var status string
			var n int64
			if rows.Scan(&status, &n) == nil {
				contractsByState[status] = n
			}
		}
		rows.Close()
	}
	// Fee totals: same definition as adminPlatformWallet (fees that
	// actually landed in the platform account), all time.
	feeTotals := map[string]int64{}
	if rows, err := s.db.Query(`SELECT t.kind,COALESCE(SUM(t.fee_kobo),0) FROM ledger_transactions t
		WHERE t.fee_kobo>0 AND EXISTS(SELECT 1 FROM ledger_entries e
			WHERE e.tx_id=t.id AND e.account_id=? AND e.amount_kobo>0)
		GROUP BY t.kind`, acctPlatform); err == nil {
		for rows.Next() {
			var kind string
			var total int64
			if rows.Scan(&kind, &total) == nil {
				feeTotals[kind] = total
			}
		}
		rows.Close()
	}
	// 30-day series (UTC dates, matching SQLite datetime('now')), zero-filled.
	type dayPoint struct {
		Date      string `json:"date"`
		Signups   int64  `json:"signups"`
		Contracts int64  `json:"contracts"`
	}
	signupsByDay := map[string]int64{}
	if rows, err := s.db.Query(`SELECT date(created_at),COUNT(*) FROM users
		WHERE date(created_at) >= date('now','-29 days') GROUP BY date(created_at)`); err == nil {
		for rows.Next() {
			var day string
			var n int64
			if rows.Scan(&day, &n) == nil {
				signupsByDay[day] = n
			}
		}
		rows.Close()
	}
	contractsByDay := map[string]int64{}
	if rows, err := s.db.Query(`SELECT date(created_at),COUNT(*) FROM contracts
		WHERE date(created_at) >= date('now','-29 days') GROUP BY date(created_at)`); err == nil {
		for rows.Next() {
			var day string
			var n int64
			if rows.Scan(&day, &n) == nil {
				contractsByDay[day] = n
			}
		}
		rows.Close()
	}
	series := make([]dayPoint, 0, 30)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	for i := 29; i >= 0; i-- {
		day := today.AddDate(0, 0, -i).Format("2006-01-02")
		series = append(series, dayPoint{Date: day, Signups: signupsByDay[day], Contracts: contractsByDay[day]})
	}
	type recentSignup struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Username  string `json:"username"`
		Email     string `json:"email"`
		CreatedAt string `json:"createdAt"`
		IsAdmin   bool   `json:"isAdmin"`
		IsBanned  bool   `json:"isBanned"`
	}
	recent := []recentSignup{}
	if rows, err := s.db.Query(`SELECT id,name,username,email,created_at,is_admin,is_banned
		FROM users ORDER BY id DESC LIMIT 10`); err == nil {
		for rows.Next() {
			var v recentSignup
			var admin, banned int
			if rows.Scan(&v.ID, &v.Name, &v.Username, &v.Email, &v.CreatedAt, &admin, &banned) == nil {
				v.IsAdmin, v.IsBanned = admin == 1, banned == 1
				recent = append(recent, v)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{
		"totals":           totals,
		"contractsByState": contractsByState,
		"feeTotalsKobo":    feeTotals,
		"series":           series,
		"recentSignups":    recent,
		"queues": map[string]int64{
			"disputes": disputesOpen, "cashouts": cashoutsPending, "passwordResets": passwordResets,
		},
	})
}

// --- VAPID keys (RFC 8292) ---

func decodeBase64URL(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty base64url value")
	}
	if b, err := base64.RawURLEncoding.DecodeString(raw); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(raw)
}

func encodeBase64URL(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// parseVAPIDKeys validates base64url raw keys: public = 65-byte
// uncompressed P-256 point, private = 32-byte scalar, and they must match.
func parseVAPIDKeys(publicB64, privateB64 string) ([]byte, *ecdsa.PrivateKey, error) {
	public, err := decodeBase64URL(publicB64)
	if err != nil {
		return nil, nil, fmt.Errorf("VAPID public key is not valid base64url: %w", err)
	}
	if len(public) != 65 || public[0] != 0x04 {
		return nil, nil, errors.New("VAPID public key must be a 65-byte uncompressed P-256 point")
	}
	if _, err := ecdh.P256().NewPublicKey(public); err != nil {
		return nil, nil, errors.New("VAPID public key point is not on the P-256 curve")
	}
	scalar, err := decodeBase64URL(privateB64)
	if err != nil {
		return nil, nil, fmt.Errorf("VAPID private key is not valid base64url: %w", err)
	}
	if len(scalar) != 32 {
		return nil, nil, errors.New("VAPID private key must be a 32-byte scalar")
	}
	d := new(big.Int).SetBytes(scalar)
	if d.Sign() <= 0 || d.Cmp(elliptic.P256().Params().N) >= 0 {
		return nil, nil, errors.New("VAPID private key scalar is out of range")
	}
	x, y := elliptic.P256().ScalarBaseMult(scalar)
	derived := elliptic.Marshal(elliptic.P256(), x, y)
	if !bytes.Equal(derived, public) {
		return nil, nil, errors.New("VAPID public and private keys do not match")
	}
	priv := &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y},
		D:         d,
	}
	return public, priv, nil
}

func (s *Server) appSetting(key string) string {
	var v string
	_ = s.db.QueryRow(`SELECT value FROM app_settings WHERE key=?`, key).Scan(&v)
	return v
}

func (s *Server) setAppSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO app_settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// loadVAPIDKeys resolves the VAPID keypair: env wins, then app_settings,
// otherwise generate a fresh P-256 pair and persist it. The private key
// is never logged.
func (s *Server) loadVAPIDKeys() error {
	s.vapidSubject = strings.TrimSpace(os.Getenv("VAPID_SUBJECT"))
	if s.vapidSubject == "" {
		s.vapidSubject = defaultVAPIDSubject
	}
	if !strings.HasPrefix(s.vapidSubject, "mailto:") && !strings.HasPrefix(s.vapidSubject, "https://") {
		return errors.New("VAPID_SUBJECT must be a mailto: or https: URL")
	}
	envPublic := strings.TrimSpace(os.Getenv("VAPID_PUBLIC_KEY"))
	envPrivate := strings.TrimSpace(os.Getenv("VAPID_PRIVATE_KEY"))
	if (envPublic == "") != (envPrivate == "") {
		return errors.New("VAPID_PUBLIC_KEY and VAPID_PRIVATE_KEY must be set together")
	}
	if envPublic != "" {
		public, priv, err := parseVAPIDKeys(envPublic, envPrivate)
		if err != nil {
			return err
		}
		s.vapidPublic, s.vapidPrivate = public, priv
		return nil
	}
	storedPublic, storedPrivate := s.appSetting("vapid_public_key"), s.appSetting("vapid_private_key")
	if storedPublic != "" && storedPrivate != "" {
		if public, priv, err := parseVAPIDKeys(storedPublic, storedPrivate); err == nil {
			s.vapidPublic, s.vapidPrivate = public, priv
			return nil
		}
		log.Printf("push: stored VAPID keys are invalid, generating a new pair (existing subscriptions will need to re-subscribe)")
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	public := elliptic.Marshal(elliptic.P256(), priv.PublicKey.X, priv.PublicKey.Y)
	scalar := make([]byte, 32)
	priv.D.FillBytes(scalar)
	if err := s.setAppSetting("vapid_public_key", encodeBase64URL(public)); err != nil {
		return err
	}
	if err := s.setAppSetting("vapid_private_key", encodeBase64URL(scalar)); err != nil {
		return err
	}
	s.vapidPublic, s.vapidPrivate = public, priv
	return nil
}

// vapidAuthorization builds the RFC 8292 Authorization header value for a
// push endpoint: an ES256 JWT (aud = endpoint origin, exp <= 24h, sub)
// plus the raw public key.
func (s *Server) vapidAuthorization(endpoint *url.URL) (string, error) {
	if s.vapidPrivate == nil || len(s.vapidPublic) == 0 {
		return "", errors.New("VAPID keys not loaded")
	}
	header, _ := json.Marshal(map[string]string{"typ": "JWT", "alg": "ES256"})
	claims, _ := json.Marshal(map[string]any{
		"aud": endpoint.Scheme + "://" + endpoint.Host,
		"exp": time.Now().Add(12 * time.Hour).Unix(),
		"sub": s.vapidSubject,
	})
	signingInput := encodeBase64URL(header) + "." + encodeBase64URL(claims)
	digest := sha256.Sum256([]byte(signingInput))
	r, sigS, err := ecdsa.Sign(rand.Reader, s.vapidPrivate, digest[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	sigS.FillBytes(signature[32:])
	jwt := signingInput + "." + encodeBase64URL(signature)
	return "vapid t=" + jwt + ", k=" + encodeBase64URL(s.vapidPublic), nil
}

// --- RFC 8291 aes128gcm payload encryption ---

func hmacSHA256(key []byte, parts ...[]byte) []byte {
	mac := hmac.New(sha256.New, key)
	for _, p := range parts {
		mac.Write(p)
	}
	return mac.Sum(nil)
}

// encryptWebPush encrypts plaintext for a subscription (uaPublic =
// p256dh 65-byte point, authSecret = 16-byte auth secret) exactly as
// RFC 8291 / RFC 8188 aes128gcm: ephemeral P-256 ECDH, HKDF-HMAC-SHA256
// key derivation, header salt||rs||idlen||keyid, single record of
// plaintext||0x02 sealed with AES-128-GCM.
func encryptWebPush(uaPublic, authSecret, plaintext []byte) ([]byte, error) {
	if len(plaintext) > pushRecordSize-16-1 {
		return nil, errors.New("push payload too large for one record")
	}
	curve := ecdh.P256()
	uaKey, err := curve.NewPublicKey(uaPublic)
	if err != nil {
		return nil, fmt.Errorf("invalid subscription public key: %w", err)
	}
	ephemeral, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	asPublic := ephemeral.PublicKey().Bytes() // 65-byte uncompressed point
	sharedSecret, err := ephemeral.ECDH(uaKey)
	if err != nil {
		return nil, err
	}
	// RFC 8291 §3.3: IKM via HKDF with auth secret as salt.
	prkKey := hmacSHA256(authSecret, sharedSecret)
	keyInfo := append([]byte("WebPush: info\x00"), uaPublic...)
	keyInfo = append(keyInfo, asPublic...)
	ikm := hmacSHA256(prkKey, keyInfo, []byte{0x01})
	// RFC 8188 §2.2: CEK and nonce from IKM with a random salt.
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	prk := hmacSHA256(salt, ikm)
	cek := hmacSHA256(prk, []byte("Content-Encoding: aes128gcm\x00"), []byte{0x01})[:16]
	nonce := hmacSHA256(prk, []byte("Content-Encoding: nonce\x00"), []byte{0x01})[:12]
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	record := append(append([]byte{}, plaintext...), 0x02) // final-record delimiter
	ciphertext := gcm.Seal(nil, nonce, record, nil)
	out := make([]byte, 0, 16+4+1+len(asPublic)+len(ciphertext))
	out = append(out, salt...)
	var rs [4]byte
	binary.BigEndian.PutUint32(rs[:], pushRecordSize)
	out = append(out, rs[:]...)
	out = append(out, byte(len(asPublic)))
	out = append(out, asPublic...)
	out = append(out, ciphertext...)
	return out, nil
}

// --- push subscription endpoints ---

func validatePushEndpoint(raw string, allowLocal bool) (*url.URL, error) {
	if len(raw) == 0 || len(raw) > 2048 {
		return nil, errors.New("invalid endpoint")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("invalid endpoint")
	}
	host := strings.ToLower(u.Hostname())
	if allowLocal && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, errors.New("invalid endpoint scheme")
		}
		return u, nil
	}
	if u.Scheme != "https" {
		return nil, errors.New("endpoint must be https")
	}
	if port := u.Port(); port != "" && port != "443" {
		return nil, errors.New("invalid endpoint port")
	}
	for _, suffix := range pushHostSuffixes {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return u, nil
		}
	}
	return nil, errors.New("endpoint host is not a known push service")
}

func (s *Server) pushVAPIDPublicKey(w http.ResponseWriter, r *http.Request, user *User) {
	if len(s.vapidPublic) == 0 {
		fail(w, 500, "push is not configured")
		return
	}
	writeJSON(w, 200, map[string]string{"publicKey": encodeBase64URL(s.vapidPublic)})
}

func (s *Server) listPushSubscriptions(w http.ResponseWriter, r *http.Request, user *User) {
	type subView struct {
		ID        int64  `json:"id"`
		CreatedAt string `json:"createdAt"`
	}
	list := []subView{}
	if rows, err := s.db.Query(`SELECT id,created_at FROM push_subscriptions
		WHERE user_id=? ORDER BY id`, user.ID); err == nil {
		for rows.Next() {
			var v subView
			if rows.Scan(&v.ID, &v.CreatedAt) == nil {
				list = append(list, v)
			}
		}
		rows.Close()
	}
	// Count + ids only: never return endpoints (they are bearer-like
	// capability URLs) or subscription keys.
	writeJSON(w, 200, map[string]any{"count": len(list), "endpoints": list})
}

func (s *Server) createPushSubscription(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("push-sub:%d", user.ID), 60, time.Hour) {
		fail(w, 429, "too many requests, slow down")
		return
	}
	var in struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if _, err := validatePushEndpoint(in.Endpoint, s.pushAllowLocal); err != nil {
		fail(w, 400, "invalid push endpoint")
		return
	}
	p256dh, err := decodeBase64URL(in.Keys.P256dh)
	if err != nil || len(p256dh) != 65 || p256dh[0] != 0x04 {
		fail(w, 400, "invalid p256dh key")
		return
	}
	if _, err := ecdh.P256().NewPublicKey(p256dh); err != nil {
		fail(w, 400, "invalid p256dh key")
		return
	}
	auth, err := decodeBase64URL(in.Keys.Auth)
	if err != nil || len(auth) != 16 {
		fail(w, 400, "invalid auth secret")
		return
	}
	ua := r.UserAgent()
	if len(ua) > 256 {
		ua = ua[:256]
	}
	// Upsert by endpoint: a browser endpoint belongs to whoever most
	// recently subscribed with it (shared-device account switch).
	_, err = s.db.Exec(`INSERT INTO push_subscriptions(user_id,endpoint,p256dh,auth,user_agent)
		VALUES(?,?,?,?,?)
		ON CONFLICT(endpoint) DO UPDATE SET user_id=excluded.user_id,p256dh=excluded.p256dh,
			auth=excluded.auth,user_agent=excluded.user_agent,updated_at=datetime('now')`,
		user.ID, in.Endpoint, encodeBase64URL(p256dh), encodeBase64URL(auth), ua)
	if err != nil {
		fail(w, 500, "could not save subscription")
		return
	}
	// LastInsertId is unreliable on the ON CONFLICT update path; look it up.
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM push_subscriptions WHERE endpoint=?`, in.Endpoint).Scan(&id)
	// Prune to the newest maxPushSubsPerUser subscriptions per user.
	_, _ = s.db.Exec(`DELETE FROM push_subscriptions WHERE user_id=? AND id NOT IN
		(SELECT id FROM push_subscriptions WHERE user_id=? ORDER BY id DESC LIMIT ?)`,
		user.ID, user.ID, maxPushSubsPerUser)
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM push_subscriptions WHERE user_id=?`, user.ID).Scan(&count)
	writeJSON(w, 201, map[string]any{"ok": true, "id": id, "count": count})
}

func (s *Server) deletePushSubscription(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("push-sub:%d", user.ID), 60, time.Hour) {
		fail(w, 429, "too many requests, slow down")
		return
	}
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := readJSON(r, &in); err != nil || in.Endpoint == "" {
		fail(w, 400, "invalid request")
		return
	}
	res, err := s.db.Exec(`DELETE FROM push_subscriptions WHERE endpoint=? AND user_id=?`, in.Endpoint, user.ID)
	if err != nil {
		fail(w, 500, "could not delete subscription")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "subscription not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- push queue + dispatcher ---

// enqueuePushTx queues a push for a notification inside the caller's tx,
// so the queue row commits or rolls back with the notification itself.
func enqueuePushTx(tx *sql.Tx, notificationID, userID int64, kind, text string, refID int64) {
	_, _ = tx.Exec(`INSERT OR IGNORE INTO push_queue(notification_id,user_id,kind,text,ref_id)
		VALUES(?,?,?,?,?)`, notificationID, userID, kind, text, refID)
}

type pushJob struct {
	id             int64
	notificationID int64
	userID         int64
	kind           string
	text           string
	refID          int64
	attempts       int
}

// dispatchPushQueue is single-flight: concurrent callers mark the queue
// dirty and the running dispatcher loops once more. Safe to call from
// any goroutine, any time.
func (s *Server) dispatchPushQueue() {
	s.pushMu.Lock()
	if s.pushDispatching {
		s.pushDispatchAgain = true
		s.pushMu.Unlock()
		return
	}
	s.pushDispatching = true
	s.pushMu.Unlock()
	for {
		s.processPushBatch()
		s.pushMu.Lock()
		if s.pushDispatchAgain {
			s.pushDispatchAgain = false
			s.pushMu.Unlock()
			continue
		}
		s.pushDispatching = false
		s.pushMu.Unlock()
		return
	}
}

// processPushBatch claims and sends one snapshot batch of pending rows.
// Each row is attempted at most once per batch; transient failures go
// back to pending for a later dispatch (with a timed retry scheduled).
func (s *Server) processPushBatch() {
	// Reclaim rows stuck in 'sending' (crash mid-dispatch).
	_, _ = s.db.Exec(`UPDATE push_queue SET status='pending'
		WHERE status='sending' AND claimed_at<>'' AND claimed_at < datetime('now','-10 minutes')`)
	rows, err := s.db.Query(`SELECT id FROM push_queue
		WHERE status='pending' AND attempts<? ORDER BY id LIMIT 100`, pushMaxAttempts)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	retryLater := false
	for _, id := range ids {
		// Atomic claim: only one dispatcher wins each row.
		res, err := s.db.Exec(`UPDATE push_queue SET status='sending',attempts=attempts+1,
			claimed_at=datetime('now') WHERE id=? AND status='pending'`, id)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n != 1 {
			continue
		}
		var job pushJob
		if err := s.db.QueryRow(`SELECT id,notification_id,user_id,kind,text,ref_id,attempts
			FROM push_queue WHERE id=?`, id).
			Scan(&job.id, &job.notificationID, &job.userID, &job.kind, &job.text, &job.refID, &job.attempts); err != nil {
			continue
		}
		if s.deliverPush(job) {
			retryLater = true
		}
	}
	if retryLater {
		time.AfterFunc(time.Minute, s.dispatchPushQueue)
	}
}

// deliverPush sends one claimed job to all of the user's subscriptions.
// Returns true if the job was re-queued for a later retry.
func (s *Server) deliverPush(job pushJob) bool {
	finish := func(status string) bool {
		if status == "sent" {
			_, _ = s.db.Exec(`UPDATE push_queue SET status='sent',sent_at=datetime('now') WHERE id=?`, job.id)
		} else {
			_, _ = s.db.Exec(`UPDATE push_queue SET status=? WHERE id=?`, status, job.id)
		}
		return status == "pending"
	}
	var banned int
	if err := s.db.QueryRow(`SELECT is_banned FROM users WHERE id=?`, job.userID).Scan(&banned); err != nil || banned == 1 {
		return finish("sent") // drop: recipient gone or banned
	}
	// Blocked pairs: a push queued before the block must not deliver
	// after it (security kinds excepted).
	if notificationCategory(job.kind) != "security" {
		var actorID int64
		if err := s.db.QueryRow(`SELECT actor_id FROM notifications WHERE id=?`,
			job.notificationID).Scan(&actorID); err == nil && actorID != 0 &&
			s.eitherBlocked(job.userID, actorID) {
			return finish("sent")
		}
	}
	// Item 9: per-category push prefs + quiet hours, checked at
	// delivery so changing a preference also silences queued pushes.
	// Security kinds always pass (shouldNotify). Dropped, not deferred:
	// no overnight burst when quiet hours end; in-app row remains.
	if !s.shouldNotify(job.userID, job.kind, "push", time.Now()) {
		return finish("sent")
	}
	type subscription struct {
		id       int64
		endpoint string
		p256dh   string
		auth     string
	}
	var subs []subscription
	if rows, err := s.db.Query(`SELECT id,endpoint,p256dh,auth FROM push_subscriptions WHERE user_id=?`,
		job.userID); err == nil {
		for rows.Next() {
			var sub subscription
			if rows.Scan(&sub.id, &sub.endpoint, &sub.p256dh, &sub.auth) == nil {
				subs = append(subs, sub)
			}
		}
		rows.Close()
	}
	if len(subs) == 0 {
		return finish("sent") // nothing subscribed; in-app notification stands
	}
	body := job.text
	if len(body) > 1000 {
		body = body[:1000]
		for len(body) > 0 && !utf8.ValidString(body) {
			body = body[:len(body)-1]
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"title": "KudiCircle", "body": body, "url": "/",
		"kind": job.kind, "refId": job.refID, "notificationId": job.notificationID,
	})
	delivered, transient := false, false
	for _, sub := range subs {
		outcome := s.sendPush(sub.endpoint, sub.p256dh, sub.auth, payload)
		switch outcome {
		case pushDelivered:
			delivered = true
		case pushGone:
			_, _ = s.db.Exec(`DELETE FROM push_subscriptions WHERE id=?`, sub.id)
		case pushTransient:
			transient = true
		case pushPermanent:
			// Bad endpoint/keys for this subscription; drop it so it
			// cannot poison every future notification.
			_, _ = s.db.Exec(`DELETE FROM push_subscriptions WHERE id=?`, sub.id)
		}
	}
	switch {
	case delivered:
		return finish("sent")
	case transient && job.attempts < pushMaxAttempts:
		return finish("pending")
	default:
		return finish("failed")
	}
}

type pushOutcome int

const (
	pushDelivered pushOutcome = iota
	pushGone                  // 404/410: subscription expired
	pushTransient             // network error, 429, 5xx: retry later
	pushPermanent             // invalid endpoint/keys or other 4xx
)

func (s *Server) sendPush(endpoint, p256dhB64, authB64 string, payload []byte) pushOutcome {
	u, err := validatePushEndpoint(endpoint, s.pushAllowLocal)
	if err != nil {
		return pushPermanent
	}
	uaPublic, err := decodeBase64URL(p256dhB64)
	if err != nil || len(uaPublic) != 65 {
		return pushPermanent
	}
	authSecret, err := decodeBase64URL(authB64)
	if err != nil || len(authSecret) != 16 {
		return pushPermanent
	}
	encrypted, err := encryptWebPush(uaPublic, authSecret, payload)
	if err != nil {
		return pushPermanent
	}
	authorization, err := s.vapidAuthorization(u)
	if err != nil {
		return pushTransient
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encrypted))
	if err != nil {
		return pushPermanent
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", fmt.Sprint(pushTTLSeconds))
	req.Header.Set("Urgency", "normal")
	client := s.pushHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if client.CheckRedirect == nil {
		clone := *client
		clone.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // never follow push-service redirects
		}
		client = &clone
	}
	resp, err := client.Do(req)
	if err != nil {
		return pushTransient
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return pushDelivered
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return pushGone
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return pushTransient
	default:
		return pushPermanent
	}
}
