package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The KB is the bot's memory. These tests fail when a shipped feature
// area loses coverage, stale test-mode money copy returns, or EN/HA
// routing breaks — update support_kb.json in the same PR as features.
func TestSupportKBCoverageAndMoneyLive(t *testing.T) {
	required := []string{"what", "money-live", "maintenance", "users-count", "fees", "deposit", "cashout", "wallet", "escrow", "dispute", "protect", "jobs", "services", "contracts", "verify-txn", "invoice", "referral", "plans", "verification-badge", "badges", "signup", "login", "security", "profile", "friends", "messages", "calls", "groups", "posts-stories", "marketplace", "translate", "language", "telegram", "aikikudi", "notifications", "privacy-data", "safety-rules", "ratings", "support", "ask-kudi-voice", "identity-verification", "demo-content", "admin", "data-saver"}
	byID := map[string]kbEntry{}
	for _, e := range assistantKB {
		byID[e.ID] = e
		if len([]rune(e.EN)) < 120 || len([]rune(e.HA)) < 100 {
			t.Fatalf("entry %s too thin EN=%d HA=%d", e.ID, len([]rune(e.EN)), len([]rune(e.HA)))
		}
		joined := strings.ToLower(e.EN + " " + e.HA)
		for _, stale := range []string{"not yet. kudicircle's wallet", "currently run in test", "bai fara ba tukuna", "an shirya (bai fara", "planned, not live", "payments are not live"} {
			if strings.Contains(joined, stale) {
				t.Fatalf("entry %s has stale copy %q", e.ID, stale)
			}
		}
	}
	for _, id := range required {
		if _, ok := byID[id]; !ok {
			t.Fatalf("support KB missing required entry %s", id)
		}
	}
	if supportKBVersion == "" || supportKBUpdatedAt == "" {
		t.Fatal("KB version/date missing")
	}
	// Money-live distinction: KudiCircle live, AikiKudi test credits.
	if !strings.Contains(byID["money-live"].EN, "not test mode") || !strings.Contains(byID["aikikudi"].EN, "test credits") {
		t.Fatal("money-live / AikiKudi distinction missing")
	}
}

func TestSupportKBRoutingENHA(t *testing.T) {
	s, _ := newTestServer(t)
	cases := []struct{ q, lang, topic, want string }{
		{"Is the money real or test mode?", "en", "money-live", "live"},
		{"Kuɗin na gaske ne ko test mode?", "ha", "money-live", "Paystack"},
		{"How do I deposit money?", "en", "deposit", "₦100"},
		{"Yaya zan saka kuɗi?", "ha", "deposit", "Paystack"},
		{"How do I cash out to my bank?", "en", "cashout", "₦500"},
		{"Yaya zan cire kuɗi zuwa banki?", "ha", "cashout", "admin"},
		{"How does escrow work?", "en", "escrow", "5%"},
		{"Yaya escrow ke aiki?", "ha", "escrow", "5%"},
		{"How does referral earning work?", "en", "referral", "never withdrawable"},
		{"Yaya referral ke ba da lada?", "ha", "referral", "Kudi Credit"},
		{"How does Translate work?", "en", "translate", "Pidgin"},
		{"Yaya Translate ke aiki?", "ha", "translate", "Yoruba"},
		{"What is AikiKudi at /earn?", "en", "aikikudi", "test credits"},
		{"Menene AikiKudi a /earn?", "ha", "aikikudi", "test credits"},
		{"How many real users does KudiCircle have?", "en", "users-count", "real registered users"},
		{"Is KudiCircle in maintenance or test mode now?", "en", "maintenance", "off"},
		{"Where do I find friends and friend requests?", "en", "friends", "Find friends"},
		{"Ina zan nemo abokai da bukatun abota?", "ha", "friends", "Nemo abokai"},
		{"Why is Ask Kudi audio not working?", "en", "ask-kudi-voice", "Listen"},
		{"Me ya sa sautin Ask Kudi ba ya aiki?", "ha", "ask-kudi-voice", "Saurara"},
		{"How do NIN verification tiers work?", "en", "identity-verification", "not switched on yet"},
		{"Yaya matakan tabbatar da NIN ke aiki?", "ha", "identity-verification", "bai kunna ba tukuna"},
	}
	for _, c := range cases {
		res := s.supportAnswer(context.Background(), 0, "web", c.q, c.lang, nil)
		// Guest FAQ path: supportAnswer with user 0 still answers KB
		// (account tools are the gated part).
		if res.Topic != c.topic || !strings.Contains(res.Answer, c.want) {
			t.Fatalf("%q topic=%q answer=%q, want topic %s containing %q", c.q, res.Topic, res.Answer, c.topic, c.want)
		}
		if strings.Contains(res.Answer, "{") {
			t.Fatalf("%q unfilled placeholder: %q", c.q, res.Answer)
		}
	}
}

