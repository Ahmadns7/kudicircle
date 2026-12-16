package app

// Admin analytics (Master panel → 📈 Analytics, admin+ only).
//
// Privacy model — aggregate only, no precise tracking:
//   - Page-visit beacons store the page name, an optional user id,
//     coarse geography (country/region/city) and the browser timezone.
//     IP addresses are NEVER stored in analytics_events.
//   - Geography resolution order: (1) trusted-proxy geo headers
//     (CF-IPCountry/CF-Region/CF-IPCity, X-Geo-*) when TRUST_PROXY is
//     on; (2) an operator-configured GEOIP_LOOKUP_URL template
//     (e.g. https://ipapi.co/{ip}/json/) — off by default so user IPs
//     are not sent to a third party unless Lee opts in; only the
//     resulting country/region/city is kept, cached by hashed /24;
//     (3) the user's self-reported profile location; (4) timezone.
//   - Events are pruned after 180 days. Nothing is sold or shared;
//     this is disclosed in About KudiCircle.
//
// Historical activity (DAU/WAU/MAU, heatmap, retention) is derived
// from existing timestamped tables plus new page-visit events, so the
// charts are meaningful from day one. Test/demo accounts are excluded
// from user metrics. All times are shown in Africa/Lagos (WAT, UTC+1).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (s *Server) migrateAnalytics() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS analytics_events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL DEFAULT 0,
  kind TEXT NOT NULL DEFAULT 'page',
  name TEXT NOT NULL,
  country TEXT NOT NULL DEFAULT '',
  region TEXT NOT NULL DEFAULT '',
  city TEXT NOT NULL DEFAULT '',
  timezone TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_analytics_events_created ON analytics_events(created_at);
CREATE INDEX IF NOT EXISTS idx_analytics_events_kind_name ON analytics_events(kind,name,created_at);
CREATE INDEX IF NOT EXISTS idx_analytics_events_user ON analytics_events(user_id,created_at);
DELETE FROM analytics_events WHERE created_at < datetime('now','-180 days');`)
	return err
}

func (s *Server) registerAnalyticsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/analytics/visit", s.analyticsVisit)
	mux.HandleFunc("GET /api/master/analytics", s.requireStaff(staffRoleAdmin, s.masterAnalytics))
}

// realUser excludes test + labelled demo accounts from user metrics.
const realUser = `is_test=0 AND lower(email) NOT LIKE '%@demo.kudicircle.local'`

// activityUnion is every timestamped "user did something" signal.
// Columns: user_id, created_at (UTC text).
const activityUnion = `
SELECT user_id,created_at FROM analytics_events WHERE user_id>0
UNION ALL SELECT author_id,created_at FROM posts
UNION ALL SELECT author_id,created_at FROM comments
UNION ALL SELECT from_id,created_at FROM messages
UNION ALL SELECT author_id,created_at FROM stories
UNION ALL SELECT client_id,created_at FROM jobs
UNION ALL SELECT freelancer_id,created_at FROM services
UNION ALL SELECT freelancer_id,created_at FROM proposals
UNION ALL SELECT client_id,created_at FROM contracts
UNION ALL SELECT freelancer_id,created_at FROM contracts
UNION ALL SELECT seller_id,created_at FROM listings
UNION ALL SELECT follower_id,created_at FROM follows
UNION ALL SELECT user_id,created_at FROM kudi_points_ledger
UNION ALL SELECT user_id,linked_at FROM telegram_links`

var analyticsPageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9/_-]{0,39}$`)
var analyticsTZRe = regexp.MustCompile(`^[A-Za-z_+-]+(/[A-Za-z0-9_+-]+){0,2}$`)

func cleanGeoField(v string, max int) string {
	v = strings.TrimSpace(v)
	if len([]rune(v)) > max {
		v = string([]rune(v)[:max])
	}
	// Strip anything that is not a plausible place-name character.
	var b strings.Builder
	for _, c := range v {
		if c == '<' || c == '>' || c == '"' || c == '\'' || c < 0x20 {
			continue
		}
		b.WriteRune(c)
	}
	return strings.TrimSpace(b.String())
}

