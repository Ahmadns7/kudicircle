package app

// Batch B (features 21-40): profiles & discovery.
// 21 completeness, 22 availability, 23 languages, 24 timezone/local time,
// 25 response-time stats, 26 repeat-client rate, 27 skill endorsements,
// 28 recommendations, 29 featured portfolio pins, 30 profile view counts,
// 31 who-viewed-me, 32 people you may know, 33 trending skills,
// 34 category browse tree, 35 unified faceted search, 36 recent searches,
// 37 autocomplete, 38 compare freelancers, 39 saved collections,
// 40 shareable profile card.
//
// Notes for the coordinator:
//   - Call s.migrateDiscovery() AFTER migrateFreelance()+migrateMarket()
//     (it references users/portfolio_items and adds/uses the
//     languages_json/timezone columns on freelancer_profiles), and
//     s.registerDiscoveryRoutes(mux) alongside the other register* calls.
//   - services/jobs have no category column, so "category" is derived from
//     skills: a category matches an exact skill or a parent group
//     (Design/Development/Writing/Marketing/Business/Other, see
//     discCategoryParents). The browse tree and search facets use that.
//   - All tables are discovery_-prefixed and additive; no existing table
//     is altered except idempotent addColumn calls that mirror market.go.
//   - Block enforcement (Batch A) is intentionally not depended on here.

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // embedded zoneinfo so LoadLocation works anywhere
)

// --- migrations (additive only) ---

func (s *Server) migrateDiscovery() error {
	// Mirror market.go so discovery works even if wired before it.
	s.addColumn("freelancer_profiles", "languages_json", "TEXT NOT NULL DEFAULT '[]'")
	s.addColumn("freelancer_profiles", "timezone", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS discovery_profile_extras(
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  availability TEXT NOT NULL DEFAULT '',
  next_available TEXT NOT NULL DEFAULT '',
  languages_json TEXT NOT NULL DEFAULT '[]',
  timezone TEXT NOT NULL DEFAULT '',
  view_privacy TEXT NOT NULL DEFAULT 'visible',
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  CHECK(view_privacy IN ('visible','anonymous'))
);
CREATE TABLE IF NOT EXISTS discovery_skill_endorsements(
  endorser_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  skill TEXT NOT NULL,
  skill_norm TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(endorser_id,user_id,skill_norm),
  CHECK(endorser_id <> user_id)
);
CREATE INDEX IF NOT EXISTS idx_disc_endorse_user ON discovery_skill_endorsements(user_id,skill_norm);
CREATE TABLE IF NOT EXISTS discovery_recommendations(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  subject_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'visible',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(author_id,subject_id),
  CHECK(author_id <> subject_id),
  CHECK(status IN ('requested','visible','hidden'))
);
CREATE INDEX IF NOT EXISTS idx_disc_rec_subject ON discovery_recommendations(subject_id,status,id);
CREATE INDEX IF NOT EXISTS idx_disc_rec_author ON discovery_recommendations(author_id,status,id);
CREATE TABLE IF NOT EXISTS discovery_portfolio_pins(
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  portfolio_item_id INTEGER NOT NULL REFERENCES portfolio_items(id) ON DELETE CASCADE,
  sort INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id,portfolio_item_id)
);
CREATE TABLE IF NOT EXISTS discovery_profile_views(
  viewer_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  profile_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  view_date TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(viewer_id,profile_id,view_date),
  CHECK(viewer_id <> profile_id)
);
CREATE INDEX IF NOT EXISTS idx_disc_views_profile ON discovery_profile_views(profile_id,view_date);
CREATE TABLE IF NOT EXISTS discovery_recent_searches(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  query TEXT NOT NULL,
  query_norm TEXT NOT NULL,
  category TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT 'all',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(user_id,query_norm,category,kind)
);
CREATE INDEX IF NOT EXISTS idx_disc_recent_user ON discovery_recent_searches(user_id,id);
CREATE TABLE IF NOT EXISTS discovery_collections(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  name_norm TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(owner_id,name_norm)
);
CREATE TABLE IF NOT EXISTS discovery_collection_items(
  collection_id INTEGER NOT NULL REFERENCES discovery_collections(id) ON DELETE CASCADE,
  item_type TEXT NOT NULL,
  item_id INTEGER NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(collection_id,item_type,item_id),
  CHECK(item_type IN ('user','service','job'))
);
`)
	return err
}

func (s *Server) registerDiscoveryRoutes(mux *http.ServeMux) {
	// 21-24 profile completeness + extras (availability/languages/timezone)
	mux.HandleFunc("GET /api/discovery/me/completeness", s.requireAuth(s.discMyCompleteness))
	mux.HandleFunc("GET /api/discovery/users/{id}/completeness", s.requireAuth(s.discUserCompleteness))
	mux.HandleFunc("GET /api/discovery/me/profile-extras", s.requireAuth(s.discMyExtras))
	mux.HandleFunc("PUT /api/discovery/me/profile-extras", s.requireAuth(s.discPutExtras))
	mux.HandleFunc("GET /api/discovery/users/{id}/profile-extras", s.requireAuth(s.discUserExtras))
	// 25-26 stats
	mux.HandleFunc("GET /api/discovery/users/{id}/response-stats", s.requireAuth(s.discResponseStatsHandler))
	mux.HandleFunc("GET /api/discovery/users/{id}/repeat-clients", s.requireAuth(s.discRepeatClients))
	// 27 endorsements
	mux.HandleFunc("GET /api/discovery/users/{id}/endorsements", s.requireAuth(s.discListEndorsements))
	mux.HandleFunc("POST /api/discovery/users/{id}/endorsements", s.requireAuth(s.discEndorse))
	mux.HandleFunc("DELETE /api/discovery/users/{id}/endorsements", s.requireAuth(s.discUnendorse))
	// 28 recommendations
	mux.HandleFunc("GET /api/discovery/users/{id}/recommendations", s.requireAuth(s.discListRecommendations))
	mux.HandleFunc("POST /api/discovery/users/{id}/recommendations", s.requireAuth(s.discWriteRecommendation))
	mux.HandleFunc("POST /api/discovery/recommendations/request", s.requireAuth(s.discRequestRecommendation))
	mux.HandleFunc("GET /api/discovery/me/recommendations", s.requireAuth(s.discMyRecommendations))
	mux.HandleFunc("PATCH /api/discovery/recommendations/{id}", s.requireAuth(s.discPatchRecommendation))
	// 29 portfolio pins
	mux.HandleFunc("GET /api/discovery/users/{id}/portfolio-pins", s.requireAuth(s.discPortfolioPins))
	mux.HandleFunc("PUT /api/discovery/me/portfolio-pins", s.requireAuth(s.discPutPortfolioPins))
	// 30-31 views
	mux.HandleFunc("POST /api/discovery/users/{id}/view", s.requireAuth(s.discRecordView))
	mux.HandleFunc("GET /api/discovery/users/{id}/views", s.requireAuth(s.discViewCounts))
	mux.HandleFunc("GET /api/discovery/me/viewers", s.requireAuth(s.discMyViewers))
	// 32-34 discovery lists
	mux.HandleFunc("GET /api/discovery/people-you-may-know", s.requireAuth(s.discPeopleYouMayKnow))
	mux.HandleFunc("GET /api/discovery/trending-skills", s.requireAuth(s.discTrendingSkills))
	mux.HandleFunc("GET /api/discovery/categories", s.requireAuth(s.discCategories))
	// 35-37 search
	mux.HandleFunc("GET /api/discovery/search", s.requireAuth(s.discSearch))
	mux.HandleFunc("GET /api/discovery/suggest", s.requireAuth(s.discSuggest))
	mux.HandleFunc("GET /api/discovery/me/recent-searches", s.requireAuth(s.discRecentSearches))
	mux.HandleFunc("POST /api/discovery/me/recent-searches", s.requireAuth(s.discAddRecentSearch))
	mux.HandleFunc("DELETE /api/discovery/me/recent-searches", s.requireAuth(s.discClearRecentSearches))
	mux.HandleFunc("DELETE /api/discovery/me/recent-searches/{id}", s.requireAuth(s.discDeleteRecentSearch))
	// 38 compare, 40 share card
	mux.HandleFunc("GET /api/discovery/compare", s.requireAuth(s.discCompare))
	mux.HandleFunc("GET /api/discovery/users/{id}/share-card", s.requireAuth(s.discShareCard))
	// 39 collections
	mux.HandleFunc("GET /api/discovery/me/collections", s.requireAuth(s.discListCollections))
	mux.HandleFunc("POST /api/discovery/me/collections", s.requireAuth(s.discCreateCollection))
	mux.HandleFunc("DELETE /api/discovery/me/collections/{id}", s.requireAuth(s.discDeleteCollection))
	mux.HandleFunc("POST /api/discovery/me/collections/{id}/items", s.requireAuth(s.discAddCollectionItem))
	mux.HandleFunc("DELETE /api/discovery/me/collections/{id}/items", s.requireAuth(s.discRemoveCollectionItem))
}

// --- shared helpers ---

func discLike(q string) string {
	return "%" + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(q, `\`, `\\`), "%", `\%`), "_", `\_`) + "%"
}

func discNorm(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// discVisibleTo is the discovery privacy gate, mirroring profile.go
// (non-public privacy_visibility is friends-only, blocks hide both
// ways, banned/deactivated 404) plus the discoverable opt-out from
// userpicker.go. Self and accepted friends always pass the
// visibility/discoverable checks; blocks and banned/deactivated
// hide the account from everyone else.
func (s *Server) discVisibleTo(viewer *User, targetID int64) bool {
	if viewer.ID == targetID {
		return true
	}
	var banned, discoverable int
	var deactivatedAt, visibility string
	if err := s.db.QueryRow(`SELECT is_banned,deactivated_at,privacy_visibility,privacy_discoverable
		FROM users WHERE id=?`, targetID).
		Scan(&banned, &deactivatedAt, &visibility, &discoverable); err != nil {
		return false
	}
	if banned == 1 || deactivatedAt != "" {
		return false
	}
	if s.eitherBlocked(viewer.ID, targetID) {
		return false
	}
	if s.friendStatus(viewer.ID, targetID) == "accepted" {
		return true
	}
	return visibility == "public" && discoverable == 1
}

// discTargetUser resolves a path user id through discVisibleTo;
// anyone the viewer may not see is a plain 404.
func (s *Server) discTargetUser(w http.ResponseWriter, r *http.Request, viewer *User) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || !s.discVisibleTo(viewer, id) {
		fail(w, 404, "user not found")
		return 0, false
	}
	return id, true
}

func (s *Server) discUserExists(id int64) bool {
	var banned int
	var deactivatedAt string
	return s.db.QueryRow(`SELECT is_banned,deactivated_at FROM users WHERE id=?`, id).
		Scan(&banned, &deactivatedAt) == nil && banned == 0 && deactivatedAt == ""
}

// discOwnerVisibleClause is the SQL form of discVisibleTo for a
// joined users row aliased u, with the viewer id bound five times:
// not deactivated, not blocked either way, and (public+discoverable
// or self or accepted friend).
const discOwnerVisibleClause = ` AND u.deactivated_at=''
	AND NOT EXISTS(SELECT 1 FROM user_blocks b
		WHERE (b.blocker_id=? AND b.blocked_id=u.id) OR (b.blocker_id=u.id AND b.blocked_id=?))
	AND ((u.privacy_discoverable=1 AND u.privacy_visibility='public') OR u.id=?
		OR EXISTS(SELECT 1 FROM friendships f WHERE f.status='accepted'
			AND ((f.requester_id=? AND f.addressee_id=u.id)
				OR (f.requester_id=u.id AND f.addressee_id=?))))`

func discParseTime(raw string) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, raw, time.UTC); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func discRound2(v float64) float64 { return math.Round(v*100) / 100 }

// --- 22/23/24 profile extras: availability, languages, timezone ---

type discExtras struct {
	UserID        int64    `json:"userId"`
	Availability  string   `json:"availability"` // available|busy|unavailable|away|''
	NextAvailable string   `json:"nextAvailable"`
	Languages     []string `json:"languages"`
	Timezone      string   `json:"timezone"`
	LocalTime     string   `json:"localTime,omitempty"` // RFC3339 in Timezone, server-computed
	UTCOffset     string   `json:"utcOffset,omitempty"`
	ViewPrivacy   string   `json:"viewPrivacy,omitempty"` // own setting only; omitted for others
}

func (s *Server) discLoadExtras(userID int64, includePrivacy bool) discExtras {
	ex := discExtras{UserID: userID, Languages: []string{}}
	var langs string
	err := s.db.QueryRow(`SELECT availability,next_available,languages_json,timezone,view_privacy
		FROM discovery_profile_extras WHERE user_id=?`, userID).
		Scan(&ex.Availability, &ex.NextAvailable, &langs, &ex.Timezone, &ex.ViewPrivacy)
	if err == nil {
		ex.Languages = parseSkills(langs)
	}
	// Fall back to the freelancer profile columns (market.go) for any
	// field discovery has not stored yet.
	var fpAvail, fpLangs, fpTZ string
	if s.db.QueryRow(`SELECT availability,languages_json,timezone FROM freelancer_profiles WHERE user_id=?`,
		userID).Scan(&fpAvail, &fpLangs, &fpTZ) == nil {
		if ex.Availability == "" {
			ex.Availability = fpAvail
		}
		if len(ex.Languages) == 0 {
			ex.Languages = parseSkills(fpLangs)
		}
		if ex.Timezone == "" {
			ex.Timezone = fpTZ
		}
	}
	if ex.Languages == nil {
		ex.Languages = []string{}
	}
	if !includePrivacy {
		ex.ViewPrivacy = ""
	} else if ex.ViewPrivacy == "" {
		ex.ViewPrivacy = "visible"
	}
	if ex.Timezone != "" {
		if loc, err := time.LoadLocation(ex.Timezone); err == nil {
			now := time.Now().In(loc)
			ex.LocalTime = now.Format(time.RFC3339)
			ex.UTCOffset = now.Format("-07:00")
		}
	}
	return ex
}

func (s *Server) discMyExtras(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, s.discLoadExtras(user.ID, true))
}

func (s *Server) discUserExtras(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	writeJSON(w, 200, s.discLoadExtras(id, id == user.ID))
}

func (s *Server) discPutExtras(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Availability  *string   `json:"availability"`
		NextAvailable *string   `json:"nextAvailable"`
		Languages     *[]string `json:"languages"`
		Timezone      *string   `json:"timezone"`
		ViewPrivacy   *string   `json:"viewPrivacy"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	cur := s.discLoadExtras(user.ID, true)
	if in.Availability != nil {
		v := discNorm(*in.Availability)
		if v != "" && v != "available" && v != "busy" && v != "unavailable" && v != "away" {
			fail(w, 400, "availability must be available, busy, unavailable, or away")
			return
		}
		cur.Availability = v
	}
	if in.NextAvailable != nil {
		v := strings.TrimSpace(*in.NextAvailable)
		if v != "" {
			t, ok := discParseTime(v)
			if !ok {
				fail(w, 400, "nextAvailable must be a date (YYYY-MM-DD)")
				return
			}
			today := time.Now().UTC().Truncate(24 * time.Hour)
			if t.Before(today.Add(-24*time.Hour)) || t.After(today.AddDate(1, 0, 0)) {
				fail(w, 400, "nextAvailable must be within the next year")
				return
			}
			v = t.Format("2006-01-02")
		}
		cur.NextAvailable = v
	}
	if in.Languages != nil {
		langs, ok := cleanSkills(*in.Languages, 10) // same dedupe/length rules as skills
		if !ok {
			fail(w, 400, "up to 10 languages, each 30 characters or fewer")
			return
		}
		for _, l := range langs {
			if len([]rune(l)) < 2 {
				fail(w, 400, "language names must be at least 2 characters")
				return
			}
		}
		cur.Languages = langs
	}
	if in.Timezone != nil {
		v := strings.TrimSpace(*in.Timezone)
		if v != "" {
			if len(v) > 60 {
				fail(w, 400, "invalid timezone")
				return
			}
			if _, err := time.LoadLocation(v); err != nil {
				fail(w, 400, "timezone must be an IANA name like Africa/Lagos")
				return
			}
		}
		cur.Timezone = v
	}
	if in.ViewPrivacy != nil {
		v := discNorm(*in.ViewPrivacy)
		if v != "visible" && v != "anonymous" {
			fail(w, 400, "viewPrivacy must be visible or anonymous")
			return
		}
		cur.ViewPrivacy = v
	}
	if _, err := s.db.Exec(`INSERT INTO discovery_profile_extras
		(user_id,availability,next_available,languages_json,timezone,view_privacy,updated_at)
		VALUES(?,?,?,?,?,?,datetime('now'))
		ON CONFLICT(user_id) DO UPDATE SET availability=excluded.availability,
		 next_available=excluded.next_available,languages_json=excluded.languages_json,
		 timezone=excluded.timezone,view_privacy=excluded.view_privacy,updated_at=datetime('now')`,
		user.ID, cur.Availability, cur.NextAvailable, skillsJSON(cur.Languages),
		cur.Timezone, cur.ViewPrivacy); err != nil {
		fail(w, 500, "could not save profile details")
		return
	}
	// Keep the freelancer profile columns in sync when a profile exists.
	fpAvail := cur.Availability
	if fpAvail == "away" {
		fpAvail = "busy"
	}
	if fpAvail != "" {
		_, _ = s.db.Exec(`UPDATE freelancer_profiles SET availability=?,languages_json=?,timezone=?,
			updated_at=datetime('now') WHERE user_id=?`,
			fpAvail, skillsJSON(cur.Languages), cur.Timezone, user.ID)
	} else {
		_, _ = s.db.Exec(`UPDATE freelancer_profiles SET languages_json=?,timezone=?,
			updated_at=datetime('now') WHERE user_id=?`,
			skillsJSON(cur.Languages), cur.Timezone, user.ID)
	}
	writeJSON(w, 200, s.discLoadExtras(user.ID, true))
}

