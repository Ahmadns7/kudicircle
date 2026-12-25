package app

import (
	"strings"
	"testing"
)

func jmiExec(t *testing.T, s *Server, query string, args ...any) int64 {
	t.Helper()
	res, err := s.db.Exec(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func jmiUser(t *testing.T, s *Server, email, username string) int64 {
	t.Helper()
	return jmiExec(t, s, `INSERT INTO users(email,name,password_hash,username,email_verified)
		VALUES(?,?,'x',?,1)`, email, "JMI "+username, username)
}

// jmiFreelancer gives the user a profile with skills and a job-alert
// pref row (enabled as given).
func jmiFreelancer(t *testing.T, s *Server, userID int64, skillsJSON string, enabled int) {
	t.Helper()
	jmiExec(t, s, `INSERT INTO freelancer_profiles(user_id,headline,skills_json)
		VALUES(?,'Freelancer',?)`, userID, skillsJSON)
	jmiExec(t, s, `INSERT INTO job_alert_prefs(user_id,enabled) VALUES(?,?)`, userID, enabled)
}

func jmiJob(t *testing.T, s *Server, clientID int64, title, skillsJSON, status string) int64 {
	t.Helper()
	return jmiExec(t, s, `INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,status)
		VALUES(?,?,'desc',?,500000,?)`, clientID, title, skillsJSON, status)
}

func jmiNotifCount(t *testing.T, s *Server, userID, jobID int64) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM notifications
		WHERE user_id=? AND kind='job_alert' AND ref_id=?`, userID, jobID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestNotifySkillMatchesForJobMatchExclusionsAndDedupe(t *testing.T) {
	s, _ := newTestServer(t)
	s.agEnsureSchema()

	client := jmiUser(t, s, "jmi-client@kudicircle.ng", "jmiclient")
	// Client also has matching skills + opt-in: must never self-alert.
	jmiFreelancer(t, s, client, `["Go"]`, 1)

	match := jmiUser(t, s, "jmi-match@kudicircle.ng", "jmimatch")
	jmiFreelancer(t, s, match, `["go","React"]`, 1) // case-insensitive overlap

	optOut := jmiUser(t, s, "jmi-optout@kudicircle.ng", "jmioptout")
	jmiFreelancer(t, s, optOut, `["Go"]`, 0)

	noPref := jmiUser(t, s, "jmi-nopref@kudicircle.ng", "jminopref")
	jmiExec(t, s, `INSERT INTO freelancer_profiles(user_id,skills_json) VALUES(?,'["Go"]')`, noPref)

	noOverlap := jmiUser(t, s, "jmi-nooverlap@kudicircle.ng", "jminoooverlap")
	jmiFreelancer(t, s, noOverlap, `["Cooking"]`, 1)

	banned := jmiUser(t, s, "jmi-banned@kudicircle.ng", "jmibanned")
	jmiFreelancer(t, s, banned, `["Go"]`, 1)
	jmiExec(t, s, `UPDATE users SET is_banned=1 WHERE id=?`, banned)

	testAcct := jmiUser(t, s, "jmi-test@kudicircle.ng", "jmitest")
	jmiFreelancer(t, s, testAcct, `["Go"]`, 1)
	jmiExec(t, s, `UPDATE users SET is_test=1 WHERE id=?`, testAcct)

	demo := jmiUser(t, s, "jmi-demo@demo.kudicircle.local", "demo_jmi")
	jmiFreelancer(t, s, demo, `["Go"]`, 1)

	deactivated := jmiUser(t, s, "jmi-deact@kudicircle.ng", "jmideact")
	jmiFreelancer(t, s, deactivated, `["Go"]`, 1)
	jmiExec(t, s, `UPDATE users SET deactivated_at=datetime('now') WHERE id=?`, deactivated)

	jobID := jmiJob(t, s, client, "Build a Go API", `["Go","Python"]`, "open")

	s.notifySkillMatchesForJob(jobID)
	s.notifySkillMatchesForJob(jobID) // second call: claim dedupe, no second notification

	if n := jmiNotifCount(t, s, match, jobID); n != 1 {
		t.Fatalf("matched freelancer notifications=%d want 1", n)
	}
	var text string
	if err := s.db.QueryRow(`SELECT text FROM notifications WHERE user_id=? AND ref_id=?`,
		match, jobID).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if want := "New job matching your skills (Go): Build a Go API"; text != want {
		t.Fatalf("notification text=%q want %q (hourly-scan wording)", text, want)
	}
	for name, uid := range map[string]int64{
		"client": client, "optOut": optOut, "noPref": noPref,
		"noOverlap": noOverlap, "banned": banned, "test": testAcct,
		"demo": demo, "deactivated": deactivated,
	} {
		if n := jmiNotifCount(t, s, uid, jobID); n != 0 {
			t.Fatalf("%s notifications=%d want 0", name, n)
		}
	}
	var claims int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM job_match_alerts WHERE job_id=?`, jobID).Scan(&claims); err != nil {
		t.Fatal(err)
	}
	if claims != 1 {
		t.Fatalf("job_match_alerts claims=%d want 1", claims)
	}

	// Closed jobs never alert; unknown ids are a no-op (no panic).
	closedID := jmiJob(t, s, client, "Closed Go job", `["Go"]`, "closed")
	s.notifySkillMatchesForJob(closedID)
	s.notifySkillMatchesForJob(999999)
	s.notifySkillMatchesForJob(0)
	if n := jmiNotifCount(t, s, match, closedID); n != 0 {
		t.Fatalf("closed job notifications=%d want 0", n)
	}
}

