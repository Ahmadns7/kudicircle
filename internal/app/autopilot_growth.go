package app

// Autopilot growth slice A: public SEO APIs + server-rendered SEO pages,
// weekly jobs-digest email opt-in, and skill-based job-match alerts.
//
// Routes (wired by the caller via registerAutopilotGrowthRoutes):
//
//	GET  /api/public/freelancers              no auth, privacy-filtered
//	GET  /api/public/freelancers/{username}   no auth, 404 if not public
//	GET  /api/public/services                 no auth, active only
//	GET  /api/public/services/{id}            no auth, 404 if not public
//	GET  /api/public/testimonials             real contract reviews only
//	GET  /api/public/sitemap-data             paths for sitemap generation
//	GET  /freelancers/{username}              server-rendered SEO HTML
//	GET  /services/{id}                       server-rendered SEO HTML
//	GET  /api/me/jobs-digest                  auth, opt-in state
//	PUT  /api/me/jobs-digest                  auth, {enabled}
//	POST /api/admin/jobs-digest/run           admin, {force}
//	GET  /api/me/job-matches                  auth, scored by skill overlap
//	POST /api/me/job-matches/scan             auth, notify new matches
//	GET  /api/me/job-alerts                   auth, opt-in state
//	PUT  /api/me/job-alerts                   auth, {enabled}
//
// Privacy rule for everything public (agPublicUser): banned, deactivated,
// test (is_test=1) and demo accounts are excluded — demo accounts are the
// seed.go ones, identified exactly as listUsers does (email
// *@demo.kudicircle.local or username demo_*). Unlike the landing page,
// which deliberately keeps labelled Demo profiles visible, these SEO
// surfaces exclude demo content so search engines never index it.
// Accounts that set privacy_visibility<>'public' or
// privacy_discoverable=0 are also excluded: opting out of discovery must
// not be overridden by an unauthenticated SEO endpoint. Email addresses
// are never selected into any public projection.
//
// Schema: jobs_digest_prefs, job_alert_prefs, job_match_alerts. Created
// lazily/idempotently by agEnsureSchema (checked via sqlite_master on
// each relevant call, so it works per-database without a package-level
// sync.Once, which would break across the many test servers). The caller
// may also add migrateAutopilotGrowth to the migrate() list; both paths
// run the same CREATE TABLE IF NOT EXISTS DDL.
//
// Decisions worth knowing:
//   - Testimonials are ONLY real contract_reviews rows with a non-empty
//     body and stars>=4, reviewer and reviewee both public; each entry is
//     labelled source="contract". Nothing is fabricated or seeded.
//   - Jobs digest: opt-in, verified email only, max 200 recipients/run
//     (oldest last_sent_at first so the cap rotates), skipped if sent
//     <6 days ago unless force. If SMTP is unconfigured
//     (sendPlainEmailFn returns sent=false) or sending fails, the user
//     counts as skipped and last_sent_at is NOT updated, so the next run
//     retries instead of silently dropping a week. Empty digests (no
//     open jobs) are likewise skipped without touching last_sent_at.
//   - Job alerts: opt-in, default OFF. GET /api/me/job-matches always
//     works; scan only notifies when enabled, deduped forever per
//     (user, job) via job_match_alerts, at most 20 notifications/scan.
//     A match suppressed by notification prefs/blocks still counts as
//     seen (the dedupe row is written first) so re-enabling prefs later
//     does not unleash a backlog.

