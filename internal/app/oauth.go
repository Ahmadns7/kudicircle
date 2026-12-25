package app

// Social sign-in (OAuth 2.0 authorization-code flow) for Google, GitHub,
// Facebook and X. Security posture (non-negotiable, same as the rest of
// auth):
//
//   - Client secrets live ONLY in server environment variables
//     (OAUTH_<PROVIDER>_CLIENT_ID / _CLIENT_SECRET). They are never sent
//     to the browser, stored in the database, or shown in the admin UI.
//     A provider with no env keys is simply disabled; the buttons hide.
//   - Every flow uses a single-use, expiring `state` (login-CSRF
//     protection) bound to an HttpOnly cookie AND a server-side flow row,
//     plus PKCE (S256) for every provider. Google additionally uses an
//     OIDC `nonce` and the id_token signature is verified against
//     Google's JWKS (RS256, iss/aud/exp/nonce checked).
//   - Account-linking trust rules: an existing account is auto-linked
//     ONLY when the provider asserts a verified email AND that email is
//     already verified on the KudiCircle account. Otherwise the user
//     must sign in with their password first and link from Settings —
//     this stops account takeover via an unverified local signup or an
//     unverified provider email. Facebook/X emails are never trusted
//     for auto-linking (Facebook does not assert verification in the
//     profile response; X returns no email at all).
//   - Social-only accounts get an unusable random password hash and
//     users.has_password=0, so they can set a password later via the
//     reset flow, and the last remaining sign-in method cannot be
//     unlinked.
//   - 2FA still applies: if TOTP is enabled, a social sign-in parks in
//     a short-lived pending state until the second factor is entered.
//   - Banned/deactivated checks, login alerts, anomaly reporting,
//     security events, referral codes and auto-follow all mirror the
//     password signup/login paths.
//
// Setup guide for the site owner: docs/social-login-setup.md.

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	oauthFlowTTL    = 10 * time.Minute
	oauthPendingTTL = 5 * time.Minute
	oauthStateCook  = "circle_oauth_state"
	oauthPendCook   = "circle_oauth_pending"
)

type oauthProvider struct {
	Key       string // google|github|facebook|x
	Label     string
	AuthURL   string
	TokenURL  string
	UserURL   string // profile endpoint (github/facebook/x)
	EmailsURL string // github only
	JWKSURL   string // google only
	Scope     string
	// BasicAuth sends client credentials as HTTP Basic (X requires it);
	// other providers take them in the form body.
	BasicAuth bool
	// ExtraAuthParams are provider-specific authorize parameters.
	ExtraAuthParams map[string]string
}

var oauthProviders = map[string]*oauthProvider{
	"google": {
		Key: "google", Label: "Google",
		AuthURL:  "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL: "https://oauth2.googleapis.com/token",
		JWKSURL:  "https://www.googleapis.com/oauth2/v3/certs",
		Scope:    "openid email profile",
		ExtraAuthParams: map[string]string{
			"access_type": "online",
			"prompt":      "select_account",
		},
	},
	"github": {
		Key: "github", Label: "GitHub",
		AuthURL:   "https://github.com/login/oauth/authorize",
		TokenURL:  "https://github.com/login/oauth/access_token",
		UserURL:   "https://api.github.com/user",
		EmailsURL: "https://api.github.com/user/emails",
		Scope:     "read:user user:email",
	},
	"facebook": {
		Key: "facebook", Label: "Facebook",
		AuthURL:  "https://www.facebook.com/v21.0/dialog/oauth",
		TokenURL: "https://graph.facebook.com/v21.0/oauth/access_token",
		UserURL:  "https://graph.facebook.com/v21.0/me?fields=id,name,email,picture.type(large)",
		Scope:    "public_profile,email",
	},
	"x": {
		Key: "x", Label: "X",
		AuthURL:   "https://twitter.com/i/oauth2/authorize",
		TokenURL:  "https://api.twitter.com/2/oauth2/token",
		UserURL:   "https://api.twitter.com/2/users/me?user.fields=profile_image_url",
		Scope:     "users.read",
		BasicAuth: true,
	},
}

// oauthProviderOrder is the display order everywhere.
var oauthProviderOrder = []string{"google", "github", "facebook", "x"}

// oauthHTTPClient is a var so tests can point providers at a local stub.
var oauthHTTPClient = &http.Client{Timeout: 15 * time.Second}

func oauthEnvNames(key string) (idName, secretName string) {
	up := strings.ToUpper(key)
	return "OAUTH_" + up + "_CLIENT_ID", "OAUTH_" + up + "_CLIENT_SECRET"
}

func oauthCredentials(key string) (id, secret string, ok bool) {
	idName, secretName := oauthEnvNames(key)
	id = strings.TrimSpace(os.Getenv(idName))
	secret = strings.TrimSpace(os.Getenv(secretName))
	return id, secret, id != "" && secret != ""
}

