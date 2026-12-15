package app

// Badge system + profile README (GitHub-style profile beautification).
//
// Badges: a code-defined catalog with clear criteria. Most badges are
// earned automatically from real activity (computed on read, so they can
// never be faked by a stale row and disappear if the criteria stop being
// met — e.g. losing admin). A few are manual: an admin awards/revokes
// them, stored in user_badges with who/why, audit-logged and notified.
// The Founder badge is system-seeded for the founder account only and
// cannot be awarded or revoked through the API.
//
// Admin badges are earned, not just held: Admin (while is_admin),
// Guardian (90+ days as admin and 25+ audited admin actions),
// Veteran Admin (1 year), plus Founder. admin_since is stamped when
// this migration first sees an admin (existing admins keep their join
// date as a floor) so tenure is honest going forward.
//
// Profile README: users.profile_readme stores markdown (max 10k chars).
// Raw HTML is stripped on save and the client renders markdown as React
// elements (never innerHTML), links/images are scheme-allowlisted on
// both sides, so stored XSS has no path in.

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const founderUsername = "sadiqahmadnasir7"

func (s *Server) migrateBadges() error {
	s.addColumn("users", "profile_readme", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "readme_updated_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "admin_since", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS user_badges(
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  badge_key TEXT NOT NULL,
  awarded_by INTEGER NOT NULL DEFAULT 0,
  source TEXT NOT NULL DEFAULT 'manual',
  note TEXT NOT NULL DEFAULT '',
  awarded_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id, badge_key)
);
CREATE INDEX IF NOT EXISTS idx_user_badges_key ON user_badges(badge_key);
-- Existing admins: tenure floor is their join date (honest, not inflated).
UPDATE users SET admin_since=created_at WHERE is_admin=1 AND admin_since='';
-- Founder badge for the founder account (system-seeded, protected).
INSERT OR IGNORE INTO user_badges(user_id,badge_key,awarded_by,source,note)
  SELECT id,'founder',0,'system','Founder of KudiCircle by MercuReal Tech Solutions'
  FROM users WHERE lower(username)='` + founderUsername + `';
-- Founder README seed (only when empty; Lee can edit it anytime).
UPDATE users SET profile_readme='# 👋 Hi, I''m Ahmad Nasir Sadiq

**Founder of MercuReal Tech Solutions** · Web developer & AI builder · Kano, Nigeria

I built **KudiCircle** — social, freelancing and escrow in one place, in English and Hausa.

## 🛠️ What I build
- Startup landing pages and web apps (React · TypeScript · Tailwind)
- Go backends, automation and AI tools
- WhatsApp business assistants and booking systems

