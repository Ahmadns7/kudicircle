package app

// Telegram admin commands (feature 12): /ops, /pending, /users —
// read-only aggregate counts for the linked admin in a private chat.
//
// Hard rules:
//   - Gate BEFORE any query: private chat only and the sender's
//     linked account must be an admin. Anyone else (unlinked,
//     non-admin, group/supergroup/channel) gets handled=false so
//     dispatch falls through to the generic unknown-command reply —
//     the commands' existence is never revealed.
//   - Aggregates only: no names, usernames, emails, amounts, entity
//     ids or user lists, ever. Interpolated strings (contract
//     statuses) go through tgEsc.
//   - Read-only forever: no approve/reject/moderate commands here;
//     actions stay in the web admin. Each successful use is
//     recorded via recordAdminAudit, same as other admin actions.
//   - Reply goes only to the requesting private chat (msg.Chat.ID).
//
// "Real user" below is agMarketplaceUser: not test, not banned, not
// deactivated, not a demo account. Counts reuse the adminDashboard
// queue definitions (adminops.go) where they overlap.

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

// handleTelegramAdminCommand handles /ops, /pending and /users.
// It returns false (without querying or replying) for any other
// command and for every non-admin / non-private caller, so the
// dispatcher can fall through to its generic unknown reply.
func (s *Server) handleTelegramAdminCommand(ctx context.Context, msg *tgMessage, cmd, arg string, private bool, link *telegramLink) bool {
	if cmd != "ops" && cmd != "pending" && cmd != "users" {
		return false
	}
	// Gate before queries: private chat + linked admin only.
	if !private || msg == nil || msg.From == nil || link == nil ||
		!link.IsAdmin || link.Banned || link.Deactivated {
		return false
	}
	var text string
	switch cmd {
	case "ops":
		text = s.telegramAdminOpsText()
	case "pending":
		text = s.telegramAdminPendingText()
	case "users":
		text = s.telegramAdminUsersText()
	}
	s.recordAdminAudit(link.UserID, "telegram.admin_"+cmd, "telegram_admin", link.UserID, "via bot private chat")
	if err := s.telegramSend(ctx, msg.Chat.ID, text, nil); err != nil {
		// telegramSend errors never carry the bot token.
		log.Printf("telegram admin /%s reply failed: %v", cmd, err)
	}
	return true
}

// tgAdminScalar runs a count query, returning 0 on any error (e.g. an
// optional table not migrated yet) — same pattern as adminDashboard.
func (s *Server) tgAdminScalar(query string, args ...any) int64 {
	var n int64
	_ = s.db.QueryRow(query, args...).Scan(&n)
	return n
}

// tgAdminOldest returns the oldest timestamp matching the query
// ("" when none / on error).
func (s *Server) tgAdminOldest(query string, args ...any) string {
	var oldest string
	_ = s.db.QueryRow(query, args...).Scan(&oldest)
	return oldest
}

// tgAdminAge formats the age of a SQLite datetime('now') timestamp
// (UTC, "2006-01-02 15:04:05") compactly; "—" when unknown.
func tgAdminAge(ts string) string {
	ts = strings.TrimSpace(ts)
	if ts == "" {
		return "—"
	}
	t, ok := parseDBTime(ts) // SQLite datetime('now'), UTC
	if !ok {
		var err error
		if t, err = time.Parse(time.RFC3339, ts); err != nil {
			return "—"
		}
	}
	d := time.Since(t)
	switch {
	case d < time.Hour:
		return "<1h"
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	}
}

