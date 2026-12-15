package app

// Video upload + showcase: MP4/WebM only, sniffed from magic bytes (not
// the client filename/MIME), duration parsed from container metadata,
// streamed to disk (never fully in RAM), separate daily quota so a
// 50MB video does not eat the image quota. Stored under uploads/ with
// the same random-name + allowlist serving protections as images.

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxVideoBytes      = 50 << 20 // 50MB per video
	maxVideoSeconds    = 120      // 2 minutes
	dailyVideoCount    = 3
	dailyVideoBytes    = 100 << 20 // 100MB of video per user per day
	maxVideoPosterByte = 5 << 20
)

func (s *Server) migrateVideo() error {
	for _, table := range []string{"posts", "listings", "services", "stories"} {
		s.addColumn(table, "video_url", "TEXT NOT NULL DEFAULT ''")
		s.addColumn(table, "video_poster_url", "TEXT NOT NULL DEFAULT ''")
	}
	return nil
}

func (s *Server) registerVideoRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/upload/video", s.requireAuth(s.uploadVideo))
}

// validVideoURL: only our own uploaded .mp4/.webm files.
func validVideoURL(raw string) bool {
	if raw == "" {
		return true
	}
	if !strings.HasPrefix(raw, "/uploads/") || strings.Contains(raw, "..") || strings.Contains(raw, "/uploads//") {
		return false
	}
	name := strings.TrimPrefix(raw, "/uploads/")
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".mp4" || ext == ".webm"
}

// validPosterURL: only our own uploaded images.
func validPosterURL(raw string) bool {
	if raw == "" {
		return true
	}
	if !strings.HasPrefix(raw, "/uploads/") || strings.Contains(raw, "..") {
		return false
	}
	name := strings.TrimPrefix(raw, "/uploads/")
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	}
	return false
}

// sniffVideo identifies MP4/WebM from magic bytes and returns the
// extension, content type and duration in seconds (0 = unknown).
func sniffVideo(head []byte, readAt func(off int64, buf []byte) (int, error), size int64) (ext, contentType string, seconds float64, ok bool) {
	// WebM: EBML header 1A 45 DF A3, DocType "webm" near the start.
	if len(head) >= 4 && head[0] == 0x1A && head[1] == 0x45 && head[2] == 0xDF && head[3] == 0xA3 {
		probe := head
		if len(probe) > 4096 {
			probe = probe[:4096]
		}
		if !bytes.Contains(probe, []byte("webm")) {
			return "", "", 0, false // Matroska etc. not accepted
		}
		return ".webm", "video/webm", webmDuration(readAt, size), true
	}
	// MP4: size(4) "ftyp" brand(4) with a known MP4 brand.
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		brand := string(head[8:12])
		switch brand {
		case "isom", "iso2", "iso3", "iso4", "iso5", "iso6", "avc1", "mp41", "mp42",
			"M4V ", "M4VP", "dash", "isoM", "mp4v", "3gp4", "3gp5":
			return ".mp4", "video/mp4", mp4Duration(readAt, size), true
		}
	}
	return "", "", 0, false
}

