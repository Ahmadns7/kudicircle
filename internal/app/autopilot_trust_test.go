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
	"strings"
	"testing"
)

// The trust routes are wired into Handler() by the integrator, so
// these tests mount registerAutopilotTrustRoutes on their own mux
// against the same Server/DB that signup ran against.
func atTrustServer(t *testing.T) (*Server, *httptest.Server, *httptest.Server) {
	t.Helper()
	s, ts := newTestServer(t)
	mux := http.NewServeMux()
	s.registerAutopilotTrustRoutes(mux)
	ats := httptest.NewServer(mux)
	t.Cleanup(ats.Close)
	return s, ts, ats
}

func atTrustClient(t *testing.T, ats *httptest.Server, c *testClient) *testClient {
	t.Helper()
	return &testClient{t: t, server: ats, cookie: c.cookie, userID: c.userID}
}

func atMultipart(t *testing.T, c *testClient, path string, fields map[string]string, filename string, data []byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if filename != "" {
		part, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	_ = mw.Close()
	req, err := http.NewRequest("POST", c.server.URL+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func atRawGet(t *testing.T, c *testClient, path string) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest("GET", c.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw, res.Header
}

func atTestPDF() []byte {
	return []byte("%PDF-1.4\n%test\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
}

func atTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func atInsertContract(t *testing.T, s *Server, clientID, freelancerID int64, status string) int64 {
	t.Helper()
	res, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status)
		VALUES('job',?,?,'Logo design',100000,500,?)`, clientID, freelancerID, status)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestAutopilotTrustDisputeEvidenceAuthzAndTimeline(t *testing.T) {
	s, ts, ats := atTrustServer(t)
	client := atTrustClient(t, ats, signup(t, ts, "at-client@example.com", "Client"))
	_, _ = s.db.Exec(`UPDATE users SET is_admin=0 WHERE id=?`, client.userID) // first signup is auto-admin
	freelancer := atTrustClient(t, ats, signup(t, ts, "at-free@example.com", "Freelancer"))
	stranger := atTrustClient(t, ats, signup(t, ts, "at-stranger@example.com", "Stranger"))
	adminBase := signup(t, ts, "at-admin@example.com", "Admin")
	makeAdmin(t, s, adminBase)
	admin := atTrustClient(t, ats, adminBase)

	contractID := atInsertContract(t, s, client.userID, freelancer.userID, "disputed")
	if _, err := s.db.Exec(`INSERT INTO contract_deliveries(contract_id,note,link_url)
		VALUES(?,'First draft','https://example.com/draft')`, contractID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO contract_statements(contract_id,user_id,kind,body)
		VALUES(?,?,'dispute','Work does not match the brief')`, contractID, client.userID); err != nil {
		t.Fatal(err)
	}
	evidencePath := fmt.Sprintf("/api/contracts/%d/dispute/evidence", contractID)
	timelinePath := fmt.Sprintf("/api/contracts/%d/dispute/timeline", contractID)

	// Third party: no adding, no timeline.
	if status, _ := stranger.do("POST", evidencePath, map[string]any{"kind": "note", "body": "let me in"}, ""); status != 403 {
		t.Fatalf("stranger evidence: got %d want 403", status)
	}
	if status, _ := stranger.do("GET", timelinePath, nil, ""); status != 403 {
		t.Fatalf("stranger timeline: got %d want 403", status)
	}

	// Party uploads a PDF (magic-byte checked, private storage).
	pdf := atTestPDF()
	status, body := atMultipart(t, client, evidencePath,
		map[string]string{"body": "Signed agreement"}, "receipt.pdf", pdf)
	if status != 201 {
		t.Fatalf("file evidence: got %d %v", status, body)
	}
	if body["kind"] != "file" || body["mime"] != "application/pdf" || body["fileName"] != "receipt.pdf" {
		t.Fatalf("file evidence metadata: %v", body)
	}
	if _, leaked := body["filePath"]; leaked {
		t.Fatalf("evidence response leaks filePath: %v", body)
	}
	downloadURL, _ := body["downloadUrl"].(string)
	if downloadURL == "" {
		t.Fatalf("missing downloadUrl: %v", body)
	}
	// Other party can download as attachment; stranger cannot.
	status, raw, header := atRawGet(t, freelancer, downloadURL)
	if status != 200 || !bytes.Equal(raw, pdf) {
		t.Fatalf("party download: %d %q", status, raw)
	}
	if !strings.Contains(header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download disposition: %q", header.Get("Content-Disposition"))
	}
	if status, _, _ := atRawGet(t, stranger, downloadURL); status != 403 {
		t.Fatalf("stranger download: got %d want 403", status)
	}
	// Renamed text claiming to be a PDF is refused.
	if status, _ := atMultipart(t, client, evidencePath, nil, "fake.pdf",
		[]byte("plain text, not a pdf")); status != 400 {
		t.Fatalf("fake pdf: got %d want 400", status)
	}

	// Note + https link evidence; plain http link refused.
	if status, body := freelancer.do("POST", evidencePath,
		map[string]any{"kind": "note", "body": "I sent two revisions"}, ""); status != 201 {
		t.Fatalf("note evidence: %d %v", status, body)
	}
	if status, _ := client.do("POST", evidencePath,
		map[string]any{"kind": "link", "body": "http://example.com/proof"}, ""); status != 400 {
		t.Fatalf("http link: got %d want 400", status)
	}
	if status, body := client.do("POST", evidencePath,
		map[string]any{"kind": "link", "body": "https://example.com/proof"}, ""); status != 201 {
		t.Fatalf("https link: %d %v", status, body)
	}

	// Parties only while disputed; admin anytime.
	openID := atInsertContract(t, s, client.userID, freelancer.userID, "in_progress")
	openPath := fmt.Sprintf("/api/contracts/%d/dispute/evidence", openID)
	if status, _ := client.do("POST", openPath,
		map[string]any{"kind": "note", "body": "early"}, ""); status != 409 {
		t.Fatalf("party evidence before dispute: got %d want 409", status)
	}
	if status, body := admin.do("POST", openPath,
		map[string]any{"kind": "note", "body": "admin note"}, ""); status != 201 {
		t.Fatalf("admin evidence anytime: %d %v", status, body)
	}

	// Timeline merges everything chronologically, without file paths.
	status, body = client.do("GET", timelinePath, nil, "")
	if status != 200 || body["status"] != "disputed" {
		t.Fatalf("timeline: %d %v", status, body)
	}
	events, _ := body["events"].([]any)
	types := map[string]int{}
	prev := ""
	for _, rawEv := range events {
		ev, _ := rawEv.(map[string]any)
		types[ev["type"].(string)]++
		created, _ := ev["createdAt"].(string)
		if created < prev {
			t.Fatalf("timeline out of order: %q after %q", created, prev)
		}
		prev = created
		if ev["type"] == "evidence" {
			meta, _ := ev["evidence"].(map[string]any)
			if _, leaked := meta["filePath"]; leaked {
				t.Fatalf("timeline evidence leaks filePath: %v", meta)
			}
		}
	}
	for _, want := range []string{"contract_created", "delivery", "statement", "status"} {
		if types[want] != 1 {
			t.Fatalf("timeline %s count=%d events=%v", want, types[want], events)
		}
	}
	if types["evidence"] != 3 {
		t.Fatalf("timeline evidence count=%d events=%v", types["evidence"], events)
	}
}

func TestAutopilotTrustBusinessVerificationReview(t *testing.T) {
	s, ts, ats := atTrustServer(t)
	user := atTrustClient(t, ats, signup(t, ts, "at-biz@example.com", "Biz Owner"))
	_, _ = s.db.Exec(`UPDATE users SET is_admin=0 WHERE id=?`, user.userID) // first signup is auto-admin
	second := atTrustClient(t, ats, signup(t, ts, "at-biz2@example.com", "Second Owner"))
	other := atTrustClient(t, ats, signup(t, ts, "at-other@example.com", "Other"))
	adminBase := signup(t, ts, "at-bizadmin@example.com", "Admin")
	makeAdmin(t, s, adminBase)
	admin := atTrustClient(t, ats, adminBase)

	// Text documents are not accepted for business verification.
	if status, _ := atMultipart(t, other, "/api/me/business-verification",
		map[string]string{"businessName": "Other Ltd"}, "notes.txt",
		[]byte("just some text")); status != 400 {
		t.Fatalf("txt business doc: got %d want 400", status)
	}

	status, body := atMultipart(t, user, "/api/me/business-verification",
		map[string]string{
			"businessName": "MercuReal Tech Solutions",
			"regNumber":    "RC1234567",
			"docType":      "cac_certificate",
		}, "cac.pdf", atTestPDF())
	if status != 201 || body["status"] != "pending" {
		t.Fatalf("submit: %d %v", status, body)
	}
	if _, leaked := body["docPath"]; leaked {
		t.Fatalf("submit leaks docPath: %v", body)
	}
	verificationID := int64(body["id"].(float64))

	// One pending submission at a time.
	if status, _ := atMultipart(t, user, "/api/me/business-verification",
		map[string]string{"businessName": "MercuReal Tech Solutions"},
		"cac.pdf", atTestPDF()); status != 409 {
		t.Fatalf("duplicate pending: got %d want 409", status)
	}
	status, body = user.do("GET", "/api/me/business-verification", nil, "")
	if status != 200 || body["businessVerified"] != false {
		t.Fatalf("own view: %d %v", status, body)
	}
	if latest, _ := body["latest"].(map[string]any); latest["status"] != "pending" {
		t.Fatalf("own latest: %v", body)
	}

	// Non-admins cannot list, download or review.
	if status, _ := other.do("GET", "/api/admin/business-verifications", nil, ""); status != 403 {
		t.Fatalf("non-admin list: got %d want 403", status)
	}
	docPath := fmt.Sprintf("/api/admin/business-verifications/%d/document", verificationID)
	if status, _, _ := atRawGet(t, other, docPath); status != 403 {
		t.Fatalf("non-admin document: got %d want 403", status)
	}
	reviewPath := fmt.Sprintf("/api/admin/business-verifications/%d/review", verificationID)
	if status, _ := other.do("POST", reviewPath,
		map[string]any{"decision": "approved", "password": "mango-tractor-42"}, ""); status != 403 {
		t.Fatalf("non-admin review: got %d want 403", status)
	}

	// Admin queue + document download.
	status, body = admin.do("GET", "/api/admin/business-verifications", nil, "")
	list, _ := body["verifications"].([]any)
	if status != 200 || len(list) != 1 {
		t.Fatalf("admin queue: %d %v", status, body)
	}
	if status, raw, header := atRawGet(t, admin, docPath); status != 200 ||
		!bytes.Equal(raw, atTestPDF()) ||
		!strings.Contains(header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("admin document: %d %q %v", status, raw, header)
	}

	// Step-up: review without the admin password is refused.
	status, body = admin.do("POST", reviewPath, map[string]any{"decision": "approved"}, "")
	if status != 403 || body["stepUpRequired"] != true {
		t.Fatalf("review without step-up: %d %v", status, body)
	}
	// Approve with password: flag set, user notified.
	status, body = admin.do("POST", reviewPath, map[string]any{
		"decision": "approved", "note": "CAC matches", "password": "mango-tractor-42",
	}, "")
	if status != 200 || body["status"] != "approved" {
		t.Fatalf("approve: %d %v", status, body)
	}
	var flag int
	if err := s.db.QueryRow(`SELECT business_verified FROM users WHERE id=?`, user.userID).Scan(&flag); err != nil || flag != 1 {
		t.Fatalf("business_verified flag=%d err=%v", flag, err)
	}
	var notifs int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='verified'`,
		user.userID).Scan(&notifs)
	if notifs < 1 {
		t.Fatal("approval notification missing")
	}
	status, body = user.do("GET", "/api/me/business-verification", nil, "")
	if status != 200 || body["businessVerified"] != true {
		t.Fatalf("own view after approve: %d %v", status, body)
	}
	// Already-reviewed rows cannot be reviewed again.
	if status, _ := admin.do("POST", reviewPath, map[string]any{
		"decision": "rejected", "password": "mango-tractor-42",
	}, ""); status != 409 {
		t.Fatalf("re-review: got %d want 409", status)
	}

	// Rejection path (image document): flag stays unset, note stored.
	status, body = atMultipart(t, second, "/api/me/business-verification",
		map[string]string{"businessName": "Second Ltd", "docType": "tax_id"},
		"tax.png", atTestPNG(t))
	if status != 201 {
		t.Fatalf("second submit: %d %v", status, body)
	}
	secondID := int64(body["id"].(float64))
	status, body = admin.do("POST",
		fmt.Sprintf("/api/admin/business-verifications/%d/review", secondID),
		map[string]any{"decision": "rejected", "note": "blurry scan", "password": "mango-tractor-42"}, "")
	if status != 200 || body["status"] != "rejected" || body["reviewNote"] != "blurry scan" {
		t.Fatalf("reject: %d %v", status, body)
	}
	_ = s.db.QueryRow(`SELECT business_verified FROM users WHERE id=?`, second.userID).Scan(&flag)
	if flag != 0 {
		t.Fatal("rejected user must not be business-verified")
	}
}

func TestAutopilotTrustCallSignals(t *testing.T) {
	s, ts, ats := atTrustServer(t)
	alice := atTrustClient(t, ats, signup(t, ts, "at-alice@example.com", "Alice"))
	_, _ = s.db.Exec(`UPDATE users SET is_admin=0 WHERE id=?`, alice.userID) // first signup is auto-admin
	bob := atTrustClient(t, ats, signup(t, ts, "at-bob@example.com", "Bob"))
	carol := atTrustClient(t, ats, signup(t, ts, "at-carol@example.com", "Carol"))
	if _, err := s.db.Exec(`INSERT INTO friendships(requester_id,addressee_id,status)
		VALUES(?,?,'accepted')`, alice.userID, bob.userID); err != nil {
		t.Fatal(err)
	}
	signal := func(c *testClient, to int64, kind string, payload any) (int, map[string]any) {
		return c.do("POST", "/api/calls/signal", map[string]any{
			"callId": "call-test-1", "toUserId": to, "kind": kind, "payload": payload,
		}, "")
	}

	// Authz + validation.
	if status, _ := signal(alice, carol.userID, "offer", map[string]any{"sdp": "x"}); status != 403 {
		t.Fatalf("non-friend signal: got %d want 403", status)
	}
	if status, _ := signal(alice, alice.userID, "offer", nil); status != 400 {
		t.Fatalf("self signal: got %d want 400", status)
	}
	if status, _ := signal(alice, 999999, "offer", nil); status != 404 {
		t.Fatalf("missing recipient: got %d want 404", status)
	}
	if status, _ := signal(alice, bob.userID, "bogus", nil); status != 400 {
		t.Fatalf("bad kind: got %d want 400", status)
	}
	if status, _ := signal(alice, bob.userID, "offer", strings.Repeat("x", 70000)); status != 400 {
		t.Fatalf("oversized payload: got %d want 400", status)
	}

	// Send + poll with cursor; inbox isolation for Carol.
	if status, body := signal(alice, bob.userID, "ring", map[string]any{"video": true}); status != 201 {
		t.Fatalf("ring: %d %v", status, body)
	}
	status, body := bob.do("GET", "/api/calls/signals?since=0", nil, "")
	signals, _ := body["signals"].([]any)
	if status != 200 || len(signals) != 1 {
		t.Fatalf("bob poll: %d %v", status, body)
	}
	first, _ := signals[0].(map[string]any)
	if first["kind"] != "ring" || int64(first["fromUserId"].(float64)) != alice.userID {
		t.Fatalf("signal contents: %v", first)
	}
	nextSince := int64(body["nextSince"].(float64))
	status, body = bob.do("GET", fmt.Sprintf("/api/calls/signals?since=%d", nextSince), nil, "")
	if signals, _ := body["signals"].([]any); status != 200 || len(signals) != 0 {
		t.Fatalf("bob poll at cursor: %d %v", status, body)
	}
	status, body = carol.do("GET", "/api/calls/signals?since=0", nil, "")
	if signals, _ := body["signals"].([]any); status != 200 || len(signals) != 0 {
		t.Fatalf("carol inbox must be empty: %d %v", status, body)
	}

	// Answer back + end convenience.
	if status, _ := signal(bob, alice.userID, "answer", map[string]any{"sdp": "y"}); status != 201 {
		t.Fatalf("answer: %d", status)
	}
	if status, body := bob.do("POST", "/api/calls/call-test-1/end",
		map[string]any{"toUserId": alice.userID}, ""); status != 201 || body["kind"] != "end" {
		t.Fatalf("end: %d %v", status, body)
	}
	status, body = alice.do("GET", "/api/calls/signals?since=0&ack=1", nil, "")
	signals, _ = body["signals"].([]any)
	kinds := map[string]bool{}
	for _, rawSig := range signals {
		kinds[rawSig.(map[string]any)["kind"].(string)] = true
	}
	if status != 200 || !kinds["answer"] || !kinds["end"] {
		t.Fatalf("alice inbox: %d %v", status, body)
	}
	var consumed int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM call_signals WHERE to_user=? AND consumed=1`,
		alice.userID).Scan(&consumed)
	if consumed != len(signals) {
		t.Fatalf("ack consumed=%d want %d", consumed, len(signals))
	}

	// Opportunistic expiry of signals older than an hour.
	s.ensureAutopilotTrust()
	if _, err := s.db.Exec(`INSERT INTO call_signals(call_id,from_user,to_user,kind,payload,created_at)
		VALUES('old-call-123',?,?,'ring','{}',datetime('now','-2 hours'))`,
		alice.userID, bob.userID); err != nil {
		t.Fatal(err)
	}
	if status, _ := bob.do("GET", "/api/calls/signals?since=0", nil, ""); status != 200 {
		t.Fatalf("poll for expiry: %d", status)
	}
	var old int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM call_signals WHERE call_id='old-call-123'`).Scan(&old)
	if old != 0 {
		t.Fatal("expired signal was not deleted")
	}

	// ICE config: STUN only without env, TURN passed through with env.
	t.Setenv("TURN_URL", "")
	t.Setenv("TURN_USERNAME", "")
	t.Setenv("TURN_CREDENTIAL", "")
	status, body = alice.do("GET", "/api/calls/ice-config", nil, "")
	servers, _ := body["iceServers"].([]any)
	if status != 200 || len(servers) != 1 {
		t.Fatalf("ice-config stun only: %d %v", status, body)
	}
	t.Setenv("TURN_URL", "turn:turn.example.com:3478")
	t.Setenv("TURN_USERNAME", "turnuser")
	t.Setenv("TURN_CREDENTIAL", "turnsecret")
	status, body = alice.do("GET", "/api/calls/ice-config", nil, "")
	servers, _ = body["iceServers"].([]any)
	if status != 200 || len(servers) != 2 {
		t.Fatalf("ice-config with TURN: %d %v", status, body)
	}
	if turn, _ := servers[1].(map[string]any); turn["username"] != "turnuser" ||
		turn["credential"] != "turnsecret" {
		t.Fatalf("TURN entry: %v", servers[1])
	}

	// Blocked pairs cannot signal.
	if _, err := s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`,
		bob.userID, alice.userID); err != nil {
		t.Fatal(err)
	}
	if status, _ := signal(alice, bob.userID, "offer", map[string]any{"sdp": "z"}); status != 403 {
		t.Fatalf("blocked signal: got %d want 403", status)
	}
}

