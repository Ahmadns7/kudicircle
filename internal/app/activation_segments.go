package app

// Feature 10: admin activation segments. Read-only reporting plus
// nudge copy DRAFTS (EN + Hausa) for a human to review and send
// through an approved channel later — this endpoint sends nothing.
// Real users only: test/banned/deactivated/demo accounts are
// excluded via agMarketplaceUser (see autopilot_growth.go).

import (
	"net/http"
	"strings"
	"time"
)

func (s *Server) registerActivationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/activation-segments", s.requireAuth(s.adminActivationSegments))
}

type activationUser struct {
	ID       int64    `json:"id"`
	Username string   `json:"username"`
	Reasons  []string `json:"reasons"`
}

type activationSegment struct {
	Key         string           `json:"key"`
	Label       string           `json:"label"`
	Description string           `json:"description"`
	Count       int              `json:"count"`
	Users       []activationUser `json:"users"` // capped at 50
	NudgeDraft  map[string]any   `json:"nudgeDraft"`
}

// activationSegmentDef drives one segment query. extraCols are three
// string expressions scanned after id/username and handed to reasons.
type activationSegmentDef struct {
	key, label, description string
	where                   string // additional WHERE on alias u (+ fp join)
	orderBy                 string
	extraCols               string
	reasons                 func(a, b, c string) []string
	draftEN, draftHA        string
}

func activationSegmentDefs() []activationSegmentDef {
	static := func(reasons ...string) func(string, string, string) []string {
		return func(string, string, string) []string { return reasons }
	}
	return []activationSegmentDef{
		{
			key:         "incomplete_profile",
			label:       "Incomplete profile",
			description: "Real users missing an avatar, a bio, or a freelancer headline.",
			where: `(TRIM(COALESCE(u.avatar_url,''))=''
				OR TRIM(COALESCE(u.bio,''))=''
				OR TRIM(COALESCE(fp.headline,''))='')`,
			orderBy:   "u.id ASC",
			extraCols: "COALESCE(u.avatar_url,''),COALESCE(u.bio,''),COALESCE(fp.headline,'')",
			reasons: func(avatar, bio, headline string) []string {
				out := []string{}
				if strings.TrimSpace(avatar) == "" {
					out = append(out, "missing_avatar")
				}
				if strings.TrimSpace(bio) == "" {
					out = append(out, "missing_bio")
				}
				if strings.TrimSpace(headline) == "" {
					out = append(out, "missing_freelancer_headline")
				}
				return out
			},
			draftEN: "Hi! Finish your KudiCircle profile: add a photo, a short bio, and your work headline. A complete profile helps clients find and trust you.",
			draftHA: "Sannu! Ka cika bayanan ka a KudiCircle: saka hotonka, rubuta ɗan bayani game da kanka, da taken aikinka. Wannan zai taimaka wa abokan ciniki su same ka cikin sauƙi.",
		},
		{
			key:         "verified_no_job",
			label:       "Verified, no job activity yet",
			description: "Email-verified real users with no proposal sent, no contract as a freelancer, and no job posted.",
			where: `u.email_verified=1
				AND NOT EXISTS(SELECT 1 FROM proposals p WHERE p.freelancer_id=u.id)
				AND NOT EXISTS(SELECT 1 FROM contracts c WHERE c.freelancer_id=u.id)
				AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.client_id=u.id)`,
			orderBy:   "u.id ASC",
			extraCols: "'','',''",
			reasons:   static("email_verified", "no_proposal_sent", "no_contract_as_freelancer", "no_job_posted"),
			draftEN:   "Hi! Your email is verified on KudiCircle. Browse open jobs and send your first proposal, or post a job of your own. Start today!",
			draftHA:   "Sannu! Imel ɗinka ya tabbata a KudiCircle. Ka duba ayyukan da ake da su, ka aika da tayinka na farko, ko ka wallafa aiki naka. Fara yau!",
		},
		{
			key:         "dormant_14d",
			label:       "Dormant 14+ days",
			description: "Real users last seen over 14 days ago who also joined over 14 days ago.",
			where: `COALESCE(u.last_seen,'')<>''
				AND u.last_seen < datetime('now','-14 days')
				AND u.created_at < datetime('now','-14 days')`,
			orderBy:   "u.last_seen ASC, u.id ASC",
			extraCols: "'','',''",
			reasons:   static("last_seen_over_14_days_ago", "joined_over_14_days_ago"),
			draftEN:   "Hi! We miss you on KudiCircle. There are new jobs and opportunities waiting — come back and take a look.",
			draftHA:   "Sannu! Mun yi kewarka a KudiCircle. Akwai sabbin ayyuka da dama da ke jiranka. Ka dawo ka duba abin da ke faruwa.",
		},
		{
			key:         "last_seen_unknown",
			label:       "Last seen unknown (unreliable)",
			description: "Real users with no last_seen stamp. Unreliable: legacy accounts may simply never have been stamped, so do not treat this as proof of inactivity.",
			where:       `COALESCE(u.last_seen,'')=''`,
			orderBy:     "u.created_at ASC, u.id ASC",
			extraCols:   "'','',''",
			reasons:     static("last_seen_unknown_unreliable"),
			draftEN:     "Hi! Sign in to KudiCircle to check open jobs and your messages. There are plenty of opportunities for you.",
			draftHA:     "Sannu! Ka shiga KudiCircle ka duba ayyuka da saƙonninka. Akwai dama da yawa a gare ka.",
		},
	}
}

func (s *Server) adminActivationSegments(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	segments := []activationSegment{}
	for _, def := range activationSegmentDefs() {
		seg := activationSegment{
			Key: def.key, Label: def.label, Description: def.description,
			Users: []activationUser{},
			NudgeDraft: map[string]any{
				"draft": true,
				"note":  "Draft copy only — review before any use; this endpoint sends nothing.",
				"en":    def.draftEN,
				"ha":    def.draftHA,
			},
		}
		from := `FROM users u LEFT JOIN freelancer_profiles fp ON fp.user_id=u.id
			WHERE ` + agMarketplaceUser("u") + ` AND (` + def.where + `)`
		_ = s.db.QueryRow(`SELECT COUNT(*) ` + from).Scan(&seg.Count)
		rows, err := s.db.Query(`SELECT u.id,u.username,` + def.extraCols + ` ` + from +
			` ORDER BY ` + def.orderBy + ` LIMIT 50`)
		if err == nil {
			for rows.Next() {
				var au activationUser
				var a, b, c string
				if rows.Scan(&au.ID, &au.Username, &a, &b, &c) == nil {
					au.Reasons = def.reasons(a, b, c)
					seg.Users = append(seg.Users, au)
				}
			}
			rows.Close()
		}
		segments = append(segments, seg)
	}
	writeJSON(w, 200, map[string]any{
		"generatedAt": time.Now().UTC().Format(time.RFC3339),
		"sending":     "none — segments and draft copy only, nothing is sent",
		"segments":    segments,
	})
}
