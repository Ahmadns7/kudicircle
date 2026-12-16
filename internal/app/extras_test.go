package app

import (
	"fmt"
	"strings"
	"testing"
)

func TestExtrasAuthRequired(t *testing.T) {
	_, ts := newTestServer(t)
	anon := &testClient{t: t, server: ts}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/extras/summary"},
		{"GET", "/api/extras/notes"},
		{"POST", "/api/extras/notes"},
		{"PATCH", "/api/extras/notes/1"},
		{"DELETE", "/api/extras/notes/1"},
		{"GET", "/api/extras/tasks"},
		{"POST", "/api/extras/tasks"},
		{"POST", "/api/extras/tasks/clear-done"},
		{"PATCH", "/api/extras/tasks/1"},
		{"DELETE", "/api/extras/tasks/1"},
		{"GET", "/api/extras/links"},
		{"POST", "/api/extras/links"},
		{"PATCH", "/api/extras/links/1"},
		{"DELETE", "/api/extras/links/1"},
	} {
		if st, _ := anon.do(tc.method, tc.path, map[string]any{}, ""); st != 401 {
			t.Fatalf("%s %s unauthenticated = %d, want 401", tc.method, tc.path, st)
		}
	}
}

func TestExtrasNotesCRUDAndOwnership(t *testing.T) {
	_, ts := newTestServer(t)
	me := signup(t, ts, "extras.notes@gmail.com", "Notes Owner")
	other := signup(t, ts, "extras.other@gmail.com", "Other Person")

	st, note := me.do("POST", "/api/extras/notes", map[string]any{
		"title": "Client ideas", "body": "Landing page for a bakery", "pinned": true,
	}, "")
	if st != 201 || note["title"] != "Client ideas" || note["pinned"] != true {
		t.Fatalf("create note = %d %v", st, note)
	}
	id := int64(note["id"].(float64))

	// Empty + oversized notes are rejected.
	if st, _ := me.do("POST", "/api/extras/notes", map[string]any{"title": " ", "body": ""}, ""); st != 400 {
		t.Fatalf("empty note = %d, want 400", st)
	}
	if st, _ := me.do("POST", "/api/extras/notes", map[string]any{
		"body": strings.Repeat("x", 10001),
	}, ""); st != 400 {
		t.Fatalf("oversized note = %d, want 400", st)
	}

	// Search finds it for the owner only.
	st, list := me.doList("GET", "/api/extras/notes?q=bakery")
	if st != 200 || len(list) != 1 {
		t.Fatalf("search notes = %d %v", st, list)
	}
	if st, list := other.doList("GET", "/api/extras/notes"); st != 200 || len(list) != 0 {
		t.Fatalf("other notes = %d %v, want empty", st, list)
	}

	// Another user cannot update or delete it (404, no leak).
	if st, _ := other.do("PATCH", fmt.Sprintf("/api/extras/notes/%d", id),
		map[string]any{"title": "hijacked"}, ""); st != 404 {
		t.Fatalf("other patch note = %d, want 404", st)
	}
	if st, _ := other.do("DELETE", fmt.Sprintf("/api/extras/notes/%d", id), nil, ""); st != 404 {
		t.Fatalf("other delete note = %d, want 404", st)
	}

	st, note = me.do("PATCH", fmt.Sprintf("/api/extras/notes/%d", id),
		map[string]any{"pinned": false}, "")
	if st != 200 || note["pinned"] != false || note["title"] != "Client ideas" {
		t.Fatalf("patch note = %d %v", st, note)
	}
	if st, _ := me.do("DELETE", fmt.Sprintf("/api/extras/notes/%d", id), nil, ""); st != 200 {
		t.Fatalf("delete note = %d", st)
	}
	if st, list := me.doList("GET", "/api/extras/notes"); st != 200 || len(list) != 0 {
		t.Fatalf("notes after delete = %d %v", st, list)
	}
}

