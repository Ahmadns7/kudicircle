package app

// Marketplace upgrades inspired by leading freelancing platforms
// (Upwork, Fiverr, Freelancer.com, Toptal, PeoplePerHour, Guru, Contra,
// 99designs, FlexJobs, Truelancer), implemented as original MercuReal code:
//  1. Milestones with partial escrow release        (Upwork/Freelancer/Guru)
//  2. Service packages, add-ons, FAQ, revisions     (Fiverr/PeoplePerHour)
//  3. Hourly contracts + work diary                 (Upwork/PeoplePerHour)
//  4. Contests with escrowed prize                  (99designs/Freelancer)
//  5. Invites, shortlists/favorites, rehire         (Upwork)
//  6. Saved searches, job alerts, matched jobs      (Upwork/FlexJobs)
//  7. Skill tests, badges, identity verification    (Toptal/Freelancer)
//  8. Seller levels, success score, response stats  (Fiverr/Upwork)
//  9. Earnings analytics dashboard                  (Upwork/Guru)
// 10. Custom offers (direct hire / quotes)          (Fiverr/Contra)
//  money only; all movement goes through the ledger in money.go.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Server) migrateMarket() error {
	for _, c := range [][3]string{
		{"contracts", "kind", "TEXT NOT NULL DEFAULT 'fixed'"},
		{"contracts", "hourly_rate_kobo", "INTEGER NOT NULL DEFAULT 0"},
		{"contracts", "weekly_limit_minutes", "INTEGER NOT NULL DEFAULT 0"},
		{"contracts", "released_kobo", "INTEGER NOT NULL DEFAULT 0"},
		{"contracts", "refunded_kobo", "INTEGER NOT NULL DEFAULT 0"},
		{"contracts", "revisions", "INTEGER NOT NULL DEFAULT 0"},
		{"contracts", "package_name", "TEXT NOT NULL DEFAULT ''"},
		{"freelancer_profiles", "identity_verified", "INTEGER NOT NULL DEFAULT 0"},
		{"freelancer_profiles", "languages_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"freelancer_profiles", "timezone", "TEXT NOT NULL DEFAULT ''"},
		{"freelancer_profiles", "video_intro_url", "TEXT NOT NULL DEFAULT ''"},
	} {
		s.addColumn(c[0], c[1], c[2])
	}
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS service_packages(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  service_id INTEGER NOT NULL REFERENCES services(id),
  name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
  price_kobo INTEGER NOT NULL, delivery_days INTEGER NOT NULL,
  revisions INTEGER NOT NULL DEFAULT 1, sort INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS service_addons(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  service_id INTEGER NOT NULL REFERENCES services(id),
  title TEXT NOT NULL, price_kobo INTEGER NOT NULL, extra_days INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS service_faqs(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  service_id INTEGER NOT NULL REFERENCES services(id),
  question TEXT NOT NULL, answer TEXT NOT NULL, sort INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS contract_milestones(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  title TEXT NOT NULL, amount_kobo INTEGER NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  note TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_milestones_contract ON contract_milestones(contract_id,status);
CREATE TABLE IF NOT EXISTS time_entries(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  freelancer_id INTEGER NOT NULL REFERENCES users(id),
  minutes INTEGER NOT NULL, memo TEXT NOT NULL DEFAULT '',
  work_date TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  amount_kobo INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_time_contract ON time_entries(contract_id,status);
CREATE TABLE IF NOT EXISTS contests(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  client_id INTEGER NOT NULL REFERENCES users(id),
  title TEXT NOT NULL, brief TEXT NOT NULL DEFAULT '',
  skills_json TEXT NOT NULL DEFAULT '[]',
  prize_kobo INTEGER NOT NULL, commission_bps INTEGER NOT NULL,
  deadline TEXT NOT NULL DEFAULT '', blind INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'open',
  winner_entry_id INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE TABLE IF NOT EXISTS contest_entries(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contest_id INTEGER NOT NULL REFERENCES contests(id),
  freelancer_id INTEGER NOT NULL REFERENCES users(id),
  message TEXT NOT NULL DEFAULT '', image_url TEXT NOT NULL DEFAULT '',
  link_url TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'submitted',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(contest_id,freelancer_id));
CREATE TABLE IF NOT EXISTS favorite_freelancers(
  user_id INTEGER NOT NULL REFERENCES users(id),
  freelancer_id INTEGER NOT NULL REFERENCES users(id),
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id,freelancer_id));
CREATE TABLE IF NOT EXISTS job_invites(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  job_id INTEGER NOT NULL REFERENCES jobs(id),
  client_id INTEGER NOT NULL REFERENCES users(id),
  freelancer_id INTEGER NOT NULL REFERENCES users(id),
  message TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(job_id,freelancer_id));
CREATE TABLE IF NOT EXISTS saved_searches(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id),
  keyword TEXT NOT NULL DEFAULT '', skills_json TEXT NOT NULL DEFAULT '[]',
  min_budget_kobo INTEGER NOT NULL DEFAULT 0, max_budget_kobo INTEGER NOT NULL DEFAULT 0,
  alerts INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE TABLE IF NOT EXISTS skill_test_results(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id),
  skill TEXT NOT NULL, score INTEGER NOT NULL, passed INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(user_id,skill));
CREATE TABLE IF NOT EXISTS custom_offers(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  sender_id INTEGER NOT NULL REFERENCES users(id),
  recipient_id INTEGER NOT NULL REFERENCES users(id),
  client_id INTEGER NOT NULL REFERENCES users(id),
  freelancer_id INTEGER NOT NULL REFERENCES users(id),
  title TEXT NOT NULL, message TEXT NOT NULL DEFAULT '',
  amount_kobo INTEGER NOT NULL, delivery_days INTEGER NOT NULL,
  kind TEXT NOT NULL DEFAULT 'fixed', hourly_rate_kobo INTEGER NOT NULL DEFAULT 0,
  weekly_limit_minutes INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'pending', contract_id INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_offers_recipient ON custom_offers(recipient_id,status);
CREATE INDEX IF NOT EXISTS idx_offers_sender ON custom_offers(sender_id,status);
`)
	return err
}

func (s *Server) registerMarketRoutes(mux *http.ServeMux) {
	// packages / add-ons / FAQ
	mux.HandleFunc("GET /api/services/{id}/packages", s.requireAuth(s.getServiceExtras))
	mux.HandleFunc("PUT /api/services/{id}/packages", s.requireAuth(s.putServiceExtras))
	// milestones + hourly diary
	mux.HandleFunc("GET /api/contracts/{id}/milestones", s.requireAuth(s.listMilestones))
	mux.HandleFunc("POST /api/contracts/{id}/milestones", s.requireAuth(s.createMilestone))
	mux.HandleFunc("POST /api/milestones/{id}/submit", s.requireAuth(s.submitMilestone))
	mux.HandleFunc("POST /api/milestones/{id}/approve", s.requireAuth(s.approveMilestone))
	mux.HandleFunc("GET /api/contracts/{id}/time", s.requireAuth(s.listTimeEntries))
	mux.HandleFunc("POST /api/contracts/{id}/time", s.requireAuth(s.createTimeEntry))
	mux.HandleFunc("POST /api/time/{id}/review", s.requireAuth(s.reviewTimeEntry))
	mux.HandleFunc("POST /api/contracts/{id}/end-hourly", s.requireAuth(s.endHourly))
	// contests
	mux.HandleFunc("GET /api/contests", s.requireAuth(s.listContests))
	mux.HandleFunc("POST /api/contests", s.requireAuth(s.createContest))
	mux.HandleFunc("GET /api/contests/{id}", s.requireAuth(s.getContest))
	mux.HandleFunc("POST /api/contests/{id}/entries", s.requireAuth(s.createContestEntry))
	mux.HandleFunc("POST /api/contests/{id}/award", s.requireAuth(s.awardContest))
	mux.HandleFunc("POST /api/contests/{id}/cancel", s.requireAuth(s.cancelContest))
	// invites / favorites / rehire
	mux.HandleFunc("POST /api/jobs/{id}/invite", s.requireAuth(s.inviteToJob))
	mux.HandleFunc("GET /api/invites", s.requireAuth(s.listInvites))
	mux.HandleFunc("POST /api/invites/{id}/respond", s.requireAuth(s.respondInvite))
	mux.HandleFunc("POST /api/freelancers/{userId}/favorite", s.requireAuth(s.toggleFavorite))
	mux.HandleFunc("GET /api/favorites", s.requireAuth(s.listFavorites))
	mux.HandleFunc("POST /api/contracts/{id}/rehire", s.requireAuth(s.rehire))
	// saved searches / alerts / matching
	mux.HandleFunc("GET /api/saved-searches", s.requireAuth(s.listSavedSearches))
	mux.HandleFunc("POST /api/saved-searches", s.requireAuth(s.createSavedSearch))
	mux.HandleFunc("DELETE /api/saved-searches/{id}", s.requireAuth(s.deleteSavedSearch))
	mux.HandleFunc("GET /api/jobs/recommended", s.requireAuth(s.recommendedJobs))
	// skill tests / badges / levels / analytics
	mux.HandleFunc("GET /api/skill-tests", s.requireAuth(s.listSkillTests))
	mux.HandleFunc("POST /api/skill-tests/{skill}/submit", s.requireAuth(s.submitSkillTest))
	mux.HandleFunc("GET /api/freelancers/{userId}/badges", s.requireAuth(s.freelancerBadges))
	mux.HandleFunc("POST /api/admin/freelancers/{userId}/verify", s.requireAuth(s.adminVerifyFreelancer))
	mux.HandleFunc("GET /api/me/analytics", s.requireAuth(s.myAnalytics))
	// custom offers
	mux.HandleFunc("GET /api/offers", s.requireAuth(s.listOffers))
	mux.HandleFunc("POST /api/offers", s.requireAuth(s.createOffer))
	mux.HandleFunc("POST /api/offers/{id}/respond", s.requireAuth(s.respondOffer))
}

func pathID(r *http.Request, name string) int64 {
	id, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id
}

// partialRelease pays part of remaining escrow to the freelancer (minus
// commission) inside tx, updating released_kobo. Caller validated state.
func partialRelease(tx *sql.Tx, actor *User, c contract, amount int64, kind, memo string) (commission int64, err error) {
	if escrowFrozenTx(tx, c.ID) {
		return 0, errEscrowFrozen
	}
	remaining := c.AmountKobo - c.ReleasedKobo - c.RefundedKobo
	if amount <= 0 || amount > remaining {
		return 0, errConflict
	}
	commission = feeFromBps(amount, c.CommissionBps)
	if _, err := tx.Exec(`UPDATE contracts SET released_kobo=released_kobo+?,updated_at=datetime('now') WHERE id=?`, amount, c.ID); err != nil {
		return 0, err
	}
	entries := []ledgerEntry{{acctEscrow, -amount}}
	if amount-commission > 0 {
		entries = append(entries, ledgerEntry{userAccount(c.FreelancerID), amount - commission})
	}
	if commission > 0 {
		entries = append(entries, ledgerEntry{acctPlatform, commission})
	}
	_, err = postLedger(tx, kind, actor.ID, c.ID, amount, commission, memo, entries)
	return commission, err
}

func contractPartyTx(tx *sql.Tx, id, userID int64) (contract, bool) {
	c, err := contractTx(tx, id)
	if err != nil || (c.ClientID != userID && c.FreelancerID != userID) {
		return c, false
	}
	return c, true
}

// --- 2. Service packages, add-ons, FAQ (Fiverr / PeoplePerHour) ---

type servicePackage struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	PriceKobo    int64  `json:"priceKobo"`
	Price        string `json:"price,omitempty"`
	DeliveryDays int    `json:"deliveryDays"`
	Revisions    int    `json:"revisions"`
}
type serviceAddon struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	PriceKobo int64  `json:"priceKobo"`
	Price     string `json:"price,omitempty"`
	ExtraDays int    `json:"extraDays"`
}
type serviceFAQ struct {
	ID       int64  `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}
type serviceExtras struct {
	Packages []servicePackage `json:"packages"`
	Addons   []serviceAddon   `json:"addons"`
	FAQs     []serviceFAQ     `json:"faqs"`
}

func (s *Server) loadServiceExtras(serviceID int64) serviceExtras {
	out := serviceExtras{Packages: []servicePackage{}, Addons: []serviceAddon{}, FAQs: []serviceFAQ{}}
	if rows, err := s.db.Query(`SELECT id,name,description,price_kobo,delivery_days,revisions
		FROM service_packages WHERE service_id=? ORDER BY sort,id`, serviceID); err == nil {
		for rows.Next() {
			var p servicePackage
			if rows.Scan(&p.ID, &p.Name, &p.Description, &p.PriceKobo, &p.DeliveryDays, &p.Revisions) == nil {
				out.Packages = append(out.Packages, p)
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT id,title,price_kobo,extra_days FROM service_addons
		WHERE service_id=? ORDER BY id`, serviceID); err == nil {
		for rows.Next() {
			var a serviceAddon
			if rows.Scan(&a.ID, &a.Title, &a.PriceKobo, &a.ExtraDays) == nil {
				out.Addons = append(out.Addons, a)
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT id,question,answer FROM service_faqs
		WHERE service_id=? ORDER BY sort,id`, serviceID); err == nil {
		for rows.Next() {
			var f serviceFAQ
			if rows.Scan(&f.ID, &f.Question, &f.Answer) == nil {
				out.FAQs = append(out.FAQs, f)
			}
		}
		rows.Close()
	}
	return out
}

func (s *Server) getServiceExtras(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, s.loadServiceExtras(pathID(r, "id")))
}

func (s *Server) putServiceExtras(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	var in serviceExtras
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if len(in.Packages) > 3 || len(in.Addons) > 10 || len(in.FAQs) > 10 {
		fail(w, 400, "up to 3 packages, 10 add-ons, and 10 FAQs")
		return
	}
	type pkg struct {
		name, desc string
		price      int64
		days, rev  int
	}
	var pkgs []pkg
	for _, p := range in.Packages {
		price, ok := priceFromInput(p.Price, &p.PriceKobo)
		if p.Price == "" && p.PriceKobo == 0 {
			ok = false
		}
		if strings.TrimSpace(p.Name) == "" || len(p.Name) > 40 || len(p.Description) > 500 || !ok ||
			p.DeliveryDays < 1 || p.DeliveryDays > 90 || p.Revisions < 0 || p.Revisions > 20 {
			fail(w, 400, "each package needs a name, price ₦500-₦1,000,000, 1-90 delivery days, 0-20 revisions")
			return
		}
		pkgs = append(pkgs, pkg{strings.TrimSpace(p.Name), strings.TrimSpace(p.Description), price, p.DeliveryDays, p.Revisions})
	}
	type addon struct {
		title string
		price int64
		days  int
	}
	var addons []addon
	for _, a := range in.Addons {
		price, ok := priceFromInput(a.Price, &a.PriceKobo)
		if a.Price == "" && a.PriceKobo == 0 {
			ok = false
		}
		if strings.TrimSpace(a.Title) == "" || len(a.Title) > 80 || !ok || a.ExtraDays < 0 || a.ExtraDays > 30 {
			fail(w, 400, "each add-on needs a title and price ₦500-₦1,000,000")
			return
		}
		addons = append(addons, addon{strings.TrimSpace(a.Title), price, a.ExtraDays})
	}
	for _, f := range in.FAQs {
		if strings.TrimSpace(f.Question) == "" || len(f.Question) > 200 ||
			strings.TrimSpace(f.Answer) == "" || len(f.Answer) > 1000 {
			fail(w, 400, "FAQs need a question (200 chars) and answer (1,000 chars)")
			return
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save packages")
		return
	}
	defer tx.Rollback()
	var owner int64
	if err := tx.QueryRow(`SELECT freelancer_id FROM services WHERE id=?`, id).Scan(&owner); err != nil || owner != user.ID {
		fail(w, 404, "service not found")
		return
	}
	for _, tbl := range []string{"service_packages", "service_addons", "service_faqs"} {
		if _, err := tx.Exec(`DELETE FROM `+tbl+` WHERE service_id=?`, id); err != nil {
			fail(w, 500, "could not save packages")
			return
		}
	}
	for i, p := range pkgs {
		if _, err := tx.Exec(`INSERT INTO service_packages(service_id,name,description,price_kobo,delivery_days,revisions,sort)
			VALUES(?,?,?,?,?,?,?)`, id, p.name, p.desc, p.price, p.days, p.rev, i); err != nil {
			fail(w, 500, "could not save packages")
			return
		}
	}
	for _, a := range addons {
		if _, err := tx.Exec(`INSERT INTO service_addons(service_id,title,price_kobo,extra_days) VALUES(?,?,?,?)`,
			id, a.title, a.price, a.days); err != nil {
			fail(w, 500, "could not save packages")
			return
		}
	}
	for i, f := range in.FAQs {
		if _, err := tx.Exec(`INSERT INTO service_faqs(service_id,question,answer,sort) VALUES(?,?,?,?)`,
			id, strings.TrimSpace(f.Question), strings.TrimSpace(f.Answer), i); err != nil {
			fail(w, 500, "could not save packages")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save packages")
		return
	}
	writeJSON(w, 200, s.loadServiceExtras(id))
}

// --- 1. Milestones (Upwork / Freelancer.com / Guru) ---

type milestone struct {
	ID         int64  `json:"id"`
	ContractID int64  `json:"contractId"`
	Title      string `json:"title"`
	AmountKobo int64  `json:"amountKobo"`
	Status     string `json:"status"`
	Note       string `json:"note"`
	CreatedAt  string `json:"createdAt"`
}

func (s *Server) listMilestones(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	c, ok := s.loadContractDetail(user, id, true)
	if !ok {
		fail(w, 404, "contract not found")
		return
	}
	_ = c
	out := []milestone{}
	rows, err := s.db.Query(`SELECT id,contract_id,title,amount_kobo,status,note,created_at
		FROM contract_milestones WHERE contract_id=? ORDER BY id`, id)
	if err == nil {
		for rows.Next() {
			var m milestone
			if rows.Scan(&m.ID, &m.ContractID, &m.Title, &m.AmountKobo, &m.Status, &m.Note, &m.CreatedAt) == nil {
				out = append(out, m)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, out)
}

func (s *Server) createMilestone(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	var in struct {
		Title      string `json:"title"`
		Amount     string `json:"amount"`
		AmountKobo *int64 `json:"amountKobo"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	amount, err := amountInput{Amount: in.Amount, AmountKobo: in.AmountKobo}.kobo()
	if err != nil || amount <= 0 || strings.TrimSpace(in.Title) == "" || len(in.Title) > 100 {
		fail(w, 400, "milestone needs a title and a positive amount")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not create milestone")
		return
	}
	defer tx.Rollback()
	c, ok := contractPartyTx(tx, id, user.ID)
	if !ok || c.ClientID != user.ID {
		fail(w, 404, "contract not found")
		return
	}
	if c.Status != "in_progress" && c.Status != "delivered" {
		fail(w, 409, "milestones can be added while work is in progress")
		return
	}
	var planned int64
	_ = tx.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM contract_milestones
		WHERE contract_id=? AND status IN ('pending','submitted')`, id).Scan(&planned)
	if planned+amount > c.RemainingKobo {
		fail(w, 400, "milestones cannot exceed the escrow remaining")
		return
	}
	res, err := tx.Exec(`INSERT INTO contract_milestones(contract_id,title,amount_kobo) VALUES(?,?,?)`,
		id, strings.TrimSpace(in.Title), amount)
	if err != nil {
		fail(w, 500, "could not create milestone")
		return
	}
	mid, _ := res.LastInsertId()
	notifyTx(tx, c.FreelancerID, user.ID, "milestone", user.Name+" added a milestone to: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not create milestone")
		return
	}
	writeJSON(w, 201, map[string]any{"id": mid, "status": "pending"})
}

func (s *Server) submitMilestone(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	var in struct {
		Note string `json:"note"`
	}
	_ = readJSON(r, &in)
	if len(in.Note) > 2000 {
		fail(w, 400, "note max 2,000 chars")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not submit milestone")
		return
	}
	defer tx.Rollback()
	var contractID int64
	if err := tx.QueryRow(`SELECT contract_id FROM contract_milestones WHERE id=?`, id).Scan(&contractID); err != nil {
		fail(w, 404, "milestone not found")
		return
	}
	c, ok := contractPartyTx(tx, contractID, user.ID)
	if !ok || c.FreelancerID != user.ID {
		fail(w, 404, "milestone not found")
		return
	}
	res, err := tx.Exec(`UPDATE contract_milestones SET status='submitted',note=?,updated_at=datetime('now')
		WHERE id=? AND status='pending'`, strings.TrimSpace(in.Note), id)
	if err != nil {
		fail(w, 500, "could not submit milestone")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "milestone is not pending")
		return
	}
	notifyTx(tx, c.ClientID, user.ID, "milestone_submitted", user.Name+" submitted a milestone on: "+c.Title, contractID)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not submit milestone")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "submitted"})
}

func (s *Server) approveMilestone(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "milestone_approve") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "milestone_approve", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var contractID, amount int64
			var title string
			if err := tx.QueryRow(`SELECT contract_id,amount_kobo,title FROM contract_milestones WHERE id=?`, id).
				Scan(&contractID, &amount, &title); err != nil {
				return nil, 404, "milestone not found"
			}
			c, ok := contractPartyTx(tx, contractID, user.ID)
			if !ok || c.ClientID != user.ID {
				return nil, 404, "milestone not found"
			}
			if c.Status == "disputed" || c.Status == "completed" || c.Status == "cancelled" || c.Status == "resolved" {
				return nil, 409, "escrow is frozen or settled for this contract"
			}
			res, err := tx.Exec(`UPDATE contract_milestones SET status='approved',updated_at=datetime('now')
				WHERE id=? AND status='submitted'`, id)
			if err != nil {
				return nil, 500, "could not approve milestone"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "milestone has not been submitted"
			}
			commission, err := partialRelease(tx, user, c, amount, "milestone_release", "Milestone released: "+title)
			if err != nil {
				if errors.Is(err, errEscrowFrozen) {
					return nil, 409, "escrow is frozen for this contract — an admin must unfreeze it before release"
				}
				return nil, 409, "milestone exceeds escrow remaining"
			}
			notifyTx(tx, c.FreelancerID, user.ID, "milestone_approved",
				user.Name+" approved a milestone on: "+c.Title, contractID)
			return map[string]any{"ok": true, "status": "approved", "amountKobo": amount,
				"commissionKobo": commission, "freelancerNetKobo": amount - commission}, 200, ""
		})
}

// --- 3. Hourly contracts + work diary (Upwork / PeoplePerHour) ---

type timeEntry struct {
	ID         int64  `json:"id"`
	ContractID int64  `json:"contractId"`
	Minutes    int    `json:"minutes"`
	Memo       string `json:"memo"`
	WorkDate   string `json:"workDate"`
	Status     string `json:"status"`
	AmountKobo int64  `json:"amountKobo"`
	CreatedAt  string `json:"createdAt"`
}

func (s *Server) listTimeEntries(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if _, ok := s.loadContractDetail(user, id, true); !ok {
		fail(w, 404, "contract not found")
		return
	}
	out := []timeEntry{}
	rows, err := s.db.Query(`SELECT id,contract_id,minutes,memo,work_date,status,amount_kobo,created_at
		FROM time_entries WHERE contract_id=? ORDER BY id DESC LIMIT 200`, id)
	if err == nil {
		for rows.Next() {
			var t timeEntry
			if rows.Scan(&t.ID, &t.ContractID, &t.Minutes, &t.Memo, &t.WorkDate, &t.Status, &t.AmountKobo, &t.CreatedAt) == nil {
				out = append(out, t)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, out)
}

func (s *Server) createTimeEntry(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	var in struct {
		Minutes  int    `json:"minutes"`
		Memo     string `json:"memo"`
		WorkDate string `json:"workDate"`
	}
	if err := readJSON(r, &in); err != nil || in.Minutes < 1 || in.Minutes > 16*60 || len(in.Memo) > 500 {
		fail(w, 400, "log 1 minute to 16 hours, memo max 500 chars")
		return
	}
	if in.WorkDate == "" {
		in.WorkDate = time.Now().UTC().Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", in.WorkDate); err != nil {
		fail(w, 400, "workDate must be YYYY-MM-DD")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not log time")
		return
	}
	defer tx.Rollback()
	c, ok := contractPartyTx(tx, id, user.ID)
	if !ok || c.FreelancerID != user.ID {
		fail(w, 404, "contract not found")
		return
	}
	if c.Kind != "hourly" || c.Status != "in_progress" {
		fail(w, 409, "time can be logged on in-progress hourly contracts")
		return
	}
	if c.WeeklyLimitMinutes > 0 {
		var weekMinutes int
		_ = tx.QueryRow(`SELECT COALESCE(SUM(minutes),0) FROM time_entries
			WHERE contract_id=? AND status IN ('pending','approved')
			AND work_date>=date('now','-6 days')`, id).Scan(&weekMinutes)
		if weekMinutes+in.Minutes > c.WeeklyLimitMinutes {
			fail(w, 400, "weekly hour limit would be exceeded")
			return
		}
	}
	amount := c.HourlyRateKobo * int64(in.Minutes) / 60
	res, err := tx.Exec(`INSERT INTO time_entries(contract_id,freelancer_id,minutes,memo,work_date,amount_kobo)
		VALUES(?,?,?,?,?,?)`, id, user.ID, in.Minutes, strings.TrimSpace(in.Memo), in.WorkDate, amount)
	if err != nil {
		fail(w, 500, "could not log time")
		return
	}
	eid, _ := res.LastInsertId()
	notifyTx(tx, c.ClientID, user.ID, "time_logged", user.Name+" logged time on: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not log time")
		return
	}
	writeJSON(w, 201, map[string]any{"id": eid, "amountKobo": amount, "status": "pending"})
}

func (s *Server) reviewTimeEntry(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "time_review") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		Approve        bool   `json:"approve"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "time_review", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var contractID, amount int64
			if err := tx.QueryRow(`SELECT contract_id,amount_kobo FROM time_entries WHERE id=?`, id).
				Scan(&contractID, &amount); err != nil {
				return nil, 404, "time entry not found"
			}
			c, ok := contractPartyTx(tx, contractID, user.ID)
			if !ok || c.ClientID != user.ID {
				return nil, 404, "time entry not found"
			}
			to := "rejected"
			if in.Approve {
				to = "approved"
			}
			res, err := tx.Exec(`UPDATE time_entries SET status=?,updated_at=datetime('now')
				WHERE id=? AND status='pending'`, to, id)
			if err != nil {
				return nil, 500, "could not review time"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "time entry already reviewed"
			}
			var commission int64
			if in.Approve {
				if c.Status != "in_progress" {
					return nil, 409, "contract is not in progress"
				}
				commission, err = partialRelease(tx, user, c, amount, "hourly_release", "Hourly time approved: "+c.Title)
				if err != nil {
					if errors.Is(err, errEscrowFrozen) {
						return nil, 409, "escrow is frozen for this contract — an admin must unfreeze it before release"
					}
					return nil, 409, "approved time exceeds escrow remaining; top up via a new offer"
				}
			}
			notifyTx(tx, c.FreelancerID, user.ID, "time_"+to, user.Name+" "+to+" your logged time on: "+c.Title, contractID)
			return map[string]any{"ok": true, "status": to, "amountKobo": amount, "commissionKobo": commission}, 200, ""
		})
}

func (s *Server) endHourly(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "end_hourly") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "end_hourly", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			c, ok := contractPartyTx(tx, id, user.ID)
			if !ok {
				return nil, 404, "contract not found"
			}
			if c.Kind != "hourly" {
				return nil, 400, "only hourly contracts end this way"
			}
			okT, err := transitionTx(tx, id, []string{"in_progress"}, "completed")
			if err != nil || !okT {
				return nil, 409, "contract is not in progress"
			}
			remaining := c.RemainingKobo
			if err := refundEscrow(tx, user, c, "hourly_refund", "Unused hourly escrow refunded: "+c.Title); err != nil {
				if errors.Is(err, errEscrowFrozen) {
					return nil, 409, "escrow is frozen for this contract — an admin must unfreeze it first"
				}
				return nil, 500, "refund failed"
			}
			if err := maybeRewardReferralTx(tx, id, c.ClientID, c.FreelancerID); err != nil {
				return nil, 500, "refund failed"
			}
			other := c.FreelancerID
			if user.ID == c.FreelancerID {
				other = c.ClientID
			}
			notifyTx(tx, other, user.ID, "contract_ended", user.Name+" ended the hourly contract: "+c.Title, id)
			return map[string]any{"ok": true, "status": "completed", "refundedKobo": remaining}, 200, ""
		})
}

var _ = json.Marshal

// --- 4. Contests (99designs / Freelancer.com) ---

type contest struct {
	ID            int64          `json:"id"`
	ClientID      int64          `json:"clientId"`
	Client        string         `json:"client"`
	Title         string         `json:"title"`
	Brief         string         `json:"brief"`
	Skills        []string       `json:"skills"`
	PrizeKobo     int64          `json:"prizeKobo"`
	Deadline      string         `json:"deadline"`
	Blind         bool           `json:"blind"`
	Status        string         `json:"status"`
	WinnerEntryID int64          `json:"winnerEntryId"`
	EntryCount    int            `json:"entryCount"`
	CreatedAt     string         `json:"createdAt"`
	Entries       []contestEntry `json:"entries,omitempty"`
}
type contestEntry struct {
	ID           int64  `json:"id"`
	ContestID    int64  `json:"contestId"`
	FreelancerID int64  `json:"freelancerId"`
	Freelancer   string `json:"freelancer"`
	Message      string `json:"message"`
	ImageURL     string `json:"imageUrl"`
	LinkURL      string `json:"linkUrl"`
	Status       string `json:"status"`
	CreatedAt    string `json:"createdAt"`
}

const contestSelect = `SELECT ct.id,ct.client_id,u.name,ct.title,ct.brief,ct.skills_json,ct.prize_kobo,
 ct.deadline,ct.blind,ct.status,ct.winner_entry_id,
 (SELECT COUNT(*) FROM contest_entries e WHERE e.contest_id=ct.id),ct.created_at
FROM contests ct JOIN users u ON u.id=ct.client_id `

func scanContest(sc interface{ Scan(...any) error }) (contest, error) {
	var c contest
	var blind int
	var skills string
	err := sc.Scan(&c.ID, &c.ClientID, &c.Client, &c.Title, &c.Brief, &skills, &c.PrizeKobo,
		&c.Deadline, &blind, &c.Status, &c.WinnerEntryID, &c.EntryCount, &c.CreatedAt)
	c.Blind = blind == 1
	c.Skills = parseSkills(skills)
	return c, err
}

func (s *Server) listContests(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(contestSelect + `WHERE u.is_banned=0
		ORDER BY (ct.status='open') DESC, ct.id DESC LIMIT 100`)
	if err != nil {
		fail(w, 500, "could not load contests")
		return
	}
	defer rows.Close()
	out := []contest{}
	for rows.Next() {
		if c, err := scanContest(rows); err == nil {
			out = append(out, c)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) createContest(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "contest_create") {
		return
	}
	var in struct {
		Title          string   `json:"title"`
		Brief          string   `json:"brief"`
		Skills         []string `json:"skills"`
		Prize          string   `json:"prize"`
		PrizeKobo      *int64   `json:"prizeKobo"`
		Deadline       string   `json:"deadline"`
		Blind          bool     `json:"blind"`
		IdempotencyKey string   `json:"idempotencyKey"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	prize, ok := priceFromInput(in.Prize, in.PrizeKobo)
	skills, skillsOK := cleanSkills(in.Skills, 10)
	if strings.TrimSpace(in.Title) == "" || len(in.Title) > 100 || len(in.Brief) > 3000 || !ok || !skillsOK {
		fail(w, 400, "contest needs a title, brief, skills, and prize ₦500-₦1,000,000")
		return
	}
	if in.Deadline != "" {
		if _, err := time.Parse("2006-01-02", in.Deadline); err != nil {
			fail(w, 400, "deadline must be YYYY-MM-DD")
			return
		}
	}
	s.runMoney(w, r, user, "contest_create", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			if balanceTx(tx, userAccount(user.ID)) < prize {
				return nil, 400, "insufficient balance: add money first"
			}
			fees, err := s.feeSettingsTx(tx)
			if err != nil {
				return nil, 500, "fee settings unavailable"
			}
			blind := 0
			if in.Blind {
				blind = 1
			}
			res, err := tx.Exec(`INSERT INTO contests(client_id,title,brief,skills_json,prize_kobo,commission_bps,deadline,blind)
				VALUES(?,?,?,?,?,?,?,?)`, user.ID, strings.TrimSpace(in.Title), strings.TrimSpace(in.Brief),
				skillsJSON(skills), prize, fees.CommissionBps, in.Deadline, blind)
			if err != nil {
				return nil, 500, "could not create contest"
			}
			id, _ := res.LastInsertId()
			if _, err := postLedger(tx, "contest_fund", user.ID, 0, prize, 0, "Contest prize escrow: "+in.Title,
				[]ledgerEntry{{userAccount(user.ID), -prize}, {acctEscrow, prize}}); err != nil {
				return nil, 400, "insufficient balance"
			}
			return map[string]any{"id": id, "status": "open", "prizeKobo": prize}, 201, ""
		})
}

func (s *Server) getContest(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	c, err := scanContest(s.db.QueryRow(contestSelect+`WHERE ct.id=?`, id))
	if err != nil {
		fail(w, 404, "contest not found")
		return
	}
	c.Entries = []contestEntry{}
	// Blind contests: entrants see only their own entry until awarded.
	rows, err := s.db.Query(`SELECT e.id,e.contest_id,e.freelancer_id,u.name,e.message,e.image_url,e.link_url,e.status,e.created_at
		FROM contest_entries e JOIN users u ON u.id=e.freelancer_id
		WHERE e.contest_id=? AND (?=0 OR ? OR e.freelancer_id=? OR e.status='winner')
		ORDER BY e.id`, id, boolInt(c.Blind && c.Status == "open"), c.ClientID == user.ID || user.IsAdmin, user.ID)
	if err == nil {
		for rows.Next() {
			var e contestEntry
			if rows.Scan(&e.ID, &e.ContestID, &e.FreelancerID, &e.Freelancer, &e.Message,
				&e.ImageURL, &e.LinkURL, &e.Status, &e.CreatedAt) == nil {
				c.Entries = append(c.Entries, e)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, c)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Server) createContestEntry(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	var in struct {
		Message  string `json:"message"`
		ImageURL string `json:"imageUrl"`
		LinkURL  string `json:"linkUrl"`
	}
	if err := readJSON(r, &in); err != nil || len(in.Message) > 2000 ||
		!validUploadURL(in.ImageURL) || !validHTTPLink(in.LinkURL) ||
		(strings.TrimSpace(in.Message) == "" && in.ImageURL == "" && in.LinkURL == "") {
		fail(w, 400, "entry needs a message, image, or link")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not enter contest")
		return
	}
	defer tx.Rollback()
	var clientID int64
	var title, status, deadline string
	if err := tx.QueryRow(`SELECT client_id,title,status,deadline FROM contests WHERE id=?`, id).
		Scan(&clientID, &title, &status, &deadline); err != nil {
		fail(w, 404, "contest not found")
		return
	}
	if clientID == user.ID {
		fail(w, 400, "you cannot enter your own contest")
		return
	}
	if status != "open" || (deadline != "" && deadline < time.Now().UTC().Format("2006-01-02")) {
		fail(w, 409, "this contest is closed")
		return
	}
	if !hasFreelancerProfileTx(tx, user.ID) {
		fail(w, 400, "create a freelancer profile first")
		return
	}
	res, err := tx.Exec(`INSERT INTO contest_entries(contest_id,freelancer_id,message,image_url,link_url)
		VALUES(?,?,?,?,?) ON CONFLICT(contest_id,freelancer_id) DO UPDATE SET
		message=excluded.message,image_url=excluded.image_url,link_url=excluded.link_url
		WHERE contest_entries.status='submitted'`,
		id, user.ID, strings.TrimSpace(in.Message), in.ImageURL, strings.TrimSpace(in.LinkURL))
	if err != nil {
		fail(w, 500, "could not enter contest")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "entry is locked")
		return
	}
	notifyTx(tx, clientID, user.ID, "contest_entry", user.Name+" entered your contest: "+title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not enter contest")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) awardContest(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "contest_award") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		EntryID        int64  `json:"entryId"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "contest_award", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var clientID, prize, bps int64
			var title string
			if err := tx.QueryRow(`SELECT client_id,title,prize_kobo,commission_bps FROM contests WHERE id=?`, id).
				Scan(&clientID, &title, &prize, &bps); err != nil {
				return nil, 404, "contest not found"
			}
			if clientID != user.ID {
				return nil, 403, "only the contest owner can award"
			}
			var winnerID int64
			if err := tx.QueryRow(`SELECT freelancer_id FROM contest_entries WHERE id=? AND contest_id=?`, in.EntryID, id).
				Scan(&winnerID); err != nil {
				return nil, 404, "entry not found"
			}
			res, err := tx.Exec(`UPDATE contests SET status='awarded',winner_entry_id=?,updated_at=datetime('now')
				WHERE id=? AND status='open'`, in.EntryID, id)
			if err != nil {
				return nil, 500, "could not award contest"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "contest is not open"
			}
			_, _ = tx.Exec(`UPDATE contest_entries SET status='winner' WHERE id=?`, in.EntryID)
			_, _ = tx.Exec(`UPDATE contest_entries SET status='not_selected' WHERE contest_id=? AND id<>?`, id, in.EntryID)
			commission := feeFromBps(prize, bps)
			entries := []ledgerEntry{{acctEscrow, -prize}}
			if prize-commission > 0 {
				entries = append(entries, ledgerEntry{userAccount(winnerID), prize - commission})
			}
			if commission > 0 {
				entries = append(entries, ledgerEntry{acctPlatform, commission})
			}
			if _, err := postLedger(tx, "contest_prize", user.ID, 0, prize, commission,
				"Contest prize: "+title, entries); err != nil {
				return nil, 500, "prize payment failed"
			}
			rows, _ := tx.Query(`SELECT freelancer_id FROM contest_entries WHERE contest_id=?`, id)
			var entrants []int64
			if rows != nil {
				for rows.Next() {
					var e int64
					if rows.Scan(&e) == nil {
						entrants = append(entrants, e)
					}
				}
				rows.Close()
			}
			for _, e := range entrants {
				if e == winnerID {
					notifyTx(tx, e, user.ID, "contest_won", "You won the contest: "+title, id)
				} else {
					notifyTx(tx, e, user.ID, "contest_awarded", "The contest \""+title+"\" was awarded to another freelancer", id)
				}
			}
			return map[string]any{"ok": true, "status": "awarded", "prizeKobo": prize,
				"commissionKobo": commission, "winnerNetKobo": prize - commission}, 200, ""
		})
}

func (s *Server) cancelContest(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "contest_cancel") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "contest_cancel", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var clientID, prize int64
			var title string
			if err := tx.QueryRow(`SELECT client_id,title,prize_kobo FROM contests WHERE id=?`, id).
				Scan(&clientID, &title, &prize); err != nil {
				return nil, 404, "contest not found"
			}
			if clientID != user.ID && !user.IsAdmin {
				return nil, 403, "only the owner or an admin can cancel"
			}
			res, err := tx.Exec(`UPDATE contests SET status='cancelled',updated_at=datetime('now')
				WHERE id=? AND status='open'`, id)
			if err != nil {
				return nil, 500, "could not cancel contest"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "contest is not open"
			}
			if _, err := postLedger(tx, "contest_refund", user.ID, 0, prize, 0,
				"Contest cancelled, prize refunded: "+title,
				[]ledgerEntry{{acctEscrow, -prize}, {userAccount(clientID), prize}}); err != nil {
				return nil, 500, "refund failed"
			}
			return map[string]any{"ok": true, "status": "cancelled", "refundedKobo": prize}, 200, ""
		})
}

// --- 5. Invites, shortlists/favorites, rehire (Upwork) ---

func (s *Server) inviteToJob(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	jobID := pathID(r, "id")
	var in struct {
		FreelancerID int64  `json:"freelancerId"`
		Message      string `json:"message"`
	}
	if err := readJSON(r, &in); err != nil || in.FreelancerID == 0 || len(in.Message) > 1000 {
		fail(w, 400, "choose a freelancer, message max 1,000 chars")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not invite")
		return
	}
	defer tx.Rollback()
	var clientID int64
	var title, status string
	if err := tx.QueryRow(`SELECT client_id,title,status FROM jobs WHERE id=?`, jobID).
		Scan(&clientID, &title, &status); err != nil || clientID != user.ID {
		fail(w, 404, "job not found")
		return
	}
	if status != "open" {
		fail(w, 409, "job is not open")
		return
	}
	if in.FreelancerID == user.ID || !hasFreelancerProfileTx(tx, in.FreelancerID) {
		fail(w, 400, "that user has no freelancer profile")
		return
	}
	res, err := tx.Exec(`INSERT INTO job_invites(job_id,client_id,freelancer_id,message) VALUES(?,?,?,?)
		ON CONFLICT(job_id,freelancer_id) DO UPDATE SET message=excluded.message,status='pending'
		WHERE job_invites.status IN ('declined','expired')`,
		jobID, user.ID, in.FreelancerID, strings.TrimSpace(in.Message))
	if err != nil {
		fail(w, 500, "could not invite")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "already invited")
		return
	}
	notifyTx(tx, in.FreelancerID, user.ID, "job_invite", user.Name+" invited you to apply: "+title, jobID)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not invite")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

type jobInvite struct {
	ID        int64  `json:"id"`
	JobID     int64  `json:"jobId"`
	JobTitle  string `json:"jobTitle"`
	Client    string `json:"client"`
	Message   string `json:"message"`
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt"`
}

func (s *Server) listInvites(w http.ResponseWriter, r *http.Request, user *User) {
	out := []jobInvite{}
	rows, err := s.db.Query(`SELECT i.id,i.job_id,j.title,u.name,i.message,i.status,i.created_at
		FROM job_invites i JOIN jobs j ON j.id=i.job_id JOIN users u ON u.id=i.client_id
		WHERE i.freelancer_id=? ORDER BY i.id DESC LIMIT 100`, user.ID)
	if err == nil {
		for rows.Next() {
			var i jobInvite
			if rows.Scan(&i.ID, &i.JobID, &i.JobTitle, &i.Client, &i.Message, &i.Status, &i.CreatedAt) == nil {
				out = append(out, i)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, out)
}

func (s *Server) respondInvite(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Accept bool `json:"accept"`
	}
	_ = readJSON(r, &in)
	to := "declined"
	if in.Accept {
		to = "accepted"
	}
	res, err := s.db.Exec(`UPDATE job_invites SET status=? WHERE id=? AND freelancer_id=? AND status='pending'`,
		to, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not respond")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "pending invite not found")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": to})
}

func (s *Server) toggleFavorite(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	fid := pathID(r, "userId")
	if fid == user.ID {
		fail(w, 400, "you cannot shortlist yourself")
		return
	}
	res, err := s.db.Exec(`DELETE FROM favorite_freelancers WHERE user_id=? AND freelancer_id=?`, user.ID, fid)
	if err != nil {
		fail(w, 500, "could not update shortlist")
		return
	}
	if n, _ := res.RowsAffected(); n == 1 {
		writeJSON(w, 200, map[string]any{"ok": true, "favorite": false})
		return
	}
	var exists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM freelancer_profiles WHERE user_id=?`, fid).Scan(&exists)
	if exists == 0 {
		fail(w, 404, "freelancer not found")
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO favorite_freelancers(user_id,freelancer_id) VALUES(?,?)`, user.ID, fid); err != nil {
		fail(w, 500, "could not update shortlist")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "favorite": true})
}

