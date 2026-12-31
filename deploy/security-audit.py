#!/usr/bin/env python3
"""KudiCircle security audit agent — READ-ONLY, flag-only.

Checks live headers/TLS, unauthenticated auth boundaries, and (when run in a
repo checkout) money guards, rate limits, dependency manifests and secret
patterns in source. Never exploits, bans, freezes, or moves money. Secret
values are never printed — only file, line and pattern type.

Usage: python3 deploy/security-audit.py [--base https://kudicircle.qd.je]
       [--repo .] [--out report.md] [--json]
Exit code: 0 = no high findings, 2 = high finding present (for cron alerting).
"""
import argparse, json, os, re, socket, ssl, sys, urllib.request, urllib.error
from datetime import datetime, timezone

FINDINGS = []
def add(sev, area, title, detail=""):
    FINDINGS.append({"severity": sev, "area": area, "title": title, "detail": detail})

def fetch(base, path, method="GET"):
    req = urllib.request.Request(base + path, method=method,
        headers={"User-Agent": "kudicircle-security-audit/1.0 (read-only)"})
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return r.status, dict(r.headers), r.read(65536)
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers or {}), e.read(65536) if e.fp else b""
    except Exception as e:
        return None, {}, str(e).encode()

def check_live(base):
    status, h, _ = fetch(base, "/")
    if status is None:
        add("high", "live", "Site unreachable", base); return
    hl = {k.lower(): v for k, v in h.items()}
    want = {
        "strict-transport-security": ("medium", "HSTS missing"),
        "content-security-policy": ("medium", "CSP missing"),
        "x-content-type-options": ("low", "X-Content-Type-Options missing"),
        "x-frame-options": ("low", "X-Frame-Options missing (or CSP frame-ancestors)"),
        "referrer-policy": ("low", "Referrer-Policy missing"),
        "permissions-policy": ("low", "Permissions-Policy missing"),
    }
    for name, (sev, title) in want.items():
        if name not in hl:
            if name == "x-frame-options" and "frame-ancestors" in hl.get("content-security-policy", ""):
                continue
            add(sev, "headers", title)
    for directive in hl.get("content-security-policy", "").split(";"):
        d = directive.strip()
        if d.startswith("script-src") and "unsafe-inline" in d:
            add("low", "headers", "CSP allows unsafe-inline scripts")
    server = hl.get("server", "")
    if re.search(r"/\d", server):
        add("low", "headers", "Server header leaks version", server)
    # TLS expiry (skipped behind an egress proxy: direct socket would not
    # reach the real server; HTTPS fetch above already proves TLS works)
    host = re.sub(r"^https?://", "", base).split("/")[0].split(":")[0]
    if os.environ.get("https_proxy") or os.environ.get("HTTPS_PROXY"):
        add("info", "tls", "Direct TLS cert check skipped behind egress proxy; verify on VM")
    else:
        try:
            ctx = ssl.create_default_context()
            with socket.create_connection((host, 443), timeout=10) as sock:
                with ctx.wrap_socket(sock, server_hostname=host) as ss:
                    cert = ss.getpeercert()
                    exp = datetime.strptime(cert["notAfter"], "%b %d %H:%M:%S %Y %Z").replace(tzinfo=timezone.utc)
                    days = (exp - datetime.now(timezone.utc)).days
                    if days < 21:
                        add("high" if days < 7 else "medium", "tls", f"TLS cert expires in {days} days", str(exp.date()))
                    else:
                        add("info", "tls", f"TLS cert valid {days} more days", str(exp.date()))
                    if ss.version() in ("TLSv1", "TLSv1.1"):
                        add("medium", "tls", f"Weak TLS version negotiated: {ss.version()}")
        except Exception as e:
            add("medium", "tls", "TLS check failed", str(e)[:200])
    # http -> https redirect
    if base.startswith("https://"):
        class NoRedirect(urllib.request.HTTPRedirectHandler):
            def redirect_request(self, *a, **k): return None
        try:
            with urllib.request.build_opener(NoRedirect()).open(
                    urllib.request.Request("http://" + host + "/", method="GET"), timeout=15) as r:
                s, hh = r.status, dict(r.headers)
        except urllib.error.HTTPError as e:
            s, hh = e.code, dict(e.headers or {})
        except Exception:
            s, hh = None, {}
        loc = {k.lower(): v for k, v in hh.items()}.get("location", "")
        if s not in (301, 302, 307, 308) or not loc.startswith("https://"):
            add("medium", "tls", "HTTP does not redirect to HTTPS", f"status={s} location={loc}")
    # Auth boundaries: private endpoints must reject anonymous callers.
    for path in ["/api/me", "/api/me/verification", "/api/wallet", "/api/admin/ops",
                 "/api/cashouts", "/api/notifications"]:
        s, _, body = fetch(base, path)
        if s == 200 and path == "/api/me" and b'"user":null' in body.replace(b" ", b""):
            add("info", "auth", "Anonymous /api/me returns guest null only")
        elif s == 200:
            add("high", "auth", f"Anonymous 200 on private endpoint {path}")
        elif s in (401, 403, 404):
            add("info", "auth", f"Anonymous correctly rejected {path}", str(s))
        else:
            add("low", "auth", f"Unexpected anonymous status {path}", str(s))
    # Sensitive paths must not be public.
    for path in ["/.env", "/.git/config", "/data/circle.db", "/paystack.env", "/turn.env"]:
        s, _, body = fetch(base, path)
        if s == 200 and len(body) > 20:
            add("high", "exposure", f"Sensitive path publicly readable: {path}", f"{len(body)} bytes (content not recorded)")
    # Cookie flags (if any set for anonymous).
    cookie = hl.get("set-cookie", "")
    if cookie:
        for flag in ("HttpOnly", "Secure", "SameSite"):
            if flag.lower() not in cookie.lower():
                add("medium", "cookies", f"Set-Cookie missing {flag}")

