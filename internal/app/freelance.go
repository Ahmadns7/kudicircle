package app

// Freelancing for KudiCircle: freelancer profiles, services, jobs,
// proposals, escrow contracts, disputes, featured listings, ratings, and
// recommended freelancers. All money movement goes through the ledger in
// money.go (live Paystack escrow; see paystack.go). Original code and UI.

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// --- migrations (additive only) ---

func (s *Server) migrateFreelance() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS ledger_accounts(
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL DEFAULT 'system',
  user_id INTEGER REFERENCES users(id),
  balance_kobo INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS ledger_transactions(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,
  actor_id INTEGER NOT NULL REFERENCES users(id),
  contract_id INTEGER REFERENCES contracts(id),
  gross_kobo INTEGER NOT NULL DEFAULT 0,
  fee_kobo INTEGER NOT NULL DEFAULT 0,
  memo TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS ledger_entries(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tx_id INTEGER NOT NULL REFERENCES ledger_transactions(id),
  account_id TEXT NOT NULL REFERENCES ledger_accounts(id),
  amount_kobo INTEGER NOT NULL,
  balance_after_kobo INTEGER NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_ledger_entries_account ON ledger_entries(account_id,id);
CREATE INDEX IF NOT EXISTS idx_ledger_entries_tx ON ledger_entries(tx_id);
CREATE INDEX IF NOT EXISTS idx_ledger_tx_actor_kind ON ledger_transactions(actor_id,kind,created_at);
CREATE TABLE IF NOT EXISTS idempotency_keys(
  user_id INTEGER NOT NULL REFERENCES users(id),
  route TEXT NOT NULL,
  key TEXT NOT NULL,
  response_status INTEGER NOT NULL,
  response_body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id,route,key)
);
CREATE TABLE IF NOT EXISTS fee_settings(
  id INTEGER PRIMARY KEY CHECK(id=1),
  commission_bps INTEGER NOT NULL DEFAULT 500,
  deposit_bps INTEGER NOT NULL DEFAULT 100,
  cashout_flat_kobo INTEGER NOT NULL DEFAULT 10000,
  featured_flat_kobo INTEGER NOT NULL DEFAULT 100000,
  featured_days INTEGER NOT NULL DEFAULT 7,
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
INSERT OR IGNORE INTO fee_settings(id) VALUES(1);
CREATE TABLE IF NOT EXISTS fee_setting_changes(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  actor_id INTEGER NOT NULL REFERENCES users(id),
  old_values TEXT NOT NULL,
  new_values TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS cashout_requests(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id),
  amount_kobo INTEGER NOT NULL,
  fee_kobo INTEGER NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  reason TEXT NOT NULL DEFAULT '',
  reviewed_by INTEGER REFERENCES users(id),
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_cashouts_user_status ON cashout_requests(user_id,status);
CREATE TABLE IF NOT EXISTS freelancer_profiles(
  user_id INTEGER PRIMARY KEY REFERENCES users(id),
  headline TEXT NOT NULL DEFAULT '',
  about TEXT NOT NULL DEFAULT '',
  skills_json TEXT NOT NULL DEFAULT '[]',
  availability TEXT NOT NULL DEFAULT 'available',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS portfolio_items(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id),
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  image_url TEXT NOT NULL DEFAULT '',
  link_url TEXT NOT NULL DEFAULT '',
  sort INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS services(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  freelancer_id INTEGER NOT NULL REFERENCES users(id),
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  skills_json TEXT NOT NULL DEFAULT '[]',
  price_kobo INTEGER NOT NULL,
  delivery_days INTEGER NOT NULL,
  status TEXT NOT NULL DEFAULT 'active',
  featured_until TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_services_status_featured ON services(status,featured_until);
CREATE TABLE IF NOT EXISTS service_images(
  service_id INTEGER NOT NULL REFERENCES services(id),
  image_url TEXT NOT NULL,
  sort INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS jobs(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  client_id INTEGER NOT NULL REFERENCES users(id),
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  skills_json TEXT NOT NULL DEFAULT '[]',
  budget_kobo INTEGER NOT NULL,
  deadline TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',
  featured_until TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_jobs_status_featured ON jobs(status,featured_until);
CREATE TABLE IF NOT EXISTS proposals(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  job_id INTEGER NOT NULL REFERENCES jobs(id),
  freelancer_id INTEGER NOT NULL REFERENCES users(id),
  message TEXT NOT NULL DEFAULT '',
  price_kobo INTEGER NOT NULL,
  delivery_days INTEGER NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(job_id,freelancer_id)
);
CREATE TABLE IF NOT EXISTS contracts(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  source_type TEXT NOT NULL,
  service_id INTEGER REFERENCES services(id),
  job_id INTEGER REFERENCES jobs(id),
  proposal_id INTEGER REFERENCES proposals(id),
  client_id INTEGER NOT NULL REFERENCES users(id),
  freelancer_id INTEGER NOT NULL REFERENCES users(id),
  title TEXT NOT NULL,
  amount_kobo INTEGER NOT NULL,
  commission_bps INTEGER NOT NULL,
  delivery_days INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL,
  delivered_at TEXT NOT NULL DEFAULT '',
  resolution TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_contracts_client ON contracts(client_id,status);
CREATE INDEX IF NOT EXISTS idx_contracts_freelancer ON contracts(freelancer_id,status);
CREATE TABLE IF NOT EXISTS contract_deliveries(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  note TEXT NOT NULL DEFAULT '',
  link_url TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS delivery_files(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  delivery_id INTEGER NOT NULL REFERENCES contract_deliveries(id),
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  stored_name TEXT NOT NULL,
  content_type TEXT NOT NULL,
  size_bytes INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS contract_statements(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  user_id INTEGER NOT NULL REFERENCES users(id),
  kind TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS contract_reviews(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  reviewer_id INTEGER NOT NULL REFERENCES users(id),
  reviewee_id INTEGER NOT NULL REFERENCES users(id),
  stars INTEGER NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(contract_id,reviewer_id)
);
CREATE INDEX IF NOT EXISTS idx_reviews_reviewee ON contract_reviews(reviewee_id);
INSERT OR IGNORE INTO ledger_accounts(id,kind) VALUES
  ('external:test-funding','external'),('platform','system'),('escrow','system'),
  ('pending_cashouts','system'),('paid_out','system');
`)
	return err
}

func (s *Server) registerFreelanceRoutes(mux *http.ServeMux) {
	s.registerPaystackRoutes(mux)
	s.registerBankRoutes(mux)
	// wallet
	mux.HandleFunc("GET /api/wallet", s.requireAuth(s.getWallet))
	mux.HandleFunc("POST /api/wallet/deposit", s.requireAuth(s.deposit))
	mux.HandleFunc("POST /api/wallet/cashout", s.requireAuth(s.createCashout))
	mux.HandleFunc("POST /api/wallet/cashout/{id}/cancel", s.requireAuth(s.cancelCashout))
	// freelancer profiles + directory + recommended
	mux.HandleFunc("GET /api/freelancers", s.requireAuth(s.listFreelancers))
	mux.HandleFunc("GET /api/freelancers/recommended", s.requireAuth(s.recommendedFreelancers))
	mux.HandleFunc("GET /api/freelancers/{userId}", s.requireAuth(s.getFreelancer))
	mux.HandleFunc("PUT /api/me/freelancer", s.requireAuth(s.upsertFreelancerProfile))
	mux.HandleFunc("DELETE /api/me/freelancer", s.requireAuth(s.deleteFreelancerProfile))
	// services
	mux.HandleFunc("GET /api/services", s.requireAuth(s.listServices))
	mux.HandleFunc("POST /api/services", s.requireAuth(s.createService))
	mux.HandleFunc("PATCH /api/services/{id}", s.requireAuth(s.updateService))
	mux.HandleFunc("POST /api/services/{id}/hire", s.requireAuth(s.hireService))
	mux.HandleFunc("POST /api/services/{id}/feature", s.requireAuth(s.featureService))
	// jobs + proposals
	mux.HandleFunc("GET /api/jobs", s.requireAuth(s.listJobs))
	mux.HandleFunc("POST /api/jobs", s.requireAuth(s.createJob))
	mux.HandleFunc("GET /api/jobs/{id}", s.requireAuth(s.getJob))
	mux.HandleFunc("PATCH /api/jobs/{id}", s.requireAuth(s.updateJob))
	mux.HandleFunc("POST /api/jobs/{id}/feature", s.requireAuth(s.featureJob))
	mux.HandleFunc("POST /api/jobs/{id}/proposals", s.requireAuth(s.createProposal))
	mux.HandleFunc("PATCH /api/proposals/{id}", s.requireAuth(s.updateProposal))
	mux.HandleFunc("POST /api/proposals/{id}/hire", s.requireAuth(s.hireProposal))
	// contracts
	mux.HandleFunc("GET /api/contracts", s.requireAuth(s.listContracts))
	mux.HandleFunc("GET /api/contracts/{id}", s.requireAuth(s.getContract))
	mux.HandleFunc("POST /api/contracts/{id}/accept", s.requireAuth(s.contractAccept))
	mux.HandleFunc("POST /api/contracts/{id}/decline", s.requireAuth(s.contractDecline))
	mux.HandleFunc("POST /api/contracts/{id}/cancel", s.requireAuth(s.contractCancel))
	mux.HandleFunc("POST /api/contracts/{id}/deliver", s.requireAuth(s.contractDeliver))
	mux.HandleFunc("POST /api/contracts/{id}/request-changes", s.requireAuth(s.contractRequestChanges))
	mux.HandleFunc("POST /api/contracts/{id}/release", s.requireAuth(s.contractRelease))
	mux.HandleFunc("POST /api/contracts/{id}/dispute", s.requireAuth(s.contractDispute))
	mux.HandleFunc("POST /api/contracts/{id}/statement", s.requireAuth(s.contractStatement))
	mux.HandleFunc("POST /api/contracts/{id}/ask-admin", s.requireAuth(s.contractAskAdmin))
	mux.HandleFunc("POST /api/contracts/{id}/review", s.requireAuth(s.contractReview))
	mux.HandleFunc("GET /api/contracts/{id}/files/{fileId}", s.requireAuth(s.contractFile))
	// admin
	mux.HandleFunc("GET /api/admin/platform-wallet", s.requireAuth(s.adminPlatformWallet))
	mux.HandleFunc("GET /api/admin/cashouts", s.requireAuth(s.adminCashouts))
	mux.HandleFunc("POST /api/admin/cashouts/{id}/review", s.requireAuth(s.adminReviewCashout))
	mux.HandleFunc("GET /api/admin/disputes", s.requireAuth(s.adminDisputes))
	mux.HandleFunc("POST /api/admin/contracts/{id}/resolve", s.requireAuth(s.adminResolveContract))
	mux.HandleFunc("GET /api/admin/fees", s.requireAuth(s.adminFeeSettings))
	mux.HandleFunc("PUT /api/admin/fees", s.requireAuth(s.adminFeeSettings))
	mux.HandleFunc("GET /api/admin/check-books", s.requireAuth(s.adminCheckBooks))
}

// --- shared validation helpers ---

func cleanSkills(in []string, max int) ([]string, bool) {
	if len(in) > max {
		return nil, false
	}
	seen := map[string]bool{}
	out := []string{}
	for _, sk := range in {
		sk = strings.TrimSpace(sk)
		if sk == "" || len(sk) > 30 {
			return nil, false
		}
		if !seen[strings.ToLower(sk)] {
			seen[strings.ToLower(sk)] = true
			out = append(out, sk)
		}
	}
	return out, true
}

func skillsJSON(skills []string) string {
	b, _ := json.Marshal(skills)
	return string(b)
}

func parseSkills(raw string) []string {
	out := []string{}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func validHTTPLink(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > 500 {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func validUploadURL(raw string) bool {
	return raw == "" || (strings.HasPrefix(raw, "/uploads/") && !strings.Contains(raw, ".."))
}

func priceFromInput(amount string, kobo *int64) (int64, bool) {
	v, err := amountInput{Amount: amount, AmountKobo: kobo}.kobo()
	return v, err == nil && v >= priceMinKobo && v <= priceMaxKobo
}

// --- freelancer profiles ---

type portfolioItem struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	ImageURL    string `json:"imageUrl"`
	LinkURL     string `json:"linkUrl"`
}

type review struct {
	ID         int64  `json:"id"`
	ContractID int64  `json:"contractId"`
	ReviewerID int64  `json:"reviewerId"`
	Reviewer   string `json:"reviewer"`
	Stars      int    `json:"stars"`
	Body       string `json:"body"`
	CreatedAt  string `json:"createdAt"`
}

type freelancer struct {
	UserID         int64           `json:"userId"`
	Name           string          `json:"name"`
	Username       string          `json:"username"`
	AvatarURL      string          `json:"avatarUrl"`
	Online         bool            `json:"online"`
	Headline       string          `json:"headline"`
	About          string          `json:"about"`
	Skills         []string        `json:"skills"`
	Availability   string          `json:"availability"`
	Portfolio      []portfolioItem `json:"portfolio"`
	RatingAvg      float64         `json:"ratingAvg"`
	RatingCount    int             `json:"ratingCount"`
	CompletedCount int             `json:"completedCount"`
	Featured       bool            `json:"featured"`
	Reviews        []review        `json:"reviews,omitempty"`
	Services       []service       `json:"services,omitempty"`
	UpdatedAt      string          `json:"updatedAt"`
}

const freelancerSelect = `
SELECT fp.user_id,u.name,u.username,u.avatar_url,
 (u.last_seen<>'' AND u.last_seen>datetime('now','-5 minutes')),
 fp.headline,fp.about,fp.skills_json,fp.availability,fp.updated_at,
 COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),0),
 (SELECT COUNT(*) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),
 (SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=fp.user_id AND c.status IN ('completed','resolved')),
 EXISTS(SELECT 1 FROM services sv WHERE sv.freelancer_id=fp.user_id AND sv.status='active' AND sv.featured_until>datetime('now'))
FROM freelancer_profiles fp JOIN users u ON u.id=fp.user_id `

func scanFreelancer(sc interface{ Scan(...any) error }) (freelancer, error) {
	var f freelancer
	var online, featured int
	var skills string
	err := sc.Scan(&f.UserID, &f.Name, &f.Username, &f.AvatarURL, &online, &f.Headline, &f.About,
		&skills, &f.Availability, &f.UpdatedAt, &f.RatingAvg, &f.RatingCount, &f.CompletedCount, &featured)
	f.Online, f.Featured = online == 1, featured == 1
	f.Skills = parseSkills(skills)
	f.Portfolio = []portfolioItem{}
	return f, err
}

func (s *Server) attachPortfolio(f *freelancer) {
	rows, err := s.db.Query(`SELECT id,title,description,image_url,link_url FROM portfolio_items
		WHERE user_id=? ORDER BY sort,id LIMIT 12`, f.UserID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var p portfolioItem
		if rows.Scan(&p.ID, &p.Title, &p.Description, &p.ImageURL, &p.LinkURL) == nil {
			f.Portfolio = append(f.Portfolio, p)
		}
	}
}

func (s *Server) listFreelancers(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	skill := strings.TrimSpace(r.URL.Query().Get("skill"))
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(q, "%", `\%`), "_", `\_`) + "%"
	skillLike := "%" + strings.ReplaceAll(strings.ReplaceAll(skill, "%", `\%`), "_", `\_`) + "%"
	rows, err := s.db.Query(freelancerSelect+`WHERE u.is_banned=0
		AND (?='' OR u.name LIKE ? ESCAPE '\' OR fp.headline LIKE ? ESCAPE '\' OR fp.about LIKE ? ESCAPE '\' OR fp.skills_json LIKE ? ESCAPE '\')
		AND (?='' OR fp.skills_json LIKE ? ESCAPE '\')
		ORDER BY EXISTS(SELECT 1 FROM services sv WHERE sv.freelancer_id=fp.user_id AND sv.status='active' AND sv.featured_until>datetime('now')) DESC, fp.updated_at DESC LIMIT 100`,
		q, like, like, like, like, skill, skillLike)
	if err != nil {
		fail(w, 500, "could not load freelancers")
		return
	}
	defer rows.Close()
	out := []freelancer{}
	for rows.Next() {
		if f, err := scanFreelancer(rows); err == nil {
			out = append(out, f)
		}
	}
	// exact skill match filter (LIKE is only a pre-filter)
	if skill != "" {
		filtered := out[:0]
		for _, f := range out {
			for _, sk := range f.Skills {
				if strings.EqualFold(sk, skill) {
					filtered = append(filtered, f)
					break
				}
			}
		}
		out = filtered
	}
	s.attachPortfolios(out) // one batched query (perf.go)
	writeJSON(w, 200, out)
}

// recommendedFreelancers: top active profiles — featured first, then by
// completed contracts, rating, and recent activity.
func (s *Server) recommendedFreelancers(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(freelancerSelect + `WHERE u.is_banned=0
		ORDER BY EXISTS(SELECT 1 FROM services sv WHERE sv.freelancer_id=fp.user_id AND sv.status='active' AND sv.featured_until>datetime('now')) DESC,
		 (SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=fp.user_id AND c.status IN ('completed','resolved')) DESC,
		 COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id),0) DESC,
		 (SELECT COUNT(*) FROM contract_reviews r WHERE r.reviewee_id=fp.user_id) DESC,
		 MAX(fp.updated_at, u.last_seen,
		     COALESCE((SELECT MAX(c.updated_at) FROM contracts c WHERE c.freelancer_id=fp.user_id),'')) DESC
		LIMIT 12`)
	if err != nil {
		fail(w, 500, "could not load recommended freelancers")
		return
	}
	defer rows.Close()
	out := []freelancer{}
	for rows.Next() {
		if f, err := scanFreelancer(rows); err == nil {
			out = append(out, f)
		}
	}
	s.attachPortfolios(out) // one batched query (perf.go)
	writeJSON(w, 200, out)
}

func (s *Server) getFreelancer(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	f, err := scanFreelancer(s.db.QueryRow(freelancerSelect+`WHERE fp.user_id=? AND u.is_banned=0`, id))
	if err != nil {
		fail(w, 404, "freelancer profile not found")
		return
	}
	s.attachPortfolio(&f)
	f.Reviews = []review{}
	if rows, err := s.db.Query(`SELECT r.id,r.contract_id,r.reviewer_id,u.name,r.stars,r.body,r.created_at
		FROM contract_reviews r JOIN users u ON u.id=r.reviewer_id
		WHERE r.reviewee_id=? ORDER BY r.id DESC LIMIT 50`, id); err == nil {
		for rows.Next() {
			var rv review
			if rows.Scan(&rv.ID, &rv.ContractID, &rv.ReviewerID, &rv.Reviewer, &rv.Stars, &rv.Body, &rv.CreatedAt) == nil {
				f.Reviews = append(f.Reviews, rv)
			}
		}
		rows.Close()
	}
	f.Services = s.queryServices(user, `WHERE sv.freelancer_id=? AND sv.status='active'`, id)
	writeJSON(w, 200, f)
}

func (s *Server) upsertFreelancerProfile(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Headline     string          `json:"headline"`
		About        string          `json:"about"`
		Skills       []string        `json:"skills"`
		Availability string          `json:"availability"`
		Portfolio    []portfolioItem `json:"portfolio"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Headline, in.About = strings.TrimSpace(in.Headline), strings.TrimSpace(in.About)
	if in.Headline == "" || len(in.Headline) > 100 || len(in.About) > 2000 {
		fail(w, 400, "headline is required (max 100 chars), about max 2,000 chars")
		return
	}
	skills, ok := cleanSkills(in.Skills, 10)
	if !ok {
		fail(w, 400, "up to 10 skills, each 30 characters or fewer")
		return
	}
	if in.Availability == "" {
		in.Availability = "available"
	}
	if in.Availability != "available" && in.Availability != "busy" && in.Availability != "unavailable" {
		fail(w, 400, "availability must be available, busy, or unavailable")
		return
	}
	if len(in.Portfolio) > 12 {
		fail(w, 400, "up to 12 portfolio items")
		return
	}
	for _, p := range in.Portfolio {
		if strings.TrimSpace(p.Title) == "" || len(p.Title) > 100 || len(p.Description) > 500 ||
			!validUploadURL(p.ImageURL) || !validHTTPLink(p.LinkURL) {
			fail(w, 400, "portfolio items need a title, valid image, and http/https link")
			return
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save profile")
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO freelancer_profiles(user_id,headline,about,skills_json,availability)
		VALUES(?,?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET headline=excluded.headline,
		about=excluded.about,skills_json=excluded.skills_json,availability=excluded.availability,
		updated_at=datetime('now')`, user.ID, in.Headline, in.About, skillsJSON(skills), in.Availability); err != nil {
		fail(w, 500, "could not save profile")
		return
	}
	if _, err := tx.Exec(`DELETE FROM portfolio_items WHERE user_id=?`, user.ID); err != nil {
		fail(w, 500, "could not save profile")
		return
	}
	for i, p := range in.Portfolio {
		if _, err := tx.Exec(`INSERT INTO portfolio_items(user_id,title,description,image_url,link_url,sort)
			VALUES(?,?,?,?,?,?)`, user.ID, strings.TrimSpace(p.Title), strings.TrimSpace(p.Description),
			p.ImageURL, strings.TrimSpace(p.LinkURL), i); err != nil {
			fail(w, 500, "could not save profile")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save profile")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteFreelancerProfile(w http.ResponseWriter, r *http.Request, user *User) {
	// Refuse while money/contracts are open; ledger-linked rows are kept.
	var open int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM contracts WHERE freelancer_id=?
		AND status IN ('pending_acceptance','in_progress','delivered','disputed')`, user.ID).Scan(&open)
	if open > 0 {
		fail(w, 409, "finish or settle open contracts before removing your freelancer profile")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not remove profile")
		return
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`DELETE FROM portfolio_items WHERE user_id=?`, user.ID)
	_, _ = tx.Exec(`UPDATE services SET status='paused',updated_at=datetime('now') WHERE freelancer_id=?`, user.ID)
	if _, err := tx.Exec(`DELETE FROM freelancer_profiles WHERE user_id=?`, user.ID); err != nil {
		fail(w, 500, "could not remove profile")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not remove profile")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func hasFreelancerProfileTx(tx *sql.Tx, userID int64) bool {
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM freelancer_profiles WHERE user_id=?`, userID).Scan(&n)
	return n > 0
}

// --- services ---

type service struct {
	ID             int64    `json:"id"`
	FreelancerID   int64    `json:"freelancerId"`
	Freelancer     string   `json:"freelancer"`
	Username       string   `json:"username"`
	AvatarURL      string   `json:"avatarUrl"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Skills         []string `json:"skills"`
	PriceKobo      int64    `json:"priceKobo"`
	DeliveryDays   int      `json:"deliveryDays"`
	Status         string   `json:"status"`
	Featured       bool     `json:"featured"`
	FeaturedTil    string   `json:"featuredUntil"`
	Images         []string `json:"images"`
	VideoURL       string   `json:"videoUrl"`
	VideoPosterURL string   `json:"videoPosterUrl"`
	RatingAvg      float64  `json:"ratingAvg"`
	RatingCount    int      `json:"ratingCount"`
	CreatedAt      string   `json:"createdAt"`
}

const serviceSelect = `
SELECT sv.id,sv.freelancer_id,u.name,u.username,u.avatar_url,sv.title,sv.description,sv.skills_json,
 sv.price_kobo,sv.delivery_days,sv.status,sv.video_url,sv.video_poster_url,
 (sv.featured_until<>'' AND sv.featured_until>datetime('now')),sv.featured_until,sv.created_at,
 COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=sv.freelancer_id),0),
 (SELECT COUNT(*) FROM contract_reviews r WHERE r.reviewee_id=sv.freelancer_id)
FROM services sv JOIN users u ON u.id=sv.freelancer_id `

// The *User argument is unused (kept for authenticated callers); the public
// landing handler passes nil. Do not dereference it without updating that.
func (s *Server) queryServices(_ *User, where string, args ...any) []service {
	rows, err := s.db.Query(serviceSelect+where+`
		ORDER BY (sv.featured_until<>'' AND sv.featured_until>datetime('now')) DESC, sv.id DESC LIMIT 100`, args...)
	if err != nil {
		return []service{}
	}
	defer rows.Close()
	out := []service{}
	for rows.Next() {
		var sv service
		var featured int
		var skills string
		if rows.Scan(&sv.ID, &sv.FreelancerID, &sv.Freelancer, &sv.Username, &sv.AvatarURL, &sv.Title,
			&sv.Description, &skills, &sv.PriceKobo, &sv.DeliveryDays, &sv.Status, &sv.VideoURL, &sv.VideoPosterURL, &featured,
			&sv.FeaturedTil, &sv.CreatedAt, &sv.RatingAvg, &sv.RatingCount) == nil {
			sv.Featured = featured == 1
			sv.Skills = parseSkills(skills)
			sv.Images = []string{}
			out = append(out, sv)
		}
	}
	s.attachServiceImages(out) // one batched query (perf.go)
	return out
}

func (s *Server) listServices(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 100 {
		q = q[:100]
	}
	mine := r.URL.Query().Get("mine") == "1"
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(q, "%", `\%`), "_", `\_`) + "%"
	if mine {
		writeJSON(w, 200, s.queryServices(user, `WHERE sv.freelancer_id=?
			AND (?='' OR sv.title LIKE ? ESCAPE '\' OR sv.description LIKE ? ESCAPE '\' OR sv.skills_json LIKE ? ESCAPE '\')`,
			user.ID, q, like, like, like))
		return
	}
	writeJSON(w, 200, s.queryServices(user, `WHERE sv.status='active' AND u.is_banned=0
		AND (?='' OR sv.title LIKE ? ESCAPE '\' OR sv.description LIKE ? ESCAPE '\' OR sv.skills_json LIKE ? ESCAPE '\')`,
		q, like, like, like))
}

type serviceInput struct {
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Skills         []string `json:"skills"`
	Price          string   `json:"price"`
	PriceKobo      *int64   `json:"priceKobo"`
	DeliveryDays   int      `json:"deliveryDays"`
	Status         string   `json:"status"`
	Images         []string `json:"images"`
	VideoURL       string   `json:"videoUrl"`
	VideoPosterURL string   `json:"videoPosterUrl"`
}

func (in *serviceInput) validate() (int64, []string, string) {
	in.Title, in.Description = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description)
	if in.Title == "" || len(in.Title) > 100 || len(in.Description) > 3000 {
		return 0, nil, "title is required (max 100 chars), description max 3,000 chars"
	}
	skills, ok := cleanSkills(in.Skills, 10)
	if !ok {
		return 0, nil, "up to 10 skills, each 30 characters or fewer"
	}
	price, ok := priceFromInput(in.Price, in.PriceKobo)
	if !ok {
		return 0, nil, "price must be between ₦500 and ₦1,000,000"
	}
	if in.DeliveryDays < 1 || in.DeliveryDays > 90 {
		return 0, nil, "delivery must be 1-90 days"
	}
	if in.Status == "" {
		in.Status = "active"
	}
	if in.Status != "active" && in.Status != "paused" {
		return 0, nil, "status must be active or paused"
	}
	if len(in.Images) > 3 {
		return 0, nil, "up to 3 images"
	}
	for _, img := range in.Images {
		if img == "" || !validUploadURL(img) {
			return 0, nil, "invalid image"
		}
	}
	if !validVideoURL(in.VideoURL) || !validPosterURL(in.VideoPosterURL) {
		return 0, nil, "invalid video"
	}
	return price, skills, ""
}

func (s *Server) createService(w http.ResponseWriter, r *http.Request, user *User) {
	var in serviceInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	price, skills, msg := in.validate()
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not create service")
		return
	}
	defer tx.Rollback()
	if !hasFreelancerProfileTx(tx, user.ID) {
		fail(w, 400, "create a freelancer profile first")
		return
	}
	res, err := tx.Exec(`INSERT INTO services(freelancer_id,title,description,skills_json,price_kobo,delivery_days,status,video_url,video_poster_url)
		VALUES(?,?,?,?,?,?,?,?,?)`, user.ID, in.Title, in.Description, skillsJSON(skills), price, in.DeliveryDays, in.Status, in.VideoURL, in.VideoPosterURL)
	if err != nil {
		fail(w, 500, "could not create service")
		return
	}
	id, _ := res.LastInsertId()
	for i, img := range in.Images {
		_, _ = tx.Exec(`INSERT INTO service_images(service_id,image_url,sort) VALUES(?,?,?)`, id, img, i)
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not create service")
		return
	}
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) updateService(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in serviceInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	price, skills, msg := in.validate()
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not update service")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE services SET title=?,description=?,skills_json=?,price_kobo=?,delivery_days=?,
		status=?,video_url=?,video_poster_url=?,updated_at=datetime('now') WHERE id=? AND freelancer_id=?`,
		in.Title, in.Description, skillsJSON(skills), price, in.DeliveryDays, in.Status, in.VideoURL, in.VideoPosterURL, id, user.ID)
	if err != nil {
		fail(w, 500, "could not update service")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "service not found")
		return
	}
	_, _ = tx.Exec(`DELETE FROM service_images WHERE service_id=?`, id)
	for i, img := range in.Images {
		_, _ = tx.Exec(`INSERT INTO service_images(service_id,image_url,sort) VALUES(?,?,?)`, id, img, i)
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not update service")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// fundContract moves price client -> escrow and creates the contract, all
// inside tx. Caller has validated parties/status inside the same tx.
func fundContract(tx *sql.Tx, source string, serviceID, jobID, proposalID int64,
	client, freelancer *User, freelancerID int64, title string, amount int64, deliveryDays int, status string) (int64, string) {
	if balanceTx(tx, userAccount(client.ID)) < amount {
		return 0, "insufficient balance: add money to your wallet first"
	}
	var fees FeeSettings
	if err := tx.QueryRow(`SELECT commission_bps,deposit_bps,cashout_flat_kobo,featured_flat_kobo,featured_days
		FROM fee_settings WHERE id=1`).Scan(&fees.CommissionBps, &fees.DepositBps,
		&fees.CashoutFlatKobo, &fees.FeaturedFlatKobo, &fees.FeaturedDays); err != nil {
		return 0, "fee settings unavailable"
	}
	var svcArg, jobArg, propArg any
	if serviceID != 0 {
		svcArg = serviceID
	}
	if jobID != 0 {
		jobArg = jobID
	}
	if proposalID != 0 {
		propArg = proposalID
	}
	res, err := tx.Exec(`INSERT INTO contracts(source_type,service_id,job_id,proposal_id,client_id,freelancer_id,
		title,amount_kobo,commission_bps,delivery_days,status) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		source, svcArg, jobArg, propArg, client.ID, freelancerID, title, amount, fees.CommissionBps, deliveryDays, status)
	if err != nil {
		return 0, "could not create contract"
	}
	contractID, _ := res.LastInsertId()
	if _, err := postLedger(tx, "escrow_fund", client.ID, contractID, amount, 0,
		"Escrow funded: "+title, []ledgerEntry{
			{userAccount(client.ID), -amount},
			{acctEscrow, amount},
		}); err != nil {
		return 0, "insufficient balance: add money to your wallet first"
	}
	emitOpsEvent(tx, "escrow_funded", 2, "contract", opsEntityID(contractID), "escrow_funded", "none")
	return contractID, ""
}

func (s *Server) hireService(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "hire_service") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		IdempotencyKey string  `json:"idempotencyKey"`
		PackageID      int64   `json:"packageId"`
		AddonIDs       []int64 `json:"addonIds"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "hire_service", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var freelancerID, price int64
			var title, status string
			var deliveryDays, banned int
			if err := tx.QueryRow(`SELECT sv.freelancer_id,sv.title,sv.price_kobo,sv.delivery_days,sv.status,u.is_banned
				FROM services sv JOIN users u ON u.id=sv.freelancer_id WHERE sv.id=?`, id).
				Scan(&freelancerID, &title, &price, &deliveryDays, &status, &banned); err != nil {
				return nil, 404, "service not found"
			}
			if freelancerID == user.ID {
				return nil, 400, "you cannot hire your own service"
			}
			if status != "active" || banned == 1 {
				return nil, 400, "this service is not available"
			}
			packageName := ""
			revisions := 0
			if in.PackageID != 0 {
				var pkgPrice int64
				var pkgDays, pkgRev int
				if err := tx.QueryRow(`SELECT name,price_kobo,delivery_days,revisions FROM service_packages WHERE id=? AND service_id=?`, in.PackageID, id).Scan(&packageName, &pkgPrice, &pkgDays, &pkgRev); err != nil {
					return nil, 400, "package not found for this service"
				}
				price, deliveryDays, revisions = pkgPrice, pkgDays, pkgRev
			}
			if len(in.AddonIDs) > 10 {
				return nil, 400, "too many add-ons"
			}
			seenAddon := map[int64]bool{}
			for _, addonID := range in.AddonIDs {
				if seenAddon[addonID] {
					continue
				}
				seenAddon[addonID] = true
				var addonPrice int64
				if err := tx.QueryRow(`SELECT price_kobo FROM service_addons WHERE id=? AND service_id=?`, addonID, id).Scan(&addonPrice); err != nil {
					return nil, 400, "add-on not found for this service"
				}
				price += addonPrice
			}
			if price > priceMaxKobo {
				return nil, 400, "total exceeds the maximum contract amount"
			}
			contractID, msg := fundContract(tx, "service", id, 0, 0, user, nil, freelancerID, title, price, deliveryDays, "pending_acceptance")
			if msg != "" {
				return nil, 400, msg
			}
			_, _ = tx.Exec(`UPDATE contracts SET package_name=?,revisions=? WHERE id=?`, packageName, revisions, contractID)
			notifyTx(tx, freelancerID, user.ID, "hired", user.Name+" hired your service: "+title, contractID)
			return map[string]any{"ok": true, "contractId": contractID, "amountKobo": price, "status": "pending_acceptance"}, 201, ""
		})
}

// --- featured listings ---

func (s *Server) featureListing(w http.ResponseWriter, r *http.Request, user *User, table, route string, id int64, key string, useCredit ...bool) {
	s.processReferralRewards()
	s.runMoney(w, r, user, route, key, func(tx *sql.Tx) (map[string]any, int, string) {
		var owner int64
		var status, featuredUntil string
		q := `SELECT freelancer_id,status,featured_until FROM services WHERE id=?`
		if table == "jobs" {
			q = `SELECT client_id,status,featured_until FROM jobs WHERE id=?`
		}
		if err := tx.QueryRow(q, id).Scan(&owner, &status, &featuredUntil); err != nil {
			return nil, 404, "listing not found"
		}
		if owner != user.ID {
			return nil, 403, "only the owner can feature this listing"
		}
		if table == "services" && status != "active" {
			return nil, 400, "only active services can be featured"
		}
		if table == "jobs" && status != "open" {
			return nil, 400, "only open jobs can be featured"
		}
		fees, err := s.feeSettingsTx(tx)
		if err != nil {
			return nil, 500, "fee settings unavailable"
		}
		price := fees.FeaturedFlatKobo
		discount := int64(0)
		var priorBoosts int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM referral_purchases WHERE user_id=? AND product='featured_boost'`, user.ID).Scan(&priorBoosts)
		firstBoost := priorBoosts == 0
		if firstBoost && hasReferrerTx(tx, user.ID) {
			discount = 20000
			if discount > price {
				discount = price
			}
			price -= discount
		}
		creditSpent := int64(0)
		if len(useCredit) > 0 && useCredit[0] && price > 0 {
			var err error
			creditSpent, err = spendCreditTx(tx, user.ID, price, "Kudi Credit spent on featured boost")
			if err != nil {
				return nil, 500, "credit spend failed"
			}
		}
		walletDue := price - creditSpent
		if balanceTx(tx, userAccount(user.ID)) < walletDue {
			return nil, 400, "insufficient balance"
		}
		base := time.Now().UTC()
		if t, err := time.Parse("2006-01-02 15:04:05", featuredUntil); err == nil && t.After(base) {
			base = t
		}
		until := base.Add(time.Duration(fees.FeaturedDays) * 24 * time.Hour).Format("2006-01-02 15:04:05")
		entries := []ledgerEntry{{acctPlatform, price}}
		if walletDue > 0 {
			entries = append(entries, ledgerEntry{userAccount(user.ID), -walletDue})
		}
		if creditSpent > 0 {
			entries = append(entries, ledgerEntry{acctPlatform, -creditSpent})
		}
		if price > 0 {
			if _, err := postLedger(tx, "featured", user.ID, 0, price, price,
				"Featured listing", entries); err != nil {
				return nil, 400, "insufficient balance"
			}
		}
		sourceRef := fmt.Sprintf("boost:%s:%d:%s", table, id, key)
		if _, err := tx.Exec(`INSERT INTO referral_purchases(user_id,product,list_kobo,discount_kobo,credit_kobo,wallet_kobo,source_ref)
			VALUES(?,'featured_boost',?,?,?,?,?)`, user.ID, fees.FeaturedFlatKobo, discount, creditSpent, walletDue, sourceRef); err != nil {
			return nil, 500, "could not record boost purchase"
		}
		if firstBoost && price > 0 {
			if _, err := createReferralRewardTx(tx, user.ID, "first_boost", sourceRef+":reward", 20000, 0, price, 7); err != nil {
				return nil, 500, "referral reward failed"
			}
		}
		if _, err := tx.Exec(`UPDATE `+table+` SET featured_until=?,updated_at=datetime('now') WHERE id=?`, until, id); err != nil {
			return nil, 500, "could not feature listing"
		}
		return map[string]any{"ok": true, "featuredUntil": until, "feeKobo": price, "discountKobo": discount, "creditKobo": creditSpent}, 200, ""
	})
}

func (s *Server) featureService(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "feature_service") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		UseCredit      bool   `json:"useCredit"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.featureListing(w, r, user, "services", "feature_service", id, idempotencyKey(r, in.IdempotencyKey), in.UseCredit)
}

func (s *Server) featureJob(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "feature_job") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		UseCredit      bool   `json:"useCredit"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.featureListing(w, r, user, "jobs", "feature_job", id, idempotencyKey(r, in.IdempotencyKey), in.UseCredit)
}

// --- jobs & proposals ---

type job struct {
	ID           int64      `json:"id"`
	ClientID     int64      `json:"clientId"`
	Client       string     `json:"client"`
	Username     string     `json:"username"`
	AvatarURL    string     `json:"avatarUrl"`
	Title        string     `json:"title"`
	Description  string     `json:"description"`
	Skills       []string   `json:"skills"`
	BudgetKobo   int64      `json:"budgetKobo"`
	Deadline     string     `json:"deadline"`
	Status       string     `json:"status"`
	Featured     bool       `json:"featured"`
	FeaturedTil  string     `json:"featuredUntil"`
	Proposals    int        `json:"proposalCount"`
	CreatedAt    string     `json:"createdAt"`
	MyProposal   *proposal  `json:"myProposal,omitempty"`
	ProposalList []proposal `json:"proposals,omitempty"`
}

type proposal struct {
	ID           int64   `json:"id"`
	JobID        int64   `json:"jobId"`
	FreelancerID int64   `json:"freelancerId"`
	Freelancer   string  `json:"freelancer"`
	Username     string  `json:"username"`
	AvatarURL    string  `json:"avatarUrl"`
	Message      string  `json:"message"`
	PriceKobo    int64   `json:"priceKobo"`
	DeliveryDays int     `json:"deliveryDays"`
	Status       string  `json:"status"`
	RatingAvg    float64 `json:"ratingAvg"`
	RatingCount  int     `json:"ratingCount"`
	CreatedAt    string  `json:"createdAt"`
}

const jobSelect = `
SELECT j.id,j.client_id,u.name,u.username,u.avatar_url,j.title,j.description,j.skills_json,
 j.budget_kobo,j.deadline,j.status,
 (j.featured_until<>'' AND j.featured_until>datetime('now')),j.featured_until,
 (SELECT COUNT(*) FROM proposals p WHERE p.job_id=j.id AND p.status='pending'),j.created_at
FROM jobs j JOIN users u ON u.id=j.client_id `

func scanJob(sc interface{ Scan(...any) error }) (job, error) {
	var j job
	var featured int
	var skills string
	err := sc.Scan(&j.ID, &j.ClientID, &j.Client, &j.Username, &j.AvatarURL, &j.Title, &j.Description,
		&skills, &j.BudgetKobo, &j.Deadline, &j.Status, &featured, &j.FeaturedTil, &j.Proposals, &j.CreatedAt)
	j.Featured = featured == 1
	j.Skills = parseSkills(skills)
	return j, err
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	mine := r.URL.Query().Get("mine") == "1"
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(q, "%", `\%`), "_", `\_`) + "%"
	where := `WHERE u.is_banned=0 AND (?='' OR j.title LIKE ? ESCAPE '\' OR j.description LIKE ? ESCAPE '\' OR j.skills_json LIKE ? ESCAPE '\')`
	args := []any{q, like, like, like}
	if mine {
		where += ` AND j.client_id=?`
		args = append(args, user.ID)
	} else {
		where += ` AND j.status='open'`
	}
	rows, err := s.db.Query(jobSelect+where+`
		ORDER BY (j.featured_until<>'' AND j.featured_until>datetime('now')) DESC, j.id DESC LIMIT 100`, args...)
	if err != nil {
		fail(w, 500, "could not load jobs")
		return
	}
	defer rows.Close()
	out := []job{}
	for rows.Next() {
		if j, err := scanJob(rows); err == nil {
			out = append(out, j)
		}
	}
	writeJSON(w, 200, out)
}

type jobInput struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Skills      []string `json:"skills"`
	Budget      string   `json:"budget"`
	BudgetKobo  *int64   `json:"budgetKobo"`
	Deadline    string   `json:"deadline"`
	Status      string   `json:"status"`
}

func (in *jobInput) validate() (int64, []string, string) {
	in.Title, in.Description = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description)
	if in.Title == "" || len(in.Title) > 100 || len(in.Description) > 3000 {
		return 0, nil, "title is required (max 100 chars), description max 3,000 chars"
	}
	skills, ok := cleanSkills(in.Skills, 10)
	if !ok {
		return 0, nil, "up to 10 skills, each 30 characters or fewer"
	}
	budget, ok := priceFromInput(in.Budget, in.BudgetKobo)
	if !ok {
		return 0, nil, "budget must be between ₦500 and ₦1,000,000"
	}
	if in.Deadline != "" {
		if _, ok := parseEventTime(in.Deadline); !ok {
			if _, err := time.Parse("2006-01-02", in.Deadline); err != nil {
				return 0, nil, "deadline must be a valid date"
			}
		}
	}
	return budget, skills, ""
}

