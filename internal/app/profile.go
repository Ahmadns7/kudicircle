package app

// Rich profile upgrade (backend): cover photo, headline, website, skills,
// languages, social links, pronouns, work/education, per-section privacy,
// profile completion, services/jobs/freelancer summary, media grid data and
// the owner's liked posts.
//
// Wiring: call s.migrateProfile() from migrate() (after migrateSecurity2,
// which adds privacy_visibility/deactivated_at, and after
// migrateFreelance/migrateMarket, which add freelancer_profiles +
// identity_verified) and s.registerProfileRoutes(mux) from Handler().
//
// Privacy model:
//   - Existing users.privacy_visibility ('public'|'friends'|'private'):
//     'friends' and 'private' both gate the rich profile to the owner and
//     accepted friends; anyone else gets a minimal restricted profile.
//   - Per-section privacy (profile_privacy_json) with keys
//     about/links/skills/work/media/services/wall and values
//     public|friends|only_me, enforced here server-side by blanking the
//     section's data for viewers who may not see it. The owner sees all.
//     Section mapping: about = bio/location/status/headline/pronouns,
//     links = website/socialLinks, skills = skills/languages,
//     work = work/education, media = media[]/mediaCount,
//     services = services[]/jobs[]/freelancer block/isFreelancer,
//     wall = postsCount (the wall tab). Wall comments themselves are
//     served by GET|POST /api/users/{id}/wall, which enforce the same
//     gates via wallAccess below (reading and posting alike).
//   - A block in either direction yields the minimal restricted profile.
//   - Banned/deactivated accounts 404 for everyone except an admin (the
//     owner cannot authenticate while banned/deactivated anyway).
//   - Another user's email is never included; the owner's own profile
//     includes it, matching GET /api/me.
//
// Money/test-mode code is untouched; priceKobo/budgetKobo are read-only
// copies of the existing service/job rows.

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

func (s *Server) migrateProfile() error {
	s.addColumn("users", "cover_url", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "headline", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "website", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "skills_json", "TEXT NOT NULL DEFAULT '[]'")
	s.addColumn("users", "languages_json", "TEXT NOT NULL DEFAULT '[]'")
	s.addColumn("users", "social_links_json", "TEXT NOT NULL DEFAULT '{}'")
	s.addColumn("users", "pronouns", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "work", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "education", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "profile_privacy_json", "TEXT NOT NULL DEFAULT '{}'")
	return nil
}

func (s *Server) registerProfileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/profiles/{username}", s.requireAuth(s.getProfileByUsername))
	mux.HandleFunc("GET /api/users/{id}/profile", s.requireAuth(s.getProfileByID))
	mux.HandleFunc("PATCH /api/me/profile", s.requireAuth(s.updateMyProfile))
	mux.HandleFunc("POST /api/me/cover", s.requireAuth(s.uploadCover))
	mux.HandleFunc("DELETE /api/me/cover", s.requireAuth(s.deleteCover))
	mux.HandleFunc("DELETE /api/me/avatar", s.requireAuth(s.deleteAvatar))
	mux.HandleFunc("GET /api/me/liked-posts", s.requireAuth(s.myLikedPosts))
}

// --- shapes ---

type profileCompletion struct {
	Percent int      `json:"percent"`
	Missing []string `json:"missing"`
}