// --- 21 profile completeness ---

type discCheckItem struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Done   bool   `json:"done"`
	Points int    `json:"points"`
	Earned int    `json:"earned"`
	Hint   string `json:"hint"`
}

func (s *Server) discCompleteness(userID int64) map[string]any {
	var avatar, bio, location, status, username string
	var verified int
	_ = s.db.QueryRow(`SELECT avatar_url,bio,location,status,username,email_verified FROM users WHERE id=?`,
		userID).Scan(&avatar, &bio, &location, &status, &username, &verified)
	var headline, about, skillsRaw string
	hasProfile := s.db.QueryRow(`SELECT headline,about,skills_json FROM freelancer_profiles WHERE user_id=?`,
		userID).Scan(&headline, &about, &skillsRaw) == nil
	skills := parseSkills(skillsRaw)
	var portfolioCount, serviceCount int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM portfolio_items WHERE user_id=?`, userID).Scan(&portfolioCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM services WHERE freelancer_id=? AND status='active'`, userID).Scan(&serviceCount)
	ex := s.discLoadExtras(userID, false)

	items := []discCheckItem{}
	add := func(key, label string, done bool, points int, hint string) {
		earned := 0
		if done {
			earned = points
		}
		items = append(items, discCheckItem{key, label, done, points, earned, hint})
	}
	add("avatar", "Profile photo", avatar != "", 10, "Add a profile photo")
	add("bio", "Bio", strings.TrimSpace(bio) != "", 10, "Write a short bio")
	add("location", "Location", strings.TrimSpace(location) != "", 5, "Add your location")
	add("status", "Status line", strings.TrimSpace(status) != "", 5, "Add a status line")
	add("username", "Username", username != "", 5, "Choose a username")
	add("emailVerified", "Email verified", verified == 1, 5, "Verify your email")
	add("headline", "Freelancer headline", hasProfile && strings.TrimSpace(headline) != "", 10, "Create a freelancer profile with a headline")
	add("about", "About section", hasProfile && len(strings.TrimSpace(about)) >= 40, 10, "Write at least 40 characters about your work")
	// Skills: partial credit for 1-2, full for 3+.
	skillItem := discCheckItem{Key: "skills", Label: "At least 3 skills", Points: 10, Hint: "List at least 3 skills"}
	if len(skills) >= 3 {
		skillItem.Done, skillItem.Earned = true, 10
	} else if len(skills) > 0 {
		skillItem.Earned = 5
	}
	items = append(items, skillItem)
	add("portfolio", "Portfolio item", portfolioCount > 0, 10, "Add a portfolio item")
	add("service", "Active service", serviceCount > 0, 5, "Publish a service")
	add("languages", "Languages", len(ex.Languages) > 0, 5, "Add languages you speak")
	add("timezone", "Timezone", ex.Timezone != "", 5, "Set your timezone")
	add("availability", "Availability", ex.Availability != "", 5, "Set your availability")

	score := 0
	for _, it := range items {
		score += it.Earned
	}
	return map[string]any{"userId": userID, "score": score, "maxScore": 100, "items": items}
}

