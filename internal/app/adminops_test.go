package app

// Items 13–16: money gates, referral farming limits, cash-out queue,
// public fees, admin dashboard. Test-mode money only.

import (
	"fmt"
	"strings"
	"testing"
)

// makeCashoutEligible satisfies the item-13 cash-out gate (verified
// email + account at least 24h old) for a test fixture user.
func makeCashoutEligible(t *testing.T, s *Server, userID int64) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE users SET email_verified=1,
		created_at=datetime('now','-2 days') WHERE id=?`, userID); err != nil {
		t.Fatal(err)
	}
}

func cashoutPayload(amount string) map[string]any {
	return map[string]any{"amount": amount, "password": "mango-tractor-42"}
}

func TestDepositVelocityLimits(t *testing.T) {
	_, ts := newTestServer(t)
	_ = signup(t, ts, "admin@test.chat", "Admin")
	user := signup(t, ts, "dep@test.chat", "Depositor")
	for i := 0; i < depositMaxPerHour; i++ {
		if status, body := user.do("POST", "/api/wallet/deposit",
			map[string]any{"amount": "100"}, fmt.Sprintf("dep-v-%d", i)); status != 201 {
			t.Fatalf("deposit %d: %d %v", i, status, body)
		}
	}
	if status, body := user.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "100"}, "dep-v-over"); status != 429 {
		t.Fatalf("6th deposit in an hour = %d %v, want 429", status, body)
	}
	// Hourly amount cap: one ₦50,000 deposit fills the hour.
	big := signup(t, ts, "big@test.chat", "Big Depositor")
	if status, body := big.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "50000"}, "dep-big-1"); status != 201 {
		t.Fatalf("big deposit: %d %v", status, body)
	}
	if status, body := big.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "100"}, "dep-big-2"); status != 429 {
		t.Fatalf("deposit over hourly amount cap = %d %v, want 429", status, body)
	}
}

func TestCashoutGates(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	user := signup(t, ts, "gate@test.chat", "Gated")
	user.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-g")

	// Unverified + brand-new account: blocked, with blockers listed.
	if status, body := user.do("POST", "/api/wallet/cashout", cashoutPayload("2000"), "cash-g0"); status != 403 {
		t.Fatalf("unverified cashout = %d %v, want 403", status, body)
	}
	_, gates := user.do("GET", "/api/me/money-gates", nil, "")
	if gates["cashoutEligible"] != false || len(gates["cashoutBlockers"].([]any)) < 2 {
		t.Fatalf("gates view wrong: %v", gates)
	}
	// Verified but still under 24h old: still blocked.
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1 WHERE id=?`, user.userID)
	if status, body := user.do("POST", "/api/wallet/cashout", cashoutPayload("2000"), "cash-g1"); status != 403 {
		t.Fatalf("young-account cashout = %d %v, want 403", status, body)
	}
	// Eligible: succeeds and carries risk flags for the admin queue.
	makeCashoutEligible(t, s, user.userID)
	status, body := user.do("POST", "/api/wallet/cashout", cashoutPayload("2000"), "cash-g2")
	if status != 201 {
		t.Fatalf("eligible cashout: %d %v", status, body)
	}
	if flags, _ := body["riskFlags"].(string); !strings.Contains(flags, "first_cashout") {
		t.Fatalf("riskFlags = %q, want first_cashout", flags)
	}
	cashoutID := int64(body["id"].(float64))
	// One pending at a time.
	if status, body := user.do("POST", "/api/wallet/cashout", cashoutPayload("1000"), "cash-g3"); status != 403 && status != 409 {
		t.Fatalf("second pending cashout = %d %v, want 403/409", status, body)
	}
	// Daily velocity: reject, repeat to the 3/day cap, then blocked.
	for i := 0; i < cashoutMaxPerDay; i++ {
		if i > 0 {
			st, b := user.do("POST", "/api/wallet/cashout", cashoutPayload("1000"), fmt.Sprintf("cash-gx-%d", i))
			if st != 201 {
				t.Fatalf("cashout %d: %d %v", i, st, b)
			}
			cashoutID = int64(b["id"].(float64))
		}
		if status, body := admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", cashoutID),
			map[string]any{"approve": false, "reason": "velocity test", "password": "mango-tractor-42"}, fmt.Sprintf("cash-gr-%d", i)); status != 200 {
			t.Fatalf("reject %d: %d %v", i, status, body)
		}
	}
	if status, body := user.do("POST", "/api/wallet/cashout", cashoutPayload("1000"), "cash-g-over"); status != 403 && status != 429 {
		t.Fatalf("cashout over daily cap = %d %v, want 403/429", status, body)
	}
}