type profileService struct {
	ID           int64  `json:"id"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	PriceKobo    int64  `json:"priceKobo"`
	DeliveryDays int    `json:"deliveryDays"`
	Status       string `json:"status"`
	Featured     bool   `json:"featured"`
}

type profileJob struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	BudgetKobo  int64  `json:"budgetKobo"`
	Status      string `json:"status"`
	Deadline    string `json:"deadline"`
}

type profileFreelancer struct {
	Headline       string  `json:"headline"`
	RatingAvg      float64 `json:"ratingAvg"`
	RatingCount    int     `json:"ratingCount"`
	CompletedCount int     `json:"completedCount"`
}

type richProfile struct {
	ID             int64              `json:"id"`
	Email          string             `json:"email,omitempty"`
	Name           string             `json:"name"`
	Bio            string             `json:"bio"`
	Location       string             `json:"location"`
	Status         string             `json:"status"`
	AvatarURL      string             `json:"avatarUrl"`
	CoverURL       string             `json:"coverUrl"`
	Online         bool               `json:"online"`
	IsAdmin        bool               `json:"isAdmin"`
	IsBanned       bool               `json:"isBanned,omitempty"`
	Username       string             `json:"username"`
	Headline       string             `json:"headline"`
	Website        string             `json:"website"`
	Skills         []string           `json:"skills"`
	Languages      []string           `json:"languages"`
	SocialLinks    map[string]string  `json:"socialLinks"`
	Pronouns       string             `json:"pronouns"`
	Work           string             `json:"work"`
	Education      string             `json:"education"`
	JoinedAt       string             `json:"joinedAt"`
	Friends        int                `json:"friends"`
	Followers      int                `json:"followers"`
	Following      int                `json:"following"`
	IsFollowing    bool               `json:"isFollowing"`
	FriendStatus   string             `json:"friendStatus"`
	PostsCount     int                `json:"postsCount"`
	MediaCount     int                `json:"mediaCount"`
	Services       []profileService   `json:"services"`
	Jobs           []profileJob       `json:"jobs"`
	IsFreelancer   bool               `json:"isFreelancer"`
	Freelancer     *profileFreelancer `json:"freelancer,omitempty"`
	Verified       bool               `json:"verified"`
	EmailVerified  bool               `json:"emailVerified"`
	Completion     profileCompletion  `json:"completion"`
	Privacy        map[string]string  `json:"privacy"`
	HiddenSections []string           `json:"hiddenSections"`
	Media          []Post             `json:"media"`
	IsMe           bool               `json:"isMe"`
	Restricted     bool               `json:"restricted"`
	// Badge gallery/chips + engagement (badges.go). Empty/nil on a
	// restricted profile. TopFan is the viewer→owner relationship.
	Badges     []badgeOut        `json:"badges"`
	TopFan     *topFanStatus     `json:"topFan,omitempty"`
	SocialStar *socialStarStatus `json:"socialStar,omitempty"`
	TopFans    []topFanEntry     `json:"topFans,omitempty"`
}

// profileRecord is the raw owner row before viewer-based blanking.
type profileRecord struct {
	id                int64
	email             string
	name              string
	bio               string
	location          string
	status            string
	avatarURL         string
	coverURL          string
	online            bool
	isAdmin           bool
	isBanned          bool
	username          string
	emailVerified     bool
	headline          string
	website           string
	skillsJSON        string
	languagesJSON     string
	socialLinksJSON   string
	pronouns          string
	work              string
	education         string
	privacyJSON       string
	privacyVisibility string
	deactivatedAt     string
	joinedAt          string
	identityVerified  bool
}

const profileSelect = `
SELECT u.id,u.email,u.name,u.bio,u.location,u.status,u.avatar_url,u.cover_url,
 (u.last_seen <> '' AND u.last_seen > datetime('now','-5 minutes')),
 u.is_admin,u.is_banned,u.username,u.email_verified,
 u.headline,u.website,u.skills_json,u.languages_json,u.social_links_json,
 u.pronouns,u.work,u.education,u.profile_privacy_json,
 u.privacy_visibility,u.deactivated_at,u.created_at,
 COALESCE((SELECT identity_verified FROM freelancer_profiles WHERE user_id=u.id),0)
FROM users u `

func scanProfileRecord(sc interface{ Scan(...any) error }) (profileRecord, error) {
	var rec profileRecord
	var online, admin, banned, emailVerified, identityVerified int
	err := sc.Scan(&rec.id, &rec.email, &rec.name, &rec.bio, &rec.location, &rec.status,
		&rec.avatarURL, &rec.coverURL, &online, &admin, &banned, &rec.username, &emailVerified,
		&rec.headline, &rec.website, &rec.skillsJSON, &rec.languagesJSON, &rec.socialLinksJSON,
		&rec.pronouns, &rec.work, &rec.education, &rec.privacyJSON,
		&rec.privacyVisibility, &rec.deactivatedAt, &rec.joinedAt, &identityVerified)
	rec.online, rec.isAdmin, rec.isBanned = online == 1, admin == 1, banned == 1
	rec.emailVerified, rec.identityVerified = emailVerified == 1, identityVerified == 1
	return rec, err
}

func (s *Server) profileRecordByID(id int64) (profileRecord, error) {
	return scanProfileRecord(s.db.QueryRow(profileSelect+`WHERE u.id=?`, id))
}

// --- privacy helpers ---

var profileSections = []string{"about", "links", "skills", "work", "media", "services", "wall"}

func defaultProfilePrivacy() map[string]string {
	out := make(map[string]string, len(profileSections))
	for _, section := range profileSections {
		out[section] = "public"
	}
	return out
}

func validProfilePrivacyValue(v string) bool {
	return v == "public" || v == "friends" || v == "only_me"
}

// parseProfilePrivacy merges stored JSON over the all-public defaults.
// Unknown keys/values in storage are ignored (never trusted as-is), so a
// corrupt row degrades to public defaults rather than breaking the read.
func parseProfilePrivacy(raw string) map[string]string {
	out := defaultProfilePrivacy()
	var stored map[string]string
	if json.Unmarshal([]byte(raw), &stored) != nil {
		return out
	}
	for _, section := range profileSections {
		if v, ok := stored[section]; ok && validProfilePrivacyValue(v) {
			out[section] = v
		}
	}
	return out
}

func parseProfileStringList(raw string) []string {
	out := []string{}
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return []string{}
	}
	return out
}

func parseProfileSocialLinks(raw string) map[string]string {
	out := map[string]string{}
	var stored map[string]string
	if json.Unmarshal([]byte(raw), &stored) != nil {
		return out
	}
	for key, value := range stored {
		if profileSocialKeys[key] && value != "" {
			out[key] = value
		}
	}
	return out
}

// canSeeProfileSection reports whether viewer may see a section whose
// privacy is value. isMe always sees everything; 'friends' requires an
// accepted friendship (pending requests do not count).
func canSeeProfileSection(isMe bool, friendStatus, value string) bool {
	if isMe || value == "public" {
		return true
	}
	return value == "friends" && friendStatus == "accepted"
}

// wallAccess gates GET|POST /api/users/{id}/wall with the same semantics
// buildRichProfile applies to the wall section, so the comments endpoint
// cannot be used to bypass profile privacy. Posting requires the same
// access as reading (an only_me wall accepts posts from the owner only).
// Returns 0 when access is allowed, otherwise the HTTP status to fail
// with: 404 when the owner does not exist or must not be revealed to
// this viewer (banned/deactivated and viewer is neither owner nor
// admin, matching the profile), 403 when the owner exists for this
// viewer (the profile endpoint already shows them a restricted header)
// but the wall itself is closed to them: a block in either direction,
// non-public privacy_visibility without an accepted friendship, or a
// wall section privacy the viewer does not satisfy. Admins get no
// bypass beyond the banned/deactivated rule, exactly as in
// buildRichProfile.
func (s *Server) wallAccess(viewer *User, ownerID int64) int {
	var banned int
	var deactivatedAt, visibility, privacyJSON string
	err := s.db.QueryRow(`SELECT is_banned,deactivated_at,privacy_visibility,profile_privacy_json
		FROM users WHERE id=?`, ownerID).
		Scan(&banned, &deactivatedAt, &visibility, &privacyJSON)
	if err != nil {
		return 404
	}
	if viewer.ID == ownerID {
		return 0
	}
	if (banned == 1 || deactivatedAt != "") && !viewer.IsAdmin {
		return 404
	}
	if s.eitherBlocked(viewer.ID, ownerID) {
		return 403
	}
	friendStatus := s.friendStatus(viewer.ID, ownerID)
	if visibility != "public" && friendStatus != "accepted" {
		// 'friends' and 'private' visibility both gate to accepted friends.
		return 403
	}
	if !canSeeProfileSection(false, friendStatus, parseProfilePrivacy(privacyJSON)["wall"]) {
		return 403
	}
	return 0
}

// checkWallAccess writes the wallAccess failure (if any) and reports
// whether the handler may proceed.
func (s *Server) checkWallAccess(w http.ResponseWriter, viewer *User, ownerID int64) bool {
	switch s.wallAccess(viewer, ownerID) {
	case 0:
		return true
	case 404:
		fail(w, 404, "user not found")
	default:
		fail(w, 403, "you cannot access this wall")
	}
	return false
}

// --- profile assembly ---

const (
	profileMediaCap    = 60
	profileServicesCap = 50
	profileJobsCap     = 50
)

// buildRichProfile assembles the viewer-specific profile. found=false
// means the owner does not exist or must 404 for this viewer
// (banned/deactivated and viewer is neither admin nor owner).
func (s *Server) buildRichProfile(viewer *User, rec profileRecord) (richProfile, bool) {
	isMe := viewer.ID == rec.id
	if (rec.isBanned || rec.deactivatedAt != "") && !isMe && !viewer.IsAdmin {
		return richProfile{}, false
	}
	friendStatus := s.friendStatus(viewer.ID, rec.id)
	privacy := parseProfilePrivacy(rec.privacyJSON)

	// Minimal restricted profile: identity header only, no cover, no
	// counts, no contact/about data, no actual privacy settings.
	restricted := func() richProfile {
		hiddenPrivacy := make(map[string]string, len(profileSections))
		for _, section := range profileSections {
			hiddenPrivacy[section] = "only_me"
		}
		return richProfile{
			ID: rec.id, Name: rec.name, Username: rec.username, AvatarURL: rec.avatarURL,
			Skills: []string{}, Languages: []string{}, SocialLinks: map[string]string{},
			FriendStatus:   friendStatus,
			Services:       []profileService{},
			Jobs:           []profileJob{},
			Completion:     profileCompletion{Percent: 0, Missing: []string{}},
			Privacy:        hiddenPrivacy,
			HiddenSections: append([]string{}, profileSections...),
			Media:          []Post{},
			Badges:         []badgeOut{},
			IsMe:           isMe,
			Restricted:     true,
		}
	}

	if !isMe && s.eitherBlocked(viewer.ID, rec.id) {
		return restricted(), true
	}
	if !isMe && rec.privacyVisibility != "public" && friendStatus != "accepted" {
		// 'friends' and 'private' visibility both gate to accepted friends.
		return restricted(), true
	}

	hidden := []string{}
	visible := map[string]bool{}
	for _, section := range profileSections {
		visible[section] = canSeeProfileSection(isMe, friendStatus, privacy[section])
		if !visible[section] {
			hidden = append(hidden, section)
		}
	}

	p := richProfile{
		ID: rec.id, Name: rec.name, AvatarURL: rec.avatarURL, CoverURL: rec.coverURL,
		Online: rec.online, IsAdmin: rec.isAdmin, Username: rec.username,
		JoinedAt: rec.joinedAt, FriendStatus: friendStatus,
		Verified: rec.identityVerified, EmailVerified: rec.emailVerified,
		Skills: []string{}, Languages: []string{}, SocialLinks: map[string]string{},
		Services: []profileService{}, Jobs: []profileJob{}, Media: []Post{},
		Badges:  []badgeOut{},
		Privacy: privacy, HiddenSections: hidden, IsMe: isMe,
	}
	if rec.isBanned {
		p.IsBanned = true
	}
	if isMe {
		p.Email = rec.email
	}
	if visible["about"] {
		p.Bio, p.Location, p.Status = rec.bio, rec.location, rec.status
		p.Headline, p.Pronouns = rec.headline, rec.pronouns
	}
	if visible["links"] {
		p.Website = rec.website
		p.SocialLinks = parseProfileSocialLinks(rec.socialLinksJSON)
	}
	if visible["skills"] {
		p.Skills = parseProfileStringList(rec.skillsJSON)
		p.Languages = parseProfileStringList(rec.languagesJSON)
	}
	if visible["work"] {
		p.Work, p.Education = rec.work, rec.education
	}

	_ = s.db.QueryRow(`SELECT COUNT(*) FROM friendships WHERE status='accepted'
		AND (requester_id=? OR addressee_id=?)`, rec.id, rec.id).Scan(&p.Friends)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE followee_id=?`, rec.id).Scan(&p.Followers)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE follower_id=?`, rec.id).Scan(&p.Following)
	var following int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows WHERE follower_id=? AND followee_id=?`,
		viewer.ID, rec.id).Scan(&following)
	p.IsFollowing = following > 0

	if visible["wall"] {
		args := append([]any{rec.id}, visibleArgs(viewer.ID)...)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM posts p WHERE p.author_id=? AND `+visibleClause, args...).
			Scan(&p.PostsCount)
	}
	if visible["media"] {
		args := append([]any{rec.id}, visibleArgs(viewer.ID)...)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM posts p WHERE p.author_id=? AND (p.image_url<>'' OR p.video_url<>'') AND `+visibleClause, args...).
			Scan(&p.MediaCount)
		posts, err := s.fetchPosts(viewer,
			`WHERE p.author_id=? AND (p.image_url<>'' OR p.video_url<>'') AND `+visibleClause, args...)
		if err == nil && posts != nil {
			if len(posts) > profileMediaCap {
				posts = posts[:profileMediaCap]
			}
			p.Media = posts
		}
	}
	if visible["services"] {
		p.Services = s.profileServices(rec.id, isMe)
		p.Jobs = s.profileJobs(rec.id, isMe)
		if freelancer, ok := s.profileFreelancerSummary(rec.id); ok {
			p.IsFreelancer = true
			p.Freelancer = freelancer
		}
	}

	p.Completion = profileCompletionFor(p)
	return p, true
}

