import { createPortal } from 'react-dom'
import { Component, useCallback, useEffect, useId, useRef, useState, type ErrorInfo, type ReactNode, type TouchEvent as ReactTouchEvent } from 'react'

// Shared UI primitives: api client, toasts, skeletons, empty states,
// shared button/card/input classes and an error boundary.
// toast() is callable from any module (including lazy chunks) without a
// hook/context; <ToastProvider> (mounted once in App) renders the queue.

// --- Shared class strings (previously duplicated in every view) ---

// Design cleanup: one radius (cards 24px, controls pill, inputs 16px),
// hairline borders, a barely-there shadow, and calmer neutral fills.
// Brand amber/orange stays the single accent (primary buttons, focus).
export const card = 'rounded-3xl border border-slate-200/80 bg-white p-4 shadow-[0_1px_2px_rgb(15_23_42/0.04)] sm:p-5 dark:border-slate-800 dark:bg-slate-900 dark:shadow-none'
export const input = 'min-h-11 w-full rounded-2xl border border-slate-300/80 bg-white px-4 py-2.5 text-base text-slate-900 outline-none transition placeholder:text-slate-500 focus:border-amber-500 focus:ring-4 focus:ring-amber-500/10 sm:text-sm dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100 dark:placeholder:text-slate-500'

/** Base for pill buttons: touch feedback (no tap flash, no double-tap
 *  zoom delay, slight press shrink). Compose colour/padding on top. */
export const btnBase =
  'inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full text-sm transition [-webkit-tap-highlight-color:transparent] [touch-action:manipulation] active:scale-[0.98] disabled:opacity-40'
export const btn = `${btnBase} bg-amber-700 px-5 py-2 font-bold text-white shadow-[0_1px_2px_rgb(180_83_9/0.3)] enabled:hover:bg-amber-800 active:bg-amber-900 dark:enabled:hover:bg-amber-600 dark:active:bg-amber-800`
export const btnGhost = `${btnBase} bg-slate-100/80 px-4 py-2 font-semibold text-slate-700 enabled:hover:bg-slate-200/80 active:bg-slate-200 dark:bg-slate-800 dark:text-slate-200 dark:enabled:hover:bg-slate-700 dark:active:bg-slate-600`
export const btnDanger = `${btnBase} bg-red-600 font-bold px-5 py-2 text-white enabled:hover:bg-red-700 active:bg-red-800`
export const chip =
  'inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full bg-slate-100/80 px-4 py-1.5 text-sm font-semibold text-slate-700 transition [-webkit-tap-highlight-color:transparent] [touch-action:manipulation] enabled:hover:bg-slate-200/80 active:scale-[0.98] active:bg-slate-200 disabled:opacity-40 dark:bg-slate-800 dark:text-slate-200 dark:enabled:hover:bg-slate-700 dark:active:bg-slate-600'
export const smallBtn =
  'inline-flex min-h-9 touch-manipulation items-center justify-center rounded-full bg-slate-100/80 px-3 py-1 text-xs font-semibold text-slate-700 transition [-webkit-tap-highlight-color:transparent] [touch-action:manipulation] enabled:hover:bg-slate-200/80 active:scale-[0.98] active:bg-slate-200 disabled:opacity-40 dark:bg-slate-800 dark:text-slate-200 dark:enabled:hover:bg-slate-700 dark:active:bg-slate-600'

// --- Password field (mobile-first, shared by onboarding + Settings) ---
// Full-width stacked input, 16px text (no iOS zoom), 48px tall, with a
// 44px show/hide toggle inside the field and an optional strength meter.

export function passwordStrength(pw: string): {
  score: number; label: string
  checks: { label: string; ok: boolean }[]
} {
  const checks = [
    { label: '8+ characters', ok: pw.length >= 8 },
    { label: 'A letter and a number', ok: /[A-Za-z]/.test(pw) && /\d/.test(pw) },
    { label: '12+ characters', ok: pw.length >= 12 },
    { label: 'A symbol or capital letter', ok: /[^A-Za-z0-9]/.test(pw) || /[A-Z]/.test(pw) },
  ]
  const score = checks.filter((c) => c.ok).length
  const label = !pw ? '' : score <= 1 ? 'Weak' : score === 2 ? 'Fair' : score === 3 ? 'Good' : 'Strong'
  return { score, label, checks }
}

const STRENGTH_BAR = ['bg-red-500', 'bg-amber-500', 'bg-yellow-500', 'bg-green-500']
const STRENGTH_TEXT = ['text-red-600 dark:text-red-400', 'text-amber-700 dark:text-amber-400', 'text-yellow-700 dark:text-yellow-400', 'text-green-700 dark:text-green-400']

export function PasswordStrength({ value }: { value: string }) {
  if (!value) return null
  const { score, label, checks } = passwordStrength(value)
  return (
    <div className="space-y-1.5" aria-live="polite">
      <div className="flex items-center gap-2">
        <div className="flex flex-1 gap-1" role="meter" aria-label={`Password strength: ${label}`}
          aria-valuenow={score} aria-valuemin={0} aria-valuemax={4}>
          {[0, 1, 2, 3].map((i) => (
            <span key={i} aria-hidden="true"
              className={`h-1.5 flex-1 rounded-full transition-colors ${i < score ? STRENGTH_BAR[score - 1] : 'bg-slate-200 dark:bg-slate-700'}`} />
          ))}
        </div>
        <span className={`shrink-0 text-xs font-extrabold ${STRENGTH_TEXT[Math.max(0, score - 1)]}`}>{label}</span>
      </div>
      <ul className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs">
        {checks.map((c) => (
          <li key={c.label} className={c.ok ? 'font-semibold text-green-700 dark:text-green-400' : 'text-slate-500'}>
            <span aria-hidden="true">{c.ok ? '✓ ' : '○ '}</span>{c.label}
          </li>
        ))}
      </ul>
    </div>
  )
}

