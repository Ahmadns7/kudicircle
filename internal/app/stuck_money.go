package app

// Stuck-money watchdog (read-only).
//
// Hourly sweep for money that has been sitting too long:
//   - cash-out pending admin approval > 12h          (sev3)
//   - cash-out approved but transfer unpaid > 12h    (sev3)
//   - dispute silent > 48h (no statement/evidence)   (sev3)
//   - escrow funded, no delivery past deadline + 2d  (sev2)
//   - delivered but unreleased > 7d                  (sev2)
// plus the backup staleness check in backup_watch.go.
//
// It only emits ops events (enums only, 24h dedupe per entity) and
// serves an admin view with DRAFT user-message templates (EN + Hausa).
// It never auto-refunds, auto-releases, or sends any message.

import (
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func (s *Server) registerStuckMoneyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/stuck-money", s.requireAuth(s.adminStuckMoney))
}

// startStuckMoneyLoop spawns the hourly sweep goroutine (first run
// ~3min after boot). Call it directly, not with `go`. Kill-switch:
// OPS_STUCK=off.
func (s *Server) startStuckMoneyLoop() {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("OPS_STUCK")), "off") {
		log.Printf("stuck-money loop disabled (OPS_STUCK=off)")
		return
	}
	go func() {
		time.Sleep(3 * time.Minute)
		for {
			s.sweepStuckMoney()
			if n, err := s.reconcilePaystackAdminPending(); err != nil {
				log.Printf("paystack admin reconcile: %v", err)
			} else if n > 0 {
				log.Printf("paystack admin reconcile: completed %d pending action(s)", n)
			}
			time.Sleep(time.Hour)
		}
	}()
}

type stuckMoneyItem struct {
	ID         int64   `json:"id"`
	AgeHours   float64 `json:"ageHours"`
	AmountKobo int64   `json:"amountKobo"` // admin-only
	Status     string  `json:"status,omitempty"`
}

type stuckMoneyBuckets struct {
	CashoutPending12h        []stuckMoneyItem `json:"cashoutPending12h"`
	CashoutApprovedUnpaid12h []stuckMoneyItem `json:"cashoutApprovedUnpaid12h"`
	DisputeSilent48h         []stuckMoneyItem `json:"disputeSilent48h"`
	EscrowNoDelivery7d       []stuckMoneyItem `json:"escrowNoDelivery7d"`
	DeliveredUnreleased7d    []stuckMoneyItem `json:"deliveredUnreleased7d"`
}

// stuckMoneyQuery runs one bucket query; a schema surprise (missing
// lazy-migrated column/table) yields an empty bucket + log line
// instead of taking the sweep or handler down.
func (s *Server) stuckMoneyQuery(bucket, query string) []stuckMoneyItem {
	items := []stuckMoneyItem{}
	rows, err := s.db.Query(query)
	if err != nil {
		log.Printf("stuck-money %s query failed: %v", bucket, err)
		return items
	}
	defer rows.Close()
	for rows.Next() {
		var it stuckMoneyItem
		if err := rows.Scan(&it.ID, &it.AgeHours, &it.AmountKobo, &it.Status); err != nil {
			log.Printf("stuck-money %s scan failed: %v", bucket, err)
			continue
		}
		items = append(items, it)
	}
	return items
}

