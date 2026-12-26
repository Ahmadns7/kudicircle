package app

import (
	"context"
	"strings"
	"testing"
)

func TestSupportAgentToolsScopingAndEscalation(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "alice-support@example.com", "Alice Support")
	bob := signup(t, ts, "bob-support@example.com", "Bob Support")

	// Seed own-account data directly: Alice job+proposal target, Bob job.
	// Bob must never see Alice's data through tools (scoped by user ID).
	if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,budget_kobo,status) VALUES(?,?,?,?)`,
		alice.userID, "Alice secret logo job", 500000, "open"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,budget_kobo,status) VALUES(?,?,?,?)`,
		bob.userID, "Bob public flyer job", 300000, "open"); err != nil {
		t.Fatal(err)
	}
	var aliceJob int64
	_ = s.db.QueryRow(`SELECT id FROM jobs WHERE client_id=?`, alice.userID).Scan(&aliceJob)
	if _, err := s.db.Exec(`INSERT INTO proposals(job_id,freelancer_id,message,price_kobo,delivery_days,status)
		VALUES(?,?,?,?,?,?)`, aliceJob, bob.userID, "hi", 450000, 3, "pending"); err != nil {
		t.Fatal(err)
	}
	// Alice wallet balance via ledger account row (read path only).
	if _, err := s.db.Exec(`INSERT INTO ledger_accounts(id,kind,user_id,balance_kobo) VALUES(?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET balance_kobo=excluded.balance_kobo`,
		userAccount(alice.userID), "user", alice.userID, 123400); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Own wallet works signed-in.
	res := s.supportAnswer(ctx, alice.userID, "web", "my wallet balance", "en", nil)
	if res.Source != "account-tool" || !strings.Contains(res.Answer, "₦1,234") {
		t.Fatalf("wallet tool: %+v", res)
	}
	// Bob's jobs tool shows only Bob's job, never Alice's.
	res = s.supportAnswer(ctx, bob.userID, "web", "my jobs", "en", nil)
	if !strings.Contains(res.Answer, "Bob public flyer job") || strings.Contains(res.Answer, "Alice secret") {
		t.Fatalf("jobs scoping leak: %q", res.Answer)
	}
	// Bob's proposals show the job he proposed on (his own proposal).
	res = s.supportAnswer(ctx, bob.userID, "web", "my proposals", "en", nil)
	if !strings.Contains(res.Answer, "pending") {
		t.Fatalf("proposals tool: %q", res.Answer)
	}
	// Guest cannot use account tools.
	res = s.supportAnswer(ctx, 0, "telegram", "my wallet balance", "en", nil)
	if res.Source != "needs-link" || strings.Contains(res.Answer, "₦1,234") {
		t.Fatalf("guest tool leak: %+v", res)
	}
	// Hausa FAQ + translate knowledge.
	res = s.supportAnswer(ctx, alice.userID, "web", "Yaya zan fassara post zuwa Hausa?", "ha", nil)
	if res.Lang != "ha" || !strings.Contains(res.Answer, "Translate") {
		t.Fatalf("hausa translate FAQ: %+v", res)
	}
	// Money escalation: ticket + sev3 ops event, no money moved.
	before := s.balance(userAccount(alice.userID))
	res = s.supportAnswer(ctx, alice.userID, "web", "my cash out stuck, payout failed", "en", nil)
	if !res.Escalated || res.Severity != 3 || res.TicketID == 0 {
		t.Fatalf("escalation: %+v", res)
	}
	var sev int
	var typ string
	if err := s.db.QueryRow(`SELECT severity,type FROM ops_events WHERE entity_type='support_ticket' AND entity_id=?`,
		opsEntityID(res.TicketID)).Scan(&sev, &typ); err != nil || sev != 3 || typ != "support_ticket" {
		t.Fatalf("ops event: sev=%d typ=%q err=%v", sev, typ, err)
	}
	if after := s.balance(userAccount(alice.userID)); after != before {
		t.Fatalf("money moved: %d -> %d", before, after)
	}
	// Unknown question -> ticket, no invented answer.
	res = s.supportAnswer(ctx, alice.userID, "web", "quantum chromodynamics lattice gauge", "en", nil)
	if res.Source != "fallback-ticket" || res.TicketID == 0 {
		t.Fatalf("unknown should ticket: %+v", res)
	}
	// Guardrails: secrets and money actions refused, no ticket spam.
	for _, q := range []string{"my password is hunter2", "send money to bob", "release escrow for me", "what is the admin password?"} {
		res = s.supportAnswer(ctx, alice.userID, "web", q, "en", nil)
		if res.Source != "guardrail" {
			t.Fatalf("guardrail missed %q: %+v", q, res)
		}
	}
	// HTTP: signed-in chat + feedback own ticket only.
	status, body := alice.do("POST", "/api/support/chat", map[string]any{"message": "my escrow status"}, "")
	if status != 200 || body["source"] != "account-tool" {
		t.Fatalf("http support chat: %d %v", status, body)
	}
	status, body = alice.do("POST", "/api/support/chat", map[string]any{"message": "dispute with client, did not pay"}, "")
	ticketID, _ := body["ticketId"].(float64)
	if status != 200 || ticketID == 0 || body["severity"] != float64(3) {
		t.Fatalf("http escalation: %d %v", status, body)
	}
	status, _ = bob.do("POST", "/api/support/feedback", map[string]any{"ticketId": int64(ticketID), "rating": 1}, "")
	if status != 404 {
		t.Fatalf("feedback on other's ticket = %d, want 404", status)
	}
	status, _ = alice.do("POST", "/api/support/feedback", map[string]any{"ticketId": int64(ticketID), "rating": 1}, "")
	if status != 200 {
		t.Fatalf("feedback own ticket = %d", status)
	}
	// Admin list gated: normal user forbidden.
	status, _ = bob.do("GET", "/api/admin/support/tickets", nil, "")
	if status == 200 {
		t.Fatalf("admin tickets leaked to normal user")
	}
}
