package app

// Traceable transaction references + invoice verification.
//
// (1) Every ledger_transactions row carries a unique, non-sequential
// reference "KC-TXN-<16 base32 chars>" (80 bits from crypto/rand).
// postLedger (money.go) is the single insert choke point for the
// ledger — verified: it holds the only INSERT INTO ledger_transactions
// in the codebase — so references are minted there, with a retry if
// the unique index ever reports a collision. Existing rows are
// backfilled by migrateTxnRefs. References are exposed in wallet
// history, wallet transaction search/CSV/statement, the admin platform
// wallet, and money-action responses, and can be looked up by their
// owner (actor or a user whose wallet entry the transaction touched)
// or by an admin.
//
// (2) Every s2_invoices row carries a random verify_token. The public
// page GET /verify/invoice/{number}/{token} (no auth) confirms an
// invoice is genuine, showing only number, issuer name, total, status
// and date — never the client email. The token is stored in plaintext
// (not just a hash) because the owner-facing API must be able to
// re-issue the verifyUrl and QR code at any time, not only at
// creation; the page reveals so little that a leaked token only lets
// someone confirm those five fields. Lookup is by invoice number with
// a constant-time token comparison, and an unknown number and a wrong
// token return the identical generic 404. GET
// /api/me/invoices/{id}/qr.svg (owner-only) returns an SVG QR code
// encoding the verify URL (PUBLIC_BASE_URL via baseURL, falling back
// to the request host).

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
)

// --- migrations (additive only) ---

func (s *Server) migrateTxnRefs() error {
	// ledger_transactions exists after migrateFreelance, s2_invoices
	// after migrateSocial2; migrate() calls this last.
	s.addColumn("ledger_transactions", "reference", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("s2_invoices", "verify_token", "TEXT NOT NULL DEFAULT ''")
	if err := s.backfillLedgerReferences(); err != nil {
		return err
	}
	if err := s.backfillInvoiceVerifyTokens(); err != nil {
		return err
	}
	_, err := s.db.Exec(`
CREATE UNIQUE INDEX IF NOT EXISTS idx_ledger_tx_reference
  ON ledger_transactions(reference);
CREATE UNIQUE INDEX IF NOT EXISTS idx_s2_invoices_verify_token
  ON s2_invoices(verify_token);
CREATE INDEX IF NOT EXISTS idx_s2_invoices_number
  ON s2_invoices(number);`)
	return err
}

func (s *Server) registerTxnRefRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me/transactions/{reference}", s.requireAuth(s.myTransactionByReference))
	mux.HandleFunc("GET /api/me/transactions/{reference}/qr.svg", s.requireAuth(s.transactionQRCodeSVG))
	mux.HandleFunc("GET /verify/transaction/{reference}", s.verifyTransactionPage)
	mux.HandleFunc("GET /api/admin/transactions/{reference}", s.requireAuth(s.adminTransactionByReference))
	mux.HandleFunc("GET /verify/invoice/{number}/{token}", s.verifyInvoicePage)
	mux.HandleFunc("GET /api/me/invoices/{id}/qr.svg", s.requireAuth(s.invoiceQRCodeSVG))
	s.registerVerifySectionRoutes(mux)
}

// --- transaction references ---

var txnReferenceRe = regexp.MustCompile(`^KC-TXN-[A-Z2-7]{16}$`)

// newTxnReference mints KC-TXN- + 16 base32 chars from 10 random bytes
// (80 bits, non-sequential, no timestamp or id embedded).
func newTxnReference() (string, error) {
	var raw [10]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "KC-TXN-" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:]), nil
}

// normalizeTxnReference accepts the full reference in any case, or the
// bare 16-char suffix, and returns the canonical form ("" if invalid).
func normalizeTxnReference(raw string) string {
	ref := strings.ToUpper(strings.TrimSpace(raw))
	if regexp.MustCompile(`^[A-Z2-7]{16}$`).MatchString(ref) {
		ref = "KC-TXN-" + ref
	}
	if !txnReferenceRe.MatchString(ref) {
		return ""
	}
	return ref
}

func isUniqueViolation(err error, column string) bool {
	return err != nil && strings.Contains(err.Error(),
		"UNIQUE constraint failed: "+column)
}

