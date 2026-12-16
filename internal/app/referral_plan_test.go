package app

import (
	"fmt"
	"testing"
)

func referralSetup(t *testing.T) (*Server, *testClient, *testClient, *testClient) {
	t.Helper()
	s, ts := newGrowthTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	referrer := signup(t, ts, "referrer@test.chat", "Referrer")
	_, body := referrer.do("GET", "/api/me/referrals", nil, "")
	code := body["code"].(string)
	referee := signupWithReferral(t, ts, "referee@test.chat", "Referee",
		map[string]any{"referralCode": code})
	_ = admin
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1,created_at=datetime('now','-2 days') WHERE id=?`, referee.userID)
	return s, admin, referrer, referee
}

func deposit(t *testing.T, c *testClient, amount, key string) {
	t.Helper()
	if st, b := c.do("POST", "/api/wallet/deposit", map[string]any{"amount": amount}, key); st != 201 {
		t.Fatalf("deposit %s: %d %v", amount, st, b)
	}
}

func releaseAllRewards(s *Server) {
	_, _ = s.db.Exec(`UPDATE referral_rewards SET release_at=datetime('now','-1 hour') WHERE status='pending'`)
	s.processReferralRewards()
}

func TestReferralScaledSmallContractCreditSpendAndExpiry(t *testing.T) {
	s, _, referrer, referee := referralSetup(t)
	// Client is a fresh user via direct signup on same server is not
	// available here; use referrer-independent contract rows instead.
	_ = referrer
	// ₦2,000 first contract -> 10% = ₦200 each, pending during cooling.
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username) VALUES('client@test.chat','Client','x','clientx')`)
	if err != nil {
		t.Fatal(err)
	}
	clientID, _ := res.LastInsertId()
	res, err = s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status,released_kobo)
		VALUES('service',?,?, 'Job',200000,500,'completed',190000)`, clientID, referee.userID)
	if err != nil {
		t.Fatal(err)
	}
	contractID, _ := res.LastInsertId()
	tx, _ := s.db.Begin()
	if err := maybeRewardReferralTx(tx, contractID, clientID, referee.userID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var amt int64
	var status string
	_ = s.db.QueryRow(`SELECT referrer_credit_kobo,status FROM referral_rewards WHERE trigger_kind='first_contract'`).Scan(&amt, &status)
	if amt != 20000 || status != "pending" {
		t.Fatalf("scaled reward = %d/%s, want 20000/pending", amt, status)
	}
	if got := balanceOf(t, s, creditAccount(referrer.userID)); got != 0 {
		t.Fatalf("credit during cooling = %d, want 0", got)
	}
	releaseAllRewards(s)
	// ₦200 first-contract + ₦5 commission share (5% of ₦100 commission).
	if got := balanceOf(t, s, creditAccount(referrer.userID)); got != 20500 {
		t.Fatalf("referrer credit after cooling = %d, want 20500", got)
	}
	// Spend referee credit on identity verification (discounted ₦1,200):
	// ₦200 credit + ₦1,000 wallet. Wallet must not gain the credit.
	deposit(t, referee, "2000", "dep-spend")
	walletBefore := balanceOf(t, s, userAccount(referee.userID))
	st, body := referee.do("POST", "/api/referral/purchase",
		map[string]any{"product": "identity", "useCredit": true}, "buy-identity-1")
	if st != 200 || body["creditKobo"].(float64) != 20000 || body["walletKobo"].(float64) != 100000 {
		t.Fatalf("identity purchase: %d %v", st, body)
	}
	if got := balanceOf(t, s, userAccount(referee.userID)); got != walletBefore-100000 {
		t.Fatalf("wallet after credit spend = %d, want %d", got, walletBefore-100000)
	}
	// Expiry: backdate referrer lot, process, balance returns to zero.
	_, _ = s.db.Exec(`UPDATE kudi_credit_lots SET expires_at=datetime('now','-1 hour')
		WHERE user_id=? AND status='available'`, referrer.userID)
	s.processReferralRewards()
	if got := balanceOf(t, s, creditAccount(referrer.userID)); got != 0 {
		t.Fatalf("credit after expiry = %d, want 0", got)
	}
}

func TestReferralVerificationAndSubscriptionTriggers(t *testing.T) {
	s, admin, referrer, referee := referralSetup(t)
	deposit(t, referee, "10000", "dep-triggers")
	st, body := referee.do("POST", "/api/referral/purchase",
		map[string]any{"product": "identity_verification"}, "buy-id-2")
	if st != 200 || body["discountKobo"].(float64) != 30000 {
		t.Fatalf("identity: %d %v", st, body)
	}
	var orderID int64
	_ = s.db.QueryRow(`SELECT id FROM verification_orders WHERE user_id=?`, referee.userID).Scan(&orderID)
	if orderID == 0 {
		t.Fatal("verification order not created")
	}
	// Not verified until admin approves.
	var verified int
	_ = s.db.QueryRow(`SELECT COALESCE((SELECT identity_verified FROM freelancer_profiles WHERE user_id=?),0)`, referee.userID).Scan(&verified)
	if verified != 0 {
		t.Fatal("identity granted before admin approval")
	}
	if st, b := admin.do("POST", fmt.Sprintf("/api/admin/verification-orders/%d/review", orderID),
		map[string]any{"approve": true}, ""); st != 200 {
		t.Fatalf("approve verification: %d %v", st, b)
	}
	_ = s.db.QueryRow(`SELECT identity_verified FROM freelancer_profiles WHERE user_id=?`, referee.userID).Scan(&verified)
	if verified != 1 {
		t.Fatal("identity not granted after approval")
	}
	// Plus: first month ₦999, referrer ₦500 + 6 x 10% share.
	st, body = referee.do("POST", "/api/referral/purchase",
		map[string]any{"product": "plus"}, "buy-plus-1")
	if st != 200 || body["walletKobo"].(float64) != 99900 {
		t.Fatalf("plus: %d %v", st, body)
	}
	var shares int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM referral_rewards WHERE trigger_kind='subscription_share'`).Scan(&shares)
	if shares != 6 {
		t.Fatalf("subscription shares = %d, want 6", shares)
	}
	releaseAllRewards(s)
	// identity 300 + plus 500 + 6*199.90 = ₦1,999.40
	want := int64(30000 + 50000 + 6*19990)
	if got := balanceOf(t, s, creditAccount(referrer.userID)); got != want {
		t.Fatalf("referrer credit = %d, want %d", got, want)
	}
}

