package app

// Money reconciliation watchdog (read-only).
//
// Hourly: re-check the ledger invariants from money.go adminCheckBooks
// (entries sum to zero, stored balance == sum of entries per account,
// every transaction balances, no negative non-external account) and
// snapshot total internal liabilities. At most daily (and on
// ?live=1) also fetch the Paystack balance with GET /balance — the
// ONLY Paystack call here; nothing in this file mutates balances or
// calls a mutating Paystack endpoint.
//
// Liabilities = sum of ledger balances owed out of the Paystack pool:
// every user:<id> wallet + escrow + pending_cashouts + platform.
// Excluded: external:* (the funding source, normally negative),
// paid_out (already left Paystack via transfers) and credit:<id>
// (non-withdrawable Kudi Credit, not backed by Paystack cash).
//
// Sign convention:
//
//	unexplained_kobo = paystack_balance_kobo - liabilities_kobo
//	                   + adjustments_sum_kobo
//
// unexplained > 0: Paystack holds MORE than the ledger says we owe
// (e.g. a payment landed that was never credited). unexplained < 0:
// Paystack holds LESS than we owe (e.g. money left Paystack without a
// ledger movement). A recon_adjustments row is an admin explainer for
// a known gap, entered with the sign that drives unexplained to zero:
// money known to have left Paystack without a ledger entry (bank
// withdrawal, external refund, Paystack fee, unsettled deposit already
// credited in the ledger) is a POSITIVE amount; money known to sit in
// Paystack that the ledger does not owe is a NEGATIVE amount.
// Adjustments never move money — they only explain the snapshot math.
//
// Ops events carry enums only (no amounts/PII); amounts live in the
// admin-only endpoint and recon_snapshots.detail_json.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	reconUnexplainedAlertKobo = 10_000 // ₦100 change worth a sev3
	reconSettlementGrace      = 48 * time.Hour
	reconBalanceFetchEvery    = 24 * time.Hour
)

var reconAdjustmentKinds = map[string]bool{
	"external_refund": true,
	"bank_withdrawal": true,
	"paystack_fee":    true,
	"unsettled":       true,
	"other":           true,
}

func (s *Server) migrateMoneyRecon() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS recon_snapshots(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  taken_at TEXT NOT NULL DEFAULT (datetime('now')),
  paystack_balance_kobo INTEGER,
  liabilities_kobo INTEGER NOT NULL DEFAULT 0,
  unexplained_kobo INTEGER,
  invariant_problems INTEGER NOT NULL DEFAULT 0,
  detail_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_recon_snapshots_taken ON recon_snapshots(taken_at DESC, id DESC);
CREATE TABLE IF NOT EXISTS recon_adjustments(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,
  amount_kobo INTEGER NOT NULL,
  note TEXT NOT NULL DEFAULT '',
  created_by INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);`)
	if err != nil {
		// Like migrateOpsEvents: recon must never take the site down.
		log.Printf("money recon migrate failed (continuing without recon): %v", err)
	}
	return nil
}

func (s *Server) registerMoneyReconRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/recon", s.requireAuth(s.adminRecon))
	mux.HandleFunc("POST /api/admin/recon/adjustments", s.requireAuth(s.adminReconAdjustment))
}

// startMoneyReconLoop spawns the hourly recon goroutine (first run
// ~2min after boot). Call it directly, not with `go`. Kill-switch:
// OPS_RECON=off.
func (s *Server) startMoneyReconLoop() {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("OPS_RECON")), "off") {
		log.Printf("money recon loop disabled (OPS_RECON=off)")
		return
	}
	go func() {
		time.Sleep(2 * time.Minute)
		for {
			s.runScheduledRecon()
			time.Sleep(time.Hour)
		}
	}()
}

func (s *Server) runScheduledRecon() {
	// Internal invariants hourly; Paystack balance at most daily,
	// tracked by the last snapshot that actually has a balance.
	fetch := true
	var lastBalanceAt sql.NullString
	_ = s.db.QueryRow(`SELECT MAX(taken_at) FROM recon_snapshots
		WHERE paystack_balance_kobo IS NOT NULL`).Scan(&lastBalanceAt)
	if lastBalanceAt.Valid {
		if t, err := parseReconTime(lastBalanceAt.String); err == nil &&
			time.Since(t) < reconBalanceFetchEvery {
			fetch = false
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.runMoneyRecon(ctx, fetch); err != nil {
		log.Printf("money recon run failed: %v", err)
	}
}

// parseReconTime parses the TEXT UTC timestamps used across the schema
// (datetime('now') format, with RFC3339 tolerated).
func parseReconTime(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, v, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparseable db time %q", v)
}

// --- invariants + liabilities (read-only) ---

type reconProblem struct {
	Code       string `json:"code"`
	Count      int64  `json:"count"`
	AmountKobo int64  `json:"amountKobo"` // admin-only detail
}

// reconInvariantProblems mirrors adminCheckBooks, grouped by code.
func (s *Server) reconInvariantProblems() []reconProblem {
	problems := []reconProblem{}
	var entrySum int64
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM ledger_entries`).Scan(&entrySum); err == nil && entrySum != 0 {
		problems = append(problems, reconProblem{Code: "entries_sum_nonzero", Count: 1, AmountKobo: entrySum})
	}
	var mismatchCount, mismatchKobo, negativeCount, negativeKobo int64
	rows, err := s.db.Query(`SELECT a.id,a.balance_kobo,
		COALESCE((SELECT SUM(e.amount_kobo) FROM ledger_entries e WHERE e.account_id=a.id),0)
		FROM ledger_accounts a`)
	if err == nil {
		for rows.Next() {
			var id string
			var stored, computed int64
			if rows.Scan(&id, &stored, &computed) != nil {
				continue
			}
			if stored != computed {
				mismatchCount++
				diff := stored - computed
				if diff < 0 {
					diff = -diff
				}
				mismatchKobo += diff
			}
			// external:* is the funding source and is expected negative.
			if stored < 0 && !strings.HasPrefix(id, "external:") {
				negativeCount++
				negativeKobo += -stored
			}
		}
		rows.Close()
	}
	if mismatchCount > 0 {
		problems = append(problems, reconProblem{Code: "stored_balance_mismatch", Count: mismatchCount, AmountKobo: mismatchKobo})
	}
	if negativeCount > 0 {
		problems = append(problems, reconProblem{Code: "negative_balance", Count: negativeCount, AmountKobo: negativeKobo})
	}
	var unbalanced int64
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM
		(SELECT tx_id FROM ledger_entries GROUP BY tx_id HAVING SUM(amount_kobo)<>0)`).Scan(&unbalanced)
	if unbalanced > 0 {
		problems = append(problems, reconProblem{Code: "unbalanced_transactions", Count: unbalanced})
	}
	return problems
}

func (s *Server) reconLiabilitiesKobo() int64 {
	var n int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(balance_kobo),0) FROM ledger_accounts
		WHERE id LIKE 'user:%' OR id IN (?,?,?)`,
		acctEscrow, acctPending, acctPlatform).Scan(&n)
	return n
}

