package app

// Master admin backend: staff roles, platform overview, user/content
// moderation queues, custom badges, and engagement-badge thresholds.
//
// Staff roles (users.staff_role): '' | moderator | admin | master.
//   - moderator: overview, content list + soft-delete (hide/remove),
//     report resolve, users view (no emails), badge list/holders.
//   - admin:     + badge award/revoke, hard group delete, user emails.
//   - master:    + role changes (step-up), custom badge create/edit/
//     delete (delete is step-up), badge-settings tuning.
// Master is seeded ONLY for the founder username (founderUsername in
// badges.go) and cannot be granted or demoted through the API.
// is_admin stays in sync (1 for admin/master, 0 otherwise) so every
// existing admin gate keeps working unchanged.
//
// Routes (all requireAuth + requireStaff):
//	GET    /api/master/overview
//	GET    /api/master/users?q=&limit=
//	POST   /api/master/users/{id}/role        {role,password} master+step-up
//	GET    /api/master/badges                 staff
//	POST   /api/master/badges                 master (create custom)
//	PUT    /api/master/badges/{key}           master (edit custom)
//	DELETE /api/master/badges/{key}           {password} master+step-up
//	POST   /api/master/badges/{key}/award     {userId,note} admin+
//	POST   /api/master/badges/{key}/revoke    {userId} admin+
//	GET    /api/master/badges/{key}/holders   staff
//	GET    /api/master/content?type=&q=       staff, recent 50
//	POST   /api/master/content/{type}/{id}/delete  moderator+ (groups: admin+)
//	POST   /api/master/content/reports/{id}/resolve {action,note} moderator+
//	GET    /api/master/badge-settings         master
//	PUT    /api/master/badge-settings         master, audited
//
// Every mutation is audit-logged via recordAdminAudit (master.*
// actions) and origin-checked like the other admin mutations.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var masterServerStartedAt = time.Now()

const (
	staffRoleModerator = "moderator"
	staffRoleAdmin     = "admin"
	staffRoleMaster    = "master"
)

func staffLevel(role string) int {
	switch role {
	case staffRoleModerator:
		return 1
	case staffRoleAdmin:
		return 2
	case staffRoleMaster:
		return 3
	}
	return 0
}

func validStaffRole(role string) bool {
	return role == "" || staffLevel(role) > 0
}

// migrateMaster is additive and idempotent; it runs on every boot.
// Order matters: founder -> master first, then legacy is_admin ->
// admin (only when no role yet), then is_admin/admin_since sync.
func (s *Server) migrateMaster() error {
	s.addColumn("users", "staff_role", "TEXT NOT NULL DEFAULT ''")
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS custom_badges(
  key TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  icon TEXT NOT NULL DEFAULT '🏅',
  description TEXT NOT NULL DEFAULT '',
  criteria TEXT NOT NULL DEFAULT '',
  category TEXT NOT NULL DEFAULT 'custom',
  tier TEXT NOT NULL DEFAULT 'special',
  created_by INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_users_staff_role ON users(staff_role);
-- Audit log is append-only at the DB level too: no API updates or
-- deletes it, and these triggers stop even a buggy handler doing so.
CREATE TRIGGER IF NOT EXISTS trg_admin_audit_no_update
  BEFORE UPDATE ON admin_audit_log
  BEGIN SELECT RAISE(ABORT,'admin_audit_log is append-only'); END;
CREATE TRIGGER IF NOT EXISTS trg_admin_audit_no_delete
  BEFORE DELETE ON admin_audit_log
  BEGIN SELECT RAISE(ABORT,'admin_audit_log is append-only'); END;`); err != nil {
		return err
	}
	// Seed master ONLY for the founder username, and only when no
	// master exists yet — so a renamed founder keeps master (the row
	// already has it) and a later registrant of the old username can
	// never become a second master on restart.
	if _, err := s.db.Exec(`UPDATE users SET staff_role='master'
		WHERE lower(username)=?
		  AND NOT EXISTS(SELECT 1 FROM users WHERE staff_role='master')`,
		founderUsername); err != nil {
		return err
	}
	// Existing admins become admin staff (founder already master above).
	if _, err := s.db.Exec(`UPDATE users SET staff_role='admin'
		WHERE is_admin=1 AND staff_role=''`); err != nil {
		return err
	}
	// Sync is_admin from the role (role is the source of truth).
	if _, err := s.db.Exec(`UPDATE users SET is_admin=1
		WHERE staff_role IN ('admin','master') AND is_admin=0`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE users SET is_admin=0
		WHERE staff_role IN ('','moderator') AND is_admin=1`); err != nil {
		return err
	}
	// Admin tenure floor for badge earning (see badges.go).
	if _, err := s.db.Exec(`UPDATE users SET admin_since=created_at
		WHERE staff_role IN ('admin','master') AND admin_since=''`); err != nil {
		return err
	}
	// Founder honours (idempotent; also seeded in migrateBadges).
	return s.seedFounderImportantBadges()
}

func (s *Server) registerMasterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/master/overview", s.requireStaff(staffRoleModerator, s.masterOverview))
	mux.HandleFunc("GET /api/master/users", s.requireStaff(staffRoleModerator, s.masterUsers))
	mux.HandleFunc("POST /api/master/users/{id}/role", s.requireStaff(staffRoleMaster, s.masterSetRole))
	mux.HandleFunc("GET /api/master/badges", s.requireStaff(staffRoleModerator, s.masterBadges))
	mux.HandleFunc("POST /api/master/badges", s.requireStaff(staffRoleMaster, s.masterCreateBadge))
	mux.HandleFunc("PUT /api/master/badges/{key}", s.requireStaff(staffRoleMaster, s.masterUpdateBadge))
	mux.HandleFunc("DELETE /api/master/badges/{key}", s.requireStaff(staffRoleMaster, s.masterDeleteBadge))
	mux.HandleFunc("POST /api/master/badges/{key}/award", s.requireStaff(staffRoleAdmin, s.masterAwardBadge))
	mux.HandleFunc("POST /api/master/badges/{key}/revoke", s.requireStaff(staffRoleAdmin, s.masterRevokeBadge))
	mux.HandleFunc("GET /api/master/badges/{key}/holders", s.requireStaff(staffRoleModerator, s.masterBadgeHolders))
	mux.HandleFunc("GET /api/master/content", s.requireStaff(staffRoleModerator, s.masterContent))
	mux.HandleFunc("POST /api/master/content/{type}/{id}/delete", s.requireStaff(staffRoleModerator, s.masterDeleteContent))
	mux.HandleFunc("POST /api/master/content/reports/{id}/resolve", s.requireStaff(staffRoleModerator, s.masterResolveReport))
	mux.HandleFunc("GET /api/master/badge-settings", s.requireStaff(staffRoleMaster, s.masterGetBadgeSettings))
	mux.HandleFunc("PUT /api/master/badge-settings", s.requireStaff(staffRoleMaster, s.masterPutBadgeSettings))
}

