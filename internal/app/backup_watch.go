package app

// Backup staleness watchdog (read-only), run on every stuck-money
// sweep (hourly). deploy/backup.sh writes circle-<timestamp>.db.gz
// into s.backupDir() (see backup.go). This only stats files and emits
// ops events (enums only, 24h dedupe) — it never creates, deletes or
// downloads a backup.
//
//   - newest backup file older than 36h (or none at all):
//     sev3 backup_stale
//   - restore-drill marker .last-drill-ok in the backup dir missing
//     or older than 40 days: sev2 restore_drill_overdue
//
// The drill marker is touched by whoever runs a restore drill
// (e.g. `touch "$BACKUP_DIR/.last-drill-ok"` after a verified restore
// into a scratch DB); nothing here creates it automatically, so a
// fresh marker always means a human/agent actually drilled.

import (
	"os"
	"path/filepath"
	"time"
)

const (
	backupStaleAfter      = 36 * time.Hour
	restoreDrillOverdueIn = 40 * 24 * time.Hour
	backupDrillMarkerName = ".last-drill-ok"
)

type backupWatchFinding struct {
	typ         string
	severity    int
	summaryCode string
}

// backupWatchFindings is the pure check: given a backup dir and the
// current time, which watchdog events should fire?
func backupWatchFindings(dir string, now time.Time) []backupWatchFinding {
	var findings []backupWatchFinding
	_, info, err := latestBackupFile(dir)
	switch {
	case err != nil:
		// No backup file (or unreadable dir): at least as urgent as
		// a stale one.
		findings = append(findings, backupWatchFinding{"backup_stale", 3, "backup_missing"})
	case now.Sub(info.ModTime()) > backupStaleAfter:
		findings = append(findings, backupWatchFinding{"backup_stale", 3, "backup_stale"})
	}
	marker, err := os.Stat(filepath.Join(dir, backupDrillMarkerName))
	if err != nil || !marker.Mode().IsRegular() || now.Sub(marker.ModTime()) > restoreDrillOverdueIn {
		findings = append(findings, backupWatchFinding{"restore_drill_overdue", 2, "restore_drill_overdue"})
	}
	return findings
}

// checkBackupWatch emits the current findings as ops events
// (entity system/backup, 24h dedupe window).
func (s *Server) checkBackupWatch() {
	for _, f := range backupWatchFindings(s.backupDir(), time.Now()) {
		emitOpsEventWindow(s.db, f.typ, f.severity, "system", "backup",
			f.summaryCode, "investigate", 24*time.Hour)
	}
}
