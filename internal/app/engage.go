package app

// Items 9–12: push-pref enforcement + login alerts, email digests,
// Hausa/English language preference, saved-search/job-alert polish.
//
// What already existed and is reused (not duplicated):
//   - 9: notification_prefs + quiet hours + Settings UI (platform.go /
//     Platform.tsx) and login-alert prefs (security2.go). This file
//     wires the missing enforcement (push gate in growth.go deliverPush,
//     in-app gate for notifyTx in money.go) and actually sends the
//     login alert (in-app + push + email) on a new device/IP.
//   - 10: a last-24h digest *preview* (platform.go). This file adds the
//     real opt-in email digest over SMTP (mail.go), signed unsubscribe,
//     an hourly scheduler goroutine, an admin trigger and a cron
//     endpoint. Default OFF; empty digests are never sent.
//   - 11: language preference storage here; strings/toggle in
//     web/src/i18n.tsx (English fallback).
//   - 12: saved_searches + notifyJobAlerts (market.go). This file adds
//     PATCH (pause/resume/edit), match preview, dedupe on create and
//     match bookkeeping; market.go matching no longer requires a
//     freelancer profile and keyword+skills now both apply.
//
// Env: PUBLIC_BASE_URL (absolute links in email), DIGEST_CRON_SECRET
// (enables POST /api/cron/email-digests), DIGEST_SCHEDULER=off
// (disable the in-process hourly scheduler), SMTP_* (mail.go).

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- migration (additive, idempotent) ---

func (s *Server) migrateEngage() error {
	s.addColumn("users", "language", "TEXT NOT NULL DEFAULT 'en'")
	// saved_searches is created by migrateMarket, which runs before this.
	s.addColumn("saved_searches", "last_matched_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("saved_searches", "match_count", "INTEGER NOT NULL DEFAULT 0")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS app_settings(
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS email_digest_prefs(
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  frequency TEXT NOT NULL DEFAULT 'off' CHECK(frequency IN ('off','daily','weekly')),
  last_sent_at TEXT NOT NULL DEFAULT '',
  last_checked_at TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);`)
	return err
}

func (s *Server) registerEngageRoutes(mux *http.ServeMux) {
	// 10 email digests
	mux.HandleFunc("GET /api/me/email-digest", s.requireAuth(s.getEmailDigest))
	mux.HandleFunc("PUT /api/me/email-digest", s.requireAuth(s.putEmailDigest))
	mux.HandleFunc("POST /api/me/email-digest/send-now", s.requireAuth(s.sendMyDigestNow))
	mux.HandleFunc("GET /api/email-digest/unsubscribe", s.digestUnsubscribe)
	mux.HandleFunc("POST /api/email-digest/unsubscribe", s.digestUnsubscribe)
	mux.HandleFunc("POST /api/admin/email-digests/run", s.requireAuth(s.adminRunDigests))
	mux.HandleFunc("POST /api/cron/email-digests", s.cronRunDigests)
	// 11 language preference
	mux.HandleFunc("GET /api/me/language", s.requireAuth(s.getLanguage))
	mux.HandleFunc("PUT /api/me/language", s.requireAuth(s.putLanguage))
	// 12 saved-search management (list/create/delete live in market.go)
	mux.HandleFunc("PATCH /api/saved-searches/{id}", s.requireAuth(s.patchSavedSearch))
	mux.HandleFunc("GET /api/saved-searches/{id}/matches", s.requireAuth(s.savedSearchMatches))
}

// --- 9a: preference enforcement helpers ---

// shouldNotifyTx is shouldNotify's in-app check inside a transaction,
// for notifyTx (money.go) which has no *Server. Push prefs + quiet
// hours are enforced at delivery time in deliverPush (growth.go), so a
// preference change also suppresses already-queued pushes.
func shouldNotifyTx(tx *sql.Tx, userID int64, kind string) bool {
	cat := notificationCategory(kind)
	if cat == "security" {
		return true
	}
	var inApp int
	err := tx.QueryRow(`SELECT in_app FROM notification_prefs WHERE user_id=? AND category=?`,
		userID, cat).Scan(&inApp)
	if err != nil {
		return true // no row (or prefs table not migrated yet) = defaults on
	}
	return inApp == 1
}

// notifySelf records a notification addressed to the user themselves
// (login alerts). notify() drops userID==actorID, so this inserts
// directly; actor is the user, which the notifications list joins on.
func (s *Server) notifySelf(userID int64, kind, text string, refID int64) {
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO notifications(user_id,actor_id,kind,text,ref_id) VALUES(?,?,?,?,?)`,
		userID, userID, kind, text, refID)
	if err != nil {
		return
	}
	notificationID, _ := res.LastInsertId()
	enqueuePushTx(tx, notificationID, userID, kind, text, refID)
	s.enqueueTelegramTx(tx, notificationID, userID, kind, text)
	if err := tx.Commit(); err != nil {
		return
	}
	go s.dispatchPushQueue()
	go s.dispatchTelegramQueue()
}

