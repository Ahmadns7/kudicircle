// Ask Kudi voice (EN/Hausa TTS + STT) and self-hosted client error
// reporting. Kept in a small module so main/Assistant don't pull the
// whole Autopilot chunk into the initial bundle.
import { useEffect, useRef, useState } from 'react'
import { chip, toast } from './ui'
import type { Language } from './i18n'

const L = (lang: Language, en: string, ha: string) => (lang === 'ha' ? ha : en)


/**
 * Speak text aloud. Hausa tries a ha-NG (or any ha*) voice and falls
 * back to the device default voice with lang still set to ha-NG, so
 * engines with Hausa data but no listed voice can still pick it up.
 */
export function speakText(text: string, lang: Language = 'en'): void {
  const clean = text.trim()
  if (!clean || typeof window === 'undefined' || !('speechSynthesis' in window)) return
  try {
    window.speechSynthesis.cancel()
    const utterance = new SpeechSynthesisUtterance(clean)
    utterance.rate = 0.95
    utterance.lang = lang === 'ha' ? 'ha-NG' : 'en-NG'
    const voices = window.speechSynthesis.getVoices()
    const prefix = lang === 'ha' ? 'ha' : 'en'
    const voice = voices.find((v) => v.lang.toLowerCase() === utterance.lang.toLowerCase())
      ?? voices.find((v) => v.lang.toLowerCase().startsWith(prefix))
    if (voice) utterance.voice = voice
    window.speechSynthesis.speak(utterance)
  } catch { /* speech is best-effort */ }
}

export function stopSpeaking(): void {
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
