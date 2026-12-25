package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func stuckInsert(t *testing.T, s *Server, query string, args ...any) int64 {
	t.Helper()
	res, err := s.db.Exec(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func stuckIDs(items []stuckMoneyItem) map[int64]stuckMoneyItem {
	out := map[int64]stuckMoneyItem{}
	for _, it := range items {
		out[it.ID] = it
	}
	return out
}

func TestStuckMoneyBucketsAndSweep(t *testing.T) {
	s, ts := newTestServer(t)
	admin := reconAdminClient(t, s, ts)
	if err := s.migrateBank(); err != nil {
		t.Fatal(err)
	}
	s.ensureAutopilotTrust()
	// Fresh backup dir so the sweep's backup check stays quiet here.
	backupDir := t.TempDir()
	writeStuckBackupFile(t, backupDir, time.Now())
	if err := os.WriteFile(filepath.Join(backupDir, backupDrillMarkerName), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BACKUP_DIR", backupDir)

	client := stuckInsert(t, s, `INSERT INTO users(email,name,password_hash,username)
		VALUES('stuck-client@kudicircle.ng','Client','x','stuckclient')`)
	freelancer := stuckInsert(t, s, `INSERT INTO users(email,name,password_hash,username)
		VALUES('stuck-free@kudicircle.ng','Free','x','stuckfree')`)

	cashout := func(status, transfer string, amount int64, createdAgo, updatedAgo string) int64 {
		return stuckInsert(t, s, `INSERT INTO cashout_requests
			(user_id,amount_kobo,fee_kobo,status,transfer_status,created_at,updated_at)
			VALUES(?,?,100,?,?,datetime('now',?),datetime('now',?))`,
			client, amount, status, transfer, createdAgo, updatedAgo)
	}
	pendingOld := cashout("pending", "", 50000, "-13 hours", "-13 hours")
	pendingFresh := cashout("pending", "", 50000, "-1 hours", "-1 hours")
	approvedFailed := cashout("approved", "failed", 70000, "-30 hours", "-20 hours")
	approvedPaid := cashout("approved", "success", 70000, "-30 hours", "-20 hours")
	approvedFresh := cashout("approved", "", 70000, "-30 hours", "-2 hours")

	contract := func(status string, amount int64, deliveryDays int, deliveredAgo, updatedAgo string) int64 {
		return stuckInsert(t, s, `INSERT INTO contracts
			(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,
			 delivery_days,status,delivered_at,created_at,updated_at)
			VALUES('service',?,?,'job',?,500,?,?,
			  CASE WHEN ?='' THEN '' ELSE datetime('now',?) END,
			  datetime('now',?),datetime('now',?))`,
			client, freelancer, amount, deliveryDays, status,
			deliveredAgo, deliveredAgo, updatedAgo, updatedAgo)
	}
	// Dispute silent: contract updated 72h ago, last statement 60h ago.
	disputeSilent := contract("disputed", 90000, 3, "", "-72 hours")
	stuckInsert(t, s, `INSERT INTO contract_statements(contract_id,user_id,kind,body,created_at)
		VALUES(?,?,'statement','my side',datetime('now','-60 hours'))`, disputeSilent, client)
	// Dispute active: evidence 1h ago despite old contract update.
	disputeActive := contract("disputed", 90000, 3, "", "-72 hours")
	stuckInsert(t, s, `INSERT INTO dispute_evidence(contract_id,user_id,kind,body,created_at)
		VALUES(?,?,'note','proof',datetime('now','-1 hours'))`, disputeActive, freelancer)

	fund := func(contractID int64, ago string) {
		stuckInsert(t, s, `INSERT INTO ledger_transactions(kind,actor_id,contract_id,gross_kobo,reference,created_at)
			VALUES('paystack_escrow_fund',?,?,90000,'stuck-fund-'||?,datetime('now',?))`, client, contractID, contractID, ago)
	}
	// Funded 10d ago, 3-day delivery => past MAX(7, 3+2)=7d, no delivery.
	noDelivery := contract("in_progress", 90000, 3, "", "-10 days")
	fund(noDelivery, "-10 days")
	// Funded 10d ago but 30-day delivery => deadline not reached.
	longDelivery := contract("in_progress", 90000, 30, "", "-10 days")
	fund(longDelivery, "-10 days")
	// Funded long ago but a delivery exists.
	deliveredWork := contract("in_progress", 90000, 3, "", "-10 days")
	fund(deliveredWork, "-10 days")
	stuckInsert(t, s, `INSERT INTO contract_deliveries(contract_id,note,created_at)
		VALUES(?,'done',datetime('now','-9 days'))`, deliveredWork)

	deliveredOld := contract("delivered", 80000, 3, "-8 days", "-8 days")
	deliveredFresh := contract("delivered", 80000, 3, "-2 days", "-2 days")

	b := s.stuckMoneyBuckets()
	check := func(bucket string, items []stuckMoneyItem, wantIn, wantOut []int64) {
		t.Helper()
		ids := stuckIDs(items)
		for _, id := range wantIn {
			it, ok := ids[id]
			if !ok {
				t.Errorf("%s missing id %d (have %v)", bucket, id, items)
			} else if it.AgeHours <= 0 || it.AmountKobo <= 0 {
				t.Errorf("%s id %d bad item %+v", bucket, id, it)
			}
		}
		for _, id := range wantOut {
			if _, ok := ids[id]; ok {
				t.Errorf("%s should not contain id %d", bucket, id)
			}
		}
	}
	check("cashoutPending12h", b.CashoutPending12h, []int64{pendingOld}, []int64{pendingFresh})
	check("cashoutApprovedUnpaid12h", b.CashoutApprovedUnpaid12h,
		[]int64{approvedFailed}, []int64{approvedPaid, approvedFresh})
	check("disputeSilent48h", b.DisputeSilent48h, []int64{disputeSilent}, []int64{disputeActive})
	check("escrowNoDelivery7d", b.EscrowNoDelivery7d,
		[]int64{noDelivery}, []int64{longDelivery, deliveredWork})
	check("deliveredUnreleased7d", b.DeliveredUnreleased7d,
		[]int64{deliveredOld}, []int64{deliveredFresh})
	if it := stuckIDs(b.DisputeSilent48h)[disputeSilent]; it.AgeHours < 59 || it.AgeHours > 61 {
		t.Errorf("dispute silence age=%v want ~60h (from last statement)", it.AgeHours)
	}

	// Sweep emits one event per stuck entity; second sweep dedupes.
	s.sweepStuckMoney()
	s.sweepStuckMoney()
	for typ, sev := range map[string]int{
		"cashout_stuck": 3, "cashout_unpaid": 3, "dispute_silent": 3,
		"escrow_no_delivery": 2, "escrow_delivered_unreleased": 2,
	} {
		if n := opsCount(t, s, `type='`+typ+`' AND severity=`+fmt.Sprint(sev)); n != 1 {
			t.Errorf("ops %s sev%d count=%d want 1", typ, sev, n)
		}
	}
	if n := opsCount(t, s, `type='backup_stale'`); n != 0 {
		t.Errorf("fresh backup should not alert, got %d", n)
	}

	// Admin endpoint: buckets + EN/HA draft templates.
	status, body := admin.do("GET", "/api/admin/stuck-money", nil, "")
	if status != 200 {
		t.Fatalf("GET stuck-money status=%d body=%v", status, body)
	}
	templates, _ := body["templates"].(map[string]any)
	for _, bucket := range []string{"cashoutPending12h", "cashoutApprovedUnpaid12h",
		"disputeSilent48h", "escrowNoDelivery7d", "deliveredUnreleased7d"} {
		tpl, _ := templates[bucket].(map[string]any)
		if tpl == nil || tpl["en"] == "" || tpl["en"] == nil || tpl["ha"] == "" || tpl["ha"] == nil {
			t.Errorf("templates[%s]=%v want en+ha drafts", bucket, templates[bucket])
		}
	}
}

func writeStuckBackupFile(t *testing.T, dir string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, "circle-20261220T000000Z.db.gz")
	if err := os.WriteFile(path, []byte("backup"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBackupWatchStaleness(t *testing.T) {
	s, _ := newTestServer(t)
	now := time.Now()

	// Stale backup (48h) + no drill marker => sev3 + sev2.
	staleDir := t.TempDir()
	writeStuckBackupFile(t, staleDir, now.Add(-48*time.Hour))
	findings := backupWatchFindings(staleDir, now)
	if len(findings) != 2 || findings[0].typ != "backup_stale" || findings[0].severity != 3 ||
		findings[1].typ != "restore_drill_overdue" || findings[1].severity != 2 {
		t.Fatalf("stale findings=%+v", findings)
	}
	t.Setenv("BACKUP_DIR", staleDir)
	s.checkBackupWatch()
	s.checkBackupWatch() // 24h dedupe
	if n := opsCount(t, s, `type='backup_stale' AND severity=3`); n != 1 {
		t.Fatalf("backup_stale events=%d want 1", n)
	}
	if n := opsCount(t, s, `type='restore_drill_overdue' AND severity=2`); n != 1 {
		t.Fatalf("restore_drill_overdue events=%d want 1", n)
	}

	// Fresh backup + fresh marker => quiet.
	freshDir := t.TempDir()
	writeStuckBackupFile(t, freshDir, now.Add(-time.Hour))
	marker := filepath.Join(freshDir, backupDrillMarkerName)
	if err := os.WriteFile(marker, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if findings := backupWatchFindings(freshDir, now); len(findings) != 0 {
		t.Fatalf("fresh findings=%+v want none", findings)
	}

	// No backup at all + 41-day-old marker => backup_missing + drill.
	emptyDir := t.TempDir()
	oldMarker := filepath.Join(emptyDir, backupDrillMarkerName)
	if err := os.WriteFile(oldMarker, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-41 * 24 * time.Hour)
	if err := os.Chtimes(oldMarker, old, old); err != nil {
		t.Fatal(err)
	}
	findings = backupWatchFindings(emptyDir, now)
	if len(findings) != 2 || findings[0].summaryCode != "backup_missing" ||
		findings[1].typ != "restore_drill_overdue" {
		t.Fatalf("empty-dir findings=%+v", findings)
	}
}