func (s *Server) migrateOAuth() error {
	s.addColumn("users", "has_password", "INTEGER NOT NULL DEFAULT 1")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS oauth_identities(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  subject TEXT NOT NULL,
  email TEXT NOT NULL DEFAULT '',
  display_name TEXT NOT NULL DEFAULT '',
  avatar_url TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  last_login_at TEXT NOT NULL DEFAULT '',
  UNIQUE(provider, subject),
  UNIQUE(user_id, provider)
);
CREATE TABLE IF NOT EXISTS oauth_flows(
  state_hash TEXT PRIMARY KEY,
  provider TEXT NOT NULL,
  mode TEXT NOT NULL DEFAULT 'login',
  user_id INTEGER NOT NULL DEFAULT 0,
  code_verifier TEXT NOT NULL DEFAULT '',
  nonce TEXT NOT NULL DEFAULT '',
  referral_code TEXT NOT NULL DEFAULT '',
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_oauth_identities_user ON oauth_identities(user_id);`)
	return err
}

func (s *Server) registerOAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/oauth/providers", s.oauthListProviders)
	mux.HandleFunc("GET /api/auth/oauth/{provider}/start", s.oauthStart)
	mux.HandleFunc("GET /api/auth/oauth/{provider}/callback", s.oauthCallback)
	mux.HandleFunc("POST /api/auth/oauth/2fa", s.oauthComplete2FA)
	mux.HandleFunc("GET /api/auth/oauth/identities", s.requireAuth(s.oauthIdentities))
	mux.HandleFunc("DELETE /api/auth/oauth/{provider}", s.requireAuth(s.oauthUnlink))
	mux.HandleFunc("POST /api/auth/set-password", s.requireAuth(s.oauthSetPassword))
	mux.HandleFunc("GET /api/master/oauth", s.requireStaff(staffRoleMaster, s.masterOAuthStatus))
}

func (s *Server) oauthRedirectURI(r *http.Request, provider string) string {
	return s.baseURL(r) + "/api/auth/oauth/" + provider + "/callback"
}

type oauthProviderInfo struct {
	Provider string `json:"provider"`
	Label    string `json:"label"`
	Enabled  bool   `json:"enabled"`
}

// oauthListProviders is public: the sign-in screen only renders buttons
// for providers the owner has configured. No client IDs are exposed.
func (s *Server) oauthListProviders(w http.ResponseWriter, r *http.Request) {
	out := []oauthProviderInfo{}
	for _, key := range oauthProviderOrder {
		_, _, ok := oauthCredentials(key)
		out = append(out, oauthProviderInfo{Provider: key, Label: oauthProviders[key].Label, Enabled: ok})
	}
	writeJSON(w, 200, map[string]any{"providers": out})
}

func oauthRandomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Server) oauthSetCookie(w http.ResponseWriter, r *http.Request, name, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/api/auth/oauth", HttpOnly: true,
		Secure: s.isSecureRequest(r), SameSite: http.SameSiteLaxMode,
		MaxAge: int(ttl.Seconds()),
	})
}

func (s *Server) oauthClearCookie(w http.ResponseWriter, r *http.Request, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: "/api/auth/oauth", HttpOnly: true,
		Secure: s.isSecureRequest(r), SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

// oauthErrorRedirect sends the browser back to the app with a stable
// error code the sign-in screen turns into a friendly message. Details
// never travel in the URL.
func (s *Server) oauthErrorRedirect(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/?oauthError="+url.QueryEscape(code), http.StatusSeeOther)
}

func (s *Server) oauthStart(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("provider")
	p, known := oauthProviders[key]
	if !known {
		s.oauthErrorRedirect(w, r, "unknown_provider")
		return
	}
	if !s.rateLimitAuth("oauth-start:"+s.clientIP(r), 30, 10*time.Minute) {
		s.oauthErrorRedirect(w, r, "rate_limited")
		return
	}
	clientID, _, configured := oauthCredentials(key)
	if !configured {
		s.oauthErrorRedirect(w, r, "not_configured")
		return
	}
	mode := r.URL.Query().Get("mode")
	if mode != "link" {
		mode = "login"
	}
	var linkUserID int64
	if mode == "link" {
		user, err := s.currentUser(r)
		if err != nil {
			s.oauthErrorRedirect(w, r, "link_needs_login")
			return
		}
		linkUserID = user.ID
	}
	state, err := oauthRandomToken()
	if err != nil {
		s.oauthErrorRedirect(w, r, "server")
		return
	}
	verifier, err := oauthRandomToken()
	if err != nil {
		s.oauthErrorRedirect(w, r, "server")
		return
	}
	nonce := ""
	if key == "google" {
		if nonce, err = oauthRandomToken(); err != nil {
			s.oauthErrorRedirect(w, r, "server")
			return
		}
	}
	referral := strings.TrimSpace(r.URL.Query().Get("ref"))
	if len(referral) > 64 {
		referral = referral[:64]
	}
	_, _ = s.db.Exec(`DELETE FROM oauth_flows WHERE expires_at <= datetime('now')`)
	expires := time.Now().Add(oauthFlowTTL).UTC().Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`INSERT INTO oauth_flows(state_hash,provider,mode,user_id,code_verifier,nonce,referral_code,expires_at)
VALUES(?,?,?,?,?,?,?,?)`, hashToken("oauth-state:"+state), key, mode, linkUserID, verifier, nonce, referral, expires); err != nil {
		s.oauthErrorRedirect(w, r, "server")
		return
	}
	s.oauthSetCookie(w, r, oauthStateCook, state, oauthFlowTTL)
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {s.oauthRedirectURI(r, key)},
		"scope":                 {p.Scope},
		"state":                 {state},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	if nonce != "" {
		q.Set("nonce", nonce)
	}
	for k, v := range p.ExtraAuthParams {
		q.Set(k, v)
	}
	http.Redirect(w, r, p.AuthURL+"?"+q.Encode(), http.StatusSeeOther)
}

type oauthFlow struct {
	Provider     string
	Mode         string
	UserID       int64
	CodeVerifier string
	Nonce        string
	ReferralCode string
}

// consumeOAuthFlow validates state against cookie + DB row and deletes
// the row (single-use), so a replayed callback can never succeed.
func (s *Server) consumeOAuthFlow(r *http.Request, provider, state string) (*oauthFlow, bool) {
	cookie, err := r.Cookie(oauthStateCook)
	if err != nil || cookie.Value == "" || state == "" ||
		subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		return nil, false
	}
	var f oauthFlow
	err = s.db.QueryRow(`SELECT provider,mode,user_id,code_verifier,nonce,referral_code
FROM oauth_flows WHERE state_hash=? AND expires_at > datetime('now')`,
		hashToken("oauth-state:"+state)).
		Scan(&f.Provider, &f.Mode, &f.UserID, &f.CodeVerifier, &f.Nonce, &f.ReferralCode)
	if err != nil || f.Provider != provider {
		return nil, false
	}
	res, err := s.db.Exec(`DELETE FROM oauth_flows WHERE state_hash=?`, hashToken("oauth-state:"+state))
	if err != nil {
		return nil, false
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, false
	}
	return &f, true
}

type oauthProfile struct {
	Subject       string
	Email         string
	EmailVerified bool // provider-asserted AND trusted for auto-linking
	Name          string
	UsernameHint  string
	AvatarURL     string
}

func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("provider")
	p, known := oauthProviders[key]
	if !known {
		s.oauthErrorRedirect(w, r, "unknown_provider")
		return
	}
	if !s.rateLimitAuth("oauth-callback:"+s.clientIP(r), 30, 10*time.Minute) {
		s.oauthErrorRedirect(w, r, "rate_limited")
		return
	}
	defer s.oauthClearCookie(w, r, oauthStateCook)
	if r.URL.Query().Get("error") != "" {
		s.oauthErrorRedirect(w, r, "cancelled")
		return
	}
	flow, ok := s.consumeOAuthFlow(r, key, r.URL.Query().Get("state"))
	if !ok {
		s.oauthErrorRedirect(w, r, "bad_state")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		s.oauthErrorRedirect(w, r, "cancelled")
		return
	}
	profile, err := s.oauthExchange(r, p, code, flow)
	if err != nil || profile.Subject == "" {
		s.oauthErrorRedirect(w, r, "provider_failed")
		return
	}
	s.oauthResolve(w, r, p, flow, profile)
}

// --- token exchange + profile fetch ---

func oauthDoJSON(req *http.Request, out any) error {
	resp, err := oauthHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("provider returned %d", resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func (s *Server) oauthExchange(r *http.Request, p *oauthProvider, code string, flow *oauthFlow) (*oauthProfile, error) {
	clientID, clientSecret, configured := oauthCredentials(p.Key)
	if !configured {
		return nil, errors.New("provider not configured")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {s.oauthRedirectURI(r, p.Key)},
		"code_verifier": {flow.CodeVerifier},
	}
	if !p.BasicAuth {
		form.Set("client_id", clientID)
		form.Set("client_secret", clientSecret)
	}
	req, err := http.NewRequest(http.MethodPost, p.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if p.BasicAuth {
		req.SetBasicAuth(clientID, clientSecret)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
		TokenType   string `json:"token_type"`
		Error       string `json:"error"`
	}
	if err := oauthDoJSON(req, &tok); err != nil {
		return nil, err
	}
	if tok.Error != "" || tok.AccessToken == "" {
		return nil, errors.New("token exchange failed")
	}
	switch p.Key {
	case "google":
		return s.oauthGoogleProfile(p, clientID, tok.IDToken, flow.Nonce)
	case "github":
		return s.oauthGitHubProfile(p, tok.AccessToken)
	case "facebook":
		return s.oauthFacebookProfile(p, tok.AccessToken)
	case "x":
		return s.oauthXProfile(p, tok.AccessToken)
	}
	return nil, errors.New("unknown provider")
}

func oauthBearerGet(url, token string, out any) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "KudiCircle")
	return oauthDoJSON(req, out)
}

func (s *Server) oauthGitHubProfile(p *oauthProvider, token string) (*oauthProfile, error) {
	var u struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"name"`
		Email     string `json:"email"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := oauthBearerGet(p.UserURL, token, &u); err != nil {
		return nil, err
	}
	prof := &oauthProfile{
		Subject: strconv.FormatInt(u.ID, 10), Name: u.Name,
		UsernameHint: u.Login, AvatarURL: u.AvatarURL,
	}
	// Only a primary + verified address from /user/emails is trusted;
	// the public profile email alone is not proof of ownership.
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := oauthBearerGet(p.EmailsURL, token, &emails); err == nil {
		for _, e := range emails {
			if e.Primary && e.Verified {
				prof.Email = normalizeEmail(e.Email)
				prof.EmailVerified = true
				break
			}
		}
		if prof.Email == "" {
			for _, e := range emails {
				if e.Verified {
					prof.Email = normalizeEmail(e.Email)
					prof.EmailVerified = true
					break
				}
			}
		}
	}
	if prof.Email == "" && u.Email != "" {
		prof.Email = normalizeEmail(u.Email) // unverified: never auto-links
	}
	return prof, nil
}

func (s *Server) oauthFacebookProfile(p *oauthProvider, token string) (*oauthProfile, error) {
	var u struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Email   string `json:"email"`
		Picture struct {
			Data struct {
				URL string `json:"url"`
			} `json:"data"`
		} `json:"picture"`
	}
	// Graph accepts the token as a query parameter; keep it out of logs
	// by never logging this URL.
	if err := oauthBearerGet(p.UserURL, token, &u); err != nil {
		return nil, err
	}
	return &oauthProfile{
		Subject: u.ID, Name: u.Name, Email: normalizeEmail(u.Email),
		// Facebook does not assert email verification here, so the
		// address is recorded but never trusted for auto-linking.
		EmailVerified: false,
		AvatarURL:     u.Picture.Data.URL,
	}, nil
}

func (s *Server) oauthXProfile(p *oauthProvider, token string) (*oauthProfile, error) {
	var u struct {
		Data struct {
			ID              string `json:"id"`
			Name            string `json:"name"`
			Username        string `json:"username"`
			ProfileImageURL string `json:"profile_image_url"`
		} `json:"data"`
	}
	if err := oauthBearerGet(p.UserURL, token, &u); err != nil {
		return nil, err
	}
	// X returns no email on the standard OAuth2 scopes.
	return &oauthProfile{
		Subject: u.Data.ID, Name: u.Data.Name,
		UsernameHint: u.Data.Username, AvatarURL: u.Data.ProfileImageURL,
	}, nil
}

// --- Google OIDC id_token verification (JWKS, RS256) ---

var (
	googleJWKSmu    sync.Mutex
	googleJWKSCache map[string]*rsa.PublicKey
	googleJWKSAt    time.Time
)

func googlePublicKey(jwksURL, kid string) (*rsa.PublicKey, error) {
	googleJWKSmu.Lock()
	defer googleJWKSmu.Unlock()
	if googleJWKSCache != nil && time.Since(googleJWKSAt) < time.Hour {
		if k, ok := googleJWKSCache[kid]; ok {
			return k, nil
		}
	}
	req, err := http.NewRequest(http.MethodGet, jwksURL, nil)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := oauthDoJSON(req, &doc); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range doc.Keys {
		if k.Kty != "RSA" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		e := 0
		for _, b := range eBytes {
			e = e<<8 | int(b)
		}
		if e == 0 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}
	}
	googleJWKSCache = keys
	googleJWKSAt = time.Now()
	k, ok := keys[kid]
	if !ok {
		return nil, errors.New("unknown signing key")
	}
	return k, nil
}

func (s *Server) oauthGoogleProfile(p *oauthProvider, clientID, idToken, nonce string) (*oauthProfile, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("missing id_token")
	}
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerRaw, &header); err != nil || header.Alg != "RS256" || header.Kid == "" {
		return nil, errors.New("bad id_token header")
	}
	key, err := googlePublicKey(p.JWKSURL, header.Kid)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return nil, errors.New("bad id_token signature")
	}
	claimsRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var c struct {
		Iss           string `json:"iss"`
		Aud           string `json:"aud"`
		Sub           string `json:"sub"`
		Exp           int64  `json:"exp"`
		Nonce         string `json:"nonce"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
		Picture       string `json:"picture"`
	}
	if err := json.Unmarshal(claimsRaw, &c); err != nil {
		return nil, err
	}
	if c.Iss != "https://accounts.google.com" && c.Iss != "accounts.google.com" {
		return nil, errors.New("bad issuer")
	}
	if c.Aud != clientID {
		return nil, errors.New("bad audience")
	}
	if c.Exp <= time.Now().Unix() {
		return nil, errors.New("id_token expired")
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1 {
		return nil, errors.New("bad nonce")
	}
	return &oauthProfile{
		Subject: c.Sub, Name: c.Name, Email: normalizeEmail(c.Email),
		EmailVerified: c.EmailVerified && c.Email != "",
		AvatarURL:     c.Picture,
	}, nil
}

// --- account resolution ---

func oauthCleanAvatar(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 500 || !strings.HasPrefix(raw, "https://") {
		return ""
	}
	return raw
}

func oauthPlaceholderEmail(provider, subject string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(subject) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteRune(c)
		}
	}
	return "oauth-" + provider + "-" + b.String() + "@users.kudicircle.qd.je"
}

