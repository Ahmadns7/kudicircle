package app

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B SHA1 test vectors (secret ASCII
// "12345678901234567890"), truncated to the 6 digits every
// authenticator app displays. Passing these proves Google/Microsoft
// Authenticator, Authy, 1Password, Bitwarden etc. generate the same
// codes KudiCircle verifies.
func TestTOTPRFC6238Vectors(t *testing.T) {
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" // base32 of the RFC secret
	vectors := []struct {
		unix int64
		code string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	}
	for _, v := range vectors {
		got, err := totpCodeAt(secret, time.Unix(v.unix, 0))
		if err != nil || got != v.code {
			t.Fatalf("t=%d: got %q err %v, want %q", v.unix, got, err, v.code)
		}
		// Lower-case, space/hyphen-grouped secret (manual entry) and a
		// space-grouped code ("123 456") must verify identically.
		grouped := "gezd gnbv-gy3t qojq gezd gnbv gy3t qojq"
		spaced := v.code[:3] + " " + v.code[3:]
		if _, ok := verifyTOTPCode(grouped, spaced, time.Unix(v.unix, 0)); !ok {
			t.Fatalf("t=%d: grouped secret/spaced code rejected", v.unix)
		}
	}
}

func TestOTPAuthURLStandard(t *testing.T) {
	raw := otpauthURL("lee.test+1", "JBSWY3DPEHPK3PXP")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "otpauth" || u.Host != "totp" {
		t.Fatalf("scheme/host = %s/%s", u.Scheme, u.Host)
	}
	if u.Path != "/KudiCircle:lee.test+1" {
		t.Fatalf("label path = %q", u.Path)
	}
	q := u.Query()
	for k, want := range map[string]string{
		"secret": "JBSWY3DPEHPK3PXP", "issuer": "KudiCircle",
		"algorithm": "SHA1", "digits": "6", "period": "30",
	} {
		if q.Get(k) != want {
			t.Fatalf("%s = %q, want %q (url %s)", k, q.Get(k), want, raw)
		}
	}
}

func TestTOTPSetupReturnsQRAndBlocksSocialOnly(t *testing.T) {
	s, mainTS, secTS := newSecurity2TestServer(t)
	user := secSignup(t, mainTS, secTS, "qr@test.chat", "QR User")

	status, body := user.do("POST", "/api/security/totp/setup",
		map[string]any{"password": "mango-tractor-42"}, "")
	if status != 200 {
		t.Fatalf("setup = %d %v", status, body)
	}
	qr, _ := body["qrSvg"].(string)
	if !strings.HasPrefix(qr, "<svg") || !strings.Contains(qr, "two-factor") {
		t.Fatalf("qrSvg missing/not labelled: %.80q", qr)
	}
	if body["algorithm"] != "SHA1" || body["digits"] != float64(6) || body["period"] != float64(30) {
		t.Fatalf("profile fields = %v", body)
	}
	secret, _ := body["secret"].(string)
	if len(secret) != 32 { // 20 random bytes, base32, no padding
		t.Fatalf("secret length = %d, want 32", len(secret))
	}

	// Social-only account (no password): clear guidance, not a
	// confusing "current password is incorrect".
	social := secSignup(t, mainTS, secTS, "social@test.chat", "Social User")
	if _, err := s.db.Exec(`UPDATE users SET has_password=0 WHERE id=?`, social.userID); err != nil {
		t.Fatal(err)
	}
	status, body = social.do("POST", "/api/security/totp/setup",
		map[string]any{"password": ""}, "")
	if status != 409 || !strings.Contains(body["error"].(string), "set up a password first") {
		t.Fatalf("social-only setup = %d %v, want 409 guidance", status, body)
	}
}
