package app

// Batch B tests. The coordinator wires migrateDiscovery() +
// registerDiscoveryRoutes() into migrate()/Handler(); until then these
// tests mount the discovery routes on their own mux sharing the same
// server/DB (sessions created via the main handler still authenticate).

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func discSetup(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s, ts := newTestServer(t)
	if err := s.migrateDiscovery(); err != nil {
		t.Fatal(err)
	}
	// Idempotent: a second run must not fail.
	if err := s.migrateDiscovery(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.registerDiscoveryRoutes(mux)
	disc := httptest.NewServer(mux)
	t.Cleanup(disc.Close)
	_ = ts
	return s, disc
}

// discClient re-points a signed-up client at the discovery mux.
func discClient(c *testClient, disc *httptest.Server) *testClient {
	return &testClient{t: c.t, server: disc, cookie: c.cookie, userID: c.userID}
}

func discSignup(t *testing.T, s *Server, disc *httptest.Server, email, name string) *testClient {
	t.Helper()
	// Sign up through the main handler (captcha etc.), then reuse cookie.
	main := httptest.NewServer(s.Handler())
	t.Cleanup(main.Close)
	return discClient(signup(t, main, email, name), disc)
}

func discMakeFreelancer(t *testing.T, s *Server, userID int64, headline string, skills []string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO freelancer_profiles(user_id,headline,about,skills_json,availability)
		VALUES(?,?,?,?,'available')
		ON CONFLICT(user_id) DO UPDATE SET headline=excluded.headline,about=excluded.about,
		 skills_json=excluded.skills_json`,
		userID, headline, "I do careful, reliable work for clients everywhere.",
		skillsJSON(skills)); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryExtrasCompletenessAndPrivacy(t *testing.T) {
	s, disc := discSetup(t)
	ada := discSignup(t, s, disc, "ada@example.com", "Ada Designer")
	bola := discSignup(t, s, disc, "bola@example.com", "Bola Client")
	discMakeFreelancer(t, s, ada.userID, "Brand designer", []string{"Logo Design", "Branding", "Figma"})

	// Unauthenticated is rejected.
	anon := &testClient{t: t, server: disc}
	if status, _ := anon.do("GET", "/api/discovery/me/completeness", nil, ""); status != 401 {
		t.Fatalf("anon completeness: %d", status)
	}

	// Invalid timezone / availability / next-available rejected.
	for _, payload := range []map[string]any{
		{"timezone": "Not/AZone"},
		{"availability": "sleeping"},
		{"nextAvailable": "2020-01-01"},
		{"languages": []string{"x"}},
		{"viewPrivacy": "invisible"},
	} {
		if status, body := ada.do("PUT", "/api/discovery/me/profile-extras", payload, ""); status != 400 {
			t.Fatalf("invalid extras %v: %d %v", payload, status, body)
		}
	}

	status, body := ada.do("PUT", "/api/discovery/me/profile-extras", map[string]any{
		"availability": "busy", "nextAvailable": "2999-01-01",
		"languages": []string{"English", "Yoruba", "english"},
		"timezone":  "Africa/Lagos", "viewPrivacy": "anonymous",
	}, "")
	// nextAvailable >1y out must fail; retry with a near date.
	if status != 400 {
		t.Fatalf("far nextAvailable should fail: %d %v", status, body)
	}
	status, body = ada.do("PUT", "/api/discovery/me/profile-extras", map[string]any{
		"availability": "busy", "languages": []string{"English", "Yoruba", "english"},
		"timezone": "Africa/Lagos", "viewPrivacy": "anonymous",
	}, "")
	if status != 200 {
		t.Fatalf("put extras: %d %v", status, body)
	}
	if body["timezone"] != "Africa/Lagos" || body["localTime"] == "" || body["utcOffset"] != "+01:00" {
		t.Fatalf("extras timezone/localtime: %v", body)
	}
	if langs := body["languages"].([]any); len(langs) != 2 {
		t.Fatalf("languages dedupe: %v", langs)
	}
	// Other users see extras but not the view-privacy setting.
	status, body = bola.do("GET", fmt.Sprintf("/api/discovery/users/%d/profile-extras", ada.userID), nil, "")
	if status != 200 || body["availability"] != "busy" {
		t.Fatalf("other extras: %d %v", status, body)
	}
	if _, leaked := body["viewPrivacy"]; leaked {
		t.Fatalf("viewPrivacy leaked to other user: %v", body)
	}

	// Completeness: headline/about/skills/languages/timezone/availability earned.
	status, body = ada.do("GET", "/api/discovery/me/completeness", nil, "")
	if status != 200 {
		t.Fatalf("completeness: %d %v", status, body)
	}
	score := int(body["score"].(float64))
	if score < 40 || score > 100 {
		t.Fatalf("completeness score implausible: %d %v", score, body)
	}
	items := body["items"].([]any)
	if len(items) != 14 {
		t.Fatalf("checklist items: %d", len(items))
	}
	total := 0
	for _, raw := range items {
		total += int(raw.(map[string]any)["points"].(float64))
	}
	if total != 100 {
		t.Fatalf("checklist points sum %d, want 100", total)
	}
}

func TestDiscoveryEndorsementsRecommendationsPinsViews(t *testing.T) {
	s, disc := discSetup(t)
	ada := discSignup(t, s, disc, "ada2@example.com", "Ada Two")
	bola := discSignup(t, s, disc, "bola2@example.com", "Bola Two")
	chidi := discSignup(t, s, disc, "chidi2@example.com", "Chidi Two")
	discMakeFreelancer(t, s, ada.userID, "React developer", []string{"React", "TypeScript", "Web Design"})

	// Portfolio item owned by Ada.
	res, err := s.db.Exec(`INSERT INTO portfolio_items(user_id,title,description,sort) VALUES(?,?,?,0)`,
		ada.userID, "Shop site", "A storefront")
	if err != nil {
		t.Fatal(err)
	}
	portfolioID, _ := res.LastInsertId()

	// Endorsements: self + off-profile skill rejected, valid + dedupe ok.
	if status, _ := ada.do("POST", fmt.Sprintf("/api/discovery/users/%d/endorsements", ada.userID),
		map[string]any{"skill": "React"}, ""); status != 400 {
		t.Fatalf("self endorse: %d", status)
	}
	if status, _ := bola.do("POST", fmt.Sprintf("/api/discovery/users/%d/endorsements", ada.userID),
		map[string]any{"skill": "Cooking"}, ""); status != 400 {
		t.Fatalf("off-profile endorse: %d", status)
	}
	for i := 0; i < 2; i++ {
		if status, body := bola.do("POST", fmt.Sprintf("/api/discovery/users/%d/endorsements", ada.userID),
			map[string]any{"skill": "react"}, ""); status != 200 {
			t.Fatalf("endorse: %d %v", status, body)
		}
	}
	status, body := chidi.do("GET", fmt.Sprintf("/api/discovery/users/%d/endorsements", ada.userID), nil, "")
	if status != 200 || int(body["total"].(float64)) != 1 {
		t.Fatalf("endorsements list/dedupe: %d %v", status, body)
	}
	if status, _ := bola.do("DELETE", fmt.Sprintf("/api/discovery/users/%d/endorsements?skill=React", ada.userID), nil, ""); status != 200 {
		t.Fatalf("unendorse: %d", status)
	}
	_, body = ada.do("GET", fmt.Sprintf("/api/discovery/users/%d/endorsements", ada.userID), nil, "")
	if int(body["total"].(float64)) != 0 {
		t.Fatalf("endorsement not removed: %v", body)
	}

	// Recommendations: request -> write (fulfils) -> hide -> authz.
	if status, body := ada.do("POST", "/api/discovery/recommendations/request",
		map[string]any{"fromUserId": bola.userID, "message": "Please?"}, ""); status != 201 {
		t.Fatalf("request rec: %d %v", status, body)
	}
	if status, _ := ada.do("POST", "/api/discovery/recommendations/request",
		map[string]any{"fromUserId": bola.userID}, ""); status != 409 {
		t.Fatalf("duplicate request: %d", status)
	}
	_, body = bola.do("GET", "/api/discovery/me/recommendations", nil, "")
	if len(body["requestsToWrite"].([]any)) != 1 {
		t.Fatalf("requestsToWrite: %v", body)
	}
	// Requested rows are not public.
	_, body = chidi.do("GET", fmt.Sprintf("/api/discovery/users/%d/recommendations", ada.userID), nil, "")
	if len(body["recommendations"].([]any)) != 0 {
		t.Fatalf("requested rec leaked: %v", body)
	}
	if status, _ := bola.do("POST", fmt.Sprintf("/api/discovery/users/%d/recommendations", ada.userID),
		map[string]any{"body": "short"}, ""); status != 400 {
		t.Fatalf("short rec: %d", status)
	}
	if status, body := bola.do("POST", fmt.Sprintf("/api/discovery/users/%d/recommendations", ada.userID),
		map[string]any{"body": "Ada rebuilt our shop and sales followed."}, ""); status != 201 {
		t.Fatalf("write rec: %d %v", status, body)
	}
	_, body = chidi.do("GET", fmt.Sprintf("/api/discovery/users/%d/recommendations", ada.userID), nil, "")
	recs := body["recommendations"].([]any)
	if len(recs) != 1 {
		t.Fatalf("visible recs: %v", body)
	}
	recID := int64(recs[0].(map[string]any)["id"].(float64))
	// Third party cannot hide; subject can, then it disappears publicly.
	if status, _ := chidi.do("PATCH", fmt.Sprintf("/api/discovery/recommendations/%d", recID),
		map[string]any{"hidden": true}, ""); status != 403 {
		t.Fatalf("third-party hide: %d", status)
	}
	if status, _ := ada.do("PATCH", fmt.Sprintf("/api/discovery/recommendations/%d", recID),
		map[string]any{"hidden": true}, ""); status != 200 {
		t.Fatalf("subject hide: %d", status)
	}
	_, body = chidi.do("GET", fmt.Sprintf("/api/discovery/users/%d/recommendations", ada.userID), nil, "")
	if len(body["recommendations"].([]any)) != 0 {
		t.Fatalf("hidden rec still public: %v", body)
	}

	// Portfolio pins: only own items, max 6.
	if status, _ := bola.do("PUT", "/api/discovery/me/portfolio-pins",
		map[string]any{"portfolioItemIds": []int64{portfolioID}}, ""); status != 400 {
		t.Fatalf("pin other's item: %d", status)
	}
	if status, body := ada.do("PUT", "/api/discovery/me/portfolio-pins",
		map[string]any{"portfolioItemIds": []int64{portfolioID}}, ""); status != 200 ||
		len(body["pinned"].([]any)) != 1 {
		t.Fatalf("pin own: %d %v", status, body)
	}
	_, body = bola.do("GET", fmt.Sprintf("/api/discovery/users/%d/portfolio-pins", ada.userID), nil, "")
	if len(body["pinned"].([]any)) != 1 {
		t.Fatalf("public pins: %v", body)
	}

	// Views: self-view not recorded, same-day dedupe, anonymous masking.
	if status, body := ada.do("POST", fmt.Sprintf("/api/discovery/users/%d/view", ada.userID), map[string]any{}, ""); status != 200 || body["recorded"] != false {
		t.Fatalf("self view: %d %v", status, body)
	}
	for i := 0; i < 2; i++ {
		bola.do("POST", fmt.Sprintf("/api/discovery/users/%d/view", ada.userID), map[string]any{}, "")
	}
	// Bola views anonymously; Chidi visibly.
	bola.do("PUT", "/api/discovery/me/profile-extras", map[string]any{"viewPrivacy": "anonymous"}, "")
	chidi.do("POST", fmt.Sprintf("/api/discovery/users/%d/view", ada.userID), map[string]any{}, "")
	_, body = ada.do("GET", fmt.Sprintf("/api/discovery/users/%d/views", ada.userID), nil, "")
	if int(body["totalViews"].(float64)) != 2 || int(body["uniqueViewers"].(float64)) != 2 {
		t.Fatalf("view counts/dedupe: %v", body)
	}
	_, body = ada.do("GET", "/api/discovery/me/viewers", nil, "")
	viewers := body["viewers"].([]any)
	if len(viewers) != 2 || int(body["anonymousCount"].(float64)) != 1 {
		t.Fatalf("viewers: %v", body)
	}
	for _, raw := range viewers {
		v := raw.(map[string]any)
		if v["anonymous"] == true {
			if _, leaked := v["name"]; leaked {
				t.Fatalf("anonymous viewer named: %v", v)
			}
		}
	}
	// Bola's own viewer list is empty (not Ada's).
	_, body = bola.do("GET", "/api/discovery/me/viewers", nil, "")
	if len(body["viewers"].([]any)) != 0 {
		t.Fatalf("viewers leaked across users: %v", body)
	}
}

func TestDiscoverySearchCompareCollectionsStats(t *testing.T) {
	s, disc := discSetup(t)
	ada := discSignup(t, s, disc, "ada3@example.com", "Ada Search")
	bola := discSignup(t, s, disc, "bola3@example.com", "Bola Search")
	chidi := discSignup(t, s, disc, "chidi3@example.com", "Chidi Search")
	discMakeFreelancer(t, s, ada.userID, "React developer", []string{"React", "TypeScript"})
	discMakeFreelancer(t, s, chidi.userID, "Logo designer", []string{"Logo Design", "Branding"})

	// Service + job + completed contracts (repeat client) + messages.
	if _, err := s.db.Exec(`INSERT INTO services(freelancer_id,title,description,skills_json,price_kobo,delivery_days,status)
		VALUES(?,?,?,?,?,?, 'active')`, ada.userID, "React landing page", "Fast site",
		skillsJSON([]string{"React"}), 50000_00, 5); err != nil {
		t.Fatal(err)
	}
	var serviceID int64
	_ = s.db.QueryRow(`SELECT id FROM services WHERE freelancer_id=?`, ada.userID).Scan(&serviceID)
	if _, err := s.db.Exec(`INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,status)
		VALUES(?,?,?,?,?,'open')`, bola.userID, "Need a React dashboard", "Charts",
		skillsJSON([]string{"React"}), 80000_00); err != nil {
		t.Fatal(err)
	}
	var jobID int64
	_ = s.db.QueryRow(`SELECT id FROM jobs WHERE client_id=?`, bola.userID).Scan(&jobID)
	for i := 0; i < 2; i++ {
		if _, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status)
			VALUES('service',?,?,?,100000,500,'completed')`, bola.userID, ada.userID, "Site"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status)
		VALUES('service',?,?,?,100000,500,'completed')`, chidi.userID, ada.userID, "Site 2"); err != nil {
		t.Fatal(err)
	}
	// Bola messages Ada at 10:00, Ada replies 10:30 (30m response).
	if _, err := s.db.Exec(`INSERT INTO messages(from_id,to_id,body,created_at) VALUES(?,?,?,datetime('now','-2 hours'))`,
		bola.userID, ada.userID, "Hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO messages(from_id,to_id,body,created_at) VALUES(?,?,?,datetime('now','-90 minutes'))`,
		ada.userID, bola.userID, "Hi!"); err != nil {
		t.Fatal(err)
	}

	// Response stats + repeat rate.
	_, body := bola.do("GET", fmt.Sprintf("/api/discovery/users/%d/response-stats", ada.userID), nil, "")
	if int(body["responses"].(float64)) != 1 || body["medianMinutes"].(float64) != 30 {
		t.Fatalf("response stats: %v", body)
	}
	_, body = bola.do("GET", fmt.Sprintf("/api/discovery/users/%d/repeat-clients", ada.userID), nil, "")
	if int(body["totalClients"].(float64)) != 2 || int(body["repeatClients"].(float64)) != 1 ||
		body["repeatClientRate"].(float64) != 50 {
		t.Fatalf("repeat clients: %v", body)
	}

	// Unified search + facets + filters.
	_, body = bola.do("GET", "/api/discovery/search?q=React", nil, "")
	if len(body["users"].([]any)) == 0 || len(body["services"].([]any)) != 1 || len(body["jobs"].([]any)) != 1 {
		t.Fatalf("search react: %v", body)
	}
	_, body = bola.do("GET", "/api/discovery/search?category=Development&maxPrice=60000", nil, "")
	if len(body["services"].([]any)) != 1 {
		t.Fatalf("search category+maxPrice: %v", body)
	}
	_, body = bola.do("GET", "/api/discovery/search?category=Design&type=services", nil, "")
	if len(body["services"].([]any)) != 0 {
		t.Fatalf("search design services should be empty: %v", body)
	}
	if status, _ := bola.do("GET", "/api/discovery/search?minRating=9", nil, ""); status != 400 {
		t.Fatalf("bad minRating: %d", status)
	}
	// Recent searches recorded + private.
	_, body = bola.do("GET", "/api/discovery/me/recent-searches", nil, "")
	if len(body["searches"].([]any)) == 0 {
		t.Fatalf("recent searches not recorded: %v", body)
	}
	_, body = chidi.do("GET", "/api/discovery/me/recent-searches", nil, "")
	if len(body["searches"].([]any)) != 0 {
		t.Fatalf("recent searches leaked: %v", body)
	}
	bola.do("DELETE", "/api/discovery/me/recent-searches", nil, "")
	_, body = bola.do("GET", "/api/discovery/me/recent-searches", nil, "")
	if len(body["searches"].([]any)) != 0 {
		t.Fatalf("recent searches not cleared: %v", body)
	}

	// Suggest / trending / categories.
	_, body = bola.do("GET", "/api/discovery/suggest?q=Rea", nil, "")
	found := false
	for _, raw := range body["suggestions"].([]any) {
		if strings.Contains(raw.(map[string]any)["text"].(string), "React") {
			found = true
		}
	}
	if !found {
		t.Fatalf("suggest: %v", body)
	}
	_, body = bola.do("GET", "/api/discovery/trending-skills", nil, "")
	if len(body["skills"].([]any)) == 0 {
		t.Fatalf("trending: %v", body)
	}
	_, body = bola.do("GET", "/api/discovery/categories", nil, "")
	cats := body["categories"].([]any)
	if len(cats) < 2 {
		t.Fatalf("categories tree: %v", body)
	}

	// Compare + share card.
	if status, _ := bola.do("GET", fmt.Sprintf("/api/discovery/compare?ids=%d", ada.userID), nil, ""); status != 400 {
		t.Fatalf("compare one: %d", status)
	}
	status, body := bola.do("GET", fmt.Sprintf("/api/discovery/compare?ids=%d,%d", ada.userID, chidi.userID), nil, "")
	if status != 200 || len(body["freelancers"].([]any)) != 2 {
		t.Fatalf("compare: %d %v", status, body)
	}
	_, body = bola.do("GET", fmt.Sprintf("/api/discovery/users/%d/share-card", ada.userID), nil, "")
	if body["profilePath"] == "" || !strings.Contains(body["shareText"].(string), "Ada Search") {
		t.Fatalf("share card: %v", body)
	}

	// Collections: owner-only, item validation, resolve.
	status, body = bola.do("POST", "/api/discovery/me/collections", map[string]any{"name": "Shortlist"}, "")
	if status != 201 {
		t.Fatalf("create collection: %d %v", status, body)
	}
	collectionID := int64(body["id"].(float64))
	if status, _ := bola.do("POST", "/api/discovery/me/collections", map[string]any{"name": "shortlist"}, ""); status != 409 {
		t.Fatalf("duplicate collection: %d", status)
	}
	for _, item := range []map[string]any{
		{"itemType": "user", "itemId": ada.userID},
		{"itemType": "service", "itemId": serviceID},
		{"itemType": "job", "itemId": jobID},
	} {
		if status, body := bola.do("POST", fmt.Sprintf("/api/discovery/me/collections/%d/items", collectionID), item, ""); status != 201 {
			t.Fatalf("add item %v: %d %v", item, status, body)
		}
	}
	if status, _ := bola.do("POST", fmt.Sprintf("/api/discovery/me/collections/%d/items", collectionID),
		map[string]any{"itemType": "user", "itemId": 999999}, ""); status != 404 {
		t.Fatalf("add missing item: %d", status)
	}
	// Another user cannot see/add/delete Bola's collection (404, no leak).
	if status, _ := chidi.do("POST", fmt.Sprintf("/api/discovery/me/collections/%d/items", collectionID),
		map[string]any{"itemType": "user", "itemId": ada.userID}, ""); status != 404 {
		t.Fatalf("other add to collection: %d", status)
	}
	if status, _ := chidi.do("DELETE", fmt.Sprintf("/api/discovery/me/collections/%d", collectionID), nil, ""); status != 404 {
		t.Fatalf("other delete collection: %d", status)
	}
	_, body = bola.do("GET", "/api/discovery/me/collections", nil, "")
	cols := body["collections"].([]any)
	if len(cols) != 1 || len(cols[0].(map[string]any)["items"].([]any)) != 3 {
		t.Fatalf("collections list: %v", body)
	}
	if status, _ := bola.do("DELETE",
		fmt.Sprintf("/api/discovery/me/collections/%d/items?itemType=job&itemId=%d", collectionID, jobID), nil, ""); status != 200 {
		t.Fatalf("remove item: %d", status)
	}
	_, body = bola.do("GET", "/api/discovery/me/collections", nil, "")
	if len(body["collections"].([]any)[0].(map[string]any)["items"].([]any)) != 2 {
		t.Fatalf("item not removed: %v", body)
	}
}

