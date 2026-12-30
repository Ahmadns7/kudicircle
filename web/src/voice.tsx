// Ask Kudi voice (EN/Hausa TTS + STT) and self-hosted client error
// reporting. Kept in a small module so main/Assistant don't pull the
// whole Autopilot chunk into the initial bundle.
import { useEffect, useRef, useState } from 'react'
import { chip, toast } from './ui'
import type { Language } from './i18n'

const L = (lang: Language, en: string, ha: string) => (lang === 'ha' ? ha : en)


export type SpeakCallbacks = {
  onStart?: () => void
  onEnd?: () => void
  onError?: () => void
}

/** Strip markdown/links/emoji so TTS reads words, not symbols. */
export function cleanForSpeech(text: string): string {
  return text
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/https?:\/\/\S+/g, '')
    .replace(/₦\s?/g, 'naira ')
    .replace(/[*#`>_~|]/g, ' ')
    .replace(/^\s*[-•]\s+/gm, '')
    .replace(/[\u{1F000}-\u{1FAFF}\u{2600}-\u{27BF}\u{FE0F}]/gu, ' ')
    .replace(/\s+/g, ' ')
    .trim()
}

/**
 * Android Chrome silently drops / truncates one long utterance, so
 * queue sentence-sized chunks (<=160 chars) instead.
 */
export function chunkForSpeech(text: string, max = 160): string[] {
  const sentences = text.match(/[^.!?…]+[.!?…]+["')\]]*\s*|[^.!?…]+$/g) ?? [text]
  const chunks: string[] = []
  let cur = ''
  const push = () => { if (cur.trim()) chunks.push(cur.trim()); cur = '' }
  for (const raw of sentences) {
    let s = raw.trim()
    while (s.length > max) {
      const cut = s.lastIndexOf(' ', max)
      const head = s.slice(0, cut > 40 ? cut : max).trim()
      if (cur && cur.length + head.length + 1 > max) push()
      cur = cur ? `${cur} ${head}` : head
      push()
      s = s.slice(head.length).trim()
    }
    if (!s) continue
    if (cur && cur.length + s.length + 1 > max) push()
    cur = cur ? `${cur} ${s}` : s
  }
  push()
  return chunks
}

// Keep utterance objects referenced until they end: Chrome can GC a
// queued utterance and then never speak it.
let activeUtterances: SpeechSynthesisUtterance[] = []
let speakGeneration = 0
let keepAlive: number | undefined

function clearKeepAlive() {
  if (keepAlive !== undefined) { window.clearInterval(keepAlive); keepAlive = undefined }
}

/**
 * Warm up the voice list. Android Chrome often returns [] from
 * getVoices() until voiceschanged fires; call this from a tap
 * (e.g. opening Ask Kudi) so Listen has voices ready.
 */
export function primeSpeech(): void {
  if (typeof window === 'undefined' || !('speechSynthesis' in window)) return
  try {
    window.speechSynthesis.getVoices()
    window.speechSynthesis.addEventListener?.('voiceschanged', () => {
      try { window.speechSynthesis.getVoices() } catch { /* ignore */ }
    }, { once: true })
  } catch { /* unsupported */ }
}

function pickVoice(lang: Language, fallback: boolean): { voice?: SpeechSynthesisVoice; langTag: string } {
  const voices = window.speechSynthesis.getVoices()
  const wanted = fallback ? 'en' : (lang === 'ha' ? 'ha' : 'en')
  const exact = fallback ? 'en-us' : (lang === 'ha' ? 'ha-ng' : 'en-ng')
  const voice = voices.find((v) => v.lang.toLowerCase().replace('_', '-') === exact)
    ?? voices.find((v) => v.lang.toLowerCase().startsWith(wanted))
    // Hausa with no Hausa voice, or English with no English voice:
    // use any English/default voice rather than a lang tag Android
    // rejects as language-unavailable (silent failure).
    ?? voices.find((v) => v.lang.toLowerCase().startsWith('en'))
    ?? voices.find((v) => v.default)
    ?? voices[0]
  // Match the utterance lang to the actual voice; a mismatch
  // (en-NG/ha-NG with no such voice) is silently dropped on Android.
  const langTag = voice?.lang || (fallback || lang === 'en' ? 'en-US' : 'ha-NG')
  return { voice, langTag }
}

/**
 * Speak text aloud (EN/Hausa). Fixes Android Chrome silent failures:
 * no cancel()-then-speak() in the same tick, sentence chunks, voice
 * lang matching, one automatic fallback retry, and visible errors.
 */
export function speakText(text: string, lang: Language = 'en', cb: SpeakCallbacks = {}): void {
  const clean = cleanForSpeech(text)
  if (typeof window === 'undefined' || !('speechSynthesis' in window)) {
    toast(L(lang, 'Audio is not supported on this browser — you can read the answer instead.',
      'Browser ɗinka ba ya goyon bayan sauti — za ka iya karanta amsar.'), 'error')
    cb.onError?.()
    return
  }
  if (!clean) { cb.onError?.(); return }
  const synth = window.speechSynthesis
  const generation = ++speakGeneration
  const chunks = chunkForSpeech(clean)
  let started = false
  let finished = false
  let retried = false

  const finish = (ok: boolean) => {
    if (finished || generation !== speakGeneration) return
    finished = true
    clearKeepAlive()
    activeUtterances = []
    if (ok) cb.onEnd?.()
    else {
      toast(L(lang,
        'Audio could not play. Check your volume, then tap Listen again. If it keeps failing, install/enable a text-to-speech voice in your phone Settings → Accessibility → Text-to-speech.',
        'Sauti bai yi aiki ba. Duba ƙarar sauti, sannan sake danna Saurara. Idan ya ci gaba, kunna murya a Settings → Accessibility → Text-to-speech.'), 'error')
      cb.onError?.()
    }
  }

  const enqueue = (fallback: boolean) => {
    if (generation !== speakGeneration) return
    const { voice, langTag } = pickVoice(lang, fallback)
    let remaining = chunks.length
    activeUtterances = chunks.map((chunk) => {
      const u = new SpeechSynthesisUtterance(chunk)
      u.rate = 0.95
      u.pitch = 1
      u.volume = 1
      u.lang = langTag
      if (voice) u.voice = voice
      u.onstart = () => {
        if (generation !== speakGeneration || started) return
        started = true
        cb.onStart?.()
        // Android sometimes leaves the queue paused; nudge it.
        clearKeepAlive()
        keepAlive = window.setInterval(() => {
          try { if (synth.paused) synth.resume() } catch { /* ignore */ }
        }, 5000)
      }
      u.onend = () => {
        remaining -= 1
        if (remaining <= 0) finish(true)
      }
      u.onerror = (e) => {
        if (generation !== speakGeneration) return
        if (e.error === 'interrupted' || e.error === 'canceled') return
        // First-chunk language/voice failure: retry once on the
        // English/default voice before giving up visibly.
        if (!started && !retried) {
          retried = true
          try { synth.cancel() } catch { /* ignore */ }
          window.setTimeout(() => enqueue(true), 150)
          return
        }
        finish(false)
      }
      return u
    })
    try {
      if (synth.paused) synth.resume()
      for (const u of activeUtterances) synth.speak(u)
    } catch {
      finish(false)
      return
    }
    // Watchdog: if nothing started and nothing is speaking, the
    // utterance was silently dropped — retry once, then tell the user.
    window.setTimeout(() => {
      if (generation !== speakGeneration || started || finished) return
      if (synth.speaking || synth.pending) return
      if (!retried) {
        retried = true
        enqueue(true)
      } else {
        finish(false)
      }
    }, 1800)
  }

  try {
    if (synth.speaking || synth.pending) {
      // cancel() + speak() in the same tick drops the new utterance
      // on Android Chrome; give the engine a beat (still inside the
      // tap's user-activation window).
      synth.cancel()
      window.setTimeout(() => enqueue(false), 150)
    } else {
      enqueue(false)
    }
  } catch {
    finish(false)
  }
}

export function stopSpeaking(): void {
  speakGeneration += 1
  clearKeepAlive()
  activeUtterances = []
  try { window.speechSynthesis?.cancel() } catch { /* unsupported */ }
}

type SpeechRecognitionLike = {
  lang: string; interimResults: boolean; continuous: boolean; maxAlternatives: number
  onresult: ((e: { results: ArrayLike<ArrayLike<{ transcript: string }> & { isFinal: boolean }> }) => void) | null
  onerror: ((e: { error: string }) => void) | null
  onend: (() => void) | null
  start: () => void; stop: () => void; abort: () => void
}
function speechRecognitionCtor(): (new () => SpeechRecognitionLike) | null {
  if (typeof window === 'undefined') return null
  const w = window as unknown as {
    SpeechRecognition?: new () => SpeechRecognitionLike
    webkitSpeechRecognition?: new () => SpeechRecognitionLike
  }
  return w.SpeechRecognition ?? w.webkitSpeechRecognition ?? null
}

/** Mic button for Ask Kudi. Renders nothing where speech input is unsupported. */
export function VoiceInputButton({ lang = 'en', onText, className }: {
  lang?: Language
  onText: (text: string) => void
  className?: string
}) {
  const [listening, setListening] = useState(false)
  const recRef = useRef<SpeechRecognitionLike | null>(null)
  const supported = speechRecognitionCtor() !== null

  useEffect(() => () => {
    try { recRef.current?.abort() } catch { /* already stopped */ }
    recRef.current = null
  }, [])

  if (!supported) return null

  const toggle = () => {
    if (listening) {
      try { recRef.current?.stop() } catch { /* already stopped */ }
      return
    }
    const Ctor = speechRecognitionCtor()
    if (!Ctor) return
    const rec = new Ctor()
    rec.lang = lang === 'ha' ? 'ha-NG' : 'en-NG'
    rec.interimResults = false
    rec.continuous = false
    rec.maxAlternatives = 1
    rec.onresult = (e) => {
      let finalText = ''
      for (let i = 0; i < e.results.length; i++) {
        if (e.results[i].isFinal) finalText += e.results[i][0]?.transcript ?? ''
      }
      if (finalText.trim()) onText(finalText.trim())
    }
    rec.onerror = (e) => {
      setListening(false)
      if (e.error === 'not-allowed' || e.error === 'service-not-allowed') {
        toast(L(lang, 'Microphone permission was denied — allow it in your browser to use voice input.',
          'An ƙi izinin makirufo — ka ba da izini a browser ɗinka don amfani da murya.'), 'error')
      } else if (e.error === 'no-speech') {
        toast(L(lang, 'I did not hear anything — try again closer to the microphone.',
          'Ban ji komai ba — sake gwadawa kusa da makirufo.'), 'info')
      } else if (e.error !== 'aborted') {
        toast(L(lang, 'Voice input failed — you can type instead.',
          'Shigar da murya ya kasa — za ka iya rubutawa.'), 'error')
      }
    }
    rec.onend = () => { setListening(false); recRef.current = null }
    recRef.current = rec
    try {
      rec.start()
      setListening(true)
    } catch {
      recRef.current = null
      toast(L(lang, 'Voice input could not start.', 'Ba a iya fara shigar da murya ba.'), 'error')
    }
  }

  return (
    <button type="button" onClick={toggle} aria-pressed={listening}
      aria-label={listening
        ? L(lang, 'Stop voice input', 'Tsayar da shigar da murya')
        : L(lang, 'Ask with your voice', 'Tambaya da muryarka')}
      className={className ?? `${chip} ${listening ? '!bg-red-100 !text-red-700 dark:!bg-red-950 dark:!text-red-300' : ''}`}>
      <span aria-hidden="true">{listening ? '⏹' : '🎤'}</span>
      <span className="ml-1.5">{listening
        ? L(lang, 'Listening… tap to stop', 'Ana sauraro… danna don tsayawa')
        : L(lang, 'Voice', 'Murya')}</span>
    </button>
  )
}

// --- Client error reporting ------------------------------------------------

let errorReportingInstalled = false
const reportedKeys = new Map<string, number>()
let reportCount = 0
let lastReportAt = 0
const MAX_REPORTS_PER_SESSION = 20
const DEDUPE_WINDOW_MS = 60000
const MIN_REPORT_GAP_MS = 2000

function scrub(value: string, max: number): string {
  // Strip query strings (may carry tokens) before anything leaves.
  return value.replace(/\?[^\s)'"<>]*/g, '').slice(0, max)
}

function reportClientError(kind: 'error' | 'unhandledrejection', message: string, stack?: string) {
  if (reportCount >= MAX_REPORTS_PER_SESSION) return
  const cleanMessage = scrub(message || 'Unknown error', 500)
  if (!cleanMessage || cleanMessage.includes('/api/client-errors')) return
  const path = window.location.pathname
  const key = `${kind}|${path}|${cleanMessage}`
  const now = Date.now()
  const last = reportedKeys.get(key) ?? 0
  if (now - last < DEDUPE_WINDOW_MS) return
  if (now - lastReportAt < MIN_REPORT_GAP_MS && reportCount > 0) return
  reportedKeys.set(key, now)
  if (reportedKeys.size > 100) {
    for (const [k, at] of reportedKeys) if (now - at >= DEDUPE_WINDOW_MS) reportedKeys.delete(k)
  }
  lastReportAt = now
  reportCount += 1
  // Fire-and-forget with keepalive so page-unload errors still land.
  // No user agent, no query string, no form data — message/stack/path only.
  try {
    void fetch('/api/client-errors', {
      method: 'POST', credentials: 'same-origin', keepalive: true,
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        kind, message: cleanMessage,
        stack: stack ? scrub(stack, 4000) : '', path,
      }),
    }).catch(() => { /* reporting must never break the app */ })
  } catch { /* reporting must never break the app */ }
}

/**
 * Install global error reporting once (call from main/App boot).
 * Returns an uninstall function. Safe to call repeatedly.
 */
export function installClientErrorReporting(): () => void {
  if (typeof window === 'undefined' || errorReportingInstalled) return () => {}
  errorReportingInstalled = true
  const onError = (e: ErrorEvent) => {
    reportClientError('error', e.message || 'Unknown error',
      e.error instanceof Error ? e.error.stack : undefined)
  }
  const onRejection = (e: PromiseRejectionEvent) => {
    const reason: unknown = e.reason
    reportClientError('unhandledrejection',
      reason instanceof Error ? reason.message : String(reason ?? 'Unhandled rejection'),
      reason instanceof Error ? reason.stack : undefined)
  }
  window.addEventListener('error', onError)
  window.addEventListener('unhandledrejection', onRejection)
  return () => {
    window.removeEventListener('error', onError)
    window.removeEventListener('unhandledrejection', onRejection)
    errorReportingInstalled = false
  }
}
