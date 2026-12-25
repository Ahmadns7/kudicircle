package app

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"mime/multipart"
	"net/http"
	"testing"
)

func makeMP4(seconds uint32) []byte {
	box := func(typ string, body []byte) []byte {
		out := make([]byte, 8+len(body))
		binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
		copy(out[4:8], typ)
		copy(out[8:], body)
		return out
	}
	ftyp := box("ftyp", []byte("isom\x00\x00\x02\x00isomiso2"))
	mvhdBody := make([]byte, 32)
	binary.BigEndian.PutUint32(mvhdBody[12:16], 1000)         // timescale
	binary.BigEndian.PutUint32(mvhdBody[16:20], seconds*1000) // duration
	moov := box("moov", box("mvhd", mvhdBody))
	mdat := box("mdat", make([]byte, 64))
	return append(append(ftyp, moov...), mdat...)
}

func makeWebM(seconds float64) []byte {
	elem := func(id []byte, body []byte) []byte {
		out := append([]byte{}, id...)
		out = append(out, 0x80|byte(len(body))) // 1-byte vint size (body < 127)
		return append(out, body...)
	}
	ebml := elem([]byte{0x1A, 0x45, 0xDF, 0xA3},
		elem([]byte{0x42, 0x82}, []byte("webm")))
	scale := elem([]byte{0x2A, 0xD7, 0xB1}, []byte{0x0F, 0x42, 0x40}) // 1,000,000
	durBody := make([]byte, 8)
	binary.BigEndian.PutUint64(durBody, math.Float64bits(seconds*1000))
	dur := elem([]byte{0x44, 0x89}, durBody)
	info := elem([]byte{0x15, 0x49, 0xA9, 0x66}, append(scale, dur...))
	segment := elem([]byte{0x18, 0x53, 0x80, 0x67}, info)
	return append(ebml, segment...)
}

func uploadVideoFile(t *testing.T, c *testClient, name string, data []byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("video", name)
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", c.server.URL+"/api/upload/video", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", c.server.URL) // KC-02: like a browser
	req.Header.Set("Cookie", c.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(res.Body).Decode(&body)
	return res.StatusCode, body
}

func TestVideoUploadValidationAndShowcase(t *testing.T) {
	_, ts := newTestServer(t)
	user := signup(t, ts, "vid@test.chat", "Vid User")

	// Executable masquerading as mp4 is rejected by sniffing.
	if status, _ := uploadVideoFile(t, user, "clip.mp4", []byte("MZ\x90\x00 this is not a video at all........")); status != 400 {
		t.Fatalf("exe upload = %d, want 400", status)
	}
	// Over 2 minutes rejected.
	if status, _ := uploadVideoFile(t, user, "long.mp4", makeMP4(180)); status != 400 {
		t.Fatalf("long mp4 = %d, want 400", status)
	}
	// Valid MP4 + WebM accepted.
	status, body := uploadVideoFile(t, user, "product.mp4", makeMP4(45))
	if status != 201 {
		t.Fatalf("mp4 upload: %d %v", status, body)
	}
	videoURL, _ := body["url"].(string)
	if videoURL == "" || body["durationSeconds"].(float64) != 45 {
		t.Fatalf("mp4 response: %v", body)
	}
	if status, body := uploadVideoFile(t, user, "ad.webm", makeWebM(30)); status != 201 {
		t.Fatalf("webm upload: %d %v", status, body)
	}
	// Served with video content type + range support.
	req, _ := http.NewRequest("GET", ts.URL+videoURL, nil)
	req.Header.Set("Range", "bytes=0-9")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 206 || res.Header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("serve video: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	// Post, listing, story can carry the video; external URL rejected.
	if status, _ := user.do("POST", "/api/posts", map[string]any{"body": "demo", "videoUrl": videoURL}, ""); status != 201 {
		t.Fatalf("post with video: %d", status)
	}
	if status, _ := user.do("POST", "/api/posts", map[string]any{"body": "x", "videoUrl": "https://evil.example/x.mp4"}, ""); status != 400 {
		t.Fatalf("external video post = %d, want 400", status)
	}
	if status, _ := user.do("POST", "/api/listings", map[string]any{
		"title": "Shoes", "priceNaira": 5000, "videoUrl": videoURL}, ""); status != 201 {
		t.Fatalf("listing with video: %d", status)
	}
	if status, _ := user.do("POST", "/api/stories", map[string]any{"videoUrl": videoURL, "caption": "new drop"}, ""); status != 201 {
		t.Fatalf("story with video: %d", status)
	}
	_, posts := user.doList("GET", "/api/posts")
	found := false
	for _, p := range posts {
		if p.(map[string]any)["videoUrl"] == videoURL {
			found = true
		}
	}
	if !found {
		t.Fatalf("video post not in feed: %v", posts)
	}
	// Daily video count quota: 2 used, one more ok, fourth rejected.
	if status, _ := uploadVideoFile(t, user, "c.mp4", makeMP4(10)); status != 201 {
		t.Fatalf("third video: %d", status)
	}
	if status, _ := uploadVideoFile(t, user, "d.mp4", makeMP4(10)); status != 429 {
		t.Fatalf("fourth video = %d, want 429", status)
	}
}
