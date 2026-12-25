package app

// Telegram bot Phase 2/3 groundwork (see telegram plan §2.3–2.4):
// jobs-channel alerts, group-safe commands, inline mode, Mini App
// initData auth, /market, /leaderboard, /daily check-in+quiz and
// share cards. Same rules as Phase 1: public data only in groups /
// inline / channel; personal data only to the linked account in a
// private chat; points are the existing non-money Kudi Points; no
// money movement, no secrets collected. Channel posting is OFF
// until Lee sets TELEGRAM_JOBS_CHANNEL_ID in telegram.env (bot must
// be channel admin); nothing here can enable it from chat.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (s *Server) migrateTelegram2() error {
	// Privacy opt-in (default OFF): when on, bot job/service cards
	// link @username to the member's Telegram instead of KudiCircle.
	s.addColumn("telegram_links", "public_link", "INTEGER NOT NULL DEFAULT 0")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS telegram_channel_posts(
  job_id INTEGER PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
  chat_id TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  sent_at TEXT NOT NULL DEFAULT ''
);`)
	return err
}

// --- jobs channel alerts (config-gated) ---

var tgChannelIDRe = regexp.MustCompile(`^(@[A-Za-z0-9_]{5,32}|-100[0-9]{5,20})$`)

// telegramJobsChannel returns the configured channel chat id
// ("@KudiCircleJobs" or numeric -100…), or "" when unset/invalid.
func telegramJobsChannel() string {
	v := strings.TrimSpace(os.Getenv("TELEGRAM_JOBS_CHANNEL_ID"))
	if !tgChannelIDRe.MatchString(v) {
		return ""
	}
	return v
}

// telegramPostJobToChannel posts a newly-open job to the jobs
// channel exactly once (job_id PK is the dedupe key). No-op when
// unconfigured. Called async after job creation; failures are
// recorded, never retried in a loop (no channel spam).
func (s *Server) telegramPostJobToChannel(jobID int64) {
	channel := telegramJobsChannel()
	if channel == "" || strings.TrimSpace(s.telegramToken) == "" {
		return
	}
	var title, skillsJSON, name, username string
	var budget, clientID int64
	err := s.db.QueryRow(`SELECT j.title,j.skills_json,j.budget_kobo,u.name,u.username,u.id
		FROM jobs j JOIN users u ON u.id=j.client_id
		WHERE j.id=? AND j.status='open' AND `+publicUser, jobID).
		Scan(&title, &skillsJSON, &budget, &name, &username, &clientID)
	if err != nil {
		return // closed / test / banned poster: never announce
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO telegram_channel_posts(job_id,chat_id) VALUES(?,?)`, jobID, channel)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return // already posted/claimed
	}
	var skills []string
	_ = json.Unmarshal([]byte(skillsJSON), &skills)
	tags := ""
	for _, sk := range skills {
		tag := strings.Map(func(r rune) rune {
			if r == ' ' || r == '-' || r == '/' {
				return '_'
			}
			return r
		}, strings.TrimSpace(sk))
		if tag != "" {
			tags += " #" + tgEsc(tag)
		}
	}
	text := fmt.Sprintf("💼 <b>New job on KudiCircle</b>\n\n<b>%s</b>\nBudget: <b>%s</b> · by %s (%s)%s\n\nApply safely with escrow. ⚠️ Verify on KudiCircle.\nVerify any transaction: @%s /verify",
		tgEsc(title), tgEsc(formatNaira(budget)), tgEsc(name), s.tgUserLinkHTML(clientID, username), tags, s.telegramBotUsername())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	kb := tgButtons([]tgButton{tgURLBtn("💼 View & apply", fmt.Sprintf("%s/share/jobs/%d", telegramSiteBase(), jobID))})
	_, err = s.telegramCall(ctx, "sendMessage", map[string]any{
		"chat_id": channel, "text": text, "parse_mode": "HTML",
		"disable_web_page_preview": true, "reply_markup": kb,
	})
	if err != nil {
		_, _ = s.db.Exec(`UPDATE telegram_channel_posts SET status='failed' WHERE job_id=?`, jobID)
		emitOpsEvent(s.db, "telegram_post_failed", 2, "job", opsEntityID(jobID), "channel_post_failed", "investigate")
		return
	}
	_, _ = s.db.Exec(`UPDATE telegram_channel_posts SET status='sent',sent_at=datetime('now') WHERE job_id=?`, jobID)
}