import (
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- schema (lazy, idempotent) ---

const agSchemaDDL = `
CREATE TABLE IF NOT EXISTS jobs_digest_prefs(
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  enabled INTEGER NOT NULL DEFAULT 0,
  last_sent_at TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS job_alert_prefs(
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  enabled INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS job_match_alerts(
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id, job_id)
);
CREATE INDEX IF NOT EXISTS idx_job_match_alerts_job ON job_match_alerts(job_id);`

// migrateAutopilotGrowth is the optional migrate()-list hook; the lazy
// agEnsureSchema below makes it unnecessary but harmless to wire.
func (s *Server) migrateAutopilotGrowth() error {
	_, err := s.db.Exec(agSchemaDDL)
	return err
}

// agEnsureSchema creates this slice's tables if they are missing. The
// sqlite_master probe is a cheap read; DDL only runs on first use per
// database. Concurrent first uses serialise on SQLite's write lock
// (busy_timeout is set in the DSN) and IF NOT EXISTS makes them safe.
func (s *Server) agEnsureSchema() {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type='table' AND name IN ('jobs_digest_prefs','job_alert_prefs','job_match_alerts')`).
		Scan(&n); err == nil && n == 3 {
		return
	}
	if _, err := s.db.Exec(agSchemaDDL); err != nil {
		log.Printf("[autopilot-growth] schema init failed: %v", err)
	}
}

func (s *Server) registerAutopilotGrowthRoutes(mux *http.ServeMux) {
	s.agEnsureSchema()
	// 1. Public SEO APIs (no auth).
	mux.HandleFunc("GET /api/public/freelancers", s.agPublicFreelancers)
	mux.HandleFunc("GET /api/public/freelancers/{username}", s.agPublicFreelancerDetail)
	mux.HandleFunc("GET /api/public/services", s.agPublicServices)
	mux.HandleFunc("GET /api/public/services/{id}", s.agPublicServiceDetail)
	mux.HandleFunc("GET /api/public/testimonials", s.agPublicTestimonials)
	mux.HandleFunc("GET /api/public/sitemap-data", s.agPublicSitemapData)
	// Server-rendered SEO HTML. These specific patterns win over the
	// SPA static handler on "/" in the same mux.
	mux.HandleFunc("GET /freelancers/{username}", s.agFreelancerSEOPage)
	mux.HandleFunc("GET /services/{id}", s.agServiceSEOPage)
	// 3. Weekly jobs digest.
	mux.HandleFunc("GET /api/me/jobs-digest", s.requireAuth(s.agGetJobsDigest))
	mux.HandleFunc("PUT /api/me/jobs-digest", s.requireAuth(s.agPutJobsDigest))
	mux.HandleFunc("POST /api/admin/jobs-digest/run", s.requireAdmin(s.agAdminRunJobsDigest))
	// 9. Job matching alerts by skills.
	mux.HandleFunc("GET /api/me/job-matches", s.requireAuth(s.agMyJobMatches))
	mux.HandleFunc("POST /api/me/job-matches/scan", s.requireAuth(s.agScanJobMatches))
	mux.HandleFunc("GET /api/me/job-alerts", s.requireAuth(s.agGetJobAlerts))
	mux.HandleFunc("PUT /api/me/job-alerts", s.requireAuth(s.agPutJobAlerts))
}

// --- shared helpers ---

// agPublicUser is the public-visibility rule for a users row under the
// given alias. See the file header for the reasoning.
func agPublicUser(alias string) string {
	return alias + ".is_banned=0 AND " + alias + ".is_test=0 AND " + alias + ".deactivated_at=''" +
		" AND lower(" + alias + ".email) NOT LIKE '%@demo.kudicircle.local'" +
		" AND lower(" + alias + ".username) NOT LIKE 'demo\\_%' ESCAPE '\\'" +
		" AND " + alias + ".privacy_visibility='public' AND " + alias + ".privacy_discoverable=1"
}

// agMarketplaceUser is the looser rule for job posters shown to signed-in
// users (digest/matches), matching publicJobs: banned/deactivated/test/
// demo excluded, profile-privacy settings do not hide a posted job.
func agMarketplaceUser(alias string) string {
	return alias + ".is_banned=0 AND " + alias + ".is_test=0 AND " + alias + ".deactivated_at=''" +
		" AND lower(" + alias + ".email) NOT LIKE '%@demo.kudicircle.local'" +
		" AND lower(" + alias + ".username) NOT LIKE 'demo\\_%' ESCAPE '\\'"
}

func agLimitParam(r *http.Request, def, max int) int {
	n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// agPublicRateLimit mirrors publicJobs: 120 req/min/IP per surface.
func (s *Server) agPublicRateLimit(w http.ResponseWriter, r *http.Request, class string) bool {
	if !s.rateLimitAuth(class+":"+s.clientIP(r), 120, time.Minute) {
		fail(w, 429, "too many requests, please wait a moment")
		return false
	}
	return true
}

func agPublicCache(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
}

// --- 1. public freelancers ---

type agPublicFreelancer struct {
	UserID         int64           `json:"userId"`
	Name           string          `json:"name"`
	Username       string          `json:"username"`
	AvatarURL      string          `json:"avatarUrl"`
	Location       string          `json:"location"`
	Headline       string          `json:"headline"`
	About          string          `json:"about"`
	Skills         []string        `json:"skills"`
	Availability   string          `json:"availability"`
	RatingAvg      float64         `json:"ratingAvg"`
	RatingCount    int             `json:"ratingCount"`
	CompletedCount int             `json:"completedCount"`
	PortfolioCount int             `json:"portfolioCount"`
	ProfilePath    string          `json:"profilePath"`
	UpdatedAt      string          `json:"updatedAt"`
	Portfolio      []portfolioItem `json:"portfolio,omitempty"`
	Services       []agPublicSvc   `json:"services,omitempty"`
	Reviews        []agTestimonial `json:"reviews,omitempty"`
}

// agFreelancerSelect never selects email. Rating/completed aggregates
// only count reviews/contracts whose other party is not test/banned/demo
// is NOT applied here (aggregate over the freelancer's own record, same
// as freelancerSelect); testimonial bodies get the stricter treatment.
const agFreelancerSelect = `
SELECT fp.user_id,u.name,u.username,u.avatar_url,u.location,
 fp.headline,fp.about,fp.skills_json,fp.availability,fp.updated_at,
 COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),0),
 (SELECT COUNT(*) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),
 (SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=fp.user_id AND c.status IN ('completed','resolved')),
 (SELECT COUNT(*) FROM portfolio_items p WHERE p.user_id=fp.user_id)
FROM freelancer_profiles fp JOIN users u ON u.id=fp.user_id `

func agScanFreelancer(sc interface{ Scan(...any) error }) (agPublicFreelancer, error) {
	var f agPublicFreelancer
	var skills string
	err := sc.Scan(&f.UserID, &f.Name, &f.Username, &f.AvatarURL, &f.Location,
		&f.Headline, &f.About, &skills, &f.Availability, &f.UpdatedAt,
		&f.RatingAvg, &f.RatingCount, &f.CompletedCount, &f.PortfolioCount)
	f.Skills = parseSkills(skills)
	if f.Username != "" {
		f.ProfilePath = "/freelancers/" + url.PathEscape(f.Username)
	}
	return f, err
}

func (s *Server) agPublicFreelancers(w http.ResponseWriter, r *http.Request) {
	if !s.agPublicRateLimit(w, r, "public-freelancers") {
		return
	}
	rows, err := s.db.Query(agFreelancerSelect+`WHERE `+agPublicUser("u")+` AND u.username<>''
		ORDER BY (SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=fp.user_id AND c.status IN ('completed','resolved')) DESC,
		 COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),0) DESC,
		 fp.updated_at DESC
		LIMIT ?`, agLimitParam(r, 50, 100))
	if err != nil {
		fail(w, 500, "could not load freelancers")
		return
	}
	defer rows.Close()
	out := []agPublicFreelancer{}
	for rows.Next() {
		if f, err := agScanFreelancer(rows); err == nil {
			out = append(out, f)
		}
	}
	agPublicCache(w)
	writeJSON(w, 200, map[string]any{"freelancers": out})
}

// agLoadPublicFreelancer resolves a username to a public freelancer with
// portfolio, active services and contract reviews attached. ok=false for
// unknown, test, demo, banned, deactivated or non-public accounts alike,
// so callers can answer a uniform 404.
func (s *Server) agLoadPublicFreelancer(username string) (agPublicFreelancer, bool) {
	username = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(username, "@")))
	if username == "" || len(username) > 64 {
		return agPublicFreelancer{}, false
	}
	f, err := agScanFreelancer(s.db.QueryRow(agFreelancerSelect+
		`WHERE lower(u.username)=? AND `+agPublicUser("u"), username))
	if err != nil {
		return agPublicFreelancer{}, false
	}
	f.Portfolio = []portfolioItem{}
	if rows, err := s.db.Query(`SELECT id,title,description,image_url,link_url
		FROM portfolio_items WHERE user_id=? ORDER BY sort,id LIMIT 12`, f.UserID); err == nil {
		for rows.Next() {
			var p portfolioItem
			if rows.Scan(&p.ID, &p.Title, &p.Description, &p.ImageURL, &p.LinkURL) == nil {
				f.Portfolio = append(f.Portfolio, p)
			}
		}
		rows.Close()
	}
	f.Services = s.agQueryPublicServices(`WHERE sv.freelancer_id=? AND sv.status='active' AND `+agPublicUser("u"), 24, f.UserID)
	f.Reviews = s.agQueryTestimonials(`AND r.reviewee_id=?`, 20, f.UserID)
	return f, true
}

func (s *Server) agPublicFreelancerDetail(w http.ResponseWriter, r *http.Request) {
	if !s.agPublicRateLimit(w, r, "public-freelancer") {
		return
	}
	f, ok := s.agLoadPublicFreelancer(r.PathValue("username"))
	if !ok {
		fail(w, 404, "freelancer not found")
		return
	}
	agPublicCache(w)
	writeJSON(w, 200, f)
}

// --- 1. public services ---

type agPublicSeller struct {
	UserID         int64   `json:"userId"`
	Name           string  `json:"name"`
	Username       string  `json:"username"`
	AvatarURL      string  `json:"avatarUrl"`
	Headline       string  `json:"headline"`
	RatingAvg      float64 `json:"ratingAvg"`
	RatingCount    int     `json:"ratingCount"`
	CompletedCount int     `json:"completedCount"`
	ProfilePath    string  `json:"profilePath"`
}

type agPublicSvc struct {
	ID           int64          `json:"id"`
	Title        string         `json:"title"`
	Description  string         `json:"description"`
	Skills       []string       `json:"skills"`
	PriceKobo    int64          `json:"priceKobo"`
	DeliveryDays int            `json:"deliveryDays"`
	Images       []string       `json:"images"`
	Path         string         `json:"path"`
	CreatedAt    string         `json:"createdAt"`
	UpdatedAt    string         `json:"updatedAt"`
	Seller       agPublicSeller `json:"seller"`
}

const agServiceSelect = `
SELECT sv.id,sv.title,sv.description,sv.skills_json,sv.price_kobo,sv.delivery_days,
 sv.created_at,sv.updated_at,
 u.id,u.name,u.username,u.avatar_url,COALESCE(fp.headline,''),
 COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=sv.freelancer_id),0),
 (SELECT COUNT(*) FROM contract_reviews r WHERE r.reviewee_id=sv.freelancer_id),
 (SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=sv.freelancer_id AND c.status IN ('completed','resolved'))
