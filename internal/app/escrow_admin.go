package app

// Admin escrow dashboard (Paystack escrow payments).
//
//	GET  /api/admin/escrow/summary              held/released/refunded/
//	                                            disputed/frozen totals+counts
//	GET  /api/admin/escrow?status=&q=           searchable contract list
//	                                            (status: held|disputed|frozen|
//	                                            released|refunded|all or a raw
//	                                            contract status)
//	GET  /api/admin/escrow/{contractId}         detail: parties, timeline,
//	                                            ledger txns + entries
//	POST /api/admin/escrow/{contractId}/release step-up + idempotent
//	POST /api/admin/escrow/{contractId}/refund  step-up + idempotent
//	POST /api/admin/escrow/{contractId}/freeze  step-up + idempotent
//	POST /api/admin/escrow/{contractId}/unfreeze step-up + idempotent
//
// State machine (contracts.status + the escrow_frozen overlay added
// here; the underlying statuses are freelance.go's):
//
//	held     = pending_acceptance | in_progress | delivered
//	disputed = disputed            (the dispute queue is status=disputed)
//	settled  = completed | resolved | cancelled
//
//	release: held -> completed, disputed -> resolved (dispute decision).
//	         Blocked while frozen; settled -> 409, nothing posts twice.
//	refund:  held -> cancelled, disputed -> resolved. Allowed while
//	         frozen (returning money to the client is the safe
//	         direction; freeze exists to stop payout to the freelancer).
//	freeze:  held|disputed, not already frozen -> escrow_frozen=1.
//	unfreeze: frozen -> escrow_frozen=0, after which release works again.
//
// Money movement reuses releaseEscrow/refundEscrow (freelance.go) inside
// runMoney (money.go): one BEGIN IMMEDIATE tx, conditional status
// transition, idempotency-key replay, double-entry ledger via
// postLedger. An admin who is a party to the contract cannot act on it
// (same rule as adminResolveContract). Every action writes an
// admin_audit_log row inside the same tx (escrow.release/refund/freeze/
// unfreeze, target_type='contract').
//
// Ledger references: txnref.go adds ledger_transactions.reference
// (KC-TXN-...). This file checks for the column at runtime and falls
// back to "#<tx id>" if it is absent, so it works whether or not that
// migration has landed in a given deployment.

