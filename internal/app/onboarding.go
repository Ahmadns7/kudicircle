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
	"net/http"
)

func (s *Server) migrateOnboarding() error {
	s.addColumn("users", "onboarding_dismissed", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "onboarding_password_skipped", "INTEGER NOT NULL DEFAULT 0")
	return nil
}

func (s *Server) registerOnboardingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me/onboarding", s.requireAuth(s.myOnboarding))
	mux.HandleFunc("POST /api/me/onboarding/dismiss", s.requireAuth(s.dismissOnboarding))
	mux.HandleFunc("POST /api/me/onboarding/skip-password", s.requireAuth(s.skipOnboardingPassword))
	mux.HandleFunc("POST /api/me/onboarding/skip-channel", s.requireAuth(s.skipOnboardingChannel))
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

type onboardingState struct {
	Steps     []onboardingStep `json:"steps"`
	Completed int              `json:"completed"`
	Total     int              `json:"total"`
	Percent   int              `json:"percent"`
	AllDone   bool             `json:"allDone"`
	Dismissed bool             `json:"dismissed"`
}

// onboardingFor computes the checklist from live rows. A paused service
// does not count as "listed" (it is not visible to buyers) and a withdrawn
// proposal does not count as "applied"; everything else is existence.
func (s *Server) onboardingFor(userID int64) onboardingState {
	var verified, dismissed, hasProfile, hasService, hasProposal, hasPassword, passwordSkipped int
	_ = s.db.QueryRow(`
SELECT email_verified, onboarding_dismissed,
 EXISTS(SELECT 1 FROM freelancer_profiles WHERE user_id=users.id AND headline<>''),
 EXISTS(SELECT 1 FROM services WHERE freelancer_id=users.id AND status='active'),
 EXISTS(SELECT 1 FROM proposals WHERE freelancer_id=users.id AND status<>'withdrawn'),
 has_password, onboarding_password_skipped
FROM users WHERE id=?`, userID).
		Scan(&verified, &dismissed, &hasProfile, &hasService, &hasProposal, &hasPassword, &passwordSkipped)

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
	completed := 0
	for _, step := range steps {
		if step.Done {
			completed++
		}
	}
	return onboardingState{
		Steps:     steps,
		Completed: completed,
		Total:     len(steps),
		Percent:   completed * 100 / len(steps),
		AllDone:   completed == len(steps),
		Dismissed: dismissed == 1,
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
