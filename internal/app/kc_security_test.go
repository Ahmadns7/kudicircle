package app

// KC-01 (Paystack admin release/refund parity + durable pending /
// idempotent reconciliation) and KC-02 (strict Origin/Referer for
// mutating cookie-authenticated /api requests). Paystack is always
// stubbed via paystackBaseURL; no real calls, no prod DB.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const kcPassword = "mango-tractor-42" // signup() fixture password

type kcStub struct {
	mu        sync.Mutex
	postCount int
	getCount  int
	// postRefund writes the POST /refund response; entered (if set)
	// is signalled before responding, for the concurrency test.
	postRefund func(w http.ResponseWriter)
	getRefunds func(w http.ResponseWriter)
	entered    chan struct{}
}

func (st *kcStub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		st.mu.Lock()
		if r.Method == http.MethodPost && r.URL.Path == "/refund" {
			st.postCount++
		}
		if r.Method == http.MethodGet && r.URL.Path == "/refund" {
			st.getCount++
		}
		st.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/refund":
			if st.entered != nil {
				st.entered <- struct{}{}
			}
			if st.postRefund != nil {
				st.postRefund(w)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true,
				"data": map[string]any{"status": "processed"}})
		case r.Method == http.MethodGet && r.URL.Path == "/refund":
			if st.getRefunds != nil {
				st.getRefunds(w)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "data": []any{}})
		default:
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": false, "message": "not found"})
		}
	})
}

func (st *kcStub) counts() (posts, gets int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.postCount, st.getCount
}

type kcFixture struct {
	s                         *Server
	ts                        *httptest.Server
	admin, client, freelancer *testClient
	contractID                int64
	reference                 string
	stub                      *kcStub
}

