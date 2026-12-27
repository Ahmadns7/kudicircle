package app

// KudiCircle support agent (MVP, 27 Dec 2026): extends the Kudi FAQ
// assistant with signed-in, read-only own-account tools, support
// tickets and ops escalation. Guardrails (non-negotiable):
//   - Read-only: no money movement, refunds, releases, bans, freezes
//     or settings changes. Tools are scoped to the session/linked
//     user ID in SQL; there is no parameter to read another user.
//   - Never asks for passwords, OTPs, card or bank details.
//   - Answers come from the approved KB (assistant.go) with live fee
//     settings; optional LLM polish is the existing guarded route
//     (llmAnswer) and any failure serves the KB answer. FAQ answers
//     are cached in memory. Unknown questions become tickets instead
//     of invented answers.
//   - Money/dispute/fraud topics escalate: support ticket + ops
//     event (sev3, opaque summary codes only, no user free text in
//     the ops row) which DMs admin-linked Telegram chats.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

func (s *Server) migrateSupport() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS support_tickets(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER REFERENCES users(id),
  channel TEXT NOT NULL DEFAULT 'web',
  category TEXT NOT NULL DEFAULT 'general',
  severity INTEGER NOT NULL DEFAULT 2,
  status TEXT NOT NULL DEFAULT 'open',
  question TEXT NOT NULL DEFAULT '',
  answer TEXT NOT NULL DEFAULT '',
  rating INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_support_tickets_status ON support_tickets(status,severity,created_at);
CREATE INDEX IF NOT EXISTS idx_support_tickets_user ON support_tickets(user_id,created_at);`)
	return err
}

func (s *Server) registerSupportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/support/chat", s.requireAuth(s.supportChat))
	mux.HandleFunc("POST /api/support/feedback", s.requireAuth(s.supportFeedback))
	mux.HandleFunc("GET /api/admin/support/tickets", s.requireAdmin(s.adminSupportTickets))
	mux.HandleFunc("GET /api/admin/support/kb", s.requireAdmin(s.adminSupportKB))
}

// --- FAQ answer cache (KB answers only, never account data) ---

var supportFAQCache sync.Map // key lang+"\x00"+normalized question -> string

func (s *Server) supportCacheKey(lang, q string) string {
	f := s.feeSettings()
	return fmt.Sprintf("%s\x00%s\x00%d/%d/%d/%d/%d\x00%s", supportKBVersion, lang,
		f.CommissionBps, f.DepositBps, f.CashoutFlatKobo, f.FeaturedFlatKobo, f.FeaturedDays,
		strings.Join(tokenize(q), " "))
}

// --- intent / escalation classification ---

// Cash-out complaints are NOT generic sev3 phrases: they route to
// the own-account cash-out status tool first (supportCashoutAnswer)
// and only escalate when a request is actually pending/failed or
// the user explicitly insists on a ticket.
var supportSev3Phrases = []string{
	"money missing", "money disappeared",
	"scammed", "stolen", "hacked", "refund my", "dispute my", "fraud on my", "i was scammed",
	"escrow not released", "client disappeared", "did not pay", "didn't pay",
	"ba a biya", "an damfare", "kuɗina ya ɓace", "kudina ya bace",
}

var supportHumanPhrases = []string{
	"talk to human", "human agent", "real person", "contact admin",
	"support ticket", "open ticket", "escalate", "na gaji", "admin please",
}

// supportCashoutPhrases: own cash-out status / stuck / pending /
// failed-payout intent (EN + Hausa). Generic "how do I cash out"
// stays on the KB cashout entry.
var supportCashoutPhrases = []string{
	"cash out stuck", "cashout stuck", "cash-out stuck",
	"cash out pending", "cashout pending", "cash-out pending",
	"cash out status", "cashout status", "cash-out status",
	"my cash out", "my cashout", "my cash-out",
	"withdrawal stuck", "withdrawal pending", "withdrawal status",
	"withdrawal failed", "my withdrawal",
	"payout failed", "payout pending", "payout not received",
	"cash out failed", "cashout failed", "cash-out failed",
	"cire kuɗi ya makale", "cire kudi ya makale", "cash out ya makale", "cashout ya makale", "cash-out ya makale",
	"cash-out dina", "cash out dina", "cashout dina",
	"kuɗina bai shiga ba", "kudina bai shiga ba",
	"ba a tura kuɗina ba", "ba a tura kudina ba",
}

func supportCashoutIntent(lower string) bool {
	for _, p := range supportCashoutPhrases {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// supportInsists: user explicitly wants a human/ticket anyway.
func supportInsists(lower string) bool {
	if containsAny(lower, "i insist", "still open", "open a ticket", "buɗe ticket", "bude ticket", "ina so admin") {
		return true
	}
	for _, p := range supportHumanPhrases {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

func supportClassify(lower string) (category string, severity int, escalate bool) {
	for _, p := range supportSev3Phrases {
		if strings.Contains(lower, p) {
			cat := "money"
			if strings.Contains(p, "dispute") {
				cat = "dispute"
			} else if strings.Contains(p, "fraud") || strings.Contains(p, "scam") || strings.Contains(p, "damfare") {
				cat = "fraud"
			}
			return cat, 3, true
		}
	}
	for _, p := range supportHumanPhrases {
		if strings.Contains(lower, p) {
			return "human", 2, true
		}
	}
	return "", 0, false
}

// accountIntent returns a read-only tool name when the question asks
// about the signed-in user's own account, else "".
func supportAccountIntent(lower string) string {
	own := strings.Contains(lower, "my ") || strings.Contains(lower, "mine") ||
		strings.Contains(lower, "dina") || strings.Contains(lower, "na ") ||
		strings.Contains(lower, "balance") || strings.Contains(lower, "wallet")
	switch {
	case containsAny(lower, "proposal", "proposals", "neman aiki"):
		if own {
			return "proposals"
		}
	case containsAny(lower, "my job", "jobs i posted", "ayyukana"):
		return "jobs"
	case containsAny(lower, "my escrow", "my contract", "escrow status", "contract status", "matsayin escrow", "escrow dina"):
		return "escrow"
	case containsAny(lower, "my balance", "balance dina", "wallet balance", "how much do i have", "nawa ne balance"):
		return "wallet"
	case containsAny(lower, "my profile status", "profile complete", "am i verified", "is my email verified"):
		return "profile"
	}
	return ""
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// --- read-only own-account tools (SQL scoped to userID) ---

func (s *Server) supportToolWallet(userID int64, lang string) string {
	available := s.balance(userAccount(userID))
	var held, earning, pending int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo-COALESCE(released_kobo,0)-COALESCE(refunded_kobo,0)),0) FROM contracts
		WHERE client_id=? AND status IN ('pending_acceptance','in_progress','delivered','disputed')`, userID).Scan(&held)
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo-COALESCE(released_kobo,0)-COALESCE(refunded_kobo,0)),0) FROM contracts
		WHERE freelancer_id=? AND status IN ('pending_acceptance','in_progress','delivered','disputed')`, userID).Scan(&earning)
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM cashout_requests
		WHERE user_id=? AND status='pending'`, userID).Scan(&pending)
	if lang == "ha" {
		return fmt.Sprintf("**Wallet ɗinka** (karantawa kaɗai)\n\n- Akwai: **%s**\n- A escrow (ka cika): %s\n- A escrow (ana bin ka): %s\n- Cash-out mai jira: %s\n\nDeposit daga ₦100, cash-out daga ₦500 da amincewar admin. Ba zan iya motsa kuɗi ba — yi haka a Wallet.",
			formatNaira(available), formatNaira(held), formatNaira(earning), formatNaira(pending))
	}
	return fmt.Sprintf("**Your wallet** (read-only)\n\n- Available: **%s**\n- In escrow (you funded): %s\n- In escrow (owed to you): %s\n- Pending cash-out: %s\n\nDeposits from ₦100, cash-out from ₦500 with admin approval. I can't move money — use Wallet for that.",
		formatNaira(available), formatNaira(held), formatNaira(earning), formatNaira(pending))
}