// profileCompletionFor scores the fields as visible to this viewer, so a
// hidden section's contents are never revealed through the missing list.
// For the owner (who sees everything) this is the true completion.
func profileCompletionFor(p richProfile) profileCompletion {
	checks := []struct {
		key  string
		done bool
	}{
		{"avatar", p.AvatarURL != ""},
		{"cover", p.CoverURL != ""},
		{"bio", p.Bio != ""},
		{"headline", p.Headline != ""},
		{"location", p.Location != ""},
		{"website", p.Website != ""},
		{"skills", len(p.Skills) > 0},
		{"languages", len(p.Languages) > 0},
		{"socialLinks", len(p.SocialLinks) > 0},
		{"work", p.Work != ""},
		{"education", p.Education != ""},
		{"emailVerified", p.EmailVerified},
	}
	missing := []string{}
	done := 0
	for _, check := range checks {
		if check.done {
			done++
		} else {
			missing = append(missing, check.key)
		}
	}
	return profileCompletion{Percent: done * 100 / len(checks), Missing: missing}
}

func (s *Server) profileServices(ownerID int64, isMe bool) []profileService {
	where := `WHERE freelancer_id=?`
	if !isMe {
		where += ` AND status='active'`
	}
	rows, err := s.db.Query(`SELECT id,title,description,price_kobo,delivery_days,status,
		(featured_until<>'' AND featured_until>datetime('now'))
		FROM services `+where+` ORDER BY id DESC LIMIT ?`, ownerID, profileServicesCap)
	if err != nil {
		return []profileService{}
	}
	defer rows.Close()
	out := []profileService{}
	for rows.Next() {
		var sv profileService
		var featured int
		if rows.Scan(&sv.ID, &sv.Title, &sv.Description, &sv.PriceKobo,
			&sv.DeliveryDays, &sv.Status, &featured) == nil {
			sv.Featured = featured == 1
			out = append(out, sv)
		}
	}
	return out
}