func TestPublicFeesTransparency(t *testing.T) {
	_, ts := newTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	anon := &testClient{t: t, server: ts}
	status, body := anon.do("GET", "/api/public/fees", nil, "")
	if status != 200 || body["testMode"] != true {
		t.Fatalf("public fees anon: %d %v", status, body)
	}
	items := body["items"].([]any)
	if len(items) != 5 {
		t.Fatalf("fee items = %d, want 5 (commission/deposit/cashout/featured/referral)", len(items))
	}
	ex := body["workedExample"].(map[string]any)
	contract := ex["contract"].(map[string]any)
	if contract["commissionKobo"].(float64) != 50000 || contract["freelancerReceivesKobo"].(float64) != 950000 {
		t.Fatalf("worked example contract wrong: %v", contract)
	}
	if ex["cashout"].(map[string]any)["netKobo"].(float64) != 990000 {
		t.Fatalf("worked example cashout wrong: %v", ex["cashout"])
	}
	// Live settings: an admin fee change shows up immediately.
	if status, body := admin.do("PUT", "/api/admin/fees", map[string]any{
		"commissionBps": 1000, "depositBps": 100, "cashoutFlatKobo": 20000,
		"featuredFlatKobo": 100000, "featuredDays": 7, "password": "mango-tractor-42",
	}, ""); status != 200 {
		t.Fatalf("update fees: %d %v", status, body)
	}
	_, body = anon.do("GET", "/api/public/fees", nil, "")
	ex = body["workedExample"].(map[string]any)
	if ex["contract"].(map[string]any)["commissionKobo"].(float64) != 100000 ||
		ex["cashout"].(map[string]any)["feeKobo"].(float64) != 20000 {
		t.Fatalf("public fees did not reflect live settings: %v", ex)
	}
}

func TestAdminCashoutQueueAndDashboard(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	user := signup(t, ts, "queue@test.chat", "Queue User")
	user.do("POST", "/api/wallet/deposit", map[string]any{"amount": "30000"}, "dep-q")
	makeCashoutEligible(t, s, user.userID)
	status, body := user.do("POST", "/api/wallet/cashout", cashoutPayload("25000"), "cash-q1")
	if status != 201 {
		t.Fatalf("cashout: %d %v", status, body)
	}
	cashoutID := int64(body["id"].(float64))

	// Non-admins are locked out of queue summary + dashboard.
	if status, _ := user.do("GET", "/api/admin/cashouts/summary", nil, ""); status != 403 {
		t.Fatalf("user summary = %d, want 403", status)
	}
	if status, _ := user.do("GET", "/api/admin/dashboard", nil, ""); status != 403 {
		t.Fatalf("user dashboard = %d, want 403", status)
	}
	// Filters: search hits, flagged filter, bad sort rejected.
	if status, list := admin.doList("GET", "/api/admin/cashouts?status=pending&q=Queue"); status != 200 || len(list) != 1 {
		t.Fatalf("filtered queue: %d %v", status, list)
	}
	if _, list := admin.doList("GET", "/api/admin/cashouts?status=pending&q=nobody"); len(list) != 0 {
		t.Fatalf("search miss returned %v", list)
	}
	if _, list := admin.doList("GET", "/api/admin/cashouts?status=pending&flagged=1"); len(list) != 1 {
		t.Fatalf("flagged filter returned %v (large/first cash-out should be flagged)", list)
	}
	if status, _ := admin.do("GET", "/api/admin/cashouts?sort=bogus", nil, ""); status != 400 {
		t.Fatalf("bad sort = %d, want 400", status)
	}
	// Summary totals before review.
	_, sum := admin.do("GET", "/api/admin/cashouts/summary", nil, "")
	pending := sum["byStatus"].(map[string]any)["pending"].(map[string]any)
	if pending["count"].(float64) != 1 || pending["amountKobo"].(float64) != 2500000 ||
		pending["netKobo"].(float64) != 2490000 {
		t.Fatalf("summary pending wrong: %v", pending)
	}
	// Approve with a reason: audit log entry is written.
	if status, body := admin.do("POST", fmt.Sprintf("/api/admin/cashouts/%d/review", cashoutID),
		map[string]any{"approve": true, "reason": "looks fine", "password": "mango-tractor-42"}, "cash-qr"); status != 200 {
		t.Fatalf("approve: %d %v", status, body)
	}
	_, sum = admin.do("GET", "/api/admin/cashouts/summary", nil, "")
	audit := sum["audit"].([]any)
	if len(audit) != 1 || !strings.Contains(audit[0].(map[string]any)["detail"].(string), "looks fine") {
		t.Fatalf("audit log wrong: %v", audit)
	}
	// Dashboard aggregate.
	status, dash := admin.do("GET", "/api/admin/dashboard", nil, "")
	if status != 200 || dash["testMode"] != true {
		t.Fatalf("dashboard: %d %v", status, dash)
	}
	queues := dash["queues"].(map[string]any)
	for _, k := range []string{"disputesOpen", "cashoutsPending", "reportsOpen", "abuseFlagsOpen", "referralsFlagged"} {
		if _, ok := queues[k]; !ok {
			t.Fatalf("dashboard queues missing %s: %v", k, queues)
		}
	}
	volume := dash["volumeKobo"].(map[string]any)
	if volume["deposits"].(float64) != 3000000 || volume["cashoutsPaid"].(float64) != 2500000 {
		t.Fatalf("dashboard volume wrong: %v", volume)
	}
	if dash["analytics"].(map[string]any)["users"].(float64) != 2 {
		t.Fatalf("dashboard analytics wrong: %v", dash["analytics"])
	}
}

