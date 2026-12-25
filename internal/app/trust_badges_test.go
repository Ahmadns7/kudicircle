package app

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func tbUser(t *testing.T, s *Server, username string) int64 {
	t.Helper()
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,is_test,is_banned)
		VALUES(?,?, 'x', ?, 0, 0)`, username+"@gmail.com", username, username)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func tbContract(t *testing.T, s *Server, clientID, freelancerID int64, status string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status,released_kobo)
		VALUES('job',?,?,'work',100000,1000,?,90000)`, clientID, freelancerID, status); err != nil {
		t.Fatal(err)
	}
}

func tbTrustSignals(t *testing.T, s *Server, viewerID, targetID int64) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/users/"+strconv.FormatInt(targetID, 10)+"/trust-signals", nil)
	req.SetPathValue("id", strconv.FormatInt(targetID, 10))
	rec := httptest.NewRecorder()
	s.userTrustSignals(rec, req, &User{ID: viewerID})
	raw := rec.Body.String()
	body := map[string]any{}
	_ = json.Unmarshal([]byte(raw), &body)
	return rec.Code, body, raw
}

func TestTrustSignalsBooleanNoPII(t *testing.T) {
	t.Setenv("BANK_ENCRYPTION_KEY", "trust-test-key")
	s, _ := newTestServer(t)
	if err := s.migrateFraudFlags(); err != nil {
		t.Fatal(err)
	}
	target := tbUser(t, s, "tbtarget")
	client := tbUser(t, s, "tbclient")
	viewer := tbUser(t, s, "tbviewer")
	// Verified bank with distinctive PII that must never appear.
	nameEnc, _ := encryptBankField("SECRET ACCOUNT NAME")
	numEnc, _ := encryptBankField("0123456789")
	if _, err := s.db.Exec(`INSERT INTO bank_accounts(user_id,bank_code,bank_name,account_name_enc,account_number_enc,account_last4,verified)
		VALUES(?,'058','SecretBankName',?,?,'6789',1)`, target, nameEnc, numEnc); err != nil {
		t.Fatal(err)
	}
	tbContract(t, s, client, target, "completed")
	tbContract(t, s, client, target, "completed")
	tbContract(t, s, client, target, "resolved")
	tbContract(t, s, client, target, "in_progress")

	code, body, raw := tbTrustSignals(t, s, viewer, target)
	if code != 200 {
		t.Fatalf("code=%d body=%s", code, raw)
	}
	if body["bankNameVerified"] != true {
		t.Fatalf("bankNameVerified=%v want true", body["bankNameVerified"])
	}
	if body["completedEscrows"] != float64(2) {
		t.Fatalf("completedEscrows=%v want 2 (strict completed only)", body["completedEscrows"])
	}
	if body["completedContracts"] != float64(3) {
		t.Fatalf("completedContracts=%v want 3 (completed+resolved)", body["completedContracts"])
	}
	if v, present := body["phoneVerified"]; !present || v != nil {
		t.Fatalf("phoneVerified=%v present=%v want explicit null", v, present)
	}
	if body["phoneNote"] != "not collected" {
		t.Fatalf("phoneNote=%v", body["phoneNote"])
	}
	// No PII anywhere in the payload.
	for _, leak := range []string{"SecretBankName", "SECRET ACCOUNT NAME", "0123456789", "6789", "058", "bankName\"", "last4", "accountName", "accountNumber"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("trust-signals leaks %q: %s", leak, raw)
		}
	}
	// Response signal gated below 3 responses: honest empty label.
	resp := body["response"].(map[string]any)
	if resp["label"] != "" || resp["responses"] != float64(0) || resp["medianMinutes"] != float64(0) {
		t.Fatalf("response below gate=%v", resp)
	}

	// Unverified bank account -> false. No bank account -> false.
	unverified := tbUser(t, s, "tbunverified")
	if _, err := s.db.Exec(`INSERT INTO bank_accounts(user_id,bank_code,bank_name,account_name_enc,account_number_enc,account_last4,verified)
		VALUES(?,'058','Bank',?,?,'6789',0)`, unverified, nameEnc, numEnc); err != nil {
		t.Fatal(err)
	}
	if _, body, _ := tbTrustSignals(t, s, viewer, unverified); body["bankNameVerified"] != false {
		t.Fatalf("unverified bankNameVerified=%v want false", body["bankNameVerified"])
	}
	if _, body, _ := tbTrustSignals(t, s, viewer, client); body["bankNameVerified"] != false {
		t.Fatalf("no-bank bankNameVerified=%v want false", body["bankNameVerified"])
	}
	// Unknown user -> 404.
	if code, _, _ := tbTrustSignals(t, s, viewer, 42424242); code != 404 {
		t.Fatalf("unknown user code=%d want 404", code)
	}
}

