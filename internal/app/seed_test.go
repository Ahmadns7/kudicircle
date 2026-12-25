package app

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func seedCounts(t *testing.T, s *Server) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for name, query := range map[string]string{
		"demoUsers":  `SELECT COUNT(*) FROM users WHERE email LIKE '%@demo.kudicircle.local'`,
		"profiles":   `SELECT COUNT(*) FROM freelancer_profiles`,
		"services":   `SELECT COUNT(*) FROM services`,
		"openJobs":   `SELECT COUNT(*) FROM jobs WHERE status='open'`,
		"posts":      `SELECT COUNT(*) FROM posts`,
		"seedLedger": `SELECT COUNT(*) FROM ledger_transactions WHERE kind='demo_seed_deposit'`,
	} {
		var n int
		if err := s.db.QueryRow(query).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", name, err)
		}
		counts[name] = n
	}
	return counts
}

func demoUserID(t *testing.T, s *Server, username string) int64 {
	t.Helper()
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM users WHERE username=?`, username).Scan(&id); err != nil {
		t.Fatalf("demo user %s: %v", username, err)
	}
	return id
}

// assertBooksBalanced mirrors the admin check-books endpoint: entries sum
// to zero overall and per transaction, stored balances match the ledger,
// and no account except external funding is negative.
func assertBooksBalanced(t *testing.T, s *Server) {
	t.Helper()
	var entrySum int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(amount_kobo),0) FROM ledger_entries`).Scan(&entrySum)
	if entrySum != 0 {
		t.Fatalf("ledger entries sum to %d kobo, want 0", entrySum)
	}
	var unbalanced int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM (SELECT tx_id FROM ledger_entries GROUP BY tx_id HAVING SUM(amount_kobo)<>0)`).Scan(&unbalanced)
	if unbalanced != 0 {
		t.Fatalf("%d ledger transactions do not balance", unbalanced)
	}
	rows, err := s.db.Query(`SELECT a.id,a.balance_kobo,COALESCE((SELECT SUM(e.amount_kobo) FROM ledger_entries e WHERE e.account_id=a.id),0)
		FROM ledger_accounts a`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var stored, computed int64
		if err := rows.Scan(&id, &stored, &computed); err != nil {
			t.Fatal(err)
		}
		if stored != computed {
			t.Fatalf("account %s stored %d but ledger says %d", id, stored, computed)
		}
		if stored < 0 && id != acctExternal {
			t.Fatalf("account %s is negative (%d)", id, stored)
		}
	}
}

func TestSeedDemoIdempotent(t *testing.T) {
	t.Setenv("SEED_DEMO", "")
	s, _ := newTestServer(t)

	first, err := s.seedDemoContent()
	if err != nil {
		t.Fatal(err)
	}
	if first.UsersCreated != 6 || first.UsersSkipped != 0 || first.ProfilesCreated != 5 ||
		first.ServicesCreated != 6 || first.JobsCreated != 4 || first.PostsCreated != 6 ||
		first.WalletsCredited != 6 {
		t.Fatalf("first seed = %s", first)
	}
	want := map[string]int{"demoUsers": 6, "profiles": 5, "services": 6, "openJobs": 4, "posts": 6, "seedLedger": 6}
	if got := seedCounts(t, s); !equalCounts(got, want) {
		t.Fatalf("counts after first seed = %v, want %v", got, want)
	}

	// Wallet balances: gross minus the default 1% deposit fee.
	// Gross total ₦425,000 -> platform fee ₦4,250, external -₦425,000.
	if got := balanceOf(t, s, userAccount(demoUserID(t, s, "demo_zainab"))); got != 19_800_000 {
		t.Fatalf("demo_zainab balance = %d kobo, want 19800000 (₦198,000)", got)
	}
	if got := balanceOf(t, s, acctPlatform); got != 425_000 {
		t.Fatalf("platform balance = %d kobo, want 425000 (₦4,250 fees)", got)
	}
	if got := balanceOf(t, s, acctExternal); got != -42_500_000 {
		t.Fatalf("external balance = %d kobo, want -42500000", got)
	}
	if first.NetCreditedKobo != 42_500_000-425_000 {
		t.Fatalf("net credited = %d, want %d", first.NetCreditedKobo, 42_500_000-425_000)
	}
	balances := map[string]int64{}
	for _, spec := range demoUsers {
		balances[spec.Username] = balanceOf(t, s, userAccount(demoUserID(t, s, spec.Username)))
	}
	assertBooksBalanced(t, s)

	// Demo identity guarantees: labelled, verified, never admin/banned.
	var bad int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE email LIKE '%@demo.kudicircle.local'
		AND (username NOT LIKE 'demo_%' OR name NOT LIKE '%(Demo)' OR email_verified<>1 OR is_admin<>0 OR is_banned<>0)`).Scan(&bad)
	if bad != 0 {
		t.Fatalf("%d demo users violate identity guarantees", bad)
	}

	second, err := s.seedDemoContent()
	if err != nil {
		t.Fatal(err)
	}
	if second.UsersCreated != 0 || second.ProfilesCreated != 0 || second.ServicesCreated != 0 ||
		second.JobsCreated != 0 || second.PostsCreated != 0 || second.WalletsCredited != 0 ||
		second.NetCreditedKobo != 0 || second.UsersSkipped != 0 {
		t.Fatalf("second seed created content: %s", second)
	}
	if got := seedCounts(t, s); !equalCounts(got, want) {
		t.Fatalf("counts after second seed = %v, want %v", got, want)
	}
	for _, spec := range demoUsers {
		if got := balanceOf(t, s, userAccount(demoUserID(t, s, spec.Username))); got != balances[spec.Username] {
			t.Fatalf("%s balance changed on re-seed: %d -> %d (credited twice?)", spec.Username, balances[spec.Username], got)
		}
	}
	assertBooksBalanced(t, s)
}