func (s *Server) listFavorites(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(freelancerSelect+`JOIN favorite_freelancers fav ON fav.freelancer_id=fp.user_id
		WHERE fav.user_id=? AND u.is_banned=0 ORDER BY fav.created_at DESC LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load shortlist")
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

func (s *Server) rehire(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not rehire")
		return
	}
	defer tx.Rollback()
	c, ok := contractPartyTx(tx, id, user.ID)
	if !ok || c.ClientID != user.ID {
		fail(w, 404, "contract not found")
		return
	}
	if c.Status != "completed" && c.Status != "resolved" {
		fail(w, 409, "rehire is available after a contract completes")
		return
	}
	res, err := tx.Exec(`INSERT INTO custom_offers(sender_id,recipient_id,client_id,freelancer_id,title,message,amount_kobo,delivery_days,kind,hourly_rate_kobo,weekly_limit_minutes,expires_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,datetime('now','+7 days'))`, user.ID, c.FreelancerID, c.ClientID, c.FreelancerID,
		"Rehire: "+c.Title, "Same terms as our previous contract — adjust in chat if needed.",
		c.AmountKobo, maxInt(c.DeliveryDays, 1), c.Kind, c.HourlyRateKobo, c.WeeklyLimitMinutes)
	if err != nil {
		fail(w, 500, "could not rehire")
		return
	}
	offerID, _ := res.LastInsertId()
	notifyTx(tx, c.FreelancerID, user.ID, "custom_offer", user.Name+" wants to rehire you: "+c.Title, offerID)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not rehire")
		return
	}
	writeJSON(w, 201, map[string]any{"id": offerID, "status": "pending"})
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// --- 6. Saved searches, job alerts, matched jobs (Upwork / FlexJobs) ---

type savedSearch struct {
	ID            int64    `json:"id"`
	Keyword       string   `json:"keyword"`
	Skills        []string `json:"skills"`
	MinBudgetKobo int64    `json:"minBudgetKobo"`
	MaxBudgetKobo int64    `json:"maxBudgetKobo"`
	Alerts        bool     `json:"alerts"`
	CreatedAt     string   `json:"createdAt"`
	LastMatchedAt string   `json:"lastMatchedAt"`
	MatchCount    int      `json:"matchCount"`
}

func (s *Server) listSavedSearches(w http.ResponseWriter, r *http.Request, user *User) {
	out := []savedSearch{}
	rows, err := s.db.Query(`SELECT id,keyword,skills_json,min_budget_kobo,max_budget_kobo,alerts,created_at,
		COALESCE(last_matched_at,''),COALESCE(match_count,0)
		FROM saved_searches WHERE user_id=? ORDER BY id DESC LIMIT 50`, user.ID)
	if err == nil {
		for rows.Next() {
			var ss savedSearch
			var skills string
			var alerts int
			if rows.Scan(&ss.ID, &ss.Keyword, &skills, &ss.MinBudgetKobo, &ss.MaxBudgetKobo, &alerts, &ss.CreatedAt, &ss.LastMatchedAt, &ss.MatchCount) == nil {
				ss.Skills = parseSkills(skills)
				ss.Alerts = alerts == 1
				out = append(out, ss)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, out)
}

func (s *Server) createSavedSearch(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in savedSearch
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	skills, ok := cleanSkills(in.Skills, 10)
	if !ok || len(in.Keyword) > 100 || in.MinBudgetKobo < 0 || in.MaxBudgetKobo < 0 ||
		(in.MaxBudgetKobo > 0 && in.MinBudgetKobo > in.MaxBudgetKobo) {
		fail(w, 400, "check keyword, skills, and budget range")
		return
	}
	// Item 12: saving the same search twice (e.g. tapping "Save this
	// search" again on the jobs page) returns the existing row
	// instead of piling up duplicates that each alert.
	var existingID int64
	if err := s.db.QueryRow(`SELECT id FROM saved_searches WHERE user_id=?
		AND lower(keyword)=lower(?) AND skills_json=? AND min_budget_kobo=? AND max_budget_kobo=?`,
		user.ID, strings.TrimSpace(in.Keyword), skillsJSON(skills),
		in.MinBudgetKobo, in.MaxBudgetKobo).Scan(&existingID); err == nil && existingID > 0 {
		writeJSON(w, 200, map[string]any{"id": existingID, "existed": true})
		return
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM saved_searches WHERE user_id=?`, user.ID).Scan(&count)
	if count >= 20 {
		fail(w, 400, "up to 20 saved searches")
		return
	}
	res, err := s.db.Exec(`INSERT INTO saved_searches(user_id,keyword,skills_json,min_budget_kobo,max_budget_kobo,alerts)
		VALUES(?,?,?,?,?,?)`, user.ID, strings.TrimSpace(in.Keyword), skillsJSON(skills),
		in.MinBudgetKobo, in.MaxBudgetKobo, boolInt(in.Alerts))
	if err != nil {
		fail(w, 500, "could not save search")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) deleteSavedSearch(w http.ResponseWriter, r *http.Request, user *User) {
	res, err := s.db.Exec(`DELETE FROM saved_searches WHERE id=? AND user_id=?`, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not delete search")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "saved search not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// notifyJobAlerts is called after a job is posted: users whose saved
// search matches get an in-app notification (push follows their
// marketplace push pref / quiet hours). Item 12: no freelancer
// profile is required any more — anyone who saved a search from the
// jobs page is alerted — and keyword + skills + budget all apply
// (savedSearchMatchesJob in engage.go).
func (s *Server) notifyJobAlerts(client *User, jobID int64, title, description string, jobSkills []string, budget int64) {
	rows, err := s.db.Query(`SELECT ss.id,ss.user_id,ss.keyword,ss.skills_json,ss.min_budget_kobo,ss.max_budget_kobo
		FROM saved_searches ss JOIN users u ON u.id=ss.user_id
		WHERE ss.alerts=1 AND ss.user_id<>? AND u.is_banned=0 LIMIT 500`, client.ID)
	if err != nil {
		return
	}
	defer rows.Close()
	notified := map[int64]bool{}
	var toNotify []int64
	var matchedSearches []int64
	for rows.Next() {
		var searchID, uid, minB, maxB int64
		var keyword, skillsRaw string
		if rows.Scan(&searchID, &uid, &keyword, &skillsRaw, &minB, &maxB) != nil {
			continue
		}
		if !savedSearchMatchesJob(keyword, parseSkills(skillsRaw), minB, maxB,
			title, description, jobSkills, budget) {
			continue
		}
		matchedSearches = append(matchedSearches, searchID)
		if !notified[uid] {
			toNotify = append(toNotify, uid)
			notified[uid] = true
		}
	}
	rows.Close()
	for _, searchID := range matchedSearches {
		_, _ = s.db.Exec(`UPDATE saved_searches SET last_matched_at=datetime('now'),
			match_count=COALESCE(match_count,0)+1 WHERE id=?`, searchID)
	}
	for _, uid := range toNotify {
		// Claim the shared (user, job) alert slot first so the
		// instant skill-match path and hourly scan don't double-
		// notify. The claim only dedupes — saved-search alerts are
		// NOT gated on job_alert_prefs. Fail open on claim errors
		// so a dedupe-table problem never breaks saved searches.
		if claimed, err := s.claimJobMatchAlert(uid, jobID); err == nil && !claimed {
			continue // already alerted for this job via another path
		}
		s.notify(uid, client.ID, "job_alert", "New job matching your saved search: "+title, jobID)
	}
}

func (s *Server) recommendedJobs(w http.ResponseWriter, r *http.Request, user *User) {
	var skillsRaw string
	_ = s.db.QueryRow(`SELECT skills_json FROM freelancer_profiles WHERE user_id=?`, user.ID).Scan(&skillsRaw)
	mySkills := parseSkills(skillsRaw)
	rows, err := s.db.Query(jobSelect+`WHERE j.status='open' AND u.is_banned=0 AND j.client_id<>?
		ORDER BY (j.featured_until<>'' AND j.featured_until>datetime('now')) DESC, j.id DESC LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load jobs")
		return
	}
	defer rows.Close()
	type scored struct {
		job   job
		score int
	}
	var all []scored
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			continue
		}
		score := 0
		for _, have := range mySkills {
			for _, want := range j.Skills {
				if strings.EqualFold(have, want) {
					score++
				}
			}
		}
		if j.Featured {
			score += 1
		}
		all = append(all, scored{j, score})
	}
	// stable insertion sort by score desc (small N)
	for i := 1; i < len(all); i++ {
		for k := i; k > 0 && all[k].score > all[k-1].score; k-- {
			all[k], all[k-1] = all[k-1], all[k]
		}
	}
	out := []map[string]any{}
	for _, a := range all {
		if len(mySkills) > 0 && a.score == 0 {
			continue
		}
		out = append(out, map[string]any{"job": a.job, "matchScore": a.score})
		if len(out) >= 20 {
			break
		}
	}
	writeJSON(w, 200, out)
}

// --- 7. Skill tests, badges, identity verification (Toptal / Freelancer) ---
// Original short quizzes; answers never leave the server.

type skillQuestion struct {
	Q       string   `json:"q"`
	Options []string `json:"options"`
	answer  int
}

var skillTests = map[string][]skillQuestion{
	"Web Design": {
		{"Which layout technique best handles one-dimensional alignment?", []string{"Flexbox", "Tables", "Frames", "Floats only"}, 0},
		{"What does responsive design primarily adapt to?", []string{"Printer ink", "Screen size", "Server speed", "Font licenses"}, 1},
		{"Best practice for accessible color contrast?", []string{"Light grey on white", "Red on green", "Sufficient contrast ratio", "No text"}, 2},
		{"A landing page's primary CTA should be…", []string{"Hidden in footer", "Clear and prominent", "Animated forever", "Multiple competing"}, 1},
		{"Which file format suits photos on the web?", []string{"BMP", "TIFF", "JPEG/WebP", "PSD"}, 2},
	},
	"Writing": {
		{"A strong headline mainly…", []string{"Is longest", "Promises a clear benefit", "Uses jargon", "Avoids verbs"}, 1},
		{"Which sentence is clearest?", []string{"It was done by us", "We finished it", "Completion was effected", "Done was it"}, 1},
		{"SEO writing should first serve…", []string{"Search engines only", "The reader", "Keyword stuffing", "Word count"}, 1},
		{"A call to action works best when it is…", []string{"Vague", "Specific and singular", "Repeated 10 times", "In fine print"}, 1},
		{"Editing primarily improves…", []string{"Length only", "Clarity and flow", "Font choice", "Margins"}, 1},
	},
	"Marketing": {
		{"A conversion rate measures…", []string{"Visitors", "Visitors who act", "Ad spend", "Followers"}, 1},
		{"Retargeting ads are shown to…", []string{"Random people", "Past visitors", "Competitors", "Bots"}, 1},
		{"Best first step in a campaign?", []string{"Buy ads", "Define audience and goal", "Design logo", "Post daily"}, 1},
		{"Email subject lines should be…", []string{"ALL CAPS", "Clear and specific", "Very long", "Misleading"}, 1},
		{"A/B testing compares…", []string{"Two budgets", "Two variants", "Two platforms only", "Two logos only"}, 1},
	},
	"Programming": {
		{"Which structure gives average O(1) lookup?", []string{"Linked list", "Hash map", "Array scan", "Tree traversal"}, 1},
		{"SQL injection is prevented by…", []string{"String concat", "Parameterized queries", "Hiding errors", "Long passwords"}, 1},
		{"Git branch purpose?", []string{"Backup only", "Isolate work", "Speed CPU", "Compress files"}, 1},
		{"Idempotency means repeating a request…", []string{"Charges twice", "Has same effect as once", "Fails", "Is faster"}, 1},
		{"Which HTTP status means Created?", []string{"200", "201", "301", "404"}, 1},
	},
}

func (s *Server) listSkillTests(w http.ResponseWriter, r *http.Request, user *User) {
	type testOut struct {
		Skill     string          `json:"skill"`
		Questions []skillQuestion `json:"questions"`
		MyScore   int             `json:"myScore"`
		Passed    bool            `json:"passed"`
	}
	out := []testOut{}
	for skill, qs := range skillTests {
		var score, passed int
		_ = s.db.QueryRow(`SELECT score,passed FROM skill_test_results WHERE user_id=? AND skill=?`,
			user.ID, skill).Scan(&score, &passed)
		out = append(out, testOut{skill, qs, score, passed == 1})
	}
	// deterministic order
	for i := 1; i < len(out); i++ {
		for k := i; k > 0 && out[k].Skill < out[k-1].Skill; k-- {
			out[k], out[k-1] = out[k-1], out[k]
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) submitSkillTest(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	skill := r.PathValue("skill")
	qs, ok := skillTests[skill]
	if !ok {
		fail(w, 404, "skill test not found")
		return
	}
	var in struct {
		Answers []int `json:"answers"`
	}
	if err := readJSON(r, &in); err != nil || len(in.Answers) != len(qs) {
		fail(w, 400, "answer every question")
		return
	}
	// Attempt cap + cooldown: 3 attempts per skill per 24h, so the
	// 5-question answer key cannot be brute-forced by resubmission.
	// (Exact score stays in the response: the Market UI displays it.)
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save result")
		return
	}
	defer tx.Rollback()
	var attempts int
	var lastAttempt string
	_ = tx.QueryRow(`SELECT COALESCE(attempts,0),COALESCE(last_attempt_at,'')
		FROM skill_test_results WHERE user_id=? AND skill=?`, user.ID, skill).
		Scan(&attempts, &lastAttempt)
	if lastAttempt != "" && lastAttempt <= time.Now().UTC().Add(-24*time.Hour).Format("2006-01-02 15:04:05") {
		attempts = 0 // cooldown window passed: fresh allowance
	}
	if attempts >= 3 {
		fail(w, 429, "too many attempts for this test today — try again tomorrow")
		return
	}
	correct := 0
	for i, a := range in.Answers {
		if a == qs[i].answer {
			correct++
		}
	}
	score := correct * 100 / len(qs)
	passed := 0
	if score >= 80 {
		passed = 1
	}
	if _, err := tx.Exec(`INSERT INTO skill_test_results(user_id,skill,score,passed,attempts,last_attempt_at)
		VALUES(?,?,?,?,1,datetime('now'))
		ON CONFLICT(user_id,skill) DO UPDATE SET score=MAX(score,excluded.score),
		passed=MAX(passed,excluded.passed),created_at=datetime('now'),
		attempts=?,last_attempt_at=datetime('now')`,
		user.ID, skill, score, passed, attempts+1); err != nil {
		fail(w, 500, "could not save result")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save result")
		return
	}
	writeJSON(w, 200, map[string]any{"skill": skill, "score": score, "passed": passed == 1})
}

// --- 8. Seller levels, success score, response stats (Fiverr / Upwork) ---

type freelancerStats struct {
	UserID           int64    `json:"userId"`
	Level            string   `json:"level"`
	SuccessScore     int      `json:"successScore"` // 0-100, -1 = not enough data
	Completed        int      `json:"completed"`
	Cancelled        int      `json:"cancelled"`
	Disputed         int      `json:"disputed"`
	RatingAvg        float64  `json:"ratingAvg"`
	RatingCount      int      `json:"ratingCount"`
	EarnedKobo       int64    `json:"earnedKobo"`
	RepeatClients    int      `json:"repeatClients"`
	IdentityVerified bool     `json:"identityVerified"`
	Badges           []string `json:"badges"`
	ResponseHours    float64  `json:"responseHours"` // avg proposal->hire proxy, -1 unknown
}

func (s *Server) computeStats(userID int64) freelancerStats {
	st := freelancerStats{UserID: userID, Level: "New Seller", SuccessScore: -1, Badges: []string{}, ResponseHours: -1}
	_ = s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM contracts WHERE freelancer_id=? AND status IN ('completed','resolved')),
		(SELECT COUNT(*) FROM contracts WHERE freelancer_id=? AND status='cancelled'),
		(SELECT COUNT(*) FROM contracts WHERE freelancer_id=? AND status IN ('disputed','resolved')),
		COALESCE((SELECT AVG(stars) FROM contract_reviews WHERE reviewee_id=?),0),
		(SELECT COUNT(*) FROM contract_reviews WHERE reviewee_id=?),
		COALESCE((SELECT SUM(released_kobo) FROM contracts WHERE freelancer_id=?),0),
		(SELECT COUNT(*) FROM (SELECT client_id FROM contracts WHERE freelancer_id=?
			AND status IN ('completed','resolved') GROUP BY client_id HAVING COUNT(*)>1)),
		COALESCE((SELECT identity_verified FROM freelancer_profiles WHERE user_id=?),0)`,
		userID, userID, userID, userID, userID, userID, userID, userID).
		Scan(&st.Completed, &st.Cancelled, &st.Disputed, &st.RatingAvg, &st.RatingCount,
			&st.EarnedKobo, &st.RepeatClients, &st.IdentityVerified)
	total := st.Completed + st.Cancelled
	if total >= 3 {
		completion := float64(st.Completed) / float64(total) * 100
		ratingPart := completion
		if st.RatingCount > 0 {
			ratingPart = st.RatingAvg / 5 * 100
		}
		st.SuccessScore = int(completion*0.6 + ratingPart*0.4)
	}
	switch {
	case st.Completed >= 40 && st.RatingAvg >= 4.7 && st.SuccessScore >= 90:
		st.Level = "Top Rated"
	case st.Completed >= 20 && st.RatingAvg >= 4.6:
		st.Level = "Level 2 Seller"
	case st.Completed >= 10:
		st.Level = "Level 1 Seller"
	case st.Completed >= 1:
		st.Level = "Rising Talent"
	}
	if st.IdentityVerified {
		st.Badges = append(st.Badges, "Identity Verified")
	}
	if rows, err := s.db.Query(`SELECT skill FROM skill_test_results WHERE user_id=? AND passed=1 ORDER BY skill`, userID); err == nil {
		for rows.Next() {
			var sk string
			if rows.Scan(&sk) == nil {
				st.Badges = append(st.Badges, sk+" Tested")
			}
		}
		rows.Close()
	}
	if st.RepeatClients > 0 {
		st.Badges = append(st.Badges, "Repeat Clients")
	}
	// Response proxy: hours between a job invite and the freelancer's proposal.
	var avgHours sql.NullFloat64
	_ = s.db.QueryRow(`SELECT AVG((julianday(p.created_at)-julianday(i.created_at))*24)
		FROM job_invites i JOIN proposals p ON p.job_id=i.job_id AND p.freelancer_id=i.freelancer_id
		WHERE i.freelancer_id=? AND p.created_at>=i.created_at`, userID).Scan(&avgHours)
	if avgHours.Valid {
		st.ResponseHours = avgHours.Float64
	}
	return st
}

func (s *Server) freelancerBadges(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, s.computeStats(pathID(r, "userId")))
}

func (s *Server) adminVerifyFreelancer(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Verified bool `json:"verified"`
	}
	_ = readJSON(r, &in)
	res, err := s.db.Exec(`UPDATE freelancer_profiles SET identity_verified=? WHERE user_id=?`,
		boolInt(in.Verified), pathID(r, "userId"))
	if err != nil {
		fail(w, 500, "could not verify")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "freelancer profile not found")
		return
	}
	s.recordAdminAudit(user.ID, "freelancer.identity_verified", "user", pathID(r, "userId"),
		strconv.FormatBool(in.Verified), r)
	if in.Verified {
		s.notify(pathID(r, "userId"), user.ID, "verified", "Your identity was verified by an admin. Badge added to your profile.", 0)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "identityVerified": in.Verified})
}

