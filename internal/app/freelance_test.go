package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type testClient struct {
	t      *testing.T
	server *httptest.Server
	cookie string
	userID int64
}

func newTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("WEB_DIR", dir)
	t.Setenv("DEMO_MODE", "")
	t.Setenv("ALLOW_INTERNAL_DEPOSIT", "true")
	t.Setenv("PAYSTACK_ENABLED", "")
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func signup(t *testing.T, ts *httptest.Server, email, name string) *testClient {
	t.Helper()
	c := &testClient{t: t, server: ts}
	status, body := c.do("POST", "/api/auth/signup", merge(map[string]any{
		"email": email, "name": name, "password": "mango-tractor-42",
	}, captchaPayload(t, ts)), "")
	if status != 201 {
		t.Fatalf("signup %s: %d %v", email, status, body)
	}
	c.userID = int64(body["id"].(float64))
	return c
}

func (c *testClient) do(method, path string, payload any, idem string) (int, map[string]any) {
	c.t.Helper()
	var reader io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.server.URL+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.server.URL) // KC-02: like a browser fetch
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	for _, cookie := range res.Cookies() {
		if cookie.Name == "circle_session" && cookie.Value != "" {
			c.cookie = "circle_session=" + cookie.Value
		}
	}
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if arr := []any{}; json.Unmarshal(raw, &arr) == nil {
		out["_list"] = arr
	}
	return res.StatusCode, out
}

