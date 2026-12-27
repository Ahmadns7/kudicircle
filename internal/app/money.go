package app

//  wallet + double-entry ledger for KudiCircle freelancing.
//
// Money rules enforced here:
//   - Integer kobo only; amounts enter the API as decimal strings (max 2dp)
//     or explicit *Kobo integers. Floats never touch money.
//   - Append-only double-entry ledger: every transaction's entries sum to
//     zero. Rows are never edited or deleted; corrections are reversals.
//   - Accounts: user wallets, escrow, pending cash-outs, platform wallet,
//     paid-out, and external funding (the ONLY account allowed below
//     zero, since money is created from it).
//   - Every money action runs in ONE transaction (BEGIN IMMEDIATE via
//     _txlock=immediate), checks balances/state inside it, and changes
//     status conditionally (WHERE status = expected) so nothing pays twice.
//   - Every money-moving POST requires an idempotency key; a repeat returns
//     the stored first result and moves nothing.
//   - CSRF: SameSite=Lax session cookie + Origin check on money routes.
//   - No direct user-to-user transfers: money moves between users only
//     through contracts (see freelance.go).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// --- accounts ---

const (
	acctExternal = "external:test-funding"
	acctPlatform = "platform"
	acctEscrow   = "escrow"
	acctPending  = "pending_cashouts"
	acctPaidOut  = "paid_out"
)

func userAccount(userID int64) string { return fmt.Sprintf("user:%d", userID) }

// --- fee settings ---

type FeeSettings struct {
	CommissionBps    int64 `json:"commissionBps"`    // 500 = 5%
	DepositBps       int64 `json:"depositBps"`       // 100 = 1%
	CashoutFlatKobo  int64 `json:"cashoutFlatKobo"`  // 10000 = ₦100
	FeaturedFlatKobo int64 `json:"featuredFlatKobo"` // 100000 = ₦1,000
	FeaturedDays     int   `json:"featuredDays"`     // 7
}

func feeFromBps(amountKobo, bps int64) int64 {
	if amountKobo <= 0 || bps <= 0 {
		return 0
	}
	return amountKobo * bps / 10000 // integer division rounds down to the kobo
}

func (s *Server) feeSettingsTx(tx *sql.Tx) (FeeSettings, error) {
	var f FeeSettings
	err := tx.QueryRow(`SELECT commission_bps,deposit_bps,cashout_flat_kobo,featured_flat_kobo,featured_days
		FROM fee_settings WHERE id=1`).Scan(&f.CommissionBps, &f.DepositBps, &f.CashoutFlatKobo, &f.FeaturedFlatKobo, &f.FeaturedDays)
	return f, err
}

func (s *Server) feeSettings() FeeSettings {
	var f FeeSettings
	_ = s.db.QueryRow(`SELECT commission_bps,deposit_bps,cashout_flat_kobo,featured_flat_kobo,featured_days
		FROM fee_settings WHERE id=1`).Scan(&f.CommissionBps, &f.DepositBps, &f.CashoutFlatKobo, &f.FeaturedFlatKobo, &f.FeaturedDays)
	return f
}

// --- amount parsing (string naira, max 2dp; or explicit kobo) ---

var errBadAmount = errors.New("invalid amount")

// parseNairaToKobo parses "10000", "10000.5", "10000.55" into kobo.
// Rejects negatives, >2 decimal places, thousands separators, and overflow.
func parseNairaToKobo(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, "+") {
		return 0, errBadAmount
	}
	parts := strings.Split(raw, ".")
	if len(parts) > 2 || parts[0] == "" || len(parts[0]) > 12 {
		return 0, errBadAmount
	}
	for _, c := range parts[0] {
		if c < '0' || c > '9' {
			return 0, errBadAmount
		}
	}
	frac := "00"
	if len(parts) == 2 {
		if len(parts[1]) == 0 || len(parts[1]) > 2 {
			return 0, errBadAmount
		}
		for _, c := range parts[1] {
			if c < '0' || c > '9' {
				return 0, errBadAmount
			}
		}
		frac = (parts[1] + "00")[:2]
	}
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, errBadAmount
	}
	cents, _ := strconv.ParseInt(frac, 10, 64)
	return whole*100 + cents, nil
}

// amountInput accepts either {"amount":"10000.00"} or {"amountKobo":1000000}.
type amountInput struct {
	Amount     string `json:"amount"`
	AmountKobo *int64 `json:"amountKobo"`
}

func (a amountInput) kobo() (int64, error) {
	if a.Amount != "" {
		return parseNairaToKobo(a.Amount)
	}
	if a.AmountKobo != nil {
		if *a.AmountKobo < 0 || *a.AmountKobo > 100_000_000_000_000 {
			return 0, errBadAmount
		}
		return *a.AmountKobo, nil
	}
	return 0, errBadAmount
}

// --- ledger core ---

type ledgerEntry struct {
	Account string
	Amount  int64 // signed kobo
}

