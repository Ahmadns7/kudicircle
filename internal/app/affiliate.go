package app

// Affiliate / referral program groundwork (Telegram Affiliate
// Programs screenshot): Mini App + bot + site referral links with
// commission tracking.  ONLY — real payments via Paystack, no Stars
// charges until Lee explicitly enables them.
//
// Design (site always keeps the majority, per referral plan):
//   - Attribution reuses the existing referral code + referrals
//     table (referee unique, self-referral impossible, velocity
//     caps + farming flags in adminops.go). Links:
//       site:    https://kudicircle.qd.je/?ref=CODE
//       bot:     https://t.me/KudiCircleBot?start=ref_CODE
//       miniapp: https://t.me/KudiCircleBot?startapp=ref_CODE
//     Mini App start_param attribution is captured in
//     telegramMiniAppAuth (signed initData only).
//   - Commission is a share of PLATFORM REVENUE, never of user
//     funds: 25% of contract commission, 10% of verification /
//     subscription / boost / Stars purchase value. Lifetime cap
//     ₦25,000 per referee. Events land as 'pending' in
//     affiliate_events (unique ref = idempotency), then admin
//     review moves them held/approved/paid_test/rejected later.
//     Nothing here pays out automatically.
//   - Telegram Stars: pre_checkout is DECLINED unless
//     TELEGRAM_STARS_ENABLED=1 in the server env (Lee's switch);
//     successful_payment records a pending affiliate event only.

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	affiliateContractShareBps  = 2500 // 25% of platform contract commission
	affiliatePurchaseShareBps  = 1000 // 10% of verification/subscription/boost/Stars
	affiliateCapPerRefereeKobo = 25000 * 100
)

