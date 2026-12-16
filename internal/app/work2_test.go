package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Batch C tests. The work2 routes are mounted on their own mux sharing the
// same Server/DB (sessions are DB-backed, so cookies carry over); this
// keeps the tests valid before and after the parent wires
// migrateWork2/registerWork2Routes into migrate()/Handler().

func w2Setup(t *testing.T) (*Server, *httptest.Server, *httptest.Server) {
	t.Helper()
	s, ts := newTestServer(t)
	if err := s.migrateWork2(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.registerWork2Routes(mux)
	wts := httptest.NewServer(mux)
	t.Cleanup(wts.Close)
	return s, ts, wts
}

func w2Wrap(c *testClient, wts *httptest.Server) *testClient {
	return &testClient{t: c.t, server: wts, cookie: c.cookie, userID: c.userID}
}

func w2FreelancerProfile(t *testing.T, c *testClient) {
	t.Helper()
	status, body := c.do("PUT", "/api/me/freelancer", map[string]any{
		"headline": "Web designer", "about": "I build sites", "skills": []string{"React", "Design"},
		"availability": "available", "portfolio": []any{},
	}, "")
	if status != 200 {
		t.Fatalf("freelancer profile: %d %v", status, body)
	}
}

func TestWork2JobsAndProposals(t *testing.T) {
	_, ts, wts := w2Setup(t)
	signup(t, ts, "admin@w2.chat", "Admin")
	client := signup(t, ts, "client@w2.chat", "Client")
	freelancer := signup(t, ts, "free@w2.chat", "Freelancer")
	outsider := signup(t, ts, "out@w2.chat", "Outsider")
	wClient, wFree, wOut := w2Wrap(client, wts), w2Wrap(freelancer, wts), w2Wrap(outsider, wts)
	w2FreelancerProfile(t, freelancer)
	client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "20000"}, "dep-w2")

	status, body := client.do("POST", "/api/jobs", map[string]any{
		"title": "Build a landing page", "description": "Fast and pretty",
		"skills": []string{"React"}, "budget": "8000",
	}, "")
	if status != 201 {
		t.Fatalf("create job: %d %v", status, body)
	}
	jobID := int64(body["id"].(float64))

	// 41: owner sets screening questions; non-owner cannot.
	qPath := fmt.Sprintf("/api/jobs/%d/screening-questions", jobID)
	if status, _ := wOut.do("PUT", qPath, map[string]any{"questions": []any{
		map[string]any{"question": "Hijack?", "required": true}}}, ""); status != 404 {
		t.Fatalf("outsider set questions = %d, want 404", status)
	}
	status, body = wClient.do("PUT", qPath, map[string]any{"questions": []any{
		map[string]any{"question": "Link to past work?", "required": true},
		map[string]any{"question": "Start date?", "required": false},
	}}, "")
	if status != 200 {
		t.Fatalf("set questions: %d %v", status, body)
	}
	questions := body["_list"].([]any)
	if len(questions) != 2 {
		t.Fatalf("questions = %v", questions)
	}
	q1 := int64(questions[0].(map[string]any)["id"].(float64))

	// 42: proposal templates are private to their owner.
	status, body = wFree.do("POST", "/api/me/proposal-templates", map[string]any{
		"name": "Landing", "message": "I can build it", "price": "6000", "deliveryDays": 5}, "")
	if status != 201 {
		t.Fatalf("create template: %d %v", status, body)
	}
	tplID := int64(body["id"].(float64))
	if status, _ := wOut.do("PATCH", fmt.Sprintf("/api/me/proposal-templates/%d", tplID),
		map[string]any{"name": "Stolen"}, ""); status != 404 {
		t.Fatalf("outsider edit template = %d, want 404", status)
	}

	// Proposal + screening answers (required enforced).
	status, body = freelancer.do("POST", fmt.Sprintf("/api/jobs/%d/proposals", jobID), map[string]any{
		"message": "I can build it", "price": "6000", "deliveryDays": 5}, "")
	if status != 201 {
		t.Fatalf("proposal: %d %v", status, body)
	}
	proposalID := int64(body["id"].(float64))
	aPath := fmt.Sprintf("/api/jobs/%d/screening-answers", jobID)
	if status, _ := wFree.do("POST", aPath, map[string]any{"answers": []any{}}, ""); status != 400 {
		t.Fatalf("missing required answer = %d, want 400", status)
	}
	if status, body := wFree.do("POST", aPath, map[string]any{"answers": []any{
		map[string]any{"questionId": q1, "answer": "https://example.com/work"}}}, ""); status != 200 {
		t.Fatalf("answers: %d %v", status, body)
	}
	if status, _ := wOut.do("GET", fmt.Sprintf("/api/proposals/%d/screening-answers", proposalID), nil, ""); status != 404 {
		t.Fatalf("outsider read answers = %d, want 404", status)
	}

	// 43: comparison is owner-only and carries answers + summary.
	cPath := fmt.Sprintf("/api/jobs/%d/proposal-comparison", jobID)
	if status, _ := wFree.do("GET", cPath, nil, ""); status != 404 {
		t.Fatalf("freelancer comparison = %d, want 404", status)
	}
	status, body = wClient.do("GET", cPath, nil, "")
	if status != 200 {
		t.Fatalf("comparison: %d %v", status, body)
	}
	props := body["proposals"].([]any)
	if len(props) != 1 || body["summary"].(map[string]any)["count"].(float64) != 1 {
		t.Fatalf("comparison body = %v", body)
	}
	answers := props[0].(map[string]any)["answers"].([]any)
	if answers[0].(map[string]any)["answer"] != "https://example.com/work" {
		t.Fatalf("comparison answers = %v", answers)
	}

	// 44: edit/withdraw only own + pending.
	ePath := fmt.Sprintf("/api/proposals/%d/edit", proposalID)
	if status, _ := wOut.do("POST", ePath, map[string]any{
		"message": "hijack", "price": "500", "deliveryDays": 1}, ""); status != 404 {
		t.Fatalf("outsider edit proposal = %d, want 404", status)
	}
	if status, body := wFree.do("POST", ePath, map[string]any{
		"message": "Updated pitch", "price": "5500", "deliveryDays": 4}, ""); status != 200 {
		t.Fatalf("edit proposal: %d %v", status, body)
	}
	wPath := fmt.Sprintf("/api/proposals/%d/withdraw", proposalID)
	if status, _ := wFree.do("POST", wPath, nil, ""); status != 200 {
		t.Fatalf("withdraw = %d, want 200", status)
	}
	if status, _ := wFree.do("POST", wPath, nil, ""); status != 409 {
		t.Fatalf("double withdraw = %d, want 409", status)
	}
	if status, _ := wFree.do("POST", ePath, map[string]any{
		"message": "back", "price": "5500", "deliveryDays": 4}, ""); status != 409 {
		t.Fatalf("edit withdrawn = %d, want 409", status)
	}
	// Resubmit (existing upsert revives a withdrawn proposal), then hire:
	// editing a hired proposal must 409.
	if status, body := freelancer.do("POST", fmt.Sprintf("/api/jobs/%d/proposals", jobID), map[string]any{
		"message": "Back again", "price": "5500", "deliveryDays": 4}, ""); status != 201 {
		t.Fatalf("resubmit proposal: %d %v", status, body)
	}
	if status, body := client.do("POST", fmt.Sprintf("/api/proposals/%d/hire", proposalID),
		map[string]any{}, "hire-w2"); status != 201 {
		t.Fatalf("hire: %d %v", status, body)
	}
	if status, _ := wFree.do("POST", ePath, map[string]any{
		"message": "too late", "price": "5000", "deliveryDays": 3}, ""); status != 409 {
		t.Fatalf("edit hired = %d, want 409", status)
	}
	if status, _ := wFree.do("POST", wPath, nil, ""); status != 409 {
		t.Fatalf("withdraw hired = %d, want 409", status)
	}

	// 45/46: close/reopen/expire/duplicate on a fresh job; filled job refuses.
	if status, _ := wClient.do("POST", fmt.Sprintf("/api/jobs/%d/close", jobID), nil, ""); status != 409 {
		t.Fatalf("close filled job = %d, want 409", status)
	}
	_, body = client.do("POST", "/api/jobs", map[string]any{
		"title": "Logo design", "description": "Simple", "skills": []string{"Design"}, "budget": "3000"}, "")
	job2 := int64(body["id"].(float64))
	if status, _ := wOut.do("POST", fmt.Sprintf("/api/jobs/%d/close", job2), nil, ""); status != 404 {
		t.Fatalf("outsider close = %d, want 404", status)
	}
	for _, step := range []string{"close", "reopen", "expire", "reopen"} {
		if status, body := wClient.do("POST", fmt.Sprintf("/api/jobs/%d/%s", job2, step), nil, ""); status != 200 {
			t.Fatalf("%s job: %d %v", step, status, body)
		}
	}
	if status, body := wClient.do("POST", fmt.Sprintf("/api/jobs/%d/duplicate", job2), nil, ""); status != 201 {
		t.Fatalf("duplicate: %d %v", status, body)
	} else if int64(body["id"].(float64)) == job2 {
		t.Fatal("duplicate returned the same job id")
	}

	// 60: interview proposal + accept with a proposed time only.
	when := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	status, body = wClient.do("POST", "/api/interviews", map[string]any{
		"recipientId": freelancer.userID, "jobId": jobID, "title": "Intro call",
		"times": []string{when}}, "")
	if status != 201 {
		t.Fatalf("interview: %d %v", status, body)
	}
	ivID := int64(body["id"].(float64))
	if status, _ := wOut.do("POST", fmt.Sprintf("/api/interviews/%d/respond", ivID),
		map[string]any{"action": "accept", "chosenTime": when}, ""); status != 404 {
		t.Fatalf("outsider respond interview = %d, want 404", status)
	}
	if status, _ := wFree.do("POST", fmt.Sprintf("/api/interviews/%d/respond", ivID),
		map[string]any{"action": "accept", "chosenTime": time.Now().UTC().Add(72 * time.Hour).Format(time.RFC3339)}, ""); status != 400 {
		t.Fatalf("accept unproposed time = %d, want 400", status)
	}
	if status, body := wFree.do("POST", fmt.Sprintf("/api/interviews/%d/respond", ivID),
		map[string]any{"action": "accept", "chosenTime": when}, ""); status != 200 || body["status"] != "accepted" {
		t.Fatalf("accept interview: %d %v", status, body)
	}
}

