package app

// Public landing API: GET /api/public/landing (no auth).
//
// Returns marketplace stats plus a short showcase of recommended
// freelancers and active services for the signed-out landing page.
// It reuses the same freelancer/service projections as the authenticated
// directory (freelancerSelect/scanFreelancer, serviceSelect/queryServices),
// which never select email addresses, so nothing private can leak here.
// Banned users are excluded from every count and list.

import "net/http"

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

func (s *Server) publicLanding(w http.ResponseWriter, r *http.Request) {
	var stats landingStats
	// Each count is a single indexed-ish aggregate; if one fails the zero
	// value is served rather than failing the whole landing page.
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE is_banned=0`).Scan(&stats.Users)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM freelancer_profiles fp
		JOIN users u ON u.id=fp.user_id WHERE u.is_banned=0`).Scan(&stats.Freelancers)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM services sv
		JOIN users u ON u.id=sv.freelancer_id
		WHERE sv.status='active' AND u.is_banned=0`).Scan(&stats.Services)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM jobs j
		JOIN users u ON u.id=j.client_id
		WHERE j.status='open' AND u.is_banned=0`).Scan(&stats.OpenJobs)

	// Recommended ordering, identical to recommendedFreelancers: featured
	// first, then completed contracts, rating, and recent activity.
	freelancers := []freelancer{}
	rows, err := s.db.Query(freelancerSelect+`WHERE u.is_banned=0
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
	for i := range freelancers {
		s.attachPortfolio(&freelancers[i])
	}

	// queryServices does not dereference its *User argument (it is kept in
	// the signature for the authenticated callers), so nil is safe here.
	// It already orders featured-first, then newest; trim to the limit.
	services := s.queryServices(nil, `WHERE sv.status='active' AND u.is_banned=0`)
	if len(services) > landingLimit {
		services = services[:landingLimit]
	}
	if services == nil {
		services = []service{}
	}

	// Public, slowly-changing data: let browsers/CDNs cache it briefly.
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, 200, landingResponse{
		Stats:       stats,
		Freelancers: freelancers,
		Services:    services,
	})
}
