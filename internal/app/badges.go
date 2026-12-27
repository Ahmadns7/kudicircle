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
	"sort"
	"strconv"
	"strings"
	"time"
)

const founderUsername = "sadiqahmadnasir7"

func (s *Server) migrateBadges() error {
	s.addColumn("users", "profile_readme", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "readme_updated_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "admin_since", "TEXT NOT NULL DEFAULT ''")
	// Engagement badges (Top Fan / Social Star): likes/reactions gain a
	// timestamp so weekly/monthly windows and the per-pair-per-day cap
	// can be computed. Legacy rows keep '' (unknown day: they count
	// toward all-time only, capped as one bucket). Triggers stamp new
	// rows at insert time so every existing insert site is covered.
	s.addColumn("likes", "created_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("reactions", "created_at", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS badge_settings(
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_by INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_likes_user_created ON likes(user_id,created_at);
CREATE INDEX IF NOT EXISTS idx_comments_author_created ON comments(author_id,created_at);
CREATE INDEX IF NOT EXISTS idx_posts_shared_author ON posts(shared_post_id,author_id);
CREATE TRIGGER IF NOT EXISTS trg_likes_created_at AFTER INSERT ON likes
  WHEN NEW.created_at=''
  BEGIN UPDATE likes SET created_at=datetime('now')
    WHERE post_id=NEW.post_id AND user_id=NEW.user_id; END;
CREATE TRIGGER IF NOT EXISTS trg_reactions_created_at AFTER INSERT ON reactions
  WHEN NEW.created_at=''
  BEGIN UPDATE reactions SET created_at=datetime('now')
    WHERE post_id=NEW.post_id AND user_id=NEW.user_id; END;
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

> Payments on KudiCircle are in  while we grow — feedback welcome!', readme_updated_at=datetime('now')
  WHERE lower(username)='` + founderUsername + `' AND profile_readme='';`)
	if err != nil {
		return err
	}
	return s.seedFounderImportantBadges()
}

// founderSeedBadges are the important honours granted to the founder
// account: the admin tier (founder/admin/guardian/veteran) plus the
// manual honours. Deliberately NOT seeded: engagement badges (Top
// Fan / Social Star) and user-stats badges (verified, top rated,
// jobs, ...) — those must stay earned from real activity so they
// never mislead. Rows use source='system', so admin award/revoke
// (which only touches source='manual') cannot remove them, and the
// profile shows the system source transparently.
var founderSeedBadges = []struct{ key, note string }{
	{"founder", "Founder of KudiCircle by MercuReal Tech Solutions"},
	{"admin", "Founder honour — granted by the KudiCircle system"},
	{"guardian", "Founder honour — granted by the KudiCircle system"},
	{"veteran_admin", "Founder honour — granted by the KudiCircle system"},
	{"community_champion", "Founder honour — granted by the KudiCircle system"},
	{"beta_tester", "Founder honour — granted by the KudiCircle system"},
	{"mentor", "Founder honour — granted by the KudiCircle system"},
}

// seedFounderImportantBadges idempotently grants founderSeedBadges to
// the founder username only. Called from migrateBadges and
// migrateMaster (every boot), so it also lands if the account is
// created/renamed after first boot. No-op when no such user exists.
func (s *Server) seedFounderImportantBadges() error {
	for _, b := range founderSeedBadges {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO user_badges(user_id,badge_key,awarded_by,source,note)
			SELECT id,?,0,'system',? FROM users WHERE lower(username)=?`,
			b.key, b.note, founderUsername); err != nil {
			return err
		}
	}
	return nil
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
	Custom      bool   `json:"custom,omitempty"` // master-created (custom_badges table, master.go)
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
	{"founder", "Founder", "👑", "Founded KudiCircle", "Reserved for the founder of KudiCircle by MercuReal Tech Solutions", "admin", "special", false, false},
	{"admin", "Admin", "🛡️", "KudiCircle administrator", "Hold site admin rights", "admin", "gold", false, false},
	{"guardian", "Guardian", "⚔️", "Seasoned admin who keeps the platform safe", "Admin for 90+ days with 25+ audited admin actions", "admin", "platinum", false, false},
	{"veteran_admin", "Veteran Admin", "🏛️", "A year of keeping KudiCircle running", "Admin for 365+ days", "admin", "platinum", false, false},
	// User / trust.
	{"verified", "Verified", "✔️", "Identity reviewed by the KudiCircle team", "Pass identity verification", "user", "gold", false, false},
	{"email_verified", "Email Verified", "✉️", "Confirmed email address", "Verify your email address", "user", "bronze", false, false},
	{"bank_verified", "Bank Verified", "🏦", "Bank account name verified", "Verify a bank account in your wallet", "user", "silver", false, false},
	{"early_adopter", "Early Adopter", "🌱", "Here from the beginning", "Joined in KudiCircle's first 100 real members", "user", "special", false, false},
	{"profile_star", "Profile Star", "⭐", "A complete, polished profile", "Reach 90% profile completion", "user", "silver", false, false},
	{"readme_creator", "README Creator", "📖", "Beautified their profile with a README", "Publish a profile README", "user", "bronze", false, false},
	{"two_factor", "Locked Down", "🔐", "Two-factor authentication enabled", "Enable 2FA on your account", "user", "silver", false, false},
	// Work.
	{"first_job", "First Job Done", "🎉", "Completed their first contract", "Complete 1 contract as a freelancer", "work", "bronze", false, false},
	{"first_escrow", "First Escrow Done", "🔒", "Completed their first escrow contract", "Complete 1 escrow contract as a freelancer (status completed)", "work", "bronze", false, false},
	{"jobs_10", "Pro Freelancer", "💼", "10 contracts completed", "Complete 10 contracts", "work", "silver", false, false},
	{"jobs_50", "Elite Freelancer", "🚀", "50 contracts completed", "Complete 50 contracts", "work", "gold", false, false},
	{"top_rated", "Top Rated", "🌟", "Loved by clients", "Average 4.8★+ across 5+ reviews", "work", "gold", false, false},
	{"skill_tested", "Skill Tested", "🧪", "Passed a KudiCircle skill test", "Score 80%+ on any skill test", "work", "silver", false, false},
	{"escrow_graduate", "Escrow Graduate", "🎮", "Finished the demo escrow game", "Complete the escrow game (More → Escrow game) — demo money only", "work", "bronze", false, false},
	{"repeat_clients", "Repeat Clients", "🔁", "Clients come back for more", "Complete 2+ contracts for the same client", "work", "silver", false, false},
	{"trusted_client", "Trusted Client", "🤝", "Hires and pays reliably", "Complete 3+ contracts as a client", "work", "silver", false, false},
	// Community.
	{"community_voice", "Community Voice", "📣", "Active voice in the community", "Publish 25 posts", "community", "silver", false, false},
	{"connector", "Connector", "🧑‍🤝‍🧑", "Builds real connections", "Reach 25 friends", "community", "bronze", false, false},
	{"group_founder", "Group Founder", "🏠", "Started a community group", "Create a group with 10+ members", "community", "silver", false, false},
	{"referral_connector", "Referral Connector", "🌱", "Invited friends who did real business", "Reach 1 rewarded referral", "community", "bronze", false, false},
	{"referral_ambassador", "Referral Ambassador", "🔗", "Trusted KudiCircle ambassador", "Reach 10 rewarded referrals", "community", "silver", false, false},
	{"referral_builder", "Community Builder", "📣", "Builds the KudiCircle community", "Reach 25 rewarded referrals", "community", "gold", false, false},
	{"referral_champion", "Circle Champion", "👑", "Top KudiCircle referrer", "Reach 50 rewarded referrals", "community", "platinum", false, false},
	// Engagement — auto-computed from likes/comments/shares given and
	// received (see engagement section below; thresholds are tunable
	// by the master via /api/master/badge-settings).
	{"top_fan", "Top Fan", "💖", "A creator's number-one fan", "Be the #1 fan of a creator by interaction points", "community", "special", false, false},
	{"social_star_weekly", "Social Star (Weekly)", "✨", "Highly engaged this week", "Earn engagement points (given + received) in 7 days", "community", "silver", false, false},
	{"social_star_monthly", "Social Star (Monthly)", "🌠", "Highly engaged this month", "Earn engagement points (given + received) in 30 days", "community", "gold", false, false},
	{"social_star", "Social Star", "🌟", "One of KudiCircle's most engaged members", "Earn engagement points (given + received) all-time", "community", "platinum", false, false},
	// Manual honours (admin-awarded).
	{"community_champion", "Community Champion", "🏆", "Outstanding contribution to the community", "Awarded by an admin for outstanding contribution", "community", "gold", true, false},
	{"beta_tester", "Beta Tester", "🧭", "Helped test KudiCircle before launch", "Awarded by an admin to early testers", "user", "special", true, false},
	{"mentor", "Mentor", "🎓", "Guides other members", "Awarded by an admin to recognised mentors", "community", "gold", true, false},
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
	posts, friends, skillTests, auditActions, rewardedReferrals int
	biggestGroup                                                int
	completedEscrows                                            int // strict: status='completed' only
	bankVerified                                                bool
	escrowGameDone                                              bool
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
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT referee_id) FROM referral_rewards
		WHERE referrer_id=? AND status IN ('pending','held','available')`, userID).Scan(&st.rewardedReferrals)
	// Trust badges: strict completed-escrow count + verified bank
	// account (boolean only). Separate queries so a missing
	// bank_accounts table on an old DB cannot zero the stats above.
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM contracts
		WHERE freelancer_id=? AND status='completed'`, userID).Scan(&st.completedEscrows)
	var bankVerified int
	_ = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM bank_accounts
		WHERE user_id=? AND verified=1)`, userID).Scan(&bankVerified)
	st.bankVerified = bankVerified == 1
	// Escrow Graduate: computed from the onboarding game completion
	// stamp (separate query so a pre-game DB cannot zero other stats).
	var gameDone int
	_ = s.db.QueryRow(`SELECT escrow_game_completed_at<>'' FROM users WHERE id=?`, userID).Scan(&gameDone)
	st.escrowGameDone = gameDone == 1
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
	case "bank_verified":
		return st.bankVerified, nil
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
	case "first_escrow":
		return st.completedEscrows >= 1, prog(st.completedEscrows, 1, "escrow contracts completed")
	case "jobs_10":
		return st.completed >= 10, prog(st.completed, 10, "contracts completed")
	case "jobs_50":
		return st.completed >= 50, prog(st.completed, 50, "contracts completed")
	case "top_rated":
		return st.ratingCount >= 5 && st.ratingAvg >= 4.8,
			prog(st.ratingCount, 5, fmt.Sprintf("%.1f★ average · %d/5 reviews", st.ratingAvg, st.ratingCount))
	case "skill_tested":
		return st.skillTests >= 1, nil
	case "escrow_graduate":
		done := 0
		if st.escrowGameDone {
			done = 1
		}
		return st.escrowGameDone, prog(done, 1, "escrow game completed")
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
	case "referral_connector":
		return st.rewardedReferrals >= 1, prog(st.rewardedReferrals, 1, "rewarded referrals")
	case "referral_ambassador":
		return st.rewardedReferrals >= 10, prog(st.rewardedReferrals, 10, "rewarded referrals")
	case "referral_builder":
		return st.rewardedReferrals >= 25, prog(st.rewardedReferrals, 25, "rewarded referrals")
	case "referral_champion":
		return st.rewardedReferrals >= 50, prog(st.rewardedReferrals, 50, "rewarded referrals")
	}
	return false, nil
}

// --- custom badges (master-created; table + CRUD in master.go) ---

// customBadgeDefs reads master-created badge definitions. The table is
// created by migrateMaster; a missing table (badges migration run
// standalone in tests) simply means no custom badges yet.
func (s *Server) customBadgeDefs() []badgeDef {
	rows, err := s.db.Query(`SELECT key,name,icon,description,criteria,category,tier
		FROM custom_badges ORDER BY created_at,key`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []badgeDef{}
	for rows.Next() {
		var d badgeDef
		if rows.Scan(&d.Key, &d.Name, &d.Icon, &d.Description, &d.Criteria, &d.Category, &d.Tier) == nil {
			d.Manual, d.Custom = true, true
			out = append(out, d)
		}
	}
	return out
}

// allBadgeDefs is the built-in catalog plus custom badges.
func (s *Server) allBadgeDefs() []badgeDef {
	return append(append([]badgeDef{}, badgeCatalogDefs...), s.customBadgeDefs()...)
}

// badgeDefByKeyAny resolves built-in and custom keys.
func (s *Server) badgeDefByKeyAny(key string) (badgeDef, bool) {
	if d, ok := badgeDefByKey(key); ok {
		return d, true
	}
	var d badgeDef
	err := s.db.QueryRow(`SELECT key,name,icon,description,criteria,category,tier
		FROM custom_badges WHERE key=?`, key).
		Scan(&d.Key, &d.Name, &d.Icon, &d.Description, &d.Criteria, &d.Category, &d.Tier)
	if err != nil {
		return badgeDef{}, false
	}
	d.Manual, d.Custom = true, true
	return d, true
}

// --- engagement badges: Top Fan + Social Star ---
//
// Points: like 1, comment 2, share 3, counted from real rows only.
// Anti-gaming: self-interactions never count; demo/test/banned/
// deactivated accounts count neither as actor nor target; blocked
// pairs are excluded; moderation-hidden content is excluded; and
// points between one pair of users are capped per UTC day
// (capPerPairPerDay), so spamming one creator cannot farm the badge.
// Legacy likes without a timestamp form one capped "unknown" day
// bucket and count toward all-time only.
//
// Top Fan is per-relationship: a viewer is the Top Fan of a creator
// when they rank #1 among that creator's fans (ties share #1) with at
// least topFanMinPoints. Social Star tiers use engagement given +
// received over the last 7 days, 30 days, and all-time. Thresholds
// live in badge_settings and are tuned by the master only
// (GET/PUT /api/master/badge-settings in master.go).

const (
	engagementLikePoints    = 1
	engagementCommentPoints = 2
	engagementSharePoints   = 3
)

type badgeSettings struct {
	TopFanMinPoints         int `json:"topFanMinPoints"`
	CapPerPairPerDay        int `json:"capPerPairPerDay"`
	SocialStarWeeklyPoints  int `json:"socialStarWeeklyPoints"`
	SocialStarMonthlyPoints int `json:"socialStarMonthlyPoints"`
	SocialStarAllTimePoints int `json:"socialStarAllTimePoints"`
}

func defaultBadgeSettings() badgeSettings {
	return badgeSettings{
		TopFanMinPoints:         10,
		CapPerPairPerDay:        10,
		SocialStarWeeklyPoints:  25,
		SocialStarMonthlyPoints: 75,
		SocialStarAllTimePoints: 200,
	}
}

var badgeSettingKeys = map[string]func(*badgeSettings, int){
	"top_fan_min_points":         func(s *badgeSettings, v int) { s.TopFanMinPoints = v },
	"cap_per_pair_per_day":       func(s *badgeSettings, v int) { s.CapPerPairPerDay = v },
	"social_star_weekly_points":  func(s *badgeSettings, v int) { s.SocialStarWeeklyPoints = v },
	"social_star_monthly_points": func(s *badgeSettings, v int) { s.SocialStarMonthlyPoints = v },
	"social_star_alltime_points": func(s *badgeSettings, v int) { s.SocialStarAllTimePoints = v },
}

func (s *Server) loadBadgeSettings() badgeSettings {
	out := defaultBadgeSettings()
	rows, err := s.db.Query(`SELECT key,value FROM badge_settings`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if rows.Scan(&key, &value) != nil {
			continue
		}
		if set, ok := badgeSettingKeys[key]; ok {
			if v, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && v > 0 {
				set(&out, v)
			}
		}
	}
	return out
}

// validateBadgeSettings returns a problem string, or "" when valid.
func validateBadgeSettings(v badgeSettings) string {
	for _, f := range []struct {
		name string
		val  int
		max  int
	}{
		{"topFanMinPoints", v.TopFanMinPoints, 100000},
		{"capPerPairPerDay", v.CapPerPairPerDay, 1000},
		{"socialStarWeeklyPoints", v.SocialStarWeeklyPoints, 1000000},
		{"socialStarMonthlyPoints", v.SocialStarMonthlyPoints, 1000000},
		{"socialStarAllTimePoints", v.SocialStarAllTimePoints, 1000000},
	} {
		if f.val < 1 || f.val > f.max {
			return fmt.Sprintf("%s must be between 1 and %d", f.name, f.max)
		}
	}
	if v.SocialStarWeeklyPoints > v.SocialStarMonthlyPoints ||
		v.SocialStarMonthlyPoints > v.SocialStarAllTimePoints {
		return "social star thresholds must not decrease: weekly <= monthly <= all-time"
	}
	return ""
}

// validEngagementUser is the anti-gaming account filter for one side
// of an interaction (alias is a users table alias).
func validEngagementUser(alias string) string {
	return alias + `.is_banned=0 AND ` + alias + `.is_test=0 AND ` + alias + `.deactivated_at=''
		AND lower(` + alias + `.email) NOT LIKE '%@demo.kudicircle.local'
		AND lower(` + alias + `.username) NOT LIKE 'demo\_%' ESCAPE '\'`
}