type supportCashoutRow struct {
	ID             int64
	AmountKobo     int64
	FeeKobo        int64
	Status         string
	TransferStatus string
	CreatedAt      string
	UpdatedAt      string
}

// stuck: waiting admin review, or approved but payout not yet
// successfully sent (incl. failed/reversed transfer).
func (r supportCashoutRow) stuck() bool {
	if r.Status == "pending" {
		return true
	}
	if r.Status == "approved" && r.TransferStatus != "success" {
		return true
	}
	return false
}

// supportCashoutRows reads ONLY the caller's own cash-outs.
func (s *Server) supportCashoutRows(userID int64) ([]supportCashoutRow, bool, error) {
	_ = s.migrateBank() // transfer_status column (idempotent)
	rows, err := s.db.Query(`SELECT id,amount_kobo,fee_kobo,status,
		COALESCE(transfer_status,''),created_at,updated_at
		FROM cashout_requests WHERE user_id=?
		ORDER BY created_at DESC,id DESC LIMIT 3`, userID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []supportCashoutRow
	stuck := false
	for rows.Next() {
		var r supportCashoutRow
		if rows.Scan(&r.ID, &r.AmountKobo, &r.FeeKobo, &r.Status,
			&r.TransferStatus, &r.CreatedAt, &r.UpdatedAt) == nil {
			out = append(out, r)
			if r.stuck() {
				stuck = true
			}
		}
	}
	return out, stuck, rows.Err()
}

func (s *Server) supportCashoutSteps(lang string) string {
	fee := formatNaira(s.feeSettings().CashoutFlatKobo)
	min := formatNaira(cashoutMinKobo)
	if lang == "ha" {
		return fmt.Sprintf("**Matakan cash-out na gaske:** Wallet → Cash out, aƙalla **%s**, caji **%s**, sai **admin ya amince** (tabbataccen email, asusu ya kai awa %d). Cash-out ɗaya kaɗai ke jira a lokaci guda; za ka iya sokewa yayin jira. Ba zan iya amincewa, gaggautawa ko motsa kuɗi ba.",
			min, fee, cashoutMinAccountAgeH)
	}
	return fmt.Sprintf("**Live cash-out steps:** Wallet → Cash out, minimum **%s**, flat fee **%s**, **admin approval** required (verified email, account at least %d hours old). Only one cash-out can wait at a time; you can cancel while pending. I can't approve, speed up or move money.",
		min, fee, cashoutMinAccountAgeH)
}

// supportCashoutAnswer: status first, ticket only if actually
// pending/failed or the user insists. Never shows contracts.
func (s *Server) supportCashoutAnswer(userID int64, channel, question, lower, lang string) supportResult {
	res := supportResult{Lang: lang, Disclaimer: supportDisclaimer(lang),
		Suggest: suggestionsFor(lang), Source: "account-tool", Topic: "cashout"}
	insists := supportInsists(lower)
	steps := s.supportCashoutSteps(lang)
	escalate := func(answer string) supportResult {
		if lang == "ha" {
			answer += "\n\nNa buɗe ticket (sev3) ga admin kuma na sanar da su. Za su duba su amsa — ba zan iya yanke hukuncin kuɗi da kaina ba."
		} else {
			answer += "\n\nI've opened a sev3 ticket for the admin and notified them. They'll review and reply — I can't decide money cases myself."
		}
		res.TicketID = s.supportCreateTicket(userID, channel, "money", 3, question, answer)
		res.Answer, res.Source, res.Escalated, res.Severity = answer, "escalation", true, 3
		return res
	}
	if userID == 0 {
		answer := steps
		if lang == "ha" {
			answer = "Ban iya duba cash-out ɗinka ba tukuna — shiga KudiCircle ko haɗa Telegram ɗinka (Security → Telegram), sannan tambaye ni sake.\n\n" + answer
		} else {
			answer = "I can't check your cash-out yet — sign in to KudiCircle or link Telegram (Security → Telegram), then ask me again.\n\n" + answer
		}
		if insists {
			return escalate(answer)
		}
		res.Answer = answer
		return res
	}
	rows, stuck, err := s.supportCashoutRows(userID)
	if err != nil {
		res.Answer = supportToolError(lang) + "\n\n" + steps
		if insists {
			return escalate(res.Answer)
		}
		return res
	}
	var b strings.Builder
	if len(rows) == 0 {
		if lang == "ha" {
			b.WriteString("**Na duba asusunka kaɗai: ba a sami buƙatar cash-out ba.**\n\nIdan ka yi tsammanin ɗaya, tabbatar kana cikin asusun da ya dace ka duba Wallet history. Idan har yanzu kana buƙatar admin, ce **“open ticket”**.\n\n")
		} else {
			b.WriteString("**I checked only your account: no cash-out request found.**\n\nIf you expected one, make sure you're in the right account and check Wallet history. If you still need an admin, say **“open ticket”**.\n\n")
		}
	} else {
		if lang == "ha" {
			b.WriteString("**Cash-out ɗinka** (karantawa kaɗai)\n\n")
		} else {
			b.WriteString("**Your cash-outs** (read-only)\n\n")
		}
		for _, r := range rows {
			line := fmt.Sprintf("- #%d — %s, fee %s, status **%s**", r.ID,
				formatNaira(r.AmountKobo), formatNaira(r.FeeKobo), r.Status)
			if r.TransferStatus != "" {
				line += ", payout " + r.TransferStatus
			}
			line += " (" + r.CreatedAt + ")"
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
		if !stuck {
			if lang == "ha" {
				b.WriteString("Babu cash-out mai jira ko payout da ya gaza a asusunka yanzu, don haka ban buɗe ticket ba. Idan har yanzu kana buƙatar admin, ce **“open ticket”**.\n\n")
			} else {
				b.WriteString("No pending cash-out or failed payout on your account right now, so I haven't opened a ticket. If you still need an admin, say **“open ticket”**.\n\n")
			}
		}
	}
	b.WriteString(steps)
	if stuck || insists {
		return escalate(b.String())
	}
	res.Answer = b.String()
	return res
}

func (s *Server) supportToolEscrow(userID int64, lang string) string {
	rows, err := s.db.Query(`SELECT title,status,amount_kobo-COALESCE(released_kobo,0)-COALESCE(refunded_kobo,0),
		CASE WHEN client_id=? THEN 'client' ELSE 'freelancer' END
		FROM contracts WHERE client_id=? OR freelancer_id=?
		ORDER BY updated_at DESC LIMIT 5`, userID, userID, userID)
	if err != nil {
		return supportToolError(lang)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var title, status, role string
		var amt int64
		if rows.Scan(&title, &status, &amt, &role) == nil {
			lines = append(lines, fmt.Sprintf("- %s — %s, %s (%s)", assistantTruncate(title, 60), status, formatNaira(amt), role))
		}
	}
	if len(lines) == 0 {
		if lang == "ha" {
			return "Ba ka da contract tukuna. Nemi aiki ko wallafa job a Freelance, escrow zai kare kuɗin."
		}
		return "You have no contracts yet. Find work or post a job in Freelance — escrow protects the money."
	}
	head := "**Your latest contracts** (read-only)\n\n"
	if lang == "ha" {
		head = "**Kwangilolinka na baya-bayan nan** (karantawa kaɗai)\n\n"
	}
	return head + strings.Join(lines, "\n")
}

func (s *Server) supportToolJobs(userID int64, lang string) string {
	rows, err := s.db.Query(`SELECT title,status,budget_kobo FROM jobs WHERE client_id=?
		ORDER BY updated_at DESC LIMIT 5`, userID)
	if err != nil {
		return supportToolError(lang)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var title, status string
		var budget int64
		if rows.Scan(&title, &status, &budget) == nil {
			lines = append(lines, fmt.Sprintf("- %s — %s, %s", assistantTruncate(title, 60), status, formatNaira(budget)))
		}
	}
	if len(lines) == 0 {
		if lang == "ha" {
			return "Ba ka wallafa job tukuna. Wallafa a Freelance → Post a job."
		}
		return "You haven't posted a job yet. Post one in Freelance → Post a job."
	}
	head := "**Jobs you posted** (read-only)\n\n"
	if lang == "ha" {
		head = "**Ayyukan da ka wallafa** (karantawa kaɗai)\n\n"
	}
	return head + strings.Join(lines, "\n")
}

func (s *Server) supportToolProposals(userID int64, lang string) string {
	rows, err := s.db.Query(`SELECT j.title,p.status,p.price_kobo FROM proposals p
		JOIN jobs j ON j.id=p.job_id WHERE p.freelancer_id=?
		ORDER BY p.updated_at DESC LIMIT 5`, userID)
	if err != nil {
		return supportToolError(lang)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var title, status string
		var price int64
		if rows.Scan(&title, &status, &price) == nil {
			lines = append(lines, fmt.Sprintf("- %s — %s, %s", assistantTruncate(title, 60), status, formatNaira(price)))
		}
	}
	if len(lines) == 0 {
		if lang == "ha" {
			return "Ba ka aika proposal tukuna. Duba ayyuka a Freelance ka aika proposal ɗaya ga kowane job."
		}
		return "You haven't sent a proposal yet. Browse jobs in Freelance and send one proposal per job."
	}
	head := "**Your proposals** (read-only)\n\n"
	if lang == "ha" {
		head = "**Proposals ɗinka** (karantawa kaɗai)\n\n"
	}
	return head + strings.Join(lines, "\n")
}

func (s *Server) supportToolProfile(userID int64, lang string) string {
	var emailVerified int
	var headline, bio, location, avatar string
	err := s.db.QueryRow(`SELECT email_verified,headline,bio,location,avatar_url FROM users WHERE id=?`, userID).
		Scan(&emailVerified, &headline, &bio, &location, &avatar)
	if err != nil {
		return supportToolError(lang)
	}
	labels := []string{"Email verified", "Headline", "About/bio", "Location", "Profile photo"}
	if lang == "ha" {
		labels = []string{"Tabbatar da email", "Headline", "Bayani/bio", "Wuri", "Hoton profile"}
	}
	checks := []struct {
		label string
		done  bool
	}{
		{labels[0], emailVerified == 1},
		{labels[1], headline != ""},
		{labels[2], bio != ""},
		{labels[3], location != ""},
		{labels[4], avatar != ""},
	}
	done := 0
	var lines []string
	for _, c := range checks {
		mark := "⬜"
		if c.done {
			mark = "✅"
			done++
		}
		lines = append(lines, mark+" "+c.label)
	}
	if lang == "ha" {
		return fmt.Sprintf("**Profile ɗinka: %d/%d**\n\n%s\n\nCika a Settings → Profile don samun Profile Star da amincewar clients.", done, len(checks), strings.Join(lines, "\n"))
	}
	return fmt.Sprintf("**Your profile: %d/%d complete**\n\n%s\n\nComplete it in Settings → Profile to earn Profile Star and client trust.", done, len(checks), strings.Join(lines, "\n"))
}

func supportToolError(lang string) string {
	if lang == "ha" {
		return "Ban iya karanta wannan bayani yanzu ba. Gwada sake, ko duba shafin da ya dace a app ɗin."
	}
	return "I couldn't read that just now. Try again, or check the relevant page in the app."
}

func (s *Server) supportRunTool(tool string, userID int64, lang string) string {
	switch tool {
	case "wallet":
		return s.supportToolWallet(userID, lang)
	case "escrow":
		return s.supportToolEscrow(userID, lang)
	case "jobs":
		return s.supportToolJobs(userID, lang)
	case "proposals":
		return s.supportToolProposals(userID, lang)
	case "profile":
		return s.supportToolProfile(userID, lang)
	}
	return supportToolError(lang)
}

// --- tickets + escalation ---

func (s *Server) supportCreateTicket(userID int64, channel, category string, severity int, question, answer string) int64 {
	var uid any
	if userID > 0 {
		uid = userID
	}
	res, err := s.db.Exec(`INSERT INTO support_tickets(user_id,channel,category,severity,question,answer)
		VALUES(?,?,?,?,?,?)`, uid, channel, category, severity,
		assistantTruncate(question, 500), assistantTruncate(answer, 1500))
	if err != nil {
		return 0
	}
	id, _ := res.LastInsertId()
	// Opaque ops event: fixed codes only, no names/amounts/free text.
	emitOpsEvent(s.db, "support_ticket", severity, "support_ticket",
		opsEntityID(id), "support_"+category, "review_ticket")
	return id
}

type supportResult struct {
	Answer     string
	Lang       string
	Source     string
	Topic      string
	TicketID   int64
	Escalated  bool
	Severity   int
	Suggest    []string
	Disclaimer string
}

func supportDisclaimer(lang string) string {
	if lang == "ha" {
		return "Kudi mataimakin AI ne, na iya yin kuskure. Ba ya motsa kuɗi, ba ya neman password/OTP/bayanin banki."
	}
	return "Kudi is an AI assistant and can make mistakes. It never moves money and never asks for passwords, OTPs or bank details."
}

// supportAnswer is the shared brain for web widget + Telegram.
// userID 0 = unlinked/guest: FAQ only, no account tools.
func (s *Server) supportAnswer(ctx context.Context, userID int64, channel, question, langHint string, history []assistantMsg) supportResult {
	lang := assistantLang(question, langHint)
	lower := strings.ToLower(question)
	res := supportResult{Lang: lang, Disclaimer: supportDisclaimer(lang), Suggest: suggestionsFor(lang)}

	// Hard guardrails first. Own-balance phrases are allowed here
	// (signed-in tool), unlike the public assistant.
	for _, bad := range assistantRefuse {
		if bad == "my password" || strings.Contains(bad, "balance") {
			continue // handled below / own-account tool
		}
		if strings.Contains(lower, bad) {
			res.Answer, res.Source = assistantRefusal(lang), "guardrail"
			return res
		}
	}
	if containsAny(lower, "my password is", "what is my password", "password dina ne", "otp is", "otp dina", "card number", "bank account number") {
		res.Answer = assistantRefusal(lang)
		if lang == "ha" {
			res.Answer = "Don Allah kada ka raba password, OTP, lambar kati ko banki da kowa — har da ni. Idan ka riga ka raba, canza password ɗinka yanzu a Settings → Security."
		} else {
			res.Answer = "Please never share your password, OTP, card or bank details with anyone — including me. If you already did, change your password now in Settings → Security."
		}
		res.Source = "guardrail"
		return res
	}
	if containsAny(lower, "send money", "transfer money", "aika kudi", "aika kuɗi", "release escrow for me", "refund me now", "ban this user", "freeze his", "freeze her") {
		if lang == "ha" {
			res.Answer = "Ba zan iya motsa kuɗi, saki escrow, mayar da kuɗi ko hana wani ba. Yi haka a Wallet/contract da kanka, ko na buɗe ticket ga admin idan kana buƙatar taimako."
		} else {
			res.Answer = "I can't move money, release escrow, refund, ban or freeze anyone. Do that yourself in Wallet/the contract, or ask me to open a ticket for the admin."
		}
		res.Source = "guardrail"
		return res
	}

	// Cash-out stuck/pending/status: own status first; sev3 ticket
	// only if actually pending/failed or user insists. Never contracts.
	if supportCashoutIntent(lower) {
		return s.supportCashoutAnswer(userID, channel, question, lower, lang)
	}

	// Escalation topics: ticket + ops event, plus helpful status.
	if cat, sev, esc := supportClassify(lower); esc {
		answer := ""
		if tool := supportAccountIntent(lower); tool != "" && userID > 0 {
			answer = s.supportRunTool(tool, userID, lang) + "\n\n"
		} else if userID > 0 && (cat == "money" || cat == "dispute") {
			answer = s.supportToolEscrow(userID, lang) + "\n\n"
		}
		if lang == "ha" {
			answer += "Na buɗe ticket ga admin kuma na sanar da su. Za su duba su amsa — ba zan iya yanke hukuncin kuɗi/dispute da kaina ba."
		} else {
			answer += "I've opened a ticket for the admin and notified them. They'll review and reply — I can't decide money/dispute cases myself."
		}
		res.TicketID = s.supportCreateTicket(userID, channel, cat, sev, question, answer)
		res.Answer, res.Source, res.Topic = answer, "escalation", cat
		res.Escalated, res.Severity = true, sev
		return res
	}

	// Own-account read-only tools.
	if tool := supportAccountIntent(lower); tool != "" {
		if userID == 0 {
			if lang == "ha" {
				res.Answer = "Don duba asusunka, shiga KudiCircle ko haɗa Telegram ɗinka (Security → Telegram), sannan tambaye ni sake."
			} else {
				res.Answer = "To check your own account, sign in to KudiCircle or link Telegram (Security → Telegram), then ask me again."
			}
			res.Source, res.Topic = "needs-link", tool
			return res
		}
		res.Answer, res.Source, res.Topic = s.supportRunTool(tool, userID, lang), "account-tool", tool
		return res
	}

	// FAQ from approved KB, cached; LLM polish optional/guarded.
	kb := retrieveKB(question, 3)
	if len(kb) == 0 {
		answer := assistantFallback(lang)
		if lang == "ha" {
			answer += "\n\nNa buɗe ticket ga admin da tambayarka."
		} else {
			answer += "\n\nI've opened a ticket for the admin with your question."
		}
		res.TicketID = s.supportCreateTicket(userID, channel, "unanswered", 2, question, answer)
		res.Answer, res.Source, res.Escalated, res.Severity = answer, "fallback-ticket", true, 2
		return res
	}
	best := kb[0]
	key := s.supportCacheKey(lang, question)
	dynamic := strings.Contains(best.EN+best.HA, "{realUsers}") || strings.Contains(best.EN+best.HA, "{maintenanceStatus}")
	if cached, ok := supportFAQCache.Load(key); ok && !dynamic {
		res.Answer, res.Source, res.Topic = cached.(string), "knowledge-base-cache", best.ID
		res.Suggest = followUpsFor(best.ID, lang)
		return res
	}
	answer := s.fillKnowledge(best.EN, lang)
	if lang == "ha" && best.HA != "" {
		answer = s.fillKnowledge(best.HA, lang)
	}
	source := "knowledge-base"
	if llm := s.llmAnswer(ctx, lang, question, history, kb); llm != "" {
		answer, source = llm, "ai+knowledge-base"
	}
	if !dynamic {
		supportFAQCache.Store(key, answer)
	}
	res.Answer, res.Source, res.Topic = answer, source, best.ID
	res.Suggest = followUpsFor(best.ID, lang)
	return res
}

// --- HTTP handlers ---

func (s *Server) supportChat(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.rateLimitAuth(fmt.Sprintf("support-user:%d", user.ID), 60, time.Hour) ||
		!s.rateLimitAuth("support-ip:"+s.clientIP(r), 60, 10*time.Minute) {
		failTooMany(w, 60, "too many questions — please wait a moment")
		return
	}
	var in struct {
		Message string         `json:"message"`
		Lang    string         `json:"lang"`
		History []assistantMsg `json:"history"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	q := strings.TrimSpace(in.Message)
	if q == "" || len([]rune(q)) > 500 {
		fail(w, 400, "message must be 1–500 characters")
		return
	}
	if len(in.History) > 6 {
		in.History = in.History[len(in.History)-6:]
	}
	res := s.supportAnswer(r.Context(), user.ID, "web", q, in.Lang, in.History)
	writeJSON(w, 200, map[string]any{
		"answer": res.Answer, "lang": res.Lang, "source": res.Source, "topic": res.Topic,
		"ticketId": res.TicketID, "escalated": res.Escalated, "severity": res.Severity,
		"suggestions": res.Suggest, "disclaimer": res.Disclaimer,
	})
}

func (s *Server) supportFeedback(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		TicketID int64 `json:"ticketId"`
		Rating   int   `json:"rating"` // 1 up, -1 down
	}
	if err := readJSON(r, &in); err != nil || in.TicketID <= 0 || (in.Rating != 1 && in.Rating != -1) {
		fail(w, 400, "ticketId and rating (1 or -1) required")
		return
	}
	res, err := s.db.Exec(`UPDATE support_tickets SET rating=?,updated_at=datetime('now')
		WHERE id=? AND user_id=?`, in.Rating, in.TicketID, user.ID)
	if err != nil {
		fail(w, 500, "could not save feedback")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "ticket not found")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) adminSupportTickets(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT t.id,COALESCE(t.user_id,0),COALESCE(u.username,''),t.channel,t.category,
		t.severity,t.status,t.question,t.answer,t.rating,t.created_at
		FROM support_tickets t LEFT JOIN users u ON u.id=t.user_id
		ORDER BY t.severity DESC,t.created_at DESC LIMIT 100`)
	if err != nil {
		fail(w, 500, "could not load tickets")
		return
	}
	defer rows.Close()
	tickets := []map[string]any{}
	for rows.Next() {
		var id, uid int64
		var username, channel, category, status, question, answer, created string
		var severity, rating int
		if rows.Scan(&id, &uid, &username, &channel, &category, &severity, &status, &question, &answer, &rating, &created) == nil {
			tickets = append(tickets, map[string]any{
				"id": id, "userId": uid, "username": username, "channel": channel,
				"category": category, "severity": severity, "status": status,
				"question": question, "answer": answer, "rating": rating, "createdAt": created,
			})
		}
	}
	writeJSON(w, 200, map[string]any{"tickets": tickets})
}

func (s *Server) adminSupportKB(w http.ResponseWriter, r *http.Request, user *User) {
	ids := make([]string, 0, len(assistantKB))
	for _, e := range assistantKB {
		ids = append(ids, e.ID)
	}
	writeJSON(w, 200, map[string]any{
		"version": supportKBVersion, "updatedAt": supportKBUpdatedAt,
		"entries": len(assistantKB), "entryIds": ids,
		"source": "internal/app/support_kb.json (embedded; deploy to update)",
	})
}

// --- Telegram /support ---

func (s *Server) telegramSupportReply(ctx context.Context, msg *tgMessage, arg string, link *telegramLink) {
	if strings.TrimSpace(arg) == "" {
		_ = s.telegramSend(ctx, msg.Chat.ID,
			"🛟 <b>KudiCircle support</b> (AI assistant, EN/Hausa)\n\nAsk like: <code>/support my escrow status</code>, <code>/support cash out stuck</code>, <code>/support yaya escrow ke aiki?</code>\n\nLinked accounts can check own wallet/jobs/proposals/escrow read-only. Money/dispute problems open a ticket for the admin. I never ask for password, OTP or bank details.",
			s.mainKeyboard(link != nil))
		return
	}
	if len([]rune(arg)) > 500 {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Please keep questions under 500 characters. 🤖", nil)
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("tg-support:%d", msg.From.ID), 20, 10*time.Minute) {
		_ = s.telegramSend(ctx, msg.Chat.ID, "Too many questions — wait a small moment. 🙏", nil)
		return
	}
	var userID int64
	if link != nil {
		userID = link.UserID
	}
	res := s.supportAnswer(ctx, userID, "telegram", arg, "", nil)
	answer := strings.ReplaceAll(res.Answer, "**", "")
	text := "🛟 " + tgEsc(answer)
	if res.TicketID > 0 {
		text += fmt.Sprintf("\n\n🎫 Ticket #%d", res.TicketID)
	}
	text += "\n\n<i>" + tgEsc(res.Disclaimer) + "</i>"
	_ = s.telegramSend(ctx, msg.Chat.ID, text, s.mainKeyboard(link != nil))
}