func (s *Server) profileJobs(ownerID int64, isMe bool) []profileJob {
	where := `WHERE client_id=?`
	if !isMe {
		where += ` AND status='open'`
	}
	rows, err := s.db.Query(`SELECT id,title,description,budget_kobo,status,deadline
		FROM jobs `+where+` ORDER BY id DESC LIMIT ?`, ownerID, profileJobsCap)
	if err != nil {
		return []profileJob{}
	}
	defer rows.Close()
	out := []profileJob{}
	for rows.Next() {
		var j profileJob
		if rows.Scan(&j.ID, &j.Title, &j.Description, &j.BudgetKobo, &j.Status, &j.Deadline) == nil {
			out = append(out, j)
		}
	}
	return out
}

func (s *Server) profileFreelancerSummary(ownerID int64) (*profileFreelancer, bool) {
	var f profileFreelancer
	err := s.db.QueryRow(`SELECT fp.headline,
		COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),0),
		(SELECT COUNT(*) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),
		(SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=fp.user_id AND c.status IN ('completed','resolved'))
		FROM freelancer_profiles fp WHERE fp.user_id=?`, ownerID).
		Scan(&f.Headline, &f.RatingAvg, &f.RatingCount, &f.CompletedCount)
	if err != nil {
		return nil, false
	}
	return &f, true
}