func (s *Server) telegramChannelReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	// Admin-only status; enabling stays an env-file action by Lee.
	if link == nil || !link.IsAdmin {
		_ = s.telegramSend(ctx, msg.Chat.ID, "📣 Job alerts channel: coming soon. Meanwhile /jobs shows the latest open jobs here.", nil)
		return
	}
	channel := telegramJobsChannel()
	var sent, failed int
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(status='sent'),0),COALESCE(SUM(status='failed'),0) FROM telegram_channel_posts`).Scan(&sent, &failed)
	state := "not configured (set TELEGRAM_JOBS_CHANNEL_ID in telegram.env, bot must be channel admin, then restart)"
	if channel != "" {
		state = "configured: " + channel
	}
	_ = s.telegramSend(ctx, msg.Chat.ID, fmt.Sprintf("📣 <b>Jobs channel</b>\nState: %s\nPosted: %d · Failed: %d\nNew open jobs post once automatically when configured.", tgEsc(state), sent, failed), nil)
}

var tgUsernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{5,32}$`)

// tgUserLinkHTML renders @kcUsername as a link: to the member's
// Telegram ONLY when linked AND they opted in to a public Telegram
// link (default off); otherwise to their KudiCircle profile.
func (s *Server) tgUserLinkHTML(userID int64, kcUsername string) string {
	var tgUsername string
	err := s.db.QueryRow(`SELECT tg_username FROM telegram_links
		WHERE user_id=? AND public_link=1`, userID).Scan(&tgUsername)
	if err == nil && tgUsernameRe.MatchString(tgUsername) {
		return fmt.Sprintf(`<a href="https://t.me/%s">@%s</a>`, tgUsername, tgEsc(kcUsername))
	}
	return fmt.Sprintf(`<a href="%s/@%s">@%s</a>`, telegramSiteBase(), tgEsc(kcUsername), tgEsc(kcUsername))
}

// telegramPublicLinkToggle: site-side opt-in toggle (auth).
func (s *Server) telegramPublicLinkToggle(w http.ResponseWriter, r *http.Request, user *User) {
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
	res, err := s.db.Exec(`UPDATE telegram_links SET public_link=? WHERE user_id=?`, v, user.ID)
	if err != nil {
		fail(w, 500, "could not update Telegram link privacy")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "Telegram is not linked")
		return
	}
	s.recordAdminAudit(user.ID, "telegram.public_link", "user", user.ID, fmt.Sprintf("enabled=%v", in.Enabled), r)
	writeJSON(w, 200, map[string]bool{"ok": true, "enabled": in.Enabled})
}

// --- /market ---

