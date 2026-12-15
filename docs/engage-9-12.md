# Items 9–12: notification prefs/login alerts, email digests, Hausa, saved searches

## 9. Push prefs + login alerts
- Per-category in-app/push toggles + quiet hours already existed
  (Settings → Notifications). Now enforced end to end: in-app in
  `notify()`/`notifyTx()`, push at delivery in `deliverPush()`
  (preference changes also silence already-queued pushes; quiet-hours
  pushes are dropped, not deferred — the in-app row remains).
  Security-category notifications always go through.
- Login alerts actually send now: on sign-in, if enabled, an in-app +
  push notification and (verified email only, max 5/day) an email.
  "Only for a new device or location" compares user-agent/IP against
  prior `login` security events; the first-ever login never alerts.

## 10. Email digests (opt-in, default off)
- Settings → Notifications → Email digest: Off / Daily / Weekly,
  plus "Send me one now". Empty digests are never sent; digests only
  go to verified email addresses. Content: notifications since the
  last digest (grouped by category) + new jobs matching saved
  searches (or newest open jobs if none saved).
- Every digest carries a signed unsubscribe link
  (`/api/email-digest/unsubscribe?token=v1.<uid>.<hmac>`, also
  `List-Unsubscribe` / one-click POST headers). The HMAC key is
  generated once into `app_settings.digest_unsubscribe_secret`;
  deleting that row rotates it and invalidates old links.
- Scheduling: an in-process goroutine checks hourly (first run
  10 min after boot; disable with `DIGEST_SCHEDULER=off`), OR an
  external cron:
  `curl -X POST -H "X-Cron-Secret: $DIGEST_CRON_SECRET" https://<host>/api/cron/email-digests`
  (endpoint is 404 unless `DIGEST_CRON_SECRET` is set). Admins can
  trigger a run with `POST /api/admin/email-digests/run`
  (`{"force":true}` ignores due-ness, never emptiness).
- Requires `SMTP_HOST/SMTP_USER/SMTP_PASS` (see mail.go) and
  `PUBLIC_BASE_URL` for absolute links in email. Without SMTP,
  nothing is marked sent, so digests go out once SMTP is configured.

## 11. Hausa language toggle
- EN | Hausa toggle in the header, on the auth screen, and in
  Settings → Notifications. Covers nav, auth, onboarding checklist,
  freelance/jobs and wallet headings/buttons, saved searches and the
  settings extras; anything untranslated falls back to English.
- Persists in `localStorage` (`kc-language`) and in the account
  (`users.language`, `GET/PUT /api/me/language`); the account
  preference wins on sign-in.

## 12. Saved searches / job alerts
- Jobs page: "Save this search & alert me" (keyword from the search
  box, optional skills + budget range), plus a management panel with
  pause/resume, delete, match count/last-match, and live match
  preview (`GET /api/saved-searches/{id}/matches`,
  `PATCH /api/saved-searches/{id}`).
- Saving an identical search returns the existing row. Matching jobs
  notify any saver (no freelancer profile required); keyword, skills
  and budget all apply. Alerts respect the Marketplace notification
  preferences and quiet hours.
