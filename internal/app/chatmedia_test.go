package app

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// DM media tests: friends-only gate, private-storage authz (sender +
// recipient only, identical 404 for everyone else), magic-byte
// allowlist, EXIF/metadata stripping, zip entry scan, delete purge.

func dmBefriend(a, b *testClient) {
	a.do("POST", fmt.Sprintf("/api/friends/%d", b.userID), nil, "")
	b.do("POST", fmt.Sprintf("/api/friends/%d/accept", a.userID), nil, "")
}

func dmUpload(t *testing.T, c *testClient, peerID int64, filename string, data []byte, fields map[string]string) (int, map[string]any, http.Header) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	part, _ := mw.CreateFormFile("file", filename)
	_, _ = part.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", fmt.Sprintf("%s/api/messages/%d/media", c.server.URL, peerID), &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", c.server.URL) // KC-02: like a browser
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out, res.Header
}

func dmFetch(t *testing.T, c *testClient, path string, headers map[string]string) (int, []byte, http.Header) {
	t.Helper()
	req, _ := http.NewRequest("GET", c.server.URL+path, nil)
	if c != nil && c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw, res.Header
}

func dmJPEG(t *testing.T, withEXIF bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{200, 120, 40, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	if withEXIF {
		// Splice an APP1 Exif segment (with a GPS-flavoured payload)
		// right after SOI, like a phone photo.
		payload := append([]byte("Exif\x00\x00"), []byte("GPSLatitude-secret-location")...)
		seg := []byte{0xFF, 0xE1, byte((len(payload) + 2) >> 8), byte(len(payload) + 2)}
		seg = append(seg, payload...)
		data = append(append(append([]byte{}, data[:2]...), seg...), data[2:]...)
	}
	return data
}

func dmPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func dmZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func TestChatMediaImagePrivateAndFriendsOnly(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "alice@dm.chat", "Alice")
	bob := signup(t, ts, "bob@dm.chat", "Bob")
	eve := signup(t, ts, "eve@dm.chat", "Eve")
	photo := dmJPEG(t, true)

	// Not friends yet: media is refused exactly like a text DM.
	if status, body, _ := dmUpload(t, alice, bob.userID, "photo.jpg", photo, nil); status != 403 {
		t.Fatalf("non-friend media = %d %v, want 403", status, body)
	}
	dmBefriend(alice, bob)

	status, body, _ := dmUpload(t, alice, bob.userID, "holiday.jpg", photo,
		map[string]string{"caption": "look at this"})
	if status != 201 {
		t.Fatalf("friend media = %d %v, want 201", status, body)
	}
	att := body["attachment"].(map[string]any)
	url := att["url"].(string)
	if att["kind"] != "image" || att["name"] != "holiday.jpg" {
		t.Fatalf("attachment = %v", att)
	}

	// Recipient and sender can fetch; EXIF payload is gone.
	for _, c := range []*testClient{alice, bob} {
		st, data, hdr := dmFetch(t, c, url, nil)
		if st != 200 {
			t.Fatalf("party fetch = %d, want 200", st)
		}
		if bytes.Contains(data, []byte("GPSLatitude")) || bytes.Contains(data, []byte("Exif")) {
			t.Fatal("EXIF metadata survived re-encode")
		}
		if hdr.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.Contains(hdr.Get("Cache-Control"), "no-store") {
			t.Fatalf("missing private headers: %v", hdr)
		}
	}
	// Outsider and anonymous get the same 404 as a missing id.
	if st, _, _ := dmFetch(t, eve, url, nil); st != 404 {
		t.Fatalf("outsider fetch = %d, want 404", st)
	}
	anon := &testClient{t: t, server: ts}
	if st, _, _ := dmFetch(t, anon, url, nil); st != 404 && st != 401 {
		t.Fatalf("anon fetch = %d, want 401/404", st)
	}
	if st, _, _ := dmFetch(t, eve, "/api/messages/attachments/999999", nil); st != 404 {
		t.Fatalf("missing id = %d, want 404", st)
	}
	// The stored file is private (0600) under private_uploads/dm.
	var stored string
	if err := s.db.QueryRow(`SELECT stored_name FROM message_attachments`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(s.dataDir, "private_uploads", "dm", stored))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("stored mode = %o, want 600", info.Mode().Perm())
	}
	// It must NOT be reachable through the public uploads route.
	if st, _, _ := dmFetch(t, bob, "/uploads/"+stored, nil); st != 404 {
		t.Fatalf("public route fetch = %d, want 404", st)
	}

	// Thread + conversation list carry the attachment/preview.
	st, list := bob.doList("GET", fmt.Sprintf("/api/conversations/%d/messages", alice.userID))
	if st != 200 || len(list) != 1 {
		t.Fatalf("thread = %d %v", st, list)
	}
	msg := list[0].(map[string]any)
	if msg["body"] != "look at this" || len(msg["attachments"].([]any)) != 1 {
		t.Fatalf("thread message = %v", msg)
	}
	st, convs := bob.doList("GET", "/api/conversations")
	if st != 200 || len(convs) != 1 || convs[0].(map[string]any)["lastAttachmentKind"] != "image" {
		t.Fatalf("conversations = %d %v", st, convs)
	}
}