func (s *Server) discMyCompleteness(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, s.discCompleteness(user.ID))
}

func (s *Server) discUserCompleteness(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	writeJSON(w, 200, s.discCompleteness(id))
}

// --- 25 response-time stats (from messages) ---

type discResponseStats struct {
	UserID               int64   `json:"userId"`
	Conversations        int     `json:"conversations"` // threads where someone wrote first/to them
	RepliedConversations int     `json:"repliedConversations"`
	ResponseRate         float64 `json:"responseRate"` // 0-100
	Responses            int     `json:"responses"`
	MedianMinutes        float64 `json:"medianMinutes"`
	AverageMinutes       float64 `json:"averageMinutes"`
	WithinHourRate       float64 `json:"withinHourRate"`
	WithinDayRate        float64 `json:"withinDayRate"`
	Label                string  `json:"label"`
}

// A "response" is the user's first message after one or more consecutive
// incoming messages in a thread; its delay is measured from the first
// unanswered incoming message.
func (s *Server) discComputeResponseStats(userID int64) discResponseStats {
	st := discResponseStats{UserID: userID, Label: "Not enough data yet"}
	rows, err := s.db.Query(`SELECT from_id,to_id,created_at FROM messages
		WHERE (from_id=? OR to_id=?) AND moderation_hidden=0 ORDER BY id DESC LIMIT 10000`, userID, userID)
	if err != nil {
		return st
	}
	defer rows.Close()
	type msg struct {
		from int64
		at   time.Time
	}
	threads := map[int64][]msg{}
	order := []int64{}
	for rows.Next() {
		var from, to int64
		var created string
		if rows.Scan(&from, &to, &created) != nil {
			continue
		}
		at, ok := discParseTime(created)
		if !ok {
			continue
		}
		other := from
		if from == userID {
			other = to
		}
		if _, seen := threads[other]; !seen {
			order = append(order, other)
		}
		threads[other] = append(threads[other], msg{from, at})
	}
	var delays []float64 // minutes
	for _, other := range order {
		msgs := threads[other]
		// rows came newest-first; reverse to chronological
		for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
			msgs[i], msgs[j] = msgs[j], msgs[i]
		}
		var pendingSince *time.Time
		hadIncoming, replied := false, false
		for _, m := range msgs {
			if m.from != userID {
				hadIncoming = true
				if pendingSince == nil {
					t := m.at
					pendingSince = &t
				}
			} else if pendingSince != nil {
				d := m.at.Sub(*pendingSince).Minutes()
				if d >= 0 {
					delays = append(delays, d)
					replied = true
				}
				pendingSince = nil
			}
		}
		if hadIncoming {
			st.Conversations++
			if replied {
				st.RepliedConversations++
			}
		}
	}
	st.Responses = len(delays)
	if st.Conversations > 0 {
		st.ResponseRate = discRound2(float64(st.RepliedConversations) / float64(st.Conversations) * 100)
	}
	if len(delays) > 0 {
		sort.Float64s(delays)
		sum, withinHour, withinDay := 0.0, 0, 0
		for _, d := range delays {
			sum += d
			if d <= 60 {
				withinHour++
			}
			if d <= 24*60 {
				withinDay++
			}
		}
		mid := len(delays) / 2
		median := delays[mid]
		if len(delays)%2 == 0 {
			median = (delays[mid-1] + delays[mid]) / 2
		}
		st.MedianMinutes = discRound2(median)
		st.AverageMinutes = discRound2(sum / float64(len(delays)))
		st.WithinHourRate = discRound2(float64(withinHour) / float64(len(delays)) * 100)
		st.WithinDayRate = discRound2(float64(withinDay) / float64(len(delays)) * 100)
		switch {
		case median <= 60:
			st.Label = "Usually responds within an hour"
		case median <= 24*60:
			st.Label = "Usually responds within a day"
		case median <= 7*24*60:
			st.Label = "Usually responds within a few days"
		default:
			st.Label = "Slow to respond"
		}
	}
	return st
}

func (s *Server) discResponseStatsHandler(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	writeJSON(w, 200, s.discComputeResponseStats(id))
}

// --- 26 repeat-client rate (from contracts) ---

func (s *Server) discRepeatRate(userID int64) map[string]any {
	var totalClients, repeatClients, completed int
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT client_id), COUNT(*) FROM contracts
		WHERE freelancer_id=? AND status IN ('completed','resolved')`, userID).
		Scan(&totalClients, &completed)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM (SELECT client_id FROM contracts
		WHERE freelancer_id=? AND status IN ('completed','resolved')
		GROUP BY client_id HAVING COUNT(*)>1)`, userID).Scan(&repeatClients)
	rate := 0.0
	if totalClients > 0 {
		rate = discRound2(float64(repeatClients) / float64(totalClients) * 100)
	}
	// Mirror image for clients: how often they rehire the same freelancer.
	var totalFreelancers, repeatFreelancers int
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT freelancer_id) FROM contracts
		WHERE client_id=? AND status IN ('completed','resolved')`, userID).Scan(&totalFreelancers)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM (SELECT freelancer_id FROM contracts
		WHERE client_id=? AND status IN ('completed','resolved')
		GROUP BY freelancer_id HAVING COUNT(*)>1)`, userID).Scan(&repeatFreelancers)
	clientRate := 0.0
	if totalFreelancers > 0 {
		clientRate = discRound2(float64(repeatFreelancers) / float64(totalFreelancers) * 100)
	}
	return map[string]any{
		"userId": userID, "totalClients": totalClients, "repeatClients": repeatClients,
		"repeatClientRate": rate, "completedContracts": completed,
		"totalFreelancers": totalFreelancers, "repeatFreelancers": repeatFreelancers,
		"repeatFreelancerRate": clientRate,
	}
}

func (s *Server) discRepeatClients(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	writeJSON(w, 200, s.discRepeatRate(id))
}

// --- 27 skill endorsements ---

func (s *Server) discListEndorsements(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	rows, err := s.db.Query(`SELECT e.skill,e.endorser_id,u.name,u.username,u.avatar_url,e.created_at
		FROM discovery_skill_endorsements e JOIN users u ON u.id=e.endorser_id
		WHERE e.user_id=? AND u.is_banned=0 ORDER BY e.skill_norm,e.created_at,e.endorser_id`, id)
	if err != nil {
		fail(w, 500, "could not load endorsements")
		return
	}
	defer rows.Close()
	type endorser struct {
		UserID    int64  `json:"userId"`
		Name      string `json:"name"`
		Username  string `json:"username"`
		AvatarURL string `json:"avatarUrl"`
		CreatedAt string `json:"createdAt"`
	}
	type group struct {
		Skill        string     `json:"skill"`
		Count        int        `json:"count"`
		EndorsedByMe bool       `json:"endorsedByMe"`
		Endorsers    []endorser `json:"endorsers"`
	}
	groups := []group{}
	byNorm := map[string]int{}
	total := 0
	for rows.Next() {
		var skill, created string
		var e endorser
		if rows.Scan(&skill, &e.UserID, &e.Name, &e.Username, &e.AvatarURL, &created) != nil {
			continue
		}
		e.CreatedAt = created
		norm := discNorm(skill)
		idx, seen := byNorm[norm]
		if !seen {
			groups = append(groups, group{Skill: skill, Endorsers: []endorser{}})
			idx = len(groups) - 1
			byNorm[norm] = idx
		}
		groups[idx].Endorsers = append(groups[idx].Endorsers, e)
		groups[idx].Count++
		if e.UserID == user.ID {
			groups[idx].EndorsedByMe = true
		}
		total++
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].Skill < groups[j].Skill
	})
	writeJSON(w, 200, map[string]any{"userId": id, "total": total, "skills": groups})
}

func (s *Server) discEndorse(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	if id == user.ID {
		fail(w, 400, "you cannot endorse your own skills")
		return
	}
	var in struct {
		Skill string `json:"skill"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Skill) == "" || len(in.Skill) > 30 {
		fail(w, 400, "skill is required (max 30 characters)")
		return
	}
	// Only skills actually on the subject's freelancer profile can be endorsed.
	var skillsRaw string
	if s.db.QueryRow(`SELECT skills_json FROM freelancer_profiles WHERE user_id=?`, id).Scan(&skillsRaw) != nil {
		fail(w, 400, "this user has no freelancer profile to endorse")
		return
	}
	canonical := ""
	for _, sk := range parseSkills(skillsRaw) {
		if strings.EqualFold(sk, strings.TrimSpace(in.Skill)) {
			canonical = sk
			break
		}
	}
	if canonical == "" {
		fail(w, 400, "that skill is not on their profile")
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO discovery_skill_endorsements
		(endorser_id,user_id,skill,skill_norm) VALUES(?,?,?,?)`,
		user.ID, id, canonical, discNorm(canonical)); err != nil {
		fail(w, 500, "could not endorse skill")
		return
	}
	s.notify(id, user.ID, "discovery_endorsement", user.Name+" endorsed your "+canonical+" skill", id)
	writeJSON(w, 200, map[string]any{"ok": true, "skill": canonical})
}

