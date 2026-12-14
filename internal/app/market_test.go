package app

import (
	"fmt"
	"testing"
)

func marketSetup(t *testing.T) (*Server, *testClient, *testClient) {
	t.Helper()
	s, ts := newTestServer(t)
	client := signup(t, ts, "client@x.com", "Client")
	free := signup(t, ts, "free@x.com", "Freelancer")
	if st, body := free.do("PUT", "/api/me/freelancer", map[string]any{
		"headline": "Web designer", "about": "I build sites", "skills": []string{"React", "Web Design"},
		"availability": "available", "portfolio": []any{},
	}, ""); st != 200 {
		t.Fatalf("profile: %d %v", st, body)
	}
	if st, body := client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "50000"}, "dep-1"); st != 201 && st != 200 {
		t.Fatalf("deposit: %d %v", st, body)
	}
	return s, client, free
}

func userBalance(s *Server, userID int64) int64 { return s.balance(userAccount(userID)) }

func TestMilestonesPartialRelease(t *testing.T) {
	s, client, free := marketSetup(t)
	// client has 49,500 after 1% deposit fee
	st, body := client.do("POST", "/api/offers", map[string]any{
		"recipientId": free.userID, "title": "Website", "amount": "10000", "deliveryDays": 7,
	}, "")
	if st != 201 {
		t.Fatalf("offer: %d %v", st, body)
	}
	offerID := int64(body["id"].(float64))
	st, body = free.do("POST", fmt.Sprintf("/api/offers/%d/respond", offerID), map[string]any{"accept": true}, "offer-accept-1")
	if st != 201 {
		t.Fatalf("accept offer: %d %v", st, body)
	}
	contractID := int64(body["contractId"].(float64))
	if got := userBalance(s, client.userID); got != 3950000 {
		t.Fatalf("client balance after fund = %d, want 3950000", got)
	}
	// milestone 4,000 submit + approve -> freelancer 3,800 (5% commission)
	st, body = client.do("POST", fmt.Sprintf("/api/contracts/%d/milestones", contractID),
		map[string]any{"title": "Design", "amount": "4000"}, "")
	if st != 201 {
		t.Fatalf("milestone: %d %v", st, body)
	}
	mid := int64(body["id"].(float64))
	if st, _ := free.do("POST", fmt.Sprintf("/api/milestones/%d/submit", mid), map[string]any{"note": "done"}, ""); st != 200 {
		t.Fatalf("submit milestone: %d", st)
	}
	st, body = client.do("POST", fmt.Sprintf("/api/milestones/%d/approve", mid), map[string]any{}, "ms-approve-1")
	if st != 200 {
		t.Fatalf("approve milestone: %d %v", st, body)
	}
	if got := userBalance(s, free.userID); got != 380000 {
		t.Fatalf("freelancer after milestone = %d, want 380000", got)
	}
	// repeat with same idempotency key pays nothing more
	st, _ = client.do("POST", fmt.Sprintf("/api/milestones/%d/approve", mid), map[string]any{}, "ms-approve-1")
	if st != 200 || userBalance(s, free.userID) != 380000 {
		t.Fatalf("idempotent milestone approve failed: %d bal %d", st, userBalance(s, free.userID))
	}
	// milestone exceeding remaining (6,000) rejected
	st, _ = client.do("POST", fmt.Sprintf("/api/contracts/%d/milestones", contractID),
		map[string]any{"title": "Too big", "amount": "7000"}, "")
	if st != 400 {
		t.Fatalf("oversized milestone: %d, want 400", st)
	}
	// deliver + release remaining 6,000 -> freelancer +5,700
	if st := free.deliver(contractID, false); st != 200 {
		t.Fatalf("deliver: %d", st)
	}
	st, body = client.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID), map[string]any{}, "rel-1")
	if st != 200 {
		t.Fatalf("release: %d %v", st, body)
	}
	if got := userBalance(s, free.userID); got != 950000 {
		t.Fatalf("freelancer final = %d, want 950000", got)
	}
	if got := s.balance(acctEscrow); got != 0 {
		t.Fatalf("escrow = %d, want 0", got)
	}
	if got := s.balance(acctPlatform); got != 50000+50000 { // deposit fee 500 + commission 500
		t.Fatalf("platform = %d, want 100000", got)
	}
}