func kcSetup(t *testing.T, paymentStatus, contractStatus string) *kcFixture {
	t.Helper()
	s, ts := newTestServer(t)
	t.Setenv("PAYSTACK_ENABLED", "true")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_test_kc01")
	stub := &kcStub{}
	mock := httptest.NewServer(stub.handler())
	t.Cleanup(mock.Close)
	old := paystackBaseURL
	paystackBaseURL = mock.URL
	t.Cleanup(func() { paystackBaseURL = old })

	f := &kcFixture{s: s, ts: ts, stub: stub, reference: "kc_esc_kc01_test"}
	f.admin = signup(t, ts, "admin@kc.chat", "Admin")
	makeAdmin(t, s, f.admin)
	f.client = signup(t, ts, "client@kc.chat", "Client")
	f.freelancer = signup(t, ts, "free@kc.chat", "Freelancer")
	if err := s.migratePaystack(); err != nil {
		t.Fatal(err)
	}
	res, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status)
		VALUES('service',?,?,'KC contract',100000,500,?)`, f.client.userID, f.freelancer.userID, contractStatus)
	if err != nil {
		t.Fatal(err)
	}
	f.contractID, _ = res.LastInsertId()
	if _, err := s.db.Exec(`INSERT INTO paystack_payments(reference,contract_id,client_id,freelancer_id,amount_kobo,fee_kobo,status)
		VALUES(?,?,?,?,100000,5000,?)`, f.reference, f.contractID, f.client.userID, f.freelancer.userID, paymentStatus); err != nil {
		t.Fatal(err)
	}
	// Mirror confirmPaystackFunding: escrow actually holds the money,
	// so postLedger's balance guard can pass on release/refund.
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := postLedger(tx, "paystack_escrow_fund", f.client.userID, f.contractID, 100000, 0,
		"Escrow funded via Paystack "+f.reference,
		[]ledgerEntry{{acctExternal, -100000}, {acctEscrow, 100000}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return f
}

// kcDo is testClient.do plus explicit headers; by default it sends a
// same-origin Origin like a browser fetch. Pass headers=nil for the
// browser default, or a map to override ("" value deletes the header).
func (f *kcFixture) kcDo(c *testClient, method, path string, payload any, headers map[string]string) (int, map[string]any) {
	f.sT().Helper()
	var reader io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, f.ts.URL+path, reader)
	if err != nil {
		f.sT().Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", f.ts.URL)
	if c != nil && c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.sT().Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

// sT reaches the *testing.T stashed on a fixture client.
func (f *kcFixture) sT() *testing.T { return f.admin.t }

func (f *kcFixture) adminPath(action string) string {
	return "/api/admin/payments/" + f.reference + "/" + action
}

func kcPayload() map[string]any {
	return map[string]any{"reason": "dispute reviewed, evidence checked", "password": kcPassword}
}

func (f *kcFixture) scalar(query string, args ...any) int64 {
	var n int64
	if err := f.s.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.sT().Fatalf("scalar %q: %v", query, err)
	}
	return n
}

func (f *kcFixture) paymentField(col string) string {
	var v string
	if err := f.s.db.QueryRow(`SELECT `+col+` FROM paystack_payments WHERE reference=?`, f.reference).Scan(&v); err != nil {
		f.sT().Fatal(err)
	}
	return v
}

func TestKC01AdminReleaseGuardsAndSuccess(t *testing.T) {
	f := kcSetup(t, "disputed", "disputed")

	if code, _ := f.kcDo(f.client, "POST", f.adminPath("release"), kcPayload(), nil); code != 403 {
		t.Fatalf("non-admin release: %d, want 403", code)
	}
	if code, _ := f.kcDo(f.admin, "POST", f.adminPath("release"),
		map[string]any{"password": kcPassword}, nil); code != 400 {
		t.Fatalf("missing reason: %d, want 400", code)
	}
	if code, body := f.kcDo(f.admin, "POST", f.adminPath("release"),
		map[string]any{"reason": "checked"}, nil); code != 403 || body["stepUpRequired"] != true {
		t.Fatalf("missing step-up: %d %v, want 403 stepUpRequired", code, body)
	}
	if code, _ := f.kcDo(f.admin, "POST", f.adminPath("release"), kcPayload(),
		map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("cross-origin: %d, want 403", code)
	}
	if code, _ := f.kcDo(f.admin, "POST", f.adminPath("release"), kcPayload(),
		map[string]string{"Origin": ""}); code != 403 {
		t.Fatalf("origin-less cookie request: %d, want 403 (KC-02)", code)
	}
	if got := f.paymentField("status"); got != "disputed" {
		t.Fatalf("guards moved payment: status=%s", got)
	}

	code, body := f.kcDo(f.admin, "POST", f.adminPath("release"), kcPayload(), nil)
	if code != 200 || body["status"] != "released" {
		t.Fatalf("release: %d %v", code, body)
	}
	if got := f.paymentField("admin_action_state"); got != "done" {
		t.Fatalf("admin_action_state=%q, want done", got)
	}
	var cStatus string
	var released, refunded int64
	if err := f.s.db.QueryRow(`SELECT status,released_kobo,refunded_kobo FROM contracts WHERE id=?`,
		f.contractID).Scan(&cStatus, &released, &refunded); err != nil {
		t.Fatal(err)
	}
	if cStatus != "resolved" || released != 100000 || refunded != 0 {
		t.Fatalf("contract after release: %s released=%d refunded=%d", cStatus, released, refunded)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_release' AND contract_id=?`, f.contractID); n != 1 {
		t.Fatalf("release ledger rows=%d, want 1", n)
	}
	var detail string
	if err := f.s.db.QueryRow(`SELECT detail FROM admin_audit_log WHERE action='paystack.release'`).Scan(&detail); err != nil {
		t.Fatalf("audit row: %v", err)
	}
	if !strings.Contains(detail, f.reference) || !strings.Contains(detail, "evidence checked") {
		t.Fatalf("audit detail lacks reference/reason: %q", detail)
	}
	// Replay: idempotent, no double ledger / contract kobo.
	code, body = f.kcDo(f.admin, "POST", f.adminPath("release"), kcPayload(), nil)
	if code != 200 || body["alreadyReleased"] != true {
		t.Fatalf("replay: %d %v", code, body)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_release'`); n != 1 {
		t.Fatalf("ledger after replay=%d, want 1", n)
	}
	if n := f.scalar(`SELECT released_kobo FROM contracts WHERE id=?`, f.contractID); n != 100000 {
		t.Fatalf("released_kobo after replay=%d, want 100000", n)
	}
	// Opposite action on settled payment: 409, nothing moves.
	if code, _ := f.kcDo(f.admin, "POST", f.adminPath("refund"), kcPayload(), nil); code != 409 {
		t.Fatalf("refund after release: %d, want 409", code)
	}
	if posts, _ := f.stub.counts(); posts != 0 {
		t.Fatalf("release/refund-after-release called Paystack %d times, want 0", posts)
	}
}