func (s *Server) discUnendorse(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	skill := strings.TrimSpace(r.URL.Query().Get("skill"))
	if skill == "" {
		var in struct {
			Skill string `json:"skill"`
		}
		_ = readJSON(r, &in)
		skill = strings.TrimSpace(in.Skill)
	}
	if skill == "" || len(skill) > 30 {
		fail(w, 400, "skill is required")
		return
	}
	_, _ = s.db.Exec(`DELETE FROM discovery_skill_endorsements
		WHERE endorser_id=? AND user_id=? AND skill_norm=?`, user.ID, id, discNorm(skill))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 28 recommendations (request / write / hide) ---

type discRecommendation struct {
	ID        int64  `json:"id"`
	AuthorID  int64  `json:"authorId"`
	Author    string `json:"author"`
	Username  string `json:"username"`
	AvatarURL string `json:"avatarUrl"`
	SubjectID int64  `json:"subjectId"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	Status    string `json:"status"` // requested|visible|hidden
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

const discRecSelect = `SELECT rec.id,rec.author_id,au.name,au.username,au.avatar_url,
 rec.subject_id,su.name,rec.body,rec.status,rec.created_at,rec.updated_at
 FROM discovery_recommendations rec
 JOIN users au ON au.id=rec.author_id JOIN users su ON su.id=rec.subject_id `

func (s *Server) discQueryRecommendations(where string, args ...any) []discRecommendation {
	out := []discRecommendation{}
	rows, err := s.db.Query(discRecSelect+where+` ORDER BY rec.updated_at DESC,rec.id DESC LIMIT 100`, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var rec discRecommendation
		if rows.Scan(&rec.ID, &rec.AuthorID, &rec.Author, &rec.Username, &rec.AvatarURL,
			&rec.SubjectID, &rec.Subject, &rec.Body, &rec.Status, &rec.CreatedAt, &rec.UpdatedAt) == nil {
			out = append(out, rec)
		}
	}
	return out
}

func (s *Server) discListRecommendations(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	// Public sees visible only; the subject also sees hidden/requested
	// about them, an author also sees their own non-visible ones.
	recs := s.discQueryRecommendations(
		`WHERE rec.subject_id=? AND (rec.status='visible' OR rec.subject_id=? OR rec.author_id=?)`,
		id, user.ID, user.ID)
	if id != user.ID {
		// Never leak another subject's requested rows to a third party who
		// merely authored one of them... authors may see their own, so
		// only strip 'requested' rows not involving the viewer (none can
		// pass the WHERE, but keep the guard explicit).
		filtered := recs[:0]
		for _, rec := range recs {
			if rec.Status == "visible" || rec.AuthorID == user.ID {
				filtered = append(filtered, rec)
			}
		}
		recs = filtered
	}
	writeJSON(w, 200, map[string]any{"userId": id, "recommendations": recs})
}

func (s *Server) discWriteRecommendation(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	if id == user.ID {
		fail(w, 400, "you cannot recommend yourself")
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Body = strings.TrimSpace(in.Body)
	if len([]rune(in.Body)) < 10 || len(in.Body) > 1000 {
		fail(w, 400, "recommendation must be 10-1,000 characters")
		return
	}
	// Upsert fulfils a pending request and replaces the author's prior text.
	if _, err := s.db.Exec(`INSERT INTO discovery_recommendations(author_id,subject_id,body,status)
		VALUES(?,?,?,'visible')
		ON CONFLICT(author_id,subject_id) DO UPDATE SET body=excluded.body,status='visible',
		 updated_at=datetime('now')`, user.ID, id, in.Body); err != nil {
		fail(w, 500, "could not save recommendation")
		return
	}
	s.notify(id, user.ID, "discovery_recommendation", user.Name+" wrote you a recommendation", id)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) discRequestRecommendation(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		FromUserID int64  `json:"fromUserId"`
		Message    string `json:"message"`
	}
	if err := readJSON(r, &in); err != nil || in.FromUserID <= 0 || len(in.Message) > 500 {
		fail(w, 400, "fromUserId is required")
		return
	}
	if in.FromUserID == user.ID {
		fail(w, 400, "you cannot request a recommendation from yourself")
		return
	}
	if !s.discUserExists(in.FromUserID) {
		fail(w, 404, "user not found")
		return
	}
	// Do not overwrite an existing visible/hidden recommendation with a request.
	res, err := s.db.Exec(`INSERT OR IGNORE INTO discovery_recommendations(author_id,subject_id,body,status)
		VALUES(?,?,'','requested')`, in.FromUserID, user.ID)
	if err != nil {
		fail(w, 500, "could not request recommendation")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "a recommendation from this person already exists or was requested")
		return
	}
	text := user.Name + " asked you for a recommendation"
	if msg := strings.TrimSpace(in.Message); msg != "" {
		text += ": " + msg
	}
	s.notify(in.FromUserID, user.ID, "discovery_recommendation_request", text, user.ID)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) discMyRecommendations(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, map[string]any{
		"aboutMe":         s.discQueryRecommendations(`WHERE rec.subject_id=?`, user.ID),
		"requestsToWrite": s.discQueryRecommendations(`WHERE rec.author_id=? AND rec.status='requested'`, user.ID),
		"writtenByMe":     s.discQueryRecommendations(`WHERE rec.author_id=? AND rec.status<>'requested'`, user.ID),
	})
}

func (s *Server) discPatchRecommendation(w http.ResponseWriter, r *http.Request, user *User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 404, "recommendation not found")
		return
	}
	var in struct {
		Hidden *bool `json:"hidden"`
	}
	if err := readJSON(r, &in); err != nil || in.Hidden == nil {
		fail(w, 400, "hidden (true/false) is required")
		return
	}
	var authorID, subjectID int64
	var status string
	if s.db.QueryRow(`SELECT author_id,subject_id,status FROM discovery_recommendations WHERE id=?`, id).
		Scan(&authorID, &subjectID, &status) != nil {
		fail(w, 404, "recommendation not found")
		return
	}
	if user.ID != authorID && user.ID != subjectID {
		fail(w, 403, "only the author or subject can change this recommendation")
		return
	}
	if status == "requested" {
		fail(w, 400, "a pending request cannot be hidden; write it first")
		return
	}
	newStatus := "visible"
	if *in.Hidden {
		newStatus = "hidden"
	}
	if _, err := s.db.Exec(`UPDATE discovery_recommendations SET status=?,updated_at=datetime('now') WHERE id=?`,
		newStatus, id); err != nil {
		fail(w, 500, "could not update recommendation")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": newStatus})
}

// --- 29 featured portfolio pins ---

func (s *Server) discPinnedPortfolio(userID int64) []portfolioItem {
	out := []portfolioItem{}
	rows, err := s.db.Query(`SELECT p.id,p.title,p.description,p.image_url,p.link_url
		FROM discovery_portfolio_pins pin JOIN portfolio_items p ON p.id=pin.portfolio_item_id
		WHERE pin.user_id=? AND p.user_id=? ORDER BY pin.sort,pin.portfolio_item_id LIMIT 6`,
		userID, userID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var p portfolioItem
		if rows.Scan(&p.ID, &p.Title, &p.Description, &p.ImageURL, &p.LinkURL) == nil {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) discPortfolioPins(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"userId": id, "pinned": s.discPinnedPortfolio(id)})
}

func (s *Server) discPutPortfolioPins(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		PortfolioItemIDs []int64 `json:"portfolioItemIds"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if len(in.PortfolioItemIDs) > 6 {
		fail(w, 400, "pin up to 6 portfolio items")
		return
	}
	seen := map[int64]bool{}
	for _, pid := range in.PortfolioItemIDs {
		if pid <= 0 || seen[pid] {
			fail(w, 400, "portfolio item ids must be unique and positive")
			return
		}
		seen[pid] = true
		var owner int64
		if s.db.QueryRow(`SELECT user_id FROM portfolio_items WHERE id=?`, pid).Scan(&owner) != nil || owner != user.ID {
			fail(w, 400, "you can only pin your own portfolio items")
			return
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save pins")
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM discovery_portfolio_pins WHERE user_id=?`, user.ID); err != nil {
		fail(w, 500, "could not save pins")
		return
	}
	for i, pid := range in.PortfolioItemIDs {
		if _, err := tx.Exec(`INSERT INTO discovery_portfolio_pins(user_id,portfolio_item_id,sort) VALUES(?,?,?)`,
			user.ID, pid, i); err != nil {
			fail(w, 500, "could not save pins")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save pins")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "pinned": s.discPinnedPortfolio(user.ID)})
}

// --- 30/31 profile views + who-viewed-me ---

func (s *Server) discRecordView(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	if id == user.ID {
		writeJSON(w, 200, map[string]any{"ok": true, "recorded": false, "reason": "own profile"})
		return
	}
	// One row per viewer/profile/UTC day: repeat views the same day dedupe.
	res, err := s.db.Exec(`INSERT OR IGNORE INTO discovery_profile_views(viewer_id,profile_id,view_date)
		VALUES(?,?,date('now'))`, user.ID, id)
	if err != nil {
		fail(w, 500, "could not record view")
		return
	}
	n, _ := res.RowsAffected()
	writeJSON(w, 200, map[string]any{"ok": true, "recorded": n > 0})
}

func (s *Server) discViewCounts(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	var total, unique, last30 int
	_ = s.db.QueryRow(`SELECT COUNT(*),COUNT(DISTINCT viewer_id),
		COALESCE(SUM(view_date>=date('now','-30 days')),0)
		FROM discovery_profile_views WHERE profile_id=?`, id).Scan(&total, &unique, &last30)
	writeJSON(w, 200, map[string]any{
		"userId": id, "totalViews": total, "uniqueViewers": unique,
		"viewsLast30Days": last30, "isOwner": id == user.ID,
	})
}

func (s *Server) discMyViewers(w http.ResponseWriter, r *http.Request, user *User) {
	// Owner-only by construction (always the caller's own viewers).
	// Viewers who chose viewPrivacy=anonymous are masked: counted, not named.
	rows, err := s.db.Query(`SELECT v.viewer_id,MAX(v.view_date),u.name,u.username,u.avatar_url,
		COALESCE(ex.view_privacy,'visible')
		FROM discovery_profile_views v JOIN users u ON u.id=v.viewer_id
		LEFT JOIN discovery_profile_extras ex ON ex.user_id=v.viewer_id
		WHERE v.profile_id=? AND u.is_banned=0 AND u.deactivated_at=''
		AND NOT EXISTS(SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id=? AND b.blocked_id=u.id) OR (b.blocker_id=u.id AND b.blocked_id=?))
		GROUP BY v.viewer_id ORDER BY MAX(v.view_date) DESC LIMIT 100`, user.ID, user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not load viewers")
		return
	}
	defer rows.Close()
	type viewer struct {
		Anonymous bool   `json:"anonymous"`
		UserID    int64  `json:"userId,omitempty"`
		Name      string `json:"name,omitempty"`
		Username  string `json:"username,omitempty"`
		AvatarURL string `json:"avatarUrl,omitempty"`
		ViewedAt  string `json:"viewedAt"` // latest view date (YYYY-MM-DD)
	}
	out := []viewer{}
	anonymous := 0
	for rows.Next() {
		var v viewer
		var privacy string
		if rows.Scan(&v.UserID, &v.ViewedAt, &v.Name, &v.Username, &v.AvatarURL, &privacy) != nil {
			continue
		}
		if privacy == "anonymous" {
			anonymous++
			out = append(out, viewer{Anonymous: true, ViewedAt: v.ViewedAt})
		} else {
			out = append(out, v)
		}
	}
	writeJSON(w, 200, map[string]any{"viewers": out, "anonymousCount": anonymous})
}

// --- 33/34 skills aggregation, trending, category tree ---
//
// services/jobs/freelancer_profiles carry skills_json but no category
// column, so categories are parent groups derived from skill names.

var discCategoryParents = []struct {
	Name     string
	Keywords []string
}{
	{"Design", []string{"design", "ui", "ux", "logo", "brand", "figma", "illustrat", "graphic", "photo", "video", "animation", "motion"}},
	{"Development", []string{"develop", "react", "web", "app", "software", "code", "coding", "program", "frontend", "front-end", "backend", "back-end", "full-stack", "fullstack", "wordpress", "python", "javascript", "typescript", "php", "mobile", "api", "database", "devops", "golang"}},
	{"Marketing", []string{"market", "social media", "seo", "ads", "advertis", "growth", "email marketing", "influencer"}},
	{"Writing", []string{"writ", "copy", "content", "blog", "translat", "edit", "proofread", "ghostwrit"}},
	{"Business", []string{"business", "account", "finance", "data", "virtual assistant", "admin", "consult", "project", "bookkeep", "excel"}},
}

func discParentForSkill(skill string) string {
	norm := discNorm(skill)
	for _, parent := range discCategoryParents {
		for _, kw := range parent.Keywords {
			if norm == kw || strings.Contains(norm, kw) {
				return parent.Name
			}
		}
	}
	return "Other"
}

func discSkillMatchesCategory(skill, category string) bool {
	if category == "" {
		return true
	}
	return strings.EqualFold(skill, category) ||
		strings.EqualFold(discParentForSkill(skill), category)
}

func discAnySkillMatches(skills []string, category string) bool {
	if category == "" {
		return true
	}
	for _, sk := range skills {
		if discSkillMatchesCategory(sk, category) {
			return true
		}
	}
	return false
}

type discSkillAgg struct {
	Skill       string `json:"skill"`
	Category    string `json:"category"`
	Freelancers int    `json:"freelancers"`
	Services    int    `json:"services"`
	Jobs        int    `json:"jobs"`
	Total       int    `json:"total"`
	Recent      int    `json:"recent"` // mentions in rows updated in last 30 days
}

func (s *Server) discSkillAggregates() []discSkillAgg {
	byNorm := map[string]*discSkillAgg{}
	add := func(rawSkills, updated string, kind string) {
		recent := false
		if t, ok := discParseTime(updated); ok && time.Since(t) <= 30*24*time.Hour {
			recent = true
		}
		seen := map[string]bool{}
		for _, sk := range parseSkills(rawSkills) {
			norm := discNorm(sk)
			if norm == "" || seen[norm] {
				continue
			}
			seen[norm] = true
			agg, ok := byNorm[norm]
			if !ok {
				agg = &discSkillAgg{Skill: sk, Category: discParentForSkill(sk)}
				byNorm[norm] = agg
			}
			switch kind {
			case "freelancer":
				agg.Freelancers++
			case "service":
				agg.Services++
			case "job":
				agg.Jobs++
			}
			agg.Total++
			if recent {
				agg.Recent++
			}
		}
	}
	queries := []struct{ q, kind string }{
		{`SELECT fp.skills_json,fp.updated_at FROM freelancer_profiles fp
			JOIN users u ON u.id=fp.user_id WHERE u.is_banned=0 LIMIT 5000`, "freelancer"},
		{`SELECT sv.skills_json,sv.updated_at FROM services sv
			JOIN users u ON u.id=sv.freelancer_id WHERE sv.status='active' AND u.is_banned=0 LIMIT 5000`, "service"},
		{`SELECT j.skills_json,j.updated_at FROM jobs j
			JOIN users u ON u.id=j.client_id WHERE j.status='open' AND u.is_banned=0 LIMIT 5000`, "job"},
	}
	for _, query := range queries {
		rows, err := s.db.Query(query.q)
		if err != nil {
			continue
		}
		for rows.Next() {
			var skills, updated string
			if rows.Scan(&skills, &updated) == nil {
				add(skills, updated, query.kind)
			}
		}
		rows.Close()
	}
	out := []discSkillAgg{}
	for _, agg := range byNorm {
		out = append(out, *agg)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Skill < out[j].Skill
	})
	return out
}

func (s *Server) discTrendingSkills(w http.ResponseWriter, r *http.Request, user *User) {
	limit := 20
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 100 {
		limit = v
	}
	aggs := s.discSkillAggregates()
	// Trending = recent mentions first, then overall volume.
	sort.Slice(aggs, func(i, j int) bool {
		if aggs[i].Recent != aggs[j].Recent {
			return aggs[i].Recent > aggs[j].Recent
		}
		if aggs[i].Total != aggs[j].Total {
			return aggs[i].Total > aggs[j].Total
		}
		return aggs[i].Skill < aggs[j].Skill
	})
	if len(aggs) > limit {
		aggs = aggs[:limit]
	}
	writeJSON(w, 200, map[string]any{"skills": aggs})
}

func (s *Server) discCategories(w http.ResponseWriter, r *http.Request, user *User) {
	type node struct {
		Name        string         `json:"name"`
		Freelancers int            `json:"freelancers"`
		Services    int            `json:"services"`
		Jobs        int            `json:"jobs"`
		Total       int            `json:"total"`
		Children    []discSkillAgg `json:"children,omitempty"`
	}
	parents := map[string]*node{}
	order := []string{}
	for _, p := range discCategoryParents {
		parents[p.Name] = &node{Name: p.Name, Children: []discSkillAgg{}}
		order = append(order, p.Name)
	}
	parents["Other"] = &node{Name: "Other", Children: []discSkillAgg{}}
	order = append(order, "Other")
	for _, agg := range s.discSkillAggregates() {
		parent := parents[agg.Category]
		parent.Freelancers += agg.Freelancers
		parent.Services += agg.Services
		parent.Jobs += agg.Jobs
		parent.Total += agg.Total
		parent.Children = append(parent.Children, agg)
	}
	out := []node{}
	for _, name := range order {
		if parents[name].Total > 0 {
			out = append(out, *parents[name])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	writeJSON(w, 200, map[string]any{"categories": out})
}

// --- 32 people you may know ---

func (s *Server) discPeopleYouMayKnow(w http.ResponseWriter, r *http.Request, user *User) {
	// Accepted-friend adjacency for me and for my friends.
	myFriends := map[int64]bool{}
	anyFriendship := map[int64]bool{}
	if rows, err := s.db.Query(`SELECT requester_id,addressee_id,status FROM friendships
		WHERE requester_id=? OR addressee_id=?`, user.ID, user.ID); err == nil {
		for rows.Next() {
			var a, b int64
			var status string
			if rows.Scan(&a, &b, &status) == nil {
				other := a
				if a == user.ID {
					other = b
				}
				anyFriendship[other] = true
				if status == "accepted" {
					myFriends[other] = true
				}
			}
		}
		rows.Close()
	}
	mutual := map[int64]int{}
	if len(myFriends) > 0 {
		if rows, err := s.db.Query(`SELECT requester_id,addressee_id FROM friendships
			WHERE status='accepted'`); err == nil {
			for rows.Next() {
				var a, b int64
				if rows.Scan(&a, &b) != nil {
					continue
				}
				// Candidate is the side that is not my friend; the friend
				// side contributes one mutual connection.
				if myFriends[a] && !myFriends[b] && b != user.ID {
					mutual[b]++
				}
				if myFriends[b] && !myFriends[a] && a != user.ID {
					mutual[a]++
				}
			}
			rows.Close()
		}
	}
	// Shared skills with my freelancer profile.
	mySkills := map[string]string{}
	var mySkillsRaw string
	if s.db.QueryRow(`SELECT skills_json FROM freelancer_profiles WHERE user_id=?`, user.ID).
		Scan(&mySkillsRaw) == nil {
		for _, sk := range parseSkills(mySkillsRaw) {
			mySkills[discNorm(sk)] = sk
		}
	}
	shared := map[int64][]string{}
	if len(mySkills) > 0 {
		if rows, err := s.db.Query(`SELECT user_id,skills_json FROM freelancer_profiles
			WHERE user_id<>? LIMIT 5000`, user.ID); err == nil {
			for rows.Next() {
				var uid int64
				var raw string
				if rows.Scan(&uid, &raw) != nil {
					continue
				}
				for _, sk := range parseSkills(raw) {
					if _, ok := mySkills[discNorm(sk)]; ok {
						shared[uid] = append(shared[uid], sk)
					}
				}
			}
			rows.Close()
		}
	}
	type candidate struct {
		UserID        int64    `json:"userId"`
		Name          string   `json:"name"`
		Username      string   `json:"username"`
		AvatarURL     string   `json:"avatarUrl"`
		Headline      string   `json:"headline"`
		MutualFriends int      `json:"mutualFriends"`
		SharedSkills  []string `json:"sharedSkills"`
		Reasons       []string `json:"reasons"`
		Score         int      `json:"score"`
	}
	ids := map[int64]bool{}
	for id := range mutual {
		ids[id] = true
	}
	for id := range shared {
		ids[id] = true
	}
	out := []candidate{}
	for id := range ids {
		if id == user.ID || anyFriendship[id] || !s.discVisibleTo(user, id) {
			continue
		}
		var c candidate
		c.UserID = id
		c.MutualFriends = mutual[id]
		c.SharedSkills = shared[id]
		if c.SharedSkills == nil {
			c.SharedSkills = []string{}
		}
		var banned int
		if s.db.QueryRow(`SELECT u.name,u.username,u.avatar_url,u.is_banned,
			COALESCE(fp.headline,'') FROM users u
			LEFT JOIN freelancer_profiles fp ON fp.user_id=u.id WHERE u.id=?`, id).
			Scan(&c.Name, &c.Username, &c.AvatarURL, &banned, &c.Headline) != nil || banned == 1 {
			continue
		}
		c.Score = c.MutualFriends*3 + len(c.SharedSkills)*2
		c.Reasons = []string{}
		if c.MutualFriends > 0 {
			c.Reasons = append(c.Reasons, strconv.Itoa(c.MutualFriends)+" mutual friend(s)")
		}
		if len(c.SharedSkills) > 0 {
			c.Reasons = append(c.Reasons, "Shared skills: "+strings.Join(c.SharedSkills, ", "))
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > 20 {
		out = out[:20]
	}
	writeJSON(w, 200, map[string]any{"people": out})
}

// --- 35 unified faceted search ---

type discSearchUser struct {
	UserID         int64    `json:"userId"`
	Name           string   `json:"name"`
	Username       string   `json:"username"`
	AvatarURL      string   `json:"avatarUrl"`
	Location       string   `json:"location"`
	Online         bool     `json:"online"`
	Headline       string   `json:"headline"`
	Skills         []string `json:"skills"`
	Availability   string   `json:"availability"`
	RatingAvg      float64  `json:"ratingAvg"`
	RatingCount    int      `json:"ratingCount"`
	CompletedCount int      `json:"completedCount"`
	MinPriceKobo   int64    `json:"minPriceKobo,omitempty"`
}

type discSearchService struct {
	ID           int64    `json:"id"`
	FreelancerID int64    `json:"freelancerId"`
	Freelancer   string   `json:"freelancer"`
	Username     string   `json:"username"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Skills       []string `json:"skills"`
	PriceKobo    int64    `json:"priceKobo"`
	DeliveryDays int      `json:"deliveryDays"`
	Featured     bool     `json:"featured"`
	RatingAvg    float64  `json:"ratingAvg"`
	RatingCount  int      `json:"ratingCount"`
}

type discSearchJob struct {
	ID          int64    `json:"id"`
	ClientID    int64    `json:"clientId"`
	Client      string   `json:"client"`
	Username    string   `json:"username"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Skills      []string `json:"skills"`
	BudgetKobo  int64    `json:"budgetKobo"`
	Deadline    string   `json:"deadline"`
	Featured    bool     `json:"featured"`
	RatingAvg   float64  `json:"ratingAvg"`
	RatingCount int      `json:"ratingCount"`
}

func (s *Server) discSearch(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	kind := discNorm(r.URL.Query().Get("type"))
	if kind == "" {
		kind = "all"
	}
	if kind != "all" && kind != "users" && kind != "services" && kind != "jobs" {
		fail(w, 400, "type must be all, users, services, or jobs")
		return
	}
	if len(q) > 100 || len(category) > 60 {
		fail(w, 400, "search terms are too long")
		return
	}
	// maxPrice is naira (decimal); maxPriceKobo is exact kobo. Either may be used.
	var maxPriceKobo int64
	if raw := r.URL.Query().Get("maxPriceKobo"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			fail(w, 400, "maxPriceKobo must be a non-negative integer")
			return
		}
		maxPriceKobo = v
	} else if raw := r.URL.Query().Get("maxPrice"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 || v > 1e9 {
			fail(w, 400, "maxPrice must be a non-negative amount in naira")
			return
		}
		maxPriceKobo = int64(math.Round(v * 100))
	}
	var minRating float64
	if raw := r.URL.Query().Get("minRating"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 || v > 5 {
			fail(w, 400, "minRating must be between 0 and 5")
			return
		}
		minRating = v
	}
	limit := 20
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
		if v < 1 || v > 50 {
			fail(w, 400, "limit must be 1-50")
			return
		}
		limit = v
	}
	like := discLike(q)
	users := []discSearchUser{}
	services := []discSearchService{}
	jobs := []discSearchJob{}

	if kind == "all" || kind == "users" {
		rows, err := s.db.Query(`SELECT u.id,u.name,u.username,u.avatar_url,u.location,
			(u.last_seen<>'' AND u.last_seen>datetime('now','-5 minutes')),
			COALESCE(fp.headline,''),COALESCE(fp.skills_json,'[]'),COALESCE(fp.availability,''),
			COALESCE((SELECT AVG(stars) FROM contract_reviews rv WHERE rv.reviewee_id=u.id),0),
			(SELECT COUNT(*) FROM contract_reviews rv WHERE rv.reviewee_id=u.id),
			(SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=u.id AND c.status IN ('completed','resolved')),
			COALESCE((SELECT MIN(price_kobo) FROM services sv WHERE sv.freelancer_id=u.id AND sv.status='active'),0)
			FROM users u LEFT JOIN freelancer_profiles fp ON fp.user_id=u.id
			WHERE u.is_banned=0 AND (?='' OR u.name LIKE ? ESCAPE '\' OR u.username LIKE ? ESCAPE '\'
			 OR u.bio LIKE ? ESCAPE '\' OR u.location LIKE ? ESCAPE '\'
			 OR COALESCE(fp.headline,'') LIKE ? ESCAPE '\' OR COALESCE(fp.skills_json,'') LIKE ? ESCAPE '\')`+discOwnerVisibleClause+`
			ORDER BY u.name LIMIT 200`, q, like, like, like, like, like, like,
			user.ID, user.ID, user.ID, user.ID, user.ID)
		if err == nil {
			for rows.Next() {
				var u discSearchUser
				var online int
				var skillsRaw string
				if rows.Scan(&u.UserID, &u.Name, &u.Username, &u.AvatarURL, &u.Location, &online,
					&u.Headline, &skillsRaw, &u.Availability, &u.RatingAvg, &u.RatingCount,
					&u.CompletedCount, &u.MinPriceKobo) != nil {
					continue
				}
				u.Online = online == 1
				u.Skills = parseSkills(skillsRaw)
				if ex := s.discLoadExtras(u.UserID, false); ex.Availability != "" {
					u.Availability = ex.Availability
				}
				if !discAnySkillMatches(u.Skills, category) {
					continue
				}
				if minRating > 0 && u.RatingAvg < minRating {
					continue
				}
				if maxPriceKobo > 0 && (u.MinPriceKobo == 0 || u.MinPriceKobo > maxPriceKobo) {
					continue
				}
				users = append(users, u)
			}
			rows.Close()
		}
		sort.Slice(users, func(i, j int) bool {
			if users[i].RatingAvg != users[j].RatingAvg {
				return users[i].RatingAvg > users[j].RatingAvg
			}
			return users[i].CompletedCount > users[j].CompletedCount
		})
	}
	if kind == "all" || kind == "services" {
		rows, err := s.db.Query(`SELECT sv.id,sv.freelancer_id,u.name,u.username,sv.title,sv.description,
			sv.skills_json,sv.price_kobo,sv.delivery_days,
			(sv.featured_until<>'' AND sv.featured_until>datetime('now')),
			COALESCE((SELECT AVG(stars) FROM contract_reviews rv WHERE rv.reviewee_id=sv.freelancer_id),0),
			(SELECT COUNT(*) FROM contract_reviews rv WHERE rv.reviewee_id=sv.freelancer_id)
			FROM services sv JOIN users u ON u.id=sv.freelancer_id
			WHERE sv.status='active' AND u.is_banned=0
			 AND (?='' OR sv.title LIKE ? ESCAPE '\' OR sv.description LIKE ? ESCAPE '\'
			  OR sv.skills_json LIKE ? ESCAPE '\' OR u.name LIKE ? ESCAPE '\')
			 AND (?=0 OR sv.price_kobo<=?)`+discOwnerVisibleClause+`
			ORDER BY (sv.featured_until<>'' AND sv.featured_until>datetime('now')) DESC,sv.id DESC LIMIT 200`,
			q, like, like, like, like, maxPriceKobo, maxPriceKobo,
			user.ID, user.ID, user.ID, user.ID, user.ID)
		if err == nil {
			for rows.Next() {
				var sv discSearchService
				var featured int
				var skillsRaw string
				if rows.Scan(&sv.ID, &sv.FreelancerID, &sv.Freelancer, &sv.Username, &sv.Title,
					&sv.Description, &skillsRaw, &sv.PriceKobo, &sv.DeliveryDays, &featured,
					&sv.RatingAvg, &sv.RatingCount) != nil {
					continue
				}
				sv.Featured = featured == 1
				sv.Skills = parseSkills(skillsRaw)
				if !discAnySkillMatches(sv.Skills, category) {
					continue
				}
				if minRating > 0 && sv.RatingAvg < minRating {
					continue
				}
				services = append(services, sv)
			}
			rows.Close()
		}
	}
	if kind == "all" || kind == "jobs" {
		rows, err := s.db.Query(`SELECT j.id,j.client_id,u.name,u.username,j.title,j.description,
			j.skills_json,j.budget_kobo,j.deadline,
			(j.featured_until<>'' AND j.featured_until>datetime('now')),
			COALESCE((SELECT AVG(stars) FROM contract_reviews rv WHERE rv.reviewee_id=j.client_id),0),
			(SELECT COUNT(*) FROM contract_reviews rv WHERE rv.reviewee_id=j.client_id)
			FROM jobs j JOIN users u ON u.id=j.client_id
			WHERE j.status='open' AND u.is_banned=0
			 AND (?='' OR j.title LIKE ? ESCAPE '\' OR j.description LIKE ? ESCAPE '\'
			  OR j.skills_json LIKE ? ESCAPE '\' OR u.name LIKE ? ESCAPE '\')
			 AND (?=0 OR j.budget_kobo<=?)`+discOwnerVisibleClause+`
			ORDER BY (j.featured_until<>'' AND j.featured_until>datetime('now')) DESC,j.id DESC LIMIT 200`,
			q, like, like, like, like, maxPriceKobo, maxPriceKobo,
			user.ID, user.ID, user.ID, user.ID, user.ID)
		if err == nil {
			for rows.Next() {
				var j discSearchJob
				var featured int
				var skillsRaw string
				if rows.Scan(&j.ID, &j.ClientID, &j.Client, &j.Username, &j.Title, &j.Description,
					&skillsRaw, &j.BudgetKobo, &j.Deadline, &featured, &j.RatingAvg, &j.RatingCount) != nil {
					continue
				}
				j.Featured = featured == 1
				j.Skills = parseSkills(skillsRaw)
				if !discAnySkillMatches(j.Skills, category) {
					continue
				}
				if minRating > 0 && j.RatingAvg < minRating {
					continue
				}
				jobs = append(jobs, j)
			}
			rows.Close()
		}
	}
	// Facets: category counts across the (pre-limit) result set.
	facetCounts := map[string]int{}
	countSkills := func(skills []string) {
		seen := map[string]bool{}
		for _, sk := range skills {
			parent := discParentForSkill(sk)
			if !seen[parent] {
				seen[parent] = true
				facetCounts[parent]++
			}
		}
	}
	for _, u := range users {
		countSkills(u.Skills)
	}
	for _, sv := range services {
		countSkills(sv.Skills)
	}
	for _, j := range jobs {
		countSkills(j.Skills)
	}
	type facet struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	facets := []facet{}
	for name, count := range facetCounts {
		facets = append(facets, facet{name, count})
	}
	sort.Slice(facets, func(i, j int) bool { return facets[i].Count > facets[j].Count })

	total := len(users) + len(services) + len(jobs)
	if len(users) > limit {
		users = users[:limit]
	}
	if len(services) > limit {
		services = services[:limit]
	}
	if len(jobs) > limit {
		jobs = jobs[:limit]
	}
	if q != "" {
		s.discRecordRecentSearch(user.ID, q, category, kind)
	}
	writeJSON(w, 200, map[string]any{
		"query": q, "category": category, "type": kind, "total": total,
		"users": users, "services": services, "jobs": jobs,
		"facets": map[string]any{"categories": facets},
	})
}

// --- 36 recent searches ---

func (s *Server) discRecordRecentSearch(userID int64, query, category, kind string) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 100 {
		return
	}
	if kind == "" {
		kind = "all"
	}
	_, _ = s.db.Exec(`INSERT INTO discovery_recent_searches(user_id,query,query_norm,category,kind,created_at)
		VALUES(?,?,?,?,?,datetime('now'))
		ON CONFLICT(user_id,query_norm,category,kind)
		DO UPDATE SET query=excluded.query,created_at=datetime('now')`,
		userID, query, discNorm(query), strings.TrimSpace(category), kind)
	// Keep only the newest 20 per user.
	_, _ = s.db.Exec(`DELETE FROM discovery_recent_searches WHERE user_id=? AND id NOT IN
		(SELECT id FROM discovery_recent_searches WHERE user_id=? ORDER BY created_at DESC,id DESC LIMIT 20)`,
		userID, userID)
}

func (s *Server) discRecentSearches(w http.ResponseWriter, r *http.Request, user *User) {
	type recent struct {
		ID        int64  `json:"id"`
		Query     string `json:"query"`
		Category  string `json:"category"`
		Kind      string `json:"kind"`
		CreatedAt string `json:"createdAt"`
	}
	out := []recent{}
	rows, err := s.db.Query(`SELECT id,query,category,kind,created_at FROM discovery_recent_searches
		WHERE user_id=? ORDER BY created_at DESC,id DESC LIMIT 20`, user.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var rec recent
			if rows.Scan(&rec.ID, &rec.Query, &rec.Category, &rec.Kind, &rec.CreatedAt) == nil {
				out = append(out, rec)
			}
		}
	}
	writeJSON(w, 200, map[string]any{"searches": out})
}

func (s *Server) discAddRecentSearch(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Query    string `json:"query"`
		Category string `json:"category"`
		Kind     string `json:"kind"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Query) == "" ||
		len(in.Query) > 100 || len(in.Category) > 60 {
		fail(w, 400, "query is required (max 100 characters)")
		return
	}
	kind := discNorm(in.Kind)
	if kind == "" {
		kind = "all"
	}
	if kind != "all" && kind != "users" && kind != "services" && kind != "jobs" {
		fail(w, 400, "kind must be all, users, services, or jobs")
		return
	}
	s.discRecordRecentSearch(user.ID, in.Query, in.Category, kind)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) discClearRecentSearches(w http.ResponseWriter, r *http.Request, user *User) {
	_, _ = s.db.Exec(`DELETE FROM discovery_recent_searches WHERE user_id=?`, user.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) discDeleteRecentSearch(w http.ResponseWriter, r *http.Request, user *User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 404, "recent search not found")
		return
	}
	res, _ := s.db.Exec(`DELETE FROM discovery_recent_searches WHERE id=? AND user_id=?`, id, user.ID)
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "recent search not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 37 autocomplete suggestions ---

func (s *Server) discSuggest(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 60 {
		fail(w, 400, "query is too long")
		return
	}
	type suggestion struct {
		Text string `json:"text"`
		Type string `json:"type"` // user|skill|category|service|job
		ID   int64  `json:"id,omitempty"`
	}
	out := []suggestion{}
	if q == "" {
		writeJSON(w, 200, map[string]any{"suggestions": out})
		return
	}
	seen := map[string]bool{}
	add := func(text, typ string, id int64) {
		key := typ + "|" + discNorm(text)
		if text == "" || seen[key] || len(out) >= 10 {
			return
		}
		seen[key] = true
		out = append(out, suggestion{text, typ, id})
	}
	like := discLike(q)
	if rows, err := s.db.Query(`SELECT u.id,u.name,u.username FROM users u
		WHERE u.is_banned=0 AND (u.name LIKE ? ESCAPE '\' OR u.username LIKE ? ESCAPE '\')`+discOwnerVisibleClause+`
		ORDER BY u.name LIMIT 5`, like, like,
		user.ID, user.ID, user.ID, user.ID, user.ID); err == nil {
		for rows.Next() {
			var id int64
			var name, username string
			if rows.Scan(&id, &name, &username) == nil {
				add(name, "user", id)
				if strings.Contains(discNorm(username), discNorm(q)) {
					add("@"+username, "user", id)
				}
			}
		}
		rows.Close()
	}
	for _, agg := range s.discSkillAggregates() {
		if strings.Contains(discNorm(agg.Skill), discNorm(q)) {
			add(agg.Skill, "skill", 0)
		}
		if strings.Contains(discNorm(agg.Category), discNorm(q)) {
			add(agg.Category, "category", 0)
		}
	}
	if rows, err := s.db.Query(`SELECT sv.id,sv.title FROM services sv
		JOIN users u ON u.id=sv.freelancer_id
		WHERE sv.status='active' AND u.is_banned=0 AND sv.title LIKE ? ESCAPE '\'`+discOwnerVisibleClause+`
		ORDER BY sv.id DESC LIMIT 4`, like,
		user.ID, user.ID, user.ID, user.ID, user.ID); err == nil {
		for rows.Next() {
			var id int64
			var title string
			if rows.Scan(&id, &title) == nil {
				add(title, "service", id)
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT j.id,j.title FROM jobs j
		JOIN users u ON u.id=j.client_id
		WHERE j.status='open' AND u.is_banned=0 AND j.title LIKE ? ESCAPE '\'`+discOwnerVisibleClause+`
		ORDER BY j.id DESC LIMIT 4`, like,
		user.ID, user.ID, user.ID, user.ID, user.ID); err == nil {
		for rows.Next() {
			var id int64
			var title string
			if rows.Scan(&id, &title) == nil {
				add(title, "job", id)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{"suggestions": out})
}

// --- 38 compare freelancers + 40 shareable profile card ---

type discProfileSummary struct {
	UserID           int64           `json:"userId"`
	Name             string          `json:"name"`
	Username         string          `json:"username"`
	AvatarURL        string          `json:"avatarUrl"`
	Location         string          `json:"location"`
	Online           bool            `json:"online"`
	Headline         string          `json:"headline"`
	About            string          `json:"about"`
	Skills           []string        `json:"skills"`
	Availability     string          `json:"availability"`
	NextAvailable    string          `json:"nextAvailable"`
	Languages        []string        `json:"languages"`
	Timezone         string          `json:"timezone"`
	LocalTime        string          `json:"localTime,omitempty"`
	RatingAvg        float64         `json:"ratingAvg"`
	RatingCount      int             `json:"ratingCount"`
	CompletedCount   int             `json:"completedCount"`
	RepeatClientRate float64         `json:"repeatClientRate"`
	ResponseLabel    string          `json:"responseLabel"`
	ResponseMedian   float64         `json:"responseMedianMinutes"`
	Endorsements     int             `json:"endorsements"`
	Recommendations  int             `json:"recommendations"`
	ProfileViews     int             `json:"profileViews"`
	Completeness     int             `json:"completeness"`
	MinPriceKobo     int64           `json:"minPriceKobo,omitempty"`
	ActiveServices   int             `json:"activeServices"`
	PinnedPortfolio  []portfolioItem `json:"pinnedPortfolio"`
}

func (s *Server) discSummarize(userID int64) (discProfileSummary, bool) {
	var sum discProfileSummary
	sum.UserID = userID
	sum.Skills = []string{}
	var online, banned int
	var skillsRaw, deactivatedAt string
	err := s.db.QueryRow(`SELECT u.name,u.username,u.avatar_url,u.location,
		(u.last_seen<>'' AND u.last_seen>datetime('now','-5 minutes')),u.is_banned,u.deactivated_at,
		COALESCE(fp.headline,''),COALESCE(fp.about,''),COALESCE(fp.skills_json,'[]'),
		COALESCE((SELECT AVG(stars) FROM contract_reviews rv WHERE rv.reviewee_id=u.id),0),
		(SELECT COUNT(*) FROM contract_reviews rv WHERE rv.reviewee_id=u.id),
		(SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=u.id AND c.status IN ('completed','resolved')),
		COALESCE((SELECT MIN(price_kobo) FROM services sv WHERE sv.freelancer_id=u.id AND sv.status='active'),0),
		(SELECT COUNT(*) FROM services sv WHERE sv.freelancer_id=u.id AND sv.status='active'),
		(SELECT COUNT(*) FROM discovery_skill_endorsements e WHERE e.user_id=u.id),
		(SELECT COUNT(*) FROM discovery_recommendations rec WHERE rec.subject_id=u.id AND rec.status='visible'),
		(SELECT COUNT(*) FROM discovery_profile_views v WHERE v.profile_id=u.id)
		FROM users u LEFT JOIN freelancer_profiles fp ON fp.user_id=u.id WHERE u.id=?`, userID).
		Scan(&sum.Name, &sum.Username, &sum.AvatarURL, &sum.Location, &online, &banned, &deactivatedAt,
			&sum.Headline, &sum.About, &skillsRaw, &sum.RatingAvg, &sum.RatingCount,
			&sum.CompletedCount, &sum.MinPriceKobo, &sum.ActiveServices,
			&sum.Endorsements, &sum.Recommendations, &sum.ProfileViews)
	if err != nil || banned == 1 || deactivatedAt != "" {
		return sum, false
	}
	sum.Online = online == 1
	sum.Skills = parseSkills(skillsRaw)
	ex := s.discLoadExtras(userID, false)
	sum.Availability, sum.NextAvailable = ex.Availability, ex.NextAvailable
	sum.Languages, sum.Timezone, sum.LocalTime = ex.Languages, ex.Timezone, ex.LocalTime
	if rate, ok := s.discRepeatRate(userID)["repeatClientRate"].(float64); ok {
		sum.RepeatClientRate = rate
	}
	stats := s.discComputeResponseStats(userID)
	sum.ResponseLabel, sum.ResponseMedian = stats.Label, stats.MedianMinutes
	if score, ok := s.discCompleteness(userID)["score"].(int); ok {
		sum.Completeness = score
	}
	sum.PinnedPortfolio = s.discPinnedPortfolio(userID)
	return sum, true
}

func (s *Server) discCompare(w http.ResponseWriter, r *http.Request, user *User) {
	raw := strings.TrimSpace(r.URL.Query().Get("ids"))
	if raw == "" {
		fail(w, 400, "ids is required, e.g. ?ids=1,2,3")
		return
	}
	parts := strings.Split(raw, ",")
	if len(parts) < 2 || len(parts) > 4 {
		fail(w, 400, "compare 2 to 4 freelancers")
		return
	}
	seen := map[int64]bool{}
	out := []discProfileSummary{}
	for _, part := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			fail(w, 400, "ids must be unique positive user ids")
			return
		}
		seen[id] = true
		if !s.discVisibleTo(user, id) {
			fail(w, 404, "one of those users was not found")
			return
		}
		sum, ok := s.discSummarize(id)
		if !ok {
			fail(w, 404, "one of those users was not found")
			return
		}
		out = append(out, sum)
	}
	writeJSON(w, 200, map[string]any{"freelancers": out})
}

func (s *Server) discShareCard(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return
	}
	sum, found := s.discSummarize(id)
	if !found {
		fail(w, 404, "user not found")
		return
	}
	// No deep-link profile route exists in the SPA yet; ?profile= is the
	// stable share path for the coordinator to wire into App routing.
	profilePath := "/?profile=" + sum.Username
	if sum.Username == "" {
		profilePath = "/?profile=" + strconv.FormatInt(id, 10)
	}
	summary := sum.Name
	if sum.Headline != "" {
		summary += " — " + sum.Headline
	}
	if len(sum.Skills) > 0 {
		summary += " (" + strings.Join(sum.Skills, ", ") + ")"
	}
	if sum.RatingCount > 0 {
		summary += " · ★ " + strconv.FormatFloat(sum.RatingAvg, 'f', 1, 64) +
			" from " + strconv.Itoa(sum.RatingCount) + " review(s)"
	}
	summary += " on KudiCircle"
	writeJSON(w, 200, map[string]any{
		"userId": id, "name": sum.Name, "username": sum.Username,
		"avatarUrl": sum.AvatarURL, "headline": sum.Headline, "location": sum.Location,
		"skills": sum.Skills, "availability": sum.Availability,
		"ratingAvg": sum.RatingAvg, "ratingCount": sum.RatingCount,
		"completedCount": sum.CompletedCount, "profilePath": profilePath,
		"summary": summary, "shareText": summary,
	})
}

// --- 39 saved collections / folders ---

type discCollectionItem struct {
	ItemType  string `json:"itemType"` // user|service|job
	ItemID    int64  `json:"itemId"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle"`
	PriceKobo int64  `json:"priceKobo,omitempty"`
	CreatedAt string `json:"createdAt"`
}

type discCollection struct {
	ID        int64                `json:"id"`
	Name      string               `json:"name"`
	CreatedAt string               `json:"createdAt"`
	Items     []discCollectionItem `json:"items"`
}

func (s *Server) discResolveCollectionItem(viewer *User, itemType string, itemID int64, created string) (discCollectionItem, bool) {
	item := discCollectionItem{ItemType: itemType, ItemID: itemID, CreatedAt: created}
	switch itemType {
	case "user":
		if !s.discVisibleTo(viewer, itemID) {
			return item, false
		}
		var banned int
		var headline string
		if s.db.QueryRow(`SELECT u.name,u.username,u.is_banned,COALESCE(fp.headline,'')
			FROM users u LEFT JOIN freelancer_profiles fp ON fp.user_id=u.id WHERE u.id=?`, itemID).
			Scan(&item.Title, &item.Subtitle, &banned, &headline) != nil || banned == 1 {
			return item, false
		}
		if headline != "" {
			item.Subtitle = "@" + item.Subtitle + " · " + headline
		} else if item.Subtitle != "" {
			item.Subtitle = "@" + item.Subtitle
		}
	case "service":
		var ownerID int64
		if s.db.QueryRow(`SELECT sv.title,u.name,sv.price_kobo,sv.freelancer_id FROM services sv
			JOIN users u ON u.id=sv.freelancer_id
			WHERE sv.id=? AND sv.status='active' AND u.is_banned=0`, itemID).
			Scan(&item.Title, &item.Subtitle, &item.PriceKobo, &ownerID) != nil ||
			!s.discVisibleTo(viewer, ownerID) {
			return item, false
		}
	case "job":
		var ownerID int64
		if s.db.QueryRow(`SELECT j.title,u.name,j.budget_kobo,j.client_id FROM jobs j
			JOIN users u ON u.id=j.client_id
			WHERE j.id=? AND j.status='open' AND u.is_banned=0`, itemID).
			Scan(&item.Title, &item.Subtitle, &item.PriceKobo, &ownerID) != nil ||
			!s.discVisibleTo(viewer, ownerID) {
			return item, false
		}
	default:
		return item, false
	}
	return item, true
}

func (s *Server) discListCollections(w http.ResponseWriter, r *http.Request, user *User) {
	out := []discCollection{}
	rows, err := s.db.Query(`SELECT id,name,created_at FROM discovery_collections
		WHERE owner_id=? ORDER BY name_norm LIMIT 50`, user.ID)
	if err != nil {
		fail(w, 500, "could not load collections")
		return
	}
	for rows.Next() {
		var c discCollection
		if rows.Scan(&c.ID, &c.Name, &c.CreatedAt) == nil {
			c.Items = []discCollectionItem{}
			out = append(out, c)
		}
	}
	rows.Close()
	for i := range out {
		itemRows, err := s.db.Query(`SELECT item_type,item_id,created_at
			FROM discovery_collection_items WHERE collection_id=? ORDER BY created_at,item_type,item_id LIMIT 200`,
			out[i].ID)
		if err != nil {
			continue
		}
		for itemRows.Next() {
			var itemType, created string
			var itemID int64
			if itemRows.Scan(&itemType, &itemID, &created) != nil {
				continue
			}
			if item, ok := s.discResolveCollectionItem(user, itemType, itemID, created); ok {
				out[i].Items = append(out[i].Items, item)
			}
		}
		itemRows.Close()
	}
	writeJSON(w, 200, map[string]any{"collections": out})
}

func (s *Server) discCreateCollection(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 60 {
		fail(w, 400, "collection name is required (max 60 characters)")
		return
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM discovery_collections WHERE owner_id=?`, user.ID).Scan(&count)
	if count >= 50 {
		fail(w, 400, "you can have up to 50 collections")
		return
	}
	res, err := s.db.Exec(`INSERT INTO discovery_collections(owner_id,name,name_norm) VALUES(?,?,?)`,
		user.ID, in.Name, discNorm(in.Name))
	if err != nil {
		fail(w, 409, "a collection with that name already exists")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]any{"id": id, "name": in.Name})
}

// discOwnedCollection returns false (404) for missing or other-owned
// collections so existence is not leaked.
func (s *Server) discOwnedCollection(w http.ResponseWriter, r *http.Request, user *User) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 404, "collection not found")
		return 0, false
	}
	var owner int64
	if s.db.QueryRow(`SELECT owner_id FROM discovery_collections WHERE id=?`, id).Scan(&owner) != nil ||
		owner != user.ID {
		fail(w, 404, "collection not found")
		return 0, false
	}
	return id, true
}

func (s *Server) discDeleteCollection(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discOwnedCollection(w, r, user)
	if !ok {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM discovery_collections WHERE id=? AND owner_id=?`, id, user.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func discCollectionItemInput(w http.ResponseWriter, r *http.Request) (string, int64, bool) {
	itemType := discNorm(r.URL.Query().Get("itemType"))
	itemID, _ := strconv.ParseInt(r.URL.Query().Get("itemId"), 10, 64)
	if itemType == "" || itemID == 0 {
		var in struct {
			ItemType string `json:"itemType"`
			ItemID   int64  `json:"itemId"`
		}
		if err := readJSON(r, &in); err == nil {
			itemType, itemID = discNorm(in.ItemType), in.ItemID
		}
	}
	if (itemType != "user" && itemType != "service" && itemType != "job") || itemID <= 0 {
		fail(w, 400, "itemType must be user, service, or job, with a positive itemId")
		return "", 0, false
	}
	return itemType, itemID, true
}

func (s *Server) discAddCollectionItem(w http.ResponseWriter, r *http.Request, user *User) {
	collectionID, ok := s.discOwnedCollection(w, r, user)
	if !ok {
		return
	}
	itemType, itemID, ok := discCollectionItemInput(w, r)
	if !ok {
		return
	}
	if _, exists := s.discResolveCollectionItem(user, itemType, itemID, ""); !exists {
		fail(w, 404, "that item was not found or is no longer available")
		return
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM discovery_collection_items WHERE collection_id=?`,
		collectionID).Scan(&count)
	if count >= 200 {
		fail(w, 400, "a collection can hold up to 200 items")
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO discovery_collection_items(collection_id,item_type,item_id)
		VALUES(?,?,?)`, collectionID, itemType, itemID); err != nil {
		fail(w, 500, "could not save item")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) discRemoveCollectionItem(w http.ResponseWriter, r *http.Request, user *User) {
	collectionID, ok := s.discOwnedCollection(w, r, user)
	if !ok {
		return
	}
	itemType, itemID, ok := discCollectionItemInput(w, r)
	if !ok {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM discovery_collection_items
		WHERE collection_id=? AND item_type=? AND item_id=?`, collectionID, itemType, itemID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
