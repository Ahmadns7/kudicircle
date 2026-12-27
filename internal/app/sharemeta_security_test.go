package app

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// Regression: /share/... pages are public previews only. They must never
// create a session or switch identity — viewing /share/profile/{id} of
// another user (logged out or logged in) must not authenticate as them.
func TestSharePagesNeverAuthenticate(t *testing.T) {
	s, ts := newTestServer(t)
	writeTestIndex(t, s)
	alice := signup(t, ts, "alice@test.chat", "Alice")
	bob := signup(t, ts, "bob@test.chat", "Bob")

	paths := []string{
		"/share/profile/" + itoa(bob.userID),
		"/share/profile/" + itoa(alice.userID),
		"/share/jobs/1", "/share/services/1", "/share/profile/999999",
	}
	// Logged out: no Set-Cookie, and /api/me stays guest {user:null} afterwards.
	for _, p := range paths {
		res, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("GET %s = %d, want 200", p, res.StatusCode)
		}
		if sc := res.Header.Values("Set-Cookie"); len(sc) != 0 {
			t.Fatalf("GET %s set cookies %v — share pages must never create a session", p, sc)
		}
	}
	anon := &testClient{t: t, server: ts}
	if status, body := anon.do("GET", "/api/me", nil, ""); status != 200 || body["user"] != nil {
		t.Fatalf("/api/me after share pages = %d %v, want 200 {user:null}", status, body)
	}

	// Logged in as Alice, viewing Bob's share page must not switch identity.
	req, _ := http.NewRequest("GET", ts.URL+"/share/profile/"+itoa(bob.userID), nil)
	req.Header.Set("Cookie", alice.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if sc := res.Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Fatalf("logged-in share view set cookies %v", sc)
	}
	if strings.Contains(string(body), "bob@test.chat") {
		t.Fatalf("share page leaks email")
	}
	// Canonical URL uses the username slug, not the enumerable numeric id.
	if !strings.Contains(string(body), `property="og:url" content="`+ts.URL+`/share/profile/`) ||
		strings.Contains(string(body), `/share/profile/`+itoa(bob.userID)+`"`) {
		t.Fatalf("og:url should canonicalise to username slug:\n%s", body)
	}
	status, me := alice.do("GET", "/api/me", nil, "")
	if status != 200 || int64(me["id"].(float64)) != alice.userID {
		t.Fatalf("identity changed after viewing Bob's share page: %d %v", status, me)
	}
}