func (s *Server) telegramMarketReply(ctx context.Context, msg *tgMessage, arg string) {
	category := strings.ToLower(strings.TrimSpace(arg))
	if category != "" && !listingCategories[category] {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Categories: general, electronics, fashion, home, vehicles, property, services, other.\nTry <code>/market electronics</code>", nil)
		return
	}
	rows, err := s.db.Query(`SELECT l.title,l.price_naira,l.category,u.name,u.username,u.id
		FROM listings l JOIN users u ON u.id=l.seller_id
		WHERE l.sold=0 AND l.moderation_hidden=0 AND `+publicUser+`
		  AND (?='' OR l.category=?)
		ORDER BY l.id DESC LIMIT 5`, category, category)
	if err != nil {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Marketplace is unavailable right now — try the site: "+telegramSiteBase(), nil)
		return
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString("🛍️ <b>Marketplace</b>")
	if category != "" {
		b.WriteString(" · " + tgEsc(category))
	}
	b.WriteString("\n")
	n := 0
	for rows.Next() {
		var title, cat, name, username string
		var price, sellerID int64
		if rows.Scan(&title, &price, &cat, &name, &username, &sellerID) != nil {
			continue
		}
		n++
		fmt.Fprintf(&b, "\n<b>%s</b>\n%s · %s · %s (%s)\n", tgEsc(title), tgEsc(formatNaira(price*100)), tgEsc(cat), tgEsc(name), s.tgUserLinkHTML(sellerID, username))
	}
	if n == 0 {
		b.WriteString("\nNothing listed here yet — sell something on the site!")
	}
	b.WriteString("\nMeet in public, never pay strangers upfront — use escrow for services. ⚠️ .")
	_ = s.telegramSend(ctx, msg.Chat.ID, b.String(),
		tgButtons([]tgButton{tgURLBtn("🌐 Browse marketplace", telegramSiteBase())}))
}

// --- /leaderboard ---

func (s *Server) telegramLeaderboardReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	now := time.Now()
	today := watToday(now)
	weekStart, _, _ := watWeek(now)
	meID := int64(0)
	if link != nil {
		meID = link.UserID
	}
	lb := s.funLeaderboard(meID, weekStart, today)
	entries, _ := lb["entries"].([]map[string]any)
	medals := []string{"🥇", "🥈", "🥉"}
	var b strings.Builder
	b.WriteString("🏆 <b>This week's Kudi Points leaderboard</b>\n")
	if len(entries) == 0 {
		b.WriteString("\nNo points yet this week — /daily check-in + quiz earns points (points only, never money).")
	}
	for i, e := range entries {
		mark := fmt.Sprintf("%d.", i+1)
		if i < len(medals) {
			mark = medals[i]
		}
		uid, _ := e["userId"].(int64)
		fmt.Fprintf(&b, "\n%s <b>%s</b> (%s) — %v pts", mark, tgEsc(fmt.Sprint(e["name"])), s.tgUserLinkHTML(uid, fmt.Sprint(e["username"])), e["points"])
	}
	if rank, _ := lb["myRank"].(int); rank > 0 {
		fmt.Fprintf(&b, "\n\nYour rank: <b>#%d</b> (%v pts this week)", rank, lb["myPoints"])
	}
	_ = s.telegramSend(ctx, msg.Chat.ID, b.String(),
		tgButtons([]tgButton{tgDataBtn("🎡 Daily check-in", "daily"), tgURLBtn("🌐 Open KudiCircle", telegramSiteBase())}))
}

// --- /daily check-in + quiz (linked, private) ---

func (s *Server) telegramDailyBlocked(link *telegramLink) bool {
	if on, _ := s.maintenanceMode(); on && !link.IsAdmin {
		return true
	}
	return false
}