// --- 9b: login alerts on new device / IP ---

type loginAlertDecision struct {
	send      bool
	newDevice bool
	newIP     bool
}

// prepareLoginAlert must be called BEFORE the "login" security event
// for this sign-in is recorded, so history contains only prior logins.
// Rules: honour login_alerts / login_alert_new_device_only
// (security2.go); the first-ever login never alerts (no baseline —
// that is normally the signup session); newDeviceOnly alerts only when
// the user-agent or the IP has never signed in before, otherwise every
// login alerts.
func (s *Server) prepareLoginAlert(r *http.Request, userID int64) loginAlertDecision {
	enabled, newDeviceOnly := s.loginAlertsEnabled(userID)
	if !enabled {
		return loginAlertDecision{}
	}
	var prior int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM security_events WHERE user_id=? AND kind='login'`,
		userID).Scan(&prior)
	if prior == 0 {
		return loginAlertDecision{}
	}
	ua := r.UserAgent()
	if len(ua) > 300 {
		ua = ua[:300]
	}
	ip := s.clientIP(r)
	var knownDevice, knownIP int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM security_events
		WHERE user_id=? AND kind='login' AND user_agent=?`, userID, ua).Scan(&knownDevice)
	if ip != "" {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM security_events
			WHERE user_id=? AND kind='login' AND ip=?`, userID, ip).Scan(&knownIP)
	}
	dec := loginAlertDecision{newDevice: knownDevice == 0, newIP: ip != "" && knownIP == 0}
	if newDeviceOnly && !dec.newDevice && !dec.newIP {
		return loginAlertDecision{}
	}
	dec.send = true
	return dec
}

// deliverLoginAlert sends the in-app/push notification and (for a
// verified email, capped at 5/day) an email. Call after the session
// has started, so a failed session never alerts.
func (s *Server) deliverLoginAlert(r *http.Request, u *User, dec loginAlertDecision) {
	if !dec.send {
		return
	}
	device := deviceLabel(r.UserAgent())
	ip := s.clientIP(r)
	what := "New sign-in"
	switch {
	case dec.newDevice && dec.newIP:
		what = "New sign-in from a new device and location"
	case dec.newDevice:
		what = "New sign-in from a new device"
	case dec.newIP:
		what = "New sign-in from a new location"
	}
	text := what + ": " + device
	if ip != "" {
		text += " (IP " + ip + ")"
	}
	text += ". If this wasn't you, change your password and sign out other devices in Security."
	s.notifySelf(u.ID, "login_alert", text, 0)
	s.recordSecurityEventReq(r, u.ID, "login_alert", text)

	if !u.EmailVerified || u.Email == "" {
		return // never email an unverified address someone may not own
	}
	var sentToday int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM security_events
		WHERE user_id=? AND kind='login_alert_email' AND created_at > datetime('now','-1 day')`,
		u.ID).Scan(&sentToday)
	if sentToday >= 5 {
		return
	}
	s.recordSecurityEventReq(r, u.ID, "login_alert_email", device)
	body := "Hello " + u.Name + ",\n\n" +
		what + " to your KudiCircle account.\n\n" +
		"Device: " + device + "\n"
	if ip != "" {
		body += "IP address: " + ip + "\n"
	}
	body += "Time: " + time.Now().UTC().Format("2006-01-02 15:04 UTC") + "\n\n" +
		"If this was you, no action is needed.\n" +
		"If this wasn't you, sign in, change your password, and sign out other devices under Security:\n" +
		s.baseURL(r) + "/\n\n— KudiCircle\n"
	to := u.Email
	go func() {
		sent, err := sendPlainEmailFn(to, "KudiCircle security alert: "+strings.ToLower(what), body, nil)
		if err != nil {
			log.Printf("[login-alert] smtp send to=%s failed: %v", to, err)
		} else if !sent {
			log.Printf("[login-alert] to=%s (SMTP not configured, email not sent)", to)
		}
	}()
}