// staffRole resolves a user's staff role from the database (fresh on
// every call, so role changes apply to live sessions immediately).
// A legacy is_admin=1 with no role yet (e.g. the DEMO_MODE seed user
// created after migrations) counts as admin.
func (s *Server) staffRole(user *User) string {
	if user == nil || user.ID == 0 {
		return ""
	}
	var role string
	var isAdmin int
	err := s.db.QueryRow(`SELECT COALESCE(staff_role,''),is_admin FROM users WHERE id=?`, user.ID).
		Scan(&role, &isAdmin)
	if err != nil {
		// Column missing on a pre-migration DB: fall back to the struct.
		if user.IsAdmin {
			return staffRoleAdmin
		}
		return ""
	}
	if validStaffRole(role) && role != "" {
		return role
	}
	if isAdmin == 1 {
		return staffRoleAdmin
	}
	return ""
}

func (s *Server) hasStaffRole(user *User, minLevel string) bool {
	min := staffLevel(minLevel)
	return min > 0 && staffLevel(s.staffRole(user)) >= min
}

// requireStaff is requireAuth plus a minimum staff role. It fails
// closed on an unknown minLevel. Master endpoints are rate-limited
// per user on top of the global per-IP apiGuard ceilings, and denied
// attempts are recorded as security events.
func (s *Server) requireStaff(minLevel string, next handlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request, user *User) {
		limit, class := 300, "read"
		if isMutatingMethod(r.Method) {
			limit, class = 60, "write"
		}
		if !s.rateLimitAuth(fmt.Sprintf("master-%s:%d", class, user.ID), limit, time.Minute) {
			fail(w, 429, "too many requests, slow down")
			return
		}
		if !s.hasStaffRole(user, minLevel) {
			s.recordSecurityEventReq(r, user.ID, "staff_access_denied",
				r.Method+" "+r.URL.Path+" needs "+minLevel)
			fail(w, 403, "staff only")
			return
		}
		next(w, r, user)
	})
}

// masterStepUp is the dangerous-action confirmation for master
// endpoints: TOTP accounts must give a fresh authenticator code,
// other accounts re-enter their password (checkStepUp, trust58.go).
// Password-only step-up would bypass 2FA for the master account.
func (s *Server) masterStepUp(w http.ResponseWriter, r *http.Request, user *User, action, password, totpCode, twoFactorCode string) bool {
	code := totpCode
	if code == "" {
		code = twoFactorCode
	}
	return s.checkStepUp(w, r, user, action, password, code)
}

// --- overview ---