// Saved-search and instant skill alerts share the job_match_alerts
// claim: whichever runs first sends the single notification, and a
// saved-search user without job_alert_prefs still gets their alert.
func TestSavedSearchAndInstantShareClaim(t *testing.T) {
	s, _ := newTestServer(t)
	s.agEnsureSchema()

	client := jmiUser(t, s, "jmi2-client@kudicircle.ng", "jmi2client")
	user := jmiUser(t, s, "jmi2-user@kudicircle.ng", "jmi2user")
	jmiExec(t, s, `INSERT INTO freelancer_profiles(user_id,skills_json) VALUES(?,'["Logo"]')`, user)
	jmiExec(t, s, `INSERT INTO saved_searches(user_id,keyword,skills_json,alerts)
		VALUES(?,'logo','[]',1)`, user)
	// Deliberately NO job_alert_prefs row yet.

	job1 := jmiJob(t, s, client, "Logo design needed", `["Logo"]`, "open")
	s.notifyJobAlerts(&User{ID: client}, job1, "Logo design needed", "desc", []string{"Logo"}, 500000)
	if n := jmiNotifCount(t, s, user, job1); n != 1 {
		t.Fatalf("saved-search (no prefs) notifications=%d want 1", n)
	}
	var text string
	if err := s.db.QueryRow(`SELECT text FROM notifications WHERE user_id=? AND ref_id=?`,
		user, job1).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "saved search") {
		t.Fatalf("first alert should be saved-search wording, got %q", text)
	}

	// Now opt in to skill alerts: instant path must not double-notify job1.
	jmiExec(t, s, `INSERT INTO job_alert_prefs(user_id,enabled) VALUES(?,1)`, user)
	s.notifySkillMatchesForJob(job1)
	if n := jmiNotifCount(t, s, user, job1); n != 1 {
		t.Fatalf("after instant path notifications=%d want 1 (claim dedupe)", n)
	}

	// Reverse order on a fresh job: instant first, saved-search second.
	job2 := jmiJob(t, s, client, "Another logo job", `["Logo"]`, "open")
	s.notifySkillMatchesForJob(job2)
	s.notifyJobAlerts(&User{ID: client}, job2, "Another logo job", "desc", []string{"Logo"}, 500000)
	if n := jmiNotifCount(t, s, user, job2); n != 1 {
		t.Fatalf("instant-first notifications=%d want 1 (claim dedupe)", n)
	}
}
