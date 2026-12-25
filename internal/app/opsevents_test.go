package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func opsCount(t *testing.T, s *Server, where string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM ops_events WHERE ` + where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOpsEmitDedupeAndPingStatus(t *testing.T) {
	s, ts := newTestServer(t)

	emitOpsEvent(s.db, "cashout_requested", 3, "cashout", "42", "cashout_pending", "lee_approval")
	emitOpsEvent(s.db, "cashout_requested", 3, "cashout", "42", "cashout_pending", "lee_approval") // deduped
	emitOpsEvent(s.db, "user_report", 2, "report", "7", "report_spam", "investigate")
	emitOpsEvent(s.db, "signup_milestone", 1, "system", "users_25", "milestone_25", "celebrate")

	if n := opsCount(t, s, `type='cashout_requested'`); n != 1 {
		t.Fatalf("dedupe: cashout events=%d want 1", n)
	}

	resp, err := http.Get(ts.URL + "/api/ops/ping-status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("ping-status status=%d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control=%q want no-store", cc)
	}
	raw, _ := io.ReadAll(resp.Body)
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	// Exactly the opaque fields, nothing else (no entity ids/PII).
	want := map[string]bool{"latest_event_id": true, "unacked_sev3": true,
		"unacked_sev2": true, "unacked_sev1": true, "last_event_at": true}
	if len(body) != len(want) {
		t.Fatalf("ping-status fields=%v", body)
	}
	for k := range body {
		if !want[k] {
			t.Fatalf("unexpected ping-status field %q", k)
		}
	}
	if body["unacked_sev3"] != float64(1) || body["unacked_sev2"] != float64(1) || body["unacked_sev1"] != float64(1) {
		t.Fatalf("counts=%v", body)
	}
	if id, _ := body["latest_event_id"].(string); !strings.HasPrefix(id, "evt_") {
		t.Fatalf("latest_event_id=%v", body["latest_event_id"])
	}
	if strings.Contains(string(raw), "42") && strings.Contains(string(raw), "cashout") {
		t.Fatalf("ping-status leaks entity detail: %s", raw)
	}

	// Ack drops the count.
	if _, err := s.db.Exec(`UPDATE ops_events SET acked_at=datetime('now') WHERE severity=3`); err != nil {
		t.Fatal(err)
	}
	resp2, err := http.Get(ts.URL + "/api/ops/ping-status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var body2 map[string]any
	_ = json.NewDecoder(resp2.Body).Decode(&body2)
	if body2["unacked_sev3"] != float64(0) {
		t.Fatalf("after ack sev3=%v", body2["unacked_sev3"])
	}
}

func TestOpsEmitFailureIsBestEffort(t *testing.T) {
	s, _ := newTestServer(t)
	if _, err := s.db.Exec(`DROP TABLE ops_events`); err != nil {
		t.Fatal(err)
	}
	// Must not panic or block the caller.
	emitOpsEvent(s.db, "cashout_requested", 3, "cashout", "1", "cashout_pending", "lee_approval")
	s.checkOpsSignupMilestone()
}

func TestOpsSignupMilestoneOnce(t *testing.T) {
	s, _ := newTestServer(t)
	for i := 0; i < 25; i++ {
		if _, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,is_test,is_banned)
			VALUES(?,?, 'x', ?, 0, 0)`,
			fmt.Sprintf("real%d@kudicircle.ng", i), "Real", fmt.Sprintf("real%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	// Test accounts must not count toward the milestone.
	if _, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,is_test)
		VALUES('t@example.com','T','x','ttest',1)`); err != nil {
		t.Fatal(err)
	}
	s.checkOpsSignupMilestone()
	s.checkOpsSignupMilestone() // once only, even after ack
	if _, err := s.db.Exec(`UPDATE ops_events SET acked_at=datetime('now')`); err != nil {
		t.Fatal(err)
	}
	s.checkOpsSignupMilestone()
	if n := opsCount(t, s, `type='signup_milestone'`); n != 1 {
		t.Fatalf("milestone events=%d want 1", n)
	}
}

func TestOpsSev3TelegramDispatchOnce(t *testing.T) {
	s, _ := newTestServer(t)
	var sent atomic.Int32
	var lastText atomic.Value
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		if txt, ok := payload["text"].(string); ok {
			lastText.Store(txt)
		}
		sent.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer api.Close()
	s.telegramToken = "test-token"
	s.telegramAPIBase = api.URL

	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,is_admin,is_test)
		VALUES('admin@kudicircle.ng','Admin','x','opsadmin',1,0)`)
	if err != nil {
		t.Fatal(err)
	}
	adminID, _ := res.LastInsertId()
	if _, err := s.db.Exec(`INSERT INTO telegram_links(user_id,telegram_user_id,chat_id)
		VALUES(?,?,?)`, adminID, 111, 222); err != nil {
		t.Fatal(err)
	}

	emitOpsEvent(s.db, "cashout_requested", 3, "cashout", "9", "cashout_pending", "lee_approval")
	emitOpsEvent(s.db, "user_report", 2, "report", "3", "report_spam", "investigate")
	s.dispatchOpsNotifications()
	if sent.Load() != 1 {
		t.Fatalf("DMs sent=%d want 1 (sev3 only)", sent.Load())
	}
	txt, _ := lastText.Load().(string)
	if !strings.Contains(txt, "cashout_requested") || strings.Contains(txt, "₦") {
		t.Fatalf("DM text unexpected: %q", txt)
	}
	s.dispatchOpsNotifications() // claimed: no resend
	if sent.Load() != 1 {
		t.Fatalf("DM resent: sent=%d", sent.Load())
	}
	if n := opsCount(t, s, `severity=3 AND notified_at IS NOT NULL`); n != 1 {
		t.Fatalf("notified sev3=%d want 1", n)
	}
}