func (s *Server) oauthLinkIdentity(userID int64, p *oauthProvider, prof *oauthProfile) error {
	_, err := s.db.Exec(`INSERT INTO oauth_identities(user_id,provider,subject,email,display_name,avatar_url,last_login_at)
VALUES(?,?,?,?,?,?,datetime('now'))
ON CONFLICT(provider,subject) DO UPDATE SET email=excluded.email,
  display_name=excluded.display_name, avatar_url=excluded.avatar_url,
  last_login_at=datetime('now')`,
		userID, p.Key, prof.Subject, prof.Email, prof.Name, oauthCleanAvatar(prof.AvatarURL))
	return err
}

// oauthResolve turns a verified provider profile into a session (or a
// link), applying the trust rules documented at the top of this file.
func (s *Server) oauthResolve(w http.ResponseWriter, r *http.Request, p *oauthProvider, flow *oauthFlow, prof *oauthProfile) {
	var identityUserID int64
	err := s.db.QueryRow(`SELECT user_id FROM oauth_identities WHERE provider=? AND subject=?`,
		p.Key, prof.Subject).Scan(&identityUserID)
	identityFound := err == nil

	if flow.Mode == "link" {
		if identityFound && identityUserID != flow.UserID {
			s.oauthErrorRedirect(w, r, "already_linked_other")
			return
		}
		var existingSubject string
		if err := s.db.QueryRow(`SELECT subject FROM oauth_identities WHERE user_id=? AND provider=?`,
			flow.UserID, p.Key).Scan(&existingSubject); err == nil && existingSubject != prof.Subject {
			s.oauthErrorRedirect(w, r, "provider_already_linked")
			return
		}
		if err := s.oauthLinkIdentity(flow.UserID, p, prof); err != nil {
			s.oauthErrorRedirect(w, r, "server")
			return
		}
		s.recordSecurityEventReq(r, flow.UserID, "oauth_linked", p.Label+" account linked")
		http.Redirect(w, r, "/?oauth=linked&provider="+p.Key, http.StatusSeeOther)
		return
	}

	if identityFound {
		_ = s.oauthLinkIdentity(identityUserID, p, prof) // refresh profile snapshot
		s.oauthSignIn(w, r, p, identityUserID)
		return
	}

	// No identity yet. Auto-link only on a provider-verified email that
	// is already verified on the existing KudiCircle account.
	if prof.Email != "" && validEmail(prof.Email) {
		var existingID int64
		var existingVerified int
		err := s.db.QueryRow(`SELECT id,email_verified FROM users WHERE lower(trim(email))=?`,
			prof.Email).Scan(&existingID, &existingVerified)
		if err == nil {
			if prof.EmailVerified && existingVerified == 1 {
				if err := s.oauthLinkIdentity(existingID, p, prof); err != nil {
					s.oauthErrorRedirect(w, r, "server")
					return
				}
				s.recordSecurityEventReq(r, existingID, "oauth_linked", p.Label+" account linked via verified email")
				s.oauthSignIn(w, r, p, existingID)
				return
			}
			// An account with this email exists but the trust bar is not
			// met: never merge silently.
			s.oauthErrorRedirect(w, r, "account_exists_link")
			return
		}
	}

	userID, err := s.oauthCreateUser(r, p, flow, prof)
	if err != nil {
		s.oauthErrorRedirect(w, r, "server")
		return
	}
	s.oauthSignIn(w, r, p, userID)
}

