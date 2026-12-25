package app

// Admin-only download of the latest automated database backup
// (deploy/backup.sh writes circle-<timestamp>.db.gz + .sha256 sidecars
// into BACKUP_DIR; see deploy/BACKUP.md).
//
//	POST /api/admin/backup/latest  {password} or {totpCode}
//
// The route is wrapped in requireAuth, requires the master staff
// role, and requires a fresh step-up confirmation (password, or a
// TOTP code when 2FA is on) in the POST body — a stolen session
// cookie alone must not be enough to exfiltrate the full database.
// It takes no user-supplied path: it serves the newest
// file in the backup directory whose name matches the backup naming
// scheme exactly, so there is no path-traversal surface. Backups
// contain password hashes and private data — treat a downloaded file
// as a secret, and note the download is recorded in the admin audit log.

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// backupFilePattern matches exactly the names deploy/backup.sh produces
// (plus the legacy uncompressed .db form). Anything else in the backup
// directory — checksum sidecars, uploads archives, stray files — is
// never served.
var backupFilePattern = regexp.MustCompile(`^circle-\d{8}T\d{6}Z(-\d+)?\.db(\.gz)?$`)

// backupDir resolves where deploy/backup.sh writes: $BACKUP_DIR when
// set, otherwise a "backups" directory next to DATA_DIR (on the VM:
// ~/mercureal-chat/data -> ~/mercureal-chat/backups).
func (s *Server) backupDir() string {
	if v := strings.TrimSpace(os.Getenv("BACKUP_DIR")); v != "" {
		return v
	}
	return filepath.Join(filepath.Dir(s.dataDir), "backups")
}

// latestBackupFile returns the newest backup file in dir. Names embed a
// UTC timestamp, so lexical order is chronological; modification time
// breaks ties (e.g. a same-second "-<pid>" suffix).
func latestBackupFile(dir string) (string, os.FileInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, err
	}
	type candidate struct {
		name string
		info os.FileInfo
	}
	var candidates []candidate
	for _, entry := range entries {
		if !backupFilePattern.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			// entry.Info() does not follow symlinks, so a symlinked
			// "backup" pointing outside the directory is skipped.
			continue
		}
		candidates = append(candidates, candidate{entry.Name(), info})
	}
	if len(candidates) == 0 {
		return "", nil, os.ErrNotExist
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].name != candidates[j].name {
			return candidates[i].name > candidates[j].name
		}
		return candidates[i].info.ModTime().After(candidates[j].info.ModTime())
	})
	latest := candidates[0]
	return filepath.Join(dir, latest.name), latest.info, nil
}

func (s *Server) adminLatestBackup(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	// Master only: a full DB backup contains password hashes and all
	// private data, so ordinary admins must not be able to export it.
	if s.staffRole(user) != staffRoleMaster {
		s.recordSecurityEventReq(r, user.ID, "staff_access_denied",
			"POST /api/admin/backup/latest needs master")
		fail(w, 403, "master only")
		return
	}
	var in struct {
		Password      string `json:"password"`
		TOTPCode      string `json:"totpCode"`
		TwoFactorCode string `json:"twoFactorCode"`
	}
	_ = readJSON(r, &in)
	if !s.masterStepUp(w, r, user, "admin.backup.download", in.Password, in.TOTPCode, in.TwoFactorCode) {
		return
	}
	path, info, err := latestBackupFile(s.backupDir())
	if err != nil {
		fail(w, 404, "no backup available yet")
		return
	}
	file, err := os.Open(path)
	if err != nil {
		fail(w, 404, "no backup available yet")
		return
	}
	defer file.Close()
	// Re-check the opened file is the regular file we selected (guards
	// against the directory entry being swapped between list and open).
	if opened, err := file.Stat(); err != nil || !opened.Mode().IsRegular() ||
		opened.Size() != info.Size() || !opened.ModTime().Equal(info.ModTime()) {
		fail(w, 404, "no backup available yet")
		return
	}

	s.recordAdminAudit(user.ID, "backup.download_latest", "backup", 0, filepath.Base(path), r)

	contentType := "application/octet-stream"
	if strings.HasSuffix(path, ".gz") {
		contentType = "application/gzip"
	}
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Disposition", `attachment; filename="`+filepath.Base(path)+`"`)
	header.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// Zero modtime: no Last-Modified / conditional-request handling for
	// a file that must never be cached. ServeContent keeps the
	// Content-Type set above and streams the body (with range support).
	http.ServeContent(w, r, filepath.Base(path), time.Time{}, file)
}