// --- 11: language preference (en | ha) ---

func validLanguage(v string) bool { return v == "en" || v == "ha" }

func (s *Server) userLanguage(userID int64) string {
	lang := "en"
	_ = s.db.QueryRow(`SELECT language FROM users WHERE id=?`, userID).Scan(&lang)
	if !validLanguage(lang) {
		return "en"
	}
	return lang
}

func (s *Server) getLanguage(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, map[string]string{"language": s.userLanguage(user.ID)})
}

func (s *Server) putLanguage(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Language string `json:"language"`
	}
	if err := readJSON(r, &in); err != nil || !validLanguage(in.Language) {
		fail(w, 400, "language must be 'en' or 'ha'")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET language=? WHERE id=?`, in.Language, user.ID); err != nil {
		fail(w, 500, "could not save language")
		return
	}
	writeJSON(w, 200, map[string]string{"language": in.Language})
}

// --- 12: saved-search matching + management ---

// savedSearchMatchesJob reports whether a job matches a saved search.
// Keyword (title/description/skills) and skills and budget all apply;
// an empty criterion matches everything.
func savedSearchMatchesJob(keyword string, wantSkills []string, minB, maxB int64,
	title, description string, jobSkills []string, budget int64) bool {
	if minB > 0 && budget < minB {
		return false
	}
	if maxB > 0 && budget > maxB {
		return false
	}
	if kw := strings.ToLower(strings.TrimSpace(keyword)); kw != "" {
		hay := strings.ToLower(title + " " + description + " " + strings.Join(jobSkills, " "))
		if !strings.Contains(hay, kw) {
			return false
		}
	}
	if len(wantSkills) > 0 {
		found := false
		for _, want := range wantSkills {
			for _, have := range jobSkills {
				if strings.EqualFold(want, have) {
					found = true
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (s *Server) loadSavedSearch(userID, id int64) (savedSearch, bool) {
	var ss savedSearch
	var skills string
	var alerts int
	err := s.db.QueryRow(`SELECT id,keyword,skills_json,min_budget_kobo,max_budget_kobo,alerts,created_at,
		COALESCE(last_matched_at,''),COALESCE(match_count,0)
		FROM saved_searches WHERE id=? AND user_id=?`, id, userID).
		Scan(&ss.ID, &ss.Keyword, &skills, &ss.MinBudgetKobo, &ss.MaxBudgetKobo, &alerts,
			&ss.CreatedAt, &ss.LastMatchedAt, &ss.MatchCount)
	if err != nil {
		return ss, false
	}
	ss.Skills = parseSkills(skills)
	ss.Alerts = alerts == 1
	return ss, true
}

// patchSavedSearch edits/pauses/resumes one saved search. Only fields
// present in the JSON change.
func (s *Server) patchSavedSearch(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Keyword       *string   `json:"keyword"`
		Skills        *[]string `json:"skills"`
		MinBudgetKobo *int64    `json:"minBudgetKobo"`
		MaxBudgetKobo *int64    `json:"maxBudgetKobo"`
		Alerts        *bool     `json:"alerts"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	ss, ok := s.loadSavedSearch(user.ID, pathID(r, "id"))
	if !ok {
		fail(w, 404, "saved search not found")
		return
	}
	if in.Keyword != nil {
		ss.Keyword = strings.TrimSpace(*in.Keyword)
	}
	if in.Skills != nil {
		skills, valid := cleanSkills(*in.Skills, 10)
		if !valid {
			fail(w, 400, "check skills")
			return
		}
		ss.Skills = skills
	}
	if in.MinBudgetKobo != nil {
		ss.MinBudgetKobo = *in.MinBudgetKobo
	}
	if in.MaxBudgetKobo != nil {
		ss.MaxBudgetKobo = *in.MaxBudgetKobo
	}
	if in.Alerts != nil {
		ss.Alerts = *in.Alerts
	}
	if len(ss.Keyword) > 100 || ss.MinBudgetKobo < 0 || ss.MaxBudgetKobo < 0 ||
		(ss.MaxBudgetKobo > 0 && ss.MinBudgetKobo > ss.MaxBudgetKobo) {
		fail(w, 400, "check keyword, skills, and budget range")
		return
	}
	if _, err := s.db.Exec(`UPDATE saved_searches SET keyword=?,skills_json=?,min_budget_kobo=?,
		max_budget_kobo=?,alerts=? WHERE id=? AND user_id=?`,
		ss.Keyword, skillsJSON(ss.Skills), ss.MinBudgetKobo, ss.MaxBudgetKobo,
		boolInt(ss.Alerts), ss.ID, user.ID); err != nil {
		fail(w, 500, "could not update saved search")
		return
	}
	writeJSON(w, 200, ss)
}