func (s *Server) oauthCreateUser(r *http.Request, p *oauthProvider, flow *oauthFlow, prof *oauthProfile) (int64, error) {
	email := prof.Email
	verified := 0
	if email == "" || !validEmail(email) {
		email = oauthPlaceholderEmail(p.Key, prof.Subject)
	} else if prof.EmailVerified {
		verified = 1
	}
	name := strings.TrimSpace(prof.Name)
	if name == "" {
		name = strings.TrimSpace(prof.UsernameHint)
	}
	if name == "" {
		name = "KudiCircle member"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	hint := prof.UsernameHint
	if hint == "" && prof.Email != "" {
		hint = strings.SplitN(prof.Email, "@", 2)[0]
	}
	if hint == "" {
		hint = name
	}
	username := s.uniqueUsername(sanitizeUsername(hint), 0)
	if s.usernameGuardProblem(username, 0) != "" {
		username = s.uniqueUsername(sanitizeUsername("member_"+hint), 0)
	}
	// Unusable random password: social-only until the user sets one.
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return 0, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(raw)), bcrypt.DefaultCost)
	if err != nil {
		return 0, err
	}
	// Same first-account-admin guard as password signup (single INSERT).
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,is_admin,username,last_seen,email_verified,is_test,has_password,avatar_url)
SELECT ?,?,?,(SELECT CASE WHEN COUNT(*)=0 THEN 1 ELSE 0 END FROM users),?,datetime('now'),?,?,0,?`,
		email, name, string(hash), username, verified, boolToInt(isTestEmail(email)), oauthCleanAvatar(prof.AvatarURL))
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if err := s.oauthLinkIdentity(id, p, prof); err != nil {
		return 0, err
	}
	s.recordAccountSignals(id, r)
	s.applyReferralCode(id, name, flow.ReferralCode)
	s.autoFollowOnSignup(id, name)
	_, _ = s.ensureReferralCode(id)
	s.recordSecurityEventReq(r, id, "oauth_signup", "Account created with "+p.Label)
	s.checkOpsSignupMilestone()
	if verified == 0 && prof.Email != "" && validEmail(prof.Email) {
		if token, err := s.issueAuthToken(id, "verify", verifyTTL); err == nil {
			sendAuthEmail(prof.Email, "Verify your KudiCircle email", s.baseURL(r)+"/?verify="+token)
		}
	}
	return id, nil
}

// oauthSignIn finishes a social login: banned/deactivated checks, 2FA
// gate, login alert/anomaly handling, then the session cookie.
func (s *Server) oauthSignIn(w http.ResponseWriter, r *http.Request, p *oauthProvider, userID int64) {
	var banned int
	var email, name string
	if err := s.db.QueryRow(`SELECT is_banned,email,name FROM users WHERE id=?`, userID).
		Scan(&banned, &email, &name); err != nil {
		s.oauthErrorRedirect(w, r, "server")
		return
	}
	if banned == 1 {
		s.oauthErrorRedirect(w, r, "banned")
		return
	}
	if s.accountDeactivated(userID) {
		s.oauthErrorRedirect(w, r, "deactivated")
		return
	}
	if s.totpEnabled(userID) {
		token, err := oauthRandomToken()
		if err != nil {
			s.oauthErrorRedirect(w, r, "server")
			return
		}
		expires := time.Now().Add(oauthPendingTTL).UTC().Format("2006-01-02 15:04:05")
		if _, err := s.db.Exec(`INSERT INTO auth_tokens(user_id,kind,token_hash,expires_at) VALUES(?,?,?,?)`,
			userID, "oauth_2fa", hashToken("oauth_2fa:"+token), expires); err != nil {
			s.oauthErrorRedirect(w, r, "server")
			return
		}
		s.oauthSetCookie(w, r, oauthPendCook, token, oauthPendingTTL)
		http.Redirect(w, r, "/?oauth2fa=1&provider="+p.Key, http.StatusSeeOther)
		return
	}
	s.oauthFinishSignIn(w, r, p, userID, email, name)
}

func (s *Server) oauthFinishSignIn(w http.ResponseWriter, r *http.Request, p *oauthProvider, userID int64, email, name string) {
	loginAlert := s.prepareLoginAlert(r, userID)
	s.recordSecurityEventReq(r, userID, "login_oauth", "Signed in with "+p.Label)
	u := &User{ID: userID, Email: email, Name: name}
	anomalies := s.loginAnomalies(r, u, email, s.clientIP(r))
	_, _ = s.db.Exec(`UPDATE users SET last_seen=datetime('now') WHERE id=?`, userID)
	if err := s.startSession(w, r, userID, true); err != nil {
		s.oauthErrorRedirect(w, r, "server")
		return
	}
	s.deliverLoginAlert(r, u, loginAlert)
	s.reportLoginAnomalies(r, u, anomalies)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// oauthComplete2FA accepts the authenticator/recovery code for a social
// sign-in parked by oauthSignIn. The pending token is single-use and
// bound to an HttpOnly cookie; wrong codes are throttled like logins.
func (s *Server) oauthComplete2FA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.rateLimitAuth("oauth-2fa:"+s.clientIP(r), 10, 15*time.Minute) {
		fail(w, 429, "too many attempts — please wait and sign in again")
		return
	}
	cookie, err := r.Cookie(oauthPendCook)
	if err != nil || cookie.Value == "" {
		fail(w, 401, "this sign-in expired — please try again")
		return
	}
	var tokenID, userID int64
	err = s.db.QueryRow(`SELECT id,user_id FROM auth_tokens