func (s *Server) backfillLedgerReferences() error {
	rows, err := s.db.Query(`SELECT id FROM ledger_transactions WHERE reference='' ORDER BY id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		for attempt := 0; ; attempt++ {
			ref, err := newTxnReference()
			if err != nil {
				return err
			}
			_, err = s.db.Exec(`UPDATE ledger_transactions SET reference=?
				WHERE id=? AND reference=''`, ref, id)
			if err == nil {
				break
			}
			if isUniqueViolation(err, "ledger_transactions.reference") && attempt < 8 {
				continue
			}
			return err
		}
	}
	return nil
}

// ledgerReferenceTx reads back the reference minted for txID inside the
// same transaction, for money-action responses. "" if unreadable.
func ledgerReferenceTx(tx *sql.Tx, txID int64) string {
	var ref string
	_ = tx.QueryRow(`SELECT reference FROM ledger_transactions WHERE id=?`, txID).Scan(&ref)
	return ref
}

// --- transaction lookup by reference ---

type txnDetailEntry struct {
	AccountID    string `json:"accountId"`
	AmountKobo   int64  `json:"amountKobo"`
	BalanceAfter int64  `json:"balanceAfterKobo"`
}

type txnDetail struct {
	ID           int64            `json:"id"`
	Reference    string           `json:"reference"`
	Kind         string           `json:"kind"`
	ActorID      int64            `json:"actorId"`
	ActorName    string           `json:"actorName,omitempty"`
	ContractID   int64            `json:"contractId"`
	GrossKobo    int64            `json:"grossKobo"`
	FeeKobo      int64            `json:"feeKobo"`
	Memo         string           `json:"memo"`
	CreatedAt    string           `json:"createdAt"`
	MyAmountKobo *int64           `json:"myAmountKobo,omitempty"`
	Entries      []txnDetailEntry `json:"entries"`
	TestMode     bool             `json:"testMode"`
	// Detail-card fields (owner view; contract parties only when the
	// caller is one of them).
	Status            string `json:"status"`
	MyBalanceAfterKobo *int64 `json:"myBalanceAfterKobo,omitempty"`
	ContractTitle     string `json:"contractTitle,omitempty"`
	ContractStatus    string `json:"contractStatus,omitempty"`
	ClientName        string `json:"clientName,omitempty"`
	FreelancerName    string `json:"freelancerName,omitempty"`
	VerifyURL         string `json:"verifyUrl,omitempty"`
}

// transactionByReference loads a transaction and its entries. The
// caller decides authorization; entries are filtered by the caller.
func (s *Server) transactionByReference(reference string) (txnDetail, error) {
	var d txnDetail
	d.Entries = []txnDetailEntry{}
	d.TestMode = true
	err := s.db.QueryRow(`SELECT t.id,t.reference,t.kind,t.actor_id,COALESCE(u.name,''),
		COALESCE(t.contract_id,0),t.gross_kobo,t.fee_kobo,t.memo,t.created_at
		FROM ledger_transactions t LEFT JOIN users u ON u.id=t.actor_id
		WHERE t.reference=?`, reference).
		Scan(&d.ID, &d.Reference, &d.Kind, &d.ActorID, &d.ActorName,
			&d.ContractID, &d.GrossKobo, &d.FeeKobo, &d.Memo, &d.CreatedAt)
	if err != nil {
		return d, err
	}
	rows, err := s.db.Query(`SELECT account_id,amount_kobo,balance_after_kobo
		FROM ledger_entries WHERE tx_id=? ORDER BY id`, d.ID)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var e txnDetailEntry
		if rows.Scan(&e.AccountID, &e.AmountKobo, &e.BalanceAfter) == nil {
			d.Entries = append(d.Entries, e)
		}
	}
	return d, rows.Err()
}

// myTransactionByReference is owner-only: the actor, or a user whose
// wallet account has an entry in the transaction. Anyone else gets
// the same 404 as an unknown reference, so existence is not confirmed
// to strangers. Other users' entry accounts are hidden from the
// response (system accounts and the caller's own entries are shown).
func (s *Server) myTransactionByReference(w http.ResponseWriter, r *http.Request, user *User) {
	ref := normalizeTxnReference(r.PathValue("reference"))
	if ref == "" {
		fail(w, 404, "transaction not found")
		return
	}
	d, err := s.transactionByReference(ref)
	if err != nil {
		fail(w, 404, "transaction not found")
		return
	}
	mine := userAccount(user.ID)
	owner := d.ActorID == user.ID
	var myAmount int64
	hasMyEntry := false
	visible := []txnDetailEntry{}
	for _, e := range d.Entries {
		if e.AccountID == mine {
			owner = true
			hasMyEntry = true
			myAmount += e.AmountKobo
			visible = append(visible, e)
		} else if !strings.HasPrefix(e.AccountID, "user:") {
			visible = append(visible, e)
		}
	}
	if !owner {
		fail(w, 404, "transaction not found")
		return
	}
	d.Entries = visible
	d.ActorName = "" // actor identity is admin-view detail
	d.Status = "completed" // ledger rows are posted, append-only
	if hasMyEntry {
		d.MyAmountKobo = &myAmount
		for _, e := range visible {
			if e.AccountID == mine {
				bal := e.BalanceAfter
				d.MyBalanceAfterKobo = &bal
			}
		}
	}
	if d.ContractID > 0 {
		var clientID, freelancerID int64
		if err := s.db.QueryRow(`SELECT c.title,c.status,c.client_id,c.freelancer_id,
			COALESCE(cu.name,''),COALESCE(fu.name,'')
			FROM contracts c
			LEFT JOIN users cu ON cu.id=c.client_id
			LEFT JOIN users fu ON fu.id=c.freelancer_id
			WHERE c.id=?`, d.ContractID).
			Scan(&d.ContractTitle, &d.ContractStatus, &clientID, &freelancerID,
				&d.ClientName, &d.FreelancerName); err != nil ||
			(user.ID != clientID && user.ID != freelancerID && !user.IsAdmin) {
			d.ContractTitle, d.ContractStatus, d.ClientName, d.FreelancerName = "", "", "", ""
		}
	}
	d.VerifyURL = s.baseURL(r) + "/verify/transaction/" + d.Reference
	writeJSON(w, 200, d)
}

// adminTransactionByReference shows the full transaction, all entries.
func (s *Server) adminTransactionByReference(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	ref := normalizeTxnReference(r.PathValue("reference"))
	if ref == "" {
		fail(w, 404, "transaction not found")
		return
	}
	d, err := s.transactionByReference(ref)
	if err != nil {
		fail(w, 404, "transaction not found")
		return
	}
	writeJSON(w, 200, d)
}

// --- invoice verification tokens ---

// newInvoiceVerifyToken returns a 32-char URL-safe random token
// (24 bytes / 192 bits).
func newInvoiceVerifyToken() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func (s *Server) backfillInvoiceVerifyTokens() error {
	// Repair any row left numberless by a crash between the invoice
	// INSERT and its number UPDATE, so its verify URL can be built.
	if _, err := s.db.Exec(`UPDATE s2_invoices
		SET number='KC-INV-'||strftime('%Y%m%d',created_at)||'-'||id
		WHERE number=''`); err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT id FROM s2_invoices WHERE verify_token='' ORDER BY id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		for attempt := 0; ; attempt++ {
			token, err := newInvoiceVerifyToken()
			if err != nil {
				return err
			}
			_, err = s.db.Exec(`UPDATE s2_invoices SET verify_token=?
				WHERE id=? AND verify_token=''`, token, id)
			if err == nil {
				break
			}
			if isUniqueViolation(err, "s2_invoices.verify_token") && attempt < 8 {
				continue
			}
			return err
		}
	}
	return nil
}

// ensureInvoiceVerifyToken lazily mints a token for a row that somehow
// has none (e.g. created before this migration in the same process),
// so verifyUrl/QR are never empty. Returns the token ("" on failure).
func (s *Server) ensureInvoiceVerifyToken(inv *s2Invoice) string {
	if inv.VerifyToken != "" {
		return inv.VerifyToken
	}
	for attempt := 0; attempt < 8; attempt++ {
		token, err := newInvoiceVerifyToken()
		if err != nil {
			return ""
		}
		res, err := s.db.Exec(`UPDATE s2_invoices SET verify_token=?
			WHERE id=? AND verify_token=''`, token, inv.ID)
		if err != nil {
			if isUniqueViolation(err, "s2_invoices.verify_token") {
				continue
			}
			return ""
		}
		if n, _ := res.RowsAffected(); n == 1 {
			inv.VerifyToken = token
			return token
		}
		// Someone else minted one first; read it back.
		_ = s.db.QueryRow(`SELECT verify_token FROM s2_invoices WHERE id=?`,
			inv.ID).Scan(&inv.VerifyToken)
		return inv.VerifyToken
	}
	return ""
}

// invoiceVerifyURL builds the public verification URL for an invoice,
// honouring PUBLIC_BASE_URL (baseURL) with request-host fallback.
func (s *Server) invoiceVerifyURL(r *http.Request, inv *s2Invoice) string {
	token := s.ensureInvoiceVerifyToken(inv)
	if token == "" || inv.Number == "" {
		return ""
	}
	return s.baseURL(r) + "/verify/invoice/" +
		url.PathEscape(inv.Number) + "/" + url.PathEscape(token)
}

// decorateInvoice fills the owner-facing verifyUrl field.
func (s *Server) decorateInvoice(r *http.Request, inv *s2Invoice) {
	inv.VerifyURL = s.invoiceVerifyURL(r, inv)
}

func formatNaira(kobo int64) string {
	sign := ""
	if kobo < 0 {
		sign, kobo = "-", -kobo
	}
	whole := fmt.Sprintf("%d", kobo/100)
	// Thousands separators.
	var grouped strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(c)
	}
	return fmt.Sprintf("%s₦%s.%02d", sign, grouped.String(), kobo%100)
}

// verifyInvoicePage is the public (no-auth) invoice verification page.
// It shows only number, issuer name, total, status and date. An
// unknown number and a wrong token produce the identical generic 404.
func (s *Server) verifyInvoicePage(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
	if !s.rateLimitAuth("invoice-verify:"+s.clientIP(r), 60, time.Minute) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(invoiceVerifyHTML("Too many requests",
			"<p>Please wait a minute and try again.</p>")))
		return
	}
	number := strings.TrimSpace(r.PathValue("number"))
	token := r.PathValue("token")
	// Constant-time-ish: hash both sides so the comparison itself does
	// not leak length or prefix information.
	tokenHash := sha256.Sum256([]byte(token))

	var issuer, status, createdAt string
	var totalKobo int64
	found := false
	if number != "" && len(number) <= 64 && token != "" && len(token) <= 128 {
		rows, err := s.db.Query(`SELECT i.verify_token,u.name,i.total_kobo,i.status,i.created_at
			FROM s2_invoices i JOIN users u ON u.id=i.user_id
			WHERE i.number=? LIMIT 5`, number)
		if err == nil {
			for rows.Next() {
				var stored, name, st, created string
				var total int64
				if rows.Scan(&stored, &name, &total, &st, &created) != nil {
					continue
				}
				storedHash := sha256.Sum256([]byte(stored))
				if stored != "" && subtle.ConstantTimeCompare(tokenHash[:], storedHash[:]) == 1 {
					issuer, status, createdAt, totalKobo, found = name, st, created, total, true
				}
			}
			rows.Close()
		}
	}
	if !found {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(invoiceVerifyHTML("Invoice not found",
			"<p>This invoice could not be verified. The number or verification link may be incorrect.</p>")))
		return
	}
	date := createdAt
	if len(date) >= 10 {
		date = date[:10]
	}
	esc := html.EscapeString
	body := `<p class="ok">✓ Genuine KudiCircle invoice</p><dl>` +
		`<dt>Invoice number</dt><dd>` + esc(number) + `</dd>` +
		`<dt>Issued by</dt><dd>` + esc(issuer) + `</dd>` +
		`<dt>Total</dt><dd>` + esc(formatNaira(totalKobo)) + `</dd>` +
		`<dt>Status</dt><dd>` + esc(status) + `</dd>` +
		`<dt>Date issued</dt><dd>` + esc(date) + `</dd></dl>` +
		`<p class="note">KudiCircle invoices are documents issued by their sender; ` +
		`this page only confirms the invoice exists with the details above.</p>`
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(invoiceVerifyHTML("Invoice verified", body)))
}

func invoiceVerifyHTML(title, body string) string {
	return `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width, initial-scale=1">` +
		`<meta name="robots" content="noindex, nofollow">` +
		`<title>` + html.EscapeString(title) + ` · KudiCircle</title>` +
		`<style>body{font-family:system-ui,sans-serif;margin:0;padding:2rem 1rem;` +
		`background:#f6f7f9;color:#14181f}main{max-width:28rem;margin:0 auto;background:#fff;` +
		`border:1px solid #e2e5ea;border-radius:1rem;padding:1.5rem}` +
		`h1{font-size:1.25rem;margin:0 0 1rem}.ok{color:#0a7d33;font-weight:600}` +
		`dl{display:grid;grid-template-columns:auto 1fr;gap:.5rem 1rem}` +
		`dt{color:#5a6270}dd{margin:0;font-weight:600;word-break:break-word}` +
		`.note{color:#5a6270;font-size:.875rem}</style></head><body><main>` +
		`<h1>` + html.EscapeString(title) + `</h1>` + body +
		`</main></body></html>`
}

// invoiceQRCodeSVG returns an owner-only SVG QR code encoding the
// invoice's public verify URL.
func (s *Server) invoiceQRCodeSVG(w http.ResponseWriter, r *http.Request, user *User) {
	inv, err := s2ScanInvoice(s.db.QueryRow(`SELECT `+s2InvoiceCols+
		` FROM s2_invoices WHERE id=? AND user_id=?`, pathID(r, "id"), user.ID))
	if err != nil {
		fail(w, 404, "invoice not found")
		return
	}
	verifyURL := s.invoiceVerifyURL(r, &inv)
	if verifyURL == "" {
		fail(w, 500, "could not build verification link")
		return
	}
	svg, err := qrCodeSVG(verifyURL)
	if err != nil {
		fail(w, 500, "could not generate QR code")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Content-Disposition", `inline; filename="invoice-qr.svg"`)
	_, _ = w.Write([]byte(svg))
}

// qrCodeSVG renders content as a QR code SVG (run-length merged rows,
// quiet zone included by the encoder's bitmap).
func qrCodeSVG(content string) (string, error) {
	return qrCodeSVGLabeled(content, "Verification QR code")
}

func qrCodeSVGLabeled(content, label string) (string, error) {
	qr, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return "", err
	}
	bitmap := qr.Bitmap()
	n := len(bitmap)
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" `+
		`width="256" height="256" role="img" aria-label="%s">`+
		`<title>%s</title>`+
		`<rect width="%d" height="%d" fill="#ffffff"/><path fill="#000000" d="`, n, n, html.EscapeString(label), html.EscapeString(label), n, n)
	for y, row := range bitmap {
		for x := 0; x < len(row); {
			if !row[x] {
				x++
				continue
			}
			start := x
			for x < len(row) && row[x] {
				x++
			}
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", start, y, x-start, x-start)
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

// --- public transaction verification + QR ---
// The reference itself is 80 random bits, so the verify URL is
// unguessable; the owner shares it deliberately (Share/WhatsApp/QR).
// The page shows only reference, kind, gross, fee, status and date —
// never parties, memo, balance or account details.

func (s *Server) verifyTransactionPage(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
	if !s.rateLimitAuth("txn-verify:"+s.clientIP(r), 60, time.Minute) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(invoiceVerifyHTML("Too many requests",
			"<p>Please wait a minute and try again.</p>")))
		return
	}
	ref := normalizeTxnReference(r.PathValue("reference"))
	var kind, createdAt string
	var gross, fee int64
	found := false
	if ref != "" {
		err := s.db.QueryRow(`SELECT kind,gross_kobo,fee_kobo,created_at
			FROM ledger_transactions WHERE reference=?`, ref).
			Scan(&kind, &gross, &fee, &createdAt)
		found = err == nil
	}
	if !found {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(invoiceVerifyHTML("Transaction not found",
			"<p>This transaction could not be verified. The reference or link may be incorrect.</p>")))
		return
	}
	date := createdAt
	if len(date) >= 10 {
		date = date[:10]
	}
	esc := html.EscapeString
	body := `<p class="ok">✓ Genuine KudiCircle transaction</p><dl>` +
		`<dt>Reference</dt><dd>` + esc(ref) + `</dd>` +
		`<dt>Type</dt><dd>` + esc(strings.ReplaceAll(kind, "_", " ")) + `</dd>` +
		`<dt>Amount</dt><dd>` + esc(formatNaira(gross)) + `</dd>` +
		`<dt>Fee</dt><dd>` + esc(formatNaira(fee)) + `</dd>` +
		`<dt>Status</dt><dd>completed</dd>` +
		`<dt>Date</dt><dd>` + esc(date) + `</dd></dl>` +
		`<p class="note">KudiCircle wallet money is currently in test mode; ` +
		`this page only confirms the transaction exists with the details above.</p>`
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(invoiceVerifyHTML("Transaction verified", body)))
}

// transactionQRCodeSVG returns an owner-only SVG QR encoding the
// public verify URL for one of the caller's transactions.
func (s *Server) transactionQRCodeSVG(w http.ResponseWriter, r *http.Request, user *User) {
	ref := normalizeTxnReference(r.PathValue("reference"))
	if ref == "" {
		fail(w, 404, "transaction not found")
		return
	}
	d, err := s.transactionByReference(ref)
	if err != nil {
		fail(w, 404, "transaction not found")
		return
	}
	owner := d.ActorID == user.ID
	for _, e := range d.Entries {
		if e.AccountID == userAccount(user.ID) {
			owner = true
		}
	}
	if !owner && !user.IsAdmin {
		fail(w, 404, "transaction not found")
		return
	}
	svg, err := qrCodeSVG(s.baseURL(r) + "/verify/transaction/" + ref)
	if err != nil {
		fail(w, 500, "could not generate QR code")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Content-Disposition", `inline; filename="transaction-qr.svg"`)
	_, _ = w.Write([]byte(svg))
}