FROM services sv JOIN users u ON u.id=sv.freelancer_id
LEFT JOIN freelancer_profiles fp ON fp.user_id=sv.freelancer_id `

// agQueryPublicServices runs agServiceSelect with a caller WHERE clause
// (which must include the agPublicUser filter) and attaches images from
// service_images in one batched query.
func (s *Server) agQueryPublicServices(where string, limit int, args ...any) []agPublicSvc {
	rows, err := s.db.Query(agServiceSelect+where+`
		ORDER BY (sv.featured_until<>'' AND sv.featured_until>datetime('now')) DESC, sv.id DESC
		LIMIT ?`, append(args, limit)...)
	if err != nil {
		return []agPublicSvc{}
	}
	defer rows.Close()
	out := []agPublicSvc{}
	for rows.Next() {
		var sv agPublicSvc
		var skills string
		if rows.Scan(&sv.ID, &sv.Title, &sv.Description, &skills, &sv.PriceKobo, &sv.DeliveryDays,
			&sv.CreatedAt, &sv.UpdatedAt,
			&sv.Seller.UserID, &sv.Seller.Name, &sv.Seller.Username, &sv.Seller.AvatarURL, &sv.Seller.Headline,
			&sv.Seller.RatingAvg, &sv.Seller.RatingCount, &sv.Seller.CompletedCount) != nil {
			continue
		}
		sv.Skills = parseSkills(skills)
		sv.Images = []string{}
		sv.Path = "/services/" + strconv.FormatInt(sv.ID, 10)
		if sv.Seller.Username != "" {
			sv.Seller.ProfilePath = "/freelancers/" + url.PathEscape(sv.Seller.Username)
		}
		out = append(out, sv)
	}
	rows.Close()
	if len(out) == 0 {
		return out
	}
	placeholders := make([]string, len(out))
	ids := make([]any, len(out))
	byID := map[int64]int{}
	for i, sv := range out {
		placeholders[i] = "?"
		ids[i] = sv.ID
		byID[sv.ID] = i
	}
	imgRows, err := s.db.Query(`SELECT service_id,image_url FROM service_images
		WHERE service_id IN (`+strings.Join(placeholders, ",")+`) ORDER BY service_id,sort`, ids...)
	if err != nil {
		return out
	}
	defer imgRows.Close()
	for imgRows.Next() {
		var serviceID int64
		var imageURL string
		if imgRows.Scan(&serviceID, &imageURL) == nil && imageURL != "" {
			if i, ok := byID[serviceID]; ok && len(out[i].Images) < 6 {
				out[i].Images = append(out[i].Images, imageURL)
			}
		}
	}
	return out
}

func (s *Server) agPublicServices(w http.ResponseWriter, r *http.Request) {
	if !s.agPublicRateLimit(w, r, "public-services") {
		return
	}
	out := s.agQueryPublicServices(`WHERE sv.status='active' AND `+agPublicUser("u"),
		agLimitParam(r, 50, 100))
	agPublicCache(w)
	writeJSON(w, 200, map[string]any{"services": out})
}

// agLoadPublicService returns one active service from a public seller.
func (s *Server) agLoadPublicService(id int64) (agPublicSvc, bool) {
	if id <= 0 {
		return agPublicSvc{}, false
	}
	out := s.agQueryPublicServices(`WHERE sv.id=? AND sv.status='active' AND `+agPublicUser("u"), 1, id)
	if len(out) == 0 {
		return agPublicSvc{}, false
	}
	return out[0], true
}

func (s *Server) agPublicServiceDetail(w http.ResponseWriter, r *http.Request) {
	if !s.agPublicRateLimit(w, r, "public-service") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	sv, ok := s.agLoadPublicService(id)
	if !ok {
		fail(w, 404, "service not found")
		return
	}
	agPublicCache(w)
	writeJSON(w, 200, sv)
}

// --- 1. testimonials (real contract reviews only) ---

type agTestimonial struct {
	ID               int64  `json:"id"`
	Stars            int    `json:"stars"`
	Body             string `json:"body"`
	CreatedAt        string `json:"createdAt"`
	Source           string `json:"source"` // always "contract"
	ReviewerName     string `json:"reviewerName"`
	ReviewerUsername string `json:"reviewerUsername"`
	ReviewerAvatar   string `json:"reviewerAvatarUrl"`
	RevieweeName     string `json:"revieweeName"`
	RevieweeUsername string `json:"revieweeUsername"`
	RevieweeHeadline string `json:"revieweeHeadline"`
}

// agQueryTestimonials returns contract reviews with a body and stars>=4
// where BOTH parties are public (not test/banned/deactivated/demo, and
// discoverable). extra is an additional AND clause with ? placeholders.
func (s *Server) agQueryTestimonials(extra string, limit int, args ...any) []agTestimonial {
	rows, err := s.db.Query(`
