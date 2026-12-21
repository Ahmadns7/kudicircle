package app

// Admin escrow dashboard: admin-only gate (incl. group admins),
// summary/list/detail, release/refund/freeze/unfreeze transitions,
// step-up, idempotent + double-action safety, audit entries.

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

const escrowAdminPassword = "mango-tractor-42" // signup() password

// escrowFixture builds admin + client + freelancer and one funded
// ₦5,000 contract (pending_acceptance, escrow holds 500000 kobo).
func escrowFixture(t *testing.T) (s *Server, admin, client, freelancer *testClient, contractID int64) {
	t.Helper()
	s, ts := newTestServer(t)
	admin = signup(t, ts, "admin@test.chat", "Admin") // first user = admin
	client = signup(t, ts, "client@test.chat", "Client")
	freelancer = signup(t, ts, "free@test.chat", "Freelancer")
	serviceID := makeFreelancerWithService(t, freelancer, "5000")
	if status, body := client.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "10000"}, "esc-dep-1"); status != 201 {
		t.Fatalf("deposit: %d %v", status, body)
	}
	status, body := client.do("POST", fmt.Sprintf("/api/services/%d/hire", serviceID),
		map[string]any{}, "esc-hire-1")
	if status != 201 {
		t.Fatalf("hire: %d %v", status, body)
	}
	contractID = int64(body["contractId"].(float64))
	if got := balanceOf(t, s, acctEscrow); got != 500000 {
		t.Fatalf("escrow balance = %d, want 500000", got)
	}
	return s, admin, client, freelancer, contractID
}

func escrowAction(c *testClient, contractID int64, action, reason, idem string) (int, map[string]any) {
	return c.do("POST", fmt.Sprintf("/api/admin/escrow/%d/%s", contractID, action),
		map[string]any{"reason": reason, "password": escrowAdminPassword}, idem)
}

func auditCount(t *testing.T, s *Server, action string, contractID int64) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM admin_audit_log
		WHERE action=? AND target_type='contract' AND target_id=?`,
		action, contractID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func ledgerTxCount(t *testing.T, s *Server, contractID int64) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM ledger_transactions WHERE contract_id=?`,
		contractID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAdminEscrowNonAdminAndGroupAdminForbidden(t *testing.T) {
	s, admin, client, _, contractID := escrowFixture(t)

	// A group admin (scoped role only, is_admin=0) must get 403
	// everywhere, exactly like any other non-admin.
	groupAdmin := signup(t, admin.server, "gadmin@test.chat", "Group Admin")
	res, err := s.db.Exec(`INSERT INTO groups(name,description,owner_id) VALUES('G','',?)`, admin.userID)
	if err != nil {
		t.Fatal(err)
	}
	gid, _ := res.LastInsertId()
	if _, err := s.db.Exec(`INSERT INTO group_members(group_id,user_id) VALUES(?,?)`, gid, groupAdmin.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO s2_group_roles(group_id,user_id,role,granted_by)
		VALUES(?,?,'admin',?)`, gid, groupAdmin.userID, admin.userID); err != nil {
		t.Fatal(err)
	}

	for _, c := range []*testClient{client, groupAdmin} {
		for _, path := range []string{
			"/api/admin/escrow/summary",
			"/api/admin/escrow",
			fmt.Sprintf("/api/admin/escrow/%d", contractID),
		} {
			if status, body := c.do("GET", path, nil, ""); status != 403 {
				t.Fatalf("non-admin GET %s = %d %v, want 403", path, status, body)
			}
		}
		for _, action := range []string{"release", "refund", "freeze", "unfreeze"} {
			if status, body := escrowAction(c, contractID, action, "trying", "esc-forbidden-"+action); status != 403 {
				t.Fatalf("non-admin %s = %d %v, want 403", action, status, body)
			}
		}
	}
	// Nothing moved and no audit rows were written for the attempts.
	if got := balanceOf(t, s, acctEscrow); got != 500000 {
		t.Fatalf("escrow balance after forbidden attempts = %d, want 500000", got)
	}
	var audits int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM admin_audit_log WHERE action LIKE 'escrow.%'`).Scan(&audits)
	if audits != 0 {
		t.Fatalf("escrow audit rows = %d, want 0", audits)
	}
}

