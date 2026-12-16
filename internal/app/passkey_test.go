package app

// Virtual-authenticator tests for passkeys: a real ES256 key pair
// builds genuine attestation/assertion payloads, so registration,
// discoverable login, step-up, and the anti-phishing / challenge /
// user-verification checks are exercised end to end.

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"testing"
)

// --- tiny CBOR encoder (test only) ---

func cborHead(major byte, n uint64) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n < 256:
		return []byte{major<<5 | 24, byte(n)}
	case n < 65536:
		return []byte{major<<5 | 25, byte(n >> 8), byte(n)}
	default:
		b := make([]byte, 9)
		b[0] = major<<5 | 27
		binary.BigEndian.PutUint64(b[1:], n)
		return b
	}
}

func cborUint(n uint64) []byte { return cborHead(0, n) }
func cborNeg(n int64) []byte   { return cborHead(1, uint64(-1-n)) }
func cborIntTest(n int64) []byte {
	if n >= 0 {
		return cborUint(uint64(n))
	}
	return cborNeg(n)
}
func cborBytesTest(b []byte) []byte { return append(cborHead(2, uint64(len(b))), b...) }
func cborTextTest(s string) []byte  { return append(cborHead(3, uint64(len(s))), s...) }

type virtualAuthenticator struct {
	key      *ecdsa.PrivateKey
	credID   []byte
	rpID     string
	origin   string
	signCnt  uint32
	userHndl []byte
}

func newVirtualAuthenticator(t *testing.T, rpID, origin string) *virtualAuthenticator {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	credID := make([]byte, 32)
	if _, err := rand.Read(credID); err != nil {
		t.Fatal(err)
	}
	return &virtualAuthenticator{key: key, credID: credID, rpID: rpID, origin: origin}
}

func (v *virtualAuthenticator) coseKey() []byte {
	x := v.key.PublicKey.X.Bytes()
	y := v.key.PublicKey.Y.Bytes()
	x32 := append(make([]byte, 32-len(x)), x...)
	y32 := append(make([]byte, 32-len(y)), y...)
	out := cborHead(5, 5)
	out = append(out, cborIntTest(1)...)
	out = append(out, cborIntTest(2)...) // EC2
	out = append(out, cborIntTest(3)...)
	out = append(out, cborIntTest(-7)...) // ES256
	out = append(out, cborIntTest(-1)...)
	out = append(out, cborIntTest(1)...) // P-256
	out = append(out, cborIntTest(-2)...)
	out = append(out, cborBytesTest(x32)...)
	out = append(out, cborIntTest(-3)...)
	out = append(out, cborBytesTest(y32)...)
	return out
}

func (v *virtualAuthenticator) clientData(typ, challenge string) []byte {
	raw, _ := json.Marshal(map[string]any{
		"type": typ, "challenge": challenge, "origin": v.origin, "crossOrigin": false,
	})
	return raw
}

// create builds a webauthn.create payload (attestation "none").
// flags override lets tests drop user verification.
func (v *virtualAuthenticator) create(challenge string, flags byte) map[string]any {
	rpHash := sha256.Sum256([]byte(v.rpID))
	authData := append([]byte(nil), rpHash[:]...)
	authData = append(authData, flags)
	var cnt [4]byte
	binary.BigEndian.PutUint32(cnt[:], v.signCnt)
	authData = append(authData, cnt[:]...)
	authData = append(authData, make([]byte, 16)...) // AAGUID
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(len(v.credID)))
	authData = append(authData, l[:]...)
	authData = append(authData, v.credID...)
	authData = append(authData, v.coseKey()...)

	att := cborHead(5, 3)
	att = append(att, cborTextTest("fmt")...)
	att = append(att, cborTextTest("none")...)
	att = append(att, cborTextTest("attStmt")...)
	att = append(att, cborHead(5, 0)...)
	att = append(att, cborTextTest("authData")...)
	att = append(att, cborBytesTest(authData)...)

	return map[string]any{
		"id": b64url(v.credID), "rawId": b64url(v.credID), "type": "public-key",
		"authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":    b64url(v.clientData("webauthn.create", challenge)),
			"attestationObject": b64url(att),
			"transports":        []string{"internal", "hybrid"},
		},
	}
}