func TestDuplicateSignalClusterFlagged(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	// Test clients share one IP + User-Agent, like one device minting
	// accounts: from the 4th account a cluster flag should exist.
	for i := 0; i < 4; i++ {
		signup(t, ts, fmt.Sprintf("dup%d@test.chat", i), fmt.Sprintf("Dup %d", i))
	}
	status, body := admin.do("GET", "/api/admin/abuse-flags?status=open", nil, "")
	if status != 200 {
		t.Fatalf("abuse flags: %d %v", status, body)
	}
	flags := body["flags"].([]any)
	if len(flags) == 0 || body["openCount"].(float64) < 1 {
		t.Fatalf("expected a shared-signal cluster flag, got %v", body)
	}
	flagID := int64(flags[0].(map[string]any)["id"].(float64))
	if status, body := admin.do("POST", fmt.Sprintf("/api/admin/abuse-flags/%d/review", flagID),
		map[string]any{"status": "dismissed", "note": "shared household"}, ""); status != 200 {
		t.Fatalf("review flag: %d %v", status, body)
	}
	if status, _ := admin.do("POST", fmt.Sprintf("/api/admin/abuse-flags/%d/review", flagID),
		map[string]any{"status": "reviewed"}, ""); status != 409 {
		t.Fatalf("double review = %d, want 409", status)
	}
	// Signals are stored hashed (64 hex chars), never as a raw IP/UA.
	var bad int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM account_signals WHERE length(value_hash)<>64`).Scan(&bad)
	if bad != 0 {
		t.Fatalf("%d account signals are not SHA-256 hashes", bad)
	}
}

func TestReferralFarmingClusterHeldAndReleased(t *testing.T) {
	s, ts := newGrowthTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	referrer := signup(t, ts, "farmer@test.chat", "Farmer")
	_, body := referrer.do("GET", "/api/me/referrals", nil, "")
	code := body["code"].(string)
	// Three referees from the same IP/device signal as the referrer.
	var referee *testClient
	for i := 0; i < referralClusterHold; i++ {
		c := signupWithReferral(t, ts, fmt.Sprintf("ref%d@test.chat", i),
			fmt.Sprintf("Referee %d", i), map[string]any{"referralCode": code})
		if i == 0 {
			referee = c
		}
	}
	client := signup(t, ts, "buyer2@test.chat", "Buyer")
	serviceID := makeFreelancerWithService(t, referee, "5000")
	client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-farm")
	hireAcceptDeliverRelease(t, client, referee, serviceID, "farm")

	// Reward held: pending + flagged, no bonus paid yet.
	var status, reason string
	var referralID int64
	_ = s.db.QueryRow(`SELECT id,status,flag_reason FROM referrals WHERE referee_id=?`,
		referee.userID).Scan(&referralID, &status, &reason)
	if status != "pending" || !strings.Contains(reason, "farming") {
		t.Fatalf("referral = %s/%q, want pending farming hold", status, reason)
	}
	if got := balanceOf(t, s, userAccount(referrer.userID)); got != 0 {
		t.Fatalf("held referrer balance = %d, want 0", got)
	}
	// Release before clearing the flag: still held.
	if st, b := admin.do("POST", fmt.Sprintf("/api/admin/referrals/%d/release-reward", referralID),
		map[string]any{"password": "mango-tractor-42"}, "rel-early"); st != 409 {
		t.Fatalf("early release = %d %v, want 409", st, b)
	}
	// Flagged list shows it; clear, then release pays both sides once.
	_, flagged := admin.do("GET", "/api/admin/referrals/flagged", nil, "")
	if len(flagged["referrals"].([]any)) == 0 {
		t.Fatalf("flagged referrals empty: %v", flagged)
	}
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1,created_at=datetime('now','-2 days') WHERE id=?`, referee.userID)
	if st, b := admin.do("POST", fmt.Sprintf("/api/admin/referrals/%d/clear-flag", referralID),
		map[string]any{}, ""); st != 200 {
		t.Fatalf("clear flag: %d %v", st, b)
	}
	if st, b := admin.do("POST", fmt.Sprintf("/api/admin/referrals/%d/release-reward", referralID),
		map[string]any{"password": "mango-tractor-42"}, "rel-1"); st != 200 {
		t.Fatalf("release reward: %d %v", st, b)
	}
	if got := balanceOf(t, s, creditAccount(referrer.userID)); got != referralBonusKobo {
		t.Fatalf("referrer credit after release = %d, want %d", got, referralBonusKobo)
	}
	if got := balanceOf(t, s, creditAccount(referee.userID)); got != referralBonusKobo {
		t.Fatalf("referee credit after release = %d, want %d", got, referralBonusKobo)
	}
	if got := balanceOf(t, s, userAccount(referee.userID)); got != 475000 {
		t.Fatalf("referee wallet after release = %d, want escrow only", got)
	}
	if st, _ := admin.do("POST", fmt.Sprintf("/api/admin/referrals/%d/release-reward", referralID),
		map[string]any{"password": "mango-tractor-42"}, "rel-2"); st != 409 {
		t.Fatalf("double release = %d, want 409", st)
	}
}

