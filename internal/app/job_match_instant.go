package app

// Instant skill-match job alerts (feature 9): when a job is created
// (or duplicated), opted-in freelancers whose profile skills overlap
// the job's skills are notified immediately instead of waiting for
// the hourly agScanAllJobAlerts sweep (autopilot_growth.go).
//
// Dedupe is shared across all three alert paths — instant (here),
// saved-search (notifyJobAlerts in market.go) and the hourly scan —
// via the job_match_alerts(user_id, job_id) primary key: whoever
// claims the row first sends the one job_alert notification for that
// (user, job) pair, the others skip. The claim is taken BEFORE
// notify(), so a notification suppressed inside notify() (category
// pref off, block, quiet handling) still consumes the claim; that
// matches the hourly scan's existing behaviour and keeps the
// exactly-once guarantee simple.
//
// Opt-in is job_alert_prefs.enabled=1 (default off). Saved-search
// alerts are NOT gated on that pref — the claim there only dedupes.

import (
	"log"
	"strings"
)

const (
	// instantJobMatchMaxNotify caps notifications sent for one job.
	instantJobMatchMaxNotify = 100
	// instantJobMatchScanLimit bounds opted-in candidates examined
	// per job (same bound as the hourly scan's LIMIT 500). Anyone
	// beyond it is still covered by the hourly sweep.
	instantJobMatchScanLimit = 500
)

// claimJobMatchAlert atomically claims the (user, job) alert slot.
// claimed=false with err=nil means another path already alerted this
// user about this job. Callers decide how to treat err: the instant
// path fails closed (no claim, no notify); the saved-search path
// fails open so a dedupe-table problem never breaks pre-existing
// saved-search alerts.
func (s *Server) claimJobMatchAlert(userID, jobID int64) (claimed bool, err error) {
	s.agEnsureSchema()
	res, err := s.db.Exec(`INSERT OR IGNORE INTO job_match_alerts(user_id,job_id) VALUES(?,?)`,
		userID, jobID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// notifySkillMatchesForJob sends instant job_alert notifications for
// a newly created job. Best-effort and self-contained: callers run it
// in a goroutine (`go s.notifySkillMatchesForJob(jobID)`) so it never
// blocks or fails job creation; panics are recovered and logged.
//
// Only open jobs from real clients alert (banned/test/demo/
// deactivated posters excluded, same rule as agMatchJobs), and only
// opted-in, real freelancers whose skills overlap (agSkillOverlap,
// exact case-insensitive) are notified — never the client. Wording
// reuses the hourly scan's format verbatim (EN only, consistent with
// the existing scan; notify() handles prefs/blocks/push/Telegram).
func (s *Server) notifySkillMatchesForJob(jobID int64) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[job-match-instant] job %d panic recovered: %v", jobID, rec)
		}
	}()
	if jobID <= 0 {
		return
	}
	s.agEnsureSchema()

	var clientID int64
	var title, skillsRaw string
	err := s.db.QueryRow(`SELECT j.client_id,j.title,j.skills_json
		FROM jobs j JOIN users u ON u.id=j.client_id
		WHERE j.id=? AND j.status='open' AND `+agMarketplaceUser("u"), jobID).
		Scan(&clientID, &title, &skillsRaw)
	if err != nil {
		return // missing / not open / non-real client: no alerts
	}
	jobSkills := parseSkills(skillsRaw)
	if len(jobSkills) == 0 {
		return
	}

	rows, err := s.db.Query(`SELECT p.user_id,fp.skills_json
		FROM job_alert_prefs p
		JOIN users u ON u.id=p.user_id
		JOIN freelancer_profiles fp ON fp.user_id=p.user_id
		WHERE p.enabled=1 AND p.user_id<>? AND `+agMarketplaceUser("u")+`
		ORDER BY p.user_id LIMIT ?`, clientID, instantJobMatchScanLimit)
	if err != nil {
		log.Printf("[job-match-instant] job %d candidate query failed: %v", jobID, err)
		return
	}
	type candidate struct {
		userID  int64
		matched []string
	}
	var matches []candidate
	for rows.Next() {
		var uid int64
		var raw string
		if rows.Scan(&uid, &raw) != nil {
			continue
		}
		matched := agSkillOverlap(parseSkills(raw), jobSkills)
		if len(matched) == 0 {
			continue
		}
		matches = append(matches, candidate{userID: uid, matched: matched})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Printf("[job-match-instant] job %d candidate scan failed: %v", jobID, err)
		return
	}

	sent := 0
	for _, m := range matches {
		if sent >= instantJobMatchMaxNotify {
			break
		}
		claimed, err := s.claimJobMatchAlert(m.userID, jobID)
		if err != nil {
			log.Printf("[job-match-instant] job %d claim for user %d failed: %v", jobID, m.userID, err)
			continue
		}
		if !claimed {
			continue // saved-search or hourly path already alerted them
		}
		sent++
		s.notify(m.userID, clientID, "job_alert",
			"New job matching your skills ("+strings.Join(m.matched, ", ")+"): "+title,
			jobID)
	}
}