// get builds a webauthn.get assertion signed by the credential key.
func (v *virtualAuthenticator) get(challenge string, flags byte) map[string]any {
	v.signCnt++
	rpHash := sha256.Sum256([]byte(v.rpID))
	authData := append([]byte(nil), rpHash[:]...)
	authData = append(authData, flags)
	var cnt [4]byte
	binary.BigEndian.PutUint32(cnt[:], v.signCnt)
	authData = append(authData, cnt[:]...)

	clientData := v.clientData("webauthn.get", challenge)
	clientHash := sha256.Sum256(clientData)
	msg := append(append([]byte(nil), authData...), clientHash[:]...)
	digest := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, v.key, digest[:])
	if err != nil {
		panic(err)
	}
	sig, _ := asn1.Marshal(struct{ R, S *big.Int }{r, s})
	resp := map[string]any{
		"clientDataJSON":    b64url(clientData),
		"authenticatorData": b64url(authData),
		"signature":         b64url(sig),
	}
	if len(v.userHndl) > 0 {
		resp["userHandle"] = b64url(v.userHndl)
	}
	return map[string]any{
		"id": b64url(v.credID), "rawId": b64url(v.credID), "type": "public-key",
		"authenticatorAttachment": "platform",
		"response":                resp,
	}
}

const (
	flagUP = 0x01
	flagUV = 0x04
	flagBE = 0x08
	flagBS = 0x10
	flagAT = 0x40
)

func passkeyChallengeOf(t *testing.T, body map[string]any) string {
	t.Helper()
	pk, _ := body["publicKey"].(map[string]any)
	ch, _ := pk["challenge"].(string)
	if ch == "" {
		t.Fatalf("no challenge in options: %v", body)
	}
	return ch
}

func TestPasskeyRegisterLoginStepUp(t *testing.T) {
	_, ts := newTestServer(t)
	c := signup(t, ts, "passkey@example.com", "Pass Key")
	va := newVirtualAuthenticator(t, "127.0.0.1", "http://127.0.0.1")

	// Registration requires step-up: no password -> refused.
	status, _ := c.do("POST", "/api/security/passkeys/register/options", map[string]any{}, "")
	if status != 403 {
		t.Fatalf("register options without password: %d, want 403", status)
	}
	status, body := c.do("POST", "/api/security/passkeys/register/options",
		map[string]any{"password": "mango-tractor-42"}, "")
	if status != 200 {
		t.Fatalf("register options: %d %v", status, body)
	}
	pk := body["publicKey"].(map[string]any)
	user := pk["user"].(map[string]any)
	va.userHndl, _ = b64urlDecode(user["id"].(string))
	if sel := pk["authenticatorSelection"].(map[string]any); sel["userVerification"] != "required" || sel["residentKey"] != "required" {
		t.Fatalf("authenticatorSelection = %v", sel)
	}

	// Dropping user verification must be rejected.
	status, body = c.do("POST", "/api/security/passkeys/register/verify", map[string]any{
		"name": "No UV", "credential": va.create(passkeyChallengeOf(t, body), flagUP|flagAT),
	}, "")
	if status != 400 {
		t.Fatalf("register without UV: %d %v, want 400", status, body)
	}

	// Fresh options + proper UV registration succeeds.
	status, body = c.do("POST", "/api/security/passkeys/register/options",
		map[string]any{"password": "mango-tractor-42"}, "")
	if status != 200 {
		t.Fatalf("register options 2: %d %v", status, body)
	}
	status, body = c.do("POST", "/api/security/passkeys/register/verify", map[string]any{
		"name": "My phone", "credential": va.create(passkeyChallengeOf(t, body), flagUP|flagUV|flagBE|flagBS|flagAT),
	}, "")
	if status != 200 {
		t.Fatalf("register verify: %d %v", status, body)
	}

	// Listed in Settings.
	status, body = c.do("GET", "/api/security/passkeys", nil, "")
	if status != 200 || len(body["passkeys"].([]any)) != 1 {
		t.Fatalf("list passkeys: %d %v", status, body)
	}

	// Passwordless discoverable login (fresh client, no cookie).
	anon := &testClient{t: t, server: ts}
	status, body = anon.do("POST", "/api/auth/passkey/login/options", map[string]any{}, "")
	if status != 200 {
		t.Fatalf("login options: %d %v", status, body)
	}
	status, body = anon.do("POST", "/api/auth/passkey/login/verify", map[string]any{
		"rememberMe": true, "credential": va.get(passkeyChallengeOf(t, body), flagUP|flagUV|flagBE|flagBS),
	}, "")
	if status != 200 {
		t.Fatalf("passkey login: %d %v", status, body)
	}
	if int64(body["id"].(float64)) != c.userID {
		t.Fatalf("passkey login user = %v, want %d", body["id"], c.userID)
	}
	if anon.cookie == "" {
		t.Fatal("passkey login did not set a session cookie")
	}

	// Challenge replay must fail.
	status, body = anon.do("POST", "/api/auth/passkey/login/options", map[string]any{}, "")
	ch := passkeyChallengeOf(t, body)
	cred := va.get(ch, flagUP|flagUV)
	if status, _ := anon.do("POST", "/api/auth/passkey/login/verify",
		map[string]any{"credential": cred}, ""); status != 200 {
		t.Fatalf("first use of challenge: %d", status)
	}
	if status, _ := anon.do("POST", "/api/auth/passkey/login/verify",
		map[string]any{"credential": cred}, ""); status != 401 {
		t.Fatalf("replayed challenge: %d, want 401", status)
	}

	// Step-up with passkey, then a password-gated action passes with
	// no password supplied (registering a second passkey).
	status, body = c.do("POST", "/api/security/passkeys/stepup/options", map[string]any{}, "")
	if status != 200 {
		t.Fatalf("stepup options: %d %v", status, body)
	}
	status, body = c.do("POST", "/api/security/passkeys/stepup/verify", map[string]any{
		"credential": va.get(passkeyChallengeOf(t, body), flagUP|flagUV),
	}, "")
	if status != 200 {
		t.Fatalf("stepup verify: %d %v", status, body)
	}
	status, body = c.do("POST", "/api/security/passkeys/register/options", map[string]any{}, "")
	if status != 200 {
		t.Fatalf("register options after passkey step-up: %d %v", status, body)
	}

	// Delete requires step-up too (grant still fresh here).
	status, body = c.do("GET", "/api/security/passkeys", nil, "")
	pkID := int64(body["passkeys"].([]any)[0].(map[string]any)["id"].(float64))
	status, _ = c.do("POST", "/api/security/passkeys/"+itoa(pkID)+"/delete", map[string]any{}, "")
	if status != 200 {
		t.Fatalf("delete passkey: %d", status)
	}
	// Login with the deleted credential fails.
	status, body = anon.do("POST", "/api/auth/passkey/login/options", map[string]any{}, "")
	status, _ = anon.do("POST", "/api/auth/passkey/login/verify", map[string]any{
		"credential": va.get(passkeyChallengeOf(t, body), flagUP|flagUV),
	}, "")
	if status != 401 {
		t.Fatalf("login with deleted passkey: %d, want 401", status)
	}
}

