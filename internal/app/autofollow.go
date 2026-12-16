package app

// Auto-follow the founder/admin (Lee, @sadiqahmadnasir7).
//
// Every new real signup automatically follows the admin, so new
// members see his posts/announcements from day one. It is a normal
// follows row: unfollowing works exactly as usual and is never
// re-added (the existing-user backfill below is one-time, guarded by
// an app_settings marker, precisely so an unfollow sticks).
//
// Excluded: the admin himself, test accounts (is_test, e.g.
// example.com verification signups), banned/deactivated accounts,
// and anyone with a block in either direction. The admin gets one
// ordinary "started following you" notification per new signup —
// the same as a manual follow — and a single summary notification
// for the one-time backfill, never one per backfilled user.

import "fmt"

const autoFollowBackfillKey = "autofollow_admin_backfill_v1"

// founderAdminID resolves the auto-follow target, or 0 if the admin
// account does not exist yet / is banned or deactivated.
func (s *Server) founderAdminID() int64 {
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM users
		WHERE username=? AND is_banned=0 AND deactivated_at=''`,
		founderUsername).Scan(&id)
	return id
}

// autoFollowAdmin makes userID follow the admin if eligible.
// Idempotent (INSERT OR IGNORE on the follows primary key).
// Returns true only when a new follow row was created.
func (s *Server) autoFollowAdmin(userID int64) bool {
	adminID := s.founderAdminID()
	if adminID == 0 || userID == adminID {
		return false
	}
	var eligible int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users
		WHERE id=? AND is_test=0 AND is_banned=0 AND deactivated_at=''`,
		userID).Scan(&eligible)
	if eligible == 0 || s.eitherBlocked(userID, adminID) {
		return false
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO follows(follower_id,followee_id)
		VALUES(?,?)`, userID, adminID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// autoFollowOnSignup is called from signup(); failure never blocks
// account creation.
func (s *Server) autoFollowOnSignup(userID int64, name string) {
	if s.autoFollowAdmin(userID) {
		s.notify(s.founderAdminID(), userID, "follow",
			name+" joined KudiCircle and is now following you", userID)
	}
}

// migrateAutoFollow backfills existing real users exactly once.
func (s *Server) migrateAutoFollow() error {
	if s.appSetting(autoFollowBackfillKey) != "" {
		return nil
	}
	adminID := s.founderAdminID()
	if adminID == 0 {
		// Admin account not created yet (fresh install): leave the
		// marker unset so the backfill runs once he exists. New
		// signups are covered by autoFollowOnSignup regardless.
		return nil
	}
	rows, err := s.db.Query(`SELECT id FROM users
		WHERE id<>? AND is_test=0 AND is_banned=0 AND deactivated_at=''`, adminID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	added := 0
	for _, id := range ids {
		if s.autoFollowAdmin(id) {
			added++
		}
	}
	if err := s.setAppSetting(autoFollowBackfillKey, "done"); err != nil {
		return err
	}
	if added > 0 {
		s.notify(adminID, adminID, "follow",
			fmt.Sprintf("%d existing members now follow you (auto-follow switched on)", added),
			adminID)
	}
	return nil
}
