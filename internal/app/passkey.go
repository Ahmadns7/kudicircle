package app

// Passkeys / WebAuthn (fingerprint, face, device PIN/password).
//
// The biometric check happens entirely on the user's device: the
// authenticator (phone, laptop, security key, or a synced passkey
// provider) holds the private key and only releases a signature after
// user verification. No fingerprint, face, PIN or private key ever
// reaches this server — we store only the credential's public key.
//
// Implemented directly on the standard library (no new dependency on
// the small VM): CBOR decoding for attestation objects / COSE keys,
// ES256 + EdDSA + RS256 signature verification. We request
// attestation:"none", so platform passkeys answer with fmt "none";
// packed self-attestation is also accepted. Certificate-chain
// attestation (packed x5c, android-key, tpm, ...) is rejected — it
// would need FIDO metadata validation and adds no user-facing value
// for consumer passkeys.
//
// Security properties:
//   - User verification (UV flag) is required for registration, login
//     and step-up: possession of the device alone is never enough.
//   - Origin binding (anti-phishing): clientDataJSON origin must be
//     exactly https://<rpID> (http://localhost only for local dev),
//     rpIdHash must match, crossOrigin assertions are rejected. A
//     look-alike site cannot replay or harvest a usable assertion.
//   - Challenges are 32 random bytes, stored hashed, single-use,
//     5-minute expiry, bound to purpose + user (login is discoverable
//     so it binds to purpose only).
//   - Discoverable (resident) credentials: passwordless sign-in with
//     no username typed; the returned userHandle must match the
//     credential owner.
//   - Signature counter clone detection when the authenticator
//     provides a counter (synced passkeys report 0 and are exempt).
//   - Registration and deletion require step-up (password, or a fresh
//     TOTP/recovery code when 2FA is on), so a stolen session cannot
//     silently plant a persistent passkey.
//   - Passkey login with UV is multi-factor by itself (device +
//     biometric/PIN), so it satisfies 2FA; password + TOTP/recovery
//     remain as recovery fallback.
//   - A passkey step-up grants a 5-minute server-side confirmation on
//     the current session (sessions.stepup_at), accepted by
//     checkStepUp/stepUp in place of password/TOTP.

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	passkeyChallengeTTL = 5 * time.Minute
	passkeyStepUpTTL    = 5 * time.Minute
	passkeyMaxPerUser   = 10
)