func (s *Server) telegramDailyReply(ctx context.Context, msg *tgMessage, link *telegramLink) {
	now := time.Now()
	today := watToday(now)
	weekStart, _, _ := watWeek(now)
	q := funQuestionForDay(today)
	if s.telegramDailyBlocked(link) {
		_ = s.telegramSend(ctx, msg.Chat.ID, "🛠️ KudiCircle is in maintenance mode — check-in/quiz points pause until it's back. Nothing is lost.", nil)
		return
	}
	// Check-in (same idempotent ledger award as the site).
	days := s.checkinDays(link.UserID)
	already := days[today]
	days[today] = true
	current, _ := streaks(days, today)
	points := 10
	if current%7 == 0 {
		points += 20
	}
	awarded := 0
	if !already {
		if tx, err := s.db.Begin(); err == nil {
			ok, aerr := awardPoints(tx, link.UserID, "checkin", today, today, points)
			if aerr == nil && tx.Commit() == nil && ok {
				awarded = points
			} else {
				_ = tx.Rollback()
				already = true
			}
		}
	}
	total, week := s.funTotals(link.UserID, weekStart, today)
	var b strings.Builder
	if already {
		fmt.Fprintf(&b, "🎡 <b>Daily</b> — already checked in today ✅\n")
	} else {
		fmt.Fprintf(&b, "🎡 <b>Checked in!</b> +%d Kudi Points\n", awarded)
	}
	fmt.Fprintf(&b, "🔥 Streak: <b>%d day(s)</b> · Points: <b>%d</b> (this week %d)\n<i>Points are a score only — never money.</i>\n", current, total, week)
	var choice, correct int
	err := s.db.QueryRow(`SELECT choice,correct FROM fun_quiz_answers WHERE user_id=? AND day=?`, link.UserID, today).Scan(&choice, &correct)
	if err == nil {
		fmt.Fprintf(&b, "\n🧠 Today's quiz: answered %s\nCorrect answer: <b>%s</b>\nCome back tomorrow (WAT) for the next one!", map[bool]string{true: "✅ correctly", false: "— not quite"}[correct == 1], tgEsc(q.Options[q.Correct]))
		_ = s.telegramSend(ctx, msg.Chat.ID, b.String(), s.mainKeyboard(true))
		return
	}
	fmt.Fprintf(&b, "\n🧠 <b>Today's quiz</b>\n%s", tgEsc(q.Question))
	var rows [][]tgButton
	for i, opt := range q.Options {
		rows = append(rows, []tgButton{tgDataBtn(fmt.Sprintf("%s. %s", string(rune('A'+i)), truncateRunes(opt, 40)), fmt.Sprintf("quiz:%d", i))})
	}
	_ = s.telegramSend(ctx, msg.Chat.ID, b.String(), tgButtons(rows...))
}

