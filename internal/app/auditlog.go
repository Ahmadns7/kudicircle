package app

// Ops/admin batch item 12: admin audit-log viewer + session device
// list/revoke.
//
//   GET    /api/admin/audit-log            admin-only, filterable
//   GET    /api/me/devices                 own active sessions
//   DELETE /api/me/devices/{id}            revoke one own session
//   POST   /api/me/devices/revoke-others   revoke all but current
//   (the same three session routes are aliased under /api/me/sessions)
//
// This complements, and does not replace, the narrower endpoints that
// already exist: GET /api/admin/platform/audit-log (exact-action filter
// only, platform.go), GET /api/security/sessions (security2.go),
// DELETE /api/auth/sessions/{id} and POST /api/auth/logout-all
// (auth.go). The web UI falls back to those if these routes are not
// wired yet, so nothing breaks before the coordinator line lands.
//
// Coordinator wiring (1 line, in app.go Handler(), next to the other
// register*Routes calls):
//   s.registerAuditLogRoutes(mux)
// No migration is needed: admin_audit_log (platform.go/adminops.go)
// and sessions (app.go/auth.go) already exist. Session tokens are only
// ever stored hashed (auth.go sessionTokenHash) and are never returned
// here — sessions are identified by rowid, scoped to the caller.

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Server) registerAuditLogRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/audit-log", s.requireAuth(s.adminAuditLogViewer))
	mux.HandleFunc("GET /api/me/devices", s.requireAuth(s.myDevices))
	mux.HandleFunc("DELETE /api/me/devices/{id}", s.requireAuth(s.revokeMyDevice))
	mux.HandleFunc("POST /api/me/devices/revoke-others", s.requireAuth(s.revokeOtherDevices))
	mux.HandleFunc("GET /api/me/sessions", s.requireAuth(s.myDevices))
	mux.HandleFunc("DELETE /api/me/sessions/{id}", s.requireAuth(s.revokeMyDevice))
	mux.HandleFunc("POST /api/me/sessions/revoke-others", s.requireAuth(s.revokeOtherDevices))
}

// --- admin audit log viewer ---

type auditLogEntry struct {
	ID            int64  `json:"id"`
	AdminID       int64  `json:"adminId"`
	AdminName     string `json:"adminName"`
	AdminUsername string `json:"adminUsername"`
	Action        string `json:"action"`
	TargetType    string `json:"targetType"`
	TargetID      int64  `json:"targetId"`
	Detail        string `json:"detail"`
	CreatedAt     string `json:"createdAt"`
}

// escapeLike makes user input safe to embed in a LIKE pattern.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// auditLogBound parses a from/to filter. A bare date (YYYY-MM-DD) is
// treated as a whole UTC day: `from` starts at 00:00:00, `to` is
// exclusive of the next day so the named day is fully included. A full
// "YYYY-MM-DD HH:MM:SS" timestamp is used as-is (inclusive for `to`).
// Returns the SQL comparison value, whether it is an exclusive bound,
// and whether the input was valid.
func auditLogBound(raw string, isTo bool) (string, bool, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false, true
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		if isTo {
			return t.Add(24 * time.Hour).Format("2006-01-02 15:04:05"), true, true
		}
		return t.Format("2006-01-02 15:04:05"), false, true
	}
	if t, err := time.Parse("2006-01-02 15:04:05", raw); err == nil {
		return t.Format("2006-01-02 15:04:05"), false, true
	}
	return "", false, false
}

