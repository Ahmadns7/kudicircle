import { useEffect, useState } from 'react'
import { useI18n } from './i18n'
import { track } from './analytics'

// Floating Telegram widget: optional, dismissible, never blocking.
// Bottom-left so it never collides with the Ask Kudi pill (bottom-right)
// or the mobile bottom nav. Dismissal is remembered for 30 days.
const DISMISS_KEY = 'kc-telegram-widget-dismissed-at'
const DISMISS_MS = 30 * 24 * 60 * 60 * 1000

function dismissedRecently(): boolean {
  try {
    const at = Number(localStorage.getItem(DISMISS_KEY) || 0)
    return at > 0 && Date.now() - at < DISMISS_MS
  } catch {
    return false
  }
}

export default function TelegramWidget() {
  const { lang } = useI18n()
  const ha = lang === 'ha'
  const [hidden, setHidden] = useState(true) // avoid flash before check
  const [open, setOpen] = useState(false)

  useEffect(() => { setHidden(dismissedRecently()) }, [])
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [open])

  if (hidden) return null

  const dismiss = () => {
    try { localStorage.setItem(DISMISS_KEY, String(Date.now())) } catch { /* private mode */ }
    track('telegram_widget_dismiss', { lang, surface: 'floating' })
    setHidden(true)
  }

  const linkCls = 'flex min-h-11 items-center gap-2.5 rounded-2xl border border-slate-200 bg-slate-50 px-3 py-2 text-left transition active:scale-[0.98] dark:border-slate-700 dark:bg-slate-800'

  return (
    <div className="fixed bottom-[calc(6.75rem+env(safe-area-inset-bottom))] left-[max(1rem,env(safe-area-inset-left))] z-40 md:bottom-6 md:left-6">
      {open ? (
        <section
          aria-label={ha ? 'KudiCircle a Telegram' : 'KudiCircle on Telegram'}
          className="sheet-in w-[min(17rem,calc(100vw-2rem))] rounded-3xl border border-slate-200 bg-white p-3 shadow-2xl dark:border-slate-800 dark:bg-slate-900"
        >
          <header className="mb-2 flex items-start gap-2 px-1">
            <span aria-hidden="true" className="grid h-10 w-10 shrink-0 place-items-center rounded-full bg-[#229ED9] text-lg text-white">✈️</span>
            <div className="min-w-0 flex-1">
              <h2 className="text-sm font-extrabold text-slate-900 dark:text-white">
                {ha ? 'KudiCircle a Telegram' : 'KudiCircle on Telegram'}
              </h2>
              <p className="text-xs leading-snug text-slate-500 dark:text-slate-400">
                {ha ? 'Zaɓi ne — ba dole ba ne don amfani da KudiCircle.' : 'Optional — not required to use KudiCircle.'}
              </p>
            </div>
            <button type="button" onClick={() => setOpen(false)}
              aria-label={ha ? 'Rufe' : 'Close'}
              className="-mt-1 -mr-1 flex min-h-11 min-w-11 items-center justify-center rounded-full text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800">✕</button>
          </header>
          <div className="space-y-2">
            <a href="https://t.me/KudiCircleJobs" target="_blank" rel="noopener noreferrer" className={linkCls}
              onClick={() => track('telegram_widget_click', { lang, surface: 'floating', target: 'channel' })}>
              <span aria-hidden="true" className="text-base">📣</span>
              <span className="min-w-0">
                <span className="block truncate text-sm font-bold text-slate-900 dark:text-white">@KudiCircleJobs</span>
                <span className="block text-xs text-slate-500 dark:text-slate-400">{ha ? 'Sanarwar ayyuka da labarai' : 'Job alerts & updates'}</span>
              </span>
            </a>
            <a href="https://t.me/KudiCircleBot" target="_blank" rel="noopener noreferrer" className={linkCls}
              onClick={() => track('telegram_widget_click', { lang, surface: 'floating', target: 'bot_support' })}>
              <span aria-hidden="true" className="text-base">🤖</span>
              <span className="min-w-0">
                <span className="block truncate text-sm font-bold text-slate-900 dark:text-white">@KudiCircleBot</span>
                <span className="block text-xs text-slate-500 dark:text-slate-400">{ha ? 'Taimako /support · EN/Hausa' : 'Support /support · EN/Hausa'}</span>
              </span>
            </a>
          </div>
          <button type="button" onClick={dismiss}
            className="mt-2 min-h-11 w-full rounded-full px-3 text-xs font-semibold text-slate-500 transition hover:bg-slate-100 active:scale-[0.98] dark:text-slate-400 dark:hover:bg-slate-800">
            {ha ? 'Kada a sake nuna min' : "Don't show again"}
          </button>
        </section>
      ) : (
        <div className="flex items-center gap-1">
          <button type="button"
            onClick={() => { setOpen(true); track('telegram_widget_open', { lang, surface: 'floating' }) }}
            aria-label={ha ? 'Buɗe KudiCircle a Telegram' : 'Open KudiCircle on Telegram'}
            aria-expanded={false}
            className="flex min-h-12 items-center gap-2 rounded-full bg-[#229ED9] py-1.5 pr-4 pl-3 font-bold whitespace-nowrap text-white shadow-lg ring-2 ring-white/70 transition active:scale-95">
            <span aria-hidden="true">✈️</span>
            <span>Telegram</span>
          </button>
          <button type="button" onClick={dismiss}
            aria-label={ha ? 'Ɓoye widget na Telegram' : 'Hide Telegram widget'}
            className="flex min-h-11 min-w-11 items-center justify-center rounded-full bg-white/90 text-xs text-slate-500 shadow ring-1 ring-slate-200 transition active:scale-95 dark:bg-slate-900/90 dark:ring-slate-700">✕</button>
        </div>
      )}
    </div>
  )
}
