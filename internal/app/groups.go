package app

// Scoped group administration.
//
// Permission matrix (enforced server-side on every handler; the web UI
// only hides controls, it is never the authority):
//
//	owner     everything in the group: delete the group, grant/revoke
//	          admin + moderator, edit name/description/rules/join
//	          approval, pin/unpin, remove any member (except self),
//	          remove any group post, approve/deny join requests.
//	admin     edit name/description/rules/join approval, pin/unpin,
//	          remove posts, remove moderator/member members (never the
//	          owner or another admin), approve/deny join requests,
//	          promote member -> moderator and demote moderator -> member
//	          (never grant or revoke admin).
//	moderator pin/unpin, remove posts, approve/deny join requests.
//	member    post and comment in the group.
//	non-member read public group posts; joining is immediate unless the
//	          group has join_approval on, in which case join creates a
//	          pending request a moderator+ must approve.
//
// Group roles are scoped to one group. They never set users.is_admin and
// no group handler touches wallets/ledger: every /api/admin/* and wallet
// handler keeps checking user.IsAdmin / the caller's own account, so a
// group admin gets 403 there (covered by groups_test.go). Site admins
// (users.is_admin) keep their existing platform-wide moderation bypass.
//
// Mutating group-admin actions are written to admin_audit_log through
// recordAdminAudit (platform.go) with action "group.*" and the actor's
// user id in admin_id, so site admins can review group moderation too.

import (
	"fmt"
	"net/http"
	"strings"
)

// migrateGroups is additive/idempotent: the join_approval flag plus the
// pending-request table. groups had no privacy field before this.
func (s *Server) migrateGroups() error {
	s.addColumn("groups", "join_approval", "INTEGER NOT NULL DEFAULT 0")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS group_join_requests(
  group_id INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(group_id,user_id));
CREATE INDEX IF NOT EXISTS idx_group_join_requests_group
  ON group_join_requests(group_id,created_at);`)
	return err
}

func (s *Server) registerGroupAdminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/groups/{id}", s.requireAuth(s.updateGroupSettings))
	mux.HandleFunc("DELETE /api/groups/{id}", s.requireAuth(s.deleteGroup))
	mux.HandleFunc("DELETE /api/groups/{id}/posts/{postId}", s.requireAuth(s.deleteGroupPost))
	mux.HandleFunc("DELETE /api/groups/{id}/members/{userId}", s.requireAuth(s.removeGroupMember))
	mux.HandleFunc("GET /api/groups/{id}/requests", s.requireAuth(s.listGroupJoinRequests))
	mux.HandleFunc("POST /api/groups/{id}/requests/{userId}/approve", s.requireAuth(s.approveGroupJoinRequest))
	mux.HandleFunc("POST /api/groups/{id}/requests/{userId}/deny", s.requireAuth(s.denyGroupJoinRequest))
}

// groupRoleRank orders the matrix: owner > admin > moderator > member.
func groupRoleRank(role string) int {
	switch role {
	case "owner":
		return 4
	case "admin":
		return 3
	case "moderator":
		return 2
	case "member":
		return 1
	}
	return 0
}

// groupExists distinguishes 404 (no such group) from 403 (exists, but
// the caller's group role is too low).
func (s *Server) groupExists(groupID int64) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM groups WHERE id=?`, groupID).Scan(&n)
	return n > 0
}

// requireGroupMinRole gates a handler on the caller's role in this one
// group. Site admins pass (platform moderation); group roles alone
// never satisfy any site-admin check elsewhere. Returns the caller's
// actual group role ("" for a non-member site admin).
func (s *Server) requireGroupMinRole(w http.ResponseWriter, groupID int64, user *User, minRole string) (string, bool) {
	if !s.groupExists(groupID) {
		fail(w, 404, "group not found")
		return "", false
	}
	role := s.s2GroupRole(groupID, user.ID)
	if user.IsAdmin || groupRoleRank(role) >= groupRoleRank(minRole) {
		return role, true
	}
	if minRole == "admin" {
		fail(w, 403, "only the group owner or a group admin can do that")
	} else {
		fail(w, 403, "only the group owner, a group admin or a group moderator can do that")
	}
	return role, false
}

// auditGroupAction records a group-admin action in the shared audit log.
func (s *Server) auditGroupAction(actorID int64, action string, groupID int64, detail string) {
	s.recordAdminAudit(actorID, "group."+action, "group", groupID, detail)
}