func (s *Server) writeRichProfile(w http.ResponseWriter, viewer *User, rec profileRecord) {
	profile, found := s.buildRichProfile(viewer, rec)
	if !found {
		fail(w, 404, "user not found")
		return
	}
	if !profile.Restricted {
		// Populated here, not in buildRichProfile: badgesForUser reads
		// profile completion via buildRichProfile, so filling badges
		// inside it would recurse.
		settings := s.loadBadgeSettings()
		profile.Badges = s.badgesForUser(rec.id)
		social := s.engagementSummaryFor(rec.id, settings).social
		profile.SocialStar = &social
		profile.TopFans = s.topFansOf(rec.id, 3, settings)
		if viewer.ID != rec.id {
			topFan := s.topFanStatusFor(viewer.ID, rec.id, settings)
			profile.TopFan = &topFan
		}
	}
	writeJSON(w, 200, profile)
}

func (s *Server) getProfileByID(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	rec, err := s.profileRecordByID(id)
	if err != nil {
		fail(w, 404, "user not found")
		return
	}
	s.writeRichProfile(w, user, rec)
}

func (s *Server) getProfileByUsername(w http.ResponseWriter, r *http.Request, user *User) {
	username := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(r.PathValue("username"), "@")))
	if !usernameRe.MatchString(username) {
		fail(w, 404, "user not found")
		return
	}
	rec, err := scanProfileRecord(s.db.QueryRow(profileSelect+`WHERE lower(u.username)=?`, username))
	if err != nil {
		fail(w, 404, "user not found")
		return
	}
	s.writeRichProfile(w, user, rec)
}

