import { useState } from 'react'
import { api } from './ui'
import { useI18n } from './i18n'

// Translate user content into a local language. Text leaves the
// device only after the user taps Translate and picks a language.
const LANGS = [
  ['ha', 'Hausa'],
  ['yo', 'Yoruba'],
  ['ig', 'Igbo'],
  ['pcm', 'Nigerian Pidgin'],
  ['en', 'English'],
] as const

type Lang = (typeof LANGS)[number][0]

export function TranslateButton({ text, context }: { text: string; context: 'post' | 'job' | 'message' }) {
  const { lang } = useI18n()
  const [open, setOpen] = useState(false)
  const [target, setTarget] = useState<Lang>(() => {
    const saved = localStorage.getItem('kc-translate-lang') as Lang | null
    if (saved && LANGS.some(([code]) => code === saved)) return saved
    return lang === 'ha' ? 'en' : 'ha'
  })
  const [translated, setTranslated] = useState('')
  const [showOriginal, setShowOriginal] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  if (!text?.trim()) return null

  async function run(next: Lang) {
    setTarget(next)
    localStorage.setItem('kc-translate-lang', next)
    setBusy(true)
    setError('')
    try {
      const out = await api<{ translated: string }>('/api/translate', {
        method: 'POST',
        body: JSON.stringify({ text: text.slice(0, 2000), target: next, context }),
      })
      setTranslated(out.translated)
      setShowOriginal(false)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Translation unavailable right now.')
    } finally {
      setBusy(false)
    }
  }

  const label = LANGS.find(([code]) => code === target)?.[1] ?? target

  return (
    <div className="mt-1.5" onClick={(e) => e.stopPropagation()}>
      {!open ? (
        <button
          type="button"
          className="min-h-11 touch-manipulation rounded-full px-2 py-1 text-xs font-bold text-sky-700 hover:underline dark:text-sky-300"
          onClick={() => { setOpen(true); if (!translated) void run(target) }}
          aria-label="Translate this text"
        >
          🌐 Translate
        </button>
      ) : (
        <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Translate to">
          {LANGS.map(([code, name]) => (
            <button
              key={code}
              type="button"
              disabled={busy}
              onClick={() => void run(code)}
              className={`min-h-11 touch-manipulation rounded-full px-3 py-1.5 text-xs font-bold disabled:opacity-50 ${
                target === code && translated
                  ? 'bg-sky-700 text-white'
                  : 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-200'
              }`}
              aria-pressed={target === code && !!translated}
            >
              {name}
            </button>
          ))}
          {busy && <span className="text-xs text-slate-500">Translating…</span>}
        </div>
      )}
      {error && <p className="mt-1 text-xs font-semibold text-red-600 dark:text-red-400" role="alert">{error}</p>}
      {translated && !showOriginal && (
        <div className="mt-2 rounded-xl bg-sky-50 p-3 dark:bg-sky-950/40">
          <p className="whitespace-pre-wrap break-words text-sm leading-relaxed">{translated}</p>
          <p className="mt-1.5 text-[11px] text-slate-500 dark:text-slate-400">
            Machine translation · {label} ·{' '}
            <button type="button" className="min-h-11 touch-manipulation font-bold text-sky-700 hover:underline dark:text-sky-300" onClick={() => setShowOriginal(true)}>
              Show original
            </button>
          </p>
        </div>
      )}
      {translated && showOriginal && (
        <button
          type="button"
          className="mt-1 min-h-11 touch-manipulation px-2 py-1 text-xs font-bold text-sky-700 hover:underline dark:text-sky-300"
          onClick={() => setShowOriginal(false)}
        >
          Show {label} translation
        </button>
      )}
    </div>
  )
}