SELECT r.id,r.stars,r.body,r.created_at,
 ru.name,ru.username,ru.avatar_url,
 eu.name,eu.username,COALESCE(fp.headline,'')
FROM contract_reviews r
JOIN users ru ON ru.id=r.reviewer_id
JOIN users eu ON eu.id=r.reviewee_id
LEFT JOIN freelancer_profiles fp ON fp.user_id=r.reviewee_id
WHERE trim(r.body)<>'' AND r.stars>=4
  AND `+agPublicUser("ru")+` AND `+agPublicUser("eu")+` `+extra+`
ORDER BY r.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return []agTestimonial{}
	}
	defer rows.Close()
	out := []agTestimonial{}
	for rows.Next() {
		var t agTestimonial
		if rows.Scan(&t.ID, &t.Stars, &t.Body, &t.CreatedAt,
			&t.ReviewerName, &t.ReviewerUsername, &t.ReviewerAvatar,
			&t.RevieweeName, &t.RevieweeUsername, &t.RevieweeHeadline) != nil {
			continue
		}
		t.Source = "contract"
		out = append(out, t)
	}
	return out
}

func (s *Server) agPublicTestimonials(w http.ResponseWriter, r *http.Request) {
	if !s.agPublicRateLimit(w, r, "public-testimonials") {
		return
	}
	out := s.agQueryTestimonials("", agLimitParam(r, 24, 100))
	agPublicCache(w)
	writeJSON(w, 200, map[string]any{"testimonials": out, "source": "contract"})
}

// --- 1. sitemap data ---

type agSitemapEntry struct {
	Path         string `json:"path"`
	Type         string `json:"type"` // freelancer|service|job
	LastModified string `json:"lastModified,omitempty"`
}

// agPublicSitemapData feeds sitemap generation (the static
// web/public/sitemap.xml only lists fixed routes). Paths are relative;
// the generator prepends the canonical origin. Job paths use the
// existing /share/jobs/{id} OG route since there is no per-job SEO page.
func (s *Server) agPublicSitemapData(w http.ResponseWriter, r *http.Request) {
	if !s.agPublicRateLimit(w, r, "public-sitemap") {
		return
	}
	const capPerType = 500
	entries := []agSitemapEntry{}
	add := func(query, typ string, format func(string) string) {
		rows, err := s.db.Query(query, capPerType)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var key, updated string
			if rows.Scan(&key, &updated) == nil && key != "" {
				entries = append(entries, agSitemapEntry{
					Path: format(key), Type: typ, LastModified: updated,
				})
			}
		}
	}
	add(`SELECT u.username,fp.updated_at FROM freelancer_profiles fp
		JOIN users u ON u.id=fp.user_id
		WHERE `+agPublicUser("u")+` AND u.username<>'' ORDER BY fp.updated_at DESC LIMIT ?`,
		"freelancer", func(username string) string {
			return "/freelancers/" + url.PathEscape(username)
		})
	add(`SELECT CAST(sv.id AS TEXT),sv.updated_at FROM services sv
		JOIN users u ON u.id=sv.freelancer_id
		WHERE sv.status='active' AND `+agPublicUser("u")+` ORDER BY sv.updated_at DESC LIMIT ?`,
		"service", func(id string) string { return "/services/" + id })
	add(`SELECT CAST(j.id AS TEXT),j.updated_at FROM jobs j
		JOIN users u ON u.id=j.client_id
		WHERE j.status='open' AND `+agPublicUser("u")+` ORDER BY j.updated_at DESC LIMIT ?`,
		"job", func(id string) string { return "/share/jobs/" + id })

	agPublicCache(w)
	writeJSON(w, 200, map[string]any{
		"generatedAt": time.Now().UTC().Format(time.RFC3339),
		"count":       len(entries),
		"paths":       entries,
	})
}

// --- 1. server-rendered SEO HTML ---

// agJSONLD marshals a schema.org object for a <script type=
// "application/ld+json"> block, neutralising "</script" breakouts in
// user content by unicode-escaping <, > and &.
func agJSONLD(v map[string]any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	r := strings.NewReplacer("<", "\\u003c", ">", "\\u003e", "&", "\\u0026")
	return r.Replace(string(raw))
}

func agAggregateRating(avg float64, count int) map[string]any {
	return map[string]any{
		"@type":       "AggregateRating",
		"ratingValue": strconv.FormatFloat(avg, 'f', 2, 64),
		"reviewCount": count,
		"bestRating":  5,
		"worstRating": 1,
	}
}

// agSEOPage renders a minimal, self-contained HTML document. Every
// interpolated value is html.EscapeString'd by the caller or here.
func agSEOPage(w http.ResponseWriter, status int, title, description, canonical, image, jsonLD, bodyHTML string) {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\" />\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\" />\n")
	b.WriteString("<title>" + esc(title) + "</title>\n")
	b.WriteString(`<meta name="description" content="` + esc(description) + `" />` + "\n")
	if status != http.StatusOK {
		b.WriteString(`<meta name="robots" content="noindex" />` + "\n")
	}
	if canonical != "" {
		b.WriteString(`<link rel="canonical" href="` + esc(canonical) + `" />` + "\n")
	}
	b.WriteString(`<meta property="og:type" content="website" />` + "\n")
	b.WriteString(`<meta property="og:site_name" content="KudiCircle by MercuReal Tech Solutions" />` + "\n")
	b.WriteString(`<meta property="og:locale" content="en_NG" />` + "\n")
	b.WriteString(`<meta property="og:title" content="` + esc(title) + `" />` + "\n")
	b.WriteString(`<meta property="og:description" content="` + esc(description) + `" />` + "\n")
	if canonical != "" {
		b.WriteString(`<meta property="og:url" content="` + esc(canonical) + `" />` + "\n")
	}
	if image != "" {
		b.WriteString(`<meta property="og:image" content="` + esc(image) + `" />` + "\n")
		b.WriteString(`<meta name="twitter:card" content="summary_large_image" />` + "\n")
	}
	b.WriteString(`<meta name="twitter:title" content="` + esc(title) + `" />` + "\n")
	b.WriteString(`<meta name="twitter:description" content="` + esc(description) + `" />` + "\n")
	if jsonLD != "" {
		b.WriteString(`<script type="application/ld+json">` + jsonLD + "</script>\n")
	}
	b.WriteString("</head>\n<body>\n<main>\n")
	b.WriteString(bodyHTML)
	b.WriteString("\n</main>\n<footer><p>KudiCircle by MercuReal Tech Solutions — social, freelancing, wallet &amp; escrow (test mode). " +
		`<a href="/">Open KudiCircle</a></p></footer>` + "\n</body>\n</html>\n")

	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	if status == http.StatusOK {
		h.Set("Cache-Control", "public, max-age=300, stale-while-revalidate=600")
	} else {
		h.Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(b.String()))
}