func (s *Server) masterOverview(w http.ResponseWriter, r *http.Request, user *User) {
	count := func(query string) int64 {
		var n int64
		_ = s.db.QueryRow(query).Scan(&n)
		return n
	}
	escrowBucket := func(where string) map[string]any {
		var n, total int64
		_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(MAX(amount_kobo-
			COALESCE(released_kobo,0)-COALESCE(refunded_kobo,0),0)),0)
			FROM contracts WHERE `+where).Scan(&n, &total)
		return map[string]any{"count": n, "amountKobo": total}
	}
	held := escrowBucket(`status IN (` + escrowHeldStatuses + `)`)
	disputed := escrowBucket(`status='disputed'`)
	backup := map[string]any{"available": false}
	if path, info, err := latestBackupFile(s.backupDir()); err == nil {
		backup = map[string]any{
			"available":  true,
			"name":       filepath.Base(path),
			"sizeBytes":  info.Size(),
			"modifiedAt": info.ModTime().UTC().Format(time.RFC3339),
		}
	}
	writeJSON(w, 200, map[string]any{
		"staffRole": s.staffRole(user),
		"counts": map[string]any{
			"users":           count(`SELECT COUNT(*) FROM users`),
			"groups":          count(`SELECT COUNT(*) FROM groups`),
			"posts":           count(`SELECT COUNT(*) FROM posts`),
			"jobs":            count(`SELECT COUNT(*) FROM jobs`),
			"services":        count(`SELECT COUNT(*) FROM services`),
			"contracts":       count(`SELECT COUNT(*) FROM contracts`),
			"market":          count(`SELECT COUNT(*) FROM listings`),
			"reportsOpen":     count(`SELECT COUNT(*) FROM reports WHERE status='open'`),
			"escrowHeldCount": held["count"],
		},
		"escrowHeld":     held,
		"escrowDisputed": disputed,
		"maintenance":    s.maintenanceState(),
		"uptimeSeconds":  int64(time.Since(masterServerStartedAt).Seconds()),
		"startedAt":      masterServerStartedAt.UTC().Format(time.RFC3339),
		"backup":         backup,
		"generatedAt":    time.Now().UTC().Format(time.RFC3339),
	})
}

// --- users ---

type masterUserRow struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Username      string `json:"username"`
	Email         string `json:"email,omitempty"` // admin+ only
	AvatarURL     string `json:"avatarUrl"`
	StaffRole     string `json:"staffRole"`
	IsAdmin       bool   `json:"isAdmin"`
	IsBanned      bool   `json:"isBanned"`
	EmailVerified bool   `json:"emailVerified"`
	CreatedAt     string `json:"createdAt"`
	LastSeen      string `json:"lastSeen,omitempty"`
	BadgesCount   int    `json:"badgesCount"` // stored (manual/custom/system) badges
}

func (s *Server) masterUsers(w http.ResponseWriter, r *http.Request, user *User) {
	callerRole := s.staffRole(user)
	seeEmail := staffLevel(callerRole) >= staffLevel(staffRoleAdmin)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 200 {
		q = q[:200]
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	like := "%" + escapeLike(q) + "%"
	// Moderators cannot search by email either (existence oracle).
	emailClause := ""
	args := []any{q, like, like}
	if seeEmail {
		emailClause = ` OR u.email LIKE ? ESCAPE '\'`
		args = append(args, like)
	}
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT u.id,u.name,u.username,u.email,u.avatar_url,
		COALESCE(u.staff_role,''),u.is_admin,u.is_banned,u.email_verified,u.created_at,u.last_seen,
		(SELECT COUNT(*) FROM user_badges b WHERE b.user_id=u.id)
		FROM users u
		WHERE (?='' OR u.name LIKE ? ESCAPE '\' OR u.username LIKE ? ESCAPE '\'`+emailClause+`)
		ORDER BY CASE COALESCE(u.staff_role,'')
			WHEN 'master' THEN 0 WHEN 'admin' THEN 1 WHEN 'moderator' THEN 2 ELSE 3 END,
			u.id DESC LIMIT ?`, args...)
	if err != nil {
		fail(w, 500, "could not load users")
		return
	}
	defer rows.Close()
	users := []masterUserRow{}
	for rows.Next() {
		var row masterUserRow
		var isAdmin, isBanned, verified int
		if rows.Scan(&row.ID, &row.Name, &row.Username, &row.Email, &row.AvatarURL,
			&row.StaffRole, &isAdmin, &isBanned, &verified, &row.CreatedAt, &row.LastSeen,
			&row.BadgesCount) != nil {
			continue
		}
		if row.StaffRole == "" && isAdmin == 1 {
			row.StaffRole = staffRoleAdmin // legacy admin, pre-sync
		}
		row.IsAdmin = isAdmin == 1
		row.IsBanned = isBanned == 1
		row.EmailVerified = verified == 1
		if !seeEmail {
			row.Email = ""
		}
		users = append(users, row)
	}
	writeJSON(w, 200, map[string]any{"users": users, "staffRole": callerRole})
}

// masterSetRole changes a user's staff role. Master only, step-up
// password required. Master itself is never assignable or demotable
// through the API, and nobody can change their own role.
func (s *Server) masterSetRole(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	targetID := pathID(r, "id")
	var in struct {
		Role          string `json:"role"`
		Password      string `json:"password"`
		TotpCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	role := strings.ToLower(strings.TrimSpace(in.Role))
	if role == "none" || role == "user" {
		role = ""
	}
	if role == staffRoleMaster {
		fail(w, 400, "master is reserved for the founder and cannot be granted")
		return
	}
	if !validStaffRole(role) {
		fail(w, 400, "role must be '', moderator, or admin")
		return
	}
	if targetID == user.ID {
		fail(w, 400, "you cannot change your own role")
		return
	}
	var targetName, targetUsername, oldRole string
	var targetIsAdmin int
	err := s.db.QueryRow(`SELECT name,username,COALESCE(staff_role,''),is_admin FROM users WHERE id=?`, targetID).
		Scan(&targetName, &targetUsername, &oldRole, &targetIsAdmin)
	if err != nil {
		fail(w, 404, "user not found")
		return
	}
	if oldRole == staffRoleMaster || strings.EqualFold(targetUsername, founderUsername) {
		fail(w, 403, "the master role cannot be demoted")
		return
	}
	if oldRole == "" && targetIsAdmin == 1 {
		oldRole = staffRoleAdmin
	}
	if !s.masterStepUp(w, r, user, "master.user.role", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	isAdmin := 0
	if role == staffRoleAdmin {
		isAdmin = 1
	}
	// Stamp admin tenure on promotion; clear it on demotion below
	// admin so a later re-promotion cannot inherit old tenure.
	adminSince := "admin_since=''"
	if role == staffRoleAdmin {
		adminSince = "admin_since=CASE WHEN admin_since='' THEN datetime('now') ELSE admin_since END"
	}
	res, err := s.db.Exec(`UPDATE users SET staff_role=?,is_admin=?,`+adminSince+` WHERE id=?`,
		role, isAdmin, targetID)
	if err != nil {
		fail(w, 500, "could not change role")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "user not found")
		return
	}
	detail := fmt.Sprintf("@%s (%s): %q -> %q", targetUsername, targetName, oldRole, role)
	s.recordAdminAudit(user.ID, "master.user.role", "user", targetID, detail, r)
	if role != oldRole {
		text := "Your KudiCircle staff role was removed."
		if role != "" {
			text = "You are now a KudiCircle " + role + "."
		}
		s.notify(targetID, user.ID, "staff_role", text, targetID)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "user": map[string]any{
		"id": targetID, "username": targetUsername, "name": targetName,
		"staffRole": role, "isAdmin": isAdmin == 1,
	}})
}

// --- badges: list / custom CRUD / award / revoke / holders ---

type masterBadgeRow struct {
	badgeDef
	Holders int `json:"holders"`
}

func (s *Server) masterBadgeRows() []masterBadgeRow {
	holders := map[string]int{}
	if rows, err := s.db.Query(`SELECT badge_key,COUNT(*) FROM user_badges GROUP BY badge_key`); err == nil {
		for rows.Next() {
			var k string
			var n int
			if rows.Scan(&k, &n) == nil {
				holders[k] = n
			}
		}
		rows.Close()
	}
	out := []masterBadgeRow{}
	for _, def := range s.allBadgeDefs() {
		out = append(out, masterBadgeRow{badgeDef: def, Holders: holders[def.Key]})
	}
	return out
}

func (s *Server) masterBadges(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, map[string]any{
		"badges":    s.masterBadgeRows(),
		"staffRole": s.staffRole(user),
	})
}

var customBadgeKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)

var badgeCategories = map[string]bool{
	"admin": true, "user": true, "work": true, "community": true, "custom": true,
}
var badgeTiers = map[string]bool{
	"bronze": true, "silver": true, "gold": true, "platinum": true, "special": true,
}

func slugifyBadgeKey(name string) string {
	var b strings.Builder
	lastUnderscore := false
	for _, c := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9':
			b.WriteRune(c)
			lastUnderscore = false
		case !lastUnderscore && b.Len() > 0:
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	key := strings.Trim(b.String(), "_")
	if len(key) > 40 {
		key = strings.Trim(key[:40], "_")
	}
	return key
}

// cleanBadgeText strips angle brackets (icons/names render in chips)
// and enforces a rune limit. Returns "" problem text via ok=false.
func cleanBadgeText(v string, maxRunes int) (string, bool) {
	v = strings.TrimSpace(strings.NewReplacer("<", "", ">", "").Replace(v))
	return v, len([]rune(v)) <= maxRunes
}

type customBadgeInput struct {
	Key         string  `json:"key"`
	Name        *string `json:"name"`
	Icon        *string `json:"icon"`
	Description *string `json:"description"`
	Criteria    *string `json:"criteria"`
	Category    *string `json:"category"`
	Tier        *string `json:"tier"`
	Password    string  `json:"password"` // accepted, only required on delete
}

// applyCustomBadgeInput validates and merges input fields onto def.
func applyCustomBadgeInput(def *badgeDef, in customBadgeInput) string {
	if in.Name != nil {
		v, ok := cleanBadgeText(*in.Name, 60)
		if !ok || v == "" {
			return "name is required (max 60 characters)"
		}
		def.Name = v
	}
	if in.Icon != nil {
		v, ok := cleanBadgeText(*in.Icon, 16)
		if !ok {
			return "icon is too long (max 16 characters)"
		}
		if v == "" {
			v = "🏅"
		}
		def.Icon = v
	}
	if in.Description != nil {
		v, ok := cleanBadgeText(*in.Description, 300)
		if !ok {
			return "description is too long (max 300 characters)"
		}
		def.Description = v
	}
	if in.Criteria != nil {
		v, ok := cleanBadgeText(*in.Criteria, 300)
		if !ok {
			return "criteria is too long (max 300 characters)"
		}
		def.Criteria = v
	}
	if in.Category != nil {
		v := strings.ToLower(strings.TrimSpace(*in.Category))
		if !badgeCategories[v] {
			return "category must be admin, user, work, community, or custom"
		}
		def.Category = v
	}
	if in.Tier != nil {
		v := strings.ToLower(strings.TrimSpace(*in.Tier))
		if !badgeTiers[v] {
			return "tier must be bronze, silver, gold, platinum, or special"
		}
		def.Tier = v
	}
	return ""
}

func (s *Server) masterCreateBadge(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in customBadgeInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	def := badgeDef{Icon: "🏅", Category: "custom", Tier: "special",
		Criteria: "Awarded by the KudiCircle team", Manual: true, Custom: true}
	if problem := applyCustomBadgeInput(&def, in); problem != "" {
		fail(w, 400, problem)
		return
	}
	if def.Name == "" {
		fail(w, 400, "name is required")
		return
	}
	key := strings.ToLower(strings.TrimSpace(in.Key))
	if key == "" {
		key = slugifyBadgeKey(def.Name)
	}
	if !customBadgeKeyRe.MatchString(key) {
		fail(w, 400, "key must be 2-40 lowercase letters, numbers, or underscores, starting with a letter")
		return
	}
	if _, exists := badgeDefByKey(key); exists {
		fail(w, 409, "that key belongs to a built-in badge")
		return
	}
	def.Key = key
	if _, err := s.db.Exec(`INSERT INTO custom_badges(key,name,icon,description,criteria,category,tier,created_by)
		VALUES(?,?,?,?,?,?,?,?)`,
		def.Key, def.Name, def.Icon, def.Description, def.Criteria, def.Category, def.Tier, user.ID); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "constraint") {
			fail(w, 409, "a custom badge with that key already exists")
			return
		}
		fail(w, 500, "could not create badge")
		return
	}
	s.recordAdminAudit(user.ID, "master.badge.create", "badge", 0,
		fmt.Sprintf("%s %q created", def.Key, def.Name), r)
	writeJSON(w, 201, map[string]any{"ok": true, "badge": masterBadgeRow{badgeDef: def, Holders: 0}})
}

// masterCustomBadge resolves {key} for edit/delete: built-in badges
// (Founder above all) are never editable through this API.
func (s *Server) masterCustomBadge(w http.ResponseWriter, key string) (badgeDef, bool) {
	if key == "founder" {
		fail(w, 403, "the Founder badge is reserved and cannot be changed")
		return badgeDef{}, false
	}
	if _, builtin := badgeDefByKey(key); builtin {
		fail(w, 403, "built-in badges cannot be edited or deleted — only custom badges")
		return badgeDef{}, false
	}
	def, ok := s.badgeDefByKeyAny(key)
	if !ok {
		fail(w, 404, "badge not found")
		return badgeDef{}, false
	}
	return def, true
}

func (s *Server) masterUpdateBadge(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	key := strings.ToLower(strings.TrimSpace(r.PathValue("key")))
	def, ok := s.masterCustomBadge(w, key)
	if !ok {
		return
	}
	var in customBadgeInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if in.Key != "" && strings.ToLower(strings.TrimSpace(in.Key)) != key {
		fail(w, 400, "badge key cannot be changed")
		return
	}
	if problem := applyCustomBadgeInput(&def, in); problem != "" {
		fail(w, 400, problem)
		return
	}
	if _, err := s.db.Exec(`UPDATE custom_badges SET name=?,icon=?,description=?,criteria=?,
		category=?,tier=?,updated_at=datetime('now') WHERE key=?`,
		def.Name, def.Icon, def.Description, def.Criteria, def.Category, def.Tier, key); err != nil {
		fail(w, 500, "could not update badge")
		return
	}
	s.recordAdminAudit(user.ID, "master.badge.update", "badge", 0,
		fmt.Sprintf("%s %q updated", key, def.Name), r)
	holders := 0
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM user_badges WHERE badge_key=?`, key).Scan(&holders)
	writeJSON(w, 200, map[string]any{"ok": true, "badge": masterBadgeRow{badgeDef: def, Holders: holders}})
}

