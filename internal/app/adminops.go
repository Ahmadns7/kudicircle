package app

// Items 13–16: money gates + referral-farming limits, admin cash-out
// queue polish, public fee transparency, and the extended admin
// dashboard. TEST-MODE money only — nothing here touches a real payment
// gateway, card, or bank account. All migrations are additive.
//
// 13 Gates (enforced in money.go / growth.go via the helpers below):
//   - Deposit velocity: ≤5 deposits/hour and ≤₦50,000/hour (on top of the
//     existing ₦100–₦100,000/day rule).
//   - Cash-out: verified email, account ≥24h old, one pending request at
//     a time, ≤3 requests/24h and ≤₦50,000/24h. Risk signals (shared
//     IP/device cluster, young account, first/large cash-out) are stored
//     on the request for the admin queue; they flag, they do not block.
//   - Referrals: ≤10 new referrals/referrer/24h; rewards capped at the
//     existing 50 lifetime plus ≤10/30d and ≤3/24h (over-cap rewards are
//     deferred pending, not lost); a farming cluster (≥3 referees sharing
//     an IP/device signal with the referrer) holds the reward for admin
//     review. A single shared IP/device only flags — shared households
//     and carrier NAT are normal, so it never blocks on its own.
//   - Duplicate-account signals: IP and device (User-Agent) are stored
//     only as SHA-256 hashes in account_signals, recorded at signup,
//     deposit and cash-out. Clusters of ≥3 other accounts on one signal
//     raise an abuse_flags row for admins.
// 14 Cash-out queue: filtered list (money.go adminCashouts), summary
//   totals + audit trail below; approve/reject writes admin_audit_log.
// 15 GET /api/public/fees — live fee settings + a worked example.
// 16 GET /api/admin/dashboard — queues, analytics, test-mode volume.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const (
	depositMaxPerHour     = 5
	depositMaxHourKobo    = 50_000 * 100
	cashoutMinAccountAgeH = 24
	cashoutMaxPerDay      = 3
	cashoutMaxDayKobo     = 50_000 * 100
	cashoutLargeKobo      = 20_000 * 100

	referralMaxNewPerDay      = 10
	referralMaxRewarded30d    = 10
	referralMaxRewardedPerDay = 3
	referralClusterHold       = 3 // referees sharing a signal with referrer
	signalClusterFlag         = 3 // other accounts sharing one signal
)

// --- migration (additive, idempotent) ---