func (s *Server) reconAdjustmentsSumKobo() int64 {
	var n int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM recon_adjustments`).Scan(&n)
	return n
}

// --- Paystack balance (GET only) ---

// fetchPaystackBalanceKobo reads GET /balance. paystackCall/paystackData
// assume data is an object; /balance returns an ARRAY of per-currency
// balances, so parse it separately with json.Number (no float kobo).
func fetchPaystackBalanceKobo(ctx context.Context) (int64, error) {
	if !paystackEnabled() {
		return 0, errors.New("paystack_not_enabled_or_key_unset")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, paystackBaseURL+"/balance", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+paystackSecret())
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("paystack balance http %d", resp.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	dec.UseNumber()
	var out struct {
		Status bool `json:"status"`
		Data   []struct {
			Currency string      `json:"currency"`
			Balance  json.Number `json:"balance"`
		} `json:"data"`
	}
	if err := dec.Decode(&out); err != nil {
		return 0, err
	}
	for _, entry := range out.Data {
		if strings.EqualFold(entry.Currency, "NGN") {
			return entry.Balance.Int64() // Paystack reports balance in kobo
		}
	}
	return 0, errors.New("paystack balance: no NGN entry")
}

// --- snapshot run + alerting ---

type reconSnapshot struct {
	ID                  int64          `json:"id"`
	TakenAt             string         `json:"takenAt"`
	PaystackBalanceKobo *int64         `json:"paystackBalanceKobo"`
	LiabilitiesKobo     int64          `json:"liabilitiesKobo"`
	UnexplainedKobo     *int64         `json:"unexplainedKobo"`
	InvariantProblems   int            `json:"invariantProblems"`
	Problems            []reconProblem `json:"problems"`
	AdjustmentsSumKobo  int64          `json:"adjustmentsSumKobo"`
	PaystackGap         string         `json:"paystackGap,omitempty"`
	SignConvention      string         `json:"signConvention"`
}

const reconSignConvention = "unexplained = paystackBalance - liabilities + adjustmentsSum; " +
	"positive unexplained = Paystack holds more than the ledger owes, negative = less. " +
	"Adjustment amounts are signed to drive unexplained to zero (known money out of " +
	"Paystack without a ledger entry = positive; known extra money in Paystack = negative)."

// runMoneyRecon takes one snapshot. When fetchBalance is false, or the
// fetch fails / the key is unset, the snapshot stores a NULL balance
// and NULL unexplained with the gap noted in detail_json; internal
// invariants still run. Never mutates balances.
func (s *Server) runMoneyRecon(ctx context.Context, fetchBalance bool) (*reconSnapshot, error) {
	if err := s.migrateMoneyRecon(); err != nil {
		return nil, err
	}
	problems := s.reconInvariantProblems()
	liabilities := s.reconLiabilitiesKobo()
	adjSum := s.reconAdjustmentsSumKobo()
	now := time.Now().UTC()
	snap := &reconSnapshot{
		TakenAt:            now.Format("2006-01-02 15:04:05"),
		LiabilitiesKobo:    liabilities,
		InvariantProblems:  len(problems),
		Problems:           problems,
		AdjustmentsSumKobo: adjSum,
		SignConvention:     reconSignConvention,
	}
	if fetchBalance {
		if balance, err := fetchPaystackBalanceKobo(ctx); err != nil {
			snap.PaystackGap = "balance_fetch_failed"
			log.Printf("money recon: paystack balance unavailable (snapshot without it): %v", err)
		} else {
			snap.PaystackBalanceKobo = &balance
			unexplained := balance - liabilities + adjSum
			snap.UnexplainedKobo = &unexplained
		}
	} else {
		snap.PaystackGap = "balance_not_fetched_this_run"
	}

	// History for the unexplained-change alert, read BEFORE inserting.
	var history []reconHistoryPoint
	if snap.UnexplainedKobo != nil {
		history = s.reconUnexplainedHistory(5)
	}

	detail, _ := json.Marshal(map[string]any{
		"problems":           problems,
		"adjustmentsSumKobo": adjSum,
		"paystackGap":        snap.PaystackGap,
		"signConvention":     reconSignConvention,
		"liabilitiesNote":    "user:% + escrow + pending_cashouts + platform; excludes external:*, paid_out, credit:%",
	})
	res, err := s.db.Exec(`INSERT INTO recon_snapshots
		(taken_at,paystack_balance_kobo,liabilities_kobo,unexplained_kobo,invariant_problems,detail_json)
		VALUES(?,?,?,?,?,?)`,
		snap.TakenAt, snap.PaystackBalanceKobo, snap.LiabilitiesKobo,
		snap.UnexplainedKobo, snap.InvariantProblems, string(detail))
	if err != nil {
		return nil, err
	}
	snap.ID, _ = res.LastInsertId()

	if len(problems) > 0 {
		emitOpsEventWindow(s.db, "money_recon_mismatch", 3, "system", "recon",
			"invariant_break", "investigate", 24*time.Hour)
	}
	if snap.UnexplainedKobo != nil &&
		reconUnexplainedShouldAlert(now, *snap.UnexplainedKobo, history) {
		emitOpsEventWindow(s.db, "money_recon_mismatch", 3, "system", "recon",
			"unexplained_diff_changed", "investigate", 24*time.Hour)
	}
	return snap, nil
}

type reconHistoryPoint struct {
	takenAt     time.Time
	unexplained int64
}

// reconUnexplainedHistory returns prior snapshots that have an
// unexplained value, newest first.
func (s *Server) reconUnexplainedHistory(limit int) []reconHistoryPoint {
	rows, err := s.db.Query(`SELECT taken_at,unexplained_kobo FROM recon_snapshots
		WHERE unexplained_kobo IS NOT NULL ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []reconHistoryPoint
	for rows.Next() {
		var taken string
		var unexplained int64
		if rows.Scan(&taken, &unexplained) != nil {
			continue
		}
		if t, err := parseReconTime(taken); err == nil {
			out = append(out, reconHistoryPoint{takenAt: t, unexplained: unexplained})
		}
	}
	return out
}

