package app

// Feature 11: trust signals for a user profile. Honest, minimal,
// PII-free: bank verification is a boolean only (never bank name,
// account name, or last-4), escrow counts are strict (status
// 'completed' only; 'resolved' counts toward completedContracts but
// not completedEscrows), response stats are shown only with >=3
// measured responses, and phone verification is null because no
// phone number is collected anywhere — it is not faked.

import "net/http"

func (s *Server) registerTrustBadgesRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/users/{id}/trust-signals", s.requireAuth(s.userTrustSignals))
}

type trustResponseSignal struct {
	Label         string  `json:"label"` // '' until >=3 responses
	MedianMinutes float64 `json:"medianMinutes"`
	Responses     int     `json:"responses"`
}

type trustSignals struct {
	UserID             int64               `json:"userId"`
	BankNameVerified   bool                `json:"bankNameVerified"`
	CompletedEscrows   int                 `json:"completedEscrows"`
	CompletedContracts int                 `json:"completedContracts"`
	Response           trustResponseSignal `json:"response"`
	PhoneVerified      *bool               `json:"phoneVerified"` // always null: not collected
	PhoneNote          string              `json:"phoneNote"`
}

// trustSignalsFor computes the signals for one user. Missing
// optional tables (bank_accounts before its migration) read as
// false/0 rather than erroring.
func (s *Server) trustSignalsFor(userID int64) trustSignals {
	out := trustSignals{UserID: userID, PhoneVerified: nil, PhoneNote: "not collected"}
	var bankVerified int
	_ = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM bank_accounts
		WHERE user_id=? AND verified=1)`, userID).Scan(&bankVerified)
	out.BankNameVerified = bankVerified == 1
	_ = s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM contracts WHERE freelancer_id=? AND status='completed'),
		(SELECT COUNT(*) FROM contracts WHERE freelancer_id=? AND status IN ('completed','resolved'))`,
		userID, userID).Scan(&out.CompletedEscrows, &out.CompletedContracts)
	stats := s.discComputeResponseStats(userID)
	out.Response.Responses = stats.Responses
	if stats.Responses >= 3 {
		out.Response.Label = stats.Label
		out.Response.MedianMinutes = stats.MedianMinutes
	}
	// Below 3 responses: label stays '' and median 0 — honest empty,
	// no "usually responds" claim from one or two replies.
	return out
}

func (s *Server) userTrustSignals(w http.ResponseWriter, r *http.Request, user *User) {
	id, ok := s.discTargetUser(w, r, user)
	if !ok {
		return // 404 for anyone the viewer may not see, like discovery
	}
	writeJSON(w, 200, s.trustSignalsFor(id))
}
