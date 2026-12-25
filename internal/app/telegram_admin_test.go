package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func tgaExec(t *testing.T, s *Server, query string, args ...any) int64 {
	t.Helper()
	res, err := s.db.Exec(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// Admin /ops /pending /users: private+admin gate, aggregates only,
// no PII or amounts, audit recorded; non-admin/group/unlinked fall
// through (handled=false, nothing sent by the handler).
func TestTelegramAdminCommandsGateAndAggregates(t *testing.T) {
	s, _, fake := telegramSetup(t)

	var baseReal int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM users u WHERE ` + agMarketplaceUser("u")).Scan(&baseReal); err != nil {
		t.Fatal(err)
	}

	admin := tgaExec(t, s, `INSERT INTO users(email,name,password_hash,username,email_verified,is_admin,last_seen)
		VALUES('secret-admin@kudicircle.ng','Secret Admin Name','x','secretadmin',1,1,datetime('now'))`)
	member := tgaExec(t, s, `INSERT INTO users(email,name,password_hash,username,email_verified)
		VALUES('secret-member@kudicircle.ng','Secret Member Name','x','secretmember',1)`)
	other := tgaExec(t, s, `INSERT INTO users(email,name,password_hash,username)
		VALUES('secret-other@kudicircle.ng','Secret Other Name','x','secretother')`)
	tgaExec(t, s, `INSERT INTO telegram_links(user_id,telegram_user_id,chat_id) VALUES(?,777001,777001)`, admin)
	tgaExec(t, s, `INSERT INTO telegram_links(user_id,telegram_user_id,chat_id) VALUES(?,777002,777002)`, member)

	job1 := tgaExec(t, s, `INSERT INTO jobs(client_id,title,skills_json,budget_kobo,status)
		VALUES(?,'Secret Job Title','["Go"]',123456,'open')`, member)
	job2 := tgaExec(t, s, `INSERT INTO jobs(client_id,title,skills_json,budget_kobo,status)
		VALUES(?,'Another Secret Job','["Go"]',654321,'open')`, member)
	tgaExec(t, s, `INSERT INTO telegram_channel_posts(job_id,chat_id,status) VALUES(?,'@chan','sent')`, job1)
	tgaExec(t, s, `INSERT INTO telegram_channel_posts(job_id,chat_id,status) VALUES(?,'@chan','failed')`, job2)
	tgaExec(t, s, `INSERT INTO telegram_outbox(user_id,chat_id,kind,text,status)
		VALUES(?,777001,'job_alert','queued','pending')`, admin)
	tgaExec(t, s, `INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status,updated_at)
		VALUES('job',?,?,'Secret Contract',987654,1000,'disputed',datetime('now','-2 days'))`, member, other)
	tgaExec(t, s, `INSERT INTO cashout_requests(user_id,amount_kobo,fee_kobo,status,created_at)
		VALUES(?,876543,1000,'pending',datetime('now','-3 hours'))`, member)
	tgaExec(t, s, `INSERT INTO ops_events(id,type,severity,summary_code,needs,created_at)
		VALUES('evt_tga1','test',3,'x','investigate',datetime('now'))`)
	tgaExec(t, s, `INSERT INTO ops_events(id,type,severity,summary_code,needs,created_at,acked_at)
		VALUES('evt_tga2','test',2,'x','investigate',datetime('now'),datetime('now'))`)

	adminLink := s.telegramLinkFor(777001)
	memberLink := s.telegramLinkFor(777002)
	if adminLink == nil || !adminLink.IsAdmin {
		t.Fatalf("admin link=%+v want IsAdmin", adminLink)
	}
	if memberLink == nil || memberLink.IsAdmin {
		t.Fatalf("member link=%+v want non-admin", memberLink)
	}
	ctx := context.Background()
	adminMsg := &tgMessage{From: &tgUser{ID: 777001}, Chat: tgChat{ID: 777001, Type: "private"}, Text: "/ops"}
	memberMsg := &tgMessage{From: &tgUser{ID: 777002}, Chat: tgChat{ID: 777002, Type: "private"}, Text: "/ops"}
	groupMsg := &tgMessage{From: &tgUser{ID: 777001}, Chat: tgChat{ID: -100123, Type: "supergroup"}, Text: "/ops"}

	// Gate: non-admin, group, unlinked and unknown commands are not
	// handled and send nothing.
	for name, handled := range map[string]bool{
		"non-admin private": s.handleTelegramAdminCommand(ctx, memberMsg, "ops", "", true, memberLink),
		"admin group":       s.handleTelegramAdminCommand(ctx, groupMsg, "ops", "", false, adminLink),
		"unlinked private":  s.handleTelegramAdminCommand(ctx, memberMsg, "pending", "", true, nil),
		"unknown command":   s.handleTelegramAdminCommand(ctx, adminMsg, "approve", "", true, adminLink),
	} {
		if handled {
			t.Fatalf("%s: handled=true want false (fall through)", name)
		}
	}
	if n := len(fake.texts()); n != 0 {
		t.Fatalf("gate sent %d messages want 0: %v", n, fake.texts())
	}

	pii := []string{"Secret Admin", "Secret Member", "Secret Other", "secretadmin",
		"secretmember", "secret-admin@", "secret-member@", "Secret Job", "Secret Contract",
		"123456", "654321", "987654", "876543"}
	assertClean := func(cmd, text string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Fatalf("/%s missing %q in:\n%s", cmd, want, text)
			}
		}
		for _, bad := range pii {
			if strings.Contains(text, bad) {
				t.Fatalf("/%s leaks %q in:\n%s", cmd, bad, text)
			}
		}
	}

	if !s.handleTelegramAdminCommand(ctx, adminMsg, "ops", "", true, adminLink) {
		t.Fatal("/ops admin private: handled=false want true")
	}
	assertClean("ops", fake.lastText(),
		fmt.Sprintf("Real users: <b>%d</b>", baseReal+3),
		"Open jobs (real clients): <b>2</b>",
		"disputed 1",
		"sev3 1 · sev2 0 · sev1 0",
		"Telegram-linked (real): 2",
		"sent 1 · failed 1",
		"outbox pending: 1",
		"Real = not test/banned/deactivated/demo")

	if !s.handleTelegramAdminCommand(ctx, adminMsg, "pending", "", true, adminLink) {
		t.Fatal("/pending admin private: handled=false want true")
	}
	assertClean("pending", fake.lastText(),
		"Disputes open: <b>1</b>", "oldest 2d",
		"Cashouts pending: <b>1</b>", "oldest 3h",
		"Reports open: 0", "Flagged referrals (pending): 0")

	if !s.handleTelegramAdminCommand(ctx, adminMsg, "users", "", true, adminLink) {
		t.Fatal("/users admin private: handled=false want true")
	}
	assertClean("users", fake.lastText(),
		fmt.Sprintf("Real: <b>%d</b>", baseReal+3),
		"Email-verified (real): 2",
		"Telegram-linked (real): 2",
		"Active 7d: 1",
		"last_seen")

	// Each successful use audited; gated attempts were not.
	var audits int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM admin_audit_log
		WHERE admin_id=? AND action LIKE 'telegram.admin_%'`, admin).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 3 {
		t.Fatalf("admin audit rows=%d want 3", audits)
	}

	// Dispatch wiring: admin gets ops, non-admin gets only the
	// generic unknown reply (existence not revealed).
	before := len(fake.texts())
	s.dispatchTelegramCommand(ctx, adminMsg, "ops", "", true)
	if got := fake.texts()[before:]; len(got) != 1 || !strings.Contains(got[0], "KudiCircle ops") {
		t.Fatalf("dispatch admin /ops sent %v", got)
	}
	before = len(fake.texts())
	s.dispatchTelegramCommand(ctx, memberMsg, "ops", "", true)
	got := fake.texts()[before:]
	if len(got) != 1 || !strings.Contains(got[0], "I don't know that command") ||
		strings.Contains(got[0], "Real users") {
		t.Fatalf("dispatch non-admin /ops sent %v want generic unknown only", got)
	}
	// Group: admin command in a group sends nothing at all.
	before = len(fake.texts())
	s.dispatchTelegramCommand(ctx, groupMsg, "users", "", false)
	if n := len(fake.texts()) - before; n != 0 {
		t.Fatalf("dispatch group /users sent %d messages want 0", n)
	}
}