func equalCounts(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range b {
		if a[k] != v {
			return false
		}
	}
	return true
}

func TestSeedDemoLeavesRealUsersUntouched(t *testing.T) {
	t.Setenv("SEED_DEMO", "")
	s, ts := newTestServer(t)
	real := signup(t, ts, "real@example.com", "Real Person")

	// Two collisions: a real account owning demo_ada's username, and one
	// owning demo_tunde's email under a different username.
	if _, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,email_verified)
		VALUES('ada@real.example','Ada Real','x','demo_ada',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,email_verified)
		VALUES('demo_tunde@demo.kudicircle.local','Tunde Real','x','real_tunde',1)`); err != nil {
		t.Fatal(err)
	}
	type row struct{ email, name, username string }
	snapshot := func(id int64) row {
		var r row
		if err := s.db.QueryRow(`SELECT email,name,username FROM users WHERE id=?`, id).
			Scan(&r.email, &r.name, &r.username); err != nil {
			t.Fatal(err)
		}
		return r
	}
	adaID := demoUserID(t, s, "demo_ada")
	tundeID := demoUserID(t, s, "real_tunde")
	before := map[int64]row{real.userID: snapshot(real.userID), adaID: snapshot(adaID), tundeID: snapshot(tundeID)}

	result, err := s.seedDemoContent()
	if err != nil {
		t.Fatal(err)
	}
	if result.UsersSkipped != 2 || result.UsersCreated != 4 {
		t.Fatalf("seed with collisions = %s, want 4 created / 2 skipped", result)
	}
	for id, want := range before {
		if got := snapshot(id); got != want {
			t.Fatalf("user %d changed by seed: %+v -> %+v", id, want, got)
		}
	}
	// Skipped identities get no profile, services, jobs, posts or wallet.
	var leaked int
	_ = s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM freelancer_profiles WHERE user_id IN (?,?)) +
		(SELECT COUNT(*) FROM services WHERE freelancer_id IN (?,?)) +
		(SELECT COUNT(*) FROM jobs WHERE client_id IN (?,?)) +
		(SELECT COUNT(*) FROM posts WHERE author_id IN (?,?)) +
		(SELECT COUNT(*) FROM ledger_transactions WHERE kind='demo_seed_deposit' AND actor_id IN (?,?))`,
		adaID, tundeID, adaID, tundeID, adaID, tundeID, adaID, tundeID, adaID, tundeID).Scan(&leaked)
	if leaked != 0 {
		t.Fatalf("seed attached %d rows to colliding real accounts", leaked)
	}
	if got := balanceOf(t, s, userAccount(real.userID)); got != 0 {
		t.Fatalf("real user balance = %d, want 0", got)
	}
	assertBooksBalanced(t, s)
}