import (
	"database/sql"
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// --- migration (additive only) ---

func (s *Server) migrateEscrowAdmin() error {
	s.addColumn("contracts", "escrow_frozen", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("contracts", "escrow_frozen_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("contracts", "escrow_frozen_by", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("contracts", "escrow_freeze_reason", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE INDEX IF NOT EXISTS idx_contracts_escrow_frozen
  ON contracts(escrow_frozen,status,updated_at);`)
	return err
}

func (s *Server) registerEscrowAdminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/escrow/summary", s.requireAdmin(s.adminEscrowSummary))
	mux.HandleFunc("GET /api/admin/escrow/export", s.requireAdmin(s.adminEscrowExport))
	mux.HandleFunc("GET /api/admin/escrow", s.requireAdmin(s.adminEscrowList))
	mux.HandleFunc("GET /api/admin/escrow/{contractId}", s.requireAdmin(s.adminEscrowDetail))
	mux.HandleFunc("POST /api/admin/escrow/{contractId}/release", s.requireAdmin(s.adminEscrowAction("release")))
	mux.HandleFunc("POST /api/admin/escrow/{contractId}/refund", s.requireAdmin(s.adminEscrowAction("refund")))
	mux.HandleFunc("POST /api/admin/escrow/{contractId}/freeze", s.requireAdmin(s.adminEscrowAction("freeze")))
	mux.HandleFunc("POST /api/admin/escrow/{contractId}/unfreeze", s.requireAdmin(s.adminEscrowAction("unfreeze")))
	mux.HandleFunc("POST /api/admin/escrow/{contractId}/split", s.requireAdmin(s.adminEscrowAction("split")))
}

// requireAdmin is the site-admin gate for these routes: requireAuth plus
// users.is_admin. Group roles (groups.go s2_group_roles) never satisfy
// it — a group admin/moderator/owner gets 403 here like any non-admin.
func (s *Server) requireAdmin(next handlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request, user *User) {
		if !user.IsAdmin {
			fail(w, 403, "admins only")
			return
		}
		next(w, r, user)
	})
}

// --- shared shapes / helpers ---

const escrowHeldStatuses = `'pending_acceptance','in_progress','delivered'`

func escrowIsHeld(status string) bool {
	switch status {
	case "pending_acceptance", "in_progress", "delivered":
		return true
	}
	return false
}

func escrowIsSettled(status string) bool {
	switch status {
	case "completed", "resolved", "cancelled":
		return true
	}
	return false
}

// escrowRefExpr is the SQL expression (over ledger_transactions alias t)
// for a transaction's display reference: the KC-TXN-... reference when
// the column exists and is filled, otherwise "#<id>".
func (s *Server) escrowRefExpr() string {
	rows, err := s.db.Query(`PRAGMA table_info(ledger_transactions)`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var dflt sql.NullString
			if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name == "reference" {
				return `COALESCE(NULLIF(t.reference,''),'#'||t.id)`
			}
		}
	}
	return `'#'||t.id`
}

func (s *Server) escrowHasReferenceColumn() bool {
	return strings.Contains(s.escrowRefExpr(), "t.reference")
}

type escrowParty struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Email    string `json:"email"`
}

type escrowRow struct {
	ContractID      int64       `json:"contractId"`
	Title           string      `json:"title"`
	SourceType      string      `json:"sourceType"`
	Kind            string      `json:"kind"`
	Status          string      `json:"status"`
	EscrowState     string      `json:"escrowState"` // held|disputed|frozen|released|refunded|resolved
	Frozen          bool        `json:"frozen"`
	FrozenAt        string      `json:"frozenAt,omitempty"`
	FreezeReason    string      `json:"freezeReason,omitempty"`
	Client          escrowParty `json:"client"`
	Freelancer      escrowParty `json:"freelancer"`
	AmountKobo      int64       `json:"amountKobo"`
	ReleasedKobo    int64       `json:"releasedKobo"`
	RefundedKobo    int64       `json:"refundedKobo"`
	RemainingKobo   int64       `json:"remainingKobo"`
	CommissionBps   int64       `json:"commissionBps"`
	Reference       string      `json:"reference"`       // funding tx reference (or latest)
	LatestReference string      `json:"latestReference"` // most recent ledger tx
	Resolution      string      `json:"resolution,omitempty"`
	DeliveredAt     string      `json:"deliveredAt,omitempty"`
	CreatedAt       string      `json:"createdAt"`
	UpdatedAt       string      `json:"updatedAt"`
	CanRelease      bool        `json:"canRelease"`
	CanRefund       bool        `json:"canRefund"`
	CanFreeze       bool        `json:"canFreeze"`
	CanUnfreeze     bool        `json:"canUnfreeze"`
	CanSplit        bool        `json:"canSplit"`
	SelfParty       bool        `json:"selfParty"`
}

// escrowSelect builds the row query; refExpr is escrowRefExpr().
func escrowSelect(refExpr string) string {
	return `
SELECT c.id,c.title,c.source_type,COALESCE(c.kind,'fixed'),c.status,
 COALESCE(c.escrow_frozen,0),COALESCE(c.escrow_frozen_at,''),COALESCE(c.escrow_freeze_reason,''),
 c.client_id,cu.name,COALESCE(cu.username,''),cu.email,
 c.freelancer_id,fu.name,COALESCE(fu.username,''),fu.email,
 c.amount_kobo,COALESCE(c.released_kobo,0),COALESCE(c.refunded_kobo,0),
 c.commission_bps,c.resolution,c.delivered_at,c.created_at,c.updated_at,
 COALESCE((SELECT ` + refExpr + ` FROM ledger_transactions t
   WHERE t.contract_id=c.id AND t.kind='escrow_fund' ORDER BY t.id LIMIT 1),''),
 COALESCE((SELECT ` + refExpr + ` FROM ledger_transactions t
   WHERE t.contract_id=c.id ORDER BY t.id DESC LIMIT 1),'')
FROM contracts c
JOIN users cu ON cu.id=c.client_id
JOIN users fu ON fu.id=c.freelancer_id `
}

func scanEscrowRow(sc interface{ Scan(...any) error }, viewerID int64) (escrowRow, error) {
	var e escrowRow
	var frozen int
	err := sc.Scan(&e.ContractID, &e.Title, &e.SourceType, &e.Kind, &e.Status,
		&frozen, &e.FrozenAt, &e.FreezeReason,
		&e.Client.ID, &e.Client.Name, &e.Client.Username, &e.Client.Email,
		&e.Freelancer.ID, &e.Freelancer.Name, &e.Freelancer.Username, &e.Freelancer.Email,
		&e.AmountKobo, &e.ReleasedKobo, &e.RefundedKobo,
		&e.CommissionBps, &e.Resolution, &e.DeliveredAt, &e.CreatedAt, &e.UpdatedAt,
		&e.Reference, &e.LatestReference)
	if err != nil {
		return e, err
	}
	e.Frozen = frozen == 1
	e.RemainingKobo = e.AmountKobo - e.ReleasedKobo - e.RefundedKobo
	if e.RemainingKobo < 0 {
		e.RemainingKobo = 0
	}
	if e.Reference == "" {
		e.Reference = e.LatestReference
	}
	e.SelfParty = viewerID == e.Client.ID || viewerID == e.Freelancer.ID
	open := escrowIsHeld(e.Status) || e.Status == "disputed"
	switch {
	case open && e.Frozen:
		e.EscrowState = "frozen"
	case escrowIsHeld(e.Status):
		e.EscrowState = "held"
	case e.Status == "disputed":
		e.EscrowState = "disputed"
	case e.Status == "completed":
		e.EscrowState = "released"
	case e.Status == "cancelled":
		e.EscrowState = "refunded"
	default:
		e.EscrowState = e.Status // resolved
	}
	e.CanRelease = open && !e.Frozen && e.RemainingKobo > 0 && !e.SelfParty
	e.CanRefund = open && e.RemainingKobo > 0 && !e.SelfParty
	e.CanFreeze = open && !e.Frozen && !e.SelfParty
	e.CanUnfreeze = open && e.Frozen && !e.SelfParty
	e.CanSplit = open && !e.Frozen && e.RemainingKobo > 1 && !e.SelfParty
	return e, nil
}

// --- summary ---

func (s *Server) adminEscrowSummary(w http.ResponseWriter, r *http.Request, user *User) {
	bucket := func(where, amountExpr string) map[string]any {
		var count int64
		var total int64
		_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(`+amountExpr+`),0)
			FROM contracts c WHERE `+where).Scan(&count, &total)
		return map[string]any{"count": count, "amountKobo": total}
	}
	remaining := `MAX(c.amount_kobo-COALESCE(c.released_kobo,0)-COALESCE(c.refunded_kobo,0),0)`
	byStatus := map[string]int64{}
	if rows, err := s.db.Query(`SELECT status,COUNT(*) FROM contracts GROUP BY status`); err == nil {
		for rows.Next() {
			var st string
			var n int64
			if rows.Scan(&st, &n) == nil {
				byStatus[st] = n
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{
		"testMode": false,
		// Still in escrow, awaiting delivery/review.
		"held": bucket(`c.status IN (`+escrowHeldStatuses+`)`, remaining),
		// In escrow but contested — the dispute queue.
		"disputed": bucket(`c.status='disputed'`, remaining),
		// Admin-frozen subset of held+disputed (release blocked).
		"frozen": bucket(`COALESCE(c.escrow_frozen,0)=1 AND c.status IN (`+escrowHeldStatuses+`,'disputed')`, remaining),
		// Paid out to freelancers (gross, before commission), all time.
		"released": bucket(`COALESCE(c.released_kobo,0)>0`, `c.released_kobo`),
		// Returned to clients, all time.
		"refunded": bucket(`COALESCE(c.refunded_kobo,0)>0`, `c.refunded_kobo`),
		// Ledger escrow account balance (also holds contest prizes, so it
		// can exceed held+disputed contract remaining).
		"escrowAccountKobo": s.balance(acctEscrow),
		"platformKobo":      s.balance(acctPlatform),
		"byStatus":          byStatus,
	})
}

// --- list ---

// escrowListWhere builds the WHERE clause shared by list + export.
// Search text is LIKE-escaped so %/_ in a query match literally.
func (s *Server) escrowListWhere(status, search string) (string, []any, bool) {
	var where []string
	var args []any
	switch status {
	case "", "all":
	case "held":
		where = append(where, `c.status IN (`+escrowHeldStatuses+`)`)
	case "disputed":
		where = append(where, `c.status='disputed'`)
	case "frozen":
		where = append(where, `COALESCE(c.escrow_frozen,0)=1 AND c.status IN (`+escrowHeldStatuses+`,'disputed')`)
	case "released":
		where = append(where, `(c.status='completed' OR (c.status='resolved' AND COALESCE(c.released_kobo,0)>0))`)
	case "refunded":
		where = append(where, `(c.status='cancelled' OR (c.status='resolved' AND COALESCE(c.released_kobo,0)=0 AND COALESCE(c.refunded_kobo,0)>0))`)
	case "pending_acceptance", "in_progress", "delivered", "completed", "resolved", "cancelled":
		where = append(where, `c.status=?`)
		args = append(args, status)
	default:
		return "", nil, false
	}
	if search != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(search))
		like := "%" + esc + "%"
		clauses := []string{
			`lower(c.title) LIKE ? ESCAPE '\'`, `lower(cu.name) LIKE ? ESCAPE '\'`, `lower(fu.name) LIKE ? ESCAPE '\'`,
			`lower(COALESCE(cu.username,'')) LIKE ? ESCAPE '\'`, `lower(COALESCE(fu.username,'')) LIKE ? ESCAPE '\'`,
			`lower(cu.email) LIKE ? ESCAPE '\'`, `lower(fu.email) LIKE ? ESCAPE '\'`,
		}
		for range clauses {
			args = append(args, like)
		}
		if id, err := strconv.ParseInt(strings.TrimPrefix(search, "#"), 10, 64); err == nil {
			clauses = append(clauses, `c.id=?`)
			args = append(args, id)
		}
		if s.escrowHasReferenceColumn() {
			clauses = append(clauses, `EXISTS(SELECT 1 FROM ledger_transactions t
				WHERE t.contract_id=c.id AND lower(t.reference) LIKE ? ESCAPE '\')`)
			args = append(args, like)
		}
		where = append(where, `(`+strings.Join(clauses, " OR ")+`)`)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = "WHERE " + strings.Join(where, " AND ") + " "
	}
	return whereSQL, args, true
}

func escrowSortSQL(sortKey string) string {
	switch sortKey {
	case "oldest":
		return `ORDER BY c.created_at ASC, c.id ASC`
	case "amount_desc":
		return `ORDER BY (c.amount_kobo-COALESCE(c.released_kobo,0)-COALESCE(c.refunded_kobo,0)) DESC, c.id DESC`
	case "amount_asc":
		return `ORDER BY (c.amount_kobo-COALESCE(c.released_kobo,0)-COALESCE(c.refunded_kobo,0)) ASC, c.id ASC`
	case "newest":
		return `ORDER BY c.updated_at DESC, c.id DESC`
	default: // dispute queue first, oldest dispute first
		return `ORDER BY (c.status='disputed') DESC,
		         CASE WHEN c.status='disputed' THEN c.updated_at END ASC,
		         c.updated_at DESC, c.id DESC`
	}
}

func (s *Server) adminEscrowList(w http.ResponseWriter, r *http.Request, user *User) {
	q := r.URL.Query()
	status := strings.ToLower(strings.TrimSpace(q.Get("status")))
	search := strings.TrimSpace(q.Get("q"))
	if len(search) > 200 {
		search = search[:200]
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	whereSQL, args, ok := s.escrowListWhere(status, search)
	if !ok {
		fail(w, 400, "unknown escrow status filter")
		return
	}

	var total int64
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM contracts c
		JOIN users cu ON cu.id=c.client_id JOIN users fu ON fu.id=c.freelancer_id `+whereSQL,
		args...).Scan(&total)

	rows, err := s.db.Query(escrowSelect(s.escrowRefExpr())+whereSQL+
		escrowSortSQL(strings.ToLower(strings.TrimSpace(q.Get("sort"))))+
		` LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		fail(w, 500, "could not load escrow contracts")
		return
	}
	defer rows.Close()
	out := []escrowRow{}
	for rows.Next() {
		if e, err := scanEscrowRow(rows, user.ID); err == nil {
			out = append(out, e)
		}
	}
	writeJSON(w, 200, map[string]any{
		"testMode": false, "total": total, "limit": limit, "offset": offset, "contracts": out,
	})
}

// --- export (CSV, admin only, audit-logged) ---

func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func (s *Server) adminEscrowExport(w http.ResponseWriter, r *http.Request, user *User) {
	q := r.URL.Query()
	status := strings.ToLower(strings.TrimSpace(q.Get("status")))
	search := strings.TrimSpace(q.Get("q"))
	if len(search) > 200 {
		search = search[:200]
	}
	whereSQL, args, ok := s.escrowListWhere(status, search)
	if !ok {
		fail(w, 400, "unknown escrow status filter")
		return
	}
	rows, err := s.db.Query(escrowSelect(s.escrowRefExpr())+whereSQL+
		escrowSortSQL(strings.ToLower(strings.TrimSpace(q.Get("sort"))))+
		` LIMIT 5000`, args...)
	if err != nil {
		fail(w, 500, "could not export escrow contracts")
		return
	}
	defer rows.Close()
	s.recordAdminAudit(user.ID, "escrow.export", "contract", 0,
		fmt.Sprintf("status=%s q=%s", status, search), r)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kudicircle-escrow.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"contract_id", "title", "escrow_state", "status", "frozen",
		"client", "client_username", "freelancer", "freelancer_username",
		"amount_ngn", "released_ngn", "refunded_ngn", "remaining_ngn",
		"reference", "latest_reference", "created_at_utc", "updated_at_utc", "test_mode"})
	ngn := func(kobo int64) string { return fmt.Sprintf("%.2f", float64(kobo)/100) }
	for rows.Next() {
		e, err := scanEscrowRow(rows, user.ID)
		if err != nil {
			continue
		}
		_ = cw.Write([]string{
			strconv.FormatInt(e.ContractID, 10), csvSafe(e.Title), e.EscrowState, e.Status,
			strconv.FormatBool(e.Frozen), csvSafe(e.Client.Name), csvSafe(e.Client.Username),
			csvSafe(e.Freelancer.Name), csvSafe(e.Freelancer.Username),
			ngn(e.AmountKobo), ngn(e.ReleasedKobo), ngn(e.RefundedKobo), ngn(e.RemainingKobo),
			e.Reference, e.LatestReference, e.CreatedAt, e.UpdatedAt, "true",
		})
	}
	cw.Flush()
}

