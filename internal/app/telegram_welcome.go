package app

// Welcome messages (Lee's screenshots: Telegram "Welcome Message").
//
// Three surfaces, all anti-spam and honest about Telegram's limits:
//  1. Bot: a richer first-/start greeting, once per Telegram user
//     (telegram_welcomed PK), with the optional channel promo.
//  2. Groups the bot is in: new human members get one short in-group
//     welcome (rate-limited per chat); the bot greeting itself when
//     added. Privacy mode stays on — we only see join service
//     messages and commands, never group chat.
//  3. Channel: Telegram does not let a bot DM someone who has never
//     started it, so new @KudiCircleJobs subscribers are welcomed by
//     DM only if they already started/linked the bot; everyone else
//     is welcomed by the pinned channel welcome post, which an admin
//     can (re)post with /welcome in a private chat with the bot.

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func (s *Server) migrateTelegramWelcome() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS telegram_welcomed(
  telegram_user_id INTEGER PRIMARY KEY,
  source TEXT NOT NULL DEFAULT 'bot',
  welcomed_at TEXT NOT NULL DEFAULT (datetime('now'))
);`)
	return err
}

// markTelegramWelcomed returns true only the first time per user.
func (s *Server) markTelegramWelcomed(telegramUserID int64, source string) bool {
	res, err := s.db.Exec(`INSERT INTO telegram_welcomed(telegram_user_id,source)
		VALUES(?,?) ON CONFLICT(telegram_user_id) DO NOTHING`, telegramUserID, source)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

func (s *Server) telegramWelcomeText(name string) string {
	if name == "" {
		name = "there"
	}
	return fmt.Sprintf(`👋 <b>Sannu %s, welcome to KudiCircle!</b> 🇳🇬

Nigeria's social + freelancing marketplace with escrow, by MercuReal Tech Solutions.

🔎 <b>Verify before you trust</b> — paste any KC-TXN ID here
💼 /jobs · 🛍️ /services · 🧺 /market
🤖 Ask Kudi anything (English/Hausa) — just type
🔔 Link your account for escrow & proposal alerts: site → Security → Telegram
📣 Optional: @%s job alerts (+%d Kudi Points once, linked) — /channel

⚠️ Money is <b>test mode</b> for now — test credits only.`+telegramSafetyLine,
		tgEsc(name), telegramJobsChannelUsername(), channelFollowPoints, s.telegramBotUsername())
}

// channelWelcomePostText is the pinned-post welcome for the jobs
// channel (admin posts it with /welcome, then pins it in Telegram).
func (s *Server) channelWelcomePostText() string {
	return fmt.Sprintf(`👋 <b>Welcome to @%s!</b> 🇳🇬

New KudiCircle jobs land here first — apply before the crowd.

💼 Browse & apply: %s
🔎 Don't trust screenshots: verify any transaction free with @%s (/verify KC-TXN-…)
🤖 Questions? Ask Kudi in the bot (English/Hausa)
📣 Following is optional and free — mute anytime, no wahala