func TestKC01AdminRefundSuccessAndReplay(t *testing.T) {
	f := kcSetup(t, "funded", "in_progress")
	code, body := f.kcDo(f.admin, "POST", f.adminPath("refund"), kcPayload(), nil)
	if code != 200 || body["status"] != "refunded" {
		t.Fatalf("refund: %d %v", code, body)
	}
	if posts, _ := f.stub.counts(); posts != 1 {
		t.Fatalf("Paystack refund POSTs=%d, want 1", posts)
	}
	var cStatus string
	var refunded int64
	if err := f.s.db.QueryRow(`SELECT status,refunded_kobo FROM contracts WHERE id=?`,
		f.contractID).Scan(&cStatus, &refunded); err != nil {
		t.Fatal(err)
	}
	if cStatus != "cancelled" || refunded != 100000 {
		t.Fatalf("contract after refund: %s refunded=%d", cStatus, refunded)
	}
	code, body = f.kcDo(f.admin, "POST", f.adminPath("refund"), kcPayload(), nil)
	if code != 200 || body["alreadyRefunded"] != true {
		t.Fatalf("refund replay: %d %v", code, body)
	}
	if posts, _ := f.stub.counts(); posts != 1 {
		t.Fatalf("Paystack refund POSTs after replay=%d, want 1", posts)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_refund'`); n != 1 {
		t.Fatalf("refund ledger rows=%d, want 1", n)
	}
}

func TestKC01RefundExternalSuccessLocalFailureReconciles(t *testing.T) {
	f := kcSetup(t, "funded", "in_progress")
	// External refund exists on retry's read-only check.
	f.stub.getRefunds = func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": true,
			"data": []any{map[string]any{"status": "processed", "amount": 100000,
				"transaction_reference": f.reference}}})
	}
	var failLocal atomic.Bool
	failLocal.Store(true)
	paystackAdminCompleteHook = func() error {
		if failLocal.Load() {
			return errors.New("simulated local completion failure")
		}
		return nil
	}
	t.Cleanup(func() { paystackAdminCompleteHook = nil })

	code, body := f.kcDo(f.admin, "POST", f.adminPath("refund"), kcPayload(), nil)
	if code != 502 || body["adminActionState"] != "pending" {
		t.Fatalf("desync response: %d %v, want 502 pending", code, body)
	}
	if got := f.paymentField("status"); got != "funded" {
		t.Fatalf("payment status after local failure=%s, want funded (pending intent)", got)
	}
	if got := f.paymentField("admin_action_state"); got != "pending" {
		t.Fatalf("admin_action_state=%q, want pending", got)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ops_events WHERE type='paystack_admin_desync' AND severity=3 AND entity_id=?`, f.reference); n < 1 {
		t.Fatalf("sev3 paystack_admin_desync ops events=%d, want >=1", n)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_refund'`); n != 0 {
		t.Fatalf("ledger rows before reconcile=%d, want 0", n)
	}

	failLocal.Store(false)
	code, body = f.kcDo(f.admin, "POST", f.adminPath("refund"), kcPayload(), nil)
	if code != 200 || body["status"] != "refunded" {
		t.Fatalf("reconcile retry: %d %v", code, body)
	}
	if posts, _ := f.stub.counts(); posts != 1 {
		t.Fatalf("Paystack refund POSTs=%d, want exactly 1 across desync+retry", posts)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_refund'`); n != 1 {
		t.Fatalf("ledger rows after reconcile=%d, want 1", n)
	}
	if n := f.scalar(`SELECT refunded_kobo FROM contracts WHERE id=?`, f.contractID); n != 100000 {
		t.Fatalf("refunded_kobo after reconcile=%d, want 100000", n)
	}
}