WHERE kind='oauth_2fa' AND token_hash=? AND used_at='' AND expires_at > datetime('now')`,
		hashToken("oauth_2fa:"+cookie.Value)).Scan(&tokenID, &userID)
	if err != nil {
		fail(w, 401, "this sign-in expired — please try again")
		return
	}
	if !s.verifySecondFactor(userID, in.Code) {
		s.recordSecurityEventReq(r, userID, "login_2fa_failed", "second-factor check failed (social sign-in)")
		fail(w, 401, "that code was not correct — try again")
		return
	}
	res, err := s.db.Exec(`UPDATE auth_tokens SET used_at=datetime('now') WHERE id=? AND used_at=''`, tokenID)
	if err != nil {
		fail(w, 500, "could not sign in")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		fail(w, 401, "this sign-in expired — please try again")
		return
	}
	s.oauthClearCookie(w, r, oauthPendCook)
	var banned int
	var email, name string
	if err := s.db.QueryRow(`SELECT is_banned,email,name FROM users WHERE id=?`, userID).
		Scan(&banned, &email, &name); err != nil || banned == 1 || s.accountDeactivated(userID) {
		fail(w, 403, "this account cannot sign in")
		return
	}
	loginAlert := s.prepareLoginAlert(r, userID)
	s.recordSecurityEventReq(r, userID, "login_oauth", "Signed in with social account (2FA)")
	u := &User{ID: userID, Email: email, Name: name}
	anomalies := s.loginAnomalies(r, u, email, s.clientIP(r))
	_, _ = s.db.Exec(`UPDATE users SET last_seen=datetime('now') WHERE id=?`, userID)
	if err := s.startSession(w, r, userID, true); err != nil {
		fail(w, 500, "could not start session")
		return
	}
	s.deliverLoginAlert(r, u, loginAlert)
	s.reportLoginAnomalies(r, u, anomalies)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- connected accounts (Settings) ---

type oauthIdentityInfo struct {
	Provider    string `json:"provider"`
	Label       string `json:"label"`
	Enabled     bool   `json:"enabled"`
	Linked      bool   `json:"linked"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	LinkedAt    string `json:"linkedAt,omitempty"`
}

