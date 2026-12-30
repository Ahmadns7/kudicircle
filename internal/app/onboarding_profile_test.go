package app

import "testing"

// Optional profile checklist: real profile/job rows drive done state,
// every step is skippable, whole card dismissible, nothing gates use.
func TestProfileChecklistRealStateSkipDismiss(t *testing.T) {
	s, ts := newTestServer(t)
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("POST", "/api/me/onboarding/profile/skip-step", map[string]any{"step": "profile_bio"}, ""); status != 401 {
		t.Fatalf("anon skip-step = %d, want 401", status)
	}
	user := signup(t, ts, "profile-check@test.chat", "Profile Check")
	_, body := user.do("GET", "/api/me/onboarding", nil, "")
	pc, ok := body["profileChecklist"].(map[string]any)
	if !ok || pc["dismissed"].(bool) {
		t.Fatalf("profileChecklist missing/dismissed: %v", body)
	}
	steps := pc["steps"].([]any)
	if len(steps) != 7 || steps[6].(map[string]any)["key"] != "post_first_job" {
		t.Fatalf("steps wrong, want 7 ending post_first_job: %v", steps)
	}
	for _, raw := range steps {
		st := raw.(map[string]any)
		if st["done"].(bool) || st["skipped"].(bool) {
			t.Fatalf("fresh step done/skipped: %v", st)
		}
	}
	// Unknown step rejected.
	if status, _ := user.do("POST", "/api/me/onboarding/profile/skip-step", map[string]any{"step": "nope"}, ""); status != 400 {
		t.Fatalf("unknown step = %d, want 400", status)
	}
	// Skip one step; others untouched, site still usable.
	if status, body := user.do("POST", "/api/me/onboarding/profile/skip-step", map[string]any{"step": "profile_bio"}, ""); status != 200 {
		t.Fatalf("skip-step: %d %v", status, body)
	} else {
		for _, raw := range body["profileChecklist"].(map[string]any)["steps"].([]any) {
			st := raw.(map[string]any)
			if st["key"] == "profile_bio" && !st["skipped"].(bool) {
				t.Fatalf("bio not skipped: %v", st)
			}
			if st["key"] == "profile_photo" && st["skipped"].(bool) {
				t.Fatalf("photo wrongly skipped: %v", st)
			}
		}
	}
	// Fill profile fields + verify + post first job: all done.
	if _, err := s.db.Exec(`UPDATE users SET email_verified=1,avatar_url='/uploads/a.png',bio='Hi',headline='Designer',skills_json='["Design"]',location='Kano' WHERE id=?`, user.userID); err != nil {
		t.Fatal(err)
	}
	if status, job := user.do("POST", "/api/jobs", map[string]any{
		"title": "Logo", "description": "Need one", "skills": []string{"Design"}, "budget": "50000", "deadline": "",
	}, ""); status != 201 {
		t.Fatalf("post job: %d %v", status, job)
	}
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	for _, raw := range body["profileChecklist"].(map[string]any)["steps"].([]any) {
		st := raw.(map[string]any)
		if !st["done"].(bool) || st["skipped"].(bool) {
			t.Fatalf("completed step wrong: %v", st)
		}
	}
	// Dismiss + re-show, per-user only.
	other := signup(t, ts, "profile-other@test.chat", "Other")
	if status, body := user.do("POST", "/api/me/onboarding/profile/dismiss", map[string]any{}, ""); status != 200 ||
		!body["profileChecklist"].(map[string]any)["dismissed"].(bool) {
		t.Fatalf("dismiss: %d %v", status, body)
	}
	_, ob := other.do("GET", "/api/me/onboarding", nil, "")
	if ob["profileChecklist"].(map[string]any)["dismissed"].(bool) {
		t.Fatalf("dismissal leaked: %v", ob)
	}
	if status, body := user.do("POST", "/api/me/onboarding/profile/dismiss", map[string]any{"dismissed": false}, ""); status != 200 ||
		body["profileChecklist"].(map[string]any)["dismissed"].(bool) {
		t.Fatalf("re-show: %d %v", status, body)
	}
}