// postLedger writes one balanced transaction inside tx. It creates accounts
// on demand, refuses to drive any account except external funding below
// zero, and records the actor. Returns the transaction id. This is the
// single INSERT INTO ledger_transactions in the codebase, so the unique
// traceable reference (txnref.go) is minted here, retrying on the
// (astronomically unlikely) unique-index collision.
func postLedger(tx *sql.Tx, kind string, actorID, contractID, grossKobo, feeKobo int64, memo string, entries []ledgerEntry) (int64, error) {
	var sum int64
	for _, e := range entries {
		sum += e.Amount
	}
	if sum != 0 {
		return 0, fmt.Errorf("ledger entries do not balance: %d", sum)
	}
	var contractArg any
	if contractID != 0 {
		contractArg = contractID
	}
	var res sql.Result
	for attempt := 0; ; attempt++ {
		reference, err := newTxnReference()
		if err != nil {
			return 0, err
		}
		res, err = tx.Exec(`INSERT INTO ledger_transactions(kind,actor_id,contract_id,gross_kobo,fee_kobo,memo,reference)
			VALUES(?,?,?,?,?,?,?)`, kind, actorID, contractArg, grossKobo, feeKobo, memo, reference)
		if err == nil {
			break
		}
		if isUniqueViolation(err, "ledger_transactions.reference") && attempt < 8 {
			continue
		}
		return 0, err
	}
	txID, _ := res.LastInsertId()
	for _, e := range entries {
		if e.Amount == 0 {
			continue
		}
		kind := "system"
		var userArg any
		if strings.HasPrefix(e.Account, "user:") {
			kind = "user"
			if id, err := strconv.ParseInt(strings.TrimPrefix(e.Account, "user:"), 10, 64); err == nil {
				userArg = id
			}
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO ledger_accounts(id,kind,user_id) VALUES(?,?,?)`,
			e.Account, kind, userArg); err != nil {
			return 0, err
		}
		var balance int64
		if err := tx.QueryRow(`SELECT balance_kobo FROM ledger_accounts WHERE id=?`, e.Account).Scan(&balance); err != nil {
			return 0, err
		}
		newBalance := balance + e.Amount
		if newBalance < 0 && e.Account != acctExternal {
			return 0, errInsufficient
		}
		if _, err := tx.Exec(`UPDATE ledger_accounts SET balance_kobo=? WHERE id=?`, newBalance, e.Account); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO ledger_entries(tx_id,account_id,amount_kobo,balance_after_kobo)
			VALUES(?,?,?,?)`, txID, e.Account, e.Amount, newBalance); err != nil {
			return 0, err
		}
	}
	return txID, nil
}

var errInsufficient = errors.New("insufficient balance")
var errConflict = errors.New("state conflict")

func balanceTx(tx *sql.Tx, account string) int64 {
	var b int64
	_ = tx.QueryRow(`SELECT balance_kobo FROM ledger_accounts WHERE id=?`, account).Scan(&b)
	return b
}

func (s *Server) balance(account string) int64 {
	var b int64
	_ = s.db.QueryRow(`SELECT balance_kobo FROM ledger_accounts WHERE id=?`, account).Scan(&b)
	return b
}

func notifyTx(tx *sql.Tx, userID, actorID int64, kind, text string, refID int64) {
	if userID == actorID || userID == 0 {
		return
	}
	// Blocked pairs never notify each other (security kinds excepted);
	// this also stops the push row, which is queued from here.
	if notificationBlockedTx(tx, userID, actorID, kind) {
		return
	}
	// Item 9: honour per-category in-app prefs (security always on),
	// same as notify() in app.go.
	if !shouldNotifyTx(tx, userID, kind) {
		return
	}
	res, err := tx.Exec(`INSERT INTO notifications(user_id,actor_id,kind,text,ref_id) VALUES(?,?,?,?,?)`,
		userID, actorID, kind, text, refID)
	if err != nil {
		return
	}
	notificationID, _ := res.LastInsertId()
	// Push row commits/rolls back with the notification; apiGuard
	// dispatches after the handler (and its transaction) completes.
	enqueuePushTx(tx, notificationID, userID, kind, text, refID)
	enqueueTelegramTxFree(tx, notificationID, userID, kind, text)
}

func notifyAdminsTx(tx *sql.Tx, actorID int64, kind, text string, refID int64) {
	rows, err := tx.Query(`SELECT id FROM users WHERE is_admin=1 AND is_banned=0`)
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
	for _, id := range ids {
		notifyTx(tx, id, actorID, kind, text, refID)
	}
}

// --- money-route guards: origin (CSRF), rate limit, idempotency ---

// normalizeHostPort lowercases host[:port] and strips the default port
// for scheme (80/http, 443/https) so "https://example.com" matches a
// proxied Host of "example.com:443" and vice versa. A non-default port
// must match exactly. Returns "" for a malformed host.
func normalizeHostPort(host, scheme string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || strings.ContainsAny(host, " \t/@?#") {
		return ""
	}
	name, port := host, ""
	if strings.HasPrefix(host, "[") { // IPv6 literal, optional :port
		end := strings.Index(host, "]")
		if end < 0 {
			return ""
		}
		name = host[:end+1]
		switch rest := host[end+1:]; {
		case rest == "":
		case strings.HasPrefix(rest, ":"):
			port = rest[1:]
		default:
			return ""
		}
	} else if i := strings.LastIndex(host, ":"); i >= 0 {
		if strings.Count(host, ":") != 1 {
			return "" // bare IPv6 without brackets is not a valid Host
		}
		name, port = host[:i], host[i+1:]
	}
	if name == "" {
		return ""
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return ""
		}
		if (scheme == "http" && n == 80) || (scheme == "https" && n == 443) {
			port = ""
		} else {
			port = strconv.Itoa(n)
		}
	}
	if port == "" {
		return name
	}
	return name + ":" + port
}

