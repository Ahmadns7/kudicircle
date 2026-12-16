package app

// Batch E (features 81–100): notification preferences / quiet hours /
// grouping / archive / digest, admin user management + audit log,
// announcement banner, maintenance mode, feature flags, feedback,
// help center, community rules, public transparency stats.
// (95–100 are frontend: see web/src/Platform.tsx.)
//
// Coordinator wiring (2 lines, in app.go):
//   migrate():  if err := s.migratePlatform(); err != nil { return err }
//               — after migrateGrowth() (app_settings) is fine; this
//               migration is additive + idempotent and also creates
//               app_settings IF NOT EXISTS, so order is not critical.
//   Handler():  s.registerPlatformRoutes(mux)
//
// Optional enforcement hooks for the coordinator (not wired here, to
// avoid editing shared files):
//   - notify()/notifyTx()/enqueuePushTx(): gate with
//     s.shouldNotify(userID, kind, "inapp", time.Now()) before inserting
//     the notification row, and s.shouldNotify(userID, kind, "push", …)
//     before enqueueing push. Quiet hours suppress push only.
//   - Maintenance: in apiGuard/requireAuth, if on,msg := s.maintenanceMode();
//     on && !user.IsAdmin → 503 {error: msg, maintenance:true} for
//     mutating /api routes (allow GET + auth + admin).
//   - Feature flags: s.featureEnabled("key") anywhere server-side.

import (
	"database/sql"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "time/tzdata" // quiet-hours timezones must resolve on any host
)

// --- migration (additive, idempotent) ---

