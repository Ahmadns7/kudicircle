package app

// Telegram bot command menu registration.
//
// The public command menu (default scope) is owned by BotFather /
// whatever set it last; this code never overwrites it. At startup
// (and after a new account link) it reads the live default menu,
// appends the admin-only commands, and registers the merged list
// scoped to each admin-linked private chat only
// (BotCommandScopeChat). Public users therefore never see
// /ops /pending /users in their menu, and the handler gate in
// telegram_admin.go stays the real enforcement either way.
//
// Best-effort and idempotent: any failure logs and returns; it
// never blocks boot, linking, or money paths. setMyCommands is
// silent — no message is sent to anyone.

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"
)

type tgBotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// telegramAdminMenuCommands are appended only to admin chat scope.
// Descriptions match the aggregate output of telegram_admin.go.
var telegramAdminMenuCommands = []tgBotCommand{
	{Command: "ops", Description: "Ops status: users, contracts, pending queues"},
	{Command: "pending", Description: "Pending cash-outs, disputes, reports"},
	{Command: "users", Description: "User counts, verified, signups, activity"},
}

// telegramPublicMenuFallback mirrors the live default menu verified
// 25 Dec 2026. It is used only if getMyCommands fails or returns
// empty, so an admin chat never loses the public commands. The
// default scope itself is never written by this code.
var telegramPublicMenuFallback = []tgBotCommand{
	{Command: "start", Description: "Welcome + menu"},
	{Command: "help", Description: "All commands"},
	{Command: "verify", Description: "Verify a KC-TXN transaction"},
	{Command: "jobs", Description: "Latest open jobs"},
	{Command: "services", Description: "Freelancer services"},
	{Command: "market", Description: "Marketplace listings"},
	{Command: "channel", Description: "Job alerts channel +25 pts"},
	{Command: "daily", Description: "Check-in + quiz"},
	{Command: "leaderboard", Description: "Kudi Points leaderboard"},
	{Command: "affiliate", Description: "Affiliate & referral links"},
	{Command: "refer", Description: "Refer & earn"},
	{Command: "balance", Description: "Wallet (linked)"},
	{Command: "escrow", Description: "Escrow status (linked)"},
	{Command: "fees", Description: "Current fees"},
	{Command: "ask", Description: "Ask Kudi (EN/Hausa)"},
	{Command: "support", Description: "Support agent (EN/Hausa)"},
	{Command: "link", Description: "Link your account"},
	{Command: "stop", Description: "Pause notifications"},
}

// mergeTelegramAdminMenu returns public commands (deduped, admin
// command names stripped so descriptions stay canonical) followed
// by the admin commands.
func mergeTelegramAdminMenu(public []tgBotCommand) []tgBotCommand {
	admin := map[string]bool{}
	for _, c := range telegramAdminMenuCommands {
		admin[c.Command] = true
	}
	seen := map[string]bool{}
	out := make([]tgBotCommand, 0, len(public)+len(telegramAdminMenuCommands))
	for _, c := range public {
		name := strings.TrimSpace(strings.TrimPrefix(c.Command, "/"))
		if name == "" || admin[name] || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, tgBotCommand{Command: name, Description: c.Description})
	}
	return append(out, telegramAdminMenuCommands...)
}

// registerTelegramAdminMenus registers the merged menu scoped to
// every admin-linked private chat. Safe to call repeatedly.
func (s *Server) registerTelegramAdminMenus(ctx context.Context) {
	if strings.TrimSpace(s.telegramToken) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	public := telegramPublicMenuFallback
	if raw, err := s.telegramCall(ctx, "getMyCommands", map[string]any{}); err == nil {
		var live []tgBotCommand
		if json.Unmarshal(raw, &live) == nil && len(live) > 0 {
			public = live
		}
	} else {
		log.Printf("telegram menu: getMyCommands failed, using fallback public menu: %v", err)
	}
	commands := mergeTelegramAdminMenu(public)

	rows, err := s.db.Query(`SELECT DISTINCT l.chat_id
		FROM telegram_links l JOIN users u ON u.id=l.user_id
		WHERE u.is_admin=1 AND u.is_banned=0 AND COALESCE(u.deactivated_at,'')=''`)
	if err != nil {
		log.Printf("telegram menu: admin link query failed: %v", err)
		return
	}
	var chatIDs []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil && id != 0 {
			chatIDs = append(chatIDs, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Printf("telegram menu: admin link rows failed: %v", err)
		return
	}

	ok := 0
	for _, chatID := range chatIDs {
		_, err := s.telegramCall(ctx, "setMyCommands", map[string]any{
			"commands": commands,
			"scope":    map[string]any{"type": "chat", "chat_id": chatID},
		})
		if err != nil {
			// Chat id intentionally not logged.
			log.Printf("telegram menu: setMyCommands for admin chat failed: %v", err)
			continue
		}
		ok++
	}
	if len(chatIDs) > 0 {
		log.Printf("telegram menu: admin commands registered for %d/%d admin chat(s)", ok, len(chatIDs))
	}
}

// startTelegramMenuRegistration registers after a short delay so
// boot and health checks are never slowed by Telegram latency.
func (s *Server) startTelegramMenuRegistration() {
	go func() {
		time.Sleep(10 * time.Second)
		s.registerTelegramAdminMenus(context.Background())
	}()
}