func (s *Server) telegramQuizAnswer(ctx context.Context, msg *tgMessage, link *telegramLink, choice int) {
	if s.telegramDailyBlocked(link) {
		_ = s.telegramSend(ctx, msg.Chat.ID, "🛠️ Maintenance mode — quiz points pause until KudiCircle is back.", nil)
		return
	}
	now := time.Now()
	today := watToday(now)
	q := funQuestionForDay(today)
	if choice < 0 || choice >= len(q.Options) {
		return
	}
	correct := choice == q.Correct
	points := 2
	if correct {
		points = 15
	}
	already := true
	if tx, err := s.db.Begin(); err == nil {
		res, ierr := tx.Exec(`INSERT INTO fun_quiz_answers(user_id,day,question_id,choice,correct,points)
			VALUES(?,?,?,?,?,?) ON CONFLICT(user_id,day) DO NOTHING`,
			link.UserID, today, q.ID, choice, boolInt(correct), points)
		if ierr == nil {
			if n, _ := res.RowsAffected(); n == 1 {
				already = false
				_, _ = awardPoints(tx, link.UserID, "quiz", today, today, points)
			}
			_ = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
	}
	if already {
		_ = s.telegramSend(ctx, msg.Chat.ID, "🧠 Already answered today's quiz — /daily shows your result.", s.mainKeyboard(true))
		return
	}
	if correct {
		_ = s.telegramSend(ctx, msg.Chat.ID, fmt.Sprintf("✅ <b>Correct!</b> +%d Kudi Points.\n<b>%s</b>", points, tgEsc(q.Options[q.Correct])), s.mainKeyboard(true))
	} else {
		_ = s.telegramSend(ctx, msg.Chat.ID, fmt.Sprintf("💡 Not quite (+%d participation points).\nCorrect answer: <b>%s</b>", points, tgEsc(q.Options[q.Correct])), s.mainKeyboard(true))
	}
}

// --- share cards ---

// telegramProfileCardText is the public share card for a username
// (public accounts only; no private fields).
func (s *Server) telegramProfileCardText(username string) (string, bool) {
	username = strings.TrimPrefix(strings.TrimSpace(username), "@")
	if username == "" || len(username) > 40 {
		return "", false
	}
	var id int64
	var name, uname string
	err := s.db.QueryRow(`SELECT u.id,u.name,u.username FROM users u
		WHERE lower(u.username)=lower(?) AND `+publicUser, username).Scan(&id, &name, &uname)
	if err != nil {
		return "", false
	}
	var badges []string
	for _, bd := range s.badgesForUser(id) {
		if bd.Earned {
			badges = append(badges, bd.Icon+" "+bd.Name)
		}
		if len(badges) >= 6 {
			break
		}
	}
	text := fmt.Sprintf("👤 <b>%s</b> (@%s) on <b>KudiCircle</b>\nNigeria's social + freelancing marketplace with escrow.", tgEsc(name), tgEsc(uname))
	if len(badges) > 0 {
		text += "\n🏅 " + tgEsc(strings.Join(badges, " · "))
	}
	var tgUsername string
	if s.db.QueryRow(`SELECT tg_username FROM telegram_links WHERE user_id=? AND public_link=1`, id).Scan(&tgUsername) == nil && tgUsernameRe.MatchString(tgUsername) {
		text += fmt.Sprintf("\n✈️ Telegram: <a href=\"https://t.me/%s\">@%s</a>", tgUsername, tgUsername)
	}
	text += fmt.Sprintf("\n%s/@%s\n⚠️ Payments via Paystack escrow. Verify transactions with @%s", telegramSiteBase(), tgEsc(uname), s.telegramBotUsername())
	return text, true
}

func (s *Server) telegramJobCardText(jobID int64) (string, bool) {
	var title, name, username string
	var budget, clientID int64
	err := s.db.QueryRow(`SELECT j.title,j.budget_kobo,u.name,u.username,u.id
		FROM jobs j JOIN users u ON u.id=j.client_id
		WHERE j.id=? AND j.status='open' AND `+publicUser, jobID).Scan(&title, &budget, &name, &username, &clientID)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("💼 <b>%s</b>\nBudget: <b>%s</b> · by %s (%s)\nApply safely with escrow on KudiCircle:\n%s/share/jobs/%d\n⚠️ Verify on KudiCircle.",
		tgEsc(title), tgEsc(formatNaira(budget)), tgEsc(name), s.tgUserLinkHTML(clientID, username), telegramSiteBase(), jobID), true
}

func (s *Server) telegramShareReply(ctx context.Context, msg *tgMessage, arg string, link *telegramLink) {
	fields := strings.Fields(arg)
	kind := ""
	if len(fields) > 0 {
		kind = strings.ToLower(fields[0])
	}
	switch kind {
	case "job":
		if len(fields) < 2 {
			break
		}
		id, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			break
		}
		if text, ok := s.telegramJobCardText(id); ok {
			_ = s.telegramSend(ctx, msg.Chat.ID, text, tgButtons(
				[]tgButton{tgSwitchBtn("📤 Share this job", fmt.Sprintf("job %d", id))},
				[]tgButton{tgURLBtn("💼 View job", fmt.Sprintf("%s/share/jobs/%d", telegramSiteBase(), id))}))
			return
		}
		_ = s.telegramSend(ctx, msg.Chat.ID, "That job isn't open/public. Try /jobs for open jobs.", nil)
		return
	case "profile":
		who := ""
		if len(fields) > 1 {
			who = fields[1]
		} else if link != nil {
			who = link.Username
		}
		if text, ok := s.telegramProfileCardText(who); ok {
			uname := strings.TrimPrefix(who, "@")
			_ = s.telegramSend(ctx, msg.Chat.ID, text, tgButtons(
				[]tgButton{tgSwitchBtn("📤 Share profile", "profile "+uname)},
				[]tgButton{tgURLBtn("👤 View profile", telegramSiteBase()+"/@"+uname)}))
			return
		}
		_ = s.telegramSend(ctx, msg.Chat.ID, "Profile not found/public. Try <code>/share profile @username</code>", nil)
		return
	case "verify":
		_ = s.telegramSend(ctx, msg.Chat.ID,
			"🔎 <b>Don't trust screenshots — verify the ID.</b>\nAnyone can check a KudiCircle transaction free:\n@"+s.telegramBotUsername()+" → /verify KC-TXN-…\nor "+telegramSiteBase()+"/verify",
			tgButtons([]tgButton{tgSwitchBtn("📤 Share verify card", "verify")}))
		return
	}
	_ = s.telegramSend(ctx, msg.Chat.ID,
		"📤 <b>Share cards</b>\n<code>/share profile @username</code> — profile card\n<code>/share job 123</code> — job card\n<code>/share verify</code> — anti-scam verify card\n\nTip: type <code>@"+s.telegramBotUsername()+" jobs</code> in any chat to share inline.", nil)
}

