# Autopilot batch — 16 Dec 2026 (14 items)

1. **Public freelancer/service SEO pages** — `/freelancers`, `/services`
   index pages in the SPA; server-rendered `/freelancers/{username}` and
   `/services/{id}` with meta/OG/JSON-LD; dynamic `/sitemap.xml`;
   `GET /api/public/freelancers|services|testimonials|sitemap-data`.
   Test/demo/banned/deactivated/private accounts excluded everywhere.
2. **Invite via WhatsApp/contacts** — More → Grow & trust: WhatsApp,
   Telegram, X, copy link, Web Share, Contact Picker (contacts never
   leave the device; invites open per-contact wa.me/sms links).
3. **Weekly jobs digest email (opt-in)** — toggle in Grow & trust;
   hourly scheduler with 6-day per-user guard; verified emails only;
   skill-matched jobs first; admin manual run endpoint.
4. **Testimonials wall (real only)** — completed-contract reviews,
   stars ≥ 4 with text, both parties public; landing + Grow & trust.
   Empty state is honest when none exist yet.
5. **Payment provider plan** — `docs/payment-provider-plan.md` (plan
   only; no keys, no real money; Paystack-first recommendation).
6. **Dispute evidence + timeline** — parties/admin upload note/link/
   file evidence (private storage, magic-byte checked, 10MB) on
   disputed contracts; merged chronological timeline; downloads are
   authenticated attachments.
7. **Business verification doc review** — submit CAC/business document
   (private), admin approve/reject with note + notification; approval
   sets `business_verified`.
8. **Voice/video calls** — WebRTC audio/video in chat (📞/🎥 in thread
   header, incoming-call UI anywhere in app), poll-based signaling,
   friends-only + block checks. Public STUN by default; set
   `TURN_URL`/`TURN_USERNAME`/`TURN_CREDENTIAL` env for strict NATs.
9. **Job matching alerts by skills** — matches list + opt-in alerts
   (manual scan + hourly scheduler), deduped forever per job.
10. **Portfolio galleries** — profile Work tab gallery with lightbox;
    owner can add/edit items (existing freelancer portfolio API).
11. **Hausa voice Ask Kudi** — 🎤 voice input (ha-NG/en-NG speech
    recognition where the browser supports it) and 🔊 Listen /
    ⏹ stop on every Kudi answer (speech synthesis, Hausa voice when
    available on device).
12. **GeoIP analytics** — local DB-IP City Lite database on the VM
    (`GEOIP_CSV_PATH`, Africa+Gulf filter ~1.4MB gz); IPs never leave
    the server or get stored. Refresh: `deploy/geoip-update.sh`.
    Attribution: IP geolocation by DB-IP (CC BY 4.0).
13. **Self-hosted error reporting** — client errors POST to
    `/api/client-errors` (deduped by fingerprint, query strings
    stripped, rate-limited); admin list/resolve in Grow & trust.
14. **Off-VM backups** — already live before this batch and verified:
    age-encrypted artifacts copied by rclone to S3
    (`OFFVM_TARGET` in `~/mercureal-chat/backup.env`); private identity
    held by Lee in his password manager. See `deploy/BACKUP.md`.

Money remains test mode throughout. Maintenance/test mode untouched.
