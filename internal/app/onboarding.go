package app

// Onboarding checklist (growth): first steps driven by real account
// state — verify email, create a freelancer profile, list a service, apply
// to a job. Social sign-ups (GitHub/Google/…) who have no password yet get
// a fifth step, "Set a password", shown from first login until they set
// one (users.has_password) or skip it; it then disappears from the card
// entirely (they can still set one later in Settings → Security).
// Progress is computed from the same tables the rest of the app uses
// (users.email_verified, freelancer_profiles, services, proposals), never
// from client-side claims. Stored state: whether the user dismissed the
// card or skipped the password step (additive columns, default shown).
//
// Wiring: call s.migrateOnboarding() from migrate() after
// migrateFreelance() (freelancer_profiles/services/proposals must exist)
// and s.registerOnboardingRoutes(mux) from Handler().

import (
	"encoding/json"
	"net/http"
)

func (s *Server) migrateOnboarding() error {
	s.addColumn("users", "onboarding_dismissed", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "onboarding_password_skipped", "INTEGER NOT NULL DEFAULT 0")
	// Escrow game (optional onboarding): demo-only learning game.
	// completed_at '' = never finished; score is the best demo score
	// kept across replays; skipped hides the checklist step only.
	s.addColumn("users", "escrow_game_completed_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "escrow_game_score", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "escrow_game_skipped", "INTEGER NOT NULL DEFAULT 0")
	// Optional profile checklist: per-step skips (JSON array of step
	// keys) + whole-card dismissal. Skipping never gates site use.
	s.addColumn("users", "onboarding_profile_skipped_json", "TEXT NOT NULL DEFAULT '[]'")
	s.addColumn("users", "onboarding_profile_dismissed", "INTEGER NOT NULL DEFAULT 0")
	return nil
}

func (s *Server) registerOnboardingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me/onboarding", s.requireAuth(s.myOnboarding))
	mux.HandleFunc("POST /api/me/onboarding/dismiss", s.requireAuth(s.dismissOnboarding))
	mux.HandleFunc("POST /api/me/onboarding/skip-password", s.requireAuth(s.skipOnboardingPassword))
	mux.HandleFunc("POST /api/me/onboarding/skip-channel", s.requireAuth(s.skipOnboardingChannel))
	mux.HandleFunc("POST /api/me/onboarding/escrow-game/complete", s.requireAuth(s.completeEscrowGame))
	mux.HandleFunc("POST /api/me/onboarding/escrow-game/skip-game", s.requireAuth(s.skipEscrowGame))
	mux.HandleFunc("POST /api/me/onboarding/profile/skip-step", s.requireAuth(s.skipProfileStep))
	mux.HandleFunc("POST /api/me/onboarding/profile/dismiss", s.requireAuth(s.dismissProfileChecklist))
	// Share-preview pages (sharemeta.go): server-rendered Open Graph /
	// Twitter meta injected into the SPA shell so WhatsApp & co. render
	// a rich card. Registered here so Handler() needs one call for both.
	s.registerShareRoutes(mux)
}

type onboardingStep struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Hint   string `json:"hint"`
	Target string `json:"target"` // SPA destination for the step's action button
	Done   bool   `json:"done"`
}

// escrowGameState is the demo escrow game's per-user progress. It is
// learning-only: no real money, points or wallet state is touched.
type escrowGameState struct {
	Completed   bool   `json:"completed"`
	Skipped     bool   `json:"skipped"`
	Score       int    `json:"score"`
	CompletedAt string `json:"completedAt"`
}

// profileChecklistStep is one optional profile-completion step.
// Done is derived from real profile/job rows; Skipped is the user's
// own choice and never blocks anything.
type profileChecklistStep struct {
	Key     string `json:"key"`
	Target  string `json:"target"`
	Done    bool   `json:"done"`
	Skipped bool   `json:"skipped"`
}

type profileChecklistState struct {
	Steps     []profileChecklistStep `json:"steps"`
	Dismissed bool                   `json:"dismissed"`
}

type onboardingState struct {
	Steps      []onboardingStep `json:"steps"`
	Completed  int              `json:"completed"`
	Total      int              `json:"total"`
	Percent    int              `json:"percent"`
	AllDone    bool             `json:"allDone"`
	Dismissed  bool             `json:"dismissed"`
	EscrowGame escrowGameState       `json:"escrowGame"`
	Profile    profileChecklistState `json:"profileChecklist"`
}