func TestChatMediaRejectsDangerousAndMismatched(t *testing.T) {
	_, ts := newTestServer(t)
	alice := signup(t, ts, "a2@dm.chat", "Alice")
	bob := signup(t, ts, "b2@dm.chat", "Bob")
	dmBefriend(alice, bob)

	cases := []struct {
		name string
		data []byte
	}{
		{"evil.exe", append([]byte("MZ"), make([]byte, 200)...)},                                         // PE executable
		{"evil.jpg", append([]byte("MZ"), make([]byte, 200)...)},                                         // exe renamed as photo
		{"page.html", []byte("<html><script>alert(1)</script></html>")},                                  // HTML
		{"pic.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`)},                   // SVG
		{"run.sh", []byte("#!/bin/sh\nrm -rf /\n")},                                                      // shell script
		{"invoice.pdf.exe", dmPNG(t)},                                                                    // double extension
		{"photo.jpg.html", dmPNG(t)},                                                                     // double extension
		{"notes.txt", append([]byte("hello\x00world"), make([]byte, 50)...)},                             // binary as text
		{"archive.zip", dmZip(t, map[string]string{"run.exe": "MZ..."})},                                 // exe inside zip
		{"archive.zip", dmZip(t, map[string]string{"../escape.txt": "x"})},                               // traversal entry
		{"report.docx", dmZip(t, map[string]string{"word/vbaProject.bin": "macro"})},                     // macro doc
		{"report.docx", dmZip(t, map[string]string{"xl/workbook.xml": "x", "[Content_Types].xml": "x"})}, // xlsx named docx
	}
	for _, tc := range cases {
		if status, body, _ := dmUpload(t, alice, bob.userID, tc.name, tc.data, nil); status != 400 {
			t.Errorf("%s = %d %v, want 400", tc.name, status, body)
		}
	}
	// A genuine docx and a plain zip pass, served as forced download.
	docx := dmZip(t, map[string]string{"[Content_Types].xml": "x", "word/document.xml": "<w/>"})
	status, body, _ := dmUpload(t, alice, bob.userID, "proposal.docx", docx, nil)
	if status != 201 {
		t.Fatalf("docx = %d %v, want 201", status, body)
	}
	url := body["attachment"].(map[string]any)["url"].(string)
	st, _, hdr := dmFetch(t, bob, url, nil)
	if st != 200 || !strings.HasPrefix(hdr.Get("Content-Disposition"), "attachment") ||
		hdr.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("docx download = %d disp=%q ct=%q", st, hdr.Get("Content-Disposition"), hdr.Get("Content-Type"))
	}
	if status, _, _ := dmUpload(t, alice, bob.userID, "notes.txt", []byte("hello team\nsee attached\n"), nil); status != 201 {
		t.Fatalf("txt = %d, want 201", status)
	}
}

