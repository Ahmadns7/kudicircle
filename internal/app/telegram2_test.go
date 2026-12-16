package app

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

func tgSendRaw(t *testing.T, ts *httptest.Server, body map[string]any) int {
	t.Helper()
	tgUpdateSeq++
	body["update_id"] = tgUpdateSeq
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/telegram/webhook", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", "test-secret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	return res.StatusCode
}

func tgTapCallback(t *testing.T, ts *httptest.Server, tgID int64, data string) {
	t.Helper()
	tgSendRaw(t, ts, map[string]any{"callback_query": map[string]any{
		"id":   "cb1",
		"from": map[string]any{"id": tgID, "first_name": "Test"},
		"message": map[string]any{"message_id": 1,
			"chat": map[string]any{"id": tgID, "type": "private"}},
		"data": data,
	}})
}

func tgInline(t *testing.T, ts *httptest.Server, tgID int64, query string) {
	t.Helper()
	tgSendRaw(t, ts, map[string]any{"inline_query": map[string]any{
		"id": "iq1", "from": map[string]any{"id": tgID, "first_name": "Test"},
		"query": query,
	}})
}

func fakeInlineResults(t *testing.T, fake *fakeTelegram) []any {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for i := len(fake.calls) - 1; i >= 0; i-- {
		if fake.calls[i] == "answerInlineQuery" {
			res, _ := fake.payloads[i]["results"].([]any)
			return res
		}
	}
	t.Fatal("no answerInlineQuery call")
	return nil
}