// onboardingFor computes the checklist from live rows. A paused service
// does not count as "listed" (it is not visible to buyers) and a withdrawn
// proposal does not count as "applied"; everything else is existence.
func (s *Server) onboardingFor(userID int64) onboardingState {
	var verified, dismissed, hasProfile, hasService, hasProposal, hasPassword, passwordSkipped int
	var gameScore, gameSkipped int
	var gameCompletedAt string
	_ = s.db.QueryRow(`
SELECT email_verified, onboarding_dismissed,
 EXISTS(SELECT 1 FROM freelancer_profiles WHERE user_id=users.id AND headline<>''),
 EXISTS(SELECT 1 FROM services WHERE freelancer_id=users.id AND status='active'),
 EXISTS(SELECT 1 FROM proposals WHERE freelancer_id=users.id AND status<>'withdrawn'),
 has_password, onboarding_password_skipped,
 escrow_game_completed_at, escrow_game_score, escrow_game_skipped
FROM users WHERE id=?`, userID).
		Scan(&verified, &dismissed, &hasProfile, &hasService, &hasProposal, &hasPassword, &passwordSkipped,
			&gameCompletedAt, &gameScore, &gameSkipped)

	steps := []onboardingStep{
		{Key: "verify_email", Label: "Verify your email",
			Hint:   "Confirm your address so clients and KudiCircle can reach you.",
			Target: "verify", Done: verified == 1},
		{Key: "freelancer_profile", Label: "Create your freelancer profile",
			Hint:   "Add a headline and skills so clients can find you.",
			Target: "freelance:mine", Done: hasProfile == 1},
		{Key: "list_service", Label: "List a service",
			Hint:   "Package what you offer with a price and delivery time.",
			Target: "freelance:mine", Done: hasService == 1},
		{Key: "apply_job", Label: "Apply to a job",
			Hint:   "Send your first proposal to an open job.",
			Target: "freelance:jobs", Done: hasProposal == 1},
	}
	// Optional escrow game: learn fund → deliver → release with demo
	// money (6 demo jobs, 5% commission, cash-out min ₦500 / fee ₦100).
	// Shown unless skipped; a completed game stays visible as done.
	// It never blocks anything and is excluded from the progress
	// totals below, so allDone never waits on the game.
	if gameSkipped == 0 || gameCompletedAt != "" {
		steps = append(steps, onboardingStep{
			Key: "escrow_game", Label: "Play the escrow game (optional, 2 min)",
			Hint:   "Learn escrow by playing: 6 demo jobs, demo money only. Skip anytime — nothing is blocked, and you can replay it later from More.",
			Target: "escrow_game", Done: gameCompletedAt != "",
		})
	}
	// Step 5, social sign-ups only: prompt to set a first password.
	// Present only while they have none and have not skipped it, so it
	// disappears the moment a password is set (or skipped).
	if hasPassword == 0 && passwordSkipped == 0 {
		steps = append(steps, onboardingStep{
			Key: "set_password", Label: "Set a password",
			Hint:   "You signed up with GitHub/Google. Add a password so you can also sign in with your email or username. You can skip this and do it later in Settings → Security.",
			Target: "set_password", Done: false,
		})
	}
	// Optional verification step: follow the Telegram jobs channel.
	// Shown only when the channel is configured, never blocks anything,
	// disappears once verified/claimed or skipped (points offer stays
	// available later in Security → Telegram and via the bot /channel).
	if telegramJobsChannel() != "" {
		var channelSkipped int
		_ = s.db.QueryRow(`SELECT onboarding_channel_skipped FROM users WHERE id=?`, userID).Scan(&channelSkipped)
		claimed := s.channelFollowClaimed(userID)
		if claimed || channelSkipped == 0 {
			steps = append(steps, onboardingStep{
				Key: "follow_channel", Label: "Follow @" + telegramJobsChannelUsername() + " on Telegram (optional)",
				Hint:   "New jobs alert you on Telegram first. Connect Telegram, follow the channel, claim +25 Kudi Points once. Skip anytime — nothing is blocked.",
				Target: "telegram_channel", Done: claimed,
			})
		}
	}
	// Progress totals exclude the optional escrow game (never blocks).
	completed, total := 0, 0
	for _, step := range steps {
		if step.Key == "escrow_game" {
			continue
		}
		total++
		if step.Done {
			completed++
		}
	}
	percent := 0
	if total > 0 {
		percent = completed * 100 / total
	}
	return onboardingState{
		Profile:   s.profileChecklistFor(userID, verified == 1),
		Steps:     steps,
		Completed: completed,
		Total:     total,
		Percent:   percent,
		AllDone:   total > 0 && completed == total,
		Dismissed: dismissed == 1,
		EscrowGame: escrowGameState{
			Completed:   gameCompletedAt != "",
			Skipped:     gameSkipped == 1,
			Score:       gameScore,
			CompletedAt: gameCompletedAt,
		},
	}
}