// --- inline mode (@Bot query …) ---

type tgInlineQuery struct {
	ID     string  `json:"id"`
	From   *tgUser `json:"from"`
	Query  string  `json:"query"`
	Offset string  `json:"offset"`
}

func tgArticle(id, title, desc, text string, kb *tgKeyboard) map[string]any {
	a := map[string]any{
		"type": "article", "id": id, "title": title, "description": desc,
		"input_message_content": map[string]any{
			"message_text": text, "parse_mode": "HTML", "disable_web_page_preview": true,
		},
	}
	if kb != nil {
		a["reply_markup"] = kb
	}
	return a
}

// telegramVerifyCardText reuses the public verify lookup for inline
// results. Returns (text, genuine).
func (s *Server) telegramVerifyCardText(input string) (string, bool) {
	ref, _, _ := parseVerifyInput(input)
	if ref == "" {
		return "", false
	}
	var kind, createdAt string
	var gross, fee int64
	err := s.db.QueryRow(`SELECT kind,gross_kobo,fee_kobo,created_at
		FROM ledger_transactions WHERE reference=?`, ref).Scan(&kind, &gross, &fee, &createdAt)
	if err != nil {
		return fmt.Sprintf("❌ <b>Could not verify</b> <code>%s</code> on KudiCircle.\nDon't trust screenshots — check IDs yourself: @%s /verify", tgEsc(ref), s.telegramBotUsername()), false
	}
	date := createdAt
	if len(date) >= 10 {
		date = date[:10]
	}
	return fmt.Sprintf("✅ <b>Genuine KudiCircle transaction</b>\n🧾 <code>%s</code>\nType: %s · Amount: <b>%s</b> · Fee: %s\nStatus: completed · %s\n⚠️ Verify on KudiCircle. Verify yourself: @%s",
		tgEsc(ref), tgEsc(strings.ReplaceAll(kind, "_", " ")), tgEsc(formatNaira(gross)), tgEsc(formatNaira(fee)), tgEsc(date), s.telegramBotUsername()), true
}

