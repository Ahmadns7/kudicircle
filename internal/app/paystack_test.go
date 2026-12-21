package app

import (
	"crypto/hmac"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"crypto/sha512"
	"encoding/hex"
	"testing"
)

func TestPaystackSignature(t *testing.T) {
	raw := []byte(`{"event":"charge.success","data":{"reference":"kc_esc_1_abc"}}`)
	mac := hmac.New(sha512.New, []byte("sk_live_example"))
	mac.Write(raw)
	sig := hex.EncodeToString(mac.Sum(nil))
	if !validPaystackSignature(raw, sig, "sk_live_example") {
		t.Fatal("valid signature rejected")
	}
	if validPaystackSignature(raw, sig, "wrong") {
		t.Fatal("wrong secret accepted")
	}
	if validPaystackSignature(raw, "", "sk_live_example") {
		t.Fatal("empty signature accepted")
	}
	if validPaystackSignature([]byte("{}"), sig, "sk_live_example") {
		t.Fatal("tampered body accepted")
	}
}

func TestPaystackEnabledFlag(t *testing.T) {
	t.Setenv("PAYSTACK_ENABLED", "")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_x")
	if paystackEnabled() {
		t.Fatal("enabled without flag")
	}
	t.Setenv("PAYSTACK_ENABLED", "true")
	t.Setenv("PAYSTACK_SECRET_KEY", "")
	if paystackEnabled() {
		t.Fatal("enabled without secret")
	}
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_x")
	if !paystackEnabled() {
		t.Fatal("not enabled with flag+secret")
	}
}

func TestPaystackReferenceUnique(t *testing.T) {
	a, b := newPaystackReference(7), newPaystackReference(7)
	if a == b || len(a) < 12 {
		t.Fatalf("references not unique: %q %q", a, b)
	}
}


func TestPaystackWalletDepositCreditsOnce(t *testing.T) {
	_, ts := newTestServer(t)
	t.Setenv("PAYSTACK_ENABLED", "true")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_test")
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/transaction/initialize" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "data": map[string]any{"authorization_url": "https://checkout.paystack.com/x"}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "data": map[string]any{"status": "success", "amount": 1000000, "currency": "NGN", "channel": "card"}})
	}))
	defer mock.Close()
	old := paystackBaseURL
	paystackBaseURL = mock.URL
	defer func() { paystackBaseURL = old }()
	user := signup(t, ts, "dep@paystack.chat", "Depositor")
	status, body := user.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-ps-1")
	if status != 201 || body["authorizationUrl"] == nil || body["reference"] == nil {
		t.Fatalf("deposit init: %d %v", status, body)
	}
	ref := body["reference"].(string)
	// Not credited before verify/webhook.
	_, wallet := user.do("GET", "/api/wallet", nil, "")
	if wallet["availableKobo"].(float64) != 0 {
		t.Fatalf("credited before payment: %v", wallet)
	}
	for i := 0; i < 2; i++ {
		status, body = user.do("GET", "/api/payments/verify/"+ref, nil, "")
		if status != 200 || body["status"] != "credited" {
			t.Fatalf("verify %d: %d %v", i, status, body)
		}
	}
	_, wallet = user.do("GET", "/api/wallet", nil, "")
	if wallet["availableKobo"].(float64) != 990000 { // ₦10,000 - 1% fee
		t.Fatalf("balance after deposit: %v", wallet["availableKobo"])
	}
}