## 🤝 Work with me
- 🌐 [MercuReal Tech Solutions](https://mercurealtechsolutions.gt.tc)
- 💻 [GitHub](https://github.com/Ahmadns7)

> Payments on KudiCircle are in test mode while we grow — feedback welcome!', readme_updated_at=datetime('now')
  WHERE lower(username)='` + founderUsername + `' AND profile_readme='';`)
	return err
}

func (s *Server) registerBadgeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/badges", s.requireAuth(s.badgeCatalog))
	mux.HandleFunc("GET /api/users/{id}/badges", s.requireAuth(s.userBadges))
	mux.HandleFunc("POST /api/badges/batch", s.requireAuth(s.badgesBatch))
	mux.HandleFunc("POST /api/admin/users/{id}/badges", s.requireAuth(s.adminAwardBadge))
	mux.HandleFunc("DELETE /api/admin/users/{id}/badges/{key}", s.requireAuth(s.adminRevokeBadge))
	mux.HandleFunc("GET /api/users/{id}/readme", s.requireAuth(s.getReadme))
	mux.HandleFunc("PUT /api/me/readme", s.requireAuth(s.putMyReadme))
}

type badgeDef struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Icon        string `json:"icon"`
	Description string `json:"description"`
	Criteria    string `json:"criteria"`
	Category    string `json:"category"` // admin|user|work|community
	Tier        string `json:"tier"`     // bronze|silver|gold|platinum|special
	Manual      bool   `json:"manual,omitempty"`
}

type badgeOut struct {
	badgeDef
	Earned    bool           `json:"earned"`
	AwardedAt string         `json:"awardedAt,omitempty"`
	Source    string         `json:"source,omitempty"`
	Note      string         `json:"note,omitempty"`
	Progress  *badgeProgress `json:"progress,omitempty"`
	Holders   int            `json:"holders,omitempty"`
}

type badgeProgress struct {
	Current int    `json:"current"`
	Target  int    `json:"target"`
	Label   string `json:"label"`
}

var badgeCatalogDefs = []badgeDef{
	// Admin — earned through role + tenure + audited work.
	{"founder", "Founder", "👑", "Founded KudiCircle", "Reserved for the founder of KudiCircle by MercuReal Tech Solutions", "admin", "special", false},
	{"admin", "Admin", "🛡️", "KudiCircle administrator", "Hold site admin rights", "admin", "gold", false},
	{"guardian", "Guardian", "⚔️", "Seasoned admin who keeps the platform safe", "Admin for 90+ days with 25+ audited admin actions", "admin", "platinum", false},
	{"veteran_admin", "Veteran Admin", "🏛️", "A year of keeping KudiCircle running", "Admin for 365+ days", "admin", "platinum", false},
	// User / trust.
	{"verified", "Verified", "✔️", "Identity reviewed by the KudiCircle team", "Pass identity verification", "user", "gold", false},
	{"email_verified", "Email Verified", "✉️", "Confirmed email address", "Verify your email address", "user", "bronze", false},
	{"early_adopter", "Early Adopter", "🌱", "Here from the beginning", "Joined in KudiCircle's first 100 real members", "user", "special", false},
	{"profile_star", "Profile Star", "⭐", "A complete, polished profile", "Reach 90% profile completion", "user", "silver", false},
	{"readme_creator", "README Creator", "📖", "Beautified their profile with a README", "Publish a profile README", "user", "bronze", false},
	{"two_factor", "Locked Down", "🔐", "Two-factor authentication enabled", "Enable 2FA on your account", "user", "silver", false},
	// Work.
	{"first_job", "First Job Done", "🎉", "Completed their first contract", "Complete 1 contract as a freelancer", "work", "bronze", false},
	{"jobs_10", "Pro Freelancer", "💼", "10 contracts completed", "Complete 10 contracts", "work", "silver", false},
	{"jobs_50", "Elite Freelancer", "🚀", "50 contracts completed", "Complete 50 contracts", "work", "gold", false},
	{"top_rated", "Top Rated", "🌟", "Loved by clients", "Average 4.8★+ across 5+ reviews", "work", "gold", false},
	{"skill_tested", "Skill Tested", "🧪", "Passed a KudiCircle skill test", "Score 80%+ on any skill test", "work", "silver", false},
	{"repeat_clients", "Repeat Clients", "🔁", "Clients come back for more", "Complete 2+ contracts for the same client", "work", "silver", false},
	{"trusted_client", "Trusted Client", "🤝", "Hires and pays reliably", "Complete 3+ contracts as a client", "work", "silver", false},
	// Community.
	{"community_voice", "Community Voice", "📣", "Active voice in the community", "Publish 25 posts", "community", "silver", false},
	{"connector", "Connector", "🧑‍🤝‍🧑", "Builds real connections", "Reach 25 friends", "community", "bronze", false},
	{"group_founder", "Group Founder", "🏠", "Started a community group", "Create a group with 10+ members", "community", "silver", false},
	// Manual honours (admin-awarded).
	{"community_champion", "Community Champion", "🏆", "Outstanding contribution to the community", "Awarded by an admin for outstanding contribution", "community", "gold", true},
	{"beta_tester", "Beta Tester", "🧭", "Helped test KudiCircle before launch", "Awarded by an admin to early testers", "user", "special", true},
	{"mentor", "Mentor", "🎓", "Guides other members", "Awarded by an admin to recognised mentors", "community", "gold", true},
}

func badgeDefByKey(key string) (badgeDef, bool) {
	for _, d := range badgeCatalogDefs {
		if d.Key == key {
			return d, true
		}
	}
	return badgeDef{}, false
}

type badgeStats struct {
	isAdmin, isTest, emailVerified, identityVerified, twoFactor bool
	username, createdAt, adminSince                             string
	completed, clientCompleted, ratingCount, repeatClients      int
	ratingAvg                                                   float64
	posts, friends, skillTests, auditActions                    int
	biggestGroup                                                int
	hasReadme                                                   bool
	completion                                                  int
	earlyRank                                                   int // rank among real users, 0 = unknown
}

func (s *Server) loadBadgeStats(userID int64) (badgeStats, bool) {
	var st badgeStats
	var admin, test, ev, idv, tfa int
	err := s.db.QueryRow(`SELECT u.username,u.created_at,u.admin_since,u.is_admin,u.is_test,u.email_verified,
		COALESCE((SELECT identity_verified FROM freelancer_profiles WHERE user_id=u.id),0),
		u.totp_enabled,
		(u.profile_readme<>'')
		FROM users u WHERE u.id=?`, userID).
		Scan(&st.username, &st.createdAt, &st.adminSince, &admin, &test, &ev, &idv, &tfa, &st.hasReadme)
	if err != nil {
		// Lean retry if a column is missing on a very old DB.
		err = s.db.QueryRow(`SELECT username,created_at,admin_since,is_admin,is_test,email_verified,0,0,(profile_readme<>'')
			FROM users WHERE id=?`, userID).
			Scan(&st.username, &st.createdAt, &st.adminSince, &admin, &test, &ev, &idv, &tfa, &st.hasReadme)
		if err != nil {
			return st, false
		}
	}
	st.isAdmin, st.isTest = admin == 1, test == 1
	st.emailVerified, st.identityVerified, st.twoFactor = ev == 1, idv == 1, tfa == 1
	_ = s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM contracts WHERE freelancer_id=? AND status IN ('completed','resolved')),
		(SELECT COUNT(*) FROM contracts WHERE client_id=? AND status IN ('completed','resolved')),
		COALESCE((SELECT AVG(stars) FROM contract_reviews WHERE reviewee_id=?),0),
		(SELECT COUNT(*) FROM contract_reviews WHERE reviewee_id=?),
		(SELECT COUNT(*) FROM (SELECT client_id FROM contracts WHERE freelancer_id=? AND status IN ('completed','resolved') GROUP BY client_id HAVING COUNT(*)>1)),
		(SELECT COUNT(*) FROM posts WHERE author_id=?),
		(SELECT COUNT(*) FROM friendships WHERE status='accepted' AND (requester_id=? OR addressee_id=?)),
		(SELECT COUNT(*) FROM skill_test_results WHERE user_id=? AND passed=1),
		(SELECT COUNT(*) FROM admin_audit_log WHERE admin_id=?),
		COALESCE((SELECT MAX(c) FROM (SELECT COUNT(*) c FROM group_members gm JOIN groups g ON g.id=gm.group_id WHERE g.owner_id=? GROUP BY gm.group_id)),0)`,
		userID, userID, userID, userID, userID, userID, userID, userID, userID, userID, userID).
		Scan(&st.completed, &st.clientCompleted, &st.ratingAvg, &st.ratingCount, &st.repeatClients,
			&st.posts, &st.friends, &st.skillTests, &st.auditActions, &st.biggestGroup)
	// Early adopter rank among real (non-test, non-demo) accounts.
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id<=? AND is_test=0
		AND lower(email) NOT LIKE '%@demo.kudicircle.local' AND lower(username) NOT LIKE 'demo\_%' ESCAPE '\'`,
		userID).Scan(&st.earlyRank)
	if rec, err := s.profileRecordByID(userID); err == nil {
		// Owner-view completion (all sections visible to self).
		if p, ok := s.buildRichProfile(&User{ID: userID}, rec); ok {
			st.completion = p.Completion.Percent
		}
	}
	return st, true
}

