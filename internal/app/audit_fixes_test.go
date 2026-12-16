package app

// Security-audit fix regressions: escrow freeze enforcement, auth-link
// allowlist, TOTP pending expiry + encryption at rest, discovery
// privacy, offer expiry/frozen payer, reactivate hardening,
// idempotency fingerprint, referral threshold, content guards,
// blocked-pair suppression, skill-test cap, forgot cooldown and the
// failure-only step-up limiter.

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAuditEscrowFreezeBlocksMoneyPaths(t *testing.T) {
	s, admin, client, freelancer, contractID := escrowFixture(t)
	if status, _ := freelancer.do("POST", fmt.Sprintf("/api/contracts/%d/accept", contractID), nil, ""); status != 200 {
		t.Fatalf("accept: %d", status)
	}
	st, body := client.do("POST", fmt.Sprintf("/api/contracts/%d/milestones", contractID),
		map[string]any{"title": "Part", "amount": "1000"}, "")
	if st != 201 {
		t.Fatalf("milestone: %d %v", st, body)
	}
	mid := int64(body["id"].(float64))
	if st, _ := freelancer.do("POST", fmt.Sprintf("/api/milestones/%d/submit", mid),
		map[string]any{"note": "done"}, ""); st != 200 {
		t.Fatalf("submit milestone: %d", st)
	}
	if status, body := escrowAction(admin, contractID, "freeze", "audit", "audit-freeze"); status != 200 {
		t.Fatalf("freeze: %d %v", status, body)
	}
	escrowBefore := balanceOf(t, s, acctEscrow)
	// Milestone approval, tip and full release must all refuse.
	if st, body := client.do("POST", fmt.Sprintf("/api/milestones/%d/approve", mid),
		map[string]any{}, "audit-ms-approve"); st != 409 {
		t.Fatalf("frozen milestone approve = %d %v, want 409", st, body)
	}
	if st, body := client.do("POST", fmt.Sprintf("/api/contracts/%d/tip", contractID),
		map[string]any{"amount": "100"}, "audit-tip"); st != 409 {
		t.Fatalf("frozen tip = %d %v, want 409", st, body)
	}
	if st := freelancer.deliver(contractID, false); st != 200 {
		t.Fatalf("deliver: %d", st)
	}
	if st, body := client.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID),
		map[string]any{}, "audit-release"); st != 409 {
		t.Fatalf("frozen release = %d %v, want 409", st, body)
	}
	// Dispute resolution must refuse too (and not move the status).
	if st, _ := client.do("POST", fmt.Sprintf("/api/contracts/%d/dispute", contractID),
		map[string]any{"reason": "audit"}, ""); st != 200 {
		t.Fatalf("dispute: %d", st)
	}
	if st, body := admin.do("POST", fmt.Sprintf("/api/admin/contracts/%d/resolve", contractID),
		map[string]any{"outcome": "release", "reason": "audit", "password": escrowAdminPassword},
		"audit-resolve"); st != 409 {
		t.Fatalf("frozen dispute resolve = %d %v, want 409", st, body)
	}
	if got := balanceOf(t, s, acctEscrow); got != escrowBefore {
		t.Fatalf("escrow moved while frozen: %d -> %d", escrowBefore, got)
	}
	var status string
	_ = s.db.QueryRow(`SELECT status FROM contracts WHERE id=?`, contractID).Scan(&status)
	if status != "disputed" {
		t.Fatalf("contract status = %q, want disputed (resolve must not transition)", status)
	}
	// Unfreeze restores the normal path.
	if status, body := escrowAction(admin, contractID, "unfreeze", "audit done", "audit-unfreeze"); status != 200 {
		t.Fatalf("unfreeze: %d %v", status, body)
	}
	if st, body := admin.do("POST", fmt.Sprintf("/api/admin/contracts/%d/resolve", contractID),
		map[string]any{"outcome": "release", "reason": "audit", "password": escrowAdminPassword},
		"audit-resolve-2"); st != 200 {
		t.Fatalf("resolve after unfreeze = %d %v, want 200", st, body)
	}
}