// mp4Duration walks top-level boxes to moov>mvhd and reads
// timescale/duration. Returns 0 when not found (e.g. fragmented).
func mp4Duration(readAt func(off int64, buf []byte) (int, error), size int64) float64 {
	var walk func(start, end int64, depth int) float64
	walk = func(start, end int64, depth int) float64 {
		off := start
		for off+8 <= end && depth <= 3 {
			hdr := make([]byte, 16)
			n, err := readAt(off, hdr)
			if err != nil || n < 8 {
				return 0
			}
			boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
			typ := string(hdr[4:8])
			headerLen := int64(8)
			if boxSize == 1 {
				if n < 16 {
					return 0
				}
				boxSize = int64(binary.BigEndian.Uint64(hdr[8:16]))
				headerLen = 16
			} else if boxSize == 0 {
				boxSize = end - off
			}
			if boxSize < headerLen || off+boxSize > end+boxSize { // tolerate truncated tail
				if typ != "moov" {
					return 0
				}
				boxSize = end - off
			}
			switch typ {
			case "moov":
				if d := walk(off+headerLen, off+boxSize, depth+1); d > 0 {
					return d
				}
			case "mvhd":
				body := make([]byte, 32)
				if _, err := readAt(off+headerLen, body); err != nil {
					return 0
				}
				if body[0] == 1 { // version 1: 64-bit times
					timescale := binary.BigEndian.Uint32(body[20:24])
					duration := binary.BigEndian.Uint64(body[24:32])
					if timescale > 0 {
						return float64(duration) / float64(timescale)
					}
				} else {
					timescale := binary.BigEndian.Uint32(body[12:16])
					duration := binary.BigEndian.Uint32(body[16:20])
					if timescale > 0 {
						return float64(duration) / float64(timescale)
					}
				}
				return 0
			}
			off += boxSize
		}
		return 0
	}
	return walk(0, size, 0)
}

// webmDuration parses EBML: Segment(18538067) > Info(1549A966) >
// TimecodeScale(2AD7B1) + Duration(4489, float). Best-effort; 0 unknown.
func webmDuration(readAt func(off int64, buf []byte) (int, error), size int64) float64 {
	// Read up to first 1MB; Info is normally at the start.
	limit := size
	if limit > 1<<20 {
		limit = 1 << 20
	}
	buf := make([]byte, limit)
	n, err := readAt(0, buf)
	if err != nil && n == 0 {
		return 0
	}
	buf = buf[:n]
	scale := float64(1_000_000) // default TimecodeScale (ns)
	var duration float64
	var walk func(start, end int, depth int)
	readID := func(i int) (uint32, int) {
		if i >= len(buf) {
			return 0, 0
		}
		b := buf[i]
		length := 1
		for mask := byte(0x80); mask > 0 && b&mask == 0; mask >>= 1 {
			length++
		}
		if length > 4 || i+length > len(buf) {
			return 0, 0
		}
		var id uint32
		for j := 0; j < length; j++ {
			id = id<<8 | uint32(buf[i+j])
		}
		return id, length
	}
	readSize := func(i int) (int64, int) {
		if i >= len(buf) {
			return 0, 0
		}
		b := buf[i]
		length := 1
		for mask := byte(0x80); mask > 0 && b&mask == 0; mask >>= 1 {
			length++
		}
		if length > 8 || i+length > len(buf) {
			return 0, 0
		}
		val := int64(b & (0xFF >> length))
		unknown := val == int64(0xFF>>length)
		for j := 1; j < length; j++ {
			val = val<<8 | int64(buf[i+j])
			if buf[i+j] != 0xFF {
				unknown = false
			}
		}
		if unknown {
			return -1, length
		}
		return val, length
	}
	walk = func(start, end int, depth int) {
		i := start
		for i < end && depth <= 4 {
			id, idLen := readID(i)
			if idLen == 0 {
				return
			}
			sz, szLen := readSize(i + idLen)
			if szLen == 0 {
				return
			}
			body := i + idLen + szLen
			bodyEnd := end
			if sz >= 0 && body+int(sz) < end {
				bodyEnd = body + int(sz)
			}
			switch id {
			case 0x18538067, 0x1549A966: // Segment, Info: descend
				walk(body, bodyEnd, depth+1)
			case 0x2AD7B1: // TimecodeScale (uint)
				var v uint64
				for j := body; j < bodyEnd && j < len(buf); j++ {
					v = v<<8 | uint64(buf[j])
				}
				if v > 0 {
					scale = float64(v)
				}
			case 0x4489: // Duration (float32/64, in TimecodeScale units)
				if bodyEnd-body == 4 && bodyEnd <= len(buf) {
					duration = float64(math.Float32frombits(binary.BigEndian.Uint32(buf[body:bodyEnd])))
				} else if bodyEnd-body == 8 && bodyEnd <= len(buf) {
					duration = math.Float64frombits(binary.BigEndian.Uint64(buf[body:bodyEnd]))
				}
			}
			if sz < 0 {
				return // unknown-size element: cannot skip reliably
			}
			i = body + int(sz)
		}
	}
	walk(0, len(buf), 0)
	if duration <= 0 {
		return 0
	}
	return duration * scale / 1e9
}