func (s *Server) myOnboarding(w http.ResponseWriter, r *http.Request, user *User) {
	writeJSON(w, 200, s.onboardingFor(user.ID))
}

func (s *Server) dismissOnboarding(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Dismissed *bool `json:"dismissed"`
	}
	// An empty/absent body means "dismiss"; {"dismissed":false} re-shows
	// the checklist (used by the "show getting-started again" action).
	dismissed := true
	if r.ContentLength > 0 {
		if err := readJSON(r, &in); err != nil {
			fail(w, 400, "invalid request")
			return
		}
		if in.Dismissed != nil {
			dismissed = *in.Dismissed
		}
	}
	if _, err := s.db.Exec(`UPDATE users SET onboarding_dismissed=? WHERE id=?`,
		boolInt(dismissed), user.ID); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, s.onboardingFor(user.ID))
}

// skipOnboardingPassword hides the step-5 "Set a password" prompt for a
// social sign-up who does not want it now. It only records the skip; the
// account still has no password and can set one anytime via the secure
// POST /api/auth/set-password flow from Settings → Security.
func (s *Server) skipOnboardingPassword(w http.ResponseWriter, r *http.Request, user *User) {
	if _, err := s.db.Exec(`UPDATE users SET onboarding_password_skipped=1 WHERE id=?`, user.ID); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, s.onboardingFor(user.ID))
}

// skipOnboardingChannel hides the optional Telegram channel step.
// Skipping costs nothing and blocks nothing; the follow + points
// offer remains available in Security → Telegram and via /channel.
func (s *Server) skipOnboardingChannel(w http.ResponseWriter, r *http.Request, user *User) {
	if _, err := s.db.Exec(`UPDATE users SET onboarding_channel_skipped=1 WHERE id=?`, user.ID); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, s.onboardingFor(user.ID))
}

// Escrow game result bounds. The game has 6 demo jobs (+ a delivery
// scene when job 1 is funded first) and a final cash-out scene, so a
// finished run makes 7–8 scoring decisions (cash-out retries are
// neutral and can add more, capped here). Score is demo naira kept
// (cashed out + left in wallet); a perfect run keeps at most ₦55,100.
const (
	escrowGameMaxScore     = 55100
	escrowGameMaxCorrect   = 8
	escrowGameMinDecisions = 7
	escrowGameMaxDecisions = 50
)

// completeEscrowGame records a finished demo run for the signed-in
// user only (the row is keyed by the session user, never a client-
// supplied id). Idempotent: replaying keeps the best score and the
// first completion time, and clears any earlier skip. Demo only —
// no wallet, escrow, points or cash-out state is touched.
func (s *Server) completeEscrowGame(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Score     *int `json:"score"`
		Correct   *int `json:"correct"`
		Decisions *int `json:"decisions"`
	}
	if err := readJSON(r, &in); err != nil || in.Score == nil || in.Correct == nil || in.Decisions == nil {
		fail(w, 400, "send score, correct and decisions")
		return
	}
	if *in.Score < 0 || *in.Score > escrowGameMaxScore ||
		*in.Correct < 0 || *in.Correct > escrowGameMaxCorrect ||
		*in.Decisions < escrowGameMinDecisions || *in.Decisions > escrowGameMaxDecisions ||
		*in.Correct > *in.Decisions {
		fail(w, 400, "escrow game result out of range")
		return
	}
	if _, err := s.db.Exec(`UPDATE users SET
		escrow_game_completed_at=CASE WHEN escrow_game_completed_at='' THEN datetime('now') ELSE escrow_game_completed_at END,
		escrow_game_score=MAX(escrow_game_score, ?),
		escrow_game_skipped=0
		WHERE id=?`, *in.Score, user.ID); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, s.onboardingFor(user.ID))
}