export function PasswordField({ label, value, onChange, autoComplete, placeholder, hint, showStrength, onEnter }: {
  label: string
  value: string
  onChange: (value: string) => void
  autoComplete: 'new-password' | 'current-password'
  placeholder?: string
  hint?: string
  showStrength?: boolean
  onEnter?: () => void
}) {
  const [visible, setVisible] = useState(false)
  const id = useId()
  const hintId = `${id}-hint`
  return (
    <div className="w-full space-y-1.5">
      <label htmlFor={id} className="block text-sm font-bold text-slate-700 dark:text-slate-200">{label}</label>
      <div className="relative w-full">
        <input
          id={id}
          type={visible ? 'text' : 'password'}
          className="min-h-12 w-full rounded-2xl border border-slate-300/80 bg-white py-3 pl-4 pr-14 text-base text-slate-900 outline-none transition placeholder:text-slate-500 focus:border-amber-500 focus:ring-4 focus:ring-amber-500/10 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100 dark:placeholder:text-slate-500"
          value={value}
          required
          autoComplete={autoComplete}
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          enterKeyHint={onEnter ? 'done' : 'next'}
          placeholder={placeholder}
          aria-describedby={hint ? hintId : undefined}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter' && onEnter) { e.preventDefault(); onEnter() } }}
        />
        <button
          type="button"
          aria-label={visible ? `Hide ${label.toLowerCase()}` : `Show ${label.toLowerCase()}`}
          aria-pressed={visible}
          title={visible ? `Hide ${label.toLowerCase()}` : `Show ${label.toLowerCase()}`}
          onClick={() => setVisible((v) => !v)}
          className="absolute right-1 top-1/2 grid h-11 w-11 -translate-y-1/2 touch-manipulation place-items-center rounded-full text-slate-500 transition [-webkit-tap-highlight-color:transparent] hover:bg-slate-100 hover:text-slate-700 active:bg-slate-200 dark:hover:bg-slate-700 dark:hover:text-slate-200 dark:active:bg-slate-600"
        >
          {visible ? (
            <svg aria-hidden="true" width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><path d="M9.88 9.88a3 3 0 1 0 4.24 4.24" /><path d="M10.73 5.08A10.43 10.43 0 0 1 12 5c7 0 10 7 10 7a13.16 13.16 0 0 1-1.67 2.68" /><path d="M6.61 6.61A13.526 13.526 0 0 0 2 12s3 7 10 7a9.74 9.74 0 0 0 5.39-1.61" /><line x1="2" x2="22" y1="2" y2="22" /></svg>
          ) : (
            <svg aria-hidden="true" width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0" /><circle cx="12" cy="12" r="3" /></svg>
          )}
        </button>
      </div>
      {hint && <p id={hintId} className="text-xs text-slate-500">{hint}</p>}
      {showStrength && <PasswordStrength value={value} />}
    </div>
  )
}

// --- Shared API client ---

export const UNAUTHORIZED_EVENT = 'kudicircle:unauthorized'

// --- Tap navigation (Lee: everything tappable) ---
// Any component (incl. lazy chunks) can route the app shell without
// prop-drilling: dispatch a target, App listens and navigates.
export type NavTarget =
  | { kind: 'home'|'messages'|'people'|'groups'|'saved'|'events'|'marketplace'|'freelance'|'wallet'|'admin'|'fees' }
  | { kind: 'more'; tab: string }
  | { kind: 'profile'; userId?: number; username?: string }
  | { kind: 'search'; q: string }
export const NAVIGATE_EVENT = 'kudicircle:navigate'
export function navigateTo(target: NavTarget) {
  window.dispatchEvent(new CustomEvent<NavTarget>(NAVIGATE_EVENT, { detail: target }))
}
export function openProfile(userId?: number, username?: string) {
  if ((userId && userId > 0) || username) navigateTo({ kind: 'profile', userId, username })
}
/** Tappable user name/avatar wrapper -> profile. Keyboard accessible. */
export function ProfileLink({ userId, username, name, className = '', children }: {
  userId?: number; username?: string; name?: string; className?: string; children: ReactNode
}) {
  if (!((userId && userId > 0) || username)) return <span className={className}>{children}</span>
  return (
    <button type="button" aria-label={name ? `View ${name}'s profile` : 'View profile'}
      className={`touch-manipulation text-left [-webkit-tap-highlight-color:transparent] hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 rounded-lg ${className}`}
      onClick={(e) => { e.stopPropagation(); openProfile(userId, username) }}>
      {children}
    </button>
  )
}
/** Tappable section/stat card -> relevant page. */
export function NavCard({ target, label, className = '', children }: {
  target: NavTarget; label: string; className?: string; children: ReactNode
}) {
  return (
    <button type="button" aria-label={label} onClick={() => navigateTo(target)}
      className={`touch-manipulation text-left transition active:scale-[0.99] hover:border-amber-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:hover:border-amber-800 ${className}`}>
      {children}
      <span aria-hidden="true" className="mt-1 block text-xs font-bold text-amber-700 dark:text-amber-400">Open ›</span>
    </button>
  )
}

export type ApiError = Error & {
  status?: number
  captchaRequired?: boolean
  twoFactorRequired?: boolean
  deactivated?: boolean
  stepUpRequired?: boolean
  totpRequired?: boolean
}

/**
 * JSON API call with a 15s timeout. On 401 it broadcasts
 * 'kudicircle:unauthorized' (App listens and signs out + toasts, but
 * only when someone was actually signed in — a failed login or the
 * boot /api/me check also 401s and must not toast "session expired").
 * Server error flags (captchaRequired, twoFactorRequired, deactivated…)
 * are copied onto the thrown error. `idemKey` sets Idempotency-Key
 * for money-moving calls.
 */