func TestSeedDemoEnvOnStartup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("WEB_DIR", dir)
	t.Setenv("DEMO_MODE", "")
	t.Setenv("SEED_DEMO", "true")
	for i := 0; i < 2; i++ { // second startup must not duplicate
		s, err := New()
		if err != nil {
			t.Fatal(err)
		}
		if got := seedCounts(t, s)["demoUsers"]; got != 6 {
			t.Fatalf("startup %d: demo users = %d, want 6", i, got)
		}
		if got := seedCounts(t, s)["seedLedger"]; got != 6 {
			t.Fatalf("startup %d: seed ledger txs = %d, want 6", i, got)
		}
		_ = s.db.Close()
	}
}

func TestPublicLanding(t *testing.T) {
	t.Setenv("SEED_DEMO", "")
	s, ts := newTestServer(t)

	get := func() (int, http.Header, string) {
		t.Helper()
		res, err := http.Get(ts.URL + "/api/public/landing") // no auth cookie
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, string(raw)
	}

	// Empty database: zeros and empty arrays, still public.
	status, header, body := get()
	if status != 200 {
		t.Fatalf("landing on empty DB: %d %s", status, body)
	}
	if cc := header.Get("Cache-Control"); cc != "public, max-age=60, stale-while-revalidate=300" {
		t.Fatalf("Cache-Control = %q, want public, max-age=60, stale-while-revalidate=300", cc)
	}
	if !strings.Contains(body, `"freelancers":[]`) || !strings.Contains(body, `"services":[]`) {
		t.Fatalf("empty landing should use [] not null: %s", body)
	}

	if _, err := s.seedDemoContent(); err != nil {
		t.Fatal(err)
	}
	status, _, body = get()
	if status != 200 {
		t.Fatalf("landing: %d %s", status, body)
	}
	if strings.Contains(body, "@") || strings.Contains(body, "demo.kudicircle.local") || strings.Contains(body, `"email"`) {
		t.Fatalf("landing leaks an email address: %s", body)
	}
	var landing landingResponse
	if err := json.Unmarshal([]byte(body), &landing); err != nil {
		t.Fatal(err)
	}
	// Users counts real users only: the 6 demo seeds are excluded.
	if landing.Stats != (landingStats{Users: 0, Freelancers: 5, Services: 6, OpenJobs: 4}) {
		t.Fatalf("stats = %+v, want {0 5 6 4}", landing.Stats)
	}
	if len(landing.Freelancers) != 5 || len(landing.Services) != 6 {
		t.Fatalf("lists = %d freelancers, %d services; want 5 and 6 (limit %d)",
			len(landing.Freelancers), len(landing.Services), landingLimit)
	}

	// Banning a demo freelancer (demo_tunde owns 2 services) removes them
	// and their services from stats and lists.
	if _, err := s.db.Exec(`UPDATE users SET is_banned=1 WHERE username='demo_tunde'`); err != nil {
		t.Fatal(err)
	}
	_, _, body = get()
	landing = landingResponse{}
	if err := json.Unmarshal([]byte(body), &landing); err != nil {
		t.Fatal(err)
	}
	// Users counts real users only: the 6 demo seeds are excluded.
	if landing.Stats != (landingStats{Users: 0, Freelancers: 4, Services: 4, OpenJobs: 4}) {
		t.Fatalf("stats after ban = %+v, want {0 4 4 4}", landing.Stats)
	}
	if strings.Contains(body, "demo_tunde") {
		t.Fatalf("banned freelancer still on landing: %s", body)
	}
}