func (s *Server) migratePasskeys() error {
	s.addColumn("users", "webauthn_handle", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("sessions", "stepup_at", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS passkey_credentials(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  credential_id BLOB NOT NULL UNIQUE,
  public_key BLOB NOT NULL,
  alg INTEGER NOT NULL,
  sign_count INTEGER NOT NULL DEFAULT 0,
  transports TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  aaguid TEXT NOT NULL DEFAULT '',
  backup_eligible INTEGER NOT NULL DEFAULT 0,
  backup_state INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  last_used_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_passkey_user ON passkey_credentials(user_id);
CREATE TABLE IF NOT EXISTS webauthn_challenges(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL DEFAULT 0,
  purpose TEXT NOT NULL,
  challenge_hash TEXT NOT NULL UNIQUE,
  rp_id TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_webauthn_challenges_exp ON webauthn_challenges(expires_at);`)
	return err
}

func (s *Server) registerPasskeyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/security/passkeys", s.requireAuth(s.passkeyList))
	mux.HandleFunc("POST /api/security/passkeys/register/options", s.requireAuth(s.passkeyRegisterOptions))
	mux.HandleFunc("POST /api/security/passkeys/register/verify", s.requireAuth(s.passkeyRegisterVerify))
	mux.HandleFunc("POST /api/security/passkeys/{id}/rename", s.requireAuth(s.passkeyRename))
	mux.HandleFunc("POST /api/security/passkeys/{id}/delete", s.requireAuth(s.passkeyDelete))
	mux.HandleFunc("POST /api/security/passkeys/stepup/options", s.requireAuth(s.passkeyStepUpOptions))
	mux.HandleFunc("POST /api/security/passkeys/stepup/verify", s.requireAuth(s.passkeyStepUpVerify))
	mux.HandleFunc("POST /api/auth/passkey/login/options", s.passkeyLoginOptions)
	mux.HandleFunc("POST /api/auth/passkey/login/verify", s.passkeyLoginVerify)
}

// --- relying party / origin ---

// passkeyRPID resolves the WebAuthn RP ID for this request. Passkeys
// are bound to a domain, so the RP must be the host the user is
// actually on; unknown hosts are refused rather than issuing options
// a browser would reject (or worse, binding to the wrong site).
func (s *Server) passkeyRPID(r *http.Request) (string, bool) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if override := strings.ToLower(strings.TrimSpace(os.Getenv("WEBAUTHN_RP_ID"))); override != "" {
		if host == override || strings.HasSuffix(host, "."+override) {
			return override, true
		}
		return "", false
	}
	allowed := map[string]bool{
		"kudicircle.qd.je":       true,
		"kudicircle.duckdns.org": true,
		"localhost":              true,
		"127.0.0.1":              true,
	}
	if v := strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")); v != "" {
		if u, err := url.Parse(v); err == nil && u.Hostname() != "" {
			allowed[strings.ToLower(u.Hostname())] = true
		}
	}
	if allowed[host] {
		return host, true
	}
	// www.<allowed> shares the apex RP ID so one passkey works on both.
	if strings.HasPrefix(host, "www.") && allowed[strings.TrimPrefix(host, "www.")] {
		return strings.TrimPrefix(host, "www."), true
	}
	return "", false
}

func passkeyOriginOK(origin, rpID string) bool {
	if rpID == "localhost" || rpID == "127.0.0.1" {
		u, err := url.Parse(origin)
		return err == nil && u.Scheme == "http" &&
			(u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
	}
	return origin == "https://"+rpID || origin == "https://www."+rpID
}

// --- base64url ---

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func b64urlDecode(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty")
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

// --- challenges ---

func (s *Server) passkeyNewChallenge(userID int64, purpose, rpID string) ([]byte, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	_, _ = s.db.Exec(`DELETE FROM webauthn_challenges WHERE expires_at <= datetime('now')`)
	expires := time.Now().Add(passkeyChallengeTTL).UTC().Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`INSERT INTO webauthn_challenges(user_id,purpose,challenge_hash,rp_id,expires_at)
VALUES(?,?,?,?,?)`, userID, purpose, hashToken("webauthn:"+hex.EncodeToString(raw)), rpID, expires); err != nil {
		return nil, err
	}
	return raw, nil
}

// passkeyConsumeChallenge single-uses a challenge. userID 0 means the
// discoverable-login flow (no user known up front).
func (s *Server) passkeyConsumeChallenge(challenge []byte, userID int64, purpose, rpID string) bool {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM webauthn_challenges
WHERE challenge_hash=? AND user_id=? AND purpose=? AND rp_id=? AND expires_at > datetime('now')`,
		hashToken("webauthn:"+hex.EncodeToString(challenge)), userID, purpose, rpID).Scan(&id)
	if err != nil {
		return false
	}
	res, err := s.db.Exec(`DELETE FROM webauthn_challenges WHERE id=?`, id)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// --- minimal CBOR decoder (attestation objects + COSE keys) ---

type cborDecoder struct {
	data []byte
	pos  int
}

func (d *cborDecoder) readByte() (byte, error) {
	if d.pos >= len(d.data) {
		return 0, errors.New("cbor: unexpected end")
	}
	b := d.data[d.pos]
	d.pos++
	return b, nil
}

func (d *cborDecoder) readN(n int) ([]byte, error) {
	if n < 0 || d.pos+n > len(d.data) {
		return nil, errors.New("cbor: unexpected end")
	}
	b := d.data[d.pos : d.pos+n]
	d.pos += n
	return b, nil
}

func (d *cborDecoder) argument(info byte) (uint64, error) {
	switch {
	case info < 24:
		return uint64(info), nil
	case info == 24:
		b, err := d.readByte()
		return uint64(b), err
	case info == 25:
		b, err := d.readN(2)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint16(b)), nil
	case info == 26:
		b, err := d.readN(4)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint32(b)), nil
	case info == 27:
		b, err := d.readN(8)
		if err != nil {
			return 0, err
		}
		return binary.BigEndian.Uint64(b), nil
	default:
		return 0, fmt.Errorf("cbor: unsupported additional info %d", info)
	}
}

// decode returns uint64 / int64 / []byte / string / []any /
// map[any]any / bool / nil / float64.
func (d *cborDecoder) decode() (any, error) {
	initial, err := d.readByte()
	if err != nil {
		return nil, err
	}
	major, info := initial>>5, initial&0x1f
	switch major {
	case 0:
		n, err := d.argument(info)
		if err != nil {
			return nil, err
		}
		if n <= 1<<62 {
			return int64(n), nil
		}
		return n, nil
	case 1:
		n, err := d.argument(info)
		if err != nil {
			return nil, err
		}
		return -1 - int64(n), nil
	case 2, 3:
		n, err := d.argument(info)
		if err != nil {
			return nil, err
		}
		if n > 1<<20 {
			return nil, errors.New("cbor: string too large")
		}
		b, err := d.readN(int(n))
		if err != nil {
			return nil, err
		}
		if major == 2 {
			return append([]byte(nil), b...), nil
		}
		return string(b), nil
	case 4:
		n, err := d.argument(info)
		if err != nil {
			return nil, err
		}
		if n > 1024 {
			return nil, errors.New("cbor: array too large")
		}
		out := make([]any, 0, n)
		for i := uint64(0); i < n; i++ {
			v, err := d.decode()
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 5:
		n, err := d.argument(info)
		if err != nil {
			return nil, err
		}
		if n > 1024 {
			return nil, errors.New("cbor: map too large")
		}
		out := make(map[any]any, n)
		for i := uint64(0); i < n; i++ {
			k, err := d.decode()
			if err != nil {
				return nil, err
			}
			v, err := d.decode()
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	case 6: // tag: decode and return the tagged value
		if _, err := d.argument(info); err != nil {
			return nil, err
		}
		return d.decode()
	case 7:
		switch info {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22, 23:
			return nil, nil
		case 25:
			b, err := d.readN(2)
			if err != nil {
				return nil, err
			}
			return float64(math.Float32frombits(uint32(binary.BigEndian.Uint16(b)) << 16)), nil
		case 26:
			b, err := d.readN(4)
			if err != nil {
				return nil, err
			}
			return float64(math.Float32frombits(binary.BigEndian.Uint32(b))), nil
		case 27:
			b, err := d.readN(8)
			if err != nil {
				return nil, err
			}
			return math.Float64frombits(binary.BigEndian.Uint64(b)), nil
		default:
			return nil, fmt.Errorf("cbor: unsupported simple value %d", info)
		}
	}
	return nil, errors.New("cbor: invalid major type")
}

func cborDecode(data []byte) (any, int, error) {
	d := &cborDecoder{data: data}
	v, err := d.decode()
	return v, d.pos, err
}

func cborInt(m map[any]any, key int64) (int64, bool) {
	switch v := m[key].(type) {
	case int64:
		return v, true
	case uint64:
		return int64(v), true
	}
	return 0, false
}

func cborBytes(m map[any]any, key int64) ([]byte, bool) {
	b, ok := m[key].([]byte)
	return b, ok
}

// --- COSE public keys ---

// cosePublicKey parses a COSE_Key and returns a stdlib public key.
func cosePublicKey(raw []byte) (crypto.PublicKey, int64, error) {
	v, _, err := cborDecode(raw)
	if err != nil {
		return nil, 0, err
	}
	m, ok := v.(map[any]any)
	if !ok {
		return nil, 0, errors.New("cose: not a map")
	}
	kty, _ := cborInt(m, 1)
	alg, _ := cborInt(m, 3)
	switch kty {
	case 2: // EC2
		crv, _ := cborInt(m, -1)
		x, okX := cborBytes(m, -2)
		y, okY := cborBytes(m, -3)
		if !okX || !okY {
			return nil, 0, errors.New("cose: EC key missing coordinates")
		}
		var curve elliptic.Curve
		switch crv {
		case 1:
			curve = elliptic.P256()
		case 2:
			curve = elliptic.P384()
		case 3:
			curve = elliptic.P521()
		default:
			return nil, 0, fmt.Errorf("cose: unsupported EC curve %d", crv)
		}
		pub := &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if !curve.IsOnCurve(pub.X, pub.Y) {
			return nil, 0, errors.New("cose: EC point not on curve")
		}
		return pub, alg, nil
	case 1: // OKP (Ed25519)
		x, ok := cborBytes(m, -2)
		if !ok || len(x) != ed25519.PublicKeySize {
			return nil, 0, errors.New("cose: bad Ed25519 key")
		}
		return ed25519.PublicKey(append([]byte(nil), x...)), alg, nil
	case 3: // RSA
		n, okN := cborBytes(m, -1)
		e, okE := cborBytes(m, -2)
		if !okN || !okE {
			return nil, 0, errors.New("cose: RSA key missing parameters")
		}
		exp := 0
		for _, b := range e {
			exp = exp<<8 | int(b)
		}
		if exp < 3 || exp > 1<<31-1 {
			return nil, 0, errors.New("cose: bad RSA exponent")
		}
		mod := new(big.Int).SetBytes(n)
		if mod.BitLen() < 2048 {
			return nil, 0, errors.New("cose: RSA key too small")
		}
		return &rsa.PublicKey{N: mod, E: exp}, alg, nil
	}
	return nil, 0, fmt.Errorf("cose: unsupported key type %d", kty)
}

// verifyCOSESignature checks sig over msg (authData || sha256(clientDataJSON)).
func verifyCOSESignature(pub crypto.PublicKey, alg int64, msg, sig []byte) bool {
	switch key := pub.(type) {
	case *ecdsa.PublicKey:
		var parsed struct{ R, S *big.Int }
		if _, err := asn1.Unmarshal(sig, &parsed); err != nil || parsed.R == nil || parsed.S == nil {
			return false
		}
		var hash crypto.Hash
		switch alg {
		case -7:
			hash = crypto.SHA256
		case -35:
			hash = crypto.SHA384
		case -36:
			hash = crypto.SHA512
		default:
			return false
		}
		h := hash.New()
		h.Write(msg)
		return ecdsa.Verify(key, h.Sum(nil), parsed.R, parsed.S)
	case ed25519.PublicKey:
		if alg != -8 {
			return false
		}
		return ed25519.Verify(key, msg, sig)
	case *rsa.PublicKey:
		var hash crypto.Hash
		switch alg {
		case -257:
			hash = crypto.SHA256
		case -258:
			hash = crypto.SHA384
		case -259:
			hash = crypto.SHA512
		default:
			return false
		}
		h := hash.New()
		h.Write(msg)
		return rsa.VerifyPKCS1v15(key, hash, h.Sum(nil), sig) == nil
	}
	return false
}

// --- authenticator data / client data ---

type passkeyAuthData struct {
	raw            []byte
	flags          byte
	signCount      uint32
	aaguid         []byte
	credentialID   []byte
	credentialKey  []byte // raw COSE_Key bytes
	backupEligible bool
	backupState    bool
}

func (a *passkeyAuthData) userPresent() bool  { return a.flags&0x01 != 0 }
func (a *passkeyAuthData) userVerified() bool { return a.flags&0x04 != 0 }

func parseAuthData(raw []byte, rpID string) (*passkeyAuthData, error) {
	if len(raw) < 37 {
		return nil, errors.New("authenticator data too short")
	}
	rpHash := sha256.Sum256([]byte(rpID))
	if !bytes.Equal(raw[:32], rpHash[:]) {
		return nil, errors.New("authenticator data is for a different site")
	}
	a := &passkeyAuthData{
		raw:            raw,
		flags:          raw[32],
		signCount:      binary.BigEndian.Uint32(raw[33:37]),
		backupEligible: raw[32]&0x08 != 0,
		backupState:    raw[32]&0x10 != 0,
	}
	if a.flags&0x40 != 0 { // attested credential data present
		if len(raw) < 37+16+2 {
			return nil, errors.New("attested credential data too short")
		}
		a.aaguid = raw[37:53]
		credLen := int(binary.BigEndian.Uint16(raw[53:55]))
		if credLen == 0 || credLen > 1023 || len(raw) < 55+credLen {
			return nil, errors.New("bad credential id length")
		}
		a.credentialID = raw[55 : 55+credLen]
		rest := raw[55+credLen:]
		_, consumed, err := cborDecode(rest)
		if err != nil {
			return nil, fmt.Errorf("bad credential public key: %w", err)
		}
		a.credentialKey = rest[:consumed]
	}
	return a, nil
}

type passkeyClientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

func parseClientData(raw []byte, wantType, rpID string) (*passkeyClientData, []byte, error) {
	var cd passkeyClientData
	if err := json.Unmarshal(raw, &cd); err != nil {
		return nil, nil, errors.New("bad client data")
	}
	if cd.Type != wantType {
		return nil, nil, errors.New("unexpected ceremony type")
	}
	if cd.CrossOrigin {
		return nil, nil, errors.New("cross-origin passkey use is not allowed")
	}
	if !passkeyOriginOK(cd.Origin, rpID) {
		return nil, nil, errors.New("passkey was used on a different site")
	}
	challenge, err := b64urlDecode(cd.Challenge)
	if err != nil || len(challenge) != 32 {
		return nil, nil, errors.New("bad challenge")
	}
	return &cd, challenge, nil
}

// --- credential payload from the browser ---

type passkeyCredentialPayload struct {
	ID                      string          `json:"id"`
	RawID                   string          `json:"rawId"`
	Type                    string          `json:"type"`
	AuthenticatorAttachment string          `json:"authenticatorAttachment"`
	ClientExtensionResults  json.RawMessage `json:"clientExtensionResults"`
	Response                struct {
		ClientDataJSON     string   `json:"clientDataJSON"`
		AttestationObject  string   `json:"attestationObject"`
		AuthenticatorData  string   `json:"authenticatorData"`
		Signature          string   `json:"signature"`
		UserHandle         string   `json:"userHandle"`
		Transports         []string `json:"transports"`
		PublicKey          string   `json:"publicKey"`
		PublicKeyAlgorithm *int64   `json:"publicKeyAlgorithm"`
	} `json:"response"`
}

func (p *passkeyCredentialPayload) credentialID() ([]byte, error) {
	if p.Type != "public-key" {
		return nil, errors.New("not a passkey credential")
	}
	id, err := b64urlDecode(p.RawID)
	if err != nil || len(id) == 0 || len(id) > 1023 {
		return nil, errors.New("bad credential id")
	}
	return id, nil
}

func cleanTransports(in []string) string {
	allowed := map[string]bool{"usb": true, "nfc": true, "ble": true, "internal": true, "hybrid": true, "smart-card": true}
	var out []string
	for _, t := range in {
		t = strings.ToLower(strings.TrimSpace(t))
		if allowed[t] {
			out = append(out, t)
		}
	}
	return strings.Join(out, ",")
}

// --- shared helpers ---

func (s *Server) passkeyCount(userID int64) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM passkey_credentials WHERE user_id=?`, userID).Scan(&n)
	return n
}

func (s *Server) userHasPassword(userID int64) bool {
	var n int
	if err := s.db.QueryRow(`SELECT has_password FROM users WHERE id=?`, userID).Scan(&n); err != nil {
		return true // column default; fail closed toward requiring password
	}
	return n == 1
}

// passkeyStepUpGate guards passkey registration/deletion: a fresh
// password (or TOTP/recovery code when 2FA is on) is required, or a
// passkey step-up grant from the last few minutes. Social-only
// accounts with neither password nor TOTP must set a password first
// (Getting Started step 5), so a stolen session cannot plant a
// persistent credential.
func (s *Server) passkeyStepUpGate(w http.ResponseWriter, r *http.Request, user *User, password, code string) bool {
	if !s.totpEnabled(user.ID) && !s.userHasPassword(user.ID) && !s.passkeyStepUpFresh(r, user.ID) {
		fail(w, 403, "set a password first (Settings → Security → Password), then add a passkey")
		return false
	}
	// checkStepUp speaks the 403 {stepUpRequired} contract the
	// frontend sheet understands, and accepts a fresh passkey grant.
	return s.checkStepUp(w, r, user, "passkey_manage", password, code)
}

func (s *Server) passkeyUserHandle(userID int64) ([]byte, error) {
	var handle string
	_ = s.db.QueryRow(`SELECT webauthn_handle FROM users WHERE id=?`, userID).Scan(&handle)
	if handle != "" {
		if raw, err := b64urlDecode(handle); err == nil && len(raw) >= 16 {
			return raw, nil
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(`UPDATE users SET webauthn_handle=? WHERE id=?`, b64url(raw), userID); err != nil {
		return nil, err
	}
	return raw, nil
}

type passkeyRow struct {
	ID             int64
	UserID         int64
	CredentialID   []byte
	PublicKey      []byte
	Alg            int64
	SignCount      uint32
	Transports     string
	Name           string
	BackupEligible bool
	BackupState    bool
	CreatedAt      string
	LastUsedAt     string
}

func (s *Server) passkeyRows(userID int64) []passkeyRow {
	rows, err := s.db.Query(`SELECT id,user_id,credential_id,public_key,alg,sign_count,transports,name,backup_eligible,backup_state,created_at,last_used_at
FROM passkey_credentials WHERE user_id=? ORDER BY id`, userID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []passkeyRow
	for rows.Next() {
		var p passkeyRow
		var be, bs int
		if rows.Scan(&p.ID, &p.UserID, &p.CredentialID, &p.PublicKey, &p.Alg, &p.SignCount,
			&p.Transports, &p.Name, &be, &bs, &p.CreatedAt, &p.LastUsedAt) == nil {
			p.BackupEligible, p.BackupState = be == 1, bs == 1
			out = append(out, p)
		}
	}
	return out
}

func passkeyAllowList(rows []passkeyRow) []map[string]any {
	out := []map[string]any{}
	for _, p := range rows {
		entry := map[string]any{"type": "public-key", "id": b64url(p.CredentialID)}
		if p.Transports != "" {
			entry["transports"] = strings.Split(p.Transports, ",")
		}
		out = append(out, entry)
	}
	return out
}

// --- Settings: list / register / rename / delete ---

func (s *Server) passkeyList(w http.ResponseWriter, r *http.Request, user *User) {
	out := []map[string]any{}
	for _, p := range s.passkeyRows(user.ID) {
		out = append(out, map[string]any{
			"id": p.ID, "name": p.Name, "transports": p.Transports,
			"synced": p.BackupState, "backupEligible": p.BackupEligible,
			"createdAt": p.CreatedAt, "lastUsedAt": p.LastUsedAt,
		})
	}
	rpID, supported := s.passkeyRPID(r)
	writeJSON(w, 200, map[string]any{
		"passkeys": out, "supported": supported, "rpId": rpID,
		"maxPasskeys": passkeyMaxPerUser,
	})
}

func (s *Server) passkeyRegisterOptions(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password      string `json:"password"`
		TOTPCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	rpID, ok := s.passkeyRPID(r)
	if !ok {
		fail(w, 400, "passkeys are not available on this address — open https://kudicircle.qd.je")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("passkey-register:%d", user.ID), 20, 15*time.Minute) {
		fail(w, 429, "too many attempts — please wait a few minutes")
		return
	}
	if s.passkeyCount(user.ID) >= passkeyMaxPerUser {
		fail(w, 400, fmt.Sprintf("you already have %d passkeys — remove one first", passkeyMaxPerUser))
		return
	}
	code := in.TOTPCode
	if code == "" {
		code = in.TwoFactorCode
	}
	if !s.passkeyStepUpGate(w, r, user, in.Password, code) {
		return
	}
	handle, err := s.passkeyUserHandle(user.ID)
	if err != nil {
		fail(w, 500, "could not start passkey setup")
		return
	}
	challenge, err := s.passkeyNewChallenge(user.ID, "register", rpID)
	if err != nil {
		fail(w, 500, "could not start passkey setup")
		return
	}
	writeJSON(w, 200, map[string]any{
		"publicKey": map[string]any{
			"challenge": b64url(challenge),
			"rp":        map[string]any{"id": rpID, "name": "KudiCircle"},
			"user": map[string]any{
				"id": b64url(handle), "name": user.Username, "displayName": user.Name,
			},
			"pubKeyCredParams": []map[string]any{
				{"type": "public-key", "alg": -7},   // ES256
				{"type": "public-key", "alg": -8},   // EdDSA
				{"type": "public-key", "alg": -257}, // RS256
			},
			"timeout":            120000,
			"attestation":        "none",
			"excludeCredentials": passkeyAllowList(s.passkeyRows(user.ID)),
			"authenticatorSelection": map[string]any{
				"residentKey":        "required",
				"requireResidentKey": true,
				"userVerification":   "required",
			},
			"extensions": map[string]any{"credProps": true},
		},
	})
}

func (s *Server) passkeyRegisterVerify(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Name       string                   `json:"name"`
		Credential passkeyCredentialPayload `json:"credential"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	rpID, ok := s.passkeyRPID(r)
	if !ok {
		fail(w, 400, "passkeys are not available on this address")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("passkey-register-verify:%d", user.ID), 20, 15*time.Minute) {
		fail(w, 429, "too many attempts — please wait a few minutes")
		return
	}
	credID, err := in.Credential.credentialID()
	if err != nil {
		fail(w, 400, "that passkey response was not valid")
		return
	}
	clientDataRaw, err := b64urlDecode(in.Credential.Response.ClientDataJSON)
	if err != nil {
		fail(w, 400, "that passkey response was not valid")
		return
	}
	_, challenge, err := parseClientData(clientDataRaw, "webauthn.create", rpID)
	if err != nil {
		s.recordSecurityEventReq(r, user.ID, "passkey_register_failed", err.Error())
		fail(w, 400, "that passkey response was not valid for this site")
		return
	}
	if !s.passkeyConsumeChallenge(challenge, user.ID, "register", rpID) {
		fail(w, 400, "passkey setup expired — please try again")
		return
	}
	attRaw, err := b64urlDecode(in.Credential.Response.AttestationObject)
	if err != nil || len(attRaw) > 64<<10 {
		fail(w, 400, "that passkey response was not valid")
		return
	}
	attVal, _, err := cborDecode(attRaw)
	if err != nil {
		fail(w, 400, "that passkey response was not valid")
		return
	}
	att, ok := attVal.(map[any]any)
	if !ok {
		fail(w, 400, "that passkey response was not valid")
		return
	}
	fmtName, _ := att["fmt"].(string)
	authDataRaw, _ := att["authData"].([]byte)
	ad, err := parseAuthData(authDataRaw, rpID)
	if err != nil {
		s.recordSecurityEventReq(r, user.ID, "passkey_register_failed", err.Error())
		fail(w, 400, "that passkey response was not valid for this site")
		return
	}
	if !ad.userPresent() || !ad.userVerified() {
		fail(w, 400, "your device must confirm with fingerprint, face or PIN to create a passkey")
		return
	}
	if len(ad.credentialID) == 0 || !bytes.Equal(ad.credentialID, credID) {
		fail(w, 400, "that passkey response was not valid")
		return
	}
	pub, alg, err := cosePublicKey(ad.credentialKey)
	if err != nil {
		fail(w, 400, "this passkey type is not supported yet")
		return
	}
	clientHash := sha256.Sum256(clientDataRaw)
	switch fmtName {
	case "none":
		// No attestation statement to verify (what we requested).
	case "packed":
		stmt, _ := att["attStmt"].(map[any]any)
		sig, _ := stmt["sig"].([]byte)
		if _, hasX5c := stmt["x5c"]; hasX5c {
			fail(w, 400, "this passkey type is not supported yet — try your phone or computer's built-in passkey")
			return
		}
		msg := append(append([]byte(nil), authDataRaw...), clientHash[:]...)
		if !verifyCOSESignature(pub, alg, msg, sig) {
			fail(w, 400, "that passkey response was not valid")
			return
		}
	default:
		fail(w, 400, "this passkey type is not supported yet — try your phone or computer's built-in passkey")
		return
	}
	if s.passkeyCount(user.ID) >= passkeyMaxPerUser {
		fail(w, 400, fmt.Sprintf("you already have %d passkeys — remove one first", passkeyMaxPerUser))
		return
	}
	name := strings.TrimSpace(in.Name)
	if len(name) > 60 {
		name = name[:60]
	}
	if name == "" {
		name = "Passkey"
	}
	aaguid := ""
	if len(ad.aaguid) == 16 {
		aaguid = hex.EncodeToString(ad.aaguid)
	}
	res, err := s.db.Exec(`INSERT INTO passkey_credentials
(user_id,credential_id,public_key,alg,sign_count,transports,name,aaguid,backup_eligible,backup_state)
VALUES(?,?,?,?,?,?,?,?,?,?)`,
		user.ID, credID, ad.credentialKey, alg, ad.signCount,
		cleanTransports(in.Credential.Response.Transports), name, aaguid,
		boolInt(ad.backupEligible), boolInt(ad.backupState))
	if err != nil {
		fail(w, 409, "that passkey is already registered")
		return
	}
	id, _ := res.LastInsertId()
	s.recordSecurityEventReq(r, user.ID, "passkey_added", name)
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "name": name})
}

func (s *Server) passkeyRename(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 60 {
		fail(w, 400, "give the passkey a short name")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, err := s.db.Exec(`UPDATE passkey_credentials SET name=? WHERE id=? AND user_id=?`, name, id, user.ID)
	if err != nil {
		fail(w, 500, "could not rename passkey")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "passkey not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) passkeyDelete(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Password      string `json:"password"`
		TOTPCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	code := in.TOTPCode
	if code == "" {
		code = in.TwoFactorCode
	}
	if !s.passkeyStepUpGate(w, r, user, in.Password, code) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var name string
	_ = s.db.QueryRow(`SELECT name FROM passkey_credentials WHERE id=? AND user_id=?`, id, user.ID).Scan(&name)
	res, err := s.db.Exec(`DELETE FROM passkey_credentials WHERE id=? AND user_id=?`, id, user.ID)
	if err != nil {
		fail(w, 500, "could not remove passkey")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "passkey not found")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "passkey_removed", name)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- assertion verification (login + step-up) ---

// verifyPasskeyAssertion validates a webauthn.get response against a
// stored credential and updates its sign count / last-used time.
func (s *Server) verifyPasskeyAssertion(cred *passkeyRow, payload *passkeyCredentialPayload, rpID string) error {
	clientDataRaw, err := b64urlDecode(payload.Response.ClientDataJSON)
	if err != nil {
		return errors.New("bad client data")
	}
	if _, _, err := parseClientData(clientDataRaw, "webauthn.get", rpID); err != nil {
		return err
	}
	authDataRaw, err := b64urlDecode(payload.Response.AuthenticatorData)
	if err != nil {
		return errors.New("bad authenticator data")
	}
	ad, err := parseAuthData(authDataRaw, rpID)
	if err != nil {
		return err
	}
	if !ad.userPresent() || !ad.userVerified() {
		return errors.New("device confirmation (fingerprint, face or PIN) is required")
	}
	sig, err := b64urlDecode(payload.Response.Signature)
	if err != nil || len(sig) == 0 {
		return errors.New("bad signature")
	}
	pub, alg, err := cosePublicKey(cred.PublicKey)
	if err != nil {
		return err
	}
	clientHash := sha256.Sum256(clientDataRaw)
	msg := append(append([]byte(nil), authDataRaw...), clientHash[:]...)
	if !verifyCOSESignature(pub, alg, msg, sig) {
		return errors.New("signature did not verify")
	}
	// Clone detection: a counter that goes backwards (when the
	// authenticator maintains one) means the credential was copied.
	if ad.signCount > 0 && cred.SignCount > 0 && ad.signCount <= cred.SignCount {
		return errors.New("passkey counter went backwards")
	}
	_, _ = s.db.Exec(`UPDATE passkey_credentials SET sign_count=?,backup_state=?,last_used_at=datetime('now') WHERE id=?`,
		ad.signCount, boolInt(ad.backupState), cred.ID)
	return nil
}

func (s *Server) passkeyByCredentialID(credID []byte) (*passkeyRow, error) {
	var p passkeyRow
	var be, bs int
	err := s.db.QueryRow(`SELECT id,user_id,credential_id,public_key,alg,sign_count,transports,name,backup_eligible,backup_state,created_at,last_used_at
FROM passkey_credentials WHERE credential_id=?`, credID).
		Scan(&p.ID, &p.UserID, &p.CredentialID, &p.PublicKey, &p.Alg, &p.SignCount,
			&p.Transports, &p.Name, &be, &bs, &p.CreatedAt, &p.LastUsedAt)
	if err != nil {
		return nil, err
	}
	p.BackupEligible, p.BackupState = be == 1, bs == 1
	return &p, nil
}

// --- passwordless sign-in (discoverable credential) ---

func (s *Server) passkeyLoginOptions(w http.ResponseWriter, r *http.Request) {
	rpID, ok := s.passkeyRPID(r)
	if !ok {
		fail(w, 400, "passkeys are not available on this address — open https://kudicircle.qd.je")
		return
	}
	if !s.rateLimitAuth("passkey-login-options:"+s.clientIP(r), 30, 10*time.Minute) {
		fail(w, 429, "too many attempts — please wait a few minutes")
		return
	}
	challenge, err := s.passkeyNewChallenge(0, "login", rpID)
	if err != nil {
		fail(w, 500, "could not start passkey sign-in")
		return
	}
	writeJSON(w, 200, map[string]any{
		"publicKey": map[string]any{
			"challenge":        b64url(challenge),
			"rpId":             rpID,
			"timeout":          120000,
			"userVerification": "required",
			"allowCredentials": []map[string]any{},
		},
	})
}

func (s *Server) passkeyLoginVerify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RememberMe *bool                    `json:"rememberMe"`
		Credential passkeyCredentialPayload `json:"credential"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	rpID, ok := s.passkeyRPID(r)
	if !ok {
		fail(w, 400, "passkeys are not available on this address")
		return
	}
	ip := s.clientIP(r)
	if !s.rateLimitAuth("passkey-login:"+ip, 20, 10*time.Minute) {
		fail(w, 429, "too many attempts — please wait a few minutes")
		return
	}
	credID, err := in.Credential.credentialID()
	if err != nil {
		fail(w, 401, "passkey sign-in did not work — try your password instead")
		return
	}
	clientDataRaw, err := b64urlDecode(in.Credential.Response.ClientDataJSON)
	if err != nil {
		fail(w, 401, "passkey sign-in did not work — try your password instead")
		return
	}
	_, challenge, err := parseClientData(clientDataRaw, "webauthn.get", rpID)
	if err != nil || !s.passkeyConsumeChallenge(challenge, 0, "login", rpID) {
		fail(w, 401, "passkey sign-in expired — please try again")
		return
	}
	cred, err := s.passkeyByCredentialID(credID)
	if err != nil {
		s.recordLoginAttempt("passkey", ip, false)
		fail(w, 401, "that passkey is not registered on KudiCircle — sign in with your password, then add it in Settings → Security")
		return
	}
	// Discoverable flow: if the authenticator returns a user handle it
	// must be the credential owner's.
	if uh := in.Credential.Response.UserHandle; uh != "" {
		handleRaw, herr := b64urlDecode(uh)
		var stored string
		_ = s.db.QueryRow(`SELECT webauthn_handle FROM users WHERE id=?`, cred.UserID).Scan(&stored)
		storedRaw, serr := b64urlDecode(stored)
		if herr != nil || serr != nil || !bytes.Equal(handleRaw, storedRaw) {
			s.recordSecurityEventReq(r, cred.UserID, "login_passkey_failed", "user handle mismatch")
			fail(w, 401, "passkey sign-in did not work — try your password instead")
			return
		}
	}
	if err := s.verifyPasskeyAssertion(cred, &in.Credential, rpID); err != nil {
		s.recordLoginAttempt("passkey", ip, false)
		s.recordSecurityEventReq(r, cred.UserID, "login_passkey_failed", err.Error())
		fail(w, 401, "passkey sign-in did not work — try your password instead")
		return
	}
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users u WHERE u.id=?`, cred.UserID))
	if err != nil {
		fail(w, 500, "could not sign in")
		return
	}
	if u.IsBanned {
		fail(w, 403, "this account is banned")
		return
	}
	if s.accountDeactivated(u.ID) {
		writeJSON(w, 403, map[string]any{"error": "this account is deactivated — sign in with your password to reactivate it", "deactivated": true})
		return
	}
	s.recordLoginAttempt(u.Username, ip, true)
	loginAlert := s.prepareLoginAlert(r, u.ID)
	s.recordSecurityEventReq(r, u.ID, "login_passkey", "Signed in with passkey ("+cred.Name+")")
	anomalies := s.loginAnomalies(r, &u, u.Username, ip)
	_, _ = s.db.Exec(`DELETE FROM login_attempts WHERE identifier=? AND success=0`, u.Username)
	u.Online = true
	_, _ = s.db.Exec(`UPDATE users SET last_seen=datetime('now') WHERE id=?`, u.ID)
	remember := in.RememberMe != nil && *in.RememberMe
	if err := s.startSession(w, r, u.ID, remember); err != nil {
		fail(w, 500, "could not start session")
		return
	}
	s.deliverLoginAlert(r, &u, loginAlert)
	s.reportLoginAnomalies(r, &u, anomalies)
	writeJSON(w, 200, u)
}

