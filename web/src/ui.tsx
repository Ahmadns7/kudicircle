import { Component, useEffect, useState, type ErrorInfo, type ReactNode } from 'react'

// Shared UI primitives: api client, toasts, skeletons, empty states,
// shared button/card/input classes and an error boundary.
// toast() is callable from any module (including lazy chunks) without a
// hook/context; <ToastProvider> (mounted once in App) renders the queue.

// --- Shared class strings (previously duplicated in every view) ---

// Design cleanup: one radius (cards 24px, controls pill, inputs 16px),
// hairline borders, a barely-there shadow, and calmer neutral fills.
// Brand amber/orange stays the single accent (primary buttons, focus).
export const card = 'rounded-3xl border border-slate-200/80 bg-white p-4 shadow-[0_1px_2px_rgb(15_23_42/0.04)] sm:p-5 dark:border-slate-800 dark:bg-slate-900 dark:shadow-none'
export const input = 'min-h-11 w-full rounded-2xl border border-slate-300/80 bg-white px-4 py-2.5 text-base text-slate-900 outline-none transition placeholder:text-slate-400 focus:border-amber-500 focus:ring-4 focus:ring-amber-500/10 sm:text-sm dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100 dark:placeholder:text-slate-500'

/** Base for pill buttons: touch feedback (no tap flash, no double-tap
 *  zoom delay, slight press shrink). Compose colour/padding on top. */
export const btnBase =
  'inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full text-sm transition [-webkit-tap-highlight-color:transparent] [touch-action:manipulation] active:scale-[0.98] disabled:opacity-40'
export const btn = `${btnBase} bg-amber-500 px-5 py-2 font-bold text-white shadow-[0_1px_2px_rgb(217_119_6/0.25)] enabled:hover:bg-amber-600 active:bg-amber-700`
export const btnGhost = `${btnBase} bg-slate-100/80 px-4 py-2 font-semibold text-slate-700 enabled:hover:bg-slate-200/80 active:bg-slate-200 dark:bg-slate-800 dark:text-slate-200 dark:enabled:hover:bg-slate-700 dark:active:bg-slate-600`
export const btnDanger = `${btnBase} bg-red-600 font-bold px-5 py-2 text-white enabled:hover:bg-red-700 active:bg-red-800`
export const chip =
  'inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full bg-slate-100/80 px-4 py-1.5 text-sm font-semibold text-slate-700 transition [-webkit-tap-highlight-color:transparent] [touch-action:manipulation] enabled:hover:bg-slate-200/80 active:scale-[0.98] active:bg-slate-200 disabled:opacity-40 dark:bg-slate-800 dark:text-slate-200 dark:enabled:hover:bg-slate-700 dark:active:bg-slate-600'
export const smallBtn =
  'inline-flex min-h-9 touch-manipulation items-center justify-center rounded-full bg-slate-100/80 px-3 py-1 text-xs font-semibold text-slate-700 transition [-webkit-tap-highlight-color:transparent] [touch-action:manipulation] enabled:hover:bg-slate-200/80 active:scale-[0.98] active:bg-slate-200 disabled:opacity-40 dark:bg-slate-800 dark:text-slate-200 dark:enabled:hover:bg-slate-700 dark:active:bg-slate-600'

// --- Shared API client ---

export const UNAUTHORIZED_EVENT = 'kudicircle:unauthorized'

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
                className="pointer-events-auto -my-1 shrink-0 rounded-full bg-amber-500 px-3 py-1.5 font-bold text-white enabled:hover:bg-amber-600 active:bg-amber-700"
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
