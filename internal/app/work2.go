package app

// Batch C (features 41-60): jobs/contracts/messaging upgrades.
// Screening questions, proposal templates/comparison/edit/withdraw, job
// close/reopen/expire/duplicate, contract timeline/revisions/auto-approval
// info/tips/private notes/delivery versions, and message reactions,
// edit/delete, typing, read receipts, pins, search, quick replies and
// interview scheduling. Additive migrations only; all money movement goes
// through the ledger in money.go (integer kobo, double-entry, idempotent).
//
// Integration (parent): call s.migrateWork2() in migrate() AFTER
// migrateFreelance/migrateMarket, and s.registerWork2Routes(mux) in
// Handler(). Frontend: web/src/Work.tsx default-exports WorkHub.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	w2AutoApprovalWindow = 72 * time.Hour // matches the ask-admin window
	w2TipMinKobo         = 100 * 100      // ₦100
	w2TypingFresh        = 6 * time.Second
)

var w2ReactionKinds = map[string]bool{"❤️": true, "👍": true, "😂": true, "😮": true, "😢": true, "🙏": true}

func (s *Server) migrateWork2() error {
	s.addColumn("messages", "edited_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("messages", "deleted_at", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS work2_screening_questions(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  job_id INTEGER NOT NULL REFERENCES jobs(id),
  question TEXT NOT NULL, required INTEGER NOT NULL DEFAULT 1, sort INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_w2_sq_job ON work2_screening_questions(job_id,sort,id);
CREATE TABLE IF NOT EXISTS work2_screening_answers(
  proposal_id INTEGER NOT NULL REFERENCES proposals(id),
  question_id INTEGER NOT NULL REFERENCES work2_screening_questions(id),
  answer TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(proposal_id,question_id));
CREATE TABLE IF NOT EXISTS work2_proposal_templates(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id),
  name TEXT NOT NULL, message TEXT NOT NULL DEFAULT '',
  price_kobo INTEGER NOT NULL DEFAULT 0, delivery_days INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_w2_tpl_user ON work2_proposal_templates(user_id,id);
CREATE TABLE IF NOT EXISTS work2_contract_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  actor_id INTEGER NOT NULL REFERENCES users(id),
  kind TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_w2_events_contract ON work2_contract_events(contract_id,id);
CREATE TABLE IF NOT EXISTS work2_revision_requests(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  requested_by INTEGER NOT NULL REFERENCES users(id),
  note TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  resubmitted_at TEXT NOT NULL DEFAULT '', resubmit_note TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS idx_w2_rev_contract ON work2_revision_requests(contract_id,status,id);
CREATE TABLE IF NOT EXISTS work2_contract_notes(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id),
  user_id INTEGER NOT NULL REFERENCES users(id),
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_w2_notes ON work2_contract_notes(contract_id,user_id,id);
CREATE TABLE IF NOT EXISTS work2_message_reactions(
  message_id INTEGER NOT NULL REFERENCES messages(id),
  user_id INTEGER NOT NULL REFERENCES users(id),
  kind TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(message_id,user_id));
CREATE TABLE IF NOT EXISTS work2_typing(
  user_id INTEGER NOT NULL REFERENCES users(id),
  peer_id INTEGER NOT NULL REFERENCES users(id),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id,peer_id));
CREATE TABLE IF NOT EXISTS work2_message_prefs(
  user_id INTEGER PRIMARY KEY REFERENCES users(id),
  read_receipts INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS work2_message_reads(
  message_id INTEGER NOT NULL REFERENCES messages(id),
  user_id INTEGER NOT NULL REFERENCES users(id),
  read_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(message_id,user_id));
CREATE TABLE IF NOT EXISTS work2_conversation_reads(
  user_id INTEGER NOT NULL REFERENCES users(id),
  peer_id INTEGER NOT NULL REFERENCES users(id),
  last_read_message_id INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id,peer_id));
CREATE TABLE IF NOT EXISTS work2_pinned_messages(
  message_id INTEGER PRIMARY KEY REFERENCES messages(id),
  pinned_by INTEGER NOT NULL REFERENCES users(id),
  created_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE TABLE IF NOT EXISTS work2_quick_replies(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id),
  title TEXT NOT NULL, body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_w2_qr_user ON work2_quick_replies(user_id,id);
CREATE TABLE IF NOT EXISTS work2_interviews(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  proposer_id INTEGER NOT NULL REFERENCES users(id),
  recipient_id INTEGER NOT NULL REFERENCES users(id),
  job_id INTEGER NOT NULL DEFAULT 0,
  title TEXT NOT NULL, times_json TEXT NOT NULL DEFAULT '[]',
  chosen_time TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_w2_int_proposer ON work2_interviews(proposer_id,id);
CREATE INDEX IF NOT EXISTS idx_w2_int_recipient ON work2_interviews(recipient_id,id);
`)
	return err
}

func (s *Server) registerWork2Routes(mux *http.ServeMux) {
	// 41 screening questions + answers
	mux.HandleFunc("GET /api/jobs/{id}/screening-questions", s.requireAuth(s.w2ListQuestions))
	mux.HandleFunc("PUT /api/jobs/{id}/screening-questions", s.requireAuth(s.w2PutQuestions))
	mux.HandleFunc("POST /api/jobs/{id}/screening-answers", s.requireAuth(s.w2PutAnswers))
	mux.HandleFunc("GET /api/proposals/{id}/screening-answers", s.requireAuth(s.w2GetAnswers))
	// 42 proposal templates
	mux.HandleFunc("GET /api/me/proposal-templates", s.requireAuth(s.w2ListTemplates))
	mux.HandleFunc("POST /api/me/proposal-templates", s.requireAuth(s.w2CreateTemplate))
	mux.HandleFunc("PATCH /api/me/proposal-templates/{id}", s.requireAuth(s.w2UpdateTemplate))
	mux.HandleFunc("DELETE /api/me/proposal-templates/{id}", s.requireAuth(s.w2DeleteTemplate))
	// 43 comparison, 44 edit/withdraw, 45 close/reopen/expire, 46 duplicate
	mux.HandleFunc("GET /api/jobs/{id}/proposal-comparison", s.requireAuth(s.w2Comparison))
	mux.HandleFunc("POST /api/proposals/{id}/edit", s.requireAuth(s.w2EditProposal))
	mux.HandleFunc("POST /api/proposals/{id}/withdraw", s.requireAuth(s.w2WithdrawProposal))
	mux.HandleFunc("POST /api/jobs/{id}/close", s.requireAuth(s.w2JobTransition("closed")))
	mux.HandleFunc("POST /api/jobs/{id}/reopen", s.requireAuth(s.w2JobTransition("open")))
	mux.HandleFunc("POST /api/jobs/{id}/expire", s.requireAuth(s.w2JobTransition("expired")))
	mux.HandleFunc("POST /api/jobs/{id}/duplicate", s.requireAuth(s.w2DuplicateJob))
	// 47-52 contract extras
	mux.HandleFunc("GET /api/contracts/{id}/timeline", s.requireAuth(s.w2Timeline))
	mux.HandleFunc("GET /api/contracts/{id}/revisions", s.requireAuth(s.w2ListRevisions))
	mux.HandleFunc("POST /api/contracts/{id}/revisions", s.requireAuth(s.w2RequestRevision))
	mux.HandleFunc("POST /api/contracts/{id}/revisions/resubmit", s.requireAuth(s.w2ResubmitRevision))
	mux.HandleFunc("GET /api/contracts/{id}/auto-approval", s.requireAuth(s.w2AutoApproval))
	mux.HandleFunc("POST /api/contracts/{id}/tip", s.requireAuth(s.w2Tip))
	mux.HandleFunc("GET /api/contracts/{id}/tips", s.requireAuth(s.w2ListTips))
	mux.HandleFunc("GET /api/contracts/{id}/notes", s.requireAuth(s.w2ListNotes))
	mux.HandleFunc("POST /api/contracts/{id}/notes", s.requireAuth(s.w2CreateNote))
	mux.HandleFunc("PATCH /api/contracts/{id}/notes/{noteId}", s.requireAuth(s.w2UpdateNote))
	mux.HandleFunc("DELETE /api/contracts/{id}/notes/{noteId}", s.requireAuth(s.w2DeleteNote))
	mux.HandleFunc("GET /api/contracts/{id}/delivery-versions", s.requireAuth(s.w2DeliveryVersions))
	// 53-58 messaging
	mux.HandleFunc("GET /api/conversations", s.requireAuth(s.w2ConversationList))
	mux.HandleFunc("GET /api/conversations/{userId}/messages", s.requireAuth(s.w2Conversation))
	mux.HandleFunc("POST /api/messages/item/{id}/reactions", s.requireAuth(s.w2ReactMessage))
	mux.HandleFunc("PATCH /api/messages/item/{id}", s.requireAuth(s.w2EditMessage))
	mux.HandleFunc("DELETE /api/messages/item/{id}", s.requireAuth(s.w2DeleteMessage))
	mux.HandleFunc("POST /api/conversations/{userId}/typing", s.requireAuth(s.w2SetTyping))
	mux.HandleFunc("GET /api/conversations/{userId}/typing", s.requireAuth(s.w2GetTyping))
	mux.HandleFunc("POST /api/conversations/{userId}/read", s.requireAuth(s.w2MarkRead))
	mux.HandleFunc("GET /api/me/message-prefs", s.requireAuth(s.w2GetPrefs))
	mux.HandleFunc("PUT /api/me/message-prefs", s.requireAuth(s.w2PutPrefs))
	mux.HandleFunc("POST /api/messages/item/{id}/pin", s.requireAuth(s.w2PinMessage))
	mux.HandleFunc("DELETE /api/messages/item/{id}/pin", s.requireAuth(s.w2UnpinMessage))
	mux.HandleFunc("GET /api/conversations/{userId}/pinned", s.requireAuth(s.w2Pinned))
	mux.HandleFunc("GET /api/messages/search", s.requireAuth(s.w2SearchMessages))
	// 59 quick replies, 60 interviews
	mux.HandleFunc("GET /api/me/quick-replies", s.requireAuth(s.w2ListQuick))
	mux.HandleFunc("POST /api/me/quick-replies", s.requireAuth(s.w2CreateQuick))
	mux.HandleFunc("PATCH /api/me/quick-replies/{id}", s.requireAuth(s.w2UpdateQuick))
	mux.HandleFunc("DELETE /api/me/quick-replies/{id}", s.requireAuth(s.w2DeleteQuick))
	mux.HandleFunc("GET /api/interviews", s.requireAuth(s.w2ListInterviews))
	mux.HandleFunc("POST /api/interviews", s.requireAuth(s.w2CreateInterview))
	mux.HandleFunc("POST /api/interviews/{id}/respond", s.requireAuth(s.w2RespondInterview))
	mux.HandleFunc("POST /api/interviews/{id}/cancel", s.requireAuth(s.w2CancelInterview))
}

// --- shared helpers ---

// w2Guard: origin (CSRF) + per-user rate limit for mutations.
func (s *Server) w2Guard(w http.ResponseWriter, r *http.Request, user *User, route string) bool {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return false
	}
	if !s.rateLimitMoney(user.ID, "work2:"+route) {
		fail(w, 429, "too many requests, slow down")
		return false
	}
	return true
}

func w2Text(raw string, max int) (string, bool) {
	v := strings.TrimSpace(raw)
	return v, v != "" && len(v) <= max
}

func (s *Server) w2JobClient(jobID int64) (clientID int64, status string, ok bool) {
	err := s.db.QueryRow(`SELECT client_id,status FROM jobs WHERE id=?`, jobID).Scan(&clientID, &status)
	return clientID, status, err == nil
}

// w2Contract loads a contract only if user is a party (404 otherwise, so
// existence is not leaked to non-parties).
func (s *Server) w2Contract(w http.ResponseWriter, r *http.Request, user *User) (contract, bool) {
	c, err := scanContract(s.db.QueryRow(contractSelect+`WHERE c.id=?`, pathID(r, "id")))
	if err != nil || (c.ClientID != user.ID && c.FreelancerID != user.ID) {
		fail(w, 404, "contract not found")
		return c, false
	}
	return c, true
}

func w2RecordContractEventTx(tx *sql.Tx, contractID, actorID int64, kind, detail string) {
	_, _ = tx.Exec(`INSERT INTO work2_contract_events(contract_id,actor_id,kind,detail) VALUES(?,?,?,?)`,
		contractID, actorID, kind, detail)
}

func (s *Server) w2UserExists(id int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id=? AND is_banned=0`, id).Scan(&n)
	return n == 1
}

// --- 41 screening questions ---

type w2Question struct {
	ID       int64  `json:"id"`
	JobID    int64  `json:"jobId"`
	Question string `json:"question"`
	Required bool   `json:"required"`
	Sort     int    `json:"sort"`
	Answer   string `json:"answer,omitempty"`
}

func (s *Server) w2Questions(jobID int64) []w2Question {
	out := []w2Question{}
	rows, err := s.db.Query(`SELECT id,job_id,question,required,sort FROM work2_screening_questions
		WHERE job_id=? ORDER BY sort,id`, jobID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var q w2Question
		var req int
		if rows.Scan(&q.ID, &q.JobID, &q.Question, &req, &q.Sort) == nil {
			q.Required = req == 1
			out = append(out, q)
		}
	}
	return out
}

func (s *Server) w2ListQuestions(w http.ResponseWriter, r *http.Request, user *User) {
	jobID := pathID(r, "id")
	if _, _, ok := s.w2JobClient(jobID); !ok {
		fail(w, 404, "job not found")
		return
	}
	writeJSON(w, 200, s.w2Questions(jobID))
}

func (s *Server) w2PutQuestions(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "screening_questions") {
		return
	}
	jobID := pathID(r, "id")
	clientID, _, ok := s.w2JobClient(jobID)
	if !ok || clientID != user.ID {
		fail(w, 404, "job not found")
		return
	}
	var in struct {
		Questions []struct {
			Question string `json:"question"`
			Required bool   `json:"required"`
		} `json:"questions"`
	}
	if err := readJSON(r, &in); err != nil || len(in.Questions) > 10 {
		fail(w, 400, "up to 10 screening questions")
		return
	}
	for _, q := range in.Questions {
		if _, ok := w2Text(q.Question, 300); !ok {
			fail(w, 400, "each question must be 1-300 chars")
			return
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save questions")
		return
	}
	defer tx.Rollback()
	// Replace the set; answers to removed questions go with them.
	if _, err := tx.Exec(`DELETE FROM work2_screening_answers WHERE question_id IN
		(SELECT id FROM work2_screening_questions WHERE job_id=?)`, jobID); err != nil {
		fail(w, 500, "could not save questions")
		return
	}
	if _, err := tx.Exec(`DELETE FROM work2_screening_questions WHERE job_id=?`, jobID); err != nil {
		fail(w, 500, "could not save questions")
		return
	}
	for i, q := range in.Questions {
		if _, err := tx.Exec(`INSERT INTO work2_screening_questions(job_id,question,required,sort) VALUES(?,?,?,?)`,
			jobID, strings.TrimSpace(q.Question), boolInt(q.Required), i); err != nil {
			fail(w, 500, "could not save questions")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save questions")
		return
	}
	writeJSON(w, 200, s.w2Questions(jobID))
}

// w2PutAnswers stores the caller's answers on their own proposal for the job.
// (Proposal creation itself stays on the existing endpoint; answers attach
// to that proposal, so the job owner sees them in the comparison view.)
func (s *Server) w2PutAnswers(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "screening_answers") {
		return
	}
	jobID := pathID(r, "id")
	var in struct {
		Answers []struct {
			QuestionID int64  `json:"questionId"`
			Answer     string `json:"answer"`
		} `json:"answers"`
	}
	if err := readJSON(r, &in); err != nil || len(in.Answers) > 10 {
		fail(w, 400, "invalid answers")
		return
	}
	var proposalID int64
	var pStatus string
	if err := s.db.QueryRow(`SELECT id,status FROM proposals WHERE job_id=? AND freelancer_id=?`,
		jobID, user.ID).Scan(&proposalID, &pStatus); err != nil {
		fail(w, 404, "send a proposal for this job first, then answer its screening questions")
		return
	}
	if pStatus != "pending" {
		fail(w, 409, "answers can only change while your proposal is pending")
		return
	}
	questions := s.w2Questions(jobID)
	byID := map[int64]w2Question{}
	for _, q := range questions {
		byID[q.ID] = q
	}
	given := map[int64]string{}
	for _, a := range in.Answers {
		if _, ok := byID[a.QuestionID]; !ok || len(strings.TrimSpace(a.Answer)) > 2000 {
			fail(w, 400, "answer does not match a screening question on this job (max 2,000 chars)")
			return
		}
		given[a.QuestionID] = strings.TrimSpace(a.Answer)
	}
	for _, q := range questions {
		if q.Required && given[q.ID] == "" {
			fail(w, 400, "please answer the required screening questions")
			return
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save answers")
		return
	}
	defer tx.Rollback()
	for qid, ans := range given {
		if _, err := tx.Exec(`INSERT INTO work2_screening_answers(proposal_id,question_id,answer)
			VALUES(?,?,?) ON CONFLICT(proposal_id,question_id)
			DO UPDATE SET answer=excluded.answer,updated_at=datetime('now')`, proposalID, qid, ans); err != nil {
			fail(w, 500, "could not save answers")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save answers")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "proposalId": proposalID})
}

func (s *Server) w2AnswersFor(proposalID int64) []w2Question {
	out := []w2Question{}
	rows, err := s.db.Query(`SELECT q.id,q.job_id,q.question,q.required,q.sort,COALESCE(a.answer,'')
		FROM work2_screening_questions q
		JOIN proposals p ON p.job_id=q.job_id
		LEFT JOIN work2_screening_answers a ON a.question_id=q.id AND a.proposal_id=p.id
		WHERE p.id=? ORDER BY q.sort,q.id`, proposalID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var q w2Question
		var req int
		if rows.Scan(&q.ID, &q.JobID, &q.Question, &req, &q.Sort, &q.Answer) == nil {
			q.Required = req == 1
			out = append(out, q)
		}
	}
	return out
}

func (s *Server) w2GetAnswers(w http.ResponseWriter, r *http.Request, user *User) {
	pid := pathID(r, "id")
	var freelancerID, clientID int64
	if err := s.db.QueryRow(`SELECT p.freelancer_id,j.client_id FROM proposals p
		JOIN jobs j ON j.id=p.job_id WHERE p.id=?`, pid).Scan(&freelancerID, &clientID); err != nil ||
		(user.ID != freelancerID && user.ID != clientID) {
		fail(w, 404, "proposal not found")
		return
	}
	writeJSON(w, 200, s.w2AnswersFor(pid))
}

// --- 42 proposal templates ---

type w2Template struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Message      string `json:"message"`
	PriceKobo    int64  `json:"priceKobo"`
	DeliveryDays int    `json:"deliveryDays"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
}

type w2TemplateInput struct {
	Name         string `json:"name"`
	Message      string `json:"message"`
	Price        string `json:"price"`
	PriceKobo    *int64 `json:"priceKobo"`
	DeliveryDays int    `json:"deliveryDays"`
}

func (in *w2TemplateInput) validate() (int64, string) {
	if _, ok := w2Text(in.Name, 80); !ok || len(strings.TrimSpace(in.Message)) > 2000 {
		return 0, "name is required (max 80 chars), message max 2,000 chars"
	}
	var price int64
	if in.Price != "" || in.PriceKobo != nil {
		p, ok := priceFromInput(in.Price, in.PriceKobo)
		if !ok {
			return 0, "price must be between ₦500 and ₦1,000,000"
		}
		price = p
	}
	if in.DeliveryDays < 0 || in.DeliveryDays > 90 {
		return 0, "delivery must be 0-90 days"
	}
	return price, ""
}

func (s *Server) w2ListTemplates(w http.ResponseWriter, r *http.Request, user *User) {
	out := []w2Template{}
	rows, err := s.db.Query(`SELECT id,name,message,price_kobo,delivery_days,created_at,updated_at
		FROM work2_proposal_templates WHERE user_id=? ORDER BY id DESC LIMIT 50`, user.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var t w2Template
			if rows.Scan(&t.ID, &t.Name, &t.Message, &t.PriceKobo, &t.DeliveryDays, &t.CreatedAt, &t.UpdatedAt) == nil {
				out = append(out, t)
			}
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) w2CreateTemplate(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "templates") {
		return
	}
	var in w2TemplateInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	price, msg := in.validate()
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM work2_proposal_templates WHERE user_id=?`, user.ID).Scan(&count)
	if count >= 20 {
		fail(w, 400, "up to 20 proposal templates")
		return
	}
	res, err := s.db.Exec(`INSERT INTO work2_proposal_templates(user_id,name,message,price_kobo,delivery_days)
		VALUES(?,?,?,?,?)`, user.ID, strings.TrimSpace(in.Name), strings.TrimSpace(in.Message), price, in.DeliveryDays)
	if err != nil {
		fail(w, 500, "could not save template")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) w2UpdateTemplate(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "templates") {
		return
	}
	var in w2TemplateInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	price, msg := in.validate()
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	res, err := s.db.Exec(`UPDATE work2_proposal_templates SET name=?,message=?,price_kobo=?,delivery_days=?,
		updated_at=datetime('now') WHERE id=? AND user_id=?`,
		strings.TrimSpace(in.Name), strings.TrimSpace(in.Message), price, in.DeliveryDays, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not save template")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "template not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) w2DeleteTemplate(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "templates") {
		return
	}
	res, err := s.db.Exec(`DELETE FROM work2_proposal_templates WHERE id=? AND user_id=?`, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not delete template")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "template not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 43 proposal comparison (job owner) ---

func (s *Server) w2Comparison(w http.ResponseWriter, r *http.Request, user *User) {
	jobID := pathID(r, "id")
	j, err := scanJob(s.db.QueryRow(jobSelect+`WHERE j.id=?`, jobID))
	if err != nil || j.ClientID != user.ID {
		fail(w, 404, "job not found")
		return
	}
	type row struct {
		ProposalID     int64        `json:"proposalId"`
		FreelancerID   int64        `json:"freelancerId"`
		Freelancer     string       `json:"freelancer"`
		Username       string       `json:"username"`
		AvatarURL      string       `json:"avatarUrl"`
		Message        string       `json:"message"`
		PriceKobo      int64        `json:"priceKobo"`
		DeliveryDays   int          `json:"deliveryDays"`
		Status         string       `json:"status"`
		RatingAvg      float64      `json:"ratingAvg"`
		RatingCount    int          `json:"ratingCount"`
		CompletedCount int          `json:"completedCount"`
		Skills         []string     `json:"skills"`
		SkillOverlap   []string     `json:"skillOverlap"`
		Answers        []w2Question `json:"answers"`
		CreatedAt      string       `json:"createdAt"`
	}
	rows, err := s.db.Query(`SELECT p.id,p.freelancer_id,u.name,u.username,u.avatar_url,p.message,
		p.price_kobo,p.delivery_days,p.status,
		COALESCE((SELECT AVG(stars) FROM contract_reviews rv WHERE rv.reviewee_id=p.freelancer_id),0),
		(SELECT COUNT(*) FROM contract_reviews rv WHERE rv.reviewee_id=p.freelancer_id),
		(SELECT COUNT(*) FROM contracts c WHERE c.freelancer_id=p.freelancer_id AND c.status IN ('completed','resolved')),
		COALESCE((SELECT skills_json FROM freelancer_profiles fp WHERE fp.user_id=p.freelancer_id),'[]'),
		p.created_at
		FROM proposals p JOIN users u ON u.id=p.freelancer_id
		WHERE p.job_id=? AND p.status<>'withdrawn' ORDER BY p.price_kobo,p.id LIMIT 100`, jobID)
	if err != nil {
		fail(w, 500, "could not load proposals")
		return
	}
	out := []row{}
	jobSkills := map[string]string{}
	for _, sk := range j.Skills {
		jobSkills[strings.ToLower(sk)] = sk
	}
	for rows.Next() {
		var x row
		var skills string
		if rows.Scan(&x.ProposalID, &x.FreelancerID, &x.Freelancer, &x.Username, &x.AvatarURL, &x.Message,
			&x.PriceKobo, &x.DeliveryDays, &x.Status, &x.RatingAvg, &x.RatingCount, &x.CompletedCount,
			&skills, &x.CreatedAt) != nil {
			continue
		}
		x.Skills = parseSkills(skills)
		x.SkillOverlap = []string{}
		for _, sk := range x.Skills {
			if orig, ok := jobSkills[strings.ToLower(sk)]; ok {
				x.SkillOverlap = append(x.SkillOverlap, orig)
			}
		}
		out = append(out, x)
	}
	rows.Close()
	for i := range out {
		out[i].Answers = s.w2AnswersFor(out[i].ProposalID)
	}
	summary := map[string]any{"count": len(out), "budgetKobo": j.BudgetKobo}
	if len(out) > 0 {
		prices := make([]int64, len(out))
		days := 0
		for i, x := range out {
			prices[i] = x.PriceKobo
			days += x.DeliveryDays
		}
		sort.Slice(prices, func(a, b int) bool { return prices[a] < prices[b] })
		summary["minPriceKobo"] = prices[0]
		summary["maxPriceKobo"] = prices[len(prices)-1]
		summary["medianPriceKobo"] = prices[len(prices)/2]
		summary["avgDeliveryDays"] = float64(days) / float64(len(out))
	}
	writeJSON(w, 200, map[string]any{"jobId": jobID, "title": j.Title, "status": j.Status,
		"questions": s.w2Questions(jobID), "summary": summary, "proposals": out})
}

// --- 44 edit / withdraw own proposal (pending only) ---

func (s *Server) w2OwnProposal(w http.ResponseWriter, r *http.Request, user *User) (status string, ok bool) {
	var freelancerID int64
	if err := s.db.QueryRow(`SELECT freelancer_id,status FROM proposals WHERE id=?`,
		pathID(r, "id")).Scan(&freelancerID, &status); err != nil || freelancerID != user.ID {
		fail(w, 404, "proposal not found")
		return "", false
	}
	return status, true
}

func (s *Server) w2EditProposal(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "proposal_edit") {
		return
	}
	status, ok := s.w2OwnProposal(w, r, user)
	if !ok {
		return
	}
	if status != "pending" {
		fail(w, 409, "only a pending proposal can be edited")
		return
	}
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
	// Conditional transition: a hire racing this edit wins, edit then 409s.
	res, err := s.db.Exec(`UPDATE proposals SET message=?,price_kobo=?,delivery_days=?,updated_at=datetime('now')
		WHERE id=? AND freelancer_id=? AND status='pending'`,
		in.Message, price, in.DeliveryDays, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not update proposal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "only a pending proposal can be edited")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) w2WithdrawProposal(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "proposal_withdraw") {
		return
	}
	status, ok := s.w2OwnProposal(w, r, user)
	if !ok {
		return
	}
	if status != "pending" {
		fail(w, 409, "only a pending proposal can be withdrawn")
		return
	}
	res, err := s.db.Exec(`UPDATE proposals SET status='withdrawn',updated_at=datetime('now')
		WHERE id=? AND freelancer_id=? AND status='pending'`, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not withdraw proposal")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "only a pending proposal can be withdrawn")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "withdrawn"})
}

// --- 45 job close/reopen/expire, 46 duplicate ---

func (s *Server) w2JobTransition(to string) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request, user *User) {
		if !s.w2Guard(w, r, user, "job_"+to) {
			return
		}
		jobID := pathID(r, "id")
		clientID, status, ok := s.w2JobClient(jobID)
		if !ok || clientID != user.ID {
			fail(w, 404, "job not found")
			return
		}
		allowed := map[string][]string{
			"closed":  {"open"},
			"expired": {"open"},
			"open":    {"closed", "expired"},
		}[to]
		valid := false
		for _, from := range allowed {
			if status == from {
				valid = true
			}
		}
		if !valid {
			fail(w, 409, fmt.Sprintf("a %s job cannot become %s", status, to))
			return
		}
		placeholders := make([]string, len(allowed))
		args := []any{to, jobID, user.ID}
		for i, from := range allowed {
			placeholders[i] = "?"
			args = append(args, from)
		}
		res, err := s.db.Exec(`UPDATE jobs SET status=?,updated_at=datetime('now')
			WHERE id=? AND client_id=? AND status IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			fail(w, 500, "could not update job")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			fail(w, 409, "job state just changed; reload and try again")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "status": to})
	}
}

func (s *Server) w2DuplicateJob(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "job_duplicate") {
		return
	}
	jobID := pathID(r, "id")
	var clientID, budget int64
	var title, desc, skills, deadline string
	if err := s.db.QueryRow(`SELECT client_id,title,description,skills_json,budget_kobo,deadline
		FROM jobs WHERE id=?`, jobID).Scan(&clientID, &title, &desc, &skills, &budget, &deadline); err != nil ||
		clientID != user.ID {
		fail(w, 404, "job not found")
		return
	}
	if len(title)+len(" (copy)") <= 100 {
		title += " (copy)"
	}
	// Drop a deadline that is already in the past.
	if deadline != "" {
		if t, err := time.Parse("2006-01-02", deadline); err == nil && t.Before(time.Now().UTC().Truncate(24*time.Hour)) {
			deadline = ""
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not duplicate job")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,deadline,status)
		VALUES(?,?,?,?,?,?,'open')`, user.ID, title, desc, skills, budget, deadline)
	if err != nil {
		fail(w, 500, "could not duplicate job")
		return
	}
	newID, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO work2_screening_questions(job_id,question,required,sort)
		SELECT ?,question,required,sort FROM work2_screening_questions WHERE job_id=?`, newID, jobID); err != nil {
		fail(w, 500, "could not duplicate job")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not duplicate job")
		return
	}
	go s.notifySkillMatchesForJob(newID)
	go s.telegramPostJobToChannel(newID)
	writeJSON(w, 201, map[string]any{"id": newID, "status": "open"})
}

// --- 47 contract activity timeline ---

func (s *Server) w2Timeline(w http.ResponseWriter, r *http.Request, user *User) {
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	type event struct {
		Kind      string `json:"kind"`
		Title     string `json:"title"`
		Detail    string `json:"detail"`
		ActorID   int64  `json:"actorId"`
		RefID     int64  `json:"refId"`
		CreatedAt string `json:"createdAt"`
	}
	out := []event{{Kind: "created", Title: "Contract created", Detail: c.Title,
		ActorID: c.ClientID, RefID: c.ID, CreatedAt: c.CreatedAt}}
	add := func(query string, fn func(rows *sql.Rows) (event, bool)) {
		rows, err := s.db.Query(query, c.ID)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			if e, ok := fn(rows); ok {
				out = append(out, e)
			}
		}
	}
	add(`SELECT id,note,created_at FROM contract_deliveries WHERE contract_id=? ORDER BY id`,
		func(rows *sql.Rows) (event, bool) {
			var e event
			e.Kind, e.Title, e.ActorID = "delivery", "Work delivered", c.FreelancerID
			return e, rows.Scan(&e.RefID, &e.Detail, &e.CreatedAt) == nil
		})
	add(`SELECT id,user_id,kind,body,created_at FROM contract_statements WHERE contract_id=? ORDER BY id`,
		func(rows *sql.Rows) (event, bool) {
			var e event
			var kind string
			if rows.Scan(&e.RefID, &e.ActorID, &kind, &e.Detail, &e.CreatedAt) != nil {
				return e, false
			}
			e.Kind, e.Title = "statement", strings.ReplaceAll(kind, "_", " ")
			return e, true
		})
	add(`SELECT id,reviewer_id,stars,body,created_at FROM contract_reviews WHERE contract_id=? ORDER BY id`,
		func(rows *sql.Rows) (event, bool) {
			var e event
			var stars int
			if rows.Scan(&e.RefID, &e.ActorID, &stars, &e.Detail, &e.CreatedAt) != nil {
				return e, false
			}
			e.Kind, e.Title = "review", fmt.Sprintf("Review: %d stars", stars)
			return e, true
		})
	add(`SELECT id,actor_id,kind,gross_kobo,memo,created_at FROM ledger_transactions WHERE contract_id=? ORDER BY id`,
		func(rows *sql.Rows) (event, bool) {
			var e event
			var kind, memo string
			var gross int64
			if rows.Scan(&e.RefID, &e.ActorID, &kind, &gross, &memo, &e.CreatedAt) != nil {
				return e, false
			}
			e.Kind, e.Title = "money", strings.ReplaceAll(kind, "_", " ")
			e.Detail = fmt.Sprintf("%s (gross %d kobo)", memo, gross)
			return e, true
		})
	add(`SELECT id,title,status,created_at FROM contract_milestones WHERE contract_id=? ORDER BY id`,
		func(rows *sql.Rows) (event, bool) {
			var e event
			var status string
			if rows.Scan(&e.RefID, &e.Title, &status, &e.CreatedAt) != nil {
				return e, false
			}
			e.Kind, e.Detail = "milestone", status
			return e, true
		})
	add(`SELECT id,requested_by,note,status,created_at FROM work2_revision_requests WHERE contract_id=? ORDER BY id`,
		func(rows *sql.Rows) (event, bool) {
			var e event
			var status string
			if rows.Scan(&e.RefID, &e.ActorID, &e.Detail, &status, &e.CreatedAt) != nil {
				return e, false
			}
			e.Kind, e.Title = "revision", "Revision requested ("+status+")"
			return e, true
		})
	add(`SELECT id,actor_id,kind,detail,created_at FROM work2_contract_events WHERE contract_id=? ORDER BY id`,
		func(rows *sql.Rows) (event, bool) {
			var e event
			if rows.Scan(&e.RefID, &e.ActorID, &e.Kind, &e.Detail, &e.CreatedAt) != nil {
				return e, false
			}
			e.Title = strings.ReplaceAll(e.Kind, "_", " ")
			return e, true
		})
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	writeJSON(w, 200, map[string]any{"contractId": c.ID, "status": c.Status, "events": out})
}

// --- 48 revision requests ---

type w2Revision struct {
	ID            int64  `json:"id"`
	RequestedBy   int64  `json:"requestedBy"`
	Note          string `json:"note"`
	Status        string `json:"status"`
	CreatedAt     string `json:"createdAt"`
	ResubmittedAt string `json:"resubmittedAt"`
	ResubmitNote  string `json:"resubmitNote"`
}

func (s *Server) w2Revisions(contractID int64) []w2Revision {
	out := []w2Revision{}
	rows, err := s.db.Query(`SELECT id,requested_by,note,status,created_at,resubmitted_at,resubmit_note
		FROM work2_revision_requests WHERE contract_id=? ORDER BY id`, contractID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var x w2Revision
		if rows.Scan(&x.ID, &x.RequestedBy, &x.Note, &x.Status, &x.CreatedAt, &x.ResubmittedAt, &x.ResubmitNote) == nil {
			out = append(out, x)
		}
	}
	return out
}

func (s *Server) w2ListRevisions(w http.ResponseWriter, r *http.Request, user *User) {
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	revs := s.w2Revisions(c.ID)
	remaining := -1 // -1 = no package allowance set (unlimited)
	if c.Revisions > 0 {
		remaining = c.Revisions - len(revs)
		if remaining < 0 {
			remaining = 0
		}
	}
	writeJSON(w, 200, map[string]any{"contractId": c.ID, "status": c.Status,
		"count": len(revs), "allowance": c.Revisions, "remaining": remaining, "revisions": revs})
}

func (s *Server) w2RequestRevision(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "revision_request") {
		return
	}
	var in struct {
		Note string `json:"note"`
	}
	_ = readJSON(r, &in)
	note, ok := w2Text(in.Note, 2000)
	if !ok {
		fail(w, 400, "describe the revision you need (max 2,000 chars)")
		return
	}
	id := pathID(r, "id")
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not request revision")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || c.ClientID != user.ID {
		fail(w, 404, "contract not found")
		return
	}
	if c.Revisions > 0 {
		var used int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM work2_revision_requests WHERE contract_id=?`, id).Scan(&used)
		if used >= c.Revisions {
			fail(w, 409, "the included revisions for this package are used up")
			return
		}
	}
	moved, err := transitionTx(tx, id, []string{"delivered"}, "in_progress")
	if err != nil || !moved {
		fail(w, 409, "revisions can be requested after delivery")
		return
	}
	res, err := tx.Exec(`INSERT INTO work2_revision_requests(contract_id,requested_by,note) VALUES(?,?,?)`,
		id, user.ID, note)
	if err != nil {
		fail(w, 500, "could not request revision")
		return
	}
	revID, _ := res.LastInsertId()
	_, _ = tx.Exec(`INSERT INTO contract_statements(contract_id,user_id,kind,body) VALUES(?,?,'changes_requested',?)`,
		id, user.ID, note)
	w2RecordContractEventTx(tx, id, user.ID, "revision_requested", note)
	notifyTx(tx, c.FreelancerID, user.ID, "changes_requested", user.Name+" requested a revision on: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not request revision")
		return
	}
	writeJSON(w, 201, map[string]any{"ok": true, "id": revID, "status": "in_progress"})
}