func (s *Server) masterDeleteBadge(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	key := strings.ToLower(strings.TrimSpace(r.PathValue("key")))
	def, ok := s.masterCustomBadge(w, key)
	if !ok {
		return
	}
	var in struct {
		Password      string `json:"password"`
		TotpCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	_ = readJSON(r, &in) // empty body -> step-up fails
	if !s.masterStepUp(w, r, user, "master.badge.delete", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not delete badge")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM user_badges WHERE badge_key=?`, key)
	if err != nil {
		fail(w, 500, "could not delete badge")
		return
	}
	holdersRemoved, _ := res.RowsAffected()
	if _, err := tx.Exec(`DELETE FROM custom_badges WHERE key=?`, key); err != nil {
		fail(w, 500, "could not delete badge")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not delete badge")
		return
	}
	s.recordAdminAudit(user.ID, "master.badge.delete", "badge", 0,
		fmt.Sprintf("%s %q deleted (%d holders removed)", key, def.Name, holdersRemoved), r)
	writeJSON(w, 200, map[string]any{"ok": true, "key": key, "holdersRemoved": holdersRemoved})
}

// masterAwardableBadge resolves {key} for award/revoke: manual
// built-ins and custom badges only; Founder and auto badges refuse.
func (s *Server) masterAwardableBadge(w http.ResponseWriter, key string) (badgeDef, bool) {
	def, ok := s.badgeDefByKeyAny(key)
	if !ok {
		fail(w, 404, "badge not found")
		return badgeDef{}, false
	}
	if def.Key == "founder" {
		fail(w, 403, "the Founder badge is reserved and cannot be awarded or revoked")
		return badgeDef{}, false
	}
	if !def.Manual {
		fail(w, 400, "that badge is earned automatically — it cannot be awarded or revoked by hand")
		return badgeDef{}, false
	}
	return def, true
}

func (s *Server) masterAwardBadge(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	key := strings.ToLower(strings.TrimSpace(r.PathValue("key")))
	def, ok := s.masterAwardableBadge(w, key)
	if !ok {
		return
	}
	var in struct {
		UserID int64  `json:"userId"`
		Note   string `json:"note"`
	}
	if err := readJSON(r, &in); err != nil || in.UserID <= 0 {
		fail(w, 400, "userId is required")
		return
	}
	var targetName, targetUsername string
	if err := s.db.QueryRow(`SELECT name,username FROM users WHERE id=?`, in.UserID).
		Scan(&targetName, &targetUsername); err != nil {
		fail(w, 404, "user not found")
		return
	}
	note := strings.TrimSpace(in.Note)
	if len([]rune(note)) > 200 {
		note = string([]rune(note)[:200])
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO user_badges(user_id,badge_key,awarded_by,source,note)
		VALUES(?,?,?,'manual',?)`, in.UserID, def.Key, user.ID, note)
	if err != nil {
		fail(w, 500, "could not award badge")
		return
	}
	awarded := false
	if n, _ := res.RowsAffected(); n > 0 {
		awarded = true
		s.recordAdminAudit(user.ID, "master.badge.award", "user", in.UserID,
			fmt.Sprintf("%s awarded to @%s (%s)", def.Key, targetUsername, targetName), r)
		s.notify(in.UserID, user.ID, "badge", "You earned the "+def.Icon+" "+def.Name+" badge!", 0)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "awarded": awarded,
		"badge": def, "userId": in.UserID, "badges": s.badgesForUser(in.UserID)})
}

func (s *Server) masterRevokeBadge(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	key := strings.ToLower(strings.TrimSpace(r.PathValue("key")))
	def, ok := s.masterAwardableBadge(w, key)
	if !ok {
		return
	}
	var in struct {
		UserID int64 `json:"userId"`
	}
	if err := readJSON(r, &in); err != nil || in.UserID <= 0 {
		fail(w, 400, "userId is required")
		return
	}
	var targetUsername string
	if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, in.UserID).Scan(&targetUsername); err != nil {
		fail(w, 404, "user not found")
		return
	}
	res, err := s.db.Exec(`DELETE FROM user_badges WHERE user_id=? AND badge_key=? AND source='manual'`,
		in.UserID, def.Key)
	if err != nil {
		fail(w, 500, "could not revoke badge")
		return
	}
	revoked := false
	if n, _ := res.RowsAffected(); n > 0 {
		revoked = true
		s.recordAdminAudit(user.ID, "master.badge.revoke", "user", in.UserID,
			fmt.Sprintf("%s revoked from @%s", def.Key, targetUsername), r)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "revoked": revoked,
		"badge": def, "userId": in.UserID, "badges": s.badgesForUser(in.UserID)})
}

func (s *Server) masterBadgeHolders(w http.ResponseWriter, r *http.Request, user *User) {
	key := strings.ToLower(strings.TrimSpace(r.PathValue("key")))
	def, ok := s.badgeDefByKeyAny(key)
	if !ok {
		fail(w, 404, "badge not found")
		return
	}
	rows, err := s.db.Query(`SELECT b.user_id,u.name,u.username,u.avatar_url,
		b.awarded_by,b.source,b.note,b.awarded_at
		FROM user_badges b JOIN users u ON u.id=b.user_id
		WHERE b.badge_key=? ORDER BY b.awarded_at DESC,b.user_id DESC LIMIT 200`, key)
	if err != nil {
		fail(w, 500, "could not load holders")
		return
	}
	defer rows.Close()
	type holder struct {
		UserID    int64  `json:"userId"`
		Name      string `json:"name"`
		Username  string `json:"username"`
		AvatarURL string `json:"avatarUrl"`
		AwardedBy int64  `json:"awardedBy"`
		Source    string `json:"source"`
		Note      string `json:"note,omitempty"`
		AwardedAt string `json:"awardedAt"`
	}
	holders := []holder{}
	for rows.Next() {
		var h holder
		if rows.Scan(&h.UserID, &h.Name, &h.Username, &h.AvatarURL,
			&h.AwardedBy, &h.Source, &h.Note, &h.AwardedAt) == nil {
			holders = append(holders, h)
		}
	}
	writeJSON(w, 200, map[string]any{"badge": def, "holders": holders})
}

// --- badge settings (Top Fan / Social Star thresholds) ---

func (s *Server) masterGetBadgeSettings(w http.ResponseWriter, r *http.Request, user *User) {
	var updatedBy int64
	var updatedAt string
	_ = s.db.QueryRow(`SELECT updated_by,updated_at FROM badge_settings
		ORDER BY updated_at DESC LIMIT 1`).Scan(&updatedBy, &updatedAt)
	writeJSON(w, 200, map[string]any{
		"settings":  s.loadBadgeSettings(),
		"defaults":  defaultBadgeSettings(),
		"updatedBy": updatedBy,
		"updatedAt": updatedAt,
	})
}

func (s *Server) masterPutBadgeSettings(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		TopFanMinPoints         *int `json:"topFanMinPoints"`
		CapPerPairPerDay        *int `json:"capPerPairPerDay"`
		SocialStarWeeklyPoints  *int `json:"socialStarWeeklyPoints"`
		SocialStarMonthlyPoints *int `json:"socialStarMonthlyPoints"`
		SocialStarAllTimePoints *int `json:"socialStarAllTimePoints"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	old := s.loadBadgeSettings()
	next := old
	if in.TopFanMinPoints != nil {
		next.TopFanMinPoints = *in.TopFanMinPoints
	}
	if in.CapPerPairPerDay != nil {
		next.CapPerPairPerDay = *in.CapPerPairPerDay
	}
	if in.SocialStarWeeklyPoints != nil {
		next.SocialStarWeeklyPoints = *in.SocialStarWeeklyPoints
	}
	if in.SocialStarMonthlyPoints != nil {
		next.SocialStarMonthlyPoints = *in.SocialStarMonthlyPoints
	}
	if in.SocialStarAllTimePoints != nil {
		next.SocialStarAllTimePoints = *in.SocialStarAllTimePoints
	}
	if problem := validateBadgeSettings(next); problem != "" {
		fail(w, 400, problem)
		return
	}
	values := map[string]int{
		"top_fan_min_points":         next.TopFanMinPoints,
		"cap_per_pair_per_day":       next.CapPerPairPerDay,
		"social_star_weekly_points":  next.SocialStarWeeklyPoints,
		"social_star_monthly_points": next.SocialStarMonthlyPoints,
		"social_star_alltime_points": next.SocialStarAllTimePoints,
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save badge settings")
		return
	}
	defer tx.Rollback()
	for key, value := range values {
		if _, err := tx.Exec(`INSERT INTO badge_settings(key,value,updated_by,updated_at)
			VALUES(?,?,?,datetime('now'))
			ON CONFLICT(key) DO UPDATE SET value=excluded.value,
			  updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
			key, strconv.Itoa(value), user.ID); err != nil {
			fail(w, 500, "could not save badge settings")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save badge settings")
		return
	}
	oldJSON, _ := json.Marshal(old)
	nextJSON, _ := json.Marshal(next)
	s.recordAdminAudit(user.ID, "master.badge_settings.update", "badge_settings", 0,
		fmt.Sprintf("%s -> %s", oldJSON, nextJSON), r)
	writeJSON(w, 200, map[string]any{"ok": true, "settings": next, "defaults": defaultBadgeSettings()})
}

// --- content queues ---

type masterContentItem struct {
	ID             int64  `json:"id"`
	Type           string `json:"type"`
	Title          string `json:"title"`
	Body           string `json:"body,omitempty"` // excerpt
	Status         string `json:"status,omitempty"`
	AuthorID       int64  `json:"authorId,omitempty"`
	AuthorName     string `json:"authorName,omitempty"`
	AuthorUsername string `json:"authorUsername,omitempty"`
	CreatedAt      string `json:"createdAt"`
	Hidden         bool   `json:"hidden,omitempty"`
	GroupID        int64  `json:"groupId,omitempty"`
	Members        int    `json:"members,omitempty"`
	PriceKobo      int64  `json:"priceKobo,omitempty"`
	PriceNaira     int64  `json:"priceNaira,omitempty"`
	Category       string `json:"category,omitempty"`
	TargetType     string `json:"targetType,omitempty"` // reports
	TargetID       int64  `json:"targetId,omitempty"`
	TargetUserID   int64  `json:"targetUserId,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

func excerpt(v string, maxRunes int) string {
	v = strings.TrimSpace(v)
	if r := []rune(v); len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return v
}

var masterContentTypes = map[string]bool{
	"posts": true, "groups": true, "jobs": true,
	"services": true, "market": true, "reports": true,
}

func (s *Server) masterContent(w http.ResponseWriter, r *http.Request, user *User) {
	typ := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	if typ == "" {
		typ = "posts"
	}
	if !masterContentTypes[typ] {
		fail(w, 400, "type must be posts, groups, jobs, services, market, or reports")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 200 {
		q = q[:200]
	}
	like := "%" + escapeLike(q) + "%"
	items := []masterContentItem{}
	var rows *sql.Rows
	var err error
	switch typ {
	case "posts":
		rows, err = s.db.Query(`SELECT p.id,p.title,p.body,p.author_id,u.name,u.username,
			p.created_at,p.moderation_hidden,p.group_id
			FROM posts p JOIN users u ON u.id=p.author_id
			WHERE (?='' OR p.title LIKE ? ESCAPE '\' OR p.body LIKE ? ESCAPE '\'
			       OR u.username LIKE ? ESCAPE '\')
			ORDER BY p.id DESC LIMIT 50`, q, like, like, like)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var it masterContentItem
				var hidden int
				if rows.Scan(&it.ID, &it.Title, &it.Body, &it.AuthorID, &it.AuthorName,
					&it.AuthorUsername, &it.CreatedAt, &hidden, &it.GroupID) == nil {
					it.Type, it.Hidden = typ, hidden == 1
					it.Body = excerpt(it.Body, 280)
					if it.Title == "" {
						it.Title = excerpt(it.Body, 80)
					}
					items = append(items, it)
				}
			}
		}
	case "groups":
		rows, err = s.db.Query(`SELECT g.id,g.name,g.description,g.owner_id,u.name,u.username,g.created_at,
			(SELECT COUNT(*) FROM group_members m WHERE m.group_id=g.id)
			FROM groups g JOIN users u ON u.id=g.owner_id
			WHERE (?='' OR g.name LIKE ? ESCAPE '\' OR g.description LIKE ? ESCAPE '\'
			       OR u.username LIKE ? ESCAPE '\')
			ORDER BY g.id DESC LIMIT 50`, q, like, like, like)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var it masterContentItem
				if rows.Scan(&it.ID, &it.Title, &it.Body, &it.AuthorID, &it.AuthorName,
					&it.AuthorUsername, &it.CreatedAt, &it.Members) == nil {
					it.Type = typ
					it.Body = excerpt(it.Body, 280)
					items = append(items, it)
				}
			}
		}
	case "jobs":
		rows, err = s.db.Query(`SELECT j.id,j.title,j.description,j.status,j.client_id,u.name,u.username,
			j.created_at,j.budget_kobo
			FROM jobs j JOIN users u ON u.id=j.client_id
			WHERE (?='' OR j.title LIKE ? ESCAPE '\' OR j.description LIKE ? ESCAPE '\'
			       OR u.username LIKE ? ESCAPE '\')
			ORDER BY j.id DESC LIMIT 50`, q, like, like, like)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var it masterContentItem
				if rows.Scan(&it.ID, &it.Title, &it.Body, &it.Status, &it.AuthorID, &it.AuthorName,
					&it.AuthorUsername, &it.CreatedAt, &it.PriceKobo) == nil {
					it.Type = typ
					it.Body = excerpt(it.Body, 280)
					items = append(items, it)
				}
			}
		}
	case "services":
		rows, err = s.db.Query(`SELECT sv.id,sv.title,sv.description,sv.status,sv.freelancer_id,u.name,u.username,
			sv.created_at,sv.price_kobo
			FROM services sv JOIN users u ON u.id=sv.freelancer_id
			WHERE (?='' OR sv.title LIKE ? ESCAPE '\' OR sv.description LIKE ? ESCAPE '\'
			       OR u.username LIKE ? ESCAPE '\')
			ORDER BY sv.id DESC LIMIT 50`, q, like, like, like)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var it masterContentItem
				if rows.Scan(&it.ID, &it.Title, &it.Body, &it.Status, &it.AuthorID, &it.AuthorName,
					&it.AuthorUsername, &it.CreatedAt, &it.PriceKobo) == nil {
					it.Type = typ
					it.Body = excerpt(it.Body, 280)
					items = append(items, it)
				}
			}
		}
	case "market":
		rows, err = s.db.Query(`SELECT l.id,l.title,l.description,l.seller_id,u.name,u.username,
			l.created_at,l.price_naira,l.category,l.moderation_hidden,l.sold
			FROM listings l JOIN users u ON u.id=l.seller_id
			WHERE (?='' OR l.title LIKE ? ESCAPE '\' OR l.description LIKE ? ESCAPE '\'
			       OR u.username LIKE ? ESCAPE '\')
			ORDER BY l.id DESC LIMIT 50`, q, like, like, like)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var it masterContentItem
				var hidden, sold int
				if rows.Scan(&it.ID, &it.Title, &it.Body, &it.AuthorID, &it.AuthorName,
					&it.AuthorUsername, &it.CreatedAt, &it.PriceNaira, &it.Category, &hidden, &sold) == nil {
					it.Type, it.Hidden = typ, hidden == 1
					it.Status = "active"
					if sold == 1 {
						it.Status = "sold"
					}
					it.Body = excerpt(it.Body, 280)
					items = append(items, it)
				}
			}
		}
	case "reports":
		rows, err = s.db.Query(`SELECT rp.id,rp.target_type,rp.target_id,rp.target_user_id,
			rp.reason,rp.details,rp.status,rp.reporter_id,u.name,u.username,rp.created_at
			FROM reports rp JOIN users u ON u.id=rp.reporter_id
			WHERE (?='' OR rp.reason LIKE ? ESCAPE '\' OR rp.details LIKE ? ESCAPE '\'
			       OR rp.target_type LIKE ? ESCAPE '\' OR rp.status LIKE ? ESCAPE '\'
			       OR u.username LIKE ? ESCAPE '\')
			ORDER BY (rp.status='open') DESC,rp.id DESC LIMIT 50`,
			q, like, like, like, like, like)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var it masterContentItem
				if rows.Scan(&it.ID, &it.TargetType, &it.TargetID, &it.TargetUserID,
					&it.Reason, &it.Body, &it.Status, &it.AuthorID, &it.AuthorName,
					&it.AuthorUsername, &it.CreatedAt) == nil {
					it.Type = typ
					it.Title = it.TargetType + " report: " + it.Reason
					it.Body = excerpt(it.Body, 280)
					items = append(items, it)
				}
			}
		}
	}
	if err != nil {
		fail(w, 500, "could not load content")
		return
	}
	writeJSON(w, 200, map[string]any{"type": typ, "items": items, "staffRole": s.staffRole(user)})
}