func agSEONotFound(w http.ResponseWriter, what string) {
	agSEOPage(w, http.StatusNotFound, "Not found — KudiCircle",
		"This "+what+" is not available on KudiCircle.", "", "", "",
		"<h1>Not found</h1>\n<p>This "+html.EscapeString(what)+
			` is not available. <a href="/">Browse KudiCircle</a> instead.</p>`)
}

func agSkillListHTML(skills []string) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<h2>Skills</h2>\n<ul>\n")
	for _, sk := range skills {
		b.WriteString("<li>" + html.EscapeString(sk) + "</li>\n")
	}
	b.WriteString("</ul>\n")
	return b.String()
}

func (s *Server) agFreelancerSEOPage(w http.ResponseWriter, r *http.Request) {
	if !s.agPublicRateLimit(w, r, "seo-freelancer") {
		return
	}
	f, ok := s.agLoadPublicFreelancer(r.PathValue("username"))
	if !ok {
		agSEONotFound(w, "freelancer profile")
		return
	}
	esc := html.EscapeString
	base := s.baseURL(r)
	canonical := base + f.ProfilePath
	image := s.shareImageURL(r, f.AvatarURL)

	title := truncateRunes(f.Name, 60)
	if f.Headline != "" {
		title += " — " + truncateRunes(f.Headline, 70)
	}
	title += " | KudiCircle"
	desc := shareDescription(f.About, "Hire "+truncateRunes(f.Name, 60)+" on KudiCircle"+skillsSuffix(skillsJSON(f.Skills))+".")
	if f.RatingCount > 0 {
		desc += fmt.Sprintf(" Rated %.1f/5 from %d contract review(s), %d completed contract(s).",
			f.RatingAvg, f.RatingCount, f.CompletedCount)
	}

	person := map[string]any{
		"@context":    "https://schema.org",
		"@type":       "Person",
		"name":        f.Name,
		"url":         canonical,
		"image":       image,
		"description": truncateRunes(collapseSpace(f.About), 300),
	}
	if f.Headline != "" {
		person["jobTitle"] = f.Headline
	}
	if len(f.Skills) > 0 {
		person["knowsAbout"] = f.Skills
	}
	if f.Location != "" {
		person["address"] = map[string]any{"@type": "PostalAddress", "addressLocality": f.Location}
	}
	if f.RatingCount > 0 {
		person["aggregateRating"] = agAggregateRating(f.RatingAvg, f.RatingCount)
	}

	var body strings.Builder
	body.WriteString("<h1>" + esc(f.Name) + "</h1>\n")
	if f.Headline != "" {
		body.WriteString("<p><strong>" + esc(f.Headline) + "</strong></p>\n")
	}
	if f.Location != "" {
		body.WriteString("<p>" + esc(f.Location) + "</p>\n")
	}
	if f.About != "" {
		body.WriteString("<p>" + esc(f.About) + "</p>\n")
	}
	if f.RatingCount > 0 || f.CompletedCount > 0 {
		body.WriteString(fmt.Sprintf("<p>Rating: %.1f/5 (%d review(s)) · %d completed contract(s) · %d portfolio item(s)</p>\n",
			f.RatingAvg, f.RatingCount, f.CompletedCount, f.PortfolioCount))
	}
	body.WriteString(agSkillListHTML(f.Skills))
	if len(f.Services) > 0 {
		body.WriteString("<h2>Services</h2>\n<ul>\n")
		for _, sv := range f.Services {
			body.WriteString(`<li><a href="` + esc(sv.Path) + `">` + esc(sv.Title) + "</a> — " +
				esc(formatNairaOG(sv.PriceKobo)) + ", " + strconv.Itoa(sv.DeliveryDays) + "-day delivery</li>\n")
		}
		body.WriteString("</ul>\n")
	}
	if len(f.Reviews) > 0 {
		body.WriteString("<h2>Client reviews</h2>\n<ul>\n")
		for _, rv := range f.Reviews {
			body.WriteString("<li>" + strconv.Itoa(rv.Stars) + "/5 — “" + esc(rv.Body) +
				"” (" + esc(rv.ReviewerName) + ", contract review)</li>\n")
		}
		body.WriteString("</ul>\n")
	}
	// Into the SPA: /@username is the app's canonical profile route.
	body.WriteString(`<p><a href="/@` + esc(url.PathEscape(f.Username)) + `">View ` +
		esc(f.Name) + " on KudiCircle and hire them</a></p>\n")

	agSEOPage(w, http.StatusOK, title, desc, canonical, image, agJSONLD(person), body.String())
}