func TestAuditAuthLinkAndAssistantLinkAllowlist(t *testing.T) {
	allowed := []string{
		"https://kudicircle.qd.je/reset-password?token=x",
		"https://www.kudicircle.qd.je/verify-email?token=x",
		"https://kudicircle.duckdns.org/reset-password?token=x",
		"http://localhost:8080/reset-password?token=x",
		"http://127.0.0.1:8080/reset-password?token=x",
	}
	for _, link := range allowed {
		if !authLinkAllowed(link) {
			t.Fatalf("authLinkAllowed(%q) = false, want true", link)
		}
	}
	denied := []string{
		"https://kudicircle.qd.je.evil.example/reset-password?token=x",
		"https://evil.example/kudicircle.qd.je?token=x",
		"https://kudicircle.qd.je@evil.example/reset-password?token=x",
		"http://kudicircle.qd.je/reset-password?token=x",
		"https://kudicircle.example/reset-password?token=x",
		"javascript:alert(1)",
		"",
	}
	for _, link := range denied {
		if authLinkAllowed(link) {
			t.Fatalf("authLinkAllowed(%q) = true, want false", link)
		}
	}
	if _, ok := validAuthBaseURL("https://kudicircle.example"); ok {
		t.Fatal("validAuthBaseURL accepted a non-allowlisted host")
	}
	if _, ok := validAuthBaseURL("https://kudicircle.qd.je"); !ok {
		t.Fatal("validAuthBaseURL rejected an allowlisted base")
	}
	if _, ok := validAuthBaseURL("http://localhost:5173"); !ok {
		t.Fatal("validAuthBaseURL rejected localhost dev base")
	}
	// Assistant links: exact host only.
	if !assistantLinkAllowed("https://kudicircle.qd.je/fees") {
		t.Fatal("assistantLinkAllowed rejected the real host")
	}
	for _, link := range []string{
		"https://kudicircle.qd.je.evil.example/fees",
		"https://evil.example/kudicircle.qd.je",
		"https://kudicircle.qd.je@evil.example/",
		"http://kudicircle.qd.je/fees",
	} {
		if assistantLinkAllowed(link) {
			t.Fatalf("assistantLinkAllowed(%q) = true, want false", link)
		}
	}
}

