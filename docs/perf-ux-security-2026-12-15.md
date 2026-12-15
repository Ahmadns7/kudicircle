# Perf / UX / Security — 2026-12-15 (backend: items 1, 3, 9, 10, 14)

Backend half only (`internal/app/perf.go`, `internal/app/abuse.go`, plus
targeted patches). Money remains test-mode; migrations are additive only
(new tables/indexes, seeded spam domains).

## 1. Responsive image sizes (server side) — frontend convention

Append **`?w=<pixels>`** to any `/uploads/<name>` URL:

```
/uploads/abc123.jpg?w=320
```

- `w` snaps **up** to a fixed bucket: **96, 192, 320, 640, 960, 1280**.
  Use bucket values directly in `srcset`, e.g.
  `srcset="/uploads/x.jpg?w=320 320w, /uploads/x.jpg?w=640 640w"`.
- Variants are generated **on first request** (not on upload, so
  never-viewed uploads cost nothing and old uploads get variants too),
  cached on disk under `<DATA_DIR>/thumbs/`, and served as resized
  JPEG (q80) / PNG. **No WebP**: the Go stdlib has no WebP codec and no
  new dependency was added; WebP/GIF/video originals are served
  unchanged when `?w=` is present.
- If the source is already narrower than the bucket, the original is
  served (no upscale/re-encode). `?w=` above 1280, missing, or invalid
  also serves the original — so `?w=` is always safe to append.
- Originals and variants: `Cache-Control: public, max-age=31536000,
  immutable` + `ETag` (conditional requests get `304`), `nosniff`,
  CSP `default-src 'none'; sandbox`. Upload names are random and
  content never changes under a name, so immutable is correct.
- Suggested frontend use: avatars `?w=96`/`192`, feed images `?w=640`,
  detail/cover `?w=1280`, with `loading="lazy"` below the fold.

## 3. DB indexes, N+1, response caching

- New indexes for hot shapes not already covered (feed scan, reaction
  grouping, login-alert history, landing counts, covering review
  averages, session expiry, …) in `migratePerf`.
- N+1 removed: post enrichment (reactions/polls/shared originals) is
  now a fixed handful of `IN` queries per page instead of 4–6 per post;
  service images, freelancer portfolios, and Find People
  friend/follow enrichment are batched the same way.
- **Landing** (`GET /api/public/landing`): 60s server-side cache,
  `Cache-Control: public, max-age=60, stale-while-revalidate=300`,
  `ETag`/`304`.
- **Feed** (`GET /api/posts`): 5s **per-user** server-side cache
  (key = user + `since` cursor, `X-Cache: HIT|MISS` header). The HTTP
  response stays `private, no-store` — no browser/shared cache ever
  holds a personalized feed, and one user's entry is never served to
  another.
- **Invalidation:** any successful mutating `/api` request bumps a
  cache generation in `apiGuard`, invalidating both caches, so a write
  is never hidden by a stale read. Out-of-band DB changes are also
  caught: the landing cache validates a cheap visibility fingerprint
  (public counts + test/banned sums) on every hit, and a cached feed
  is only served if every post in it still exists and is not
  moderation-hidden. TTLs are the backstop for content edits and
  time-based changes.

## 9. Headers / CSP / HSTS / cookies (audit + tighten)

Already in place and kept: strict CSP (no `unsafe-inline` scripts),
`X-Frame-Options: DENY`, `nosniff`, COOP/CORP `same-origin`,
`Referrer-Policy: same-origin`, API `private, no-store`, HSTS
(`max-age=31536000`, HTTPS only, deliberately no
`includeSubDomains`/preload while the hostname is a shared DuckDNS
subdomain), session cookie `HttpOnly; SameSite=Lax; Path=/` (+`Secure`
on HTTPS, hashed at rest).

Tightened now:

- CSP gains `font-src 'self' data:`, `media-src 'self' blob:`,
  `worker-src 'self' blob:`, `manifest-src 'self'`, `frame-src 'none'`
  (verified: frontend has no iframes or external fonts).