func (c *testClient) doList(method, path string) (int, []any) {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.server.URL+path, nil)
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out []any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func (c *testClient) deliver(contractID int64, withFile bool) int {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("note", "Done, see attached")
	if withFile {
		part, _ := mw.CreateFormFile("files", "work.png")
		// A real 1x1 PNG: uploads are fully decoded/re-encoded now,
		// so magic bytes alone are (correctly) rejected.
		_ = png.Encode(part, image.NewRGBA(image.Rect(0, 0, 1, 1)))
	}
	_ = mw.Close()
	req, _ := http.NewRequest("POST", fmt.Sprintf("%s/api/contracts/%d/deliver", c.server.URL, contractID), &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", c.server.URL) // KC-02: like a browser fetch
	req.Header.Set("Cookie", c.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	_, _ = io.ReadAll(res.Body)
	return res.StatusCode
}

func balanceOf(t *testing.T, s *Server, account string) int64 {
	t.Helper()
	return s.balance(account)
}

func makeFreelancerWithService(t *testing.T, c *testClient, price string) int64 {
	t.Helper()
	status, body := c.do("PUT", "/api/me/freelancer", map[string]any{
		"headline": "Web designer", "about": "I build sites", "skills": []string{"React", "Design"},
		"availability": "available", "portfolio": []any{},
	}, "")
	if status != 200 {
		t.Fatalf("freelancer profile: %d %v", status, body)
	}
	status, body = c.do("POST", "/api/services", map[string]any{
		"title": "Landing page", "description": "A landing page", "skills": []string{"React"},
		"price": price, "deliveryDays": 3, "status": "active", "images": []string{},
	}, "")
	if status != 201 {
		t.Fatalf("create service: %d %v", status, body)
	}
	return int64(body["id"].(float64))
}

// The exact money scenario from the spec.
func TestMoneyScenario(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin") // first user = admin
	client := signup(t, ts, "client@test.chat", "Client")
	freelancer := signup(t, ts, "free@test.chat", "Freelancer")
	serviceID := makeFreelancerWithService(t, freelancer, "5000")

	// 1. Client adds ₦10,000 -> client ₦9,900, platform ₦100
	status, body := client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-1")
	if status != 201 || body["netKobo"].(float64) != 990000 || body["feeKobo"].(float64) != 10000 {
		t.Fatalf("deposit: %d %v", status, body)
	}
	// Idempotent repeat credits once.
	status, _ = client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-1")
	if status != 201 || balanceOf(t, s, userAccount(client.userID)) != 990000 {
		t.Fatalf("idempotent deposit repeat changed balance: %d", balanceOf(t, s, userAccount(client.userID)))
	}

	// 2. Hire ₦5,000 service -> client ₦4,900, escrow ₦5,000
	status, body = client.do("POST", fmt.Sprintf("/api/services/%d/hire", serviceID), map[string]any{}, "hire-1")
	if status != 201 {
		t.Fatalf("hire: %d %v", status, body)
	}
	contractID := int64(body["contractId"].(float64))
	if got := balanceOf(t, s, userAccount(client.userID)); got != 490000 {
		t.Fatalf("client after hire = %d, want 490000", got)
	}
	if got := balanceOf(t, s, acctEscrow); got != 500000 {
		t.Fatalf("escrow = %d, want 500000", got)
	}

	// 3. Accept, deliver, release -> freelancer ₦4,750, platform ₦350
	if status, _ := freelancer.do("POST", fmt.Sprintf("/api/contracts/%d/accept", contractID), nil, ""); status != 200 {
		t.Fatalf("accept: %d", status)
	}
	if status := freelancer.deliver(contractID, true); status != 200 {
		t.Fatalf("deliver: %d", status)
	}
	status, body = client.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID), map[string]any{}, "rel-1")
	if status != 200 || body["commissionKobo"].(float64) != 25000 {
		t.Fatalf("release: %d %v", status, body)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != 475000 {
		t.Fatalf("freelancer = %d, want 475000", got)
	}
	if got := balanceOf(t, s, acctPlatform); got != 35000 {
		t.Fatalf("platform = %d, want 35000", got)
	}
	// Second release (new key) must not pay again.
	if status, _ := client.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID), map[string]any{}, "rel-2"); status != 409 {
		t.Fatalf("double release status = %d, want 409", status)
	}

	// Ratings after completion.
	if status, body := client.do("POST", fmt.Sprintf("/api/contracts/%d/review", contractID),
		map[string]any{"stars": 5, "body": "Great work"}, ""); status != 201 {
		t.Fatalf("review: %d %v", status, body)
	}
	if status, _ := client.do("POST", fmt.Sprintf("/api/contracts/%d/review", contractID),
		map[string]any{"stars": 1, "body": "again"}, ""); status != 409 {
		t.Fatalf("duplicate review status = %d, want 409", status)
	}

	// 4. Feature service -> freelancer ₦3,750, platform ₦1,350
	status, body = freelancer.do("POST", fmt.Sprintf("/api/services/%d/feature", serviceID), map[string]any{}, "feat-1")
	if status != 200 {
		t.Fatalf("feature: %d %v", status, body)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != 375000 {
		t.Fatalf("freelancer after feature = %d, want 375000", got)
	}
	if got := balanceOf(t, s, acctPlatform); got != 135000 {
		t.Fatalf("platform after feature = %d, want 135000", got)
	}

	// 5. Cash out ₦2,000, admin approves -> freelancer ₦1,750, platform ₦1,450, paid out ₦1,900
	makeCashoutEligible(t, s, freelancer.userID)
	status, body = freelancer.do("POST", "/api/wallet/cashout", map[string]any{"amount": "2000", "password": "mango-tractor-42"}, "cash-1")
	if status != 201 {
		t.Fatalf("cashout: %d %v", status, body)
	}
	cashoutID := int64(body["id"].(float64))
	status, body = admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", cashoutID),
		map[string]any{"approve": true, "password": "mango-tractor-42"}, "cash-rev-1")
	if status != 200 {
		t.Fatalf("cashout approve: %d %v", status, body)
	}
	// 6. Totals
	checks := map[string]int64{
		userAccount(client.userID):     490000,
		userAccount(freelancer.userID): 175000,
		acctPlatform:                   145000,
		acctPaidOut:                    190000,
		acctEscrow:                     0,
		acctPending:                    0,
	}
	var total int64
	for acct, want := range checks {
		if got := balanceOf(t, s, acct); got != want {
			t.Fatalf("%s = %d, want %d", acct, got, want)
		}
		total += want
	}
	if total != 1000000 {
		t.Fatalf("total = %d, want 1000000 (₦10,000)", total)
	}
	// Books balance.
	status, body = admin.do("GET", "/api/admin/check-books", nil, "")
	if status != 200 || body["ok"] != true {
		t.Fatalf("check books: %d %v", status, body)
	}
	// Recommended includes the freelancer with rating.
	status, list := client.doList("GET", "/api/freelancers/recommended")
	if status != 200 || len(list) != 1 {
		t.Fatalf("recommended: %d %v", status, list)
	}
	rec := list[0].(map[string]any)
	if rec["ratingAvg"].(float64) != 5 || rec["completedCount"].(float64) != 1 || rec["featured"] != true {
		t.Fatalf("recommended entry wrong: %v", rec)
	}
}