type interactionPairDay struct {
	actor, target           int64
	day                     string // YYYY-MM-DD or "unknown" (legacy likes)
	rawPoints               int
	likes, comments, shares int
}

// fetchInteractionPairDays aggregates like/comment/share events into
// (actor, target, day) buckets. The three WHERE fragments filter each
// branch (likes l/posts p, comments c/posts p, shares s/original o);
// args are bound in branch order. Account validity, self-exclusion,
// block exclusion and moderation-hidden exclusion are always applied.
func (s *Server) fetchInteractionPairDays(likeWhere, commentWhere, shareWhere string, args []any) []interactionPairDay {
	// branch builds one event source: SELECT ... FROM ... JOIN users
	// au/tu WHERE validity + self/block exclusion + extra + caller filter.
	branch := func(selectCols, from, actorExpr, targetExpr, extra, filter string) string {
		q := `SELECT ` + selectCols + ` FROM ` + from + `
		JOIN users au ON au.id=` + actorExpr + `
		JOIN users tu ON tu.id=` + targetExpr + `
		WHERE ` + actorExpr + `<>` + targetExpr + `
		  AND ` + validEngagementUser("au") + `
		  AND ` + validEngagementUser("tu") + `
		  AND NOT EXISTS(SELECT 1 FROM user_blocks b
		    WHERE (b.blocker_id=au.id AND b.blocked_id=tu.id)
		       OR (b.blocker_id=tu.id AND b.blocked_id=au.id))`
		if extra != "" {
			q += ` AND (` + extra + `)`
		}
		return q + ` AND (` + filter + `)`
	}
	q := `SELECT actor_id,target_id,day,SUM(points),SUM(is_like),SUM(is_comment),SUM(is_share) FROM (` +
		branch(`l.user_id AS actor_id,p.author_id AS target_id,
			CASE WHEN l.created_at='' THEN 'unknown' ELSE date(l.created_at) END AS day,
			`+strconv.Itoa(engagementLikePoints)+` AS points,1 AS is_like,0 AS is_comment,0 AS is_share`,
			`likes l JOIN posts p ON p.id=l.post_id AND p.moderation_hidden=0`,
			"l.user_id", "p.author_id", "", likeWhere) + `
		UNION ALL ` +
		branch(`c.author_id,p.author_id,date(c.created_at),
			`+strconv.Itoa(engagementCommentPoints)+`,0,1,0`,
			`comments c JOIN posts p ON p.id=c.post_id AND p.moderation_hidden=0`,
			"c.author_id", "p.author_id", "c.moderation_hidden=0", commentWhere) + `
		UNION ALL ` +
		branch(`s.author_id,o.author_id,date(s.created_at),
			`+strconv.Itoa(engagementSharePoints)+`,0,0,1`,
			`posts s JOIN posts o ON o.id=s.shared_post_id`,
			"s.author_id", "o.author_id",
			"s.shared_post_id<>0 AND s.moderation_hidden=0 AND o.moderation_hidden=0", shareWhere) + `
	) GROUP BY actor_id,target_id,day`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []interactionPairDay{}
	for rows.Next() {
		var d interactionPairDay
		if rows.Scan(&d.actor, &d.target, &d.day, &d.rawPoints, &d.likes, &d.comments, &d.shares) == nil {
			out = append(out, d)
		}
	}
	return out
}

