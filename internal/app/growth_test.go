package app

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newGrowthTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	t.Setenv("VAPID_PUBLIC_KEY", "")
	t.Setenv("VAPID_PRIVATE_KEY", "")
	t.Setenv("VAPID_SUBJECT", "")
	t.Setenv("PUSH_ALLOW_LOCAL_ENDPOINTS", "")
	return newTestServer(t)
}

func signupWithReferral(t *testing.T, ts *httptest.Server, email, name string, extra map[string]any) *testClient {
	t.Helper()
	c := &testClient{t: t, server: ts}
	payload := merge(map[string]any{
		"email": email, "name": name, "password": "mango-tractor-42",
	}, captchaPayload(t, ts))
	for k, v := range extra {
		payload[k] = v
	}
	status, body := c.do("POST", "/api/auth/signup", payload, "")
	if status != 201 {
		t.Fatalf("signup %s: %d %v", email, status, body)
	}
	c.userID = int64(body["id"].(float64))
	return c
}

// stubPushTransport prevents tests from ever contacting a real push
// service for allowlisted-but-fake endpoints.
type stubPushTransport struct{ status int }

func (s stubPushTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: s.status,
		Body:       io.NopCloser(strings.NewReader("")),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func TestAdminAnalytics(t *testing.T) {
	_, ts := newGrowthTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	user := signup(t, ts, "user@test.chat", "User")

	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("GET", "/api/admin/analytics", nil, ""); status != 401 {
		t.Fatalf("anon analytics = %d, want 401", status)
	}
	if status, _ := user.do("GET", "/api/admin/analytics", nil, ""); status != 403 {
		t.Fatalf("non-admin analytics = %d, want 403", status)
	}

	// A deposit gives the platform a fee total to report.
	if status, body := user.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-a"); status != 201 {
		t.Fatalf("deposit: %d %v", status, body)
	}

	status, body := admin.do("GET", "/api/admin/analytics", nil, "")
	if status != 200 {
		t.Fatalf("admin analytics = %d %v", status, body)
	}
	totals, ok := body["totals"].(map[string]any)
	if !ok {
		t.Fatalf("totals missing: %v", body)
	}
	for _, key := range []string{"users", "freelancers", "services", "jobs", "disputesOpen",
		"cashoutsPending", "platformBalanceKobo", "escrowKobo", "paidOutKobo", "gmvKobo",
		"completedGmvKobo", "referrals", "referralBonusesKobo", "pushSubscriptions"} {
		if _, ok := totals[key]; !ok {
			t.Fatalf("totals.%s missing in %v", key, totals)
		}
	}
	if totals["users"].(float64) != 2 || totals["platformBalanceKobo"].(float64) != 10000 {
		t.Fatalf("totals wrong: %v", totals)
	}
	series, ok := body["series"].([]any)
	if !ok || len(series) != 30 {
		t.Fatalf("series len = %v, want 30", body["series"])
	}
	var signupSum float64
	prev := ""
	for _, raw := range series {
		point := raw.(map[string]any)
		date := point["date"].(string)
		if _, err := time.Parse("2006-01-02", date); err != nil {
			t.Fatalf("series date %q unparseable", date)
		}
		if prev != "" && date <= prev {
			t.Fatalf("series dates not increasing: %q after %q", date, prev)
		}
		prev = date
		signupSum += point["signups"].(float64)
		if _, ok := point["contracts"]; !ok {
			t.Fatalf("series point missing contracts: %v", point)
		}
	}
	if signupSum != 2 {
		t.Fatalf("series signups sum = %v, want 2", signupSum)
	}
	if states, ok := body["contractsByState"].(map[string]any); !ok || states["completed"].(float64) != 0 {
		t.Fatalf("contractsByState wrong: %v", body["contractsByState"])
	}
	if fees, ok := body["feeTotalsKobo"].(map[string]any); !ok || fees["deposit"].(float64) != 10000 {
		t.Fatalf("feeTotalsKobo wrong: %v", body["feeTotalsKobo"])
	}
	recent, ok := body["recentSignups"].([]any)
	if !ok || len(recent) != 2 {
		t.Fatalf("recentSignups = %v, want 2", body["recentSignups"])
	}
	first := recent[0].(map[string]any)
	if first["email"] != "user@test.chat" || first["isAdmin"] != false {
		t.Fatalf("recentSignups[0] wrong (want newest first): %v", first)
	}
	queues, ok := body["queues"].(map[string]any)
	if !ok {
		t.Fatalf("queues missing: %v", body)
	}
	for _, key := range []string{"disputes", "cashouts", "passwordResets"} {
		if _, ok := queues[key]; !ok {
			t.Fatalf("queues.%s missing", key)
		}
	}
}