var countryNames = map[string]string{
	"NG": "Nigeria", "GH": "Ghana", "KE": "Kenya", "ZA": "South Africa",
	"EG": "Egypt", "MA": "Morocco", "DZ": "Algeria", "TN": "Tunisia",
	"CM": "Cameroon", "CI": "Côte d'Ivoire", "SN": "Senegal", "ML": "Mali",
	"NE": "Niger", "TD": "Chad", "ET": "Ethiopia", "TZ": "Tanzania",
	"UG": "Uganda", "RW": "Rwanda", "AO": "Angola", "ZM": "Zambia",
	"ZW": "Zimbabwe", "MZ": "Mozambique", "GB": "United Kingdom",
	"US": "United States", "CA": "Canada", "DE": "Germany", "FR": "France",
	"NL": "Netherlands", "IE": "Ireland", "AE": "UAE", "SA": "Saudi Arabia",
	"QA": "Qatar", "IN": "India", "PK": "Pakistan", "BD": "Bangladesh",
	"TR": "Türkiye", "XX": "", "T1": "",
}

type geoInfo struct{ Country, Region, City string }

var (
	geoCacheMu sync.Mutex
	geoCache   = map[string]geoInfo{}
)

// geoFromRequest resolves coarse geography without storing the IP.
func (s *Server) geoFromRequest(r *http.Request) geoInfo {
	// Geo headers are only honoured when the operator confirms the
	// proxy sets/strips them (ANALYTICS_GEO_HEADERS=true); otherwise a
	// client could spoof CF-IPCountry through Caddy and skew stats.
	if s.trustProxy && os.Getenv("ANALYTICS_GEO_HEADERS") == "true" {
		country := cleanGeoField(firstHeader(r, "CF-IPCountry", "X-Geo-Country"), 60)
		if len(country) == 2 {
			if name, ok := countryNames[strings.ToUpper(country)]; ok {
				country = name
			}
		}
		g := geoInfo{
			Country: country,
			Region:  cleanGeoField(firstHeader(r, "CF-Region", "X-Geo-Region"), 60),
			City:    cleanGeoField(firstHeader(r, "CF-IPCity", "X-Geo-City"), 60),
		}
		if g.Country != "" || g.City != "" {
			return g
		}
	}
	// Local DB-IP database (geoip_local.go): IP never leaves the VM.
	if g := localGeoLookup(s.clientIP(r)); g.Country != "" || g.City != "" {
		return g
	}
	// Optional operator-configured IP lookup (off by default).
	tmpl := strings.TrimSpace(os.Getenv("GEOIP_LOOKUP_URL"))
	if tmpl == "" || !strings.Contains(tmpl, "{ip}") {
		return geoInfo{}
	}
	ip := s.clientIP(r)
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.IsPrivate() || parsed.IsLoopback() {
		return geoInfo{}
	}
	// Cache by hashed /24 (v4) or /64 (v6): the raw IP is never kept.
	prefix := ip
	if v4 := parsed.To4(); v4 != nil {
		prefix = fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2])
	}
	sum := sha256.Sum256([]byte(prefix))
	key := hex.EncodeToString(sum[:8])
	geoCacheMu.Lock()
	if g, ok := geoCache[key]; ok {
		geoCacheMu.Unlock()
		return g
	}
	geoCacheMu.Unlock()

	lookupURL := strings.ReplaceAll(tmpl, "{ip}", url.PathEscape(ip))
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(lookupURL)
	if err != nil {
		return geoInfo{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return geoInfo{}
	}
	var body struct {
		Country     string `json:"country_name"`
		CountryCode string `json:"country_code"`
		CountryAlt  string `json:"country"`
		Region      string `json:"region"`
		RegionName  string `json:"regionName"`
		City        string `json:"city"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body) != nil {
		return geoInfo{}
	}
	country := body.Country
	if country == "" {
		country = body.CountryAlt
	}
	if len(country) == 2 {
		if name, ok := countryNames[strings.ToUpper(country)]; ok && name != "" {
			country = name
		}
	}
	region := body.Region
	if region == "" {
		region = body.RegionName
	}
	g := geoInfo{
		Country: cleanGeoField(country, 60),
		Region:  cleanGeoField(region, 60),
		City:    cleanGeoField(body.City, 60),
	}
	geoCacheMu.Lock()
	if len(geoCache) > 4096 {
		geoCache = map[string]geoInfo{}
	}
	geoCache[key] = g
	geoCacheMu.Unlock()
	return g
}

func firstHeader(r *http.Request, names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(r.Header.Get(n)); v != "" {
			// URL-decode city headers (Cloudflare encodes spaces).
			if decoded, err := url.QueryUnescape(v); err == nil {
				return decoded
			}
			return v
		}
	}
	return ""
}

// analyticsVisit records one page view (signed-in or anonymous).
// Fire-and-forget from the client; always answers 200 quickly.
func (s *Server) analyticsVisit(w http.ResponseWriter, r *http.Request) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	if !s.rateLimitAuth("analytics-visit:"+s.clientIP(r), 120, time.Minute) {
		fail(w, 429, "too many requests, slow down")
		return
	}
	var in struct {
		Page     string `json:"page"`
		Timezone string `json:"timezone"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	page := strings.ToLower(strings.TrimSpace(in.Page))
	if !analyticsPageRe.MatchString(page) {
		fail(w, 400, "invalid page")
		return
	}
	tz := strings.TrimSpace(in.Timezone)
	if len(tz) > 60 || !analyticsTZRe.MatchString(tz) {
		tz = ""
	}
	var userID int64
	if user, err := s.currentUser(r); err == nil && user != nil && !user.IsBanned {
		userID = user.ID
	}
	// Dedupe rapid repeats (double-mounts, tab flicker).
	var recent int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM analytics_events
		WHERE user_id=? AND kind='page' AND name=?
		  AND created_at > datetime('now','-20 seconds')`, userID, page).Scan(&recent)
	if recent == 0 {
		g := s.geoFromRequest(r)
		_, _ = s.db.Exec(`INSERT INTO analytics_events(user_id,kind,name,country,region,city,timezone)
			VALUES(?,'page',?,?,?,?,?)`, userID, page, g.Country, g.Region, g.City, tz)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- master analytics report ---

type labelCount struct {
	Label string `json:"label"`
	Count int64  `json:"count"`
}

func (s *Server) masterAnalytics(w http.ResponseWriter, r *http.Request, user *User) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days != 7 && days != 30 && days != 90 {
		days = 30
	}
	since := fmt.Sprintf("-%d days", days)
	scalar := func(query string, args ...any) int64 {
		var n int64
		_ = s.db.QueryRow(query, args...).Scan(&n)
		return n
	}
	// Active users in a window (real accounts only).
	activeIn := func(window string) int64 {
		return scalar(`SELECT COUNT(DISTINCT a.user_id) FROM (`+activityUnion+`) a
			JOIN users u ON u.id=a.user_id
			WHERE u.`+realUser+` AND a.created_at >= datetime('now',?)`, window)
	}
	onlineNow := scalar(`SELECT COUNT(*) FROM users WHERE ` + realUser +
		` AND last_seen<>'' AND last_seen > datetime('now','-5 minutes')`)

	// Daily series: signups + active users + page views, WAT dates.
	type dayPoint struct {
		Date      string `json:"date"`
		Signups   int64  `json:"signups"`
		Active    int64  `json:"active"`
		PageViews int64  `json:"pageViews"`
	}
	seriesMap := map[string]*dayPoint{}
	dayOf := func(m map[string]*dayPoint, d string) *dayPoint {
		if m[d] == nil {
			m[d] = &dayPoint{Date: d}
		}
		return m[d]
	}
	if rows, err := s.db.Query(`SELECT date(created_at,'+1 hour'),COUNT(*) FROM users
		WHERE `+realUser+` AND created_at >= datetime('now',?) GROUP BY 1`, since); err == nil {
		for rows.Next() {
			var d string
			var n int64
			if rows.Scan(&d, &n) == nil {
				dayOf(seriesMap, d).Signups = n
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT date(a.created_at,'+1 hour'),COUNT(DISTINCT a.user_id)
		FROM (`+activityUnion+`) a JOIN users u ON u.id=a.user_id
		WHERE u.`+realUser+` AND a.created_at >= datetime('now',?) GROUP BY 1`, since); err == nil {
		for rows.Next() {
			var d string
			var n int64
			if rows.Scan(&d, &n) == nil {
				dayOf(seriesMap, d).Active = n
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT date(created_at,'+1 hour'),COUNT(*) FROM analytics_events
		WHERE kind='page' AND created_at >= datetime('now',?) GROUP BY 1`, since); err == nil {
		for rows.Next() {
			var d string
			var n int64
			if rows.Scan(&d, &n) == nil {
				dayOf(seriesMap, d).PageViews = n
			}
		}
		rows.Close()
	}
	series := []dayPoint{}
	wat := time.FixedZone("WAT", 3600)
	today := time.Now().In(wat).Truncate(24 * time.Hour)
	for i := days - 1; i >= 0; i-- {
		d := today.AddDate(0, 0, -i).Format("2006-01-02")
		if p := seriesMap[d]; p != nil {
			series = append(series, *p)
		} else {
			series = append(series, dayPoint{Date: d})
		}
	}

	// Active-hours heatmap: 7 rows (Mon..Sun) x 24 hours, WAT.
	heatmap := make([][]int64, 7)
	for i := range heatmap {
		heatmap[i] = make([]int64, 24)
	}
	hourTotals := make([]int64, 24)
	if rows, err := s.db.Query(`SELECT CAST(strftime('%w',a.created_at,'+1 hour') AS INTEGER),
		CAST(strftime('%H',a.created_at,'+1 hour') AS INTEGER),COUNT(*)
		FROM (`+activityUnion+`) a JOIN users u ON u.id=a.user_id
		WHERE u.`+realUser+` AND a.created_at >= datetime('now',?) GROUP BY 1,2`, since); err == nil {
		for rows.Next() {
			var dow, hour int
			var n int64
			if rows.Scan(&dow, &hour, &n) == nil && hour >= 0 && hour < 24 {
				row := (dow + 6) % 7 // Sunday=0 -> Monday-first rows
				heatmap[row][hour] += n
				hourTotals[hour] += n
			}
		}
		rows.Close()
	}
	peakHour, peakCount := 0, int64(0)
	for h, n := range hourTotals {
		if n > peakCount {
			peakHour, peakCount = h, n
		}
	}

	// Geography: visit events (IP/proxy geo) + self-reported profile
	// locations + browser timezones. All aggregate counts.
	topLabels := func(query string, args ...any) []labelCount {
		out := []labelCount{}
		if rows, err := s.db.Query(query, args...); err == nil {
			for rows.Next() {
				var lc labelCount
				if rows.Scan(&lc.Label, &lc.Count) == nil && lc.Label != "" {
					out = append(out, lc)
				}
			}
			rows.Close()
		}
		return out
	}
	countries := topLabels(`SELECT country,COUNT(*) FROM analytics_events
		WHERE kind='page' AND country<>'' AND created_at >= datetime('now',?)
		GROUP BY country ORDER BY 2 DESC LIMIT 12`, since)
	regions := topLabels(`SELECT CASE WHEN country<>'' THEN region||', '||country ELSE region END,COUNT(*)
		FROM analytics_events
		WHERE kind='page' AND region<>'' AND created_at >= datetime('now',?)
		GROUP BY 1 ORDER BY 2 DESC LIMIT 12`, since)
	cities := topLabels(`SELECT CASE WHEN country<>'' THEN city||', '||country ELSE city END,COUNT(*)
		FROM analytics_events
		WHERE kind='page' AND city<>'' AND created_at >= datetime('now',?)
		GROUP BY 1 ORDER BY 2 DESC LIMIT 12`, since)
	timezones := topLabels(`SELECT timezone,COUNT(DISTINCT user_id) FROM analytics_events
		WHERE kind='page' AND timezone<>'' AND user_id>0 AND created_at >= datetime('now',?)
		GROUP BY timezone ORDER BY 2 DESC LIMIT 12`, since)
	profileLocations := []labelCount{}
	if rows, err := s.db.Query(`SELECT location FROM users
		WHERE ` + realUser + ` AND TRIM(location)<>''`); err == nil {
		counts := map[string]int64{}
		for rows.Next() {
			var loc string
			if rows.Scan(&loc) == nil {
				loc = cleanGeoField(loc, 80)
				if loc != "" {
					counts[loc]++
				}
			}
		}
		rows.Close()
		for loc, n := range counts {
			profileLocations = append(profileLocations, labelCount{loc, n})
		}
		sort.Slice(profileLocations, func(i, j int) bool {
			if profileLocations[i].Count != profileLocations[j].Count {
				return profileLocations[i].Count > profileLocations[j].Count
			}
			return profileLocations[i].Label < profileLocations[j].Label
		})
		if len(profileLocations) > 12 {
			profileLocations = profileLocations[:12]
		}
	}

	// Retention: returned after day 1 / 7 / 30 (activity strictly
	// after that many days since signup), plus weekly cohorts.
	retention := []map[string]any{}
	for _, d := range []int{1, 7, 30} {
		eligible := scalar(`SELECT COUNT(*) FROM users WHERE `+realUser+
			` AND created_at <= datetime('now',?)`, fmt.Sprintf("-%d days", d))
		returned := scalar(`SELECT COUNT(*) FROM users u WHERE u.`+realUser+`
			AND u.created_at <= datetime('now',?)
			AND EXISTS(SELECT 1 FROM (`+activityUnion+`) a
				WHERE a.user_id=u.id AND a.created_at >= datetime(u.created_at,?))`,
			fmt.Sprintf("-%d days", d), fmt.Sprintf("+%d days", d))
		pct := 0.0
		if eligible > 0 {
			pct = float64(returned) * 100 / float64(eligible)
		}
		retention = append(retention, map[string]any{
			"day": d, "eligible": eligible, "returned": returned, "pct": pct,
		})
	}
	type cohort struct {
		Week     string  `json:"week"`
		Size     int64   `json:"size"`
		Retained int64   `json:"retainedNextWeek"`
		Pct      float64 `json:"pct"`
	}
	cohorts := []cohort{}
	if rows, err := s.db.Query(`SELECT date(u.created_at,'weekday 0','-6 days'),COUNT(*),
		SUM(CASE WHEN EXISTS(SELECT 1 FROM (` + activityUnion + `) a
			WHERE a.user_id=u.id
			  AND a.created_at >= datetime(u.created_at,'+7 days')
			  AND a.created_at < datetime(u.created_at,'+14 days')) THEN 1 ELSE 0 END)
		FROM users u WHERE u.` + realUser + `
		  AND u.created_at >= datetime('now','-56 days')
		GROUP BY 1 ORDER BY 1`); err == nil {
		for rows.Next() {
			var c cohort
			var retained sqlNullInt64
			if rows.Scan(&c.Week, &c.Size, &retained) == nil {
				c.Retained = retained.v
				if c.Size > 0 {
					c.Pct = float64(c.Retained) * 100 / float64(c.Size)
				}
				cohorts = append(cohorts, c)
			}
		}
		rows.Close()
	}

	// Top pages + feature activity in range.
	topPages := topLabels(`SELECT name,COUNT(*) FROM analytics_events
		WHERE kind='page' AND created_at >= datetime('now',?)
		GROUP BY name ORDER BY 2 DESC LIMIT 12`, since)
	featureCounts := []labelCount{}
	features := []struct{ label, query string }{
		{"Posts", `SELECT COUNT(*) FROM posts WHERE created_at >= datetime('now',?)`},
		{"Comments", `SELECT COUNT(*) FROM comments WHERE created_at >= datetime('now',?)`},
		{"Messages", `SELECT COUNT(*) FROM messages WHERE created_at >= datetime('now',?)`},
		{"Stories", `SELECT COUNT(*) FROM stories WHERE created_at >= datetime('now',?)`},
		{"Jobs posted", `SELECT COUNT(*) FROM jobs WHERE created_at >= datetime('now',?)`},
		{"Services listed", `SELECT COUNT(*) FROM services WHERE created_at >= datetime('now',?)`},
		{"Proposals", `SELECT COUNT(*) FROM proposals WHERE created_at >= datetime('now',?)`},
		{"Contracts", `SELECT COUNT(*) FROM contracts WHERE created_at >= datetime('now',?)`},
		{"Market listings", `SELECT COUNT(*) FROM listings WHERE created_at >= datetime('now',?)`},
		{"Groups created", `SELECT COUNT(*) FROM groups WHERE created_at >= datetime('now',?)`},
		{"Fun points events", `SELECT COUNT(*) FROM kudi_points_ledger WHERE created_at >= datetime('now',?)`},
		{"Referrals", `SELECT COUNT(*) FROM referrals WHERE created_at >= datetime('now',?)`},
	}
	for _, f := range features {
		featureCounts = append(featureCounts, labelCount{f.label, scalar(f.query, since)})
	}
	sort.Slice(featureCounts, func(i, j int) bool { return featureCounts[i].Count > featureCounts[j].Count })

	// Work + escrow volume (test mode).
	escrowHeld := scalar(`SELECT COALESCE(SUM(MAX(amount_kobo-COALESCE(released_kobo,0)-COALESCE(refunded_kobo,0),0)),0)
		FROM contracts WHERE status IN (` + escrowHeldStatuses + `)`)
	work := map[string]int64{
		"jobsPosted":       scalar(`SELECT COUNT(*) FROM jobs WHERE created_at >= datetime('now',?)`, since),
		"jobsOpen":         scalar(`SELECT COUNT(*) FROM jobs WHERE status='open'`),
		"servicesActive":   scalar(`SELECT COUNT(*) FROM services WHERE status='active'`),
		"proposals":        scalar(`SELECT COUNT(*) FROM proposals WHERE created_at >= datetime('now',?)`, since),
		"contractsCreated": scalar(`SELECT COUNT(*) FROM contracts WHERE created_at >= datetime('now',?)`, since),
		"contractsDone":    scalar(`SELECT COUNT(*) FROM contracts WHERE status IN ('completed','resolved') AND updated_at >= datetime('now',?)`, since),
		"gmvKobo":          scalar(`SELECT COALESCE(SUM(amount_kobo),0) FROM contracts WHERE created_at >= datetime('now',?) AND status IN ('in_progress','delivered','completed','disputed','resolved')`, since),
		"escrowHeldKobo":   escrowHeld,
		"releasedKobo":     scalar(`SELECT COALESCE(SUM(COALESCE(released_kobo,0)),0) FROM contracts`),
		"refundedKobo":     scalar(`SELECT COALESCE(SUM(COALESCE(refunded_kobo,0)),0) FROM contracts`),
		"disputesOpen":     scalar(`SELECT COUNT(*) FROM contracts WHERE status='disputed'`),
		"platformFeesKobo": s.balance(acctPlatform),
	}

	// Telegram stats.
	telegram := map[string]any{
		"linkedUsers":      scalar(`SELECT COUNT(*) FROM telegram_links`),
		"linkedInRange":    scalar(`SELECT COUNT(*) FROM telegram_links WHERE linked_at >= datetime('now',?)`, since),
		"notificationsOn":  scalar(`SELECT COUNT(*) FROM telegram_links WHERE notifications_enabled=1`),
		"channelFollowers": scalar(`SELECT COUNT(*) FROM telegram_channel_rewards`),
		"channelPosts":     scalar(`SELECT COUNT(*) FROM telegram_channel_posts`),
		"botUpdates":       scalar(`SELECT COUNT(*) FROM telegram_updates WHERE received_at >= datetime('now',?)`, since),
		"outboxSent":       scalar(`SELECT COUNT(*) FROM telegram_outbox WHERE status='sent' AND created_at >= datetime('now',?)`, since),
		"outboxPending":    scalar(`SELECT COUNT(*) FROM telegram_outbox WHERE status='pending'`),
		"welcomedUsers":    scalar(`SELECT COUNT(*) FROM telegram_welcomed`),
	}

	// Recent activity feed (aggregate-safe: who did what kind, no bodies).
	type recentItem struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Username  string `json:"username"`
		CreatedAt string `json:"createdAt"`
	}
	recent := []recentItem{}
	if rows, err := s.db.Query(`SELECT kind,name,username,created_at FROM (
		SELECT 'signup' kind,u.name,u.username,u.created_at FROM users u WHERE u.` + realUser + `
		UNION ALL SELECT 'post',u.name,u.username,p.created_at FROM posts p JOIN users u ON u.id=p.author_id WHERE u.` + realUser + `
		UNION ALL SELECT 'job',u.name,u.username,j.created_at FROM jobs j JOIN users u ON u.id=j.client_id WHERE u.` + realUser + `
		UNION ALL SELECT 'service',u.name,u.username,sv.created_at FROM services sv JOIN users u ON u.id=sv.freelancer_id WHERE u.` + realUser + `
		UNION ALL SELECT 'contract',u.name,u.username,c.created_at FROM contracts c JOIN users u ON u.id=c.client_id WHERE u.` + realUser + `
		UNION ALL SELECT 'listing',u.name,u.username,l.created_at FROM listings l JOIN users u ON u.id=l.seller_id WHERE u.` + realUser + `
		UNION ALL SELECT 'telegram_link',u.name,u.username,t.linked_at FROM telegram_links t JOIN users u ON u.id=t.user_id WHERE u.` + realUser + `
	) ORDER BY created_at DESC LIMIT 20`); err == nil {
		for rows.Next() {
			var it recentItem
			if rows.Scan(&it.Kind, &it.Name, &it.Username, &it.CreatedAt) == nil {
				recent = append(recent, it)
			}
		}
		rows.Close()
	}

	writeJSON(w, 200, map[string]any{
		"days":        days,
		"timezone":    "Africa/Lagos (WAT)",
		"generatedAt": time.Now().UTC().Format(time.RFC3339),
		"users": map[string]any{
			"total":       scalar(`SELECT COUNT(*) FROM users WHERE ` + realUser),
			"onlineNow":   onlineNow,
			"dau":         activeIn("-1 day"),
			"wau":         activeIn("-7 days"),
			"mau":         activeIn("-30 days"),
			"signups7d":   scalar(`SELECT COUNT(*) FROM users WHERE ` + realUser + ` AND created_at >= datetime('now','-7 days')`),
			"signups30d":  scalar(`SELECT COUNT(*) FROM users WHERE ` + realUser + ` AND created_at >= datetime('now','-30 days')`),
			"freelancers": scalar(`SELECT COUNT(*) FROM freelancer_profiles fp JOIN users u ON u.id=fp.user_id WHERE u.` + realUser),
			"verified":    scalar(`SELECT COUNT(*) FROM users WHERE ` + realUser + ` AND email_verified=1`),
		},
		"series":     series,
		"heatmap":    heatmap,
		"hourTotals": hourTotals,
		"peakHour":   peakHour,
		"geography": map[string]any{
			"countries":        countries,
			"regions":          regions,
			"cities":           cities,
			"timezones":        timezones,
			"profileLocations": profileLocations,
			"geoSource":        geoSourceNote(),
		},
		"retention":   retention,
		"cohorts":     cohorts,
		"topPages":    topPages,
		"topFeatures": featureCounts,
		"work":        work,
		"telegram":    telegram,
		"recent":      recent,
		"privacyNote": "Aggregate only. Page visits store page name, coarse country/region/city and timezone — never IP addresses or precise location. Events older than 180 days are deleted. Data is never sold.",
	})
}

type sqlNullInt64 struct{ v int64 }

func (n *sqlNullInt64) Scan(src any) error {
	switch v := src.(type) {
	case int64:
		n.v = v
	case float64:
		n.v = int64(v)
	case nil:
		n.v = 0
	}
	return nil
}

func geoSourceNote() string {
	if localGeoConfigured() {
		return "Country/region/city from a local DB-IP database on the server (IP geolocation by DB-IP); IPs are never stored or sent to a third party."
	}
	if strings.TrimSpace(os.Getenv("GEOIP_LOOKUP_URL")) != "" {
		return "IP geolocation lookup is configured; only country/region/city is stored."
	}
	return "Profile locations and timezones are shown now. To add IP-based country/region/city, set GEOIP_LOOKUP_URL (lookup template) or ANALYTICS_GEO_HEADERS=true (proxy sets geo headers) in the service environment on the VM."
}