func TestHourlyDiaryAndEnd(t *testing.T) {
	s, client, free := marketSetup(t)
	st, body := client.do("POST", "/api/offers", map[string]any{
		"recipientId": free.userID, "title": "Hourly help", "amount": "10000", "deliveryDays": 30,
		"kind": "hourly", "hourlyRate": "2000", "weeklyLimitMinutes": 600,
	}, "")
	if st != 201 {
		t.Fatalf("hourly offer: %d %v", st, body)
	}
	offerID := int64(body["id"].(float64))
	st, body = free.do("POST", fmt.Sprintf("/api/offers/%d/respond", offerID), map[string]any{"accept": true}, "h-accept")
	if st != 201 {
		t.Fatalf("accept: %d %v", st, body)
	}
	contractID := int64(body["contractId"].(float64))
	// log 90 minutes at ₦2,000/hr = ₦3,000
	st, body = free.do("POST", fmt.Sprintf("/api/contracts/%d/time", contractID),
		map[string]any{"minutes": 90, "memo": "Built homepage"}, "")
	if st != 201 || int64(body["amountKobo"].(float64)) != 300000 {
		t.Fatalf("log time: %d %v", st, body)
	}
	entryID := int64(body["id"].(float64))
	st, body = client.do("POST", fmt.Sprintf("/api/time/%d/review", entryID), map[string]any{"approve": true}, "time-1")
	if st != 200 {
		t.Fatalf("approve time: %d %v", st, body)
	}
	if got := userBalance(s, free.userID); got != 285000 { // 3,000 - 5%
		t.Fatalf("freelancer hourly = %d, want 285000", got)
	}
	// weekly limit: 600 cap, 90 used, 600 more exceeds
	st, _ = free.do("POST", fmt.Sprintf("/api/contracts/%d/time", contractID),
		map[string]any{"minutes": 600, "memo": "too much"}, "")
	if st != 400 {
		t.Fatalf("weekly limit: %d, want 400", st)
	}
	// end contract: remaining 7,000 refunded
	before := userBalance(s, client.userID)
	st, body = client.do("POST", fmt.Sprintf("/api/contracts/%d/end-hourly", contractID), map[string]any{}, "end-1")
	if st != 200 || int64(body["refundedKobo"].(float64)) != 700000 {
		t.Fatalf("end hourly: %d %v", st, body)
	}
	if got := userBalance(s, client.userID); got != before+700000 {
		t.Fatalf("client refund = %d, want %d", got, before+700000)
	}
	if got := s.balance(acctEscrow); got != 0 {
		t.Fatalf("escrow = %d, want 0", got)
	}
}

func TestContestAwardAndCancel(t *testing.T) {
	s, client, free := marketSetup(t)
	st, body := client.do("POST", "/api/contests", map[string]any{
		"title": "Logo contest", "brief": "Design a logo", "skills": []string{"Web Design"}, "prize": "5000",
	}, "contest-1")
	if st != 201 {
		t.Fatalf("contest: %d %v", st, body)
	}
	contestID := int64(body["id"].(float64))
	if st, body := free.do("POST", fmt.Sprintf("/api/contests/%d/entries", contestID),
		map[string]any{"message": "My concept"}, ""); st != 201 {
		t.Fatalf("entry: %d %v", st, body)
	}
	st, body = client.do("GET", fmt.Sprintf("/api/contests/%d", contestID), nil, "")
	if st != 200 {
		t.Fatalf("get contest: %d %v", st, body)
	}
	entries := body["entries"].([]any)
	entryID := int64(entries[0].(map[string]any)["id"].(float64))
	st, body = client.do("POST", fmt.Sprintf("/api/contests/%d/award", contestID),
		map[string]any{"entryId": entryID}, "award-1")
	if st != 200 {
		t.Fatalf("award: %d %v", st, body)
	}
	if got := userBalance(s, free.userID); got != 475000 { // 5,000 - 5%
		t.Fatalf("winner = %d, want 475000", got)
	}
	// second award blocked
	st, _ = client.do("POST", fmt.Sprintf("/api/contests/%d/award", contestID),
		map[string]any{"entryId": entryID}, "award-2")
	if st != 409 {
		t.Fatalf("double award: %d, want 409", st)
	}
	// cancel refunds prize
	st, body = client.do("POST", "/api/contests", map[string]any{
		"title": "Banner", "brief": "x", "prize": "2000",
	}, "contest-2")
	c2 := int64(body["id"].(float64))
	before := userBalance(s, client.userID)
	st, _ = client.do("POST", fmt.Sprintf("/api/contests/%d/cancel", c2), map[string]any{}, "cancel-1")
	if st != 200 || userBalance(s, client.userID) != before+200000 {
		t.Fatalf("cancel refund: %d bal %d", st, userBalance(s, client.userID))
	}
	if got := s.balance(acctEscrow); got != 0 {
		t.Fatalf("escrow = %d, want 0", got)
	}
}