// --- push helpers ---

type pushReceiver struct {
	priv    *ecdh.PrivateKey
	p256dh  string
	auth    string
	authRaw []byte
}

func newPushReceiver(t *testing.T) pushReceiver {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authRaw := make([]byte, 16)
	if _, err := rand.Read(authRaw); err != nil {
		t.Fatal(err)
	}
	return pushReceiver{
		priv:    priv,
		p256dh:  base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		auth:    base64.RawURLEncoding.EncodeToString(authRaw),
		authRaw: authRaw,
	}
}

func (r pushReceiver) payload(endpoint string) map[string]any {
	return map[string]any{
		"endpoint": endpoint,
		"keys":     map[string]any{"p256dh": r.p256dh, "auth": r.auth},
	}
}

// decryptWebPush is an independent receiver-side implementation of
// RFC 8291/8188 used to verify the server's encryption on the wire.
func decryptWebPush(t *testing.T, receiver pushReceiver, body []byte) []byte {
	t.Helper()
	plaintext, err := decryptWebPushE(receiver, body)
	if err != nil {
		t.Fatal(err)
	}
	return plaintext
}

func decryptWebPushE(receiver pushReceiver, body []byte) ([]byte, error) {
	if len(body) < 16+4+1 {
		return nil, fmt.Errorf("push body too short: %d bytes", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	if rs != 4096 {
		return nil, fmt.Errorf("rs = %d, want 4096", rs)
	}
	idLen := int(body[20])
	if idLen != 65 || len(body) < 21+idLen {
		return nil, fmt.Errorf("idlen = %d, want 65", idLen)
	}
	asPublic := body[21 : 21+idLen]
	ciphertext := body[21+idLen:]
	asKey, err := ecdh.P256().NewPublicKey(asPublic)
	if err != nil {
		return nil, fmt.Errorf("ephemeral key invalid: %w", err)
	}
	shared, err := receiver.priv.ECDH(asKey)
	if err != nil {
		return nil, err
	}
	hmacOf := func(key []byte, parts ...[]byte) []byte {
		mac := hmac.New(sha256.New, key)
		for _, p := range parts {
			mac.Write(p)
		}
		return mac.Sum(nil)
	}
	uaPublic := receiver.priv.PublicKey().Bytes()
	prkKey := hmacOf(receiver.authRaw, shared)
	keyInfo := append([]byte("WebPush: info\x00"), uaPublic...)
	keyInfo = append(keyInfo, asPublic...)
	ikm := hmacOf(prkKey, keyInfo, []byte{0x01})
	prk := hmacOf(salt, ikm)
	cek := hmacOf(prk, []byte("Content-Encoding: aes128gcm\x00"), []byte{0x01})[:16]
	nonce := hmacOf(prk, []byte("Content-Encoding: nonce\x00"), []byte{0x01})[:12]
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	record, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypt failed: %w", err)
	}
	if len(record) == 0 || record[len(record)-1] != 0x02 {
		return nil, fmt.Errorf("record missing 0x02 final delimiter")
	}
	return record[:len(record)-1], nil
}

func TestPushEncryptionRoundTrip(t *testing.T) {
	receiver := newPushReceiver(t)
	uaPublic, _ := base64.RawURLEncoding.DecodeString(receiver.p256dh)
	plaintext := []byte(`{"title":"KudiCircle","body":"hello","url":"/"}`)
	encrypted, err := encryptWebPush(uaPublic, receiver.authRaw, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if got := decryptWebPush(t, receiver, encrypted); !bytes.Equal(got, plaintext) {
		t.Fatalf("round trip = %s, want %s", got, plaintext)
	}
	// Wrong auth secret must not decrypt.
	other := newPushReceiver(t)
	other.priv = receiver.priv
	if _, err := decryptWebPushE(other, encrypted); err == nil {
		t.Fatal("decrypt with wrong auth secret unexpectedly succeeded")
	}
}

func TestPushSubscriptionAuthzAndValidation(t *testing.T) {
	s, ts := newGrowthTestServer(t)
	s.pushHTTPClient = &http.Client{Transport: stubPushTransport{status: 201}}
	_ = signup(t, ts, "admin@test.chat", "Admin")
	user := signup(t, ts, "user@test.chat", "User")
	other := signup(t, ts, "other@test.chat", "Other")
	receiver := newPushReceiver(t)
	endpoint := "https://fcm.googleapis.com/fcm/send/abc123"

	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("GET", "/api/push/vapid-public-key", nil, ""); status != 401 {
		t.Fatalf("anon vapid key = %d, want 401", status)
	}
	if status, _ := anon.do("POST", "/api/push/subscriptions", receiver.payload(endpoint), ""); status != 401 {
		t.Fatalf("anon subscribe = %d, want 401", status)
	}
	if status, _ := anon.do("GET", "/api/push/subscriptions", nil, ""); status != 401 {
		t.Fatalf("anon list = %d, want 401", status)
	}

	status, body := user.do("GET", "/api/push/vapid-public-key", nil, "")
	if status != 200 {
		t.Fatalf("vapid key: %d %v", status, body)
	}
	publicRaw, err := base64.RawURLEncoding.DecodeString(body["publicKey"].(string))
	if err != nil || len(publicRaw) != 65 || publicRaw[0] != 0x04 {
		t.Fatalf("vapid public key malformed: %v", body)
	}

	// Invalid endpoints (SSRF / scheme / host spoofing) are rejected.
	for _, bad := range []string{
		"http://fcm.googleapis.com/fcm/send/abc",
		"https://evil.example.com/push",
		"https://fcm.googleapis.com.evil.example.com/push",
		"https://evilfcm.googleapis.com/push",
		"https://user:pass@fcm.googleapis.com/push",
		"https://127.0.0.1/push",
		"not a url",
		"",
	} {
		if status, body := user.do("POST", "/api/push/subscriptions", receiver.payload(bad), ""); status != 400 {
			t.Fatalf("endpoint %q: status %d %v, want 400", bad, status, body)
		}
	}
	// Invalid keys are rejected.
	offCurve := base64.RawURLEncoding.EncodeToString(append([]byte{0x04}, make([]byte, 64)...))
	for _, keys := range []map[string]any{
		{"p256dh": "AAAA", "auth": receiver.auth},
		{"p256dh": offCurve, "auth": receiver.auth},
		{"p256dh": receiver.p256dh, "auth": "AAAA"},
		{"p256dh": "!!!not-base64!!!", "auth": receiver.auth},
	} {
		payload := map[string]any{"endpoint": endpoint, "keys": keys}
		if status, body := user.do("POST", "/api/push/subscriptions", payload, ""); status != 400 {
			t.Fatalf("keys %v: status %d %v, want 400", keys, status, body)
		}
	}

	// Create + list own (no endpoint/keys leaked in the list).
	if status, body := user.do("POST", "/api/push/subscriptions", receiver.payload(endpoint), ""); status != 201 || body["count"].(float64) != 1 {
		t.Fatalf("subscribe: %d %v", status, body)
	}
	status, body = user.do("GET", "/api/push/subscriptions", nil, "")
	if status != 200 || body["count"].(float64) != 1 {
		t.Fatalf("list: %d %v", status, body)
	}
	endpoints := body["endpoints"].([]any)
	entry := endpoints[0].(map[string]any)
	if _, leaked := entry["endpoint"]; leaked {
		t.Fatalf("list leaks endpoint: %v", entry)
	}
	if _, leaked := entry["p256dh"]; leaked {
		t.Fatalf("list leaks keys: %v", entry)
	}

	// Another user cannot delete it.
	if status, _ := other.do("DELETE", "/api/push/subscriptions", map[string]any{"endpoint": endpoint}, ""); status != 404 {
		t.Fatalf("delete other's = %d, want 404", status)
	}
	if _, body := user.do("GET", "/api/push/subscriptions", nil, ""); body["count"].(float64) != 1 {
		t.Fatalf("subscription vanished after other's delete attempt: %v", body)
	}

	// Upsert by endpoint transfers ownership (shared-device re-subscribe).
	if status, _ := other.do("POST", "/api/push/subscriptions", receiver.payload(endpoint), ""); status != 201 {
		t.Fatalf("other subscribe same endpoint: %d", status)
	}
	if _, body := user.do("GET", "/api/push/subscriptions", nil, ""); body["count"].(float64) != 0 {
		t.Fatalf("user count after transfer = %v, want 0", body)
	}
	// Owner deletes; second delete is 404.
	if status, body := other.do("DELETE", "/api/push/subscriptions", map[string]any{"endpoint": endpoint}, ""); status != 200 || body["ok"] != true {
		t.Fatalf("delete own: %d %v", status, body)
	}
	if status, _ := other.do("DELETE", "/api/push/subscriptions", map[string]any{"endpoint": endpoint}, ""); status != 404 {
		t.Fatalf("delete again = %d, want 404", status)
	}
}

func TestPushLiveLocalEndpointCapture(t *testing.T) {
	s, ts := newGrowthTestServer(t)
	s.pushAllowLocal = true

	var mu sync.Mutex
	var captured []struct {
		header http.Header
		body   []byte
	}
	var captureStatus atomic.Int64
	captureStatus.Store(201)
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		captured = append(captured, struct {
			header http.Header
			body   []byte
		}{r.Header.Clone(), raw})
		mu.Unlock()
		w.WriteHeader(int(captureStatus.Load()))
	}))
	defer capture.Close()

	subscriber := signup(t, ts, "sub@test.chat", "Subscriber")
	actor := signup(t, ts, "actor@test.chat", "Actor")
	receiver := newPushReceiver(t)
	endpoint := capture.URL + "/push/xyz"
	if status, body := subscriber.do("POST", "/api/push/subscriptions", receiver.payload(endpoint), ""); status != 201 {
		t.Fatalf("subscribe local: %d %v", status, body)
	}
	_, vapidBody := subscriber.do("GET", "/api/push/vapid-public-key", nil, "")
	vapidPublic := vapidBody["publicKey"].(string)

	if status, _ := actor.do("POST", fmt.Sprintf("/api/users/%d/poke", subscriber.userID), nil, ""); status != 201 {
		t.Fatalf("poke: %d", status)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(captured)
		mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no push captured within 5s")
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	got := captured[0]
	mu.Unlock()
	if got.header.Get("TTL") != "86400" || got.header.Get("Urgency") != "normal" ||
		got.header.Get("Content-Encoding") != "aes128gcm" {
		t.Fatalf("push headers wrong: %v", got.header)
	}
	auth := got.header.Get("Authorization")
	if !strings.HasPrefix(auth, "vapid t=") || !strings.HasSuffix(auth, ", k="+vapidPublic) {
		t.Fatalf("Authorization header wrong: %q", auth)
	}
	jwt := strings.TrimSuffix(strings.TrimPrefix(auth, "vapid t="), ", k="+vapidPublic)
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT malformed: %q", jwt)
	}
	claimsRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(claimsRaw, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["aud"] != capture.URL {
		t.Fatalf("JWT aud = %v, want %s", claims["aud"], capture.URL)
	}
	if claims["sub"] != defaultVAPIDSubject {
		t.Fatalf("JWT sub = %v", claims["sub"])
	}
	exp := int64(claims["exp"].(float64))
	if exp <= time.Now().Unix() || exp > time.Now().Add(24*time.Hour).Unix() {
		t.Fatalf("JWT exp out of range: %d", exp)
	}
	// Verify the ES256 signature against the advertised public key.
	publicRaw, _ := base64.RawURLEncoding.DecodeString(vapidPublic)
	x, y := elliptic.Unmarshal(elliptic.P256(), publicRaw)
	sigRaw, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigRaw) != 64 {
		t.Fatalf("JWT signature malformed: %v", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, digest[:],
		new(big.Int).SetBytes(sigRaw[:32]), new(big.Int).SetBytes(sigRaw[32:])) {
		t.Fatal("JWT signature does not verify")
	}
	// Payload decrypts to the notification JSON.
	plaintext := decryptWebPush(t, receiver, got.body)
	var payload map[string]any
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		t.Fatalf("payload not JSON: %s", plaintext)
	}
	if payload["title"] != "KudiCircle" || payload["kind"] != "poke" ||
		!strings.Contains(payload["body"].(string), "poked you") ||
		payload["notificationId"].(float64) <= 0 {
		t.Fatalf("payload wrong: %v", payload)
	}
	// Queue row ends up sent.
	deadline = time.Now().Add(5 * time.Second)
	for {
		var status string
		_ = s.db.QueryRow(`SELECT status FROM push_queue WHERE user_id=? ORDER BY id DESC LIMIT 1`,
			subscriber.userID).Scan(&status)
		if status == "sent" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue status = %q, want sent", status)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 410 Gone from the push service deletes the subscription.
	captureStatus.Store(410)
	if status, _ := actor.do("POST", fmt.Sprintf("/api/users/%d/poke", subscriber.userID), nil, ""); status != 201 {
		t.Fatalf("poke 2: %d", status)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		var count int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM push_subscriptions WHERE user_id=?`, subscriber.userID).Scan(&count)
		if count == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("subscription not deleted after 410")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestVAPIDKeysFromEnvAndPersistence(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public := elliptic.Marshal(elliptic.P256(), priv.PublicKey.X, priv.PublicKey.Y)
	scalar := make([]byte, 32)
	priv.D.FillBytes(scalar)
	t.Setenv("VAPID_PUBLIC_KEY", base64.RawURLEncoding.EncodeToString(public))
	t.Setenv("VAPID_PRIVATE_KEY", base64.RawURLEncoding.EncodeToString(scalar))
	t.Setenv("VAPID_SUBJECT", "mailto:ops@example.com")
	t.Setenv("PUSH_ALLOW_LOCAL_ENDPOINTS", "")
	_, ts := newTestServer(t)
	user := signup(t, ts, "vapid@test.chat", "Vapid")
	_, body := user.do("GET", "/api/push/vapid-public-key", nil, "")
	if body["publicKey"] != base64.RawURLEncoding.EncodeToString(public) {
		t.Fatalf("env VAPID public key not served: %v", body)
	}

	// Without env, generated keys persist in app_settings across restarts.
	t.Setenv("VAPID_PUBLIC_KEY", "")
	t.Setenv("VAPID_PRIVATE_KEY", "")
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("WEB_DIR", dir)
	t.Setenv("DEMO_MODE", "")
	s1, err := New()
	if err != nil {
		t.Fatal(err)
	}
	first := encodeBase64URL(s1.vapidPublic)
	_ = s1.db.Close()
	s2, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer s2.db.Close()
	if encodeBase64URL(s2.vapidPublic) != first {
		t.Fatal("VAPID public key changed across restart")
	}
}

// --- referrals ---

func hireAcceptDeliverRelease(t *testing.T, client, freelancer *testClient, serviceID int64, keyPrefix string) int64 {
	t.Helper()
	status, body := client.do("POST", fmt.Sprintf("/api/services/%d/hire", serviceID), map[string]any{}, keyPrefix+"-hire")
	if status != 201 {
		t.Fatalf("hire: %d %v", status, body)
	}
	contractID := int64(body["contractId"].(float64))
	if status, _ := freelancer.do("POST", fmt.Sprintf("/api/contracts/%d/accept", contractID), nil, ""); status != 200 {
		t.Fatalf("accept: %d", status)
	}
	if status := freelancer.deliver(contractID, false); status != 200 {
		t.Fatalf("deliver: %d", status)
	}
	if status, body := client.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID), map[string]any{}, keyPrefix+"-rel"); status != 200 {
		t.Fatalf("release: %d %v", status, body)
	}
	return contractID
}

func TestReferralBonusPaidExactlyOnce(t *testing.T) {
	s, ts := newGrowthTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	referrer := signup(t, ts, "referrer@test.chat", "Referrer")

	status, body := referrer.do("GET", "/api/me/referrals", nil, "")
	if status != 200 {
		t.Fatalf("my referrals: %d %v", status, body)
	}
	code := body["code"].(string)
	if len(code) != 8 || body["link"] != "/?ref="+code ||
		body["bonusKobo"].(float64) != referralBonusKobo || body["cap"].(float64) != referralCap {
		t.Fatalf("referral view wrong: %v", body)
	}

	// Referee signs up with the code (lowercase: codes are case-insensitive).
	referee := signupWithReferral(t, ts, "referee@test.chat", "Referee",
		map[string]any{"referralCode": strings.ToLower(code)})
	// Invalid code is ignored, not a signup blocker; this user is the client.
	client := signupWithReferral(t, ts, "client@test.chat", "Client",
		map[string]any{"ref": "ZZZZZZZZ"})
	// Self-referral guard (a code cannot resolve to its own owner).
	s.applyReferralCode(referrer.userID, "Referrer", code)

	var referralCount int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM referrals`).Scan(&referralCount)
	if referralCount != 1 {
		t.Fatalf("referrals = %d, want exactly 1 (invalid/self create none)", referralCount)
	}
	_, body = referrer.do("GET", "/api/me/referrals", nil, "")
	counts := body["counts"].(map[string]any)
	if counts["pending"].(float64) != 1 || counts["total"].(float64) != 1 || body["earnedKobo"].(float64) != 0 {
		t.Fatalf("pending counts wrong: %v", body)
	}
	list := body["referrals"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["name"] != "Referee" {
		t.Fatalf("referral list wrong: %v", list)
	}
	if _, leaked := list[0].(map[string]any)["email"]; leaked {
		t.Fatalf("referral list leaks email: %v", list[0])
	}
	// Referrer was notified of the signup.
	var signupNotifs int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='referral_signup'`,
		referrer.userID).Scan(&signupNotifs)
	if signupNotifs != 1 {
		t.Fatalf("referral_signup notifications = %d, want 1", signupNotifs)
	}

	// Referee (freelancer) completes their first contract: ₦5,000 service.
	serviceID := makeFreelancerWithService(t, referee, "5000")
	if status, _ := client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-r"); status != 201 {
		t.Fatalf("client deposit: %d", status)
	}
	contractID := hireAcceptDeliverRelease(t, client, referee, serviceID, "c1")

	// Cooling: wallet gets escrow only; ₦500 each is pending credit.
	checks := map[string]int64{
		userAccount(referee.userID):  475000,
		userAccount(referrer.userID): 0,
		userAccount(client.userID):   490000,
		acctPlatform:                 35000,
		acctEscrow:                   0,
		acctExternal:                 -1000000,
	}
	for acct, want := range checks {
		if got := balanceOf(t, s, acct); got != want {
			t.Fatalf("%s = %d, want %d", acct, got, want)
		}
	}
	var refStatus string
	var bonusKobo, refContract int64
	_ = s.db.QueryRow(`SELECT status,bonus_kobo,COALESCE(contract_id,0) FROM referrals WHERE referee_id=?`,
		referee.userID).Scan(&refStatus, &bonusKobo, &refContract)
	if refStatus != "pending" || refContract != contractID {
		t.Fatalf("referral row during cooling = %s/%d/%d", refStatus, bonusKobo, refContract)
	}
	// Simulate eligibility + cooling elapsed, then lazy processing releases.
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1,created_at=datetime('now','-2 days') WHERE id=?`, referee.userID)
	_, _ = s.db.Exec(`UPDATE referral_rewards SET release_at=datetime('now','-1 hour') WHERE trigger_kind='first_contract'`)
	_, body = referrer.do("GET", "/api/me/referrals", nil, "")
	_ = s.db.QueryRow(`SELECT status,bonus_kobo FROM referrals WHERE referee_id=?`, referee.userID).Scan(&refStatus, &bonusKobo)
	if refStatus != "rewarded" || bonusKobo != referralBonusKobo {
		t.Fatalf("referral row after release = %s/%d", refStatus, bonusKobo)
	}
	for _, uid := range []int64{referrer.userID, referee.userID} {
		if got := balanceOf(t, s, creditAccount(uid)); got != referralBonusKobo {
			t.Fatalf("credit balance %d = %d, want %d", uid, got, referralBonusKobo)
		}
	}
	if got := balanceOf(t, s, acctExternal); got != -(1000000 + 2*referralBonusKobo) {
		t.Fatalf("external after credit release = %d", got)
	}
	_, body = referrer.do("GET", "/api/me/referrals", nil, "")
	counts = body["counts"].(map[string]any)
	if counts["rewarded"].(float64) != 1 || body["earnedKobo"].(float64) != referralBonusKobo {
		t.Fatalf("rewarded view wrong: %v", body)
	}
	for _, uid := range []int64{referrer.userID, referee.userID} {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='referral_bonus'`, uid).Scan(&n)
		if n != 2 { // pending + available
			t.Fatalf("referral_bonus notifications for %d = %d, want 2", uid, n)
		}
	}

	// Idempotent replay and a fresh release attempt pay nothing more.
	if status, _ := client.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID), map[string]any{}, "c1-rel"); status != 200 {
		t.Fatalf("idempotent release replay: %d", status)
	}
	if status, _ := client.do("POST", fmt.Sprintf("/api/contracts/%d/release", contractID), map[string]any{}, "c1-rel-2"); status != 409 {
		t.Fatalf("double release = %d, want 409", status)
	}
	if got := balanceOf(t, s, creditAccount(referrer.userID)); got != referralBonusKobo {
		t.Fatalf("referrer credit after replays = %d", got)
	}

	// Second completed contract: escrow pays, but no second bonus.
	service2 := makeFreelancerWithService(t, referee, "1000")
	hireAcceptDeliverRelease(t, client, referee, service2, "c2")
	if got := balanceOf(t, s, creditAccount(referrer.userID)); got != referralBonusKobo {
		t.Fatalf("referrer credit after second contract = %d, want %d", got, referralBonusKobo)
	}
	if got, want := balanceOf(t, s, userAccount(referee.userID)), int64(475000+95000); got != want {
		t.Fatalf("referee after second contract = %d, want %d", got, want)
	}
	var bonusTxs int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM ledger_transactions WHERE kind='referral_credit'`).Scan(&bonusTxs)
	if bonusTxs != 2 { // one lot per side
		t.Fatalf("referral_credit ledger txs = %d, want 2", bonusTxs)
	}
	// Books still balance and analytics report the bonus total paid.
	if status, body := admin.do("GET", "/api/admin/check-books", nil, ""); status != 200 || body["ok"] != true {
		t.Fatalf("check books: %d %v", status, body)
	}
	_, body = admin.do("GET", "/api/admin/analytics", nil, "")
	totals := body["totals"].(map[string]any)
	if totals["referrals"].(float64) != 1 || totals["referralBonusesKobo"].(float64) != 2*referralBonusKobo {
		t.Fatalf("analytics referral totals wrong: %v", totals)
	}
	if totals["gmvKobo"].(float64) != 600000 || totals["completedGmvKobo"].(float64) != 600000 {
		t.Fatalf("analytics GMV wrong: %v", totals)
	}
}