export async function api<T>(path: string, init?: RequestInit, idemKey?: string): Promise<T> {
  const headers = new Headers(init?.headers)
  if (!headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
  if (idemKey) headers.set('Idempotency-Key', idemKey)
  const timeout = AbortSignal.timeout(15000)
  const signal = init?.signal ? AbortSignal.any([init.signal, timeout]) : timeout
  let res: Response
  try {
    res = await fetch(path, { credentials: 'same-origin', ...init, headers, signal })
  } catch (e) {
    if (timeout.aborted && !init?.signal?.aborted) {
      throw new Error('Request timed out — check your connection and try again') as ApiError
    }
    throw e
  }
  const data = ((await res.json().catch(() => ({}))) ?? {}) as Record<string, unknown>
  if (!res.ok) {
    if (res.status === 401 && data.stepUpRequired !== true) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT))
    const err = new Error(
      typeof data.error === 'string' && data.error ? data.error : 'Something went wrong',
    ) as ApiError
    err.status = res.status
    if (typeof data.captchaRequired === 'boolean') err.captchaRequired = data.captchaRequired
    if (typeof data.twoFactorRequired === 'boolean') err.twoFactorRequired = data.twoFactorRequired
    if (typeof data.deactivated === 'boolean') err.deactivated = data.deactivated
    if (typeof data.stepUpRequired === 'boolean') err.stepUpRequired = data.stepUpRequired
    if (typeof data.totpRequired === 'boolean') err.totpRequired = data.totpRequired
    throw err
  }
  // Offline-outbox ownership: queued posts/messages belong to one
  // account. Learning who is signed in (boot /api/me, login, signup;
  // OAuth returns through /api/me) binds the queue to that user and
  // purges any other account's items on a shared device; logout
  // clears the queue outright.
  const cleanPath = path.split('?')[0]
  if (cleanPath === '/api/auth/logout') {
    clearOutbox()
  } else if (
    (cleanPath === '/api/me' || cleanPath === '/api/auth/login' || cleanPath === '/api/auth/signup') &&
    typeof data.id === 'number'
  ) {
    noteOutboxOwner(data.id)
  }
  return data as T
}

/**
 * Run an async action, toasting the error instead of letting it become
 * an unhandled rejection (the old silent-handler behaviour). Returns
 * whether it succeeded. 401s are not toasted here: the unauthorized
 * listener in App already tells the user their session expired.
 */
export async function act(fn: () => Promise<unknown>, fallback = 'Something went wrong'): Promise<boolean> {
  try {
    await fn()
    return true
  } catch (e) {
    if ((e as ApiError)?.status !== 401) {
      toast(e instanceof Error && e.message ? e.message : fallback, 'error')
    }
    return false
  }
}

// --- Toasts ---

export type ToastKind = 'success' | 'error' | 'info'
type ToastAction = { label: string; onClick: () => void }
type ToastItem = { id: number; message: string; kind: ToastKind; action?: ToastAction }

const TOAST_EVENT = 'kudicircle:toast'
let nextToastId = 1

export function toast(message: string, kind: ToastKind = 'info', action?: ToastAction) {
  if (!message) return
  window.dispatchEvent(new CustomEvent<ToastItem>(TOAST_EVENT, {
    detail: { id: nextToastId++, message, kind, action },
  }))
}

/** Hook form for components that prefer it; same queue as toast(). */
export function useToast() {
  return toast
}

const TOAST_STYLES: Record<ToastKind, string> = {
  success: 'border-green-300 bg-green-50 text-green-800 dark:border-green-800 dark:bg-green-950 dark:text-green-200',
  error: 'border-red-300 bg-red-50 text-red-700 dark:border-red-800 dark:bg-red-950 dark:text-red-200',
  info: 'border-slate-300 bg-white text-slate-800 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100',
}
const TOAST_ICON: Record<ToastKind, string> = { success: '✓', error: '⚠', info: 'ℹ' }

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<ToastItem[]>([])

  useEffect(() => {
    const onToast = (e: Event) => {
      const item = (e as CustomEvent<ToastItem>).detail
      // Cap the stack so a burst of errors cannot cover the screen.
      setToasts((prev) => [...prev.slice(-3), item])
      // Action toasts (e.g. "new version — Reload") stay up longer so
      // the user actually gets a chance to tap them.
      window.setTimeout(() => {
        setToasts((prev) => prev.filter((t) => t.id !== item.id))
      }, item.action ? 60000 : 4500)
    }
    window.addEventListener(TOAST_EVENT, onToast)
    return () => window.removeEventListener(TOAST_EVENT, onToast)
  }, [])

  return (
    <>
      {children}
      <div
        aria-live="polite"
        className="pointer-events-none fixed inset-x-4 bottom-[calc(5.75rem+env(safe-area-inset-bottom))] z-50 flex flex-col items-stretch gap-2 sm:left-auto sm:w-96 md:bottom-6"
      >
        {toasts.map((t) => (
          <div
            key={t.id}
            role={t.kind === 'error' ? 'alert' : 'status'}
            // Body is pointer-events-none so a toast never blocks taps
            // on the UI underneath; only its buttons are tappable.
            className={`toast-in pointer-events-none flex items-start gap-2.5 rounded-2xl border px-4 py-3 text-sm font-semibold shadow-md ${TOAST_STYLES[t.kind]}`}
          >
            <span aria-hidden="true">{TOAST_ICON[t.kind]}</span>
            <span className="min-w-0 flex-1 break-words">{t.message}</span>
            {t.action && (
              <button
                type="button"
                onClick={() => {
                  setToasts((prev) => prev.filter((x) => x.id !== t.id))
                  t.action?.onClick()
                }}
                className="pointer-events-auto -my-1 shrink-0 rounded-full bg-amber-700 px-3 py-1.5 font-bold text-white enabled:hover:bg-amber-600 active:bg-amber-700"
              >
                {t.action.label}
              </button>
            )}
            <button
              type="button"
              aria-label="Dismiss notification"
              onClick={() => setToasts((prev) => prev.filter((x) => x.id !== t.id))}
              className="touch-target pointer-events-auto -my-1 shrink-0 rounded-full px-1 text-base leading-none opacity-70 hover:opacity-100"
            >
              ✕
            </button>
          </div>
        ))}
      </div>
    </>
  )
}