func TestReferralMarketplaceProtectBoostAndClawback(t *testing.T) {
	s, _, referrer, referee := referralSetup(t)
	buyer := signup(t, referee.server, "buyer@test.chat", "Buyer")
	deposit(t, buyer, "30000", "dep-buyer")
	deposit(t, referee, "30000", "dep-referee")
	// Marketplace first sale ₦10,000: commission waived, ₦250 reward.
	res, err := s.db.Exec(`INSERT INTO listings(seller_id,title,description,price_naira) VALUES(?,'Phone','Nice',10000)`, referee.userID)
	if err != nil {
		t.Fatal(err)
	}
	listingID, _ := res.LastInsertId()
	st, body := buyer.do("POST", fmt.Sprintf("/api/listings/%d/buy", listingID),
		map[string]any{}, "buy-listing-1")
	if st != 200 || body["commissionWaivedKobo"].(float64) != 30000 {
		t.Fatalf("buy listing: %d %v", st, body)
	}
	orderID := int64(body["orderId"].(float64))
	var rewardAmt int64
	_ = s.db.QueryRow(`SELECT referrer_credit_kobo FROM referral_rewards WHERE trigger_kind='marketplace_first_sale'`).Scan(&rewardAmt)
	if rewardAmt != 25000 {
		t.Fatalf("marketplace reward = %d, want 25000", rewardAmt)
	}
	// Refund claws the reward back and restores the listing.
	if st, b := referee.do("POST", fmt.Sprintf("/api/marketplace/orders/%d/refund", orderID),
		map[string]any{}, "refund-1"); st != 200 {
		t.Fatalf("refund: %d %v", st, b)
	}
	var rstatus string
	_ = s.db.QueryRow(`SELECT status FROM referral_rewards WHERE trigger_kind='marketplace_first_sale'`).Scan(&rstatus)
	if rstatus != "clawed_back" {
		t.Fatalf("marketplace reward after refund = %s, want clawed_back", rstatus)
	}
	// Protect: first deal fee halved, release creates ₦250 reward.
	var buyerName string
	_ = s.db.QueryRow(`SELECT username FROM users WHERE id=?`, buyer.userID).Scan(&buyerName)
	st, body = referee.do("POST", "/api/protect/deals", map[string]any{
		"counterpartyUsername": buyerName, "amount": "10000", "description": "Design work",
	}, "protect-1")
	if st != 201 || body["feeDiscountKobo"].(float64) != 25000 {
		t.Fatalf("protect create: %d %v", st, body)
	}
	dealID := int64(body["dealId"].(float64))
	if st, b := referee.do("POST", fmt.Sprintf("/api/protect/deals/%d/release", dealID),
		map[string]any{}, "protect-rel-1"); st != 200 {
		t.Fatalf("protect release: %d %v", st, b)
	}
	_ = s.db.QueryRow(`SELECT referrer_credit_kobo FROM referral_rewards WHERE trigger_kind='protect_first'`).Scan(&rewardAmt)
	if rewardAmt != 25000 {
		t.Fatalf("protect reward = %d, want 25000", rewardAmt)
	}
	// Boost: first boost ₦200 discount, ₦200 referrer reward.
	serviceID := makeFreelancerWithService(t, referee, "5000")
	st, body = referee.do("POST", fmt.Sprintf("/api/services/%d/feature", serviceID),
		map[string]any{}, "boost-1")
	if st != 200 || body["discountKobo"].(float64) != 20000 {
		t.Fatalf("boost: %d %v", st, body)
	}
	_ = s.db.QueryRow(`SELECT referrer_credit_kobo FROM referral_rewards WHERE trigger_kind='first_boost'`).Scan(&rewardAmt)
	if rewardAmt != 20000 {
		t.Fatalf("boost reward = %d, want 20000", rewardAmt)
	}
	_ = referrer
}

func TestReferralPerRefereeCapAndTiers(t *testing.T) {
	s, _, referrer, referee := referralSetup(t)
	tx, _ := s.db.Begin()
	if _, err := createReferralRewardTx(tx, referee.userID, "test_huge", "test:huge:1",
		10_000_000, 0, 10_000_000, 7); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var amt int64
	_ = s.db.QueryRow(`SELECT referrer_credit_kobo FROM referral_rewards WHERE trigger_kind='test_huge'`).Scan(&amt)
	if amt != referralPerRefereeCapKobo {
		t.Fatalf("per-referee capped reward = %d, want %d", amt, referralPerRefereeCapKobo)
	}
	_ = referrer
	for rewarded, wantBps := range map[int]int{0: 0, 1: 0, 10: 1000, 25: 2000, 50: 3000} {
		if _, bps, _ := referralTier(rewarded); bps != wantBps {
			t.Fatalf("tier(%d) bps = %d, want %d", rewarded, bps, wantBps)
		}
	}
}