type jobMatch struct {
	ID         int64    `json:"id"`
	Title      string   `json:"title"`
	BudgetKobo int64    `json:"budgetKobo"`
	Skills     []string `json:"skills"`
	CreatedAt  string   `json:"createdAt"`
}

// openJobMatches returns open jobs (not the user's own) matching a
// saved search, newest first. since="" means no time filter.
func (s *Server) openJobMatches(userID int64, ss savedSearch, since string, limit int) []jobMatch {
	rows, err := s.db.Query(`SELECT j.id,j.title,j.description,j.skills_json,j.budget_kobo,j.created_at
		FROM jobs j JOIN users u ON u.id=j.client_id
		WHERE j.status='open' AND u.is_banned=0 AND j.client_id<>?
		  AND (?='' OR j.created_at>?)
		ORDER BY j.id DESC LIMIT 200`, userID, since, since)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []jobMatch{}
	for rows.Next() && len(out) < limit {
		var m jobMatch
		var desc, skillsRaw string
		if rows.Scan(&m.ID, &m.Title, &desc, &skillsRaw, &m.BudgetKobo, &m.CreatedAt) != nil {
			continue
		}
		m.Skills = parseSkills(skillsRaw)
		if savedSearchMatchesJob(ss.Keyword, ss.Skills, ss.MinBudgetKobo, ss.MaxBudgetKobo,
			m.Title, desc, m.Skills, m.BudgetKobo) {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) savedSearchMatches(w http.ResponseWriter, r *http.Request, user *User) {
	ss, ok := s.loadSavedSearch(user.ID, pathID(r, "id"))
	if !ok {
		fail(w, 404, "saved search not found")
		return
	}
	writeJSON(w, 200, map[string]any{
		"search":  ss,
		"matches": s.openJobMatches(user.ID, ss, "", 20),
	})
}

// --- 10: email digests (opt-in, default off) ---

type digestPrefs struct {
	Frequency     string `json:"frequency"` // off|daily|weekly
	LastSentAt    string `json:"lastSentAt"`
	LastCheckedAt string `json:"lastCheckedAt"`
}

func (s *Server) loadDigestPrefs(userID int64) digestPrefs {
	p := digestPrefs{Frequency: "off"}
	_ = s.db.QueryRow(`SELECT frequency,last_sent_at,last_checked_at
		FROM email_digest_prefs WHERE user_id=?`, userID).
		Scan(&p.Frequency, &p.LastSentAt, &p.LastCheckedAt)
	if p.Frequency != "daily" && p.Frequency != "weekly" {
		p.Frequency = "off"
	}
	return p
}

func (s *Server) getEmailDigest(w http.ResponseWriter, r *http.Request, user *User) {
	p := s.loadDigestPrefs(user.ID)
	writeJSON(w, 200, map[string]any{
		"frequency": p.Frequency, "lastSentAt": p.LastSentAt,
		"smtpConfigured": smtpConfigured(), "emailVerified": user.EmailVerified,
	})
}

func (s *Server) putEmailDigest(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Frequency string `json:"frequency"`
	}
	if err := readJSON(r, &in); err != nil ||
		(in.Frequency != "off" && in.Frequency != "daily" && in.Frequency != "weekly") {
		fail(w, 400, "frequency must be 'off', 'daily', or 'weekly'")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO email_digest_prefs(user_id,frequency,updated_at)
		VALUES(?,?,datetime('now'))
		ON CONFLICT(user_id) DO UPDATE SET frequency=excluded.frequency,updated_at=datetime('now')`,
		user.ID, in.Frequency); err != nil {
		fail(w, 500, "could not save digest preference")
		return
	}
	s.getEmailDigest(w, r, user)
}

// digestSecret is a per-install HMAC key for unsubscribe tokens,
// generated once and stored in app_settings. Rotating it (deleting
// the row) invalidates outstanding unsubscribe links.
func (s *Server) digestSecret() []byte {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key='digest_unsubscribe_secret'`).
		Scan(&v); err == nil && v != "" {
		if raw, err := hex.DecodeString(v); err == nil && len(raw) >= 16 {
			return raw
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return []byte("kudicircle-digest-fallback-secret")
	}
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO app_settings(key,value) VALUES('digest_unsubscribe_secret',?)`,
		hex.EncodeToString(raw))
	// Re-read: a concurrent first use may have won the insert.
	if err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key='digest_unsubscribe_secret'`).
		Scan(&v); err == nil {
		if stored, err := hex.DecodeString(v); err == nil && len(stored) >= 16 {
			return stored
		}
	}
	return raw
}

func (s *Server) digestUnsubscribeToken(userID int64) string {
	payload := "v1." + strconv.FormatInt(userID, 10)
	mac := hmac.New(sha256.New, s.digestSecret())
	mac.Write([]byte("digest-unsubscribe:" + payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) verifyDigestUnsubscribeToken(token string) (int64, bool) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return 0, false
	}
	uid, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || uid <= 0 {
		return 0, false
	}
	expected := s.digestUnsubscribeToken(uid)
	if subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
		return 0, false
	}
	return uid, true
}