// --- Error boundary (lazy chunk failures after a deploy, etc.) ---

const CHUNK_RELOAD_KEY = 'kudicircle:chunk-reload'

function isChunkError(error: Error): boolean {
  return (
    error.name === 'ChunkLoadError' ||
    /loading chunk|failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|dynamically imported module/i.test(
      error.message,
    )
  )
}

/**
 * Wrap lazy <Suspense> views so a failed chunk (typically: new deploy
 * while the tab was open, old hashed asset gone) shows a reload prompt
 * instead of a blank screen. Chunk errors auto-reload once per tab
 * session (sessionStorage guard against reload loops); the guard is
 * cleared after the boundary survives 15s, so a later deploy can
 * auto-reload again. `fallback` overrides the reload card (use null
 * for non-critical chrome like banners).
 */
export class ErrorBoundary extends Component<
  { children: ReactNode; fallback?: ReactNode },
  { error: Error | null }
> {
  state: { error: Error | null } = { error: null }
  private clearGuardTimer: number | undefined

  static getDerivedStateFromError(error: Error) {
    return { error }
  }

  componentDidMount() {
    this.clearGuardTimer = window.setTimeout(() => {
      try { window.sessionStorage.removeItem(CHUNK_RELOAD_KEY) } catch { /* private mode */ }
    }, 15000)
  }

  componentWillUnmount() {
    window.clearTimeout(this.clearGuardTimer)
  }

  componentDidCatch(error: Error, _info: ErrorInfo) {
    window.clearTimeout(this.clearGuardTimer)
    if (!isChunkError(error)) return
    try {
      if (window.sessionStorage.getItem(CHUNK_RELOAD_KEY)) return // already tried
      window.sessionStorage.setItem(CHUNK_RELOAD_KEY, '1')
    } catch {
      return // no storage -> cannot guard against a loop, don't auto-reload
    }
    window.location.reload()
  }

  render() {
    if (!this.state.error) return this.props.children
    if (this.props.fallback !== undefined) return this.props.fallback
    return (
      <div role="alert" className={`${card} text-center`}>
        <p className="font-extrabold text-slate-900 dark:text-white">This part of KudiCircle could not load.</p>
        <p className="mt-1 text-sm text-slate-500">
          A new version may have been deployed, or your connection dropped. Reloading usually fixes it.
        </p>
        <button
          type="button"
          className={`${btn} mt-4`}
          onClick={() => {
            // Manual reload: keep the guard set so the fresh page does
            // not immediately auto-reload a second time if it still fails.
            try { window.sessionStorage.setItem(CHUNK_RELOAD_KEY, '1') } catch { /* private mode */ }
            window.location.reload()
          }}
        >
          Reload
        </button>
      </div>
    )
  }
}

export function Skeleton({ className = '' }: { className?: string }) {
  return <span aria-hidden="true" className={`skeleton block ${className}`} />
}

/** Card-shaped placeholder used while a lazy view chunk / feed loads. */
export function ViewSkeleton({ label = 'Loading…' }: { label?: string }) {
  return (
    <div role="status" aria-label={label} className="space-y-4">
      {[0, 1, 2].map((i) => (
        <div
          key={i}
          className="rounded-3xl border border-slate-200/80 bg-white p-4 shadow-[0_1px_2px_rgb(15_23_42/0.04)] sm:p-5 dark:border-slate-800 dark:bg-slate-900 dark:shadow-none"
        >
          <div className="flex items-center gap-3">
            <Skeleton className="h-10 w-10 shrink-0 rounded-full" />
            <div className="min-w-0 flex-1 space-y-2">
              <Skeleton className="h-3.5 w-1/3 rounded-full" />
              <Skeleton className="h-3 w-1/4 rounded-full" />
            </div>
          </div>
          <Skeleton className="mt-4 h-3.5 w-full rounded-full" />
          <Skeleton className="mt-2 h-3.5 w-5/6 rounded-full" />
          <Skeleton className="mt-2 h-3.5 w-2/3 rounded-full" />
        </div>
      ))}
      <span className="sr-only">{label}</span>
    </div>
  )
}

export function EmptyState({ title, hint }: { title: string; hint?: string }) {
  return (
    <div className="rounded-3xl border border-dashed border-slate-300/80 bg-white/60 px-6 py-10 text-center dark:border-slate-700 dark:bg-slate-900/60">
      <p className="font-semibold text-slate-600 dark:text-slate-300">{title}</p>
      {hint && <p className="mt-1 text-sm text-slate-500">{hint}</p>}
    </div>
  )
}

// --- Responsive images (item 1) ---
//
// Backend convention (docs/perf-ux-security-2026-12-15.md was not present
// when this landed): uploaded images accept a `?w=<px>` width variant,
// e.g. /uploads/abc.jpg?w=640. If the server does not implement variants
// yet it serves the original file and the query is ignored, so this is
// safe to ship ahead of the backend; once variants exist, phones stop
// downloading full-size photos. Only same-origin upload paths get a
// srcSet — external/data/blob URLs are left untouched.

export function responsiveImg(
  url: string,
  sizes = '(max-width: 640px) 100vw, 640px',
  widths: number[] = [320, 640, 1024],
): { srcSet?: string; sizes?: string } {
  if (!url || !url.startsWith('/uploads/')) return {}
  const variant = (w: number) => {
    const [path, query = ''] = url.split('?', 2)
    const params = new URLSearchParams(query)
    params.set('w', String(w))
    return `${path}?${params.toString()} ${w}w`
  }
  return { srcSet: widths.map(variant).join(', '), sizes }
}

// --- Offline outbox (item 4) ---
//
// Background-sync-style queue for posts / comments / messages ONLY.
// Wallet, escrow, hire, cash-out and every other money or account
// action is refused by the allowlist below and must never be queued:
// replaying a money action after reconnect could double-charge or act
// on stale state. Items persist in localStorage, retry on the `online`
// event / service-worker sync wake-up / manual Retry, and are visible
// via <OutboxIndicator/>. A 4xx from the server drops the item (it
// will never succeed); network/5xx keeps it for the next retry.
// Note: if a request reached the server but the response was lost,
// a retry can create a duplicate post/message — acceptable for social
// content, and another reason money actions are excluded.

