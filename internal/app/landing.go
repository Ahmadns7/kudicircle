package app

// Public landing API: GET /api/public/landing (no auth).
//
// Returns marketplace stats plus a short showcase of recommended
// freelancers and active services for the signed-out landing page.
// It reuses the same freelancer/service projections as the authenticated
// directory (freelancerSelect/scanFreelancer, serviceSelect/queryServices),
// which never select email addresses, so nothing private can leak here.
// Banned, deactivated and test accounts (users.is_test=1 — verification
// throwaways, auto-flagged for reserved example domains at signup and
// backfilled in migrate) are excluded from every count and list, so the
// public numbers never include test leftovers. Labelled Demo profiles
// are not test accounts and stay visible.

import (
	"net/http"
	"strings"
	"time"
)

// isTestEmail reports whether an email uses a reserved example domain
// (RFC 2606), which can never belong to a real user.
func isTestEmail(email string) bool {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return false
	}
	domain := strings.ToLower(strings.TrimSpace(email[at+1:]))
	switch domain {
	case "example.com", "example.org", "example.net":
		return true
	}
	return strings.HasSuffix(domain, ".example") ||
		strings.HasSuffix(domain, ".invalid") ||
		strings.HasSuffix(domain, ".test")
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// publicUser is the landing visibility rule for a users row aliased u.
const publicUser = `u.is_banned=0 AND u.is_test=0 AND u.deactivated_at=''`

type landingStats struct {
	Users       int `json:"users"`
	Freelancers int `json:"freelancers"`
	Services    int `json:"services"`
	OpenJobs    int `json:"openJobs"`
}

type landingResponse struct {
	Stats       landingStats `json:"stats"`
	Freelancers []freelancer `json:"freelancers"`
	Services    []service    `json:"services"`
}

const landingLimit = 6

// publicLanding serves the landing payload from the 60s server-side
// cache (perf.go) with public cache headers + ETag/304. Any successful
// mutation invalidates the cache, so stats/showcase stay fresh.
func (s *Server) publicLanding(w http.ResponseWriter, r *http.Request) {
	body, etag := s.landingCached(s.buildLanding)
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
	h.Set("ETag", etag)
	if ifNoneMatch(r, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (s *Server) buildLanding() landingResponse {
	var stats landingStats
	// Each count is a single indexed-ish aggregate; if one fails the zero
	// value is served rather than failing the whole landing page.
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users u WHERE ` + publicUser + ` AND lower(u.email) NOT LIKE '%@demo.kudicircle.local'`).Scan(&stats.Users) // real users only; demo seeds stay visible as listings, not counted
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM freelancer_profiles fp
		JOIN users u ON u.id=fp.user_id WHERE ` + publicUser).Scan(&stats.Freelancers)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM services sv
		JOIN users u ON u.id=sv.freelancer_id
		WHERE sv.status='active' AND ` + publicUser).Scan(&stats.Services)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM jobs j
		JOIN users u ON u.id=j.client_id
		WHERE j.status='open' AND ` + publicUser).Scan(&stats.OpenJobs)

	// Recommended ordering, identical to recommendedFreelancers: featured
	// first, then completed contracts, rating, and recent activity.
	freelancers := []freelancer{}
	rows, err := s.db.Query(freelancerSelect+`WHERE `+publicUser+`
		ORDER BY EXISTS(SELECT 1 FROM services sv WHERE sv.freelancer_id=fp.user_id AND sv.status='active' AND sv.featured_until>datetime('now')) DESC,
		 (SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=fp.user_id AND c.status IN ('completed','resolved')) DESC,
		 COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),0) DESC,
		 (SELECT COUNT(*) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id) DESC,
		 MAX(fp.updated_at, u.last_seen,
		     COALESCE((SELECT MAX(c.updated_at) FROM contracts c WHERE c.freelancer_id=fp.user_id),'')) DESC
		LIMIT ?`, landingLimit)
	if err == nil {
		for rows.Next() {
			if f, err := scanFreelancer(rows); err == nil {
				freelancers = append(freelancers, f)
			}
		}
		rows.Close()
	}
	s.attachPortfolios(freelancers) // one batched query (perf.go)

	// queryServices does not dereference its *User argument (it is kept in
	// the signature for the authenticated callers), so nil is safe here.
	// It already orders featured-first, then newest; trim to the limit.
	services := s.queryServices(nil, `WHERE sv.status='active' AND `+publicUser)
	if len(services) > landingLimit {
		services = services[:landingLimit]
	}
	if services == nil {
		services = []service{}
	}

	return landingResponse{
		Stats:       stats,
		Freelancers: freelancers,
		Services:    services,
	}
}

// publicJobs serves the public /jobs page: open jobs from clients in
// good standing only (never banned/deactivated/test accounts), capped
// at 50, no private fields. Same public-data rules as publicLanding.
func (s *Server) publicJobs(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimitAuth("public-jobs:"+s.clientIP(r), 120, time.Minute) {
		fail(w, 429, "too many requests, please wait a moment")
		return
	}
	rows, err := s.db.Query(`
SELECT j.id, j.title, j.description, j.skills_json, j.budget_kobo,
  j.deadline, j.created_at, u.name, u.username, u.avatar_url,
  (SELECT COUNT(*) FROM proposals p WHERE p.job_id=j.id)
FROM jobs j JOIN users u ON u.id=j.client_id
WHERE j.status='open' AND u.is_banned=0 AND u.is_test=0 AND u.deactivated_at=''
ORDER BY (j.featured_until<>'' AND j.featured_until>datetime('now')) DESC, j.id DESC
LIMIT 50`)
	if err != nil {
		fail(w, 500, "could not load jobs")
		return
	}
	defer rows.Close()
	type publicJob struct {
		ID          int64    `json:"id"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Skills      []string `json:"skills"`
		BudgetKobo  int64    `json:"budgetKobo"`
		Deadline    string   `json:"deadline"`
		CreatedAt   string   `json:"createdAt"`
		Client      string   `json:"client"`
		Username    string   `json:"username"`
		AvatarURL   string   `json:"avatarUrl"`
		Proposals   int      `json:"proposals"`
	}
	out := []publicJob{}
	for rows.Next() {
		var j publicJob
		var skills string
		if err := rows.Scan(&j.ID, &j.Title, &j.Description, &skills, &j.BudgetKobo,
			&j.Deadline, &j.CreatedAt, &j.Client, &j.Username, &j.AvatarURL, &j.Proposals); err != nil {
			continue
		}
		j.Skills = parseSkills(skills)
		if len(j.Description) > 600 {
			j.Description = truncateRunes(j.Description, 600)
		}
		out = append(out, j)
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, 200, map[string]any{"jobs": out})
}