// digestUnsubscribe handles the email footer link (GET, human) and
// RFC 8058 one-click unsubscribe (POST from the mail client). No
// login needed: the HMAC token is the credential, and it can only
// turn digests off.
func (s *Server) digestUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimitAuth("digest-unsub:"+s.clientIP(r), 30, time.Hour) {
		fail(w, 429, "too many requests, please wait")
		return
	}
	token := r.URL.Query().Get("token")
	if token == "" {
		_ = r.ParseForm()
		token = r.Form.Get("token")
	}
	uid, ok := s.verifyDigestUnsubscribeToken(token)
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	if !ok {
		w.WriteHeader(400)
		fmt.Fprint(w, "<!doctype html><title>KudiCircle</title><p>This unsubscribe link is not valid. You can turn email digests off in KudiCircle Settings → Notifications.</p>")
		return
	}
	_, _ = s.db.Exec(`INSERT INTO email_digest_prefs(user_id,frequency,updated_at)
		VALUES(?,'off',datetime('now'))
		ON CONFLICT(user_id) DO UPDATE SET frequency='off',updated_at=datetime('now')`, uid)
	w.WriteHeader(200)
	fmt.Fprint(w, "<!doctype html><title>KudiCircle</title><p>Done — email digests are off for your account. You can turn them back on any time in KudiCircle Settings → Notifications.</p>")
}