// --- 9. Earnings analytics (Upwork / Guru) ---

func (s *Server) myAnalytics(w http.ResponseWriter, r *http.Request, user *User) {
	type monthRow struct {
		Month      string `json:"month"`
		EarnedKobo int64  `json:"earnedKobo"`
		SpentKobo  int64  `json:"spentKobo"`
	}
	months := []monthRow{}
	rows, err := s.db.Query(`SELECT strftime('%Y-%m',t.created_at),
		COALESCE(SUM(CASE WHEN e.amount_kobo>0 THEN e.amount_kobo ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN e.amount_kobo<0 THEN -e.amount_kobo ELSE 0 END),0)
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE e.account_id=? AND t.created_at>=datetime('now','-12 months')
		GROUP BY 1 ORDER BY 1`, userAccount(user.ID))
	if err == nil {
		for rows.Next() {
			var m monthRow
			if rows.Scan(&m.Month, &m.EarnedKobo, &m.SpentKobo) == nil {
				months = append(months, m)
			}
		}
		rows.Close()
	}
	var proposals, hired, jobsPosted, contractsAsClient, contractsAsFreelancer int
	_ = s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM proposals WHERE freelancer_id=?),
		(SELECT COUNT(*) FROM proposals WHERE freelancer_id=? AND status='hired'),
		(SELECT COUNT(*) FROM jobs WHERE client_id=?),
		(SELECT COUNT(*) FROM contracts WHERE client_id=?),
		(SELECT COUNT(*) FROM contracts WHERE freelancer_id=?)`,
		user.ID, user.ID, user.ID, user.ID, user.ID).
		Scan(&proposals, &hired, &jobsPosted, &contractsAsClient, &contractsAsFreelancer)
	conversion := 0
	if proposals > 0 {
		conversion = hired * 100 / proposals
	}
	writeJSON(w, 200, map[string]any{
		"months": months, "proposals": proposals, "hired": hired,
		"proposalConversionPct": conversion, "jobsPosted": jobsPosted,
		"contractsAsClient": contractsAsClient, "contractsAsFreelancer": contractsAsFreelancer,
		"stats": s.computeStats(user.ID), "testMode": false,
	})
}

// --- 10. Custom offers / direct hire (Fiverr / Contra) ---

type customOffer struct {
	ID                 int64  `json:"id"`
	SenderID           int64  `json:"senderId"`
	RecipientID        int64  `json:"recipientId"`
	ClientID           int64  `json:"clientId"`
	FreelancerID       int64  `json:"freelancerId"`
	OtherName          string `json:"otherName"`
	Title              string `json:"title"`
	Message            string `json:"message"`
	AmountKobo         int64  `json:"amountKobo"`
	DeliveryDays       int    `json:"deliveryDays"`
	Kind               string `json:"kind"`
	HourlyRateKobo     int64  `json:"hourlyRateKobo"`
	WeeklyLimitMinutes int    `json:"weeklyLimitMinutes"`
	Status             string `json:"status"`
	ContractID         int64  `json:"contractId"`
	CreatedAt          string `json:"createdAt"`
}

func (s *Server) listOffers(w http.ResponseWriter, r *http.Request, user *User) {
	out := []customOffer{}
	rows, err := s.db.Query(`SELECT o.id,o.sender_id,o.recipient_id,o.client_id,o.freelancer_id,
		CASE WHEN o.sender_id=? THEN ru.name ELSE su.name END,
		o.title,o.message,o.amount_kobo,o.delivery_days,o.kind,o.hourly_rate_kobo,
		o.weekly_limit_minutes,o.status,o.contract_id,o.created_at
		FROM custom_offers o JOIN users su ON su.id=o.sender_id JOIN users ru ON ru.id=o.recipient_id
		WHERE o.sender_id=? OR o.recipient_id=? ORDER BY o.id DESC LIMIT 100`, user.ID, user.ID, user.ID)
	if err == nil {
		for rows.Next() {
			var o customOffer
			if rows.Scan(&o.ID, &o.SenderID, &o.RecipientID, &o.ClientID, &o.FreelancerID, &o.OtherName,
				&o.Title, &o.Message, &o.AmountKobo, &o.DeliveryDays, &o.Kind, &o.HourlyRateKobo,
				&o.WeeklyLimitMinutes, &o.Status, &o.ContractID, &o.CreatedAt) == nil {
				out = append(out, o)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, out)
}

func (s *Server) createOffer(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		RecipientID        int64  `json:"recipientId"`
		Title              string `json:"title"`
		Message            string `json:"message"`
		Amount             string `json:"amount"`
		AmountKobo         *int64 `json:"amountKobo"`
		DeliveryDays       int    `json:"deliveryDays"`
		Kind               string `json:"kind"`
		HourlyRate         string `json:"hourlyRate"`
		WeeklyLimitMinutes int    `json:"weeklyLimitMinutes"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	amount, ok := priceFromInput(in.Amount, in.AmountKobo)
	if in.RecipientID == 0 || in.RecipientID == user.ID || strings.TrimSpace(in.Title) == "" ||
		len(in.Title) > 100 || len(in.Message) > 2000 || !ok || in.DeliveryDays < 1 || in.DeliveryDays > 90 {
		fail(w, 400, "offer needs a recipient, title, amount ₦500-₦1,000,000, 1-90 days")
		return
	}
	if in.Kind == "" {
		in.Kind = "fixed"
	}
	var hourlyRate int64
	if in.Kind == "hourly" {
		v, err := parseNairaToKobo(in.HourlyRate)
		if err != nil || v < 10000 || v > priceMaxKobo || in.WeeklyLimitMinutes < 60 || in.WeeklyLimitMinutes > 60*60 {
			fail(w, 400, "hourly offers need a rate (₦100+/hr) and weekly limit 1-60 hours")
			return
		}
		hourlyRate = v
	} else if in.Kind != "fixed" {
		fail(w, 400, "kind must be fixed or hourly")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not send offer")
		return
	}
	defer tx.Rollback()
	// Who is the freelancer? If recipient has a profile and sender doesn't
	// intend to sell, recipient is freelancer; if sender has profile and
	// recipient doesn't, sender is freelancer (a quote). If both have
	// profiles, recipient is treated as freelancer (direct hire).
	senderProfile := hasFreelancerProfileTx(tx, user.ID)
	recipientProfile := hasFreelancerProfileTx(tx, in.RecipientID)
	var clientID, freelancerID int64
	if recipientProfile || !senderProfile {
		if !recipientProfile {
			fail(w, 400, "recipient has no freelancer profile")
			return
		}
		clientID, freelancerID = user.ID, in.RecipientID
	} else {
		clientID, freelancerID = in.RecipientID, user.ID
	}
	var banned int
	_ = tx.QueryRow(`SELECT is_banned FROM users WHERE id=?`, in.RecipientID).Scan(&banned)
	if banned == 1 {
		fail(w, 400, "recipient is unavailable")
		return
	}
	res, err := tx.Exec(`INSERT INTO custom_offers(sender_id,recipient_id,client_id,freelancer_id,title,message,amount_kobo,delivery_days,kind,hourly_rate_kobo,weekly_limit_minutes,expires_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,datetime('now','+7 days'))`, user.ID, in.RecipientID, clientID, freelancerID,
		strings.TrimSpace(in.Title), strings.TrimSpace(in.Message), amount, in.DeliveryDays,
		in.Kind, hourlyRate, in.WeeklyLimitMinutes)
	if err != nil {
		fail(w, 500, "could not send offer")
		return
	}
	id, _ := res.LastInsertId()
	notifyTx(tx, in.RecipientID, user.ID, "custom_offer", user.Name+" sent you a custom offer: "+in.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not send offer")
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "status": "pending"})
}

