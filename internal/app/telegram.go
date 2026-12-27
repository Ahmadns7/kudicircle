package app

// Telegram bot Phase 1 (see docs / telegram plan): webhook bot inside
// the existing Go server. Telegram is the doorway, KudiCircle is the
// house: the bot verifies, browses, answers (Ask Kudi) and notifies.
// It never collects passwords/OTPs and never moves money — /balance
// and /escrow are read-only views for linked accounts.
//
// Security: webhook secret header verified constant-time before the
// body is parsed; update_id dedupe; per-Telegram-user rate limits;
// account linking only via hashed, single-use, 10-minute deep-link
// codes generated in a signed-in session; callback payloads are
// opaque and re-authorized on every tap; bot token only from the
// server environment, never logged (Bot API URLs contain it, so
// errors are scrubbed before logging).

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func (s *Server) migrateTelegram() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS telegram_links(
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  telegram_user_id INTEGER NOT NULL UNIQUE,
  chat_id INTEGER NOT NULL,
  tg_username TEXT NOT NULL DEFAULT '',
  language TEXT NOT NULL DEFAULT '',
  notifications_enabled INTEGER NOT NULL DEFAULT 1,
  linked_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS telegram_link_codes(
  code_hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at TEXT NOT NULL,
  used_at TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_tg_link_codes_user ON telegram_link_codes(user_id,created_at);
CREATE TABLE IF NOT EXISTS telegram_updates(
  update_id INTEGER PRIMARY KEY,
  received_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS telegram_outbox(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  notification_id INTEGER NOT NULL DEFAULT 0,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  chat_id INTEGER NOT NULL,
  kind TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  attempts INTEGER NOT NULL DEFAULT 0,
  next_attempt_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  sent_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_tg_outbox_pending ON telegram_outbox(status,next_attempt_at,id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_tg_outbox_notification ON telegram_outbox(notification_id) WHERE notification_id>0;`)
	return err
}

func (s *Server) telegramEnabled() bool {
	return strings.TrimSpace(s.telegramToken) != "" && strings.TrimSpace(s.telegramSecret) != ""
}

func (s *Server) telegramBotUsername() string {
	if v := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")); v != "" {
		return strings.TrimPrefix(v, "@")
	}
	return "KudiCircleBot"
}

// telegramSiteBase is the canonical public base for links sent in
// chat (no request context there).
func telegramSiteBase() string {
	if v := strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://kudicircle.qd.je"
}

func (s *Server) registerTelegramRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/telegram/webhook", s.telegramWebhook)
	mux.HandleFunc("GET /api/telegram/status", s.requireAuth(s.telegramStatus))
	mux.HandleFunc("POST /api/telegram/link-code", s.requireAuth(s.telegramLinkCode))
	mux.HandleFunc("DELETE /api/telegram/link", s.requireAuth(s.telegramUnlinkSite))
	mux.HandleFunc("POST /api/telegram/notifications", s.requireAuth(s.telegramNotificationsToggle))
	mux.HandleFunc("POST /api/telegram/miniapp/auth", s.telegramMiniAppAuth)
	mux.HandleFunc("POST /api/telegram/public-link", s.requireAuth(s.telegramPublicLinkToggle))
	mux.HandleFunc("POST /api/telegram/channel/claim", s.requireAuth(s.telegramChannelClaim))
}

// --- site-side linking API ---

func (s *Server) telegramStatus(w http.ResponseWriter, r *http.Request, user *User) {
	out := map[string]any{
		"enabled":               strings.TrimSpace(s.telegramToken) != "",
		"botUsername":           s.telegramBotUsername(),
		"linked":                false,
		"jobsChannelConfigured": telegramJobsChannel() != "",
		"channel":               s.channelFollowState(user.ID),
	}
	var tgUsername, linkedAt string
	var notif, publicLink int
	err := s.db.QueryRow(`SELECT tg_username,notifications_enabled,linked_at,public_link
		FROM telegram_links WHERE user_id=?`, user.ID).Scan(&tgUsername, &notif, &linkedAt, &publicLink)
	if err == nil {
		out["linked"] = true
		out["tgUsername"] = tgUsername
		out["notificationsEnabled"] = notif == 1
		out["publicLink"] = publicLink == 1
		out["linkedAt"] = linkedAt
	}
	writeJSON(w, 200, out)
}

const telegramLinkCodeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func newTelegramLinkCode() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	out := make([]byte, 16)
	for i, b := range raw {
		out[i] = telegramLinkCodeAlphabet[int(b)%len(telegramLinkCodeAlphabet)]
	}
	return string(out), nil
}

func telegramCodeHash(code string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return hex.EncodeToString(sum[:])
}

func (s *Server) telegramLinkCode(w http.ResponseWriter, r *http.Request, user *User) {
	if strings.TrimSpace(s.telegramToken) == "" {
		fail(w, 503, "Telegram linking is not available yet")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("tg-link-code:%d", user.ID), 10, time.Hour) {
		failTooMany(w, 60, "too many link codes — please wait")
		return
	}
	code, err := newTelegramLinkCode()
	if err != nil {
		fail(w, 500, "could not create a link code")
		return
	}
	// One live code per user: invalidate older unused codes.
	_, _ = s.db.Exec(`UPDATE telegram_link_codes SET used_at=datetime('now')
		WHERE user_id=? AND used_at=''`, user.ID)
	expires := time.Now().UTC().Add(10 * time.Minute)
	if _, err := s.db.Exec(`INSERT INTO telegram_link_codes(code_hash,user_id,expires_at)
		VALUES(?,?,?)`, telegramCodeHash(code), user.ID, expires.Format("2006-01-02 15:04:05")); err != nil {
		fail(w, 500, "could not create a link code")
		return
	}
	writeJSON(w, 200, map[string]any{
		"code":      code,
		"url":       "https://t.me/" + s.telegramBotUsername() + "?start=link_" + code,
		"expiresAt": expires.Format(time.RFC3339),
	})
}

func (s *Server) telegramUnlinkSite(w http.ResponseWriter, r *http.Request, user *User) {
	res, err := s.db.Exec(`DELETE FROM telegram_links WHERE user_id=?`, user.ID)
	if err != nil {
		fail(w, 500, "could not unlink Telegram")
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.recordAdminAudit(user.ID, "telegram.unlink", "user", user.ID, "via site", r)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) telegramNotificationsToggle(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	v := 0
	if in.Enabled {
		v = 1
	}
	res, err := s.db.Exec(`UPDATE telegram_links SET notifications_enabled=? WHERE user_id=?`, v, user.ID)
	if err != nil {
		fail(w, 500, "could not update Telegram notifications")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "Telegram is not linked")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true, "enabled": in.Enabled})
}

// --- Bot API client (hand-rolled, stdlib only) ---

type tgButton struct {
	Text   string    `json:"text"`
	URL    string    `json:"url,omitempty"`
	Data   string    `json:"callback_data,omitempty"`
	WebApp *tgWebApp `json:"web_app,omitempty"`
	Switch string    `json:"switch_inline_query,omitempty"`
}

type tgWebApp struct {
	URL string `json:"url"`
}

type tgKeyboard struct {
	InlineKeyboard [][]tgButton `json:"inline_keyboard"`
}

func tgButtons(rows ...[]tgButton) *tgKeyboard {
	if len(rows) == 0 {
		return nil
	}
	return &tgKeyboard{InlineKeyboard: rows}
}

func tgURLBtn(text, url string) tgButton   { return tgButton{Text: text, URL: url} }
func tgDataBtn(text, data string) tgButton { return tgButton{Text: text, Data: data} }
func tgWebAppBtn(text, url string) tgButton {
	return tgButton{Text: text, WebApp: &tgWebApp{URL: url}}
}
func tgSwitchBtn(text, query string) tgButton { return tgButton{Text: text, Switch: query} }

// telegramAPIError never carries the request URL (it contains the
// bot token), only Telegram's own description / status.
type telegramAPIError struct {
	Status     int
	RetryAfter int
	Desc       string
}

func (e *telegramAPIError) Error() string {
	return fmt.Sprintf("telegram api %d: %s", e.Status, e.Desc)
}

func (s *Server) telegramCall(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if strings.TrimSpace(s.telegramToken) == "" {
		return nil, &telegramAPIError{Status: 0, Desc: "bot not configured"}
	}
	base := strings.TrimRight(s.telegramAPIBase, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/bot"+s.telegramToken+"/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, &telegramAPIError{Desc: "request build failed"}
	}
	req.Header.Set("Content-Type", "application/json")
	client := s.telegramHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		// err may embed the URL (with token): never propagate it.
		return nil, &telegramAPIError{Desc: "network error"}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var env struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &telegramAPIError{Status: resp.StatusCode, Desc: "bad response"}
	}
	if !env.OK {
		return nil, &telegramAPIError{Status: resp.StatusCode, RetryAfter: env.Parameters.RetryAfter, Desc: env.Description}
	}
	return env.Result, nil
}

func (s *Server) telegramSend(ctx context.Context, chatID int64, text string, kb *tgKeyboard) error {
	if len([]rune(text)) > 4000 {
		text = string([]rune(text)[:4000])
	}
	payload := map[string]any{
		"chat_id": chatID, "text": text, "parse_mode": "HTML",
		"disable_web_page_preview": true,
	}
	if kb != nil {
		payload["reply_markup"] = kb
	}
	_, err := s.telegramCall(ctx, "sendMessage", payload)
	return err
}

func tgEsc(s string) string { return html.EscapeString(s) }

// --- webhook ---

type tgUser struct {
	ID           int64  `json:"id"`
	IsBot        bool   `json:"is_bot"`
	FirstName    string `json:"first_name"`
	Username     string `json:"username"`
	LanguageCode string `json:"language_code"`
}

type tgChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"` // private|group|supergroup|channel
}

type tgMessage struct {
	MessageID         int64                `json:"message_id"`
	From              *tgUser              `json:"from"`
	Chat              tgChat               `json:"chat"`
	Text              string               `json:"text"`
	NewChatMembers    []*tgUser            `json:"new_chat_members"`
	SuccessfulPayment *tgSuccessfulPayment `json:"successful_payment"`
}

type tgCallback struct {
	ID      string     `json:"id"`
	From    *tgUser    `json:"from"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
}

type tgUpdate struct {
	UpdateID      int64               `json:"update_id"`
	Message       *tgMessage          `json:"message"`
	CallbackQuery *tgCallback         `json:"callback_query"`
	InlineQuery   *tgInlineQuery      `json:"inline_query"`
	ChatMember    *tgChatMemberUpdate `json:"chat_member"`
	MyChatMember  *tgChatMemberUpdate `json:"my_chat_member"`
	PreCheckout   *tgPreCheckout      `json:"pre_checkout_query"`
}

func (s *Server) telegramWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.telegramEnabled() {
		fail(w, 503, "telegram bot not configured")
		return
	}
	got := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.telegramSecret)) != 1 {
		fail(w, 403, "forbidden")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		fail(w, 400, "bad request")
		return
	}
	var upd tgUpdate
	if err := json.Unmarshal(raw, &upd); err != nil || upd.UpdateID == 0 {
		// Acknowledge malformed updates so Telegram stops retrying.
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO telegram_updates(update_id) VALUES(?)`, upd.UpdateID)
	if err != nil {
		fail(w, 500, "error")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeJSON(w, 200, map[string]bool{"ok": true}) // duplicate / replay
		return
	}
	// Prune dedupe rows opportunistically (keep ~30 days).
	_, _ = s.db.Exec(`DELETE FROM telegram_updates WHERE received_at < datetime('now','-30 days')`)
	if s.telegramSyncProcess {
		s.processTelegramUpdate(upd)
	} else {
		go s.processTelegramUpdate(upd)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- update handling ---

type telegramLink struct {
	UserID        int64
	TelegramID    int64
	ChatID        int64
	Notifications bool
	Name          string
	Username      string
	Banned        bool
	Deactivated   bool
	IsAdmin       bool
}

func (s *Server) telegramLinkFor(telegramID int64) *telegramLink {
	var l telegramLink
	var notif, banned, isAdmin int
	var deactivatedAt string
	err := s.db.QueryRow(`SELECT l.user_id,l.telegram_user_id,l.chat_id,l.notifications_enabled,
		u.name,u.username,u.is_banned,COALESCE(u.deactivated_at,''),u.is_admin
		FROM telegram_links l JOIN users u ON u.id=l.user_id
		WHERE l.telegram_user_id=?`, telegramID).
		Scan(&l.UserID, &l.TelegramID, &l.ChatID, &notif, &l.Name, &l.Username, &banned, &deactivatedAt, &isAdmin)
	if err != nil {
		return nil
	}
	l.Notifications = notif == 1
	l.Banned = banned == 1
	l.Deactivated = deactivatedAt != ""
	l.IsAdmin = isAdmin == 1
	return &l
}

func (s *Server) processTelegramUpdate(upd tgUpdate) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("telegram: update %d panic recovered", upd.UpdateID)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if upd.PreCheckout != nil {
		s.handleTelegramPreCheckout(ctx, upd.PreCheckout)
		return
	}
	if upd.ChatMember != nil {
		s.handleTelegramChatMember(ctx, upd.ChatMember, false)
		return
	}
	if upd.MyChatMember != nil {
		s.handleTelegramChatMember(ctx, upd.MyChatMember, true)
		return
	}
	if upd.InlineQuery != nil {
		s.handleTelegramInline(ctx, upd.InlineQuery)
		return
	}
	if upd.CallbackQuery != nil && upd.CallbackQuery.From != nil && !upd.CallbackQuery.From.IsBot {
		s.handleTelegramCallback(ctx, upd.CallbackQuery)
		return
	}
	msg := upd.Message
	if msg == nil {
		return
	}
	if len(msg.NewChatMembers) > 0 {
		s.handleTelegramNewMembers(ctx, msg)
		return
	}
	if msg.From == nil || msg.From.IsBot {
		return
	}
	if msg.SuccessfulPayment != nil {
		s.handleTelegramSuccessfulPayment(ctx, msg)
		return
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}
	private := msg.Chat.Type == "private"
	// Rate limit per Telegram user (commands + chat).
	if !s.rateLimitAuth(fmt.Sprintf("tg-user:%d", msg.From.ID), 30, time.Minute) {
		if private {
			_ = s.telegramSend(ctx, msg.Chat.ID, "Slow down small — too many messages. Try again in a minute. 🙏", nil)
		}
		return
	}
	cmd, arg := parseTelegramCommand(text, s.telegramBotUsername())
	if cmd == "" {
		if !private {
			return // privacy mode: never read group chat
		}
		// Bare KC-TXN reference pasted in private chat = verify.
		if ref, _, _ := parseVerifyInput(text); ref != "" {
			s.telegramVerifyReply(ctx, msg, text)
			return
		}
		s.telegramAskReply(ctx, msg, text)
		return
	}
	s.dispatchTelegramCommand(ctx, msg, cmd, arg, private)
}

// parseTelegramCommand returns ("", "") for non-commands. Handles
// /cmd@BotName addressing in groups; commands for other bots ignored.
func parseTelegramCommand(text, botUsername string) (string, string) {
	if !strings.HasPrefix(text, "/") {
		return "", ""
	}
	fields := strings.Fields(text)
	head := strings.TrimPrefix(fields[0], "/")
	if at := strings.Index(head, "@"); at >= 0 {
		if !strings.EqualFold(head[at+1:], botUsername) {
			return "", ""
		}
		head = head[:at]
	}
	arg := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	return strings.ToLower(head), arg
}

func (s *Server) mainKeyboard(linked bool) *tgKeyboard { return s.keyboardFor(linked, true) }

// keyboardFor: web_app buttons are only valid in private chats, so
// group keyboards omit the Mini App button (Telegram would reject
// the whole message otherwise).
func (s *Server) keyboardFor(linked, private bool) *tgKeyboard {
	rows := [][]tgButton{
		{tgDataBtn("🔎 Verify transaction", "verify_help"), tgDataBtn("💼 Jobs", "jobs")},
		{tgDataBtn("🛍️ Services", "services"), tgDataBtn("🧺 Market", "market")},
		{tgDataBtn("🏆 Leaderboard", "leaderboard"), tgDataBtn("💸 Fees", "fees")},
		{tgDataBtn(fmt.Sprintf("📣 Jobs channel +%d pts", channelFollowPoints), "channel")},
	}
	if linked {
		rows = append(rows, []tgButton{tgDataBtn("👛 Balance", "balance"), tgDataBtn("🔐 Escrow", "escrow")},
			[]tgButton{tgDataBtn("🎡 Daily", "daily"), tgDataBtn("🔗 Refer & earn", "refer")},
			[]tgButton{tgURLBtn("🌐 Open KudiCircle", telegramSiteBase())})
		if private {
			rows = append(rows, []tgButton{tgWebAppBtn("📱 Open Mini App", telegramSiteBase()+"/?tg=1")})
		}
	} else {
		rows = append(rows, []tgButton{tgDataBtn("🔔 Link my account", "link_help"),
			tgURLBtn("🌐 Open KudiCircle", telegramSiteBase())})
		if private {
			rows = append(rows, []tgButton{tgWebAppBtn("📱 Open Mini App", telegramSiteBase()+"/?tg=1")})
		}
	}
	return tgButtons(rows...)
}

const telegramSafetyLine = "\n\n🛡️ Official bot: @%s. We will <b>never</b> ask for your password, OTP or bank details here."

func (s *Server) dispatchTelegramCommand(ctx context.Context, msg *tgMessage, cmd, arg string, private bool) {
	link := s.telegramLinkFor(msg.From.ID)
	if link != nil && (link.Banned || link.Deactivated) {
		if private {
			_ = s.telegramSend(ctx, msg.Chat.ID,
				"Your KudiCircle account is not active. Please contact support via "+telegramSiteBase()+" — we can't help with account access in chat.", nil)
		}
		return
	}
	switch cmd {
	case "start":
		s.telegramStart(ctx, msg, arg, link, private)
	case "welcome":
		if !private {
			return
		}
		s.telegramWelcomeChannelPost(ctx, msg, link)
	case "affiliate":
		if !private {
			_ = s.telegramSend(ctx, msg.Chat.ID, "🤝 Affiliate links are personal — message me directly: @"+s.telegramBotUsername(), nil)
			return
		}
		if link == nil {
			s.telegramLinkPrompt(ctx, msg)
			return
		}
		s.telegramAffiliateReply(ctx, msg, link)
	case "help":
		_ = s.telegramSend(ctx, msg.Chat.ID, s.telegramHelpText(), s.keyboardFor(link != nil, private))
	case "verify":
		if arg == "" {
			_ = s.telegramSend(ctx, msg.Chat.ID,
				"🔎 Send a transaction ID like <code>/verify KC-TXN-XXXX</code> — or just paste the ID here.\n\nDon't trust screenshots. Verify the ID yourself.", nil)
			return
		}
		s.telegramVerifyReply(ctx, msg, arg)
	case "jobs":
		s.telegramJobsReply(ctx, msg)
	case "services":
		s.telegramServicesReply(ctx, msg)
	case "market":
		s.telegramMarketReply(ctx, msg, arg)
	case "leaderboard":
		s.telegramLeaderboardReply(ctx, msg, link)
	case "share", "card":
		s.telegramShareReply(ctx, msg, arg, link)
	case "channel":
		if !private {
			_ = s.telegramSend(ctx, msg.Chat.ID,
				fmt.Sprintf("📣 Job alerts: follow @%s for new jobs, or /jobs here. Optional, always.", telegramJobsChannelUsername()),
				tgButtons([]tgButton{tgURLBtn("📣 Follow channel", telegramJobsChannelURL())}))
			return
		}
		s.telegramChannelPromoReply(ctx, msg, link)
	case "daily":
		if !private {
			_ = s.telegramSend(ctx, msg.Chat.ID, "🎡 Daily check-in is personal — message me directly: @"+s.telegramBotUsername(), nil)
			return
		}
		if link == nil {
			s.telegramLinkPrompt(ctx, msg)
			return
		}
		s.telegramDailyReply(ctx, msg, link)
	case "fees":
		_ = s.telegramSend(ctx, msg.Chat.ID, s.telegramFeesText(), s.keyboardFor(link != nil, private))
	case "support":
		if !private {
			_ = s.telegramSend(ctx, msg.Chat.ID, "🛟 Support is private — message me directly: @"+s.telegramBotUsername(), nil)
			return
		}
		s.telegramSupportReply(ctx, msg, arg, link)
	case "ask":
		if !private {
			return
		}
		if arg == "" {
			_ = s.telegramSend(ctx, msg.Chat.ID, "🤖 Ask me anything about KudiCircle — e.g. <code>/ask how does escrow work?</code> You can also just type your question.", nil)
			return
		}
		s.telegramAskReply(ctx, msg, arg)
	case "balance", "escrow", "refer", "profile":
		if !private {
			_ = s.telegramSend(ctx, msg.Chat.ID, "🔒 That one is private — message me directly: @"+s.telegramBotUsername(), nil)
			return
		}
		if link == nil {
			s.telegramLinkPrompt(ctx, msg)
			return
		}
		switch cmd {
		case "balance":
			s.telegramBalanceReply(ctx, msg, link)
		case "escrow":
			s.telegramEscrowReply(ctx, msg, link)
		case "refer":
			s.telegramReferReply(ctx, msg, link)
		case "profile":
			s.telegramShareReply(ctx, msg, "profile "+link.Username, link)
		}
	case "link":
		if !private {
			return
		}
		if link != nil {
			_ = s.telegramSend(ctx, msg.Chat.ID,
				fmt.Sprintf("✅ Already linked to <b>%s</b> (@%s). Notifications are %s.\nUse /unlink to disconnect.",
					tgEsc(link.Name), tgEsc(link.Username), onOff(link.Notifications)), s.mainKeyboard(true))
			return
		}
		s.telegramLinkPrompt(ctx, msg)
	case "unlink":
		if !private {
			return
		}
		if link == nil {
			_ = s.telegramSend(ctx, msg.Chat.ID, "No KudiCircle account is linked to this Telegram.", nil)
			return
		}
		if arg != "confirm" {
			_ = s.telegramSend(ctx, msg.Chat.ID,
				"Disconnect your KudiCircle account? Notifications will stop immediately.\nSend <code>/unlink confirm</code> to confirm.", nil)
			return
		}
		_, _ = s.db.Exec(`DELETE FROM telegram_links WHERE user_id=?`, link.UserID)
		s.recordAdminAudit(link.UserID, "telegram.unlink", "user", link.UserID, "via bot")
		_ = s.telegramSend(ctx, msg.Chat.ID, "✅ Unlinked. You can reconnect anytime from KudiCircle → Security → Telegram.", s.mainKeyboard(false))
	case "stop", "notifications":
		if !private || link == nil {
			if private && link == nil {
				s.telegramLinkPrompt(ctx, msg)
			}
			return
		}
		enable := cmd == "notifications" && strings.EqualFold(arg, "on")
		if cmd == "notifications" && arg == "" {
			_ = s.telegramSend(ctx, msg.Chat.ID,
				fmt.Sprintf("🔔 Notifications are <b>%s</b>.\n<code>/notifications on</code> or <code>/notifications off</code>", onOff(link.Notifications)), nil)
			return
		}
		v := 0
		if enable {
			v = 1
		}
		_, _ = s.db.Exec(`UPDATE telegram_links SET notifications_enabled=? WHERE user_id=?`, v, link.UserID)
		_ = s.telegramSend(ctx, msg.Chat.ID, "🔔 Notifications turned <b>"+onOff(enable)+"</b>.", s.mainKeyboard(true))
	case "ops", "pending", "users":
		// Admin-only aggregates (telegram_admin.go). Non-admins and
		// groups get the generic unknown reply — never reveal these.
		if !s.handleTelegramAdminCommand(ctx, msg, cmd, arg, private, link) && private {
			_ = s.telegramSend(ctx, msg.Chat.ID, "I don't know that command yet. Try /help — or just ask me a question. 🤖", s.mainKeyboard(link != nil))
		}
	default:
		if private {
			_ = s.telegramSend(ctx, msg.Chat.ID, "I don't know that command yet. Try /help — or just ask me a question. 🤖", s.mainKeyboard(link != nil))
		}
	}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (s *Server) telegramHelpText() string {
	return fmt.Sprintf(`👋 <b>KudiCircle</b> — social + freelancing marketplace for Nigeria, by MercuReal Tech Solutions.

🔎 /verify KC-TXN-… — check a transaction is real
💼 /jobs — latest jobs
🛍️ /services — freelancers' services
🧺 /market — marketplace listings
🏆 /leaderboard — this week's Kudi Points
🎡 /daily — check-in + quiz (linked)
📣 /channel — follow @%s for job alerts (+%d pts once, optional)
📤 /share — profile/job/verify share cards
💸 /fees — current fees 
📱 Mini App button below opens KudiCircle in Telegram
💬 In any chat, type @%s jobs — or paste a KC-TXN ID — to share inline
🤖 /ask — ask Kudi anything (EN/Hausa), or just type
🛟 /support — support agent: own wallet/escrow/jobs (linked), tickets for money problems
🔔 /link — connect your account for alerts
👛 /balance · 🔐 /escrow · 🔗 /refer — linked accounts
🔕 /stop — pause notifications

Contract escrow payments on KudiCircle are <b>live via Paystack</b>.`+telegramSafetyLine, telegramJobsChannelUsername(), channelFollowPoints, s.telegramBotUsername(), s.telegramBotUsername())
}

func (s *Server) telegramStart(ctx context.Context, msg *tgMessage, arg string, link *telegramLink, private bool) {
	if private && strings.HasPrefix(arg, "link_") {
		s.telegramCompleteLink(ctx, msg, strings.TrimPrefix(arg, "link_"))
		return
	}
	if private && strings.HasPrefix(arg, "ref_") {
		code := strings.TrimSpace(strings.TrimPrefix(arg, "ref_"))
		if len(code) >= 4 && len(code) <= 32 {
			_ = s.telegramSend(ctx, msg.Chat.ID,
				fmt.Sprintf("🎁 You were invited to KudiCircle! Join with this link and you + your inviter can each earn ₦500 credit after your first completed contract:\n%s/?ref=%s",
					telegramSiteBase(), tgEsc(code)),
				tgButtons([]tgButton{tgURLBtn("🌐 Join KudiCircle", telegramSiteBase()+"/?ref="+code)}))
			return
		}
	}
	if private && arg == "" && s.markTelegramWelcomed(msg.From.ID, "bot") {
		_ = s.telegramSend(ctx, msg.Chat.ID, s.telegramWelcomeText(msg.From.FirstName), s.keyboardFor(link != nil, private))
		if telegramJobsChannel() != "" && (link == nil || !s.channelFollowClaimed(link.UserID)) {
			_ = s.telegramSend(ctx, msg.Chat.ID, s.channelPromoText(link != nil), s.channelPromoKeyboard())
		}
		return
	}
	name := tgEsc(msg.From.FirstName)
	if name == "" {
		name = "there"
	}
	text := fmt.Sprintf("👋 Sannu %s! Welcome to <b>KudiCircle</b>.\n\nVerify transactions, browse jobs & services, ask Kudi (EN/Hausa) — and link your account for instant escrow & proposal alerts.\n\n📣 Optional: follow @%s for job alerts (+%d Kudi Points once for linked accounts) — /channel. No squeezing, everything works without it.",
		name, telegramJobsChannelUsername(), channelFollowPoints)
	if link != nil {
		text += fmt.Sprintf("\n\n✅ Linked to <b>%s</b> (@%s). Notifications %s.", tgEsc(link.Name), tgEsc(link.Username), onOff(link.Notifications))
	}
	text += fmt.Sprintf(telegramSafetyLine, s.telegramBotUsername())
	_ = s.telegramSend(ctx, msg.Chat.ID, text, s.keyboardFor(link != nil, private))
}

func (s *Server) telegramLinkPrompt(ctx context.Context, msg *tgMessage) {
	_ = s.telegramSend(ctx, msg.Chat.ID,
		"🔔 <b>Link your KudiCircle account</b> to get instant alerts (proposals, escrow, disputes, badges) plus /balance, /escrow and /refer here.\n\n"+
			"1. Open KudiCircle and sign in\n2. Go to <b>Security → Telegram</b>\n3. Tap <b>Connect Telegram</b> — it brings you back here linked.\n\n"+
			"We never link by username or email typed in chat — only from your signed-in session. 🛡️",
		tgButtons([]tgButton{tgURLBtn("🌐 Open KudiCircle", telegramSiteBase())}))
}

func (s *Server) telegramCompleteLink(ctx context.Context, msg *tgMessage, code string) {
	if !s.rateLimitAuth(fmt.Sprintf("tg-link-try:%d", msg.From.ID), 10, time.Hour) {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Too many link attempts. Please wait and generate a fresh code on the site.", nil)
		return
	}
	if existing := s.telegramLinkFor(msg.From.ID); existing != nil {
		_ = s.telegramSend(ctx, msg.Chat.ID,
			fmt.Sprintf("✅ This Telegram is already linked to <b>%s</b> (@%s). Use /unlink first if you want to connect a different account.",
				tgEsc(existing.Name), tgEsc(existing.Username)), s.mainKeyboard(true))
		return
	}
	hash := telegramCodeHash(code)
	var userID int64
	var expiresAt, usedAt string
	var attempts int
	err := s.db.QueryRow(`SELECT user_id,expires_at,used_at,attempts FROM telegram_link_codes WHERE code_hash=?`, hash).
		Scan(&userID, &expiresAt, &usedAt, &attempts)
	invalid := func() {
		_ = s.telegramSend(ctx, msg.Chat.ID,
			"❌ That link code is invalid or expired. Generate a fresh one: KudiCircle → Security → Telegram → Connect Telegram.", nil)
	}
	if err != nil {
		invalid()
		return
	}
	_, _ = s.db.Exec(`UPDATE telegram_link_codes SET attempts=attempts+1 WHERE code_hash=?`, hash)
	exp, perr := time.Parse("2006-01-02 15:04:05", expiresAt)
	if usedAt != "" || attempts >= 5 || perr != nil || time.Now().UTC().After(exp) {
		invalid()
		return
	}
	// Account must be in good standing.
	var name, username string
	var banned int
	var deactivatedAt string
	if err := s.db.QueryRow(`SELECT name,username,is_banned,COALESCE(deactivated_at,'') FROM users WHERE id=?`, userID).
		Scan(&name, &username, &banned, &deactivatedAt); err != nil || banned == 1 || deactivatedAt != "" {
		invalid()
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		invalid()
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE telegram_link_codes SET used_at=datetime('now') WHERE code_hash=? AND used_at=''`, hash)
	if err != nil {
		invalid()
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		invalid()
		return
	}
	if _, err := tx.Exec(`INSERT INTO telegram_links(user_id,telegram_user_id,chat_id,tg_username,language)
		VALUES(?,?,?,?,?)`, userID, msg.From.ID, msg.Chat.ID, msg.From.Username, msg.From.LanguageCode); err != nil {
		// Unique conflict: user or Telegram already linked elsewhere.
		_ = s.telegramSend(ctx, msg.Chat.ID,
			"❌ That KudiCircle account (or this Telegram) is already linked. Unlink the old connection first, then try again.", nil)
		return
	}
	if err := tx.Commit(); err != nil {
		invalid()
		return
	}
	s.recordAdminAudit(userID, "telegram.link", "user", userID, "via bot deep link")
	// If this link is an admin, their private-chat menu gains
	// /ops /pending /users without waiting for a restart.
	go s.registerTelegramAdminMenus(context.Background())
	_ = s.telegramSend(ctx, msg.Chat.ID,
		fmt.Sprintf("✅ <b>Linked!</b> This Telegram now receives alerts for <b>%s</b> (@%s): proposals, escrow, disputes, badges and more.\n\nTry /balance, /escrow or /refer. /stop pauses alerts.", tgEsc(name), tgEsc(username)),
		s.mainKeyboard(true))
	s.notifySelf(userID, "security", "Telegram connected — you'll now get KudiCircle alerts on Telegram. If this wasn't you, unlink in Security settings.", 0)
	// Smart, optional next step: jobs channel (+points), skippable.
	if telegramJobsChannel() != "" && !s.channelFollowClaimed(userID) {
		var skipped int
		_ = s.db.QueryRow(`SELECT onboarding_channel_skipped FROM users WHERE id=?`, userID).Scan(&skipped)
		if skipped == 0 {
			_ = s.telegramSend(ctx, msg.Chat.ID, s.channelPromoText(true), s.channelPromoKeyboard())
		}
	}
}

func (s *Server) handleTelegramCallback(ctx context.Context, cb *tgCallback) {
	_, _ = s.telegramCall(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID})
	if cb.Message == nil {
		return
	}
	msg := cb.Message
	msg.From = cb.From
	private := msg.Chat.Type == "private"
	if !s.rateLimitAuth(fmt.Sprintf("tg-user:%d", cb.From.ID), 30, time.Minute) {
		return
	}
	if strings.HasPrefix(cb.Data, "quiz:") {
		if !private {
			return
		}
		link := s.telegramLinkFor(cb.From.ID)
		if link == nil || link.Banned || link.Deactivated {
			s.telegramLinkPrompt(ctx, msg)
			return
		}
		choice, err := strconv.Atoi(strings.TrimPrefix(cb.Data, "quiz:"))
		if err == nil {
			s.telegramQuizAnswer(ctx, msg, link, choice)
		}
		return
	}
	switch cb.Data {
	case "jobs", "services", "fees", "balance", "escrow", "refer", "market", "leaderboard", "daily", "channel":
		s.dispatchTelegramCommand(ctx, msg, cb.Data, "", private)
	case "channel_claim":
		if !private {
			return
		}
		link := s.telegramLinkFor(cb.From.ID)
		if link != nil && (link.Banned || link.Deactivated) {
			return
		}
		s.telegramChannelClaimReply(ctx, msg, link)
	case "channel_skip":
		if !private {
			return
		}
		if link := s.telegramLinkFor(cb.From.ID); link != nil {
			_, _ = s.db.Exec(`UPDATE users SET onboarding_channel_skipped=1 WHERE id=?`, link.UserID)
		}
		_ = s.telegramSend(ctx, msg.Chat.ID,
			"No wahala 🤝 — following is optional and KudiCircle works fully without it. /channel anytime if you change your mind (the points offer stays).",
			s.mainKeyboard(s.telegramLinkFor(cb.From.ID) != nil))
	case "verify_help":
		_ = s.telegramSend(ctx, msg.Chat.ID,
			"🔎 Send a transaction ID like <code>/verify KC-TXN-XXXX</code> — or just paste the ID here.\n\nDon't trust screenshots. Verify the ID yourself.", nil)
	case "link_help":
		if private {
			s.telegramLinkPrompt(ctx, msg)
		}
	}
}

// --- feature replies ---

func (s *Server) telegramVerifyReply(ctx context.Context, msg *tgMessage, input string) {
	if !s.rateLimitAuth(fmt.Sprintf("tg-verify:%d", msg.From.ID), 10, time.Minute) {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Too many verification attempts — wait a minute and try again.", nil)
		return
	}
	ref, invNumber, invToken := parseVerifyInput(input)
	notFound := "❌ <b>Could not verify.</b> Check the ID and try again.\n\nA genuine KudiCircle transaction ID looks like <code>KC-TXN-…</code>. If someone sent you a screenshot, ask for the ID and verify it yourself here."
	if ref != "" {
		var kind, createdAt string
		var gross, fee int64
		err := s.db.QueryRow(`SELECT kind,gross_kobo,fee_kobo,created_at
			FROM ledger_transactions WHERE reference=?`, ref).Scan(&kind, &gross, &fee, &createdAt)
		if err != nil {
			_ = s.telegramSend(ctx, msg.Chat.ID, notFound, nil)
			return
		}
		date := createdAt
		if len(date) >= 10 {
			date = date[:10]
		}
		_ = s.telegramSend(ctx, msg.Chat.ID, fmt.Sprintf(
			"✅ <b>Genuine KudiCircle transaction</b>\n\n🧾 <code>%s</code>\nType: %s\nAmount: <b>%s</b>\nFee: %s\nStatus: completed\nDate: %s\n\n⚠️ Verify transactions only on KudiCircle.",
			tgEsc(ref), tgEsc(strings.ReplaceAll(kind, "_", " ")),
			tgEsc(formatNaira(gross)), tgEsc(formatNaira(fee)), tgEsc(date)),
			tgButtons([]tgButton{tgURLBtn("🔎 Verify on site", telegramSiteBase()+"/verify")}))
		return
	}
	if invNumber != "" && invToken == "" {
		_ = s.telegramSend(ctx, msg.Chat.ID,
			"🧾 For an invoice, also add its verification code — scan the QR on the invoice or paste its full verification link.", nil)
		return
	}
	if invNumber != "" && invToken != "" && len(invToken) <= 128 {
		tokenHash := sha256.Sum256([]byte(invToken))
		rows, err := s.db.Query(`SELECT verify_token,total_kobo,status,created_at
			FROM s2_invoices WHERE number=? LIMIT 5`, invNumber)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var stored, status, createdAt string
				var total int64
				if rows.Scan(&stored, &total, &status, &createdAt) != nil {
					continue
				}
				storedHash := sha256.Sum256([]byte(stored))
				if stored != "" && subtle.ConstantTimeCompare(tokenHash[:], storedHash[:]) == 1 {
					date := createdAt
					if len(date) >= 10 {
						date = date[:10]
					}
					_ = s.telegramSend(ctx, msg.Chat.ID, fmt.Sprintf(
						"✅ <b>Genuine KudiCircle invoice</b>\n\n🧾 <code>%s</code>\nTotal: <b>%s</b>\nStatus: %s\nDate: %s\n\n⚠️ Verify on KudiCircle.",
						tgEsc(invNumber), tgEsc(formatNaira(total)), tgEsc(status), tgEsc(date)), nil)
					return
				}
			}
		}
	}
	_ = s.telegramSend(ctx, msg.Chat.ID, notFound, nil)
}

func (s *Server) telegramJobsReply(ctx context.Context, msg *tgMessage) {
	rows, err := s.db.Query(`SELECT j.id,j.title,j.budget_kobo,u.name,u.username,u.id
		FROM jobs j JOIN users u ON u.id=j.client_id
		WHERE j.status='open' AND ` + publicUser + `
		ORDER BY (j.featured_until>datetime('now')) DESC, j.created_at DESC LIMIT 5`)
	if err != nil {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Jobs are unavailable right now — try the site: "+telegramSiteBase(), nil)
		return
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString("💼 <b>Latest open jobs</b>\n")
	var buttons [][]tgButton
	n := 0
	for rows.Next() {
		var id, budget, clientID int64
		var title, name, username string
		if rows.Scan(&id, &title, &budget, &name, &username, &clientID) != nil {
			continue
		}
		n++
		fmt.Fprintf(&b, "\n<b>%s</b>\nBudget %s · by %s (%s)\n", tgEsc(title), tgEsc(formatNaira(budget)), tgEsc(name), s.tgUserLinkHTML(clientID, username))
		buttons = append(buttons, []tgButton{tgURLBtn("View: "+truncateRunes(title, 28),
			fmt.Sprintf("%s/share/jobs/%d", telegramSiteBase(), id))})
	}
	if n == 0 {
		b.WriteString("\nNo open jobs yet — be the first to post one!")
	}
	b.WriteString("\nApply safely with escrow on KudiCircle. ⚠️ .")
	buttons = append(buttons, []tgButton{tgURLBtn("🌐 Browse all jobs", telegramSiteBase()),
		tgURLBtn("📣 Job alerts channel", telegramJobsChannelURL())})
	_ = s.telegramSend(ctx, msg.Chat.ID, b.String(), tgButtons(buttons...))
}

func (s *Server) telegramServicesReply(ctx context.Context, msg *tgMessage) {
	rows, err := s.db.Query(`SELECT sv.id,sv.title,sv.price_kobo,sv.delivery_days,u.name,u.username,u.id
		FROM services sv JOIN users u ON u.id=sv.freelancer_id
		WHERE sv.status='active' AND ` + publicUser + `
		ORDER BY (sv.featured_until>datetime('now')) DESC, sv.created_at DESC LIMIT 5`)
	if err != nil {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Services are unavailable right now — try the site: "+telegramSiteBase(), nil)
		return
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString("🛍️ <b>Freelancer services</b>\n")
	var buttons [][]tgButton
	n := 0
	for rows.Next() {
		var id, price, freelancerID int64
		var days int
		var title, name, username string
		if rows.Scan(&id, &title, &price, &days, &name, &username, &freelancerID) != nil {
			continue
		}
		n++
		fmt.Fprintf(&b, "\n<b>%s</b>\nFrom %s · %d day(s) · %s (%s)\n", tgEsc(title), tgEsc(formatNaira(price)), days, tgEsc(name), s.tgUserLinkHTML(freelancerID, username))
		buttons = append(buttons, []tgButton{tgURLBtn("View: "+truncateRunes(title, 28),
			fmt.Sprintf("%s/share/services/%d", telegramSiteBase(), id))})
	}
	if n == 0 {
		b.WriteString("\nNo active services yet — offer yours on the site!")
	}
	b.WriteString("\nHire safely with escrow on KudiCircle. ⚠️ .")
	buttons = append(buttons, []tgButton{tgURLBtn("🌐 Browse services", telegramSiteBase())})
	_ = s.telegramSend(ctx, msg.Chat.ID, b.String(), tgButtons(buttons...))
}

func bpsPercent(bps int64) string {
	return strconv.FormatFloat(float64(bps)/100, 'f', -1, 64) + "%"
}

func (s *Server) telegramFeesText() string {
	f := s.feeSettings()
	return fmt.Sprintf(`💸 <b>KudiCircle fees</b> (live from the site)

• Contract commission: <b>%s</b> (from freelancer earnings on release)
• Deposit fee: <b>%s</b>
• Cash-out fee: <b>%s</b> flat
• Featured listing: <b>%s</b> for %d days

⚠️ Contract payments are processed via <b>Paystack escrow</b>. Card details go only on Paystack checkout; payout bank details go only in Wallet → Cash out.`,
		bpsPercent(f.CommissionBps), bpsPercent(f.DepositBps),
		tgEsc(formatNaira(f.CashoutFlatKobo)), tgEsc(formatNaira(f.FeaturedFlatKobo)), f.FeaturedDays)
}

func (s *Server) telegramAskReply(ctx context.Context, msg *tgMessage, question string) {
	q := strings.TrimSpace(question)
	if q == "" || len([]rune(q)) > 500 {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Please keep questions under 500 characters. 🤖", nil)
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("tg-ask:%d", msg.From.ID), 20, 10*time.Minute) {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Too many questions — wait a small moment. 🙏", nil)
		return
	}
	lang := assistantLang(q, "")
	lower := strings.ToLower(q)
	for _, bad := range assistantRefuse {
		if strings.Contains(lower, bad) {
			_ = s.telegramSend(ctx, msg.Chat.ID, tgEsc(assistantRefusal(lang)), nil)
			return
		}
	}
	kb := retrieveKB(q, 3)
	if len(kb) == 0 {
		_ = s.telegramSend(ctx, msg.Chat.ID, tgEsc(assistantFallback(lang)), nil)
		return
	}
	best := kb[0]
	answer := s.fillKnowledge(best.EN, lang)
	if lang == "ha" && best.HA != "" {
		answer = s.fillKnowledge(best.HA, lang)
	}
	if llm := s.llmAnswer(ctx, lang, q, nil, kb); llm != "" {
		answer = llm
	}
	// Assistant markdown -> plain text for Telegram (escaped).
	answer = strings.ReplaceAll(answer, "**", "")
	_ = s.telegramSend(ctx, msg.Chat.ID, "🤖 "+tgEsc(answer)+"\n\n<i>Kudi can make mistakes. Contract payments via Paystack escrow.</i>",
		s.mainKeyboard(s.telegramLinkFor(msg.From.ID) != nil))
}

func (s *Server) telegramBalanceReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	available := s.balance(userAccount(link.UserID))
	var held, earning, pending int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo-released_kobo-refunded_kobo),0) FROM contracts
		WHERE client_id=? AND status IN ('pending_acceptance','in_progress','delivered','disputed')`, link.UserID).Scan(&held)
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo-released_kobo-refunded_kobo),0) FROM contracts
		WHERE freelancer_id=? AND status IN ('pending_acceptance','in_progress','delivered','disputed')`, link.UserID).Scan(&earning)
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM cashout_requests
		WHERE user_id=? AND status='pending'`, link.UserID).Scan(&pending)
	_ = s.telegramSend(ctx, msg.Chat.ID, fmt.Sprintf(
		"👛 <b>Wallet</b> (@%s)\n\nAvailable: <b>%s</b>\nIn escrow (you funded): %s\nIn escrow (owed to you): %s\nPending cash-out: %s\n\n⚠️ Verify on KudiCircle. Money actions happen on the site with step-up security.",
		tgEsc(link.Username), tgEsc(formatNaira(available)), tgEsc(formatNaira(held)),
		tgEsc(formatNaira(earning)), tgEsc(formatNaira(pending))),
		tgButtons([]tgButton{tgURLBtn("🌐 Open wallet", telegramSiteBase())}))
}

func (s *Server) telegramEscrowReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	rows, err := s.db.Query(`SELECT c.title,c.amount_kobo-c.released_kobo-c.refunded_kobo,c.status,
		c.client_id,c.freelancer_id,cu.username,fu.username
		FROM contracts c
		JOIN users cu ON cu.id=c.client_id JOIN users fu ON fu.id=c.freelancer_id
		WHERE (c.client_id=? OR c.freelancer_id=?)
		  AND c.status IN ('pending_acceptance','in_progress','delivered','disputed')
		ORDER BY c.updated_at DESC LIMIT 5`, link.UserID, link.UserID)
	if err != nil {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Escrow status is unavailable right now.", nil)
		return
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString("🔐 <b>Your active escrow contracts</b>\n")
	n := 0
	for rows.Next() {
		var title, status, clientU, freelancerU string
		var remaining, clientID, freelancerID int64
		if rows.Scan(&title, &remaining, &status, &clientID, &freelancerID, &clientU, &freelancerU) != nil {
			continue
		}
		n++
		role, other := "client", freelancerU
		if freelancerID == link.UserID {
			role, other = "freelancer", clientU
		}
		next := map[string]string{
			"pending_acceptance": "waiting for acceptance",
			"in_progress":        "work in progress",
			"delivered":          "delivered — review/release on site",
			"disputed":           "in dispute — admin reviewing",
		}[status]
		fmt.Fprintf(&b, "\n<b>%s</b>\nHeld %s · you are the %s · with @%s\nStatus: %s (%s)\n",
			tgEsc(title), tgEsc(formatNaira(remaining)), role, tgEsc(other), tgEsc(status), next)
	}
	if n == 0 {
		b.WriteString("\nNo active escrow contracts. Hire or offer a service to start one!")
	}
	b.WriteString("\n⚠️ . Release/refund actions happen on the site.")
	_ = s.telegramSend(ctx, msg.Chat.ID, b.String(),
		tgButtons([]tgButton{tgURLBtn("🌐 Open KudiCircle", telegramSiteBase())}))
}

func (s *Server) telegramReferReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	code, err := s.ensureReferralCode(link.UserID)
	if err != nil || code == "" {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Referral link unavailable right now — try the site.", nil)
		return
	}
	siteLink := telegramSiteBase() + "/?ref=" + code
	botLink := "https://t.me/" + s.telegramBotUsername() + "?start=ref_" + code
	_ = s.telegramSend(ctx, msg.Chat.ID, fmt.Sprintf(
		"🔗 <b>Refer & earn</b>\n\nYour link:\n%s\n\nTelegram invite:\n%s\n\nShare text (copy & forward):\n<i>Join me on KudiCircle — Nigeria's social + freelancing marketplace with escrow. Sign up with my link and we can each earn ₦500 credit after your first completed contract: %s</i>\n\n<i>Ku shiga KudiCircle tare da ni — kasuwar freelance ta Najeriya mai escrow: %s</i>",
		tgEsc(siteLink), tgEsc(botLink), tgEsc(siteLink), tgEsc(siteLink)),
		tgButtons([]tgButton{tgURLBtn("🌐 My referrals", telegramSiteBase())}))
}

// --- notification outbox ---

// enqueueTelegramTx queues a Telegram alert inside the caller's
// transaction, so it commits/rolls back with the notification.
// No-op when the bot is unconfigured or the user is not linked /
// has notifications off. Category prefs + quiet hours are applied
// at dispatch time (shouldNotify "push" semantics).
func (s *Server) enqueueTelegramTx(tx *sql.Tx, notificationID, userID int64, kind, text string) {
	if strings.TrimSpace(s.telegramToken) == "" {
		return
	}
	enqueueTelegramTxFree(tx, notificationID, userID, kind, text)
}

// enqueueTelegramTxFree is for notifyTx (money.go), which has no
// Server receiver; token presence is checked from the environment.
func enqueueTelegramTxFree(tx *sql.Tx, notificationID, userID int64, kind, text string) {
	if strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")) == "" {
		return
	}
	var chatID int64
	err := tx.QueryRow(`SELECT chat_id FROM telegram_links
		WHERE user_id=? AND notifications_enabled=1`, userID).Scan(&chatID)
	if err != nil {
		return
	}
	_, _ = tx.Exec(`INSERT OR IGNORE INTO telegram_outbox(notification_id,user_id,chat_id,kind,text)
		VALUES(?,?,?,?,?)`, notificationID, userID, chatID, kind, text)
}