func digestWindow(freq string) time.Duration {
	if freq == "weekly" {
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

func parseDBTime(v string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02 15:04:05", v)
	return t, err == nil
}

// digestDue: due when never checked, or the last check/send is at
// least one window old (minus 30m so an hourly scheduler does not
// drift later every day).
func digestDue(p digestPrefs, now time.Time) bool {
	if p.Frequency == "off" {
		return false
	}
	last := p.LastCheckedAt
	if p.LastSentAt > last {
		last = p.LastSentAt
	}
	t, ok := parseDBTime(last)
	if !ok {
		return true
	}
	return !now.Before(t.Add(digestWindow(p.Frequency) - 30*time.Minute))
}

type digestRunResult struct {
	Sent           int  `json:"sent"`
	SkippedEmpty   int  `json:"skippedEmpty"`
	SkippedNotDue  int  `json:"skippedNotDue"`
	SkippedUnverif int  `json:"skippedUnverified"`
	Failed         int  `json:"failed"`
	SMTPConfigured bool `json:"smtpConfigured"`
	AlreadyRunning bool `json:"alreadyRunning,omitempty"`
}

var digestMu sync.Mutex

// sendPlainEmailFn is sendPlainEmail, indirected so tests can capture
// digest/login-alert mail without a real SMTP server.
var sendPlainEmailFn = sendPlainEmail

// buildDigest renders one user's digest since `since`. items==0 means
// there is nothing worth emailing (caller must not send).
func (s *Server) buildDigest(userID int64, name, freq string, since time.Time, base string) (subject, body string, items int) {
	sinceStr := since.UTC().Format("2006-01-02 15:04:05")
	var b strings.Builder
	b.WriteString("Hello " + name + ",\n\n")
	if freq == "weekly" {
		b.WriteString("Here is your KudiCircle week:\n")
	} else {
		b.WriteString("Here is your KudiCircle day:\n")
	}

	// Notifications, grouped by preference category.
	rows, err := s.db.Query(`SELECT kind,text FROM notifications
		WHERE user_id=? AND created_at>? ORDER BY id DESC LIMIT 50`, userID, sinceStr)
	if err == nil {
		byCat := map[string][]string{}
		var order []string
		for rows.Next() {
			var kind, text string
			if rows.Scan(&kind, &text) == nil {
				cat := notificationCategory(kind)
				if _, seen := byCat[cat]; !seen {
					order = append(order, cat)
				}
				byCat[cat] = append(byCat[cat], text)
				items++
			}
		}
		rows.Close()
		labels := map[string]string{}
		for _, c := range notifCategories {
			labels[c.Key] = c.Label
		}
		sort.Strings(order)
		for _, cat := range order {
			b.WriteString("\n" + labels[cat] + " (" + strconv.Itoa(len(byCat[cat])) + "):\n")
			for _, text := range byCat[cat] {
				b.WriteString("  • " + text + "\n")
			}
		}
	}

	// Jobs: matches for the user's saved searches; with no saved
	// searches, the newest open jobs (still opt-in only).
	var searches []savedSearch
	if srows, err := s.db.Query(`SELECT id,keyword,skills_json,min_budget_kobo,max_budget_kobo,alerts,created_at
		FROM saved_searches WHERE user_id=? AND alerts=1 ORDER BY id DESC LIMIT 20`, userID); err == nil {
		for srows.Next() {
			var ss savedSearch
			var skills string
			var alerts int
			if srows.Scan(&ss.ID, &ss.Keyword, &skills, &ss.MinBudgetKobo, &ss.MaxBudgetKobo,
				&alerts, &ss.CreatedAt) == nil {
				ss.Skills = parseSkills(skills)
				ss.Alerts = true
				searches = append(searches, ss)
			}
		}
		srows.Close()
	}
	seenJobs := map[int64]bool{}
	var jobs []jobMatch
	if len(searches) > 0 {
		for _, ss := range searches {
			for _, m := range s.openJobMatches(userID, ss, sinceStr, 10) {
				if !seenJobs[m.ID] {
					seenJobs[m.ID] = true
					jobs = append(jobs, m)
				}
			}
		}
	} else {
		jobs = s.openJobMatches(userID, savedSearch{}, sinceStr, 5)
	}
	if len(jobs) > 10 {
		jobs = jobs[:10]
	}
	if len(jobs) > 0 {
		if len(searches) > 0 {
			b.WriteString("\nNew jobs matching your saved searches:\n")
		} else {
			b.WriteString("\nNew open jobs:\n")
		}
		for _, j := range jobs {
			b.WriteString(fmt.Sprintf("  • %s — ₦%s", j.Title, nairaText(j.BudgetKobo)))
			if len(j.Skills) > 0 {
				b.WriteString(" (" + strings.Join(j.Skills, ", ") + ")")
			}
			b.WriteString("\n")
			items++
		}
	}

	if items == 0 {
		return "", "", 0
	}
	b.WriteString("\nOpen KudiCircle: " + base + "/\n\n")
	b.WriteString("You get this " + freq + " digest because you turned it on in Settings → Notifications.\n")
	b.WriteString("Unsubscribe: " + base + "/api/email-digest/unsubscribe?token=" +
		s.digestUnsubscribeToken(userID) + "\n\n— KudiCircle\n")
	subject = "Your KudiCircle " + freq + " digest"
	return subject, b.String(), items
}

func nairaText(kobo int64) string {
	whole := kobo / 100
	frac := kobo % 100
	if frac < 0 {
		frac = -frac
	}
	s := strconv.FormatInt(whole, 10)
	// thousands separators
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var parts []string
	for len(s) > 3 {
		parts = append([]string{s[len(s)-3:]}, parts...)
		s = s[:len(s)-3]
	}
	parts = append([]string{s}, parts...)
	out := strings.Join(parts, ",") + "." + fmt.Sprintf("%02d", frac)
	if neg {
		out = "-" + out
	}
	return out
}

// runEmailDigests sends due digests (force ignores due-ness, never
// emptiness). onlyUserID>0 limits to one user (send-now). base is the
// absolute site URL for links. Single-flight across scheduler, cron
// and manual triggers.
func (s *Server) runEmailDigests(force bool, onlyUserID int64, base string) digestRunResult {
	res := digestRunResult{SMTPConfigured: smtpConfigured()}
	if !digestMu.TryLock() {
		res.AlreadyRunning = true
		return res
	}
	defer digestMu.Unlock()
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/")
	}
	now := time.Now().UTC()
	rows, err := s.db.Query(`SELECT p.user_id,p.frequency,p.last_sent_at,p.last_checked_at,
		u.email,u.name,u.email_verified
		FROM email_digest_prefs p JOIN users u ON u.id=p.user_id
		WHERE p.frequency<>'off' AND u.is_banned=0 AND (?=0 OR p.user_id=?)
		ORDER BY p.user_id LIMIT 200`, onlyUserID, onlyUserID)
	if err != nil {
		res.Failed++
		return res
	}
	type candidate struct {
		prefs    digestPrefs
		userID   int64
		email    string
		name     string
		verified int
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if rows.Scan(&c.userID, &c.prefs.Frequency, &c.prefs.LastSentAt,
			&c.prefs.LastCheckedAt, &c.email, &c.name, &c.verified) == nil {
			cands = append(cands, c)
		}
	}
	rows.Close()

	for _, c := range cands {
		if c.verified != 1 {
			res.SkippedUnverif++
			continue
		}
		if !force && !digestDue(c.prefs, now) {
			res.SkippedNotDue++
			continue
		}
		window := digestWindow(c.prefs.Frequency)
		since := now.Add(-window)
		if t, ok := parseDBTime(c.prefs.LastSentAt); ok && t.After(since) {
			since = t
		}
		subject, body, items := s.buildDigest(c.userID, c.name, c.prefs.Frequency, since, base)
		if items == 0 {
			// Nothing to say: record the check so the next digest
			// stays on schedule, send nothing.
			_, _ = s.db.Exec(`UPDATE email_digest_prefs SET last_checked_at=datetime('now') WHERE user_id=?`, c.userID)
			res.SkippedEmpty++
			continue
		}
		if !res.SMTPConfigured {
			// Leave last_checked untouched so the digest goes out
			// once SMTP is configured.
			res.Failed++
			continue
		}
		prevChecked := c.prefs.LastCheckedAt
		_, _ = s.db.Exec(`UPDATE email_digest_prefs SET last_checked_at=datetime('now') WHERE user_id=?`, c.userID)
		unsub := base + "/api/email-digest/unsubscribe?token=" + s.digestUnsubscribeToken(c.userID)
		sent, err := sendPlainEmailFn(c.email, subject, body, map[string]string{
			"List-Unsubscribe":      "<" + unsub + ">",
			"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		})
		if err != nil || !sent {
			// Roll the check back so a transient SMTP failure is
			// retried on the next run instead of losing the window.
			_, _ = s.db.Exec(`UPDATE email_digest_prefs SET last_checked_at=? WHERE user_id=?`,
				prevChecked, c.userID)
			res.Failed++
			if err != nil {
				log.Printf("[digest] send to user %d failed: %v", c.userID, err)
			}
			continue
		}
		_, _ = s.db.Exec(`UPDATE email_digest_prefs SET last_sent_at=datetime('now'),
			last_checked_at=datetime('now') WHERE user_id=?`, c.userID)
		res.Sent++
	}
	return res
}

func (s *Server) sendMyDigestNow(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if s.loadDigestPrefs(user.ID).Frequency == "off" {
		fail(w, 400, "turn on the daily or weekly digest first")
		return
	}
	if !user.EmailVerified {
		fail(w, 400, "verify your email address first — digests only go to verified addresses")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("digest-now:%d", user.ID), 3, time.Hour) {
		fail(w, 429, "too many digest requests, please wait")
		return
	}
	res := s.runEmailDigests(true, user.ID, s.baseURL(r))
	msg := "Digest sent — check your inbox."
	switch {
	case res.AlreadyRunning:
		msg = "A digest run is already in progress; try again in a moment."
	case res.SkippedEmpty > 0:
		msg = "Nothing new to include, so no email was sent."
	case !res.SMTPConfigured:
		msg = "Email is not configured on the server yet (SMTP), so nothing was sent."
	case res.Failed > 0:
		msg = "The digest could not be sent — please try again later."
	}
	writeJSON(w, 200, map[string]any{"message": msg, "result": res})
}

func (s *Server) adminRunDigests(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	var in struct {
		Force bool `json:"force"`
	}
	_ = readJSON(r, &in) // empty body is fine (due-only run)
	s.recordAdminAudit(user.ID, "email_digests.run", "email_digests", 0,
		fmt.Sprintf("force=%v", in.Force), r)
	writeJSON(w, 200, s.runEmailDigests(in.Force, 0, s.baseURL(r)))
}

// cronRunDigests is for an external scheduler (system cron / systemd
// timer) as an alternative to the in-process goroutine:
//
//	curl -X POST -H "X-Cron-Secret: $DIGEST_CRON_SECRET" \
//	  https://<host>/api/cron/email-digests
//
// Disabled (404) unless DIGEST_CRON_SECRET is set.
func (s *Server) cronRunDigests(w http.ResponseWriter, r *http.Request) {
	secret := os.Getenv("DIGEST_CRON_SECRET")
	if secret == "" {
		fail(w, 404, "not found")
		return
	}
	given := r.Header.Get("X-Cron-Secret")
	if subtle.ConstantTimeCompare([]byte(given), []byte(secret)) != 1 {
		fail(w, 403, "forbidden")
		return
	}
	var in struct {
		Force bool `json:"force"`
	}
	_ = readJSON(r, &in)
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/")
	if base == "" {
		base = s.baseURL(r)
	}
	writeJSON(w, 200, s.runEmailDigests(in.Force, 0, base))
}

// digestScheduler runs due digests hourly. First run is delayed so
// boot (and tests, which construct many servers) never sends mail.
func (s *Server) digestScheduler() {
	if os.Getenv("DIGEST_SCHEDULER") == "off" {
		return
	}
	timer := time.NewTimer(10 * time.Minute)
	defer timer.Stop()
	for range timer.C {
		res := s.runEmailDigests(false, 0, "")
		if res.Sent > 0 || (res.Failed > 0 && res.SMTPConfigured) {
			log.Printf("[digest] scheduler run: sent=%d empty=%d notDue=%d failed=%d",
				res.Sent, res.SkippedEmpty, res.SkippedNotDue, res.Failed)
		}
		timer.Reset(time.Hour)
	}
}