// adminAuditLogViewer lists admin_audit_log newest-first with filters:
// action (exact), q (substring over action/detail/target/admin name or
// username), adminId, targetType, targetId, from, to, limit, offset.
// Admin-only: non-admins get 403 and learn nothing about the log.
func (s *Server) adminAuditLogViewer(w http.ResponseWriter, r *http.Request, user *User) {
	if !platformRequireAdmin(w, user) {
		return
	}
	q := r.URL.Query()
	where := []string{}
	args := []any{}

	if action := strings.TrimSpace(q.Get("action")); action != "" {
		if len(action) > 64 {
			fail(w, 400, "action filter too long")
			return
		}
		where = append(where, "a.action=?")
		args = append(args, action)
	}
	if targetType := strings.TrimSpace(q.Get("targetType")); targetType != "" {
		if len(targetType) > 64 {
			fail(w, 400, "targetType filter too long")
			return
		}
		where = append(where, "a.target_type=?")
		args = append(args, targetType)
	}
	for _, f := range []struct{ param, column string }{
		{"adminId", "a.admin_id"}, {"targetId", "a.target_id"},
	} {
		if raw := strings.TrimSpace(q.Get(f.param)); raw != "" {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || id < 0 {
				fail(w, 400, f.param+" must be a non-negative integer")
				return
			}
			where = append(where, f.column+"=?")
			args = append(args, id)
		}
	}
	if search := strings.TrimSpace(q.Get("q")); search != "" {
		if len(search) > 100 {
			fail(w, 400, "search filter too long")
			return
		}
		like := "%" + escapeLike(search) + "%"
		where = append(where, `(a.action LIKE ? ESCAPE '\' OR a.detail LIKE ? ESCAPE '\'
			OR a.target_type LIKE ? ESCAPE '\' OR COALESCE(u.name,'') LIKE ? ESCAPE '\'
			OR COALESCE(u.username,'') LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like, like)
	}
	from, _, ok := auditLogBound(q.Get("from"), false)
	if !ok {
		fail(w, 400, "from must be YYYY-MM-DD or YYYY-MM-DD HH:MM:SS (UTC)")
		return
	}
	if from != "" {
		where = append(where, "a.created_at>=?")
		args = append(args, from)
	}
	to, toExclusive, ok := auditLogBound(q.Get("to"), true)
	if !ok {
		fail(w, 400, "to must be YYYY-MM-DD or YYYY-MM-DD HH:MM:SS (UTC)")
		return
	}
	if to != "" {
		if toExclusive {
			where = append(where, "a.created_at<?")
		} else {
			where = append(where, "a.created_at<=?")
		}
		args = append(args, to)
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = "WHERE " + strings.Join(where, " AND ")
	}
	// LEFT JOIN: an audit row must stay visible even if the admin
	// account is later removed.
	join := `FROM admin_audit_log a LEFT JOIN users u ON u.id=a.admin_id `

	var total int64
	if err := s.db.QueryRow(`SELECT COUNT(*) `+join+whereSQL, args...).Scan(&total); err != nil {
		fail(w, 500, "could not load audit log")
		return
	}

	limit := platformLimit(r, 100, 500)
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 100000 {
			fail(w, 400, "offset must be an integer between 0 and 100000")
			return
		}
		offset = n
	}

	rows, err := s.db.Query(`SELECT a.id,a.admin_id,COALESCE(u.name,''),COALESCE(u.username,''),
		a.action,a.target_type,a.target_id,a.detail,a.created_at `+
		join+whereSQL+` ORDER BY a.id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		fail(w, 500, "could not load audit log")
		return
	}
	defer rows.Close()
	entries := []auditLogEntry{}
	for rows.Next() {
		var e auditLogEntry
		if rows.Scan(&e.ID, &e.AdminID, &e.AdminName, &e.AdminUsername,
			&e.Action, &e.TargetType, &e.TargetID, &e.Detail, &e.CreatedAt) == nil {
			entries = append(entries, e)
		}
	}
	writeJSON(w, 200, map[string]any{
		"entries": entries, "total": total, "limit": limit, "offset": offset,
	})
}

// --- own session devices ---

type deviceSession struct {
	ID         int64  `json:"id"`
	Device     string `json:"device"`
	UserAgent  string `json:"userAgent"`
	IP         string `json:"ip"`
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt"`
	LastSeenAt string `json:"lastSeenAt"` // max(created, last used)
	ExpiresAt  string `json:"expiresAt"`
	Remember   bool   `json:"remember"`
	Current    bool   `json:"current"`
}

func currentSessionToken(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil {
		return c.Value
	}
	return ""
}

func isCurrentSession(token, current string) bool {
	return current != "" && (token == current || token == sessionTokenHash(current))
}

// myDevices lists the caller's own unexpired sessions with a friendly
// device label, IP and last-seen time. It also refreshes the current
// session's last_used_at (auth.go only sets it at sign-in), so "last
// seen" for this device is honest; other devices update when they next
// open this list.
func (s *Server) myDevices(w http.ResponseWriter, r *http.Request, user *User) {
	current := currentSessionToken(r)
	if current != "" {
		_, _ = s.db.Exec(`UPDATE sessions SET last_used_at=datetime('now')
			WHERE user_id=? AND token IN (?,?)`,
			user.ID, current, sessionTokenHash(current))
	}
	rows, err := s.db.Query(`SELECT rowid,token,created_at,last_used_at,user_agent,ip,remember,expires_at
		FROM sessions WHERE user_id=? AND expires_at > datetime('now') ORDER BY rowid DESC`, user.ID)
	if err != nil {
		fail(w, 500, "could not list sessions")
		return
	}
	defer rows.Close()
	sessions := []deviceSession{}
	for rows.Next() {
		var d deviceSession
		var token string
		var remember int
		if rows.Scan(&d.ID, &token, &d.CreatedAt, &d.LastUsedAt, &d.UserAgent,
			&d.IP, &remember, &d.ExpiresAt) == nil {
			d.Device = deviceLabel(d.UserAgent)
			d.Remember = remember == 1
			d.Current = isCurrentSession(token, current)
			d.LastSeenAt = d.LastUsedAt
			if d.CreatedAt > d.LastSeenAt {
				d.LastSeenAt = d.CreatedAt
			}
			sessions = append(sessions, d)
		}
	}
	writeJSON(w, 200, map[string]any{"sessions": sessions, "total": len(sessions)})
}

// revokeMyDevice deletes one of the caller's own sessions. The
// user_id scope is the authorization: another user's session id is
// indistinguishable from a nonexistent one (404 either way).
func (s *Server) revokeMyDevice(w http.ResponseWriter, r *http.Request, user *User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "invalid session id")
		return
	}
	// Was this the caller's current session? (Checked before delete so
	// we can clear the now-dead cookie.)
	current := currentSessionToken(r)
	wasCurrent := false
	if current != "" {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM sessions
			WHERE rowid=? AND user_id=? AND token IN (?,?)`,
			id, user.ID, current, sessionTokenHash(current)).Scan(&n)
		wasCurrent = n > 0
	}
	res, err := s.db.Exec(`DELETE FROM sessions WHERE rowid=? AND user_id=?`, id, user.ID)
	if err != nil {
		fail(w, 500, "could not revoke session")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "session not found")
		return
	}
	s.recordSecurityEventReq(r, user.ID, "session_revoked", "one device signed out")
	if wasCurrent {
		s.clearSessionCookie(w, r)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "revoked": 1, "current": wasCurrent})
}

// revokeOtherDevices signs out every session except the caller's
// current one ("sign out all other devices").
func (s *Server) revokeOtherDevices(w http.ResponseWriter, r *http.Request, user *User) {
	current := currentSessionToken(r)
	res, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND token NOT IN (?,?)`,
		user.ID, current, sessionTokenHash(current))
	if err != nil {
		fail(w, 500, "could not revoke sessions")
		return
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.recordSecurityEventReq(r, user.ID, "session_revoked",
			"all other devices signed out")
	}
	writeJSON(w, 200, map[string]any{"ok": true, "revoked": n})
}