// --- PATCH /api/me/profile ---

var profileSocialKeys = map[string]bool{
	"x": true, "instagram": true, "linkedin": true, "github": true,
	"facebook": true, "youtube": true, "tiktok": true, "whatsapp": true,
}

// validateProfileURL accepts only absolute http/https URLs with a real
// host: no credentials, no javascript:/data:/other schemes, no bare
// hostnames without a dot, no underscores or empty labels. Empty input
// is valid and means "clear the link". Returns the trimmed URL.
func validateProfileURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	if len(raw) > 500 || strings.ContainsAny(raw, " \t\r\n\\") {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" {
		return "", false
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return "", false
	}
	host := u.Hostname()
	if host == "" || strings.Contains(host, "_") {
		return "", false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", false
		}
	}
	if ip := net.ParseIP(host); ip != nil {
		return raw, true
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return "", false
			}
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return "", false
	}
	for _, c := range tld {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return "", false
		}
	}
	return raw, true
}

// cleanProfileList trims, dedupes case-insensitively and enforces the
// item-count cap and per-item length. Empty items are rejected.
func cleanProfileList(in []string, maxItems, maxItemRunes int) ([]string, bool) {
	seen := map[string]bool{}
	out := []string{}
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" || utf8.RuneCountInString(item) > maxItemRunes {
			return nil, false
		}
		if key := strings.ToLower(item); !seen[key] {
			seen[key] = true
			out = append(out, item)
		}
	}
	if len(out) > maxItems {
		return nil, false
	}
	return out, true
}

