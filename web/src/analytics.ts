import posthog from 'posthog-js'

// PostHog product analytics (project 834426, US cloud).
// Privacy: autocapture + pageviews + explicit funnel events only; session recording and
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

const BLOCKED_PROP = /email|phone|message|password|token|name|amount(?!_bucket)|balance/i
export function track(event: string, props: Record<string, string | number | boolean | undefined> = {}): void {
  if (!started) return
  const clean: Record<string, string | number | boolean> = {}
  for (const [k, v] of Object.entries(props)) {
    if (v === undefined || BLOCKED_PROP.test(k)) continue
    clean[k] = typeof v === 'string' ? v.slice(0, 80) : v
  }
  try { posthog.capture(event, clean) } catch { /* analytics never breaks UX */ }
}
export function funnelProps(lang?: string): Record<string, string | boolean> {
  const q = new URLSearchParams(window.location.search)
  return {
    lang: lang ?? document.documentElement.lang ?? 'en',
    utm_source: q.get('utm_source') ?? undefined as unknown as string,
    utm_medium: q.get('utm_medium') ?? undefined as unknown as string,
    utm_campaign: q.get('utm_campaign') ?? undefined as unknown as string,
    ref_present: q.has('ref'),
    device: window.innerWidth < 768 ? 'mobile' : 'desktop',
  }
}
export function budgetBucket(nairaValue: number): string {
  if (!Number.isFinite(nairaValue) || nairaValue < 1000) return '<₦1k'
  if (nairaValue < 10000) return '₦1-10k'
  if (nairaValue < 50000) return '₦10-50k'
  return '₦50k+'
}