func TestReferralCap(t *testing.T) {
	s, ts := newGrowthTestServer(t)
	_ = signup(t, ts, "admin@test.chat", "Admin")
	referrer := signup(t, ts, "capped@test.chat", "Capped Referrer")
	_, body := referrer.do("GET", "/api/me/referrals", nil, "")
	code := body["code"].(string)
	referee := signupWithReferral(t, ts, "late@test.chat", "Late Referee",
		map[string]any{"referralCode": code})
	client := signup(t, ts, "buyer@test.chat", "Buyer")

	// Seed referralChampionCap already-rewarded referrals for this referrer.
	for i := 0; i < referralChampionCap; i++ {
		res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username) VALUES(?,?,?,?)`,
			fmt.Sprintf("dummy%d@test.chat", i), "Dummy", "x", fmt.Sprintf("dummy%d", i))
		if err != nil {
			t.Fatal(err)
		}
		dummyID, _ := res.LastInsertId()
		if _, err := s.db.Exec(`INSERT INTO referrals(referrer_id,referee_id,code,status,bonus_kobo,rewarded_at)
			VALUES(?,?,?,'rewarded',?,datetime('now'))`, referrer.userID, dummyID, code, referralBonusKobo); err != nil {
			t.Fatal(err)
		}
	}

	serviceID := makeFreelancerWithService(t, referee, "5000")
	if status, _ := client.do("POST", "/api/wallet/deposit", map[string]any{"amount": "10000"}, "dep-cap"); status != 201 {
		t.Fatalf("deposit: %d", status)
	}
	hireAcceptDeliverRelease(t, client, referee, serviceID, "cap")

	var status string
	_ = s.db.QueryRow(`SELECT status FROM referrals WHERE referee_id=?`, referee.userID).Scan(&status)
	if status != "capped" {
		t.Fatalf("referral status = %q, want capped", status)
	}
	if got := balanceOf(t, s, userAccount(referrer.userID)); got != 0 {
		t.Fatalf("capped referrer balance = %d, want 0", got)
	}
	if got := balanceOf(t, s, userAccount(referee.userID)); got != 475000 {
		t.Fatalf("capped referee balance = %d, want 475000 (escrow only)", got)
	}
}

func TestDefaultReferrerFounder(t *testing.T) {
	s, ts := newGrowthTestServer(t)
	founder := signupWithReferral(t, ts, "founder@test.chat", "Founder", map[string]any{"username": founderUsername})
	organic := signupWithReferral(t, ts, "organic@test.chat", "Organic", nil)
	var referrerID int64
	if err := s.db.QueryRow(`SELECT referrer_id FROM referrals WHERE referee_id=?`, organic.userID).Scan(&referrerID); err != nil || referrerID != founder.userID {
		t.Fatalf("default referrer = %d err=%v, want founder %d", referrerID, err, founder.userID)
	}
	var selfCount int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM referrals WHERE referee_id=?`, founder.userID).Scan(&selfCount)
	if selfCount != 0 {
		t.Fatalf("founder self-referral created")
	}
}