SECRET_PATTERNS = [
    ("paystack live key", re.compile(r"sk_live_[A-Za-z0-9]{16,}")),
    ("paystack test key", re.compile(r"sk_test_[A-Za-z0-9]{16,}")),
    ("generic bearer secret", re.compile(r"Bearer\s+[A-Za-z0-9_\-]{32,}")),
    ("private key block", re.compile(r"-----BEGIN (RSA |EC |OPENSSH )?PRIVATE KEY-----")),
    ("aws access key", re.compile(r"AKIA[0-9A-Z]{16}")),
    ("hardcoded password assign", re.compile(r"(?i)(password|passwd)\s*[:=]\s*\"[^\"]{8,}\"")),
]
SKIP_DIRS = {".git", "node_modules", "dist", "vendor", "__pycache__"}
SKIP_EXT = {".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico", ".db", ".zip", ".gz", ".woff", ".woff2", ".pdf"}
ALLOW_FILES = {"security-audit.py"}  # this file contains the patterns themselves

def read(repo, rel):
    try:
        with open(os.path.join(repo, rel), errors="ignore") as f: return f.read()
    except OSError:
        return ""

def check_repo(repo):
    src = ""
    for root, dirs, files in os.walk(os.path.join(repo, "internal")):
        dirs[:] = [d for d in dirs if d not in SKIP_DIRS]
        for fn in files:
            if fn.endswith(".go") and not fn.endswith("_test.go"):
                src += read(repo, os.path.relpath(os.path.join(root, fn), repo)) + "\n"
    guards = [
        ("money", "cash-out admin approval", r"cashout.*(admin|approv)|(admin|approv).*cashout"),
        ("money", "Paystack webhook signature check", r"x-paystack-signature|VerifyWebhook|webhook.*signature"),
        ("money", "money-route origin/CSRF guard", r"moneyGuard"),
        ("money", "idempotency on money routes", r"idempoten"),
        ("rate-limit", "auth rate limiter", r"rateLimitAuth"),
        ("rate-limit", "general mutation rate limit", r"TestGeneralMutationRateLimit|general.*rate limit"),
        ("rate-limit", "login lockout", r"lockout"),
        ("auth", "password hashing (bcrypt/argon)", r"bcrypt|argon2"),
        ("auth", "session cookie HttpOnly", r"HttpOnly:\s*true"),
    ]
    for area, title, pat in guards:
        if re.search(pat, src, re.I):
            add("info", area, f"Present: {title}")
        else:
            add("medium", area, f"Not found in source: {title} (verify manually)")
    # Dependency manifests present + pinned.
    for rel in ("go.mod", "go.sum", "web/package.json", "web/package-lock.json"):
        if os.path.exists(os.path.join(repo, rel)):
            add("info", "deps", f"Manifest present: {rel}")
        else:
            add("low", "deps", f"Manifest missing: {rel}")
    pkg = read(repo, "web/package.json")
    if '"^' in pkg or '"~' in pkg:
        add("info", "deps", "npm ranges (^/~) present — lockfile is the pin; run npm audit in CI")
    # Secret scan (values never recorded).
    hits = 0
    for root, dirs, files in os.walk(repo):
        dirs[:] = [d for d in dirs if d not in SKIP_DIRS]
        for fn in files:
            if fn in ALLOW_FILES or os.path.splitext(fn)[1].lower() in SKIP_EXT: continue
            p = os.path.join(root, fn)
            if os.path.getsize(p) > 2_000_000: continue
            try:
                with open(p, errors="ignore") as f: lines = f.readlines()
            except OSError:
                continue
            for i, line in enumerate(lines, 1):
                if "example" in line.lower() or "placeholder" in line.lower() or "your_" in line.lower():
                    continue
                for name, pat in SECRET_PATTERNS:
                    if pat.search(line):
                        hits += 1
                        sev = "low" if fn.endswith("_test.go") else "high"
                        add(sev, "secrets", f"Possible {name} in source"
                            + (" (test fixture — confirm not reused on a real account)" if sev == "low" else ""),
                            f"{os.path.relpath(p, repo)}:{i} (value not recorded)")
    if hits == 0:
        add("info", "secrets", "No secret patterns found in source tree")

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", default="https://kudicircle.qd.je")
    ap.add_argument("--repo", default=".")
    ap.add_argument("--out", default="")
    ap.add_argument("--json", action="store_true")
    ap.add_argument("--skip-live", action="store_true")
    ap.add_argument("--skip-repo", action="store_true")
    a = ap.parse_args()
    if not a.skip_live: check_live(a.base)
    if not a.skip_repo: check_repo(a.repo)
    order = {"high": 0, "medium": 1, "low": 2, "info": 3}
    FINDINGS.sort(key=lambda f: order[f["severity"]])
    counts = {s: sum(1 for f in FINDINGS if f["severity"] == s) for s in order}
    now = datetime.now(timezone.utc).strftime("%Y-%m-%d %H:%M UTC")
    lines = [f"# KudiCircle security audit — {now}", "",
             f"Target: {a.base} · read-only, flag-only · "
             f"high {counts['high']} · medium {counts['medium']} · low {counts['low']} · info {counts['info']}", ""]
    for f in FINDINGS:
        lines.append(f"- **[{f['severity'].upper()}]** ({f['area']}) {f['title']}"
                      + (f" — {f['detail']}" if f["detail"] else ""))
    lines += ["", "No exploit, ban, freeze, or money action was taken. "
              "Fixes go through PR + MercuReal approval."]
    report = "\n".join(lines) + "\n"
    if a.out:
        with open(a.out, "w") as f: f.write(report)
    print(json.dumps({"counts": counts, "findings": FINDINGS}, indent=2) if a.json else report)
    sys.exit(2 if counts["high"] else 0)

if __name__ == "__main__":
    main()