func TestAdminEscrowSummaryListDetail(t *testing.T) {
	_, admin, client, freelancer, contractID := escrowFixture(t)

	status, body := admin.do("GET", "/api/admin/escrow/summary", nil, "")
	if status != 200 || body["testMode"] != false {
		t.Fatalf("summary: %d %v", status, body)
	}
	held := body["held"].(map[string]any)
	if held["count"].(float64) != 1 || held["amountKobo"].(float64) != 500000 {
		t.Fatalf("held bucket = %v, want 1 / 500000", held)
	}
	if body["disputed"].(map[string]any)["count"].(float64) != 0 {
		t.Fatalf("disputed bucket = %v, want 0", body["disputed"])
	}
	if body["escrowAccountKobo"].(float64) != 500000 {
		t.Fatalf("escrowAccountKobo = %v, want 500000", body["escrowAccountKobo"])
	}

	// List: held filter, search by party and by contract id.
	status, body = admin.do("GET", "/api/admin/escrow?status=held&q=Freelancer", nil, "")
	if status != 200 || body["total"].(float64) != 1 {
		t.Fatalf("list held: %d %v", status, body)
	}
	row := body["contracts"].([]any)[0].(map[string]any)
	if int64(row["contractId"].(float64)) != contractID || row["escrowState"] != "held" {
		t.Fatalf("list row = %v", row)
	}
	if row["client"].(map[string]any)["id"].(float64) != float64(client.userID) ||
		row["freelancer"].(map[string]any)["id"].(float64) != float64(freelancer.userID) {
		t.Fatalf("list parties = %v / %v", row["client"], row["freelancer"])
	}
	if row["reference"] == "" || row["canRelease"] != true || row["canFreeze"] != true {
		t.Fatalf("list row reference/actions = %v", row)
	}
	if _, body = admin.do("GET", fmt.Sprintf("/api/admin/escrow?q=%d", contractID), nil, ""); body["total"].(float64) != 1 {
		t.Fatalf("search by contract id: %v", body)
	}
	if _, body = admin.do("GET", "/api/admin/escrow?status=disputed", nil, ""); body["total"].(float64) != 0 {
		t.Fatalf("disputed list: %v", body)
	}
	if status, _ := admin.do("GET", "/api/admin/escrow?status=bogus", nil, ""); status != 400 {
		t.Fatalf("bogus status filter = %d, want 400", status)
	}

	// Detail: contract, ledger with references + entries, timeline.
	status, body = admin.do("GET", fmt.Sprintf("/api/admin/escrow/%d", contractID), nil, "")
	if status != 200 {
		t.Fatalf("detail: %d %v", status, body)
	}
	ledger := body["ledger"].([]any)
	if len(ledger) != 1 {
		t.Fatalf("ledger txns = %d, want 1 (escrow_fund)", len(ledger))
	}
	tx := ledger[0].(map[string]any)
	if tx["kind"] != "escrow_fund" || tx["reference"] == "" || len(tx["entries"].([]any)) != 2 {
		t.Fatalf("ledger tx = %v", tx)
	}
	if ref, _ := tx["reference"].(string); strings.HasPrefix(ref, "KC-TXN-") && len(ref) != len("KC-TXN-")+16 {
		t.Fatalf("reference %q is not KC-TXN-<16>", ref)
	}
	if len(body["timeline"].([]any)) < 2 {
		t.Fatalf("timeline = %v", body["timeline"])
	}
	if status, _ := admin.do("GET", "/api/admin/escrow/999999", nil, ""); status != 404 {
		t.Fatalf("missing contract detail = %d, want 404", status)
	}
}

