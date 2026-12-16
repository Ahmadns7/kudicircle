package app

// Autopilot trust slice (items 6, 7, 8, 13):
//
//   - 6.  Dispute evidence + merged dispute timeline for contracts.
//   - 7.  Business verification document submission + admin review.
//   - 8.  WebRTC call signalling over polling (no websocket infra).
//   - 13. Self-hosted client error reporting with fingerprint dedupe.
//
// Wiring: registerAutopilotTrustRoutes is called from Handler() by the
// integrator. Schema creation is lazy and idempotent: every handler
// calls ensureAutopilotTrust(), which runs the DDL exactly once per
// Server (sync.Once kept in a package-level map keyed by *Server, so
// tests that build several servers in one process each get their own
// schema). Nothing here edits app.go or the boot migrations.
//
// Private files (evidence, business documents) live under
// dataDir/private_uploads/{dispute-evidence,business-verification}/
// (0700 dirs, 0600 files, 128-bit random names — the existing
// private_uploads convention from chatmedia.go/freelance.go), are
// never under the public /uploads/ tree, and are served only by the
// authenticated download endpoints below as forced attachments.
// Type is decided by magic bytes (sniffDMFile/scanZipDocument from
// chatmedia.go), never by the client filename or MIME header.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	atMaxUploadBytes   = 10 << 20 // evidence + business documents
	atEvidenceBodyMax  = 2000
	atCallPayloadMax   = 64 << 10
	atCallSignalTTL    = "-1 hour" // SQLite modifier for opportunistic expiry
	atClientErrMsgMax  = 500
	atClientErrStackMx = 8000
)

// --- lazy, idempotent schema init (once per Server) ---

var autopilotTrustOnces sync.Map // *Server -> *sync.Once

func (s *Server) ensureAutopilotTrust() {
	v, _ := autopilotTrustOnces.LoadOrStore(s, &sync.Once{})
	v.(*sync.Once).Do(s.migrateAutopilotTrust)
}

