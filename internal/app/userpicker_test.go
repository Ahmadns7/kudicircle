package app

import (
	"net/http"
	"testing"
)

// befriend makes two test users accepted friends (friends-only DM).
func befriend(a, b *testClient) {
	a.do("POST", "/api/friends/"+itoa(b.userID), nil, "")
	b.do("POST", "/api/friends/"+itoa(a.userID)+"/accept", nil, "")
}

func TestUserPickerSearch(t *testing.T) {
	s, ts := newTestServer(t)
	me := signup(t, ts, "picker.me@gmail.com", "Picker Me")
	ada := signup(t, ts, "adaeze.real@gmail.com", "Adaeze Okafor")
	demo := signup(t, ts, "demo_ada@demo.kudicircle.local", "Adaeze Demo")
	throwaway := signup(t, ts, "ada.test@example.com", "Adaeze Test")
	banned := signup(t, ts, "adaeze.banned@gmail.com", "Adaeze Banned")
	if _, err := s.db.Exec(`UPDATE users SET is_banned=1 WHERE id=?`, banned.userID); err != nil {
		t.Fatal(err)
	}
	_ = demo
	_ = throwaway

	// Unauthenticated is rejected.
	res, err := http.Get(ts.URL + "/api/users/search?q=ada")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("unauth search = %d, want 401", res.StatusCode)
	}

	// Short query returns empty (no enumeration).
	status, list := me.doList("GET", "/api/users/search?q=a")
	if status != 200 || len(list) != 0 {
		t.Fatalf("short query = %d %v, want 200 empty", status, list)
	}

	// Real match only: demo, test (example.com) and banned excluded.
	status, list = me.doList("GET", "/api/users/search?q=adaeze")
	if status != 200 || len(list) != 1 {
		t.Fatalf("search adaeze = %d %v, want exactly the real user", status, list)
	}
	got := list[0].(map[string]any)
	if int64(got["id"].(float64)) != ada.userID {
		t.Fatalf("match id = %v, want %d", got["id"], ada.userID)
	}
	if _, leaked := got["email"]; leaked {
		t.Fatalf("picker leaked email: %v", got)
	}

	// Self never appears; @username search works.
	_, list = me.doList("GET", "/api/users/search?q=picker")
	for _, item := range list {
		if int64(item.(map[string]any)["id"].(float64)) == me.userID {
			t.Fatal("self appeared in picker results")
		}
	}
	var username string
	if err := s.db.QueryRow(`SELECT username FROM users WHERE id=?`, ada.userID).Scan(&username); err != nil {
		t.Fatal(err)
	}
	_, list = me.doList("GET", "/api/users/search?q=@"+username)
	if len(list) != 1 {
		t.Fatalf("@username search = %v, want 1 match", list)
	}

	// LIKE wildcards are literal, not match-all.
	_, list = me.doList("GET", "/api/users/search?q=%25%25")
	if len(list) != 0 {
		t.Fatalf("wildcard query = %v, want empty", list)
	}
}

func TestFriendsOnlyDM(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "alice.dm@gmail.com", "Alice DM")
	bob := signup(t, ts, "bob.dm@gmail.com", "Bob DM")
	carol := signup(t, ts, "carol.dm@gmail.com", "Carol DM")

	msg := func(c *testClient, to int64) int {
		status, _ := c.do("POST", "/api/messages/"+itoa(to), map[string]any{"body": "hello"}, "")
		return status
	}
	// Non-friends cannot start a DM.
	if st := msg(alice, bob.userID); st != 403 {
		t.Fatalf("non-friend DM = %d, want 403", st)
	}
	// Picker reports friend status for the Add Friend affordance.
	_, list := alice.doList("GET", "/api/users/search?q=bob")
	if len(list) != 1 || list[0].(map[string]any)["friendStatus"] != "none" {
		t.Fatalf("picker friendStatus = %v, want none", list)
	}
	// Friend request -> pending_out, still cannot message.
	if st, _ := alice.do("POST", "/api/friends/"+itoa(bob.userID), nil, ""); st != 201 && st != 200 {
		t.Fatalf("friend request = %d", st)
	}
	if st := msg(alice, bob.userID); st != 403 {
		t.Fatalf("pending-friend DM = %d, want 403", st)
	}
	_, list = alice.doList("GET", "/api/users/search?q=bob")
	if len(list) != 1 || list[0].(map[string]any)["friendStatus"] != "pending_out" {
		t.Fatalf("picker friendStatus = %v, want pending_out", list)
	}
	// Accept -> messaging works both ways.
	if st, _ := bob.do("POST", "/api/friends/"+itoa(alice.userID)+"/accept", nil, ""); st != 200 {
		t.Fatalf("accept = %d", st)
	}
	if st := msg(alice, bob.userID); st != 201 {
		t.Fatalf("friend DM = %d, want 201", st)
	}
	if st := msg(bob, alice.userID); st != 201 {
		t.Fatalf("friend reply = %d, want 201", st)
	}
	// Privacy "none" blocks even friends.
	if _, err := s.db.Exec(`UPDATE users SET privacy_message_policy='none' WHERE id=?`, bob.userID); err != nil {
		t.Fatal(err)
	}
	if st := msg(alice, bob.userID); st != 403 {
		t.Fatalf("DM to policy-none friend = %d, want 403", st)
	}
	if _, err := s.db.Exec(`UPDATE users SET privacy_message_policy='everyone' WHERE id=?`, bob.userID); err != nil {
		t.Fatal(err)
	}
	// Contract parties may message without friendship (work coordination).
	if _, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status)
		VALUES('job',?,?,'Logo',100000,500,'in_progress')`, alice.userID, carol.userID); err != nil {
		t.Fatal(err)
	}
	if st := msg(alice, carol.userID); st != 201 {
		t.Fatalf("contract-party DM = %d, want 201", st)
	}
	// Blocked friend cannot message.
	if _, err := s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`, bob.userID, alice.userID); err != nil {
		t.Fatal(err)
	}
	if st := msg(alice, bob.userID); st != 403 {
		t.Fatalf("blocked DM = %d, want 403", st)
	}
}