// originHeaderOK validates one Origin/Referer header value against the
// request Host. The host comparison uses r.Host only — X-Forwarded-Host
// is never trusted (a client could spoof it to match a forged Origin).
// isOrigin distinguishes the Origin header (scheme://host[:port] only,
// no path/query/userinfo; the literal "null" is malformed here) from
// Referer (a full URL). Scheme must be http or https.
func originHeaderOK(r *http.Request, value string, isOrigin bool) bool {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "null") {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if isOrigin && ((u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "") {
		return false
	}
	originHost := normalizeHostPort(u.Host, scheme)
	reqHost := normalizeHostPort(r.Host, scheme)
	return originHost != "" && reqHost != "" && originHost == reqHost
}

// originVerdict reports whether any Origin/Referer header was present
// and, if so, whether every present header is well-formed and
// same-host. Checking both (not Origin-else-Referer) means a forged
// same-origin Origin cannot mask a cross-origin Referer and vice versa.
func originVerdict(r *http.Request) (present, ok bool) {
	origin, referer := r.Header.Get("Origin"), r.Header.Get("Referer")
	if strings.TrimSpace(origin) == "" && strings.TrimSpace(referer) == "" {
		return false, false
	}
	if strings.TrimSpace(origin) != "" && !originHeaderOK(r, origin, true) {
		return true, false
	}
	if strings.TrimSpace(referer) != "" && !originHeaderOK(r, referer, false) {
		return true, false
	}
	return true, true
}

// checkOrigin is the handler-level (legacy) check: a present
// Origin/Referer must be well-formed and same-host; absent headers
// pass here because some callers are safe methods (e.g. backup
// download) or non-browser clients. The strict absent-header rule for
// mutating cookie-authenticated /api requests lives centrally in
// apiGuard (hardening.go, KC-02), which runs before every handler.
func checkOrigin(r *http.Request) bool {
	present, ok := originVerdict(r)
	return !present || ok
}

// checkOriginStrict additionally requires at least one of
// Origin/Referer to be present. Browsers always send Origin on
// mutating fetch/form requests, so an origin-less mutating request
// carrying the session cookie is not a legitimate browser request.
func checkOriginStrict(r *http.Request) bool {
	present, ok := originVerdict(r)
	return present && ok
}

func (s *Server) rateLimitMoney(userID int64, route string) bool {
	const limit = 60 // per minute per user per route
	now := time.Now()
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	key := fmt.Sprintf("%d:%s", userID, route)
	cutoff := now.Add(-time.Minute)
	hits := s.moneyHits[key][:0]
	for _, t := range s.moneyHits[key] {
		if t.After(cutoff) {
			hits = append(hits, t)
		}
	}
	if len(hits) >= limit {
		s.moneyHits[key] = hits
		return false
	}
	s.moneyHits[key] = append(hits, now)
	return true
}

// moneyGuard applies origin + panic-freeze + rate-limit checks. Returns
// false after writing the error response. Every money route funnels
// through here, so a panic-frozen wallet (security2.go) cannot move
// money on any of them until the owner releases the freeze.
func (s *Server) moneyGuard(w http.ResponseWriter, r *http.Request, user *User, route string) bool {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return false
	}
	if s.walletFrozen(user.ID) {
		fail(w, 403, "your wallet is panic-frozen — release the freeze in Security settings before moving money")
		return false
	}
	if !s.rateLimitMoney(user.ID, route) {
		fail(w, 429, "too many requests, slow down")
		return false
	}
	return true
}