// masterDeleteContent soft-deletes following the existing report
// removal patterns (posts/listings hidden, jobs/services removed).
// Groups are hard-deleted (owner-delete pattern) and need admin+;
// reports are resolved as dismissed. Moderators can do the rest.
func (s *Server) masterDeleteContent(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	typ := strings.ToLower(strings.TrimSpace(r.PathValue("type")))
	id := pathID(r, "id")
	if !masterContentTypes[typ] || id <= 0 {
		fail(w, 400, "unknown content type or id")
		return
	}
	var in struct {
		Reason        string `json:"reason"`
		Note          string `json:"note"`
		Password      string `json:"password"` // group hard-delete only
		TotpCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	_ = readJSON(r, &in) // body optional
	reason := excerpt(strings.TrimSpace(in.Reason+" "+in.Note), 300)

	var title string
	var authorID int64
	var execErr error
	action := "hidden"
	switch typ {
	case "posts":
		err := s.db.QueryRow(`SELECT title,author_id FROM posts WHERE id=?`, id).Scan(&title, &authorID)
		if err != nil {
			fail(w, 404, "post not found")
			return
		}
		_, execErr = s.db.Exec(`UPDATE posts SET moderation_hidden=1 WHERE id=?`, id)
	case "market":
		err := s.db.QueryRow(`SELECT title,seller_id FROM listings WHERE id=?`, id).Scan(&title, &authorID)
		if err != nil {
			fail(w, 404, "listing not found")
			return
		}
		_, execErr = s.db.Exec(`UPDATE listings SET moderation_hidden=1 WHERE id=?`, id)
	case "jobs":
		err := s.db.QueryRow(`SELECT title,client_id FROM jobs WHERE id=?`, id).Scan(&title, &authorID)
		if err != nil {
			fail(w, 404, "job not found")
			return
		}
		action = "removed"
		_, execErr = s.db.Exec(`UPDATE jobs SET status='removed',updated_at=datetime('now') WHERE id=?`, id)
	case "services":
		err := s.db.QueryRow(`SELECT title,freelancer_id FROM services WHERE id=?`, id).Scan(&title, &authorID)
		if err != nil {
			fail(w, 404, "service not found")
			return
		}
		action = "removed"
		_, execErr = s.db.Exec(`UPDATE services SET status='removed',updated_at=datetime('now') WHERE id=?`, id)
	case "groups":
		if !s.hasStaffRole(user, staffRoleAdmin) {
			fail(w, 403, "deleting a group needs an admin")
			return
		}
		// Hard delete (group + its posts) is dangerous: step-up.
		if !s.masterStepUp(w, r, user, "master.content.delete.group", in.Password, in.TotpCode, in.TwoFactorCode) {
			return
		}
		err := s.db.QueryRow(`SELECT name,owner_id FROM groups WHERE id=?`, id).Scan(&title, &authorID)
		if err != nil {
			fail(w, 404, "group not found")
			return
		}
		action = "deleted"
		tx, txErr := s.db.Begin()
		if txErr != nil {
			fail(w, 500, "could not delete group")
			return
		}
		defer tx.Rollback()
		if _, execErr = tx.Exec(`DELETE FROM posts WHERE group_id=?`, id); execErr == nil {
			_, execErr = tx.Exec(`DELETE FROM groups WHERE id=?`, id)
		}
		if execErr == nil {
			execErr = tx.Commit()
		}
	case "reports":
		var status string
		err := s.db.QueryRow(`SELECT reason,reporter_id,status FROM reports WHERE id=?`, id).
			Scan(&title, &authorID, &status)
		if err != nil {
			fail(w, 404, "report not found")
			return
		}
		action = "dismissed"
		_, execErr = s.db.Exec(`UPDATE reports SET status='dismissed',admin_note=?,
			resolved_by=?,resolved_at=datetime('now'),updated_at=datetime('now')
			WHERE id=? AND status='open'`, reason, user.ID, id)
	}
	if execErr != nil {
		fail(w, 500, "could not delete content")
		return
	}
	detail := fmt.Sprintf("%s %d %q %s", typ, id, excerpt(title, 120), action)
	if reason != "" {
		detail += ": " + reason
	}
	s.recordAdminAudit(user.ID, "master.content.delete", typ, id, detail, r)
	if authorID != 0 && typ != "reports" {
		s.notify(authorID, user.ID, "moderation",
			"Your "+strings.TrimSuffix(typ, "s")+" was "+action+" by a moderator.", id)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "type": typ, "id": id, "action": action})
}