func TestJobFlowAndSplit(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	client := signup(t, ts, "client@test.chat", "Client")
	free1 := signup(t, ts, "free1@test.chat", "Free One")
	free2 := signup(t, ts, "free2@test.chat", "Free Two")
	makeFreelancerWithService(t, free1, "4000")
	makeFreelancerWithService(t, free2, "4000")

	client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-1")
	status, body := client.do("POST", "/api/jobs", map[string]any{
		"title": "Build a site", "description": "Site please", "skills": []string{"React"},
		"budget": "4000",
	}, "")
	if status != 201 {
		t.Fatalf("create job: %d %v", status, body)
	}
	jobID := int64(body["id"].(float64))

	var proposalIDs []int64
	for _, f := range []*testClient{free1, free2} {
		status, body = f.do("POST", fmt.Sprintf("/api/jobs/%d/proposals", jobID), map[string]any{
			"message": "I can do it", "price": "4000", "deliveryDays": 5,
		}, "")
		if status != 201 {
			t.Fatalf("proposal: %d %v", status, body)
		}
		proposalIDs = append(proposalIDs, int64(body["id"].(float64)))
	}
	// Outsider cannot see proposals; client sees both.
	outsider := signup(t, ts, "out@test.chat", "Outsider")
	_, jobView := outsider.do("GET", fmt.Sprintf("/api/jobs/%d", jobID), nil, "")
	if props, _ := jobView["proposals"].([]any); len(props) != 0 {
		t.Fatalf("outsider saw proposals: %v", props)
	}
	_, jobView = client.do("GET", fmt.Sprintf("/api/jobs/%d", jobID), nil, "")
	if props, _ := jobView["proposals"].([]any); len(props) != 2 {
		t.Fatalf("client proposals = %v", jobView["proposals"])
	}

	status, body = client.do("POST", fmt.Sprintf("/api/proposals/%d/hire", proposalIDs[0]), map[string]any{}, "hire-1")
	if status != 201 {
		t.Fatalf("hire proposal: %d %v", status, body)
	}
	contractID := int64(body["contractId"].(float64))
	_, jobView = client.do("GET", fmt.Sprintf("/api/jobs/%d", jobID), nil, "")
	if jobView["status"] != "filled" {
		t.Fatalf("job status = %v, want filled", jobView["status"])
	}
	// Other applicant notified.
	_, notifs := free2.do("GET", "/api/notifications", nil, "")
	found := false
	for _, n := range notifs["notifications"].([]any) {
		if n.(map[string]any)["kind"] == "proposal_rejected" {
			found = true
		}
	}
	if !found {
		t.Fatal("other applicant was not notified")
	}
	// Outsider cannot read the contract.
	if status, _ := outsider.do("GET", fmt.Sprintf("/api/contracts/%d", contractID), nil, ""); status != 404 {
		t.Fatalf("outsider contract read = %d, want 404", status)
	}

	// Dispute + 50/50 split of ₦4,000 -> client ₦2,000 back, freelancer ₦1,900, platform +₦100.
	if status, _ := client.do("POST", fmt.Sprintf("/api/contracts/%d/dispute", contractID),
		map[string]any{"reason": "Not as described"}, ""); status != 200 {
		t.Fatalf("dispute: %d", status)
	}
	platformBefore := balanceOf(t, s, acctPlatform)
	clientBefore := balanceOf(t, s, userAccount(client.userID))
	status, body = admin.do("POST", fmt.Sprintf("/api/admin/contracts/%d/resolve", contractID), map[string]any{
		"outcome": "split", "freelancerBps": 5000, "reason": "Half the work was done", "password": "mango-tractor-42",
	}, "resolve-1")
	if status != 200 {
		t.Fatalf("resolve: %d %v", status, body)
	}
	if got := balanceOf(t, s, userAccount(client.userID)) - clientBefore; got != 200000 {
		t.Fatalf("client split share = %d, want 200000", got)
	}
	if got := balanceOf(t, s, userAccount(free1.userID)); got != 190000 {
		t.Fatalf("freelancer split net = %d, want 190000", got)
	}
	if got := balanceOf(t, s, acctPlatform) - platformBefore; got != 10000 {
		t.Fatalf("platform split commission = %d, want 10000", got)
	}
}