func (s *Server) migrateAdminOps() error {
	s.addColumn("cashout_requests", "risk_flags", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("referrals", "flagged", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("referrals", "flag_reason", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("referrals", "flag_cleared_at", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS account_signals(
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK(kind IN ('ip','device')),
  value_hash TEXT NOT NULL,
  first_seen_at TEXT NOT NULL DEFAULT (datetime('now')),
  last_seen_at TEXT NOT NULL DEFAULT (datetime('now')),
  seen_count INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY(user_id,kind,value_hash)
);
CREATE INDEX IF NOT EXISTS idx_account_signals_value ON account_signals(kind,value_hash,user_id);
CREATE TABLE IF NOT EXISTS abuse_flags(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  reason TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open' CHECK(status IN ('open','reviewed','dismissed')),
  reviewed_by INTEGER NOT NULL DEFAULT 0,
  review_note TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  reviewed_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_abuse_flags_status ON abuse_flags(status,id DESC);
CREATE INDEX IF NOT EXISTS idx_abuse_flags_user ON abuse_flags(user_id,status,reason);
CREATE TABLE IF NOT EXISTS admin_audit_log(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  admin_id INTEGER NOT NULL REFERENCES users(id),
  action TEXT NOT NULL,
  target_type TEXT NOT NULL DEFAULT '',
  target_id INTEGER NOT NULL DEFAULT 0,
  detail TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_cashouts_status_created ON cashout_requests(status,created_at);
CREATE INDEX IF NOT EXISTS idx_referrals_flagged ON referrals(flagged,status,id);
`)
	return err
}

func (s *Server) registerAdminOpsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/public/fees", s.publicFees) // 15, no auth
	mux.HandleFunc("GET /api/me/money-gates", s.requireAuth(s.myMoneyGates))
	mux.HandleFunc("GET /api/admin/dashboard", s.requireAuth(s.adminDashboard))             // 16
	mux.HandleFunc("GET /api/admin/cashouts/summary", s.requireAuth(s.adminCashoutSummary)) // 14
	mux.HandleFunc("GET /api/admin/abuse-flags", s.requireAuth(s.adminAbuseFlags))          // 13/16
	mux.HandleFunc("POST /api/admin/abuse-flags/{id}/review", s.requireAuth(s.adminReviewAbuseFlag))
	mux.HandleFunc("GET /api/admin/referrals/flagged", s.requireAuth(s.adminFlaggedReferrals))
	mux.HandleFunc("POST /api/admin/referrals/{id}/clear-flag", s.requireAuth(s.adminClearReferralFlag))
	mux.HandleFunc("POST /api/admin/referrals/{id}/release-reward", s.requireAuth(s.adminReleaseReferralReward))
}

// --- duplicate-account signals (hashed only) ---

func signalHash(kind, raw string) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(kind + ":" + raw))
	return hex.EncodeToString(sum[:])
}

// requestSignals returns (ipHash, deviceHash) for this request. The
// device signal is the User-Agent string — coarse, but enough to spot
// one browser farming many accounts; it is never stored raw.
func (s *Server) requestSignals(r *http.Request) (string, string) {
	return signalHash("ip", s.clientIP(r)), signalHash("device", r.UserAgent())
}

type signalExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

func recordSignals(ex signalExecer, userID int64, ipHash, deviceHash string) {
	for _, sig := range []struct{ kind, hash string }{{"ip", ipHash}, {"device", deviceHash}} {
		if sig.hash == "" {
			continue
		}
		_, _ = ex.Exec(`INSERT INTO account_signals(user_id,kind,value_hash) VALUES(?,?,?)
			ON CONFLICT(user_id,kind,value_hash) DO UPDATE SET
			  last_seen_at=datetime('now'), seen_count=seen_count+1`, userID, sig.kind, sig.hash)
	}
}

// sharedSignalOthers counts distinct OTHER accounts sharing any of the
// given signals with userID.
func sharedSignalOthers(ex signalExecer, userID int64, ipHash, deviceHash string) int {
	var n int
	_ = ex.QueryRow(`SELECT COUNT(DISTINCT user_id) FROM account_signals
		WHERE user_id<>? AND ((kind='ip' AND value_hash=? AND ?<>'')
		                   OR (kind='device' AND value_hash=? AND ?<>''))`,
		userID, ipHash, ipHash, deviceHash, deviceHash).Scan(&n)
	return n
}

// flagAbuseTx raises (or keeps) one open flag per user+reason.
func flagAbuseTx(ex signalExecer, userID int64, reason, detail string) {
	if len(detail) > 500 {
		detail = detail[:500]
	}
	var open int
	_ = ex.QueryRow(`SELECT COUNT(*) FROM abuse_flags WHERE user_id=? AND reason=? AND status='open'`,
		userID, reason).Scan(&open)
	if open > 0 {
		return
	}
	_, _ = ex.Exec(`INSERT INTO abuse_flags(user_id,reason,detail) VALUES(?,?,?)`, userID, reason, detail)
}

// recordAccountSignals is called at signup (auth.go). It records the
// hashed signals and flags a duplicate-account cluster for admins.
func (s *Server) recordAccountSignals(userID int64, r *http.Request) {
	ipHash, deviceHash := s.requestSignals(r)
	recordSignals(s.db, userID, ipHash, deviceHash)
	if others := sharedSignalOthers(s.db, userID, ipHash, deviceHash); others >= signalClusterFlag {
		flagAbuseTx(s.db, userID, "shared_signal_cluster",
			fmt.Sprintf("shares an IP/device signal with %d other accounts", others))
	}
}

// --- 13: deposit / cash-out gates (called inside the money tx) ---

// checkDepositVelocityTx returns (httpStatus, message); message "" = ok.
func checkDepositVelocityTx(tx *sql.Tx, userID, amountKobo int64) (int, string) {
	var count int
	var sum int64
	_ = tx.QueryRow(`SELECT COUNT(*),COALESCE(SUM(gross_kobo),0) FROM ledger_transactions
		WHERE kind='deposit' AND actor_id=? AND created_at >= datetime('now','-1 hour')`,
		userID).Scan(&count, &sum)
	if count >= depositMaxPerHour {
		return 429, "too many deposits in the last hour — please wait a bit (test-mode velocity limit)"
	}
	if sum+amountKobo > depositMaxHourKobo {
		return 429, "hourly test-money deposit limit is ₦50,000 — please wait a bit"
	}
	return 0, ""
}

// checkCashoutGateTx enforces eligibility + velocity and returns the
// risk flags to store on the request. (status, message, riskFlags)
func checkCashoutGateTx(tx *sql.Tx, user *User, amountKobo int64, ipHash, deviceHash string) (int, string, string) {
	var verified int
	var createdAt string
	if err := tx.QueryRow(`SELECT email_verified,created_at FROM users WHERE id=?`, user.ID).
		Scan(&verified, &createdAt); err != nil {
		return 500, "could not check cash-out eligibility", ""
	}
	if verified != 1 {
		return 403, "verify your email address before cashing out", ""
	}
	var ageHours float64
	_ = tx.QueryRow(`SELECT (julianday('now')-julianday(?))*24`, createdAt).Scan(&ageHours)
	if ageHours < cashoutMinAccountAgeH {
		return 403, "cash-outs unlock 24 hours after signup (test-mode safety gate)", ""
	}
	var pending, todayCount int
	var todaySum int64
	_ = tx.QueryRow(`SELECT COUNT(*) FROM cashout_requests WHERE user_id=? AND status='pending'`,
		user.ID).Scan(&pending)
	if pending > 0 {
		return 409, "you already have a cash-out waiting for admin review — wait for it or cancel it first", ""
	}
	_ = tx.QueryRow(`SELECT COUNT(*),COALESCE(SUM(amount_kobo),0) FROM cashout_requests
		WHERE user_id=? AND status<>'cancelled' AND created_at >= datetime('now','-24 hours')`,
		user.ID).Scan(&todayCount, &todaySum)
	if todayCount >= cashoutMaxPerDay {
		return 429, "cash-out limit reached: at most 3 requests per 24 hours (test mode)", ""
	}
	if todaySum+amountKobo > cashoutMaxDayKobo {
		return 429, "cash-out limit reached: at most ₦50,000 per 24 hours (test mode)", ""
	}
	// Risk flags for the admin queue — flag, don't block.
	flags := []string{}
	if others := sharedSignalOthers(tx, user.ID, ipHash, deviceHash); others >= 2 {
		flags = append(flags, fmt.Sprintf("shared_ip_or_device:%d_other_accounts", others))
		if others >= signalClusterFlag {
			flagAbuseTx(tx, user.ID, "shared_signal_cluster",
				fmt.Sprintf("cash-out from a signal shared with %d other accounts", others))
		}
	}
	if ageHours < 24*7 {
		flags = append(flags, "account_under_7_days")
	}
	var prior int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM cashout_requests WHERE user_id=? AND status='approved'`,
		user.ID).Scan(&prior)
	if prior == 0 {
		flags = append(flags, "first_cashout")
	}
	if amountKobo >= cashoutLargeKobo {
		flags = append(flags, "large_amount")
	}
	return 0, "", strings.Join(flags, ",")
}

// moneyGatesView is the user-facing eligibility summary (wallet + API).
type moneyGatesView struct {
	TestMode           bool     `json:"testMode"`
	EmailVerified      bool     `json:"emailVerified"`
	AccountAgeHours    float64  `json:"accountAgeHours"`
	CashoutEligible    bool     `json:"cashoutEligible"`
	CashoutBlockers    []string `json:"cashoutBlockers"`
	DepositHourCount   int      `json:"depositHourCount"`
	DepositHourMax     int      `json:"depositHourMax"`
	DepositHourKobo    int64    `json:"depositHourKobo"`
	DepositHourMaxKobo int64    `json:"depositHourMaxKobo"`
	CashoutDayCount    int      `json:"cashoutDayCount"`
	CashoutDayMax      int      `json:"cashoutDayMax"`
	CashoutDayKobo     int64    `json:"cashoutDayKobo"`
	CashoutDayMaxKobo  int64    `json:"cashoutDayMaxKobo"`
	PendingCashout     bool     `json:"pendingCashout"`
}

func (s *Server) moneyGates(userID int64) moneyGatesView {
	v := moneyGatesView{TestMode: true, CashoutBlockers: []string{},
		DepositHourMax: depositMaxPerHour, DepositHourMaxKobo: depositMaxHourKobo,
		CashoutDayMax: cashoutMaxPerDay, CashoutDayMaxKobo: cashoutMaxDayKobo}
	var verified, pending int
	var createdAt string
	_ = s.db.QueryRow(`SELECT email_verified,created_at FROM users WHERE id=?`, userID).Scan(&verified, &createdAt)
	v.EmailVerified = verified == 1
	_ = s.db.QueryRow(`SELECT (julianday('now')-julianday(?))*24`, createdAt).Scan(&v.AccountAgeHours)
	_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(gross_kobo),0) FROM ledger_transactions
		WHERE kind='deposit' AND actor_id=? AND created_at >= datetime('now','-1 hour')`,
		userID).Scan(&v.DepositHourCount, &v.DepositHourKobo)
	_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(amount_kobo),0) FROM cashout_requests
		WHERE user_id=? AND status<>'cancelled' AND created_at >= datetime('now','-24 hours')`,
		userID).Scan(&v.CashoutDayCount, &v.CashoutDayKobo)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM cashout_requests WHERE user_id=? AND status='pending'`,
		userID).Scan(&pending)
	v.PendingCashout = pending > 0
	if !v.EmailVerified {
		v.CashoutBlockers = append(v.CashoutBlockers, "Verify your email address")
	}
	if v.AccountAgeHours < cashoutMinAccountAgeH {
		v.CashoutBlockers = append(v.CashoutBlockers, "Account must be at least 24 hours old")
	}
	if v.PendingCashout {
		v.CashoutBlockers = append(v.CashoutBlockers, "A cash-out is already waiting for admin review")
	}
	if v.CashoutDayCount >= cashoutMaxPerDay || v.CashoutDayKobo >= cashoutMaxDayKobo {
		v.CashoutBlockers = append(v.CashoutBlockers, "Daily cash-out limit reached (3 requests / ₦50,000 per 24h)")
	}
	v.CashoutEligible = len(v.CashoutBlockers) == 0
	return v
}

func (s *Server) myMoneyGates(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, s.moneyGates(user.ID))
}

// --- 13: referral farming limits (called from growth.go) ---

// referralSignupAllowed reports whether a new referral may be recorded
// for this referrer (velocity cap). Over-cap signups simply get no
// referral row and the referrer is flagged for review.
func (s *Server) referralSignupAllowed(referrerID int64) bool {
	var recent int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM referrals
		WHERE referrer_id=? AND created_at >= datetime('now','-24 hours')`, referrerID).Scan(&recent)
	if recent >= referralMaxNewPerDay {
		flagAbuseTx(s.db, referrerID, "referral_velocity",
			fmt.Sprintf("%d new referrals in 24 hours (cap %d)", recent, referralMaxNewPerDay))
		return false
	}
	return true
}

// flagReferralIfShared marks a fresh referral when referrer and referee
// share an IP/device signal. Flag-only: shared households are normal.
func (s *Server) flagReferralIfShared(referralID, referrerID, refereeID int64) {
	var shared int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM account_signals a
		JOIN account_signals b ON b.kind=a.kind AND b.value_hash=a.value_hash
		WHERE a.user_id=? AND b.user_id=?`, referrerID, refereeID).Scan(&shared)
	if shared > 0 {
		_, _ = s.db.Exec(`UPDATE referrals SET flagged=1,
			flag_reason='referrer and referee share an IP/device signal'
			WHERE id=? AND flag_cleared_at=''`, referralID)
	}
}

// referralRewardHoldTx decides whether a pending referral reward must
// be deferred (monthly/daily caps, farming cluster). Returns the hold
// reason, or "" to pay now. A held referral stays pending + flagged;
// an admin can clear the flag and release it (below), or it pays on a
// later qualifying completion once caps allow. Lifetime cap is handled
// by the caller (growth.go) before this.
func referralRewardHoldTx(tx *sql.Tx, referralID, referrerID int64) string {
	var clearedAt string
	_ = tx.QueryRow(`SELECT flag_cleared_at FROM referrals WHERE id=?`, referralID).Scan(&clearedAt)
	var day, month int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM referrals WHERE referrer_id=? AND status='rewarded'
		AND rewarded_at >= datetime('now','-24 hours')`, referrerID).Scan(&day)
	if day >= referralMaxRewardedPerDay {
		return fmt.Sprintf("referral reward cooldown: %d rewarded in 24h (cap %d)", day, referralMaxRewardedPerDay)
	}
	_ = tx.QueryRow(`SELECT COUNT(*) FROM referrals WHERE referrer_id=? AND status='rewarded'
		AND rewarded_at >= datetime('now','-30 days')`, referrerID).Scan(&month)
	if month >= referralMaxRewarded30d {
		return fmt.Sprintf("referral reward monthly cap: %d rewarded in 30 days (cap %d)", month, referralMaxRewarded30d)
	}
	if clearedAt == "" {
		// Farming cluster: many of this referrer's referees share a
		// signal with the referrer (one device/IP minting accounts).
		var cluster int
		_ = tx.QueryRow(`SELECT COUNT(DISTINCT r.referee_id) FROM referrals r
			JOIN account_signals a ON a.user_id=r.referrer_id
			JOIN account_signals b ON b.user_id=r.referee_id
			  AND b.kind=a.kind AND b.value_hash=a.value_hash
			WHERE r.referrer_id=?`, referrerID).Scan(&cluster)
		if cluster >= referralClusterHold {
			flagAbuseTx(tx, referrerID, "referral_farming_cluster",
				fmt.Sprintf("%d referees share an IP/device signal with the referrer", cluster))
			return fmt.Sprintf("possible referral farming: %d referees share an IP/device signal with the referrer", cluster)
		}
	}
	return ""
}

// holdReferralTx marks a referral pending+flagged with the hold reason.
func holdReferralTx(tx *sql.Tx, referralID int64, reason string) {
	_, _ = tx.Exec(`UPDATE referrals SET flagged=1,flag_reason=? WHERE id=? AND status='pending'`,
		reason, referralID)
}

// --- audit helper (tx version of platform.go recordAdminAudit) ---

func recordAdminAuditTx(tx *sql.Tx, adminID int64, action, targetType string, targetID int64, detail string) {
	if len(detail) > 500 {
		detail = detail[:500]
	}
	_, _ = tx.Exec(`INSERT INTO admin_audit_log(admin_id,action,target_type,target_id,detail)
		VALUES(?,?,?,?,?)`, adminID, action, targetType, targetID, detail)
}

// --- 15: public fee transparency ---

func (s *Server) publicFees(w http.ResponseWriter, r *http.Request) {
	fees := s.feeSettings()
	var updatedAt string
	_ = s.db.QueryRow(`SELECT updated_at FROM fee_settings WHERE id=1`).Scan(&updatedAt)
	pct := func(bps int64) float64 { return float64(bps) / 100 }
	// Worked example on ₦10,000, computed from the live settings.
	const example int64 = 10_000 * 100
	commission := feeFromBps(example, fees.CommissionBps)
	depositFee := feeFromBps(example, fees.DepositBps)
	writeJSON(w, 200, map[string]any{
		"testMode":  true,
		"updatedAt": updatedAt,
		"note": "KudiCircle money is currently test mode — these are the live fee settings " +
			"that will apply, shown so there are no surprises. No real money moves yet.",
		"fees": fees,
		"items": []map[string]any{
			{"key": "commission", "label": "Contract commission",
				"detail": "Taken from the freelancer's share when escrow is released.",
				"bps":    fees.CommissionBps, "percent": pct(fees.CommissionBps)},
			{"key": "deposit", "label": "Deposit fee",
				"detail": "Taken from each test-money deposit.",
				"bps":    fees.DepositBps, "percent": pct(fees.DepositBps)},
			{"key": "cashout", "label": "Cash-out fee",
				"detail":   "Flat fee per approved cash-out. Admin approval required; verified email and a 24-hour-old account.",
				"flatKobo": fees.CashoutFlatKobo},
			{"key": "featured", "label": "Featured listing",
				"detail":   fmt.Sprintf("Promotes a service or job for %d days.", fees.FeaturedDays),
				"flatKobo": fees.FeaturedFlatKobo, "days": fees.FeaturedDays},
			{"key": "referral", "label": "Referral bonus",
				"detail":   "Both sides earn this when the referee completes their first contract. Caps apply (50 lifetime, 10 per 30 days).",
				"flatKobo": int64(referralBonusKobo)},
		},
		"limits": map[string]any{
			"depositMinKobo": depositMinKobo, "depositMaxDayKobo": depositMaxDay,
			"depositMaxHourKobo": depositMaxHourKobo, "depositMaxPerHour": depositMaxPerHour,
			"cashoutMinKobo": cashoutMinKobo, "cashoutMaxDayKobo": cashoutMaxDayKobo,
			"cashoutMaxPerDay": cashoutMaxPerDay, "cashoutMinAccountAgeHours": cashoutMinAccountAgeH,
		},
		"workedExample": map[string]any{
			"amountKobo": example,
			"contract": map[string]any{"commissionKobo": commission,
				"freelancerReceivesKobo": example - commission},
			"deposit": map[string]any{"feeKobo": depositFee, "netKobo": example - depositFee},
			"cashout": map[string]any{"feeKobo": fees.CashoutFlatKobo,
				"netKobo": example - fees.CashoutFlatKobo},
			"featured": map[string]any{"feeKobo": fees.FeaturedFlatKobo, "days": fees.FeaturedDays},
		},
	})
}

// --- 14: cash-out queue summary + audit trail ---

func (s *Server) adminCashoutSummary(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	type bucket struct {
		Count      int64 `json:"count"`
		AmountKobo int64 `json:"amountKobo"`
		FeeKobo    int64 `json:"feeKobo"`
		NetKobo    int64 `json:"netKobo"`
	}
	byStatus := map[string]bucket{"pending": {}, "approved": {}, "rejected": {}, "cancelled": {}}
	if rows, err := s.db.Query(`SELECT status,COUNT(*),COALESCE(SUM(amount_kobo),0),COALESCE(SUM(fee_kobo),0)
		FROM cashout_requests GROUP BY status`); err == nil {
		for rows.Next() {
			var status string
			var b bucket
			if rows.Scan(&status, &b.Count, &b.AmountKobo, &b.FeeKobo) == nil {
				b.NetKobo = b.AmountKobo - b.FeeKobo
				byStatus[status] = b
			}
		}
		rows.Close()
	}
	scalar := func(q string) int64 { var n int64; _ = s.db.QueryRow(q).Scan(&n); return n }
	audit := []map[string]any{}
	if rows, err := s.db.Query(`SELECT a.id,u.name,a.action,a.target_id,a.detail,a.created_at
		FROM admin_audit_log a JOIN users u ON u.id=a.admin_id
		WHERE a.target_type='cashout' ORDER BY a.id DESC LIMIT 50`); err == nil {
		for rows.Next() {
			var id, target int64
			var admin, action, detail, created string
			if rows.Scan(&id, &admin, &action, &target, &detail, &created) == nil {
				audit = append(audit, map[string]any{"id": id, "admin": admin, "action": action,
					"cashoutId": target, "detail": detail, "createdAt": created})
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{
		"testMode": true, "byStatus": byStatus,
		"pendingRiskFlagged": scalar(`SELECT COUNT(*) FROM cashout_requests WHERE status='pending' AND risk_flags<>''`),
		"approvedTodayKobo": scalar(`SELECT COALESCE(SUM(amount_kobo),0) FROM cashout_requests
			WHERE status='approved' AND date(updated_at)=date('now')`),
		"requestedTodayKobo": scalar(`SELECT COALESCE(SUM(amount_kobo),0) FROM cashout_requests
			WHERE status<>'cancelled' AND date(created_at)=date('now')`),
		"pendingBalanceKobo": s.balance(acctPending), "paidOutKobo": s.balance(acctPaidOut),
		"audit": audit,
	})
}

// --- 16: admin dashboard aggregate ---

func (s *Server) adminDashboard(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	scalar := func(q string, args ...any) int64 {
		var n int64
		_ = s.db.QueryRow(q, args...).Scan(&n) // missing optional table → 0
		return n
	}
	contractsByState := map[string]int64{}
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
	writeJSON(w, 200, map[string]any{
		"testMode": true,
		"queues": map[string]int64{
			"disputesOpen":     scalar(`SELECT COUNT(*) FROM contracts WHERE status='disputed'`),
			"cashoutsPending":  scalar(`SELECT COUNT(*) FROM cashout_requests WHERE status='pending'`),
			"cashoutsFlagged":  scalar(`SELECT COUNT(*) FROM cashout_requests WHERE status='pending' AND risk_flags<>''`),
			"reportsOpen":      scalar(`SELECT COUNT(*) FROM reports WHERE status='open'`),
			"feedbackOpen":     scalar(`SELECT COUNT(*) FROM feedback_reports WHERE status='open'`),
			"abuseFlagsOpen":   scalar(`SELECT COUNT(*) FROM abuse_flags WHERE status='open'`),
			"referralsFlagged": scalar(`SELECT COUNT(*) FROM referrals WHERE flagged=1 AND status='pending'`),
		},
		"analytics": map[string]int64{
			"users":           scalar(`SELECT COUNT(*) FROM users`),
			"usersBanned":     scalar(`SELECT COUNT(*) FROM users WHERE is_banned=1`),
			"signups7d":       scalar(`SELECT COUNT(*) FROM users WHERE created_at >= datetime('now','-7 days')`),
			"signups30d":      scalar(`SELECT COUNT(*) FROM users WHERE created_at >= datetime('now','-30 days')`),
			"contracts":       scalar(`SELECT COUNT(*) FROM contracts`),
			"contracts30d":    scalar(`SELECT COUNT(*) FROM contracts WHERE created_at >= datetime('now','-30 days')`),
			"reportsTotal":    scalar(`SELECT COUNT(*) FROM reports`),
			"reportsActioned": scalar(`SELECT COUNT(*) FROM reports WHERE status='actioned'`),
		},
		"contractsByState": contractsByState,
		// Test-mode volume only — ledger gross amounts, no real money.
		"volumeKobo": map[string]int64{
			"deposits":       scalar(`SELECT COALESCE(SUM(gross_kobo),0) FROM ledger_transactions WHERE kind='deposit'`),
			"deposits30d":    scalar(`SELECT COALESCE(SUM(gross_kobo),0) FROM ledger_transactions WHERE kind='deposit' AND created_at >= datetime('now','-30 days')`),
			"gmv":            scalar(`SELECT COALESCE(SUM(amount_kobo),0) FROM contracts WHERE status IN ('in_progress','delivered','completed','disputed','resolved')`),
			"cashoutsPaid":   scalar(`SELECT COALESCE(SUM(amount_kobo),0) FROM cashout_requests WHERE status='approved'`),
			"platformFees":   s.balance(acctPlatform),
			"escrow":         s.balance(acctEscrow),
			"pendingCashout": s.balance(acctPending),
		},
	})
}

// --- 13/16: abuse flags + flagged referrals (admin review) ---

func (s *Server) adminAbuseFlags(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status == "" {
		status = "open"
	}
	if status != "open" && status != "reviewed" && status != "dismissed" && status != "all" {
		fail(w, 400, "status must be open, reviewed, dismissed or all")
		return
	}
	rows, err := s.db.Query(`SELECT f.id,f.user_id,u.name,u.username,u.email,f.reason,f.detail,
		f.status,f.review_note,f.created_at,f.reviewed_at
		FROM abuse_flags f JOIN users u ON u.id=f.user_id
		WHERE (?='all' OR f.status=?) ORDER BY f.id DESC LIMIT 200`, status, status)
	if err != nil {
		fail(w, 500, "could not load abuse flags")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, uid int64
		var name, username, email, reason, detail, st, note, created, reviewed string
		if rows.Scan(&id, &uid, &name, &username, &email, &reason, &detail, &st, &note, &created, &reviewed) == nil {
			out = append(out, map[string]any{"id": id, "userId": uid, "user": name, "username": username,
				"email": email, "reason": reason, "detail": detail, "status": st,
				"reviewNote": note, "createdAt": created, "reviewedAt": reviewed})
		}
	}
	var open int64
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM abuse_flags WHERE status='open'`).Scan(&open)
	writeJSON(w, 200, map[string]any{"flags": out, "openCount": open})
}

func (s *Server) adminReviewAbuseFlag(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Status string `json:"status"` // reviewed|dismissed
		Note   string `json:"note"`
	}
	if err := readJSON(r, &in); err != nil || (in.Status != "reviewed" && in.Status != "dismissed") {
		fail(w, 400, "status must be reviewed or dismissed")
		return
	}
	in.Note = strings.TrimSpace(in.Note)
	if len(in.Note) > 500 {
		fail(w, 400, "note must be at most 500 characters")
		return
	}
	id := pathID(r, "id")
	res, err := s.db.Exec(`UPDATE abuse_flags SET status=?,reviewed_by=?,review_note=?,
		reviewed_at=datetime('now') WHERE id=? AND status='open'`, in.Status, user.ID, in.Note, id)
	if err != nil {
		fail(w, 500, "could not review flag")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "flag not found or already reviewed")
		return
	}
	s.recordAdminAudit(user.ID, "abuse_flag."+in.Status, "abuse_flag", id, in.Note, r)
	writeJSON(w, 200, map[string]any{"ok": true, "status": in.Status})
}

func (s *Server) adminFlaggedReferrals(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	rows, err := s.db.Query(`SELECT r.id,r.referrer_id,ru.name,ru.username,r.referee_id,eu.name,eu.username,
		r.status,r.flag_reason,r.created_at
		FROM referrals r JOIN users ru ON ru.id=r.referrer_id JOIN users eu ON eu.id=r.referee_id
		WHERE r.flagged=1 ORDER BY r.id DESC LIMIT 200`)
	if err != nil {
		fail(w, 500, "could not load flagged referrals")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, referrerID, refereeID int64
		var referrer, referrerU, referee, refereeU, status, reason, created string
		if rows.Scan(&id, &referrerID, &referrer, &referrerU, &refereeID, &referee, &refereeU,
			&status, &reason, &created) == nil {
			out = append(out, map[string]any{"id": id, "referrerId": referrerID, "referrer": referrer,
				"referrerUsername": referrerU, "refereeId": refereeID, "referee": referee,
				"refereeUsername": refereeU, "status": status, "flagReason": reason, "createdAt": created})
		}
	}
	writeJSON(w, 200, map[string]any{"referrals": out})
}

func (s *Server) adminClearReferralFlag(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	res, err := s.db.Exec(`UPDATE referrals SET flagged=0,flag_reason='',flag_cleared_at=datetime('now')
		WHERE id=?`, id)
	if err != nil {
		fail(w, 500, "could not clear flag")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "referral not found")
		return
	}
	s.recordAdminAudit(user.ID, "referral.flag_cleared", "referral", id, "", r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// adminReleaseReferralReward pays a held (pending) referral bonus after
// admin review, or once caps allow again. It re-checks every cap and
// that the referee really completed a qualifying first contract; the
// conditional pending→rewarded transition keeps it idempotent, and the
// money idempotency key protects the HTTP retry.
func (s *Server) adminReleaseReferralReward(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !s.moneyGuard(w, r, user, "referral_release") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
		Password       string `json:"password"`
		TotpCode       string `json:"totpCode"`
		TwoFactorCode  string `json:"twoFactorCode"`
	}
	_ = readJSON(r, &in)
	// Money release: step-up, skipped on idempotent replay.
	if !s.idempotentReplay(user.ID, "referral_release", idempotencyKey(r, in.IdempotencyKey)) &&
		!s.masterStepUp(w, r, user, "admin.referral.release", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	s.runMoney(w, r, user, "referral_release", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var referrerID, refereeID int64
			var status string
			if err := tx.QueryRow(`SELECT referrer_id,referee_id,status FROM referrals WHERE id=?`, id).
				Scan(&referrerID, &refereeID, &status); err != nil {
				return nil, 404, "referral not found"
			}
			if status != "pending" {
				return nil, 409, "referral is not pending (status: " + status + ")"
			}
			if referrerID == user.ID || refereeID == user.ID {
				return nil, 403, "you cannot release your own referral reward — another admin must do it"
			}
			var contractID int64
			err := tx.QueryRow(`SELECT id FROM contracts
				WHERE (client_id=? OR freelancer_id=?)
				  AND status IN ('completed','resolved')
				  AND COALESCE(released_kobo,0)>=?
				ORDER BY id ASC LIMIT 1`, refereeID, refereeID, referralMinReleasedKobo).Scan(&contractID)
			if err != nil {
				return nil, 409, "referee has not completed a qualifying contract yet"
			}
			var rewarded int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM referrals WHERE referrer_id=? AND status='rewarded'`,
				referrerID).Scan(&rewarded)
			if rewarded >= referralCap {
				return nil, 409, "referrer has reached the lifetime referral cap (" +
					strconv.Itoa(referralCap) + ")"
			}
			if hold := referralRewardHoldTx(tx, id, referrerID); hold != "" {
				// Cluster holds need clear-flag first; cap holds
				// clear with time. Either way nothing pays now.
				return nil, 409, "reward still held: " + hold
			}
			res, err := tx.Exec(`UPDATE referrals SET status='rewarded',contract_id=?,bonus_kobo=?,
				rewarded_at=datetime('now'),flagged=0,flag_reason=''
				WHERE id=? AND status='pending'`, contractID, referralBonusKobo, id)
			if err != nil {
				return nil, 500, "could not release reward"
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return nil, 409, "referral is no longer pending"
			}
			if _, err := postLedger(tx, "referral_bonus", refereeID, contractID,
				2*referralBonusKobo, 0, "Referral bonus: ₦500 each (test mode, admin-released)",
				[]ledgerEntry{
					{acctExternal, -2 * referralBonusKobo},
					{userAccount(referrerID), referralBonusKobo},
					{userAccount(refereeID), referralBonusKobo},
				}); err != nil {
				return nil, 500, "payout failed"
			}
			notifyTx(tx, referrerID, user.ID, "referral_bonus",
				"You earned a ₦500 referral bonus — released after admin review.", id)
			notifyTx(tx, refereeID, user.ID, "referral_bonus",
				"You earned a ₦500 referral bonus — released after admin review.", id)
			recordAdminAuditTx(tx, user.ID, "referral.reward_released", "referral", id,
				fmt.Sprintf("₦%d each to referrer %d and referee %d (test mode)",
					referralBonusKobo/100, referrerID, refereeID))
			return map[string]any{"ok": true, "id": id, "status": "rewarded",
				"bonusKobo": referralBonusKobo, "testMode": true}, 200, ""
		})
}
