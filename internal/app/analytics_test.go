package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMasterAnalyticsAuthAndShape(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signup(t, ts, "admin@test.chat", "Admin")
	user := signup(t, ts, "user@test.chat", "User")

	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("GET", "/api/master/analytics", nil, ""); status != 401 {
		t.Fatalf("anon analytics = %d, want 401", status)
	}
	if status, _ := user.do("GET", "/api/master/analytics", nil, ""); status != 403 {
		t.Fatalf("non-admin analytics = %d, want 403", status)
	}

	// Profile location feeds geography; a post feeds activity.
	if _, err := s.db.Exec(`UPDATE users SET location='Kano, Nigeria' WHERE id=?`, user.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,'hello')`, user.userID); err != nil {
		t.Fatal(err)
	}
	// Page-visit beacon (signed in) + dedupe + invalid page.
	if status, body := user.do("POST", "/api/analytics/visit",
		map[string]any{"page": "jobs", "timezone": "Africa/Lagos"}, ""); status != 200 {
		t.Fatalf("visit beacon = %d %v", status, body)
	}
	if status, _ := user.do("POST", "/api/analytics/visit",
		map[string]any{"page": "jobs", "timezone": "Africa/Lagos"}, ""); status != 200 {
		t.Fatalf("visit dedupe = %d", status)
	}
	if status, _ := user.do("POST", "/api/analytics/visit",
		map[string]any{"page": "../etc/passwd"}, ""); status != 400 {
		t.Fatalf("invalid page = %d, want 400", status)
	}
	var visits int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM analytics_events WHERE name='jobs'`).Scan(&visits)
	if visits != 1 {
		t.Fatalf("deduped visits = %d, want 1", visits)
	}
	// No IP column exists / nothing IP-like is stored.
	var cols string
	rows, err := s.db.Query(`PRAGMA table_info(analytics_events)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt any
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil {
			cols += name + " "
		}
	}
	rows.Close()
	if strings.Contains(cols, " ip") || strings.HasPrefix(cols, "ip ") {
		t.Fatalf("analytics_events must not store IPs: %s", cols)
	}

	status, body := admin.do("GET", "/api/master/analytics?days=30", nil, "")
	if status != 200 {
		t.Fatalf("admin analytics = %d %v", status, body)
	}
	users, ok := body["users"].(map[string]any)
	if !ok || users["total"].(float64) != 2 {
		t.Fatalf("users wrong: %v", body["users"])
	}
	if users["dau"].(float64) < 1 || users["mau"].(float64) < 1 {
		t.Fatalf("dau/mau wrong: %v", users)
	}
	series, ok := body["series"].([]any)
	if !ok || len(series) != 30 {
		t.Fatalf("series len wrong: %v", body["series"])
	}
	heatmap, ok := body["heatmap"].([]any)
	if !ok || len(heatmap) != 7 {
		t.Fatalf("heatmap rows wrong: %v", body["heatmap"])
	}
	for _, row := range heatmap {
		if len(row.([]any)) != 24 {
			t.Fatalf("heatmap cols wrong: %v", row)
		}
	}
	geo, ok := body["geography"].(map[string]any)
	if !ok {
		t.Fatalf("geography missing: %v", body)
	}
	locs := geo["profileLocations"].([]any)
	if len(locs) != 1 || locs[0].(map[string]any)["label"] != "Kano, Nigeria" {
		t.Fatalf("profile locations wrong: %v", locs)
	}
	tzs := geo["timezones"].([]any)
	if len(tzs) != 1 || tzs[0].(map[string]any)["label"] != "Africa/Lagos" {
		t.Fatalf("timezones wrong: %v", tzs)
	}
	pages := body["topPages"].([]any)
	if len(pages) != 1 || pages[0].(map[string]any)["label"] != "jobs" {
		t.Fatalf("topPages wrong: %v", pages)
	}
	for _, key := range []string{"retention", "cohorts", "topFeatures", "work", "telegram", "recent", "privacyNote"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("%s missing in analytics", key)
		}
	}
	// Bad range falls back to 30.
	if status, body := admin.do("GET", "/api/master/analytics?days=999", nil, ""); status != 200 || body["days"].(float64) != 30 {
		t.Fatalf("days fallback wrong: %d %v", status, body["days"])
	}
}

func TestAnalyticsGeoHeaders(t *testing.T) {
	s, _ := newTestServer(t)
	s.trustProxy = true
	t.Setenv("ANALYTICS_GEO_HEADERS", "true")
	req := httptest.NewRequest(http.MethodPost, "/api/analytics/visit", nil)
	req.Header.Set("CF-IPCountry", "NG")
	req.Header.Set("CF-Region", "Kano State")
	req.Header.Set("CF-IPCity", "Kano")
	g := s.geoFromRequest(req)
	if g.Country != "Nigeria" || g.Region != "Kano State" || g.City != "Kano" {
		t.Fatalf("geo headers wrong: %+v", g)
	}
	// Untrusted proxy: headers ignored (spoofable).
	s.trustProxy = false
	t.Setenv("ANALYTICS_GEO_HEADERS", "")
	t.Setenv("GEOIP_LOOKUP_URL", "")
	if g := s.geoFromRequest(req); g.Country != "" {
		t.Fatalf("untrusted geo header accepted: %+v", g)
	}
}