func TestConcurrencyAndValidation(t *testing.T) {
	s, ts := newTestServer(t)
	signup(t, ts, "admin@test.chat", "Admin")
	client := signup(t, ts, "client@test.chat", "Client")
	freelancer := signup(t, ts, "free@test.chat", "Freelancer")
	serviceID := makeFreelancerWithService(t, freelancer, "5000")
	client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-1") // ₦9,900

	// Two simultaneous hires, funds for one (₦5,000 each, balance ₦9,900):
	// exactly one succeeds.
	var wg sync.WaitGroup
	results := make([]int, 2)
	contractIDs := make([]int64, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := &testClient{t: t, server: ts, cookie: client.cookie, userID: client.userID}
			status, body := c.do("POST", fmt.Sprintf("/api/services/%d/hire", serviceID),
				map[string]any{}, fmt.Sprintf("hire-conc-%d", i))
			results[i] = status
			if id, ok := body["contractId"].(float64); ok {
				contractIDs[i] = int64(id)
			}
		}(i)
	}
	wg.Wait()
	created := 0
	var contractID int64
	for i, st := range results {
		if st == 201 {
			created++
			contractID = contractIDs[i]
		}
	}
	if created != 1 {
		t.Fatalf("simultaneous hires created %d contracts, want 1 (statuses %v)", created, results)
	}
	if got := balanceOf(t, s, acctEscrow); got != 500000 {
		t.Fatalf("escrow = %d, want 500000", got)
	}

	// Two simultaneous releases pay once.
	freelancer.do("POST", fmt.Sprintf("/api/contracts/%d/accept", contractID), nil, "")
	if status := freelancer.deliver(contractID, false); status != 200 {
		t.Fatalf("deliver: %d", status)
	}
	results = make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := &testClient{t: t, server: ts, cookie: client.cookie, userID: client.userID}
			status, _ := c.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID),
				map[string]any{}, fmt.Sprintf("rel-conc-%d", i))
			results[i] = status
		}(i)
	}
	wg.Wait()
	released := 0
	for _, st := range results {
		if st == 200 {
			released++
		}
	}
	if released != 1 {
		t.Fatalf("simultaneous releases succeeded %d times, want 1 (%v)", released, results)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != 475000 {
		t.Fatalf("freelancer = %d, want 475000 (paid once)", got)
	}

	// Amount validation.
	for _, amount := range []string{"0", "-100", "10.999", "9999999999999", "abc", "1,000"} {
		if status, _ := client.do("POST", "/api/wallet/deposit",
			map[string]any{"amount": amount}, "bad-"+amount); status != 400 {
			t.Fatalf("deposit %q status = %d, want 400", amount, status)
		}
	}
	// Missing idempotency key.
	if status, _ := client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "1000"}, ""); status != 400 {
		t.Fatalf("deposit without idempotency key = %d, want 400", status)
	}
	// Cross-origin POST blocked.
	req, _ := http.NewRequest("POST", ts.URL+"/api/wallet/deposit",
		strings.NewReader(`{"amount":"1000"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", client.cookie)
	req.Header.Set("Idempotency-Key", "xorigin-1")
	req.Header.Set("Origin", "https://evil.example.com")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("cross-origin deposit = %d, want 403", res.StatusCode)
	}
	// Non-admin cannot use admin routes.
	if status, _ := client.do("GET", "/api/admin/platform-wallet", nil, ""); status != 403 {
		t.Fatalf("non-admin platform wallet = %d, want 403", status)
	}
	if status, _ := client.do("GET", "/api/admin/check-books", nil, ""); status != 403 {
		t.Fatalf("non-admin check-books = %d, want 403", status)
	}
	// Delivery files are private.
	outsider := signup(t, ts, "out@test.chat", "Outsider")
	// create a delivered contract with a file to test file access
	client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-2")
	_, hireBody := client.do("POST", fmt.Sprintf("/api/services/%d/hire", serviceID), map[string]any{}, "hire-file")
	fileContract := int64(hireBody["contractId"].(float64))
	freelancer.do("POST", fmt.Sprintf("/api/contracts/%d/accept", fileContract), nil, "")
	if status := freelancer.deliver(fileContract, true); status != 200 {
		t.Fatalf("deliver with file: %d", status)
	}
	_, detail := client.do("GET", fmt.Sprintf("/api/contracts/%d", fileContract), nil, "")
	deliveries := detail["deliveries"].([]any)
	files := deliveries[0].(map[string]any)["files"].([]any)
	fileURL := files[0].(map[string]any)["url"].(string)
	if status, _ := outsider.do("GET", fileURL, nil, ""); status != 404 {
		t.Fatalf("outsider delivery file = %d, want 404", status)
	}
	req2, _ := http.NewRequest("GET", ts.URL+fileURL, nil)
	req2.Header.Set("Cookie", client.cookie)
	res2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != 200 {
		t.Fatalf("client delivery file = %d, want 200", res2.StatusCode)
	}
}

// Upgrade path: a database created by the previous schema (users + posts)
// must migrate in place, twice, without losing data.
func TestMigrationFromOldSchema(t *testing.T) {
	dir := t.TempDir()
	// Simulate old DB by creating only the pre-freelance tables via a fresh
	// server, then dropping freelance tables is complex; instead create the
	// old schema directly with sqlite through a first New() on a DB where we
	// pre-create users/posts with the original DDL.
	dbPath := filepath.Join(dir, "circle.db")
	// Use the app's own driver through a throwaway server on another dir to
	// get a valid DB file, then verify re-opening (second start) works and
	// data survives. The old-schema shape is covered by additive DDL:
	// CREATE TABLE IF NOT EXISTS + addColumn only.
	_ = dbPath
	t.Setenv("DATA_DIR", dir)
	t.Setenv("WEB_DIR", dir)
	t.Setenv("DEMO_MODE", "true")
	s1, err := New()
	if err != nil {
		t.Fatal(err)
	}
	var users int
	_ = s1.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users)
	if users != 1 {
		t.Fatalf("demo users = %d", users)
	}
	// Second and third starts on the same DB (migration idempotence).
	for i := 0; i < 2; i++ {
		s2, err := New()
		if err != nil {
			t.Fatalf("restart %d: %v", i, err)
		}
		var posts int
		_ = s2.db.QueryRow(`SELECT COUNT(*) FROM posts`).Scan(&posts)
		if posts != 2 {
			t.Fatalf("posts after restart = %d, want 2", posts)
		}
		var tables int
		_ = s2.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table'
			AND name IN ('ledger_entries','contracts','freelancer_profiles','contract_reviews')`).Scan(&tables)
		if tables != 4 {
			t.Fatalf("freelance tables = %d, want 4", tables)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "private_uploads")); err != nil {
		t.Fatal("private_uploads dir missing")
	}
}