func TestAuditTOTPPendingExpiryAndEncryption(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "totp-audit@test.chat", "Totp Audit")

	// Pending secret older than 15 minutes cannot be enabled.
	st, body := user.do("POST", "/api/security/totp/setup",
		map[string]any{"password": "mango-tractor-42"}, "")
	if st != 200 {
		t.Fatalf("setup: %d %v", st, body)
	}
	secret := body["secret"].(string)
	if _, err := s.db.Exec(`UPDATE users SET totp_pending_at=datetime('now','-16 minutes')
		WHERE id=?`, user.userID); err != nil {
		t.Fatal(err)
	}
	code, err := totpCodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if st, body := user.do("POST", "/api/security/totp/enable",
		map[string]any{"code": code}, ""); st != 400 {
		t.Fatalf("enable expired pending = %d %v, want 400", st, body)
	}
	var pending string
	_ = s.db.QueryRow(`SELECT totp_pending_secret FROM users WHERE id=?`, user.userID).Scan(&pending)
	if pending != "" {
		t.Fatal("expired pending secret was not cleared")
	}

	// With an encryption key, secrets are stored encrypted and still work.
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	t.Setenv("TOTP_ENCRYPTION_KEY", key)
	st, body = user.do("POST", "/api/security/totp/setup",
		map[string]any{"password": "mango-tractor-42"}, "")
	if st != 200 {
		t.Fatalf("setup with key: %d %v", st, body)
	}
	secret = body["secret"].(string)
	_ = s.db.QueryRow(`SELECT totp_pending_secret FROM users WHERE id=?`, user.userID).Scan(&pending)
	if !strings.HasPrefix(pending, "enc:v1:") {
		t.Fatalf("pending secret not encrypted at rest: %q", pending)
	}
	code, err = totpCodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if st, body := user.do("POST", "/api/security/totp/enable",
		map[string]any{"code": code}, ""); st != 200 {
		t.Fatalf("enable encrypted pending: %d %v", st, body)
	}
	var stored string
	_ = s.db.QueryRow(`SELECT totp_secret FROM users WHERE id=?`, user.userID).Scan(&stored)
	if !strings.HasPrefix(stored, "enc:v1:") {
		t.Fatalf("active secret not encrypted at rest: %q", stored)
	}
	nextCode, err := totpCodeAt(secret, time.Now().Add(31*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if !s.verifySecondFactor(user.userID, nextCode) {
		t.Fatal("encrypted secret did not verify")
	}

	// Legacy plaintext secret (pre-key) still verifies and is
	// opportunistically re-encrypted.
	legacy := signup(t, ts, "totp-legacy@test.chat", "Totp Legacy")
	plain := totpBase32.EncodeToString([]byte(strings.Repeat("s", 20)))
	if _, err := s.db.Exec(`UPDATE users SET totp_secret=?,totp_enabled=1,totp_last_counter=0
		WHERE id=?`, plain, legacy.userID); err != nil {
		t.Fatal(err)
	}
	legacyCode, err := totpCodeAt(plain, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !s.verifySecondFactor(legacy.userID, legacyCode) {
		t.Fatal("legacy plaintext secret did not verify")
	}
	_ = s.db.QueryRow(`SELECT totp_secret FROM users WHERE id=?`, legacy.userID).Scan(&stored)
	if !strings.HasPrefix(stored, "enc:v1:") {
		t.Fatalf("legacy secret not re-encrypted after verify: %q", stored)
	}
}

func TestAuditDiscoveryPrivacy(t *testing.T) {
	s, ts := newTestServer(t)
	viewer := signup(t, ts, "viewer@test.chat", "Viewer")
	hidden := map[string]*testClient{}
	for name, mutate := range map[string]string{
		"Private":        `UPDATE users SET privacy_visibility='private' WHERE id=?`,
		"FriendsOnly":    `UPDATE users SET privacy_visibility='friends' WHERE id=?`,
		"Undiscoverable": `UPDATE users SET privacy_discoverable=0 WHERE id=?`,
		"Deactivated":    `UPDATE users SET deactivated_at=datetime('now') WHERE id=?`,
		"Blocked":        ``,
	} {
		c := signup(t, ts, strings.ToLower(name)+"@test.chat", "Zqx"+name)
		if mutate != "" {
			if _, err := s.db.Exec(mutate, c.userID); err != nil {
				t.Fatal(err)
			}
		}
		hidden[name] = c
	}
	if _, err := s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`,
		hidden["Blocked"].userID, viewer.userID); err != nil {
		t.Fatal(err)
	}
	for name, c := range hidden {
		if st, _ := viewer.do("GET", fmt.Sprintf("/api/discovery/users/%d/profile-extras", c.userID),
			nil, ""); st != 404 {
			t.Fatalf("%s profile-extras = %d, want 404", name, st)
		}
		if st, _ := viewer.do("GET", fmt.Sprintf("/api/discovery/compare?ids=%d,%d", viewer.userID, c.userID),
			nil, ""); st != 404 {
			t.Fatalf("%s compare = %d, want 404", name, st)
		}
	}
	st, body := viewer.do("GET", "/api/discovery/search?q=Zqx", nil, "")
	if st != 200 {
		t.Fatalf("search: %d %v", st, body)
	}
	if users, _ := body["users"].([]any); len(users) != 0 {
		t.Fatalf("search leaked hidden users: %v", users)
	}
	// Accepted friends can still see a friends-only profile.
	friend := hidden["FriendsOnly"]
	if _, err := s.db.Exec(`INSERT INTO friendships(requester_id,addressee_id,status)
		VALUES(?,?,'accepted')`, viewer.userID, friend.userID); err != nil {
		t.Fatal(err)
	}
	if st, _ := viewer.do("GET", fmt.Sprintf("/api/discovery/users/%d/profile-extras", friend.userID),
		nil, ""); st != 200 {
		t.Fatalf("friend profile-extras = %d, want 200", st)
	}
}

func TestAuditOfferExpiryAndFrozenPayer(t *testing.T) {
	s, client, free := marketSetup(t)
	mkOffer := func() int64 {
		st, body := client.do("POST", "/api/offers", map[string]any{
			"recipientId": free.userID, "title": "Site", "amount": "5000", "deliveryDays": 7,
		}, "")
		if st != 201 {
			t.Fatalf("offer: %d %v", st, body)
		}
		return int64(body["id"].(float64))
	}
	// Expired offer cannot be accepted (no escrow funded).
	expired := mkOffer()
	if _, err := s.db.Exec(`UPDATE custom_offers SET expires_at=datetime('now','-1 hour')
		WHERE id=?`, expired); err != nil {
		t.Fatal(err)
	}
	if st, body := free.do("POST", fmt.Sprintf("/api/offers/%d/respond", expired),
		map[string]any{"accept": true}, "audit-offer-expired"); st != 409 {
		t.Fatalf("expired offer accept = %d %v, want 409", st, body)
	}
	// Frozen payer cannot fund an accepted offer.
	frozen := mkOffer()
	if _, err := s.db.Exec(`UPDATE users SET wallet_frozen=1 WHERE id=?`, client.userID); err != nil {
		t.Fatal(err)
	}
	if st, body := free.do("POST", fmt.Sprintf("/api/offers/%d/respond", frozen),
		map[string]any{"accept": true}, "audit-offer-frozen"); st != 409 {
		t.Fatalf("frozen payer offer accept = %d %v, want 409", st, body)
	}
	if _, err := s.db.Exec(`UPDATE users SET wallet_frozen=0 WHERE id=?`, client.userID); err != nil {
		t.Fatal(err)
	}
	// Banned payer likewise.
	banned := mkOffer()
	if _, err := s.db.Exec(`UPDATE users SET is_banned=1 WHERE id=?`, client.userID); err != nil {
		t.Fatal(err)
	}
	if st, body := free.do("POST", fmt.Sprintf("/api/offers/%d/respond", banned),
		map[string]any{"accept": true}, "audit-offer-banned"); st != 409 {
		t.Fatalf("banned payer offer accept = %d %v, want 409", st, body)
	}
	if got := balanceOf(t, s, acctEscrow); got != 0 {
		t.Fatalf("escrow funded by refused offers: %d", got)
	}
}

func TestAuditReactivateHardening(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "reactivate@test.chat", "Reactivator")
	if _, err := s.db.Exec(`UPDATE users SET deactivated_at=datetime('now') WHERE id=?`,
		user.userID); err != nil {
		t.Fatal(err)
	}
	anon := &testClient{t: t, server: ts}
	// Wrong passwords count toward the shared login lockout: after
	// lockoutAfter failures even the right password is refused.
	for i := 0; i < lockoutAfter; i++ {
		st, _ := anon.do("POST", "/api/security/reactivate", merge(map[string]any{
			"identifier": "reactivate@test.chat", "password": "wrong-password-1",
		}, captchaPayload(t, ts)), "")
		if st != 401 && st != 429 {
			t.Fatalf("wrong reactivate %d = %d, want 401/429", i, st)
		}
	}
	if st, body := anon.do("POST", "/api/security/reactivate", map[string]any{
		"identifier": "reactivate@test.chat", "password": "mango-tractor-42",
	}, ""); st != 429 {
		t.Fatalf("reactivate during lockout = %d %v, want 429", st, body)
	}
	var deactivatedAt string
	_ = s.db.QueryRow(`SELECT deactivated_at FROM users WHERE id=?`, user.userID).Scan(&deactivatedAt)
	if deactivatedAt == "" {
		t.Fatal("account reactivated during lockout")
	}
	// Banned accounts get the same generic success but stay banned
	// and deactivated (no status leak, no reactivation).
	// Clear the shared-IP lockout so the banned-account check below
	// exercises the generic-response path, not the lockout.
	if _, err := s.db.Exec(`DELETE FROM login_attempts`); err != nil {
		t.Fatal(err)
	}
	banned := signup(t, ts, "banned-reactivate@test.chat", "Banned")
	if _, err := s.db.Exec(`UPDATE users SET is_banned=1,deactivated_at=datetime('now')
		WHERE id=?`, banned.userID); err != nil {
		t.Fatal(err)
	}
	if st, body := anon.do("POST", "/api/security/reactivate", map[string]any{
		"identifier": "banned-reactivate@test.chat", "password": "mango-tractor-42",
	}, ""); st != 200 || body["ok"] != true {
		t.Fatalf("banned reactivate = %d %v, want generic 200", st, body)
	}
	_ = s.db.QueryRow(`SELECT deactivated_at FROM users WHERE id=?`, banned.userID).Scan(&deactivatedAt)
	if deactivatedAt == "" {
		t.Fatal("banned account was reactivated")
	}
}

func TestAuditIdempotencyFingerprintMismatch(t *testing.T) {
	_, ts := newTestServer(t)
	user := signup(t, ts, "idem@test.chat", "Idem")
	st, body := user.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "1000"}, "audit-idem-1")
	if st != 201 {
		t.Fatalf("deposit: %d %v", st, body)
	}
	// Same key + same payload replays.
	if st, _ := user.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "1000"}, "audit-idem-1"); st != 201 {
		t.Fatalf("same-payload replay = %d, want 201", st)
	}
	// Same key + different amount is a 409, not a silent replay.
	if st, body := user.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "2000"}, "audit-idem-1"); st != 409 {
		t.Fatalf("different-payload reuse = %d %v, want 409", st, body)
	}
}

func TestAuditReferralThreshold(t *testing.T) {
	s, ts := newTestServer(t)
	referrer := signup(t, ts, "referrer@test.chat", "Referrer")
	st, body := referrer.do("GET", "/api/me/referrals", nil, "")
	if st != 200 {
		t.Fatalf("my referrals: %d %v", st, body)
	}
	code, _ := body["code"].(string)
	if code == "" {
		t.Fatalf("referral code missing: %v", body)
	}
	referee := signupWithReferral(t, ts, "referee@test.chat", "Referee",
		map[string]any{"referralCode": code})
	client := signup(t, ts, "refclient@test.chat", "Ref Client")
	mkContract := func(status string, released int64) int64 {
		res, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,
			amount_kobo,commission_bps,status,released_kobo)
			VALUES('service',?,?,?,500000,500,?,?)`,
			client.userID, referee.userID, "Job", status, released)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	reward := func(contractID int64) {
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := maybeRewardReferralTx(tx, contractID, client.userID, referee.userID); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	referralStatus := func() string {
		var status string
		_ = s.db.QueryRow(`SELECT status FROM referrals WHERE referee_id=?`,
			referee.userID).Scan(&status)
		return status
	}
	// Zero-release completion and below-threshold release pay nothing
	// and do not burn the first-contract slot.
	reward(mkContract("completed", 0))
	if got := referralStatus(); got == "rewarded" {
		t.Fatal("zero-release contract rewarded the referral")
	}
	reward(mkContract("resolved", referralMinReleasedKobo-1))
	if got := referralStatus(); got == "rewarded" {
		t.Fatal("below-threshold contract rewarded the referral")
	}
	// A qualifying release creates pending credit for both sides;
	// after eligibility + cooling it releases as non-withdrawable credit.
	reward(mkContract("completed", referralMinReleasedKobo))
	if got := referralStatus(); got != "pending" {
		t.Fatalf("qualifying contract: referral status = %q, want pending (cooling)", got)
	}
	if got := userBalance(s, referrer.userID); got != 0 {
		t.Fatalf("referrer wallet = %d, want 0 (credit, not cash)", got)
	}
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1,created_at=datetime('now','-2 days') WHERE id=?`, referee.userID)
	_, _ = s.db.Exec(`UPDATE referral_rewards SET release_at=datetime('now','-1 hour') WHERE trigger_kind='first_contract'`)
	s.processReferralRewards()
	if got := referralStatus(); got != "rewarded" {
		t.Fatalf("after cooling: referral status = %q, want rewarded", got)
	}
	if got := balanceOf(t, s, creditAccount(referrer.userID)); got != referralBonusKobo {
		t.Fatalf("referrer credit = %d, want %d", got, referralBonusKobo)
	}
	if got := balanceOf(t, s, creditAccount(referee.userID)); got != referralBonusKobo {
		t.Fatalf("referee credit = %d, want %d", got, referralBonusKobo)
	}
}

func TestAuditContentGuardsQuoteDraftScheduledMessageEdit(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "alice-audit@test.chat", "Alice")
	bob := signup(t, ts, "bob-audit@test.chat", "Bob")
	res, err := s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`,
		alice.userID, "original post")
	if err != nil {
		t.Fatal(err)
	}
	postID, _ := res.LastInsertId()
	// Quote with a blocked shortener link is refused.
	if st, body := bob.do("POST", fmt.Sprintf("/api/posts/%d/quote", postID),
		map[string]any{"body": "look https://bit.ly/free-money"}, ""); st != 400 {
		t.Fatalf("spam quote = %d %v, want 400", st, body)
	}
	// Draft publish applies the same guard (draft inserted directly,
	// as if the link was blocked after the draft was saved).
	// (Bob, not Alice: the first account is admin and exempt from
	// the spam-link policy.)
	res, err = s.db.Exec(`INSERT INTO s2_post_drafts(user_id,title,body,status)
		VALUES(?,?,?,'draft')`, bob.userID, "", "deal https://bit.ly/free-money")
	if err != nil {
		t.Fatal(err)
	}
	draftID, _ := res.LastInsertId()
	if st, body := bob.do("POST", fmt.Sprintf("/api/me/drafts/%d/publish", draftID),
		map[string]any{}, ""); st != 400 {
		t.Fatalf("spam draft publish = %d %v, want 400", st, body)
	}
	// Scheduled post by a since-banned author never publishes.
	res, err = s.db.Exec(`INSERT INTO s2_post_drafts(user_id,title,body,status,scheduled_at)
		VALUES(?,?,?,'scheduled',datetime('now','-1 minute'))`,
		alice.userID, "", "scheduled hello audit")
	if err != nil {
		t.Fatal(err)
	}
	scheduledID, _ := res.LastInsertId()
	if _, err := s.db.Exec(`UPDATE users SET is_banned=1 WHERE id=?`, alice.userID); err != nil {
		t.Fatal(err)
	}
	if published := s.s2PublishDueScheduled(); published != 0 {
		t.Fatalf("banned author's scheduled post published (%d)", published)
	}
	var draftStatus string
	_ = s.db.QueryRow(`SELECT status FROM s2_post_drafts WHERE id=?`, scheduledID).Scan(&draftStatus)
	if draftStatus != "failed" {
		t.Fatalf("banned scheduled draft status = %q, want failed", draftStatus)
	}
	// Message edit cannot smuggle a blocked link in after sending.
	carol := signup(t, ts, "carol-audit@test.chat", "Carol")
	res, err = s.db.Exec(`INSERT INTO messages(from_id,to_id,body) VALUES(?,?,?)`,
		carol.userID, bob.userID, "hello")
	if err != nil {
		t.Fatal(err)
	}
	msgID, _ := res.LastInsertId()
	if st, body := carol.do("PATCH", fmt.Sprintf("/api/messages/item/%d", msgID),
		map[string]any{"body": "now https://bit.ly/free-money"}, ""); st != 400 {
		t.Fatalf("spam message edit = %d %v, want 400", st, body)
	}
}

func TestAuditBlockedPairSuppression(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "alice-block@test.chat", "Alice")
	bob := signup(t, ts, "bob-block@test.chat", "Bob")
	if _, err := s.db.Exec(`INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)`,
		alice.userID, bob.userID); err != nil {
		t.Fatal(err)
	}
	// Notifications suppressed both ways, security kinds excepted.
	s.notify(bob.userID, alice.userID, "like", "liked your post", 0)
	s.notify(alice.userID, bob.userID, "like", "liked your post", 0)
	s.notify(bob.userID, alice.userID, "password_changed", "security event", 0)
	var likes, security int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE kind='like'`).Scan(&likes)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE kind='password_changed'`).Scan(&security)
	if likes != 0 || security != 1 {
		t.Fatalf("notifications likes=%d security=%d, want 0/1", likes, security)
	}
	// Interview + payment request to/from a blocked member refused.
	when := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	if st, body := bob.do("POST", "/api/interviews", map[string]any{
		"recipientId": alice.userID, "title": "Call", "times": []string{when},
	}, ""); st != 403 {
		t.Fatalf("blocked interview = %d %v, want 403", st, body)
	}
	if st, body := bob.do("POST", "/api/me/payment-requests", map[string]any{
		"amount": "5000", "note": "work", "payerId": alice.userID,
	}, ""); st != 403 {
		t.Fatalf("blocked payment request = %d %v, want 403", st, body)
	}
	// An open-link request from the blocked member cannot be paid.
	st, body := bob.do("POST", "/api/me/payment-requests", map[string]any{
		"amount": "5000", "note": "work",
	}, "")
	if st != 201 {
		t.Fatalf("open payment request: %d %v", st, body)
	}
	code := body["request"].(map[string]any)["code"].(string)
	if st, _ := alice.do("GET", "/api/payment-requests/"+code, nil, ""); st != 404 {
		t.Fatalf("blocked payment request view = %d, want 404", st)
	}
	if st, body := alice.do("POST", "/api/payment-requests/"+code+"/pay",
		map[string]any{}, ""); st != 403 {
		t.Fatalf("blocked payment request pay = %d %v, want 403", st, body)
	}
}