// skipEscrowGame hides the optional game step. Skipping costs nothing
// and blocks nothing; the game stays replayable from More → Escrow
// game. A completed game is never hidden by a later skip (replay).
func (s *Server) skipEscrowGame(w http.ResponseWriter, r *http.Request, user *User) {
	if _, err := s.db.Exec(`UPDATE users SET escrow_game_skipped=1
		WHERE id=? AND escrow_game_completed_at=''`, user.ID); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, s.onboardingFor(user.ID))
}

// profileChecklistFor derives the optional EN/HA profile checklist
// from real rows: avatar, bio, headline, skills, location, then
// posting a first job as the final step. Only unfinished, unskipped
// steps are shown by the client; every step is skippable and the
// whole card is dismissible — nothing here gates normal site use.
var profileChecklistKeys = map[string]bool{
	"verify_email": true, "profile_photo": true, "profile_bio": true,
	"profile_headline": true, "profile_skills": true,
	"profile_location": true, "post_first_job": true,
}

func (s *Server) profileChecklistFor(userID int64, emailVerified bool) profileChecklistState {
	var avatar, bio, headline, skillsJSON, location, skippedJSON string
	var dismissed, hasJob int
	_ = s.db.QueryRow(`
SELECT COALESCE(avatar_url,''), COALESCE(bio,''), COALESCE(headline,''),
 COALESCE(skills_json,'[]'), COALESCE(location,''),
 COALESCE(onboarding_profile_skipped_json,'[]'),
 onboarding_profile_dismissed,
 EXISTS(SELECT 1 FROM jobs WHERE client_id=users.id)
FROM users WHERE id=?`, userID).
		Scan(&avatar, &bio, &headline, &skillsJSON, &location, &skippedJSON, &dismissed, &hasJob)
	skipped := map[string]bool{}
	var skippedList []string
	if json.Unmarshal([]byte(skippedJSON), &skippedList) == nil {
		for _, k := range skippedList {
			skipped[k] = true
		}
	}
	skillsDone := skillsJSON != "" && skillsJSON != "[]" && skillsJSON != "null"
	raw := []profileChecklistStep{
		{Key: "verify_email", Target: "verify", Done: emailVerified},
		{Key: "profile_photo", Target: "profile_settings", Done: avatar != ""},
		{Key: "profile_bio", Target: "profile_settings", Done: bio != ""},
		{Key: "profile_headline", Target: "profile_settings", Done: headline != ""},
		{Key: "profile_skills", Target: "profile_settings", Done: skillsDone},
		{Key: "profile_location", Target: "profile_settings", Done: location != ""},
		{Key: "post_first_job", Target: "freelance:jobs", Done: hasJob == 1},
	}
	for i := range raw {
		raw[i].Skipped = skipped[raw[i].Key] && !raw[i].Done
	}
	return profileChecklistState{Steps: raw, Dismissed: dismissed == 1}
}

// skipProfileStep records one skipped profile-checklist step for the
// signed-in user only. Unknown keys are rejected; skipping costs
// nothing and blocks nothing.
func (s *Server) skipProfileStep(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Step string `json:"step"`
	}
	if err := readJSON(r, &in); err != nil || !profileChecklistKeys[in.Step] {
		fail(w, 400, "unknown profile checklist step")
		return
	}
	var skippedJSON string
	_ = s.db.QueryRow(`SELECT COALESCE(onboarding_profile_skipped_json,'[]') FROM users WHERE id=?`, user.ID).Scan(&skippedJSON)
	var list []string
	_ = json.Unmarshal([]byte(skippedJSON), &list)
	found := false
	for _, k := range list {
		if k == in.Step {
			found = true
		}
	}
	if !found {
		list = append(list, in.Step)
	}
	encoded, _ := json.Marshal(list)
	if _, err := s.db.Exec(`UPDATE users SET onboarding_profile_skipped_json=? WHERE id=?`, string(encoded), user.ID); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, s.onboardingFor(user.ID))
}

// dismissProfileChecklist hides/shows the optional profile card for
// the signed-in user only. {"dismissed":false} re-shows it.
func (s *Server) dismissProfileChecklist(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Dismissed *bool `json:"dismissed"`
	}
	dismissed := true
	if r.ContentLength > 0 {
		if err := readJSON(r, &in); err != nil {
			fail(w, 400, "invalid request")
			return
		}
		if in.Dismissed != nil {
			dismissed = *in.Dismissed
		}
	}
	if _, err := s.db.Exec(`UPDATE users SET onboarding_profile_dismissed=? WHERE id=?`, boolInt(dismissed), user.ID); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, s.onboardingFor(user.ID))
}
