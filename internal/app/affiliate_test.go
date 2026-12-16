package app

import (
	"strings"
	"testing"
)

func TestAffiliateLinksAttributionAndCommission(t *testing.T) {
	s, ts, _ := telegramSetup(t)
	referrer := signup(t, ts, "aff@mail.ng", "Affiliate")
	referee := signup(t, ts, "referee@mail.ng", "Referee")

	status, body := referrer.do("GET", "/api/affiliate", nil, "")
	if status != 200 {
		t.Fatalf("affiliate: %d %v", status, body)
	}
	links := body["links"].(map[string]any)
	for _, key := range []string{"site", "bot", "miniApp", "channel"} {
		if links[key] == nil || links[key] == "" {
			t.Fatalf("missing affiliate link %s: %v", key, links)
		}
	}
	if !strings.Contains(links["miniApp"].(string), "startapp=ref_") {
		t.Fatalf("miniApp link: %v", links["miniApp"])
	}
	if body["terms"].(map[string]any)["starsEnabled"].(bool) {
		t.Fatal("Stars must be disabled by default")
	}
	code := body["code"].(string)

	// Mini App attribution for a young account creates the referral.
	s.attributeAffiliateCode(referee.userID, "Referee", "ref_"+code, "telegram_miniapp")
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM referrals WHERE referrer_id=? AND referee_id=?`,
		referrer.userID, referee.userID).Scan(&n)
	if n != 1 {
		t.Fatalf("referral rows = %d, want 1", n)
	}
	// Self-attribution never creates anything.
	s.attributeAffiliateCode(referrer.userID, "Affiliate", "ref_"+code, "telegram_miniapp")
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM referrals WHERE referee_id=?`, referrer.userID).Scan(&n)
	if n != 0 {
		t.Fatalf("self referral rows = %d, want 0", n)
	}

	// Commission: 25% of platform revenue, idempotent by ref, capped.
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := recordAffiliateCommissionTx(tx, referee.userID, "contract", "test", 100000, "contract:1:referee:x"); err != nil {
		t.Fatal(err)
	}
	if err := recordAffiliateCommissionTx(tx, referee.userID, "contract", "test", 100000, "contract:1:referee:x"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var commission int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(commission_kobo),0) FROM affiliate_events
		WHERE referrer_id=? AND event='contract'`, referrer.userID).Scan(&commission)
	if commission != 25000 {
		t.Fatalf("commission = %d kobo, want 25000 (25%% of ₦1,000 revenue)", commission)
	}
}

func TestTelegramWelcomeAndStarsDeclined(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	t.Setenv("TELEGRAM_JOBS_CHANNEL_ID", "-1005613763216")

	// First /start: welcome + optional channel promo. Second: normal.
	tgSendUpdate(t, ts, "test-secret", 888001, "private", "/start")
	joined := strings.Join(fake.texts(), "\n")
	if !strings.Contains(joined, "welcome to KudiCircle") || !strings.Contains(joined, "KudiCircleJobs") {
		t.Fatalf("first start welcome missing: %q", joined)
	}
	before := len(fake.texts())
	tgSendUpdate(t, ts, "test-secret", 888001, "private", "/start")
	if len(fake.texts()) != before+1 {
		t.Fatalf("second start should send one message, got %d new", len(fake.texts())-before)
	}

	// Group join welcome (service message).
	tgSendRaw(t, ts, map[string]any{"message": map[string]any{
		"message_id":       2,
		"from":             map[string]any{"id": 888002, "first_name": "Ada"},
		"chat":             map[string]any{"id": -100123, "type": "supergroup"},
		"new_chat_members": []any{map[string]any{"id": 888002, "first_name": "Ada", "username": "ada_ng"}},
	}})
	if !strings.Contains(fake.lastText(), "Welcome @ada_ng") {
		t.Fatalf("group welcome: %q", fake.lastText())
	}

	// Channel subscriber who never started/linked bot: no cold DM.
	before = len(fake.texts())
	tgSendRaw(t, ts, map[string]any{"chat_member": map[string]any{
		"chat":            map[string]any{"id": -1005613763216, "type": "channel"},
		"from":            map[string]any{"id": 888003, "first_name": "Bola"},
		"old_chat_member": map[string]any{"status": "left", "user": map[string]any{"id": 888003, "first_name": "Bola"}},
		"new_chat_member": map[string]any{"status": "member", "user": map[string]any{"id": 888003, "first_name": "Bola"}},
	}})
	if len(fake.texts()) != before {
		t.Fatal("cold DM sent to channel subscriber who never started bot")
	}

	// Linked subscriber: DM welcome with claim, once only.
	user := signup(t, ts, "welcome@mail.ng", "Welcome User")
	if _, err := s.db.Exec(`INSERT INTO telegram_links(user_id,telegram_user_id,chat_id,tg_username)
		VALUES(?,?,?,?)`, user.userID, 888004, 888004, "welcomeuser"); err != nil {
		t.Fatal(err)
	}
	join := func() {
		tgSendRaw(t, ts, map[string]any{"chat_member": map[string]any{
			"chat":            map[string]any{"id": -1005613763216, "type": "channel"},
			"from":            map[string]any{"id": 888004, "first_name": "Welcome"},
			"old_chat_member": map[string]any{"status": "left", "user": map[string]any{"id": 888004, "first_name": "Welcome"}},
			"new_chat_member": map[string]any{"status": "member", "user": map[string]any{"id": 888004, "first_name": "Welcome"}},
		}})
	}
	join()
	if !strings.Contains(fake.lastText(), "Welcome to @KudiCircleJobs") {
		t.Fatalf("linked channel welcome: %q", fake.lastText())
	}
	before = len(fake.texts())
	join()
	if len(fake.texts()) != before {
		t.Fatal("channel welcome sent twice")
	}

	// Stars pre-checkout declined while disabled (no real charges).
	tgSendRaw(t, ts, map[string]any{"pre_checkout_query": map[string]any{
		"id": "pc1", "from": map[string]any{"id": 888004, "first_name": "Welcome"},
		"currency": "XTR", "total_amount": 100, "invoice_payload": "aff_X_test",
	}})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	found := false
	for i, call := range fake.calls {
		if call == "answerPreCheckoutQuery" {
			found = true
			if fake.payloads[i]["ok"].(bool) {
				t.Fatal("Stars checkout approved while disabled")
			}
		}
	}
	if !found {
		t.Fatal("pre_checkout_query not answered")
	}
}
