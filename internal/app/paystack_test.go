package app

import (
	"crypto/hmac"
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