// --- detail ---

type escrowLedgerEntry struct {
	AccountID    string `json:"accountId"`
	AmountKobo   int64  `json:"amountKobo"`
	BalanceAfter int64  `json:"balanceAfterKobo"`
}

type escrowLedgerTx struct {
	ID        int64               `json:"id"`
	Reference string              `json:"reference"`
	Kind      string              `json:"kind"`
	ActorID   int64               `json:"actorId"`
	Actor     string              `json:"actor"`
	GrossKobo int64               `json:"grossKobo"`
	FeeKobo   int64               `json:"feeKobo"`
	Memo      string              `json:"memo"`
	CreatedAt string              `json:"createdAt"`
	Entries   []escrowLedgerEntry `json:"entries"`
}

type escrowTimelineEvent struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Detail    string `json:"detail,omitempty"`
	Actor     string `json:"actor,omitempty"`
	Reference string `json:"reference,omitempty"`
	CreatedAt string `json:"createdAt"`
}

func (s *Server) adminEscrowDetail(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "contractId")
	if id <= 0 {
		fail(w, 404, "contract not found")
		return
	}
	row, err := scanEscrowRow(s.db.QueryRow(
		escrowSelect(s.escrowRefExpr())+`WHERE c.id=?`, id), user.ID)
	if err != nil {
		fail(w, 404, "contract not found")
		return
	}
	// Deliveries/statements/reviews via the existing detail loader.
	detail, _ := s.loadContractDetail(user, id, true)

	// Ledger transactions + entries for this contract.
	ledger := []escrowLedgerTx{}
	if rows, err := s.db.Query(`SELECT t.id,`+s.escrowRefExpr()+`,t.kind,t.actor_id,
		COALESCE(u.name,''),t.gross_kobo,t.fee_kobo,t.memo,t.created_at
		FROM ledger_transactions t LEFT JOIN users u ON u.id=t.actor_id
		WHERE t.contract_id=? ORDER BY t.id`, id); err == nil {
		for rows.Next() {
			var tx escrowLedgerTx
			tx.Entries = []escrowLedgerEntry{}
			if rows.Scan(&tx.ID, &tx.Reference, &tx.Kind, &tx.ActorID, &tx.Actor,
				&tx.GrossKobo, &tx.FeeKobo, &tx.Memo, &tx.CreatedAt) == nil {
				ledger = append(ledger, tx)
			}
		}
		rows.Close()
	}
	for i := range ledger {
		if erows, err := s.db.Query(`SELECT account_id,amount_kobo,balance_after_kobo
			FROM ledger_entries WHERE tx_id=? ORDER BY id`, ledger[i].ID); err == nil {
			for erows.Next() {
				var e escrowLedgerEntry
				if erows.Scan(&e.AccountID, &e.AmountKobo, &e.BalanceAfter) == nil {
					ledger[i].Entries = append(ledger[i].Entries, e)
				}
			}
			erows.Close()
		}
	}

	// Timeline: creation, ledger moves, deliveries, statements,
	// work2 contract events and admin audit rows for this contract.
	timeline := []escrowTimelineEvent{{
		Kind: "created", Title: "Contract created, escrow funded",
		Actor: row.Client.Name, CreatedAt: row.CreatedAt,
	}}
	for _, tx := range ledger {
		timeline = append(timeline, escrowTimelineEvent{
			Kind: "ledger:" + tx.Kind, Title: tx.Memo, Actor: tx.Actor,
			Reference: tx.Reference, CreatedAt: tx.CreatedAt,
		})
	}
	for _, d := range detail.Deliveries {
		timeline = append(timeline, escrowTimelineEvent{
			Kind: "delivery", Title: "Work delivered", Detail: d.Note,
			Actor: row.Freelancer.Name, CreatedAt: d.CreatedAt,
		})
	}
	for _, st := range detail.Statements {
		timeline = append(timeline, escrowTimelineEvent{
			Kind: "statement:" + st.Kind, Title: "Statement (" + st.Kind + ")",
			Detail: st.Body, Actor: st.User, CreatedAt: st.CreatedAt,
		})
	}
	if rows, err := s.db.Query(`SELECT e.kind,e.detail,COALESCE(u.name,''),e.created_at
		FROM work2_contract_events e LEFT JOIN users u ON u.id=e.actor_id
		WHERE e.contract_id=? ORDER BY e.id`, id); err == nil {
		for rows.Next() {
			var ev escrowTimelineEvent
			if rows.Scan(&ev.Kind, &ev.Detail, &ev.Actor, &ev.CreatedAt) == nil {
				ev.Title = strings.ReplaceAll(ev.Kind, "_", " ")
				timeline = append(timeline, ev)
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT a.action,a.detail,COALESCE(u.name,''),a.created_at
		FROM admin_audit_log a LEFT JOIN users u ON u.id=a.admin_id
		WHERE a.target_type='contract' AND a.target_id=? ORDER BY a.id`, id); err == nil {
		for rows.Next() {
			var ev escrowTimelineEvent
			if rows.Scan(&ev.Kind, &ev.Detail, &ev.Actor, &ev.CreatedAt) == nil {
				ev.Title = "Admin: " + strings.ReplaceAll(ev.Kind, ".", " ")
				timeline = append(timeline, ev)
			}
		}
		rows.Close()
	}
	sort.SliceStable(timeline, func(i, j int) bool {
		return timeline[i].CreatedAt < timeline[j].CreatedAt
	})

	writeJSON(w, 200, map[string]any{
		"testMode":   false,
		"contract":   row,
		"deliveries": detail.Deliveries,
		"statements": detail.Statements,
		"reviews":    detail.Reviews,
		"ledger":     ledger,
		"timeline":   timeline,
	})
}

// --- actions: release | refund | freeze | unfreeze ---

func (s *Server) adminEscrowAction(action string) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request, user *User) {
		if !s.moneyGuard(w, r, user, "admin_escrow_"+action) {
			return
		}
		id := pathID(r, "contractId")
		if id <= 0 {
			fail(w, 404, "contract not found")
			return
		}
		var in struct {
			Reason         string `json:"reason"`
			Password       string `json:"password"`
			TwoFactorCode  string `json:"twoFactorCode"`
			TOTPCode       string `json:"totpCode"`
			IdempotencyKey string `json:"idempotencyKey"`
			FreelancerKobo *int64 `json:"freelancerKobo"`
		}
		if err := readJSON(r, &in); err != nil {
			fail(w, 400, "invalid request")
			return
		}
		in.Reason = strings.TrimSpace(in.Reason)
		if len(in.Reason) > 2000 {
			fail(w, 400, "reason max 2,000 chars")
			return
		}
		// A written reason is required where money goes back to the
		// client or payout is stopped; disputed contracts are checked
		// again inside the tx (resolution reason), held release and
		// unfreeze may omit it.
		if (action == "refund" || action == "freeze" || action == "split") && in.Reason == "" {
			fail(w, 400, "a written reason is required to "+action+" escrow")
			return
		}
		route := fmt.Sprintf("admin_escrow_%s_%d", action, id)
		key := idempotencyKey(r, in.IdempotencyKey)
		// Idempotent replay moves nothing: don't burn a fresh step-up
		// code on it (same pattern as wallet cash-out in money.go).
		var replay int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM idempotency_keys
			WHERE user_id=? AND route=? AND key=?`, user.ID, route, key).Scan(&replay)
		if replay == 0 {
			code := in.TwoFactorCode
			if code == "" {
				code = in.TOTPCode
			}
			if !s.checkStepUp(w, r, user, "admin_escrow_"+action, in.Password, code) {
				return
			}
		}
		refExpr := s.escrowRefExpr()
		s.runMoney(w, r, user, route, key,
			func(tx *sql.Tx) (map[string]any, int, string) {
				c, err := contractTx(tx, id)
				if err != nil {
					return nil, 404, "contract not found"
				}
				if c.ClientID == user.ID || c.FreelancerID == user.ID {
					return nil, 403, "admins cannot manage escrow on their own contracts"
				}
				var frozen int
				_ = tx.QueryRow(`SELECT COALESCE(escrow_frozen,0) FROM contracts WHERE id=?`, id).Scan(&frozen)
				disputed := c.Status == "disputed"
				open := escrowIsHeld(c.Status) || disputed
				remaining := c.RemainingKobo
				audit := func(detail string) {
					recordAdminAuditTx(tx, user.ID, "escrow."+action, "contract", id, detail)
				}
				latestRef := func() string {
					var ref string
					_ = tx.QueryRow(`SELECT `+refExpr+` FROM ledger_transactions t
						WHERE t.contract_id=? ORDER BY t.id DESC LIMIT 1`, id).Scan(&ref)
					return ref
				}
				base := func(status string) map[string]any {
					return map[string]any{
						"ok": true, "action": action, "contractId": id,
						"status": status, "frozen": frozen == 1,
						"amountKobo": remaining, "testMode": false,
					}
				}

				switch action {
				case "freeze", "unfreeze":
					if !open {
						return nil, 409, "escrow is already settled for this contract (" + c.Status + ")"
					}
					if action == "freeze" && frozen == 1 {
						return nil, 409, "escrow is already frozen for this contract"
					}
					if action == "unfreeze" && frozen == 0 {
						return nil, 409, "escrow is not frozen for this contract"
					}
					if action == "freeze" {
						if _, err := tx.Exec(`UPDATE contracts SET escrow_frozen=1,
							escrow_frozen_at=datetime('now'),escrow_frozen_by=?,
							escrow_freeze_reason=?,updated_at=datetime('now')
							WHERE id=? AND COALESCE(escrow_frozen,0)=0`, user.ID, in.Reason, id); err != nil {
							return nil, 500, "could not freeze escrow"
						}
						frozen = 1
					} else {
						if _, err := tx.Exec(`UPDATE contracts SET escrow_frozen=0,
							escrow_frozen_at='',escrow_frozen_by=0,escrow_freeze_reason='',
							updated_at=datetime('now')
							WHERE id=? AND COALESCE(escrow_frozen,0)=1`, id); err != nil {
							return nil, 500, "could not unfreeze escrow"
						}
						frozen = 0
					}
					audit(fmt.Sprintf("from=%s amountKobo=%d reason=%s", c.Status, remaining, in.Reason))
					text := "An admin froze the escrow on: " + c.Title + ". Release is blocked until it is unfrozen."
					if action == "unfreeze" {
						text = "An admin unfroze the escrow on: " + c.Title + "."
					}
					notifyTx(tx, c.ClientID, user.ID, "escrow_"+action, text, id)
					notifyTx(tx, c.FreelancerID, user.ID, "escrow_"+action, text, id)
					return base(c.Status), 200, ""

				case "release", "refund", "split":
					if escrowIsSettled(c.Status) || !open {
						return nil, 409, "escrow is already settled for this contract (" + c.Status + ") — nothing was moved"
					}
					if remaining <= 0 {
						return nil, 409, "no escrow remains on this contract — nothing was moved"
					}
					if (action == "release" || action == "split") && frozen == 1 {
						return nil, 409, "escrow is frozen for this contract — unfreeze it before releasing"
					}
					share := remaining
					if action == "split" {
						if in.FreelancerKobo == nil {
							return nil, 400, "freelancerKobo is required for a split"
						}
						share = *in.FreelancerKobo
						if share <= 0 || share >= remaining {
							return nil, 400, "split must give the freelancer more than zero and less than the full held amount — use release or refund for the extremes"
						}
					}
					if disputed && in.Reason == "" {
						return nil, 400, "a written resolution reason is required for a disputed contract"
					}
					to := "completed"
					if action == "refund" {
						to = "cancelled"
					}
					if action == "split" && !disputed {
						to = "completed"
					}
					if disputed {
						to = "resolved"
					}
					ok, err := transitionTx(tx, id,
						[]string{"pending_acceptance", "in_progress", "delivered", "disputed"}, to)
					if err != nil || !ok {
						return nil, 409, "contract state changed — reload and try again"
					}
					if _, err := tx.Exec(`UPDATE contracts SET escrow_frozen=0,
						escrow_frozen_at='',escrow_frozen_by=0,escrow_freeze_reason=''
						WHERE id=?`, id); err != nil {
						return nil, 500, "settlement failed"
					}
					frozen = 0
					if disputed {
						if _, err := tx.Exec(`UPDATE contracts SET resolution=? WHERE id=?`,
							in.Reason, id); err != nil {
							return nil, 500, "settlement failed"
						}
						_, _ = tx.Exec(`INSERT INTO contract_statements(contract_id,user_id,kind,body)
							VALUES(?,?,'resolution',?)`, id, user.ID, in.Reason)
					}
					out := base(to)
					if action == "release" || action == "split" {
						kind := "escrow_release"
						if disputed {
							kind = "dispute_resolution"
						}
						commission, err := releaseEscrow(tx, user, c, share, kind)
						if err != nil {
							return nil, 500, "release failed"
						}
						if err := maybeRewardReferralTx(tx, id, c.ClientID, c.FreelancerID); err != nil {
							return nil, 500, "release failed"
						}
						out["commissionKobo"] = commission
						out["freelancerNetKobo"] = share - commission
						out["freelancerShareKobo"] = share
						out["clientRefundKobo"] = remaining - share
						text := "An admin released the escrow for: " + c.Title
						if action == "split" {
							text = "Escrow split on: " + c.Title + ". " + in.Reason
						}
						if disputed && action == "release" {
							text = "Dispute resolved (release) on: " + c.Title + ". " + in.Reason
						}
						if disputed && action == "split" {
							text = "Dispute resolved (split) on: " + c.Title + ". " + in.Reason
						}
						notifyTx(tx, c.ClientID, user.ID, "escrow_released", text, id)
						notifyTx(tx, c.FreelancerID, user.ID, "escrow_released", text, id)
					} else {
						kind := "escrow_refund"
						if disputed {
							kind = "dispute_resolution"
						}
						if err := refundEscrow(tx, user, c, kind,
							"Escrow refunded by admin: "+c.Title); err != nil {
							return nil, 500, "refund failed"
						}
						maybeReopenJobTx(tx, c)
						out["refundedKobo"] = remaining
						text := "An admin refunded the escrow for: " + c.Title + ". " + in.Reason
						if disputed {
							text = "Dispute resolved (refund) on: " + c.Title + ". " + in.Reason
						}
						notifyTx(tx, c.ClientID, user.ID, "refunded", text, id)
						notifyTx(tx, c.FreelancerID, user.ID, "refunded", text, id)
					}
					ref := latestRef()
					out["reference"] = ref
					audit(fmt.Sprintf("from=%s to=%s amountKobo=%d ref=%s reason=%s",
						c.Status, to, remaining, ref, in.Reason))
					return out, 200, ""
				}
				return nil, 400, "unknown escrow action"
			})
	}
}