func (s *Server) respondOffer(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "offer_respond") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		Accept         bool   `json:"accept"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "offer_respond", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var senderID, recipientID, clientID, freelancerID, amount, hourlyRate int64
			var title, kind string
			var days, weekly int
			if err := tx.QueryRow(`SELECT sender_id,recipient_id,client_id,freelancer_id,title,amount_kobo,delivery_days,kind,hourly_rate_kobo,weekly_limit_minutes
				FROM custom_offers WHERE id=?`, id).Scan(&senderID, &recipientID, &clientID, &freelancerID,
				&title, &amount, &days, &kind, &hourlyRate, &weekly); err != nil {
				return nil, 404, "offer not found"
			}
			if recipientID != user.ID {
				return nil, 403, "only the recipient can respond"
			}
			if in.Accept {
				// Expiry (legacy rows: created_at + 7 days) and party
				// standing, checked inside the funding transaction:
				// the payer may not be the actor (freelancer accepting
				// a client offer), so moneyGuard's actor checks are
				// not enough.
				var expired int
				_ = tx.QueryRow(`SELECT COALESCE(NULLIF(expires_at,''),datetime(created_at,'+7 days'))<=datetime('now')
					FROM custom_offers WHERE id=?`, id).Scan(&expired)
				if expired == 1 {
					return nil, 409, "this offer has expired — ask for a fresh offer"
				}
				for _, party := range []struct {
					id   int64
					role string
				}{{clientID, "payer"}, {freelancerID, "freelancer"}} {
					var banned, frozen int
					var deactivated string
					if err := tx.QueryRow(`SELECT is_banned,COALESCE(wallet_frozen,0),deactivated_at
						FROM users WHERE id=?`, party.id).Scan(&banned, &frozen, &deactivated); err != nil {
						return nil, 404, "offer party not found"
					}
					if banned == 1 || deactivated != "" {
						return nil, 409, "the " + party.role + " account is unavailable, so this offer cannot be accepted"
					}
					if party.role == "payer" && frozen == 1 {
						return nil, 409, "the payer wallet is panic-frozen, so this offer cannot be accepted yet"
					}
				}
				if s.eitherBlockedTx(tx, clientID, freelancerID) {
					return nil, 409, "this offer cannot be accepted between these accounts"
				}
			}
			to := "declined"
			if in.Accept {
				to = "accepted"
			}
			res, err := tx.Exec(`UPDATE custom_offers SET status=?,updated_at=datetime('now')
				WHERE id=? AND status='pending'`, to, id)
			if err != nil {
				return nil, 500, "could not respond"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "offer is no longer pending"
			}
			if !in.Accept {
				notifyTx(tx, senderID, user.ID, "offer_declined", user.Name+" declined your offer: "+title, id)
				return map[string]any{"ok": true, "status": "declined"}, 200, ""
			}
			// Acceptance funds escrow from the client. If the client is the
			// sender they already agreed to the amount; if the client is the
			// recipient, accepting is their funding consent.
			client := &User{ID: clientID}
			status := "in_progress"
			contractID, msg := fundContract(tx, "custom_offer", 0, 0, 0, client, nil, freelancerID, title, amount, days, status)
			if msg != "" {
				return nil, 400, msg
			}
			if _, err := tx.Exec(`UPDATE contracts SET kind=?,hourly_rate_kobo=?,weekly_limit_minutes=? WHERE id=?`,
				kind, hourlyRate, weekly, contractID); err != nil {
				return nil, 500, "could not start contract"
			}
			_, _ = tx.Exec(`UPDATE custom_offers SET contract_id=? WHERE id=?`, contractID, id)
			notifyTx(tx, senderID, user.ID, "offer_accepted", user.Name+" accepted the offer: "+title, contractID)
			notifyTx(tx, freelancerID, user.ID, "hired", "Contract started: "+title, contractID)
			return map[string]any{"ok": true, "status": "accepted", "contractId": contractID, "amountKobo": amount}, 201, ""
		})
}