func TestAutopilotTrustClientErrors(t *testing.T) {
	s, ts, ats := atTrustServer(t)
	user := atTrustClient(t, ats, signup(t, ts, "at-erruser@example.com", "Err User"))
	_, _ = s.db.Exec(`UPDATE users SET is_admin=0 WHERE id=?`, user.userID) // first signup is auto-admin
	adminBase := signup(t, ts, "at-erradmin@example.com", "Admin")
	makeAdmin(t, s, adminBase)
	admin := atTrustClient(t, ats, adminBase)
	anon := &testClient{t: t, server: ats}

	report := map[string]any{
		"message":    "TypeError: cannot read properties of undefined",
		"stack":      "TypeError: cannot read properties of undefined\n    at render (app.js:10:5)",
		"url":        "https://kudicircle.qd.je/app?token=secret123#frag",
		"appVersion": "1.2.3",
	}
	status, body := anon.do("POST", "/api/client-errors", report, "")
	if status != 201 || body["count"] != float64(1) {
		t.Fatalf("anon report: %d %v", status, body)
	}
	errorID := int64(body["id"].(float64))
	// Same fingerprint (message + first stack line) dedupes.
	report["url"] = "https://kudicircle.qd.je/app?token=other456"
	status, body = anon.do("POST", "/api/client-errors", report, "")
	if status != 201 || body["count"] != float64(2) || int64(body["id"].(float64)) != errorID {
		t.Fatalf("dedupe: %d %v", status, body)
	}
	var storedURL string
	var rows int
	_ = s.db.QueryRow(`SELECT url FROM client_errors WHERE id=?`, errorID).Scan(&storedURL)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM client_errors`).Scan(&rows)
	if rows != 1 || strings.Contains(storedURL, "secret") || strings.Contains(storedURL, "?") {
		t.Fatalf("stored url=%q rows=%d", storedURL, rows)
	}
	if status, _ := anon.do("POST", "/api/client-errors",
		map[string]any{"message": "  "}, ""); status != 400 {
		t.Fatalf("empty message: got %d want 400", status)
	}

	// Admin-only listing + resolve.
	if status, _ := user.do("GET", "/api/admin/client-errors", nil, ""); status != 403 {
		t.Fatalf("non-admin error list: got %d want 403", status)
	}
	if status, _ := user.do("POST",
		fmt.Sprintf("/api/admin/client-errors/%d/resolve", errorID), nil, ""); status != 403 {
		t.Fatalf("non-admin resolve: got %d want 403", status)
	}
	status, body = admin.do("GET", "/api/admin/client-errors", nil, "")
	errs, _ := body["errors"].([]any)
	if status != 200 || len(errs) != 1 || errs[0].(map[string]any)["count"] != float64(2) {
		t.Fatalf("admin list: %d %v", status, body)
	}
	if status, _ := admin.do("POST",
		fmt.Sprintf("/api/admin/client-errors/%d/resolve", errorID), nil, ""); status != 200 {
		t.Fatalf("resolve: %d", status)
	}
	status, body = admin.do("GET", "/api/admin/client-errors", nil, "")
	if errs, _ := body["errors"].([]any); status != 200 || len(errs) != 0 {
		t.Fatalf("unresolved after resolve: %d %v", status, body)
	}
	status, body = admin.do("GET", "/api/admin/client-errors?resolved=all", nil, "")
	errs, _ = body["errors"].([]any)
	if status != 200 || len(errs) != 1 || errs[0].(map[string]any)["resolved"] != true {
		t.Fatalf("resolved=all: %d %v", status, body)
	}

	// A repeat after resolution reopens the same row.
	status, body = anon.do("POST", "/api/client-errors", report, "")
	if status != 201 || body["count"] != float64(3) {
		t.Fatalf("reopen report: %d %v", status, body)
	}
	status, body = admin.do("GET", "/api/admin/client-errors", nil, "")
	if errs, _ := body["errors"].([]any); status != 200 || len(errs) != 1 {
		t.Fatalf("reopened in unresolved list: %d %v", status, body)
	}

	// Signed-in reports attach the user.
	if status, body := user.do("POST", "/api/client-errors", map[string]any{
		"message": "RangeError: too much recursion", "stack": "RangeError\n at f",
		"url": "/app/feed?x=1",
	}, ""); status != 201 {
		t.Fatalf("authed report: %d %v", status, body)
	} else {
		var attached int64
		_ = s.db.QueryRow(`SELECT COALESCE(user_id,0) FROM client_errors WHERE id=?`,
			int64(body["id"].(float64))).Scan(&attached)
		if attached != user.userID {
			t.Fatalf("attached user=%d want %d", attached, user.userID)
		}
	}
}
