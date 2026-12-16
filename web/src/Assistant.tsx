import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { api } from './ui'
import { useI18n } from './i18n'

type Msg = { role: 'user' | 'assistant'; content: string }

const SUGGESTIONS: Record<string, string[]> = {
  en: ['How does escrow work?', 'What are the fees?', 'How do I verify a transaction?', 'How do I earn badges?', 'How do I hire a freelancer?', 'Is the money real?'],
  ha: ['Yaya escrow ke aiki?', 'Menene cajin kuɗi?', 'Yaya zan tabbatar da mu\'amala?', 'Yaya zan samu badges?', 'Yaya zan ɗauki freelancer?', 'Kuɗin na gaske ne?'],
}

/** Kudi — in-site AI help assistant. Mobile bottom-sheet, desktop panel.
 *  Answers are grounded server-side in the KudiCircle knowledge base;
 *  no account actions, money is test mode. */
export default function AssistantWidget() {
  const { lang } = useI18n()
  const [open, setOpen] = useState(false)
  const [msgs, setMsgs] = useState<Msg[]>([])
  const [input, setInput] = useState('')
  const [busy, setBusy] = useState(false)
  const [suggestions, setSuggestions] = useState<string[]>(SUGGESTIONS[lang] ?? SUGGESTIONS.en)
  const scrollRef = useRef<HTMLDivElement>(null)
  const ha = lang === 'ha'

  useEffect(() => { setSuggestions(SUGGESTIONS[lang] ?? SUGGESTIONS.en) }, [lang])
  useEffect(() => {
    scrollRef.current?.scrollTo({ top: scrollRef.current.scrollHeight, behavior: 'smooth' })
  }, [msgs, busy, open])
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [open])

  async function ask(text: string) {
    const q = text.trim()
    if (!q || busy) return
    setInput('')
    const history = msgs.slice(-6)
    setMsgs((m) => [...m, { role: 'user', content: q }])
    setBusy(true)
    try {
      const res = await api<{ answer: string; suggestions?: string[] }>('/api/assistant/chat', {
        method: 'POST',
        body: JSON.stringify({ message: q, lang, history }),
      })
      setMsgs((m) => [...m, { role: 'assistant', content: res.answer }])
      if (res.suggestions?.length) setSuggestions(res.suggestions)
    } catch {
      setMsgs((m) => [...m, {
        role: 'assistant',
        content: ha
          ? 'Yi haƙuri, ban iya amsawa yanzu ba. Gwada sake ko yi amfani da More → Feedback.'
          : 'Sorry, I could not answer just now. Try again, or use More → Feedback to reach the admin team.',
      }])
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        aria-label={ha ? 'Tambayi Kudi, mataimakin KudiCircle' : 'Ask Kudi, the KudiCircle assistant'}
        className="fixed right-4 bottom-[calc(6.25rem+env(safe-area-inset-bottom))] z-40 flex min-h-12 items-center gap-2 rounded-full bg-amber-600 px-4 py-3 font-bold text-white shadow-lg transition active:scale-95 md:bottom-6"
      >
        <span aria-hidden="true">🤖</span>
        <span className="hidden sm:inline">{ha ? 'Tambayi Kudi' : 'Ask Kudi'}</span>
      </button>
      {open && createPortal(
        <div className="fixed inset-0 z-50 flex items-end justify-center bg-black/50 sm:items-end sm:justify-end sm:bg-transparent sm:p-4" role="dialog" aria-modal="true" aria-label="Kudi assistant">
          <button type="button" aria-label="Close" className="absolute inset-0 sm:hidden" onClick={() => setOpen(false)} />
          <div className="sheet-in relative flex max-h-[92dvh] w-full flex-col overflow-hidden rounded-t-3xl border border-slate-200 bg-white pb-[env(safe-area-inset-bottom)] shadow-2xl sm:h-[34rem] sm:max-h-[calc(100dvh-2rem)] sm:w-96 sm:rounded-3xl dark:border-slate-800 dark:bg-slate-900">
            <header className="flex items-center gap-3 border-b border-slate-200 px-4 py-3 dark:border-slate-800">
              <span aria-hidden="true" className="flex h-10 w-10 items-center justify-center rounded-full bg-amber-100 text-xl dark:bg-amber-950">🤖</span>
              <div className="min-w-0 flex-1">
                <h2 className="font-extrabold text-slate-900 dark:text-white">Kudi</h2>
                <p className="truncate text-xs text-slate-500 dark:text-slate-400">
                  {ha ? 'Mataimakin KudiCircle · kuɗi test mode ne' : 'KudiCircle assistant · money is test mode'}
                </p>
              </div>
              <button type="button" onClick={() => setOpen(false)} aria-label="Close assistant"
                className="flex min-h-11 min-w-11 items-center justify-center rounded-full text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800">✕</button>
            </header>
            <div ref={scrollRef} className="min-h-48 flex-1 space-y-3 overflow-y-auto px-4 py-3">
              {msgs.length === 0 && (
                <div className="rounded-2xl bg-slate-100 px-4 py-3 text-sm text-slate-800 dark:bg-slate-800 dark:text-slate-100">
                  {ha
                    ? 'Sannu! Ni Kudi ne. Tambaye ni game da escrow, kuɗaɗe, badges, ayyuka, ƙungiyoyi ko tabbatar da mu\'amala.'
                    : 'Sannu! I\'m Kudi. Ask me about escrow, fees, badges, jobs, groups or verifying a transaction.'}
                </div>
              )}
              {msgs.map((m, i) => (
                <div key={i} className={m.role === 'user' ? 'flex justify-end' : 'flex justify-start'}>
                  <div className={`max-w-[85%] whitespace-pre-wrap break-words rounded-2xl px-4 py-2.5 text-sm ${
                    m.role === 'user'
                      ? 'bg-amber-600 text-white'
                      : 'bg-slate-100 text-slate-800 dark:bg-slate-800 dark:text-slate-100'}`}>
                    {m.content}
                  </div>
                </div>
              ))}
              {busy && <p className="text-sm text-slate-500" aria-live="polite">{ha ? 'Kudi yana tunani…' : 'Kudi is thinking…'}</p>}
              <div className="flex flex-wrap gap-1.5 pt-1">
                {suggestions.map((s) => (
                  <button key={s} type="button" disabled={busy} onClick={() => ask(s)}
                    className="min-h-11 rounded-full border border-amber-300 px-3 py-1.5 text-xs font-semibold text-amber-800 transition active:scale-95 disabled:opacity-50 dark:border-amber-800 dark:text-amber-200">
                    {s}
                  </button>
                ))}
              </div>
            </div>
            <form
              className="flex items-end gap-2 border-t border-slate-200 px-3 py-3 dark:border-slate-800"
              onSubmit={(e) => { e.preventDefault(); ask(input) }}
            >
              <input
                value={input}
                onChange={(e) => setInput(e.target.value)}
                maxLength={500}
                enterKeyHint="send"
                aria-label={ha ? 'Rubuta tambayarka' : 'Type your question'}
                placeholder={ha ? 'Tambayi Kudi…' : 'Ask Kudi…'}
                className="min-h-11 min-w-0 flex-1 rounded-full border border-slate-300 bg-white px-4 py-2.5 text-base text-slate-900 outline-none focus:border-amber-500 focus:ring-4 focus:ring-amber-500/10 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100"
              />
              <button type="submit" disabled={busy || !input.trim()}
                className="min-h-11 shrink-0 rounded-full bg-amber-600 px-5 py-2.5 font-bold text-white transition active:scale-95 disabled:opacity-50">
                {ha ? 'Aika' : 'Send'}
              </button>
            </form>
            <p className="px-4 pb-3 text-center text-[11px] text-slate-400">
              {ha ? 'Kudi na iya yin kuskure. Ba ya shiga asusu ko motsa kuɗi.' : 'Kudi can make mistakes. It cannot access accounts or move money.'}
            </p>
          </div>
        </div>,
        document.body,
      )}
    </>
  )
}