func TestSupportKBDynamicFeesAndHelpSameSource(t *testing.T) {
	s, ts := newTestServer(t)
	if _, err := s.db.Exec(`UPDATE fee_settings SET commission_bps=700,deposit_bps=200,cashout_flat_kobo=15000 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	res := s.supportAnswer(context.Background(), 0, "web", "What fees does KudiCircle charge?", "en", nil)
	for _, want := range []string{"7%", "2%", "₦150", "Paystack"} {
		if !strings.Contains(res.Answer, want) {
			t.Fatalf("dynamic fees missing %q: %q", want, res.Answer)
		}
	}
	// Help FAQ is generated from the same KB, with live fees filled.
	resp, err := http.Get(ts.URL + "/api/public/help?q=wallet%20real%20money")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Articles  []helpArticle `json:"articles"`
		KBVersion string        `json:"kbVersion"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.KBVersion != supportKBVersion || len(out.Articles) == 0 {
		t.Fatalf("help kbVersion=%q articles=%d", out.KBVersion, len(out.Articles))
	}
	joined := ""
	for _, a := range out.Articles {
		joined += a.Question + " " + a.Answer + "\n"
	}
	if strings.Contains(strings.ToLower(joined), "not yet") || !strings.Contains(joined, "live") {
		t.Fatalf("help still stale: %q", joined)
	}
	// Admin KB version endpoint is gated.
	_ = signup(t, ts, "kb-admin@example.com", "KB Admin") // first signup is admin
	user := signup(t, ts, "kb-user@example.com", "KB User")
	if status, _ := user.do("GET", "/api/admin/support/kb", nil, ""); status == 200 {
		t.Fatal("admin KB endpoint leaked to normal user")
	}
}

// Exhaustive QA 27 Dec 2026: every canonical question routes to its
// own topic EN+HA, quick chips work, paraphrases found live route
// correctly, informational dispute/scam questions do NOT open sev3
// tickets, and unknowns fall back instead of guessing.
func TestSupportExhaustiveQA(t *testing.T) {
	s, ts := newTestServer(t)
	qa := signup(t, ts, "qa-exhaustive@example.com", "QA Exhaustive")
	for _, e := range assistantKB {
		for _, c := range []struct{ q, lang string }{{e.QuestionEN, "en"}, {e.QuestionHA, "ha"}} {
			res := s.supportAnswer(context.Background(), qa.userID, "web", c.q, c.lang, nil)
			if res.Topic != e.ID {
				t.Fatalf("canonical %s %q -> topic %q source %q", e.ID, c.q, res.Topic, res.Source)
			}
			if res.TicketID != 0 {
				t.Fatalf("canonical %s %q opened ticket %d", e.ID, c.q, res.TicketID)
			}
			if strings.Contains(res.Answer, "{") {
				t.Fatalf("canonical %s unfilled placeholder: %q", e.ID, res.Answer)
			}
		}
	}
	cases := []struct{ q, lang, topic string }{
		{"Matsayin escrow dina", "ha", "escrow"},
		{"Cash out ya makale", "ha", "cashout"},
		{"Menene cajin kuɗi?", "ha", "fees"},
		{"Yaya zan ɗauki freelancer?", "ha", "jobs"},
		{"How do I open a dispute?", "en", "dispute"},
		{"How do I avoid scams?", "en", "safety-rules"},
		{"add funds to wallet", "en", "deposit"},
		{"find work", "en", "jobs"},
		{"verify my email", "en", "verification-badge"},
		{"blue tick", "en", "verification-badge"},
		{"rate freelancer", "en", "ratings"},
		{"demo jobs real", "en", "demo-content"},
		{"What is AikiKudi at /earn?", "", "aikikudi"},
		{"kungiya", "ha", "groups"},
		{"change my password", "en", "security"},
		{"featured job cost", "en", "plans"},
		{"sell item", "en", "marketplace"},
	}
	for _, c := range cases {
		res := s.supportAnswer(context.Background(), qa.userID, "web", c.q, c.lang, nil)
		if res.Topic != c.topic || res.TicketID != 0 {
			t.Fatalf("%q -> topic %q ticket %d, want %s no ticket (%q)", c.q, res.Topic, res.TicketID, c.topic, res.Answer)
		}
	}
	// AikiKudi asked in English must answer English (lang detect).
	if res := s.supportAnswer(context.Background(), qa.userID, "web", "What is AikiKudi at /earn?", "", nil); res.Lang != "en" || !strings.Contains(res.Answer, "test credits") {
		t.Fatalf("aikikudi lang: %+v", res)
	}
	// Unknowns fall back with ticket, never a guessed topic.
	for _, q := range []string{"weather in kano", "who won football", "quantum physics lattice"} {
		res := s.supportAnswer(context.Background(), qa.userID, "web", q, "en", nil)
		if res.Source != "fallback-ticket" {
			t.Fatalf("unknown %q -> %q %q, want fallback-ticket", q, res.Source, res.Topic)
		}
	}
	// Real harm still escalates sev3.
	res := s.supportAnswer(context.Background(), qa.userID, "web", "client disappeared and did not pay me", "en", nil)
	if !res.Escalated || res.Severity != 3 || res.TicketID == 0 {
		t.Fatalf("harm escalation: %+v", res)
	}
}