func (s *Server) dispatchTelegramQueue() {
	if strings.TrimSpace(s.telegramToken) == "" {
		return
	}
	s.telegramMu.Lock()
	if s.telegramDispatching {
		s.telegramDispatchAgain = true
		s.telegramMu.Unlock()
		return
	}
	s.telegramDispatching = true
	s.telegramMu.Unlock()
	defer func() {
		s.telegramMu.Lock()
		s.telegramDispatching = false
		again := s.telegramDispatchAgain
		s.telegramDispatchAgain = false
		s.telegramMu.Unlock()
		if again {
			go s.dispatchTelegramQueue()
		}
	}()
	for {
		// Expire stale alerts instead of delivering day-old news.
		_, _ = s.db.Exec(`UPDATE telegram_outbox SET status='expired'
			WHERE status='pending' AND created_at < datetime('now','-24 hours')`)
		rows, err := s.db.Query(`SELECT id,user_id,chat_id,kind,text,attempts FROM telegram_outbox
			WHERE status='pending' AND attempts<5
			  AND (next_attempt_at='' OR next_attempt_at<=datetime('now'))
			ORDER BY id LIMIT 20`)
		if err != nil {
			return
		}
		type job struct {
			id, userID, chatID int64
			kind, text         string
			attempts           int
		}
		var jobs []job
		for rows.Next() {
			var j job
			if rows.Scan(&j.id, &j.userID, &j.chatID, &j.kind, &j.text, &j.attempts) == nil {
				jobs = append(jobs, j)
			}
		}
		rows.Close()
		if len(jobs) == 0 {
			return
		}
		for _, j := range jobs {
			// Category prefs + quiet hours (security always sends).
			if !s.shouldNotify(j.userID, j.kind, "push", time.Now()) {
				// Hold for quiet hours; if the category itself is
				// off this simply expires after 24h.
				_, _ = s.db.Exec(`UPDATE telegram_outbox
					SET next_attempt_at=datetime('now','+30 minutes') WHERE id=?`, j.id)
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			err := s.telegramSend(ctx, j.chatID,
				"🔔 "+tgEsc(j.text)+"\n\n"+telegramSiteBase(),
				tgButtons([]tgButton{tgURLBtn("🌐 Open KudiCircle", telegramSiteBase())}))
			cancel()
			if err == nil {
				_, _ = s.db.Exec(`UPDATE telegram_outbox SET status='sent',sent_at=datetime('now') WHERE id=?`, j.id)
				continue
			}
			apiErr, _ := err.(*telegramAPIError)
			_, _ = s.db.Exec(`UPDATE telegram_outbox SET attempts=attempts+1 WHERE id=?`, j.id)
			if apiErr != nil && apiErr.Status == 403 {
				// User blocked the bot: stop alerting them.
				_, _ = s.db.Exec(`UPDATE telegram_links SET notifications_enabled=0 WHERE user_id=?`, j.userID)
				_, _ = s.db.Exec(`UPDATE telegram_outbox SET status='failed' WHERE id=?`, j.id)
			} else if apiErr != nil && apiErr.RetryAfter > 0 {
				delay := apiErr.RetryAfter
				if delay > 3600 {
					delay = 3600
				}
				_, _ = s.db.Exec(`UPDATE telegram_outbox
					SET next_attempt_at=datetime('now',?) WHERE id=?`,
					fmt.Sprintf("+%d seconds", delay), j.id)
			} else {
				_, _ = s.db.Exec(`UPDATE telegram_outbox
					SET next_attempt_at=datetime('now','+5 minutes') WHERE id=?`, j.id)
			}
		}
		if len(jobs) < 20 {
			return
		}
	}
}