func (s *Server) oauthIdentities(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT provider,email,display_name,created_at FROM oauth_identities WHERE user_id=?`, user.ID)
	if err != nil {
		fail(w, 500, "could not load connected accounts")
		return
	}
	defer rows.Close()
	linked := map[string]*oauthIdentityInfo{}
	for rows.Next() {
		var provider, email, displayName, createdAt string
		if rows.Scan(&provider, &email, &displayName, &createdAt) == nil {
			linked[provider] = &oauthIdentityInfo{
				Provider: provider, Linked: true, Email: email,
				DisplayName: displayName, LinkedAt: createdAt,
			}
		}
	}
	out := []oauthIdentityInfo{}
	for _, key := range oauthProviderOrder {
		_, _, configured := oauthCredentials(key)
		info := oauthIdentityInfo{Provider: key, Label: oauthProviders[key].Label, Enabled: configured}
		if l, ok := linked[key]; ok {
			info.Linked, info.Email, info.DisplayName, info.LinkedAt = true, l.Email, l.DisplayName, l.LinkedAt
		}
		out = append(out, info)
	}
	var hasPassword int
	_ = s.db.QueryRow(`SELECT has_password FROM users WHERE id=?`, user.ID).Scan(&hasPassword)
	writeJSON(w, 200, map[string]any{
		"providers":   out,
		"hasPassword": hasPassword == 1,
	})
}

func (s *Server) oauthUnlink(w http.ResponseWriter, r *http.Request, user *User) {
	key := r.PathValue("provider")
	p, known := oauthProviders[key]
	if !known {
		fail(w, 404, "unknown provider")
		return
	}
	var in struct {
		Password string `json:"password"`
		TOTPCode string `json:"totpCode"`
		Code     string `json:"code"`
	}
	_ = readJSON(r, &in) // body optional; step-up below enforces credentials
	if in.TOTPCode == "" {
		in.TOTPCode = in.Code
	}
	var hasPassword, identityCount int
	_ = s.db.QueryRow(`SELECT has_password FROM users WHERE id=?`, user.ID).Scan(&hasPassword)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM oauth_identities WHERE user_id=?`, user.ID).Scan(&identityCount)
	if hasPassword == 0 && identityCount <= 1 {
		fail(w, 400, "this is your only sign-in method — set a password first, then unlink")
		return
	}
	if !s.checkStepUp(w, r, user, "oauth_unlink", in.Password, in.TOTPCode) {
		return
	}
	res, err := s.db.Exec(`DELETE FROM oauth_identities WHERE user_id=? AND provider=?`, user.ID, key)
	if err != nil {
		fail(w, 500, "could not unlink")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "that account is not linked")
		return
	}
	s.revokeOtherSessions(r, user.ID)
	s.recordSecurityEventReq(r, user.ID, "oauth_unlinked", p.Label+" account unlinked; other sessions revoked")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// masterOAuthStatus is the admin config view: which providers are live,