func (s *Server) w2ResubmitRevision(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "revision_resubmit") {
		return
	}
	var in struct {
		Note    string `json:"note"`
		LinkURL string `json:"linkUrl"`
	}
	_ = readJSON(r, &in)
	in.Note = strings.TrimSpace(in.Note)
	in.LinkURL = strings.TrimSpace(in.LinkURL)
	if len(in.Note) > 3000 || !validHTTPLink(in.LinkURL) {
		fail(w, 400, "note max 3,000 chars and link must be http/https")
		return
	}
	id := pathID(r, "id")
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not resubmit")
		return
	}
	defer tx.Rollback()
	c, err := contractTx(tx, id)
	if err != nil || c.FreelancerID != user.ID {
		fail(w, 404, "contract not found")
		return
	}
	var revID int64
	if err := tx.QueryRow(`SELECT id FROM work2_revision_requests
		WHERE contract_id=? AND status='pending' ORDER BY id DESC LIMIT 1`, id).Scan(&revID); err != nil {
		fail(w, 409, "there is no pending revision request on this contract")
		return
	}
	moved, err := transitionTx(tx, id, []string{"in_progress"}, "delivered")
	if err != nil || !moved {
		fail(w, 409, "contract is not in progress")
		return
	}
	if _, err := tx.Exec(`UPDATE contracts SET delivered_at=datetime('now') WHERE id=?`, id); err != nil {
		fail(w, 500, "could not resubmit")
		return
	}
	res, err := tx.Exec(`INSERT INTO contract_deliveries(contract_id,note,link_url) VALUES(?,?,?)`,
		id, in.Note, in.LinkURL)
	if err != nil {
		fail(w, 500, "could not resubmit")
		return
	}
	deliveryID, _ := res.LastInsertId()
	if _, err := tx.Exec(`UPDATE work2_revision_requests SET status='resubmitted',
		resubmitted_at=datetime('now'),resubmit_note=? WHERE id=? AND status='pending'`, in.Note, revID); err != nil {
		fail(w, 500, "could not resubmit")
		return
	}
	w2RecordContractEventTx(tx, id, user.ID, "revision_resubmitted", in.Note)
	notifyTx(tx, c.ClientID, user.ID, "delivered", user.Name+" resubmitted after revision: "+c.Title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not resubmit")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "delivered", "deliveryId": deliveryID, "revisionId": revID})
}