type pairTotals struct {
	actor, target           int64
	points                  int // capped per day
	likes, comments, shares int // raw counts (breakdown)
}

// capPairDays folds pair-day buckets into capped pair totals.
func capPairDays(days []interactionPairDay, capPerDay int) map[[2]int64]*pairTotals {
	out := map[[2]int64]*pairTotals{}
	for _, d := range days {
		key := [2]int64{d.actor, d.target}
		t, ok := out[key]
		if !ok {
			t = &pairTotals{actor: d.actor, target: d.target}
			out[key] = t
		}
		t.points += min(d.rawPoints, capPerDay)
		t.likes += d.likes
		t.comments += d.comments
		t.shares += d.shares
	}
	return out
}

type engagementWindow struct {
	Weekly  int `json:"weekly"`
	Monthly int `json:"monthly"`
	AllTime int `json:"allTime"`
}

type socialStarStatus struct {
	WeeklyPoints     int              `json:"weeklyPoints"`
	MonthlyPoints    int              `json:"monthlyPoints"`
	AllTimePoints    int              `json:"allTimePoints"`
	Given            engagementWindow `json:"given"`
	Received         engagementWindow `json:"received"`
	WeeklyThreshold  int              `json:"weeklyThreshold"`
	MonthlyThreshold int              `json:"monthlyThreshold"`
	AllTimeThreshold int              `json:"allTimeThreshold"`
	EarnedWeekly     bool             `json:"earnedWeekly"`
	EarnedMonthly    bool             `json:"earnedMonthly"`
	EarnedAllTime    bool             `json:"earnedAllTime"`
}

