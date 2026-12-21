package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func publicVerify(t *testing.T, url, ref string) (int, map[string]any, string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"reference": ref})
	res, err := http.Post(url+"/api/public/verify-transaction", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return res.StatusCode, out, string(body)
}

func TestPublicVerifySection(t *testing.T) {
	_, ts := newTestServer(t)
	owner := signup(t, ts, "verify.owner@gmail.com", "Verify Owner")
	status, dep := owner.do("POST", "/api/wallet/deposit",
		map[string]any{"amount": "10000"}, "verify-section-1")
	if status != 201 {
		t.Fatalf("deposit: %d %v", status, dep)
	}
	ref, _ := dep["reference"].(string)
	if ref == "" {
		t.Fatalf("no reference in deposit response: %v", dep)
	}

	// Page renders without auth and contains the form.
	res, err := http.Get(ts.URL + "/verify")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(page), "Verify a transaction") ||
		!strings.Contains(string(page), `<script src="/verify/section.js"`) {
		t.Fatalf("verify page = %d, missing form/external script", res.StatusCode)
	}
	// Regression: the site CSP is script-src 'self' with no
	// 'unsafe-inline', so an inline <script> is silently blocked by
	// the browser and the result card never renders (API still
	// returns found:true). The page must load its JS same-origin.
	if strings.Contains(string(page), "<script>") ||
		strings.Contains(string(page), "<script\n") {
		t.Fatal("verify page contains inline script, blocked by CSP script-src 'self'")
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("verify page CSP = %q, want script-src 'self'", csp)
	}
	jsRes, err := http.Get(ts.URL + "/verify/section.js")
	if err != nil {
		t.Fatal(err)
	}
	js, _ := io.ReadAll(jsRes.Body)
	jsRes.Body.Close()
	if jsRes.StatusCode != 200 ||
		!strings.Contains(jsRes.Header.Get("Content-Type"), "javascript") ||
		!strings.Contains(string(js), "/api/public/verify-transaction") ||
		!strings.Contains(string(js), "Genuine KudiCircle transaction") {
		t.Fatalf("verify script = %d %q, missing lookup/render", jsRes.StatusCode, jsRes.Header.Get("Content-Type"))
	}

	// Genuine reference (any case, bare suffix, full URL) verifies,
	// with no private fields.
	for _, in := range []string{ref, strings.ToLower(ref), ref[len("KC-TXN-"):],
		"https://kudicircle.qd.je/verify/transaction/" + ref} {
		status, out, raw := publicVerify(t, ts.URL, in)
		if status != 200 || out["found"] != true || out["reference"] != ref ||
			out["status"] != "completed" || out["testMode"] != false {
			t.Fatalf("verify %q = %d %v", in, status, out)
		}
		for _, leak := range []string{"Verify Owner", "verify.owner", "memo", "balance", "actor"} {
			if strings.Contains(raw, leak) {
				t.Fatalf("verify %q leaked %q: %s", in, leak, raw)
			}
		}
	}

	// Unknown and malformed references: identical generic response.
	_, unknown, unknownRaw := publicVerify(t, ts.URL, "KC-TXN-AAAAAAAAAAAAAAAA")
	_, malformed, malformedRaw := publicVerify(t, ts.URL, "not-a-reference!!")
	if unknown["found"] != false || malformed["found"] != false || unknownRaw != malformedRaw {
		t.Fatalf("miss responses differ: %s vs %s", unknownRaw, malformedRaw)
	}

	// Bare invoice number: generic needs-code, confirms nothing —
	// same answer for a plausible-but-unknown number.
	_, inv, _ := publicVerify(t, ts.URL, "KC-INV-20261216-999999")
	if inv["found"] != false || inv["needsInvoiceCode"] != true {
		t.Fatalf("bare invoice number = %v, want generic needs-code", inv)
	}
	// Invoice number with a wrong code: generic not-found.
	_, invBad, invBadRaw := publicVerify(t, ts.URL, "KC-INV-20261216-999999 wrongcodewrongcode")
	if invBad["found"] != false || invBadRaw != unknownRaw {
		t.Fatalf("invoice wrong code = %s, want identical generic miss", invBadRaw)
	}
}

func TestParseVerifyInput(t *testing.T) {
	if ref, _, _ := parseVerifyInput(" kc-txn-abcdefgh234567ab "); ref != "KC-TXN-ABCDEFGH234567AB" {
		t.Fatalf("lowercase ref parsed as %q", ref)
	}
	if _, num, tok := parseVerifyInput("https://kudicircle.qd.je/verify/invoice/KC-INV-20261216-7/abcDEF123"); num != "KC-INV-20261216-7" || tok != "abcDEF123" {
		t.Fatalf("invoice URL parsed as %q %q", num, tok)
	}
	if r, n, tok := parseVerifyInput("'; DROP TABLE users;--"); r != "" || n != "" || tok != "" {
		t.Fatalf("injection parsed as %q %q %q", r, n, tok)
	}
}