func TestKC01RefundConcurrentDoubleSubmitSingleExternalCall(t *testing.T) {
	f := kcSetup(t, "funded", "in_progress")
	release := make(chan struct{})
	f.stub.entered = make(chan struct{}, 4)
	f.stub.postRefund = func(w http.ResponseWriter) {
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"status": true,
			"data": map[string]any{"status": "processed"}})
	}
	type result struct {
		code int
		body map[string]any
	}
	first := make(chan result, 1)
	go func() {
		code, body := f.kcDo(f.admin, "POST", f.adminPath("refund"), kcPayload(), nil)
		first <- result{code, body}
	}()
	select {
	case <-f.stub.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("first refund never reached Paystack stub")
	}
	// Second submit while the first is mid-external-call: the claim
	// is fresh, read-only check shows no refund yet => 409, and it
	// must not POST a second refund.
	code, body := f.kcDo(f.admin, "POST", f.adminPath("refund"), kcPayload(), nil)
	if code != 409 || body["adminActionState"] != "pending" {
		t.Fatalf("concurrent second submit: %d %v, want 409 pending", code, body)
	}
	close(release)
	select {
	case res := <-first:
		if res.code != 200 || res.body["status"] != "refunded" {
			t.Fatalf("first refund: %d %v", res.code, res.body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("first refund never completed")
	}
	if posts, _ := f.stub.counts(); posts != 1 {
		t.Fatalf("Paystack refund POSTs=%d, want exactly 1", posts)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_refund'`); n != 1 {
		t.Fatalf("ledger rows=%d, want 1", n)
	}
}

func TestKC01AlreadyRefundedAndDefinitiveRejection(t *testing.T) {
	// Stale pending + Paystack says already refunded on re-drive.
	f := kcSetup(t, "funded", "in_progress")
	if _, err := f.s.db.Exec(`UPDATE paystack_payments SET admin_action='refund',
		admin_action_reason='earlier decision',admin_action_by=?,admin_action_state='pending',
		admin_action_at=datetime('now','-1 hour') WHERE reference=?`, f.admin.userID, f.reference); err != nil {
		t.Fatal(err)
	}
	f.stub.postRefund = func(w http.ResponseWriter) {
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": false,
			"message": "Transaction already refunded"})
	}
	code, body := f.kcDo(f.admin, "POST", f.adminPath("refund"), kcPayload(), nil)
	if code != 200 || body["status"] != "refunded" {
		t.Fatalf("already-refunded reconcile: %d %v", code, body)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_refund'`); n != 1 {
		t.Fatalf("ledger rows=%d, want 1", n)
	}

	// Definitive 4xx rejection: claim marked failed, fresh retry works.
	f2 := kcSetup(t, "funded", "in_progress")
	f2.stub.postRefund = func(w http.ResponseWriter) {
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": false,
			"message": "Refund amount exceeds available balance"})
	}
	if code, _ := f2.kcDo(f2.admin, "POST", f2.adminPath("refund"), kcPayload(), nil); code != 502 {
		t.Fatalf("rejected refund: %d, want 502", code)
	}
	if got := f2.paymentField("admin_action_state"); got != "failed" {
		t.Fatalf("admin_action_state=%q, want failed", got)
	}
	f2.stub.postRefund = nil
	if code, body := f2.kcDo(f2.admin, "POST", f2.adminPath("refund"), kcPayload(), nil); code != 200 || body["status"] != "refunded" {
		t.Fatalf("retry after rejection: %d %v", code, body)
	}
	if n := f2.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_refund'`); n != 1 {
		t.Fatalf("ledger rows=%d, want 1", n)
	}
}