type topFanTarget struct {
	OwnerID       int64  `json:"ownerId"`
	OwnerName     string `json:"ownerName"`
	OwnerUsername string `json:"ownerUsername"`
	Points        int    `json:"points"`
	LeaderPoints  int    `json:"leaderPoints"`
	IsTopFan      bool   `json:"isTopFan"`
}

type engagementSummary struct {
	social        socialStarStatus
	topFanOf      []topFanTarget // creators this user is Top Fan of
	bestFanPoints int            // most points toward any one creator
}

// engagementSummaryFor computes Social Star windows and Top Fan
// relationships for one user from a single pair-day fetch (plus one
// leader fetch for creators the user could plausibly top).
func (s *Server) engagementSummaryFor(userID int64, settings badgeSettings) engagementSummary {
	days := s.fetchInteractionPairDays(
		"l.user_id=? OR p.author_id=?",
		"c.author_id=? OR p.author_id=?",
		"s.author_id=? OR o.author_id=?",
		[]any{userID, userID, userID, userID, userID, userID})
	now := time.Now().UTC()
	weekStart := now.AddDate(0, 0, -6).Format("2006-01-02")
	monthStart := now.AddDate(0, 0, -29).Format("2006-01-02")
	sum := engagementSummary{topFanOf: []topFanTarget{}}
	st := &sum.social
	st.WeeklyThreshold = settings.SocialStarWeeklyPoints
	st.MonthlyThreshold = settings.SocialStarMonthlyPoints
	st.AllTimeThreshold = settings.SocialStarAllTimePoints
	for _, d := range days {
		pts := min(d.rawPoints, settings.CapPerPairPerDay)
		given := d.actor == userID
		add := func(w *engagementWindow) {
			w.AllTime += pts
			if d.day != "unknown" && d.day >= monthStart {
				w.Monthly += pts
				if d.day >= weekStart {
					w.Weekly += pts
				}
			}
		}
		if given {
			add(&st.Given)
		} else {
			add(&st.Received)
		}
	}
	st.WeeklyPoints = st.Given.Weekly + st.Received.Weekly
	st.MonthlyPoints = st.Given.Monthly + st.Received.Monthly
	st.AllTimePoints = st.Given.AllTime + st.Received.AllTime
	st.EarnedWeekly = st.WeeklyPoints >= st.WeeklyThreshold
	st.EarnedMonthly = st.MonthlyPoints >= st.MonthlyThreshold
	st.EarnedAllTime = st.AllTimePoints >= st.AllTimeThreshold

	// Top Fan: my capped totals per creator, then each plausible
	// creator's leader total.
	mine := map[int64]int{}
	for key, t := range capPairDays(days, settings.CapPerPairPerDay) {
		if key[0] == userID {
			mine[key[1]] = t.points
			if t.points > sum.bestFanPoints {
				sum.bestFanPoints = t.points
			}
		}
	}
	candidates := []int64{}
	for target, pts := range mine {
		if pts >= settings.TopFanMinPoints {
			candidates = append(candidates, target)
		}
	}
	if len(candidates) == 0 {
		return sum
	}
	sort.Slice(candidates, func(i, j int) bool { return mine[candidates[i]] > mine[candidates[j]] })
	if len(candidates) > 50 {
		candidates = candidates[:50]
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(candidates)), ",")
	args := []any{}
	for range 3 {
		for _, id := range candidates {
			args = append(args, id)
		}
	}
	leaderDays := s.fetchInteractionPairDays(
		"p.author_id IN ("+placeholders+")",
		"p.author_id IN ("+placeholders+")",
		"o.author_id IN ("+placeholders+")", args)
	leader := map[int64]int{}
	for _, t := range capPairDays(leaderDays, settings.CapPerPairPerDay) {
		if t.points > leader[t.target] {
			leader[t.target] = t.points
		}
	}
	for _, target := range candidates {
		if mine[target] < leader[target] {
			continue
		}
		entry := topFanTarget{OwnerID: target, Points: mine[target], LeaderPoints: leader[target], IsTopFan: true}
		_ = s.db.QueryRow(`SELECT name,username FROM users WHERE id=?`, target).
			Scan(&entry.OwnerName, &entry.OwnerUsername)
		sum.topFanOf = append(sum.topFanOf, entry)
	}
	return sum
}

