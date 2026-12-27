package app

import "testing"

// Escrow game onboarding: optional demo game step, skip/complete
// endpoints scoped to the signed-in user, validated result ranges,
// best-score idempotency, and the computed Escrow Graduate badge.

func escrowGameStep(body map[string]any) (map[string]any, bool) {
	steps, _ := body["steps"].([]any)
	for _, raw := range steps {
		step, _ := raw.(map[string]any)
		if step["key"] == "escrow_game" {
			return step, true
		}
	}
	return nil, false
}

func escrowGameStateOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	game, ok := body["escrowGame"].(map[string]any)
	if !ok {
		t.Fatalf("escrowGame missing from onboarding state: %v", body)
	}
	return game
}

func TestOnboardingEscrowGameCompleteSkipScoping(t *testing.T) {
	_, ts := newTestServer(t)
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("POST", "/api/me/onboarding/escrow-game/complete",
		map[string]any{"score": 100, "correct": 1, "decisions": 7}, ""); status != 401 {
		t.Fatalf("anon complete = %d, want 401", status)
	}
	if status, _ := anon.do("POST", "/api/me/onboarding/escrow-game/skip-game", nil, ""); status != 401 {
		t.Fatalf("anon skip-game = %d, want 401", status)
	}

	user := signup(t, ts, "game@test.chat", "Game User")
	other := signup(t, ts, "game-other@test.chat", "Other User")

	// Fresh: optional step shown, not done, excluded from totals so
	// it never blocks allDone.
	_, body := user.do("GET", "/api/me/onboarding", nil, "")
	step, found := escrowGameStep(body)
	if !found || step["target"] != "escrow_game" || step["done"].(bool) {
		t.Fatalf("fresh escrow_game step wrong: %v", body)
	}
	if body["total"].(float64) != 4 {
		t.Fatalf("game must not count toward onboarding total: %v", body)
	}
	game := escrowGameStateOf(t, body)
	if game["completed"].(bool) || game["skipped"].(bool) ||
		game["score"].(float64) != 0 || game["completedAt"].(string) != "" {
		t.Fatalf("fresh escrowGame state wrong: %v", game)
	}
	if badgeKeys(t, user, user.userID)["escrow_graduate"] {
		t.Fatal("escrow_graduate earned before playing")
	}

	// Validation: every out-of-range / incomplete result is a 400
	// and records nothing.
	for name, payload := range map[string]map[string]any{
		"missing fields":    {"score": 100},
		"negative score":    {"score": -1, "correct": 1, "decisions": 7},
		"score too high":    {"score": 55101, "correct": 8, "decisions": 8},
		"correct too high":  {"score": 100, "correct": 9, "decisions": 9},
		"correct>decisions": {"score": 100, "correct": 8, "decisions": 7},
		"too few decisions": {"score": 100, "correct": 1, "decisions": 6},
		"too many retries":  {"score": 100, "correct": 1, "decisions": 51},
	} {
		if status, resp := user.do("POST", "/api/me/onboarding/escrow-game/complete", payload, ""); status != 400 {
			t.Fatalf("%s: complete = %d %v, want 400", name, status, resp)
		}
	}
	_, body = user.do("GET", "/api/me/onboarding", nil, "")
	if escrowGameStateOf(t, body)["completed"].(bool) {
		t.Fatalf("invalid result recorded a completion: %v", body)
	}

	// Skip hides the step for this user only.
	status, body := user.do("POST", "/api/me/onboarding/escrow-game/skip-game", nil, "")
	if status != 200 {
		t.Fatalf("skip-game: %d %v", status, body)
	}
	if _, found := escrowGameStep(body); found {
		t.Fatalf("escrow_game step still shown after skip: %v", body)
	}
	if !escrowGameStateOf(t, body)["skipped"].(bool) {
		t.Fatalf("skipped flag not set: %v", body)
	}
	_, otherBody := other.do("GET", "/api/me/onboarding", nil, "")
	if _, found := escrowGameStep(otherBody); !found {
		t.Fatalf("skip leaked to another user: %v", otherBody)
	}
	if escrowGameStateOf(t, otherBody)["skipped"].(bool) {
		t.Fatalf("skipped flag leaked to another user: %v", otherBody)
	}

	// Completing after a skip (replay from More) clears the skip,
	// shows the step done and earns the badge — own account only.
	status, body = user.do("POST", "/api/me/onboarding/escrow-game/complete",
		map[string]any{"score": 3800, "correct": 5, "decisions": 8}, "")
	if status != 200 {
		t.Fatalf("complete: %d %v", status, body)
	}
	game = escrowGameStateOf(t, body)
	if !game["completed"].(bool) || game["skipped"].(bool) ||
		game["score"].(float64) != 3800 || game["completedAt"].(string) == "" {
		t.Fatalf("completed escrowGame state wrong: %v", game)
	}
	step, found = escrowGameStep(body)
	if !found || !step["done"].(bool) {
		t.Fatalf("completed step must stay visible as done: %v", body)
	}
	completedAt := game["completedAt"].(string)
	if !badgeKeys(t, user, user.userID)["escrow_graduate"] {
		t.Fatal("escrow_graduate not earned after completing the game")
	}
	if badgeKeys(t, user, other.userID)["escrow_graduate"] {
		t.Fatal("escrow_graduate leaked to another user")
	}
	_, otherBody = other.do("GET", "/api/me/onboarding", nil, "")
	if escrowGameStateOf(t, otherBody)["completed"].(bool) {
		t.Fatalf("completion leaked to another user: %v", otherBody)
	}

	// Idempotent replay: a worse run keeps best score + first
	// completion time; a better run raises the best score only.
	_, body = user.do("POST", "/api/me/onboarding/escrow-game/complete",
		map[string]any{"score": 100, "correct": 1, "decisions": 7}, "")
	game = escrowGameStateOf(t, body)
	if game["score"].(float64) != 3800 || game["completedAt"].(string) != completedAt {
		t.Fatalf("worse replay must keep best score/time: %v", game)
	}
	_, body = user.do("POST", "/api/me/onboarding/escrow-game/complete",
		map[string]any{"score": 55100, "correct": 8, "decisions": 8}, "")
	game = escrowGameStateOf(t, body)
	if game["score"].(float64) != 55100 || game["completedAt"].(string) != completedAt {
		t.Fatalf("better replay must raise score, keep time: %v", game)
	}

	// Skipping during a replay never hides a completed game.
	_, body = user.do("POST", "/api/me/onboarding/escrow-game/skip-game", nil, "")
	if step, found := escrowGameStep(body); !found || !step["done"].(bool) {
		t.Fatalf("skip after completion hid the done step: %v", body)
	}
	if escrowGameStateOf(t, body)["skipped"].(bool) {
		t.Fatalf("skip after completion set skipped: %v", body)
	}
}