func TestKC01ReconcilePendingLoopEntryPoint(t *testing.T) {
	f := kcSetup(t, "funded", "in_progress")
	if _, err := f.s.db.Exec(`UPDATE paystack_payments SET admin_action='release',
		admin_action_reason='loop reconcile',admin_action_by=?,admin_action_state='pending',
		admin_action_at=datetime('now','-1 hour') WHERE reference=?`, f.admin.userID, f.reference); err != nil {
		t.Fatal(err)
	}
	done, err := f.s.reconcilePaystackAdminPending()
	if err != nil || done != 1 {
		t.Fatalf("reconcilePaystackAdminPending: done=%d err=%v", done, err)
	}
	if got := f.paymentField("status"); got != "released" {
		t.Fatalf("status=%s, want released", got)
	}
	if done, _ := f.s.reconcilePaystackAdminPending(); done != 0 {
		t.Fatalf("second reconcile done=%d, want 0 (idempotent)", done)
	}
	if n := f.scalar(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='paystack_escrow_release'`); n != 1 {
		t.Fatalf("ledger rows=%d, want 1", n)
	}
}

func TestKC02OriginMatrix(t *testing.T) {
	f := kcSetup(t, "funded", "in_progress")
	posts := map[string]any{"body": "kc02 probe"}

	// Cookie + neither Origin nor Referer => 403.
	if code, _ := f.kcDo(f.admin, "POST", "/api/posts", posts, map[string]string{"Origin": ""}); code != 403 {
		t.Fatalf("cookie, no origin/referer: %d, want 403", code)
	}
	// Malformed Origin values => 403.
	for _, bad := range []string{"null", "not a url", "https://evil.example", "ftp://x", "https://user@" + strings.TrimPrefix(f.ts.URL, "http://")} {
		if code, _ := f.kcDo(f.admin, "POST", "/api/posts", posts, map[string]string{"Origin": bad}); code != 403 {
			t.Fatalf("cookie, Origin %q: %d, want 403", bad, code)
		}
	}
	// Cross-origin Referer (even with same-origin Origin) => 403.
	if code, _ := f.kcDo(f.admin, "POST", "/api/posts", posts,
		map[string]string{"Referer": "https://evil.example/page"}); code != 403 {
		t.Fatalf("cross-origin referer: %d, want 403", code)
	}
	// Same-origin Origin passes the guard (handler decides status).
	if code, _ := f.kcDo(f.admin, "POST", "/api/posts", posts, nil); code == 403 {
		t.Fatalf("same-origin Origin blocked: %d", code)
	}
	// Referer-only same-origin passes.
	if code, _ := f.kcDo(f.admin, "POST", "/api/posts", posts,
		map[string]string{"Origin": "", "Referer": f.ts.URL + "/feed"}); code == 403 {
		t.Fatalf("same-origin Referer-only blocked: %d", code)
	}
	// GET unaffected by origin rule.
	if code, _ := f.kcDo(f.admin, "GET", "/api/posts", nil,
		map[string]string{"Origin": "https://evil.example"}); code == 403 {
		t.Fatalf("cross-origin GET blocked by guard: %d", code)
	}
	// No cookie: origin-less mutating request reaches the handler
	// (login answers 401 for bad credentials, not 403). Choice:
	// no ambient authority to ride; login CSRF bounded by captcha/
	// lockout/SameSite. Present cross-origin is still blocked.
	if code, _ := f.kcDo(nil, "POST", "/api/auth/login",
		map[string]any{"email": "nobody@kc.chat", "password": "wrong-password"},
		map[string]string{"Origin": ""}); code == 403 {
		t.Fatalf("origin-less login blocked: %d, want handler response", code)
	}
	if code, _ := f.kcDo(nil, "POST", "/api/auth/login",
		map[string]any{"email": "nobody@kc.chat", "password": "wrong-password"},
		map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("cross-origin login: %d, want 403", code)
	}
}

func TestKC02MachineRoutesExemptButAuthenticated(t *testing.T) {
	f := kcSetup(t, "funded", "in_progress")
	f.s.telegramToken = "test-token"
	f.s.telegramSecret = "test-secret"

	// Telegram webhook: cookie + no Origin reaches handler; wrong
	// secret still rejected, right secret accepted.
	if code, _ := f.kcDo(f.admin, "POST", "/api/telegram/webhook",
		map[string]any{"update_id": 1},
		map[string]string{"Origin": "", "X-Telegram-Bot-Api-Secret-Token": "wrong"}); code != 403 {
		t.Fatalf("telegram webhook wrong secret: %d, want 403", code)
	}
	if code, body := f.kcDo(f.admin, "POST", "/api/telegram/webhook",
		map[string]any{"update_id": 987001},
		map[string]string{"Origin": "", "X-Telegram-Bot-Api-Secret-Token": "test-secret"}); code != 200 || body["ok"] != true {
		t.Fatalf("telegram webhook right secret, no origin: %d %v", code, body)
	}

	// Paystack webhook (outside /api/): bad signature rejected by
	// handler, good signature accepted, origin-less either way.
	raw := []byte(`{"event":"charge.success","data":{"reference":"unknown-ref"}}`)
	req, _ := http.NewRequest("POST", f.ts.URL+"/webhooks/paystack", bytes.NewReader(raw))
	req.Header.Set("Cookie", f.admin.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("paystack webhook bad signature: %d, want 400", res.StatusCode)
	}
	mac := hmac.New(sha512.New, []byte("sk_test_kc01"))
	mac.Write(raw)
	req, _ = http.NewRequest("POST", f.ts.URL+"/webhooks/paystack", bytes.NewReader(raw))
	req.Header.Set("Cookie", f.admin.cookie)
	req.Header.Set("x-paystack-signature", hex.EncodeToString(mac.Sum(nil)))
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("paystack webhook good signature, no origin: %d, want 200", res.StatusCode)
	}
}

func TestKC02OriginHostNormalization(t *testing.T) {
	cases := []struct {
		host, origin, referer string
		want                  bool
	}{
		{"example.com", "https://example.com", "", true},
		{"example.com:443", "https://example.com", "", true}, // default port, proxied Host
		{"example.com", "https://example.com:443", "", true}, // default port in Origin
		{"example.com:8080", "http://example.com:8080", "", true},
		{"example.com", "http://example.com:8080", "", false}, // non-default port must match
		{"example.com:8080", "http://example.com", "", false},
		{"EXAMPLE.com", "https://example.com", "", true},
		{"example.com", "https://sub.example.com", "", false},
		{"example.com", "https://example.com/path", "", false}, // Origin carries no path
		{"example.com", "", "https://example.com/feed?x=1", true},
		{"example.com", "https://example.com", "https://evil.example/", false},
		{"example.com", "", "", false}, // strict: neither present
		{"[::1]:8080", "http://[::1]:8080", "", true},
		{"example.com", "https://example.com:99999", "", false}, // malformed port
	}
	for _, tc := range cases {
		r := httptest.NewRequest("POST", "/api/posts", nil)
		r.Host = tc.host
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.referer != "" {
			r.Header.Set("Referer", tc.referer)
		}
		if got := checkOriginStrict(r); got != tc.want {
			t.Errorf("host=%q origin=%q referer=%q: strict=%v, want %v",
				tc.host, tc.origin, tc.referer, got, tc.want)
		}
		// X-Forwarded-Host must never rescue a cross-origin Origin.
		r.Header.Set("X-Forwarded-Host", "evil.example")
		if tc.origin == "https://evil.example" && checkOriginStrict(r) {
			t.Errorf("X-Forwarded-Host spoof accepted")
		}
	}
}

// Regression: pre-KC-01 paystack_payments (no admin_action* columns)
// must migrate cleanly — the pending index must be created only
// after addColumn, or the whole migration aborts on existing DBs.
func TestKCPaystackMigrateExistingTable(t *testing.T) {
	s, _ := newTestServer(t)
	if _, err := s.db.Exec(`DROP TABLE IF EXISTS paystack_payments;
		CREATE TABLE paystack_payments(
		 id INTEGER PRIMARY KEY AUTOINCREMENT,
		 reference TEXT NOT NULL UNIQUE,
		 contract_id INTEGER NOT NULL, client_id INTEGER NOT NULL,
		 freelancer_id INTEGER NOT NULL, amount_kobo INTEGER NOT NULL,
		 fee_kobo INTEGER NOT NULL DEFAULT 0,
		 currency TEXT NOT NULL DEFAULT 'NGN',
		 status TEXT NOT NULL DEFAULT 'pending',
		 authorization_url TEXT NOT NULL DEFAULT '',
		 channel TEXT NOT NULL DEFAULT '',
		 dispute_reason TEXT NOT NULL DEFAULT '',
		 created_at TEXT NOT NULL DEFAULT (datetime('now')),
		 updated_at TEXT NOT NULL DEFAULT (datetime('now')))`); err != nil {
		t.Fatal(err)
	}
	if err := s.migratePaystack(); err != nil {
		t.Fatalf("migrate existing table: %v", err)
	}
	if err := s.migratePaystack(); err != nil {
		t.Fatalf("migrate again (idempotent): %v", err)
	}
	rows, err := s.db.Query(`PRAGMA table_info(paystack_payments)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil {
			cols[name] = true
		}
	}
	for _, want := range []string{"admin_action", "admin_action_reason", "admin_action_by", "admin_action_at", "admin_action_state"} {
		if !cols[want] {
			t.Errorf("missing column %s after migration", want)
		}
	}
	if n, err := s.reconcilePaystackAdminPending(); err != nil || n != 0 {
		t.Errorf("reconcile on migrated empty table = %d, %v; want 0, nil", n, err)
	}
}