// fanRanking returns a creator's fans by capped points, best first.
func (s *Server) fanRanking(ownerID int64, settings badgeSettings) []*pairTotals {
	days := s.fetchInteractionPairDays("p.author_id=?", "p.author_id=?", "o.author_id=?",
		[]any{ownerID, ownerID, ownerID})
	fans := []*pairTotals{}
	for _, t := range capPairDays(days, settings.CapPerPairPerDay) {
		fans = append(fans, t)
	}
	sort.Slice(fans, func(i, j int) bool {
		if fans[i].points != fans[j].points {
			return fans[i].points > fans[j].points
		}
		return fans[i].actor < fans[j].actor
	})
	return fans
}

type topFanEntry struct {
	UserID    int64  `json:"userId"`
	Name      string `json:"name"`
	Username  string `json:"username"`
	AvatarURL string `json:"avatarUrl"`
	Points    int    `json:"points"`
	Likes     int    `json:"likes"`
	Comments  int    `json:"comments"`
	Shares    int    `json:"shares"`
	IsTopFan  bool   `json:"isTopFan"`
}

// topFansOf lists a creator's top fans (profile gallery chips).
func (s *Server) topFansOf(ownerID int64, limit int, settings badgeSettings) []topFanEntry {
	fans := s.fanRanking(ownerID, settings)
	if len(fans) > limit {
		fans = fans[:limit]
	}
	leader := 0
	if len(fans) > 0 {
		leader = fans[0].points
	}
	out := []topFanEntry{}
	for _, f := range fans {
		e := topFanEntry{UserID: f.actor, Points: f.points, Likes: f.likes,
			Comments: f.comments, Shares: f.shares,
			IsTopFan: f.points >= settings.TopFanMinPoints && f.points == leader}
		_ = s.db.QueryRow(`SELECT name,username,avatar_url FROM users WHERE id=?`, f.actor).
			Scan(&e.Name, &e.Username, &e.AvatarURL)
		out = append(out, e)
	}
	return out
}

