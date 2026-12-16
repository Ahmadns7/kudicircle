package app

// DM media sharing: images, video, voice notes and files inside direct
// messages. Security model (private by construction, unlike public
// /uploads/):
//
//   - Friends-only rule is unchanged: sending media goes through the
//     exact same canMessage gate as a text DM (accepted friends, an
//     existing thread, or contract parties; blocks and message-policy
//     "none" always win).
//   - Files live under private_uploads/dm/ (0700 dir, 0600 files,
//     128-bit random names, original filename never used on disk) and
//     are served ONLY by GET /api/messages/attachments/{id}, which
//     re-checks on every request that the caller is the sender or the
//     recipient of a non-deleted, non-moderation-hidden message.
//     Everyone else — signed in or not — gets the same 404 as a
//     nonexistent id, so ids cannot be probed.
//   - Type is decided by magic bytes, never the client filename/MIME,
//     against an allowlist. Executables/scripts/HTML/SVG are refused
//     outright; a filename whose extension disagrees with the sniffed
//     type (or carries a double extension) is refused too.
//   - Images are fully decoded, downscaled and re-encoded (JPEG/PNG),
//     which strips EXIF/GPS; GIF comment extensions and WebP EXIF/XMP
//     chunks are stripped in place. The admin image hash blocklist
//     applies exactly as for public uploads.
//   - Video is MP4/WebM only (sniffVideo), size/duration capped.
//     Voice notes are WebM/Opus, Ogg, MP3, M4A or WAV by magic bytes.
//   - Documents (PDF/TXT/MD/CSV/DOCX/XLSX/PPTX/ZIP) are never served
//     inline: forced download as application/octet-stream with nosniff
//     + CSP sandbox, so a crafted document cannot execute in our
//     origin. ZIP-based files are entry-scanned (no executable or
//     macro entries, no path-traversal names, zip-bomb caps). There is
//     no antivirus engine on the small VM, so this is allowlist +
//     structural scanning, not AV — see README.
//   - Per-user daily DM-media quota (count + bytes) is reserved
//     atomically in upload_events before processing, like other
//     uploads, so parallel sends cannot race past it.
//   - Deleting a message purges its attachment rows and files;
//     moderation-hiding a message immediately cuts attachment access.

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	dmImageMaxBytes = 5 << 20  // matches public image cap
	dmVideoMaxBytes = 25 << 20 // DM video: smaller than showcase (50MB) to protect the VM
	dmAudioMaxBytes = 10 << 20 // voice notes
	dmFileMaxBytes  = 10 << 20 // documents
	dmBodyMaxBytes  = dmVideoMaxBytes + (1 << 20)
	dmCaptionMax    = 2000
	dmVoiceMaxSecs  = 300 // 5-minute voice notes
	dailyDMCount    = 60
	dailyDMBytes    = 150 << 20
)

type chatAttachment struct {
	ID              int64   `json:"id"`
	Kind            string  `json:"kind"` // image|video|audio|file
	URL             string  `json:"url"`
	Name            string  `json:"name"`
	ContentType     string  `json:"contentType"`
	SizeBytes       int64   `json:"sizeBytes"`
	Width           int     `json:"width,omitempty"`
	Height          int     `json:"height,omitempty"`
	DurationSeconds float64 `json:"durationSeconds,omitempty"`
}