export type OutboxKind = 'post' | 'comment' | 'message'
export type OutboxItem = {
  id: string
  userId: number
  kind: OutboxKind
  path: string
  body: unknown
  label: string
  createdAt: number
  attempts: number
}

const OUTBOX_KEY = 'kudicircle:outbox:v1'
const OUTBOX_OWNER_KEY = 'kudicircle:outbox-owner'

function outboxOwner(): number | null {
  try {
    const raw = window.localStorage.getItem(OUTBOX_OWNER_KEY)
    const id = raw ? Number(raw) : NaN
    return Number.isFinite(id) && id > 0 ? id : null
  } catch { return null }
}

/** Bind the outbox to the signed-in user, dropping any queued items
 *  that belong to a different account (shared-device safety). */
function noteOutboxOwner(userId: number) {
  if (outboxOwner() === userId) return
  try { window.localStorage.setItem(OUTBOX_OWNER_KEY, String(userId)) } catch { /* private mode */ }
  saveOutbox(readOutboxRaw().filter((i) => i.userId === userId))
}
export const OUTBOX_EVENT = 'kudicircle:outbox'
export const OUTBOX_FLUSHED_EVENT = 'kudicircle:outbox-flushed'
const OUTBOX_ALLOW: Record<OutboxKind, RegExp> = {
  post: /^\/api\/posts$/,
  comment: /^\/api\/posts\/\d+\/comments$/,
  message: /^\/api\/messages\/\d+$/,
}

function readOutboxRaw(): OutboxItem[] {
  try {
    const parsed = JSON.parse(window.localStorage.getItem(OUTBOX_KEY) ?? '[]') as OutboxItem[]
    return Array.isArray(parsed)
      ? parsed.filter((i) => i && OUTBOX_ALLOW[i.kind]?.test(i.path))
      : []
  } catch { return [] }
}

/** Queued items for the currently signed-in user only. Legacy
 *  unbound items (no userId) and other accounts' items never list,
 *  flush, or show in the indicator. */
export function listOutbox(): OutboxItem[] {
  const owner = outboxOwner()
  if (owner === null) return []
  return readOutboxRaw().filter((i) => i.userId === owner)
}

function saveOutbox(items: OutboxItem[]) {
  try { window.localStorage.setItem(OUTBOX_KEY, JSON.stringify(items.slice(-50))) } catch { /* private mode */ }
  window.dispatchEvent(new Event(OUTBOX_EVENT))
}

/** Queue a post/comment/message for retry. Returns false (queues
 *  nothing) for any path outside the social allowlist. */
export function enqueueOutbox(kind: OutboxKind, path: string, body: unknown, label: string): boolean {
  if (!OUTBOX_ALLOW[kind].test(path)) return false
  const owner = outboxOwner()
  if (owner === null) return false // never queue unbound content
  const item: OutboxItem = {
    id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
    userId: owner,
    kind, path, body, label, createdAt: Date.now(), attempts: 0,
  }
  saveOutbox([...listOutbox(), item])
  // Ask the SW for a background-sync wake-up where supported; the
  // `online` listener + manual retry cover browsers without it.
  try {
    void navigator.serviceWorker?.ready.then((reg) =>
      (reg as unknown as { sync?: { register: (tag: string) => Promise<void> } })
        .sync?.register('kudicircle-outbox')).catch(() => {})
  } catch { /* unsupported */ }
  return true
}

export function clearOutbox() {
  saveOutbox([])
  try { window.localStorage.removeItem(OUTBOX_OWNER_KEY) } catch { /* private mode */ }
}

/** True when a failure looks like connectivity, not a server refusal. */
export function isNetworkError(e: unknown): boolean {
  if (typeof navigator !== 'undefined' && !navigator.onLine) return true
  if (e instanceof TypeError) return true
  const msg = e instanceof Error ? e.message : ''
  return /timed out|failed to fetch|network|load failed/i.test(msg)
}

let flushing = false
export async function flushOutbox(): Promise<void> {
  if (flushing || !navigator.onLine) return
  flushing = true
  try {
    for (;;) {
      const items = listOutbox()
      if (items.length === 0) return
      const item = items[0]
      try {
        await api(item.path, { method: 'POST', body: JSON.stringify(item.body) })
        saveOutbox(listOutbox().filter((i) => i.id !== item.id))
        toast(`${item.label} sent`, 'success')
        window.dispatchEvent(new CustomEvent(OUTBOX_FLUSHED_EVENT, { detail: item }))
      } catch (e) {
        const status = (e as ApiError)?.status
        if (status && status >= 400 && status < 500 && status !== 401 && status !== 408 && status !== 429) {
          saveOutbox(listOutbox().filter((i) => i.id !== item.id))
          toast(`${item.label} could not be sent: ${e instanceof Error ? e.message : 'rejected'}`, 'error')
          continue
        }
        saveOutbox(listOutbox().map((i) =>
          i.id === item.id ? { ...i, attempts: i.attempts + 1 } : i))
        return // still offline / server busy: retry on next wake-up
      }
    }
  } finally { flushing = false }
}

let outboxInit = false
/** Wire retry triggers once (call from main.tsx). */
export function initOfflineQueue() {
  if (outboxInit) return
  outboxInit = true
  window.addEventListener('online', () => void flushOutbox())
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') void flushOutbox()
  })
  navigator.serviceWorker?.addEventListener?.('message', (e: MessageEvent) => {
    if ((e.data as { type?: string })?.type === 'kudicircle:flush-outbox') void flushOutbox()
  })
  void flushOutbox()
}