func (s *Server) migrateAutopilotTrust() {
	for _, sub := range []string{"dispute-evidence", "business-verification"} {
		if err := os.MkdirAll(filepath.Join(s.dataDir, "private_uploads", sub), 0o700); err != nil {
			log.Printf("autopilot_trust: mkdir %s: %v", sub, err)
		}
	}
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS dispute_evidence(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  contract_id INTEGER NOT NULL REFERENCES contracts(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK(kind IN ('note','link','file')),
  body TEXT NOT NULL DEFAULT '',
  file_name TEXT NOT NULL DEFAULT '',
  file_path TEXT NOT NULL DEFAULT '',
  mime TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_dispute_evidence_contract ON dispute_evidence(contract_id,id);
CREATE TABLE IF NOT EXISTS business_verifications(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  business_name TEXT NOT NULL,
  reg_number TEXT NOT NULL DEFAULT '',
  doc_type TEXT NOT NULL DEFAULT 'other',
  doc_path TEXT NOT NULL DEFAULT '',
  doc_name TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','rejected')),
  reviewer_id INTEGER NOT NULL DEFAULT 0,
  review_note TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  reviewed_at TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS idx_business_verif_user ON business_verifications(user_id,id);
CREATE INDEX IF NOT EXISTS idx_business_verif_status ON business_verifications(status,id);
CREATE TABLE IF NOT EXISTS call_signals(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  call_id TEXT NOT NULL,
  from_user INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  to_user INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK(kind IN ('offer','answer','ice','end','decline','ring')),
  payload TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  consumed INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS idx_call_signals_inbox ON call_signals(to_user,id);
CREATE INDEX IF NOT EXISTS idx_call_signals_created ON call_signals(created_at);
CREATE TABLE IF NOT EXISTS client_errors(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
  fingerprint TEXT NOT NULL,
  message TEXT NOT NULL,
  stack TEXT NOT NULL DEFAULT '',
  url TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT '',
  app_version TEXT NOT NULL DEFAULT '',
  count INTEGER NOT NULL DEFAULT 1,
  first_seen TEXT NOT NULL DEFAULT (datetime('now')),
  last_seen TEXT NOT NULL DEFAULT (datetime('now')),
  resolved INTEGER NOT NULL DEFAULT 0,
  resolved_by INTEGER NOT NULL DEFAULT 0,
  resolved_at TEXT NOT NULL DEFAULT '');
CREATE UNIQUE INDEX IF NOT EXISTS idx_client_errors_fingerprint ON client_errors(fingerprint);
CREATE INDEX IF NOT EXISTS idx_client_errors_recent ON client_errors(resolved,last_seen);`); err != nil {
		log.Printf("autopilot_trust: schema: %v", err)
	}
	// users.business_verified already exists via migrateReferralPlan
	// (referral_plan.go sets it on paid business-verification approval);
	// addColumn is idempotent, so this also covers a DB where that
	// migration has not run yet.
	s.addColumn("users", "business_verified", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("client_errors", "resolved", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("client_errors", "resolved_by", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("client_errors", "resolved_at", "TEXT NOT NULL DEFAULT ''")
}

func (s *Server) registerAutopilotTrustRoutes(mux *http.ServeMux) {
	// 6. Dispute evidence + timeline.
	mux.HandleFunc("POST /api/contracts/{id}/dispute/evidence", s.requireAuth(s.atAddDisputeEvidence))
	mux.HandleFunc("GET /api/contracts/{id}/dispute/timeline", s.requireAuth(s.atDisputeTimeline))
	mux.HandleFunc("GET /api/contracts/{id}/dispute/evidence/{eid}/download", s.requireAuth(s.atDownloadEvidence))
	// 7. Business verification.
	mux.HandleFunc("POST /api/me/business-verification", s.requireAuth(s.atSubmitBusinessVerification))
	mux.HandleFunc("GET /api/me/business-verification", s.requireAuth(s.atMyBusinessVerification))
	mux.HandleFunc("GET /api/admin/business-verifications", s.requireStaff(staffRoleAdmin, s.atAdminBusinessVerifications))
	mux.HandleFunc("POST /api/admin/business-verifications/{id}/review", s.requireStaff(staffRoleAdmin, s.atReviewBusinessVerification))
	mux.HandleFunc("GET /api/admin/business-verifications/{id}/document", s.requireStaff(staffRoleAdmin, s.atAdminBusinessDocument))
	// 8. WebRTC call signalling (polling).
	mux.HandleFunc("POST /api/calls/signal", s.requireAuth(s.atSendCallSignal))
	mux.HandleFunc("GET /api/calls/signals", s.requireAuth(s.atPollCallSignals))
	mux.HandleFunc("POST /api/calls/{callId}/end", s.requireAuth(s.atEndCall))
	mux.HandleFunc("GET /api/calls/ice-config", s.requireAuth(s.atICEConfig))
	// 13. Client error reporting (POST allows anonymous, rate-limited by IP).
	mux.HandleFunc("POST /api/client-errors", s.atReportClientError)
	mux.HandleFunc("GET /api/admin/client-errors", s.requireStaff(staffRoleAdmin, s.atAdminClientErrors))
	mux.HandleFunc("POST /api/admin/client-errors/{id}/resolve", s.requireStaff(staffRoleAdmin, s.atResolveClientError))
}

// --- shared helpers ---

func atTruncate(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes])
	}
	return s
}

func atCleanText(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	return atTruncate(strings.TrimSpace(s), maxRunes)
}

// atValidateUpload decides an upload's real type from magic bytes via
// the chatmedia sniffer and applies this slice's narrower allowlist:
// PDF/PNG/JPG/WebP always; DOCX (zip entry-scanned) and TXT only when
// allowDocxTxt is set (dispute evidence). The claimed extension must
// agree with the sniffed type. Returns the forced extension, MIME and
// a sanitised display filename, or a user-facing problem.
func atValidateUpload(data []byte, filename string, allowDocxTxt bool) (ext, mimeType, displayName, problem string) {
	if len(data) == 0 {
		return "", "", "", "that file is empty"
	}
	head := data
	if len(head) > 8192 {
		head = head[:8192]
	}
	claimed := strings.ToLower(filepath.Ext(filename))
	if claimed == ".jpeg" {
		claimed = ".jpg"
	}
	allowed := "PDF, PNG, JPG or WebP"
	if allowDocxTxt {
		allowed = "PDF, PNG, JPG, WebP, DOCX or TXT"
	}
	sniffed, ok := sniffDMFile(head)
	if !ok {
		return "", "", "", "that file type can't be uploaded — " + allowed + " only"
	}
	switch {
	case sniffed.kind == "image" && (sniffed.ext == ".jpg" || sniffed.ext == ".png" || sniffed.ext == ".webp"):
		ext, mimeType = sniffed.ext, sniffed.contentType
	case sniffed.ext == ".pdf":
		ext, mimeType = ".pdf", "application/pdf"
	case sniffed.kind == "zip" && allowDocxTxt:
		zipExt, zipCT, zipProblem := scanZipDocument(data, claimed)
		if zipProblem != "" {
			return "", "", "", zipProblem
		}
		if zipExt != ".docx" {
			return "", "", "", "that file type can't be uploaded — " + allowed + " only"
		}
		ext, mimeType = zipExt, zipCT
	case sniffed.contentType == "text/plain" && allowDocxTxt:
		if claimed != ".txt" {
			return "", "", "", "that file's name does not match its contents"
		}
		ext, mimeType = ".txt", "text/plain"
	default:
		return "", "", "", "that file type can't be uploaded — " + allowed + " only"
	}
	if claimed != "" && claimed != ext {
		return "", "", "", "that file's name does not match its contents"
	}
	displayName = sanitizeDMName(filename, ext)
	if displayName == "" {
		return "", "", "", "that filename can't be uploaded — rename the file and try again"
	}
	return ext, mimeType, displayName, ""
}

// atStorePrivateFile writes data under private_uploads/<subdir>/ with
// a random name and returns the path relative to private_uploads/
// (what the *_path columns store; never sent to clients).
func (s *Server) atStorePrivateFile(subdir, ext string, data []byte) (string, error) {
	dir := filepath.Join(s.dataDir, "private_uploads", subdir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	name := hex.EncodeToString(raw) + ext
	full := filepath.Join(dir, name)
	out, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := out.Write(data); err != nil {
		out.Close()
		_ = os.Remove(full)
		return "", err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(full)
		return "", err
	}
	return subdir + "/" + name, nil
}

func (s *Server) atRemovePrivateFile(relPath string) {
	if relPath == "" {
		return
	}
	if full, ok := safeJoin(filepath.Join(s.dataDir, "private_uploads"), relPath); ok {
		_ = os.Remove(full)
	}
}

// atServePrivateDownload serves a private file as a forced attachment
// with nosniff + CSP sandbox, like DM documents. Callers do their own
// authorisation first. Returns false after writing a 404.
func (s *Server) atServePrivateDownload(w http.ResponseWriter, r *http.Request, relPath, displayName string) bool {
	full, ok := safeJoin(filepath.Join(s.dataDir, "private_uploads"), relPath)
	if !ok || relPath == "" {
		fail(w, 404, "file not found")
		return false
	}
	f, err := os.Open(full)
	if err != nil {
		fail(w, 404, "file not found")
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		fail(w, 404, "file not found")
		return false
	}
	if displayName == "" {
		displayName = "download"
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": displayName}))
	http.ServeContent(w, r, displayName, info.ModTime(), f)
	return true
}

// atReadMultipartFile extracts one optional/required file part already
// parsed by ParseMultipartForm. present=false means no such part.
func atReadMultipartFile(r *http.Request, field string, maxBytes int64) (data []byte, filename string, present bool, problem string) {
	file, header, err := r.FormFile(field)
	if err != nil {
		return nil, "", false, ""
	}
	defer file.Close()
	if header.Size <= 0 || header.Size > maxBytes {
		return nil, "", true, fmt.Sprintf("file must be %dMB or smaller", maxBytes>>20)
	}
	data, err = io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, "", true, fmt.Sprintf("file must be %dMB or smaller", maxBytes>>20)
	}
	return data, header.Filename, true, ""
}

// --- 6. dispute evidence + timeline ---

type atContractRef struct {
	ID           int64
	ClientID     int64
	FreelancerID int64
	Status       string
	Title        string
	Resolution   string
	CreatedAt    string
	UpdatedAt    string
}

func (s *Server) atLoadContract(id int64) (atContractRef, error) {
	var c atContractRef
	err := s.db.QueryRow(`SELECT id,client_id,freelancer_id,status,title,resolution,created_at,updated_at
		FROM contracts WHERE id=?`, id).
		Scan(&c.ID, &c.ClientID, &c.FreelancerID, &c.Status, &c.Title, &c.Resolution, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

// atContractAccess reports whether user is a contract party and/or
// staff admin (admin/master, including legacy is_admin accounts).
func (s *Server) atContractAccess(user *User, c atContractRef) (party, admin bool) {
	party = user.ID == c.ClientID || user.ID == c.FreelancerID
	admin = s.hasStaffRole(user, staffRoleAdmin)
	return party, admin
}

type atEvidence struct {
	ID          int64  `json:"id"`
	ContractID  int64  `json:"contractId"`
	UserID      int64  `json:"userId"`
	User        string `json:"user,omitempty"`
	Kind        string `json:"kind"` // note|link|file
	Body        string `json:"body"`
	FileName    string `json:"fileName,omitempty"`
	Mime        string `json:"mime,omitempty"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"downloadUrl,omitempty"`
	CreatedAt   string `json:"createdAt"`
	// filePath is internal only and never serialised.
	filePath string
}

const atEvidenceCols = `e.id,e.contract_id,e.user_id,u.name,e.kind,e.body,e.file_name,e.file_path,e.mime,e.size,e.created_at`

func atScanEvidence(sc interface{ Scan(...any) error }) (atEvidence, error) {
	var e atEvidence
	err := sc.Scan(&e.ID, &e.ContractID, &e.UserID, &e.User, &e.Kind, &e.Body,
		&e.FileName, &e.filePath, &e.Mime, &e.Size, &e.CreatedAt)
	if e.Kind == "file" {
		e.DownloadURL = fmt.Sprintf("/api/contracts/%d/dispute/evidence/%d/download", e.ContractID, e.ID)
	}
	return e, err
}

func atValidHTTPSLink(raw string) bool {
	if raw == "" || len(raw) > 1000 || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// POST /api/contracts/{id}/dispute/evidence
// Parties may add evidence while the contract is disputed; staff
// admins may add at any time. Body is either JSON {kind:note|link,
// body} or multipart with an optional file part (kind=file) plus
// kind/body fields for note/link.
func (s *Server) atAddDisputeEvidence(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("at-evidence:%d", user.ID), 30, time.Minute) {
		fail(w, 429, "too many requests, slow down")
		return
	}
	contractID := pathID(r, "id")
	c, err := s.atLoadContract(contractID)
	if err != nil {
		fail(w, 404, "contract not found")
		return
	}
	party, admin := s.atContractAccess(user, c)
	if !party && !admin {
		fail(w, 403, "only the contract parties or an admin can add dispute evidence")
		return
	}
	if party && !admin && c.Status != "disputed" {
		fail(w, 409, "evidence can be added once the contract is disputed")
		return
	}

	kind, body := "", ""
	var fileData []byte
	var fileName, filePath, fileMime string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, atMaxUploadBytes+(1<<20))
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			fail(w, 400, "evidence file must be 10MB or smaller")
			return
		}
		defer r.MultipartForm.RemoveAll()
		kind = strings.ToLower(strings.TrimSpace(r.FormValue("kind")))
		body = strings.TrimSpace(r.FormValue("body"))
		if body == "" {
			body = strings.TrimSpace(r.FormValue("note"))
		}
		link := strings.TrimSpace(r.FormValue("url"))
		if link == "" {
			link = strings.TrimSpace(r.FormValue("linkUrl"))
		}
		if link != "" {
			if body == "" {
				body = link
				if kind == "" {
					kind = "link"
				}
			} else {
				body = body + "\n" + link
			}
		}
		data, name, present, problem := atReadMultipartFile(r, "file", atMaxUploadBytes)
		if problem != "" {
			fail(w, 400, problem)
			return
		}
		if present {
			ext, mimeType, displayName, vProblem := atValidateUpload(data, name, true)
			if vProblem != "" {
				fail(w, 400, vProblem)
				return
			}
			rel, err := s.atStorePrivateFile("dispute-evidence", ext, data)
			if err != nil {
				fail(w, 500, "upload failed")
				return
			}
			kind, fileData, fileName, filePath, fileMime = "file", data, displayName, rel, mimeType
		}
	} else {
		var in struct {
			Kind string `json:"kind"`
			Body string `json:"body"`
			Note string `json:"note"`
			URL  string `json:"url"`
			Link string `json:"link"`
		}
		if err := readJSON(r, &in); err != nil {
			fail(w, 400, "invalid request")
			return
		}
		kind = strings.ToLower(strings.TrimSpace(in.Kind))
		body = strings.TrimSpace(in.Body)
		if body == "" {
			body = strings.TrimSpace(in.Note)
		}
		if link := strings.TrimSpace(in.URL); link != "" && body == "" {
			body = link
			if kind == "" {
				kind = "link"
			}
		}
		if link := strings.TrimSpace(in.Link); link != "" && body == "" {
			body = link
			if kind == "" {
				kind = "link"
			}
		}
	}

	switch kind {
	case "":
		kind = "note"
		fallthrough
	case "note":
		if body == "" || len(body) > atEvidenceBodyMax {
			fail(w, 400, "evidence note must be 1-2,000 chars")
			return
		}
	case "link":
		if !atValidHTTPSLink(body) {
			fail(w, 400, "evidence link must be a valid https:// URL")
			return
		}
	case "file":
		if filePath == "" {
			fail(w, 400, "attach the evidence file")
			return
		}
		if len(body) > atEvidenceBodyMax {
			s.atRemovePrivateFile(filePath)
			fail(w, 400, "evidence caption must be 2,000 chars or less")
			return
		}
	default:
		s.atRemovePrivateFile(filePath)
		fail(w, 400, "kind must be note, link or file")
		return
	}

	res, err := s.db.Exec(`INSERT INTO dispute_evidence(contract_id,user_id,kind,body,file_name,file_path,mime,size)
		VALUES(?,?,?,?,?,?,?,?)`,
		contractID, user.ID, kind, body, fileName, filePath, fileMime, int64(len(fileData)))
	if err != nil {
		s.atRemovePrivateFile(filePath)
		fail(w, 500, "could not add evidence")
		return
	}
	evidenceID, _ := res.LastInsertId()
	text := user.Name + " added dispute evidence on: " + c.Title
	if party {
		other := c.FreelancerID
		if user.ID == c.FreelancerID {
			other = c.ClientID
		}
		s.notify(other, user.ID, "dispute_statement", text, contractID)
	} else {
		s.notify(c.ClientID, user.ID, "dispute_statement", text, contractID)
		s.notify(c.FreelancerID, user.ID, "dispute_statement", text, contractID)
	}
	ev, err := atScanEvidence(s.db.QueryRow(`SELECT `+atEvidenceCols+`
		FROM dispute_evidence e JOIN users u ON u.id=e.user_id WHERE e.id=?`, evidenceID))
	if err != nil {
		writeJSON(w, 201, map[string]any{"ok": true, "id": evidenceID})
		return
	}
	writeJSON(w, 201, ev)
}

type atTimelineEvent struct {
	Type      string      `json:"type"` // contract_created|delivery|statement|evidence|status
	RefID     int64       `json:"refId,omitempty"`
	ActorID   int64       `json:"actorId,omitempty"`
	Actor     string      `json:"actor,omitempty"`
	Kind      string      `json:"kind,omitempty"` // statement kind, when Type=statement
	Title     string      `json:"title,omitempty"`
	Body      string      `json:"body,omitempty"`
	LinkURL   string      `json:"linkUrl,omitempty"`
	Status    string      `json:"status,omitempty"`
	Evidence  *atEvidence `json:"evidence,omitempty"`
	CreatedAt string      `json:"createdAt"`
	seq       int         // stable tiebreak for same-second events
}

// GET /api/contracts/{id}/dispute/timeline — parties/admin only.
// Merges contract creation, deliveries, statements (incl. dispute /
// resolution), evidence and the current status/resolution, in
// chronological order. Evidence carries metadata only, never paths.
func (s *Server) atDisputeTimeline(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	contractID := pathID(r, "id")
	c, err := s.atLoadContract(contractID)
	if err != nil {
		fail(w, 404, "contract not found")
		return
	}
	if party, admin := s.atContractAccess(user, c); !party && !admin {
		fail(w, 403, "only the contract parties or an admin can view this timeline")
		return
	}
	events := []atTimelineEvent{}
	seq := 0
	next := func() int { seq++; return seq }

	var clientName, freelancerName string
	_ = s.db.QueryRow(`SELECT name FROM users WHERE id=?`, c.ClientID).Scan(&clientName)
	_ = s.db.QueryRow(`SELECT name FROM users WHERE id=?`, c.FreelancerID).Scan(&freelancerName)
	events = append(events, atTimelineEvent{
		Type: "contract_created", RefID: c.ID, ActorID: c.ClientID, Actor: clientName,
		Title: c.Title, CreatedAt: c.CreatedAt, seq: next(),
	})
	if rows, err := s.db.Query(`SELECT id,note,link_url,created_at FROM contract_deliveries
		WHERE contract_id=? ORDER BY id`, contractID); err == nil {
		for rows.Next() {
			var ev atTimelineEvent
			if rows.Scan(&ev.RefID, &ev.Body, &ev.LinkURL, &ev.CreatedAt) == nil {
				ev.Type, ev.ActorID, ev.Actor, ev.seq = "delivery", c.FreelancerID, freelancerName, next()
				events = append(events, ev)
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT st.id,st.user_id,u.name,st.kind,st.body,st.created_at
		FROM contract_statements st JOIN users u ON u.id=st.user_id
		WHERE st.contract_id=? ORDER BY st.id`, contractID); err == nil {
		for rows.Next() {
			var ev atTimelineEvent
			if rows.Scan(&ev.RefID, &ev.ActorID, &ev.Actor, &ev.Kind, &ev.Body, &ev.CreatedAt) == nil {
				ev.Type, ev.seq = "statement", next()
				events = append(events, ev)
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT `+atEvidenceCols+`
		FROM dispute_evidence e JOIN users u ON u.id=e.user_id
		WHERE e.contract_id=? ORDER BY e.id`, contractID); err == nil {
		for rows.Next() {
			if ev, err := atScanEvidence(rows); err == nil {
				evCopy := ev
				events = append(events, atTimelineEvent{
					Type: "evidence", RefID: ev.ID, ActorID: ev.UserID, Actor: ev.User,
					Kind: ev.Kind, Body: ev.Body, Evidence: &evCopy,
					CreatedAt: ev.CreatedAt, seq: next(),
				})
			}
		}
		rows.Close()
	}
	// Current status/resolution as the closing event. A resolution
	// statement (written by adminResolveContract) already appears
	// above; this guarantees the live status is always present even
	// when resolution text was set without a statement.
	events = append(events, atTimelineEvent{
		Type: "status", RefID: c.ID, Status: c.Status, Body: c.Resolution,
		CreatedAt: c.UpdatedAt, seq: next(),
	})
	// SQLite datetime('now') strings sort chronologically.
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].CreatedAt != events[j].CreatedAt {
			return events[i].CreatedAt < events[j].CreatedAt
		}
		return events[i].seq < events[j].seq
	})
	writeJSON(w, 200, map[string]any{
		"contractId": contractID, "status": c.Status,
		"resolution": c.Resolution, "events": events,
	})
}

// GET /api/contracts/{id}/dispute/evidence/{eid}/download
func (s *Server) atDownloadEvidence(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	contractID := pathID(r, "id")
	c, err := s.atLoadContract(contractID)
	if err != nil {
		fail(w, 404, "contract not found")
		return
	}
	if party, admin := s.atContractAccess(user, c); !party && !admin {
		fail(w, 403, "only the contract parties or an admin can download dispute evidence")
		return
	}
	ev, err := atScanEvidence(s.db.QueryRow(`SELECT `+atEvidenceCols+`
		FROM dispute_evidence e JOIN users u ON u.id=e.user_id
		WHERE e.id=? AND e.contract_id=?`, pathID(r, "eid"), contractID))
	if err != nil || ev.Kind != "file" || ev.filePath == "" {
		fail(w, 404, "file not found")
		return
	}
	s.atServePrivateDownload(w, r, ev.filePath, ev.FileName)
}

// --- 7. business verification document review ---

type atBusinessVerification struct {
	ID           int64  `json:"id"`
	UserID       int64  `json:"userId"`
	UserName     string `json:"userName,omitempty"`
	Username     string `json:"username,omitempty"`
	Email        string `json:"email,omitempty"`
	BusinessName string `json:"businessName"`
	RegNumber    string `json:"regNumber"`
	DocType      string `json:"docType"`
	DocName      string `json:"docName,omitempty"`
	HasDoc       bool   `json:"hasDoc"`
	DownloadURL  string `json:"downloadUrl,omitempty"` // admin views only
	Status       string `json:"status"`                // pending|approved|rejected
	ReviewerID   int64  `json:"reviewerId,omitempty"`
	ReviewNote   string `json:"reviewNote,omitempty"`
	CreatedAt    string `json:"createdAt"`
	ReviewedAt   string `json:"reviewedAt,omitempty"`
	docPath      string // internal only, never serialised
}

const atBusinessCols = `bv.id,bv.user_id,u.name,u.username,u.email,bv.business_name,bv.reg_number,
	bv.doc_type,bv.doc_path,bv.doc_name,bv.status,bv.reviewer_id,bv.review_note,bv.created_at,bv.reviewed_at`

func atScanBusiness(sc interface{ Scan(...any) error }, adminView bool) (atBusinessVerification, error) {
	var b atBusinessVerification
	err := sc.Scan(&b.ID, &b.UserID, &b.UserName, &b.Username, &b.Email, &b.BusinessName,
		&b.RegNumber, &b.DocType, &b.docPath, &b.DocName, &b.Status, &b.ReviewerID,
		&b.ReviewNote, &b.CreatedAt, &b.ReviewedAt)
	b.HasDoc = b.docPath != ""
	if adminView && b.HasDoc {
		b.DownloadURL = fmt.Sprintf("/api/admin/business-verifications/%d/document", b.ID)
	}
	return b, err
}

var atBusinessDocTypes = map[string]bool{
	"cac_certificate": true, "business_registration": true,
	"tax_id": true, "utility_bill": true, "other": true,
}

// POST /api/me/business-verification (multipart: businessName,
// regNumber, docType, file). Document is PDF/image only, magic-byte
// checked, stored privately. One pending submission at a time.
func (s *Server) atSubmitBusinessVerification(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("at-bizverify:%d", user.ID), 10, time.Hour) {
		fail(w, 429, "too many verification submissions, please try again later")
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		fail(w, 400, "submit the verification as multipart form data with the document attached")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, atMaxUploadBytes+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		fail(w, 400, "verification document must be 10MB or smaller")
		return
	}
	defer r.MultipartForm.RemoveAll()
	businessName := atCleanText(r.FormValue("businessName"), 120)
	regNumber := atCleanText(r.FormValue("regNumber"), 64)
	docType := strings.ToLower(strings.TrimSpace(r.FormValue("docType")))
	if docType == "" {
		docType = "other"
	}
	if len([]rune(businessName)) < 2 {
		fail(w, 400, "enter your registered business name")
		return
	}
	if !atBusinessDocTypes[docType] {
		fail(w, 400, "docType must be cac_certificate, business_registration, tax_id, utility_bill or other")
		return
	}
	var pending int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM business_verifications
		WHERE user_id=? AND status='pending'`, user.ID).Scan(&pending)
	if pending > 0 {
		fail(w, 409, "you already have a business verification awaiting review")
		return
	}
	data, name, present, problem := atReadMultipartFile(r, "file", atMaxUploadBytes)
	if problem != "" {
		fail(w, 400, problem)
		return
	}
	if !present {
		fail(w, 400, "attach your business document (PDF or image)")
		return
	}
	ext, _, displayName, vProblem := atValidateUpload(data, name, false)
	if vProblem != "" {
		fail(w, 400, vProblem)
		return
	}
	rel, err := s.atStorePrivateFile("business-verification", ext, data)
	if err != nil {
		fail(w, 500, "upload failed")
		return
	}
	res, err := s.db.Exec(`INSERT INTO business_verifications(user_id,business_name,reg_number,doc_type,doc_path,doc_name)
		VALUES(?,?,?,?,?,?)`, user.ID, businessName, regNumber, docType, rel, displayName)
	if err != nil {
		s.atRemovePrivateFile(rel)
		fail(w, 500, "could not submit verification")
		return
	}
	id, _ := res.LastInsertId()
	if rows, err := s.db.Query(`SELECT id FROM users WHERE is_admin=1 AND is_banned=0 LIMIT 20`); err == nil {
		var adminIDs []int64
		for rows.Next() {
			var adminID int64
			if rows.Scan(&adminID) == nil {
				adminIDs = append(adminIDs, adminID)
			}
		}
		rows.Close()
		for _, adminID := range adminIDs {
			s.notify(adminID, user.ID, "business_verification",
				user.Name+" submitted business verification for: "+businessName, id)
		}
	}
	b, err := atScanBusiness(s.db.QueryRow(`SELECT `+atBusinessCols+`
		FROM business_verifications bv JOIN users u ON u.id=bv.user_id WHERE bv.id=?`, id), false)
	if err != nil {
		writeJSON(w, 201, map[string]any{"ok": true, "id": id, "status": "pending"})
		return
	}
	b.Email = "" // own view does not need it echoed back
	writeJSON(w, 201, b)
}

// GET /api/me/business-verification — own latest + history, no paths.
func (s *Server) atMyBusinessVerification(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	var verified int
	_ = s.db.QueryRow(`SELECT COALESCE(business_verified,0) FROM users WHERE id=?`, user.ID).Scan(&verified)
	history := []atBusinessVerification{}
	if rows, err := s.db.Query(`SELECT `+atBusinessCols+`
		FROM business_verifications bv JOIN users u ON u.id=bv.user_id
		WHERE bv.user_id=? ORDER BY bv.id DESC LIMIT 20`, user.ID); err == nil {
		for rows.Next() {
			if b, err := atScanBusiness(rows, false); err == nil {
				b.Email = ""
				history = append(history, b)
			}
		}
		rows.Close()
	}
	var latest any
	if len(history) > 0 {
		latest = history[0]
	}
	writeJSON(w, 200, map[string]any{
		"businessVerified": verified == 1, "latest": latest, "history": history,
	})
}

// GET /api/admin/business-verifications?status=pending|approved|rejected|all
// (default pending, the review queue).
func (s *Server) atAdminBusinessVerifications(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if status == "" {
		status = "pending"
	}
	if status != "pending" && status != "approved" && status != "rejected" && status != "all" {
		fail(w, 400, "status must be pending, approved, rejected or all")
		return
	}
	query := `SELECT ` + atBusinessCols + `
		FROM business_verifications bv JOIN users u ON u.id=bv.user_id `
	args := []any{}
	if status != "all" {
		query += `WHERE bv.status=? `
		args = append(args, status)
	}
	query += `ORDER BY bv.id ASC LIMIT 100`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		fail(w, 500, "could not load verifications")
		return
	}
	defer rows.Close()
	out := []atBusinessVerification{}
	for rows.Next() {
		if b, err := atScanBusiness(rows, true); err == nil {
			out = append(out, b)
		}
	}
	writeJSON(w, 200, map[string]any{"verifications": out})
}

// GET /api/admin/business-verifications/{id}/document — admin only,
// access is audit-logged (sensitive identity/business document).
func (s *Server) atAdminBusinessDocument(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	id := pathID(r, "id")
	b, err := atScanBusiness(s.db.QueryRow(`SELECT `+atBusinessCols+`
		FROM business_verifications bv JOIN users u ON u.id=bv.user_id WHERE bv.id=?`, id), true)
	if err != nil || b.docPath == "" {
		fail(w, 404, "document not found")
		return
	}
	s.recordAdminAudit(user.ID, "business_verification.doc_view", "business_verification", id, b.BusinessName, r)
	s.atServePrivateDownload(w, r, b.docPath, b.DocName)
}

// POST /api/admin/business-verifications/{id}/review
// {decision: approved|rejected, note, password, totpCode}.
// Step-up is enforced with the existing masterStepUp helper (fresh
// TOTP for 2FA accounts, password re-entry otherwise), the decision
// is audit-logged in the same transaction, the user is notified, and
// approval sets users.business_verified=1 (the same flag the paid
// verification flow in referral_plan.go sets). Rejection does not
// clear an existing flag (it may come from an earlier approval).
func (s *Server) atReviewBusinessVerification(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	var in struct {
		Decision      string `json:"decision"`
		Note          string `json:"note"`
		Password      string `json:"password"`
		TotpCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	decision := strings.ToLower(strings.TrimSpace(in.Decision))
	switch decision {
	case "approve":
		decision = "approved"
	case "reject":
		decision = "rejected"
	}
	if decision != "approved" && decision != "rejected" {
		fail(w, 400, "decision must be approved or rejected")
		return
	}
	note := atCleanText(in.Note, 1000)
	b, err := atScanBusiness(s.db.QueryRow(`SELECT `+atBusinessCols+`
		FROM business_verifications bv JOIN users u ON u.id=bv.user_id WHERE bv.id=?`, id), true)
	if err != nil {
		fail(w, 404, "verification not found")
		return
	}
	if b.Status != "pending" {
		fail(w, 409, "this verification has already been reviewed")
		return
	}
	if !s.masterStepUp(w, r, user, "admin.business_verification.review", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not review verification")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE business_verifications
		SET status=?,reviewer_id=?,review_note=?,reviewed_at=datetime('now')
		WHERE id=? AND status='pending'`, decision, user.ID, note, id)
	if err != nil {
		fail(w, 500, "could not review verification")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		fail(w, 409, "this verification has already been reviewed")
		return
	}
	if decision == "approved" {
		if _, err := tx.Exec(`UPDATE users SET business_verified=1 WHERE id=?`, b.UserID); err != nil {
			fail(w, 500, "could not review verification")
			return
		}
	}
	recordAdminAuditTx(tx, user.ID, "business_verification.review", "business_verification", id,
		decision+": "+b.BusinessName)
	text := "Your business verification was approved — " + b.BusinessName + " is now verified."
	if decision == "rejected" {
		text = "Your business verification for " + b.BusinessName + " was not approved."
		if note != "" {
			text += " " + note
		}
	}
	notifyTx(tx, b.UserID, user.ID, "verified", text, id)
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not review verification")
		return
	}
	updated, err := atScanBusiness(s.db.QueryRow(`SELECT `+atBusinessCols+`
		FROM business_verifications bv JOIN users u ON u.id=bv.user_id WHERE bv.id=?`, id), true)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": true, "id": id, "status": decision})
		return
	}
	writeJSON(w, 200, updated)
}

// --- 8. WebRTC call signalling (polling) ---

var atCallKinds = map[string]bool{
	"offer": true, "answer": true, "ice": true,
	"end": true, "decline": true, "ring": true, "busy": true,
}

func atValidCallID(callID string) bool {
	if len(callID) < 8 || len(callID) > 64 {
		return false
	}
	for _, c := range callID {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (s *Server) atExpireCallSignals() {
	_, _ = s.db.Exec(`DELETE FROM call_signals WHERE created_at < datetime('now','` + atCallSignalTTL + `')`)
}

// atInsertCallSignal validates and stores one signal. Recipient rule
// mirrors DMs (canMessage): accepted friends, an existing thread, or
// contract parties; blocks and message-policy "none" always win. The
// failure message does not distinguish blocked/policy/non-friend.
func (s *Server) atInsertCallSignal(user *User, callID string, toUserID int64, kind, payload string) (int64, int, string) {
	if !atValidCallID(callID) {
		return 0, 400, "callId must be 8-64 chars of letters, digits, - or _"
	}
	if !atCallKinds[kind] {
		return 0, 400, "kind must be offer, answer, ice, end, decline, ring or busy"
	}
	if len(payload) > atCallPayloadMax {
		return 0, 400, "signal payload must be 64KB or smaller"
	}
	if toUserID == user.ID {
		return 0, 400, "you cannot call yourself"
	}
	var banned int
	var deactivated string
	if err := s.db.QueryRow(`SELECT is_banned,deactivated_at FROM users WHERE id=?`, toUserID).
		Scan(&banned, &deactivated); err != nil {
		return 0, 404, "user not found"
	}
	if banned == 1 || deactivated != "" || s.eitherBlocked(user.ID, toUserID) {
		return 0, 403, "you cannot call this user"
	}
	if ok, _ := s.canMessage(user.ID, toUserID); !ok {
		return 0, 403, "you can only call friends — send a friend request first"
	}
	s.atExpireCallSignals()
	res, err := s.db.Exec(`INSERT INTO call_signals(call_id,from_user,to_user,kind,payload)
		VALUES(?,?,?,?,?)`, callID, user.ID, toUserID, kind, payload)
	if err != nil {
		return 0, 500, "could not send signal"
	}
	id, _ := res.LastInsertId()
	return id, 201, ""
}

type atCallSignalInput struct {
	CallID      string          `json:"callId"`
	ToUserID    int64           `json:"toUserId"`
	ToUser      int64           `json:"toUser"`
	RecipientID int64           `json:"recipientId"`
	Kind        string          `json:"kind"`
	Type        string          `json:"type"`  // alias of kind (frontend)
	Media       string          `json:"media"` // audio|video, carried to receiver
	Payload     json.RawMessage `json:"payload"`
	Data        json.RawMessage `json:"data"` // alias of payload (frontend)
}

// payloadString returns the effective payload, wrapping media so the
// receiver learns audio vs video without a schema change.
func (in *atCallSignalInput) payloadString() string {
	raw := in.Payload
	if len(raw) == 0 {
		raw = in.Data
	}
	if in.Media != "audio" && in.Media != "video" {
		return string(raw)
	}
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	wrapped, err := json.Marshal(map[string]any{"__kcMedia": in.Media, "data": raw})
	if err != nil {
		return string(raw)
	}
	return string(wrapped)
}

func (in *atCallSignalInput) kind() string {
	if k := strings.ToLower(strings.TrimSpace(in.Kind)); k != "" {
		return k
	}
	return strings.ToLower(strings.TrimSpace(in.Type))
}

func (in *atCallSignalInput) recipient() int64 {
	if in.ToUserID != 0 {
		return in.ToUserID
	}
	if in.ToUser != 0 {
		return in.ToUser
	}
	return in.RecipientID
}

// POST /api/calls/signal {callId,toUserId,kind,payload}
func (s *Server) atSendCallSignal(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("at-call:%d", user.ID), 300, time.Minute) {
		fail(w, 429, "too many requests, slow down")
		return
	}
	var in atCallSignalInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	kind := in.kind()
	id, status, problem := s.atInsertCallSignal(user, strings.TrimSpace(in.CallID),
		in.recipient(), kind, in.payloadString())
	if problem != "" {
		fail(w, status, problem)
		return
	}
	writeJSON(w, 201, map[string]any{"ok": true, "id": id, "callId": strings.TrimSpace(in.CallID), "kind": kind})
}

// POST /api/calls/{callId}/end {toUserId} — convenience end signal.
func (s *Server) atEndCall(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("at-call:%d", user.ID), 300, time.Minute) {
		fail(w, 429, "too many requests, slow down")
		return
	}
	var in atCallSignalInput
	_ = readJSON(r, &in)
	callID := r.PathValue("callId")
	id, status, problem := s.atInsertCallSignal(user, callID, in.recipient(), "end", in.payloadString())
	if problem != "" {
		fail(w, status, problem)
		return
	}
	writeJSON(w, 201, map[string]any{"ok": true, "id": id, "callId": callID, "kind": "end"})
}

type atCallSignal struct {
	ID         int64           `json:"id"`
	CallID     string          `json:"callId"`
	FromUserID int64           `json:"fromUserId"`
	FromName   string          `json:"fromName"`
	FromAvatar string          `json:"fromAvatarUrl"`
	Kind       string          `json:"kind"`
	Media      string          `json:"media,omitempty"`
	Payload    json.RawMessage `json:"payload"`
	CreatedAt  string          `json:"createdAt"`
}

// GET /api/calls/signals?since=<id>&limit=<n>&ack=1
// Own inbox only, oldest first; clients advance `since` to nextSince.
// ack=1 additionally marks the returned rows consumed (the cursor is
// the primary mechanism, so consumed is opt-in bookkeeping).
func (s *Server) atPollCallSignals(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	s.atExpireCallSignals()
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	if since < 0 {
		since = 0
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT cs.id,cs.call_id,cs.from_user,u.name,u.avatar_url,cs.kind,cs.payload,cs.created_at
		FROM call_signals cs JOIN users u ON u.id=cs.from_user
		WHERE cs.to_user=? AND cs.id>? ORDER BY cs.id ASC LIMIT ?`, user.ID, since, limit)
	if err != nil {
		fail(w, 500, "could not load signals")
		return
	}
	signals := []atCallSignal{}
	for rows.Next() {
		var sig atCallSignal
		var payload string
		if rows.Scan(&sig.ID, &sig.CallID, &sig.FromUserID, &sig.FromName,
			&sig.FromAvatar, &sig.Kind, &payload, &sig.CreatedAt) == nil {
			if payload != "" && json.Valid([]byte(payload)) {
				sig.Payload = json.RawMessage(payload)
				var wrapped struct {
					Media string          `json:"__kcMedia"`
					Data  json.RawMessage `json:"data"`
				}
				if json.Unmarshal([]byte(payload), &wrapped) == nil && wrapped.Media != "" {
					sig.Media = wrapped.Media
					sig.Payload = wrapped.Data
				}
			}
			signals = append(signals, sig)
		}
	}
	rows.Close()
	nextSince := since
	if len(signals) > 0 {
		nextSince = signals[len(signals)-1].ID
	}
	if r.URL.Query().Get("ack") == "1" && len(signals) > 0 {
		ids := make([]any, len(signals))
		for i, sig := range signals {
			ids[i] = sig.ID
		}
		placeholders := strings.Repeat("?,", len(ids)-1) + "?"
		_, _ = s.db.Exec(`UPDATE call_signals SET consumed=1 WHERE to_user=? AND id IN (`+placeholders+`)`,
			append([]any{user.ID}, ids...)...)
	}
	writeJSON(w, 200, map[string]any{"signals": signals, "nextSince": nextSince})
}

// GET /api/calls/ice-config — public STUN always; Metered Open Relay
// TURN when METERED_TURN_APP/METERED_TURN_API_KEY are set (fetched
// server-side, see turn_metered.go); static TURN when TURN_URL
// (comma-separated allowed) is set, with TURN_USERNAME/
// TURN_CREDENTIAL passed through when present. Nothing is hardcoded
// and credentials are only returned to signed-in users.
func (s *Server) atICEConfig(w http.ResponseWriter, r *http.Request, user *User) {
	servers := []map[string]any{
		{"urls": []string{"stun:stun.l.google.com:19302", "stun:stun1.l.google.com:19302"}},
	}
	servers = append(servers, meteredTurnServers()...)
	if turnURL := strings.TrimSpace(os.Getenv("TURN_URL")); turnURL != "" {
		urls := []string{}
		for _, u := range strings.Split(turnURL, ",") {
			if u = strings.TrimSpace(u); u != "" {
				urls = append(urls, u)
			}
		}
		if len(urls) > 0 {
			turn := map[string]any{"urls": urls}
			if username := os.Getenv("TURN_USERNAME"); username != "" {
				turn["username"] = username
			}
			if credential := os.Getenv("TURN_CREDENTIAL"); credential != "" {
				turn["credential"] = credential
			}
			servers = append(servers, turn)
		}
	}
	writeJSON(w, 200, map[string]any{"iceServers": servers})
}

// --- 13. self-hosted client error reporting ---

// atStripURLQuery keeps scheme/host/path (or a local path) and drops
// query strings and fragments, which routinely carry tokens.
func atStripURLQuery(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil {
		if u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") {
			u.RawQuery, u.Fragment, u.User = "", "", nil
			return atTruncate(u.String(), 500)
		}
		if strings.HasPrefix(raw, "/") {
			return atTruncate(u.Path, 500)
		}
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	return atTruncate(raw, 500)
}

func atClientErrorFingerprint(message, stack string) string {
	firstLine := ""
	for _, line := range strings.Split(stack, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			firstLine = line
			break
		}
	}
	sum := sha256.Sum256([]byte(message + "\n" + firstLine))
	return hex.EncodeToString(sum[:])
}

// POST /api/client-errors {message,stack,url,appVersion}
// Auth is optional (landing-page errors matter): a valid session is
// attached when present, anonymous reports are accepted under a
// strict per-IP rate limit. Identical fingerprints dedupe into one
// row with an incremented count; a repeat after resolution reopens it.
func (s *Server) atReportClientError(w http.ResponseWriter, r *http.Request) {
	s.ensureAutopilotTrust()
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth("at-clienterr-ip:"+s.clientIP(r), 30, time.Minute) {
		fail(w, 429, "too many requests, slow down")
		return
	}
	var in struct {
		Message    string `json:"message"`
		Stack      string `json:"stack"`
		URL        string `json:"url"`
		UserAgent  string `json:"userAgent"`
		AppVersion string `json:"appVersion"`
		Version    string `json:"version"`
		Kind       string `json:"kind"`
		Path       string `json:"path"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	message := atCleanText(in.Message, atClientErrMsgMax)
	if message == "" {
		fail(w, 400, "message is required")
		return
	}
	stack := atTruncate(strings.ReplaceAll(in.Stack, "\x00", ""), atClientErrStackMx)
	appVersion := atCleanText(in.AppVersion, 64)
	if appVersion == "" {
		appVersion = atCleanText(in.Version, 64)
	}
	userAgent := atCleanText(in.UserAgent, 300)
	if userAgent == "" {
		userAgent = atCleanText(r.UserAgent(), 300)
	}
	var userID any // NULL for anonymous reports
	if user, err := s.currentUser(r); err == nil && !user.IsBanned {
		userID = user.ID
	}
	fingerprint := atClientErrorFingerprint(message, stack)
	_, err := s.db.Exec(`INSERT INTO client_errors(user_id,fingerprint,message,stack,url,user_agent,app_version)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(fingerprint) DO UPDATE SET
		  count=client_errors.count+1,
		  last_seen=datetime('now'),
		  resolved=0,resolved_by=0,resolved_at='',
		  message=excluded.message,stack=excluded.stack,url=excluded.url,
		  user_agent=excluded.user_agent,app_version=excluded.app_version,
		  user_id=COALESCE(excluded.user_id,client_errors.user_id)`,
		userID, fingerprint, message, stack, atStripURLQuery(firstNonEmpty(in.URL, in.Path)), userAgent, appVersion)
	if err != nil {
		fail(w, 500, "could not record error")
		return
	}
	var id, count int64
	_ = s.db.QueryRow(`SELECT id,count FROM client_errors WHERE fingerprint=?`, fingerprint).Scan(&id, &count)
	writeJSON(w, 201, map[string]any{"ok": true, "id": id, "count": count, "fingerprint": fingerprint})
}

type atClientError struct {
	ID          int64  `json:"id"`
	UserID      int64  `json:"userId,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Message     string `json:"message"`
	Stack       string `json:"stack"`
	URL         string `json:"url"`
	UserAgent   string `json:"userAgent"`
	AppVersion  string `json:"appVersion"`
	Count       int64  `json:"count"`
	FirstSeen   string `json:"firstSeen"`
	LastSeen    string `json:"lastSeen"`
	Resolved    bool   `json:"resolved"`
	ResolvedBy  int64  `json:"resolvedBy,omitempty"`
	ResolvedAt  string `json:"resolvedAt,omitempty"`
}

// GET /api/admin/client-errors?resolved=0|1|all (default unresolved).
func (s *Server) atAdminClientErrors(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	resolved := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("resolved")))
	if resolved == "" {
		resolved = "0"
	}
	if resolved != "0" && resolved != "1" && resolved != "all" {
		fail(w, 400, "resolved must be 0, 1 or all")
		return
	}
	query := `SELECT id,COALESCE(user_id,0),fingerprint,message,stack,url,user_agent,app_version,
		count,first_seen,last_seen,resolved,resolved_by,resolved_at FROM client_errors `
	args := []any{}
	if resolved != "all" {
		query += `WHERE resolved=? `
		args = append(args, resolved)
	}
	query += `ORDER BY last_seen DESC,count DESC,id DESC LIMIT 100`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		fail(w, 500, "could not load client errors")
		return
	}
	defer rows.Close()
	out := []atClientError{}
	for rows.Next() {
		var e atClientError
		var isResolved int
		if rows.Scan(&e.ID, &e.UserID, &e.Fingerprint, &e.Message, &e.Stack, &e.URL,
			&e.UserAgent, &e.AppVersion, &e.Count, &e.FirstSeen, &e.LastSeen,
			&isResolved, &e.ResolvedBy, &e.ResolvedAt) == nil {
			e.Resolved = isResolved == 1
			out = append(out, e)
		}
	}
	writeJSON(w, 200, map[string]any{"errors": out})
}

// POST /api/admin/client-errors/{id}/resolve
func (s *Server) atResolveClientError(w http.ResponseWriter, r *http.Request, user *User) {
	s.ensureAutopilotTrust()
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	id := pathID(r, "id")
	res, err := s.db.Exec(`UPDATE client_errors
		SET resolved=1,resolved_by=?,resolved_at=datetime('now') WHERE id=?`, user.ID, id)
	if err != nil {
		fail(w, 500, "could not resolve error")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		fail(w, 404, "error not found")
		return
	}
	s.recordAdminAudit(user.ID, "client_error.resolve", "client_error", id, "", r)
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "resolved": true})
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