func daysSince(ts string) int {
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, ts, time.UTC); err == nil {
			d := int(time.Since(t).Hours() / 24)
			if d < 0 {
				return 0
			}
			return d
		}
	}
	return 0
}

// autoBadge evaluates one catalog badge against stats. Returns earned +
// progress toward it (nil progress when binary/not applicable).
func autoBadge(key string, st badgeStats) (bool, *badgeProgress) {
	prog := func(cur, target int, label string) *badgeProgress {
		if cur > target {
			cur = target
		}
		return &badgeProgress{Current: cur, Target: target, Label: label}
	}
	adminDays := 0
	if st.adminSince != "" {
		adminDays = daysSince(st.adminSince)
	}
	switch key {
	case "founder":
		return strings.EqualFold(st.username, founderUsername), nil
	case "admin":
		return st.isAdmin, nil
	case "guardian":
		return st.isAdmin && adminDays >= 90 && st.auditActions >= 25,
			prog(min(adminDays, 90)+min(st.auditActions, 25), 115, fmt.Sprintf("%d/90 admin days · %d/25 actions", adminDays, st.auditActions))
	case "veteran_admin":
		return st.isAdmin && adminDays >= 365, prog(adminDays, 365, fmt.Sprintf("%d/365 admin days", adminDays))
	case "verified":
		return st.identityVerified, nil
	case "email_verified":
		return st.emailVerified, nil
	case "early_adopter":
		return !st.isTest && st.earlyRank > 0 && st.earlyRank <= 100, nil
	case "profile_star":
		return st.completion >= 90, prog(st.completion, 90, fmt.Sprintf("%d%% profile complete", st.completion))
	case "readme_creator":
		return st.hasReadme, nil
	case "two_factor":
		return st.twoFactor, nil
	case "first_job":
		return st.completed >= 1, prog(st.completed, 1, "contracts completed")
	case "jobs_10":
		return st.completed >= 10, prog(st.completed, 10, "contracts completed")
	case "jobs_50":
		return st.completed >= 50, prog(st.completed, 50, "contracts completed")
	case "top_rated":
		return st.ratingCount >= 5 && st.ratingAvg >= 4.8,
			prog(st.ratingCount, 5, fmt.Sprintf("%.1f★ average · %d/5 reviews", st.ratingAvg, st.ratingCount))
	case "skill_tested":
		return st.skillTests >= 1, nil
	case "repeat_clients":
		return st.repeatClients >= 1, nil
	case "trusted_client":
		return st.clientCompleted >= 3, prog(st.clientCompleted, 3, "contracts completed as client")
	case "community_voice":
		return st.posts >= 25, prog(st.posts, 25, "posts published")
	case "connector":
		return st.friends >= 25, prog(st.friends, 25, "friends")
	case "group_founder":
		return st.biggestGroup >= 10, prog(st.biggestGroup, 10, "members in your largest group")
	}
	return false, nil
}