func (s *Server) migratePlatform() error {
	// Archive support on the existing notifications table (84).
	s.addColumn("notifications", "archived_at", "TEXT NOT NULL DEFAULT ''")
	// Audit detail card: actor IP/device captured going forward
	// (older rows keep '' and the UI says "not recorded").
	s.addColumn("admin_audit_log", "ip", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("admin_audit_log", "user_agent", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS app_settings(
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS notification_prefs(
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  category TEXT NOT NULL,
  in_app INTEGER NOT NULL DEFAULT 1,
  push INTEGER NOT NULL DEFAULT 1,
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id, category)
);
CREATE TABLE IF NOT EXISTS notification_quiet_hours(
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  enabled INTEGER NOT NULL DEFAULT 0,
  start_min INTEGER NOT NULL DEFAULT 1320,
  end_min INTEGER NOT NULL DEFAULT 420,
  timezone TEXT NOT NULL DEFAULT 'Africa/Lagos',
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS admin_audit_log(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  admin_id INTEGER NOT NULL REFERENCES users(id),
  action TEXT NOT NULL,
  target_type TEXT NOT NULL DEFAULT '',
  target_id INTEGER NOT NULL DEFAULT 0,
  detail TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_admin_audit_created ON admin_audit_log(id DESC);
CREATE TABLE IF NOT EXISTS feature_flags(
  key TEXT PRIMARY KEY,
  enabled INTEGER NOT NULL DEFAULT 0,
  description TEXT NOT NULL DEFAULT '',
  updated_by INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS feedback_reports(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL DEFAULT 'feedback',
  subject TEXT NOT NULL,
  body TEXT NOT NULL,
  page TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',
  admin_note TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_feedback_status ON feedback_reports(status,id DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_user_archived ON notifications(user_id,archived_at,id DESC);
`)
	return err
}

func (s *Server) registerPlatformRoutes(mux *http.ServeMux) {
	// 81–85 notifications
	mux.HandleFunc("GET /api/notifications/prefs", s.requireAuth(s.getNotificationPrefs))
	mux.HandleFunc("PUT /api/notifications/prefs", s.requireAuth(s.putNotificationPrefs))
	mux.HandleFunc("GET /api/notifications/grouped", s.requireAuth(s.groupedNotifications))
	mux.HandleFunc("GET /api/notifications/digest", s.requireAuth(s.notificationDigest))
	mux.HandleFunc("POST /api/notifications/{id}/read", s.requireAuth(s.markNotificationRead))
	mux.HandleFunc("POST /api/notifications/{id}/archive", s.requireAuth(s.archiveNotification))
	mux.HandleFunc("POST /api/notifications/{id}/unarchive", s.requireAuth(s.unarchiveNotification))
	// 86–87 admin users + audit
	mux.HandleFunc("GET /api/admin/platform/users", s.requireAuth(s.adminPlatformUsers))
	mux.HandleFunc("GET /api/admin/platform/users/{id}", s.requireAuth(s.adminPlatformUser))
	mux.HandleFunc("POST /api/admin/platform/users/{id}/ban", s.requireAuth(s.adminPlatformBan))
	mux.HandleFunc("POST /api/admin/platform/users/{id}/verify", s.requireAuth(s.adminPlatformVerify))
	mux.HandleFunc("GET /api/admin/platform/audit-log", s.requireAuth(s.adminAuditLog))
	// 88–90 announcement / maintenance / flags (admin write, public read)
	mux.HandleFunc("GET /api/public/announcement", s.publicAnnouncement)
	mux.HandleFunc("PUT /api/admin/platform/announcement", s.requireAuth(s.adminSetAnnouncement))
	mux.HandleFunc("GET /api/public/maintenance", s.publicMaintenance)
	mux.HandleFunc("GET /api/admin/platform/maintenance", s.requireAuth(s.adminGetMaintenance))
	mux.HandleFunc("PUT /api/admin/platform/maintenance", s.requireAuth(s.adminSetMaintenance))
	mux.HandleFunc("GET /api/public/feature-flags", s.publicFeatureFlags)
	mux.HandleFunc("GET /api/admin/platform/feature-flags", s.requireAuth(s.adminFeatureFlags))
	mux.HandleFunc("PUT /api/admin/platform/feature-flags/{key}", s.requireAuth(s.adminPutFeatureFlag))
	mux.HandleFunc("DELETE /api/admin/platform/feature-flags/{key}", s.requireAuth(s.adminDeleteFeatureFlag))
	// 91 feedback
	mux.HandleFunc("POST /api/feedback", s.requireAuth(s.submitFeedback))
	mux.HandleFunc("GET /api/feedback/mine", s.requireAuth(s.myFeedback))
	mux.HandleFunc("GET /api/admin/platform/feedback", s.requireAuth(s.adminFeedback))
	mux.HandleFunc("PATCH /api/admin/platform/feedback/{id}", s.requireAuth(s.adminTriageFeedback))
	// 92–94 public content + transparency (no auth, no sensitive data)
	mux.HandleFunc("GET /api/public/help", s.publicHelp)
	mux.HandleFunc("GET /api/public/rules", s.publicRules)
	mux.HandleFunc("GET /api/public/transparency", s.publicTransparency)
}

// platformRequireAdmin is the shared admin gate for this batch.
func platformRequireAdmin(w http.ResponseWriter, user *User) bool {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return false
	}
	return true
}

// recordAdminAudit appends one audit row (87). Best-effort: an audit
// failure must not roll back the admin action it describes, but every
// mutating admin handler in this file calls it. Other batches may call
// it too once migratePlatform is wired.
func (s *Server) recordAdminAudit(adminID int64, action, targetType string, targetID int64, detail string, reqs ...*http.Request) {
	if len(detail) > 500 {
		detail = detail[:500]
	}
	ip, ua := "", ""
	if len(reqs) > 0 && reqs[0] != nil {
		ip = s.clientIP(reqs[0])
		ua = reqs[0].UserAgent()
		if len(ua) > 300 {
			ua = ua[:300]
		}
	}
	_, _ = s.db.Exec(`INSERT INTO admin_audit_log(admin_id,action,target_type,target_id,detail,ip,user_agent) VALUES(?,?,?,?,?,?,?)`,
		adminID, action, targetType, targetID, detail, ip, ua)
}

// --- 81/82: notification categories, prefs, quiet hours ---

type notifCategory struct {
	Key         string `json:"category"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Locked      bool   `json:"locked"`
}

var notifCategories = []notifCategory{
	{"social", "Social", "Likes, comments, reactions, follows, mentions, groups and events", false},
	{"messages", "Messages", "New direct messages", false},
	{"marketplace", "Marketplace & contracts", "Proposals, hires, deliveries, milestones, contests and disputes", false},
	{"wallet", "Wallet & payments", "Escrow releases, refunds, cashouts and referral bonuses (test-mode)", false},
	{"security", "Security & account", "Sign-in and account-safety alerts. Always on.", true},
}

// notificationCategory maps an internal notification kind to its
// preference category. Unknown kinds fall back to "social" so a new
// kind is never silently un-notifiable, except obvious security kinds.
func notificationCategory(kind string) string {
	switch kind {
	case "message":
		return "messages"
	case "proposal", "proposal_rejected", "hired", "order_accepted", "delivered",
		"changes_requested", "released", "contract_ended", "milestone",
		"milestone_submitted", "milestone_approved", "time_logged", "review",
		"job_alert", "job_invite", "custom_offer", "offer_accepted", "offer_declined",
		"contest_entry", "contest_won", "contest_awarded",
		"dispute_opened", "dispute_statement", "dispute_resolved", "verified":
		return "marketplace"
	case "refunded", "cashout_request", "cashout_approved", "cashout_rejected",
		"referral_signup", "referral_bonus":
		return "wallet"
	case "security", "login_alert", "password_changed", "session_revoked":
		return "security"
	default:
		return "social"
	}
}

func validNotifCategory(key string) bool {
	for _, c := range notifCategories {
		if c.Key == key {
			return true
		}
	}
	return false
}

type quietHours struct {
	Enabled  bool   `json:"enabled"`
	Start    string `json:"start"` // "HH:MM" local
	End      string `json:"end"`
	Timezone string `json:"timezone"`
}

func minutesToHHMM(m int) string {
	m = ((m % 1440) + 1440) % 1440
	return pad2(m/60) + ":" + pad2(m%60)
}
func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}
func parseHHMM(v string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(v), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func (s *Server) loadQuietHours(userID int64) quietHours {
	q := quietHours{Enabled: false, Start: "22:00", End: "07:00", Timezone: "Africa/Lagos"}
	var enabled, start, end int
	err := s.db.QueryRow(`SELECT enabled,start_min,end_min,timezone FROM notification_quiet_hours WHERE user_id=?`, userID).
		Scan(&enabled, &start, &end, &q.Timezone)
	if err == nil {
		q.Enabled, q.Start, q.End = enabled == 1, minutesToHHMM(start), minutesToHHMM(end)
	}
	return q
}

// inQuietHours reports whether instant `at` falls inside the window,
// evaluated in the user's timezone. Windows may wrap midnight
// (22:00–07:00). start == end means "no quiet window".
func inQuietHours(q quietHours, at time.Time) bool {
	if !q.Enabled {
		return false
	}
	start, ok1 := parseHHMM(q.Start)
	end, ok2 := parseHHMM(q.End)
	if !ok1 || !ok2 || start == end {
		return false
	}
	loc, err := time.LoadLocation(q.Timezone)
	if err != nil {
		loc = time.UTC
	}
	local := at.In(loc)
	cur := local.Hour()*60 + local.Minute()
	if start < end {
		return cur >= start && cur < end
	}
	return cur >= start || cur < end
}

// shouldNotify is the enforcement helper for the coordinator to call
// from notify()/enqueuePushTx(). channel is "inapp" or "push".
// Rules: security category is always delivered; per-category prefs
// gate both channels; quiet hours suppress push only (the in-app
// notification is still recorded and shows in the digest).
func (s *Server) shouldNotify(userID int64, kind, channel string, at time.Time) bool {
	cat := notificationCategory(kind)
	if cat == "security" {
		return true
	}
	var inApp, push int
	err := s.db.QueryRow(`SELECT in_app,push FROM notification_prefs WHERE user_id=? AND category=?`, userID, cat).
		Scan(&inApp, &push)
	if err == nil { // no row = defaults (everything on)
		if channel == "push" && push == 0 {
			return false
		}
		if channel != "push" && inApp == 0 {
			return false
		}
	}
	if channel == "push" && inQuietHours(s.loadQuietHours(userID), at) {
		return false
	}
	return true
}

func (s *Server) getNotificationPrefs(w http.ResponseWriter, r *http.Request, user *User) {
	type catPref struct {
		notifCategory
		InApp bool `json:"inApp"`
		Push  bool `json:"push"`
	}
	stored := map[string][2]bool{}
	if rows, err := s.db.Query(`SELECT category,in_app,push FROM notification_prefs WHERE user_id=?`, user.ID); err == nil {
		for rows.Next() {
			var cat string
			var inApp, push int
			if rows.Scan(&cat, &inApp, &push) == nil {
				stored[cat] = [2]bool{inApp == 1, push == 1}
			}
		}
		rows.Close()
	}
	cats := make([]catPref, 0, len(notifCategories))
	for _, c := range notifCategories {
		p := catPref{notifCategory: c, InApp: true, Push: true}
		if v, ok := stored[c.Key]; ok && !c.Locked {
			p.InApp, p.Push = v[0], v[1]
		}
		cats = append(cats, p)
	}
	writeJSON(w, 200, map[string]any{"categories": cats, "quietHours": s.loadQuietHours(user.ID)})
}

func (s *Server) putNotificationPrefs(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Categories []struct {
			Category string `json:"category"`
			InApp    bool   `json:"inApp"`
			Push     bool   `json:"push"`
		} `json:"categories"`
		QuietHours *quietHours `json:"quietHours"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	for _, c := range in.Categories {
		if !validNotifCategory(c.Category) {
			fail(w, 400, "unknown notification category: "+c.Category)
			return
		}
	}
	if in.QuietHours != nil {
		if _, ok := parseHHMM(in.QuietHours.Start); !ok {
			fail(w, 400, "quiet hours start must be HH:MM")
			return
		}
		if _, ok := parseHHMM(in.QuietHours.End); !ok {
			fail(w, 400, "quiet hours end must be HH:MM")
			return
		}
		if _, err := time.LoadLocation(strings.TrimSpace(in.QuietHours.Timezone)); err != nil {
			fail(w, 400, "unknown timezone")
			return
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save preferences")
		return
	}
	defer tx.Rollback()
	for _, c := range in.Categories {
		if c.Category == "security" {
			continue // locked on; silently keep defaults
		}
		if _, err := tx.Exec(`INSERT INTO notification_prefs(user_id,category,in_app,push,updated_at)
			VALUES(?,?,?,?,datetime('now'))
			ON CONFLICT(user_id,category) DO UPDATE SET in_app=excluded.in_app,push=excluded.push,updated_at=datetime('now')`,
			user.ID, c.Category, boolInt(c.InApp), boolInt(c.Push)); err != nil {
			fail(w, 500, "could not save preferences")
			return
		}
	}
	if in.QuietHours != nil {
		start, _ := parseHHMM(in.QuietHours.Start)
		end, _ := parseHHMM(in.QuietHours.End)
		if _, err := tx.Exec(`INSERT INTO notification_quiet_hours(user_id,enabled,start_min,end_min,timezone,updated_at)
			VALUES(?,?,?,?,?,datetime('now'))
			ON CONFLICT(user_id) DO UPDATE SET enabled=excluded.enabled,start_min=excluded.start_min,
			end_min=excluded.end_min,timezone=excluded.timezone,updated_at=datetime('now')`,
			user.ID, boolInt(in.QuietHours.Enabled), start, end, strings.TrimSpace(in.QuietHours.Timezone)); err != nil {
			fail(w, 500, "could not save quiet hours")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save preferences")
		return
	}
	s.getNotificationPrefs(w, r, user)
}

// --- 83/84/85: grouping, single mark-read/archive, digest ---

type platformNotification struct {
	Notification
	Category   string `json:"category"`
	ArchivedAt string `json:"archivedAt,omitempty"`
}

func (s *Server) fetchPlatformNotifications(userID int64, archived bool, sinceHours, limit int) ([]platformNotification, error) {
	archClause := `AND n.archived_at=''`
	if archived {
		archClause = `AND n.archived_at<>''`
	}
	sinceClause := ""
	args := []any{userID}
	if sinceHours > 0 {
		sinceClause = `AND n.created_at >= datetime('now', ?)`
		args = append(args, "-"+strconv.Itoa(sinceHours)+" hours")
	}
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT n.id,n.kind,n.text,n.actor_id,u.name,n.ref_id,n.is_read,n.created_at,n.archived_at
		FROM notifications n JOIN users u ON u.id=n.actor_id
		WHERE n.user_id=? `+archClause+` `+sinceClause+` ORDER BY n.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []platformNotification{}
	for rows.Next() {
		var n platformNotification
		var read int
		if err := rows.Scan(&n.ID, &n.Kind, &n.Text, &n.ActorID, &n.Actor, &n.RefID, &read, &n.CreatedAt, &n.ArchivedAt); err == nil {
			n.Read = read == 1
			n.Category = notificationCategory(n.Kind)
			out = append(out, n)
		}
	}
	return out, nil
}

func platformLimit(r *http.Request, def, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// groupedNotifications collapses repeats of the same kind+target
// (e.g. 12 likes on one post) into one row with a count (83).
func (s *Server) groupedNotifications(w http.ResponseWriter, r *http.Request, user *User) {
	archived := r.URL.Query().Get("archived") == "1"
	items, err := s.fetchPlatformNotifications(user.ID, archived, 0, platformLimit(r, 200, 500))
	if err != nil {
		fail(w, 500, "could not load notifications")
		return
	}
	type group struct {
		Key      string               `json:"key"`
		Category string               `json:"category"`
		Kind     string               `json:"kind"`
		RefID    int64                `json:"refId"`
		Count    int                  `json:"count"`
		Unread   int                  `json:"unread"`
		Actors   []string             `json:"actors"`
		Summary  string               `json:"summary"`
		Latest   platformNotification `json:"latest"`
	}
	groups := []*group{}
	byKey := map[string]*group{}
	unread := 0
	for _, n := range items {
		if !n.Read {
			unread++
		}
		key := n.Kind + ":" + strconv.FormatInt(n.RefID, 10)
		g, ok := byKey[key]
		if !ok {
			g = &group{Key: key, Category: n.Category, Kind: n.Kind, RefID: n.RefID, Latest: n, Actors: []string{}}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.Count++
		if !n.Read {
			g.Unread++
		}
		seen := false
		for _, a := range g.Actors {
			if a == n.Actor {
				seen = true
			}
		}
		if !seen && len(g.Actors) < 3 {
			g.Actors = append(g.Actors, n.Actor)
		}
	}
	for _, g := range groups {
		if g.Count == 1 {
			g.Summary = g.Latest.Text
		} else {
			g.Summary = g.Latest.Text + " (+" + strconv.Itoa(g.Count-1) + " more like this)"
		}
	}
	if groups == nil {
		groups = []*group{}
	}
	writeJSON(w, 200, map[string]any{"groups": groups, "unread": unread, "archived": archived})
}

// notificationDigest is a last-24h grouped summary preview (85) —
// what a daily digest email/push would contain. No email is sent.
func (s *Server) notificationDigest(w http.ResponseWriter, r *http.Request, user *User) {
	items, err := s.fetchPlatformNotifications(user.ID, false, 24, 500)
	if err != nil {
		fail(w, 500, "could not build digest")
		return
	}
	type bucket struct {
		Category string                 `json:"category"`
		Label    string                 `json:"label"`
		Count    int                    `json:"count"`
		Unread   int                    `json:"unread"`
		Items    []platformNotification `json:"items"`
	}
	labels := map[string]string{}
	for _, c := range notifCategories {
		labels[c.Key] = c.Label
	}
	byCat := map[string]*bucket{}
	order := []string{}
	unread := 0
	for _, n := range items {
		b, ok := byCat[n.Category]
		if !ok {
			b = &bucket{Category: n.Category, Label: labels[n.Category], Items: []platformNotification{}}
			byCat[n.Category] = b
			order = append(order, n.Category)
		}
		b.Count++
		if !n.Read {
			b.Unread++
			unread++
		}
		if len(b.Items) < 5 {
			b.Items = append(b.Items, n)
		}
	}
	buckets := []bucket{}
	for _, key := range order {
		buckets = append(buckets, *byCat[key])
	}
	summary := "No notifications in the last 24 hours."
	if len(items) > 0 {
		summary = strconv.Itoa(len(items)) + " notification(s) in the last 24 hours, " +
			strconv.Itoa(unread) + " unread, across " + strconv.Itoa(len(buckets)) + " categor(ies)."
	}
	writeJSON(w, 200, map[string]any{
		"windowHours": 24, "total": len(items), "unread": unread,
		"byCategory": buckets, "summary": summary,
	})
}

func (s *Server) updateOwnNotification(w http.ResponseWriter, r *http.Request, user *User, setClause string) {
	id := pathID(r, "id")
	if id <= 0 {
		fail(w, 400, "invalid notification id")
		return
	}
	res, err := s.db.Exec(`UPDATE notifications SET `+setClause+` WHERE id=? AND user_id=?`, id, user.ID)
	if err != nil {
		fail(w, 500, "could not update notification")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "notification not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) markNotificationRead(w http.ResponseWriter, r *http.Request, user *User) {
	s.updateOwnNotification(w, r, user, `is_read=1`)
}
func (s *Server) archiveNotification(w http.ResponseWriter, r *http.Request, user *User) {
	s.updateOwnNotification(w, r, user, `archived_at=datetime('now'), is_read=1`)
}
func (s *Server) unarchiveNotification(w http.ResponseWriter, r *http.Request, user *User) {
	s.updateOwnNotification(w, r, user, `archived_at=''`)
}

// --- 86/87: admin user search/manage + audit log ---

type platformAdminUser struct {
	ID               int64  `json:"id"`
	Email            string `json:"email"`
	Name             string `json:"name"`
	Username         string `json:"username"`
	Location         string `json:"location"`
	IsAdmin          bool   `json:"isAdmin"`
	IsBanned         bool   `json:"isBanned"`
	EmailVerified    bool   `json:"emailVerified"`
	IdentityVerified bool   `json:"identityVerified"`
	CreatedAt        string `json:"createdAt"`
	LastSeen         string `json:"lastSeen"`
}

const platformAdminUserCols = `u.id,u.email,u.name,u.username,u.location,u.is_admin,u.is_banned,
	u.email_verified,COALESCE(fp.identity_verified,0),u.created_at,u.last_seen`

func scanPlatformAdminUser(sc interface{ Scan(...any) error }) (platformAdminUser, error) {
	var u platformAdminUser
	var admin, banned, emailV, identityV int
	err := sc.Scan(&u.ID, &u.Email, &u.Name, &u.Username, &u.Location, &admin, &banned,
		&emailV, &identityV, &u.CreatedAt, &u.LastSeen)
	u.IsAdmin, u.IsBanned = admin == 1, banned == 1
	u.EmailVerified, u.IdentityVerified = emailV == 1, identityV == 1
	return u, err
}

func (s *Server) adminPlatformUsers(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 100 {
		fail(w, 400, "search too long")
		return
	}
	where := ""
	args := []any{}
	if q != "" {
		like := "%" + strings.ReplaceAll(strings.ReplaceAll(q, "%", `\%`), "_", `\_`) + "%"
		where = `WHERE (u.name LIKE ? ESCAPE '\' OR u.username LIKE ? ESCAPE '\' OR u.email LIKE ? ESCAPE '\')`
		args = append(args, like, like, like)
	}
	args = append(args, platformLimit(r, 50, 200))
	rows, err := s.db.Query(`SELECT `+platformAdminUserCols+` FROM users u
		LEFT JOIN freelancer_profiles fp ON fp.user_id=u.id `+where+` ORDER BY u.id DESC LIMIT ?`, args...)
	if err != nil {
		fail(w, 500, "could not load users")
		return
	}
	defer rows.Close()
	out := []platformAdminUser{}
	for rows.Next() {
		if u, err := scanPlatformAdminUser(rows); err == nil {
			out = append(out, u)
		}
	}
	writeJSON(w, 200, map[string]any{"users": out})
}

func (s *Server) adminPlatformUser(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	u, err := scanPlatformAdminUser(s.db.QueryRow(`SELECT `+platformAdminUserCols+` FROM users u
		LEFT JOIN freelancer_profiles fp ON fp.user_id=u.id WHERE u.id=?`, pathID(r, "id")))
	if err == sql.ErrNoRows {
		fail(w, 404, "user not found")
		return
	}
	if err != nil {
		fail(w, 500, "could not load user")
		return
	}
	var posts, contracts int64
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM posts WHERE author_id=?`, u.ID).Scan(&posts)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM contracts WHERE client_id=? OR freelancer_id=?`, u.ID, u.ID).Scan(&contracts)
	writeJSON(w, 200, map[string]any{"user": u, "posts": posts, "contracts": contracts})
}

// adminPlatformBan reuses the existing is_banned flag (same semantics
// as adminBan in app.go: ban also revokes sessions) and audits it.
// It deliberately cannot grant/revoke admin.
func (s *Server) adminPlatformBan(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	id := pathID(r, "id")
	if id == user.ID {
		fail(w, 400, "you cannot ban yourself")
		return
	}
	var in struct {
		Banned bool `json:"banned"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	var targetAdmin int
	if err := s.db.QueryRow(`SELECT is_admin FROM users WHERE id=?`, id).Scan(&targetAdmin); err != nil {
		fail(w, 404, "user not found")
		return
	}
	if in.Banned && targetAdmin == 1 {
		fail(w, 403, "admins cannot be banned here")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET is_banned=? WHERE id=?`, boolInt(in.Banned), id); err != nil {
		fail(w, 500, "could not update user")
		return
	}
	if in.Banned {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
	}
	action := "user.unban"
	if in.Banned {
		action = "user.ban"
	}
	s.recordAdminAudit(user.ID, action, "user", id, "", r)
	writeJSON(w, 200, map[string]any{"ok": true, "isBanned": in.Banned})
}

// adminPlatformVerify toggles email_verified and/or the freelancer
// identity_verified badge. Either field may be omitted.
func (s *Server) adminPlatformVerify(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	id := pathID(r, "id")
	var in struct {
		EmailVerified    *bool `json:"emailVerified"`
		IdentityVerified *bool `json:"identityVerified"`
	}
	if err := readJSON(r, &in); err != nil || (in.EmailVerified == nil && in.IdentityVerified == nil) {
		fail(w, 400, "set emailVerified and/or identityVerified")
		return
	}
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id=?`, id).Scan(&exists); err != nil || exists == 0 {
		fail(w, 404, "user not found")
		return
	}
	if in.EmailVerified != nil {
		if _, err := s.db.Exec(`UPDATE users SET email_verified=? WHERE id=?`, boolInt(*in.EmailVerified), id); err != nil {
			fail(w, 500, "could not verify")
			return
		}
		s.recordAdminAudit(user.ID, "user.email_verified", "user", id, strconv.FormatBool(*in.EmailVerified), r)
	}
	if in.IdentityVerified != nil {
		res, err := s.db.Exec(`UPDATE freelancer_profiles SET identity_verified=? WHERE user_id=?`, boolInt(*in.IdentityVerified), id)
		if err != nil {
			fail(w, 500, "could not verify")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			fail(w, 404, "freelancer profile not found for identity verification")
			return
		}
		s.recordAdminAudit(user.ID, "user.identity_verified", "user", id, strconv.FormatBool(*in.IdentityVerified), r)
		if *in.IdentityVerified {
			s.notify(id, user.ID, "verified", "Your identity was verified by an admin. Badge added to your profile.", 0)
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) adminAuditLog(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	where := ""
	args := []any{}
	if action != "" {
		if len(action) > 64 {
			fail(w, 400, "action filter too long")
			return
		}
		where = `WHERE a.action=?`
		args = append(args, action)
	}
	args = append(args, platformLimit(r, 100, 500))
	rows, err := s.db.Query(`SELECT a.id,a.admin_id,u.name,a.action,a.target_type,a.target_id,a.detail,a.created_at
		FROM admin_audit_log a JOIN users u ON u.id=a.admin_id `+where+` ORDER BY a.id DESC LIMIT ?`, args...)
	if err != nil {
		fail(w, 500, "could not load audit log")
		return
	}
	defer rows.Close()
	type entry struct {
		ID         int64  `json:"id"`
		AdminID    int64  `json:"adminId"`
		AdminName  string `json:"adminName"`
		Action     string `json:"action"`
		TargetType string `json:"targetType"`
		TargetID   int64  `json:"targetId"`
		Detail     string `json:"detail"`
		CreatedAt  string `json:"createdAt"`
	}
	out := []entry{}
	for rows.Next() {
		var e entry
		if rows.Scan(&e.ID, &e.AdminID, &e.AdminName, &e.Action, &e.TargetType, &e.TargetID, &e.Detail, &e.CreatedAt) == nil {
			out = append(out, e)
		}
	}
	writeJSON(w, 200, map[string]any{"entries": out})
}

// --- 88/89/90: announcement, maintenance, feature flags ---
// Stored in app_settings (growth.go) under platform_* keys.

const (
	settingAnnouncementText  = "platform_announcement_text"
	settingAnnouncementLevel = "platform_announcement_level"
	settingAnnouncementAt    = "platform_announcement_updated_at"
	settingMaintenanceOn     = "platform_maintenance_on"
	settingMaintenanceMsg    = "platform_maintenance_message"
	settingMaintenanceMode   = "platform_maintenance_mode" // maintenance|test
	settingMaintenanceStart  = "platform_maintenance_starts_at"
	settingMaintenanceEnd    = "platform_maintenance_ends_at"
	settingMaintenanceBy     = "platform_maintenance_updated_by"
	settingMaintenanceAt     = "platform_maintenance_updated_at"
)

func (s *Server) publicAnnouncement(w http.ResponseWriter, r *http.Request) {
	text := strings.TrimSpace(s.appSetting(settingAnnouncementText))
	if text == "" {
		writeJSON(w, 200, map[string]any{"announcement": nil})
		return
	}
	level := s.appSetting(settingAnnouncementLevel)
	if level != "warning" && level != "critical" {
		level = "info"
	}
	writeJSON(w, 200, map[string]any{"announcement": map[string]string{
		"text": text, "level": level, "updatedAt": s.appSetting(settingAnnouncementAt),
	}})
}

func (s *Server) adminSetAnnouncement(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	var in struct {
		Text  string `json:"text"`
		Level string `json:"level"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if len(in.Text) > 500 {
		fail(w, 400, "announcement must be at most 500 characters")
		return
	}
	if in.Level == "" {
		in.Level = "info"
	}
	if in.Level != "info" && in.Level != "warning" && in.Level != "critical" {
		fail(w, 400, "level must be info, warning or critical")
		return
	}
	// Empty text clears the banner.
	if err := s.setAppSetting(settingAnnouncementText, in.Text); err != nil {
		fail(w, 500, "could not save announcement")
		return
	}
	_ = s.setAppSetting(settingAnnouncementLevel, in.Level)
	_ = s.setAppSetting(settingAnnouncementAt, time.Now().UTC().Format("2006-01-02 15:04:05"))
	s.recordAdminAudit(user.ID, "announcement.set", "announcement", 0, in.Level+": "+in.Text, r)
	s.publicAnnouncement(w, r)
}

// maintenanceState is the persisted admin-controlled test/maintenance
// mode. Mode "maintenance" blocks non-admin writes (existing behaviour);
// mode "test" shows the banner but lets everyone keep using the site.
// Optional schedule window (UTC, RFC3339) gates when it is effective.
type maintenanceState struct {
	Enabled    bool   `json:"enabled"`    // effective right now
	Configured bool   `json:"configured"` // toggle on (may be scheduled)
	Mode       string `json:"mode"`       // maintenance|test
	Message    string `json:"message"`
	StartsAt   string `json:"startsAt"`
	EndsAt     string `json:"endsAt"`
	UpdatedBy  string `json:"updatedBy"`
	UpdatedAt  string `json:"updatedAt"`
}

func (s *Server) maintenanceState() maintenanceState {
	st := maintenanceState{
		Configured: s.appSetting(settingMaintenanceOn) == "1",
		Mode:       s.appSetting(settingMaintenanceMode),
		Message:    strings.TrimSpace(s.appSetting(settingMaintenanceMsg)),
		StartsAt:   s.appSetting(settingMaintenanceStart),
		EndsAt:     s.appSetting(settingMaintenanceEnd),
		UpdatedBy:  s.appSetting(settingMaintenanceBy),
		UpdatedAt:  s.appSetting(settingMaintenanceAt),
	}
	if st.Mode != "test" {
		st.Mode = "maintenance"
	}
	if st.Message == "" {
		if st.Mode == "test" {
			st.Message = "KudiCircle is in test mode — things may change or break while we test. No real money is involved."
		} else {
			st.Message = "KudiCircle is briefly down for maintenance. Please try again soon."
		}
	}
	now := time.Now().UTC()
	st.Enabled = st.Configured
	if st.StartsAt != "" {
		if t, err := time.Parse(time.RFC3339, st.StartsAt); err == nil && now.Before(t) {
			st.Enabled = false
		}
	}
	if st.EndsAt != "" {
		if t, err := time.Parse(time.RFC3339, st.EndsAt); err == nil && !now.Before(t) {
			st.Enabled = false
		}
	}
	return st
}

// maintenanceMode is the enforcement hook: only effective maintenance
// mode blocks non-admin writes; test mode never blocks.
func (s *Server) maintenanceMode() (bool, string) {
	st := s.maintenanceState()
	return st.Enabled && st.Mode == "maintenance", st.Message
}

func (s *Server) publicMaintenance(w http.ResponseWriter, r *http.Request) {
	st := s.maintenanceState()
	if !st.Enabled {
		st.Message = ""
	}
	writeJSON(w, 200, st)
}

func (s *Server) adminGetMaintenance(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	writeJSON(w, 200, s.maintenanceState())
}

func (s *Server) adminSetMaintenance(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	var in struct {
		Enabled       bool   `json:"enabled"`
		Mode          string `json:"mode"`
		Message       string `json:"message"`
		StartsAt      string `json:"startsAt"`
		EndsAt        string `json:"endsAt"`
		Password      string `json:"password"`
		TotpCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Message = strings.TrimSpace(in.Message)
	if len(in.Message) > 500 {
		fail(w, 400, "maintenance message must be at most 500 characters")
		return
	}
	if in.Mode == "" {
		in.Mode = "maintenance"
	}
	if in.Mode != "maintenance" && in.Mode != "test" {
		fail(w, 400, "mode must be maintenance or test")
		return
	}
	var start, end time.Time
	for _, f := range []struct {
		raw string
		out *time.Time
	}{{in.StartsAt, &start}, {in.EndsAt, &end}} {
		if f.raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, f.raw)
		if err != nil {
			fail(w, 400, "schedule times must be RFC3339 (e.g. 2026-12-16T10:00:00Z)")
			return
		}
		*f.out = t.UTC()
	}
	if !start.IsZero() && !end.IsZero() && !end.After(start) {
		fail(w, 400, "schedule end must be after start")
		return
	}
	// Dangerous (can take the whole platform down): step-up.
	if !s.masterStepUp(w, r, user, "admin.maintenance.set", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	normalize := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Format(time.RFC3339)
	}
	for key, value := range map[string]string{
		settingMaintenanceOn:    strconv.Itoa(boolInt(in.Enabled)),
		settingMaintenanceMode:  in.Mode,
		settingMaintenanceMsg:   in.Message,
		settingMaintenanceStart: normalize(start),
		settingMaintenanceEnd:   normalize(end),
		settingMaintenanceBy:    user.Name + " (@" + user.Username + ")",
		settingMaintenanceAt:    time.Now().UTC().Format(time.RFC3339),
	} {
		if err := s.setAppSetting(key, value); err != nil {
			fail(w, 500, "could not save maintenance mode")
			return
		}
	}
	s.recordAdminAudit(user.ID, "maintenance.set", "maintenance", 0,
		in.Mode+" enabled="+strconv.FormatBool(in.Enabled)+" starts="+normalize(start)+" ends="+normalize(end)+": "+in.Message, r)
	writeJSON(w, 200, s.maintenanceState())
}

var featureFlagKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)

// featureEnabled is the server-side flag check for the coordinator.
func (s *Server) featureEnabled(key string) bool {
	var enabled int
	err := s.db.QueryRow(`SELECT enabled FROM feature_flags WHERE key=?`, key).Scan(&enabled)
	return err == nil && enabled == 1
}

func (s *Server) publicFeatureFlags(w http.ResponseWriter, r *http.Request) {
	keys := []string{}
	if rows, err := s.db.Query(`SELECT key FROM feature_flags WHERE enabled=1 ORDER BY key`); err == nil {
		for rows.Next() {
			var k string
			if rows.Scan(&k) == nil {
				keys = append(keys, k)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{"flags": keys})
}

func (s *Server) adminFeatureFlags(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	type flag struct {
		Key         string `json:"key"`
		Enabled     bool   `json:"enabled"`
		Description string `json:"description"`
		UpdatedAt   string `json:"updatedAt"`
	}
	out := []flag{}
	rows, err := s.db.Query(`SELECT key,enabled,description,updated_at FROM feature_flags ORDER BY key`)
	if err != nil {
		fail(w, 500, "could not load feature flags")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var f flag
		var enabled int
		if rows.Scan(&f.Key, &enabled, &f.Description, &f.UpdatedAt) == nil {
			f.Enabled = enabled == 1
			out = append(out, f)
		}
	}
	writeJSON(w, 200, map[string]any{"flags": out})
}

func (s *Server) adminPutFeatureFlag(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	key := r.PathValue("key")
	if !featureFlagKeyRe.MatchString(key) {
		fail(w, 400, "flag key must be lowercase letters, digits and underscores (2-64 chars)")
		return
	}
	var in struct {
		Enabled     bool   `json:"enabled"`
		Description string `json:"description"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Description) > 300 {
		fail(w, 400, "description must be at most 300 characters")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO feature_flags(key,enabled,description,updated_by,updated_at)
		VALUES(?,?,?,?,datetime('now'))
		ON CONFLICT(key) DO UPDATE SET enabled=excluded.enabled,description=excluded.description,
		updated_by=excluded.updated_by,updated_at=datetime('now')`,
		key, boolInt(in.Enabled), in.Description, user.ID); err != nil {
		fail(w, 500, "could not save feature flag")
		return
	}
	s.recordAdminAudit(user.ID, "feature_flag.set", "feature_flag", 0, key+"="+strconv.FormatBool(in.Enabled), r)
	writeJSON(w, 200, map[string]any{"ok": true, "key": key, "enabled": in.Enabled})
}

func (s *Server) adminDeleteFeatureFlag(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	key := r.PathValue("key")
	res, err := s.db.Exec(`DELETE FROM feature_flags WHERE key=?`, key)
	if err != nil {
		fail(w, 500, "could not delete feature flag")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "feature flag not found")
		return
	}
	s.recordAdminAudit(user.ID, "feature_flag.delete", "feature_flag", 0, key, r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 91: feedback / bug reports ---

var feedbackKinds = map[string]bool{"bug": true, "feedback": true, "idea": true, "other": true}
var feedbackStatuses = map[string]bool{"open": true, "triaged": true, "in_progress": true, "resolved": true, "closed": true}

type feedbackReport struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"userId"`
	UserName  string `json:"userName,omitempty"`
	Kind      string `json:"kind"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	Page      string `json:"page"`
	Status    string `json:"status"`
	AdminNote string `json:"adminNote,omitempty"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

func (s *Server) submitFeedback(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Kind    string `json:"kind"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
		Page    string `json:"page"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Kind = strings.TrimSpace(in.Kind)
	if in.Kind == "" {
		in.Kind = "feedback"
	}
	in.Subject, in.Body, in.Page = strings.TrimSpace(in.Subject), strings.TrimSpace(in.Body), strings.TrimSpace(in.Page)
	if !feedbackKinds[in.Kind] {
		fail(w, 400, "kind must be bug, feedback, idea or other")
		return
	}
	if len(in.Subject) < 3 || len(in.Subject) > 140 {
		fail(w, 400, "subject must be 3-140 characters")
		return
	}
	if len(in.Body) < 10 || len(in.Body) > 4000 {
		fail(w, 400, "details must be 10-4000 characters")
		return
	}
	if len(in.Page) > 200 || strings.ContainsAny(in.Page, " \t\r\n") {
		fail(w, 400, "page must be a short path or view name")
		return
	}
	var recent int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM feedback_reports
		WHERE user_id=? AND created_at >= datetime('now','-1 hour')`, user.ID).Scan(&recent)
	if recent >= 10 {
		fail(w, 429, "too many reports this hour — please wait a bit")
		return
	}
	res, err := s.db.Exec(`INSERT INTO feedback_reports(user_id,kind,subject,body,page) VALUES(?,?,?,?,?)`,
		user.ID, in.Kind, in.Subject, in.Body, in.Page)
	if err != nil {
		fail(w, 500, "could not save feedback")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]any{"ok": true, "id": id, "status": "open"})
}

func (s *Server) listFeedback(w http.ResponseWriter, where string, args []any, limit int, includeAdmin bool) {
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT f.id,f.user_id,u.name,f.kind,f.subject,f.body,f.page,f.status,f.admin_note,f.created_at,f.updated_at
		FROM feedback_reports f JOIN users u ON u.id=f.user_id `+where+` ORDER BY f.id DESC LIMIT ?`, args...)
	if err != nil {
		fail(w, 500, "could not load feedback")
		return
	}
	defer rows.Close()
	out := []feedbackReport{}
	for rows.Next() {
		var f feedbackReport
		if rows.Scan(&f.ID, &f.UserID, &f.UserName, &f.Kind, &f.Subject, &f.Body, &f.Page,
			&f.Status, &f.AdminNote, &f.CreatedAt, &f.UpdatedAt) == nil {
			if !includeAdmin {
				f.AdminNote = ""
			}
			out = append(out, f)
		}
	}
	writeJSON(w, 200, map[string]any{"feedback": out})
}

func (s *Server) myFeedback(w http.ResponseWriter, r *http.Request, user *User) {
	s.listFeedback(w, `WHERE f.user_id=?`, []any{user.ID}, platformLimit(r, 50, 200), false)
}

func (s *Server) adminFeedback(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status == "" {
		s.listFeedback(w, "", nil, platformLimit(r, 100, 500), true)
		return
	}
	if !feedbackStatuses[status] {
		fail(w, 400, "unknown feedback status")
		return
	}
	s.listFeedback(w, `WHERE f.status=?`, []any{status}, platformLimit(r, 100, 500), true)
}

func (s *Server) adminTriageFeedback(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	var in struct {
		Status    string `json:"status"`
		AdminNote string `json:"adminNote"`
	}
	if err := readJSON(r, &in); err != nil || !feedbackStatuses[in.Status] {
		fail(w, 400, "status must be open, triaged, in_progress, resolved or closed")
		return
	}
	in.AdminNote = strings.TrimSpace(in.AdminNote)
	if len(in.AdminNote) > 1000 {
		fail(w, 400, "admin note must be at most 1000 characters")
		return
	}
	id := pathID(r, "id")
	res, err := s.db.Exec(`UPDATE feedback_reports SET status=?,admin_note=?,updated_at=datetime('now') WHERE id=?`,
		in.Status, in.AdminNote, id)
	if err != nil {
		fail(w, 500, "could not update feedback")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "feedback not found")
		return
	}
	s.recordAdminAudit(user.ID, "feedback.triage", "feedback", id, in.Status, r)
	writeJSON(w, 200, map[string]any{"ok": true, "status": in.Status})
}

// --- 92/93: help center FAQ + community rules (static, public) ---

type helpArticle struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

var helpArticles = []helpArticle{
	{"escrow-how", "Contracts & escrow", "How does escrow work on KudiCircle?",
		"When a contract starts, the client's payment is held in escrow (test-mode). The freelancer delivers the work, the client reviews it, and only then is the money released, minus the platform fee shown before you confirm. If something goes wrong, either side can open a dispute and an admin reviews the contract statements before deciding."},
	{"test-mode-wallet", "Wallet", "Is the wallet real money?",
		"Not yet. KudiCircle's wallet, escrow and cashouts currently run in test mode so you can learn the flows safely. Balances are clearly labelled test-mode and are not bank deposits. Never send real money to anyone who asks you to pay outside the platform."},
	{"hire-freelancer", "Contracts & escrow", "How do I hire a freelancer?",
		"Browse services or post a job, compare proposals, then start a contract. Agree the scope, price and delivery time in writing first, use milestones for larger work, and keep all communication and payment inside KudiCircle so escrow can protect you."},
	{"get-hired", "Freelancing", "How do I get my first client?",
		"Complete your profile, add a clear service with packages and honest delivery times, and send tailored proposals that answer the client's screening questions. Fast, polite replies and a verified profile help clients trust you."},
	{"dispute", "Contracts & escrow", "What if a contract goes wrong?",
		"Talk to the other person first and request revisions if the delivery misses the agreed scope. If you cannot agree, open a dispute from the contract page and add a clear statement with evidence. An admin reviews both sides and decides how the escrow is split."},
	{"scams", "Safety", "How do I avoid scams?",
		"Keep payment in escrow, never pay upfront outside KudiCircle, and be suspicious of anyone who rushes you, asks for gift cards or crypto, or offers a price far below market. Report suspicious accounts and messages so the team can act."},
	{"verification", "Safety", "What does the verified badge mean?",
		"It means an admin reviewed the freelancer's identity details. It is a trust signal, not a guarantee — still check reviews, agree scope in writing, and use escrow for every contract."},
	{"notifications", "Account", "How do I control notifications?",
		"Open Settings → Notifications to choose in-app and push alerts per category, set quiet hours in your timezone, archive notifications you are done with, and preview your last-24-hours digest. Security alerts always stay on."},
	{"quiet-hours", "Account", "What are quiet hours?",
		"Quiet hours pause push notifications during a window you choose (for example 22:00–07:00 in Africa/Lagos). Notifications are still recorded in the app and appear in your digest — only the push buzz is silenced."},
	{"fees", "Wallet", "What fees does KudiCircle charge?",
		"The platform fee is shown in full before you confirm any contract or payment, so there are no surprises. Use the fee calculator in the wallet to preview exactly what the freelancer receives."},
	{"data-saver", "Account", "How do I save data on a slow connection?",
		"Turn on Data saver in Settings → Display & accessibility. KudiCircle will load fewer images and lighter pages. You can also save post and message drafts offline; they queue on your device and can be sent when you are back online."},
	{"feedback", "Account", "How do I report a bug or suggest a feature?",
		"Use Settings → Feedback to send a bug report, feedback or idea. Include what you were doing and which page you were on. You can track the status of your reports in the same place."},
}

func (s *Server) publicHelp(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if len(q) > 100 {
		fail(w, 400, "search too long")
		return
	}
	out := []helpArticle{}
	cats := []string{}
	seen := map[string]bool{}
	for _, a := range helpArticles {
		if !seen[a.Category] {
			seen[a.Category] = true
			cats = append(cats, a.Category)
		}
		if q == "" || strings.Contains(strings.ToLower(a.Question+" "+a.Answer+" "+a.Category), q) {
			out = append(out, a)
		}
	}
	writeJSON(w, 200, map[string]any{"articles": out, "categories": cats})
}

func (s *Server) publicRules(w http.ResponseWriter, r *http.Request) {
	type rule struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	rules := []rule{
		{"Be honest", "Use your real identity, describe your skills and services truthfully, and never misrepresent work, reviews or prices."},
		{"Keep payment on KudiCircle", "Use escrow for every contract. Asking a client or freelancer to pay outside the platform removes escrow protection and can get your account banned."},
		{"No scams or fraud", "No advance-fee schemes, fake jobs, impersonation, stolen work, or payment tricks. If an offer looks too good to be true, report it."},
		{"Respect people", "No harassment, hate speech, threats or unwanted sexual content. Disagree with ideas, not with people's dignity."},
		{"Protect privacy", "Do not post other people's phone numbers, addresses, IDs or private messages without their consent."},
		{"Deliver what you agreed", "Freelancers: deliver the agreed scope on time or communicate early. Clients: give clear briefs, review promptly, and release escrow when the work is done."},
		{"One account per person", "Do not create extra accounts to evade bans, farm referrals, or review yourself."},
		{"Report, don't retaliate", "Use report and block tools for abuse or suspicious behaviour. Admins review reports and can warn, remove content, or ban accounts. Decisions can be appealed through feedback."},
	}
	writeJSON(w, 200, map[string]any{
		"title":   "KudiCircle Community Rules",
		"updated": "2026-12-14",
		"rules":   rules,
	})
}

// --- 94: public transparency stats (counts only, nothing sensitive) ---

func (s *Server) publicTransparency(w http.ResponseWriter, r *http.Request) {
	count := func(query string) int64 {
		var n int64
		_ = s.db.QueryRow(query).Scan(&n) // missing table → 0, gracefully
		return n
	}
	stats := map[string]int64{
		"users":              count(`SELECT COUNT(*) FROM users WHERE is_banned=0`),
		"freelancers":        count(`SELECT COUNT(*) FROM freelancer_profiles`),
		"services":           count(`SELECT COUNT(*) FROM services`),
		"jobs":               count(`SELECT COUNT(*) FROM jobs`),
		"contracts":          count(`SELECT COUNT(*) FROM contracts`),
		"contractsCompleted": count(`SELECT COUNT(*) FROM contracts WHERE status='completed'`),
		"disputesResolved":   count(`SELECT COUNT(*) FROM contracts WHERE status='resolved'`),
		"disputesOpen":       count(`SELECT COUNT(*) FROM contracts WHERE status='disputed'`),
		"feedbackResolved":   count(`SELECT COUNT(*) FROM feedback_reports WHERE status IN ('resolved','closed')`),
	}
	// Reports table belongs to the trust/safety batch; include it only
	// if it exists yet, and only as an aggregate count.
	var reportsTable int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='reports'`).Scan(&reportsTable); err == nil && reportsTable > 0 {
		stats["reportsActioned"] = count(`SELECT COUNT(*) FROM reports WHERE status NOT IN ('open','pending')`)
	}
	keys := make([]string, 0, len(stats))
	for k := range stats {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	writeJSON(w, 200, map[string]any{
		"stats": stats, "keys": keys,
		"note": "Aggregate counts only. Wallet and escrow currently run in test mode.",
		"asOf": time.Now().UTC().Format("2006-01-02"),
	})
}