- `Permissions-Policy` additionally disables usb, bluetooth, serial,
  hid, midi, display-capture, browsing-topics, interest-cohort.
- `X-Permitted-Cross-Domain-Policies: none` on every response.
- Uploads moved from 7-day cache to immutable (see item 1).

Deliberately **not** changed: `SameSite=Lax` (Strict would drop the
cookie on cross-site top-level navigation to share pages; CSRF is
already covered by the Origin/Sec-Fetch check in `apiGuard`), no
`__Host-` cookie prefix (requires always-Secure, breaks plain-HTTP
local/dev), no COEP (would break external embeds for no current gain),
no `upgrade-insecure-requests` (breaks plain-HTTP serving).

## 10. Rate limits, abuse signals, login anomalies

Existing per-IP mutation ceiling (600/min), auth limiters, login
lockout/CAPTCHA, and money limiter kept. Added:

- `GET /api/*` ceiling: 3000/min per IP (scraping-loop backstop).
- Per-user content limits (admins exempt): posts 30/10min, comments
  60/10min, messages 120/10min, jobs 20/hour, shouts/wall/stories
  30/10min. `429` + `Retry-After`.
- Duplicate-content burst: same normalized text >8× in 10min → `429`.
- Every block records an **abuse signal**: an `abuse_events` row plus
  an open `abuse_flags` row (existing admin queue). New admin summary:
  **`GET /api/admin/abuse-signals`** (open flags by reason, events in
  24h, recent events, login-failure totals + top source IPs **masked**,
  blocklist sizes).
- **Login anomalies** (on top of the existing new-device/IP alert):
  success after ≥5 failures in an hour, sign-ins from ≥3 IPs in an
  hour or ≥5 IPs in 24h → security event + admin flag + in-app user
  notification.

## 14. Image hash blocklist + spam link filter

- **`image_hash_blocklist`** (admin-managed): SHA-256 and/or perceptual
  dHash (64-bit, Hamming distance ≤6, survives resize/re-encode).
  Checked on public uploads (original + processed bytes + dHash),
  private delivery images, and video posters (poster silently
  dropped). WebP is SHA-256 only (no stdlib decoder). Rejection is a
  generic `400 "that image can't be uploaded"` + abuse signal.
  - `GET /api/admin/image-blocklist`
  - `POST /api/admin/image-blocklist` — `{imageUrl:"/uploads/<name>",
    reason}` (hashes computed server-side) or `{sha256?, phash?,
    reason}`
  - `DELETE /api/admin/image-blocklist/{id}` (soft-remove, audited)
- **Spam link filter** on posts, comments, messages, jobs (plus wall,
  shouts, stories, shares, post/job edits; admins bypass):
  - Blocked domains always rejected, subdomains included.
    `spam_domains` is admin-managed and seeded with URL shorteners
    (bit.ly, tinyurl.com, cutt.ly, …); deactivating a seed is
    permanent (migration never resurrects it).
    `GET/POST /api/admin/spam-domains`,
    `DELETE /api/admin/spam-domains/{domain}`.
  - Link flood: >5 links blocked for everyone, >2 for accounts
    <24h old, >3 in a message. Same host >10×/hour blocked.
  - Obfuscation normalized before matching: `hxxp://`, `[.]`/`(.)`/
    `[dot]`, `example dot com`, zero-width characters. Own-domain
    links and code mentions (`node.js`) are not treated as spam.
  - Blocks record abuse signals; established accounts sharing a
    portfolio link or two pass normally.

## Partials / follow-ups

- No WebP variants (stdlib limitation) — revisit if a WebP encoder
  dependency is ever approved.
- GIF/WebP uploads get no thumbnails (served as-is).
- Rate-limit/abuse counters are in-memory (single-instance deployment,
  same as existing limiters); signals themselves are persisted.
- Frontend still needs to adopt `?w=`/`srcset` (convention above) and
  may surface the new admin endpoints in the admin UI.