export function useOutbox(): OutboxItem[] {
  const [items, setItems] = useState<OutboxItem[]>(() => listOutbox())
  useEffect(() => {
    const refresh = () => setItems(listOutbox())
    window.addEventListener(OUTBOX_EVENT, refresh)
    return () => window.removeEventListener(OUTBOX_EVENT, refresh)
  }, [])
  return items
}

/** Visible queued state: count, what is waiting, manual retry/clear. */
export function OutboxIndicator() {
  const items = useOutbox()
  const [online, setOnline] = useState(() => navigator.onLine)
  useEffect(() => {
    const on = () => setOnline(true)
    const off = () => setOnline(false)
    window.addEventListener('online', on)
    window.addEventListener('offline', off)
    return () => { window.removeEventListener('online', on); window.removeEventListener('offline', off) }
  }, [])
  if (items.length === 0) return null
  return (
    <div role="status" aria-live="polite"
      className="mx-auto mt-3 flex max-w-6xl flex-wrap items-center gap-2 px-3 sm:px-5">
      <p className="min-w-0 flex-1 rounded-2xl bg-slate-900 px-4 py-2.5 text-sm font-semibold text-white dark:bg-slate-100 dark:text-slate-900">
        ⏳ {items.length} queued ({items.map((i) => i.label.toLowerCase()).join(', ')}) —{' '}
        {online ? 'sending…' : 'will send automatically when you are back online.'}
      </p>
      <button type="button" className={chip} disabled={!online} onClick={() => void flushOutbox()}>
        Retry now
      </button>
      <button type="button" className={chip} aria-label="Discard queued items"
        onClick={() => { clearOutbox(); toast('Queued items discarded', 'info') }}>
        Discard
      </button>
    </div>
  )
}

// --- Infinite scroll + windowing (item 6) ---
//
// Lists here are fetched whole from the API (no server pagination yet),
// so this windows rendering: only `pageSize` rows mount at a time and
// an IntersectionObserver sentinel reveals more as it nears the
// viewport. Pair with the `.kc-cv` CSS class (content-visibility) on
// cards so off-screen rows skip layout/paint without a virtual-list
// library or scroll-position hacks. `resetKey` restarts windowing when
// the underlying query/filter changes.