func (s *Server) createJob(w http.ResponseWriter, r *http.Request, user *User) {
	var in jobInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	budget, skills, msg := in.validate()
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	if !s.checkContentGuards(w, r, user, "job", in.Title+" "+in.Description) {
		return
	}
	res, err := s.db.Exec(`INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,deadline)
		VALUES(?,?,?,?,?,?)`, user.ID, in.Title, in.Description, skillsJSON(skills), budget, strings.TrimSpace(in.Deadline))
	if err != nil {
		fail(w, 500, "could not post job")
		return
	}
	id, _ := res.LastInsertId()
	s.notifyJobAlerts(user, id, in.Title, in.Description, skills, budget)
	go s.notifySkillMatchesForJob(id)
	go s.telegramPostJobToChannel(id)
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) updateJob(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in jobInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	// Status-only updates (close / reopen) may omit the rest.
	if in.Title == "" && (in.Status == "closed" || in.Status == "open") {
		res, err := s.db.Exec(`UPDATE jobs SET status=?,updated_at=datetime('now')
			WHERE id=? AND client_id=? AND status<>'filled'`, in.Status, id, user.ID)
		if err != nil {
			fail(w, 500, "could not update job")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			fail(w, 404, "job not found or already filled")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	budget, skills, msg := in.validate()
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	if in.Status == "" {
		in.Status = "open"
	}
	if in.Status != "open" && in.Status != "closed" {
		fail(w, 400, "status must be open or closed")
		return
	}
	if !s.checkSpamLinks(w, r, user, "job", in.Title+" "+in.Description) {
		return
	}
	res, err := s.db.Exec(`UPDATE jobs SET title=?,description=?,skills_json=?,budget_kobo=?,deadline=?,
		status=?,updated_at=datetime('now') WHERE id=? AND client_id=? AND status<>'filled'`,
		in.Title, in.Description, skillsJSON(skills), budget, strings.TrimSpace(in.Deadline), in.Status, id, user.ID)
	if err != nil {
		fail(w, 500, "could not update job")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "job not found or already filled")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	j, err := scanJob(s.db.QueryRow(jobSelect+`WHERE j.id=?`, id))
	if err != nil {
		fail(w, 404, "job not found")
		return
	}
	if j.Status != "open" && j.ClientID != user.ID && !user.IsAdmin {
		fail(w, 404, "job not found")
		return
	}
	// Proposals: client and admins see all; a freelancer sees only their own.
	rows, err := s.db.Query(`SELECT p.id,p.job_id,p.freelancer_id,u.name,u.username,u.avatar_url,p.message,
		p.price_kobo,p.delivery_days,p.status,
		COALESCE((SELECT AVG(stars) FROM contract_reviews r WHERE r.reviewee_id=p.freelancer_id),0),
		(SELECT COUNT(*) FROM contract_reviews r WHERE r.reviewee_id=p.freelancer_id),p.created_at
		FROM proposals p JOIN users u ON u.id=p.freelancer_id
		WHERE p.job_id=? AND (? OR p.freelancer_id=?) ORDER BY p.id`,
		id, j.ClientID == user.ID || user.IsAdmin, user.ID)
	if err == nil {
		j.ProposalList = []proposal{}
		for rows.Next() {
			var p proposal
			if rows.Scan(&p.ID, &p.JobID, &p.FreelancerID, &p.Freelancer, &p.Username, &p.AvatarURL,
				&p.Message, &p.PriceKobo, &p.DeliveryDays, &p.Status, &p.RatingAvg, &p.RatingCount, &p.CreatedAt) == nil {
				if p.FreelancerID == user.ID {
					cp := p
					j.MyProposal = &cp
				}
				j.ProposalList = append(j.ProposalList, p)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, j)
}

type proposalInput struct {
	Message      string `json:"message"`
	Price        string `json:"price"`
	PriceKobo    *int64 `json:"priceKobo"`
	DeliveryDays int    `json:"deliveryDays"`
	Status       string `json:"status"`
}

func (in *proposalInput) validate() (int64, string) {
	in.Message = strings.TrimSpace(in.Message)
	if len(in.Message) > 2000 {
		return 0, "proposal message max 2,000 chars"
	}
	price, ok := priceFromInput(in.Price, in.PriceKobo)
	if !ok {
		return 0, "price must be between ₦500 and ₦1,000,000"
	}
	if in.DeliveryDays < 1 || in.DeliveryDays > 90 {
		return 0, "delivery must be 1-90 days"
	}
	return price, ""
}

func (s *Server) createProposal(w http.ResponseWriter, r *http.Request, user *User) {
	jobID, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in proposalInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	price, msg := in.validate()
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not send proposal")
		return
	}
	defer tx.Rollback()
	var clientID int64
	var title, status string
	if err := tx.QueryRow(`SELECT client_id,title,status FROM jobs WHERE id=?`, jobID).
		Scan(&clientID, &title, &status); err != nil {
		fail(w, 404, "job not found")
		return
	}
	if clientID == user.ID {
		fail(w, 400, "you cannot apply to your own job")
		return
	}
	if status != "open" {
		fail(w, 400, "this job is not open")
		return
	}
	if !hasFreelancerProfileTx(tx, user.ID) {
		fail(w, 400, "create a freelancer profile first")
		return
	}
	// One proposal per freelancer per job; a withdrawn one can be resubmitted.
	res, err := tx.Exec(`INSERT INTO proposals(job_id,freelancer_id,message,price_kobo,delivery_days)
		VALUES(?,?,?,?,?)
		ON CONFLICT(job_id,freelancer_id) DO UPDATE SET message=excluded.message,
		  price_kobo=excluded.price_kobo,delivery_days=excluded.delivery_days,
		  status='pending',updated_at=datetime('now')
		WHERE proposals.status='withdrawn'`,
		jobID, user.ID, in.Message, price, in.DeliveryDays)
	if err != nil {
		fail(w, 500, "could not send proposal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "you already have a proposal on this job; edit it instead")
		return
	}
	var proposalID int64
	_ = tx.QueryRow(`SELECT id FROM proposals WHERE job_id=? AND freelancer_id=?`, jobID, user.ID).Scan(&proposalID)
	notifyTx(tx, clientID, user.ID, "proposal", user.Name+" sent a proposal for: "+title, jobID)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not send proposal")
		return
	}
	writeJSON(w, 201, map[string]int64{"id": proposalID})
}

func (s *Server) updateProposal(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in proposalInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if in.Status == "withdrawn" {
		res, err := s.db.Exec(`UPDATE proposals SET status='withdrawn',updated_at=datetime('now')
			WHERE id=? AND freelancer_id=? AND status='pending'`, id, user.ID)
		if err != nil {
			fail(w, 500, "could not withdraw proposal")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			fail(w, 404, "pending proposal not found")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	price, msg := in.validate()
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	res, err := s.db.Exec(`UPDATE proposals SET message=?,price_kobo=?,delivery_days=?,updated_at=datetime('now')
		WHERE id=? AND freelancer_id=? AND status='pending'`,
		in.Message, price, in.DeliveryDays, id, user.ID)
	if err != nil {
		fail(w, 500, "could not update proposal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "pending proposal not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) hireProposal(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "hire_proposal") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "hire_proposal", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var jobID, freelancerID, price int64
			var deliveryDays int
			var pStatus, jStatus, title string
			var clientID int64
			if err := tx.QueryRow(`SELECT p.job_id,p.freelancer_id,p.price_kobo,p.delivery_days,p.status,
				j.client_id,j.status,j.title FROM proposals p JOIN jobs j ON j.id=p.job_id WHERE p.id=?`, id).
				Scan(&jobID, &freelancerID, &price, &deliveryDays, &pStatus, &clientID, &jStatus, &title); err != nil {
				return nil, 404, "proposal not found"
			}
			if clientID != user.ID {
				return nil, 403, "only the job owner can hire"
			}
			if pStatus != "pending" || jStatus != "open" {
				return nil, 409, "this proposal or job is no longer open"
			}
			// Conditional job fill first: concurrent hires, only one wins.
			res, err := tx.Exec(`UPDATE jobs SET status='filled',updated_at=datetime('now')
				WHERE id=? AND status='open'`, jobID)
			if err != nil {
				return nil, 500, "could not hire"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "this job was just filled"
			}
			res, err = tx.Exec(`UPDATE proposals SET status='hired',updated_at=datetime('now')
				WHERE id=? AND status='pending'`, id)
			if err != nil {
				return nil, 500, "could not hire"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "this proposal is no longer pending"
			}
			contractID, msg := fundContract(tx, "job", 0, jobID, id, user, nil, freelancerID, title, price, deliveryDays, "in_progress")
			if msg != "" {
				return nil, 400, msg
			}
			// Notify other pending applicants; mark them rejected.
			rows, err := tx.Query(`SELECT freelancer_id FROM proposals
				WHERE job_id=? AND status='pending' AND id<>?`, jobID, id)
			var others []int64
			if err == nil {
				for rows.Next() {
					var other int64
					if rows.Scan(&other) == nil {
						others = append(others, other)
					}
				}
				rows.Close()
			}
			_, _ = tx.Exec(`UPDATE proposals SET status='rejected',updated_at=datetime('now')
				WHERE job_id=? AND status='pending' AND id<>?`, jobID, id)
			for _, other := range others {
				notifyTx(tx, other, user.ID, "proposal_rejected",
					"The job \""+title+"\" was filled by another freelancer", jobID)
			}
			notifyTx(tx, freelancerID, user.ID, "hired", user.Name+" hired you for: "+title, contractID)
			return map[string]any{"ok": true, "contractId": contractID, "amountKobo": price, "status": "in_progress"}, 201, ""
		})
}

// --- contracts ---

type contract struct {
	ID                 int64       `json:"id"`
	SourceType         string      `json:"sourceType"`
	ServiceID          int64       `json:"serviceId"`
	JobID              int64       `json:"jobId"`
	ClientID           int64       `json:"clientId"`
	Client             string      `json:"client"`
	FreelancerID       int64       `json:"freelancerId"`
	Freelancer         string      `json:"freelancer"`
	Title              string      `json:"title"`
	AmountKobo         int64       `json:"amountKobo"`
	CommissionBps      int64       `json:"commissionBps"`
	DeliveryDays       int         `json:"deliveryDays"`
	Status             string      `json:"status"`
	DeliveredAt        string      `json:"deliveredAt"`
	Resolution         string      `json:"resolution"`
	Kind               string      `json:"kind"`
	HourlyRateKobo     int64       `json:"hourlyRateKobo"`
	WeeklyLimitMinutes int         `json:"weeklyLimitMinutes"`
	ReleasedKobo       int64       `json:"releasedKobo"`
	RefundedKobo       int64       `json:"refundedKobo"`
	RemainingKobo      int64       `json:"remainingKobo"`
	Revisions          int         `json:"revisions"`
	PackageName        string      `json:"packageName"`
	CreatedAt          string      `json:"createdAt"`
	UpdatedAt          string      `json:"updatedAt"`
	Deliveries         []delivery  `json:"deliveries,omitempty"`
	Statements         []statement `json:"statements,omitempty"`
	Reviews            []review    `json:"reviews,omitempty"`
	MyReview           bool        `json:"myReview"`
}

type delivery struct {
	ID        int64          `json:"id"`
	Note      string         `json:"note"`
	LinkURL   string         `json:"linkUrl"`
	CreatedAt string         `json:"createdAt"`
	Files     []deliveryFile `json:"files"`
}

type deliveryFile struct {
	ID          int64  `json:"id"`
	ContentType string `json:"contentType"`
	SizeBytes   int64  `json:"sizeBytes"`
	URL         string `json:"url"`
}

type statement struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"userId"`
	User      string `json:"user"`
	Kind      string `json:"kind"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

const contractSelect = `
SELECT c.id,c.source_type,COALESCE(c.service_id,0),COALESCE(c.job_id,0),c.client_id,cu.name,
 c.freelancer_id,fu.name,c.title,c.amount_kobo,c.commission_bps,c.delivery_days,c.status,
 c.delivered_at,c.resolution,c.created_at,c.updated_at,
 COALESCE(c.kind,'fixed'),COALESCE(c.hourly_rate_kobo,0),COALESCE(c.weekly_limit_minutes,0),
 COALESCE(c.released_kobo,0),COALESCE(c.refunded_kobo,0),COALESCE(c.revisions,0),COALESCE(c.package_name,'')
FROM contracts c JOIN users cu ON cu.id=c.client_id JOIN users fu ON fu.id=c.freelancer_id `

func scanContract(sc interface{ Scan(...any) error }) (contract, error) {
	var c contract
	err := sc.Scan(&c.ID, &c.SourceType, &c.ServiceID, &c.JobID, &c.ClientID, &c.Client,
		&c.FreelancerID, &c.Freelancer, &c.Title, &c.AmountKobo, &c.CommissionBps, &c.DeliveryDays,
		&c.Status, &c.DeliveredAt, &c.Resolution, &c.CreatedAt, &c.UpdatedAt,
		&c.Kind, &c.HourlyRateKobo, &c.WeeklyLimitMinutes, &c.ReleasedKobo, &c.RefundedKobo,
		&c.Revisions, &c.PackageName)
	c.RemainingKobo = c.AmountKobo - c.ReleasedKobo - c.RefundedKobo
	if c.RemainingKobo < 0 {
		c.RemainingKobo = 0
	}
	return c, err
}

func (s *Server) listContracts(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(contractSelect+`WHERE c.client_id=? OR c.freelancer_id=?
		ORDER BY c.id DESC LIMIT 100`, user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not load contracts")
		return
	}
	defer rows.Close()
	out := []contract{}
	for rows.Next() {
		if c, err := scanContract(rows); err == nil {
			out = append(out, c)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) loadContractDetail(user *User, id int64, adminOK bool) (contract, bool) {
	c, err := scanContract(s.db.QueryRow(contractSelect+`WHERE c.id=?`, id))
	if err != nil {
		return c, false
	}
	if c.ClientID != user.ID && c.FreelancerID != user.ID && !(adminOK && user.IsAdmin) {
		return c, false
	}
	c.Deliveries = []delivery{}
	if rows, err := s.db.Query(`SELECT id,note,link_url,created_at FROM contract_deliveries
		WHERE contract_id=? ORDER BY id`, id); err == nil {
		for rows.Next() {
			var d delivery
			if rows.Scan(&d.ID, &d.Note, &d.LinkURL, &d.CreatedAt) == nil {
				d.Files = []deliveryFile{}
				c.Deliveries = append(c.Deliveries, d)
			}
		}
		rows.Close()
	}
	for i := range c.Deliveries {
		if rows, err := s.db.Query(`SELECT id,content_type,size_bytes FROM delivery_files
			WHERE delivery_id=? ORDER BY id`, c.Deliveries[i].ID); err == nil {
			for rows.Next() {
				var f deliveryFile
				if rows.Scan(&f.ID, &f.ContentType, &f.SizeBytes) == nil {
					f.URL = fmt.Sprintf("/api/contracts/%d/files/%d", id, f.ID)
					c.Deliveries[i].Files = append(c.Deliveries[i].Files, f)
				}
			}
			rows.Close()
		}
	}
	c.Statements = []statement{}
	if rows, err := s.db.Query(`SELECT st.id,st.user_id,u.name,st.kind,st.body,st.created_at
		FROM contract_statements st JOIN users u ON u.id=st.user_id
		WHERE st.contract_id=? ORDER BY st.id`, id); err == nil {
		for rows.Next() {
			var st statement
			if rows.Scan(&st.ID, &st.UserID, &st.User, &st.Kind, &st.Body, &st.CreatedAt) == nil {
				c.Statements = append(c.Statements, st)
			}
		}
		rows.Close()
	}
	c.Reviews = []review{}
	if rows, err := s.db.Query(`SELECT r.id,r.contract_id,r.reviewer_id,u.name,r.stars,r.body,r.created_at
		FROM contract_reviews r JOIN users u ON u.id=r.reviewer_id WHERE r.contract_id=? ORDER BY r.id`, id); err == nil {
		for rows.Next() {
			var rv review
			if rows.Scan(&rv.ID, &rv.ContractID, &rv.ReviewerID, &rv.Reviewer, &rv.Stars, &rv.Body, &rv.CreatedAt) == nil {
				if rv.ReviewerID == user.ID {
					c.MyReview = true
				}
				c.Reviews = append(c.Reviews, rv)
			}
		}
		rows.Close()
	}
	return c, true
}

func (s *Server) getContract(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	c, ok := s.loadContractDetail(user, id, true)
	if !ok {
		fail(w, 404, "contract not found")
		return
	}
	writeJSON(w, 200, c)
}

// contractTx loads a contract inside tx and checks the caller is a party.
func contractTx(tx *sql.Tx, id int64) (contract, error) {
	return scanContract(tx.QueryRow(contractSelect+`WHERE c.id=?`, id))
}

func transitionTx(tx *sql.Tx, id int64, from []string, to string) (bool, error) {
	placeholders := make([]string, len(from))
	args := []any{to, id}
	for i, st := range from {
		placeholders[i] = "?"
		args = append(args, st)
	}
	res, err := tx.Exec(`UPDATE contracts SET status=?,updated_at=datetime('now')
		WHERE id=? AND status IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// refundEscrow returns the full escrow amount to the client.
func refundEscrow(tx *sql.Tx, actor *User, c contract, kind, memo string) error {
	// Central freeze enforcement: no escrow movement while frozen.
	// (Admin settle clears the freeze in-tx before calling this.)
	if escrowFrozenTx(tx, c.ID) {
		return errEscrowFrozen
	}
	remaining := c.AmountKobo - c.ReleasedKobo - c.RefundedKobo
	if remaining <= 0 {
		return nil
	}
	if _, err := tx.Exec(`UPDATE contracts SET refunded_kobo=refunded_kobo+? WHERE id=?`, remaining, c.ID); err != nil {
		return err
	}
	_, err := postLedger(tx, kind, actor.ID, c.ID, remaining, 0, memo, []ledgerEntry{
		{acctEscrow, -remaining},
		{userAccount(c.ClientID), remaining},
	})
	if err == nil && c.ReleasedKobo == 0 {
		err = clawbackReferralRewardsTx(tx, fmt.Sprintf("contract:%d:", c.ID), "contract escrow refunded")
	}
	return err
}

// releaseEscrow pays the freelancer minus commission; commission to platform.
func releaseEscrow(tx *sql.Tx, actor *User, c contract, freelancerShare int64, kind string) (commission int64, err error) {
	if escrowFrozenTx(tx, c.ID) {
		return 0, errEscrowFrozen
	}
	remaining := c.AmountKobo - c.ReleasedKobo - c.RefundedKobo
	if freelancerShare > remaining {
		freelancerShare = remaining
	}
	if freelancerShare < 0 {
		freelancerShare = 0
	}
	commission = feeFromBps(freelancerShare, c.CommissionBps)
	clientShare := remaining - freelancerShare
	entries := []ledgerEntry{{acctEscrow, -remaining}}
	if clientShare > 0 {
		entries = append(entries, ledgerEntry{userAccount(c.ClientID), clientShare})
	}
	if freelancerShare-commission > 0 {
		entries = append(entries, ledgerEntry{userAccount(c.FreelancerID), freelancerShare - commission})
	}
	if commission > 0 {
		entries = append(entries, ledgerEntry{acctPlatform, commission})
	}
	if _, err := tx.Exec(`UPDATE contracts SET released_kobo=released_kobo+?,refunded_kobo=refunded_kobo+? WHERE id=?`, freelancerShare, clientShare, c.ID); err != nil {
		return 0, err
	}
	_, err = postLedger(tx, kind, actor.ID, c.ID, remaining, commission,
		"Escrow released: "+c.Title, entries)
	return commission, err
}

func maybeReopenJobTx(tx *sql.Tx, c contract) {
	if c.JobID != 0 {
		// Client may reopen a filled job after a refund; leave filled and let
		// the client reopen via PATCH (status open) — but filled blocks that,
		// so move it to closed, which the owner can reopen.
		_, _ = tx.Exec(`UPDATE jobs SET status='closed',updated_at=datetime('now')
			WHERE id=? AND status='filled'`, c.JobID)
	}
}

func (s *Server) contractAccept(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not accept")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || c.FreelancerID != user.ID {
		fail(w, 404, "contract not found")
		return
	}
	ok, err := transitionTx(tx, id, []string{"pending_acceptance"}, "in_progress")
	if err != nil || !ok {
		fail(w, 409, "contract is not awaiting acceptance")
		return
	}
	notifyTx(tx, c.ClientID, user.ID, "order_accepted", user.Name+" accepted your order: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not accept")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "in_progress"})
}

// decline (freelancer, pending) / cancel (client pre-acceptance, or
// freelancer in-progress): full refund either way.
func (s *Server) contractRefund(w http.ResponseWriter, r *http.Request, user *User, mode string) {
	route := "contract_" + mode
	if !s.moneyGuard(w, r, user, route) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, route, idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			c, err := contractTx(tx, id)
			if err != nil {
				return nil, 404, "contract not found"
			}
			var from []string
			switch mode {
			case "decline":
				if c.FreelancerID != user.ID {
					return nil, 404, "contract not found"
				}
				from = []string{"pending_acceptance"}
			case "cancel":
				if c.ClientID == user.ID {
					from = []string{"pending_acceptance"} // client: pre-acceptance only
				} else if c.FreelancerID == user.ID {
					from = []string{"pending_acceptance", "in_progress"}
				} else {
					return nil, 404, "contract not found"
				}
			}
			ok, err := transitionTx(tx, id, from, "cancelled")
			if err != nil || !ok {
				return nil, 409, "contract cannot be " + mode + "d in its current state"
			}
			if err := refundEscrow(tx, user, c, "escrow_refund", "Escrow refunded: "+c.Title); err != nil {
				if errors.Is(err, errEscrowFrozen) {
					return nil, 409, "escrow is frozen for this contract — an admin must unfreeze it first"
				}
				return nil, 500, "refund failed"
			}
			maybeReopenJobTx(tx, c)
			other := c.ClientID
			kind := "order_declined"
			if user.ID == c.ClientID {
				other, kind = c.FreelancerID, "order_cancelled"
			}
			notifyTx(tx, other, user.ID, kind, user.Name+" "+mode+"d the contract: "+c.Title+". Escrow refunded.", id)
			notifyTx(tx, c.ClientID, user.ID, "refunded", "Escrow refunded for: "+c.Title, id)
			return map[string]any{"ok": true, "status": "cancelled", "refundedKobo": c.AmountKobo}, 200, ""
		})
}

func (s *Server) contractDecline(w http.ResponseWriter, r *http.Request, user *User) {
	s.contractRefund(w, r, user, "decline")
}

func (s *Server) contractCancel(w http.ResponseWriter, r *http.Request, user *User) {
	s.contractRefund(w, r, user, "cancel")
}

func (s *Server) contractDeliver(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	// Small in-memory threshold: file parts spill to temp files instead of
	// RAM (the 16MB MaxBytesReader above still caps the total body).
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		fail(w, 400, "delivery files must total 15MB or less")
		return
	}
	defer r.MultipartForm.RemoveAll()
	note := strings.TrimSpace(r.FormValue("note"))
	link := strings.TrimSpace(r.FormValue("linkUrl"))
	if len(note) > 3000 || !validHTTPLink(link) {
		fail(w, 400, "note max 3,000 chars and link must be http/https")
		return
	}
	files := r.MultipartForm.File["files"]
	if len(files) > 3 {
		fail(w, 400, "up to 3 delivery images")
		return
	}
	type savedFile struct {
		name, contentType string
		size              int64
		quotaID           int64
		img               processedImage
	}
	var saved []savedFile
	cleanup := func() {
		for _, f := range saved {
			_ = os.Remove(filepath.Join(s.dataDir, "private_uploads", f.name))
			s.releaseUploadQuota(f.quotaID)
		}
	}
	for _, header := range files {
		if header.Size > maxUploadBytes {
			cleanup()
			fail(w, 400, "each delivery image must be 5MB or smaller")
			return
		}
		file, err := header.Open()
		if err != nil {
			cleanup()
			fail(w, 400, "could not read delivery file")
			return
		}
		data, rerr := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
		file.Close()
		if rerr != nil || len(data) > maxUploadBytes {
			cleanup()
			fail(w, 400, "each delivery image must be 5MB or smaller")
			return
		}
		// Daily quota counts delivery images too; reserve before
		// processing, release on any failure (cleanup above).
		quotaID, problem := s.reserveUploadQuota(user.ID, "delivery", int64(len(data)))
		if problem != "" {
			cleanup()
			fail(w, 429, problem)
			return
		}
		// Gentler than public uploads (2560px, q88) so delivered work
		// keeps its quality while still being recompressed.
		img, problem := processImage(data, 2560, 88)
		if problem != "" {
			s.releaseUploadQuota(quotaID)
			cleanup()
			fail(w, 400, problem)
			return
		}
		if s.imageBlocked(data, img.data) {
			s.releaseUploadQuota(quotaID)
			cleanup()
			s.recordAbuseEvent(r, user.ID, "image_blocklisted", "delivery image matched the image hash blocklist")
			fail(w, 400, "that image can't be uploaded")
			return
		}
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			s.releaseUploadQuota(quotaID)
			cleanup()
			fail(w, 500, "upload failed")
			return
		}
		name := fmt.Sprintf("%x%s", raw, img.ext)
		out, err := os.OpenFile(filepath.Join(s.dataDir, "private_uploads", name),
			os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			s.releaseUploadQuota(quotaID)
			cleanup()
			fail(w, 500, "upload failed")
			return
		}
		_, werr := out.Write(img.data)
		cerr := out.Close()
		if werr != nil || cerr != nil {
			_ = os.Remove(filepath.Join(s.dataDir, "private_uploads", name))
			s.releaseUploadQuota(quotaID)
			cleanup()
			fail(w, 500, "upload failed")
			return
		}
		saved = append(saved, savedFile{name, img.contentType, int64(len(img.data)), quotaID, img})
	}

	tx, err := s.db.Begin()
	if err != nil {
		cleanup()
		fail(w, 500, "could not deliver")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || c.FreelancerID != user.ID {
		cleanup()
		fail(w, 404, "contract not found")
		return
	}
	ok, err := transitionTx(tx, id, []string{"in_progress"}, "delivered")
	if err != nil || !ok {
		cleanup()
		fail(w, 409, "contract is not in progress")
		return
	}
	if _, err := tx.Exec(`UPDATE contracts SET delivered_at=datetime('now') WHERE id=?`, id); err != nil {
		cleanup()
		fail(w, 500, "could not deliver")
		return
	}
	res, err := tx.Exec(`INSERT INTO contract_deliveries(contract_id,note,link_url) VALUES(?,?,?)`, id, note, link)
	if err != nil {
		cleanup()
		fail(w, 500, "could not deliver")
		return
	}
	deliveryID, _ := res.LastInsertId()
	for _, f := range saved {
		if _, err := tx.Exec(`INSERT INTO delivery_files(delivery_id,contract_id,stored_name,content_type,size_bytes)
			VALUES(?,?,?,?,?)`, deliveryID, id, f.name, f.contentType, f.size); err != nil {
			cleanup()
			fail(w, 500, "could not deliver")
			return
		}
	}
	notifyTx(tx, c.ClientID, user.ID, "delivered", user.Name+" delivered: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		cleanup()
		fail(w, 500, "could not deliver")
		return
	}
	for _, f := range saved {
		s.finishUploadQuota(f.quotaID, f.name, f.img)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "delivered", "deliveryId": deliveryID})
}

func (s *Server) contractFile(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	fileID, _ := strconv.ParseInt(r.PathValue("fileId"), 10, 64)
	// Access checked on every download: contract parties (or admin) only.
	var storedName, contentType string
	var clientID, freelancerID int64
	err := s.db.QueryRow(`SELECT f.stored_name,f.content_type,c.client_id,c.freelancer_id
		FROM delivery_files f JOIN contracts c ON c.id=f.contract_id
		WHERE f.id=? AND f.contract_id=?`, fileID, id).
		Scan(&storedName, &contentType, &clientID, &freelancerID)
	// Admin means the same as on the dispute-evidence download:
	// legacy is_admin or a staff admin/master role. Everyone else
	// gets the identical 404 as a nonexistent file id.
	isAdmin := user.IsAdmin || s.hasStaffRole(user, staffRoleAdmin)
	if err != nil || (user.ID != clientID && user.ID != freelancerID && !isAdmin) {
		fail(w, 404, "file not found")
		return
	}
	// Stored names are server-generated random image names; anything
	// else in the row is not served. safeJoin also resolves symlinks,
	// so a planted link inside private_uploads cannot escape it
	// (filepath.Base + ServeFile followed symlinks).
	if !validUploadName(storedName) || filepath.Base(storedName) != storedName {
		fail(w, 404, "file not found")
		return
	}
	full, ok := safeJoin(filepath.Join(s.dataDir, "private_uploads"), storedName)
	if !ok {
		fail(w, 404, "file not found")
		return
	}
	f, err := os.Open(full)
	if err != nil {
		fail(w, 404, "file not found")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		fail(w, 404, "file not found")
		return
	}
	// Delivery files are re-encoded images only; never trust a stored
	// content type outside that allowlist to render inline.
	disposition := "inline"
	switch contentType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		contentType = "application/octet-stream"
		disposition = "attachment"
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Disposition", disposition+`; filename="`+storedName+`"`)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, storedName, info.ModTime(), f)
}

func (s *Server) contractRequestChanges(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Note string `json:"note"`
	}
	_ = readJSON(r, &in)
	in.Note = strings.TrimSpace(in.Note)
	if in.Note == "" || len(in.Note) > 2000 {
		fail(w, 400, "describe the changes you need (max 2,000 chars)")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not request changes")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || c.ClientID != user.ID {
		fail(w, 404, "contract not found")
		return
	}
	ok, err := transitionTx(tx, id, []string{"delivered"}, "in_progress")
	if err != nil || !ok {
		fail(w, 409, "contract has not been delivered")
		return
	}
	_, _ = tx.Exec(`INSERT INTO contract_statements(contract_id,user_id,kind,body) VALUES(?,?,'changes_requested',?)`,
		id, user.ID, in.Note)
	notifyTx(tx, c.FreelancerID, user.ID, "changes_requested", user.Name+" requested changes on: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not request changes")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "in_progress"})
}

func (s *Server) contractRelease(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "contract_release") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "contract_release", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			c, err := contractTx(tx, id)
			if err != nil || c.ClientID != user.ID {
				return nil, 404, "contract not found"
			}
			if escrowFrozenTx(tx, id) {
				return nil, 409, "escrow is frozen for this contract — an admin must unfreeze it before release"
			}
			ok, err := transitionTx(tx, id, []string{"delivered"}, "completed")
			if err != nil || !ok {
				return nil, 409, "contract is not delivered, so escrow cannot be released"
			}
			commission, err := releaseEscrow(tx, user, c, c.RemainingKobo, "escrow_release")
			if err != nil {
				if errors.Is(err, errEscrowFrozen) {
					return nil, 409, "escrow is frozen for this contract — an admin must unfreeze it before release"
				}
				return nil, 500, "release failed"
			}
			if err := maybeRewardReferralTx(tx, id, c.ClientID, c.FreelancerID); err != nil {
				return nil, 500, "release failed"
			}
			notifyTx(tx, c.FreelancerID, user.ID, "released",
				user.Name+" released escrow for: "+c.Title, id)
			return map[string]any{"ok": true, "status": "completed", "amountKobo": c.RemainingKobo,
				"commissionKobo": commission, "freelancerNetKobo": c.RemainingKobo - commission}, 200, ""
		})
}

func (s *Server) contractDispute(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Reason string `json:"reason"`
	}
	_ = readJSON(r, &in)
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" || len(in.Reason) > 2000 {
		fail(w, 400, "explain the dispute (max 2,000 chars)")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not open dispute")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || (c.ClientID != user.ID && c.FreelancerID != user.ID) {
		fail(w, 404, "contract not found")
		return
	}
	// Client: in progress or delivered. Freelancer: in progress only here;
	// after delivery they use ask-admin once 3 days pass (no auto-release).
	from := []string{"in_progress"}
	if c.ClientID == user.ID {
		from = []string{"in_progress", "delivered"}
	}
	ok, err := transitionTx(tx, id, from, "disputed")
	if err != nil || !ok {
		return409(w)
		return
	}
	_, _ = tx.Exec(`INSERT INTO contract_statements(contract_id,user_id,kind,body) VALUES(?,?,'dispute',?)`,
		id, user.ID, in.Reason)
	other := c.FreelancerID
	if user.ID == c.FreelancerID {
		other = c.ClientID
	}
	notifyTx(tx, other, user.ID, "dispute_opened", user.Name+" opened a dispute on: "+c.Title, id)
	notifyAdminsTx(tx, user.ID, "dispute_opened", "New dispute on contract: "+c.Title, id)
	emitOpsEvent(tx, "escrow_dispute", 3, "contract", opsEntityID(id), "dispute_opened", "lee_approval")
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not open dispute")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "disputed"})
}

func return409(w http.ResponseWriter) {
	fail(w, 409, "contract cannot be disputed in its current state")
}

func (s *Server) contractStatement(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Body string `json:"body"`
	}
	_ = readJSON(r, &in)
	in.Body = strings.TrimSpace(in.Body)
	if in.Body == "" || len(in.Body) > 2000 {
		fail(w, 400, "statement must be 1-2,000 chars")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not add statement")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || (c.ClientID != user.ID && c.FreelancerID != user.ID) {
		fail(w, 404, "contract not found")
		return
	}
	if c.Status != "disputed" {
		fail(w, 409, "statements are for disputed contracts")
		return
	}
	_, _ = tx.Exec(`INSERT INTO contract_statements(contract_id,user_id,kind,body) VALUES(?,?,'statement',?)`,
		id, user.ID, in.Body)
	other := c.FreelancerID
	if user.ID == c.FreelancerID {
		other = c.ClientID
	}
	notifyTx(tx, other, user.ID, "dispute_statement", user.Name+" added a dispute statement on: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not add statement")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) contractAskAdmin(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Reason string `json:"reason"`
	}
	_ = readJSON(r, &in)
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.Reason) > 2000 {
		fail(w, 400, "reason max 2,000 chars")
		return
	}
	if in.Reason == "" {
		in.Reason = "Client has not responded 3 days after delivery. Please decide."
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not escalate")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || c.FreelancerID != user.ID {
		fail(w, 404, "contract not found")
		return
	}
	if c.Status != "delivered" {
		fail(w, 409, "only delivered contracts can be escalated")
		return
	}
	deliveredAt, perr := time.Parse("2006-01-02 15:04:05", c.DeliveredAt)
	if perr != nil || time.Since(deliveredAt) < 72*time.Hour {
		fail(w, 409, "you can ask an admin to decide 3 days after delivery")
		return
	}
	ok, err := transitionTx(tx, id, []string{"delivered"}, "disputed")
	if err != nil || !ok {
		fail(w, 409, "contract is no longer delivered")
		return
	}
	_, _ = tx.Exec(`INSERT INTO contract_statements(contract_id,user_id,kind,body) VALUES(?,?,'admin_request',?)`,
		id, user.ID, in.Reason)
	notifyTx(tx, c.ClientID, user.ID, "dispute_opened",
		user.Name+" asked an admin to decide on: "+c.Title, id)
	notifyAdminsTx(tx, user.ID, "dispute_opened", "Admin decision requested on contract: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not escalate")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "disputed"})
}

func (s *Server) contractReview(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Stars int    `json:"stars"`
		Body  string `json:"body"`
	}
	if err := readJSON(r, &in); err != nil || in.Stars < 1 || in.Stars > 5 || len(strings.TrimSpace(in.Body)) > 1000 {
		fail(w, 400, "rating must be 1-5 stars, review max 1,000 chars")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save review")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || (c.ClientID != user.ID && c.FreelancerID != user.ID) {
		fail(w, 404, "contract not found")
		return
	}
	if c.Status != "completed" && c.Status != "resolved" {
		fail(w, 409, "reviews open after the contract completes")
		return
	}
	reviewee := c.FreelancerID
	if user.ID == c.FreelancerID {
		reviewee = c.ClientID
	}
	if _, err := tx.Exec(`INSERT INTO contract_reviews(contract_id,reviewer_id,reviewee_id,stars,body)
		VALUES(?,?,?,?,?)`, id, user.ID, reviewee, in.Stars, strings.TrimSpace(in.Body)); err != nil {
		fail(w, 409, "you have already reviewed this contract")
		return
	}
	notifyTx(tx, reviewee, user.ID, "review", user.Name+" left you a "+strconv.Itoa(in.Stars)+"-star review", id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save review")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

// --- admin disputes ---

func (s *Server) adminDisputes(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	rows, err := s.db.Query(contractSelect + `WHERE c.status='disputed' ORDER BY c.updated_at ASC LIMIT 100`)
	if err != nil {
		fail(w, 500, "could not load disputes")
		return
	}
	defer rows.Close()
	out := []contract{}
	for rows.Next() {
		if c, err := scanContract(rows); err == nil {
			out = append(out, c)
		}
	}
	// Attach statements for the queue view.
	for i := range out {
		if detail, ok := s.loadContractDetail(user, out[i].ID, true); ok {
			out[i].Statements = detail.Statements
			out[i].Deliveries = detail.Deliveries
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminResolveContract(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !s.moneyGuard(w, r, user, "dispute_resolve") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Outcome         string `json:"outcome"` // release|refund|split
		FreelancerBps   *int64 `json:"freelancerBps"`
		FreelancerShare string `json:"freelancerShare"` // naira string, alternative to bps
		Reason          string `json:"reason"`
		IdempotencyKey  string `json:"idempotencyKey"`
		Password        string `json:"password"`
		TotpCode        string `json:"totpCode"`
		TwoFactorCode   string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" || len(in.Reason) > 2000 {
		fail(w, 400, "a written resolution reason is required")
		return
	}
	if in.Outcome != "release" && in.Outcome != "refund" && in.Outcome != "split" {
		fail(w, 400, "outcome must be release, refund, or split")
		return
	}
	// Dangerous (escrow settlement): step-up, skipped on replay.
	if !s.idempotentReplay(user.ID, "dispute_resolve", idempotencyKey(r, in.IdempotencyKey)) &&
		!s.masterStepUp(w, r, user, "admin.contract.resolve", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	s.runMoney(w, r, user, "dispute_resolve", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			c, err := contractTx(tx, id)
			if err != nil {
				return nil, 404, "contract not found"
			}
			if c.ClientID == user.ID || c.FreelancerID == user.ID {
				return nil, 403, "admins cannot resolve their own contracts"
			}
			var freelancerShare int64
			switch in.Outcome {
			case "release":
				freelancerShare = c.RemainingKobo
			case "refund":
				freelancerShare = 0
			case "split":
				if in.FreelancerShare != "" {
					v, err := parseNairaToKobo(in.FreelancerShare)
					if err != nil || v < 0 || v > c.RemainingKobo {
						return nil, 400, "freelancer share must be between ₦0 and the escrow amount"
					}
					freelancerShare = v
				} else if in.FreelancerBps != nil {
					if *in.FreelancerBps < 0 || *in.FreelancerBps > 10000 {
						return nil, 400, "split must be 0-100%"
					}
					freelancerShare = c.RemainingKobo * *in.FreelancerBps / 10000
				} else {
					return nil, 400, "provide freelancerBps or freelancerShare for a split"
				}
			}
			if escrowFrozenTx(tx, id) {
				return nil, 409, "escrow is frozen for this contract — unfreeze it (admin escrow) before resolving the dispute"
			}
			ok, err := transitionTx(tx, id, []string{"disputed"}, "resolved")
			if err != nil || !ok {
				return nil, 409, "contract is not disputed"
			}
			if _, err := tx.Exec(`UPDATE contracts SET resolution=? WHERE id=?`, in.Reason, id); err != nil {
				return nil, 500, "could not resolve"
			}
			commission, err := releaseEscrow(tx, user, c, freelancerShare, "dispute_resolution")
			if err != nil {
				if errors.Is(err, errEscrowFrozen) {
					return nil, 409, "escrow is frozen for this contract — unfreeze it before resolving"
				}
				return nil, 500, "settlement failed"
			}
			if freelancerShare == 0 {
				maybeReopenJobTx(tx, c)
			} else if err := maybeRewardReferralTx(tx, id, c.ClientID, c.FreelancerID); err != nil {
				return nil, 500, "settlement failed"
			}
			_, _ = tx.Exec(`INSERT INTO contract_statements(contract_id,user_id,kind,body)
				VALUES(?,?,'resolution',?)`, id, user.ID, in.Reason)
			recordAdminAuditTx(tx, user.ID, "contract.resolve", "contract", id,
				in.Outcome+": "+in.Reason)
			text := "Dispute resolved (" + in.Outcome + ") on: " + c.Title + ". " + in.Reason
			notifyTx(tx, c.ClientID, user.ID, "dispute_resolved", text, id)
			notifyTx(tx, c.FreelancerID, user.ID, "dispute_resolved", text, id)
			return map[string]any{"ok": true, "status": "resolved", "outcome": in.Outcome,
				"freelancerShareKobo": freelancerShare, "clientShareKobo": c.RemainingKobo - freelancerShare,
				"commissionKobo": commission}, 200, ""
		})
}