func TestWork2ContractTipAndExtras(t *testing.T) {
	s, ts, wts := w2Setup(t)
	signup(t, ts, "admin@w2b.chat", "Admin")
	client := signup(t, ts, "client@w2b.chat", "Client")
	freelancer := signup(t, ts, "free@w2b.chat", "Freelancer")
	outsider := signup(t, ts, "out@w2b.chat", "Outsider")
	wClient, wFree, wOut := w2Wrap(client, wts), w2Wrap(freelancer, wts), w2Wrap(outsider, wts)
	serviceID := makeFreelancerWithService(t, freelancer, "5000")
	client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-w2b") // ₦9,900
	_, body := client.do("POST", fmt.Sprintf("/api/services/%d/hire", serviceID), map[string]any{}, "hire-w2b")
	contractID := int64(body["contractId"].(float64)) // client ₦4,900, escrow ₦5,000
	if status, _ := freelancer.do("POST", fmt.Sprintf("/api/contracts/%d/accept", contractID), nil, ""); status != 200 {
		t.Fatalf("accept = %d", status)
	}
	tipPath := fmt.Sprintf("/api/contracts/%d/tip", contractID)

	// Non-parties and the freelancer cannot tip; missing key is refused.
	if status, _ := wOut.do("POST", tipPath, map[string]any{"amount": "1000"}, "tip-out"); status != 404 {
		t.Fatalf("outsider tip = %d, want 404", status)
	}
	if status, _ := wFree.do("POST", tipPath, map[string]any{"amount": "1000"}, "tip-free"); status != 404 {
		t.Fatalf("freelancer tip = %d, want 404", status)
	}
	if status, _ := wClient.do("POST", tipPath, map[string]any{"amount": "1000"}, ""); status != 400 {
		t.Fatalf("tip without idempotency key = %d, want 400", status)
	}
	// Insufficient balance moves nothing.
	if status, _ := wClient.do("POST", tipPath, map[string]any{"amount": "9000"}, "tip-big"); status != 400 {
		t.Fatalf("oversized tip = %d, want 400", status)
	}
	if got := balanceOf(t, s, userAccount(client.userID)); got != 490000 {
		t.Fatalf("client after failed tips = %d, want 490000", got)
	}

	// Exact tip: ₦1,000 client -> freelancer in full, idempotent replay.
	status, body := wClient.do("POST", tipPath, map[string]any{"amount": "1000", "note": "Great start"}, "tip-1")
	if status != 201 || body["amountKobo"].(float64) != 100000 || body["feeKobo"].(float64) != 0 {
		t.Fatalf("tip: %d %v", status, body)
	}
	if got := balanceOf(t, s, userAccount(client.userID)); got != 390000 {
		t.Fatalf("client after tip = %d, want 390000", got)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != 100000 {
		t.Fatalf("freelancer after tip = %d, want 100000", got)
	}
	if status, _ := wClient.do("POST", tipPath, map[string]any{"amount": "1000", "note": "Great start"}, "tip-1"); status != 201 {
		t.Fatalf("tip replay = %d, want 201", status)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != 100000 {
		t.Fatalf("tip replay paid twice: freelancer = %d", got)
	}
	// Ledger entries for the tip balance to zero.
	var entrySum, entryCount int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(e.amount_kobo),0),COUNT(*) FROM ledger_entries e
		JOIN ledger_transactions t ON t.id=e.tx_id WHERE t.kind='contract_tip' AND t.contract_id=?`,
		contractID).Scan(&entrySum, &entryCount)
	if entrySum != 0 || entryCount != 2 {
		t.Fatalf("tip ledger sum=%d entries=%d, want 0/2", entrySum, entryCount)
	}

	// 51: private notes are invisible to the other party and outsiders.
	notesPath := fmt.Sprintf("/api/contracts/%d/notes", contractID)
	if status, _ := wClient.do("POST", notesPath, map[string]any{"body": "Client-only note"}, ""); status != 201 {
		t.Fatalf("create note = %d", status)
	}
	if _, list := wFree.doList("GET", notesPath); len(list) != 0 {
		t.Fatalf("freelancer saw client's private notes: %v", list)
	}
	if status, _ := wOut.do("GET", notesPath, nil, ""); status != 404 {
		t.Fatalf("outsider notes = %d, want 404", status)
	}
	if status, _ := wOut.do("GET", fmt.Sprintf("/api/contracts/%d/timeline", contractID), nil, ""); status != 404 {
		t.Fatalf("outsider timeline = %d, want 404", status)
	}

	// 48/49/52: deliver -> countdown -> revision -> resubmit -> versions.
	if status := freelancer.deliver(contractID, true); status != 200 {
		t.Fatalf("deliver = %d", status)
	}
	status, body = wClient.do("GET", fmt.Sprintf("/api/contracts/%d/auto-approval", contractID), nil, "")
	if status != 200 || body["autoRelease"] != false || body["secondsRemaining"].(float64) <= 0 {
		t.Fatalf("auto-approval: %d %v", status, body)
	}
	// Tip is refused while delivered (only in-progress/completed).
	if status, _ := wClient.do("POST", tipPath, map[string]any{"amount": "500"}, "tip-delivered"); status != 409 {
		t.Fatalf("tip while delivered = %d, want 409", status)
	}
	if status, body := wClient.do("POST", fmt.Sprintf("/api/contracts/%d/revisions", contractID),
		map[string]any{"note": "Make the hero bolder"}, ""); status != 201 {
		t.Fatalf("request revision: %d %v", status, body)
	}
	if status, body := wFree.do("POST", fmt.Sprintf("/api/contracts/%d/revisions/resubmit", contractID),
		map[string]any{"note": "Bolder hero done"}, ""); status != 200 {
		t.Fatalf("resubmit: %d %v", status, body)
	}
	_, body = wClient.do("GET", fmt.Sprintf("/api/contracts/%d/revisions", contractID), nil, "")
	if body["count"].(float64) != 1 {
		t.Fatalf("revision count = %v, want 1", body["count"])
	}
	_, body = wClient.do("GET", fmt.Sprintf("/api/contracts/%d/delivery-versions", contractID), nil, "")
	if versions := body["versions"].([]any); len(versions) != 2 {
		t.Fatalf("delivery versions = %v, want 2", versions)
	}
	_, body = wFree.do("GET", fmt.Sprintf("/api/contracts/%d/timeline", contractID), nil, "")
	kinds := map[string]bool{}
	for _, e := range body["events"].([]any) {
		kinds[e.(map[string]any)["kind"].(string)] = true
	}
	for _, want := range []string{"created", "delivery", "money", "revision", "tip_sent"} {
		if !kinds[want] {
			t.Fatalf("timeline missing %q: %v", want, kinds)
		}
	}

	// Release, then a tip on the completed contract still works exactly.
	if status, _ := client.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID),
		map[string]any{}, "rel-w2b"); status != 200 {
		t.Fatalf("release = %d", status)
	}
	before := balanceOf(t, s, userAccount(freelancer.userID))
	if status, _ := wClient.do("POST", tipPath, map[string]any{"amount": "500"}, "tip-2"); status != 201 {
		t.Fatalf("tip on completed = %d, want 201", status)
	}
	if got := balanceOf(t, s, userAccount(freelancer.userID)); got != before+50000 {
		t.Fatalf("completed tip: freelancer %d -> %d, want +50000", before, got)
	}
	_, body = wFree.do("GET", fmt.Sprintf("/api/contracts/%d/tips", contractID), nil, "")
	if body["totalKobo"].(float64) != 150000 {
		t.Fatalf("tips total = %v, want 150000", body["totalKobo"])
	}
}

func TestWork2Messaging(t *testing.T) {
	_, ts, wts := w2Setup(t)
	signup(t, ts, "admin@w2c.chat", "Admin")
	alice := signup(t, ts, "alice@w2c.chat", "Alice")
	bob := signup(t, ts, "bob@w2c.chat", "Bob")
	outsider := signup(t, ts, "out@w2c.chat", "Outsider")
	wAlice, wBob, wOut := w2Wrap(alice, wts), w2Wrap(bob, wts), w2Wrap(outsider, wts)

	// Friends-only DM: alice and bob befriend each other first.
	alice.do("POST", fmt.Sprintf("/api/friends/%d", bob.userID), nil, "")
	bob.do("POST", fmt.Sprintf("/api/friends/%d/accept", alice.userID), nil, "")
	if status, _ := alice.do("POST", fmt.Sprintf("/api/messages/%d", bob.userID),
		map[string]any{"body": "Hello Bob, about the logo"}, ""); status != 201 {
		t.Fatalf("send message = %d", status)
	}
	_, msgs := wAlice.doList("GET", fmt.Sprintf("/api/conversations/%d/messages", bob.userID))
	if len(msgs) != 1 {
		t.Fatalf("conversation = %v", msgs)
	}
	msgID := int64(msgs[0].(map[string]any)["id"].(float64))
	item := fmt.Sprintf("/api/messages/item/%d", msgID)

	// 53/54/57 authz: outsider gets 404, recipient cannot edit/delete.
	if status, _ := wOut.do("POST", item+"/reactions", map[string]any{"kind": "👍"}, ""); status != 404 {
		t.Fatalf("outsider react = %d, want 404", status)
	}
	if status, _ := wBob.do("PATCH", item, map[string]any{"body": "edited by bob"}, ""); status != 403 {
		t.Fatalf("recipient edit = %d, want 403", status)
	}
	if status, _ := wBob.do("DELETE", item, nil, ""); status != 403 {
		t.Fatalf("recipient delete = %d, want 403", status)
	}
	if status, body := wBob.do("POST", item+"/reactions", map[string]any{"kind": "👍"}, ""); status != 200 ||
		body["myReaction"] != "👍" {
		t.Fatalf("react: %d %v", status, body)
	}
	if status, _ := wBob.do("POST", item+"/pin", nil, ""); status != 200 {
		t.Fatalf("pin = %d", status)
	}
	if _, pinned := wAlice.doList("GET", fmt.Sprintf("/api/conversations/%d/pinned", bob.userID)); len(pinned) != 1 {
		t.Fatalf("pinned = %v, want 1", pinned)
	}

	// 55 typing + 56 read receipts (with privacy toggle).
	if status, _ := wBob.do("POST", fmt.Sprintf("/api/conversations/%d/typing", alice.userID),
		map[string]any{"typing": true}, ""); status != 200 {
		t.Fatalf("set typing = %d", status)
	}
	if _, body := wAlice.do("GET", fmt.Sprintf("/api/conversations/%d/typing", bob.userID), nil, ""); body["typing"] != true {
		t.Fatalf("typing not visible: %v", body)
	}
	if status, _ := wBob.do("POST", fmt.Sprintf("/api/conversations/%d/read", alice.userID), nil, ""); status != 200 {
		t.Fatalf("mark read = %d", status)
	}
	_, msgs = wAlice.doList("GET", fmt.Sprintf("/api/conversations/%d/messages", bob.userID))
	if msgs[0].(map[string]any)["readByPeer"] != true {
		t.Fatalf("read receipt missing: %v", msgs[0])
	}
	// Bob turns receipts off: the next message gets no receipt.
	if status, _ := wBob.do("PUT", "/api/me/message-prefs", map[string]any{"readReceipts": false}, ""); status != 200 {
		t.Fatalf("prefs = %d", status)
	}
	alice.do("POST", fmt.Sprintf("/api/messages/%d", bob.userID), map[string]any{"body": "Second logo note"}, "")
	if _, body := wBob.do("POST", fmt.Sprintf("/api/conversations/%d/read", alice.userID), nil, ""); body["recorded"] != false {
		t.Fatalf("receipt recorded despite privacy toggle: %v", body)
	}
	_, msgs = wAlice.doList("GET", fmt.Sprintf("/api/conversations/%d/messages", bob.userID))
	if msgs[1].(map[string]any)["readByPeer"] != false {
		t.Fatalf("receipt leaked despite toggle: %v", msgs[1])
	}

	// 58 search sees only own conversations.
	if _, hits := wAlice.doList("GET", "/api/messages/search?q=logo"); len(hits) != 2 {
		t.Fatalf("alice search hits = %v, want 2", hits)
	}
	if _, hits := wOut.doList("GET", "/api/messages/search?q=logo"); len(hits) != 0 {
		t.Fatalf("outsider search hits = %v, want 0", hits)
	}

	// 54 edit then delete own message; body is wiped everywhere.
	if status, _ := wAlice.do("PATCH", item, map[string]any{"body": "Hello Bob, about the banner"}, ""); status != 200 {
		t.Fatalf("edit own = %d", status)
	}
	if status, _ := wAlice.do("DELETE", item, nil, ""); status != 200 {
		t.Fatalf("delete own = %d", status)
	}
	_, msgs = wBob.doList("GET", fmt.Sprintf("/api/conversations/%d/messages", alice.userID))
	first := msgs[0].(map[string]any)
	if first["deleted"] != true || first["body"] != "" {
		t.Fatalf("deleted message still readable: %v", first)
	}
	if _, pinned := wAlice.doList("GET", fmt.Sprintf("/api/conversations/%d/pinned", bob.userID)); len(pinned) != 0 {
		t.Fatalf("deleted message still pinned: %v", pinned)
	}

	// 59 quick replies CRUD, owner-only.
	status, body := wAlice.do("POST", "/api/me/quick-replies",
		map[string]any{"title": "Thanks", "body": "Thanks! I will check and reply today."}, "")
	if status != 201 {
		t.Fatalf("quick reply: %d %v", status, body)
	}
	qrID := int64(body["id"].(float64))
	if status, _ := wBob.do("DELETE", fmt.Sprintf("/api/me/quick-replies/%d", qrID), nil, ""); status != 404 {
		t.Fatalf("bob delete alice quick reply = %d, want 404", status)
	}
	if status, _ := wAlice.do("DELETE", fmt.Sprintf("/api/me/quick-replies/%d", qrID), nil, ""); status != 200 {
		t.Fatalf("delete quick reply = %d", status)
	}
}

func TestWork2ConversationList(t *testing.T) {
	_, ts, wts := w2Setup(t)
	signup(t, ts, "admin@w2list.chat", "Admin")
	alice := signup(t, ts, "alice@w2list.chat", "Alice")
	bob := signup(t, ts, "bob@w2list.chat", "Bob")
	cara := signup(t, ts, "cara@w2list.chat", "Cara")
	wAlice, wBob, wCara := w2Wrap(alice, wts), w2Wrap(bob, wts), w2Wrap(cara, wts)

	// Friends-only DM: befriend before messaging.
	bob.do("POST", fmt.Sprintf("/api/friends/%d", alice.userID), nil, "")
	alice.do("POST", fmt.Sprintf("/api/friends/%d/accept", bob.userID), nil, "")
	alice.do("POST", fmt.Sprintf("/api/friends/%d", cara.userID), nil, "")
	cara.do("POST", fmt.Sprintf("/api/friends/%d/accept", alice.userID), nil, "")
	bob.do("POST", fmt.Sprintf("/api/messages/%d", alice.userID), map[string]any{"body": "Hi Alice"}, "")
	bob.do("POST", fmt.Sprintf("/api/messages/%d", alice.userID), map[string]any{"body": "About the job"}, "")
	alice.do("POST", fmt.Sprintf("/api/messages/%d", cara.userID), map[string]any{"body": "Hello Cara"}, "")

	_, list := wAlice.doList("GET", "/api/conversations")
	if len(list) != 2 {
		t.Fatalf("alice conversations = %v, want 2", list)
	}
	// Newest first: Cara thread was touched last.
	first := list[0].(map[string]any)
	second := list[1].(map[string]any)
	if int64(first["peerId"].(float64)) != cara.userID || first["lastBody"] != "Hello Cara" || first["unread"].(float64) != 0 {
		t.Fatalf("first conversation = %v", first)
	}
	if int64(second["peerId"].(float64)) != bob.userID || second["lastBody"] != "About the job" || second["unread"].(float64) != 2 {
		t.Fatalf("second conversation = %v", second)
	}
	// Outsider with no threads sees an empty list, never others' threads.
	outsider := signup(t, ts, "out@w2list.chat", "Outsider")
	if _, l := w2Wrap(outsider, wts).doList("GET", "/api/conversations"); len(l) != 0 {
		t.Fatalf("outsider conversations = %v, want empty", l)
	}
	// Marking read clears Alice's unread even with receipts off, and
	// does not create a receipt Bob can see.
	if status, _ := wAlice.do("PUT", "/api/me/message-prefs", map[string]any{"readReceipts": false}, ""); status != 200 {
		t.Fatalf("prefs = %d", status)
	}
	if status, body := wAlice.do("POST", fmt.Sprintf("/api/conversations/%d/read", bob.userID), nil, ""); status != 200 || body["recorded"] != false {
		t.Fatalf("mark read receipts-off: %d %v", status, body)
	}
	_, list = wAlice.doList("GET", "/api/conversations")
	for _, item := range list {
		if item.(map[string]any)["unread"].(float64) != 0 {
			t.Fatalf("unread not cleared: %v", list)
		}
	}
	_, msgs := wBob.doList("GET", fmt.Sprintf("/api/conversations/%d/messages", alice.userID))
	if msgs[0].(map[string]any)["readByPeer"] != false {
		t.Fatalf("receipt leaked despite toggle: %v", msgs[0])
	}
	_ = wCara
}
