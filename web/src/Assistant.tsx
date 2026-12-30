import { useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { api } from './ui'
import { useI18n } from './i18n'
import { VoiceInputButton, primeSpeech, speakText, stopSpeaking } from './voice'

type Msg = { id: number; role: 'user' | 'assistant'; content: string; at: number }

/** Kudi's face — MercuReal portrait, cropped circular (see public/icons). */
const KUDI_AVATAR = '/icons/kudi-avatar.svg'

function KudiAvatar({ className = 'h-10 w-10' }: { className?: string }) {
  return (
    <img
      src={KUDI_AVATAR}
      alt=""
      aria-hidden="true"
      draggable={false}
      className={`${className} shrink-0 select-none rounded-full bg-white object-cover ring-2`}
    />
  )
}

const SUGGESTIONS: Record<string, string[]> = {
  en: ['How does escrow work?', 'My wallet balance', 'My escrow status', 'My proposals', 'What are the fees?', 'Cash out stuck'],
  ha: ['Yaya escrow ke aiki?', 'Balance dina nawa ne?', 'Matsayin escrow dina', 'Proposals dina', 'Menene cajin kuɗi?', 'Cash out ya makale'],
}

// --- Compact safe markdown for dialogue cards ---------------------------
// React elements only, never dangerouslySetInnerHTML, raw HTML stays
// literal text. Supports headings, lists, bold/italic/code, blockquotes,
// rules and links (https, or same-origin paths like /verify). No images.

const LINK_CLS = 'font-semibold text-amber-700 underline decoration-amber-300 underline-offset-2 break-all hover:text-amber-800 dark:text-amber-400 dark:decoration-amber-700'

function safeHref(raw: string): string | null {
  const url = raw.trim()
  // eslint-disable-next-line no-control-regex -- rejecting control chars is the point
  if (!url || /[\s<>"'`\\]/.test(url) || /[\u0000-\u001f\u007f]/.test(url)) return null
  if (/^\/(?!\/)/.test(url)) return url // same-origin path, not protocol-relative
  try {
    const p = new URL(url)
    return p.protocol === 'https:' || p.protocol === 'http:' || p.protocol === 'mailto:' ? url : null
  } catch {
    return null
  }
}

let keySeq = 0
const k = () => `md-${keySeq++}`

function inline(text: string): ReactNode[] {
  const out: ReactNode[] = []
  let buf = ''
  const flush = () => { if (buf) { out.push(buf); buf = '' } }
  let i = 0
  while (i < text.length) {
    const rest = text.slice(i)
    let m: RegExpExecArray | null
    if ((m = /^(`+)([\s\S]*?)\1/.exec(rest))) {
      flush()
      out.push(<code key={k()} className="rounded-md bg-slate-200/70 px-1.5 py-0.5 font-mono text-[0.85em] dark:bg-slate-700/70">{m[2]}</code>)
      i += m[0].length; continue
    }
    if ((m = /^\[([^\]]+)\]\(\s*((?:[^()\s]|\([^()\s]*\))+)\s*\)/.exec(rest))) {
      const href = safeHref(m[2])
      flush()
      out.push(href
        ? <a key={k()} href={href} {...(href.startsWith('/') ? {} : { target: '_blank', rel: 'noopener noreferrer nofollow' })} className={LINK_CLS}>{inline(m[1])}</a>
        : inline(m[1]))
      i += m[0].length; continue
    }
    if ((m = /^(\*\*|__)(?=\S)([\s\S]*?\S)\1/.exec(rest))) {
      flush()
      out.push(<strong key={k()} className="font-extrabold text-slate-900 dark:text-white">{inline(m[2])}</strong>)
      i += m[0].length; continue
    }
    if ((m = /^\*(?=\S)([^*\n]*?\S)\*/.exec(rest)) ||
        ((m = /^_(?=\S)([^_\n]*?\S)_(?![A-Za-z0-9])/.exec(rest)) && !(i > 0 && /[A-Za-z0-9]/.test(text[i - 1])))) {
      flush()
      out.push(<em key={k()}>{inline(m[1])}</em>)
      i += m[0].length; continue
    }
    if ((m = /^https?:\/\/[^\s<>"']+/.exec(rest))) {
      const trimmed = m[0].replace(/[.,;:!?)\]]+$/, '')
      const href = safeHref(trimmed)
      if (href) {
        flush()
        out.push(<a key={k()} href={href} target="_blank" rel="noopener noreferrer nofollow" className={LINK_CLS}>{trimmed.replace(/^https?:\/\//, '')}</a>)
        i += trimmed.length; continue
      }
    }
    buf += text[i]; i += 1
  }
  flush()
  return out
}

function ChatMarkdown({ text }: { text: string }) {
  const lines = text.replace(/\r\n?/g, '\n').split('\n')
  const blocks: ReactNode[] = []
  let i = 0
  const listRe = /^\s*(?:[-*+]|(\d{1,9})[.)])\s+(.*)$/
  while (i < lines.length) {
    const line = lines[i]
    if (!line.trim()) { i += 1; continue }
    let m: RegExpExecArray | null
    if ((m = /^(#{1,6})\s+(.*?)\s*#*\s*$/.exec(line))) {
      blocks.push(<h3 key={k()} className="mt-3 text-[15px] font-extrabold text-slate-900 first:mt-0 dark:text-white">{inline(m[2])}</h3>)
      i += 1; continue
    }
    if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
      blocks.push(<hr key={k()} className="my-3 border-slate-200 dark:border-slate-700" />)
      i += 1; continue
    }
    if (/^\s*>/.test(line)) {
      const inner: string[] = []
      while (i < lines.length && /^\s*>/.test(lines[i])) { inner.push(lines[i].replace(/^\s*>\s?/, '')); i += 1 }
      blocks.push(
        <blockquote key={k()} className="my-2 rounded-r-xl border-l-4 border-amber-400 bg-amber-50/70 py-1.5 pr-3 pl-3 dark:bg-amber-950/30">
          <ChatMarkdown text={inner.join('\n')} />
        </blockquote>,
      )
      continue
    }
    if (listRe.test(line)) {
      const ordered = /^\s*\d/.test(line)
      const items: string[] = []
      while (i < lines.length && listRe.test(lines[i]) && /^\s*\d/.test(lines[i]) === ordered) {
        items.push(listRe.exec(lines[i])![2]); i += 1
      }
      const cls = ordered
        ? 'my-2 list-decimal space-y-1.5 pl-5 marker:font-bold marker:text-amber-600'
        : 'my-2 space-y-1.5'
      blocks.push(ordered
        ? <ol key={k()} className={cls}>{items.map((it) => <li key={k()} className="leading-relaxed">{inline(it)}</li>)}</ol>
        : <ul key={k()} className={cls}>{items.map((it) => (
            <li key={k()} className="flex gap-2 leading-relaxed">
              <span aria-hidden="true" className="mt-[0.55em] h-1.5 w-1.5 shrink-0 rounded-full bg-amber-500" />
              <span className="min-w-0">{inline(it)}</span>
            </li>))}</ul>)
      continue
    }
    const para = [line.trim()]
    i += 1
    while (i < lines.length && lines[i].trim() && !/^(#{1,6})\s/.test(lines[i]) && !listRe.test(lines[i]) && !/^\s*>/.test(lines[i])) {
      para.push(lines[i].trim()); i += 1
    }
    blocks.push(
      <p key={k()} className="my-2 leading-relaxed first:mt-0 last:mb-0">
        {para.map((part, idx) => <span key={idx}>{idx > 0 && <br />}{inline(part)}</span>)}
      </p>,
    )
  }
  return <div className="min-w-0 break-words">{blocks}</div>
}

function timeLabel(at: number, ha: boolean): string {
  return new Date(at).toLocaleTimeString(ha ? 'ha-NG' : 'en-NG', { hour: 'numeric', minute: '2-digit' })
}

async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'; ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    let ok = false
    try { ok = document.execCommand('copy') } catch { ok = false }
    ta.remove()
    return ok
  }
}

/** Kudi — in-site AI help assistant. Mobile bottom-sheet, desktop panel.
 *  Answers are grounded server-side in the KudiCircle knowledge base;
 *  no account actions, money is . */
export default function AssistantWidget() {
  const { lang } = useI18n()
  const [open, setOpen] = useState(false)
  const [msgs, setMsgs] = useState<Msg[]>([])
  const [input, setInput] = useState('')
  const [busy, setBusy] = useState(false)
  const [copiedId, setCopiedId] = useState<number | null>(null)
  const [speakingId, setSpeakingId] = useState<number | null>(null)
  const [suggestions, setSuggestions] = useState<string[]>(SUGGESTIONS[lang] ?? SUGGESTIONS.en)
  const scrollRef = useRef<HTMLDivElement>(null)
  const idRef = useRef(1)
  const ha = lang === 'ha'

  useEffect(() => { setSuggestions(SUGGESTIONS[lang] ?? SUGGESTIONS.en) }, [lang])
  useEffect(() => {
    const el = scrollRef.current; if (el) requestAnimationFrame(() => el.scrollTo({ top: el.scrollHeight, behavior: 'auto' }))
  }, [msgs, busy, open])
  useEffect(() => () => stopSpeaking(), [])
  useEffect(() => {
    if (!open) { stopSpeaking(); setSpeakingId(null); return }
    primeSpeech()
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('keydown', onKey)
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => { document.removeEventListener('keydown', onKey); document.body.style.overflow = prevOverflow }
  }, [open])

  async function ask(text: string) {
    const q = text.trim()
    if (!q || busy) return
    setInput('')
    const history = msgs.slice(-6).map(({ role, content }) => ({ role, content }))
    setMsgs((m) => [...m, { id: idRef.current++, role: 'user', content: q, at: Date.now() }])
    setBusy(true)
    try {
      // Signed-in support agent first (own-account read-only tools +
      // tickets); raw fetch so a guest 401 falls back to public FAQ
      // without firing the global unauthorized handler.
      type SupportRes = { answer: string; suggestions?: string[]; ticketId?: number }
      let res: SupportRes | null = null
      try {
        const r = await fetch('/api/support/chat', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ message: q, lang, history }),
        })
        if (r.ok) res = (await r.json()) as SupportRes
      } catch { /* fall through to public assistant */ }
      if (!res) {
        res = await api<SupportRes>('/api/assistant/chat', {
          method: 'POST',
          body: JSON.stringify({ message: q, lang, history }),
        })
      }
      const content = res.ticketId ? `${res.answer}\n\n🎫 Ticket #${res.ticketId}` : res.answer
      setMsgs((m) => [...m, { id: idRef.current++, role: 'assistant', content, at: Date.now() }])
      if (res.suggestions?.length) setSuggestions(res.suggestions)
    } catch {
      setMsgs((m) => [...m, {
        id: idRef.current++,
        role: 'assistant',
        at: Date.now(),
        content: ha
          ? 'Yi haƙuri, ban iya amsawa yanzu ba. Gwada sake ko yi amfani da **More → Feedback**.'
          : 'Sorry, I could not answer just now. Try again, or use **More → Feedback** to reach the admin team.',
      }])
    } finally {
      setBusy(false)
    }
  }

  async function onCopy(m: Msg) {
    if (await copyText(m.content)) {
      setCopiedId(m.id)
      window.setTimeout(() => setCopiedId((c) => (c === m.id ? null : c)), 2000)
    }
  }

  const greeting = ha
    ? 'Sannu! Ni **Kudi** ne, mataimakin AI na KudiCircle.\n\nTambaye ni game da:\n- Escrow da kuɗaɗe\n- Wallet/escrow/jobs ɗinka (idan ka shiga)\n- Matsalar kuɗi — zan buɗe ticket ga admin'
    : 'Sannu! I\'m **Kudi**, KudiCircle\'s AI support assistant.\n\nAsk me about:\n- Escrow and fees\n- Your wallet/escrow/jobs (signed in, read-only)\n- Money problems — I\'ll open a ticket for the admin'

  const assistantCard = (m: Msg) => (
    <div key={m.id} className="msg-in flex items-start gap-2.5">
      <KudiAvatar className="mt-1 h-9 w-9 ring-amber-500/60" />
      <article className="min-w-0 max-w-[86%] flex-1 rounded-3xl rounded-tl-md border border-slate-200/80 bg-slate-50 px-4 py-3 text-sm text-slate-800 shadow-sm dark:border-slate-700/60 dark:bg-slate-800/80 dark:text-slate-100">
        <header className="mb-1.5 flex items-baseline gap-2">
          <span className="font-extrabold text-slate-900 dark:text-white">Kudi</span>
          <time className="text-[11px] text-slate-500 dark:text-slate-400" dateTime={new Date(m.at).toISOString()}>{timeLabel(m.at, ha)}</time>
        </header>
        <ChatMarkdown text={m.content} />
        <footer className="mt-2.5 flex justify-end gap-1 border-t border-slate-200/70 pt-2 dark:border-slate-700/60">
          <button type="button" aria-pressed={speakingId === m.id}
            onClick={() => {
              if (speakingId === m.id) { stopSpeaking(); setSpeakingId(null); return }
              setSpeakingId(m.id)
              speakText(m.content, lang, {
                onEnd: () => setSpeakingId((cur) => (cur === m.id ? null : cur)),
                onError: () => setSpeakingId((cur) => (cur === m.id ? null : cur)),
              })
            }}
            aria-label={speakingId === m.id
              ? (ha ? 'Tsayar da murya' : 'Stop voice')
              : (ha ? 'Saurari amsar Kudi' : "Listen to Kudi's answer")}
            className="flex min-h-11 items-center gap-1.5 rounded-full px-3 py-1 text-xs font-semibold text-slate-500 transition hover:bg-slate-200/60 hover:text-slate-700 active:scale-95 dark:text-slate-400 dark:hover:bg-slate-700/60 dark:hover:text-slate-200">
            <span aria-hidden="true">{speakingId === m.id ? '⏹' : '🔊'}</span>
            {speakingId === m.id ? (ha ? 'Ana sauraro…' : 'Playing…') : (ha ? 'Saurara' : 'Listen')}
          </button>
          <button type="button" onClick={() => { stopSpeaking(); setSpeakingId(null) }}
            aria-label={ha ? 'Tsayar da murya' : 'Stop voice'}
            className="flex min-h-11 items-center gap-1.5 rounded-full px-3 py-1 text-xs font-semibold text-slate-500 transition hover:bg-slate-200/60 hover:text-slate-700 active:scale-95 dark:text-slate-400 dark:hover:bg-slate-700/60 dark:hover:text-slate-200">
            <span aria-hidden="true">⏹</span>{ha ? 'Tsayar' : 'Stop'}
          </button>
          <button
            type="button"
            onClick={() => onCopy(m)}
            aria-label={ha ? 'Kwafi amsar Kudi' : 'Copy Kudi\'s answer'}
            className="flex min-h-11 items-center gap-1.5 rounded-full px-3 py-1 text-xs font-semibold text-slate-500 transition hover:bg-slate-200/60 hover:text-slate-700 active:scale-95 dark:text-slate-400 dark:hover:bg-slate-700/60 dark:hover:text-slate-200"
          >
            <span aria-hidden="true">{copiedId === m.id ? '✓' : '⧉'}</span>
            {copiedId === m.id ? (ha ? 'An kwafa' : 'Copied') : (ha ? 'Kwafi' : 'Copy')}
          </button>
        </footer>
      </article>
    </div>
  )

  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        aria-label={ha ? 'Tambayi Kudi, mataimakin KudiCircle' : 'Ask Kudi, the KudiCircle assistant'}
        className="fixed right-[max(1rem,env(safe-area-inset-right))] bottom-[calc(6.75rem+env(safe-area-inset-bottom))] z-40 flex min-h-12 items-center gap-2 rounded-full bg-amber-700 py-1.5 pr-4 pl-1.5 font-bold whitespace-nowrap text-white shadow-lg ring-2 ring-white/70 transition active:scale-95 md:right-6 md:bottom-6"
      >
        <KudiAvatar className="h-10 w-10 ring-white/80" />
        <span>{ha ? 'Tambayi Kudi' : 'Ask Kudi'}</span>
      </button>
      {open && createPortal(
        <div className="fixed inset-0 z-50 flex items-end justify-center bg-black/50 sm:items-end sm:justify-end sm:bg-transparent sm:p-4" role="dialog" aria-modal="true" aria-label="Kudi assistant">
          <button type="button" aria-hidden="true" tabIndex={-1} className="absolute inset-0 sm:hidden" onClick={() => setOpen(false)} />
          <div className="sheet-in relative flex max-h-[92dvh] w-full flex-col overflow-hidden rounded-t-3xl border border-slate-200 bg-white pb-[env(safe-area-inset-bottom)] shadow-2xl sm:h-[36rem] sm:max-h-[calc(100dvh-2rem)] sm:w-[26rem] sm:rounded-3xl dark:border-slate-800 dark:bg-slate-900">
            <header className="flex items-center gap-3 border-b border-slate-200 bg-gradient-to-r from-amber-50 to-transparent px-4 py-3 dark:border-slate-800 dark:from-amber-950/40">
              <span className="relative shrink-0">
                <KudiAvatar className="h-12 w-12 ring-amber-500/70" />
                <span aria-hidden="true" className="absolute right-0 bottom-0 h-3 w-3 rounded-full bg-emerald-500 ring-2 ring-white dark:ring-slate-900" />
              </span>
              <div className="min-w-0 flex-1">
                <h2 className="font-extrabold text-slate-900 dark:text-white">Kudi</h2>
                <p className="text-xs leading-snug break-words text-slate-500 dark:text-slate-400">
                  {busy
                    ? (ha ? 'Yana tunani…' : 'Thinking…')
                    : (ha ? 'Mataimakin KudiCircle · karatu kawai' : 'KudiCircle assistant · read-only')}
                </p>
              </div>
              <button type="button" onClick={() => setOpen(false)} aria-label="Close assistant"
                className="flex min-h-11 min-w-11 items-center justify-center rounded-full text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800">✕</button>
            </header>
            <div ref={scrollRef} className="min-h-0 flex-1 scroll-pt-4 space-y-4 overflow-y-auto bg-slate-50/60 px-3.5 py-4 dark:bg-slate-950/40">
              {msgs.length === 0 && assistantCard({ id: 0, role: 'assistant', content: greeting, at: Date.now() })}
              {msgs.map((m) => m.role === 'assistant' ? assistantCard(m) : (
                <div key={m.id} className="msg-in flex scroll-mt-4 flex-col items-end">
                  <div className="max-w-[85%] rounded-3xl rounded-br-md bg-amber-700 px-4 py-2.5 text-sm break-words whitespace-pre-wrap text-white shadow-sm">
                    {m.content}
                  </div>
                  <time className="mt-1 pr-1 text-[11px] text-slate-500 dark:text-slate-400" dateTime={new Date(m.at).toISOString()}>
                    {ha ? 'Kai' : 'You'} · {timeLabel(m.at, ha)}
                  </time>
                </div>
              ))}
              {busy && (
                <div className="msg-in flex items-start gap-2.5" aria-live="polite">
                  <KudiAvatar className="mt-1 h-9 w-9 animate-pulse ring-amber-500/60" />
                  <div className="rounded-3xl rounded-tl-md border border-slate-200/80 bg-slate-50 px-4 py-3 shadow-sm dark:border-slate-700/60 dark:bg-slate-800/80">
                    <p className="mb-1 text-sm font-extrabold text-slate-900 dark:text-white">Kudi</p>
                    <p className="flex items-center gap-2 text-sm text-slate-500 dark:text-slate-500 dark:text-slate-400">
                      {ha ? 'Kudi yana tunani…' : 'Kudi is thinking…'}
                      <span aria-hidden="true" className="flex gap-1">
                        <span className="h-2 w-2 animate-bounce rounded-full bg-amber-500 [animation-delay:0ms]" />
                        <span className="h-2 w-2 animate-bounce rounded-full bg-amber-500 [animation-delay:150ms]" />
                        <span className="h-2 w-2 animate-bounce rounded-full bg-amber-500 [animation-delay:300ms]" />
                      </span>
                    </p>
                  </div>
                </div>
              )}
              {!busy && (
                <div className="pt-1 pl-11">
                  <p className="mb-2 text-[11px] font-bold tracking-wide text-slate-400 uppercase">
                    {msgs.length === 0 ? (ha ? 'Tambayoyi masu sauri' : 'Quick questions') : (ha ? 'Tambayoyi na gaba' : 'Suggested follow-ups')}
                  </p>
                  <div className="flex flex-wrap gap-1.5">
                    {suggestions.map((s) => (
                      <button key={s} type="button" onClick={() => ask(s)}
                        className="min-h-11 rounded-full border border-amber-300 bg-white px-3.5 py-1.5 text-left text-xs font-semibold text-amber-800 shadow-sm transition active:scale-95 dark:border-amber-800 dark:bg-slate-900 dark:text-amber-200">
                        {s}
                      </button>
                    ))}
                  </div>
                </div>
              )}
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
              <VoiceInputButton lang={lang} onText={(text) => setInput((prev) => (prev ? prev + ' ' : '') + text)} />
              <button type="submit" disabled={busy || !input.trim()}
                className="min-h-11 shrink-0 rounded-full bg-amber-700 px-5 py-2.5 font-bold text-white transition active:scale-95 disabled:opacity-50">
                {ha ? 'Aika' : 'Send'}
              </button>
            </form>
            <p className="px-4 pb-3 text-center text-[11px] text-slate-500 dark:text-slate-400">
              {ha ? 'Kudi mataimakin AI ne, na iya yin kuskure. Ba ya motsa kuɗi ko neman password/OTP.' : 'Kudi is an AI assistant and can make mistakes. It never moves money or asks for passwords/OTPs.'}
            </p>
          </div>
        </div>,
        document.body,
      )}
    </>
  )
}