func profileFieldOK(value string, maxRunes int) bool {
	return utf8.RuneCountInString(value) <= maxRunes
}

func (s *Server) updateMyProfile(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Name        *string            `json:"name"`
		Bio         *string            `json:"bio"`
		Location    *string            `json:"location"`
		Status      *string            `json:"status"`
		Username    *string            `json:"username"`
		Headline    *string            `json:"headline"`
		Website     *string            `json:"website"`
		Skills      *[]string          `json:"skills"`
		Languages   *[]string          `json:"languages"`
		SocialLinks *map[string]string `json:"socialLinks"`
		Pronouns    *string            `json:"pronouns"`
		Work        *string            `json:"work"`
		Education   *string            `json:"education"`
		Privacy     *map[string]string `json:"privacy"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	rec, err := s.profileRecordByID(user.ID)
	if err != nil {
		fail(w, 404, "user not found")
		return
	}

	// Start from current values; only provided fields change (PATCH).
	name, bio, location, status, username := rec.name, rec.bio, rec.location, rec.status, rec.username
	headline, website, pronouns, work, education := rec.headline, rec.website, rec.pronouns, rec.work, rec.education
	skills := parseProfileStringList(rec.skillsJSON)
	languages := parseProfileStringList(rec.languagesJSON)
	socialLinks := parseProfileSocialLinks(rec.socialLinksJSON)
	privacy := parseProfilePrivacy(rec.privacyJSON)

	apply := func(dst *string, src *string, maxRunes int, label string) bool {
		if src == nil {
			return true
		}
		value := strings.TrimSpace(*src)
		if !profileFieldOK(value, maxRunes) {
			fail(w, 400, label+" is too long")
			return false
		}
		*dst = value
		return true
	}
	if !apply(&name, in.Name, 80, "name") || !apply(&bio, in.Bio, 500, "bio") ||
		!apply(&location, in.Location, 120, "location") || !apply(&status, in.Status, 100, "status") ||
		!apply(&headline, in.Headline, 120, "headline") || !apply(&pronouns, in.Pronouns, 40, "pronouns") ||
		!apply(&work, in.Work, 160, "work") || !apply(&education, in.Education, 160, "education") {
		return
	}
	if name == "" {
		fail(w, 400, "name is required")
		return
	}
	if in.Username != nil {
		candidate := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(*in.Username, "@")))
		if candidate != "" {
			username = candidate
		}
	}
	if !usernameRe.MatchString(username) {
		fail(w, 400, "username must be 3-30 lowercase letters, numbers, or underscores")
		return
	}
	if username != rec.username {
		// Same reserved/brand/taken/similar guard as signup and PATCH /api/me.
		if problem := s.usernameGuardProblem(username, user.ID); problem != "" {
			fail(w, 409, problem)
			return
		}
	}
	if in.Website != nil {
		cleaned, ok := validateProfileURL(*in.Website)
		if !ok {
			fail(w, 400, "website must be a valid http(s) URL")
			return
		}
		website = cleaned
	}
	if in.Skills != nil {
		cleaned, ok := cleanProfileList(*in.Skills, 20, 40)
		if !ok {
			fail(w, 400, "up to 20 skills, each 40 characters or fewer")
			return
		}
		skills = cleaned
	}
	if in.Languages != nil {
		cleaned, ok := cleanProfileList(*in.Languages, 10, 40)
		if !ok {
			fail(w, 400, "up to 10 languages, each 40 characters or fewer")
			return
		}
		languages = cleaned
	}
	if in.SocialLinks != nil {
		// Provided map replaces the stored one; empty values drop a key.
		cleaned := map[string]string{}
		for key, value := range *in.SocialLinks {
			key = strings.ToLower(strings.TrimSpace(key))
			if !profileSocialKeys[key] {
				fail(w, 400, "unsupported social link: "+key)
				return
			}
			if strings.TrimSpace(value) == "" {
				continue
			}
			cleanedURL, ok := validateProfileURL(value)
			if !ok {
				fail(w, 400, key+" link must be a valid http(s) URL")
				return
			}
			cleaned[key] = cleanedURL
		}
		socialLinks = cleaned
	}
	if in.Privacy != nil {
		// Provided map merges over current settings (partial updates ok).
		for key, value := range *in.Privacy {
			key = strings.ToLower(strings.TrimSpace(key))
			value = strings.ToLower(strings.TrimSpace(value))
			known := false
			for _, section := range profileSections {
				if key == section {
					known = true
					break
				}
			}
			if !known || !validProfilePrivacyValue(value) {
				fail(w, 400, "privacy sections are about/links/skills/work/media/services/wall with values public, friends, or only_me")
				return
			}
			privacy[key] = value
		}
	}

	skillsJSON, _ := json.Marshal(skills)
	languagesJSON, _ := json.Marshal(languages)
	socialJSON, _ := json.Marshal(socialLinks)
	privacyJSON, _ := json.Marshal(privacy)
	if _, err := s.db.Exec(`UPDATE users SET name=?,bio=?,location=?,status=?,username=?,
		headline=?,website=?,skills_json=?,languages_json=?,social_links_json=?,
		pronouns=?,work=?,education=?,profile_privacy_json=? WHERE id=?`,
		name, bio, location, status, username, headline, website,
		string(skillsJSON), string(languagesJSON), string(socialJSON),
		pronouns, work, education, string(privacyJSON), user.ID); err != nil {
		fail(w, 500, "could not update profile")
		return
	}
	updated, err := s.profileRecordByID(user.ID)
	if err != nil {
		fail(w, 500, "could not update profile")
		return
	}
	s.writeRichProfile(w, user, updated)
}

// --- cover / avatar removal ---

func (s *Server) uploadCover(w http.ResponseWriter, r *http.Request, user *User) {
	url, ok := s.saveUpload(w, r, user, "cover")
	if !ok {
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET cover_url=? WHERE id=?`, url, user.ID); err != nil {
		fail(w, 500, "could not save cover")
		return
	}
	rec, err := s.profileRecordByID(user.ID)
	if err != nil {
		fail(w, 500, "could not load profile")
		return
	}
	s.writeRichProfile(w, user, rec)
}