// idempotentReplay reports whether this money action already ran
// under the given idempotency key (so step-up is not re-burned).
func (s *Server) idempotentReplay(userID int64, route, key string) bool {
	if key == "" {
		return false
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM idempotency_keys
		WHERE user_id=? AND route=? AND key=?`, userID, route, key).Scan(&n)
	return n > 0
}

func idempotencyKey(r *http.Request, bodyKey string) string {
	if k := strings.TrimSpace(r.Header.Get("Idempotency-Key")); k != "" {
		return k
	}
	return strings.TrimSpace(bodyKey)
}

// moneyResult is what a money action returns; stored for idempotent replay.
type moneyResult struct {
	Status int
	Body   map[string]any
}

// runMoney executes fn inside one BEGIN IMMEDIATE transaction with
// idempotency. fn returns (result, httpStatus, errMessage): on errMessage
// the transaction rolls back and that error is sent (not stored). On success
// the result is stored under the key and replayed verbatim on repeats.
func (s *Server) runMoney(w http.ResponseWriter, r *http.Request, user *User, route, key string,
	fn func(tx *sql.Tx) (map[string]any, int, string)) {
	if key == "" || len(key) > 128 {
		fail(w, 400, "Idempotency-Key header is required for money actions")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not start transaction")
		return
	}
	defer tx.Rollback()
	fingerprint := requestFingerprint(r)
	var storedStatus int
	var storedBody, storedFingerprint string
	err = tx.QueryRow(`SELECT response_status,response_body,COALESCE(fingerprint,'') FROM idempotency_keys
		WHERE user_id=? AND route=? AND key=?`, user.ID, route, key).Scan(&storedStatus, &storedBody, &storedFingerprint)
	if err == nil {
		_ = tx.Rollback()
		// Same key, different request: never replay the first
		// response for a different contract/amount/outcome.
		// Legacy rows (empty fingerprint, pre-migration) still replay.
		if storedFingerprint != "" && storedFingerprint != fingerprint {
			fail(w, 409, "this idempotency key was already used for a different request — use a new key")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(storedStatus)
		_, _ = w.Write([]byte(storedBody))
		return
	}
	body, status, errMsg := fn(tx)
	if errMsg != "" {
		_ = tx.Rollback()
		fail(w, status, errMsg)
		return
	}
	encoded, _ := json.Marshal(body)
	if _, err := tx.Exec(`INSERT INTO idempotency_keys(user_id,route,key,response_status,response_body,fingerprint)
		VALUES(?,?,?,?,?,?)`, user.ID, route, key, status, string(encoded), fingerprint); err != nil {
		_ = tx.Rollback()
		fail(w, 500, "could not record idempotency key")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "transaction failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

// --- wallet endpoints ---

type walletView struct {
	AvailableKobo     int64          `json:"availableKobo"`
	EscrowHeldKobo    int64          `json:"escrowHeldKobo"`    // funded by me, in escrow
	EscrowEarningKobo int64          `json:"escrowEarningKobo"` // owed to me, in escrow
	PendingCashout    int64          `json:"pendingCashoutKobo"`
	TestMode          bool           `json:"testMode"`
	Fees              FeeSettings    `json:"fees"`
	History           []walletTx     `json:"history"`
	Page              int            `json:"page"`
	HasMore           bool           `json:"hasMore"`
	Cashouts          []cashout      `json:"cashouts"`
	Gates             moneyGatesView `json:"gates"` // deposit/cash-out eligibility (adminops.go)
}

type walletTx struct {
	ID           int64  `json:"id"`
	Reference    string `json:"reference"`
	Kind         string `json:"kind"`
	AmountKobo   int64  `json:"amountKobo"`
	FeeKobo      int64  `json:"feeKobo"`
	BalanceAfter int64  `json:"balanceAfterKobo"`
	ContractID   int64  `json:"contractId"`
	Memo         string `json:"memo"`
	CreatedAt    string `json:"createdAt"`
}

type cashout struct {
	ID             int64   `json:"id"`
	UserID         int64   `json:"userId"`
	User           string  `json:"user,omitempty"`
	Username       string  `json:"username,omitempty"`
	Email          string  `json:"email,omitempty"`
	AmountKobo     int64   `json:"amountKobo"`
	FeeKobo        int64   `json:"feeKobo"`
	NetKobo        int64   `json:"netKobo"`
	Status         string  `json:"status"`
	Reason         string  `json:"reason"`
	RiskFlags      string  `json:"riskFlags,omitempty"`
	ReviewedBy     string  `json:"reviewedBy,omitempty"`
	BankName       string  `json:"bankName,omitempty"`
	AccountLast4   string  `json:"accountLast4,omitempty"`
	TransferStatus string  `json:"transferStatus,omitempty"`
	EmailVerified  bool    `json:"emailVerified"`
	AccountAgeDays float64 `json:"accountAgeDays"`
	CreatedAt      string  `json:"createdAt"`
	UpdatedAt      string  `json:"updatedAt"`
}

func (s *Server) getWallet(w http.ResponseWriter, r *http.Request, user *User) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	const perPage = 20
	view := walletView{
		AvailableKobo: s.balance(userAccount(user.ID)),
		TestMode:      false,
		Fees:          s.feeSettings(),
		Page:          page,
		History:       []walletTx{},
		Cashouts:      []cashout{},
		Gates:         s.moneyGates(user.ID),
	}
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo-released_kobo-refunded_kobo),0) FROM contracts
		WHERE client_id=? AND status IN ('pending_acceptance','in_progress','delivered','disputed')`, user.ID).Scan(&view.EscrowHeldKobo)
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo-released_kobo-refunded_kobo),0) FROM contracts
		WHERE freelancer_id=? AND status IN ('pending_acceptance','in_progress','delivered','disputed')`, user.ID).Scan(&view.EscrowEarningKobo)
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM cashout_requests
		WHERE user_id=? AND status='pending'`, user.ID).Scan(&view.PendingCashout)
	rows, err := s.db.Query(`SELECT t.id,t.reference,t.kind,e.amount_kobo,t.fee_kobo,e.balance_after_kobo,
		COALESCE(t.contract_id,0),t.memo,t.created_at
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE e.account_id=? ORDER BY e.id DESC LIMIT ? OFFSET ?`,
		userAccount(user.ID), perPage+1, (page-1)*perPage)
	if err == nil {
		for rows.Next() {
			var t walletTx
			if rows.Scan(&t.ID, &t.Reference, &t.Kind, &t.AmountKobo, &t.FeeKobo, &t.BalanceAfter, &t.ContractID, &t.Memo, &t.CreatedAt) == nil {
				view.History = append(view.History, t)
			}
		}
		rows.Close()
	}
	if len(view.History) > perPage {
		view.HasMore = true
		view.History = view.History[:perPage]
	}
	if rows, err := s.db.Query(`SELECT id,user_id,amount_kobo,fee_kobo,status,reason,COALESCE(risk_flags,''),created_at,updated_at
		FROM cashout_requests WHERE user_id=? ORDER BY id DESC LIMIT 20`, user.ID); err == nil {
		for rows.Next() {
			var c cashout
			if rows.Scan(&c.ID, &c.UserID, &c.AmountKobo, &c.FeeKobo, &c.Status, &c.Reason, &c.RiskFlags, &c.CreatedAt, &c.UpdatedAt) == nil {
				c.NetKobo = c.AmountKobo - c.FeeKobo
				view.Cashouts = append(view.Cashouts, c)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, view)
}

const (
	depositMinKobo = 100 * 100
	cashoutMinKobo = 500 * 100
	priceMinKobo   = 500 * 100
	priceMaxKobo   = 1_000_000 * 100
)

func (s *Server) deposit(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "deposit") {
		return
	}
	var in struct {
		amountInput
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	amount, err := in.kobo()
	if err != nil || amount < depositMinKobo {
		fail(w, 400, "minimum deposit is ₦100")
		return
	}
	if paystackEnabled() {
		s.paystackWalletDeposit(w, r, user, amount)
		return
	}
	if os.Getenv("ALLOW_INTERNAL_DEPOSIT") != "true" {
		fail(w, 503, "payments are not enabled yet")
		return
	}
	ipHash, deviceHash := s.requestSignals(r)
	s.runMoney(w, r, user, "deposit", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			fees, err := s.feeSettingsTx(tx)
			if err != nil {
				return nil, 500, "fee settings unavailable"
			}
			fee := feeFromBps(amount, fees.DepositBps)
			txID, err := postLedger(tx, "deposit", user.ID, 0, amount, fee, "Money added", []ledgerEntry{
				{acctExternal, -amount},
				{userAccount(user.ID), amount - fee},
				{acctPlatform, fee},
			})
			if err != nil {
				return nil, 500, "deposit failed"
			}
			recordSignals(tx, user.ID, ipHash, deviceHash)
			return map[string]any{"ok": true, "amountKobo": amount, "feeKobo": fee,
				"netKobo": amount - fee, "balanceKobo": balanceTx(tx, userAccount(user.ID)),
				"reference": ledgerReferenceTx(tx, txID), "testMode": false}, 201, ""
		})
}

