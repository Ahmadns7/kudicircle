package app

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Search-as-you-type user picker (replaces all-users <select> lists).
//
// GET /api/users/search?q=<text> — authenticated, rate-limited per user.
// Returns at most 10 lightweight matches on name/username. Queries under
// 2 characters return an empty list (no directory enumeration). Excluded:
// self, banned, deactivated, test accounts (is_test=1), demo accounts,
// blocked in either direction, and non-discoverable / private-visibility
// accounts unless an accepted friend (same visibility rule as listUsers).
// Never returns email or other private fields.

type pickerUser struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Username  string `json:"username"`
	AvatarURL string `json:"avatarUrl"`
	Headline  string `json:"headline,omitempty"`
	Online    bool   `json:"online"`
	Verified  bool   `json:"verified"`
	// FriendStatus: none|pending_out|pending_in|accepted — lets the
	// message picker offer Add Friend instead of opening a chat.
	FriendStatus string `json:"friendStatus"`
}

func (s *Server) registerUserPickerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/users/search", s.requireAuth(s.searchUsersForPicker))
}

func (s *Server) searchUsersForPicker(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.rateLimitAuth(fmt.Sprintf("user-search:%d", user.ID), 60, time.Minute) {
		fail(w, 429, "too many searches — wait a moment and try again")
		return
	}
	q := strings.TrimSpace(strings.TrimPrefix(r.URL.Query().Get("q"), "@"))
	if len([]rune(q)) < 2 {
		writeJSON(w, 200, []pickerUser{})
		return
	}
	if len(q) > 60 {
		q = q[:60]
	}
	// Escape LIKE wildcards so %/_ in the query match literally.
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(q))
	contains := "%" + esc + "%"
	prefix := esc + "%"

	rows, err := s.db.Query(`SELECT u.id,u.name,u.username,u.avatar_url,u.headline,u.email_verified,
		(u.last_seen <> '' AND u.last_seen > datetime('now','-5 minutes')),
		COALESCE((SELECT CASE WHEN f.status='accepted' THEN 'accepted'
			WHEN f.requester_id=? THEN 'pending_out' ELSE 'pending_in' END
			FROM friendships f
			WHERE (f.requester_id=? AND f.addressee_id=u.id)
			   OR (f.requester_id=u.id AND f.addressee_id=?)),'none')
		FROM users u
		WHERE u.id<>? AND u.is_banned=0 AND u.is_test=0 AND u.deactivated_at=''
		AND lower(u.email) NOT LIKE '%@demo.kudicircle.local'
		AND lower(u.username) NOT LIKE 'demo\_%' ESCAPE '\'
		AND NOT EXISTS(SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id=? AND b.blocked_id=u.id) OR (b.blocker_id=u.id AND b.blocked_id=?))
		AND ((u.privacy_discoverable=1 AND u.privacy_visibility<>'private')
			OR EXISTS(SELECT 1 FROM friendships f WHERE f.status='accepted'
				AND ((f.requester_id=? AND f.addressee_id=u.id) OR (f.requester_id=u.id AND f.addressee_id=?))))
		AND (lower(u.name) LIKE ? ESCAPE '\' OR lower(u.username) LIKE ? ESCAPE '\')
		ORDER BY CASE
			WHEN lower(u.username)=? THEN 0
			WHEN lower(u.username) LIKE ? ESCAPE '\' THEN 1
			WHEN lower(u.name) LIKE ? ESCAPE '\' THEN 2
			ELSE 3 END, u.name
		LIMIT 10`,
		user.ID, user.ID, user.ID,
		user.ID, user.ID, user.ID, user.ID, user.ID,
		contains, contains, strings.ToLower(q), prefix, prefix)
	if err != nil {
		fail(w, 500, "could not search people")
		return
	}
	defer rows.Close()
	out := []pickerUser{}
	for rows.Next() {
		var p pickerUser
		var verified, online int
		if err := rows.Scan(&p.ID, &p.Name, &p.Username, &p.AvatarURL, &p.Headline, &verified, &online, &p.FriendStatus); err != nil {
			continue
		}
		p.Verified, p.Online = verified == 1, online == 1
		out = append(out, p)
	}
	writeJSON(w, 200, out)
}