func (s *Server) stuckMoneyBuckets() stuckMoneyBuckets {
	// transfer_status lives in the lazy bank migration and
	// dispute_evidence in the lazy trust migration; both idempotent.
	_ = s.migrateBank()
	s.ensureAutopilotTrust()
	remaining := `MAX(c.amount_kobo-COALESCE(c.released_kobo,0)-COALESCE(c.refunded_kobo,0),0)`
	return stuckMoneyBuckets{
		CashoutPending12h: s.stuckMoneyQuery("cashoutPending12h", `
			SELECT id,(julianday('now')-julianday(created_at))*24,amount_kobo,status
			FROM cashout_requests
			WHERE status='pending' AND created_at <= datetime('now','-12 hours')
			ORDER BY created_at ASC LIMIT 200`),
		CashoutApprovedUnpaid12h: s.stuckMoneyQuery("cashoutApprovedUnpaid12h", `
			SELECT id,(julianday('now')-julianday(updated_at))*24,amount_kobo,
			       COALESCE(NULLIF(transfer_status,''),'not_started')
			FROM cashout_requests
			WHERE status='approved'
			  AND COALESCE(transfer_status,'') IN ('','failed','reversed','initiating','otp')
			  AND updated_at <= datetime('now','-12 hours')
			ORDER BY updated_at ASC LIMIT 200`),
		// Silence = time since the latest of contract update, last
		// statement, last evidence. COALESCE guards SQLite MAX()
		// returning NULL when any argument is NULL.
		DisputeSilent48h: s.stuckMoneyQuery("disputeSilent48h", `
			SELECT c.id,
			  (julianday('now')-julianday(MAX(c.updated_at,
			    COALESCE((SELECT MAX(st.created_at) FROM contract_statements st WHERE st.contract_id=c.id),c.updated_at),
			    COALESCE((SELECT MAX(ev.created_at) FROM dispute_evidence ev WHERE ev.contract_id=c.id),c.updated_at))))*24,
			  `+remaining+`,c.status
			FROM contracts c
			WHERE c.status='disputed'
			  AND MAX(c.updated_at,
			    COALESCE((SELECT MAX(st.created_at) FROM contract_statements st WHERE st.contract_id=c.id),c.updated_at),
			    COALESCE((SELECT MAX(ev.created_at) FROM dispute_evidence ev WHERE ev.contract_id=c.id),c.updated_at))
			      <= datetime('now','-48 hours')
			ORDER BY c.updated_at ASC LIMIT 200`),
		// Funded = first escrow_fund / paystack_escrow_fund ledger tx
		// for the contract; deadline = MAX(7d, delivery_days+2d).
		EscrowNoDelivery7d: s.stuckMoneyQuery("escrowNoDelivery7d", `
			SELECT c.id,(julianday('now')-julianday(f.funded_at))*24,`+remaining+`,c.status
			FROM contracts c
			JOIN (SELECT contract_id,MIN(created_at) AS funded_at FROM ledger_transactions
			      WHERE kind IN ('escrow_fund','paystack_escrow_fund') AND contract_id IS NOT NULL
			      GROUP BY contract_id) f ON f.contract_id=c.id
			WHERE c.status IN ('pending_acceptance','in_progress')
			  AND NOT EXISTS (SELECT 1 FROM contract_deliveries d WHERE d.contract_id=c.id)
			  AND (julianday('now')-julianday(f.funded_at)) > MAX(7,COALESCE(c.delivery_days,0)+2)
			ORDER BY f.funded_at ASC LIMIT 200`),
		DeliveredUnreleased7d: s.stuckMoneyQuery("deliveredUnreleased7d", `
			SELECT c.id,
			  (julianday('now')-julianday(COALESCE(NULLIF(c.delivered_at,''),c.updated_at)))*24,
			  `+remaining+`,c.status
			FROM contracts c
			WHERE c.status='delivered'
			  AND COALESCE(NULLIF(c.delivered_at,''),c.updated_at) <= datetime('now','-7 days')
			ORDER BY c.delivered_at ASC LIMIT 200`),
	}
}