func (s *Server) handleTelegramInline(ctx context.Context, iq *tgInlineQuery) {
	if iq.From == nil || iq.From.IsBot {
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("tg-inline:%d", iq.From.ID), 30, time.Minute) {
		return
	}
	query := strings.TrimSpace(iq.Query)
	lower := strings.ToLower(query)
	var results []map[string]any
	cacheTime := 30
	siteBtn := tgButtons([]tgButton{tgURLBtn("🌐 Open KudiCircle", telegramSiteBase())})

	switch {
	case strings.Contains(lower, "kc-txn-"):
		if !s.rateLimitAuth(fmt.Sprintf("tg-verify:%d", iq.From.ID), 10, time.Minute) {
			return
		}
		cacheTime = 0
		text, genuine := s.telegramVerifyCardText(query)
		title := "❌ Could not verify"
		if genuine {
			title = "✅ Genuine KudiCircle transaction"
		}
		results = append(results, tgArticle("verify", title, "Tap to share the verification card", text, siteBtn))
	case strings.HasPrefix(lower, "job "):
		id, err := strconv.ParseInt(strings.TrimSpace(query[4:]), 10, 64)
		if err == nil {
			if text, ok := s.telegramJobCardText(id); ok {
				results = append(results, tgArticle(fmt.Sprintf("job-%d", id), "💼 Share this job", "Open job on KudiCircle", text,
					tgButtons([]tgButton{tgURLBtn("💼 View & apply", fmt.Sprintf("%s/share/jobs/%d", telegramSiteBase(), id))})))
			}
		}
	case strings.HasPrefix(lower, "profile "):
		who := strings.TrimSpace(query[8:])
		if text, ok := s.telegramProfileCardText(who); ok {
			uname := strings.TrimPrefix(who, "@")
			results = append(results, tgArticle("profile-"+strings.ToLower(uname), "👤 Share profile @"+uname, "KudiCircle profile card", text,
				tgButtons([]tgButton{tgURLBtn("👤 View profile", telegramSiteBase()+"/@"+uname)})))
		}
	case lower == "verify":
		results = append(results, tgArticle("verify-help", "🔎 Verify a transaction", "Anti-scam: check KC-TXN IDs",
			"🔎 <b>Don't trust screenshots — verify the ID.</b>\nCheck any KudiCircle transaction free: @"+s.telegramBotUsername()+" /verify KC-TXN-… or "+telegramSiteBase()+"/verify", siteBtn))
	case strings.HasPrefix(lower, "job") || lower == "":
		rows, err := s.db.Query(`SELECT j.id,j.title,j.budget_kobo,u.username
			FROM jobs j JOIN users u ON u.id=j.client_id
			WHERE j.status='open' AND ` + publicUser + `
			ORDER BY (j.featured_until>datetime('now')) DESC, j.created_at DESC LIMIT 5`)
		if err == nil {
			for rows.Next() {
				var id, budget int64
				var title, username string
				if rows.Scan(&id, &title, &budget, &username) == nil {
					text, _ := s.telegramJobCardText(id)
					results = append(results, tgArticle(fmt.Sprintf("job-%d", id),
						"💼 "+truncateRunes(title, 60), formatNaira(budget)+" · @"+username, text,
						tgButtons([]tgButton{tgURLBtn("💼 View & apply", fmt.Sprintf("%s/share/jobs/%d", telegramSiteBase(), id))})))
				}
			}
			rows.Close()
		}
		if lower == "" {
			results = append(results,
				tgArticle("verify-help", "🔎 Verify a transaction", "Paste a KC-TXN ID after my name",
					"🔎 <b>Don't trust screenshots — verify the ID.</b>\nCheck any KudiCircle transaction free: @"+s.telegramBotUsername()+" /verify KC-TXN-… or "+telegramSiteBase()+"/verify", siteBtn),
				tgArticle("market", "🛍️ Marketplace", "Browse listings on KudiCircle",
					"🛍️ <b>KudiCircle Marketplace</b>\nBuy & sell safely — meet in public, use escrow for services.\n"+telegramSiteBase()+"\n⚠️ .", siteBtn),
				tgArticle("leaderboard", "🏆 Leaderboard", "This week's Kudi Points",
					"🏆 <b>KudiCircle leaderboard</b>\nDaily check-in + quiz earns Kudi Points (score only, never money).\nPlay: @"+s.telegramBotUsername()+" /daily", siteBtn))
		}
	case strings.HasPrefix(lower, "market"):
		results = append(results, tgArticle("market", "🛍️ Marketplace", "Browse listings on KudiCircle",
			"🛍️ <b>KudiCircle Marketplace</b>\nBuy & sell safely — meet in public, use escrow for services.\n"+telegramSiteBase()+"\n⚠️ .", siteBtn))
	default:
		results = append(results, tgArticle("help", "👋 KudiCircle bot", "verify · jobs · market · profile @name",
			"👋 <b>KudiCircle</b> — social + freelancing marketplace for Nigeria.\nVerify transactions, browse jobs, earn points: @"+s.telegramBotUsername()+"\n"+telegramSiteBase(), siteBtn))
	}
	if len(results) == 0 {
		results = append(results, tgArticle("none", "Nothing found", "Try: jobs, verify KC-TXN-…, profile @name",
			"👋 <b>KudiCircle</b>: @"+s.telegramBotUsername()+" — /jobs /verify /market\n"+telegramSiteBase(), siteBtn))
	}
	_, _ = s.telegramCall(ctx, "answerInlineQuery", map[string]any{
		"inline_query_id": iq.ID, "results": results,
		"cache_time": cacheTime, "is_personal": true,
	})
}

