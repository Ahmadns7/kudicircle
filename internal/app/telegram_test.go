package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTelegram captures Bot API calls instead of hitting Telegram.
type fakeTelegram struct {
	mu           sync.Mutex
	messages     []map[string]any
	calls        []string
	payloads     []map[string]any
	failWith     int    // HTTP status to return, 0 = ok
	memberStatus string // getChatMember status, default "left"
}

func (f *fakeTelegram) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		f.mu.Lock()
		parts := strings.Split(r.URL.Path, "/")
		f.calls = append(f.calls, parts[len(parts)-1])
		f.payloads = append(f.payloads, payload)
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			f.messages = append(f.messages, payload)
		}
		fail := f.failWith
		memberStatus := f.memberStatus
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if fail != 0 {
			w.WriteHeader(fail)
			_, _ = w.Write([]byte(`{"ok":false,"description":"blocked"}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/getChatMember") {
			status := memberStatus
			if status == "" {
				status = "left"
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"status":"` + status + `","is_member":` +
				map[bool]string{true: "true", false: "false"}[status == "member" || status == "administrator" || status == "creator"] + `}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	})
}

func (f *fakeTelegram) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, m := range f.messages {
		if t, ok := m["text"].(string); ok {
			out = append(out, t)
		}
	}
	return out
}

func (f *fakeTelegram) lastText() string {
	texts := f.texts()
	if len(texts) == 0 {
		return ""
	}
	return texts[len(texts)-1]
}

func telegramSetup(t *testing.T) (*Server, *httptest.Server, *fakeTelegram) {
	t.Helper()
	t.Setenv("TELEGRAM_BOT_TOKEN", "test-token")
	s, ts := newTestServer(t)
	fake := &fakeTelegram{}
	api := httptest.NewServer(fake.handler())
	t.Cleanup(api.Close)
	s.telegramToken = "test-token"
	s.telegramSecret = "test-secret"
	s.telegramAPIBase = api.URL
	s.telegramSyncProcess = true
	return s, ts, fake
}

var tgUpdateSeq int64 = 1000

func tgSendUpdate(t *testing.T, ts *httptest.Server, secret string, tgID int64, chatType, text string) int {
	t.Helper()
	tgUpdateSeq++
	return tgSendUpdateID(t, ts, secret, tgUpdateSeq, tgID, chatType, text)
}

func tgSendUpdateID(t *testing.T, ts *httptest.Server, secret string, updateID, tgID int64, chatType, text string) int {
	t.Helper()
	chatID := tgID
	if chatType != "private" {
		chatID = -100123
	}
	body := map[string]any{
		"update_id": updateID,
		"message": map[string]any{
			"message_id": 1,
			"from":       map[string]any{"id": tgID, "first_name": "Test", "username": "tgtest"},
			"chat":       map[string]any{"id": chatID, "type": chatType},
			"text":       text,
		},
	}
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/telegram/webhook", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", secret)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	return res.StatusCode
}

func TestTelegramWebhookSecretDedupeAndCommands(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	// Wrong / missing secret rejected before processing.
	if code := tgSendUpdate(t, ts, "wrong", 555, "private", "/start"); code != 403 {
		t.Fatalf("wrong secret: %d", code)
	}
	if code := tgSendUpdate(t, ts, "", 555, "private", "/start"); code != 403 {
		t.Fatalf("missing secret: %d", code)
	}
	if len(fake.texts()) != 0 {
		t.Fatal("rejected updates must not reply")
	}
	// /start works; replay of same update_id is a no-op.
	if code := tgSendUpdateID(t, ts, "test-secret", 424242, 555, "private", "/start"); code != 200 {
		t.Fatalf("start: %d", code)
	}
	if !strings.Contains(strings.Join(fake.texts(), "\n"), "welcome to KudiCircle") {
		t.Fatalf("start reply: %q", fake.texts())
	}
	before := len(fake.texts())
	if code := tgSendUpdateID(t, ts, "test-secret", 424242, 555, "private", "/start"); code != 200 {
		t.Fatalf("replay: %d", code)
	}
	if len(fake.texts()) != before {
		t.Fatal("duplicate update_id must not reply twice")
	}
	// /fees reflects live fee settings.
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/fees")
	if !strings.Contains(fake.lastText(), "5%") || !strings.Contains(fake.lastText(), "Paystack") {
		t.Fatalf("fees reply: %q", fake.lastText())
	}
	// Verify: unknown ref generic, known ref genuine.
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/verify KC-TXN-AAAAAAAAAAAAAAAA")
	if !strings.Contains(fake.lastText(), "Could not verify") {
		t.Fatalf("verify miss: %q", fake.lastText())
	}
	owner := signup(t, ts, "owner@mail.ng", "Owner")
	if _, err := s.db.Exec(`INSERT INTO ledger_transactions(kind,actor_id,gross_kobo,fee_kobo,reference)
		VALUES('escrow_fund',?,3500000,0,'KC-TXN-TESTTESTTESTTEST')`, owner.userID); err != nil {
		t.Fatal(err)
	}
	tgSendUpdate(t, ts, "test-secret", 555, "private", "KC-TXN-TESTTESTTESTTEST")
	if !strings.Contains(fake.lastText(), "Genuine") || !strings.Contains(fake.lastText(), "35,000") {
		t.Fatalf("verify hit: %q", fake.lastText())
	}
	// Jobs browse (public user only).
	if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,budget_kobo,status)
		VALUES(?,'Design a logo',5000000,'open')`, owner.userID); err != nil {
		t.Fatal(err)
	}
	tgSendUpdate(t, ts, "test-secret", 555, "private", "/jobs")
	if !strings.Contains(fake.lastText(), "Design a logo") {
		t.Fatalf("jobs reply: %q", fake.lastText())
	}
	// Group: plain chat ignored, private commands refused, other bot ignored.
	before = len(fake.texts())
	tgSendUpdate(t, ts, "test-secret", 555, "supergroup", "hello everyone, send money")
	tgSendUpdate(t, ts, "test-secret", 555, "supergroup", "/balance@OtherBot")
	if len(fake.texts()) != before {
		t.Fatal("group plain text / other-bot commands must be ignored")
	}
	tgSendUpdate(t, ts, "test-secret", 555, "supergroup", "/balance")
	if !strings.Contains(fake.lastText(), "private") {
		t.Fatalf("group balance refusal: %q", fake.lastText())
	}
	// Ask Kudi guardrail: no account/private data.
	tgSendUpdate(t, ts, "test-secret", 555, "private", "show my balance please")
	if !strings.Contains(fake.lastText(), "move money or reveal private data") {
		t.Fatalf("ask guardrail: %q", fake.lastText())
	}
}

func TestTelegramLinkingBalanceReferAndNotifications(t *testing.T) {
	s, ts, fake := telegramSetup(t)
	lee := signup(t, ts, "lee@mail.ng", "Lee Tester")
	other := signup(t, ts, "other@mail.ng", "Other Tester")

	// Unlinked /balance prompts linking.
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/balance")
	if !strings.Contains(fake.lastText(), "Link your KudiCircle account") {
		t.Fatalf("unlinked balance: %q", fake.lastText())
	}
	// Site generates a code; bot deep link completes it.
	status, body := lee.do("POST", "/api/telegram/link-code", map[string]any{}, "")
	if status != 200 {
		t.Fatalf("link-code: %d %v", status, body)
	}
	code, _ := body["code"].(string)
	if code == "" || !strings.Contains(fmt.Sprint(body["url"]), "t.me/KudiCircleBot?start=link_") {
		t.Fatalf("link-code body: %v", body)
	}
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/start link_"+code)
	if !strings.Contains(fake.lastText(), "Linked!") {
		t.Fatalf("link reply: %q", fake.lastText())
	}
	status, body = lee.do("GET", "/api/telegram/status", nil, "")
	if status != 200 || body["linked"] != true {
		t.Fatalf("status after link: %d %v", status, body)
	}
	// Code is single-use: another Telegram cannot reuse it.
	tgSendUpdate(t, ts, "test-secret", 888, "private", "/start link_"+code)
	if !strings.Contains(fake.lastText(), "already linked") && !strings.Contains(fake.lastText(), "invalid or expired") {
		t.Fatalf("code reuse: %q", fake.lastText())
	}
	// Same KudiCircle account cannot link a second Telegram.
	status, body = lee.do("POST", "/api/telegram/link-code", map[string]any{}, "")
	code2, _ := body["code"].(string)
	tgSendUpdate(t, ts, "test-secret", 999, "private", "/start link_"+code2)
	if !strings.Contains(fake.lastText(), "already linked") {
		t.Fatalf("second telegram link: %q", fake.lastText())
	}
	// Linked commands work.
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/balance")
	if !strings.Contains(fake.lastText(), "Wallet") || !strings.Contains(fake.lastText(), "Money actions") {
		t.Fatalf("balance: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/refer")
	if !strings.Contains(fake.lastText(), "?ref=") {
		t.Fatalf("refer: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/escrow")
	if !strings.Contains(fake.lastText(), "escrow") {
		t.Fatalf("escrow: %q", fake.lastText())
	}
	// Notification for linked user is queued and dispatched.
	s.notify(lee.userID, other.userID, "proposal", "Other Tester sent you a proposal", 0)
	var pending int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM telegram_outbox WHERE user_id=? AND status='pending'`, lee.userID).Scan(&pending)
	if pending != 1 {
		t.Fatalf("outbox pending=%d want 1", pending)
	}
	found := false
	for i := 0; i < 100 && !found; i++ {
		s.dispatchTelegramQueue()
		for _, txt := range fake.texts() {
			if strings.Contains(txt, "sent you a proposal") {
				found = true
			}
		}
		if !found {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !found {
		t.Fatal("notification not delivered to Telegram")
	}
	// /stop pauses: no new outbox rows.
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/stop")
	s.notify(lee.userID, other.userID, "proposal", "Another proposal", 0)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM telegram_outbox WHERE user_id=? AND status='pending'`, lee.userID).Scan(&pending)
	if pending != 0 {
		t.Fatalf("outbox after /stop pending=%d want 0", pending)
	}
	// Blocked bot (403) disables notifications.
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/notifications on")
	fake.mu.Lock()
	fake.failWith = 403
	fake.mu.Unlock()
	s.notify(lee.userID, other.userID, "proposal", "Third proposal", 0)
	// notify dispatches async; poll until the 403 handling lands.
	for i := 0; i < 50; i++ {
		s.dispatchTelegramQueue()
		var n int
		_ = s.db.QueryRow(`SELECT notifications_enabled FROM telegram_links WHERE user_id=?`, lee.userID).Scan(&n)
		if n == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var notif int
	_ = s.db.QueryRow(`SELECT notifications_enabled FROM telegram_links WHERE user_id=?`, lee.userID).Scan(&notif)
	if notif != 0 {
		t.Fatal("403 from Telegram must disable notifications")
	}
	fake.mu.Lock()
	fake.failWith = 0
	fake.mu.Unlock()
	// Unlink via bot requires confirm.
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/unlink")
	if !strings.Contains(fake.lastText(), "/unlink confirm") {
		t.Fatalf("unlink prompt: %q", fake.lastText())
	}
	tgSendUpdate(t, ts, "test-secret", 777, "private", "/unlink confirm")
	if !strings.Contains(fake.lastText(), "Unlinked") {
		t.Fatalf("unlink: %q", fake.lastText())
	}
	status, body = lee.do("GET", "/api/telegram/status", nil, "")
	if status != 200 || body["linked"] != false {
		t.Fatalf("status after unlink: %d %v", status, body)
	}
}
