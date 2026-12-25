package app

// KC-08: private attachments IDOR audit. Every handler that serves
// private files/downloads is exercised as owner, counterparty,
// stranger, legacy admin, staff-role admin and unauthenticated, plus
// path-traversal / symlink probes and the public /uploads/ route.
// Fixtures are rows + files in the test server's temp DATA_DIR only.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func kcRaw(t *testing.T, ts *httptest.Server, c *testClient, method, path, jsonBody string) (int, http.Header, []byte) {
	t.Helper()
	var body io.Reader
	if jsonBody != "" {
		body = bytes.NewBufferString(jsonBody)
	}
	req, err := http.NewRequest(method, ts.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if jsonBody != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	// Same-origin header like a browser fetch (strict origin guard
	// on mutating cookie-authenticated requests).
	req.Header.Set("Origin", ts.URL)
	if c != nil && c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, raw
}

func kcWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func kcInsert(t *testing.T, s *Server, query string, args ...any) int64 {
	t.Helper()
	res, err := s.db.Exec(query, args...)
	if err != nil {
		t.Fatalf("insert %q: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestKCPrivateFilesIDOR(t *testing.T) {
	s, ts := newTestServer(t)
	s.ensureAutopilotTrust()

	clientA := signup(t, ts, "kc08-client@example.com", "KC Client")
	// First signup is auto-admin; A must be a plain contract party.
	if _, err := s.db.Exec(`UPDATE users SET is_admin=0,staff_role='' WHERE id=?`, clientA.userID); err != nil {
		t.Fatal(err)
	}
	freelancer := signup(t, ts, "kc08-free@example.com", "KC Freelancer")
	stranger := signup(t, ts, "kc08-stranger@example.com", "KC Stranger")
	admin := signup(t, ts, "kc08-admin@example.com", "KC Admin")
	makeAdmin(t, s, admin) // legacy is_admin
	staffAdmin := signup(t, ts, "kc08-staff@example.com", "KC Staff")
	if _, err := s.db.Exec(`UPDATE users SET is_admin=0,staff_role='admin' WHERE id=?`, staffAdmin.userID); err != nil {
		t.Fatal(err)
	}
	master := signup(t, ts, "kc08-master@example.com", "KC Master")
	if _, err := s.db.Exec(`UPDATE users SET is_admin=1,staff_role='master' WHERE id=?`, master.userID); err != nil {
		t.Fatal(err)
	}

	priv := filepath.Join(s.dataDir, "private_uploads")
	const deliveryMarker = "KC08-DELIVERY-SECRET"
	const dmMarker = "KC08-DM-SECRET"
	const evidenceMarker = "KC08-EVIDENCE-SECRET"
	const bizMarker = "KC08-BIZDOC-SECRET"

	// Contract A(client) <-> freelancer, with a delivery file.
	contractID := kcInsert(t, s, `INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status)
		VALUES('job',?,?,'KC08 contract',100000,500,'disputed')`, clientA.userID, freelancer.userID)
	deliveryID := kcInsert(t, s, `INSERT INTO contract_deliveries(contract_id,note,link_url) VALUES(?,'done','')`, contractID)
	kcWrite(t, filepath.Join(priv, "kc08delivery.png"), deliveryMarker)
	fileID := kcInsert(t, s, `INSERT INTO delivery_files(delivery_id,contract_id,stored_name,content_type,size_bytes)
		VALUES(?,?,'kc08delivery.png','image/png',?)`, deliveryID, contractID, len(deliveryMarker))
	// A second contract A<->stranger: file/evidence ids from contract 1
	// must not resolve under contract 2 even for a party of contract 2.
	otherContractID := kcInsert(t, s, `INSERT INTO contracts(source_type,client_id,freelancer_id,title,amount_kobo,commission_bps,status)
		VALUES('job',?,?,'KC08 other',100000,500,'disputed')`, clientA.userID, stranger.userID)

	// DM attachment A -> freelancer.
	msgID := kcInsert(t, s, `INSERT INTO messages(from_id,to_id,body) VALUES(?,?,'see attached')`,
		clientA.userID, freelancer.userID)
	kcWrite(t, filepath.Join(priv, "dm", "kc08dm.png"), dmMarker)
	attachID := kcInsert(t, s, `INSERT INTO message_attachments(message_id,uploader_id,kind,stored_name,original_name,content_type,size_bytes)
		VALUES(?,?,'image','kc08dm.png','photo.png','image/png',?)`, msgID, clientA.userID, len(dmMarker))

	// Dispute evidence file on the contract, uploaded by A.
	kcWrite(t, filepath.Join(priv, "dispute-evidence", "kc08ev.pdf"), evidenceMarker)
	evidenceID := kcInsert(t, s, `INSERT INTO dispute_evidence(contract_id,user_id,kind,body,file_name,file_path,mime,size)
		VALUES(?,?,'file','','receipt.pdf','dispute-evidence/kc08ev.pdf','application/pdf',?)`,
		contractID, clientA.userID, len(evidenceMarker))

	// Business verification document owned by A (admin-review only).
	kcWrite(t, filepath.Join(priv, "business-verification", "kc08biz.pdf"), bizMarker)
	bizID := kcInsert(t, s, `INSERT INTO business_verifications(user_id,business_name,reg_number,doc_type,doc_path,doc_name)
		VALUES(?,'KC08 Ltd','RC1','cac_certificate','business-verification/kc08biz.pdf','cac.pdf')`, clientA.userID)

	actors := map[string]*testClient{
		"owner": clientA, "counterparty": freelancer, "stranger": stranger,
		"admin": admin, "staffAdmin": staffAdmin, "unauth": nil,
	}
	cases := []struct {
		name   string
		path   string
		marker string
		want   map[string]int
	}{
		{
			name:   "contract delivery file",
			path:   fmt.Sprintf("/api/contracts/%d/files/%d", contractID, fileID),
			marker: deliveryMarker,
			want: map[string]int{"owner": 200, "counterparty": 200, "stranger": 404,
				"admin": 200, "staffAdmin": 200, "unauth": 401},
		},
		{
			// DM semantics: sender/recipient only, admins get the
			// same 404 as a stranger (chatmedia.go security model).
			name:   "DM attachment",
			path:   fmt.Sprintf("/api/messages/attachments/%d", attachID),
			marker: dmMarker,
			want: map[string]int{"owner": 200, "counterparty": 200, "stranger": 404,
				"admin": 404, "staffAdmin": 404, "unauth": 401},
		},
		{
			// Evidence keeps this feature's established 403 for
			// non-parties (same as timeline/add); no bytes leak.
			name:   "dispute evidence download",
			path:   fmt.Sprintf("/api/contracts/%d/dispute/evidence/%d/download", contractID, evidenceID),
			marker: evidenceMarker,
			want: map[string]int{"owner": 200, "counterparty": 200, "stranger": 403,
				"admin": 200, "staffAdmin": 200, "unauth": 401},
		},
		{
			// Business documents are admin-review only: even the
			// owner has no download route for their own document.
			name:   "business verification document",
			path:   fmt.Sprintf("/api/admin/business-verifications/%d/document", bizID),
			marker: bizMarker,
			want: map[string]int{"owner": 403, "counterparty": 403, "stranger": 403,
				"admin": 200, "staffAdmin": 200, "unauth": 401},
		},
	}
	for _, tc := range cases {
		for actor, c := range actors {
			status, header, raw := kcRaw(t, ts, c, "GET", tc.path, "")
			if status != tc.want[actor] {
				t.Errorf("%s as %s: got %d want %d (body %q)", tc.name, actor, status, tc.want[actor], raw)
				continue
			}
			if status == 200 {
				if !bytes.Contains(raw, []byte(tc.marker)) {
					t.Errorf("%s as %s: 200 without file bytes", tc.name, actor)
				}
				if header.Get("X-Content-Type-Options") != "nosniff" ||
					!strings.Contains(header.Get("Content-Security-Policy"), "sandbox") ||
					!strings.Contains(header.Get("Cache-Control"), "no-store") ||
					header.Get("Content-Disposition") == "" {
					t.Errorf("%s as %s: weak download headers %v", tc.name, actor, header)
				}
			} else if bytes.Contains(raw, []byte(tc.marker)) {
				t.Errorf("%s as %s: %d leaked file bytes", tc.name, actor, status)
			}
		}
	}

	// Cross-contract id reuse: party of contract 2, ids from contract 1.
	if status, _, raw := kcRaw(t, ts, clientA, "GET",
		fmt.Sprintf("/api/contracts/%d/files/%d", otherContractID, fileID), ""); status != 404 || bytes.Contains(raw, []byte(deliveryMarker)) {
		t.Errorf("cross-contract delivery file: %d %q", status, raw)
	}
	if status, _, raw := kcRaw(t, ts, clientA, "GET",
		fmt.Sprintf("/api/contracts/%d/dispute/evidence/%d/download", otherContractID, evidenceID), ""); status != 404 || bytes.Contains(raw, []byte(evidenceMarker)) {
		t.Errorf("cross-contract evidence: %d %q", status, raw)
	}
	// Nonexistent ids look the same as forbidden ones where 404 is used.
	if status, _, _ := kcRaw(t, ts, stranger, "GET",
		fmt.Sprintf("/api/contracts/%d/files/999999", contractID), ""); status != 404 {
		t.Errorf("nonexistent delivery file as stranger: %d", status)
	}

	// --- traversal / symlink probes (planted rows + planted links) ---
	secretPath := filepath.Join(s.dataDir, "kc08-outside-secret.txt")
	kcWrite(t, secretPath, "KC08-OUTSIDE-SECRET")
	// Delivery row whose stored_name escapes private_uploads.
	evilFileID := kcInsert(t, s, `INSERT INTO delivery_files(delivery_id,contract_id,stored_name,content_type,size_bytes)
		VALUES(?,?,'../kc08-outside-secret.txt','image/png',10)`, deliveryID, contractID)
	if status, _, raw := kcRaw(t, ts, clientA, "GET",
		fmt.Sprintf("/api/contracts/%d/files/%d", contractID, evilFileID), ""); status != 404 || bytes.Contains(raw, []byte("OUTSIDE")) {
		t.Errorf("delivery traversal stored_name: %d %q", status, raw)
	}
	// Symlink inside private_uploads pointing outside it.
	if err := os.Symlink(secretPath, filepath.Join(priv, "kc08link.png")); err == nil {
		linkFileID := kcInsert(t, s, `INSERT INTO delivery_files(delivery_id,contract_id,stored_name,content_type,size_bytes)
			VALUES(?,?,'kc08link.png','image/png',10)`, deliveryID, contractID)
		if status, _, raw := kcRaw(t, ts, clientA, "GET",
			fmt.Sprintf("/api/contracts/%d/files/%d", contractID, linkFileID), ""); status != 404 || bytes.Contains(raw, []byte("OUTSIDE")) {
			t.Errorf("delivery symlink escape: %d %q", status, raw)
		}
	}
	// DM / evidence / business rows with escaping paths.
	evilMsg := kcInsert(t, s, `INSERT INTO messages(from_id,to_id,body) VALUES(?,?,'x')`, clientA.userID, freelancer.userID)
	evilAttach := kcInsert(t, s, `INSERT INTO message_attachments(message_id,uploader_id,kind,stored_name,original_name,content_type,size_bytes)
		VALUES(?,?,'file','../../kc08-outside-secret.txt','x.txt','text/plain',10)`, evilMsg, clientA.userID)
	if status, _, raw := kcRaw(t, ts, clientA, "GET",
		fmt.Sprintf("/api/messages/attachments/%d", evilAttach), ""); status != 404 || bytes.Contains(raw, []byte("OUTSIDE")) {
		t.Errorf("DM traversal stored_name: %d %q", status, raw)
	}
	evilEvidence := kcInsert(t, s, `INSERT INTO dispute_evidence(contract_id,user_id,kind,file_name,file_path,mime,size)
		VALUES(?,?,'file','x.pdf','../kc08-outside-secret.txt','application/pdf',10)`, contractID, clientA.userID)
	if status, _, raw := kcRaw(t, ts, clientA, "GET",
		fmt.Sprintf("/api/contracts/%d/dispute/evidence/%d/download", contractID, evilEvidence), ""); status != 404 || bytes.Contains(raw, []byte("OUTSIDE")) {
		t.Errorf("evidence traversal file_path: %d %q", status, raw)
	}
	evilBiz := kcInsert(t, s, `INSERT INTO business_verifications(user_id,business_name,doc_path,doc_name)
		VALUES(?,'Evil Ltd','../kc08-outside-secret.txt','x.pdf')`, clientA.userID)
	if status, _, raw := kcRaw(t, ts, admin, "GET",
		fmt.Sprintf("/api/admin/business-verifications/%d/document", evilBiz), ""); status != 404 || bytes.Contains(raw, []byte("OUTSIDE")) {
		t.Errorf("business doc traversal doc_path: %d %q", status, raw)
	}

	// --- public /uploads/: public media only, private names unreachable ---
	kcWrite(t, filepath.Join(s.dataDir, "uploads", "kc08public.png"), "KC08-PUBLIC")
	if status, _, raw := kcRaw(t, ts, nil, "GET", "/uploads/kc08public.png", ""); status != 200 || !bytes.Contains(raw, []byte("KC08-PUBLIC")) {
		t.Errorf("public upload unauth: %d %q", status, raw)
	}
	for _, path := range []string{
		"/uploads/kc08delivery.png",                        // private delivery name, public route
		"/uploads/dm/kc08dm.png",                           // private DM subtree
		"/uploads/../private_uploads/kc08delivery.png",     // dot-dot
		"/uploads/%2e%2e/private_uploads/kc08delivery.png", // encoded dot-dot
		"/uploads/..%2fprivate_uploads%2fkc08delivery.png",
		"/uploads/%2e%2e%2fprivate_uploads%2fdm%2fkc08dm.png",
	} {
		status, _, raw := kcRaw(t, ts, nil, "GET", path, "")
		if status == 200 || bytes.Contains(raw, []byte("SECRET")) {
			t.Errorf("public route %s: %d leaked %q", path, status, raw)
		}
	}
	// Symlink planted in uploads/ pointing at a private file.
	if err := os.Symlink(filepath.Join(priv, "kc08delivery.png"),
		filepath.Join(s.dataDir, "uploads", "kc08publink.png")); err == nil {
		if status, _, raw := kcRaw(t, ts, nil, "GET", "/uploads/kc08publink.png", ""); status == 200 || bytes.Contains(raw, []byte(deliveryMarker)) {
			t.Errorf("public symlink to private file: %d %q", status, raw)
		}
	}

	// --- generated private downloads (no file id to guess) ---
	// Data export: own data only, step-up required.
	if status, _, _ := kcRaw(t, ts, nil, "POST", "/api/security/export", `{"password":"mango-tractor-42"}`); status != 401 {
		t.Errorf("export unauth: %d", status)
	}
	if status, _, raw := kcRaw(t, ts, clientA, "POST", "/api/security/export", `{"password":"wrong-password"}`); status == 200 || bytes.Contains(raw, []byte("kc08-client@example.com")) {
		t.Errorf("export wrong step-up: %d", status)
	}
	status, header, raw := kcRaw(t, ts, clientA, "POST", "/api/security/export", `{"password":"mango-tractor-42"}`)
	if status != 200 || !bytes.Contains(raw, []byte("kc08-client@example.com")) ||
		bytes.Contains(raw, []byte("kc08-stranger@example.com")) {
		t.Errorf("export own: %d", status)
	}
	if header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(header.Get("Cache-Control"), "no-store") {
		t.Errorf("export headers: %v", header)
	}
	// Wallet CSV: scoped to caller, no user parameter exists.
	if status, _, _ := kcRaw(t, ts, nil, "GET", "/api/wallet/transactions.csv", ""); status != 401 {
		t.Errorf("wallet csv unauth: %d", status)
	}
	if status, header, _ := kcRaw(t, ts, stranger, "GET", "/api/wallet/transactions.csv", ""); status != 200 ||
		header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("wallet csv own: %d %v", status, header)
	}
	// Escrow export: admin only.
	if status, _, _ := kcRaw(t, ts, stranger, "GET", "/api/admin/escrow/export", ""); status != 403 {
		t.Errorf("escrow export stranger: %d", status)
	}
	if status, _, _ := kcRaw(t, ts, nil, "GET", "/api/admin/escrow/export", ""); status != 401 {
		t.Errorf("escrow export unauth: %d", status)
	}
	if status, header, _ := kcRaw(t, ts, admin, "GET", "/api/admin/escrow/export", ""); status != 200 ||
		header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("escrow export admin: %d %v", status, header)
	}
	// Invoice read + QR: owner only, stranger 404.
	invStatus, _, invRaw := kcRaw(t, ts, clientA, "POST", "/api/me/invoices",
		`{"clientName":"Acme Ltd","items":[{"description":"Landing page","quantity":1,"unitKobo":100000}]}`)
	if invStatus != 201 {
		t.Fatalf("create invoice: %d %s", invStatus, invRaw)
	}
	var invBody map[string]any
	if err := json.Unmarshal(invRaw, &invBody); err != nil {
		t.Fatal(err)
	}
	invID := int64(invBody["id"].(float64))
	if status, _, _ := kcRaw(t, ts, stranger, "GET", fmt.Sprintf("/api/me/invoices/%d", invID), ""); status != 404 {
		t.Errorf("invoice stranger: %d", status)
	}
	if status, _, _ := kcRaw(t, ts, stranger, "GET", fmt.Sprintf("/api/me/invoices/%d/qr.svg", invID), ""); status != 404 {
		t.Errorf("invoice QR stranger: %d", status)
	}
	if status, _, _ := kcRaw(t, ts, clientA, "GET", fmt.Sprintf("/api/me/invoices/%d/qr.svg", invID), ""); status != 200 {
		t.Errorf("invoice QR owner: %d", status)
	}
	if status, _, _ := kcRaw(t, ts, nil, "GET", fmt.Sprintf("/api/me/invoices/%d/qr.svg", invID), ""); status != 401 {
		t.Errorf("invoice QR unauth: %d", status)
	}
	// Referral QR: caller's own code only.
	if status, header, _ := kcRaw(t, ts, clientA, "GET", "/api/me/referrals/qr.svg", ""); status != 200 ||
		!strings.Contains(header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("referral QR own: %d %v", status, header)
	}
	if status, _, _ := kcRaw(t, ts, nil, "GET", "/api/me/referrals/qr.svg", ""); status != 401 {
		t.Errorf("referral QR unauth: %d", status)
	}

	// --- backup download: master + step-up only, no path input ---
	backupDir := t.TempDir()
	t.Setenv("BACKUP_DIR", backupDir)
	kcWrite(t, filepath.Join(backupDir, "circle-20261225T000000Z.db.gz"), "KC08-BACKUP-SECRET")
	kcWrite(t, filepath.Join(backupDir, "circle-20261225T000000Z.db.gz.sha256"), "deadbeef")
	for name, c := range map[string]*testClient{
		"stranger": stranger, "admin": admin, "staffAdmin": staffAdmin, "unauth": nil,
	} {
		status, _, raw := kcRaw(t, ts, c, "POST", "/api/admin/backup/latest", `{"password":"mango-tractor-42"}`)
		if status == 200 || bytes.Contains(raw, []byte("KC08-BACKUP")) {
			t.Errorf("backup as %s: %d leaked", name, status)
		}
	}
	if status, _, raw := kcRaw(t, ts, master, "POST", "/api/admin/backup/latest", `{"password":"wrong-password"}`); status == 200 || bytes.Contains(raw, []byte("KC08-BACKUP")) {
		t.Errorf("backup master wrong step-up: %d", status)
	}
	status, header, raw = kcRaw(t, ts, master, "POST", "/api/admin/backup/latest", `{"password":"mango-tractor-42"}`)
	if status != 200 || !bytes.Contains(raw, []byte("KC08-BACKUP-SECRET")) {
		t.Errorf("backup master: %d %q", status, raw)
	}
	if header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(header.Get("Content-Security-Policy"), "sandbox") ||
		!strings.Contains(header.Get("Content-Disposition"), "attachment") {
		t.Errorf("backup headers: %v", header)
	}
}