func (s *Server) telegramAdminOpsText() string {
	real := agMarketplaceUser("u")
	var b strings.Builder
	b.WriteString("🛠️ <b>KudiCircle ops</b> (counts only)\n")
	fmt.Fprintf(&b, "👥 Real users: <b>%d</b> · signups 7d: %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM users u WHERE `+real),
		s.tgAdminScalar(`SELECT COUNT(*) FROM users u WHERE `+real+`
			AND u.created_at >= datetime('now','-7 days')`))
	fmt.Fprintf(&b, "💼 Open jobs (real clients): <b>%d</b>\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM jobs j JOIN users u ON u.id=j.client_id
			WHERE j.status='open' AND `+real))

	// Contracts by status (status strings escaped; no amounts).
	byStatus := map[string]int64{}
	if rows, err := s.db.Query(`SELECT status,COUNT(*) FROM contracts GROUP BY status`); err == nil {
		for rows.Next() {
			var status string
			var n int64
			if rows.Scan(&status, &n) == nil {
				byStatus[status] = n
			}
		}
		rows.Close()
	}
	if len(byStatus) == 0 {
		b.WriteString("📄 Contracts: none\n")
	} else {
		statuses := make([]string, 0, len(byStatus))
		for st := range byStatus {
			statuses = append(statuses, st)
		}
		sort.Strings(statuses)
		parts := make([]string, 0, len(statuses))
		for _, st := range statuses {
			parts = append(parts, fmt.Sprintf("%s %d", tgEsc(st), byStatus[st]))
		}
		fmt.Fprintf(&b, "📄 Contracts: %s\n", strings.Join(parts, " · "))
	}

	fmt.Fprintf(&b, "🚨 Ops unacked: sev3 %d · sev2 %d · sev1 %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM ops_events WHERE acked_at IS NULL AND severity=3`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM ops_events WHERE acked_at IS NULL AND severity=2`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM ops_events WHERE acked_at IS NULL AND severity=1`))
	fmt.Fprintf(&b, "🔗 Telegram-linked (real): %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM telegram_links l JOIN users u ON u.id=l.user_id WHERE `+real))
	fmt.Fprintf(&b, "📣 Channel posts: sent %d · failed %d · pending %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM telegram_channel_posts WHERE status='sent'`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM telegram_channel_posts WHERE status='failed'`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM telegram_channel_posts WHERE status='pending'`))
	fmt.Fprintf(&b, "📤 Telegram outbox pending: %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM telegram_outbox WHERE status='pending'`))
	b.WriteString("\n<i>Real = not test/banned/deactivated/demo. Read-only — actions stay in web admin. /pending · /users</i>")
	return b.String()
}

func (s *Server) telegramAdminPendingText() string {
	var b strings.Builder
	b.WriteString("⏳ <b>Pending queues</b> (counts only)\n")
	// Disputes have no disputed_at column; updated_at is when the
	// contract entered/was last touched in dispute (admin queue
	// orders by it too), so age is labelled as by last update.
	fmt.Fprintf(&b, "⚖️ Disputes open: <b>%d</b> · oldest %s (by last update)\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM contracts WHERE status='disputed'`),
		tgAdminAge(s.tgAdminOldest(`SELECT COALESCE(MIN(updated_at),'') FROM contracts WHERE status='disputed'`)))
	fmt.Fprintf(&b, "💸 Cashouts pending: <b>%d</b> · oldest %s\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM cashout_requests WHERE status='pending'`),
		tgAdminAge(s.tgAdminOldest(`SELECT COALESCE(MIN(created_at),'') FROM cashout_requests WHERE status='pending'`)))
	fmt.Fprintf(&b, "🚩 Reports open: %d · abuse flags open: %d · feedback open: %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM reports WHERE status='open'`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM abuse_flags WHERE status='open'`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM feedback_reports WHERE status='open'`))
	fmt.Fprintf(&b, "🎁 Flagged referrals (pending): %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM referrals WHERE flagged=1 AND status='pending'`))
	b.WriteString("\n<i>Read-only — approve/decide in web admin. /ops · /users</i>")
	return b.String()
}

func (s *Server) telegramAdminUsersText() string {
	real := agMarketplaceUser("u")
	var b strings.Builder
	b.WriteString("👥 <b>Users</b> (aggregates only)\n")
	fmt.Fprintf(&b, "Real: <b>%d</b> · test: %d · banned: %d · deactivated: %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM users u WHERE `+real),
		s.tgAdminScalar(`SELECT COUNT(*) FROM users WHERE is_test=1`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM users WHERE is_banned=1`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM users WHERE deactivated_at<>''`))
	fmt.Fprintf(&b, "✉️ Email-verified (real): %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM users u WHERE `+real+` AND u.email_verified=1`))
	fmt.Fprintf(&b, "🧑‍💻 Freelancer profiles (real): %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM freelancer_profiles fp JOIN users u ON u.id=fp.user_id WHERE `+real))
	fmt.Fprintf(&b, "🔗 Telegram-linked (real): %d\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM telegram_links l JOIN users u ON u.id=l.user_id WHERE `+real))
	fmt.Fprintf(&b, "🟢 Active 7d: %d · 14d: %d (real)\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM users u WHERE `+real+`
			AND u.last_seen<>'' AND u.last_seen >= datetime('now','-7 days')`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM users u WHERE `+real+`
			AND u.last_seen<>'' AND u.last_seen >= datetime('now','-14 days')`))
	fmt.Fprintf(&b, "🌱 Signups 7d: %d · 30d: %d (real)\n",
		s.tgAdminScalar(`SELECT COUNT(*) FROM users u WHERE `+real+`
			AND u.created_at >= datetime('now','-7 days')`),
		s.tgAdminScalar(`SELECT COUNT(*) FROM users u WHERE `+real+`
			AND u.created_at >= datetime('now','-30 days')`))
	b.WriteString("\n<i>Real = not test/banned/deactivated/demo; test/banned/deactivated are raw totals and can overlap. Active uses last_seen (updated on signed-in requests, cleared at sign-out), so it undercounts. /ops · /pending</i>")
	return b.String()
}
