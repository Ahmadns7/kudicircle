import { useEffect, useState, type ReactNode } from 'react'

// Shared UI primitives: toasts, skeletons, empty states.
// toast() is callable from any module (including lazy chunks) without a
// hook/context; <ToastProvider> (mounted once in App) renders the queue.

export type ToastKind = 'success' | 'error' | 'info'
type ToastItem = { id: number; message: string; kind: ToastKind }

const TOAST_EVENT = 'kudicircle:toast'
let nextToastId = 1

export function toast(message: string, kind: ToastKind = 'info') {
  if (!message) return
  window.dispatchEvent(new CustomEvent<ToastItem>(TOAST_EVENT, {
    detail: { id: nextToastId++, message, kind },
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
      window.setTimeout(() => {
        setToasts((prev) => prev.filter((t) => t.id !== item.id))
      }, 4500)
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
            className={`toast-in pointer-events-auto flex items-start gap-2.5 rounded-2xl border px-4 py-3 text-sm font-semibold shadow-lg ${TOAST_STYLES[t.kind]}`}
          >
            <span aria-hidden="true">{TOAST_ICON[t.kind]}</span>
            <span className="min-w-0 flex-1 break-words">{t.message}</span>
            <button
              type="button"
              aria-label="Dismiss notification"
              onClick={() => setToasts((prev) => prev.filter((x) => x.id !== t.id))}
              className="touch-target -my-1 shrink-0 rounded-full px-1 text-base leading-none opacity-70 hover:opacity-100"
            >
              ✕
            </button>
          </div>
        ))}
      </div>
    </>
  )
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
          className="rounded-3xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-800 dark:bg-slate-900"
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
    <div className="rounded-3xl border border-dashed border-slate-300 p-10 text-center dark:border-slate-700">
      <p className="font-semibold text-slate-600 dark:text-slate-300">{title}</p>
      {hint && <p className="mt-1 text-sm text-slate-500">{hint}</p>}
    </div>
  )
}