func (s *Server) agServiceSEOPage(w http.ResponseWriter, r *http.Request) {
	if !s.agPublicRateLimit(w, r, "seo-service") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	sv, ok := s.agLoadPublicService(id)
	if !ok {
		agSEONotFound(w, "service")
		return
	}
	esc := html.EscapeString
	base := s.baseURL(r)
	canonical := base + sv.Path
	imageRaw := sv.Seller.AvatarURL
	if len(sv.Images) > 0 {
		imageRaw = sv.Images[0]
	}
	image := s.shareImageURL(r, imageRaw)

	title := truncateRunes(sv.Title, 80) + " · " + formatNairaOG(sv.PriceKobo) + " — KudiCircle Services"
	desc := shareDescription(sv.Description,
		formatNairaOG(sv.PriceKobo)+" · "+strconv.Itoa(sv.DeliveryDays)+"-day delivery · by "+
			truncateRunes(sv.Seller.Name, 60)+skillsSuffix(skillsJSON(sv.Skills))+".")

	provider := map[string]any{
		"@type": "Person",
		"name":  sv.Seller.Name,
	}
	if sv.Seller.ProfilePath != "" {
		provider["url"] = base + sv.Seller.ProfilePath
	}
	if sv.Seller.RatingCount > 0 {
		provider["aggregateRating"] = agAggregateRating(sv.Seller.RatingAvg, sv.Seller.RatingCount)
	}
	service := map[string]any{
		"@context":    "https://schema.org",
		"@type":       "Service",
		"name":        sv.Title,
		"description": truncateRunes(collapseSpace(sv.Description), 300),
		"url":         canonical,
		"image":       image,
		"provider":    provider,
		"offers": map[string]any{
			"@type":         "Offer",
			"price":         fmt.Sprintf("%d.%02d", sv.PriceKobo/100, sv.PriceKobo%100),
			"priceCurrency": "NGN",
			"availability":  "https://schema.org/InStock",
			"url":           canonical,
		},
	}

	var body strings.Builder
	body.WriteString("<h1>" + esc(sv.Title) + "</h1>\n")
	body.WriteString("<p><strong>" + esc(formatNairaOG(sv.PriceKobo)) + "</strong> · " +
		strconv.Itoa(sv.DeliveryDays) + "-day delivery</p>\n")
	if sv.Description != "" {
		body.WriteString("<p>" + esc(sv.Description) + "</p>\n")
	}
	body.WriteString(agSkillListHTML(sv.Skills))
	body.WriteString("<h2>Seller</h2>\n<p>")
	if sv.Seller.ProfilePath != "" {
		body.WriteString(`<a href="` + esc(sv.Seller.ProfilePath) + `">` + esc(sv.Seller.Name) + "</a>")
	} else {
		body.WriteString(esc(sv.Seller.Name))
	}
	if sv.Seller.Headline != "" {
		body.WriteString(" — " + esc(sv.Seller.Headline))
	}
	body.WriteString("</p>\n")
	if sv.Seller.RatingCount > 0 || sv.Seller.CompletedCount > 0 {
		body.WriteString(fmt.Sprintf("<p>Seller rating: %.1f/5 (%d review(s)) · %d completed contract(s)</p>\n",
			sv.Seller.RatingAvg, sv.Seller.RatingCount, sv.Seller.CompletedCount))
	}
	// Into the SPA: /share/services/{id} boots the app on this service.
	body.WriteString(`<p><a href="/share/services/` + strconv.FormatInt(sv.ID, 10) +
		`">Order this service on KudiCircle</a></p>` + "\n")

	agSEOPage(w, http.StatusOK, title, desc, canonical, image, agJSONLD(service), body.String())
}

// --- 3. weekly jobs digest ---

type agJobsDigestPrefs struct {
	Enabled        bool   `json:"enabled"`
	LastSentAt     string `json:"lastSentAt"`
	EmailVerified  bool   `json:"emailVerified"`
	SMTPConfigured bool   `json:"smtpConfigured"`
}

func (s *Server) agLoadJobsDigestPrefs(userID int64) (enabled bool, lastSentAt string) {
	var en int
	_ = s.db.QueryRow(`SELECT enabled,last_sent_at FROM jobs_digest_prefs WHERE user_id=?`, userID).
		Scan(&en, &lastSentAt)
	return en == 1, lastSentAt
}

func (s *Server) agGetJobsDigest(w http.ResponseWriter, r *http.Request, user *User) {
	s.agEnsureSchema()
	enabled, lastSentAt := s.agLoadJobsDigestPrefs(user.ID)
	writeJSON(w, 200, agJobsDigestPrefs{
		Enabled: enabled, LastSentAt: lastSentAt,
		EmailVerified: user.EmailVerified, SMTPConfigured: smtpConfigured(),
	})
}

func (s *Server) agPutJobsDigest(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(r, &in); err != nil || in.Enabled == nil {
		fail(w, 400, "enabled (true/false) is required")
		return
	}
	s.agEnsureSchema()
	if _, err := s.db.Exec(`INSERT INTO jobs_digest_prefs(user_id,enabled,updated_at)
		VALUES(?,?,datetime('now'))
		ON CONFLICT(user_id) DO UPDATE SET enabled=excluded.enabled,updated_at=datetime('now')`,
		user.ID, boolInt(*in.Enabled)); err != nil {
		fail(w, 500, "could not save jobs digest preference")
		return
	}
	s.agGetJobsDigest(w, r, user)
}

var agJobsDigestMu sync.Mutex

const (
	agJobsDigestMaxRecipients = 200
	agJobsDigestMinGap        = 6 * 24 * time.Hour
	agJobsDigestJobsPerEmail  = 10
)

// agDigestBaseURL resolves the absolute origin for email links: explicit
// argument (admin handler's request host / PUBLIC_BASE_URL via baseURL),
// then PUBLIC_BASE_URL, then the production origin from sitemap.xml.
func agDigestBaseURL(base string) string {
	if base = strings.TrimRight(strings.TrimSpace(base), "/"); base != "" {
		return base
	}
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/"); v != "" {
		return v
	}
	return "https://kudicircle.qd.je"
}

// runJobsDigest sends the weekly jobs digest to opted-in, email-verified
// users. Cron wiring entry point; see the file header for skip rules.
// Returns (sent, skipped); skipped counts not-due, unverified-by-query
// exclusions are not counted (they never become candidates), empty
// digests, and SMTP-unconfigured/failed sends. If a run is already in
// progress it returns (0, 0) immediately rather than double-sending.
func (s *Server) runJobsDigest(force bool) (sent, skipped int) {
	sent, skipped, _ = s.agRunJobsDigest(force, "")
	return sent, skipped
}

