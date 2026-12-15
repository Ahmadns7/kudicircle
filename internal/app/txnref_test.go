package app

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTxnReferenceFormatAndUniqueness(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		ref, err := newTxnReference()
		if err != nil {
			t.Fatal(err)
		}
		if !txnReferenceRe.MatchString(ref) {
			t.Fatalf("reference %q does not match KC-TXN-<16 base32>", ref)
		}
		if seen[ref] {
			t.Fatalf("duplicate reference %q", ref)
		}
		seen[ref] = true
	}
	if got := normalizeTxnReference(" kc-txn-abcdefgh234567ab "); got != "KC-TXN-ABCDEFGH234567AB" {
		t.Fatalf("normalize lowercase = %q", got)
	}
	if got := normalizeTxnReference("ABCDEFGH234567AB"); got != "KC-TXN-ABCDEFGH234567AB" {
		t.Fatalf("normalize bare suffix = %q", got)
	}
	for _, bad := range []string{"", "KC-TXN-123", "KC-TXN-ABCDEFGH234567A8", "KC-TXN-ABCDEFGH234567A!", "../etc"} {
		if got := normalizeTxnReference(bad); got != "" {
			t.Fatalf("normalize(%q) = %q, want invalid", bad, got)
		}
	}
}

// Legacy rows (reference=” / verify_token=”) are backfilled with
// unique values and the unique indexes are (re)created.
func TestTxnRefBackfillLegacyRows(t *testing.T) {
	s, ts := newTestServer(t)
	owner := signup(t, ts, "owner@txnref.chat", "Owner") // first user = admin

	// Simulate a pre-migration database: no unique indexes, blank values.
	for _, stmt := range []string{
		`DROP INDEX idx_ledger_tx_reference`,
		`DROP INDEX idx_s2_invoices_verify_token`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := s.db.Exec(`INSERT INTO ledger_transactions(kind,actor_id,gross_kobo,memo,reference)
			VALUES('legacy',?,100,'old row','')`, owner.userID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO s2_invoices(user_id,number,client_name,total_kobo,verify_token)
			VALUES(?,?,'Legacy Client',5000,'')`, owner.userID, fmt.Sprintf("KC-INV-LEGACY-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	// One numberless legacy invoice (crash between insert and number update).
	if _, err := s.db.Exec(`INSERT INTO s2_invoices(user_id,number,client_name,total_kobo,verify_token)
		VALUES(?,'','Numberless',100,'')`, owner.userID); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateTxnRefs(); err != nil {
		t.Fatal(err)
	}
	// Idempotent second run.
	if err := s.migrateTxnRefs(); err != nil {
		t.Fatal(err)
	}

	rows, err := s.db.Query(`SELECT reference FROM ledger_transactions WHERE kind='legacy'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	refs := map[string]bool{}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			t.Fatal(err)
		}
		if !txnReferenceRe.MatchString(ref) {
			t.Fatalf("backfilled reference %q bad format", ref)
		}
		if refs[ref] {
			t.Fatalf("backfilled duplicate reference %q", ref)
		}
		refs[ref] = true
	}
	if len(refs) != 3 {
		t.Fatalf("backfilled %d references, want 3", len(refs))
	}

	var blankTokens, distinctTokens int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM s2_invoices WHERE verify_token=''`).Scan(&blankTokens)
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT verify_token) FROM s2_invoices`).Scan(&distinctTokens)
	if blankTokens != 0 || distinctTokens != 4 {
		t.Fatalf("invoice tokens: blank=%d distinct=%d, want 0/4", blankTokens, distinctTokens)
	}

	var blankNumbers int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM s2_invoices WHERE number=''`).Scan(&blankNumbers)
	if blankNumbers != 0 {
		t.Fatalf("%d invoices still numberless after backfill", blankNumbers)
	}

	// Unique index really enforces uniqueness now.
	var someRef string
	_ = s.db.QueryRow(`SELECT reference FROM ledger_transactions WHERE kind='legacy' LIMIT 1`).Scan(&someRef)
	if _, err := s.db.Exec(`INSERT INTO ledger_transactions(kind,actor_id,reference)
		VALUES('legacy',?,?)`, owner.userID, someRef); err == nil {
		t.Fatal("duplicate reference insert succeeded, unique index missing")
	}
}

func rawGetString(t *testing.T, url, cookie string) (int, http.Header, string) {
	t.Helper()
	code, header, body := rawGet(t, url, cookie)
	return code, header, string(body)
}

func TestTransactionReferenceSearchAuthorization(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@txnref.chat", "Admin") // first = admin
	owner := signup(t, ts, "owner@txnref.chat", "Owner")
	stranger := signup(t, ts, "stranger@txnref.chat", "Stranger")

	status, body := owner.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "10000"}, "txnref-deposit-1")
	if status != 201 {
		t.Fatalf("deposit: %d %v", status, body)
	}
	ref, _ := body["reference"].(string)
	if !txnReferenceRe.MatchString(ref) {
		t.Fatalf("deposit response reference = %q", ref)
	}
	// Idempotent replay returns the same reference, moves nothing.
	status, replay := owner.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "10000"}, "txnref-deposit-1")
	if status != 201 || replay["reference"] != ref {
		t.Fatalf("idempotent replay: %d %v, want same reference %s", status, replay, ref)
	}

	// Wallet history exposes the reference.
	status, wallet := owner.do("GET", "/api/wallet", nil, "")
	if status != 200 {
		t.Fatalf("wallet: %d %v", status, wallet)
	}
	history := wallet["history"].([]any)
	if len(history) != 1 || history[0].(map[string]any)["reference"] != ref {
		t.Fatalf("wallet history = %v, want one entry with reference %s", history, ref)
	}

	// CSV + statement + wallet search expose it too.
	if code, _, csvBody := rawGetString(t, ts.URL+"/api/wallet/transactions.csv", owner.cookie); code != 200 ||
		!strings.Contains(csvBody, "reference") || !strings.Contains(csvBody, ref) {
		t.Fatalf("csv: %d %q", code, csvBody)
	}
	month := time.Now().UTC().Format("2006-01")
	status, statement := owner.do("GET", "/api/wallet/statement?month="+month, nil, "")
	if status != 200 || len(statement["transactions"].([]any)) != 1 ||
		statement["transactions"].([]any)[0].(map[string]any)["reference"] != ref {
		t.Fatalf("statement: %d %v", status, statement)
	}
	status, search := owner.do("GET", "/api/wallet/transactions?q="+url.QueryEscape(ref), nil, "")
	if status != 200 || len(search["transactions"].([]any)) != 1 {
		t.Fatalf("wallet search by reference: %d %v", status, search)
	}

	// Owner search (actor + entry account) works, any case.
	status, detail := owner.do("GET", "/api/me/transactions/"+strings.ToLower(ref), nil, "")
	if status != 200 || detail["reference"] != ref || detail["kind"] != "deposit" {
		t.Fatalf("owner search: %d %v", status, detail)
	}
	if detail["myAmountKobo"].(float64) != 990000 { // ₦10,000 - 1% fee
		t.Fatalf("myAmountKobo = %v", detail["myAmountKobo"])
	}
	// Stranger gets 404 (existence not confirmed), admin route 403.
	if status, _ := stranger.do("GET", "/api/me/transactions/"+ref, nil, ""); status != 404 {
		t.Fatalf("stranger search = %d, want 404", status)
	}
	if status, _ := stranger.do("GET", "/api/admin/transactions/"+ref, nil, ""); status != 403 {
		t.Fatalf("stranger admin search = %d, want 403", status)
	}
	if status, _ := owner.do("GET", "/api/admin/transactions/"+ref, nil, ""); status != 403 {
		t.Fatalf("non-admin owner admin search = %d, want 403", status)
	}
	// Admin search works and shows all entries + actor name.
	status, adminDetail := admin.do("GET", "/api/admin/transactions/"+ref, nil, "")
	if status != 200 || adminDetail["reference"] != ref || adminDetail["actorName"] != "Owner" ||
		len(adminDetail["entries"].([]any)) != 3 {
		t.Fatalf("admin search: %d %v", status, adminDetail)
	}
	// Unknown / malformed references are 404 for everyone.
	if status, _ := owner.do("GET", "/api/me/transactions/KC-TXN-AAAAAAAAAAAAAA22", nil, ""); status != 404 {
		t.Fatalf("unknown reference = %d, want 404", status)
	}
	if status, _ := admin.do("GET", "/api/admin/transactions/not-a-ref", nil, ""); status != 404 {
		t.Fatalf("malformed reference = %d, want 404", status)
	}

	// Entry-account owner who is NOT the actor can still search:
	// admin-acted transaction crediting the owner's wallet.
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	txID, err := postLedger(tx, "admin_adjustment", admin.userID, 0, 50000, 0,
		"Goodwill credit", []ledgerEntry{{acctExternal, -50000}, {userAccount(owner.userID), 50000}})
	if err != nil {
		t.Fatal(err)
	}
	creditRef := ledgerReferenceTx(tx, txID)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if !txnReferenceRe.MatchString(creditRef) {
		t.Fatalf("postLedger reference = %q", creditRef)
	}
	status, detail = owner.do("GET", "/api/me/transactions/"+creditRef, nil, "")
	if status != 200 || detail["myAmountKobo"].(float64) != 50000 {
		t.Fatalf("entry-owner search: %d %v", status, detail)
	}
	// The other user's account id must not leak in the owner view:
	// deposit entries visible to owner exclude no user entries here,
	// but the credit view must not contain a stranger user account.
	for _, e := range detail["entries"].([]any) {
		acct := e.(map[string]any)["accountId"].(string)
		if strings.HasPrefix(acct, "user:") && acct != userAccount(owner.userID) {
			t.Fatalf("owner view leaked other user account %s", acct)
		}
	}
	if status, _ := stranger.do("GET", "/api/me/transactions/"+creditRef, nil, ""); status != 404 {
		t.Fatalf("stranger credit search = %d, want 404", status)
	}

	// Admin platform wallet history carries references.
	status, platform := admin.do("GET", "/api/admin/platform-wallet", nil, "")
	if status != 200 {
		t.Fatalf("platform wallet: %d %v", status, platform)
	}
	found := false
	for _, h := range platform["history"].([]any) {
		if h.(map[string]any)["reference"] == ref {
			found = true
		}
	}
	if !found {
		t.Fatalf("platform wallet history lacks deposit reference %s: %v", ref, platform["history"])
	}
}

func TestInvoiceVerifyPageAndQR(t *testing.T) {
	t.Setenv("PUBLIC_BASE_URL", "https://kudicircle.example")
	_, ts := newTestServer(t)
	issuer := signup(t, ts, "issuer@txnref.chat", "Issuer Name")
	other := signup(t, ts, "other@txnref.chat", "Other")

	status, inv := issuer.do("POST", "/api/me/invoices", map[string]any{
		"clientName":  "Acme Ltd",
		"clientEmail": "secret-client@acme.example",
		"status":      "sent",
		"items": []any{
			map[string]any{"description": "Landing page", "quantity": 1, "unit": "150000"},
		},
	}, "")
	if status != 201 {
		t.Fatalf("create invoice: %d %v", status, inv)
	}
	invID := int64(inv["id"].(float64))
	number := inv["number"].(string)
	verifyURL, _ := inv["verifyUrl"].(string)
	if !strings.HasPrefix(verifyURL, "https://kudicircle.example/verify/invoice/"+number+"/") {
		t.Fatalf("verifyUrl = %q, want PUBLIC_BASE_URL based", verifyURL)
	}
	if _, leaked := inv["verifyToken"]; leaked {
		t.Fatalf("invoice response leaks verifyToken field: %v", inv)
	}
	verifyPath := strings.TrimPrefix(verifyURL, "https://kudicircle.example")

	// List + get carry the same verifyUrl.
	status, list := issuer.do("GET", "/api/me/invoices", nil, "")
	if status != 200 || list["invoices"].([]any)[0].(map[string]any)["verifyUrl"] != verifyURL {
		t.Fatalf("list verifyUrl: %d %v", status, list)
	}
	status, got := issuer.do("GET", fmt.Sprintf("/api/me/invoices/%d", invID), nil, "")
	if status != 200 || got["verifyUrl"] != verifyURL {
		t.Fatalf("get verifyUrl: %d %v", status, got)
	}

	// Public page, no auth: shows number/issuer/total/status/date,
	// never the client email.
	code, header, page := rawGetString(t, ts.URL+verifyPath, "")
	if code != 200 {
		t.Fatalf("verify page = %d: %s", code, page)
	}
	if ct := header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("verify page content-type = %q", ct)
	}
	for _, want := range []string{number, "Issuer Name", "₦150,000.00", "sent",
		time.Now().UTC().Format("2006-01-02")} {
		if !strings.Contains(page, want) {
			t.Fatalf("verify page missing %q: %s", want, page)
		}
	}
	if strings.Contains(page, "secret-client@acme.example") || strings.Contains(page, "Acme Ltd") {
		t.Fatalf("verify page leaks client details: %s", page)
	}

	// Bad token and unknown number: identical generic 404.
	badPath := "/verify/invoice/" + number + "/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	codeBad, _, pageBad := rawGetString(t, ts.URL+badPath, "")
	codeUnknown, _, pageUnknown := rawGetString(t, ts.URL+"/verify/invoice/KC-INV-20000101-999/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "")
	if codeBad != 404 || codeUnknown != 404 || pageBad != pageUnknown {
		t.Fatalf("bad token %d / unknown %d, pages equal=%v", codeBad, codeUnknown, pageBad == pageUnknown)
	}
	if strings.Contains(pageBad, number) {
		t.Fatalf("404 page confirms invoice number: %s", pageBad)
	}

	// QR SVG: owner-only, image/svg+xml.
	qrPath := fmt.Sprintf("/api/me/invoices/%d/qr.svg", invID)
	code, header, svg := rawGetString(t, ts.URL+qrPath, issuer.cookie)
	if code != 200 {
		t.Fatalf("qr = %d: %s", code, svg)
	}
	if ct := header.Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("qr content-type = %q, want image/svg+xml", ct)
	}
	if !strings.HasPrefix(svg, "<svg ") || !strings.Contains(svg, "<path ") ||
		!strings.Contains(svg, "viewBox=") {
		t.Fatalf("qr body is not an SVG QR: %.200s", svg)
	}
	if strings.Contains(svg, verifyPath) {
		t.Fatal("qr svg embeds the verify URL as text")
	}
	if code, _, _ := rawGetString(t, ts.URL+qrPath, other.cookie); code != 404 {
		t.Fatalf("stranger qr = %d, want 404", code)
	}
	if code, _, _ := rawGetString(t, ts.URL+qrPath, ""); code != 401 {
		t.Fatalf("anonymous qr = %d, want 401", code)
	}
}