func TestPasskeyOriginBinding(t *testing.T) {
	_, ts := newTestServer(t)
	c := signup(t, ts, "phish@example.com", "Phish Guard")
	// Authenticator answering for a look-alike origin.
	va := newVirtualAuthenticator(t, "127.0.0.1", "https://kudicircle-qd-je.evil.example")
	status, body := c.do("POST", "/api/security/passkeys/register/options",
		map[string]any{"password": "mango-tractor-42"}, "")
	if status != 200 {
		t.Fatalf("options: %d %v", status, body)
	}
	status, _ = c.do("POST", "/api/security/passkeys/register/verify", map[string]any{
		"name": "Evil", "credential": va.create(passkeyChallengeOf(t, body), flagUP|flagUV|flagAT),
	}, "")
	if status != 400 {
		t.Fatalf("foreign-origin registration: %d, want 400", status)
	}
	// Wrong RP ID hash in authenticator data is also rejected.
	va2 := newVirtualAuthenticator(t, "evil.example", "http://127.0.0.1")
	status, body = c.do("POST", "/api/security/passkeys/register/options",
		map[string]any{"password": "mango-tractor-42"}, "")
	status, _ = c.do("POST", "/api/security/passkeys/register/verify", map[string]any{
		"name": "Evil2", "credential": va2.create(passkeyChallengeOf(t, body), flagUP|flagUV|flagAT),
	}, "")
	if status != 400 {
		t.Fatalf("foreign-RP registration: %d, want 400", status)
	}
}

func TestPasskeyCBORAndCOSE(t *testing.T) {
	va := newVirtualAuthenticator(t, "kudicircle.qd.je", "https://kudicircle.qd.je")
	pub, alg, err := cosePublicKey(va.coseKey())
	if err != nil || alg != -7 {
		t.Fatalf("cosePublicKey: alg=%d err=%v", alg, err)
	}
	msg := []byte("authdata+clienthash")
	digest := sha256.Sum256(msg)
	r, s, _ := ecdsa.Sign(rand.Reader, va.key, digest[:])
	sig, _ := asn1.Marshal(struct{ R, S *big.Int }{r, s})
	if !verifyCOSESignature(pub, alg, msg, sig) {
		t.Fatal("valid ES256 signature rejected")
	}
	if verifyCOSESignature(pub, alg, []byte("tampered"), sig) {
		t.Fatal("tampered message accepted")
	}
	if _, _, err := cborDecode([]byte{0xff, 0xff}); err == nil {
		t.Fatal("garbage CBOR accepted")
	}
	if !bytes.Equal([]byte(b64url([]byte{1, 2, 3})), []byte("AQID")) {
		t.Fatal("b64url mismatch")
	}
}