// notifyGroupModerators tells owner/admins/moderators about e.g. a new
// join request, without notifying the actor themselves.
func (s *Server) notifyGroupModerators(groupID, actorID int64, kind, text string) {
	rows, err := s.db.Query(`
		SELECT owner_id FROM groups WHERE id=?
		UNION SELECT user_id FROM s2_group_roles
		  WHERE group_id=? AND role IN ('admin','moderator')
		    AND EXISTS(SELECT 1 FROM group_members m
		               WHERE m.group_id=? AND m.user_id=s2_group_roles.user_id)`,
		groupID, groupID, groupID)
	if err != nil {
		return
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil && id != actorID {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		s.notify(id, actorID, kind, text, groupID)
	}
}

// updateGroupSettings: admin+ edits name/description/join approval.
// Pointer fields so a partial update cannot blank the rest.
func (s *Server) updateGroupSettings(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if _, ok := s.requireGroupMinRole(w, id, user, "admin"); !ok {
		return
	}
	var in struct {
		Name         *string `json:"name"`
		Description  *string `json:"description"`
		JoinApproval *bool   `json:"joinApproval"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	var name, description string
	var joinApproval int
	if err := s.db.QueryRow(`SELECT name,description,join_approval FROM groups WHERE id=?`, id).
		Scan(&name, &description, &joinApproval); err != nil {
		fail(w, 404, "group not found")
		return
	}
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
		if name == "" || len(name) > 100 {
			fail(w, 400, "group name is required (max 100 chars)")
			return
		}
	}
	if in.Description != nil {
		description = strings.TrimSpace(*in.Description)
		if len(description) > 500 {
			fail(w, 400, "group description must be 500 characters or fewer")
			return
		}
	}
	if in.JoinApproval != nil {
		joinApproval = boolInt(*in.JoinApproval)
	}
	if _, err := s.db.Exec(`UPDATE groups SET name=?,description=?,join_approval=? WHERE id=?`,
		name, description, joinApproval, id); err != nil {
		fail(w, 500, "could not update group")
		return
	}
	s.auditGroupAction(user.ID, "settings_update", id,
		fmt.Sprintf("name=%q joinApproval=%v", name, joinApproval == 1))
	g, err := scanGroup(s.db.QueryRow(groupSelect+`WHERE g.id=?`,
		append(groupSelectArgs(user.ID), id)...))
	if err != nil {
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, 200, g)
}

// deleteGroup: owner only (site admin moderation aside). Group posts go
// with the group; members/roles/settings/requests cascade by FK.
func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	var ownerID int64
	var name string
	if err := s.db.QueryRow(`SELECT owner_id,name FROM groups WHERE id=?`, id).
		Scan(&ownerID, &name); err != nil {
		fail(w, 404, "group not found")
		return
	}
	if ownerID != user.ID && !user.IsAdmin {
		fail(w, 403, "only the group owner can delete the group")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not delete group")
		return
	}
	defer tx.Rollback()
	// posts.group_id has no FK (added column), so remove them explicitly
	// or they would linger in feeds pointing at a deleted group.
	if _, err := tx.Exec(`DELETE FROM posts WHERE group_id=?`, id); err != nil {
		fail(w, 500, "could not delete group")
		return
	}
	if _, err := tx.Exec(`DELETE FROM groups WHERE id=?`, id); err != nil {
		fail(w, 500, "could not delete group")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not delete group")
		return
	}
	s.auditGroupAction(user.ID, "delete", id, fmt.Sprintf("deleted group %q", name))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// deleteGroupPost: the author, or moderator+ of this group. The post
// must belong to this group — a group role grants nothing outside it.
func (s *Server) deleteGroupPost(w http.ResponseWriter, r *http.Request, user *User) {
	groupID, postID := pathID(r, "id"), pathID(r, "postId")
	if !s.groupExists(groupID) {
		fail(w, 404, "group not found")
		return
	}
	var authorID, postGroup int64
	if err := s.db.QueryRow(`SELECT author_id,group_id FROM posts WHERE id=?`, postID).
		Scan(&authorID, &postGroup); err != nil || postGroup != groupID {
		fail(w, 404, "post not found in this group")
		return
	}
	role := s.s2GroupRole(groupID, user.ID)
	if authorID != user.ID && !user.IsAdmin && groupRoleRank(role) < groupRoleRank("moderator") {
		fail(w, 403, "only the author or a group moderator, admin or owner can remove this post")
		return
	}
	if _, err := s.db.Exec(`DELETE FROM posts WHERE id=? AND group_id=?`, postID, groupID); err != nil {
		fail(w, 500, "could not remove post")
		return
	}
	_, _ = s.db.Exec(`UPDATE s2_group_settings SET pinned_post_id=0 WHERE group_id=? AND pinned_post_id=?`,
		groupID, postID)
	if authorID != user.ID {
		s.notify(authorID, user.ID, "group_post_removed",
			"A moderator removed your post from a group", groupID)
		s.auditGroupAction(user.ID, "post_remove", groupID,
			fmt.Sprintf("removed post %d by user %d as %s", postID, authorID, role))
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// removeGroupMember: admin+ scoped — the owner may remove anyone except
// themselves; a group admin may remove moderators/members only, never
// the owner or another admin. Removal also drops any granted role, so
// rejoining later starts as a plain member.
func (s *Server) removeGroupMember(w http.ResponseWriter, r *http.Request, user *User) {
	groupID, targetID := pathID(r, "id"), pathID(r, "userId")
	actorRole, ok := s.requireGroupMinRole(w, groupID, user, "admin")
	if !ok {
		return
	}
	if targetID == user.ID {
		fail(w, 400, "use leave to remove yourself from the group")
		return
	}
	targetRole := s.s2GroupRole(groupID, targetID)
	if targetRole == "" {
		fail(w, 404, "that user is not a member of this group")
		return
	}
	if targetRole == "owner" {
		fail(w, 403, "the group owner cannot be removed")
		return
	}
	if !user.IsAdmin && actorRole != "owner" && groupRoleRank(targetRole) >= groupRoleRank("admin") {
		fail(w, 403, "group admins cannot remove other group admins")
		return
	}
	if _, err := s.db.Exec(`DELETE FROM group_members WHERE group_id=? AND user_id=?`,
		groupID, targetID); err != nil {
		fail(w, 500, "could not remove member")
		return
	}
	_, _ = s.db.Exec(`DELETE FROM s2_group_roles WHERE group_id=? AND user_id=?`, groupID, targetID)
	_, _ = s.db.Exec(`DELETE FROM group_join_requests WHERE group_id=? AND user_id=?`, groupID, targetID)
	s.notify(targetID, user.ID, "group_removed", "You were removed from a group", groupID)
	s.auditGroupAction(user.ID, "member_remove", groupID,
		fmt.Sprintf("removed user %d (%s) as %s", targetID, targetRole, actorRole))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- join requests (join_approval groups) ---

func (s *Server) listGroupJoinRequests(w http.ResponseWriter, r *http.Request, user *User) {
	id := pathID(r, "id")
	if _, ok := s.requireGroupMinRole(w, id, user, "moderator"); !ok {
		return
	}
	rows, err := s.db.Query(`SELECT u.id,u.name,u.username,u.avatar_url,req.created_at
		FROM group_join_requests req JOIN users u ON u.id=req.user_id
		WHERE req.group_id=? ORDER BY req.created_at, req.user_id LIMIT 200`, id)
	if err != nil {
		fail(w, 500, "could not load join requests")
		return
	}
	defer rows.Close()
	type request struct {
		UserID    int64  `json:"userId"`
		Name      string `json:"name"`
		Username  string `json:"username"`
		Avatar    string `json:"avatarUrl"`
		CreatedAt string `json:"createdAt"`
	}
	out := []request{}
	for rows.Next() {
		var req request
		if rows.Scan(&req.UserID, &req.Name, &req.Username, &req.Avatar, &req.CreatedAt) == nil {
			out = append(out, req)
		}
	}
	writeJSON(w, 200, map[string]any{"groupId": id, "requests": out})
}

func (s *Server) decideGroupJoinRequest(w http.ResponseWriter, r *http.Request, user *User, approve bool) {
	groupID, targetID := pathID(r, "id"), pathID(r, "userId")
	actorRole, ok := s.requireGroupMinRole(w, groupID, user, "moderator")
	if !ok {
		return
	}
	res, err := s.db.Exec(`DELETE FROM group_join_requests WHERE group_id=? AND user_id=?`,
		groupID, targetID)
	if err != nil {
		fail(w, 500, "could not update join request")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "no pending join request from that user")
		return
	}
	var name string
	_ = s.db.QueryRow(`SELECT name FROM groups WHERE id=?`, groupID).Scan(&name)
	if approve {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO group_members(group_id,user_id) VALUES(?,?)`,
			groupID, targetID); err != nil {
			fail(w, 500, "could not add member")
			return
		}
		s.notify(targetID, user.ID, "group_join_approved",
			"Your request to join "+name+" was approved", groupID)
		s.auditGroupAction(user.ID, "join_approve", groupID,
			fmt.Sprintf("approved user %d as %s", targetID, actorRole))
	} else {
		s.notify(targetID, user.ID, "group_join_denied",
			"Your request to join "+name+" was not approved", groupID)
		s.auditGroupAction(user.ID, "join_deny", groupID,
			fmt.Sprintf("denied user %d as %s", targetID, actorRole))
	}
	writeJSON(w, 200, map[string]any{"ok": true, "approved": approve})
}

func (s *Server) approveGroupJoinRequest(w http.ResponseWriter, r *http.Request, user *User) {
	s.decideGroupJoinRequest(w, r, user, true)
}

func (s *Server) denyGroupJoinRequest(w http.ResponseWriter, r *http.Request, user *User) {
	s.decideGroupJoinRequest(w, r, user, false)
}