func TestAdminEscrowFreezeBlocksReleaseThenUnfreezeRelease(t *testing.T) {
	s, admin, _, freelancer, contractID := escrowFixture(t)

	// Step-up is enforced: no password -> 403 stepUpRequired.
	status, body := admin.do("POST", fmt.Sprintf("/api/admin/escrow/%d/freeze", contractID),
		map[string]any{"reason": "fraud check"}, "esc-freeze-nostep")
	if status != 403 || body["stepUpRequired"] != true {
		t.Fatalf("freeze without step-up = %d %v, want 403 stepUpRequired", status, body)
	}
	// Reason is required to freeze.
	if status, _ := escrowAction(admin, contractID, "freeze", "", "esc-freeze-noreason"); status != 400 {
		t.Fatalf("freeze without reason = %d, want 400", status)
	}

	status, body = escrowAction(admin, contractID, "freeze", "fraud check", "esc-freeze-1")
	if status != 200 || body["frozen"] != true {
		t.Fatalf("freeze: %d %v", status, body)
	}
	// Double freeze (new key) -> 409.
	if status, _ := escrowAction(admin, contractID, "freeze", "again", "esc-freeze-2"); status != 409 {
		t.Fatalf("double freeze = %d, want 409", status)
	}
	// Release while frozen -> 409, no ledger posting.
	before := ledgerTxCount(t, s, contractID)
	status, body = escrowAction(admin, contractID, "release", "", "esc-release-frozen")
	if status != 409 || !strings.Contains(body["error"].(string), "frozen") {
		t.Fatalf("release while frozen = %d %v, want 409 frozen", status, body)
	}
	if got := ledgerTxCount(t, s, contractID); got != before {
		t.Fatalf("frozen release posted ledger: %d -> %d", before, got)
	}

	// Unfreeze, then release pays freelancer minus 5% commission.
	if status, body := escrowAction(admin, contractID, "unfreeze", "cleared", "esc-unfreeze-1"); status != 200 || body["frozen"] != false {
		t.Fatalf("unfreeze: %d %v", status, body)
	}
	status, body = escrowAction(admin, contractID, "release", "", "esc-release-1")
	if status != 200 || body["status"] != "completed" ||
		body["commissionKobo"].(float64) != 25000 || body["freelancerNetKobo"].(float64) != 475000 {
		t.Fatalf("release: %d %v", status, body)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != 475000 {
		t.Fatalf("freelancer balance = %d, want 475000", got)
	}
	if got := balanceOf(t, s, acctEscrow); got != 0 {
		t.Fatalf("escrow balance = %d, want 0", got)
	}

	// Idempotent replay of the same release returns the stored result.
	if status, body := escrowAction(admin, contractID, "release", "", "esc-release-1"); status != 200 || body["status"] != "completed" {
		t.Fatalf("release replay: %d %v", status, body)
	}
	// A second release with a fresh key -> 409 and NO double posting.
	before = ledgerTxCount(t, s, contractID)
	if status, _ := escrowAction(admin, contractID, "release", "", "esc-release-2"); status != 409 {
		t.Fatalf("double release = %d, want 409", status)
	}
	if status, _ := escrowAction(admin, contractID, "refund", "too late", "esc-refund-late"); status != 409 {
		t.Fatalf("refund after release = %d, want 409", status)
	}
	if got := ledgerTxCount(t, s, contractID); got != before {
		t.Fatalf("double action posted ledger: %d -> %d", before, got)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != 475000 {
		t.Fatalf("freelancer balance after double action = %d, want 475000", got)
	}

	// Audit: one row per successful action.
	for action, want := range map[string]int{
		"escrow.freeze": 1, "escrow.unfreeze": 1, "escrow.release": 1, "escrow.refund": 0,
	} {
		if got := auditCount(t, s, action, contractID); got != want {
			t.Fatalf("audit %s = %d, want %d", action, got, want)
		}
	}
}

func TestAdminEscrowRefundHeldAndFrozen(t *testing.T) {
	s, admin, client, _, contractID := escrowFixture(t)
	clientBefore := balanceOf(t, s, userAccount(client.userID))

	// Freeze first: refund is still allowed (safe direction) and
	// clears the freeze as it settles.
	if status, _ := escrowAction(admin, contractID, "freeze", "hold", "esc-r-freeze"); status != 200 {
		t.Fatalf("freeze = %d", status)
	}
	if status, _ := escrowAction(admin, contractID, "refund", "", "esc-r-noreason"); status != 400 {
		t.Fatalf("refund without reason = %d, want 400", status)
	}
	status, body := escrowAction(admin, contractID, "refund", "client asked, work not started", "esc-r-1")
	if status != 200 || body["status"] != "cancelled" || body["refundedKobo"].(float64) != 500000 {
		t.Fatalf("refund: %d %v", status, body)
	}
	if got := balanceOf(t, s, userAccount(client.userID)); got != clientBefore+500000 {
		t.Fatalf("client balance = %d, want %d", got, clientBefore+500000)
	}
	if got := balanceOf(t, s, acctEscrow); got != 0 {
		t.Fatalf("escrow balance = %d, want 0", got)
	}
	// Double refund -> 409, no double posting.
	before := ledgerTxCount(t, s, contractID)
	if status, _ := escrowAction(admin, contractID, "refund", "again", "esc-r-2"); status != 409 {
		t.Fatalf("double refund = %d, want 409", status)
	}
	if got := ledgerTxCount(t, s, contractID); got != before {
		t.Fatalf("double refund posted ledger: %d -> %d", before, got)
	}
	if got := auditCount(t, s, "escrow.refund", contractID); got != 1 {
		t.Fatalf("audit escrow.refund = %d, want 1", got)
	}
	// Summary now shows it under refunded, not held/frozen.
	_, body = admin.do("GET", "/api/admin/escrow/summary", nil, "")
	if body["refunded"].(map[string]any)["amountKobo"].(float64) != 500000 ||
		body["held"].(map[string]any)["count"].(float64) != 0 ||
		body["frozen"].(map[string]any)["count"].(float64) != 0 {
		t.Fatalf("summary after refund = %v", body)
	}
}

func TestAdminEscrowDisputeQueueResolve(t *testing.T) {
	s, admin, client, freelancer, contractID := escrowFixture(t)
	// Move to in_progress then dispute (client side).
	if status, body := freelancer.do("POST", fmt.Sprintf("/api/contracts/%d/accept", contractID),
		map[string]any{}, ""); status != 200 {
		t.Fatalf("accept: %d %v", status, body)
	}
	if status, body := client.do("POST", fmt.Sprintf("/api/contracts/%d/dispute", contractID),
		map[string]any{"reason": "work is not as agreed"}, ""); status != 200 {
		t.Fatalf("dispute: %d %v", status, body)
	}

	// Dispute queue: summary + list filter.
	_, body := admin.do("GET", "/api/admin/escrow/summary", nil, "")
	if d := body["disputed"].(map[string]any); d["count"].(float64) != 1 || d["amountKobo"].(float64) != 500000 {
		t.Fatalf("disputed bucket = %v", d)
	}
	_, body = admin.do("GET", "/api/admin/escrow?status=disputed", nil, "")
	rows := body["contracts"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["escrowState"] != "disputed" {
		t.Fatalf("dispute queue = %v", body)
	}

	// Resolving a dispute requires a written reason.
	if status, _ := escrowAction(admin, contractID, "release", "", "esc-d-noreason"); status != 400 {
		t.Fatalf("dispute release without reason = %d, want 400", status)
	}
	// Resolve by refund: status resolved, client repaid, audit written.
	clientBefore := balanceOf(t, s, userAccount(client.userID))
	status, body := escrowAction(admin, contractID, "refund", "delivery did not match scope", "esc-d-refund")
	if status != 200 || body["status"] != "resolved" {
		t.Fatalf("dispute refund: %d %v", status, body)
	}
	if got := balanceOf(t, s, userAccount(client.userID)); got != clientBefore+500000 {
		t.Fatalf("client balance = %d, want %d", got, clientBefore+500000)
	}
	var resolution string
	_ = s.db.QueryRow(`SELECT resolution FROM contracts WHERE id=?`, contractID).Scan(&resolution)
	if resolution != "delivery did not match scope" {
		t.Fatalf("resolution = %q", resolution)
	}
	if got := auditCount(t, s, "escrow.refund", contractID); got != 1 {
		t.Fatalf("audit escrow.refund = %d, want 1", got)
	}
	// Settled: further actions 409.
	if status, _ := escrowAction(admin, contractID, "release", "flip", "esc-d-flip"); status != 409 {
		t.Fatalf("release after resolve = %d, want 409", status)
	}
}

func TestAdminEscrowDisputeResolveRelease(t *testing.T) {
	s, admin, client, freelancer, contractID := escrowFixture(t)
	if status, _ := freelancer.do("POST", fmt.Sprintf("/api/contracts/%d/accept", contractID),
		map[string]any{}, ""); status != 200 {
		t.Fatalf("accept = %d", status)
	}
	if status, _ := client.do("POST", fmt.Sprintf("/api/contracts/%d/dispute", contractID),
		map[string]any{"reason": "late"}, ""); status != 200 {
		t.Fatalf("dispute = %d", status)
	}
	status, body := escrowAction(admin, contractID, "release", "work was delivered as agreed", "esc-dr-1")
	if status != 200 || body["status"] != "resolved" || body["freelancerNetKobo"].(float64) != 475000 {
		t.Fatalf("dispute release: %d %v", status, body)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != 475000 {
		t.Fatalf("freelancer balance = %d, want 475000", got)
	}
	if got := auditCount(t, s, "escrow.release", contractID); got != 1 {
		t.Fatalf("audit escrow.release = %d, want 1", got)
	}
}

func TestAdminEscrowSplitExportAndSearchEscape(t *testing.T) {
	s, admin, client, freelancer, contractID := escrowFixture(t)

	// Wildcard search must match literally, not everything.
	if status, body := admin.do("GET", "/api/admin/escrow?q=%25", nil, ""); status != 200 || body["total"].(float64) != 0 {
		t.Fatalf("wildcard search: %d %v", status, body)
	}
	// Split extremes rejected, nothing moves.
	for _, share := range []int64{0, 500000, 600000} {
		status, body := admin.do("POST", fmt.Sprintf("/api/admin/escrow/%d/split", contractID),
			map[string]any{"reason": "half done", "password": escrowAdminPassword, "freelancerKobo": share},
			fmt.Sprintf("esc-split-bad-%d", share))
		if status != 400 {
			t.Fatalf("split %d: %d %v, want 400", share, status, body)
		}
	}
	if got := balanceOf(t, s, acctEscrow); got != 500000 {
		t.Fatalf("escrow after bad splits = %d", got)
	}
	// Non-admin split/export forbidden.
	if status, _ := client.do("POST", fmt.Sprintf("/api/admin/escrow/%d/split", contractID),
		map[string]any{"reason": "x", "password": escrowAdminPassword, "freelancerKobo": 100}, "esc-split-na"); status != 403 {
		t.Fatalf("non-admin split = %d, want 403", status)
	}
	// Valid split: ₦2,000 to freelancer (less commission), ₦3,000 back.
	status, body := admin.do("POST", fmt.Sprintf("/api/admin/escrow/%d/split", contractID),
		map[string]any{"reason": "half the work delivered", "password": escrowAdminPassword, "freelancerKobo": 200000},
		"esc-split-1")
	if status != 200 {
		t.Fatalf("split: %d %v", status, body)
	}
	if got := balanceOf(t, s, acctEscrow); got != 0 {
		t.Fatalf("escrow after split = %d, want 0", got)
	}
	var released, refunded int64
	var cstatus string
	_ = s.db.QueryRow(`SELECT released_kobo,refunded_kobo,status FROM contracts WHERE id=?`, contractID).
		Scan(&released, &refunded, &cstatus)
	if released != 200000 || refunded != 300000 {
		t.Fatalf("split amounts released=%d refunded=%d status=%s", released, refunded, cstatus)
	}
	if auditCount(t, s, "escrow.split", contractID) != 1 {
		t.Fatal("missing escrow.split audit row")
	}
	// Idempotent replay does not move money again.
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/escrow/%d/split", contractID),
		map[string]any{"reason": "half the work delivered", "password": escrowAdminPassword, "freelancerKobo": 200000},
		"esc-split-1"); status != 200 {
		t.Fatalf("split replay = %d", status)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got <= 0 {
		t.Fatalf("freelancer balance = %d", got)
	}
	// Export: admin gets CSV with the contract; client gets 403.
	req, _ := http.NewRequest("GET", admin.server.URL+"/api/admin/escrow/export?status=all", nil)
	req.Header.Set("Cookie", admin.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rawBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	raw := string(rawBytes)
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), "text/csv") ||
		!strings.Contains(raw, "contract_id") || !strings.Contains(raw, "2000.00") {
		t.Fatalf("export: %d %s %q", res.StatusCode, res.Header.Get("Content-Type"), raw)
	}
	if status, _ := client.do("GET", "/api/admin/escrow/export", nil, ""); status != 403 {
		t.Fatalf("non-admin export = %d, want 403", status)
	}
}
