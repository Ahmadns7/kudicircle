package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func resetMeteredTurnCache() {
	meteredTurnMu.Lock()
	meteredTurnCache = meteredTurnCacheEntry{}
	meteredTurnMu.Unlock()
}

func TestMeteredTurnServersFetchValidateCache(t *testing.T) {
	resetMeteredTurnCache()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Query().Get("apiKey") != "test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"urls":"stun:stun.relay.metered.ca:80"},
			{"urls":["turn:global.relay.metered.ca:80","turn:global.relay.metered.ca:80?transport=tcp","turns:global.relay.metered.ca:443?transport=tcp","https://evil.example/x","turn:bad host:80"],"username":"u1","credential":"p1"},
			{"urls":[]},
			{"urls":"javascript:alert(1)"}
		]`))
	}))
	defer srv.Close()

	t.Setenv("METERED_TURN_CREDENTIALS_URL", srv.URL+"/api/v1/turn/credentials?apiKey=test-key")
	servers := meteredTurnServers()
	if len(servers) != 2 {
		t.Fatalf("servers = %v, want 2 entries", servers)
	}
	turn, _ := servers[1]["urls"].([]string)
	if len(turn) != 3 || servers[1]["username"] != "u1" || servers[1]["credential"] != "p1" {
		t.Fatalf("turn entry = %v", servers[1])
	}
	// Second call served from cache.
	_ = meteredTurnServers()
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1 (cached)", hits.Load())
	}
}

func TestMeteredTurnServersFallbacks(t *testing.T) {
	resetMeteredTurnCache()
	// Unconfigured -> nil (STUN-only behaviour preserved).
	t.Setenv("METERED_TURN_CREDENTIALS_URL", "")
	t.Setenv("METERED_TURN_APP", "")
	t.Setenv("METERED_TURN_API_KEY", "")
	if got := meteredTurnServers(); got != nil {
		t.Fatalf("unconfigured = %v, want nil", got)
	}
	// Non-Metered override host is refused (SSRF guard).
	t.Setenv("METERED_TURN_CREDENTIALS_URL", "https://evil.example/api/v1/turn/credentials?apiKey=x")
	if got := meteredTurnServers(); got != nil {
		t.Fatalf("evil override = %v, want nil", got)
	}
	// Upstream error -> nil, no panic.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("METERED_TURN_CREDENTIALS_URL", srv.URL+"/?apiKey=x")
	if got := meteredTurnServers(); got != nil {
		t.Fatalf("upstream 500 = %v, want nil", got)
	}
	// App-name form builds the documented Metered URL.
	t.Setenv("METERED_TURN_CREDENTIALS_URL", "")
	t.Setenv("METERED_TURN_APP", "KudiCircle")
	t.Setenv("METERED_TURN_API_KEY", "k e y")
	u := meteredTurnCredentialsURL()
	if !strings.HasPrefix(u, "https://kudicircle.metered.live/api/v1/turn/credentials?apiKey=k+e+y") {
		t.Fatalf("credentials URL = %q", u)
	}
	// Invalid app name refused.
	t.Setenv("METERED_TURN_APP", "evil.example.com")
	if got := meteredTurnCredentialsURL(); got != "" {
		t.Fatalf("invalid app = %q, want empty", got)
	}
}

func TestMeteredTurnStaleIfError(t *testing.T) {
	resetMeteredTurnCache()
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`[{"urls":"turn:global.relay.metered.ca:80","username":"u","credential":"p"}]`))
	}))
	defer srv.Close()
	t.Setenv("METERED_TURN_CREDENTIALS_URL", srv.URL+"/?apiKey=x")
	if got := meteredTurnServers(); len(got) != 1 {
		t.Fatalf("first fetch = %v", got)
	}
	// Expire the fresh TTL, then fail upstream: stale copy is served.
	meteredTurnMu.Lock()
	meteredTurnCache.fetchedAt = time.Now().Add(-meteredTurnCacheTTL - time.Minute)
	meteredTurnMu.Unlock()
	fail.Store(true)
	if got := meteredTurnServers(); len(got) != 1 {
		t.Fatalf("stale fetch = %v, want cached entry", got)
	}
}