// --- 49 auto-approval countdown info (info only; escrow never auto-releases) ---

func (s *Server) w2AutoApproval(w http.ResponseWriter, r *http.Request, user *User) {
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	out := map[string]any{
		"contractId": c.ID, "status": c.Status, "deliveredAt": c.DeliveredAt,
		"windowHours": int(w2AutoApprovalWindow.Hours()), "autoRelease": false,
		"note": "Escrow is never released automatically. After the window the freelancer can ask an admin to decide.",
	}
	if c.Status == "delivered" && c.DeliveredAt != "" {
		if t, err := time.Parse("2006-01-02 15:04:05", c.DeliveredAt); err == nil {
			deadline := t.Add(w2AutoApprovalWindow)
			remaining := int64(time.Until(deadline).Seconds())
			out["deadline"] = deadline.UTC().Format(time.RFC3339)
			out["secondsRemaining"] = remaining
			out["overdue"] = remaining <= 0
			out["canAskAdmin"] = remaining <= 0
		}
	}
	writeJSON(w, 200, out)
}

// --- 50 tips / bonuses via the ledger ---

func (s *Server) w2Tip(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "contract_tip") {
		return
	}
	id := pathID(r, "id")
	var in struct {
		amountInput
		Note           string `json:"note"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	amount, err := in.kobo()
	if err != nil || amount < w2TipMinKobo || amount > priceMaxKobo {
		fail(w, 400, "tip must be between ₦100 and ₦1,000,000")
		return
	}
	note := strings.TrimSpace(in.Note)
	if len(note) > 500 {
		fail(w, 400, "tip note max 500 chars")
		return
	}
	// Route is scoped per contract so the same key cannot replay across contracts.
	route := fmt.Sprintf("contract_tip:%d", id)
	s.runMoney(w, r, user, route, idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			c, err := contractTx(tx, id)
			if err != nil || c.ClientID != user.ID {
				return nil, 404, "contract not found"
			}
			if c.Status != "in_progress" && c.Status != "completed" {
				return nil, 409, "tips are only available on in-progress or completed contracts"
			}
			if escrowFrozenTx(tx, id) {
				return nil, 409, "escrow is frozen for this contract — tips are blocked until an admin unfreezes it"
			}
			if balanceTx(tx, userAccount(user.ID)) < amount {
				return nil, 400, "insufficient wallet balance for this tip"
			}
			memo := "Tip/bonus: " + c.Title
			if note != "" {
				memo += " — " + note
			}
			// Full amount to the freelancer, no commission on tips.
			txID, err := postLedger(tx, "contract_tip", user.ID, id, amount, 0, memo, []ledgerEntry{
				{userAccount(c.ClientID), -amount},
				{userAccount(c.FreelancerID), amount},
			})
			if errors.Is(err, errInsufficient) {
				return nil, 400, "insufficient wallet balance for this tip"
			}
			if err != nil {
				return nil, 500, "tip failed"
			}
			w2RecordContractEventTx(tx, id, user.ID, "tip_sent", memo)
			notifyTx(tx, c.FreelancerID, user.ID, "tip", user.Name+" sent you a tip for: "+c.Title, id)
			return map[string]any{"ok": true, "txId": txID, "amountKobo": amount, "feeKobo": int64(0),
				"freelancerNetKobo": amount, "contractId": id}, 201, ""
		})
}

func (s *Server) w2ListTips(w http.ResponseWriter, r *http.Request, user *User) {
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	type tip struct {
		ID         int64  `json:"id"`
		ActorID    int64  `json:"actorId"`
		AmountKobo int64  `json:"amountKobo"`
		Memo       string `json:"memo"`
		CreatedAt  string `json:"createdAt"`
	}
	out := []tip{}
	var total int64
	rows, err := s.db.Query(`SELECT id,actor_id,gross_kobo,memo,created_at FROM ledger_transactions
		WHERE contract_id=? AND kind='contract_tip' ORDER BY id DESC LIMIT 100`, c.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var t tip
			if rows.Scan(&t.ID, &t.ActorID, &t.AmountKobo, &t.Memo, &t.CreatedAt) == nil {
				total += t.AmountKobo
				out = append(out, t)
			}
		}
	}
	writeJSON(w, 200, map[string]any{"contractId": c.ID, "totalKobo": total, "tips": out})
}

// --- 51 private contract notes (each party sees only their own) ---

type w2Note struct {
	ID        int64  `json:"id"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

func (s *Server) w2ListNotes(w http.ResponseWriter, r *http.Request, user *User) {
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	out := []w2Note{}
	rows, err := s.db.Query(`SELECT id,body,created_at,updated_at FROM work2_contract_notes
		WHERE contract_id=? AND user_id=? ORDER BY id DESC LIMIT 100`, c.ID, user.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var n w2Note
			if rows.Scan(&n.ID, &n.Body, &n.CreatedAt, &n.UpdatedAt) == nil {
				out = append(out, n)
			}
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) w2CreateNote(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "contract_notes") {
		return
	}
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	_ = readJSON(r, &in)
	body, valid := w2Text(in.Body, 3000)
	if !valid {
		fail(w, 400, "note must be 1-3,000 chars")
		return
	}
	res, err := s.db.Exec(`INSERT INTO work2_contract_notes(contract_id,user_id,body) VALUES(?,?,?)`,
		c.ID, user.ID, body)
	if err != nil {
		fail(w, 500, "could not save note")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) w2UpdateNote(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "contract_notes") {
		return
	}
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	_ = readJSON(r, &in)
	body, valid := w2Text(in.Body, 3000)
	if !valid {
		fail(w, 400, "note must be 1-3,000 chars")
		return
	}
	res, err := s.db.Exec(`UPDATE work2_contract_notes SET body=?,updated_at=datetime('now')
		WHERE id=? AND contract_id=? AND user_id=?`, body, pathID(r, "noteId"), c.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not save note")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "note not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) w2DeleteNote(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "contract_notes") {
		return
	}
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	res, err := s.db.Exec(`DELETE FROM work2_contract_notes WHERE id=? AND contract_id=? AND user_id=?`,
		pathID(r, "noteId"), c.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not delete note")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "note not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 52 delivery file version list ---

func (s *Server) w2DeliveryVersions(w http.ResponseWriter, r *http.Request, user *User) {
	c, ok := s.w2Contract(w, r, user)
	if !ok {
		return
	}
	type file struct {
		ID          int64  `json:"id"`
		ContentType string `json:"contentType"`
		SizeBytes   int64  `json:"sizeBytes"`
		URL         string `json:"url"`
		CreatedAt   string `json:"createdAt"`
	}
	type version struct {
		Version   int    `json:"version"`
		ID        int64  `json:"id"`
		Note      string `json:"note"`
		LinkURL   string `json:"linkUrl"`
		CreatedAt string `json:"createdAt"`
		Files     []file `json:"files"`
	}
	out := []version{}
	rows, err := s.db.Query(`SELECT id,note,link_url,created_at FROM contract_deliveries
		WHERE contract_id=? ORDER BY id`, c.ID)
	if err == nil {
		for rows.Next() {
			var v version
			if rows.Scan(&v.ID, &v.Note, &v.LinkURL, &v.CreatedAt) == nil {
				v.Version = len(out) + 1
				v.Files = []file{}
				out = append(out, v)
			}
		}
		rows.Close()
	}
	for i := range out {
		frows, err := s.db.Query(`SELECT id,content_type,size_bytes,created_at FROM delivery_files
			WHERE delivery_id=? ORDER BY id`, out[i].ID)
		if err != nil {
			continue
		}
		for frows.Next() {
			var f file
			if frows.Scan(&f.ID, &f.ContentType, &f.SizeBytes, &f.CreatedAt) == nil {
				f.URL = fmt.Sprintf("/api/contracts/%d/files/%d", c.ID, f.ID)
				out[i].Files = append(out[i].Files, f)
			}
		}
		frows.Close()
	}
	writeJSON(w, 200, map[string]any{"contractId": c.ID, "versions": out})
}

// --- 53-58 messaging ---

type w2Message struct {
	ID         int64          `json:"id"`
	FromID     int64          `json:"fromId"`
	ToID       int64          `json:"toId"`
	Body       string         `json:"body"`
	CreatedAt  string         `json:"createdAt"`
	EditedAt   string         `json:"editedAt,omitempty"`
	Deleted    bool           `json:"deleted"`
	Pinned     bool           `json:"pinned"`
	ReadByPeer bool           `json:"readByPeer"`
	ReadAt     string         `json:"readAt,omitempty"`
	Reactions  map[string]int `json:"reactions"`
	MyReaction string         `json:"myReaction,omitempty"`
	// DM media (chatmedia.go); always present, empty for text-only.
	Attachments []chatAttachment `json:"attachments"`
}

const w2MessageSelect = `
SELECT m.id,m.from_id,m.to_id,m.body,m.created_at,COALESCE(m.edited_at,''),COALESCE(m.deleted_at,''),
 EXISTS(SELECT 1 FROM work2_pinned_messages p WHERE p.message_id=m.id),
 COALESCE((SELECT read_at FROM work2_message_reads rd WHERE rd.message_id=m.id AND rd.user_id<>?),'')
FROM messages m `

func (s *Server) w2ScanMessages(rows *sql.Rows, viewerID int64) []w2Message {
	out := []w2Message{}
	for rows.Next() {
		var m w2Message
		var deletedAt string
		var pinned int
		if rows.Scan(&m.ID, &m.FromID, &m.ToID, &m.Body, &m.CreatedAt, &m.EditedAt, &deletedAt,
			&pinned, &m.ReadAt) != nil {
			continue
		}
		m.Deleted = deletedAt != ""
		if m.Deleted {
			m.Body = ""
		}
		m.Pinned = pinned == 1
		m.ReadByPeer = m.ReadAt != ""
		m.Reactions = map[string]int{}
		out = append(out, m)
	}
	rows.Close()
	for i := range out {
		rrows, err := s.db.Query(`SELECT kind,COUNT(*),MAX(user_id=?) FROM work2_message_reactions
			WHERE message_id=? GROUP BY kind`, viewerID, out[i].ID)
		if err != nil {
			continue
		}
		for rrows.Next() {
			var kind string
			var count, mine int
			if rrows.Scan(&kind, &count, &mine) == nil {
				out[i].Reactions[kind] = count
				if mine == 1 {
					out[i].MyReaction = kind
				}
			}
		}
		rrows.Close()
	}
	s.attachMessageMedia(out)
	return out
}

// w2ConversationList powers the dedicated Messages page: one row per
// peer the caller has exchanged messages with, newest first, with the
// last visible message and the caller's unread count for that thread.
// Only the caller's own threads are ever returned; moderation-hidden
// and deleted bodies never leak into the preview.
func (s *Server) w2ConversationList(w http.ResponseWriter, r *http.Request, user *User) {
	type conversation struct {
		PeerID        int64  `json:"peerId"`
		PeerName      string `json:"peerName"`
		PeerUsername  string `json:"peerUsername"`
		PeerAvatar    string `json:"peerAvatar"`
		PeerStatus    string `json:"peerStatus"`
		PeerOnline    bool   `json:"peerOnline"`
		LastMessageID int64  `json:"lastMessageId"`
		LastFromID    int64  `json:"lastFromId"`
		LastBody      string `json:"lastBody"`
		LastDeleted   bool   `json:"lastDeleted"`
		LastAt        string `json:"lastAt"`
		Unread        int    `json:"unread"`
		// Kind of the last message's attachment (chatmedia.go), so the
		// list can preview "📷 Photo" instead of an empty caption.
		LastAttachmentKind string `json:"lastAttachmentKind,omitempty"`
		LastAttachmentName string `json:"lastAttachmentName,omitempty"`
	}
	rows, err := s.db.Query(`
SELECT peer.id,peer.name,peer.username,peer.avatar_url,peer.status,
 (peer.last_seen<>'' AND peer.last_seen>datetime('now','-5 minutes')),
 m.id,m.from_id,
 CASE WHEN COALESCE(m.deleted_at,'')<>'' THEN '' ELSE m.body END,
 COALESCE(m.deleted_at,'')<>'',m.created_at,
 (SELECT COUNT(*) FROM messages u
   WHERE u.from_id=peer.id AND u.to_id=? AND u.moderation_hidden=0
     AND COALESCE(u.deleted_at,'')=''
     AND u.id>COALESCE((SELECT cr.last_read_message_id FROM work2_conversation_reads cr
       WHERE cr.user_id=? AND cr.peer_id=peer.id),0)
     AND NOT EXISTS(SELECT 1 FROM work2_message_reads rd
       WHERE rd.message_id=u.id AND rd.user_id=?)),
 CASE WHEN COALESCE(m.deleted_at,'')<>'' THEN '' ELSE
   COALESCE((SELECT a.kind FROM message_attachments a WHERE a.message_id=m.id ORDER BY a.id LIMIT 1),'') END,
 CASE WHEN COALESCE(m.deleted_at,'')<>'' THEN '' ELSE
   COALESCE((SELECT a.original_name FROM message_attachments a WHERE a.message_id=m.id ORDER BY a.id LIMIT 1),'') END
FROM messages m
JOIN users peer ON peer.id=CASE WHEN m.from_id=? THEN m.to_id ELSE m.from_id END
WHERE (m.from_id=? OR m.to_id=?) AND m.moderation_hidden=0 AND peer.id<>?
  AND m.id=(SELECT MAX(m2.id) FROM messages m2
    WHERE ((m2.from_id=? AND m2.to_id=peer.id) OR (m2.from_id=peer.id AND m2.to_id=?))
      AND m2.moderation_hidden=0)
ORDER BY m.id DESC LIMIT 100`,
		user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not load conversations")
		return
	}
	defer rows.Close()
	out := []conversation{}
	for rows.Next() {
		var c conversation
		var online, deleted int
		if rows.Scan(&c.PeerID, &c.PeerName, &c.PeerUsername, &c.PeerAvatar, &c.PeerStatus,
			&online, &c.LastMessageID, &c.LastFromID, &c.LastBody, &deleted, &c.LastAt,
			&c.Unread, &c.LastAttachmentKind, &c.LastAttachmentName) != nil {
			continue
		}
		c.PeerOnline = online == 1
		c.LastDeleted = deleted == 1
		out = append(out, c)
	}
	writeJSON(w, 200, out)
}

func (s *Server) w2Conversation(w http.ResponseWriter, r *http.Request, user *User) {
	peer := pathID(r, "userId")
	if peer == user.ID || !s.w2UserExists(peer) {
		fail(w, 404, "user not found")
		return
	}
	rows, err := s.db.Query(w2MessageSelect+`WHERE ((m.from_id=? AND m.to_id=?) OR (m.from_id=? AND m.to_id=?))
		AND m.moderation_hidden=0
		ORDER BY m.id DESC LIMIT 200`, user.ID, user.ID, peer, peer, user.ID)
	if err != nil {
		fail(w, 500, "could not load messages")
		return
	}
	out := s.w2ScanMessages(rows, user.ID)
	// Newest-first query for the cap; present chronologically.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	writeJSON(w, 200, out)
}

// w2MessageParty loads a message only if the caller is sender or recipient.
func (s *Server) w2MessageParty(w http.ResponseWriter, r *http.Request, user *User) (fromID, toID int64, deleted bool, ok bool) {
	var deletedAt string
	err := s.db.QueryRow(`SELECT from_id,to_id,COALESCE(deleted_at,'') FROM messages WHERE id=?`,
		pathID(r, "id")).Scan(&fromID, &toID, &deletedAt)
	if err != nil || (fromID != user.ID && toID != user.ID) {
		fail(w, 404, "message not found")
		return 0, 0, false, false
	}
	return fromID, toID, deletedAt != "", true
}

func (s *Server) w2ReactMessage(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "message_react") {
		return
	}
	if _, _, deleted, ok := s.w2MessageParty(w, r, user); !ok {
		return
	} else if deleted {
		fail(w, 409, "cannot react to a deleted message")
		return
	}
	var in struct {
		Kind string `json:"kind"`
	}
	_ = readJSON(r, &in)
	if !w2ReactionKinds[in.Kind] {
		fail(w, 400, "unsupported reaction")
		return
	}
	id := pathID(r, "id")
	var existing string
	_ = s.db.QueryRow(`SELECT kind FROM work2_message_reactions WHERE message_id=? AND user_id=?`,
		id, user.ID).Scan(&existing)
	if existing == in.Kind { // toggle off
		_, _ = s.db.Exec(`DELETE FROM work2_message_reactions WHERE message_id=? AND user_id=?`, id, user.ID)
		writeJSON(w, 200, map[string]any{"ok": true, "myReaction": ""})
		return
	}
	if _, err := s.db.Exec(`INSERT INTO work2_message_reactions(message_id,user_id,kind) VALUES(?,?,?)
		ON CONFLICT(message_id,user_id) DO UPDATE SET kind=excluded.kind,created_at=datetime('now')`,
		id, user.ID, in.Kind); err != nil {
		fail(w, 500, "could not react")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "myReaction": in.Kind})
}

// 54 edit/delete own message (soft delete; body is wiped).
func (s *Server) w2EditMessage(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "message_edit") {
		return
	}
	fromID, _, deleted, ok := s.w2MessageParty(w, r, user)
	if !ok {
		return
	}
	if fromID != user.ID {
		fail(w, 403, "you can only edit your own messages")
		return
	}
	if deleted {
		fail(w, 409, "this message was deleted")
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	_ = readJSON(r, &in)
	body, valid := w2Text(in.Body, 2000)
	if !valid {
		fail(w, 400, "message must be 1-2,000 characters")
		return
	}
	// Edits get the spam-link filter, same as post edits (features.go),
	// so a clean message cannot be edited into a spam link drop.
	if !s.checkSpamLinks(w, r, user, "message", body) {
		return
	}
	res, err := s.db.Exec(`UPDATE messages SET body=?,edited_at=datetime('now')
		WHERE id=? AND from_id=? AND COALESCE(deleted_at,'')=''`, body, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not edit message")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "this message can no longer be edited")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) w2DeleteMessage(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "message_delete") {
		return
	}
	fromID, _, deleted, ok := s.w2MessageParty(w, r, user)
	if !ok {
		return
	}
	if fromID != user.ID {
		fail(w, 403, "you can only delete your own messages")
		return
	}
	if deleted {
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if _, err := s.db.Exec(`UPDATE messages SET body='',deleted_at=datetime('now')
		WHERE id=? AND from_id=?`, pathID(r, "id"), user.ID); err != nil {
		fail(w, 500, "could not delete message")
		return
	}
	_, _ = s.db.Exec(`DELETE FROM work2_pinned_messages WHERE message_id=?`, pathID(r, "id"))
	_, _ = s.db.Exec(`DELETE FROM work2_message_reactions WHERE message_id=?`, pathID(r, "id"))
	s.purgeMessageAttachments(pathID(r, "id")) // DM media bytes go too (chatmedia.go)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// 55 typing indicator (ephemeral rows, fresh for a few seconds).
func (s *Server) w2SetTyping(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "typing") {
		return
	}
	peer := pathID(r, "userId")
	if peer == user.ID || !s.w2UserExists(peer) {
		fail(w, 404, "user not found")
		return
	}
	var in struct {
		Typing bool `json:"typing"`
	}
	_ = readJSON(r, &in)
	if in.Typing {
		_, _ = s.db.Exec(`INSERT INTO work2_typing(user_id,peer_id,updated_at) VALUES(?,?,datetime('now'))
			ON CONFLICT(user_id,peer_id) DO UPDATE SET updated_at=datetime('now')`, user.ID, peer)
	} else {
		_, _ = s.db.Exec(`DELETE FROM work2_typing WHERE user_id=? AND peer_id=?`, user.ID, peer)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) w2GetTyping(w http.ResponseWriter, r *http.Request, user *User) {
	peer := pathID(r, "userId")
	if peer == user.ID || !s.w2UserExists(peer) {
		fail(w, 404, "user not found")
		return
	}
	var updated string
	_ = s.db.QueryRow(`SELECT updated_at FROM work2_typing WHERE user_id=? AND peer_id=?`,
		peer, user.ID).Scan(&updated)
	typing := false
	if t, err := time.Parse("2006-01-02 15:04:05", updated); err == nil {
		typing = time.Since(t) < w2TypingFresh
	}
	writeJSON(w, 200, map[string]any{"peerId": peer, "typing": typing})
}

// 56 read receipts with privacy toggle. When the reader has receipts off,
// nothing is recorded, so the sender never sees a receipt from them.
func (s *Server) w2ReceiptsOn(userID int64) bool {
	var v int
	if err := s.db.QueryRow(`SELECT read_receipts FROM work2_message_prefs WHERE user_id=?`, userID).Scan(&v); err != nil {
		return true // default on
	}
	return v == 1
}

func (s *Server) w2GetPrefs(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, map[string]bool{"readReceipts": s.w2ReceiptsOn(user.ID)})
}

func (s *Server) w2PutPrefs(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "message_prefs") {
		return
	}
	var in struct {
		ReadReceipts bool `json:"readReceipts"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO work2_message_prefs(user_id,read_receipts) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET read_receipts=excluded.read_receipts`,
		user.ID, boolInt(in.ReadReceipts)); err != nil {
		fail(w, 500, "could not save preferences")
		return
	}
	writeJSON(w, 200, map[string]bool{"readReceipts": in.ReadReceipts})
}

func (s *Server) w2MarkRead(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "message_read") {
		return
	}
	peer := pathID(r, "userId")
	if peer == user.ID || !s.w2UserExists(peer) {
		fail(w, 404, "user not found")
		return
	}
	// The caller's own unread badge always clears, even with read
	// receipts off — this marker is private and never shown to the peer.
	_, _ = s.db.Exec(`INSERT INTO work2_conversation_reads(user_id,peer_id,last_read_message_id,updated_at)
VALUES(?,?,COALESCE((SELECT MAX(id) FROM messages WHERE from_id=? AND to_id=?),0),datetime('now'))
ON CONFLICT(user_id,peer_id) DO UPDATE SET
  last_read_message_id=MAX(last_read_message_id,excluded.last_read_message_id),
  updated_at=datetime('now')`, user.ID, peer, peer, user.ID)
	if !s.w2ReceiptsOn(user.ID) {
		writeJSON(w, 200, map[string]any{"ok": true, "recorded": false})
		return
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO work2_message_reads(message_id,user_id)
		SELECT id,? FROM messages WHERE from_id=? AND to_id=? AND COALESCE(deleted_at,'')=''`,
		user.ID, peer, user.ID)
	if err != nil {
		fail(w, 500, "could not mark read")
		return
	}
	n, _ := res.RowsAffected()
	writeJSON(w, 200, map[string]any{"ok": true, "recorded": true, "marked": n})
}

// 57 pinned messages per conversation (either party may pin/unpin).
func (s *Server) w2PinMessage(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "message_pin") {
		return
	}
	if _, _, deleted, ok := s.w2MessageParty(w, r, user); !ok {
		return
	} else if deleted {
		fail(w, 409, "cannot pin a deleted message")
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO work2_pinned_messages(message_id,pinned_by) VALUES(?,?)`,
		pathID(r, "id"), user.ID); err != nil {
		fail(w, 500, "could not pin message")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true, "pinned": true})
}