func TestReferralMonthlyCapDefersReward(t *testing.T) {
	s, ts := newGrowthTestServer(t)
	_ = signup(t, ts, "admin@test.chat", "Admin")
	referrer := signup(t, ts, "monthly@test.chat", "Monthly")
	_, body := referrer.do("GET", "/api/me/referrals", nil, "")
	code := body["code"].(string)
	referee := signupWithReferral(t, ts, "late2@test.chat", "Late Referee",
		map[string]any{"referralCode": code})
	client := signup(t, ts, "buyer3@test.chat", "Buyer")
	// Seed the 30-day cap, rewarded 2 days ago (outside the 24h cap).
	for i := 0; i < referralMaxRewarded30d; i++ {
		res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username) VALUES(?,?,?,?)`,
			fmt.Sprintf("mdummy%d@test.chat", i), "Dummy", "x", fmt.Sprintf("mdummy%d", i))
		if err != nil {
			t.Fatal(err)
		}
		dummyID, _ := res.LastInsertId()
		if _, err := s.db.Exec(`INSERT INTO referrals(referrer_id,referee_id,code,status,bonus_kobo,rewarded_at)
			VALUES(?,?,?,'rewarded',?,datetime('now','-2 days'))`,
			referrer.userID, dummyID, code, referralBonusKobo); err != nil {
			t.Fatal(err)
		}
	}
	serviceID := makeFreelancerWithService(t, referee, "5000")
	client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-monthly")
	hireAcceptDeliverRelease(t, client, referee, serviceID, "monthly")

	var status, reason string
	_ = s.db.QueryRow(`SELECT status,flag_reason FROM referrals WHERE referee_id=?`,
		referee.userID).Scan(&status, &reason)
	if status != "pending" || !strings.Contains(reason, "monthly cap") {
		t.Fatalf("referral = %s/%q, want pending monthly-cap hold", status, reason)
	}
	if got := balanceOf(t, s, userAccount(referrer.userID)); got != 0 {
		t.Fatalf("capped referrer balance = %d, want 0", got)
	}
}