func (s *Server) deleteCover(w http.ResponseWriter, r *http.Request, user *User) {
	s.clearProfileImage(w, user, "cover_url")
}

func (s *Server) deleteAvatar(w http.ResponseWriter, r *http.Request, user *User) {
	s.clearProfileImage(w, user, "avatar_url")
}

// clearProfileImage blanks one image column (cover_url|avatar_url, both
// internal constants, never user input) and returns the rich profile.
// The uploaded file itself is left in place, matching avatar replacement.
func (s *Server) clearProfileImage(w http.ResponseWriter, user *User, column string) {
	if column != "cover_url" && column != "avatar_url" {
		fail(w, 500, "could not update profile")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET `+column+`='' WHERE id=?`, user.ID); err != nil {
		fail(w, 500, "could not update profile")
		return
	}
	rec, err := s.profileRecordByID(user.ID)
	if err != nil {
		fail(w, 500, "could not load profile")
		return
	}
	s.writeRichProfile(w, user, rec)
}

// --- liked posts (own profile Likes tab) ---

func (s *Server) myLikedPosts(w http.ResponseWriter, r *http.Request, user *User) {
	// Only the caller's own likes, and only posts still visible to them
	// (audience + moderation) via the shared visibleClause.
	s.queryPosts(w, user,
		`WHERE EXISTS(SELECT 1 FROM likes l WHERE l.post_id=p.id AND l.user_id=?) AND `+visibleClause,
		append([]any{user.ID}, visibleArgs(user.ID)...)...)
}