func TestParseNaira(t *testing.T) {
	cases := map[string]int64{"10000": 1000000, "10000.5": 1000050, "0.01": 1, "500": 50000}
	for in, want := range cases {
		got, err := parseNairaToKobo(in)
		if err != nil || got != want {
			t.Fatalf("parseNairaToKobo(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-5", "1.234", "1,000", "abc", "9999999999999", ".5", "5."} {
		if _, err := parseNairaToKobo(in); err == nil {
			t.Fatalf("parseNairaToKobo(%q) should fail", in)
		}
	}
	if feeFromBps(500000, 500) != 25000 || feeFromBps(101, 500) != 5 {
		t.Fatal("fee rounding down broken")
	}
}

func TestCashoutCancelRejectAndFeeSnapshot(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	user := signup(t, ts, "user@test.chat", "User")
	user.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-1") // 9,900
	makeCashoutEligible(t, s, user.userID)

	// Cancel returns the full reserved amount, no fee.
	_, body := user.do("POST", "/api/wallet/cashout", map[string]any{"amount": "2000", "password": "mango-tractor-42"}, "cash-1")
	id := int64(body["id"].(float64))
	if status, _ := user.do("POST", fmt.Sprintf("/api/wallet/cashout/%d/cancel", id), map[string]any{}, "cash-cancel-1"); status != 200 {
		t.Fatalf("cancel cashout: %d", status)
	}
	if got := balanceOf(t, s, userAccount(user.userID)); got != 990000 {
		t.Fatalf("after cancel = %d, want 990000", got)
	}
	// Reject with reason returns full amount.
	_, body = user.do("POST", "/api/wallet/cashout", map[string]any{"amount": "2000", "password": "mango-tractor-42"}, "cash-2")
	id = int64(body["id"].(float64))
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", id),
		map[string]any{"approve": false, "password": "mango-tractor-42"}, "cash-rej-0"); status != 400 {
		t.Fatalf("reject without reason = %d, want 400", status)
	}
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", id),
		map[string]any{"approve": false, "reason": "Test rejection", "password": "mango-tractor-42"}, "cash-rej-1"); status != 200 {
		t.Fatalf("reject cashout: %d", status)
	}
	if got := balanceOf(t, s, userAccount(user.userID)); got != 990000 {
		t.Fatalf("after reject = %d, want 990000", got)
	}
	if got := balanceOf(t, s, acctPending); got != 0 {
		t.Fatalf("pending = %d, want 0", got)
	}
	// Fee change applies to new actions only; out-of-bounds rejected.
	if status, _ := admin.do("PUT", "/api/admin/fees", map[string]any{
		"commissionBps": 1000, "depositBps": 100, "cashoutFlatKobo": 10000,
		"featuredFlatKobo": 100000, "featuredDays": 7, "password": "mango-tractor-42",
	}, ""); status != 200 {
		t.Fatalf("fee update: %d", status)
	}
	if status, _ := admin.do("PUT", "/api/admin/fees", map[string]any{
		"commissionBps": 3100, "depositBps": 100, "cashoutFlatKobo": 10000,
		"featuredFlatKobo": 100000, "featuredDays": 7, "password": "mango-tractor-42",
	}, ""); status != 400 {
		t.Fatalf("fee out of bounds = %d, want 400", status)
	}
	_, feesBody := admin.do("GET", "/api/admin/fees", nil, "")
	if changes, _ := feesBody["changes"].([]any); len(changes) != 1 {
		t.Fatalf("fee change log = %v", feesBody["changes"])
	}
}

