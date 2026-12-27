package app

import (
	"strings"
	"testing"
)

func channelPoints(t *testing.T, s *Server, userID int64) int {
	t.Helper()
	var pts int
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(points),0) FROM kudi_points_ledger
		WHERE user_id=? AND kind=?`, userID, channelFollowKind).Scan(&pts)
	return pts
}

func TestChannelFollowRewardFlow(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	t.Setenv("TELEGRAM_JOBS_CHANNEL_ID", "@KudiCircleJobs")
	user := signup(t, ts, "channel@mail.ng", "Channel User")

	// Optional onboarding step appears (configured), not done, and
	// core use is never blocked by it.
	_, body := user.do("GET", "/api/me/onboarding", nil, "")
	found := false
	for _, raw := range body["steps"].([]any) {
		step := raw.(map[string]any)
		if step["key"] == "follow_channel" {
			found = true
			if step["done"].(bool) {
				t.Fatal("follow_channel done before following")
			}
		}
	}
	if !found {
		t.Fatalf("follow_channel step missing: %v", body)
	}

	// Unlinked: friendly reason, no points.
	status, claim := user.do("POST", "/api/telegram/channel/claim", map[string]any{}, "")
	if status != 200 || claim["reason"] != "not_linked" || channelPoints(t, s, user.userID) != 0 {
		t.Fatalf("unlinked claim: %d %v", status, claim)
	}

	// Link Telegram; not a channel member yet.
	if _, err := s.db.Exec(`INSERT INTO telegram_links(user_id,telegram_user_id,chat_id,tg_username)
		VALUES(?,?,?,?)`, user.userID, 777001, 777001, "channeluser"); err != nil {
		t.Fatal(err)
	}
	fake.memberStatus = "left"
	_, claim = user.do("POST", "/api/telegram/channel/claim", map[string]any{}, "")
	if claim["reason"] != "not_member" || claim["awarded"].(bool) || channelPoints(t, s, user.userID) != 0 {
		t.Fatalf("not-member claim: %v", claim)
	}

	// Follow -> verified via getChatMember -> +25 once.
	fake.memberStatus = "member"
	_, claim = user.do("POST", "/api/telegram/channel/claim", map[string]any{}, "")
	if !claim["awarded"].(bool) || !claim["following"].(bool) || channelPoints(t, s, user.userID) != channelFollowPoints {
		t.Fatalf("member claim: %v points=%d", claim, channelPoints(t, s, user.userID))
	}
	// Repeat claim: already claimed, no double pay.
	_, claim = user.do("POST", "/api/telegram/channel/claim", map[string]any{}, "")
	if claim["awarded"].(bool) || !claim["alreadyClaimed"].(bool) || channelPoints(t, s, user.userID) != channelFollowPoints {
		t.Fatalf("repeat claim: %v points=%d", claim, channelPoints(t, s, user.userID))
	}
	// Onboarding step now done.
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	for _, raw := range body["steps"].([]any) {
		step := raw.(map[string]any)
		if step["key"] == "follow_channel" && !step["done"].(bool) {
			t.Fatalf("follow_channel not done after claim: %v", body)
		}
	}

	// Anti-farm: same Telegram relinked to a fresh account earns 0.
	other := signup(t, ts, "channel2@mail.ng", "Channel Two")
	if _, err := s.db.Exec(`DELETE FROM telegram_links WHERE user_id=?`, user.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO telegram_links(user_id,telegram_user_id,chat_id,tg_username)
		VALUES(?,?,?,?)`, other.userID, 777001, 777001, "channeluser"); err != nil {
		t.Fatal(err)
	}
	_, claim = other.do("POST", "/api/telegram/channel/claim", map[string]any{}, "")
	if claim["awarded"].(bool) || !claim["alreadyClaimed"].(bool) || channelPoints(t, s, other.userID) != 0 {
		t.Fatalf("relink farm claim: %v points=%d", claim, channelPoints(t, s, other.userID))
	}
}

func TestChannelFollowSkipAndBot(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	t.Setenv("TELEGRAM_JOBS_CHANNEL_ID", "-1005613763216")
	user := signup(t, ts, "skip@mail.ng", "Skip User")
	if _, err := s.db.Exec(`INSERT INTO telegram_links(user_id,telegram_user_id,chat_id,tg_username)
		VALUES(?,?,?,?)`, user.userID, 777002, 777002, "skipuser"); err != nil {
		t.Fatal(err)
	}
	// Bot /channel shows the optional promo with claim button.
	tgSendUpdate(t, ts, "test-secret", 777002, "private", "/channel")
	promoSeen := false
	for _, text := range fake.texts() {
		if strings.Contains(text, "KudiCircleJobs") && strings.Contains(text, "optional") {
			promoSeen = true
		}
	}
	if !promoSeen {
		t.Fatalf("channel promo missing: %q", fake.texts())
	}
	// Skip via site: step disappears, nothing blocked.
	status, body := user.do("POST", "/api/me/onboarding/skip-channel", nil, "")
	if status != 200 {
		t.Fatalf("skip-channel: %d %v", status, body)
	}
	for _, raw := range body["steps"].([]any) {
		if raw.(map[string]any)["key"] == "follow_channel" {
			t.Fatalf("follow_channel still shown after skip: %v", body)
		}
	}
	// Skipping never forfeits the offer: bot claim still pays once.
	// Scan all texts, not lastText: the async self-notification
	// ("+ 25 Kudi Points…") races the bot reply, so order varies.
	fake.memberStatus = "administrator"
	tgTapCallback(t, ts, 777002, "channel_claim")
	claimSeen := false
	for _, text := range fake.texts() {
		if strings.Contains(text, "+25 Kudi Points") {
			claimSeen = true
		}
	}
	if !claimSeen || channelPoints(t, s, user.userID) != channelFollowPoints {
		t.Fatalf("bot claim: %q points=%d", fake.texts(), channelPoints(t, s, user.userID))
	}
	// Group /channel is a light public nudge, no personal claim.
	before := len(fake.texts())
	tgSendUpdate(t, ts, "test-secret", 999, "supergroup", "/channel@KudiCircleBot")
	groupSeen := false
	for _, text := range fake.texts()[before:] {
		if strings.Contains(text, "Job alerts") {
			groupSeen = true
		}
	}
	if !groupSeen {
		t.Fatalf("group channel: %q", fake.texts()[before:])
	}
}
