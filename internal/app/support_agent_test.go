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
	// Cash-out stuck with NO cash-out on account: own status (none
	// found) + live steps, NO ticket, never contracts.
	before := s.balance(userAccount(alice.userID))
	res = s.supportAnswer(ctx, alice.userID, "web", "Cash out stuck", "en", nil)
	if res.Escalated || res.TicketID != 0 || res.Topic != "cashout" ||
		!strings.Contains(res.Answer, "no cash-out request found") ||
		!strings.Contains(res.Answer, "₦500") || !strings.Contains(res.Answer, "₦100") ||
		!strings.Contains(res.Answer, "admin approval") ||
		strings.Contains(res.Answer, "contract") && strings.Contains(res.Answer, "Alice secret") {
		t.Fatalf("cashout none-found routing: %+v", res)
	}
	// Hausa stuck, still none: Hausa status + steps, no ticket.
	res = s.supportAnswer(ctx, alice.userID, "web", "Cire kuɗi ya makale", "ha", nil)
	if res.Lang != "ha" || res.TicketID != 0 ||
		!strings.Contains(res.Answer, "ba a sami buƙatar cash-out ba") ||
		!strings.Contains(res.Answer, "₦500") {
		t.Fatalf("hausa cashout routing: %+v", res)
	}
	// Guest: steps + sign-in prompt, no account data, no ticket.
	res = s.supportAnswer(ctx, 0, "telegram", "withdrawal pending", "en", nil)
	if res.TicketID != 0 || !strings.Contains(res.Answer, "sign in") ||
		!strings.Contains(res.Answer, "₦500") {
		t.Fatalf("guest cashout routing: %+v", res)
	}
	// Insisting with none found DOES escalate sev3.
	res = s.supportAnswer(ctx, alice.userID, "web", "cash out stuck, open ticket", "en", nil)
	if !res.Escalated || res.Severity != 3 || res.TicketID == 0 {
		t.Fatalf("cashout insist escalation: %+v", res)
	}
	// Actual pending cash-out: own status shown + sev3 ticket + ops.
	if _, err := s.db.Exec(`INSERT INTO cashout_requests(user_id,amount_kobo,fee_kobo,status)
		VALUES(?,?,?,'pending')`, alice.userID, 200000, 10000); err != nil {
		t.Fatal(err)
	}
	res = s.supportAnswer(ctx, alice.userID, "web", "my cash out stuck, payout failed", "en", nil)
	if !res.Escalated || res.Severity != 3 || res.TicketID == 0 ||
		!strings.Contains(res.Answer, "₦2,000") || !strings.Contains(res.Answer, "pending") ||
		strings.Contains(res.Answer, "Alice secret") {
		t.Fatalf("pending cashout escalation: %+v", res)
	}
	var sev int
	var typ string
	if err := s.db.QueryRow(`SELECT severity,type FROM ops_events WHERE entity_type='support_ticket' AND entity_id=?`,
		opsEntityID(res.TicketID)).Scan(&sev, &typ); err != nil || sev != 3 || typ != "support_ticket" {
		t.Fatalf("ops event: sev=%d typ=%q err=%v", sev, typ, err)
	}
	// Scoping: Bob has no cash-out; Alice's pending never leaks to him.
	res = s.supportAnswer(ctx, bob.userID, "web", "cash out stuck", "en", nil)
	if res.TicketID != 0 || strings.Contains(res.Answer, "₦2,000") ||
		!strings.Contains(res.Answer, "no cash-out request found") {
		t.Fatalf("cashout scoping leak: %+v", res)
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