func (s *Server) agRunJobsDigest(force bool, base string) (sent, skipped int, alreadyRunning bool) {
	if !agJobsDigestMu.TryLock() {
		return 0, 0, true
	}
	defer agJobsDigestMu.Unlock()
	s.agEnsureSchema()
	base = agDigestBaseURL(base)
	now := time.Now().UTC()

	rows, err := s.db.Query(`SELECT p.user_id,p.last_sent_at,u.email,u.name
		FROM jobs_digest_prefs p JOIN users u ON u.id=p.user_id
		WHERE p.enabled=1 AND u.email_verified=1 AND `+agMarketplaceUser("u")+`
		ORDER BY p.last_sent_at ASC, p.user_id ASC LIMIT ?`, agJobsDigestMaxRecipients)
	if err != nil {
		log.Printf("[jobs-digest] candidate query failed: %v", err)
		return 0, 0, false
	}
	type candidate struct {
		userID     int64
		lastSentAt string
		email      string
		name       string
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if rows.Scan(&c.userID, &c.lastSentAt, &c.email, &c.name) == nil {
			cands = append(cands, c)
		}
	}
	rows.Close()

	for _, c := range cands {
		if !force {
			if t, ok := parseDBTime(c.lastSentAt); ok && now.Before(t.Add(agJobsDigestMinGap)) {
				skipped++
				continue
			}
		}
		jobs := s.agDigestJobsFor(c.userID)
		if len(jobs) == 0 {
			skipped++ // nothing to send; last_sent_at untouched
			continue
		}
		subject, body := agJobsDigestEmail(c.name, jobs, base)
		// sendPlainEmailFn is sendPlainEmail with a test seam (engage.go).
		ok, err := sendPlainEmailFn(c.email, subject, body, nil)
		if err != nil || !ok {
			// SMTP unconfigured (ok=false, err=nil) or send failure:
			// count as skipped and do NOT stamp last_sent_at, so the
			// next run retries this user.
			if err != nil {
				log.Printf("[jobs-digest] send to user %d failed: %v", c.userID, err)
			}
			skipped++
			continue
		}
		_, _ = s.db.Exec(`UPDATE jobs_digest_prefs SET last_sent_at=datetime('now') WHERE user_id=?`, c.userID)
		sent++
	}
	return sent, skipped, false
}

type agDigestJob struct {
	id         int64
	title      string
	skills     []string
	matched    []string
	budgetKobo int64
	deadline   string
}

// agDigestJobsFor returns up to 10 open jobs for a digest recipient:
// jobs matching their freelancer skills first (most overlap first),
// then the newest other open jobs. Own jobs and jobs from
// banned/deactivated/test/demo clients are excluded.
func (s *Server) agDigestJobsFor(userID int64) []agDigestJob {
	mySkills := s.agMySkills(userID)
	rows, err := s.db.Query(`SELECT j.id,j.title,j.skills_json,j.budget_kobo,j.deadline
		FROM jobs j JOIN users u ON u.id=j.client_id
		WHERE j.status='open' AND j.client_id<>? AND `+agMarketplaceUser("u")+`
		ORDER BY (j.featured_until<>'' AND j.featured_until>datetime('now')) DESC, j.id DESC
		LIMIT 100`, userID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var jobs []agDigestJob
	for rows.Next() {
		var j agDigestJob
		var skillsRaw string
		if rows.Scan(&j.id, &j.title, &skillsRaw, &j.budgetKobo, &j.deadline) != nil {
			continue
		}
		j.skills = parseSkills(skillsRaw)
		j.matched = agSkillOverlap(mySkills, j.skills)
		jobs = append(jobs, j)
	}
	sort.SliceStable(jobs, func(i, k int) bool {
		if len(jobs[i].matched) != len(jobs[k].matched) {
			return len(jobs[i].matched) > len(jobs[k].matched)
		}
		return jobs[i].id > jobs[k].id
	})
	if len(jobs) > agJobsDigestJobsPerEmail {
		jobs = jobs[:agJobsDigestJobsPerEmail]
	}
	return jobs
}

func agJobsDigestEmail(name string, jobs []agDigestJob, base string) (subject, body string) {
	var b strings.Builder
	b.WriteString("Hello " + name + ",\n\n")
	b.WriteString("Here are this week's open jobs on KudiCircle (jobs matching your skills first):\n\n")
	for _, j := range jobs {
		b.WriteString("- " + j.title + " — " + formatNairaOG(j.budgetKobo))
		if len(j.matched) > 0 {
			b.WriteString(" (matches your skills: " + strings.Join(j.matched, ", ") + ")")
		} else if len(j.skills) > 0 {
			b.WriteString(" (skills: " + strings.Join(j.skills, ", ") + ")")
		}
		if j.deadline != "" {
			b.WriteString(" · deadline " + j.deadline)
		}
		b.WriteString("\n  " + base + "/share/jobs/" + strconv.FormatInt(j.id, 10) + "\n")
	}
	b.WriteString("\nBrowse all open jobs: " + base + "/jobs\n")
	b.WriteString("\nYou are receiving this because you turned on the weekly jobs digest on KudiCircle. " +
		"To unsubscribe, sign in and turn it off in Settings (jobs digest), or set enabled=false via PUT /api/me/jobs-digest.\n")
	return "Your weekly KudiCircle jobs digest", b.String()
}

func (s *Server) agAdminRunJobsDigest(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Force bool `json:"force"`
	}
	_ = readJSON(r, &in) // empty body is fine (due-only run)
	s.recordAdminAudit(user.ID, "jobs_digest.run", "jobs_digest", 0,
		fmt.Sprintf("force=%v", in.Force), r)
	sent, skipped, alreadyRunning := s.agRunJobsDigest(in.Force, s.baseURL(r))
	writeJSON(w, 200, map[string]any{
		"sent": sent, "skipped": skipped, "force": in.Force,
		"smtpConfigured": smtpConfigured(), "alreadyRunning": alreadyRunning,
	})
}

// --- 9. job matching alerts by skills ---

// agMySkills returns the user's freelancer-profile skills ([] if none).
func (s *Server) agMySkills(userID int64) []string {
	var raw string
	_ = s.db.QueryRow(`SELECT skills_json FROM freelancer_profiles WHERE user_id=?`, userID).Scan(&raw)
	return parseSkills(raw)
}