// reconUnexplainedShouldAlert decides whether a fresh unexplained
// value is a real change worth a sev3, past the settlement grace:
// either the comparison snapshot is >=48h old and the value moved by
// more than ₦100, or the shifted level has now persisted across two
// snapshots (previous and current both >₦100 from the one before
// them, same direction) — a one-snapshot blip inside the grace
// window (e.g. unsettled deposit) does not alert.
func reconUnexplainedShouldAlert(now time.Time, current int64, history []reconHistoryPoint) bool {
	if len(history) == 0 {
		return false
	}
	prev := history[0]
	if abs64(current-prev.unexplained) > reconUnexplainedAlertKobo &&
		now.Sub(prev.takenAt) >= reconSettlementGrace {
		return true
	}
	if len(history) >= 2 {
		baseline := history[1].unexplained
		curDiff := current - baseline
		prevDiff := prev.unexplained - baseline
		if abs64(curDiff) > reconUnexplainedAlertKobo &&
			abs64(prevDiff) > reconUnexplainedAlertKobo &&
			(curDiff > 0) == (prevDiff > 0) {
			return true
		}
	}
	return false
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// --- admin handlers ---

func (s *Server) latestReconSnapshot() *reconSnapshot {
	var snap reconSnapshot
	var balance, unexplained sql.NullInt64
	var detail string
	err := s.db.QueryRow(`SELECT id,taken_at,paystack_balance_kobo,liabilities_kobo,
		unexplained_kobo,invariant_problems,detail_json
		FROM recon_snapshots ORDER BY id DESC LIMIT 1`).
		Scan(&snap.ID, &snap.TakenAt, &balance, &snap.LiabilitiesKobo,
			&unexplained, &snap.InvariantProblems, &detail)
	if err != nil {
		return nil
	}
	if balance.Valid {
		snap.PaystackBalanceKobo = &balance.Int64
	}
	if unexplained.Valid {
		snap.UnexplainedKobo = &unexplained.Int64
	}
	var parsed struct {
		Problems           []reconProblem `json:"problems"`
		AdjustmentsSumKobo int64          `json:"adjustmentsSumKobo"`
		PaystackGap        string         `json:"paystackGap"`
	}
	_ = json.Unmarshal([]byte(detail), &parsed)
	snap.Problems = parsed.Problems
	if snap.Problems == nil {
		snap.Problems = []reconProblem{}
	}
	snap.AdjustmentsSumKobo = parsed.AdjustmentsSumKobo
	snap.PaystackGap = parsed.PaystackGap
	snap.SignConvention = reconSignConvention
	return &snap
}

// GET /api/admin/recon — last snapshot + invariant problems +
// adjustments. ?live=1 runs a fresh recon (with balance fetch)
// synchronously under a bounded timeout first.
func (s *Server) adminRecon(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	_ = s.migrateMoneyRecon()
	var snap *reconSnapshot
	if r.URL.Query().Get("live") == "1" {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		fresh, err := s.runMoneyRecon(ctx, true)
		if err != nil {
			fail(w, 500, "recon run failed")
			return
		}
		snap = fresh
	} else {
		snap = s.latestReconSnapshot()
	}
	problems := []reconProblem{}
	if snap != nil {
		problems = snap.Problems
	} else {
		// No snapshot yet: report current invariants read-only.
		problems = s.reconInvariantProblems()
	}
	adjustments := []map[string]any{}
	if rows, err := s.db.Query(`SELECT id,kind,amount_kobo,note,created_by,created_at
		FROM recon_adjustments ORDER BY id DESC LIMIT 50`); err == nil {
		for rows.Next() {
			var id, amount, createdBy int64
			var kind, note, createdAt string
			if rows.Scan(&id, &kind, &amount, &note, &createdBy, &createdAt) == nil {
				adjustments = append(adjustments, map[string]any{
					"id": id, "kind": kind, "amountKobo": amount, "note": note,
					"createdBy": createdBy, "createdAt": createdAt})
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{
		"snapshot":           snap,
		"problems":           problems,
		"adjustmentsSumKobo": s.reconAdjustmentsSumKobo(),
		"adjustments":        adjustments,
		"signConvention":     reconSignConvention,
	})
}

// POST /api/admin/recon/adjustments {kind,amountKobo,note} — records
// an explainer only; no balance is mutated.
func (s *Server) adminReconAdjustment(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		Kind       string `json:"kind"`
		AmountKobo int64  `json:"amountKobo"`
		Note       string `json:"note"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request body")
		return
	}
	in.Kind = strings.TrimSpace(in.Kind)
	in.Note = strings.TrimSpace(in.Note)
	if !reconAdjustmentKinds[in.Kind] {
		fail(w, 400, "kind must be external_refund, bank_withdrawal, paystack_fee, unsettled or other")
		return
	}
	if in.AmountKobo == 0 {
		fail(w, 400, "amountKobo must be non-zero (signed; see sign convention)")
		return
	}
	if len(in.Note) > 500 {
		fail(w, 400, "note must be at most 500 characters")
		return
	}
	_ = s.migrateMoneyRecon()
	res, err := s.db.Exec(`INSERT INTO recon_adjustments(kind,amount_kobo,note,created_by)
		VALUES(?,?,?,?)`, in.Kind, in.AmountKobo, in.Note, user.ID)
	if err != nil {
		fail(w, 500, "could not record adjustment")
		return
	}
	id, _ := res.LastInsertId()
	s.recordAdminAudit(user.ID, "recon.adjustment", "recon_adjustment", id,
		fmt.Sprintf("%s %d kobo: %s", in.Kind, in.AmountKobo, in.Note), r)
	writeJSON(w, 201, map[string]any{
		"ok": true, "id": id, "kind": in.Kind, "amountKobo": in.AmountKobo,
		"adjustmentsSumKobo": s.reconAdjustmentsSumKobo(),
		"signConvention":     reconSignConvention,
	})
}