func TestTelegramGroupMarketLeaderboardShare(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	owner := signup(t, ts, "seller@mail.ng", "Seller")
	if _, err := s.db.Exec(`INSERT INTO listings(seller_id,title,price_naira,category)
		VALUES(?,'Clean iPhone 12',250000,'electronics')`, owner.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,budget_kobo,status)
		VALUES(?,'Build a landing page',8000000,'open')`, owner.userID); err != nil {
		t.Fatal(err)
	}
	// Group-safe public commands work addressed to the bot.
	tgSendUpdate(t, ts, "test-secret", 555, "supergroup", "/market@KudiCircleBot electronics")
	if !strings.Contains(fake.lastText(), "Clean iPhone 12") || !strings.Contains(fake.lastText(), "250,000") {
		t.Fatalf("group market: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 555, "supergroup", "/market nonsense")
	if !strings.Contains(fake.lastText(), "Categories:") {
		t.Fatalf("market bad category: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 555, "supergroup", "/jobs@KudiCircleBot")
	if !strings.Contains(fake.lastText(), "Build a landing page") {
		t.Fatalf("group jobs: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 555, "supergroup", "/leaderboard")
	if !strings.Contains(fake.lastText(), "leaderboard") {
		t.Fatalf("group leaderboard: %q", fake.lastText())
	}
	// Daily is personal: refused in groups.
	tgSendUpdate(t, ts, "test-secret", 555, "supergroup", "/daily")
	if !strings.Contains(fake.lastText(), "personal") {
		t.Fatalf("group daily refusal: %q", fake.lastText())
	}
	// Share cards.
	var username string
	_ = s.db.QueryRow(`SELECT username FROM users WHERE id=?`, owner.userID).Scan(&username)
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/share profile @"+username)
	if !strings.Contains(fake.lastText(), "Seller") || !strings.Contains(fake.lastText(), "/@"+username) {
		t.Fatalf("share profile: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/share job 1")
	if !strings.Contains(fake.lastText(), "Build a landing page") {
		t.Fatalf("share job: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/share verify")
	if !strings.Contains(fake.lastText(), "Don't trust screenshots") {
		t.Fatalf("share verify: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/share profile @nobody_here_xyz")
	if !strings.Contains(fake.lastText(), "not found") {
		t.Fatalf("share missing profile: %q", fake.lastText())
	}
	// Channel status: non-admin sees coming-soon, no config leak.
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/channel")
	if !strings.Contains(fake.lastText(), "coming soon") {
		t.Fatalf("channel non-admin: %q", fake.lastText())
	}
}

func TestTelegramInlineMode(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	owner := signup(t, ts, "inline@mail.ng", "Inline Owner")
	if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,budget_kobo,status)
		VALUES(?,'Inline job title',5000000,'open')`, owner.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO ledger_transactions(kind,actor_id,gross_kobo,fee_kobo,reference)
		VALUES('escrow_fund',?,1000000,0,'KC-TXN-INLINEINLINEINLI')`, owner.userID); err != nil {
		t.Fatal(err)
	}
	tgInline(t, ts, 555, "jobs")
	res := fakeInlineResults(t, fake)
	raw, _ := json.Marshal(res)
	if !strings.Contains(string(raw), "Inline job title") {
		t.Fatalf("inline jobs: %s", raw)
	}
	tgInline(t, ts, 555, "KC-TXN-INLINEINLINEINLI")
	raw, _ = json.Marshal(fakeInlineResults(t, fake))
	if !strings.Contains(string(raw), "Genuine") {
		t.Fatalf("inline verify: %s", raw)
	}
	tgInline(t, ts, 555, "KC-TXN-AAAAAAAAAAAAAAAA")
	raw, _ = json.Marshal(fakeInlineResults(t, fake))
	if !strings.Contains(string(raw), "Could not verify") {
		t.Fatalf("inline verify miss: %s", raw)
	}
	tgInline(t, ts, 555, "")
	raw, _ = json.Marshal(fakeInlineResults(t, fake))
	if !strings.Contains(string(raw), "Verify a transaction") || !strings.Contains(string(raw), "Marketplace") {
		t.Fatalf("inline menu: %s", raw)
	}
	var username string
	_ = s.db.QueryRow(`SELECT username FROM users WHERE id=?`, owner.userID).Scan(&username)
	tgInline(t, ts, 555, "profile @"+username)
	raw, _ = json.Marshal(fakeInlineResults(t, fake))
	if !strings.Contains(string(raw), "Inline Owner") {
		t.Fatalf("inline profile: %s", raw)
	}
}

func TestTelegramDailyCheckinQuizIdempotent(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	lee := signup(t, ts, "daily@mail.ng", "Daily Tester")
	status, body := lee.do("POST", "/api/telegram/link-code", map[string]any{}, "")
	if status != 200 {
		t.Fatalf("link-code %d", status)
	}
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/start link_"+fmt.Sprint(body["code"]))
	// Unlinked daily prompts linking.
	tgSendUpdate(t, ts, "test-secret", 888, "private", "/daily")
	if !strings.Contains(fake.lastText(), "Link your KudiCircle account") {
		t.Fatalf("unlinked daily: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/daily")
	if !strings.Contains(fake.lastText(), "Checked in!") || !strings.Contains(fake.lastText(), "quiz") {
		t.Fatalf("daily: %q", fake.lastText())
	}
	// Second /daily: already checked in, no double points.
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/daily")
	if !strings.Contains(fake.lastText(), "already checked in") {
		t.Fatalf("daily again: %q", fake.lastText())
	}
	var checkinPts int
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(points),0) FROM kudi_points_ledger WHERE user_id=? AND kind='checkin'`, lee.userID).Scan(&checkinPts)
	if checkinPts != 10 {
		t.Fatalf("checkin points=%d want 10", checkinPts)
	}
	// Site check-in after bot check-in is also alreadyDone.
	status, body = lee.do("POST", "/api/fun/checkin", map[string]any{}, "")
	if status != 200 || body["alreadyDone"] != true {
		t.Fatalf("site checkin after bot: %d %v", status, body)
	}
	// Answer quiz via callback (correct), then again = already.
	q := funQuestionForDay(watToday(time.Now()))
	tgTapCallback(t, ts, 777, fmt.Sprintf("quiz:%d", q.Correct))
	if !strings.Contains(fake.lastText(), "Correct!") {
		t.Fatalf("quiz answer: %q", fake.lastText())
	}
	tgTapCallback(t, ts, 777, fmt.Sprintf("quiz:%d", q.Correct))
	if !strings.Contains(fake.lastText(), "Already answered") {
		t.Fatalf("quiz again: %q", fake.lastText())
	}
	var quizPts int
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(points),0) FROM kudi_points_ledger WHERE user_id=? AND kind='quiz'`, lee.userID).Scan(&quizPts)
	if quizPts != 15 {
		t.Fatalf("quiz points=%d want 15", quizPts)
	}
	// Leaderboard shows the scorer.
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/leaderboard")
	if !strings.Contains(fake.lastText(), "Daily Tester") {
		t.Fatalf("leaderboard: %q", fake.lastText())
	}
}

func TestTelegramChannelPostingGatedAndOnce(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	owner := signup(t, ts, "chan@mail.ng", "Chan Owner")
	res, err := s.db.Exec(`INSERT INTO jobs(client_id,title,skills_json,budget_kobo,status)
		VALUES(?,'Channel job','["Design","Logo"]',6000000,'open')`, owner.userID)
	if err != nil {
		t.Fatal(err)
	}
	jobID, _ := res.LastInsertId()
	// Unconfigured: no post, no row.
	t.Setenv("TELEGRAM_JOBS_CHANNEL_ID", "")
	s.telegramPostJobToChannel(jobID)
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM telegram_channel_posts`).Scan(&n)
	if n != 0 || len(fake.texts()) != 0 {
		t.Fatalf("unconfigured channel must not post (rows=%d msgs=%d)", n, len(fake.texts()))
	}
	// Invalid config value: still off.
	t.Setenv("TELEGRAM_JOBS_CHANNEL_ID", "not a channel!")
	s.telegramPostJobToChannel(jobID)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM telegram_channel_posts`).Scan(&n)
	if n != 0 {
		t.Fatal("invalid channel id must stay off")
	}
	// Configured: posts once with hashtags; second call deduped.
	t.Setenv("TELEGRAM_JOBS_CHANNEL_ID", "@KudiCircleJobs")
	s.telegramPostJobToChannel(jobID)
	s.telegramPostJobToChannel(jobID)
	if len(fake.texts()) != 1 || !strings.Contains(fake.lastText(), "Channel job") || !strings.Contains(fake.lastText(), "#Design") {
		t.Fatalf("channel post: %v", fake.texts())
	}
	fake.mu.Lock()
	chatID := fake.payloads[len(fake.payloads)-1]["chat_id"]
	fake.mu.Unlock()
	if chatID != "@KudiCircleJobs" {
		t.Fatalf("channel chat_id=%v", chatID)
	}
	var st string
	_ = s.db.QueryRow(`SELECT status FROM telegram_channel_posts WHERE job_id=?`, jobID).Scan(&st)
	if st != "sent" {
		t.Fatalf("channel post status=%q", st)
	}
	_ = ts
}

func makeInitData(botToken string, tgID int64, authDate int64) string {
	vals := url.Values{}
	vals.Set("auth_date", fmt.Sprint(authDate))
	vals.Set("query_id", "AAEtest")
	vals.Set("user", fmt.Sprintf(`{"id":%d,"first_name":"Test"}`, tgID))
	keys := []string{}
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"="+vals.Get(k))
	}
	secretMac := hmac.New(sha256.New, []byte("WebAppData"))
	secretMac.Write([]byte(botToken))
	mac := hmac.New(sha256.New, secretMac.Sum(nil))
	mac.Write([]byte(strings.Join(parts, "\n")))
	vals.Set("hash", hex.EncodeToString(mac.Sum(nil)))
	return vals.Encode()
}

func TestTelegramMiniAppAuth(t *testing.T) {
	s, ts, _ := telegramSetup(t)
	lee := signup(t, ts, "mini@mail.ng", "Mini Tester")
	now := time.Now().Unix()
	post := func(initData string) (int, map[string]any, []*http.Cookie) {
		raw, _ := json.Marshal(map[string]string{"initData": initData})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/telegram/miniapp/auth", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(res.Body).Decode(&body)
		return res.StatusCode, body, res.Cookies()
	}
	// Valid signature but unlinked Telegram: 403, no session.
	code, body, cookies := post(makeInitData("test-token", 4242, now))
	if code != 403 || body["linked"] != false || len(cookies) != 0 {
		t.Fatalf("unlinked miniapp: %d %v cookies=%d", code, body, len(cookies))
	}
	// Forged (wrong token) and stale initData rejected.
	if code, _, _ := post(makeInitData("wrong-token", 4242, now)); code != 401 {
		t.Fatalf("forged miniapp: %d", code)
	}
	if code, _, _ := post(makeInitData("test-token", 4242, now-7200)); code != 401 {
		t.Fatalf("stale miniapp: %d", code)
	}
	if code, _, _ := post("garbage"); code != 401 {
		t.Fatalf("garbage miniapp: %d", code)
	}
	// Link, then valid initData issues a working session.
	status, lbody := lee.do("POST", "/api/telegram/link-code", map[string]any{}, "")
	if status != 200 {
		t.Fatalf("link-code %d", status)
	}
	tgSendUpdate(t, ts, "test-secret", 4242, "private", "/start link_"+fmt.Sprint(lbody["code"]))
	code, body, cookies = post(makeInitData("test-token", 4242, now))
	if code != 200 || body["ok"] != true || len(cookies) == 0 {
		t.Fatalf("linked miniapp: %d %v cookies=%d", code, body, len(cookies))
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/me", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("/api/me with miniapp session: %d", res.StatusCode)
	}
	_ = s
}

func TestTelegramPublicLinkOptIn(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	owner := signup(t, ts, "optin@mail.ng", "Optin Owner")
	if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,budget_kobo,status)
		VALUES(?,'Optin job',5000000,'open')`, owner.userID); err != nil {
		t.Fatal(err)
	}
	var username string
	_ = s.db.QueryRow(`SELECT username FROM users WHERE id=?`, owner.userID).Scan(&username)
	// Unlinked: @username links to KudiCircle profile.
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/jobs")
	if !strings.Contains(fake.lastText(), `href="https://kudicircle.qd.je/@`+username+`"`) {
		t.Fatalf("unlinked job link: %q", fake.lastText())
	}
	// Link Telegram (tg username "tgtest" from test update): default
	// opt-in OFF, so still KudiCircle profile link.
	status, body := owner.do("POST", "/api/telegram/link-code", map[string]any{}, "")
	if status != 200 {
		t.Fatalf("link-code %d", status)
	}
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/start link_"+fmt.Sprint(body["code"]))
	status, body = owner.do("GET", "/api/telegram/status", nil, "")
	if status != 200 || body["publicLink"] != false {
		t.Fatalf("publicLink default: %d %v", status, body)
	}
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/jobs")
	if strings.Contains(fake.lastText(), "https://t.me/tgtest") {
		t.Fatalf("opt-in off must not expose Telegram: %q", fake.lastText())
	}
	// Opt in: now links to Telegram.
	status, _ = owner.do("POST", "/api/telegram/public-link", map[string]any{"enabled": true}, "")
	if status != 200 {
		t.Fatalf("public-link on: %d", status)
	}
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/jobs")
	if !strings.Contains(fake.lastText(), `href="https://t.me/tgtest"`) {
		t.Fatalf("opt-in on job link: %q", fake.lastText())
	}
	// Opt back out.
	status, _ = owner.do("POST", "/api/telegram/public-link", map[string]any{"enabled": false}, "")
	if status != 200 {
		t.Fatalf("public-link off: %d", status)
	}
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/jobs")
	if strings.Contains(fake.lastText(), "https://t.me/tgtest") {
		t.Fatalf("opt-out must hide Telegram again: %q", fake.lastText())
	}
}
