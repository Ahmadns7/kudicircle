package app

import (
	"context"
	"encoding/json"
	"testing"
)

// Menu merge: public commands preserved/deduped, admin commands
// appended once with canonical descriptions even if the default
// menu somehow already lists them.
func TestMergeTelegramAdminMenu(t *testing.T) {
	got := mergeTelegramAdminMenu([]tgBotCommand{
		{Command: "start", Description: "Welcome + menu"},
		{Command: "/help", Description: "All commands"},
		{Command: "help", Description: "duplicate"},
		{Command: "ops", Description: "stale public copy"},
		{Command: "", Description: "blank"},
	})
	want := []string{"start", "help", "ops", "pending", "users"}
	if len(got) != len(want) {
		t.Fatalf("merged=%+v want commands %v", got, want)
	}
	for i, name := range want {
		if got[i].Command != name {
			t.Fatalf("merged[%d]=%q want %q (all: %+v)", i, got[i].Command, name, got)
		}
	}
	if got[2].Description != telegramAdminMenuCommands[0].Description {
		t.Fatalf("ops description=%q want canonical %q", got[2].Description, telegramAdminMenuCommands[0].Description)
	}
}

// Registration targets admin-linked chats only, with chat scope;
// the default/public scope is never written. The fake Bot API
// returns {} for getMyCommands, so the fallback public menu is
// merged — admin menu must still contain start/help + admin trio.
func TestRegisterTelegramAdminMenusAdminChatScopeOnly(t *testing.T) {
	s, _, fake := telegramSetup(t)
	admin := tgaExec(t, s, `INSERT INTO users(email,name,password_hash,username,email_verified,is_admin)
		VALUES('menu-admin@kudicircle.ng','Menu Admin','x','menuadmin',1,1)`)
	member := tgaExec(t, s, `INSERT INTO users(email,name,password_hash,username,email_verified)
		VALUES('menu-member@kudicircle.ng','Menu Member','x','menumember',1)`)
	bannedAdmin := tgaExec(t, s, `INSERT INTO users(email,name,password_hash,username,email_verified,is_admin,is_banned)
		VALUES('menu-banned@kudicircle.ng','Menu Banned','x','menubanned',1,1,1)`)
	tgaExec(t, s, `INSERT INTO telegram_links(user_id,telegram_user_id,chat_id) VALUES(?,888001,888001)`, admin)
	tgaExec(t, s, `INSERT INTO telegram_links(user_id,telegram_user_id,chat_id) VALUES(?,888002,888002)`, member)
	tgaExec(t, s, `INSERT INTO telegram_links(user_id,telegram_user_id,chat_id) VALUES(?,888003,888003)`, bannedAdmin)

	s.registerTelegramAdminMenus(context.Background())

	fake.mu.Lock()
	defer fake.mu.Unlock()
	var sets []map[string]any
	for i, call := range fake.calls {
		if call == "setMyCommands" {
			sets = append(sets, fake.payloads[i])
		}
	}
	if len(sets) != 1 {
		t.Fatalf("setMyCommands calls=%d want exactly 1 (admin chat only); calls=%v", len(sets), fake.calls)
	}
	scope, _ := sets[0]["scope"].(map[string]any)
	if scope["type"] != "chat" || scope["chat_id"] != float64(888001) {
		t.Fatalf("scope=%v want chat/888001", scope)
	}
	raw, _ := json.Marshal(sets[0]["commands"])
	var cmds []tgBotCommand
	if err := json.Unmarshal(raw, &cmds); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, c := range cmds {
		if names[c.Command] {
			t.Fatalf("duplicate command %q in %v", c.Command, cmds)
		}
		names[c.Command] = true
	}
	for _, want := range []string{"start", "help", "jobs", "ops", "pending", "users"} {
		if !names[want] {
			t.Fatalf("admin menu missing %q: %v", want, cmds)
		}
	}
	// Admin trio appended last, in order.
	last := cmds[len(cmds)-3:]
	if last[0].Command != "ops" || last[1].Command != "pending" || last[2].Command != "users" {
		t.Fatalf("admin trio not last/in order: %v", last)
	}
}