func TestExtrasTasksFlow(t *testing.T) {
	_, ts := newTestServer(t)
	me := signup(t, ts, "extras.tasks@gmail.com", "Task Owner")
	other := signup(t, ts, "extras.tasks2@gmail.com", "Task Other")

	st, task := me.do("POST", "/api/extras/tasks", map[string]any{
		"title": "Send proposal", "due": "2020-01-01", "priority": "high",
	}, "")
	if st != 201 || task["done"] != false || task["priority"] != "high" {
		t.Fatalf("create task = %d %v", st, task)
	}
	id := int64(task["id"].(float64))

	for _, bad := range []map[string]any{
		{"title": ""},
		{"title": "x", "due": "01/01/2027"},
		{"title": "x", "priority": "urgent!!!"},
		{"title": strings.Repeat("y", 201)},
	} {
		if st, _ := me.do("POST", "/api/extras/tasks", bad, ""); st != 400 {
			t.Fatalf("bad task %v = %d, want 400", bad, st)
		}
	}

	// Summary counts it as open + overdue for the owner, not for others.
	st, sum := me.do("GET", "/api/extras/summary", nil, "")
	if st != 200 || sum["openTasks"] != float64(1) || sum["overdueTasks"] != float64(1) {
		t.Fatalf("summary = %d %v", st, sum)
	}
	st, sum = other.do("GET", "/api/extras/summary", nil, "")
	if st != 200 || sum["openTasks"] != float64(0) {
		t.Fatalf("other summary = %d %v", st, sum)
	}

	if st, _ := other.do("PATCH", fmt.Sprintf("/api/extras/tasks/%d", id),
		map[string]any{"done": true}, ""); st != 404 {
		t.Fatalf("other patch task = %d, want 404", st)
	}
	st, task = me.do("PATCH", fmt.Sprintf("/api/extras/tasks/%d", id),
		map[string]any{"done": true}, "")
	if st != 200 || task["done"] != true {
		t.Fatalf("complete task = %d %v", st, task)
	}
	st, cleared := me.do("POST", "/api/extras/tasks/clear-done", nil, "")
	if st != 200 || cleared["cleared"] != float64(1) {
		t.Fatalf("clear done = %d %v", st, cleared)
	}
	if st, list := me.doList("GET", "/api/extras/tasks"); st != 200 || len(list) != 0 {
		t.Fatalf("tasks after clear = %d %v", st, list)
	}
}

func TestExtrasLinksValidationAndOwnership(t *testing.T) {
	_, ts := newTestServer(t)
	me := signup(t, ts, "extras.links@gmail.com", "Link Owner")
	other := signup(t, ts, "extras.links2@gmail.com", "Link Other")

	for _, bad := range []string{
		"javascript:alert(1)",
		"data:text/html;base64,SGVsbG8=",
		"ftp://example.com/file",
		"https://user:pass@example.com/",
		"example.com/no-scheme",
		"",
	} {
		if st, _ := me.do("POST", "/api/extras/links", map[string]any{"url": bad}, ""); st != 400 {
			t.Fatalf("bad link %q = %d, want 400", bad, st)
		}
	}

	st, link := me.do("POST", "/api/extras/links", map[string]any{
		"url": "https://example.com/article", "title": "Good read", "tag": "design",
	}, "")
	if st != 201 || link["title"] != "Good read" {
		t.Fatalf("create link = %d %v", st, link)
	}
	id := int64(link["id"].(float64))

	if st, list := other.doList("GET", "/api/extras/links"); st != 200 || len(list) != 0 {
		t.Fatalf("other links = %d %v, want empty", st, list)
	}
	if st, _ := other.do("DELETE", fmt.Sprintf("/api/extras/links/%d", id), nil, ""); st != 404 {
		t.Fatalf("other delete link = %d, want 404", st)
	}
	st, link = me.do("PATCH", fmt.Sprintf("/api/extras/links/%d", id),
		map[string]any{"tag": "work"}, "")
	if st != 200 || link["tag"] != "work" {
		t.Fatalf("patch link = %d %v", st, link)
	}
	if st, _ := me.do("DELETE", fmt.Sprintf("/api/extras/links/%d", id), nil, ""); st != 200 {
		t.Fatalf("delete link = %d", st)
	}
}

func TestExtrasSummaryShape(t *testing.T) {
	_, ts := newTestServer(t)
	me := signup(t, ts, "extras.summary@gmail.com", "Summary Owner")
	st, sum := me.do("GET", "/api/extras/summary", nil, "")
	if st != 200 {
		t.Fatalf("summary = %d %v", st, sum)
	}
	for _, key := range []string{
		"notes", "openTasks", "overdueTasks", "links", "savedPosts",
		"groupsJoined", "unreadNotifs", "activeContracts", "kudiPoints",
	} {
		if _, ok := sum[key]; !ok {
			t.Fatalf("summary missing %q: %v", key, sum)
		}
	}
}