func TestTransactionDetailVerifyAndQR(t *testing.T) {
	_, ts := newTestServer(t)
	owner := signup(t, ts, "owner.txn@gmail.com", "Owner Txn")
	stranger := signup(t, ts, "stranger.txn@gmail.com", "Stranger Txn")
	if st, body := owner.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-detail"); st != 200 && st != 201 {
		t.Fatalf("deposit = %d %v", st, body)
	}
	_, wallet := owner.do("GET", "/api/wallet", nil, "")
	history, _ := wallet["history"].([]any)
	if len(history) == 0 {
		t.Fatalf("no history: %v", wallet)
	}
	ref, _ := history[0].(map[string]any)["reference"].(string)
	if ref == "" {
		t.Fatalf("history row has no reference: %v", history[0])
	}
	// Owner detail: status, balance after, verify URL.
	st, detail := owner.do("GET", "/api/me/transactions/"+ref, nil, "")
	if st != 200 || detail["status"] != "completed" || detail["verifyUrl"] == "" || detail["myBalanceAfterKobo"] == nil {
		t.Fatalf("detail = %d %v", st, detail)
	}
	// Stranger gets 404 (existence not confirmed).
	if st, _ := stranger.do("GET", "/api/me/transactions/"+ref, nil, ""); st != 404 {
		t.Fatalf("stranger detail = %d, want 404", st)
	}
	if st, _ := stranger.do("GET", "/api/me/transactions/"+ref+"/qr.svg", nil, ""); st != 404 {
		t.Fatalf("stranger QR = %d, want 404", st)
	}
	// Public verify page works without auth; unknown ref 404s.
	res, err := http.Get(ts.URL + "/verify/transaction/" + ref)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("public verify = %d, want 200", res.StatusCode)
	}
	res, err = http.Get(ts.URL + "/verify/transaction/KC-TXN-AAAAAAAAAAAAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("unknown verify = %d, want 404", res.StatusCode)
	}
}

func TestAuditDetailCard(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin.audit@gmail.com", "Admin Audit") // first user = admin
	target := signup(t, ts, "target.audit@gmail.com", "Target Audit")
	plain := signup(t, ts, "plain.audit@gmail.com", "Plain Audit")
	if _, err := s.db.Exec(`UPDATE users SET is_admin=1 WHERE id=?`, admin.userID); err != nil {
		t.Fatal(err)
	}
	res, err := s.db.Exec(`INSERT INTO admin_audit_log(admin_id,action,target_type,target_id,detail,ip,user_agent)
		VALUES(?,?,?,?,?,?,?)`, admin.userID, "maintenance.set", "maintenance", 0,
		"test enabled=true starts= ends=: Site under test mode", "203.0.113.7", "Mozilla/5.0 (Linux; Android 14) Chrome/120 Mobile")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	st, d := admin.do("GET", "/api/admin/audit-log/"+itoa(id), nil, "")
	if st != 200 {
		t.Fatalf("audit detail = %d %v", st, d)
	}
	if d["summary"] != "Changed maintenance / test mode" || d["ip"] != "203.0.113.7" || d["device"] == "" {
		t.Fatalf("detail summary/ip/device = %v", d)
	}
	fields, _ := d["fields"].([]any)
	labels := map[string]bool{}
	for _, f := range fields {
		labels[f.(map[string]any)["label"].(string)] = true
	}
	if !labels["Enabled"] || !labels["Message"] {
		t.Fatalf("parsed fields = %v", fields)
	}
	// Non-admin forbidden; unknown id 404.
	if st, _ := plain.do("GET", "/api/admin/audit-log/"+itoa(id), nil, ""); st != 403 {
		t.Fatalf("non-admin audit detail = %d, want 403", st)
	}
	if st, _ := admin.do("GET", "/api/admin/audit-log/999999", nil, ""); st != 404 {
		t.Fatalf("unknown audit detail = %d, want 404", st)
	}
	// Target name resolution for user targets.
	res, _ = s.db.Exec(`INSERT INTO admin_audit_log(admin_id,action,target_type,target_id,detail)
		VALUES(?,?,?,?,?)`, admin.userID, "user.ban", "user", target.userID, "")
	id, _ = res.LastInsertId()
	_, d = admin.do("GET", "/api/admin/audit-log/"+itoa(id), nil, "")
	if d["summary"] != "Banned a user" {
		t.Fatalf("ban summary = %v", d)
	}
	if name, _ := d["targetName"].(string); name == "" {
		t.Fatalf("targetName empty: %v", d)
	}
	// Parser units.
	if got := parseAuditDetail("feature_flag.set", "new_wallet=true"); len(got) != 1 || got[0].Value != "true" {
		t.Fatalf("flag parse = %v", got)
	}
	if got := parseAuditDetail("user.email_verified", "true"); len(got) != 1 || got[0].Value != "Yes" {
		t.Fatalf("bool parse = %v", got)
	}
}