type topFanStatus struct {
	ViewerID     int64 `json:"viewerId"`
	OwnerID      int64 `json:"ownerId"`
	IsTopFan     bool  `json:"isTopFan"`
	Rank         int   `json:"rank"` // 0 = no interactions yet
	Points       int   `json:"points"`
	LeaderPoints int   `json:"leaderPoints"`
	MinPoints    int   `json:"minPoints"`
	Likes        int   `json:"likes"`
	Comments     int   `json:"comments"`
	Shares       int   `json:"shares"`
}

// topFanStatusFor is the viewer→creator relationship badge state.
func (s *Server) topFanStatusFor(viewerID, ownerID int64, settings badgeSettings) topFanStatus {
	st := topFanStatus{ViewerID: viewerID, OwnerID: ownerID, MinPoints: settings.TopFanMinPoints}
	if viewerID == ownerID {
		return st
	}
	fans := s.fanRanking(ownerID, settings)
	for _, f := range fans {
		if f.points > st.LeaderPoints {
			st.LeaderPoints = f.points
		}
		if f.actor == viewerID {
			st.Points, st.Likes, st.Comments, st.Shares = f.points, f.likes, f.comments, f.shares
		}
	}
	if st.Points > 0 {
		st.Rank = 1
		for _, f := range fans {
			if f.points > st.Points {
				st.Rank++
			}
		}
	}
	st.IsTopFan = st.Points >= settings.TopFanMinPoints && st.Points == st.LeaderPoints && st.Points > 0
	return st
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
	settings := s.loadBadgeSettings()
	engagement := s.engagementSummaryFor(userID, settings)
	out := []badgeOut{}
	for _, def := range s.allBadgeDefs() {
		earned, _ := autoBadge(def.Key, st)
		row, hasStored := stored[def.Key]
		if def.Manual {
			earned = hasStored
		}
		if hasStored && row.Source == "system" && def.Category == "admin" {
			// System-granted admin-tier honours (founder seed) show on
			// the profile even before tenure/action criteria are met.
			earned = true
		}
		if def.Key == "founder" {
			earned = earned && hasStored // seeded row + username must agree
		}
		note := ""
		switch def.Key {
		case "top_fan":
			earned = len(engagement.topFanOf) > 0
			if earned {
				note = "Top fan of @" + engagement.topFanOf[0].OwnerUsername
				if len(engagement.topFanOf) > 1 {
					note += fmt.Sprintf(" +%d more", len(engagement.topFanOf)-1)
				}
			}
		case "social_star_weekly":
			earned = engagement.social.EarnedWeekly
			note = fmt.Sprintf("%d engagement points in 7 days", engagement.social.WeeklyPoints)
		case "social_star_monthly":
			earned = engagement.social.EarnedMonthly
			note = fmt.Sprintf("%d engagement points in 30 days", engagement.social.MonthlyPoints)
		case "social_star":
			earned = engagement.social.EarnedAllTime
			note = fmt.Sprintf("%d engagement points all-time", engagement.social.AllTimePoints)
		}
		if !earned {
			continue
		}
		b := badgeOut{badgeDef: def, Earned: true, Source: "auto", Note: note}
		if hasStored && (def.Manual || row.Source == "system") {
			b.Source, b.Note, b.AwardedAt = row.Source, row.Note, row.AwardedAt
		}
		out = append(out, b)
	}
	// Chip priority: founder/admin first, then engagement + custom
	// honours, so batch chips (capped at 4) show the distinctive ones.
	priority := func(b badgeOut) int {
		switch b.Key {
		case "founder":
			return 0
		case "admin":
			return 1
		case "guardian":
			return 2
		case "veteran_admin":
			return 3
		case "top_fan":
			return 4
		case "social_star":
			return 5
		case "social_star_monthly":
			return 6
		case "social_star_weekly":
			return 7
		}
		if b.Custom {
			return 8
		}
		return 9
	}
	sort.SliceStable(out, func(i, j int) bool { return priority(out[i]) < priority(out[j]) })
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
	settings := s.loadBadgeSettings()
	engagement := s.engagementSummaryFor(user.ID, settings)
	defs := s.allBadgeDefs()
	catalog := make([]badgeOut, 0, len(defs))
	for _, def := range defs {
		b := badgeOut{badgeDef: def, Holders: holders[def.Key]}
		// Engagement criteria/progress reflect the master's current
		// thresholds, not the code defaults.
		switch def.Key {
		case "top_fan":
			b.Criteria = fmt.Sprintf("Be a creator's #1 fan with at least %d interaction points (like %d · comment %d · share %d, capped at %d points/day per person)",
				settings.TopFanMinPoints, engagementLikePoints, engagementCommentPoints, engagementSharePoints, settings.CapPerPairPerDay)
			b.Progress = &badgeProgress{Current: min(engagement.bestFanPoints, settings.TopFanMinPoints),
				Target: settings.TopFanMinPoints, Label: "points toward your top creator"}
		case "social_star_weekly":
			b.Criteria = fmt.Sprintf("Earn %d engagement points (given + received) in 7 days", settings.SocialStarWeeklyPoints)
			b.Progress = &badgeProgress{Current: min(engagement.social.WeeklyPoints, settings.SocialStarWeeklyPoints),
				Target: settings.SocialStarWeeklyPoints, Label: "engagement points in 7 days"}
		case "social_star_monthly":
			b.Criteria = fmt.Sprintf("Earn %d engagement points (given + received) in 30 days", settings.SocialStarMonthlyPoints)
			b.Progress = &badgeProgress{Current: min(engagement.social.MonthlyPoints, settings.SocialStarMonthlyPoints),
				Target: settings.SocialStarMonthlyPoints, Label: "engagement points in 30 days"}
		case "social_star":
			b.Criteria = fmt.Sprintf("Earn %d engagement points (given + received) all-time", settings.SocialStarAllTimePoints)
			b.Progress = &badgeProgress{Current: min(engagement.social.AllTimePoints, settings.SocialStarAllTimePoints),
				Target: settings.SocialStarAllTimePoints, Label: "engagement points all-time"}
		}
		if got, ok := mine[def.Key]; ok {
			b.Earned, b.Source, b.Note, b.AwardedAt = true, got.Source, got.Note, got.AwardedAt
			if b.Progress != nil {
				b.Progress.Current = b.Progress.Target
			}
		} else if !def.Manual && b.Progress == nil {
			_, b.Progress = autoBadge(def.Key, st)
		}
		catalog = append(catalog, b)
	}
	writeJSON(w, 200, map[string]any{
		"catalog": catalog, "mine": s.badgesForUser(user.ID),
		"socialStar": engagement.social, "topFanOf": engagement.topFanOf,
	})
}

func (s *Server) userBadges(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var username string
	if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, id).Scan(&username); err != nil {
		fail(w, 404, "user not found")
		return
	}
	settings := s.loadBadgeSettings()
	resp := map[string]any{
		"userId": id, "username": username, "badges": s.badgesForUser(id),
		"socialStar": s.engagementSummaryFor(id, settings).social,
		"topFans":    s.topFansOf(id, 3, settings),
	}
	if user.ID != id {
		// Per-relationship badge: is the viewer this creator's Top Fan?
		resp["topFan"] = s.topFanStatusFor(user.ID, id, settings)
	}
	writeJSON(w, 200, resp)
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
	def, ok := s.badgeDefByKeyAny(strings.TrimSpace(in.Key))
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
	def, ok := s.badgeDefByKeyAny(key)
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