func (s *Server) migrateAffiliate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS affiliate_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  referrer_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  referee_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  event TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT '',
  revenue_kobo INTEGER NOT NULL DEFAULT 0,
  commission_bps INTEGER NOT NULL DEFAULT 0,
  commission_kobo INTEGER NOT NULL DEFAULT 0,
  stars INTEGER NOT NULL DEFAULT 0,
  commission_stars INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'pending',
  ref TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  CHECK(referrer_id <> referee_id),
  CHECK(status IN ('pending','held','approved','paid_test','rejected'))
);
CREATE INDEX IF NOT EXISTS idx_affiliate_referrer ON affiliate_events(referrer_id,status,id);
CREATE INDEX IF NOT EXISTS idx_affiliate_referee ON affiliate_events(referee_id,id);`)
	return err
}

func (s *Server) registerAffiliateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/affiliate", s.requireAuth(s.myAffiliate))
}

func affiliateShareBps(event string) int {
	if event == "contract" {
		return affiliateContractShareBps
	}
	return affiliatePurchaseShareBps
}

func (s *Server) affiliateLinks(code string) map[string]string {
	bot := s.telegramBotUsername()
	return map[string]string{
		"site":    telegramSiteBase() + "/?ref=" + code,
		"bot":     "https://t.me/" + bot + "?start=ref_" + code,
		"miniApp": "https://t.me/" + bot + "?startapp=ref_" + code,
		"channel": telegramJobsChannelURL(),
	}
}

// recordAffiliateCommissionTx records a pending commission event for
// the referee's referrer (if any) inside the caller's transaction.
// revenueKobo is platform revenue (e.g. contract commission charged),
// never the user's gross. Unique ref makes retries idempotent; the
// per-referee lifetime cap truncates, never overpays.
func recordAffiliateCommissionTx(tx *sql.Tx, refereeID int64, event, source string, revenueKobo int64, ref string) error {
	if revenueKobo <= 0 || ref == "" {
		return nil
	}
	var referrerID int64
	err := tx.QueryRow(`SELECT referrer_id FROM referrals WHERE referee_id=?`, refereeID).Scan(&referrerID)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if referrerID == refereeID {
		return nil
	}
	bps := affiliateShareBps(event)
	commission := revenueKobo * int64(bps) / 10000
	if commission <= 0 {
		return nil
	}
	var already int64
	_ = tx.QueryRow(`SELECT COALESCE(SUM(commission_kobo),0) FROM affiliate_events
		WHERE referee_id=? AND status IN ('pending','held','approved','paid_test')`, refereeID).Scan(&already)
	if already >= affiliateCapPerRefereeKobo {
		return nil
	}
	if already+commission > affiliateCapPerRefereeKobo {
		commission = affiliateCapPerRefereeKobo - already
	}
	_, err = tx.Exec(`INSERT INTO affiliate_events
		(referrer_id,referee_id,event,source,revenue_kobo,commission_bps,commission_kobo,ref)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(ref) DO NOTHING`,
		referrerID, refereeID, event, source, revenueKobo, bps, commission, ref)
	return err
}

// attributeAffiliateCode captures Mini App / bot attribution for a
// signed-in linked user. Existing referral rules decide validity;
// accounts older than 30 days only get a click event, never a
// backdated referral (anti-farming).
func (s *Server) attributeAffiliateCode(userID int64, userName, rawCode, source string) {
	code := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawCode), "ref_")))
	if len(code) != 8 {
		return
	}
	var referrerID int64
	var banned int
	if err := s.db.QueryRow(`SELECT id,is_banned FROM users WHERE referral_code=?`, code).Scan(&referrerID, &banned); err != nil {
		return
	}
	if banned == 1 || referrerID == userID {
		return
	}
	var createdAt string
	_ = s.db.QueryRow(`SELECT created_at FROM users WHERE id=?`, userID).Scan(&createdAt)
	young := false
	if t, err := time.Parse("2006-01-02 15:04:05", createdAt); err == nil {
		young = time.Since(t) <= 30*24*time.Hour
	}
	if young {
		s.applyReferralCode(userID, userName, code)
	}
	// Attribution event (zero commission until a revenue event).
	day := watToday(time.Now())
	_, _ = s.db.Exec(`INSERT INTO affiliate_events
		(referrer_id,referee_id,event,source,ref) VALUES(?,?,?, ?,?)
		ON CONFLICT(ref) DO NOTHING`,
		referrerID, userID, "attribution", source,
		fmt.Sprintf("attr:%d:%d:%s:%s", referrerID, userID, source, day))
}

func (s *Server) myAffiliate(w http.ResponseWriter, r *http.Request, user *User) {
	code, err := s.ensureReferralCode(user.ID)
	if err != nil {
		fail(w, 500, "could not load your affiliate code")
		return
	}
	stats := map[string]any{}
	var referrals, rewarded, pending int64
	_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(status='rewarded'),0),COALESCE(SUM(status='pending'),0)
		FROM referrals WHERE referrer_id=?`, user.ID).Scan(&referrals, &rewarded, &pending)
	stats["referrals"] = referrals
	stats["rewarded"] = rewarded
	stats["pending"] = pending
	byStatus := map[string]map[string]int64{}
	if rows, err := s.db.Query(`SELECT status,COUNT(*),COALESCE(SUM(commission_kobo),0),COALESCE(SUM(commission_stars),0)
		FROM affiliate_events WHERE referrer_id=? GROUP BY status`, user.ID); err == nil {
		for rows.Next() {
			var status string
			var n, kobo, stars int64
			if rows.Scan(&status, &n, &kobo, &stars) == nil {
				byStatus[status] = map[string]int64{"events": n, "commissionKobo": kobo, "commissionStars": stars}
			}
		}
		rows.Close()
	}
	var events []map[string]any
	if rows, err := s.db.Query(`SELECT event,source,revenue_kobo,commission_kobo,stars,commission_stars,status,created_at
		FROM affiliate_events WHERE referrer_id=? ORDER BY id DESC LIMIT 20`, user.ID); err == nil {
		for rows.Next() {
			var event, source, status, createdAt string
			var revenue, commission, stars, commissionStars int64
			if rows.Scan(&event, &source, &revenue, &commission, &stars, &commissionStars, &status, &createdAt) == nil {
				events = append(events, map[string]any{
					"event": event, "source": source, "revenueKobo": revenue,
					"commissionKobo": commission, "stars": stars,
					"commissionStars": commissionStars, "status": status, "createdAt": createdAt,
				})
			}
		}
		rows.Close()
	}
	if events == nil {
		events = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{
		"code":     code,
		"links":    s.affiliateLinks(code),
		"stats":    stats,
		"byStatus": byStatus,
		"events":   events,
		"terms": map[string]any{
			"contractShareBps":  affiliateContractShareBps,
			"purchaseShareBps":  affiliatePurchaseShareBps,
			"capPerRefereeKobo": affiliateCapPerRefereeKobo,
			"testMode":          false,
			"starsEnabled":      telegramStarsEnabled(),
			"note":              "Commission is a share of KudiCircle revenue (never user funds), tracked as pending for admin review. : real payments via Paystack or Stars payouts yet.",
		},
	})
}

// --- bot surface ---