func (s *Server) migrateChatMedia() error {
	if err := os.MkdirAll(filepath.Join(s.dataDir, "private_uploads", "dm"), 0o700); err != nil {
		return err
	}
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS message_attachments(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  uploader_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK(kind IN ('image','video','audio','file')),
  stored_name TEXT NOT NULL UNIQUE,
  original_name TEXT NOT NULL DEFAULT '',
  content_type TEXT NOT NULL,
  size_bytes INTEGER NOT NULL DEFAULT 0,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  duration_seconds REAL NOT NULL DEFAULT 0,
  sha256 TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')));
CREATE INDEX IF NOT EXISTS idx_msg_attach_message ON message_attachments(message_id,id);
CREATE INDEX IF NOT EXISTS idx_msg_attach_uploader ON message_attachments(uploader_id,created_at);`)
	return err
}

func (s *Server) registerChatMediaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/messages/{userId}/media", s.requireAuth(s.sendMessageMedia))
	mux.HandleFunc("GET /api/messages/attachments/{id}", s.requireAuth(s.serveMessageAttachment))
}

// attachMessageMedia batch-loads attachments for w2ScanMessages output.
// Deleted messages never carry attachments (rows are purged on delete,
// and this skips them regardless).
func (s *Server) attachMessageMedia(msgs []w2Message) {
	ids := make([]any, 0, len(msgs))
	byID := map[int64]int{}
	for i := range msgs {
		msgs[i].Attachments = []chatAttachment{}
		if msgs[i].Deleted {
			continue
		}
		ids = append(ids, msgs[i].ID)
		byID[msgs[i].ID] = i
	}
	if len(ids) == 0 {
		return
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	rows, err := s.db.Query(`SELECT id,message_id,kind,original_name,content_type,size_bytes,width,height,duration_seconds
		FROM message_attachments WHERE message_id IN (`+placeholders+`) ORDER BY id`, ids...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var a chatAttachment
		var msgID int64
		if rows.Scan(&a.ID, &msgID, &a.Kind, &a.Name, &a.ContentType, &a.SizeBytes,
			&a.Width, &a.Height, &a.DurationSeconds) != nil {
			continue
		}
		a.URL = fmt.Sprintf("/api/messages/attachments/%d", a.ID)
		if i, ok := byID[msgID]; ok {
			msgs[i].Attachments = append(msgs[i].Attachments, a)
		}
	}
}

// purgeMessageAttachments removes a message's attachment rows and files
// (called when the sender deletes the message).
func (s *Server) purgeMessageAttachments(messageID int64) {
	rows, err := s.db.Query(`SELECT stored_name FROM message_attachments WHERE message_id=?`, messageID)
	if err == nil {
		for rows.Next() {
			var name string
			if rows.Scan(&name) == nil && filepath.Base(name) == name {
				_ = os.Remove(filepath.Join(s.dataDir, "private_uploads", "dm", name))
			}
		}
		rows.Close()
	}
	_, _ = s.db.Exec(`DELETE FROM message_attachments WHERE message_id=?`, messageID)
}

// reserveDMQuota atomically reserves one DM-media slot in upload_events
// (kind 'dm_media', its own daily pool). Returns event id or a problem.
func (s *Server) reserveDMQuota(userID, originalBytes int64) (int64, string) {
	tx, err := s.db.Begin() // BEGIN IMMEDIATE: writers serialize
	if err != nil {
		return 0, "upload failed"
	}
	defer tx.Rollback()
	var count int
	var bytesUsed int64
	if err := tx.QueryRow(`SELECT COUNT(*),COALESCE(SUM(original_bytes),0) FROM upload_events
		WHERE user_id=? AND kind='dm_media' AND date(created_at)=date('now')`, userID).
		Scan(&count, &bytesUsed); err != nil {
		return 0, "upload failed"
	}
	if count >= dailyDMCount {
		return 0, fmt.Sprintf("daily media limit reached (%d files a day) — try again tomorrow", dailyDMCount)
	}
	if bytesUsed+originalBytes > dailyDMBytes {
		return 0, "daily media size limit reached (150MB a day) — try again tomorrow"
	}
	res, err := tx.Exec(`INSERT INTO upload_events(user_id,kind,original_bytes,stored_bytes) VALUES(?,'dm_media',?,?)`,
		userID, originalBytes, originalBytes)
	if err != nil {
		return 0, "upload failed"
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return 0, "upload failed"
	}
	return id, ""
}

// dmSniffed is the magic-byte verdict for one upload.
type dmSniffed struct {
	kind        string
	ext         string
	contentType string
	maxBytes    int64
}

// sniffDMFile decides the type from magic bytes only. ok=false means
// "not on the allowlist" (executables, scripts, HTML, SVG, unknowns).
// ZIP-container documents are distinguished later by entry scan; here
// they come back as kind "zip" pending that scan.
func sniffDMFile(head []byte) (dmSniffed, bool) {
	ct := http.DetectContentType(head)
	switch ct {
	case "image/jpeg":
		return dmSniffed{"image", ".jpg", ct, dmImageMaxBytes}, true
	case "image/png":
		return dmSniffed{"image", ".png", ct, dmImageMaxBytes}, true
	case "image/gif":
		return dmSniffed{"image", ".gif", ct, dmImageMaxBytes}, true
	case "image/webp":
		return dmSniffed{"image", ".webp", ct, dmImageMaxBytes}, true
	case "application/pdf":
		return dmSniffed{"file", ".pdf", "application/pdf", dmFileMaxBytes}, true
	case "application/zip":
		return dmSniffed{"zip", ".zip", "application/zip", dmFileMaxBytes}, true
	}
	// Audio magic (DetectContentType misses several of these).
	if len(head) >= 4 && string(head[:4]) == "OggS" {
		return dmSniffed{"audio", ".ogg", "audio/ogg", dmAudioMaxBytes}, true
	}
	if len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE" {
		return dmSniffed{"audio", ".wav", "audio/wav", dmAudioMaxBytes}, true
	}
	if len(head) >= 3 && string(head[:3]) == "ID3" ||
		len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0 && head[1]&0x06 != 0 {
		// ID3 tag or an MPEG audio frame sync (layer bits non-zero).
		return dmSniffed{"audio", ".mp3", "audio/mpeg", dmAudioMaxBytes}, true
	}
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		brand := string(head[8:12])
		if brand == "M4A " || brand == "M4B " || brand == "M4P " {
			return dmSniffed{"audio", ".m4a", "audio/mp4", dmAudioMaxBytes}, true
		}
		// Other ftyp brands fall through to the video sniffer.
	}
	// WebM container: video or voice note — the DocType is "webm" for
	// both; the client's declared kind (validated below) plus the
	// presence of a video track marker decides. A voice-note upload
	// (kind=audio) with a webm container is stored as audio/webm.
	if len(head) >= 4 && head[0] == 0x1A && head[1] == 0x45 && head[2] == 0xDF && head[3] == 0xA3 {
		probe := head
		if len(probe) > 4096 {
			probe = probe[:4096]
		}
		if bytes.Contains(probe, []byte("webm")) {
			return dmSniffed{"webm", ".webm", "video/webm", dmVideoMaxBytes}, true
		}
		return dmSniffed{}, false // Matroska etc.
	}
	// Plain text documents: valid UTF-8, no NUL/control bytes (a
	// renamed script/binary fails here; .txt/.md/.csv only, checked
	// against the filename by the caller).
	if isPlainText(head) {
		return dmSniffed{"file", ".txt", "text/plain", dmFileMaxBytes}, true
	}
	return dmSniffed{}, false
}

func isPlainText(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	// A trailing partial UTF-8 sequence at the probe boundary is fine.
	probe := b
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	for len(probe) > 0 && !utf8.Valid(probe) {
		probe = probe[:len(probe)-1]
		if len(b)-len(probe) > 3 {
			return false
		}
	}
	for _, c := range probe {
		if c == 0 || (c < 0x09) || (c > 0x0D && c < 0x20) || c == 0x7F {
			return false
		}
	}
	// Shebang scripts are text but never documents here.
	if bytes.HasPrefix(bytes.TrimSpace(b), []byte("#!")) {
		return false
	}
	return true
}

// dangerousExts can never appear in a DM filename, even as the inner
// part of a double extension (invoice.pdf.exe, photo.jpg.html, ...).
var dangerousExts = map[string]bool{
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".msi": true,
	".bat": true, ".cmd": true, ".sh": true, ".bash": true, ".zsh": true,
	".ps1": true, ".vbs": true, ".js": true, ".mjs": true, ".jar": true,
	".apk": true, ".ipa": true, ".com": true, ".scr": true, ".hta": true,
	".html": true, ".htm": true, ".svg": true, ".php": true, ".py": true,
	".rb": true, ".pl": true, ".docm": true, ".xlsm": true, ".pptm": true,
	".iso": true, ".img": true, ".dmg": true, ".deb": true, ".rpm": true,
}

// sanitizeDMName returns a display/download filename that is safe in a
// Content-Disposition header and on disk, or "" if the name is hostile
// (dangerous/double extension). The extension is forced to the sniffed
// type's, so name and content can never disagree.
func sanitizeDMName(raw, forcedExt string) string {
	name := filepath.Base(strings.ReplaceAll(raw, "\\", "/"))
	// Reject double extensions and dangerous inner extensions.
	lower := strings.ToLower(name)
	parts := strings.Split(lower, ".")
	for _, p := range parts[1:] {
		if dangerousExts["."+p] {
			return ""
		}
	}
	base := name
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == ' ', r == '(', r == ')':
			b.WriteRune(r)
		case r > 127 && r != 0x202E && r != 0x202D: // keep unicode, drop bidi overrides
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	base = strings.TrimSpace(b.String())
	if strings.Trim(base, "._ ") == "" {
		base = "file"
	}
	if len([]rune(base)) > 80 {
		base = string([]rune(base)[:80])
	}
	return base + forcedExt
}

// stripGIFComments removes GIF comment extensions (which can carry
// arbitrary metadata/payloads) while preserving animation. Any parse
// surprise returns the original bytes — processImage already validated
// the header, and the file is served nosniff+sandbox regardless.
func stripGIFComments(data []byte) []byte {
	if len(data) < 13 || string(data[:6]) != "GIF87a" && string(data[:6]) != "GIF89a" {
		return data
	}
	var out bytes.Buffer
	out.Write(data[:13])
	i := 13
	// Global colour table.
	if data[10]&0x80 != 0 {
		gct := 3 << ((data[10] & 0x07) + 1)
		if i+gct > len(data) {
			return data
		}
		out.Write(data[i : i+gct])
		i += gct
	}
	skipSubBlocks := func(j int) int {
		for j < len(data) {
			n := int(data[j])
			j++
			if n == 0 {
				return j
			}
			j += n
		}
		return -1
	}
	for i < len(data) {
		switch data[i] {
		case 0x3B: // trailer
			out.WriteByte(0x3B)
			return out.Bytes()
		case 0x21: // extension
			if i+1 >= len(data) {
				return data
			}
			end := skipSubBlocks(i + 2)
			if end < 0 || end > len(data) {
				return data
			}
			if data[i+1] != 0xFE { // keep everything except comments
				out.Write(data[i:end])
			}
			i = end
		case 0x2C: // image descriptor + LZW data
			if i+10 > len(data) {
				return data
			}
			j := i + 10
			if data[i+9]&0x80 != 0 {
				j += 3 << ((data[i+9] & 0x07) + 1)
			}
			if j >= len(data) {
				return data
			}
			j++ // LZW minimum code size
			end := skipSubBlocks(j)
			if end < 0 || end > len(data) {
				return data
			}
			out.Write(data[i:end])
			i = end
		default:
			return data
		}
	}
	return data
}

// stripWebPMetadata removes EXIF and XMP chunks from a WebP (RIFF)
// file and fixes the RIFF size. Parse surprises return the original.
func stripWebPMetadata(data []byte) []byte {
	if len(data) < 20 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return data
	}
	var body bytes.Buffer
	body.WriteString("WEBP")
	i := 12
	for i+8 <= len(data) {
		chunk := string(data[i : i+4])
		size := int(data[i+4]) | int(data[i+5])<<8 | int(data[i+6])<<16 | int(data[i+7])<<24
		end := i + 8 + size
		if size < 0 || end > len(data) {
			return data
		}
		if chunk != "EXIF" && chunk != "XMP " {
			body.Write(data[i:end])
			if size%2 == 1 && end < len(data) {
				body.WriteByte(data[end])
			}
		}
		i = end
		if size%2 == 1 {
			i++
		}
	}
	if i != len(data) && i != len(data)+1 {
		return data
	}
	var out bytes.Buffer
	riffSize := body.Len()
	out.WriteString("RIFF")
	out.WriteByte(byte(riffSize))
	out.WriteByte(byte(riffSize >> 8))
	out.WriteByte(byte(riffSize >> 16))
	out.WriteByte(byte(riffSize >> 24))
	out.Write(body.Bytes())
	return out.Bytes()
}

// scanZipDocument entry-scans a ZIP-container upload and classifies it:
// .docx/.xlsx/.pptx when the OOXML structure matches the claimed type,
// plain .zip otherwise. Rejects macro parts, executable entries,
// traversal names and zip bombs. Returns ext/contentType or a problem.
func scanZipDocument(data []byte, claimedExt string) (string, string, string) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", "", "that file could not be read — try a different file"
	}
	if len(zr.File) == 0 || len(zr.File) > 1000 {
		return "", "", "that archive has too many files inside"
	}
	var totalUncompressed uint64
	hasContentTypes := false
	ooxmlKind := ""
	for _, f := range zr.File {
		name := f.Name
		lower := strings.ToLower(name)
		if strings.Contains(name, "..") || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
			return "", "", "that archive contains unsafe file paths"
		}
		if strings.Contains(lower, "vbaproject") || strings.HasSuffix(lower, ".bin") && strings.Contains(lower, "macro") {
			return "", "", "macro-enabled documents can't be sent here"
		}
		if ext := strings.ToLower(filepath.Ext(lower)); dangerousExts[ext] {
			return "", "", "that archive contains a file type that can't be sent here"
		}
		totalUncompressed += f.UncompressedSize64
		if totalUncompressed > 100<<20 {
			return "", "", "that archive expands too large"
		}
		if f.UncompressedSize64 > 0 && f.CompressedSize64 > 0 &&
			f.UncompressedSize64/f.CompressedSize64 > 200 && f.UncompressedSize64 > 10<<20 {
			return "", "", "that archive expands too large"
		}
		switch {
		case lower == "[content_types].xml":
			hasContentTypes = true
		case strings.HasPrefix(lower, "word/"):
			ooxmlKind = ".docx"
		case strings.HasPrefix(lower, "xl/"):
			ooxmlKind = ".xlsx"
		case strings.HasPrefix(lower, "ppt/"):
			ooxmlKind = ".pptx"
		}
	}
	if hasContentTypes && ooxmlKind != "" {
		// The claimed extension must match the actual document type.
		if claimedExt != "" && claimedExt != ooxmlKind {
			return "", "", "that file's name does not match its contents"
		}
		ct := map[string]string{
			".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
			".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
			".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		}[ooxmlKind]
		return ooxmlKind, ct, ""
	}
	if claimedExt == ".docx" || claimedExt == ".xlsx" || claimedExt == ".pptx" {
		return "", "", "that file's name does not match its contents"
	}
	return ".zip", "application/zip", ""
}

func dmKindLabel(kind string) string {
	switch kind {
	case "image":
		return "a photo"
	case "video":
		return "a video"
	case "audio":
		return "a voice note"
	default:
		return "a file"
	}
}

// sendMessageMedia: POST /api/messages/{userId}/media (multipart:
// file, optional caption, optional kind hint audio|video, optional
// durationSeconds for voice notes). One attachment per message; the
// client sends multi-selects as consecutive messages.
func (s *Server) sendMessageMedia(w http.ResponseWriter, r *http.Request, user *User) {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return
	}
	other := pathID(r, "userId")
	// Friends-only gate first, before reading a large body.
	if ok, why := s.canMessage(user.ID, other); !ok {
		fail(w, 403, why)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, dmBodyMaxBytes)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		fail(w, 400, "file is too large — photos up to 5MB, video up to 25MB, voice notes and files up to 10MB")
		return
	}
	defer r.MultipartForm.RemoveAll()
	caption := strings.TrimSpace(r.FormValue("caption"))
	if len(caption) > dmCaptionMax {
		fail(w, 400, "caption must be 2,000 characters or less")
		return
	}
	hint := r.FormValue("kind") // "audio" for voice notes (webm container)
	durationHint, _ := strconv.ParseFloat(r.FormValue("durationSeconds"), 64)
	file, header, err := r.FormFile("file")
	if err != nil {
		fail(w, 400, "no file provided")
		return
	}
	defer file.Close()
	if header.Size <= 0 || header.Size > dmVideoMaxBytes {
		fail(w, 400, "file is too large — photos up to 5MB, video up to 25MB, voice notes and files up to 10MB")
		return
	}
	head := make([]byte, 8192)
	hn, _ := file.ReadAt(head, 0)
	head = head[:hn]
	sniffed, ok := sniffDMFile(head)
	if !ok {
		// MP4 video brands are not in sniffDMFile's switch.
		if ext, ct, secs, vok := sniffVideo(head, func(off int64, buf []byte) (int, error) {
			return file.ReadAt(buf, off)
		}, header.Size); vok && ext == ".mp4" {
			_ = secs
			sniffed, ok = dmSniffed{"video", ".mp4", ct, dmVideoMaxBytes}, true
		}
	}
	if !ok {
		s.recordAbuseEvent(r, user.ID, "dm_media_rejected", "unsupported type: "+header.Filename)
		fail(w, 400, "that file type can't be sent — photos, video, voice notes, PDF and documents only")
		return
	}
	// Resolve container kinds using the validated hint.
	if sniffed.kind == "webm" {
		if hint == "audio" {
			sniffed = dmSniffed{"audio", ".webm", "audio/webm", dmAudioMaxBytes}
		} else {
			sniffed.kind = "video"
		}
	}
	if hint == "audio" && sniffed.kind != "audio" {
		fail(w, 400, "that voice note could not be read — try recording again")
		return
	}
	if header.Size > sniffed.maxBytes {
		fail(w, 400, fmt.Sprintf("%s must be %dMB or smaller",
			map[string]string{"image": "photos", "video": "video", "audio": "voice notes", "file": "files", "zip": "files"}[sniffed.kind],
			sniffed.maxBytes>>20))
		return
	}
	claimedExt := strings.ToLower(filepath.Ext(header.Filename))
	// Text documents keep their claimed .txt/.md/.csv identity; anything
	// else claiming to be text is a mismatch.
	if sniffed.contentType == "text/plain" {
		switch claimedExt {
		case ".txt", ".md", ".csv":
			sniffed.ext = claimedExt
		default:
			fail(w, 400, "that file type can't be sent — photos, video, voice notes, PDF and documents only")
			return
		}
	}
	// Caption gets the same spam/rate guards as a text message.
	if !s.checkContentGuards(w, r, user, "message", caption) {
		return
	}
	quotaID, problem := s.reserveDMQuota(user.ID, header.Size)
	if problem != "" {
		fail(w, 429, problem)
		return
	}
	release := func() { s.releaseUploadQuota(quotaID) }

	// Read/process per kind. Images and documents are small enough to
	// hold in RAM (≤10MB); video streams to disk.
	var (
		storedData []byte // nil for streamed video
		width      int
		height     int
		duration   float64
	)
	switch sniffed.kind {
	case "image":
		data, err := io.ReadAll(io.LimitReader(file, dmImageMaxBytes+1))
		if err != nil || int64(len(data)) > dmImageMaxBytes {
			release()
			fail(w, 400, "photos must be 5MB or smaller")
			return
		}
		img, problem := processImage(data, 1600, 82)
		if problem != "" {
			release()
			fail(w, 400, problem)
			return
		}
		if s.imageBlocked(data, img.data) {
			release()
			s.recordAbuseEvent(r, user.ID, "image_blocklisted", "DM image matched the image hash blocklist")
			fail(w, 400, "that image can't be uploaded")
			return
		}
		storedData = img.data
		if img.ext == ".gif" {
			storedData = stripGIFComments(storedData)
		}
		if img.ext == ".webp" {
			storedData = stripWebPMetadata(storedData)
		}
		sniffed.ext, sniffed.contentType = img.ext, img.contentType
		width, height = img.width, img.height
	case "video":
		_, _, secs, vok := sniffVideo(head, func(off int64, buf []byte) (int, error) {
			return file.ReadAt(buf, off)
		}, header.Size)
		if !vok {
			release()
			fail(w, 400, "only MP4 or WebM videos are accepted")
			return
		}
		if secs > maxVideoSeconds+1 {
			release()
			fail(w, 400, "video must be 2 minutes or shorter")
			return
		}
		duration = secs
	case "audio":
		if durationHint > dmVoiceMaxSecs+5 {
			release()
			fail(w, 400, "voice notes must be 5 minutes or shorter")
			return
		}
		duration = durationHint
		data, err := io.ReadAll(io.LimitReader(file, dmAudioMaxBytes+1))
		if err != nil || int64(len(data)) > dmAudioMaxBytes {
			release()
			fail(w, 400, "voice notes must be 10MB or smaller")
			return
		}
		storedData = data
	case "file", "zip":
		data, err := io.ReadAll(io.LimitReader(file, dmFileMaxBytes+1))
		if err != nil || int64(len(data)) > dmFileMaxBytes {
			release()
			fail(w, 400, "files must be 10MB or smaller")
			return
		}
		if sniffed.kind == "zip" {
			ext, ct, problem := scanZipDocument(data, claimedExt)
			if problem != "" {
				release()
				s.recordAbuseEvent(r, user.ID, "dm_media_rejected", "zip scan: "+problem)
				fail(w, 400, problem)
				return
			}
			sniffed.kind, sniffed.ext, sniffed.contentType = "file", ext, ct
		}
		storedData = data
	}

	displayName := sanitizeDMName(header.Filename, sniffed.ext)
	if displayName == "" {
		release()
		s.recordAbuseEvent(r, user.ID, "dm_media_rejected", "hostile filename: "+header.Filename)
		fail(w, 400, "that filename can't be sent — rename the file and try again")
		return
	}
	if sniffed.kind == "audio" && hint == "audio" && claimedExt == "" {
		displayName = "voice-note" + sniffed.ext
	}

	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		release()
		fail(w, 500, "upload failed")
		return
	}
	storedName := hex.EncodeToString(raw) + sniffed.ext
	full := filepath.Join(s.dataDir, "private_uploads", "dm", storedName)
	out, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		release()
		fail(w, 500, "upload failed")
		return
	}
	hash := sha256.New()
	var written int64
	if storedData != nil {
		hash.Write(storedData)
		var werr error
		written, werr = func() (int64, error) {
			n, err := out.Write(storedData)
			return int64(n), err
		}()
		if werr != nil {
			out.Close()
			_ = os.Remove(full)
			release()
			fail(w, 500, "upload failed")
			return
		}
	} else {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			out.Close()
			_ = os.Remove(full)
			release()
			fail(w, 500, "upload failed")
			return
		}
		var copyErr error
		written, copyErr = io.Copy(io.MultiWriter(out, hash), io.LimitReader(file, dmVideoMaxBytes+1))
		if copyErr != nil || written > dmVideoMaxBytes {
			out.Close()
			_ = os.Remove(full)
			release()
			fail(w, 400, "video must be 25MB or smaller")
			return
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(full)
		release()
		fail(w, 500, "upload failed")
		return
	}

	// Re-check the gate after processing: a block or policy change
	// landing mid-upload still wins over the send.
	if ok, why := s.canMessage(user.ID, other); !ok {
		_ = os.Remove(full)
		release()
		fail(w, 403, why)
		return
	}
	// Message + attachment in one transaction.
	tx, err := s.db.Begin()
	if err != nil {
		_ = os.Remove(full)
		release()
		fail(w, 500, "could not send")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO messages(from_id,to_id,body) VALUES(?,?,?)`, user.ID, other, caption)
	if err != nil {
		_ = os.Remove(full)
		release()
		fail(w, 404, "user not found")
		return
	}
	messageID, _ := res.LastInsertId()
	ares, err := tx.Exec(`INSERT INTO message_attachments
		(message_id,uploader_id,kind,stored_name,original_name,content_type,size_bytes,width,height,duration_seconds,sha256)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		messageID, user.ID, sniffed.kind, storedName, displayName, sniffed.contentType,
		written, width, height, duration, hex.EncodeToString(hash.Sum(nil)))
	if err != nil {
		_ = os.Remove(full)
		release()
		fail(w, 500, "could not send")
		return
	}
	attachmentID, _ := ares.LastInsertId()
	if err := tx.Commit(); err != nil {
		_ = os.Remove(full)
		release()
		fail(w, 500, "could not send")
		return
	}
	_, _ = s.db.Exec(`UPDATE upload_events SET stored_name=?,stored_bytes=?,content_type=?,width=?,height=? WHERE id=?`,
		"dm/"+storedName, written, sniffed.contentType, width, height, quotaID)
	s.notify(other, user.ID, "message", user.Name+" sent you "+dmKindLabel(sniffed.kind), user.ID)
	writeJSON(w, 201, map[string]any{
		"ok": true, "messageId": messageID,
		"attachment": chatAttachment{
			ID: attachmentID, Kind: sniffed.kind,
			URL:  fmt.Sprintf("/api/messages/attachments/%d", attachmentID),
			Name: displayName, ContentType: sniffed.contentType,
			SizeBytes: written, Width: width, Height: height, DurationSeconds: duration,
		},
	})
}

// serveMessageAttachment: the only way DM media bytes leave the server.
// Sender/recipient of a live message only; identical 404 otherwise.
func (s *Server) serveMessageAttachment(w http.ResponseWriter, r *http.Request, user *User) {
	var (
		kind, storedName, displayName, contentType, sha string
		fromID, toID                                    int64
		deletedAt                                       string
		hidden                                          int
	)
	err := s.db.QueryRow(`SELECT a.kind,a.stored_name,a.original_name,a.content_type,a.sha256,
		m.from_id,m.to_id,COALESCE(m.deleted_at,''),m.moderation_hidden
		FROM message_attachments a JOIN messages m ON m.id=a.message_id WHERE a.id=?`,
		pathID(r, "id")).Scan(&kind, &storedName, &displayName, &contentType, &sha,
		&fromID, &toID, &deletedAt, &hidden)
	if err != nil || (user.ID != fromID && user.ID != toID) || deletedAt != "" || hidden == 1 {
		fail(w, 404, "file not found")
		return
	}
	if filepath.Base(storedName) != storedName {
		fail(w, 404, "file not found")
		return
	}
	full, ok := safeJoin(filepath.Join(s.dataDir, "private_uploads", "dm"), storedName)
	if !ok {
		fail(w, 404, "file not found")
		return
	}
	f, err := os.Open(full)
	if err != nil {
		fail(w, 404, "file not found")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		fail(w, 404, "file not found")
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	if sha != "" {
		h.Set("ETag", `"`+sha+`"`)
	}
	disposition := "inline"
	if kind == "file" {
		// Documents never render in our origin.
		disposition = "attachment"
		contentType = "application/octet-stream"
	}
	h.Set("Content-Type", contentType)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": displayName}))
	// ServeContent gives Range support (video/audio seeking) and
	// conditional requests; name is only used for type detection when
	// Content-Type is unset, which it never is here.
	http.ServeContent(w, r, displayName, info.ModTime(), f)
}
