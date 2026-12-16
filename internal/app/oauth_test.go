package app

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// oauthStub stands in for a provider's token/profile endpoints.
type oauthStub struct {
	server     *httptest.Server
	profile    map[string]any // github/facebook/x profile body
	emails     []map[string]any
	googleKey  *rsa.PrivateKey
	googleKid  string
	nonce      string // filled from the authorize redirect
	badNonce   bool
	lastForm   url.Values
	lastBasic  string
	tokenCalls int
}

func newOAuthStub(t *testing.T) *oauthStub {
	t.Helper()
	st := &oauthStub{googleKid: "test-kid"}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	st.googleKey = key
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		st.tokenCalls++
		_ = r.ParseForm()
		st.lastForm = r.PostForm
		if u, p, ok := r.BasicAuth(); ok {
			st.lastBasic = u + ":" + p
		}
		out := map[string]any{"access_token": "stub-access-token", "token_type": "bearer"}
		if st.googleKey != nil && r.PostForm.Get("grant_type") == "authorization_code" && st.nonce != "" {
			out["id_token"] = st.signIDToken(t)
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer stub-access-token" {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(st.profile)
	})
	mux.HandleFunc("GET /emails", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(st.emails)
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		pub := st.googleKey.Public().(*rsa.PublicKey)
		e := big.NewInt(int64(pub.E)).Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kid": st.googleKid, "kty": "RSA",
			"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(e),
		}}})
	})
	st.server = httptest.NewServer(mux)
	t.Cleanup(st.server.Close)
	return st
}

func (st *oauthStub) signIDToken(t *testing.T) string {
	t.Helper()
	nonce := st.nonce
	if st.badNonce {
		nonce = "wrong-nonce"
	}
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": st.googleKid, "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": "https://accounts.google.com", "aud": "google-client-id",
		"sub": "google-sub-1", "exp": time.Now().Add(time.Hour).Unix(),
		"nonce": nonce, "email": "gina@gmail.com", "email_verified": true,
		"name": "Gina Google", "picture": "https://example.com/gina.png",
	})
	signing := base64.RawURLEncoding.EncodeToString(header) + "." +
		base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, st.googleKey, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// installOAuthStub points one provider at the stub and sets its env keys.
func installOAuthStub(t *testing.T, provider string, st *oauthStub) {
	t.Helper()
	p := oauthProviders[provider]
	orig := *p
	p.TokenURL = st.server.URL + "/token"
	p.UserURL = st.server.URL + "/user"
	p.EmailsURL = st.server.URL + "/emails"
	p.JWKSURL = st.server.URL + "/jwks"
	t.Cleanup(func() { *p = orig })
	idEnv, secretEnv := oauthEnvNames(provider)
	t.Setenv(idEnv, provider+"-client-id")
	t.Setenv(secretEnv, provider+"-client-secret")
	googleJWKSmu.Lock()
	googleJWKSCache = nil
	googleJWKSAt = time.Time{}
	googleJWKSmu.Unlock()
}

type oauthFlowResult struct {
	status   int
	location string
	cookies  []*http.Cookie
}

func oauthGet(t *testing.T, rawURL string, cookies ...*http.Cookie) oauthFlowResult {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(c)
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return oauthFlowResult{status: resp.StatusCode, location: resp.Header.Get("Location"), cookies: resp.Cookies()}
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// runOAuthFlow drives start -> callback and returns the callback result.
func runOAuthFlow(t *testing.T, ts *httptest.Server, provider, query string, session *http.Cookie, st *oauthStub) oauthFlowResult {
	t.Helper()
	start := oauthGet(t, ts.URL+"/api/auth/oauth/"+provider+"/start"+query, session)
	if start.status != http.StatusSeeOther {
		t.Fatalf("start status %d loc %s", start.status, start.location)
	}
	loc, err := url.Parse(start.location)
	if err != nil {
		t.Fatal(err)
	}
	state := loc.Query().Get("state")
	if state == "" || loc.Query().Get("code_challenge") == "" ||
		loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("authorize URL missing state/PKCE: %s", start.location)
	}
	if st != nil {
		st.nonce = loc.Query().Get("nonce")
	}
	stateCookie := findCookie(start.cookies, oauthStateCook)
	if stateCookie == nil || stateCookie.Value != state || !stateCookie.HttpOnly {
		t.Fatalf("state cookie missing/mismatched: %+v", start.cookies)
	}
	cb := oauthGet(t, ts.URL+"/api/auth/oauth/"+provider+"/callback?code=stub-code&state="+url.QueryEscape(state),
		stateCookie, session)
	return cb
}