func (s *Server) telegramAffiliateReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	code, err := s.ensureReferralCode(link.UserID)
	if err != nil || code == "" {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Affiliate link unavailable right now — try the site.", nil)
		return
	}
	links := s.affiliateLinks(code)
	var referrals, rewarded int64
	var pendingKobo int64
	_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(status='rewarded'),0) FROM referrals WHERE referrer_id=?`,
		link.UserID).Scan(&referrals, &rewarded)
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(commission_kobo),0) FROM affiliate_events
		WHERE referrer_id=? AND status='pending'`, link.UserID).Scan(&pendingKobo)
	_ = s.telegramSend(ctx, msg.Chat.ID, fmt.Sprintf(
		"🤝 <b>Affiliate & referral</b>\n\nShare any link — attribution is automatic:\n🌐 Site: %s\n✈️ Bot: %s\n📱 Mini App: %s\n\nReferrals: <b>%d</b> (%d rewarded) · Pending commission: <b>%s</b>\n\nYou earn ₦500 credit when a referral completes their first contract, plus commission share on platform revenue (25%% of contract commission, 10%% of purchases), capped per person.\n⚠️ Tracking only — affiliate payouts are reviewed by an admin.",
		tgEsc(links["site"]), tgEsc(links["bot"]), tgEsc(links["miniApp"]),
		referrals, rewarded, tgEsc(formatNaira(pendingKobo))),
		tgButtons([]tgButton{tgURLBtn("📣 Job alerts channel", telegramJobsChannelURL()),
			tgDataBtn("🔗 Refer & earn", "refer")}))
}

// --- Telegram Stars groundwork (disabled unless Lee enables) ---

func telegramStarsEnabled() bool {
	return strings.TrimSpace(os.Getenv("TELEGRAM_STARS_ENABLED")) == "1"
}

type tgPreCheckout struct {
	ID             string  `json:"id"`
	From           *tgUser `json:"from"`
	Currency       string  `json:"currency"`
	TotalAmount    int64   `json:"total_amount"`
	InvoicePayload string  `json:"invoice_payload"`
}

type tgSuccessfulPayment struct {
	Currency                string `json:"currency"`
	TotalAmount             int64  `json:"total_amount"`
	InvoicePayload          string `json:"invoice_payload"`
	TelegramPaymentChargeID string `json:"telegram_payment_charge_id"`
}

// handleTelegramPreCheckout declines every Stars checkout while
// Stars are disabled, so no real charge can ever slip through.
func (s *Server) handleTelegramPreCheckout(ctx context.Context, pc *tgPreCheckout) {
	if pc == nil || pc.ID == "" {
		return
	}
	if !telegramStarsEnabled() {
		_, _ = s.telegramCall(ctx, "answerPreCheckoutQuery", map[string]any{
			"pre_checkout_query_id": pc.ID, "ok": false,
			"error_message": "KudiCircle payments are in  — Stars purchases are not open yet.",
		})
		return
	}
	_, _ = s.telegramCall(ctx, "answerPreCheckoutQuery", map[string]any{
		"pre_checkout_query_id": pc.ID, "ok": true,
	})
}

// handleTelegramSuccessfulPayment records a pending affiliate event
// for a Stars purchase (only reachable when Lee enabled Stars).
func (s *Server) handleTelegramSuccessfulPayment(ctx context.Context, msg *tgMessage) {
	pay := msg.SuccessfulPayment
	if pay == nil || msg.From == nil {
		return
	}
	link := s.telegramLinkFor(msg.From.ID)
	if link == nil {
		return
	}
	// Payload convention: aff_<CODE>_<product>. Attribution only;
	// fulfilment stays with the product flow that issued the invoice.
	code := ""
	if strings.HasPrefix(pay.InvoicePayload, "aff_") {
		parts := strings.SplitN(pay.InvoicePayload, "_", 3)
		if len(parts) >= 2 {
			code = parts[1]
		}
	}
	if code != "" {
		s.attributeAffiliateCode(link.UserID, link.Name, code, "telegram_stars")
	}
	var referrerID int64
	if err := s.db.QueryRow(`SELECT referrer_id FROM referrals WHERE referee_id=?`, link.UserID).Scan(&referrerID); err != nil {
		return
	}
	commissionStars := pay.TotalAmount * int64(affiliatePurchaseShareBps) / 10000
	ref := "stars:" + pay.TelegramPaymentChargeID
	if pay.TelegramPaymentChargeID == "" {
		return
	}
	_, _ = s.db.Exec(`INSERT INTO affiliate_events
		(referrer_id,referee_id,event,source,commission_bps,stars,commission_stars,ref)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(ref) DO NOTHING`,
		referrerID, link.UserID, "stars_purchase", "telegram_stars",
		affiliatePurchaseShareBps, pay.TotalAmount, commissionStars, ref)
}