func TestPackagesAddonsHire(t *testing.T) {
	s, client, free := marketSetup(t)
	st, body := free.do("POST", "/api/services", map[string]any{
		"title": "Landing page", "description": "Fast site", "skills": []string{"React"},
		"price": "5000", "deliveryDays": 5, "status": "active", "images": []any{},
	}, "")
	if st != 201 {
		t.Fatalf("service: %d %v", st, body)
	}
	svcID := int64(body["id"].(float64))
	st, body = free.do("PUT", fmt.Sprintf("/api/services/%d/packages", svcID), map[string]any{
		"packages": []any{
			map[string]any{"name": "Basic", "description": "1 page", "price": "5000", "deliveryDays": 5, "revisions": 1},
			map[string]any{"name": "Premium", "description": "5 pages", "price": "15000", "deliveryDays": 10, "revisions": 3},
		},
		"addons": []any{map[string]any{"title": "Extra fast", "price": "2000", "extraDays": 0}},
		"faqs":   []any{map[string]any{"question": "Do you write copy?", "answer": "Yes, Premium includes it."}},
	}, "")
	if st != 200 {
		t.Fatalf("packages: %d %v", st, body)
	}
	pkgs := body["packages"].([]any)
	premiumID := int64(pkgs[1].(map[string]any)["id"].(float64))
	addonID := int64(body["addons"].([]any)[0].(map[string]any)["id"].(float64))
	// hire Premium + add-on = 17,000 escrow
	before := userBalance(s, client.userID)
	st, body = client.do("POST", fmt.Sprintf("/api/services/%d/hire", svcID),
		map[string]any{"packageId": premiumID, "addonIds": []int64{addonID}}, "hire-pkg-1")
	if st != 201 || int64(body["amountKobo"].(float64)) != 1700000 {
		t.Fatalf("hire package: %d %v", st, body)
	}
	if got := userBalance(s, client.userID); got != before-1700000 {
		t.Fatalf("client after package hire = %d", got)
	}
	// outsider cannot set packages
	st, _ = client.do("PUT", fmt.Sprintf("/api/services/%d/packages", svcID), map[string]any{
		"packages": []any{}, "addons": []any{}, "faqs": []any{},
	}, "")
	if st != 404 {
		t.Fatalf("non-owner packages: %d, want 404", st)
	}
}

func TestAlertsInvitesBadgesAnalytics(t *testing.T) {
	s, client, free := marketSetup(t)
	_ = s
	// saved search + job alert
	if st, body := free.do("POST", "/api/saved-searches", map[string]any{
		"keyword": "", "skills": []string{"React"}, "alerts": true,
	}, ""); st != 201 {
		t.Fatalf("saved search: %d %v", st, body)
	}
	st, body := client.do("POST", "/api/jobs", map[string]any{
		"title": "React dashboard", "description": "Build it", "skills": []string{"React"},
		"budget": "20000",
	}, "")
	if st != 201 {
		t.Fatalf("job: %d %v", st, body)
	}
	jobID := int64(body["id"].(float64))
	st, notesBody := free.do("GET", "/api/notifications", nil, "")
	notes, _ := notesBody["notifications"].([]any)
	found := false
	for _, n := range notes {
		if n.(map[string]any)["kind"] == "job_alert" {
			found = true
		}
	}
	if !found {
		t.Fatalf("job alert notification missing: %v", notes)
	}
	// recommended jobs includes it
	st, recs := free.doList("GET", "/api/jobs/recommended")
	if st != 200 || len(recs) == 0 {
		t.Fatalf("recommended jobs: %d %v", st, recs)
	}
	// invite + favorite
	if st, body := client.do("POST", fmt.Sprintf("/api/jobs/%d/invite", jobID),
		map[string]any{"freelancerId": free.userID, "message": "Please apply"}, ""); st != 201 {
		t.Fatalf("invite: %d %v", st, body)
	}
	if st, invites := free.doList("GET", "/api/invites"); st != 200 || len(invites) != 1 {
		t.Fatalf("invites: %d %v", st, invites)
	}
	if st, body := client.do("POST", fmt.Sprintf("/api/freelancers/%d/favorite", free.userID), map[string]any{}, ""); st != 200 || body["favorite"] != true {
		t.Fatalf("favorite: %d %v", st, body)
	}
	if st, favs := client.doList("GET", "/api/favorites"); st != 200 || len(favs) != 1 {
		t.Fatalf("favorites: %d %v", st, favs)
	}
	// skill test: Programming answers are index [1,1,1,1,1]
	st, body = free.do("POST", "/api/skill-tests/Programming/submit",
		map[string]any{"answers": []int{1, 1, 1, 1, 1}}, "")
	if st != 200 || body["passed"] != true {
		t.Fatalf("skill test: %d %v", st, body)
	}
	// badges + level + analytics
	st, body = client.do("GET", fmt.Sprintf("/api/freelancers/%d/badges", free.userID), nil, "")
	if st != 200 || body["level"] == "" {
		t.Fatalf("badges: %d %v", st, body)
	}
	badges := fmt.Sprint(body["badges"])
	if badges == "[]" {
		t.Fatalf("expected badge, got %v", body)
	}
	st, body = free.do("GET", "/api/me/analytics", nil, "")
	if st != 200 || body["stats"] == nil {
		t.Fatalf("analytics: %d %v", st, body)
	}
	// admin verify (first signup is admin = client)
	st, body = client.do("POST", fmt.Sprintf("/api/admin/freelancers/%d/verify", free.userID),
		map[string]any{"verified": true}, "")
	if st != 200 {
		t.Fatalf("verify: %d %v", st, body)
	}
	st, body = client.do("GET", fmt.Sprintf("/api/freelancers/%d/badges", free.userID), nil, "")
	if body["identityVerified"] != true {
		t.Fatalf("identityVerified not set: %v", body)
	}
	// non-admin cannot verify
	st, _ = free.do("POST", fmt.Sprintf("/api/admin/freelancers/%d/verify", free.userID),
		map[string]any{"verified": true}, "")
	if st != 403 {
		t.Fatalf("non-admin verify: %d, want 403", st)
	}
}