// agSkillOverlap returns the job skills that match the user's skills,
// case-insensitively, in job-skill order and casing, deduplicated.
func agSkillOverlap(mySkills, jobSkills []string) []string {
	mine := map[string]bool{}
	for _, sk := range mySkills {
		if k := strings.ToLower(strings.TrimSpace(sk)); k != "" {
			mine[k] = true
		}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, sk := range jobSkills {
		k := strings.ToLower(strings.TrimSpace(sk))
		if k != "" && mine[k] && !seen[k] {
			seen[k] = true
			out = append(out, sk)
		}
	}
	return out
}

type agJobMatch struct {
	JobID          int64    `json:"jobId"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Skills         []string `json:"skills"`
	MatchedSkills  []string `json:"matchedSkills"`
	Score          int      `json:"score"`
	BudgetKobo     int64    `json:"budgetKobo"`
	Deadline       string   `json:"deadline"`
	CreatedAt      string   `json:"createdAt"`
	ClientName     string   `json:"clientName"`
	ClientUsername string   `json:"clientUsername"`
	Path           string   `json:"path"`
	clientID       int64    // internal: notification actor
}

// agMatchJobs scores open jobs against the user's skills. Only the 300
// newest open jobs are considered (bounded scan; older matches age out
// of alerts, which is the desired behaviour for a job board). Own jobs
// and banned/deactivated/test/demo clients are excluded. Sorted by
// overlap score desc, then newest first.
func (s *Server) agMatchJobs(userID int64, mySkills []string, limit int) []agJobMatch {
	out := []agJobMatch{}
	if len(mySkills) == 0 {
		return out
	}
	rows, err := s.db.Query(`SELECT j.id,j.title,j.description,j.skills_json,j.budget_kobo,
		j.deadline,j.created_at,j.client_id,u.name,u.username
		FROM jobs j JOIN users u ON u.id=j.client_id
		WHERE j.status='open' AND j.client_id<>? AND `+agMarketplaceUser("u")+`
		ORDER BY j.id DESC LIMIT 300`, userID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var m agJobMatch
		var skillsRaw string
		if rows.Scan(&m.JobID, &m.Title, &m.Description, &skillsRaw, &m.BudgetKobo,
			&m.Deadline, &m.CreatedAt, &m.clientID, &m.ClientName, &m.ClientUsername) != nil {
			continue
		}
		m.Skills = parseSkills(skillsRaw)
		m.MatchedSkills = agSkillOverlap(mySkills, m.Skills)
		m.Score = len(m.MatchedSkills)
		if m.Score == 0 {
			continue
		}
		if len(m.Description) > 300 {
			m.Description = truncateRunes(m.Description, 300)
		}
		m.Path = "/share/jobs/" + strconv.FormatInt(m.JobID, 10)
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, k int) bool {
		if out[i].Score != out[k].Score {
			return out[i].Score > out[k].Score
		}
		return out[i].JobID > out[k].JobID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *Server) agMyJobMatches(w http.ResponseWriter, r *http.Request, user *User) {
	skills := s.agMySkills(user.ID)
	writeJSON(w, 200, map[string]any{
		"skills":  skills,
		"matches": s.agMatchJobs(user.ID, skills, 50),
	})
}

func (s *Server) agLoadJobAlertPref(userID int64) bool {
	var en int
	_ = s.db.QueryRow(`SELECT enabled FROM job_alert_prefs WHERE user_id=?`, userID).Scan(&en)
	return en == 1
}

func (s *Server) agGetJobAlerts(w http.ResponseWriter, r *http.Request, user *User) {
	s.agEnsureSchema()
	writeJSON(w, 200, map[string]any{
		"enabled": s.agLoadJobAlertPref(user.ID),
		"skills":  s.agMySkills(user.ID),
	})
}

func (s *Server) agPutJobAlerts(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(r, &in); err != nil || in.Enabled == nil {
		fail(w, 400, "enabled (true/false) is required")
		return
	}
	s.agEnsureSchema()
	if _, err := s.db.Exec(`INSERT INTO job_alert_prefs(user_id,enabled,updated_at)
		VALUES(?,?,datetime('now'))
		ON CONFLICT(user_id) DO UPDATE SET enabled=excluded.enabled,updated_at=datetime('now')`,
		user.ID, boolInt(*in.Enabled)); err != nil {
		fail(w, 500, "could not save job alert preference")
		return
	}
	s.agGetJobAlerts(w, r, user)
}

const agJobAlertMaxPerScan = 20

// agScanJobMatches creates in-app notifications (kind job_alert, the
// existing marketplace category) for matches not seen before. Deduped
// forever via job_match_alerts; respects the opt-in pref (default off).
func (s *Server) agScanJobMatches(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("job-match-scan:%d", user.ID), 30, time.Hour) {
		fail(w, 429, "too many scans, please wait")
		return
	}
	s.agEnsureSchema()
	if !s.agLoadJobAlertPref(user.ID) {
		writeJSON(w, 200, map[string]any{
			"enabled": false, "created": 0, "scanned": 0,
			"message": "job alerts are off — turn them on to get notified about matching jobs",
		})
		return
	}
	matches := s.agMatchJobs(user.ID, s.agMySkills(user.ID), 50)
	created := 0
	for _, m := range matches {
		if created >= agJobAlertMaxPerScan {
			break
		}
		res, err := s.db.Exec(`INSERT OR IGNORE INTO job_match_alerts(user_id,job_id) VALUES(?,?)`,
			user.ID, m.JobID)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n != 1 {
			continue // already alerted for this job
		}
		created++
		// notify() applies notification prefs, quiet hours, block
		// checks and push/Telegram fan-out; actor is the job's client.
		s.notify(user.ID, m.clientID, "job_alert",
			"New job matching your skills ("+strings.Join(m.MatchedSkills, ", ")+"): "+m.Title,
			m.JobID)
	}
	writeJSON(w, 200, map[string]any{
		"enabled": true, "created": created, "scanned": len(matches),
	})
}

// startAutopilotScheduler runs hourly: weekly jobs digest (the 6-day
// per-user guard in runJobsDigest makes it weekly in effect) and
// job-match alert scans for opted-in freelancers. Called from Run().
func (s *Server) startAutopilotScheduler() {
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			s.runJobsDigest(false)
			s.agScanAllJobAlerts()
		}
	}()
}

func (s *Server) agScanAllJobAlerts() {
	s.agEnsureSchema()
	rows, err := s.db.Query(`SELECT user_id FROM job_alert_prefs WHERE enabled=1 LIMIT 500`)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, userID := range ids {
		created := 0
		for _, m := range s.agMatchJobs(userID, s.agMySkills(userID), 50) {
			if created >= agJobAlertMaxPerScan {
				break
			}
			res, err := s.db.Exec(`INSERT OR IGNORE INTO job_match_alerts(user_id,job_id) VALUES(?,?)`, userID, m.JobID)
			if err != nil {
				continue
			}
			if n, _ := res.RowsAffected(); n != 1 {
				continue
			}
			created++
			s.notify(userID, m.clientID, "job_alert",
				"New job matching your skills ("+strings.Join(m.MatchedSkills, ", ")+"): "+m.Title, m.JobID)
		}
	}
}