func TestBadgeEscrowGraduateCatalog(t *testing.T) {
	_, ts := newTestServer(t)
	user := signup(t, ts, "graduate@test.chat", "Graduate User")

	status, body := user.do("GET", "/api/badges", nil, "")
	if status != 200 {
		t.Fatalf("badge catalog: %d %v", status, body)
	}
	var def map[string]any
	for _, raw := range body["catalog"].([]any) {
		if raw.(map[string]any)["key"] == "escrow_graduate" {
			def = raw.(map[string]any)
		}
	}
	if def == nil {
		t.Fatal("escrow_graduate missing from badge catalog")
	}
	if def["earned"].(bool) {
		t.Fatalf("escrow_graduate earned before playing: %v", def)
	}
	if manual, _ := def["manual"].(bool); manual {
		t.Fatalf("escrow_graduate must be computed, not manual: %v", def)
	}

	if status, resp := user.do("POST", "/api/me/onboarding/escrow-game/complete",
		map[string]any{"score": 9500, "correct": 6, "decisions": 8}, ""); status != 200 {
		t.Fatalf("complete: %d %v", status, resp)
	}
	_, body = user.do("GET", "/api/badges", nil, "")
	for _, raw := range body["catalog"].([]any) {
		badge := raw.(map[string]any)
		if badge["key"] == "escrow_graduate" && !badge["earned"].(bool) {
			t.Fatalf("escrow_graduate not earned in catalog after game: %v", badge)
		}
	}
}
