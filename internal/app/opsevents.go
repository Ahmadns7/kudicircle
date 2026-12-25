package app

// Ops wake-up queue (design: kudicircle-ops-wake-queue-design.md).
//
// The server records small ops_events rows when something needs the
// operator/agent. A public endpoint exposes only opaque counters
// (latest event id + unacked counts by severity) so an external
// poller with no secrets can tell "something changed" and wake up;
// the truth is then read from this database over SSH. Event rows
// never contain names, amounts, phone numbers or user free text —
// type/summary/needs are fixed enums chosen by server code.
//
// Emit is strictly best-effort: a failed insert is logged and the
// user/money operation that triggered it still succeeds. Emits made
// inside a money transaction roll back with that transaction, so an
// event can never announce a money movement that did not commit.
//
// Severity 3 events also DM admin-linked Telegram chats (existing
// bot). The DM is a bonus doorbell; the ping-status poll is primary.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// opsExec is satisfied by both *sql.DB and *sql.Tx.
type opsExec interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

func (s *Server) migrateOpsEvents() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS ops_events(
  id TEXT PRIMARY KEY,
  type TEXT NOT NULL,
  severity INTEGER NOT NULL,
  entity_type TEXT NOT NULL DEFAULT '',
  entity_id TEXT NOT NULL DEFAULT '',
  summary_code TEXT NOT NULL,
  needs TEXT NOT NULL,
  created_at TEXT NOT NULL,
  acked_at TEXT,
  notified_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_ops_events_unacked ON ops_events(acked_at, severity);
CREATE INDEX IF NOT EXISTS idx_ops_events_dedupe ON ops_events(type, entity_type, entity_id, created_at);
CREATE INDEX IF NOT EXISTS idx_ops_events_created ON ops_events(created_at);`)
	if err != nil {
		// Ops queue must never take the site down.
		log.Printf("ops_events migrate failed (continuing without ops queue): %v", err)
	}
	return nil
}

func (s *Server) registerOpsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/ops/ping-status", s.opsPingStatus)
}

// emitOpsEvent records one event, deduped against an unacked event of
// the same type+entity created within the last hour. Best-effort.
func emitOpsEvent(ex opsExec, typ string, severity int, entityType, entityID, summaryCode, needs string) {
	emitOpsEventWindow(ex, typ, severity, entityType, entityID, summaryCode, needs, time.Hour)
}

// emitOpsEventOnce records an event only if no event of the same
// type+entity has ever been recorded (signup milestones).
func emitOpsEventOnce(ex opsExec, typ string, severity int, entityType, entityID, summaryCode, needs string) {
	emitOpsEventWindow(ex, typ, severity, entityType, entityID, summaryCode, needs, 0)
}

func emitOpsEventWindow(ex opsExec, typ string, severity int, entityType, entityID, summaryCode, needs string, dedupeWindow time.Duration) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("ops event %s panicked (ignored): %v", typ, rec)
		}
	}()
	if severity < 1 || severity > 3 {
		severity = 1
	}
	var existing string
	var err error
	if dedupeWindow > 0 {
		cutoff := time.Now().UTC().Add(-dedupeWindow).Format(time.RFC3339)
		err = ex.QueryRow(`SELECT id FROM ops_events
			WHERE type=? AND entity_type=? AND entity_id=? AND acked_at IS NULL AND created_at>=?
			LIMIT 1`, typ, entityType, entityID, cutoff).Scan(&existing)
	} else {
		err = ex.QueryRow(`SELECT id FROM ops_events
			WHERE type=? AND entity_type=? AND entity_id=? LIMIT 1`,
			typ, entityType, entityID).Scan(&existing)
	}
	if err == nil && existing != "" {
		return // deduped
	}
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		log.Printf("ops event %s: rand failed (ignored): %v", typ, err)
		return
	}
	id := "evt_" + hex.EncodeToString(raw)
	created := time.Now().UTC().Format(time.RFC3339)
	if _, err := ex.Exec(`INSERT INTO ops_events(id,type,severity,entity_type,entity_id,summary_code,needs,created_at)
		VALUES(?,?,?,?,?,?,?,?)`, id, typ, severity, entityType, entityID, summaryCode, needs, created); err != nil {
		log.Printf("ops event %s insert failed (ignored): %v", typ, err)
	}
}

func opsEntityID(id int64) string { return strconv.FormatInt(id, 10) }

// checkOpsSignupMilestone emits a sev1 celebrate event when the real
// (non-test, non-banned, non-demo) user count crosses 25/50/75/100. Called
// after signup; best-effort, never blocks account creation.
func (s *Server) checkOpsSignupMilestone() {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE is_test=0 AND is_banned=0 AND deactivated_at='' AND lower(email) NOT LIKE '%@demo.kudicircle.local'`).Scan(&n); err != nil {
		return
	}
	switch n {
	case 25, 50, 75, 100:
		emitOpsEventOnce(s.db, "signup_milestone", 1, "system",
			fmt.Sprintf("users_%d", n), fmt.Sprintf("milestone_%d", n), "celebrate")
	}
}

