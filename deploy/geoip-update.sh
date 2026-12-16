#!/usr/bin/env bash
# Refresh the local GeoIP database (DB-IP City Lite, free, CC BY 4.0).
# Filters to Africa + Gulf countries so the file stays ~1.4MB gz on the
# small VM. Run monthly (cron/systemd timer) or by hand:
#   bash deploy/geoip-update.sh
# Output: ${GEOIP_OUT:-$HOME/mercureal-chat/geoip.csv.gz}
# The server reads it via GEOIP_CSV_PATH (see internal/app/geoip_local.go).
set -euo pipefail
OUT="${GEOIP_OUT:-$HOME/mercureal-chat/geoip.csv.gz}"
MONTH="$(date -u +%Y-%m)"
URL="https://download.db-ip.com/free/dbip-city-lite-${MONTH}.csv.gz"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
curl -fsSL -o "$TMP/city.csv.gz" "$URL" || {
  # Early in a month the new file may not exist yet; fall back a month.
  MONTH="$(date -u -d 'last month' +%Y-%m)"
  curl -fsSL -o "$TMP/city.csv.gz" "https://download.db-ip.com/free/dbip-city-lite-${MONTH}.csv.gz"
}
python3 - "$TMP/city.csv.gz" "$TMP/geoip.csv.gz" <<'EOF'
import gzip, csv, sys
keep = {'NG','GH','KE','ZA','EG','CM','CI','SN','ML','NE','TD','ET','TZ',
        'UG','RW','AO','ZM','ZW','MZ','MA','DZ','TN','AE','SA','QA'}
n = 0
with gzip.open(sys.argv[1], 'rt', newline='') as f, \
     gzip.open(sys.argv[2], 'wt', newline='') as out:
    w = csv.writer(out)
    for row in csv.reader(f):
        if len(row) >= 6 and row[3] in keep and ':' not in row[0]:
            w.writerow(row[:6]); n += 1
print(f"geoip: {n} ranges")
assert n > 10000, "suspiciously few ranges; refusing to install"
EOF
mkdir -p "$(dirname "$OUT")"
mv "$TMP/geoip.csv.gz" "$OUT"
chmod 644 "$OUT"
echo "geoip: installed $OUT ($(du -h "$OUT" | cut -f1)); restart mercureal-chat to load it"