// --- passkey step-up (confirm sensitive actions) ---

func (s *Server) passkeyStepUpOptions(w http.ResponseWriter, r *http.Request, user *User) {
	rpID, ok := s.passkeyRPID(r)
	if !ok {
		fail(w, 400, "passkeys are not available on this address")
		return
	}
	rows := s.passkeyRows(user.ID)
	if len(rows) == 0 {
		fail(w, 404, "no passkey on this account yet — add one in Settings → Security")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("passkey-stepup:%d", user.ID), 20, 15*time.Minute) {
		fail(w, 429, "too many attempts — please wait a few minutes")
		return
	}
	challenge, err := s.passkeyNewChallenge(user.ID, "stepup", rpID)
	if err != nil {
		fail(w, 500, "could not start passkey confirmation")
		return
	}
	writeJSON(w, 200, map[string]any{
		"publicKey": map[string]any{
			"challenge":        b64url(challenge),
			"rpId":             rpID,
			"timeout":          120000,
			"userVerification": "required",
			"allowCredentials": passkeyAllowList(rows),
		},
	})
}

func (s *Server) passkeyStepUpVerify(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Credential passkeyCredentialPayload `json:"credential"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	rpID, ok := s.passkeyRPID(r)
	if !ok {
		fail(w, 400, "passkeys are not available on this address")
		return
	}
	if !s.rateLimitAuth(fmt.Sprintf("passkey-stepup-verify:%d", user.ID), 20, 15*time.Minute) {
		fail(w, 429, "too many attempts — please wait a few minutes")
		return
	}
	credID, err := in.Credential.credentialID()
	if err != nil {
		fail(w, 401, "passkey confirmation did not work")
		return
	}
	clientDataRaw, err := b64urlDecode(in.Credential.Response.ClientDataJSON)
	if err != nil {
		fail(w, 401, "passkey confirmation did not work")
		return
	}
	_, challenge, err := parseClientData(clientDataRaw, "webauthn.get", rpID)
	if err != nil || !s.passkeyConsumeChallenge(challenge, user.ID, "stepup", rpID) {
		fail(w, 401, "passkey confirmation expired — please try again")
		return
	}
	cred, err := s.passkeyByCredentialID(credID)
	if err != nil || cred.UserID != user.ID {
		s.recordSecurityEventReq(r, user.ID, "step_up_failed", "passkey: not owner's credential")
		fail(w, 401, "that passkey does not belong to this account")
		return
	}
	if err := s.verifyPasskeyAssertion(cred, &in.Credential, rpID); err != nil {
		s.recordSecurityEventReq(r, user.ID, "step_up_failed", "passkey: "+err.Error())
		fail(w, 401, "passkey confirmation did not work — use your password or authenticator code")
		return
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		fail(w, 401, "sign in again to continue")
		return
	}
	now := time.Now().UTC().Format("2006-01-02 15:04:05")
	if _, err := s.db.Exec(`UPDATE sessions SET stepup_at=? WHERE user_id=? AND token IN (?,?)`,
		now, user.ID, cookie.Value, sessionTokenHash(cookie.Value)); err != nil {
		fail(w, 500, "could not record passkey confirmation")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "step_up_verified", "passkey ("+cred.Name+")")
	writeJSON(w, 200, map[string]any{"ok": true, "validForSeconds": int(passkeyStepUpTTL.Seconds())})
}

// passkeyStepUpFresh reports whether this session confirmed with a
// passkey within the step-up window.
func (s *Server) passkeyStepUpFresh(r *http.Request, userID int64) bool {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return false
	}
	var at string
	err = s.db.QueryRow(`SELECT COALESCE(stepup_at,'') FROM sessions
WHERE user_id=? AND token IN (?,?) AND expires_at > datetime('now')`,
		userID, cookie.Value, sessionTokenHash(cookie.Value)).Scan(&at)
	if err != nil || at == "" {
		return false
	}
	t, err := time.Parse("2006-01-02 15:04:05", at)
	if err != nil {
		return false
	}
	return time.Since(t) < passkeyStepUpTTL && time.Since(t) > -time.Minute
}
