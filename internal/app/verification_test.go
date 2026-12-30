package app

import (
	"strconv"
	"strings"
	"testing"
)

func TestVerificationDisabledByDefaultCollectsNothing(t *testing.T) {
	t.Setenv("IDENTITY_PROVIDER", "")
	t.Setenv("IDENTITY_ENV", "")
	t.Setenv("IDENTITY_MOCK_ENABLED", "")
	s, ts := newTestServer(t)
	_ = signup(t, ts, "v-admin@example.com", "V Admin")
	u := signup(t, ts, "v-user@example.com", "V User")

	status, body := u.do("GET", "/api/me/verification", nil, "")
	if status != 200 || body["providerConfigured"] != false || body["providerMode"] != "disabled" {
		t.Fatalf("status=%d body=%v", status, body)
	}
	for path, payload := range map[string]map[string]any{
		"/api/me/verification/nin":         {"nin": "12345678901", "consent": true},
		"/api/me/verification/phone/start": {"phone": "08031234567", "consent": true},
		"/api/me/verification/business":    {"businessName": "Acme", "regNumber": "RC123456", "consent": true},
	} {
		if status, _ := u.do("POST", path, payload, ""); status != 503 {
			t.Fatalf("%s status=%d, want 503", path, status)
		}
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM verification_checks`).Scan(&n)
	if n != 0 {
		t.Fatalf("disabled provider stored %d checks", n)
	}
}

func TestVerificationMockSandboxHashOnlyAndDuplicateReview(t *testing.T) {
	t.Setenv("IDENTITY_PROVIDER", "mock")
	t.Setenv("IDENTITY_ENV", "sandbox")
	t.Setenv("IDENTITY_MOCK_ENABLED", "true")
	t.Setenv("IDENTITY_HASH_KEY", "test-hash-key")
	s, ts := newTestServer(t)
	admin := signup(t, ts, "vm-admin@example.com", "VM Admin")
	u1 := signup(t, ts, "vm-one@example.com", "VM One")
	u2 := signup(t, ts, "vm-two@example.com", "VM Two")

	// Consent required.
	if status, _ := u1.do("POST", "/api/me/verification/nin",
		map[string]any{"nin": "12345678901"}, ""); status != 400 {
		t.Fatalf("no-consent status=%d", status)
	}
	status, body := u1.do("POST", "/api/me/verification/nin",
		map[string]any{"nin": "12345678901", "consent": true}, "")
	if status != 200 {
		t.Fatalf("nin status=%d body=%v", status, body)
	}
	check := body["check"].(map[string]any)
	if check["status"] != "verified" || check["last4"] != "8901" {
		t.Fatalf("check=%v", check)
	}
	// Raw NIN nowhere in the row; hash present.
	var hash, ref, reason string
	_ = s.db.QueryRow(`SELECT subject_hash,provider_ref,reason FROM verification_checks WHERE user_id=?`, u1.userID).
		Scan(&hash, &ref, &reason)
	if len(hash) != 64 || strings.Contains(hash+ref+reason, "12345678901") {
		t.Fatalf("hash=%q ref=%q reason=%q", hash, ref, reason)
	}
	var ninVerified int
	_ = s.db.QueryRow(`SELECT nin_verified FROM users WHERE id=?`, u1.userID).Scan(&ninVerified)
	if ninVerified != 1 {
		t.Fatal("nin_verified not set")
	}

	// Same NIN, second account -> review flag-only, account untouched.
	status, body = u2.do("POST", "/api/me/verification/nin",
		map[string]any{"nin": "12345678901", "consent": true}, "")
	if status != 200 || body["check"].(map[string]any)["status"] != "review" {
		t.Fatalf("dup status=%d body=%v", status, body)
	}
	var banned int
	_ = s.db.QueryRow(`SELECT is_banned FROM users WHERE id=?`, u2.userID).Scan(&banned)
	if banned != 0 {
		t.Fatal("duplicate auto-banned the account")
	}

	// Admin queue + approve.
	status, body = admin.do("GET", "/api/admin/verifications?status=review", nil, "")
	if status != 200 || len(body["verifications"].([]any)) != 1 {
		t.Fatalf("admin queue status=%d body=%v", status, body)
	}
	row := body["verifications"].([]any)[0].(map[string]any)
	if _, leaked := row["subjectHash"]; leaked {
		t.Fatal("admin view leaked subject hash")
	}
	id := int64(row["id"].(float64))
	// Normal user cannot review.
	if status, _ := u1.do("POST", "/api/admin/verifications/1/review",
		map[string]any{"decision": "approve"}, ""); status == 200 {
		t.Fatal("normal user reviewed verification")
	}
	status, body = admin.do("POST", "/api/admin/verifications/"+strconv.FormatInt(id, 10)+"/review",
		map[string]any{"decision": "approve", "note": "same person confirmed"}, "")
	if status != 200 || body["check"].(map[string]any)["status"] != "verified" {
		t.Fatalf("review status=%d body=%v", status, body)
	}
}

func TestVerificationPhoneAndBusinessMock(t *testing.T) {
	t.Setenv("IDENTITY_PROVIDER", "mock")
	t.Setenv("IDENTITY_ENV", "sandbox")
	t.Setenv("IDENTITY_MOCK_ENABLED", "true")
	t.Setenv("IDENTITY_HASH_KEY", "test-hash-key")
	s, ts := newTestServer(t)
	_ = signup(t, ts, "vp-admin@example.com", "VP Admin")
	u := signup(t, ts, "vp-user@example.com", "VP User")

	status, body := u.do("POST", "/api/me/verification/phone/start",
		map[string]any{"phone": "0803 123 4567", "consent": true}, "")
	if status != 200 || body["devCode"] != "123456" || body["last4"] != "4567" {
		t.Fatalf("phone start status=%d body=%v", status, body)
	}
	checkID := int64(body["checkId"].(float64))
	if status, _ := u.do("POST", "/api/me/verification/phone/confirm",
		map[string]any{"checkId": checkID, "code": "000000"}, ""); status != 400 {
		t.Fatalf("wrong code status=%d", status)
	}
	status, body = u.do("POST", "/api/me/verification/phone/confirm",
		map[string]any{"checkId": checkID, "code": "123456"}, "")
	if status != 200 || body["check"].(map[string]any)["status"] != "verified" {
		t.Fatalf("phone confirm status=%d body=%v", status, body)
	}
	var phoneVerified int
	_ = s.db.QueryRow(`SELECT phone_verified FROM users WHERE id=?`, u.userID).Scan(&phoneVerified)
	if phoneVerified != 1 {
		t.Fatal("phone_verified not set")
	}

	status, body = u.do("POST", "/api/me/verification/business",
		map[string]any{"businessName": "Acme Ventures", "regNumber": "RC1234567",
			"tin": "12345678-0001", "address": "Kano", "consent": true}, "")
	if status != 200 || body["check"].(map[string]any)["status"] != "verified" {
		t.Fatalf("business status=%d body=%v", status, body)
	}
	// Tier reflects business.
	status, body = u.do("GET", "/api/me/verification", nil, "")
	if status != 200 || body["tier"].(float64) != 3 {
		t.Fatalf("tier body=%v", body)
	}
}