func (s *Server) uploadVideo(w http.ResponseWriter, r *http.Request, user *User) {
	r.Body = http.MaxBytesReader(w, r.Body, maxVideoBytes+maxVideoPosterByte+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		fail(w, 400, "video must be 50MB or smaller")
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("video")
	if err != nil {
		fail(w, 400, "no video provided")
		return
	}
	defer file.Close()
	if header.Size <= 0 || header.Size > maxVideoBytes {
		fail(w, 400, "video must be 50MB or smaller")
		return
	}
	head := make([]byte, 8192)
	hn, _ := file.ReadAt(head, 0)
	head = head[:hn]
	readAt := func(off int64, buf []byte) (int, error) { return file.ReadAt(buf, off) }
	ext, contentType, seconds, ok := sniffVideo(head, readAt, header.Size)
	if !ok {
		fail(w, 400, "only MP4 or WebM videos are accepted")
		return
	}
	if seconds > maxVideoSeconds+1 {
		fail(w, 400, "video must be 2 minutes or shorter")
		return
	}
	quotaID, problem := s.reserveUploadQuota(user.ID, "video", header.Size)
	if problem != "" {
		fail(w, 429, problem)
		return
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		s.releaseUploadQuota(quotaID)
		fail(w, 500, "upload failed")
		return
	}
	name := hex.EncodeToString(raw) + ext
	full := filepath.Join(s.dataDir, "uploads", name)
	out, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		s.releaseUploadQuota(quotaID)
		fail(w, 500, "upload failed")
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		out.Close()
		_ = os.Remove(full)
		s.releaseUploadQuota(quotaID)
		fail(w, 500, "upload failed")
		return
	}
	written, copyErr := io.Copy(out, io.LimitReader(file, maxVideoBytes+1))
	cerr := out.Close()
	if copyErr != nil || cerr != nil || written > maxVideoBytes {
		_ = os.Remove(full)
		s.releaseUploadQuota(quotaID)
		fail(w, 400, "video must be 50MB or smaller")
		return
	}
	_, _ = s.db.Exec(`UPDATE upload_events SET stored_name=?,stored_bytes=?,content_type=? WHERE id=?`,
		name, written, contentType, quotaID)

	// Optional poster frame (client-captured JPEG/PNG), processed like
	// any image upload. A bad poster never fails the video.
	posterURL := ""
	if poster, ph, perr := r.FormFile("poster"); perr == nil {
		defer poster.Close()
		if ph.Size > 0 && ph.Size <= maxVideoPosterByte {
			if data, rerr := io.ReadAll(io.LimitReader(poster, maxVideoPosterByte+1)); rerr == nil && len(data) <= maxVideoPosterByte {
				if img, problem := processImage(data, 1280, 80); problem == "" && !s.posterBlocked(r, user, data, img.data) {
					praw := make([]byte, 16)
					if _, rerr := rand.Read(praw); rerr == nil {
						pname := hex.EncodeToString(praw) + img.ext
						if os.WriteFile(filepath.Join(s.dataDir, "uploads", pname), img.data, 0o644) == nil {
							posterURL = "/uploads/" + pname
						}
					}
				}
			}
		}
	}
	writeJSON(w, 201, map[string]any{
		"url": "/uploads/" + name, "posterUrl": posterURL,
		"durationSeconds": seconds, "quota": s.uploadQuotaView(user.ID),
	})
}