func TestTrustSignalsResponseGate(t *testing.T) {
	s, _ := newTestServer(t)
	target := tbUser(t, s, "tbresponder")
	other := tbUser(t, s, "tbasker")
	viewer := tbUser(t, s, "tbwatcher")
	// Three incoming->reply cycles, 30 minutes each.
	for i, day := range []string{"-3 days", "-2 days", "-1 days"} {
		_ = i
		if _, err := s.db.Exec(`INSERT INTO messages(from_id,to_id,body,created_at)
			VALUES(?,?,'hi',datetime('now',?))`, other, target, day); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO messages(from_id,to_id,body,created_at)
			VALUES(?,?,'hello',datetime('now',?,'+30 minutes'))`, target, other, day); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			// After 1 response the label must still be empty.
			_, body, _ := tbTrustSignals(t, s, viewer, target)
			resp := body["response"].(map[string]any)
			if resp["responses"] != float64(1) || resp["label"] != "" {
				t.Fatalf("after 1 response: %v", resp)
			}
		}
	}
	_, body, raw := tbTrustSignals(t, s, viewer, target)
	resp := body["response"].(map[string]any)
	if resp["responses"] != float64(3) || resp["label"] == "" || resp["medianMinutes"] != float64(30) {
		t.Fatalf("after 3 responses: %v (%s)", resp, raw)
	}
}

func TestTrustBadgesAutoAward(t *testing.T) {
	t.Setenv("BANK_ENCRYPTION_KEY", "trust-test-key")
	s, _ := newTestServer(t)
	if err := s.migrateFraudFlags(); err != nil {
		t.Fatal(err)
	}
	target := tbUser(t, s, "tbbadged")
	client := tbUser(t, s, "tbbadgeclient")
	// Catalog carries both new auto badges.
	for _, key := range []string{"bank_verified", "first_escrow"} {
		def, ok := badgeDefByKey(key)
		if !ok || def.Manual {
			t.Fatalf("badge %s missing or manual: %+v ok=%v", key, def, ok)
		}
	}
	earned := func() map[string]bool {
		out := map[string]bool{}
		for _, b := range s.badgesForUser(target) {
			out[b.Key] = true
		}
		return out
	}
	if earned()["bank_verified"] || earned()["first_escrow"] {
		t.Fatal("badges earned before any qualifying activity")
	}
	// Resolved-only contract: first_job yes, first_escrow no (strict).
	tbContract(t, s, client, target, "resolved")
	if !earned()["first_job"] {
		t.Fatal("first_job not earned after resolved contract")
	}
	if earned()["first_escrow"] {
		t.Fatal("first_escrow earned from resolved-only contract")
	}
	// Completed escrow + verified bank: both earned.
	tbContract(t, s, client, target, "completed")
	nameEnc, _ := encryptBankField("NAME")
	numEnc, _ := encryptBankField("0123456789")
	if _, err := s.db.Exec(`INSERT INTO bank_accounts(user_id,bank_code,bank_name,account_name_enc,account_number_enc,account_last4,verified)
		VALUES(?,'058','Bank',?,?,'6789',1)`, target, nameEnc, numEnc); err != nil {
		t.Fatal(err)
	}
	got := earned()
	if !got["first_escrow"] || !got["bank_verified"] {
		t.Fatalf("badges after qualifying activity: %v", got)
	}
	// Unverifying the bank removes the auto badge (computed on read).
	if _, err := s.db.Exec(`UPDATE bank_accounts SET verified=0 WHERE user_id=?`, target); err != nil {
		t.Fatal(err)
	}
	if earned()["bank_verified"] {
		t.Fatal("bank_verified still earned after unverifying")
	}
	// autoBadge unit checks.
	if ok, _ := autoBadge("bank_verified", badgeStats{bankVerified: true}); !ok {
		t.Fatal("autoBadge bank_verified")
	}
	if ok, _ := autoBadge("first_escrow", badgeStats{completedEscrows: 0, completed: 5}); ok {
		t.Fatal("autoBadge first_escrow must use strict count")
	}
}
