package app

// Public "Verify transaction" section (GET /verify).
//
// Anyone can paste a KC-TXN reference (or a full verify link) and get
// a status card: type, amount, fee, status, date, test-mode note.
// Never parties, memo, balance or account details. References are 80
// random bits, so lookup is unguessable; the endpoint is additionally
// rate-limited per IP and every miss (malformed or unknown) returns
// the identical generic response, so it cannot be used to enumerate.
//
// Invoice numbers are sequential, so an invoice number ALONE never
// confirms anything here: the caller must also supply the invoice's
// verification code (from its QR/link), exactly as on
// /verify/invoice/{number}/{token}. Pasting the full invoice verify
// link works. A bare invoice number gets a generic "add the code"
// response whether or not that invoice exists.

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

func (s *Server) registerVerifySectionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /verify", s.verifySectionPage)
	mux.HandleFunc("GET /verify-transaction", s.verifySectionPage)
	// The page script MUST be a same-origin file, not inline: the
	// site-wide CSP is script-src 'self' (no 'unsafe-inline'), which
	// silently blocked the original inline <script> — the form then
	// did a plain GET reload and no result ever rendered, even though
	// the API returned found:true.
	mux.HandleFunc("GET /verify/section.js", s.verifySectionScript)
	mux.HandleFunc("POST /api/public/verify-transaction", s.publicVerifyLookup)
}

type publicVerifyResult struct {
	Found      bool   `json:"found"`
	Kind       string `json:"kind,omitempty"` // "transaction" | "invoice"
	Reference  string `json:"reference,omitempty"`
	Type       string `json:"type,omitempty"`
	AmountKobo int64  `json:"amountKobo,omitempty"`
	Amount     string `json:"amount,omitempty"`
	FeeKobo    int64  `json:"feeKobo,omitempty"`
	Fee        string `json:"fee,omitempty"`
	Status     string `json:"status,omitempty"`
	Date       string `json:"date,omitempty"`
	TestMode   bool   `json:"testMode"`
	NeedsCode  bool   `json:"needsInvoiceCode,omitempty"`
	Message    string `json:"message,omitempty"`
}

var invoiceNumberRe = regexp.MustCompile(`(?i)^KC-INV-\d{8}-\d+$`)

// parseVerifyInput extracts (txnRef, invoiceNumber, invoiceToken)
// from whatever the visitor pasted: a reference, a bare suffix, a
// verify URL, an invoice number, or "number code".
func parseVerifyInput(raw string) (string, string, string) {
	in := strings.TrimSpace(raw)
	if in == "" || len(in) > 512 {
		return "", "", ""
	}
	// Full URL (transaction or invoice verify link).
	if strings.Contains(in, "/verify/") {
		if u, err := url.Parse(in); err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) == 3 && parts[0] == "verify" && parts[1] == "transaction" {
				return normalizeTxnReference(parts[2]), "", ""
			}
			if len(parts) == 4 && parts[0] == "verify" && parts[1] == "invoice" {
				num, _ := url.PathUnescape(parts[2])
				tok, _ := url.PathUnescape(parts[3])
				return "", strings.ToUpper(strings.TrimSpace(num)), strings.TrimSpace(tok)
			}
		}
		return "", "", ""
	}
	fields := strings.FieldsFunc(in, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '/' || r == ','
	})
	if len(fields) == 1 {
		if ref := normalizeTxnReference(fields[0]); ref != "" {
			return ref, "", ""
		}
		if invoiceNumberRe.MatchString(fields[0]) {
			return "", strings.ToUpper(fields[0]), ""
		}
		return "", "", ""
	}
	if len(fields) == 2 && invoiceNumberRe.MatchString(fields[0]) {
		return "", strings.ToUpper(fields[0]), fields[1]
	}
	return "", "", ""
}