func githubStubProfile() (map[string]any, []map[string]any) {
	return map[string]any{
			"id": 4242, "login": "octo_lee", "name": "Octo Lee",
			"email": nil, "avatar_url": "https://example.com/octo.png",
		}, []map[string]any{
			{"email": "octo@example.com", "primary": true, "verified": true},
		}
}

func TestOAuthProvidersListHidesUnconfigured(t *testing.T) {
	_, ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/api/auth/oauth/providers")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "client") {
		t.Fatalf("providers list leaks config detail: %s", raw)
	}
	var body struct {
		Providers []oauthProviderInfo `json:"providers"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Providers) != 4 {
		t.Fatalf("providers: %s err %v", raw, err)
	}
	for _, p := range body.Providers {
		if p.Enabled {
			t.Fatalf("provider %s enabled without env keys", p.Provider)
		}
	}
	// Start with no keys redirects with a friendly code, never to provider.
	start := oauthGet(t, ts.URL+"/api/auth/oauth/github/start")
	if !strings.Contains(start.location, "oauthError=not_configured") {
		t.Fatalf("unconfigured start loc: %s", start.location)
	}
}

func TestOAuthGitHubSignupAndReturningLogin(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "boss@test.chat", "Boss")
	_ = admin
	st := newOAuthStub(t)
	st.profile, st.emails = githubStubProfile()
	installOAuthStub(t, "github", st)

	cb := runOAuthFlow(t, ts, "github", "", nil, st)
	if cb.location != "/" {
		t.Fatalf("callback loc: %s", cb.location)
	}
	session := findCookie(cb.cookies, sessionCookie)
	if session == nil {
		t.Fatal("no session cookie after social signup")
	}
	var id, verified, hasPassword int
	var username string
	err := s.db.QueryRow(`SELECT id,email_verified,has_password,username FROM users WHERE email='octo@example.com'`).
		Scan(&id, &verified, &hasPassword, &username)
	if err != nil {
		t.Fatal(err)
	}
	if verified != 1 || hasPassword != 0 || username != "octo_lee" {
		t.Fatalf("social user verified=%d hasPassword=%d username=%s", verified, hasPassword, username)
	}
	// PKCE verifier reached the token endpoint.
	if st.lastForm.Get("code_verifier") == "" || st.lastForm.Get("client_secret") != "github-client-secret" {
		t.Fatalf("token form: %v", st.lastForm)
	}
	// Returning login resolves to the same account, no duplicate.
	cb2 := runOAuthFlow(t, ts, "github", "", nil, st)
	if cb2.location != "/" {
		t.Fatalf("returning callback loc: %s", cb2.location)
	}
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE email='octo@example.com'`).Scan(&count)
	if count != 1 {
		t.Fatalf("duplicate social account created: %d", count)
	}
	// Session works.
	me := oauthGet(t, ts.URL+"/api/me", findCookie(cb2.cookies, sessionCookie))
	if me.status != 200 {
		t.Fatalf("/api/me with social session: %d", me.status)
	}
}