// Draft user-message templates per bucket. DRAFTS ONLY — nothing here
// is ever sent by the server; an admin copies/edits/sends manually.
// {id} and {amount} are placeholders for the admin to fill in.
var stuckMoneyTemplates = map[string]map[string]string{
	"cashoutPending12h": {
		"en": "Hello, your KudiCircle cash-out #{id} ({amount}) is still awaiting admin review. Sorry for the wait — it will be reviewed shortly and we will notify you here. Thank you for your patience.",
		"ha": "Sannu, cash-out dinka na KudiCircle #{id} ({amount}) har yanzu yana jiran dubawar admin. Yi hakuri da jiran — za a duba shi nan ba da dadewa ba, kuma za mu sanar da kai a nan. Mun gode da hakurinka.",
	},
	"cashoutApprovedUnpaid12h": {
		"en": "Hello, your KudiCircle cash-out #{id} ({amount}) was approved but the bank transfer has not completed yet. We are checking it with our payment provider and will update you as soon as it lands. Sorry for the delay.",
		"ha": "Sannu, an amince da cash-out dinka na KudiCircle #{id} ({amount}) amma tura kudin zuwa banki bai kammala ba tukuna. Muna dubawa tare da mai bada sabis din biyanmu, za mu sanar da kai da zarar ya isa. Yi hakuri da jinkirin.",
	},
	"disputeSilent48h": {
		"en": "Hello, contract #{id} ({amount} in escrow) is in dispute and we have not heard from you in over 48 hours. Please add a statement or evidence on the contract page so we can resolve it fairly. If we hear nothing, the admin may decide based on the evidence available.",
		"ha": "Sannu, kwangila #{id} ({amount} a escrow) tana cikin takaddama kuma ba mu ji daga gare ka ba sama da sa'o'i 48. Don Allah ka kara bayani ko shaida a shafin kwangilar domin mu warware ta cikin adalci. Idan ba mu ji komai ba, admin na iya yanke hukunci bisa shaidar da ke akwai.",
	},
	"escrowNoDelivery7d": {
		"en": "Hello, contract #{id} ({amount} in escrow) was funded a while ago and no delivery has been submitted yet. Freelancer: please deliver or update the client on progress. Client: please message the freelancer here if you have not heard from them. Admin can help if you are stuck.",
		"ha": "Sannu, an saka kudi a kwangila #{id} ({amount} a escrow) tun da dadewa kuma har yanzu ba a mika aiki ba. Mai aikin: don Allah ka mika aikin ko ka sanar da mai kwangilar ci gaban aiki. Mai kwangilar: don Allah ka aika sako ga mai aikin a nan idan ba ka ji daga gare shi ba. Admin na iya taimakawa idan kun makale.",
	},
	"deliveredUnreleased7d": {
		"en": "Hello, contract #{id} ({amount} in escrow) was delivered over 7 days ago and the payment has not been released yet. Client: please review the delivery and release the payment, or open a dispute if there is a problem. Freelancer: thank you for your patience.",
		"ha": "Sannu, an mika aikin kwangila #{id} ({amount} a escrow) sama da kwanaki 7 da suka wuce kuma har yanzu ba a saki kudin ba. Mai kwangilar: don Allah ka duba aikin ka saki kudin, ko ka bude takaddama idan akwai matsala. Mai aikin: mun gode da hakurinka.",
	},
}

// sweepStuckMoney emits one ops event per stuck entity (24h dedupe)
// and runs the backup staleness check. No money moves, no messages.
func (s *Server) sweepStuckMoney() {
	b := s.stuckMoneyBuckets()
	emit := func(items []stuckMoneyItem, typ string, severity int, entityType, needs string) {
		for _, it := range items {
			emitOpsEventWindow(s.db, typ, severity, entityType, opsEntityID(it.ID),
				typ, needs, 24*time.Hour)
		}
	}
	emit(b.CashoutPending12h, "cashout_stuck", 3, "cashout", "lee_approval")
	emit(b.CashoutApprovedUnpaid12h, "cashout_unpaid", 3, "cashout", "investigate")
	emit(b.DisputeSilent48h, "dispute_silent", 3, "contract", "investigate")
	emit(b.EscrowNoDelivery7d, "escrow_no_delivery", 2, "contract", "investigate")
	emit(b.DeliveredUnreleased7d, "escrow_delivered_unreleased", 2, "contract", "investigate")
	s.checkBackupWatch()
}

// GET /api/admin/stuck-money — buckets with amounts (admin only) plus
// draft EN/HA message templates per bucket.
func (s *Server) adminStuckMoney(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	b := s.stuckMoneyBuckets()
	writeJSON(w, 200, map[string]any{
		"buckets": b,
		"counts": map[string]int{
			"cashoutPending12h":        len(b.CashoutPending12h),
			"cashoutApprovedUnpaid12h": len(b.CashoutApprovedUnpaid12h),
			"disputeSilent48h":         len(b.DisputeSilent48h),
			"escrowNoDelivery7d":       len(b.EscrowNoDelivery7d),
			"deliveredUnreleased7d":    len(b.DeliveredUnreleased7d),
		},
		"templates":     stuckMoneyTemplates,
		"templatesNote": "Drafts only — never sent automatically. Fill in {id} and {amount}, edit, and send manually.",
	})
}