func (s *Server) masterResolveReport(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	var in struct {
		Action string `json:"action"` // dismiss|actioned (default actioned)
		Note   string `json:"note"`
	}
	_ = readJSON(r, &in)
	status := "actioned"
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "", "actioned", "resolve", "resolved":
	case "dismiss", "dismissed":
		status = "dismissed"
	default:
		fail(w, 400, "action must be dismiss or actioned")
		return
	}
	note := excerpt(strings.TrimSpace(in.Note), 1000)
	var reporterID int64
	var current string
	if err := s.db.QueryRow(`SELECT reporter_id,status FROM reports WHERE id=?`, id).
		Scan(&reporterID, &current); err != nil {
		fail(w, 404, "report not found")
		return
	}
	if current != "open" {
		fail(w, 409, "this report has already been resolved")
		return
	}
	res, err := s.db.Exec(`UPDATE reports SET status=?,admin_note=?,resolved_by=?,
		resolved_at=datetime('now'),updated_at=datetime('now') WHERE id=? AND status='open'`,
		status, note, user.ID, id)
	if err != nil {
		fail(w, 500, "could not resolve report")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		fail(w, 409, "this report has already been resolved")
		return
	}
	s.recordAdminAudit(user.ID, "master.report.resolve", "report", id,
		"report "+status+": "+note, r)
	s.notify(reporterID, user.ID, "report_update", "Your report was reviewed: "+status+".", id)
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "status": status})
}