func (s *Server) w2UnpinMessage(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "message_pin") {
		return
	}
	if _, _, _, ok := s.w2MessageParty(w, r, user); !ok {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM work2_pinned_messages WHERE message_id=?`, pathID(r, "id"))
	writeJSON(w, 200, map[string]bool{"ok": true, "pinned": false})
}

func (s *Server) w2Pinned(w http.ResponseWriter, r *http.Request, user *User) {
	peer := pathID(r, "userId")
	if peer == user.ID || !s.w2UserExists(peer) {
		fail(w, 404, "user not found")
		return
	}
	rows, err := s.db.Query(w2MessageSelect+`JOIN work2_pinned_messages pm ON pm.message_id=m.id
		WHERE ((m.from_id=? AND m.to_id=?) OR (m.from_id=? AND m.to_id=?))
		AND COALESCE(m.deleted_at,'')='' AND m.moderation_hidden=0 ORDER BY pm.created_at,m.id LIMIT 50`,
		user.ID, user.ID, peer, peer, user.ID)
	if err != nil {
		fail(w, 500, "could not load pinned messages")
		return
	}
	writeJSON(w, 200, s.w2ScanMessages(rows, user.ID))
}

// 58 message search across the caller's own conversations only.
func (s *Server) w2SearchMessages(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 || len(q) > 100 {
		fail(w, 400, "search must be 2-100 characters")
		return
	}
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(q, `\`, `\\`), "%", `\%`), "_", `\_`) + "%"
	type hit struct {
		w2Message
		PeerID   int64  `json:"peerId"`
		PeerName string `json:"peerName"`
	}
	rows, err := s.db.Query(w2MessageSelect+`WHERE (m.from_id=? OR m.to_id=?)
		AND COALESCE(m.deleted_at,'')='' AND m.moderation_hidden=0
		AND (m.body LIKE ? ESCAPE '\' OR EXISTS(SELECT 1 FROM message_attachments a
		  WHERE a.message_id=m.id AND a.original_name LIKE ? ESCAPE '\'))
		ORDER BY m.id DESC LIMIT 50`, user.ID, user.ID, user.ID, like, like)
	if err != nil {
		fail(w, 500, "search failed")
		return
	}
	msgs := s.w2ScanMessages(rows, user.ID)
	out := []hit{}
	for _, m := range msgs {
		h := hit{w2Message: m, PeerID: m.FromID}
		if m.FromID == user.ID {
			h.PeerID = m.ToID
		}
		_ = s.db.QueryRow(`SELECT name FROM users WHERE id=?`, h.PeerID).Scan(&h.PeerName)
		out = append(out, h)
	}
	writeJSON(w, 200, out)
}

// --- 59 quick / canned replies ---

type w2Quick struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

func w2QuickInput(w http.ResponseWriter, r *http.Request) (title, body string, ok bool) {
	var in struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	_ = readJSON(r, &in)
	title, ok1 := w2Text(in.Title, 80)
	body, ok2 := w2Text(in.Body, 2000)
	if !ok1 || !ok2 {
		fail(w, 400, "title (max 80) and body (max 2,000) are required")
		return "", "", false
	}
	return title, body, true
}

func (s *Server) w2ListQuick(w http.ResponseWriter, r *http.Request, user *User) {
	out := []w2Quick{}
	rows, err := s.db.Query(`SELECT id,title,body,created_at,updated_at FROM work2_quick_replies
		WHERE user_id=? ORDER BY id DESC LIMIT 100`, user.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var x w2Quick
			if rows.Scan(&x.ID, &x.Title, &x.Body, &x.CreatedAt, &x.UpdatedAt) == nil {
				out = append(out, x)
			}
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) w2CreateQuick(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "quick_replies") {
		return
	}
	title, body, ok := w2QuickInput(w, r)
	if !ok {
		return
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM work2_quick_replies WHERE user_id=?`, user.ID).Scan(&count)
	if count >= 50 {
		fail(w, 400, "up to 50 quick replies")
		return
	}
	res, err := s.db.Exec(`INSERT INTO work2_quick_replies(user_id,title,body) VALUES(?,?,?)`, user.ID, title, body)
	if err != nil {
		fail(w, 500, "could not save quick reply")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) w2UpdateQuick(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "quick_replies") {
		return
	}
	title, body, ok := w2QuickInput(w, r)
	if !ok {
		return
	}
	res, err := s.db.Exec(`UPDATE work2_quick_replies SET title=?,body=?,updated_at=datetime('now')
		WHERE id=? AND user_id=?`, title, body, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not save quick reply")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "quick reply not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) w2DeleteQuick(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "quick_replies") {
		return
	}
	res, err := s.db.Exec(`DELETE FROM work2_quick_replies WHERE id=? AND user_id=?`, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not delete quick reply")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "quick reply not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- 60 interview scheduling proposals ---

type w2Interview struct {
	ID          int64    `json:"id"`
	ProposerID  int64    `json:"proposerId"`
	Proposer    string   `json:"proposer"`
	RecipientID int64    `json:"recipientId"`
	Recipient   string   `json:"recipient"`
	JobID       int64    `json:"jobId"`
	JobTitle    string   `json:"jobTitle,omitempty"`
	Title       string   `json:"title"`
	Times       []string `json:"times"` // UTC "YYYY-MM-DD HH:MM:SS"
	ChosenTime  string   `json:"chosenTime,omitempty"`
	Status      string   `json:"status"`
	Mine        bool     `json:"mine"`
	CreatedAt   string   `json:"createdAt"`
	UpdatedAt   string   `json:"updatedAt"`
}

func (s *Server) w2ListInterviews(w http.ResponseWriter, r *http.Request, user *User) {
	out := []w2Interview{}
	rows, err := s.db.Query(`SELECT i.id,i.proposer_id,pu.name,i.recipient_id,ru.name,i.job_id,
		COALESCE((SELECT title FROM jobs j WHERE j.id=i.job_id),''),i.title,i.times_json,
		i.chosen_time,i.status,i.created_at,i.updated_at
		FROM work2_interviews i JOIN users pu ON pu.id=i.proposer_id JOIN users ru ON ru.id=i.recipient_id
		WHERE i.proposer_id=? OR i.recipient_id=? ORDER BY i.id DESC LIMIT 100`, user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not load interviews")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var x w2Interview
		var times string
		if rows.Scan(&x.ID, &x.ProposerID, &x.Proposer, &x.RecipientID, &x.Recipient, &x.JobID,
			&x.JobTitle, &x.Title, &times, &x.ChosenTime, &x.Status, &x.CreatedAt, &x.UpdatedAt) != nil {
			continue
		}
		x.Times = []string{}
		_ = json.Unmarshal([]byte(times), &x.Times)
		x.Mine = x.ProposerID == user.ID
		out = append(out, x)
	}
	writeJSON(w, 200, out)
}

func (s *Server) w2CreateInterview(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "interviews") {
		return
	}
	var in struct {
		RecipientID int64    `json:"recipientId"`
		JobID       int64    `json:"jobId"`
		Title       string   `json:"title"`
		Times       []string `json:"times"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	title, ok := w2Text(in.Title, 150)
	if !ok || in.RecipientID == user.ID || !s.w2UserExists(in.RecipientID) {
		fail(w, 400, "a title and another member are required")
		return
	}
	if s.eitherBlocked(user.ID, in.RecipientID) {
		fail(w, 403, "you cannot schedule an interview with this member")
		return
	}
	if len(in.Times) < 1 || len(in.Times) > 5 {
		fail(w, 400, "propose 1-5 times")
		return
	}
	seen := map[string]bool{}
	times := []string{}
	for _, raw := range in.Times {
		normalized, valid := parseEventTime(raw)
		if !valid {
			fail(w, 400, "times must be valid date-times")
			return
		}
		t, _ := time.Parse("2006-01-02 15:04:05", normalized)
		if t.Before(time.Now().UTC().Add(-time.Hour)) || t.After(time.Now().UTC().Add(90*24*time.Hour)) {
			fail(w, 400, "times must be in the future (within 90 days)")
			return
		}
		if !seen[normalized] {
			seen[normalized] = true
			times = append(times, normalized)
		}
	}
	if in.JobID != 0 {
		// Tied to a job: one side owns it, the other has a proposal on it.
		var clientID int64
		if err := s.db.QueryRow(`SELECT client_id FROM jobs WHERE id=?`, in.JobID).Scan(&clientID); err != nil {
			fail(w, 404, "job not found")
			return
		}
		other := in.RecipientID
		if clientID == in.RecipientID {
			other = user.ID
		} else if clientID != user.ID {
			fail(w, 403, "only the job owner or an applicant can schedule an interview for this job")
			return
		}
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM proposals WHERE job_id=? AND freelancer_id=? AND status<>'withdrawn'`,
			in.JobID, other).Scan(&n)
		if n == 0 {
			fail(w, 403, "the other person has no proposal on this job")
			return
		}
	}
	encoded, _ := json.Marshal(times)
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not propose interview")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO work2_interviews(proposer_id,recipient_id,job_id,title,times_json)
		VALUES(?,?,?,?,?)`, user.ID, in.RecipientID, in.JobID, title, string(encoded))
	if err != nil {
		fail(w, 500, "could not propose interview")
		return
	}
	id, _ := res.LastInsertId()
	notifyTx(tx, in.RecipientID, user.ID, "interview", user.Name+" proposed interview times: "+title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not propose interview")
		return
	}
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) w2RespondInterview(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "interviews") {
		return
	}
	var in struct {
		Action     string `json:"action"` // accept | decline
		ChosenTime string `json:"chosenTime"`
	}
	_ = readJSON(r, &in)
	if in.Action != "accept" && in.Action != "decline" {
		fail(w, 400, "action must be accept or decline")
		return
	}
	id := pathID(r, "id")
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not respond")
		return
	}
	defer tx.Rollback()
	var proposerID, recipientID int64
	var title, timesJSON, status string
	if err := tx.QueryRow(`SELECT proposer_id,recipient_id,title,times_json,status
		FROM work2_interviews WHERE id=?`, id).Scan(&proposerID, &recipientID, &title, &timesJSON, &status); err != nil ||
		recipientID != user.ID {
		fail(w, 404, "interview not found")
		return
	}
	if status != "pending" {
		fail(w, 409, "this interview proposal is no longer pending")
		return
	}
	chosen := ""
	to := "declined"
	if in.Action == "accept" {
		normalized, valid := parseEventTime(in.ChosenTime)
		var times []string
		_ = json.Unmarshal([]byte(timesJSON), &times)
		found := false
		for _, t := range times {
			if valid && t == normalized {
				found = true
			}
		}
		if !found {
			fail(w, 400, "choose one of the proposed times")
			return
		}
		chosen, to = normalized, "accepted"
	}
	res, err := tx.Exec(`UPDATE work2_interviews SET status=?,chosen_time=?,updated_at=datetime('now')
		WHERE id=? AND recipient_id=? AND status='pending'`, to, chosen, id, user.ID)
	if err != nil {
		fail(w, 500, "could not respond")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 409, "this interview proposal is no longer pending")
		return
	}
	notifyTx(tx, proposerID, user.ID, "interview", user.Name+" "+to+" the interview: "+title, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not respond")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": to, "chosenTime": chosen})
}

func (s *Server) w2CancelInterview(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.w2Guard(w, r, user, "interviews") {
		return
	}
	res, err := s.db.Exec(`UPDATE work2_interviews SET status='cancelled',updated_at=datetime('now')
		WHERE id=? AND proposer_id=? AND status='pending'`, pathID(r, "id"), user.ID)
	if err != nil {
		fail(w, 500, "could not cancel interview")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "pending interview proposal not found")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "cancelled"})
}