// badgesForUser merges auto-earned + stored (manual/system) badges.
// Founder/Admin sort first so Lee's profile stands out everywhere.
func (s *Server) badgesForUser(userID int64) []badgeOut {
	st, ok := s.loadBadgeStats(userID)
	if !ok {
		return []badgeOut{}
	}
	stored := map[string]badgeOut{}
	if rows, err := s.db.Query(`SELECT badge_key,source,note,awarded_at FROM user_badges WHERE user_id=?`, userID); err == nil {
		for rows.Next() {
			var key, source, note, at string
			if rows.Scan(&key, &source, &note, &at) == nil {
				stored[key] = badgeOut{Source: source, Note: note, AwardedAt: at}
			}
		}
		rows.Close()
	}
	out := []badgeOut{}
	for _, def := range badgeCatalogDefs {
		earned, _ := autoBadge(def.Key, st)
		row, hasStored := stored[def.Key]
		if def.Manual {
			earned = hasStored
		}
		if def.Key == "founder" {
			earned = earned && hasStored // seeded row + username must agree
		}
		if !earned {
			continue
		}
		b := badgeOut{badgeDef: def, Earned: true, Source: "auto"}
		if hasStored {
			b.Source, b.Note, b.AwardedAt = row.Source, row.Note, row.AwardedAt
		}
		out = append(out, b)
	}
	return out
}

func (s *Server) badgeCatalog(w http.ResponseWriter, r *http.Request, user *User) {
	st, _ := s.loadBadgeStats(user.ID)
	mine := map[string]badgeOut{}
	for _, b := range s.badgesForUser(user.ID) {
		mine[b.Key] = b
	}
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
	catalog := make([]badgeOut, 0, len(badgeCatalogDefs))
	for _, def := range badgeCatalogDefs {
		b := badgeOut{badgeDef: def, Holders: holders[def.Key]}
		if got, ok := mine[def.Key]; ok {
			b.Earned, b.Source, b.Note, b.AwardedAt = true, got.Source, got.Note, got.AwardedAt
		} else if !def.Manual {
			_, b.Progress = autoBadge(def.Key, st)
		}
		catalog = append(catalog, b)
	}
	writeJSON(w, 200, map[string]any{"catalog": catalog, "mine": s.badgesForUser(user.ID)})
}

func (s *Server) userBadges(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var username string
	if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, id).Scan(&username); err != nil {
		fail(w, 404, "user not found")
		return
	}
	writeJSON(w, 200, map[string]any{"userId": id, "username": username, "badges": s.badgesForUser(id)})
}

// badgesBatch serves post/search author chips without N requests.
func (s *Server) badgesBatch(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		UserIDs []int64 `json:"userIds"`
	}
	if err := readJSON(r, &in); err != nil || len(in.UserIDs) > 100 {
		fail(w, 400, "send up to 100 userIds")
		return
	}
	out := map[string][]badgeOut{}
	seen := map[int64]bool{}
	for _, id := range in.UserIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		b := s.badgesForUser(id)
		if len(b) > 4 {
			b = b[:4] // chips only; full list on profile
		}
		out[fmt.Sprint(id)] = b
	}
	writeJSON(w, 200, map[string]any{"badges": out})
}

