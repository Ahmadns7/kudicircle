import posthog from 'posthog-js'

// PostHog product analytics (project 834426, US cloud).
// Privacy: autocapture + pageviews only; session recording and
// surveys off; identify uses numeric user id + username only —
// never email, phone, or message content. No-op without env key.
const key = import.meta.env.VITE_POSTHOG_KEY as string | undefined
const hostEnv = (import.meta.env.VITE_POSTHOG_HOST as string | undefined) || '/ingest'
// Same-origin reverse proxy (Caddy /ingest -> PostHog US) so tracking
// blockers that block posthog.com domains don't drop events.
const host = hostEnv.startsWith('/') && typeof window!== 'undefined'? window.location.origin + hostEnv: hostEnv

let started = false

export function initAnalytics(): void {
 if (started ||!key || typeof window === 'undefined') return
 started = true
 posthog.init(key, {
 api_host: host,
 ui_host: 'https://us.posthog.com',
 defaults: '2025-05-24',
 autocapture: true,
 capture_pageview: true,
 capture_pageleave: true,
 disable_session_recording: true,
 disable_surveys: true,
 person_profiles: 'identified_only',
 respect_dnt: true,
 })
}

export function identifyAnalyticsUser(user: { id: number; username: string }): void {
 if (!started) return
 posthog.identify(String(user.id), { username: user.username })
}

export function resetAnalyticsUser(): void {
 if (!started) return
 posthog.reset()
}
