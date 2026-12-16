package app

// @KudiCircleJobs channel promotion — smart, never squeezing.
//
// Following the jobs channel is an OPTIONAL onboarding/verification
// step: it never blocks sign-up, sign-in or any core feature, and it
// can be skipped in one tap everywhere it appears (onboarding card,
// Security → Telegram, bot). The nudge is value-first: job alerts on
// Telegram + a one-time Kudi Points reward.
//
// Reward integrity: membership is verified server-side with the Bot
// API getChatMember call for the user's LINKED Telegram account
// (never from a client claim or a typed username). The +25 points
// award is idempotent twice over — kudi_points_ledger
// UNIQUE(user_id,kind,ref) stops a second award to the same
// KudiCircle account, and telegram_channel_rewards (PK
// telegram_user_id) stops farming by relinking one Telegram account
// to fresh KudiCircle accounts. Points stay a closed score: no
// money, no withdrawal, no transfer (see fun.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	channelFollowPoints = 25
	channelFollowKind   = "channel_follow"
	channelFollowRef    = "KudiCircleJobs"
)

func (s *Server) migrateTelegramChannel() error {
	s.addColumn("users", "onboarding_channel_skipped", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("telegram_links", "channel_follow_verified_at", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS telegram_channel_rewards(
  telegram_user_id INTEGER PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  claimed_at TEXT NOT NULL DEFAULT (datetime('now'))
);`)
	return err
}

// telegramJobsChannelUsername is the public @name used for follow
// links. The configured channel id may be numeric (-100…), which has
// no public URL, so the username is separate config with the known
// channel as default.
func telegramJobsChannelUsername() string {
	if v := strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_JOBS_CHANNEL_USERNAME")), "@"); tgUsernameRe.MatchString(v) {
		return v
	}
	if ch := telegramJobsChannel(); strings.HasPrefix(ch, "@") {
		return strings.TrimPrefix(ch, "@")
	}
	return "KudiCircleJobs"
}

func telegramJobsChannelURL() string {
	return "https://t.me/" + telegramJobsChannelUsername()
}

// channelFollowClaimed reports whether the one-time reward was
// already paid to this KudiCircle account (points ledger is truth).
func (s *Server) channelFollowClaimed(userID int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM kudi_points_ledger
		WHERE user_id=? AND kind=? AND ref=?`, userID, channelFollowKind, channelFollowRef).Scan(&n)
	return n > 0
}

// channelFollowState is the shared promo state for site + onboarding.
func (s *Server) channelFollowState(userID int64) map[string]any {
	var linked, skipped int
	var verifiedAt string
	_ = s.db.QueryRow(`SELECT onboarding_channel_skipped FROM users WHERE id=?`, userID).Scan(&skipped)
	err := s.db.QueryRow(`SELECT channel_follow_verified_at FROM telegram_links WHERE user_id=?`, userID).Scan(&verifiedAt)
	if err == nil {
		linked = 1
	}
	claimed := s.channelFollowClaimed(userID)
	return map[string]any{
		"configured":   telegramJobsChannel() != "" && strings.TrimSpace(s.telegramToken) != "",
		"channelUrl":   telegramJobsChannelURL(),
		"channelName":  "@" + telegramJobsChannelUsername(),
		"rewardPoints": channelFollowPoints,
		"linked":       linked == 1,
		"following":    claimed || verifiedAt != "",
		"claimed":      claimed,
		"skipped":      skipped == 1,
		"verifiedAt":   verifiedAt,
	}
}

// telegramChannelMember asks Telegram (getChatMember) whether the
// given Telegram user follows the jobs channel. member /
// administrator / creator count; restricted counts only when
// is_member is true; left / kicked do not. A Telegram "user not
// found" style error means not a member, not a server failure.
func (s *Server) telegramChannelMember(ctx context.Context, telegramUserID int64) (bool, error) {
	channel := telegramJobsChannel()
	if channel == "" {
		return false, &telegramAPIError{Desc: "channel not configured"}
	}
	// chat_id accepts "@username" or a numeric id; send numeric as a
	// JSON number when configured that way.
	var chatID any = channel
	if strings.HasPrefix(channel, "-") {
		var n int64
		if _, err := fmt.Sscan(channel, &n); err == nil {
			chatID = n
		}
	}
	raw, err := s.telegramCall(ctx, "getChatMember", map[string]any{
		"chat_id": chatID, "user_id": telegramUserID,
	})
	if err != nil {
		if apiErr, ok := err.(*telegramAPIError); ok {
			desc := strings.ToLower(apiErr.Desc)
			if strings.Contains(desc, "user not found") || strings.Contains(desc, "participant_id_invalid") ||
				strings.Contains(desc, "member not found") {
				return false, nil
			}
		}
		return false, err
	}
	var member struct {
		Status   string `json:"status"`
		IsMember bool   `json:"is_member"`
	}
	if json.Unmarshal(raw, &member) != nil {
		return false, &telegramAPIError{Desc: "bad getChatMember response"}
	}
	switch member.Status {
	case "creator", "administrator", "member":
		return true, nil
	case "restricted":
		return member.IsMember, nil
	default: // left, kicked, anything unknown
		return false, nil
	}
}

type channelClaimResult struct {
	Following      bool
	Awarded        bool
	AlreadyClaimed bool
	Points         int
	Reason         string // not_configured|not_linked|not_member|ineligible|maintenance|error|""
}

// claimChannelFollowReward verifies membership for the user's linked
// Telegram account and pays the one-time points reward. Safe to call
// repeatedly (site button, bot button): repeats return
// AlreadyClaimed with no second award.
func (s *Server) claimChannelFollowReward(ctx context.Context, userID int64) channelClaimResult {
	if telegramJobsChannel() == "" || strings.TrimSpace(s.telegramToken) == "" {
		return channelClaimResult{Reason: "not_configured"}
	}
	var telegramUserID int64
	var banned, isTest, isAdmin int
	var deactivatedAt string
	err := s.db.QueryRow(`SELECT l.telegram_user_id,u.is_banned,u.is_test,u.is_admin,COALESCE(u.deactivated_at,'')
		FROM telegram_links l JOIN users u ON u.id=l.user_id WHERE l.user_id=?`, userID).
		Scan(&telegramUserID, &banned, &isTest, &isAdmin, &deactivatedAt)
	if err != nil {
		return channelClaimResult{Reason: "not_linked"}
	}
	if banned == 1 || isTest == 1 || deactivatedAt != "" {
		return channelClaimResult{Reason: "ineligible"}
	}
	if s.channelFollowClaimed(userID) {
		return channelClaimResult{Following: true, AlreadyClaimed: true, Points: channelFollowPoints}
	}
	if on, _ := s.maintenanceMode(); on && isAdmin == 0 {
		return channelClaimResult{Reason: "maintenance"}
	}
	following, err := s.telegramChannelMember(ctx, telegramUserID)
	if err != nil {
		return channelClaimResult{Reason: "error"}
	}
	if !following {
		return channelClaimResult{Reason: "not_member"}
	}
	// Verified follower: record it, then pay once. The rewards table
	// (PK telegram_user_id) is claimed in the same transaction as the
	// points award, so neither a relink nor a race can double-pay.
	tx, err := s.db.Begin()
	if err != nil {
		return channelClaimResult{Reason: "error"}
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO telegram_channel_rewards(telegram_user_id,user_id)
		VALUES(?,?) ON CONFLICT(telegram_user_id) DO NOTHING`, telegramUserID, userID)
	if err != nil {
		return channelClaimResult{Reason: "error"}
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// This Telegram account already earned the reward on another
		// KudiCircle account. Still mark the follow verified.
		_, _ = tx.Exec(`UPDATE telegram_links SET channel_follow_verified_at=datetime('now')
			WHERE user_id=? AND channel_follow_verified_at=''`, userID)
		_ = tx.Commit()
		return channelClaimResult{Following: true, AlreadyClaimed: true, Points: channelFollowPoints}
	}
	awarded, err := awardPoints(tx, userID, channelFollowKind, channelFollowRef,
		watToday(time.Now()), channelFollowPoints)
	if err != nil {
		return channelClaimResult{Reason: "error"}
	}
	_, _ = tx.Exec(`UPDATE telegram_links SET channel_follow_verified_at=datetime('now')
		WHERE user_id=? AND channel_follow_verified_at=''`, userID)
	// Claiming un-skips: the step is done, not skipped.
	_, _ = tx.Exec(`UPDATE users SET onboarding_channel_skipped=0 WHERE id=?`, userID)
	if err := tx.Commit(); err != nil {
		return channelClaimResult{Reason: "error"}
	}
	if awarded {
		s.notifySelf(userID, "fun", fmt.Sprintf("📣 + %d Kudi Points for following @%s — job alerts will land on Telegram. Points are a score only, never money.",
			channelFollowPoints, telegramJobsChannelUsername()), 0)
	}
	return channelClaimResult{Following: true, Awarded: awarded, AlreadyClaimed: !awarded, Points: channelFollowPoints}
}

// POST /api/telegram/channel/claim — site "I've followed" button.
func (s *Server) telegramChannelClaim(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("tg-channel-claim:%d", user.ID), 10, time.Hour) {
		failTooMany(w, 60, "too many checks — please wait a bit")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res := s.claimChannelFollowReward(ctx, user.ID)
	out := s.channelFollowState(user.ID)
	out["following"] = res.Following || out["following"].(bool)
	out["awarded"] = res.Awarded
	out["alreadyClaimed"] = res.AlreadyClaimed
	out["reason"] = res.Reason
	switch res.Reason {
	case "not_configured":
		out["message"] = "The jobs channel is not set up yet — check back soon."
	case "not_linked":
		out["message"] = "Connect Telegram first (Security → Telegram), follow the channel, then tap claim — we verify with your linked account."
	case "not_member":
		out["message"] = "We can't see you on @" + telegramJobsChannelUsername() + " yet. Tap Follow channel, join, then claim again — it can take a few seconds."
	case "maintenance":
		out["message"] = "KudiCircle is in maintenance mode — points pause until it's back. Your follow still counts; claim later."
	case "ineligible":
		out["message"] = "This account can't earn channel points."
	case "error":
		out["message"] = "Telegram didn't answer just now — please try again in a minute."
	default:
		if res.Awarded {
			out["message"] = fmt.Sprintf("🎉 +%d Kudi Points! You're following @%s — new jobs will alert you on Telegram.", channelFollowPoints, telegramJobsChannelUsername())
		} else {
			out["message"] = "✅ Already verified — you're following @" + telegramJobsChannelUsername() + " and your points were paid."
		}
	}
	writeJSON(w, 200, out)
}

// --- bot surface ---

func (s *Server) channelPromoKeyboard() *tgKeyboard {
	return tgButtons(
		[]tgButton{tgURLBtn("📣 Follow @"+telegramJobsChannelUsername(), telegramJobsChannelURL())},
		[]tgButton{tgDataBtn(fmt.Sprintf("✅ I've followed — claim +%d pts", channelFollowPoints), "channel_claim"),
			tgDataBtn("Skip for now", "channel_skip")},
	)
}

func (s *Server) channelPromoText(linked bool) string {
	text := fmt.Sprintf("📣 <b>@%s — job alerts on Telegram</b>\n\nNew KudiCircle jobs post there first, so you can apply before the crowd. Following is <b>optional</b> — KudiCircle works fully without it, no squeezing. 🤝", telegramJobsChannelUsername())
	if linked {
		text += fmt.Sprintf("\n\nFollow the channel, then tap <b>I've followed</b> — we check with Telegram and pay <b>+%d Kudi Points</b> once (score only, never money).", channelFollowPoints)
	} else {
		text += fmt.Sprintf("\n\nLink your KudiCircle account (Security → Telegram on the site) and following earns <b>+%d Kudi Points</b> once (score only, never money).", channelFollowPoints)
	}
	return text
}

// telegramChannelPromoReply is /channel for everyone: promo card,
// plus admin status when the caller is staff.
func (s *Server) telegramChannelPromoReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	if telegramJobsChannel() == "" {
		_ = s.telegramSend(ctx, msg.Chat.ID, "📣 Job alerts channel: coming soon. Meanwhile /jobs shows the latest open jobs here.", nil)
		return
	}
	if link != nil && s.channelFollowClaimed(link.UserID) {
		_ = s.telegramSend(ctx, msg.Chat.ID,
			fmt.Sprintf("✅ You're following <b>@%s</b> and your +%d Kudi Points were paid. New jobs will alert you there. 💼", telegramJobsChannelUsername(), channelFollowPoints),
			tgButtons([]tgButton{tgURLBtn("📣 Open channel", telegramJobsChannelURL()), tgDataBtn("💼 Jobs", "jobs")}))
	} else {
		_ = s.telegramSend(ctx, msg.Chat.ID, s.channelPromoText(link != nil), s.channelPromoKeyboard())
	}
	if link != nil && link.IsAdmin {
		s.telegramChannelReply(ctx, msg, link) // admin status card
	}
}

func (s *Server) telegramChannelClaimReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	if link == nil {
		s.telegramLinkPrompt(ctx, msg)
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("tg-channel-claim:%d", link.UserID), 10, time.Hour) {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Too many checks — wait a bit and tap claim again. 🙏", nil)
		return
	}
	res := s.claimChannelFollowReward(ctx, link.UserID)
	switch {
	case res.Awarded:
		_ = s.telegramSend(ctx, msg.Chat.ID,
			fmt.Sprintf("🎉 <b>+%d Kudi Points!</b> Verified — you're following @%s. New jobs will alert you there.\n<i>Points are a score only, never money.</i>", channelFollowPoints, telegramJobsChannelUsername()),
			s.mainKeyboard(true))
	case res.AlreadyClaimed:
		_ = s.telegramSend(ctx, msg.Chat.ID,
			fmt.Sprintf("✅ Already verified — you're following @%s and your points were paid.", telegramJobsChannelUsername()),
			s.mainKeyboard(true))
	case res.Reason == "not_member":
		_ = s.telegramSend(ctx, msg.Chat.ID,
			fmt.Sprintf("👀 We can't see you on @%s yet. Tap <b>Follow</b>, join the channel, then claim again — it can take a few seconds.", telegramJobsChannelUsername()),
			s.channelPromoKeyboard())
	case res.Reason == "maintenance":
		_ = s.telegramSend(ctx, msg.Chat.ID, "🛠️ Maintenance mode — points pause until KudiCircle is back. Your follow still counts; claim later.", nil)
	default:
		_ = s.telegramSend(ctx, msg.Chat.ID, "Telegram didn't answer just now — try again in a minute. 🙏", s.channelPromoKeyboard())
	}
}
