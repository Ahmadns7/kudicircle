package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTranslateEndpoint(t *testing.T) {
	calls := 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		target := r.URL.Query().Get("langpair")
		fmt.Fprintf(w, `{"responseData":{"translatedText":"translated-%s"},"responseStatus":200}`, target)
	}))
	defer mock.Close()
	oldMM, oldPoll := myMemoryBase, pollinationsBase
	myMemoryBase = mock.URL
	pollinationsBase = mock.URL
	defer func() { myMemoryBase, pollinationsBase = oldMM, oldPoll }()
	t.Setenv("GEMINI_API_KEY", "")

	_, ts := newTestServer(t)
	c := signup(t, ts, "translate@test.local", "Translate Tester")

	// Happy path + cache: second identical public request is cached.
	status, out := c.do("POST", "/api/translate", map[string]any{
		"text": "I need a logo designer", "target": "ha", "context": "post"}, "")
	if status != 200 || out["translated"] == "" || out["cached"] != false {
		t.Fatalf("translate: %d %v", status, out)
	}
	status, out = c.do("POST", "/api/translate", map[string]any{
		"text": "I need a logo designer", "target": "ha", "context": "post"}, "")
	if status != 200 || out["cached"] != true || calls != 1 {
		t.Fatalf("cache: %d %v calls=%d", status, out, calls)
	}
	// Private messages are never cached.
	status, out = c.do("POST", "/api/translate", map[string]any{
		"text": "I need a logo designer", "target": "ha", "context": "message"}, "")
	if status != 200 || out["cached"] != false || calls != 2 {
		t.Fatalf("message cache: %d %v calls=%d", status, out, calls)
	}
	// Validation.
	for _, payload := range []map[string]any{
		{"text": "", "target": "ha", "context": "post"},
		{"text": "hello", "target": "fr", "context": "post"},
		{"text": strings.Repeat("a", translateMaxChars+1), "target": "ha", "context": "post"},
		{"text": "hello", "target": "ha", "context": "admin"},
	} {
		if status, _ := c.do("POST", "/api/translate", payload, ""); status != 400 {
			t.Fatalf("validation %v: status %d", payload["target"], status)
		}
	}
	// Unauthenticated is refused.
	anon := &testClient{t: t, server: ts}
	if status, _ := anon.do("POST", "/api/translate", map[string]any{
		"text": "hello", "target": "ha", "context": "post"}, ""); status != 401 {
		t.Fatalf("anon status = %d", status)
	}
}

func TestChunkText(t *testing.T) {
	chunks := chunkText(strings.Repeat("word ", 300), 450)
	if len(chunks) < 3 {
		t.Fatalf("chunks = %d", len(chunks))
	}
	for _, ch := range chunks {
		if len([]rune(ch)) > 450 {
			t.Fatalf("chunk too long: %d", len([]rune(ch)))
		}
	}
}