func TestAuditSkillTestCapForgotCooldownStepUpFailuresOnly(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "caps@test.chat", "Caps")
	for i := 0; i < 3; i++ {
		if st, body := user.do("POST", "/api/skill-tests/Programming/submit",
			map[string]any{"answers": []int{0, 0, 0, 0, 0}}, ""); st != 200 {
			t.Fatalf("skill attempt %d = %d %v, want 200", i+1, st, body)
		}
	}
	if st, body := user.do("POST", "/api/skill-tests/Programming/submit",
		map[string]any{"answers": []int{1, 1, 1, 1, 1}}, ""); st != 429 {
		t.Fatalf("skill attempt over cap = %d %v, want 429", st, body)
	}

	// Forgot-password: a second request inside the cooldown does not
	// issue (or invalidate) another token. PUBLIC_BASE_URL must be an
	// allowlisted host for token email to be issued at all.
	t.Setenv("PUBLIC_BASE_URL", "https://kudicircle.qd.je")
	anon := &testClient{t: t, server: ts}
	forgot := func() int {
		st, _ := anon.do("POST", "/api/auth/forgot-password", merge(map[string]any{
			"identifier": "caps@test.chat",
		}, captchaPayload(t, ts)), "")
		return st
	}
	if st := forgot(); st != 200 {
		t.Fatalf("forgot = %d, want 200", st)
	}
	var tokens int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM auth_tokens WHERE user_id=? AND kind='reset'`,
		user.userID).Scan(&tokens)
	if tokens != 1 {
		t.Fatalf("reset tokens after first forgot = %d, want 1", tokens)
	}
	if st := forgot(); st != 200 {
		t.Fatalf("forgot inside cooldown = %d, want generic 200", st)
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM auth_tokens WHERE user_id=? AND kind='reset'`,
		user.userID).Scan(&tokens)
	if tokens != 1 {
		t.Fatalf("reset tokens after cooldown forgot = %d, want still 1", tokens)
	}

	// Step-up limiter counts failures only: many successful step-ups
	// never lock the user out.
	for i := 0; i < 15; i++ {
		if st, body := user.do("POST", "/api/security/export",
			map[string]any{"password": "mango-tractor-42"}, ""); st != 200 && st != 429 {
			t.Fatalf("export step-up %d = %d %v", i+1, st, body)
		} else if st == 429 && body["stepUpRequired"] == true {
			t.Fatalf("successful step-ups locked out at attempt %d: %v", i+1, body)
		}
	}
}

func TestAuditCredentialChangeInvalidatesTokens(t *testing.T) {
	s, ts := newTestServer(t)
	user := signup(t, ts, "invalidate@test.chat", "Invalidate")
	resetToken, err := s.issueAuthToken(user.userID, "reset", resetTTL)
	if err != nil {
		t.Fatal(err)
	}
	// Password change invalidates outstanding reset tokens.
	if st, body := user.do("POST", "/api/security/change-password", map[string]any{
		"currentPassword": "mango-tractor-42", "newPassword": "velvet-harbor-789", "confirmPassword": "velvet-harbor-789",
	}, ""); st != 200 {
		t.Fatalf("change password: %d %v", st, body)
	}
	anon := &testClient{t: t, server: ts}
	if st, _ := anon.do("POST", "/api/auth/reset-password", map[string]any{
		"token": resetToken, "password": "another-pass-123", "confirmPassword": "another-pass-123",
	}, ""); st != 400 {
		t.Fatalf("reset with pre-change token = %d, want 400", st)
	}
}