// --- Mini App initData auth ---

// validateTelegramInitData verifies Telegram WebApp initData per
// Telegram's spec: secret = HMAC_SHA256(key="WebAppData", botToken);
// hash = HMAC_SHA256(secret, data-check-string). Constant-time
// compare, auth_date freshness ≤1h. Returns the Telegram user id.
func validateTelegramInitData(initData, botToken string, now time.Time) (int64, bool) {
	id, _, ok := validateTelegramInitDataFull(initData, botToken, now)
	return id, ok
}

// validateTelegramInitDataFull also returns the signed start_param
// (affiliate attribution: ref_CODE from a Mini App affiliate link).
func validateTelegramInitDataFull(initData, botToken string, now time.Time) (int64, string, bool) {
	if initData == "" || len(initData) > 8192 || botToken == "" {
		return 0, "", false
	}
	vals, err := url.ParseQuery(initData)
	if err != nil {
		return 0, "", false
	}
	hash := vals.Get("hash")
	if hash == "" {
		return 0, "", false
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		if k != "hash" {
			keys = append(keys, k)
		}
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
	expected := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(hash)), []byte(expected)) != 1 {
		return 0, "", false
	}
	authDate, err := strconv.ParseInt(vals.Get("auth_date"), 10, 64)
	if err != nil {
		return 0, "", false
	}
	age := now.Unix() - authDate
	if age < -300 || age > 3600 {
		return 0, "", false
	}
	var tgUserObj struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal([]byte(vals.Get("user")), &tgUserObj) != nil || tgUserObj.ID <= 0 {
		return 0, "", false
	}
	return tgUserObj.ID, vals.Get("start_param"), true
}

// telegramMiniAppAuth issues a normal KudiCircle session ONLY for an
// already-linked account. initData proves Telegram identity; it
// never creates or links accounts (linking stays the signed-in
// deep-link code flow). 2FA/step-up still guard sensitive actions.
func (s *Server) telegramMiniAppAuth(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(s.telegramToken) == "" {
		fail(w, 503, "Telegram Mini App is not available yet")
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth("tg-miniapp-ip:"+s.clientIP(r), 30, 10*time.Minute) {
		failTooMany(w, 60, "too many attempts — please wait")
		return
	}
	var in struct {
		InitData string `json:"initData"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	tgID, startParam, ok := validateTelegramInitDataFull(in.InitData, s.telegramToken, time.Now())
	if !ok {
		fail(w, 401, "invalid or expired Telegram sign-in")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("tg-miniapp:%d", tgID), 20, 10*time.Minute) {
		failTooMany(w, 60, "too many attempts — please wait")
		return
	}
	link := s.telegramLinkFor(tgID)
	if link == nil {
		writeJSON(w, 403, map[string]any{
			"error":  "Link your KudiCircle account first (Security → Telegram), then reopen the Mini App.",
			"linked": false,
		})
		return
	}
	if link.Banned || link.Deactivated {
		fail(w, 403, "account is not active")
		return
	}
	if on, msg := s.maintenanceMode(); on && !link.IsAdmin {
		writeJSON(w, 503, map[string]any{"error": msg, "maintenance": true})
		return
	}
	if err := s.startSession(w, r, link.UserID, false); err != nil {
		fail(w, 500, "could not sign in")
		return
	}
	if startParam != "" {
		s.attributeAffiliateCode(link.UserID, link.Name, startParam, "telegram_miniapp")
	}
	s.recordAdminAudit(link.UserID, "telegram.miniapp_login", "user", link.UserID, "via Mini App initData", r)
	writeJSON(w, 200, map[string]any{
		"ok": true, "linked": true,
		"user": map[string]any{"id": link.UserID, "name": link.Name, "username": link.Username},
	})
}
