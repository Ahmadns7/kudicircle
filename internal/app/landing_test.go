package app

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Test accounts (is_test=1) and deactivated accounts must not appear in
// the public landing stats, freelancer showcase or services, while
// labelled Demo profiles stay visible.
func TestLandingExcludesTestAccounts(t *testing.T) {
	s, ts := newTestServer(t)

	real := signup(t, ts, "real.user@gmail.com", "Real User")
	// Reserved example domain: auto-flagged as a test account at signup.
	throwaway := signup(t, ts, "verify123@example.com", "Verify Test")
	var flagged int
	if err := s.db.QueryRow(`SELECT is_test FROM users WHERE id=?`, throwaway.userID).Scan(&flagged); err != nil || flagged != 1 {
		t.Fatalf("example.com signup is_test=%d err=%v, want 1", flagged, err)
	}
	if err := s.db.QueryRow(`SELECT is_test FROM users WHERE id=?`, real.userID).Scan(&flagged); err != nil || flagged != 0 {
		t.Fatalf("real signup is_test=%d err=%v, want 0", flagged, err)
	}

	// Both get freelancer profiles, an active service and an open job;
	// only the real user's may show publicly.
	for _, c := range []*testClient{real, throwaway} {
		if _, err := s.db.Exec(`INSERT INTO freelancer_profiles(user_id,headline,about,skills_json,availability)
			VALUES(?, 'Headline', 'About', '["Go"]', 'available')`, c.userID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO services(freelancer_id,title,description,price_kobo,delivery_days,status)
			VALUES(?, 'Service', 'Desc', 500000, 3, 'active')`, c.userID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,description,budget_kobo,status)
			VALUES(?, 'Job', 'Desc', 500000, 'open')`, c.userID); err != nil {
			t.Fatal(err)
		}
	}

	res, err := http.Get(ts.URL + "/api/public/landing")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var landing landingResponse
	if err := json.NewDecoder(res.Body).Decode(&landing); err != nil {
		t.Fatal(err)
	}
	if landing.Stats.Users != 1 || landing.Stats.Freelancers != 1 ||
		landing.Stats.Services != 1 || landing.Stats.OpenJobs != 1 {
		t.Fatalf("stats = %+v, want all 1 (test account excluded)", landing.Stats)
	}
	if len(landing.Freelancers) != 1 || landing.Freelancers[0].UserID != real.userID {
		t.Fatalf("showcase = %+v, want only the real user", landing.Freelancers)
	}
	if len(landing.Services) != 1 || landing.Services[0].FreelancerID != real.userID {
		t.Fatalf("services = %+v, want only the real user's", landing.Services)
	}

	// A manually flagged account (e.g. Lee's own test login on a real
	// domain) is excluded the same way.
	if _, err := s.db.Exec(`UPDATE users SET is_test=1 WHERE id=?`, real.userID); err != nil {
		t.Fatal(err)
	}
	res2, err := http.Get(ts.URL + "/api/public/landing")
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	var landing2 landingResponse
	if err := json.NewDecoder(res2.Body).Decode(&landing2); err != nil {
		t.Fatal(err)
	}
	if landing2.Stats.Users != 0 || len(landing2.Freelancers) != 0 || len(landing2.Services) != 0 {
		t.Fatalf("after manual flag: stats=%+v freelancers=%d services=%d, want all zero",
			landing2.Stats, len(landing2.Freelancers), len(landing2.Services))
	}
}