// the exact callback URL to paste into each provider console, and the
// env var names to set. Secret values are never exposed.
func (s *Server) masterOAuthStatus(w http.ResponseWriter, r *http.Request, user *User) {
	type providerStatus struct {
		Provider    string `json:"provider"`
		Label       string `json:"label"`
		Configured  bool   `json:"configured"`
		CallbackURL string `json:"callbackUrl"`
		ClientIDEnv string `json:"clientIdEnv"`
		SecretEnv   string `json:"secretEnv"`
		LinkedCount int    `json:"linkedCount"`
		SetupGuide  string `json:"setupGuide"`
	}
	out := []providerStatus{}
	for _, key := range oauthProviderOrder {
		_, _, configured := oauthCredentials(key)
		idEnv, secretEnv := oauthEnvNames(key)
		var count int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM oauth_identities WHERE provider=?`, key).Scan(&count)
		out = append(out, providerStatus{
			Provider: key, Label: oauthProviders[key].Label, Configured: configured,
			CallbackURL: s.oauthRedirectURI(r, key),
			ClientIDEnv: idEnv, SecretEnv: secretEnv, LinkedCount: count,
			SetupGuide: "docs/social-login-setup.md",
		})
	}
	writeJSON(w, 200, map[string]any{"providers": out})
}

// oauthSetPassword lets a social-only account (has_password=0) set its
// first password while signed in, so password sign-in, step-up checks
// and unlinking become available. Accounts that already have a password
// must use the normal change-password flow (current password required).
func (s *Server) oauthSetPassword(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirmPassword"`
		TwoFactorCode   string `json:"twoFactorCode"`
		TOTPCode        string `json:"totpCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("set-password:%d", user.ID), 5, time.Hour) ||
		!s.rateLimitAuth("set-password-ip:"+s.clientIP(r), 10, time.Hour) {
		fail(w, 429, "too many attempts, please try later")
		return
	}
	var hasPassword int
	_ = s.db.QueryRow(`SELECT has_password FROM users WHERE id=?`, user.ID).Scan(&hasPassword)
	if hasPassword == 1 {
		fail(w, 400, "you already have a password — use change password instead")
		return
	}
	if in.ConfirmPassword == "" || in.ConfirmPassword != in.Password {
		fail(w, 400, "passwords do not match")
		return
	}
	if msg := passwordProblem(in.Password, user.Email, user.Username); msg != "" {
		fail(w, 400, msg)
		return
	}
	code := in.TwoFactorCode
	if code == "" {
		code = in.TOTPCode
	}
	if !s.checkTOTPIfEnabled(w, r, user, "password_set", code) {
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		fail(w, 500, "could not set password")
		return
	}
	res, err := s.db.Exec(`UPDATE users SET password_hash=?,has_password=1,password_changed_at=datetime('now') WHERE id=? AND has_password=0`,
		string(hash), user.ID)
	if err != nil {
		fail(w, 500, "could not set password")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		fail(w, 400, "you already have a password — use change password instead")
		return
	}
	// A hijacked social session must not silently keep other devices:
	// revoke other sessions and any outstanding reset/verify links.
	s.revokeOtherSessions(r, user.ID)
	s.invalidateAuthTokens(user.ID)
	s.recordSecurityEventReq(r, user.ID, "password_set", "First password set on social account; other sessions signed out")
	writeJSON(w, 200, map[string]any{"ok": true, "hasPassword": true,
		"message": "Password set — you can now sign in with your email or username too. Other devices have been signed out."})
}
