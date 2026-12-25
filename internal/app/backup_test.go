package app

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// rawGet performs a GET with an optional session cookie and returns the
// status, headers and raw body (the JSON testClient helpers cannot be
// used for a binary download).
func rawGet(t *testing.T, url, cookie string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, body
}

// rawPostJSON POSTs a JSON body (backup download now requires POST
// with step-up credentials) and returns status, headers, raw body.
func rawPostJSON(t *testing.T, url, cookie, body string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", req.URL.Scheme+"://"+req.URL.Host) // KC-02: like a browser
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, data
}

func writeBackupFile(t *testing.T, dir, name, content string, mtime time.Time) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestAdminLatestBackup(t *testing.T) {
	s, ts := newTestServer(t)
	backupDir := t.TempDir()
	t.Setenv("BACKUP_DIR", backupDir)

	// Backup download is master-only; second account is a regular user.
	admin := signup(t, ts, "admin@example.com", "Admin")
	if _, err := s.db.Exec(`UPDATE users SET staff_role='master',is_admin=1 WHERE id=?`, admin.userID); err != nil {
		t.Fatal(err)
	}
	member := signup(t, ts, "member@example.com", "Member")
	url := ts.URL + "/api/admin/backup/latest"

	// No backup yet: master with step-up gets 404, and auth, role and
	// step-up are all enforced first. Plain GET no longer downloads.
	const stepUp = `{"password":"mango-tractor-42"}`
	if status, _, _ := rawGet(t, url, admin.cookie); status == http.StatusOK {
		t.Fatalf("GET download must be refused, got 200")
	}
	if status, _, _ := rawPostJSON(t, url, "", stepUp); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: got %d, want 401", status)
	}
	if status, _, _ := rawPostJSON(t, url, member.cookie, stepUp); status != http.StatusForbidden {
		t.Fatalf("non-admin: got %d, want 403", status)
	}
	if status, _, body := rawPostJSON(t, url, admin.cookie, `{}`); status != http.StatusForbidden ||
		!bytes.Contains(body, []byte("stepUpRequired")) {
		t.Fatalf("master without step-up: got %d %s, want 403 stepUpRequired", status, body)
	}
	if status, _, _ := rawPostJSON(t, url, admin.cookie, stepUp); status != http.StatusNotFound {
		t.Fatalf("admin with no backups: got %d, want 404", status)
	}

	now := time.Now()
	writeBackupFile(t, backupDir, "circle-20261214T030000Z.db.gz", "old-backup", now.Add(-24*time.Hour))
	writeBackupFile(t, backupDir, "circle-20261215T030000Z.db.gz", "latest-backup-bytes", now)
	// Files that must never be served, even when newer.
	writeBackupFile(t, backupDir, "circle-20261215T030000Z.db.gz.sha256", "checksum", now)
	writeBackupFile(t, backupDir, "uploads-20261216T030000Z.tar.gz", "uploads", now.Add(time.Hour))
	writeBackupFile(t, backupDir, "circle-20261216T030000Z.db.gz.unverified", "unverified", now.Add(time.Hour))
	writeBackupFile(t, backupDir, "notes.txt", "notes", now.Add(time.Hour))
	// A symlink with a backup-looking name pointing outside the dir.
	outside := filepath.Join(t.TempDir(), "secret.db.gz")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outside, filepath.Join(backupDir, "circle-20261217T030000Z.db.gz"))

	status, header, body := rawPostJSON(t, url, admin.cookie, stepUp)
	if status != http.StatusOK {
		t.Fatalf("admin download: got %d (%s), want 200", status, body)
	}
	if string(body) != "latest-backup-bytes" {
		t.Fatalf("admin download body: got %q, want latest backup", body)
	}
	if got := header.Get("Content-Disposition"); got != `attachment; filename="circle-20261215T030000Z.db.gz"` {
		t.Fatalf("Content-Disposition: got %q", got)
	}
	if got := header.Get("Content-Type"); got != "application/gzip" {
		t.Fatalf("Content-Type: got %q, want application/gzip", got)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control: got %q, want no-store", got)
	}

	// Auth still enforced now that a backup exists.
	if status, _, _ := rawPostJSON(t, url, "", stepUp); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated with backup present: got %d, want 401", status)
	}
	if status, _, body := rawPostJSON(t, url, member.cookie, stepUp); status != http.StatusForbidden || string(body) == "latest-backup-bytes" {
		t.Fatalf("non-admin with backup present: got %d %q, want 403 without backup bytes", status, body)
	}
	if status, _, body := rawPostJSON(t, url, admin.cookie, `{}`); status != http.StatusForbidden || string(body) == "latest-backup-bytes" {
		t.Fatalf("master without step-up with backup present: got %d %q, want 403 without backup bytes", status, body)
	}
}