export function useInfiniteList<T>(items: T[], pageSize = 15, resetKey: unknown = '') {
  const [count, setCount] = useState(pageSize)
  const sentinelRef = useRef<HTMLDivElement | null>(null)
  useEffect(() => { setCount(pageSize) }, [resetKey, pageSize])
  const hasMore = count < items.length
  const showMore = useCallback(() => setCount((c) => c + pageSize), [pageSize])
  useEffect(() => {
    const el = sentinelRef.current
    if (!el || !hasMore || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(
      (entries) => { if (entries.some((e) => e.isIntersecting)) showMore() },
      { rootMargin: '600px 0px' },
    )
    io.observe(el)
    return () => io.disconnect()
  }, [hasMore, showMore, count])
  return { visible: items.slice(0, count), hasMore, showMore, sentinelRef, total: items.length }
}

export function InfiniteSentinel({ sentinelRef, hasMore, showMore, label = 'Show more' }: {
  sentinelRef: React.RefObject<HTMLDivElement | null>
  hasMore: boolean
  showMore: () => void
  label?: string
}) {
  if (!hasMore) return null
  return (
    <div ref={sentinelRef} className="flex justify-center py-4">
      {/* Real button too: keyboard / no-IntersectionObserver fallback. */}
      <button type="button" className={chip} onClick={showMore}>{label}</button>
    </div>
  )
}

// --- Pull-to-refresh (item 7) ---
//
// Touch only, and only when the page is already scrolled to the very
// top, so it never fights normal scrolling or in-thread scroll areas.
// Spread `handlers` on the feed container and render <PullIndicator/>.

export function usePullToRefresh(onRefresh: () => Promise<void>, enabled = true) {
  const [pull, setPull] = useState(0)
  const [refreshing, setRefreshing] = useState(false)
  const start = useRef<{ x: number; y: number } | null>(null)
  const THRESHOLD = 72
  const handlers = {
    onTouchStart: (e: ReactTouchEvent) => {
      if (!enabled || refreshing || window.scrollY > 0) { start.current = null; return }
      const t = e.touches[0]
      start.current = { x: t.clientX, y: t.clientY }
    },
    onTouchMove: (e: ReactTouchEvent) => {
      if (!start.current || refreshing) return
      const t = e.touches[0]
      const dy = t.clientY - start.current.y
      const dx = Math.abs(t.clientX - start.current.x)
      if (window.scrollY > 0 || dy <= 0 || dx > dy) { setPull(0); return }
      setPull(Math.min(dy * 0.5, THRESHOLD + 24)) // resistance
    },
    onTouchEnd: () => {
      const ready = pull >= THRESHOLD
      start.current = null
      if (!ready || refreshing) { setPull(0); return }
      setRefreshing(true)
      setPull(THRESHOLD)
      void onRefresh()
        .catch(() => {})
        .finally(() => { setRefreshing(false); setPull(0) })
    },
  }
  return { pull, refreshing, handlers, threshold: THRESHOLD }
}

export function PullIndicator({ pull, refreshing, threshold }: {
  pull: number; refreshing: boolean; threshold: number
}) {
  if (pull <= 0 && !refreshing) return null
  return (
    <div role="status" aria-live="polite" aria-label={refreshing ? 'Refreshing feed' : undefined}
      className="flex items-center justify-center overflow-hidden text-sm font-semibold text-slate-500 dark:text-slate-400"
      style={{ height: pull }}>
      <span aria-hidden="true" className={refreshing ? 'animate-spin' : ''}
        style={refreshing ? undefined : { transform: `rotate(${Math.min(pull / threshold, 1) * 180}deg)` }}>
        ↻
      </span>
      <span className="ml-2">{refreshing ? 'Refreshing…' : pull >= threshold ? 'Release to refresh' : 'Pull to refresh'}</span>
    </div>
  )
}

// --- Search-as-you-type user picker ---
// Replaces all-users <select> lists: type 2+ characters, debounced
// server search (/api/users/search — demo/test/banned excluded there),
// results dropdown, selected person shown as a removable chip.

export type PickerUser = {
  id: number; name: string; username: string; avatarUrl: string
  headline?: string; online?: boolean; verified?: boolean
  friendStatus?: 'none' | 'pending_out' | 'pending_in' | 'accepted'
}

export function UserPicker({ label, placeholder, selected, onSelect, excludeIds, friendGate }: {
  label: string
  placeholder?: string
  selected: PickerUser | null
  onSelect: (user: PickerUser | null) => void
  excludeIds?: number[]
  /** Messaging pickers: only accepted friends can be chosen; others
   *  get Add Friend / Accept / Request-sent instead (server enforces
   *  the same rule on send). */
  friendGate?: boolean
}) {
  const [friendBusy, setFriendBusy] = useState<number | null>(null)
  const friendAction = async (u: PickerUser) => {
    setFriendBusy(u.id)
    try {
      if (u.friendStatus === 'pending_in') {
        await api(`/api/friends/${u.id}/accept`, { method: 'POST' })
        toast(`You and ${u.name} are now friends — you can message each other`, 'success')
        setResults((rows) => rows.map((r) => r.id === u.id ? { ...r, friendStatus: 'accepted' as const } : r))
      } else {
        await api(`/api/friends/${u.id}`, { method: 'POST' })
        toast(`Friend request sent to ${u.name} — you can message once they accept`, 'success')
        setResults((rows) => rows.map((r) => r.id === u.id ? { ...r, friendStatus: 'pending_out' as const } : r))
      }
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Something went wrong', 'error')
    } finally { setFriendBusy(null) }
  }
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<PickerUser[]>([])
  const [open, setOpen] = useState(false)
  const [loading, setLoading] = useState(false)
  const [searched, setSearched] = useState(false)
  const [highlight, setHighlight] = useState(0)
  const seq = useRef(0)
  const boxRef = useRef<HTMLDivElement>(null)
  const listId = useRef(`user-picker-${Math.random().toString(36).slice(2, 9)}`).current

  useEffect(() => {
    const q = query.trim()
    if (q.length < 2) { setResults([]); setSearched(false); setLoading(false); return }
    setLoading(true)
    const mine = ++seq.current
    const t = window.setTimeout(() => {
      api<PickerUser[]>(`/api/users/search?q=${encodeURIComponent(q)}`)
        .then((rows) => {
          if (seq.current !== mine) return
          const excluded = new Set(excludeIds ?? [])
          setResults((rows ?? []).filter((r) => !excluded.has(r.id)))
          setHighlight(0); setSearched(true); setOpen(true)
        })
        .catch(() => { if (seq.current === mine) { setResults([]); setSearched(true) } })
        .finally(() => { if (seq.current === mine) setLoading(false) })
    }, 300)
    return () => window.clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query])

  useEffect(() => {
    const onDown = (e: MouseEvent | TouchEvent) => {
      if (boxRef.current && !boxRef.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('touchstart', onDown)
    return () => { document.removeEventListener('mousedown', onDown); document.removeEventListener('touchstart', onDown) }
  }, [])

  const choose = (u: PickerUser) => {
    if (friendGate && u.friendStatus !== 'accepted') {
      if (u.friendStatus !== 'pending_out' && friendBusy !== u.id) void friendAction(u)
      return
    }
    onSelect(u); setQuery(''); setResults([]); setOpen(false); setSearched(false)
  }

  if (selected) {
    return (
      <div>
        <span className="block text-sm font-semibold">{label}</span>
        <span className="mt-1 flex min-h-11 items-center gap-2.5 rounded-2xl border border-amber-300 bg-amber-50 py-1.5 pl-2 pr-1.5 dark:border-amber-800 dark:bg-amber-950/40">
          {selected.avatarUrl
            ? <img src={selected.avatarUrl} alt="" className="h-8 w-8 shrink-0 rounded-full object-cover" />
            : <span aria-hidden="true" className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950">{selected.name.charAt(0).toUpperCase()}</span>}
          <span className="min-w-0 flex-1">
            <span className="block truncate text-sm font-bold">{selected.name}{selected.verified ? ' ✓' : ''}</span>
            <span className="block truncate text-xs text-slate-500">@{selected.username}</span>
          </span>
          <button type="button" aria-label={`Clear ${selected.name}`}
            className="grid h-11 w-11 shrink-0 touch-manipulation place-items-center rounded-full text-lg font-bold text-slate-500 active:bg-amber-100 dark:active:bg-amber-900"
            onClick={() => onSelect(null)}>×</button>
        </span>
      </div>
    )
  }

  const showHint = query.trim().length === 1
  const showEmpty = open && searched && !loading && results.length === 0 && query.trim().length >= 2

  return (
    <div ref={boxRef} className="relative">
      <label className="block text-sm font-semibold">{label}
        <input className={`${input} mt-1`} type="search" autoComplete="off" autoCorrect="off"
          autoCapitalize="none" spellCheck={false} enterKeyHint="search"
          role="combobox" aria-expanded={open && results.length > 0} aria-controls={listId}
          aria-autocomplete="list" aria-label={label}
          placeholder={placeholder ?? 'Search by name or @username…'}
          value={query}
          onChange={(e) => { setQuery(e.target.value); setOpen(true) }}
          onFocus={() => { if (results.length > 0) setOpen(true) }}
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') { e.preventDefault(); setHighlight((h) => Math.min(h + 1, results.length - 1)) }
            else if (e.key === 'ArrowUp') { e.preventDefault(); setHighlight((h) => Math.max(h - 1, 0)) }
            else if (e.key === 'Enter' && open && results[highlight]) { e.preventDefault(); choose(results[highlight]) }
            else if (e.key === 'Escape') setOpen(false)
          }} />
      </label>
      {friendGate && <p className="mt-1 text-xs text-slate-500">You can only message friends. Search anyone — non-friends get an Add Friend option.</p>}
      {showHint && <p className="mt-1 text-xs text-slate-500">Type at least 2 characters to search.</p>}
      {loading && <p role="status" className="mt-1 text-xs text-slate-500">Searching…</p>}
      {showEmpty && <p className="mt-1 text-xs text-slate-500">No people match “{query.trim()}”.</p>}
      {open && results.length > 0 && (
        <ul id={listId} role="listbox" aria-label={`${label} results`}
          className="absolute inset-x-0 top-full z-30 mt-1 max-h-72 overflow-y-auto overscroll-contain rounded-2xl border border-slate-200 bg-white p-1 shadow-lg dark:border-slate-700 dark:bg-slate-900">
          {results.map((u, i) => (
            <li key={u.id} role="option" aria-selected={i === highlight}>
              <button type="button"
                className={`flex min-h-14 w-full touch-manipulation items-center gap-3 rounded-xl px-2.5 py-2 text-left ${i === highlight ? 'bg-amber-50 dark:bg-amber-950/40' : ''} active:bg-amber-100 dark:active:bg-amber-900`}
                onMouseEnter={() => setHighlight(i)}
                onClick={() => choose(u)}>
                {u.avatarUrl
                  ? <img src={u.avatarUrl} alt="" className="h-10 w-10 shrink-0 rounded-full object-cover" />
                  : <span aria-hidden="true" className="grid h-10 w-10 shrink-0 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950">{u.name.charAt(0).toUpperCase()}</span>}
                <span className="min-w-0 flex-1">
                  <span className="block truncate font-semibold">{u.name}{u.verified ? ' ✓' : ''}</span>
                  <span className="block truncate text-xs text-slate-500">@{u.username}{u.headline ? ` · ${u.headline}` : ''}{u.online ? ' · online' : ''}</span>
                </span>
                {friendGate && u.friendStatus !== 'accepted' && (
                  <span className="shrink-0 rounded-full bg-slate-100 px-2.5 py-1 text-[11px] font-extrabold text-slate-500 dark:bg-slate-800 dark:text-slate-300">
                    {u.friendStatus === 'pending_out' ? 'Request sent' : u.friendStatus === 'pending_in' ? 'Accept request' : 'Add Friend'}
                  </span>
                )}
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}


/**
 * Mobile-safe action menu: portalled to <body> so no transformed /
 * overflow ancestor can trap or clip it. On phones it is a bottom
 * sheet spanning the viewport width (never anchored to the trigger,
 * so a trigger at the left edge cannot push it off-screen); on
 * sm:+ it is a centred dialog. Backdrop tap / Escape / ✕ closes,
 * body scroll locks while open.
 */
export function ActionSheet({ label, title, onClose, children }: {
  label: string
  title?: string
  onClose: () => void
  children: ReactNode
}) {
  useEffect(() => {
    const prev = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    return () => {
      document.body.style.overflow = prev
      window.removeEventListener('keydown', onKey)
    }
  }, [onClose])
  return createPortal(
    <div className="fixed inset-0 z-[80] flex items-end justify-center bg-slate-950/55 sm:items-center sm:p-4"
      onClick={onClose}>
      <div role="dialog" aria-modal="true" aria-label={label}
        onClick={(e) => e.stopPropagation()}
        className="sheet-in max-h-[calc(100dvh-1rem)] w-full max-w-full overflow-y-auto overscroll-contain rounded-t-3xl border border-slate-200 bg-white p-4 pb-[max(1rem,env(safe-area-inset-bottom))] text-left shadow-xl sm:max-w-md sm:rounded-3xl sm:pb-4 dark:border-slate-700 dark:bg-slate-900">
        <div className="mb-3 flex items-center gap-2">
          <span aria-hidden="true" className="mx-auto h-1.5 w-10 shrink-0 rounded-full bg-slate-300 sm:hidden dark:bg-slate-700" />
          {title && <h2 className="min-w-0 flex-1 truncate text-base font-extrabold text-slate-900 dark:text-white">{title}</h2>}
          <button type="button" aria-label="Close menu" onClick={onClose}
            className="touch-target ml-auto shrink-0 rounded-full text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800">✕</button>
        </div>
        {children}
      </div>
    </div>,
    document.body,
  )
}

/** Generic tap-a-log detail card (activity / cash-out / security logs). */
export function LogDetailSheet({ title, subtitle, rows, onClose }: {
  title: string; subtitle?: string
  rows: { label: string; value?: string }[]
  onClose: () => void
}) {
  const shareText = [title, subtitle ?? '', ...rows.map((r) => `${r.label}: ${r.value || '—'}`)].filter(Boolean).join('\n')
  return (
    <ActionSheet label={`Log detail: ${title}`} title={title} onClose={onClose}>
      {subtitle && <p className="break-words text-xs text-slate-500">{subtitle}</p>}
      <dl className="mt-2 divide-y divide-slate-100 dark:divide-slate-800">
        {rows.map((r, i) => (
          <div key={i} className="flex items-baseline justify-between gap-4 py-2 text-sm">
            <dt className="shrink-0 text-slate-500">{r.label}</dt>
            <dd className="min-w-0 break-words text-right font-semibold text-slate-900 dark:text-white">{r.value || '—'}</dd>
          </div>
        ))}
      </dl>
      <div className="mt-4 flex flex-wrap gap-2">
        <button type="button" className={btn} onClick={async () => {
          try {
            if (typeof navigator.share === 'function') { await navigator.share({ title, text: shareText }); return }
            throw new Error('no native share')
          } catch (e) {
            if (e instanceof Error && e.name === 'AbortError') return
            try { await navigator.clipboard.writeText(shareText); toast('Log summary copied', 'success') }
            catch { toast(shareText, 'info') }
          }
        }}>Share / copy summary</button>
        <a className={chip} target="_blank" rel="noreferrer" href={`https://wa.me/?text=${encodeURIComponent(shareText)}`}>WhatsApp</a>
      </div>
    </ActionSheet>
  )
}