func (s *Server) createCashout(w http.ResponseWriter, r *http.Request, user *User) {
	_ = s.migrateBank()
	if !s.moneyGuard(w, r, user, "cashout") {
		return
	}
	var in struct {
		amountInput
		IdempotencyKey string `json:"idempotencyKey"`
		// Step-up (item 5): fresh TOTP code when 2FA is on, otherwise
		// the account password re-entered.
		Password      string `json:"password"`
		TwoFactorCode string `json:"twoFactorCode"`
		TOTPCode      string `json:"totpCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	amount, err := in.kobo()
	if err != nil || amount < cashoutMinKobo {
		fail(w, 400, "minimum cash-out is ₦500")
		return
	}
	key := idempotencyKey(r, in.IdempotencyKey)
	// An idempotent replay moves no money, so it must not demand (or
	// consume) a fresh step-up code; runMoney returns the stored result.
	var replay int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM idempotency_keys WHERE user_id=? AND route='cashout' AND key=?`,
		user.ID, key).Scan(&replay)
	if replay == 0 {
		// Eligibility pre-check (verified email, 24h account age,
		// velocity — adminops.go) so a gated request does not burn a
		// step-up code; the authoritative check stays inside the tx.
		if gates := s.moneyGates(user.ID); !gates.CashoutEligible {
			fail(w, 403, gates.CashoutBlockers[0])
			return
		}
		if paystackEnabled() {
			if bv, _, berr := s.bankAccountFor(user.ID); berr != nil || bv == nil {
				fail(w, 400, "add your bank account first so we can pay your cash-out")
				return
			}
		}
		// Balance pre-check so a doomed request does not burn a TOTP
		// time-step; the authoritative check stays inside runMoney's tx.
		if s.balance(userAccount(user.ID)) < amount {
			fail(w, 400, "insufficient balance")
			return
		}
		code := in.TwoFactorCode
		if code == "" {
			code = in.TOTPCode
		}
		if !s.checkStepUp(w, r, user, "wallet_cashout", in.Password, code) {
			return
		}
	}
	ipHash, deviceHash := s.requestSignals(r)
	s.runMoney(w, r, user, "cashout", key,
		func(tx *sql.Tx) (map[string]any, int, string) {
			recordSignals(tx, user.ID, ipHash, deviceHash)
			status, msg, riskFlags := checkCashoutGateTx(tx, user, amount, ipHash, deviceHash)
			if msg != "" {
				return nil, status, msg
			}
			fees, err := s.feeSettingsTx(tx)
			if err != nil {
				return nil, 500, "fee settings unavailable"
			}
			if amount <= fees.CashoutFlatKobo {
				return nil, 400, "cash-out must be larger than the fee"
			}
			if balanceTx(tx, userAccount(user.ID)) < amount {
				return nil, 400, "insufficient balance"
			}
			// Immutable destination snapshot (gap 2): copy the full
			// encrypted bank details + recipient onto the request so
			// a later bank-account edit cannot move this payout.
			var bankID int64
			var bankName, last4, bankCode, nameEnc, numEnc, recipient string
			berr := tx.QueryRow(`SELECT id,bank_name,account_last4,bank_code,account_name_enc,account_number_enc,recipient_code
				FROM bank_accounts WHERE user_id=?`, user.ID).
				Scan(&bankID, &bankName, &last4, &bankCode, &nameEnc, &numEnc, &recipient)
			if paystackEnabled() && (berr != nil || bankID == 0) {
				return nil, 400, "add your bank account first so we can pay your cash-out"
			}
			res, err := tx.Exec(`INSERT INTO cashout_requests(user_id,amount_kobo,fee_kobo,risk_flags,bank_account_id,bank_name,account_last4,
				bank_code,account_name_enc,account_number_enc,recipient_code) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
				user.ID, amount, fees.CashoutFlatKobo, riskFlags, bankID, bankName, last4,
				bankCode, nameEnc, numEnc, recipient)
			if err != nil {
				return nil, 500, "could not create cash-out"
			}
			id, _ := res.LastInsertId()
			txID, err := postLedger(tx, "cashout_reserve", user.ID, 0, amount, fees.CashoutFlatKobo,
				"Cash-out reserved", []ledgerEntry{
					{userAccount(user.ID), -amount},
					{acctPending, amount},
				})
			if err != nil {
				return nil, 400, "insufficient balance"
			}
			notifyAdminsTx(tx, user.ID, "cashout_request", user.Name+" requested a cash-out", id)
			emitOpsEvent(tx, "cashout_requested", 3, "cashout", opsEntityID(id), "cashout_pending", "lee_approval")
			return map[string]any{"ok": true, "id": id, "amountKobo": amount, "feeKobo": fees.CashoutFlatKobo,
				"netKobo": amount - fees.CashoutFlatKobo, "status": "pending", "riskFlags": riskFlags,
				"reference": ledgerReferenceTx(tx, txID), "testMode": false}, 201, ""
		})
}

func (s *Server) cancelCashout(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.moneyGuard(w, r, user, "cashout_cancel") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	_ = readJSON(r, &in)
	s.runMoney(w, r, user, "cashout_cancel", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var amount int64
			var status string
			if err := tx.QueryRow(`SELECT amount_kobo,status FROM cashout_requests WHERE id=? AND user_id=?`,
				id, user.ID).Scan(&amount, &status); err != nil {
				return nil, 404, "cash-out not found"
			}
			res, err := tx.Exec(`UPDATE cashout_requests SET status='cancelled',updated_at=datetime('now')
				WHERE id=? AND status='pending'`, id)
			if err != nil {
				return nil, 500, "could not cancel cash-out"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "cash-out is no longer pending"
			}
			txID, err := postLedger(tx, "cashout_cancel", user.ID, 0, amount, 0, "Cash-out cancelled, funds returned",
				[]ledgerEntry{{acctPending, -amount}, {userAccount(user.ID), amount}})
			if err != nil {
				return nil, 500, "refund failed"
			}
			return map[string]any{"ok": true, "id": id, "status": "cancelled",
				"reference": ledgerReferenceTx(tx, txID)}, 200, ""
		})
}

// --- admin money endpoints ---

func (s *Server) adminCashouts(w http.ResponseWriter, r *http.Request, user *User) {
	_ = s.migrateBank()
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	// Filters (item 14): status, q (name/username/email), flagged=1,
	// sort=oldest|newest|amount_desc|amount_asc, limit. Response stays a
	// plain array for existing clients; totals/audit live in
	// GET /api/admin/cashouts/summary (adminops.go).
	q := r.URL.Query()
	status := q.Get("status")
	if status == "" {
		status = "pending"
	}
	if status != "pending" && status != "approved" && status != "rejected" && status != "cancelled" && status != "refunded" && status != "all" {
		fail(w, 400, "status must be pending, approved, rejected, cancelled, refunded or all")
		return
	}
	search := strings.TrimSpace(q.Get("q"))
	if len(search) > 100 {
		fail(w, 400, "search too long")
		return
	}
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(search, "%", `\%`), "_", `\_`) + "%"
	order := "c.id DESC"
	switch q.Get("sort") {
	case "", "newest":
	case "oldest":
		order = "c.id ASC"
	case "amount_desc":
		order = "c.amount_kobo DESC, c.id DESC"
	case "amount_asc":
		order = "c.amount_kobo ASC, c.id DESC"
	default:
		fail(w, 400, "sort must be oldest, newest, amount_desc or amount_asc")
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	flaggedOnly := 0
	if q.Get("flagged") == "1" {
		flaggedOnly = 1
	}
	rows, err := s.db.Query(`SELECT c.id,c.user_id,u.name,u.username,u.email,c.amount_kobo,c.fee_kobo,
		c.status,c.reason,COALESCE(c.risk_flags,''),COALESCE(ru.name,''),u.email_verified,COALESCE(c.bank_name,''),COALESCE(c.account_last4,''),COALESCE(c.transfer_status,''),
		(julianday('now')-julianday(u.created_at)),c.created_at,c.updated_at
		FROM cashout_requests c JOIN users u ON u.id=c.user_id
		LEFT JOIN users ru ON ru.id=c.reviewed_by
		WHERE (?='all' OR c.status=?)
		  AND (?='' OR u.name LIKE ? ESCAPE '\' OR u.username LIKE ? ESCAPE '\' OR u.email LIKE ? ESCAPE '\')
		  AND (?=0 OR COALESCE(c.risk_flags,'')<>'')
		ORDER BY `+order+` LIMIT ?`,
		status, status, search, like, like, like, flaggedOnly, limit)
	if err != nil {
		fail(w, 500, "could not load cash-outs")
		return
	}
	defer rows.Close()
	out := []cashout{}
	for rows.Next() {
		var c cashout
		var verified int
		if rows.Scan(&c.ID, &c.UserID, &c.User, &c.Username, &c.Email, &c.AmountKobo, &c.FeeKobo,
			&c.Status, &c.Reason, &c.RiskFlags, &c.ReviewedBy, &verified, &c.BankName, &c.AccountLast4, &c.TransferStatus, &c.AccountAgeDays,
			&c.CreatedAt, &c.UpdatedAt) == nil {
			c.NetKobo = c.AmountKobo - c.FeeKobo
			c.EmailVerified = verified == 1
			out = append(out, c)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminReviewCashout(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if !s.moneyGuard(w, r, user, "cashout_review") {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Approve        bool   `json:"approve"`
		Reason         string `json:"reason"`
		IdempotencyKey string `json:"idempotencyKey"`
		Password       string `json:"password"`
		TotpCode       string `json:"totpCode"`
		TwoFactorCode  string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	// Dangerous (money payout): step-up, skipped on idempotent replay.
	if !s.idempotentReplay(user.ID, "cashout_review", idempotencyKey(r, in.IdempotencyKey)) &&
		!s.masterStepUp(w, r, user, "admin.cashout.review", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.Reason) > 500 {
		fail(w, 400, "reason must be at most 500 characters")
		return
	}
	if !in.Approve && in.Reason == "" {
		fail(w, 400, "a reason is required to reject a cash-out")
		return
	}
	s.runMoney(w, r, user, "cashout_review", idempotencyKey(r, in.IdempotencyKey),
		func(tx *sql.Tx) (map[string]any, int, string) {
			var ownerID, amount, fee int64
			if err := tx.QueryRow(`SELECT user_id,amount_kobo,fee_kobo FROM cashout_requests WHERE id=?`,
				id).Scan(&ownerID, &amount, &fee); err != nil {
				return nil, 404, "cash-out not found"
			}
			if ownerID == user.ID {
				// Separation of duties: an admin's own cash-out must be
				// reviewed by a different admin.
				return nil, 403, "you cannot review your own cash-out — another admin must do it"
			}
			newStatus := "approved"
			if !in.Approve {
				newStatus = "rejected"
			}
			res, err := tx.Exec(`UPDATE cashout_requests SET status=?,reason=?,reviewed_by=?,updated_at=datetime('now')
				WHERE id=? AND status='pending'`, newStatus, in.Reason, user.ID, id)
			if err != nil {
				return nil, 500, "could not review cash-out"
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, 409, "cash-out is no longer pending"
			}
			var txID int64
			if in.Approve {
				var err error
				if txID, err = postLedger(tx, "cashout_approve", user.ID, 0, amount, fee, "Cash-out approved ",
					[]ledgerEntry{{acctPending, -amount}, {acctPlatform, fee}, {acctPaidOut, amount - fee}}); err != nil {
					return nil, 500, "payout failed"
				}
				notifyTx(tx, ownerID, user.ID, "cashout_approved", "Your cash-out was approved", id)
			} else {
				var err error
				if txID, err = postLedger(tx, "cashout_reject", user.ID, 0, amount, 0, "Cash-out rejected: "+in.Reason,
					[]ledgerEntry{{acctPending, -amount}, {userAccount(ownerID), amount}}); err != nil {
					return nil, 500, "refund failed"
				}
				notifyTx(tx, ownerID, user.ID, "cashout_rejected", "Your cash-out was rejected: "+in.Reason, id)
			}
			recordAdminAuditTx(tx, user.ID, "cashout."+newStatus, "cashout", id,
				fmt.Sprintf("₦%d.%02d (fee ₦%d.%02d, ) for user %d. %s",
					amount/100, amount%100, fee/100, fee%100, ownerID, in.Reason))
			return map[string]any{"ok": true, "id": id, "status": newStatus,
				"reference": ledgerReferenceTx(tx, txID)}, 200, ""
		})
	// Admin approval is the payout trigger: attempt the Paystack
	// transfer now (idempotent reference). Failure leaves the cash-out
	// approved with transfer_status=failed for queue retry; the ledger
	// is never silently re-credited.
	if in.Approve && paystackEnabled() {
		var st, ts string
		if err := s.db.QueryRow(`SELECT status,COALESCE(transfer_status,'') FROM cashout_requests WHERE id=?`, id).Scan(&st, &ts); err == nil && st == "approved" && ts == "" {
			if tst, err := s.initiateCashoutTransfer(id); err != nil {
				s.recordAdminAudit(user.ID, "cashout.pay_failed", "cashout", id, err.Error(), r)
			} else {
				s.recordAdminAudit(user.ID, "cashout.pay", "cashout", id, "transfer status "+tst, r)
			}
		}
	}
}

func (s *Server) adminPlatformWallet(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	totals := map[string]int64{}
	rows, err := s.db.Query(`SELECT t.kind,COALESCE(SUM(t.fee_kobo),0) FROM ledger_transactions t
		WHERE t.fee_kobo>0 AND EXISTS(SELECT 1 FROM ledger_entries e WHERE e.tx_id=t.id AND e.account_id=? AND e.amount_kobo>0)
		  AND (?='' OR date(t.created_at)>=date(?)) AND (?='' OR date(t.created_at)<=date(?))
		GROUP BY t.kind`, acctPlatform, from, from, to, to)
	if err == nil {
		for rows.Next() {
			var kind string
			var total int64
			if rows.Scan(&kind, &total) == nil {
				totals[kind] = total
			}
		}
		rows.Close()
	}
	history := []walletTx{}
	if rows, err := s.db.Query(`SELECT t.id,t.reference,t.kind,e.amount_kobo,t.fee_kobo,e.balance_after_kobo,
		COALESCE(t.contract_id,0),t.memo,t.created_at
		FROM ledger_entries e JOIN ledger_transactions t ON t.id=e.tx_id
		WHERE e.account_id=? AND (?='' OR date(t.created_at)>=date(?)) AND (?='' OR date(t.created_at)<=date(?))
		ORDER BY e.id DESC LIMIT 100`, acctPlatform, from, from, to, to); err == nil {
		for rows.Next() {
			var t walletTx
			if rows.Scan(&t.ID, &t.Reference, &t.Kind, &t.AmountKobo, &t.FeeKobo, &t.BalanceAfter, &t.ContractID, &t.Memo, &t.CreatedAt) == nil {
				history = append(history, t)
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{
		"balanceKobo": s.balance(acctPlatform), "escrowKobo": s.balance(acctEscrow),
		"pendingCashoutKobo": s.balance(acctPending), "paidOutKobo": s.balance(acctPaidOut),
		"feeTotalsKobo": totals, "history": history, "fees": s.feeSettings(), "testMode": false,
	})
}

func (s *Server) adminFeeSettings(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	if r.Method == http.MethodGet {
		changes := []map[string]any{}
		if rows, err := s.db.Query(`SELECT c.id,u.name,c.old_values,c.new_values,c.created_at
			FROM fee_setting_changes c JOIN users u ON u.id=c.actor_id ORDER BY c.id DESC LIMIT 50`); err == nil {
			for rows.Next() {
				var id int64
				var actor, oldV, newV, created string
				if rows.Scan(&id, &actor, &oldV, &newV, &created) == nil {
					changes = append(changes, map[string]any{"id": id, "actor": actor,
						"old": json.RawMessage(oldV), "new": json.RawMessage(newV), "createdAt": created})
				}
			}
			rows.Close()
		}
		writeJSON(w, 200, map[string]any{"fees": s.feeSettings(), "changes": changes})
		return
	}
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	var in struct {
		FeeSettings
		Password      string `json:"password"`
		TotpCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	// Dangerous (platform-wide money config): step-up.
	if !s.masterStepUp(w, r, user, "admin.fees.update", in.Password, in.TotpCode, in.TwoFactorCode) {
		return
	}
	if in.CommissionBps < 0 || in.CommissionBps > 3000 || in.DepositBps < 0 || in.DepositBps > 3000 ||
		in.CashoutFlatKobo < 0 || in.CashoutFlatKobo > 10_000*100 ||
		in.FeaturedFlatKobo < 0 || in.FeaturedFlatKobo > 10_000*100 ||
		in.FeaturedDays < 1 || in.FeaturedDays > 90 {
		fail(w, 400, "percentages must be 0-30% and flat fees ₦0-₦10,000")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not update fees")
		return
	}
	defer tx.Rollback()
	old, err := s.feeSettingsTx(tx)
	if err != nil {
		fail(w, 500, "could not update fees")
		return
	}
	if _, err := tx.Exec(`UPDATE fee_settings SET commission_bps=?,deposit_bps=?,cashout_flat_kobo=?,
		featured_flat_kobo=?,featured_days=?,updated_at=datetime('now') WHERE id=1`,
		in.CommissionBps, in.DepositBps, in.CashoutFlatKobo, in.FeaturedFlatKobo, in.FeaturedDays); err != nil {
		fail(w, 500, "could not update fees")
		return
	}
	oldJSON, _ := json.Marshal(old)
	newJSON, _ := json.Marshal(in.FeeSettings)
	if _, err := tx.Exec(`INSERT INTO fee_setting_changes(actor_id,old_values,new_values) VALUES(?,?,?)`,
		user.ID, string(oldJSON), string(newJSON)); err != nil {
		fail(w, 500, "could not update fees")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not update fees")
		return
	}
	s.recordAdminAudit(user.ID, "fees.update", "fee_settings", 1,
		fmt.Sprintf("%s -> %s", oldJSON, newJSON), r)
	writeJSON(w, 200, map[string]any{"ok": true, "fees": in.FeeSettings})
}

func (s *Server) adminCheckBooks(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	var entrySum int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM ledger_entries`).Scan(&entrySum)
	problems := []string{}
	if entrySum != 0 {
		problems = append(problems, fmt.Sprintf("ledger entries sum to %d kobo, not zero", entrySum))
	}
	rows, err := s.db.Query(`SELECT a.id,a.balance_kobo,COALESCE((SELECT SUM(e.amount_kobo) FROM ledger_entries e WHERE e.account_id=a.id),0)
		FROM ledger_accounts a`)
	if err == nil {
		for rows.Next() {
			var id string
			var stored, computed int64
			if rows.Scan(&id, &stored, &computed) == nil {
				if stored != computed {
					problems = append(problems, fmt.Sprintf("account %s stored %d but ledger says %d", id, stored, computed))
				}
				if stored < 0 && id != acctExternal {
					problems = append(problems, fmt.Sprintf("account %s is negative (%d)", id, stored))
				}
			}
		}
		rows.Close()
	}
	// Per-transaction balance check.
	var unbalanced int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM (SELECT tx_id FROM ledger_entries GROUP BY tx_id HAVING SUM(amount_kobo)<>0)`).Scan(&unbalanced)
	if unbalanced > 0 {
		problems = append(problems, fmt.Sprintf("%d transactions do not balance", unbalanced))
	}
	writeJSON(w, 200, map[string]any{"ok": len(problems) == 0, "problems": problems,
		"platformKobo": s.balance(acctPlatform), "escrowKobo": s.balance(acctEscrow)})
}