func TestOAuthAutoLinkTrustRules(t *testing.T) {
	s, ts := newTestServer(t)
	existing := signup(t, ts, "octo@example.com", "Existing Octo")
	st := newOAuthStub(t)
	st.profile, st.emails = githubStubProfile()
	installOAuthStub(t, "github", st)

	// Existing account email NOT verified locally: no silent merge.
	cb := runOAuthFlow(t, ts, "github", "", nil, st)
	if !strings.Contains(cb.location, "oauthError=account_exists_link") {
		t.Fatalf("unverified local email loc: %s", cb.location)
	}
	if findCookie(cb.cookies, sessionCookie) != nil {
		t.Fatal("session issued on blocked auto-link")
	}
	var identities int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM oauth_identities`).Scan(&identities)
	if identities != 0 {
		t.Fatal("identity created on blocked auto-link")
	}

	// Once the local email is verified, provider-verified email links.
	if _, err := s.db.Exec(`UPDATE users SET email_verified=1 WHERE id=?`, existing.userID); err != nil {
		t.Fatal(err)
	}
	cb = runOAuthFlow(t, ts, "github", "", nil, st)
	if cb.location != "/" {
		t.Fatalf("verified auto-link loc: %s", cb.location)
	}
	var linkedUser int64
	if err := s.db.QueryRow(`SELECT user_id FROM oauth_identities WHERE provider='github'`).Scan(&linkedUser); err != nil {
		t.Fatal(err)
	}
	if linkedUser != existing.userID {
		t.Fatalf("linked to %d, want existing %d", linkedUser, existing.userID)
	}
}

func TestOAuthFacebookEmailNeverAutoLinks(t *testing.T) {
	s, ts := newTestServer(t)
	existing := signup(t, ts, "fb@example.com", "Fb Existing")
	_, _ = s.db.Exec(`UPDATE users SET email_verified=1 WHERE id=?`, existing.userID)
	st := newOAuthStub(t)
	st.profile = map[string]any{"id": "fb-1", "name": "Fb User", "email": "fb@example.com"}
	installOAuthStub(t, "facebook", st)

	cb := runOAuthFlow(t, ts, "facebook", "", nil, st)
	if !strings.Contains(cb.location, "oauthError=account_exists_link") {
		t.Fatalf("facebook auto-link loc: %s", cb.location)
	}
}

func TestOAuthBadStateAndReplay(t *testing.T) {
	_, ts := newTestServer(t)
	st := newOAuthStub(t)
	st.profile, st.emails = githubStubProfile()
	installOAuthStub(t, "github", st)

	// No state cookie at all.
	cb := oauthGet(t, ts.URL+"/api/auth/oauth/github/callback?code=x&state=whatever")
	if !strings.Contains(cb.location, "oauthError=bad_state") {
		t.Fatalf("no-cookie callback loc: %s", cb.location)
	}
	// Replay: run a full flow, then repeat the same callback.
	start := oauthGet(t, ts.URL+"/api/auth/oauth/github/start")
	loc, _ := url.Parse(start.location)
	state := loc.Query().Get("state")
	cookie := findCookie(start.cookies, oauthStateCook)
	cbURL := ts.URL + "/api/auth/oauth/github/callback?code=stub-code&state=" + url.QueryEscape(state)
	first := oauthGet(t, cbURL, cookie)
	if first.location != "/" {
		t.Fatalf("first callback loc: %s", first.location)
	}
	replay := oauthGet(t, cbURL, cookie)
	if !strings.Contains(replay.location, "oauthError=bad_state") {
		t.Fatalf("replay loc: %s", replay.location)
	}
}

func TestOAuthGoogleIDTokenVerification(t *testing.T) {
	s, ts := newTestServer(t)
	signup(t, ts, "boss2@test.chat", "Boss Two")
	st := newOAuthStub(t)
	installOAuthStub(t, "google", st)

	cb := runOAuthFlow(t, ts, "google", "", nil, st)
	if cb.location != "/" {
		t.Fatalf("google callback loc: %s", cb.location)
	}
	var verified int
	if err := s.db.QueryRow(`SELECT email_verified FROM users WHERE email='gina@gmail.com'`).Scan(&verified); err != nil {
		t.Fatal(err)
	}
	if verified != 1 {
		t.Fatal("google verified email not marked verified")
	}

	// Wrong nonce must fail even with a valid signature.
	st.badNonce = true
	_, _ = s.db.Exec(`DELETE FROM oauth_identities WHERE provider='google'`)
	_, _ = s.db.Exec(`DELETE FROM users WHERE email='gina@gmail.com'`)
	cb = runOAuthFlow(t, ts, "google", "", nil, st)
	if !strings.Contains(cb.location, "oauthError=provider_failed") {
		t.Fatalf("bad nonce loc: %s", cb.location)
	}
}

func TestOAuthLinkUnlinkAndSetPassword(t *testing.T) {
	s, ts := newTestServer(t)
	signup(t, ts, "boss3@test.chat", "Boss Three")
	// Social-only user via X (no email -> placeholder).
	st := newOAuthStub(t)
	st.profile = map[string]any{"data": map[string]any{
		"id": "x-99", "name": "X Person", "username": "x_person",
		"profile_image_url": "https://example.com/x.png",
	}}
	installOAuthStub(t, "x", st)
	cb := runOAuthFlow(t, ts, "x", "", nil, st)
	if cb.location != "/" {
		t.Fatalf("x callback loc: %s", cb.location)
	}
	if st.lastBasic != "x-client-id:x-client-secret" {
		t.Fatalf("x token basic auth: %q", st.lastBasic)
	}
	session := findCookie(cb.cookies, sessionCookie)
	var email string
	var userID int64
	if err := s.db.QueryRow(`SELECT id,email FROM users WHERE username='x_person'`).Scan(&userID, &email); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(email, "@users.kudicircle.qd.je") {
		t.Fatalf("placeholder email: %s", email)
	}

	client := &testClient{t: t, server: ts, cookie: sessionCookie + "=" + session.Value, userID: userID}
	// Cannot unlink the only sign-in method.
	if status, _ := client.do("DELETE", "/api/auth/oauth/x", map[string]any{"password": "mango-tractor-42"}, ""); status != 400 {
		t.Fatalf("unlink only method: %d, want 400", status)
	}
	// Set a first password, then unlink works.
	if status, body := client.do("POST", "/api/auth/set-password",
		map[string]any{"password": "mango-tractor-42", "confirmPassword": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("set-password: %d %v", status, body)
	}
	if status, _ := client.do("DELETE", "/api/auth/oauth/x", map[string]any{"password": "mango-tractor-42"}, ""); status != 200 {
		t.Fatalf("unlink after password: %d", status)
	}
	// Identities list reflects state and never carries secrets.
	status, body := client.do("GET", "/api/auth/oauth/identities", nil, "")
	if status != 200 || body["hasPassword"] != true {
		t.Fatalf("identities: %d %v", status, body)
	}
	if strings.Contains(fmt.Sprint(body), "secret") {
		t.Fatalf("identities leak: %v", body)
	}
}

func TestOAuthLinkToOtherAccountBlocked(t *testing.T) {
	_, ts := newTestServer(t)
	owner := signup(t, ts, "owner@test.chat", "Owner")
	other := signup(t, ts, "other@test.chat", "Other")
	st := newOAuthStub(t)
	st.profile, st.emails = githubStubProfile()
	installOAuthStub(t, "github", st)

	ownerSession := &http.Cookie{Name: sessionCookie, Value: strings.TrimPrefix(owner.cookie, sessionCookie+"=")}
	cb := runOAuthFlow(t, ts, "github", "?mode=link", ownerSession, st)
	if !strings.Contains(cb.location, "oauth=linked") {
		t.Fatalf("link loc: %s", cb.location)
	}
	otherSession := &http.Cookie{Name: sessionCookie, Value: strings.TrimPrefix(other.cookie, sessionCookie+"=")}
	cb = runOAuthFlow(t, ts, "github", "?mode=link", otherSession, st)
	if !strings.Contains(cb.location, "oauthError=already_linked_other") {
		t.Fatalf("link steal loc: %s", cb.location)
	}
}

func TestOAuthTwoFactorGate(t *testing.T) {
	s, ts := newTestServer(t)
	signup(t, ts, "boss4@test.chat", "Boss Four")
	st := newOAuthStub(t)
	st.profile, st.emails = githubStubProfile()
	installOAuthStub(t, "github", st)
	cb := runOAuthFlow(t, ts, "github", "", nil, st)
	if cb.location != "/" {
		t.Fatalf("setup callback loc: %s", cb.location)
	}
	secret := "JBSWY3DPEHPK3PXP" // well-known test secret
	if _, err := s.db.Exec(`UPDATE users SET totp_secret=?,totp_enabled=1,totp_last_counter=-1 WHERE email='octo@example.com'`, secret); err != nil {
		t.Fatal(err)
	}
	// Next social sign-in parks at the 2FA prompt, no session yet.
	cb = runOAuthFlow(t, ts, "github", "", nil, st)
	if !strings.Contains(cb.location, "oauth2fa=1") {
		t.Fatalf("2fa gate loc: %s", cb.location)
	}
	if findCookie(cb.cookies, sessionCookie) != nil {
		t.Fatal("session issued before 2FA")
	}
	pending := findCookie(cb.cookies, oauthPendCook)
	if pending == nil || !pending.HttpOnly {
		t.Fatal("pending cookie missing")
	}
	code, err := totpCodeAt(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/oauth/2fa",
		strings.NewReader(fmt.Sprintf(`{"code":%q}`, code)))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(pending)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("2fa complete: %d %s", resp.StatusCode, raw)
	}
	if findCookie(resp.Cookies(), sessionCookie) == nil {
		t.Fatal("no session after 2FA")
	}
}