func TestChatMediaVoiceVideoAndDeletePurge(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "a3@dm.chat", "Alice")
	bob := signup(t, ts, "b3@dm.chat", "Bob")
	dmBefriend(alice, bob)

	// Voice note: WebM container + kind=audio hint.
	webm := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, []byte("\x42\x82\x84webm")...)
	webm = append(webm, make([]byte, 500)...)
	status, body, _ := dmUpload(t, alice, bob.userID, "voice-note.webm", webm,
		map[string]string{"kind": "audio", "durationSeconds": "12"})
	if status != 201 {
		t.Fatalf("voice = %d %v, want 201", status, body)
	}
	att := body["attachment"].(map[string]any)
	if att["kind"] != "audio" || att["contentType"] != "audio/webm" {
		t.Fatalf("voice attachment = %v", att)
	}
	voiceURL := att["url"].(string)
	voiceMsgID := int64(body["messageId"].(float64))

	// Same container without the hint is video; range requests work.
	status, body, _ = dmUpload(t, alice, bob.userID, "clip.webm", webm, nil)
	if status != 201 || body["attachment"].(map[string]any)["kind"] != "video" {
		t.Fatalf("video = %d %v", status, body)
	}
	videoURL := body["attachment"].(map[string]any)["url"].(string)
	st, data, hdr := dmFetch(t, bob, videoURL, map[string]string{"Range": "bytes=0-9"})
	if st != 206 || len(data) != 10 || hdr.Get("Content-Range") == "" {
		t.Fatalf("range fetch = %d len=%d cr=%q", st, len(data), hdr.Get("Content-Range"))
	}

	// Oversize image and over-long voice note are refused.
	big := append(dmPNG(t), make([]byte, dmImageMaxBytes)...)
	if status, _, _ := dmUpload(t, alice, bob.userID, "big.png", big, nil); status != 400 {
		t.Fatalf("oversize image = %d, want 400", status)
	}
	if status, _, _ := dmUpload(t, alice, bob.userID, "voice-note.webm", webm,
		map[string]string{"kind": "audio", "durationSeconds": "9999"}); status != 400 {
		t.Fatalf("overlong voice = %d, want 400", status)
	}

	// Deleting the voice message purges row + file and cuts access.
	var stored string
	if err := s.db.QueryRow(`SELECT stored_name FROM message_attachments WHERE message_id=?`, voiceMsgID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if status, _ := alice.do("DELETE", fmt.Sprintf("/api/messages/item/%d", voiceMsgID), nil, ""); status != 200 {
		t.Fatalf("delete = %d", status)
	}
	if st, _, _ := dmFetch(t, bob, voiceURL, nil); st != 404 {
		t.Fatalf("deleted attachment fetch = %d, want 404", st)
	}
	if _, err := os.Stat(filepath.Join(s.dataDir, "private_uploads", "dm", stored)); !os.IsNotExist(err) {
		t.Fatalf("deleted attachment file still on disk: %v", err)
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM message_attachments WHERE message_id=?`, voiceMsgID).Scan(&n)
	if n != 0 {
		t.Fatalf("attachment rows after delete = %d", n)
	}
}

func TestChatMediaBlockedAndModerationHidden(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "a4@dm.chat", "Alice")
	bob := signup(t, ts, "b4@dm.chat", "Bob")
	dmBefriend(alice, bob)
	status, body, _ := dmUpload(t, alice, bob.userID, "p.png", dmPNG(t), nil)
	if status != 201 {
		t.Fatalf("upload = %d %v", status, body)
	}
	url := body["attachment"].(map[string]any)["url"].(string)
	msgID := int64(body["messageId"].(float64))

	// Moderation-hidden message: attachment access is cut for both.
	if _, err := s.db.Exec(`UPDATE messages SET moderation_hidden=1 WHERE id=?`, msgID); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := dmFetch(t, bob, url, nil); st != 404 {
		t.Fatalf("hidden attachment = %d, want 404", st)
	}
	if _, err := s.db.Exec(`UPDATE messages SET moderation_hidden=0 WHERE id=?`, msgID); err != nil {
		t.Fatal(err)
	}
	// Block: no new media either way (existing thread does not override).
	if st, b := bob.do("POST", "/api/security/blocks", map[string]any{"userId": alice.userID}, ""); st != 200 {
		t.Fatalf("block = %d %v", st, b)
	}
	if status, _, _ := dmUpload(t, alice, bob.userID, "p.png", dmPNG(t), nil); status != 403 {
		t.Fatalf("blocked media = %d, want 403", status)
	}
}

func TestStripGIFAndWebPMetadata(t *testing.T) {
	// Minimal GIF89a with a comment extension carrying a payload.
	gif := []byte("GIF89a")
	gif = append(gif, 1, 0, 1, 0, 0, 0, 0) // LSD, no GCT
	gif = append(gif, 0x21, 0xFE, 6)       // comment ext, 6 bytes
	gif = append(gif, []byte("SECRET")...)
	gif = append(gif, 0) // block terminator
	gif = append(gif, 0x2C, 0, 0, 0, 0, 1, 0, 1, 0, 0, 2, 2, 0x44, 0x01, 0, 0x3B)
	out := stripGIFComments(gif)
	if bytes.Contains(out, []byte("SECRET")) {
		t.Fatal("GIF comment payload survived")
	}
	if !bytes.HasPrefix(out, []byte("GIF89a")) || out[len(out)-1] != 0x3B {
		t.Fatalf("GIF structure broken: %q", out)
	}

	// WebP with an EXIF chunk after a VP8L chunk.
	chunk := func(name string, payload []byte) []byte {
		b := []byte(name)
		b = append(b, byte(len(payload)), 0, 0, 0)
		b = append(b, payload...)
		if len(payload)%2 == 1 {
			b = append(b, 0)
		}
		return b
	}
	body := append([]byte("WEBP"), chunk("VP8L", []byte{0x2f, 0, 0, 0, 0})...)
	body = append(body, chunk("EXIF", []byte("GPS-secret"))...)
	webp := append([]byte("RIFF"), byte(len(body)), 0, 0, 0)
	webp = append(webp, body...)
	out = stripWebPMetadata(webp)
	if bytes.Contains(out, []byte("GPS-secret")) || bytes.Contains(out, []byte("EXIF")) {
		t.Fatal("WebP EXIF survived")
	}
	if string(out[:4]) != "RIFF" || string(out[8:12]) != "WEBP" {
		t.Fatalf("WebP structure broken: %q", out)
	}
	// RIFF size field must match the new length.
	if int(out[4]) != len(out)-8 {
		t.Fatalf("RIFF size = %d, want %d", out[4], len(out)-8)
	}
}

func TestSanitizeDMName(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd.txt":   "passwd.txt",
		"invoice.pdf.exe":        "",
		"photo.jpg.html":         "",
		"My Report (final).docx": "My Report (final).docx",
		"":                       "file.pdf",
		"a/b\\c.png":             "c.png",
	}
	for in, want := range cases {
		ext := ".txt"
		for _, e := range []string{".docx", ".png"} {
			if strings.HasSuffix(in, e) {
				ext = e
			}
		}
		if in == "" {
			ext = ".pdf"
		}
		if got := sanitizeDMName(in, ext); got != want {
			t.Errorf("sanitizeDMName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChatMediaVideoOverBlanketBodyCap(t *testing.T) {
	// Regression: apiGuard's blanket 17MB body ceiling must not
	// undercut the DM media route's own 25MB video cap.
	_, ts := newTestServer(t)
	alice := signup(t, ts, "a5@dm.chat", "Alice")
	bob := signup(t, ts, "b5@dm.chat", "Bob")
	dmBefriend(alice, bob)
	webm := append([]byte{0x1A, 0x45, 0xDF, 0xA3}, []byte("\x42\x82\x84webm")...)
	webm = append(webm, make([]byte, 18<<20)...)
	status, body, _ := dmUpload(t, alice, bob.userID, "big.webm", webm, nil)
	if status != 201 {
		t.Fatalf("18MB DM video = %d %v, want 201", status, body)
	}
}