func TestDiscoveryPeopleYouMayKnow(t *testing.T) {
	s, disc := discSetup(t)
	me := discSignup(t, s, disc, "me4@example.com", "Me Four")
	friend := discSignup(t, s, disc, "friend4@example.com", "Friend Four")
	candidate := discSignup(t, s, disc, "cand4@example.com", "Candidate Four")
	stranger := discSignup(t, s, disc, "stranger4@example.com", "Stranger Four")
	discMakeFreelancer(t, s, me.userID, "Developer", []string{"React", "Go"})
	discMakeFreelancer(t, s, candidate.userID, "Developer", []string{"React", "Python"})
	// me <-> friend accepted, friend <-> candidate accepted.
	for _, pair := range [][2]int64{{me.userID, friend.userID}, {friend.userID, candidate.userID}} {
		if _, err := s.db.Exec(`INSERT INTO friendships(requester_id,addressee_id,status) VALUES(?,?,'accepted')`,
			pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	_, body := me.do("GET", "/api/discovery/people-you-may-know", nil, "")
	people := body["people"].([]any)
	if len(people) != 1 {
		t.Fatalf("pymk: %v (stranger %d must not appear)", body, stranger.userID)
	}
	p := people[0].(map[string]any)
	if int64(p["userId"].(float64)) != candidate.userID ||
		int(p["mutualFriends"].(float64)) != 1 ||
		len(p["sharedSkills"].([]any)) != 1 {
		t.Fatalf("pymk candidate: %v", p)
	}
}
