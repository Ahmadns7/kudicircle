#!/usr/bin/env python3
"""Verify Metered TURN wiring without printing any secret.

Reads ~/mercureal-chat/turn.env (or $TURN_ENV_FILE), checks its
permissions, calls Metered's Get Credential API with the key, and
reports only counts/schemes of the returned ICE servers.
Exit 0 = TURN ready, 1 = not configured / fetch failed.
"""
import json
import os
import stat
import sys
import urllib.parse
import urllib.request

path = os.environ.get(
    "TURN_ENV_FILE", os.path.expanduser("~/mercureal-chat/turn.env")
)

if not os.path.exists(path):
    print(f"NOT CONFIGURED: {path} does not exist yet (see docs/metered-turn-setup.md)")
    sys.exit(1)

mode = stat.S_IMODE(os.stat(path).st_mode)
print(f"turn.env mode: {oct(mode)}" + ("" if mode == 0o600 else "  <-- should be 0o600, run: chmod 600 " + path))

env = {}
with open(path) as f:
    for line in f:
        line = line.strip()
        if line and not line.startswith("#") and "=" in line:
            k, v = line.split("=", 1)
            env[k.strip()] = v.strip().strip('"').strip("'")

app = env.get("METERED_TURN_APP", "")
key = env.get("METERED_TURN_API_KEY", "")
if not app or not key:
    print("NOT CONFIGURED: METERED_TURN_APP / METERED_TURN_API_KEY missing in turn.env")
    sys.exit(1)
print(f"Metered app: {app}.metered.live (apiKey present, {len(key)} chars, not shown)")

qs = {"apiKey": key}
if env.get("METERED_TURN_REGION"):
    qs["region"] = env["METERED_TURN_REGION"]
url = f"https://{app.lower()}.metered.live/api/v1/turn/credentials?" + urllib.parse.urlencode(qs)

try:
    req = urllib.request.Request(url, headers={"Accept": "application/json"})
    with urllib.request.urlopen(req, timeout=10) as resp:
        data = json.load(resp)
except Exception as e:  # never print the URL: it contains the apiKey
    print(f"FETCH FAILED: {type(e).__name__} (check app name/key, wait 2 min after creating credential)")
    sys.exit(1)

counts = {}
turn_with_creds = 0
for entry in data if isinstance(data, list) else []:
    urls = entry.get("urls", [])
    if isinstance(urls, str):
        urls = [urls]
    for u in urls:
        scheme = u.split(":", 1)[0].lower()
        counts[scheme] = counts.get(scheme, 0) + 1
        if scheme in ("turn", "turns") and entry.get("username") and entry.get("credential"):
            turn_with_creds += 1

print(f"ICE servers returned: {len(data) if isinstance(data, list) else 0} entries, URL schemes: {counts}")
if turn_with_creds:
    print("TURN READY: relay URLs with credentials present. Restart mercureal-chat if you just added turn.env.")
    sys.exit(0)
print("NOT READY: no TURN URLs with credentials in the response.")
sys.exit(1)
