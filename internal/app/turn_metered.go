package app

// Metered Open Relay TURN integration.
//
// When METERED_TURN_APP + METERED_TURN_API_KEY are set (VM-only
// ~/mercureal-chat/turn.env, mode 0600), the server fetches the
// iceServers array from Metered's Get Credential API:
//
//   GET https://<app>.metered.live/api/v1/turn/credentials?apiKey=<key>
//
// and merges it into GET /api/calls/ice-config for signed-in users.
// The credential-scoped apiKey stays server-side (never shipped to
// the browser, never logged); only the resulting TURN
// username/password reach signed-in clients, which is how WebRTC
// TURN credentials are meant to be distributed. Responses are
// cached, validated (scheme allowlist, size caps), and any failure
// falls back to STUN (+ static TURN_* env when set) so calls keep
// working exactly as before. See docs/metered-turn-setup.md.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	meteredTurnCacheTTL   = 10 * time.Minute
	meteredTurnStaleTTL   = time.Hour // serve stale cache this long on fetch errors
	meteredTurnTimeout    = 3 * time.Second
	meteredTurnMaxBody    = 64 << 10
	meteredTurnMaxServers = 12
	meteredTurnMaxURLs    = 12
)

var meteredTurnHTTPClient = &http.Client{Timeout: meteredTurnTimeout}

type meteredTurnCacheEntry struct {
	keyHash   string
	servers   []map[string]any
	fetchedAt time.Time
}

var (
	meteredTurnMu    sync.Mutex
	meteredTurnCache meteredTurnCacheEntry
)

// meteredTurnCredentialsURL builds the Get Credential URL from the
// environment, or returns "" when Metered is not configured.
// METERED_TURN_CREDENTIALS_URL may override the full URL (used by
// tests); it is only honoured for https metered hosts or loopback,
// so a stray env value cannot turn this into an SSRF primitive.
func meteredTurnCredentialsURL() string {
	if override := strings.TrimSpace(os.Getenv("METERED_TURN_CREDENTIALS_URL")); override != "" {
		if meteredTurnURLOK(override) {
			return override
		}
		log.Printf("metered turn: ignoring METERED_TURN_CREDENTIALS_URL (host not allowed)")
		return ""
	}
	app := strings.TrimSpace(os.Getenv("METERED_TURN_APP"))
	apiKey := strings.TrimSpace(os.Getenv("METERED_TURN_API_KEY"))
	if app == "" || apiKey == "" {
		return ""
	}
	// App name becomes a subdomain label; keep it to DNS-label chars.
	for _, c := range app {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			log.Printf("metered turn: ignoring METERED_TURN_APP (invalid characters)")
			return ""
		}
	}
	u := &url.URL{
		Scheme: "https",
		Host:   strings.ToLower(app) + ".metered.live",
		Path:   "/api/v1/turn/credentials",
	}
	q := url.Values{"apiKey": {apiKey}}
	if region := strings.TrimSpace(os.Getenv("METERED_TURN_REGION")); region != "" {
		q.Set("region", region)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func meteredTurnURLOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return u.Scheme == "http" || u.Scheme == "https"
	}
	if host == "localhost" {
		return u.Scheme == "http" || u.Scheme == "https"
	}
	return u.Scheme == "https" &&
		(strings.HasSuffix(host, ".metered.live") || strings.HasSuffix(host, ".metered.ca"))
}

// meteredTurnServers returns validated Metered ICE servers, or nil
// when unconfigured/unreachable. Never logs the URL or apiKey:
// http errors embed the full URL, so only status/class is logged.
func meteredTurnServers() []map[string]any {
	credURL := meteredTurnCredentialsURL()
	if credURL == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(credURL))
	keyHash := hex.EncodeToString(sum[:])

	meteredTurnMu.Lock()
	defer meteredTurnMu.Unlock()
	now := time.Now()
	if meteredTurnCache.keyHash == keyHash &&
		now.Sub(meteredTurnCache.fetchedAt) < meteredTurnCacheTTL {
		return meteredTurnCache.servers
	}

	servers, ok := fetchMeteredTurnServers(credURL)
	if !ok {
		// Stale-if-error: a Metered outage must not break calls.
		if meteredTurnCache.keyHash == keyHash &&
			now.Sub(meteredTurnCache.fetchedAt) < meteredTurnStaleTTL {
			return meteredTurnCache.servers
		}
		return nil
	}
	meteredTurnCache = meteredTurnCacheEntry{
		keyHash: keyHash, servers: servers, fetchedAt: now,
	}
	return servers
}

func fetchMeteredTurnServers(credURL string) ([]map[string]any, bool) {
	req, err := http.NewRequest(http.MethodGet, credURL, nil)
	if err != nil {
		log.Printf("metered turn: bad credentials URL")
		return nil, false
	}
	req.Header.Set("Accept", "application/json")
	resp, err := meteredTurnHTTPClient.Do(req)
	if err != nil {
		log.Printf("metered turn: fetch failed (network/timeout)")
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("metered turn: fetch failed (HTTP %d)", resp.StatusCode)
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, meteredTurnMaxBody+1))
	if err != nil || len(body) > meteredTurnMaxBody {
		log.Printf("metered turn: fetch failed (oversized/unreadable body)")
		return nil, false
	}
	var raw []struct {
		URLs       json.RawMessage `json:"urls"`
		Username   string          `json:"username"`
		Credential string          `json:"credential"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		log.Printf("metered turn: fetch failed (invalid JSON)")
		return nil, false
	}
	servers := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		if len(servers) >= meteredTurnMaxServers {
			break
		}
		urls := meteredTurnValidURLs(entry.URLs)
		if len(urls) == 0 {
			continue
		}
		server := map[string]any{"urls": urls}
		if u := strings.TrimSpace(entry.Username); u != "" && len(u) <= 256 {
			server["username"] = u
		}
		if c := strings.TrimSpace(entry.Credential); c != "" && len(c) <= 512 {
			server["credential"] = c
		}
		servers = append(servers, server)
	}
	if len(servers) == 0 {
		log.Printf("metered turn: fetch returned no usable ICE servers")
		return nil, false
	}
	return servers, true
}

// meteredTurnValidURLs accepts a string or string array and keeps
// only stun/stuns/turn/turns URLs without whitespace/control chars.
func meteredTurnValidURLs(raw json.RawMessage) []string {
	var list []string
	var single string
	if err := json.Unmarshal(raw, &list); err != nil {
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil
		}
		list = []string{single}
	}
	out := make([]string, 0, len(list))
	for _, u := range list {
		if len(out) >= meteredTurnMaxURLs {
			break
		}
		u = strings.TrimSpace(u)
		if u == "" || len(u) > 512 || strings.ContainsAny(u, " \t\r\n") {
			continue
		}
		scheme, _, found := strings.Cut(u, ":")
		if !found {
			continue
		}
		switch strings.ToLower(scheme) {
		case "stun", "stuns", "turn", "turns":
			out = append(out, u)
		}
	}
	return out
}