func (s *Server) publicVerifyLookup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.rateLimitAuth("public-verify:"+s.clientIP(r), 30, time.Minute) {
		failTooMany(w, 60, "too many verification attempts, please wait a minute")
		return
	}
	var body struct {
		Reference string `json:"reference"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := dec.Decode(&body); err != nil {
		writeJSON(w, 200, publicVerifyResult{TestMode: true,
			Message: "That reference could not be verified. Check it and try again."})
		return
	}
	ref, invNumber, invToken := parseVerifyInput(body.Reference)
	notFound := publicVerifyResult{TestMode: true,
		Message: "That reference could not be verified. Check it and try again."}

	if ref != "" {
		var kind, createdAt string
		var gross, fee int64
		err := s.db.QueryRow(`SELECT kind,gross_kobo,fee_kobo,created_at
			FROM ledger_transactions WHERE reference=?`, ref).
			Scan(&kind, &gross, &fee, &createdAt)
		if err != nil {
			writeJSON(w, 200, notFound)
			return
		}
		date := createdAt
		if len(date) >= 10 {
			date = date[:10]
		}
		writeJSON(w, 200, publicVerifyResult{
			Found: true, Kind: "transaction", Reference: ref,
			Type:       strings.ReplaceAll(kind, "_", " "),
			AmountKobo: gross, Amount: formatNaira(gross),
			FeeKobo: fee, Fee: formatNaira(fee),
			Status: "completed", Date: date, TestMode: true,
		})
		return
	}

	if invNumber != "" && invToken == "" {
		// Generic whether or not the invoice exists (numbers are
		// sequential and must not be enumerable).
		writeJSON(w, 200, publicVerifyResult{TestMode: true, NeedsCode: true,
			Message: "For an invoice, also add its verification code — " +
				"scan the QR code on the invoice or paste its full verification link."})
		return
	}
	if invNumber != "" && invToken != "" && len(invToken) <= 128 {
		tokenHash := sha256.Sum256([]byte(invToken))
		rows, err := s.db.Query(`SELECT verify_token,total_kobo,status,created_at
			FROM s2_invoices WHERE number=? LIMIT 5`, invNumber)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var stored, status, createdAt string
				var total int64
				if rows.Scan(&stored, &total, &status, &createdAt) != nil {
					continue
				}
				storedHash := sha256.Sum256([]byte(stored))
				if stored != "" && subtle.ConstantTimeCompare(tokenHash[:], storedHash[:]) == 1 {
					date := createdAt
					if len(date) >= 10 {
						date = date[:10]
					}
					writeJSON(w, 200, publicVerifyResult{
						Found: true, Kind: "invoice", Reference: invNumber,
						Type: "invoice", AmountKobo: total, Amount: formatNaira(total),
						Status: status, Date: date, TestMode: true,
					})
					return
				}
			}
		}
		writeJSON(w, 200, notFound)
		return
	}
	writeJSON(w, 200, notFound)
}

func (s *Server) verifySectionPage(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write([]byte(verifySectionHTML))
}

func (s *Server) verifySectionScript(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	_, _ = w.Write([]byte(verifySectionJS))
}

const verifySectionHTML = `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Verify a transaction · KudiCircle</title>
<meta name="description" content="Check a KudiCircle transaction or invoice is genuine using its KC-TXN reference or verification link.">
<style>
:root{color-scheme:light dark}
*{box-sizing:border-box}
body{font-family:system-ui,-apple-system,sans-serif;margin:0;padding:1.25rem 1rem 3rem;background:#f6f7f9;color:#14181f}
@media(prefers-color-scheme:dark){body{background:#020617;color:#e2e8f0}}
main{max-width:28rem;margin:0 auto}
.brand{display:flex;align-items:center;gap:.5rem;font-weight:800;font-size:1.05rem;margin-bottom:1rem;color:inherit;text-decoration:none}
.dot{display:grid;place-items:center;width:2rem;height:2rem;border-radius:999px;background:linear-gradient(135deg,#fbbf24,#ea580c);color:#fff}
.card{background:#fff;border:1px solid #e2e5ea;border-radius:1.25rem;padding:1.25rem;box-shadow:0 1px 3px rgb(15 23 42/.06)}
@media(prefers-color-scheme:dark){.card{background:#0f172a;border-color:#1e293b}}
h1{font-size:1.35rem;margin:0 0 .4rem}
.sub{color:#5a6270;font-size:.92rem;line-height:1.5;margin:0 0 1rem}
@media(prefers-color-scheme:dark){.sub{color:#94a3b8}}
label{font-weight:700;font-size:.9rem;display:block;margin-bottom:.4rem}
input{width:100%;min-height:3rem;padding:.7rem .9rem;border:1.5px solid #cbd5e1;border-radius:.9rem;font-size:16px;background:transparent;color:inherit;text-transform:uppercase}
input:focus{outline:none;border-color:#d97706;box-shadow:0 0 0 4px rgb(217 119 6/.15)}
button{width:100%;min-height:3rem;margin-top:.75rem;border:0;border-radius:999px;background:#b45309;color:#fff;font-weight:800;font-size:1rem;cursor:pointer}
button:active{transform:scale(.99)}
button:disabled{opacity:.6}
.hint{font-size:.82rem;color:#5a6270;line-height:1.5;margin-top:.9rem}
@media(prefers-color-scheme:dark){.hint{color:#94a3b8}}
#result{margin-top:1rem}
.ok{color:#0a7d33;font-weight:800;font-size:1.05rem;margin:0 0 .75rem}
@media(prefers-color-scheme:dark){.ok{color:#4ade80}}
.bad{color:#b91c1c;font-weight:700;line-height:1.5}
@media(prefers-color-scheme:dark){.bad{color:#f87171}}
dl{display:grid;grid-template-columns:auto 1fr;gap:.55rem 1rem;margin:0}
dt{color:#5a6270;font-size:.9rem}
dd{margin:0;font-weight:700;word-break:break-all;text-align:right}
.note{font-size:.82rem;color:#5a6270;line-height:1.5;margin:.9rem 0 0}
@media(prefers-color-scheme:dark){.note{color:#94a3b8}}
a{color:#b45309;font-weight:700}
</style></head><body><main>
<a class="brand" href="/"><span class="dot" aria-hidden="true">◉</span>KudiCircle</a>
<section class="card" aria-label="Verify a transaction">
<h1>🔎 Verify a transaction</h1>
<p class="sub">Paste a transaction reference to confirm it is genuine. No account needed — and no private details are ever shown.</p>
<form id="f">
<label for="ref">Transaction reference</label>
<input id="ref" name="reference" autocomplete="off" autocapitalize="characters" spellcheck="false"
 placeholder="KC-TXN-…" enterkeyhint="search" aria-describedby="ref-hint" required>
<button id="go" type="submit">Verify</button>
</form>
<p class="hint" id="ref-hint">Works with a <strong>KC-TXN-…</strong> reference from a wallet receipt, or a full verification link.
For an invoice, paste its full verification link (or number + code from its QR code).</p>
<div id="result" role="status" aria-live="polite" aria-atomic="true" aria-busy="false"></div>
</section>
<p class="note" style="text-align:center"><a href="/">← Back to KudiCircle</a> · KudiCircle by MercuReal Tech Solutions</p>
</main>
<script src="/verify/section.js" defer></script></body></html>`

const verifySectionJS = `(function(){
var form=document.getElementById('f'),input=document.getElementById('ref'),
    btn=document.getElementById('go'),out=document.getElementById('result');
function esc(s){return String(s==null?'':s).replace(/[&<>"']/g,function(c){
  return {'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]})}
function row(k,v){return v?'<dt>'+esc(k)+'</dt><dd>'+esc(v)+'</dd>':''}
function announce(html){
  out.setAttribute('aria-busy','false');
  out.innerHTML='';
  setTimeout(function(){out.innerHTML=html;},40);
}
function render(d){
  if(!d||!d.found){
    announce('<div class="card"><p class="bad">✕ '+esc((d&&d.message)||'That reference could not be verified.')+'</p></div>');
    return;
  }
  var title=d.kind==='invoice'?'✓ Genuine KudiCircle invoice':'✓ Genuine KudiCircle transaction';
  announce('<div class="card"><p class="ok">'+title+'</p><dl>'+
    row(d.kind==='invoice'?'Invoice number':'Reference',d.reference)+
    row('Type',d.type)+row('Amount',d.amount)+
    (d.kind==='transaction'?row('Fee',d.fee):'')+
    row('Status',d.status)+row('Date',d.date)+'</dl>'+
    '<p class="note">KudiCircle wallet money is currently in <strong>test mode</strong> — '+
    'this confirms the record exists with the details above; it is not proof of a real-money payment.</p></div>');
}
function lookup(ref){
  btn.disabled=true;btn.textContent='Verifying…';
  out.setAttribute('aria-busy','true');
  out.innerHTML='<div class="card"><p class="note" style="margin:0">Verifying…</p></div>';
  fetch('/api/public/verify-transaction',{method:'POST',
    headers:{'Content-Type':'application/json'},
    body:JSON.stringify({reference:ref})})
  .then(function(r){
    return r.json().catch(function(){return null}).then(function(d){
      if(!r.ok&&(!d||!d.message)) throw new Error('http '+r.status);
      return d;
    });
  })
  .then(function(d){render(d);out.scrollIntoView({block:'nearest'});})
  .catch(function(){render({found:false,message:'Network error — please try again.'})})
  .finally(function(){btn.disabled=false;btn.textContent='Verify'});
}
form.addEventListener('submit',function(e){
  e.preventDefault();
  var v=input.value.trim(); if(v) lookup(v);
});
var params=new URLSearchParams(location.search);
var q=params.get('ref')||params.get('reference');
if(q){input.value=q;lookup(q);}
input.focus();
})();
`