// opsPingStatus is the public opaque doorbell: latest event id and
// unacked counts only. No user data, no amounts, no entity ids.
func (s *Server) opsPingStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var latestID, lastAt string
	_ = s.db.QueryRow(`SELECT id,created_at FROM ops_events
		ORDER BY created_at DESC, rowid DESC LIMIT 1`).Scan(&latestID, &lastAt)
	counts := map[int]int{}
	rows, err := s.db.Query(`SELECT severity,COUNT(*) FROM ops_events
		WHERE acked_at IS NULL GROUP BY severity`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var sev, n int
			if rows.Scan(&sev, &n) == nil {
				counts[sev] = n
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"latest_event_id": latestID,
		"unacked_sev3":    counts[3],
		"unacked_sev2":    counts[2],
		"unacked_sev1":    counts[1],
		"last_event_at":   lastAt,
	})
}

// --- severity-3 Telegram DM to admin-linked chats ---

func (s *Server) opsNotifyLoop() {
	// First sweep shortly after boot (catch sev3 queued while down),
	// then every 30s. Cheap indexed query; no-op when queue empty.
	time.Sleep(5 * time.Second)
	for {
		s.dispatchOpsNotifications()
		time.Sleep(30 * time.Second)
	}
}

// dispatchOpsNotifications DMs each unacked, not-yet-notified sev3
// event once to every admin-linked Telegram chat. Events stay
// un-notified (for a later sweep) when no bot token or no linked
// admin chat exists yet. Send failure leaves the claim in place and
// logs — the ping-status poll remains the primary wake path.
func (s *Server) dispatchOpsNotifications() {
	if strings.TrimSpace(s.telegramToken) == "" {
		return
	}
	var chats []int64
	rows, err := s.db.Query(`SELECT l.chat_id FROM telegram_links l
		JOIN users u ON u.id=l.user_id WHERE u.is_admin=1 AND u.is_banned=0`)
	if err != nil {
		return
	}
	for rows.Next() {
		var chatID int64
		if rows.Scan(&chatID) == nil && chatID != 0 {
			chats = append(chats, chatID)
		}
	}
	rows.Close()
	if len(chats) == 0 {
		return
	}
	type pending struct{ id, typ, created string }
	var events []pending
	erows, err := s.db.Query(`SELECT id,type,created_at FROM ops_events
		WHERE severity=3 AND acked_at IS NULL AND notified_at IS NULL
		ORDER BY created_at ASC LIMIT 5`)
	if err != nil {
		return
	}
	for erows.Next() {
		var p pending
		if erows.Scan(&p.id, &p.typ, &p.created) == nil {
			events = append(events, p)
		}
	}
	erows.Close()
	for _, p := range events {
		res, err := s.db.Exec(`UPDATE ops_events SET notified_at=?
			WHERE id=? AND notified_at IS NULL`, time.Now().UTC().Format(time.RFC3339), p.id)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue // claimed elsewhere
		}
		when := p.created
		if t, err := time.Parse(time.RFC3339, p.created); err == nil {
			lagos := time.FixedZone("WAT", 60*60)
			when = t.In(lagos).Format("15:04 WAT, 2 Jan")
		}
		text := fmt.Sprintf("🔔 <b>KudiCircle ops:</b> %s (sev3) at %s.\nDetails in admin: https://kudicircle.qd.je\nNaNa has been pinged via the wake queue.",
			tgEsc(p.typ), tgEsc(when))
		for _, chatID := range chats {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			if err := s.telegramSend(ctx, chatID, text, nil); err != nil {
				log.Printf("ops sev3 DM %s failed: %v", p.id, err)
			}
			cancel()
		}
	}
}