Hire safely with escrow. ⚠️ Money is currently <b>test mode</b> (test credits only). We will never ask for your password, OTP or bank details.`,
		telegramJobsChannelUsername(), telegramSiteBase(), s.telegramBotUsername())
}

// telegramWelcomeChannelPost: admin-only /welcome in private chat
// posts the welcome message to the jobs channel for pinning.
func (s *Server) telegramWelcomeChannelPost(ctx context.Context, msg *tgMessage, link *telegramLink) {
	if link == nil || !link.IsAdmin {
		_ = s.telegramSend(ctx, msg.Chat.ID, s.telegramWelcomeText(msg.From.FirstName), s.keyboardFor(link != nil, true))
		return
	}
	channel := telegramJobsChannel()
	if channel == "" {
		_ = s.telegramSend(ctx, msg.Chat.ID, "📣 Channel not configured yet (TELEGRAM_JOBS_CHANNEL_ID in telegram.env).", nil)
		return
	}
	var chatID any = channel
	if strings.HasPrefix(channel, "-") {
		var n int64
		if _, err := fmt.Sscan(channel, &n); err == nil {
			chatID = n
		}
	}
	_, err := s.telegramCall(ctx, "sendMessage", map[string]any{
		"chat_id": chatID, "text": s.channelWelcomePostText(), "parse_mode": "HTML",
		"disable_web_page_preview": true,
		"reply_markup": tgButtons(
			[]tgButton{tgURLBtn("💼 Browse jobs", telegramSiteBase()),
				tgURLBtn("🤖 Open bot", "https://t.me/"+s.telegramBotUsername())}),
	})
	if err != nil {
		_ = s.telegramSend(ctx, msg.Chat.ID, "❌ Could not post the welcome message — is the bot still a channel admin with post permission?", nil)
		return
	}
	s.recordAdminAudit(link.UserID, "telegram.channel_welcome_post", "telegram_channel", 0, channel)
	_ = s.telegramSend(ctx, msg.Chat.ID, "✅ Welcome message posted to @"+telegramJobsChannelUsername()+". Pin it in the channel so new subscribers see it first. 📌", nil)
}

// --- group / channel join welcomes ---

type tgChatMember struct {
	Status string  `json:"status"`
	User   *tgUser `json:"user"`
}

type tgChatMemberUpdate struct {
	Chat          tgChat       `json:"chat"`
	From          *tgUser      `json:"from"`
	OldChatMember tgChatMember `json:"old_chat_member"`
	NewChatMember tgChatMember `json:"new_chat_member"`
}

func isJoinTransition(oldStatus, newStatus string) bool {
	wasOut := oldStatus == "left" || oldStatus == "kicked" || oldStatus == ""
	isIn := newStatus == "member" || newStatus == "administrator" || newStatus == "creator" || newStatus == "restricted"
	return wasOut && isIn
}

// handleTelegramChatMember: channel subscribers + group members.
// Channel: DM welcome only when the user already started/linked the
// bot (Telegram forbids cold DMs); otherwise the pinned post is the
// welcome. Group: one short in-group welcome, rate-limited per chat.
func (s *Server) handleTelegramChatMember(ctx context.Context, upd *tgChatMemberUpdate, isMyChatMember bool) {
	if upd == nil || upd.NewChatMember.User == nil {
		return
	}
	joined := upd.NewChatMember.User
	if !isJoinTransition(upd.OldChatMember.Status, upd.NewChatMember.Status) {
		return
	}
	switch upd.Chat.Type {
	case "channel":
		if joined.IsBot {
			return
		}
		// Only our configured jobs channel.
		if telegramJobsChannel() == "" {
			return
		}
		link := s.telegramLinkFor(joined.ID)
		if link == nil {
			return // never started the bot: pinned post welcomes them
		}
		if !s.markTelegramWelcomed(joined.ID, "channel") {
			return
		}
		_ = s.telegramSend(ctx, link.ChatID,
			fmt.Sprintf("👋 <b>Welcome to @%s!</b> New jobs will alert you there first. 💼\n\nTap /channel to claim your +%d Kudi Points for following (once, score only).",
				telegramJobsChannelUsername(), channelFollowPoints),
			tgButtons([]tgButton{tgDataBtn(fmt.Sprintf("✅ Claim +%d pts", channelFollowPoints), "channel_claim"),
				tgDataBtn("💼 Jobs", "jobs")}))
	case "group", "supergroup":
		if isMyChatMember {
			// The bot itself was added: introduce, don't spam.
			if joined.IsBot && strings.EqualFold(joined.Username, s.telegramBotUsername()) {
				_ = s.telegramSend(ctx, upd.Chat.ID,
					fmt.Sprintf("👋 Sannu! I'm <b>@%s</b> — KudiCircle's bot. I can verify transactions (/verify KC-TXN-…), show /jobs, /market and /leaderboard here. I never read group chat and never ask for passwords/OTPs. 🛡️", s.telegramBotUsername()),
					s.keyboardFor(false, false))
			}
			return
		}
		if joined.IsBot {
			return
		}
		if !s.rateLimitAuth(fmt.Sprintf("tg-group-welcome:%d", upd.Chat.ID), 5, time.Hour) {
			return
		}
		name := tgEsc(joined.FirstName)
		if name == "" {
			name = "there"
		}
		mention := name
		if joined.Username != "" && tgUsernameRe.MatchString(joined.Username) {
			mention = "@" + joined.Username
		}
		_ = s.telegramSend(ctx, upd.Chat.ID,
			fmt.Sprintf("👋 Welcome %s! Verify deals before you trust them: /verify KC-TXN-… · Latest work: /jobs · Job alerts: @%s (optional)", mention, telegramJobsChannelUsername()),
			tgButtons([]tgButton{tgURLBtn("📣 Job alerts", telegramJobsChannelURL()),
				tgURLBtn("🌐 KudiCircle", telegramSiteBase())}))
	}
}

// handleTelegramNewMembers: new_chat_members service message in a
// group (covers groups where chat_member updates aren't delivered).
func (s *Server) handleTelegramNewMembers(ctx context.Context, msg *tgMessage) {
	if msg.Chat.Type != "group" && msg.Chat.Type != "supergroup" {
		return
	}
	for _, member := range msg.NewChatMembers {
		if member == nil {
			continue
		}
		s.handleTelegramChatMember(ctx, &tgChatMemberUpdate{
			Chat:          msg.Chat,
			OldChatMember: tgChatMember{Status: "left"},
			NewChatMember: tgChatMember{Status: "member", User: member},
		}, member.IsBot && strings.EqualFold(member.Username, s.telegramBotUsername()))
	}
}