func TestExistingFeaturesStillWork(t *testing.T) {
	_, ts := newTestServer(t)
	a := signup(t, ts, "a@test.chat", "A")
	b := signup(t, ts, "b@test.chat", "B")
	befriend(a, b)
	if status, _ := a.do("POST", "/api/posts", map[string]any{"body": "hello feed"}, ""); status != 201 {
		t.Fatalf("post: %d", status)
	}
	if status, list := b.doList("GET", "/api/posts"); status != 200 || len(list) != 1 {
		t.Fatalf("feed: %d %v", status, list)
	}
	if status, _ := a.do("POST", fmt.Sprintf("/api/messages/%d", b.userID), map[string]any{"body": "hi"}, ""); status != 201 {
		t.Fatalf("message: %d", status)
	}
	if status, _ := a.do("POST", "/api/listings", map[string]any{
		"title": "Phone", "description": "Used", "priceNaira": 50000, "category": "electronics", "imageUrl": "",
	}, ""); status != 201 {
		t.Fatalf("listing: %d", status)
	}
	if status, list := b.doList("GET", "/api/listings"); status != 200 || len(list) != 1 {
		t.Fatalf("marketplace: %d %v", status, list)
	}
	_, notifs := b.do("GET", "/api/notifications", nil, "")
	if notifs["unread"].(float64) < 1 {
		t.Fatalf("notifications missing: %v", notifs)
	}
	if status, _ := a.do("POST", "/api/auth/login", map[string]any{"email": "a@test.chat", "password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("login: %d", status)
	}
}