func (s *Server) adminAwardBadge(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	targetID := pathID(r, "id")
	var in struct {
		Key  string `json:"key"`
		Note string `json:"note"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	def, ok := badgeDefByKey(strings.TrimSpace(in.Key))
	if !ok {
		fail(w, 400, "unknown badge")
		return
	}
	if def.Key == "founder" {
		fail(w, 403, "the Founder badge is reserved and cannot be awarded")
		return
	}
	if !def.Manual {
		fail(w, 400, "that badge is earned automatically — it cannot be awarded by hand")
		return
	}
	var targetName string
	if err := s.db.QueryRow(`SELECT name FROM users WHERE id=?`, targetID).Scan(&targetName); err != nil {
		fail(w, 404, "user not found")
		return
	}
	note := strings.TrimSpace(in.Note)
	if len(note) > 200 {
		note = note[:200]
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO user_badges(user_id,badge_key,awarded_by,source,note) VALUES(?,?,?,'manual',?)`,
		targetID, def.Key, user.ID, note)
	if err != nil {
		fail(w, 500, "could not award badge")
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.recordAdminAudit(user.ID, "badge.award", "user", targetID, def.Key+" awarded to "+targetName, r)
		s.notify(targetID, user.ID, "badge", "You earned the "+def.Icon+" "+def.Name+" badge!", 0)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "badges": s.badgesForUser(targetID)})
}

func (s *Server) adminRevokeBadge(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	targetID := pathID(r, "id")
	key := r.PathValue("key")
	def, ok := badgeDefByKey(key)
	if !ok {
		fail(w, 400, "unknown badge")
		return
	}
	if def.Key == "founder" {
		fail(w, 403, "the Founder badge cannot be revoked")
		return
	}
	if !def.Manual {
		fail(w, 400, "that badge is earned automatically — remove the criteria instead")
		return
	}
	res, err := s.db.Exec(`DELETE FROM user_badges WHERE user_id=? AND badge_key=? AND source='manual'`, targetID, key)
	if err != nil {
		fail(w, 500, "could not revoke badge")
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.recordAdminAudit(user.ID, "badge.revoke", "user", targetID, key+" revoked", r)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "badges": s.badgesForUser(targetID)})
}

// --- profile README ---

const readmeMaxChars = 10000

var (
	// Raw HTML tags (incl. script/iframe/img onerror etc.) are stripped.
	readmeHTMLTagRe = regexp.MustCompile(`(?s)<[^>]*>`)
	// Dangerous link/image schemes inside markdown destinations.
	readmeBadSchemeRe = regexp.MustCompile(`(?i)\]\(\s*(javascript|data|vbscript|file):[^)]*\)`)
)

// sanitizeReadmeMarkdown makes stored markdown inert even if a future
// renderer is less careful than today's React-element renderer.
func sanitizeReadmeMarkdown(md string) string {
	md = strings.ReplaceAll(md, "\x00", "")
	md = readmeHTMLTagRe.ReplaceAllString(md, "")
	md = readmeBadSchemeRe.ReplaceAllString(md, "](#)")
	return strings.TrimSpace(md)
}

func (s *Server) getReadme(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	rec, err := s.profileRecordByID(id)
	if err != nil {
		fail(w, 404, "user not found")
		return
	}
	isMe := user.ID == id
	if (rec.isBanned || rec.deactivatedAt != "") && !isMe && !user.IsAdmin {
		fail(w, 404, "user not found")
		return
	}
	if !isMe && s.eitherBlocked(user.ID, id) {
		writeJSON(w, 200, map[string]any{"markdown": "", "updatedAt": ""})
		return
	}
	if !isMe && rec.privacyVisibility != "public" && s.friendStatus(user.ID, id) != "accepted" {
		writeJSON(w, 200, map[string]any{"markdown": "", "updatedAt": ""})
		return
	}
	var md, updated string
	err = s.db.QueryRow(`SELECT profile_readme,readme_updated_at FROM users WHERE id=?`, id).Scan(&md, &updated)
	if err == sql.ErrNoRows {
		fail(w, 404, "user not found")
		return
	}
	writeJSON(w, 200, map[string]any{"markdown": md, "updatedAt": updated})
}

func (s *Server) putMyReadme(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Markdown string `json:"markdown"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if len([]rune(in.Markdown)) > readmeMaxChars {
		fail(w, 400, fmt.Sprintf("README is too long — keep it under %d characters", readmeMaxChars))
		return
	}
	md := sanitizeReadmeMarkdown(in.Markdown)
	if _, err := s.db.Exec(`UPDATE users SET profile_readme=?,readme_updated_at=datetime('now') WHERE id=?`, md, user.ID); err != nil {
		fail(w, 500, "could not save README")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "markdown": md})
}
