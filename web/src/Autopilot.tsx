// Autopilot slice C: invite sharing, public testimonials/freelancers,
// jobs digest + alerts, portfolio gallery, dispute evidence, business
// verification (+ admin), WebRTC calls, Ask Kudi voice helpers and
// client-error reporting (+ admin). Self-contained: parent wires these
// into App / Messages / Landing / MasterAdmin. Shared api/style helpers
// come from ui.tsx; `lang` is the i18n Language ('en' | 'ha').
//
// API CONTRACTS ASSUMED (backend slices must match or adapt here):
//   GET  /api/public/testimonials -> { testimonials: [{ id, stars, body,
//        reviewerName, reviewerUsername, revieweeName, revieweeUsername,
//        createdAt }] }            (bare array also accepted)
//   GET  /api/public/freelancers  -> { freelancers: [...] } | [...]
//        item: { userId|id, name, username, avatarUrl, headline, skills[],
//        ratingAvg, ratingCount, completedCount, availability }
//   GET  /api/public/services     -> { services: [...] } | [...]
//        item: { id, title, description, skills[], priceKobo, deliveryDays,
//        freelancer|freelancerName, username, avatarUrl, images[] }
//   GET|PUT /api/me/jobs-digest   -> { enabled, lastSentAt }
//   GET|PUT /api/me/job-alerts    -> { enabled }
//   GET  /api/me/job-matches      -> { matches: [{ id, jobId, title,
//        budgetKobo, skills[], createdAt, score? }] } | [...]
//   POST /api/me/job-matches/scan -> any JSON; list is refetched after
//   Portfolio (EXISTING endpoints, no dedicated portfolio API):
//        GET /api/freelancers/{userId} -> freelancer incl. portfolio[]
//        GET /api/profiles/{username}  -> resolves username -> user id
//        PUT /api/me/freelancer { headline, about, skills, availability,
//        portfolio: [{ title, description, imageUrl, linkUrl }] } (max 12)
//   GET  /api/contracts/{id}/dispute/timeline
//        -> { events|timeline: [{ id, kind|type, title, body|note,
//             actorName|user, createdAt, evidence?: [evidence] }],
//             evidence?: [evidence] } | [event]
//        evidence: { id, note, linkUrl, fileName, downloadUrl|url,
//                    uploadedBy, createdAt }
//   POST /api/contracts/{id}/dispute/evidence  multipart fields:
//        note, linkUrl, file (single file)
//   GET  /api/me/business-verification
//        -> { status: 'none'|'pending'|'approved'|'rejected',
//             businessName, registrationNumber, adminNote|note,
//             submittedAt, reviewedAt, documentName } (404 = none)
//   POST /api/me/business-verification  multipart fields:
//        businessName, registrationNumber, note, document (file)
//   GET  /api/admin/business-verifications
//        -> { verifications: [{ id, userId, userName|name, username,
//             businessName, registrationNumber, status, submittedAt,
//             documentName, downloadUrl? }] } | [...]
//   POST /api/admin/business-verifications/{id}/approve | /reject
//        JSON { note } ; document download falls back to
//        GET /api/admin/business-verifications/{id}/document
//   Calls signaling (poll-based; one shared poller fans out to both
//   CallButton and IncomingCalls so signals are consumed once):
//   POST /api/calls/signal  JSON { toUserId, callId, kind, type: kind,
//        media: 'audio'|'video', payload, data: payload }
//        kind: 'offer'|'answer'|'ice'|'end'|'decline'|'busy'
//        payload: RTCSessionDescriptionInit for offer/answer,
//                 RTCIceCandidateInit for ice, null otherwise.
//        (kind/type and payload/data are duplicated aliases so either
//        backend field naming works; unknown fields are ignored by Go.)
//   GET  /api/calls/signals?since={cursor}
//        -> { signals: [{ id, callId, kind|type, fromUserId|fromId,
//             fromName?, media?, payload|data (object or JSON string),
//             createdAt }], cursor?|nextSince? }
//        Cursor is the last signal id; ids must be monotonic. Signals
//        from self are ignored (my id read once from GET /api/me).
//   GET  /api/calls/ice-config -> { iceServers: RTCIceServer[] }
//        ({ servers } / bare array also accepted; falls back to a
//        public STUN server — strict NATs need TURN from the backend.)
//   POST /api/client-errors  JSON { kind, message, stack, path }
//        path is pathname only (no query); message/stack truncated,
//        query strings stripped. Throttled + deduped client-side.
//   GET  /api/admin/client-errors
//        -> { errors: [{ id, kind, message, stack, path, createdAt,
//             resolved, count? }] } | [...]
//   POST /api/admin/client-errors/{id}/resolve
//
// Money is integer kobo. All interactive targets are >= 44px.

import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  EmptyState, Skeleton, UNAUTHORIZED_EVENT, api, btn, btnDanger,
  card, chip, input, responsiveImg, toast,
} from './ui'
import type { Language } from './i18n'
import { isStepUpCancelled, useStepUp } from './StepUp'
import { AdminVerificationQueue } from './Trust'

export type AutopilotLang = Language

// --- small shared helpers -------------------------------------------------

const L = (lang: Language, en: string, ha: string) => (lang === 'ha' ? ha : en)
const errText = (e: unknown) => (e instanceof Error && e.message ? e.message : 'Something went wrong')
const nairaKobo = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })

function fmtDate(v?: string | null): string {
  if (!v) return ''
  const d = new Date(v.includes('T') ? v : v.replace(' ', 'T') + 'Z')
  if (Number.isNaN(d.getTime())) return v
  return d.toLocaleString([], { day: 'numeric', month: 'short', year: 'numeric', hour: 'numeric', minute: '2-digit' })
}

type Rec = Record<string, unknown>
const asRec = (v: unknown): Rec => (v && typeof v === 'object' ? (v as Rec) : {})
const str = (v: unknown): string => (typeof v === 'string' ? v : v == null ? '' : String(v))
const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : Number(v) || 0)

/** Accept { key: [...] }, { otherKey: [...] } or a bare array. */
function asList(data: unknown, ...keys: string[]): Rec[] {
  if (Array.isArray(data)) return data.map(asRec)
  const o = asRec(data)
  for (const k of keys) if (Array.isArray(o[k])) return (o[k] as unknown[]).map(asRec)
  return []
}

/** Only http(s) or same-origin paths may become hrefs (no javascript:). */
function safeHref(raw: string): string | null {
  const url = raw.trim()
  if (!url) return null
  if (/^\/(?!\/)/.test(url)) return url
  try {
    const p = new URL(url)
    return p.protocol === 'https:' || p.protocol === 'http:' ? url : null
  } catch { return null }
}

/** Public GET: plain fetch so a 401 never triggers the sign-out event. */
async function publicGet<T>(path: string): Promise<T> {
  const res = await fetch(path, {
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
    signal: AbortSignal.timeout(15000),
  })
  const data = (await res.json().catch(() => ({}))) as Rec
  if (!res.ok) throw new Error(str(data.error) || 'Something went wrong')
  return data as T
}

/**
 * Multipart POST. api() always sets a JSON Content-Type, which would
 * break FormData boundaries, so uploads go through fetch directly
 * (same pattern as Profile.tsx uploadImage).
 */
async function multipart<T>(path: string, form: FormData, method = 'POST'): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, {
      method, body: form, credentials: 'same-origin',
      signal: AbortSignal.timeout(60000),
    })
  } catch {
    throw new Error('Upload timed out — check your connection and try again')
  }
  const data = (await res.json().catch(() => ({}))) as Rec
  if (!res.ok) {
    if (res.status === 401) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT))
    throw new Error(str(data.error) || 'Upload failed')
  }
  return data as T
}

function Avatar({ name, url, size = 'h-11 w-11' }: { name: string; url?: string; size?: string }) {
  return url
    ? <img src={url} {...responsiveImg(url, '44px', [88, 176])} alt="" width={88} height={88}
        loading="lazy" decoding="async" className={`${size} shrink-0 rounded-full object-cover`} />
    : <span aria-hidden="true"
        className={`grid ${size} shrink-0 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950 dark:text-amber-300`}>
        {(name || '?').charAt(0).toUpperCase()}
      </span>
}

function Stars({ value, lang }: { value: number; lang: Language }) {
  const full = Math.max(0, Math.min(5, Math.round(value)))
  return (
    <span role="img" aria-label={L(lang, `${full} out of 5 stars`, `Taurari ${full} cikin 5`)}
      className="text-base tracking-wide text-amber-600 dark:text-amber-400">
      <span aria-hidden="true">{'★'.repeat(full)}{'☆'.repeat(5 - full)}</span>
    </span>
  )
}

function LoadingCard({ label }: { label: string }) {
  return (
    <div className={card} role="status" aria-label={label}>
      <Skeleton className="h-5 w-1/3 rounded-full" />
      <Skeleton className="mt-3 h-4 w-full rounded-full" />
      <Skeleton className="mt-2 h-4 w-5/6 rounded-full" />
      <span className="sr-only">{label}</span>
    </div>
  )
}

function ErrorCard({ lang, message, onRetry }: { lang: Language; message: string; onRetry: () => void }) {
  return (
    <div className={card} role="alert">
      <p className="font-semibold text-slate-700 dark:text-slate-200">
        {L(lang, 'Could not load this.', 'Ba a iya ɗauko wannan ba.')}
      </p>
      <p className="mt-1 text-sm text-slate-500">{message}</p>
      <button type="button" className={`${chip} mt-3`} onClick={onRetry}>
        {L(lang, 'Try again', 'Sake gwadawa')}
      </button>
    </div>
  )
}

function Toggle({ checked, disabled, label, onChange }: {
  checked: boolean; disabled?: boolean; label: string; onChange: (next: boolean) => void
}) {
  return (
    <button type="button" role="switch" aria-checked={checked} aria-label={label} disabled={disabled}
      onClick={() => onChange(!checked)}
      className="inline-flex min-h-11 min-w-11 shrink-0 touch-manipulation items-center justify-center rounded-full disabled:opacity-40">
      <span aria-hidden="true"
        className={`relative h-7 w-12 rounded-full transition-colors ${checked ? 'bg-amber-600' : 'bg-slate-300 dark:bg-slate-700'}`}>
        <span className={`absolute top-0.5 h-6 w-6 rounded-full bg-white shadow transition-all ${checked ? 'left-[1.375rem]' : 'left-0.5'}`} />
      </span>
    </button>
  )
}

function SkillChips({ skills }: { skills: string[] }) {
  if (skills.length === 0) return null
  return (
    <span className="mt-2 flex flex-wrap gap-1.5">
      {skills.slice(0, 6).map((s) => (
        <span key={s} className="rounded-full bg-slate-100 px-2.5 py-1 text-xs font-semibold text-slate-600 dark:bg-slate-800 dark:text-slate-300">{s}</span>
      ))}
    </span>
  )
}

const strList = (v: unknown): string[] =>
  Array.isArray(v) ? v.map(str).filter(Boolean) : typeof v === 'string' && v ? v.split(',').map((s) => s.trim()).filter(Boolean) : []

// --- InviteShare ----------------------------------------------------------

type PickedContact = { name: string; tel: string }
type ContactsNavigator = Navigator & {
  contacts?: {
    select: (props: string[], opts?: { multiple?: boolean }) =>
      Promise<{ name?: string[]; tel?: string[] }[]>
  }
}

export function InviteShare({ referralLink, lang = 'en' }: {
  referralLink?: string
  lang?: Language
}) {
  const link = referralLink
    ? (/^https?:\/\//.test(referralLink) ? referralLink : window.location.origin + (referralLink.startsWith('/') ? referralLink : `/${referralLink}`))
    : `${window.location.origin}/signup`
  const text = L(lang,
    'Join me on KudiCircle — find freelance work, hire with escrow protection, and chat in English or Hausa:',
    'Zo ka haɗa da ni a KudiCircle — nemi aikin freelance, ka ɗauki ma’aikaci da kariyar escrow, ka yi hira da Turanci ko Hausa:')
  const shareText = `${text}\n${link}`
  const [copied, setCopied] = useState(false)
  const [contacts, setContacts] = useState<PickedContact[]>([])
  const canNativeShare = typeof navigator !== 'undefined' && typeof navigator.share === 'function'
  const canPickContacts = typeof navigator !== 'undefined'
    && typeof (navigator as ContactsNavigator).contacts?.select === 'function'

  const copy = async () => {
    let ok = false
    try { await navigator.clipboard.writeText(link); ok = true } catch {
      const ta = document.createElement('textarea')
      ta.value = link; ta.style.position = 'fixed'; ta.style.opacity = '0'
      document.body.appendChild(ta); ta.select()
      try { ok = document.execCommand('copy') } catch { ok = false }
      ta.remove()
    }
    if (ok) {
      setCopied(true)
      toast(L(lang, 'Invite link copied', 'An kwafi hanyar gayyata'), 'success')
      window.setTimeout(() => setCopied(false), 2500)
    } else {
      toast(L(lang, 'Copy failed — long-press the link to copy it', 'Kwafi ya kasa — danna hanyar daɗewa don kwafa'), 'error')
    }
  }

  const pickContacts = async () => {
    const picker = (navigator as ContactsNavigator).contacts
    if (!picker) return
    try {
      // Contacts stay on this device: we only build sms:/wa.me links
      // the user taps themselves. Nothing is uploaded or stored.
      const picked = await picker.select(['name', 'tel'], { multiple: true })
      const rows: PickedContact[] = []
      for (const c of picked ?? []) {
        for (const tel of c.tel ?? []) {
          if (tel.trim()) rows.push({ name: (c.name?.[0] ?? '').trim() || tel, tel: tel.trim() })
        }
      }
      setContacts(rows)
      if (rows.length === 0) toast(L(lang, 'No contacts with phone numbers selected', 'Ba a zaɓi masu lambar waya ba'), 'info')
    } catch {
      // User dismissed the picker (or permission denied) — stay quiet.
    }
  }

  const linkBtn = 'inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full px-4 py-1.5 text-sm font-bold transition active:scale-[0.98]'
  return (
    <section className={card} aria-label={L(lang, 'Invite friends', 'Gayyaci abokai')}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">
        {L(lang, 'Invite friends to KudiCircle', 'Gayyaci abokai zuwa KudiCircle')}
      </h2>
      <p className="mt-1 text-sm text-slate-500">
        {L(lang, 'Share your invite link on WhatsApp, Telegram or X — or copy it and send it anywhere.',
          'Raba hanyar gayyatarka a WhatsApp, Telegram ko X — ko ka kwafe ta ka aika ko’ina.')}
      </p>
      <label className="mt-3 block text-sm font-semibold text-slate-700 dark:text-slate-200">
        {L(lang, 'Your invite link', 'Hanyar gayyatarka')}
        <input readOnly value={link} aria-label={L(lang, 'Your invite link', 'Hanyar gayyatarka')}
          onFocus={(e) => e.target.select()} className={`${input} mt-1`} />
      </label>
      <div className="mt-3 flex flex-wrap gap-2">
        <a href={`https://wa.me/?text=${encodeURIComponent(shareText)}`} target="_blank" rel="noreferrer"
          aria-label={L(lang, 'Share invite on WhatsApp', 'Raba gayyata a WhatsApp')}
          className={`${linkBtn} bg-[#25d366] text-[#07351a]`}>WhatsApp</a>
        <a href={`https://t.me/share/url?url=${encodeURIComponent(link)}&text=${encodeURIComponent(text)}`}
          target="_blank" rel="noreferrer"
          aria-label={L(lang, 'Share invite on Telegram', 'Raba gayyata a Telegram')}
          className={`${linkBtn} bg-[#229ed9] text-white`}>Telegram</a>
        <a href={`https://twitter.com/intent/tweet?text=${encodeURIComponent(text)}&url=${encodeURIComponent(link)}`}
          target="_blank" rel="noreferrer"
          aria-label={L(lang, 'Share invite on X', 'Raba gayyata a X')}
          className={`${linkBtn} bg-slate-900 text-white dark:bg-slate-100 dark:text-slate-900`}>X</a>
        <button type="button" className={chip} onClick={() => void copy()}
          aria-label={L(lang, 'Copy invite link', 'Kwafi hanyar gayyata')}>
          {copied ? L(lang, '✓ Copied', '✓ An kwafa') : L(lang, 'Copy link', 'Kwafi hanya')}
        </button>
        {canNativeShare && (
          <button type="button" className={chip}
            aria-label={L(lang, 'Share invite with another app', 'Raba gayyata da wani app')}
            onClick={async () => {
              try { await navigator.share({ title: 'KudiCircle', text, url: link }) }
              catch { /* share sheet dismissed */ }
            }}>
            {L(lang, 'Share…', 'Raba…')}
          </button>
        )}
        {canPickContacts && (
          <button type="button" className={chip} onClick={() => void pickContacts()}
            aria-label={L(lang, 'Invite people from your contacts', 'Gayyaci mutane daga lambobinka')}>
            {L(lang, 'Invite from contacts', 'Gayyata daga lambobi')}
          </button>
        )}
      </div>
      {contacts.length > 0 && (
        <div className="mt-4">
          <p className="text-sm font-semibold text-slate-700 dark:text-slate-200">
            {L(lang, 'Send your invite to:', 'Aika gayyatarka zuwa:')}
          </p>
          <p className="mt-0.5 text-xs text-slate-500">
            {L(lang, 'Your contacts never leave this device — each link opens your own SMS or WhatsApp.',
              'Lambobinka ba sa barin wannan na’ura — kowace hanya tana buɗe SMS ko WhatsApp ɗinka.')}
          </p>
          <ul className="mt-2 divide-y divide-slate-100 dark:divide-slate-800">
            {contacts.map((c, i) => {
              const digits = c.tel.replace(/[^\d]/g, '')
              return (
                <li key={`${c.tel}-${i}`} className="flex flex-wrap items-center gap-2 py-2">
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-semibold text-slate-900 dark:text-white">{c.name}</span>
                    <span className="block truncate text-xs text-slate-500">{c.tel}</span>
                  </span>
                  <a className={chip} href={`sms:${encodeURIComponent(c.tel)}?&body=${encodeURIComponent(shareText)}`}
                    aria-label={L(lang, `Text invite to ${c.name}`, `Aika gayyata ta SMS zuwa ${c.name}`)}>SMS</a>
                  {digits && (
                    <a className={chip} target="_blank" rel="noreferrer"
                      href={`https://wa.me/${digits}?text=${encodeURIComponent(shareText)}`}
                      aria-label={L(lang, `WhatsApp invite to ${c.name}`, `Gayyata ta WhatsApp zuwa ${c.name}`)}>WhatsApp</a>
                  )}
                </li>
              )
            })}
          </ul>
        </div>
      )}
    </section>
  )
}

// --- TestimonialsWall -----------------------------------------------------

type Testimonial = {
  id: number; stars: number; body: string
  reviewerName: string; reviewerUsername: string
  revieweeName: string; revieweeUsername: string; createdAt: string
}

export function TestimonialsWall({ lang = 'en' }: { lang?: Language }) {
  const [items, setItems] = useState<Testimonial[] | null>(null)
  const [error, setError] = useState('')
  const load = useCallback(async () => {
    setError('')
    try {
      const data = await publicGet<unknown>('/api/public/testimonials')
      setItems(asList(data, 'testimonials').map((r) => ({
        id: num(r.id), stars: num(r.stars), body: str(r.body),
        reviewerName: str(r.reviewerName), reviewerUsername: str(r.reviewerUsername),
        revieweeName: str(r.revieweeName), revieweeUsername: str(r.revieweeUsername),
        createdAt: str(r.createdAt),
      })).filter((t) => t.body || t.stars > 0))
    } catch (e) { setError(errText(e)) }
  }, [])
  useEffect(() => { void load() }, [load])

  if (error && !items) return <ErrorCard lang={lang} message={error} onRetry={() => void load()} />
  if (!items) return <LoadingCard label={L(lang, 'Loading testimonials…', 'Ana ɗaukar shaida…')} />
  return (
    <section aria-label={L(lang, 'Testimonials', 'Shaida')}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">
        {L(lang, 'What people say', 'Abin da mutane ke cewa')}
      </h2>
      {items.length === 0 ? (
        <div className="mt-3">
          <EmptyState title={L(lang,
            'No testimonials yet — completed-contract reviews will appear here.',
            'Babu shaida tukuna — sake duban kwangilolin da aka kammala za su bayyana a nan.')} />
        </div>
      ) : (
        <ul className="mt-3 grid gap-3 sm:grid-cols-2">
          {items.map((t) => (
            <li key={t.id} className={`${card} kc-cv`}>
              <Stars value={t.stars} lang={lang} />
              {t.body && <p className="mt-2 text-sm leading-relaxed text-slate-700 dark:text-slate-200">“{t.body}”</p>}
              <p className="mt-3 text-sm font-semibold text-slate-900 dark:text-white">
                {t.reviewerName || (t.reviewerUsername ? `@${t.reviewerUsername}` : L(lang, 'A KudiCircle member', 'Memba na KudiCircle'))}
                {t.revieweeName && (
                  <span className="font-normal text-slate-500">
                    {' '}{L(lang, 'about', 'game da')}{' '}
                    {t.revieweeUsername
                      ? <a className="font-semibold text-amber-700 hover:underline dark:text-amber-400" href={`/freelancers/${encodeURIComponent(t.revieweeUsername)}`}>{t.revieweeName}</a>
                      : t.revieweeName}
                  </span>
                )}
              </p>
              {t.createdAt && <p className="mt-0.5 text-xs text-slate-500">{fmtDate(t.createdAt)}</p>}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

// --- PublicFreelancers ----------------------------------------------------

export type PublicOpenTarget =
  | { kind: 'freelancer'; username: string; userId?: number }
  | { kind: 'service'; id: number }

type PublicFreelancer = {
  userId: number; name: string; username: string; avatarUrl: string
  headline: string; skills: string[]; ratingAvg: number; ratingCount: number
  completedCount: number; availability: string
}
type PublicService = {
  id: number; title: string; description: string; skills: string[]
  priceKobo: number; deliveryDays: number; freelancerName: string
  username: string; avatarUrl: string; imageUrl: string
}

export function PublicFreelancers({ lang = 'en', onOpen }: {
  lang?: Language
  onOpen?: (target: PublicOpenTarget) => void
}) {
  const [tab, setTab] = useState<'freelancers' | 'services'>('freelancers')
  const [freelancers, setFreelancers] = useState<PublicFreelancer[] | null>(null)
  const [services, setServices] = useState<PublicService[] | null>(null)
  const [error, setError] = useState('')
  const load = useCallback(async () => {
    setError('')
    const [f, s] = await Promise.allSettled([
      publicGet<unknown>('/api/public/freelancers'),
      publicGet<unknown>('/api/public/services'),
    ])
    if (f.status === 'fulfilled') {
      setFreelancers(asList(f.value, 'freelancers').map((r) => ({
        userId: num(r.userId ?? r.id), name: str(r.name), username: str(r.username),
        avatarUrl: str(r.avatarUrl), headline: str(r.headline), skills: strList(r.skills),
        ratingAvg: num(r.ratingAvg), ratingCount: num(r.ratingCount),
        completedCount: num(r.completedCount), availability: str(r.availability),
      })))
    }
    if (s.status === 'fulfilled') {
      setServices(asList(s.value, 'services').map((r) => ({
        id: num(r.id), title: str(r.title), description: str(r.description),
        skills: strList(r.skills), priceKobo: num(r.priceKobo),
        deliveryDays: num(r.deliveryDays),
        freelancerName: str(r.freelancerName ?? r.freelancer), username: str(r.username),
        avatarUrl: str(r.avatarUrl),
        imageUrl: strList(r.images)[0] ?? str(r.imageUrl),
      })))
    }
    if (f.status === 'rejected' && s.status === 'rejected') setError(errText(f.reason))
    else if (f.status === 'rejected') { setFreelancers([]); setError(errText(f.reason)) }
    else if (s.status === 'rejected') { setServices([]); setError(errText(s.reason)) }
  }, [])
  useEffect(() => { void load() }, [load])

  if (!freelancers && !services && !error) {
    return <LoadingCard label={L(lang, 'Loading freelancers and services…', 'Ana ɗaukar masu aiki da hidimomi…')} />
  }
  if (error && !freelancers && !services) {
    return <ErrorCard lang={lang} message={error} onRetry={() => void load()} />
  }
  const tabBtn = (active: boolean) =>
    `min-h-11 flex-1 touch-manipulation rounded-full px-4 py-2 text-sm font-bold transition ${active
      ? 'bg-amber-700 text-white' : 'text-slate-600 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800'}`
  return (
    <section aria-label={L(lang, 'Freelancers and services', 'Masu aiki da hidimomi')}>
      <div role="tablist" aria-label={L(lang, 'Browse freelancers or services', 'Duba masu aiki ko hidimomi')}
        className="flex gap-1 rounded-full border border-slate-300 p-1 dark:border-slate-700">
        <button type="button" role="tab" aria-selected={tab === 'freelancers'}
          className={tabBtn(tab === 'freelancers')} onClick={() => setTab('freelancers')}>
          {L(lang, 'Freelancers', 'Masu aiki')}
        </button>
        <button type="button" role="tab" aria-selected={tab === 'services'}
          className={tabBtn(tab === 'services')} onClick={() => setTab('services')}>
          {L(lang, 'Services', 'Hidimomi')}
        </button>
      </div>
      {error && <p role="status" className="mt-2 text-sm text-red-600 dark:text-red-400">{error}</p>}

      {tab === 'freelancers' && (
        (freelancers ?? []).length === 0
          ? <div className="mt-3"><EmptyState title={L(lang, 'No freelancers listed yet.', 'Babu masu aiki da aka jera tukuna.')} /></div>
          : (
            <ul className="mt-3 grid gap-3 sm:grid-cols-2">
              {(freelancers ?? []).map((f) => (
                <li key={f.userId || f.username}>
                  <a href={`/freelancers/${encodeURIComponent(f.username)}`}
                    aria-label={L(lang, `View ${f.name}'s freelancer profile`, `Duba bayanin ${f.name}`)}
                    onClick={onOpen ? (e) => { e.preventDefault(); onOpen({ kind: 'freelancer', username: f.username, userId: f.userId || undefined }) } : undefined}
                    className={`${card} kc-cv block transition hover:border-amber-300 dark:hover:border-amber-800`}>
                    <span className="flex items-center gap-3">
                      <Avatar name={f.name} url={f.avatarUrl} />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-extrabold text-slate-900 dark:text-white">{f.name}</span>
                        <span className="block truncate text-xs text-slate-500">@{f.username}{f.availability ? ` · ${f.availability}` : ''}</span>
                      </span>
                    </span>
                    {f.headline && <span className="mt-2 block text-sm text-slate-600 dark:text-slate-300">{f.headline}</span>}
                    <SkillChips skills={f.skills} />
                    <span className="mt-2 block text-xs font-semibold text-slate-500">
                      {f.ratingCount > 0
                        ? `★ ${f.ratingAvg.toFixed(1)} (${f.ratingCount})`
                        : L(lang, 'No ratings yet', 'Babu ƙima tukuna')}
                      {f.completedCount > 0 && ` · ${f.completedCount} ${L(lang, 'completed', 'an kammala')}`}
                    </span>
                  </a>
                </li>
              ))}
            </ul>
          )
      )}

      {tab === 'services' && (
        (services ?? []).length === 0
          ? <div className="mt-3"><EmptyState title={L(lang, 'No services listed yet.', 'Babu hidimomi da aka jera tukuna.')} /></div>
          : (
            <ul className="mt-3 grid gap-3 sm:grid-cols-2">
              {(services ?? []).map((s) => (
                <li key={s.id}>
                  <a href={`/services/${s.id}`}
                    aria-label={L(lang, `View service: ${s.title}`, `Duba hidima: ${s.title}`)}
                    onClick={onOpen ? (e) => { e.preventDefault(); onOpen({ kind: 'service', id: s.id }) } : undefined}
                    className={`${card} kc-cv block transition hover:border-amber-300 dark:hover:border-amber-800`}>
                    {s.imageUrl && (
                      <img src={s.imageUrl} {...responsiveImg(s.imageUrl, '(max-width: 640px) 100vw, 320px')}
                        alt="" width={320} height={160} loading="lazy" decoding="async"
                        className="mb-3 h-32 w-full rounded-2xl object-cover" />
                    )}
                    <span className="block font-extrabold text-slate-900 dark:text-white">{s.title}</span>
                    {s.description && <span className="mt-1 line-clamp-2 block text-sm text-slate-600 dark:text-slate-300">{s.description}</span>}
                    <SkillChips skills={s.skills} />
                    <span className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm">
                      {s.priceKobo > 0 && <span className="font-extrabold text-amber-700 dark:text-amber-400">{nairaKobo(s.priceKobo)}</span>}
                      {s.deliveryDays > 0 && (
                        <span className="text-slate-500">{s.deliveryDays} {L(lang, s.deliveryDays === 1 ? 'day delivery' : 'days delivery', 'kwana na isarwa')}</span>
                      )}
                      {s.freelancerName && <span className="text-slate-500">{L(lang, 'by', 'daga')} {s.freelancerName}</span>}
                    </span>
                  </a>
                </li>
              ))}
            </ul>
          )
      )}
    </section>
  )
}

// --- JobsDigestSettings ---------------------------------------------------

type JobMatch = {
  id: number; jobId: number; title: string; budgetKobo: number
  skills: string[]; createdAt: string; score: number
}

export function JobsDigestSettings({ lang = 'en' }: { lang?: Language }) {
  const [digest, setDigest] = useState<{ enabled: boolean; lastSentAt: string } | null>(null)
  const [alertsOn, setAlertsOn] = useState<boolean | null>(null)
  const [matches, setMatches] = useState<JobMatch[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')

  const loadMatches = useCallback(async () => {
    const data = await api<unknown>('/api/me/job-matches')
    setMatches(asList(data, 'matches', 'jobs').map((r) => ({
      id: num(r.id), jobId: num(r.jobId ?? r.id), title: str(r.title),
      budgetKobo: num(r.budgetKobo), skills: strList(r.skills),
      createdAt: str(r.createdAt), score: num(r.score ?? r.matchScore),
    })))
  }, [])

  const load = useCallback(async () => {
    setError('')
    const [d, a, m] = await Promise.allSettled([
      api<Rec>('/api/me/jobs-digest'),
      api<Rec>('/api/me/job-alerts'),
      loadMatches(),
    ])
    if (d.status === 'fulfilled') {
      setDigest({ enabled: d.value.enabled === true, lastSentAt: str(d.value.lastSentAt) })
    }
    if (a.status === 'fulfilled') setAlertsOn(a.value.enabled === true)
    const failed = [d, a, m].find((r) => r.status === 'rejected')
    if (failed && failed.status === 'rejected') setError(errText(failed.reason))
    if (m.status === 'rejected') setMatches([])
  }, [loadMatches])
  useEffect(() => { void load() }, [load])

  const setDigestEnabled = async (next: boolean) => {
    if (!digest) return
    const prev = digest
    setDigest({ ...digest, enabled: next }); setBusy('digest')
    try {
      const saved = await api<Rec>('/api/me/jobs-digest', {
        method: 'PUT', body: JSON.stringify({ enabled: next }),
      })
      setDigest({ enabled: saved.enabled === true, lastSentAt: str(saved.lastSentAt) || prev.lastSentAt })
      toast(next
        ? L(lang, 'Jobs digest on — matching jobs will be emailed to you', 'An kunna taƙaitaccen ayyuka — za a aiko maka ayyukan da suka dace ta imel')
        : L(lang, 'Jobs digest off', 'An kashe taƙaitaccen ayyuka'), 'success')
    } catch (e) { setDigest(prev); toast(errText(e), 'error') }
    finally { setBusy('') }
  }

  const setAlerts = async (next: boolean) => {
    const prev = alertsOn
    setAlertsOn(next); setBusy('alerts')
    try {
      const saved = await api<Rec>('/api/me/job-alerts', {
        method: 'PUT', body: JSON.stringify({ enabled: next }),
      })
      setAlertsOn(saved.enabled === true)
      toast(next
        ? L(lang, 'Job alerts on', 'An kunna sanarwar aiki')
        : L(lang, 'Job alerts off', 'An kashe sanarwar aiki'), 'success')
    } catch (e) { setAlertsOn(prev); toast(errText(e), 'error') }
    finally { setBusy('') }
  }

  const scan = async () => {
    setBusy('scan')
    try {
      await api('/api/me/job-matches/scan', { method: 'POST', body: '{}' })
      await loadMatches()
      toast(L(lang, 'Scan complete — matches updated', 'Bincike ya gama — an sabunta ayyukan da suka dace'), 'success')
    } catch (e) { toast(errText(e), 'error') }
    finally { setBusy('') }
  }

  if (!digest && alertsOn === null && !matches && !error) {
    return <LoadingCard label={L(lang, 'Loading job alert settings…', 'Ana ɗaukar saitunan sanarwar aiki…')} />
  }
  if (error && !digest && alertsOn === null) {
    return <ErrorCard lang={lang} message={error} onRetry={() => void load()} />
  }
  return (
    <section className={card} aria-label={L(lang, 'Job digest and alerts', 'Taƙaitaccen aiki da sanarwa')}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">
        {L(lang, 'Jobs digest & alerts', 'Taƙaitaccen aiki da sanarwa')}
      </h2>
      {error && <p role="status" className="mt-1 text-sm text-red-600 dark:text-red-400">{error}</p>}

      <div className="mt-3 flex items-center gap-3">
        <div className="min-w-0 flex-1">
          <p className="font-semibold text-slate-900 dark:text-white">{L(lang, 'Email jobs digest', 'Taƙaitaccen aiki ta imel')}</p>
          <p className="text-sm text-slate-500">
            {L(lang, 'A summary of new jobs that match your skills, by email.',
              'Taƙaitaccen bayanin sabbin ayyukan da suka dace da ƙwarewarka, ta imel.')}
            {digest && (
              <> {digest.lastSentAt
                ? L(lang, `Last sent ${fmtDate(digest.lastSentAt)}.`, `An aika na ƙarshe ${fmtDate(digest.lastSentAt)}.`)
                : L(lang, 'Not sent yet.', 'Ba a aika ba tukuna.')}</>
            )}
          </p>
        </div>
        <Toggle checked={digest?.enabled ?? false} disabled={!digest || busy === 'digest'}
          label={L(lang, 'Email jobs digest', 'Taƙaitaccen aiki ta imel')}
          onChange={(next) => void setDigestEnabled(next)} />
      </div>

      <div className="mt-2 flex items-center gap-3 border-t border-slate-100 pt-3 dark:border-slate-800">
        <div className="min-w-0 flex-1">
          <p className="font-semibold text-slate-900 dark:text-white">{L(lang, 'Job alerts', 'Sanarwar aiki')}</p>
          <p className="text-sm text-slate-500">
            {L(lang, 'Get notified as soon as a matching job is posted.',
              'Samu sanarwa da zarar an sanya aikin da ya dace.')}
          </p>
        </div>
        <Toggle checked={alertsOn ?? false} disabled={alertsOn === null || busy === 'alerts'}
          label={L(lang, 'Job alerts', 'Sanarwar aiki')}
          onChange={(next) => void setAlerts(next)} />
      </div>

      <div className="mt-4 border-t border-slate-100 pt-3 dark:border-slate-800">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="min-w-0 flex-1 font-bold text-slate-900 dark:text-white">
            {L(lang, 'Jobs matching you', 'Ayyukan da suka dace da kai')}
          </h3>
          <button type="button" className={chip} disabled={busy === 'scan'} onClick={() => void scan()}
            aria-label={L(lang, 'Scan for new matching jobs', 'Nemi sabbin ayyukan da suka dace')}>
            {busy === 'scan' ? L(lang, 'Scanning…', 'Ana nema…') : L(lang, 'Scan now', 'Nema yanzu')}
          </button>
        </div>
        {!matches
          ? <p role="status" className="mt-2 text-sm text-slate-500">{L(lang, 'Loading matches…', 'Ana ɗaukar ayyukan…')}</p>
          : matches.length === 0
            ? <p className="mt-2 text-sm text-slate-500">
                {L(lang, 'No matching jobs yet. Turn alerts on and tap “Scan now” after adding skills to your freelancer profile.',
                  'Babu ayyukan da suka dace tukuna. Kunna sanarwa ka danna “Nema yanzu” bayan ka ƙara ƙwarewa a bayanin aikinka.')}
              </p>
            : (
              <ul className="mt-2 space-y-2">
                {matches.map((m) => (
                  <li key={m.id || m.jobId} className="rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
                    <p className="font-semibold text-slate-900 dark:text-white">{m.title || L(lang, 'Untitled job', 'Aiki ba tare da take ba')}</p>
                    <p className="mt-0.5 flex flex-wrap gap-x-3 text-sm text-slate-500">
                      {m.budgetKobo > 0 && <span className="font-bold text-amber-700 dark:text-amber-400">{nairaKobo(m.budgetKobo)}</span>}
                      {m.score > 0 && <span>{L(lang, 'Match', 'Dacewa')} {Math.round(m.score > 1 ? m.score : m.score * 100)}%</span>}
                      {m.createdAt && <span>{fmtDate(m.createdAt)}</span>}
                    </p>
                    <SkillChips skills={m.skills} />
                  </li>
                ))}
              </ul>
            )}
      </div>
    </section>
  )
}

// --- PortfolioGallery -----------------------------------------------------
// No dedicated portfolio endpoint exists: items live on the freelancer
// profile (GET /api/freelancers/{userId}) and are saved by PUTting the
// whole profile to /api/me/freelancer (see Freelance.tsx MyFreelanceTab).

export type PortfolioItem = { id?: number; title: string; description: string; imageUrl: string; linkUrl: string }
type FreelancerProfile = {
  userId: number; headline: string; about: string; skills: string[]
  availability: string; portfolio: PortfolioItem[]
}

function toPortfolio(v: unknown): PortfolioItem[] {
  if (!Array.isArray(v)) return []
  return v.map((raw) => {
    const r = asRec(raw)
    return {
      id: num(r.id) || undefined, title: str(r.title), description: str(r.description),
      imageUrl: str(r.imageUrl), linkUrl: str(r.linkUrl),
    }
  })
}
function toFreelancer(r: Rec): FreelancerProfile {
  return {
    userId: num(r.userId ?? r.id), headline: str(r.headline), about: str(r.about),
    skills: strList(r.skills), availability: str(r.availability) || 'available',
    portfolio: toPortfolio(r.portfolio),
  }
}

// NOTE: only pass editable for the signed-in user's OWN gallery —
// saving PUTs /api/me/freelancer with the loaded profile's fields.
export function PortfolioGallery({ username, userId, editable = false, lang = 'en' }: {
  username?: string
  userId?: number
  editable?: boolean
  lang?: Language
}) {
  const [profile, setProfile] = useState<FreelancerProfile | null>(null)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [lightbox, setLightbox] = useState<number | null>(null)
  const [form, setForm] = useState({ title: '', description: '', imageUrl: '', linkUrl: '' })
  const [saving, setSaving] = useState(false)

  const load = useCallback(async () => {
    setError('')
    try {
      let id = userId ?? 0
      if (!id && username) {
        // Existing profile contract (Profile.tsx): /api/profiles/{username}
        const data = asRec(await api<unknown>(`/api/profiles/${encodeURIComponent(username)}`))
        const inner = asRec(data.profile ?? data.user ?? data)
        id = num(inner.id ?? inner.userId)
        if (!id && Array.isArray(inner.portfolio)) {
          setProfile(toFreelancer(inner)); setLoaded(true); return
        }
      }
      if (!id && editable) {
        const me = asRec(await api<unknown>('/api/me'))
        id = num(me.id)
      }
      if (!id) { setProfile(null); setLoaded(true); return }
      const f = asRec(await api<unknown>(`/api/freelancers/${id}`))
      setProfile(toFreelancer(f))
    } catch (e) {
      // 404 = no freelancer profile yet: an honest empty state, not an error.
      if ((e as { status?: number })?.status === 404) setProfile(null)
      else setError(errText(e))
    } finally { setLoaded(true) }
  }, [username, userId, editable])
  useEffect(() => { void load() }, [load])

  useEffect(() => {
    if (lightbox === null) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setLightbox(null)
      if (e.key === 'ArrowRight') setLightbox((i) => (i === null || !profile ? i : Math.min(i + 1, profile.portfolio.length - 1)))
      if (e.key === 'ArrowLeft') setLightbox((i) => (i === null ? i : Math.max(i - 1, 0)))
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [lightbox, profile])

  /** Save via the existing whole-profile PUT, preserving other fields. */
  const savePortfolio = async (portfolio: PortfolioItem[]): Promise<boolean> => {
    if (!profile) return false
    setSaving(true)
    try {
      await api('/api/me/freelancer', {
        method: 'PUT',
        body: JSON.stringify({
          headline: profile.headline, about: profile.about, skills: profile.skills,
          availability: profile.availability, portfolio,
        }),
      })
      setProfile({ ...profile, portfolio })
      return true
    } catch (e) { toast(errText(e), 'error'); return false }
    finally { setSaving(false) }
  }

  const addItem = async () => {
    if (!profile) return
    const item: PortfolioItem = {
      title: form.title.trim(), description: form.description.trim(),
      imageUrl: form.imageUrl.trim(), linkUrl: form.linkUrl.trim(),
    }
    if (!item.title && !item.imageUrl) {
      toast(L(lang, 'Add a title or an image URL first', 'Ƙara take ko hanyar hoto tukuna'), 'error'); return
    }
    if (item.imageUrl && !safeHref(item.imageUrl)) {
      toast(L(lang, 'Image URL must start with https://', 'Hanyar hoto dole ta fara da https://'), 'error'); return
    }
    if (item.linkUrl && !safeHref(item.linkUrl)) {
      toast(L(lang, 'Link must start with https://', 'Hanya dole ta fara da https://'), 'error'); return
    }
    if (profile.portfolio.length >= 12) {
      toast(L(lang, 'Portfolio is full (max 12 items)', 'Portfolio ya cika (mafi yawa 12)'), 'error'); return
    }
    if (await savePortfolio([...profile.portfolio, item])) {
      setForm({ title: '', description: '', imageUrl: '', linkUrl: '' })
      toast(L(lang, 'Portfolio item added', 'An ƙara abu a portfolio'), 'success')
    }
  }

  if (!loaded) return <LoadingCard label={L(lang, 'Loading portfolio…', 'Ana ɗaukar portfolio…')} />
  if (error && !profile) return <ErrorCard lang={lang} message={error} onRetry={() => void load()} />

  const items = profile?.portfolio ?? []
  const current = lightbox !== null ? items[lightbox] : undefined
  return (
    <section className={card} aria-label={L(lang, 'Portfolio', 'Portfolio')}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">{L(lang, 'Portfolio', 'Portfolio')}</h2>
      {!profile ? (
        <p className="mt-2 text-sm text-slate-500">
          {editable
            ? L(lang, 'Create your freelancer profile first — portfolio items are saved with it.',
                'Ƙirƙiri bayanin aikin kanka tukuna — ana ajiye portfolio tare da shi.')
            : L(lang, 'No freelancer profile yet, so there is no portfolio to show.',
                'Babu bayanin mai aiki tukuna, don haka babu portfolio da za a nuna.')}
        </p>
      ) : items.length === 0 ? (
        <p className="mt-2 text-sm text-slate-500">
          {L(lang, 'No portfolio items yet.', 'Babu abubuwa a portfolio tukuna.')}
        </p>
      ) : (
        <ul className="mt-3 grid grid-cols-2 gap-3 sm:grid-cols-3">
          {items.map((p, i) => (
            <li key={p.id ?? i} className="min-w-0">
              <button type="button" onClick={() => setLightbox(i)}
                aria-label={L(lang, `Open portfolio item: ${p.title || 'untitled'}`, `Buɗe abu: ${p.title || 'ba take'}`)}
                className="block w-full touch-manipulation text-left">
                {p.imageUrl
                  ? <img src={p.imageUrl} {...responsiveImg(p.imageUrl, '(max-width: 640px) 50vw, 320px')}
                      alt={p.title ? `Portfolio: ${p.title}` : ''} width={320} height={200}
                      loading="lazy" decoding="async" className="h-28 w-full rounded-2xl object-cover sm:h-36" />
                  : <span aria-hidden="true" className="grid h-28 w-full place-items-center rounded-2xl bg-amber-50 px-3 text-center text-sm font-bold text-amber-700 sm:h-36 dark:bg-amber-950 dark:text-amber-300">
                      {p.title || '★'}
                    </span>}
                {p.title && <span className="mt-1.5 block truncate text-sm font-semibold text-slate-900 dark:text-white">{p.title}</span>}
                {p.description && <span className="block truncate text-xs text-slate-500">{p.description}</span>}
              </button>
              {editable && (
                <button type="button" className={`${chip} mt-1.5`} disabled={saving}
                  aria-label={L(lang, `Remove portfolio item: ${p.title || 'untitled'}`, `Cire abu: ${p.title || 'ba take'}`)}
                  onClick={async () => {
                    if (await savePortfolio(items.filter((_, j) => j !== i))) {
                      toast(L(lang, 'Portfolio item removed', 'An cire abu daga portfolio'), 'success')
                    }
                  }}>
                  {L(lang, 'Remove', 'Cire')}
                </button>
              )}
            </li>
          ))}
        </ul>
      )}

      {editable && profile && (
        <form className="mt-4 border-t border-slate-100 pt-4 dark:border-slate-800"
          onSubmit={(e) => { e.preventDefault(); void addItem() }}>
          <h3 className="font-bold text-slate-900 dark:text-white">
            {L(lang, 'Add portfolio item', 'Ƙara abu a portfolio')} ({items.length}/12)
          </h3>
          <div className="mt-2 grid gap-2 sm:grid-cols-2">
            <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200">
              {L(lang, 'Title', 'Take')}
              <input className={`${input} mt-1`} value={form.title} maxLength={100}
                onChange={(e) => setForm({ ...form, title: e.target.value })}
                placeholder={L(lang, 'e.g. Landing page for a startup', 'misali: Shafin sauka na startup')} />
            </label>
            <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200">
              {L(lang, 'Image URL', 'Hanyar hoto')}
              <input className={`${input} mt-1`} value={form.imageUrl} inputMode="url" autoCapitalize="none"
                onChange={(e) => setForm({ ...form, imageUrl: e.target.value })} placeholder="https://…" />
            </label>
            <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200 sm:col-span-2">
              {L(lang, 'Description', 'Bayani')}
              <textarea className={`${input} mt-1`} value={form.description} rows={2} maxLength={500}
                onChange={(e) => setForm({ ...form, description: e.target.value })} />
            </label>
            <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200 sm:col-span-2">
              {L(lang, 'Link URL (optional)', 'Hanya (ba dole ba)')}
              <input className={`${input} mt-1`} value={form.linkUrl} inputMode="url" autoCapitalize="none"
                onChange={(e) => setForm({ ...form, linkUrl: e.target.value })} placeholder="https://…" />
            </label>
          </div>
          <button type="submit" className={`${btn} mt-3`} disabled={saving || items.length >= 12}>
            {saving ? L(lang, 'Saving…', 'Ana ajiyewa…') : L(lang, 'Add item', 'Ƙara abu')}
          </button>
        </form>
      )}

      {current && lightbox !== null && createPortal(
        <div className="fixed inset-0 z-[85] flex items-end justify-center bg-slate-950/70 sm:items-center sm:p-4"
          onClick={() => setLightbox(null)}>
          <div role="dialog" aria-modal="true"
            aria-label={L(lang, `Portfolio item: ${current.title || 'untitled'}`, `Abu: ${current.title || 'ba take'}`)}
            onClick={(e) => e.stopPropagation()}
            className="sheet-in max-h-[calc(100dvh-1rem)] w-full overflow-y-auto overscroll-contain rounded-t-3xl bg-white p-4 pb-[max(1rem,env(safe-area-inset-bottom))] sm:max-w-lg sm:rounded-3xl sm:pb-4 dark:bg-slate-900">
            {current.imageUrl && (
              <img src={current.imageUrl} {...responsiveImg(current.imageUrl, '(max-width: 640px) 100vw, 640px')}
                alt={current.title ? `Portfolio: ${current.title}` : ''}
                className="max-h-[60dvh] w-full rounded-2xl object-contain" />
            )}
            {current.title && <h3 className="mt-3 font-extrabold text-slate-900 dark:text-white">{current.title}</h3>}
            {current.description && <p className="mt-1 text-sm text-slate-600 dark:text-slate-300">{current.description}</p>}
            <div className="mt-4 flex flex-wrap gap-2">
              <button type="button" className={chip} disabled={lightbox <= 0}
                aria-label={L(lang, 'Previous portfolio item', 'Abu na baya')}
                onClick={() => setLightbox(lightbox - 1)}>← {L(lang, 'Previous', 'Na baya')}</button>
              <button type="button" className={chip} disabled={lightbox >= items.length - 1}
                aria-label={L(lang, 'Next portfolio item', 'Abu na gaba')}
                onClick={() => setLightbox(lightbox + 1)}>{L(lang, 'Next', 'Na gaba')} →</button>
              {safeHref(current.linkUrl) && (
                <a className={chip} href={safeHref(current.linkUrl) ?? undefined} target="_blank" rel="noreferrer">
                  {L(lang, 'Open link', 'Buɗe hanya')}
                </a>
              )}
              <button type="button" className={`${btn} ml-auto`} onClick={() => setLightbox(null)}
                aria-label={L(lang, 'Close portfolio viewer', 'Rufe mai duba portfolio')}>
                {L(lang, 'Close', 'Rufe')}
              </button>
            </div>
            <p className="mt-2 text-center text-xs text-slate-500">{lightbox + 1} / {items.length}</p>
          </div>
        </div>,
        document.body,
      )}
    </section>
  )
}

// --- DisputeEvidence ------------------------------------------------------

type EvidenceItem = {
  id: number; note: string; linkUrl: string; fileName: string
  downloadUrl: string; uploadedBy: string; createdAt: string
}
type TimelineEvent = {
  id: number; kind: string; title: string; body: string
  actorName: string; createdAt: string; evidence: EvidenceItem[]
}

function toEvidence(r: Rec): EvidenceItem {
  return {
    id: num(r.id), note: str(r.note ?? r.body), linkUrl: str(r.linkUrl),
    fileName: str(r.fileName ?? r.name), downloadUrl: str(r.downloadUrl ?? r.url),
    uploadedBy: str(r.uploadedBy ?? r.user ?? r.actorName), createdAt: str(r.createdAt),
  }
}

function EvidenceRow({ item, lang }: { item: EvidenceItem; lang: Language }) {
  const download = safeHref(item.downloadUrl)
  const link = safeHref(item.linkUrl)
  return (
    <li className="rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
      {item.note && <p className="text-sm text-slate-700 dark:text-slate-200">{item.note}</p>}
      <p className="mt-0.5 text-xs text-slate-500">
        {[item.uploadedBy, item.createdAt ? fmtDate(item.createdAt) : ''].filter(Boolean).join(' · ')}
      </p>
      <span className="mt-2 flex flex-wrap gap-2">
        {download && (
          <a className={chip} href={download} download={item.fileName || undefined}
            {...(download.startsWith('/') ? {} : { target: '_blank', rel: 'noreferrer' })}
            aria-label={L(lang, `Download evidence file ${item.fileName || ''}`.trim(), 'Sauke fayil ɗin shaida')}>
            ⬇ {item.fileName || L(lang, 'Download file', 'Sauke fayil')}
          </a>
        )}
        {link && (
          <a className={chip} href={link} target="_blank" rel="noreferrer"
            aria-label={L(lang, 'Open evidence link', 'Buɗe hanyar shaida')}>
            {L(lang, 'Open link', 'Buɗe hanya')}
          </a>
        )}
      </span>
    </li>
  )
}

export function DisputeEvidence({ contractId, lang = 'en' }: {
  contractId: number
  lang?: Language
}) {
  const [events, setEvents] = useState<TimelineEvent[] | null>(null)
  const [looseEvidence, setLooseEvidence] = useState<EvidenceItem[]>([])
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const [linkUrl, setLinkUrl] = useState('')
  const [file, setFile] = useState<File | null>(null)
  const [busy, setBusy] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)

  const load = useCallback(async () => {
    setError('')
    try {
      const data = await api<unknown>(`/api/contracts/${contractId}/dispute/timeline`)
      const root = asRec(data)
      setEvents(asList(data, 'events', 'timeline').map((r) => ({
        id: num(r.id), kind: str(r.kind ?? r.type), title: str(r.title),
        body: str(r.body ?? r.note), actorName: str(r.actorName ?? r.user ?? r.actor),
        createdAt: str(r.createdAt),
        evidence: Array.isArray(r.evidence) ? (r.evidence as unknown[]).map((e) => toEvidence(asRec(e))) : r.evidence ? [toEvidence(asRec(r.evidence))] : [],
      })))
      setLooseEvidence(Array.isArray(root.evidence)
        ? (root.evidence as unknown[]).map((e) => toEvidence(asRec(e))) : [])
    } catch (e) { setError(errText(e)) }
  }, [contractId])
  useEffect(() => { void load() }, [load])

  const submit = async () => {
    if (!note.trim() && !linkUrl.trim() && !file) {
      toast(L(lang, 'Add a note, a link or a file first', 'Ƙara bayani, hanya ko fayil tukuna'), 'error'); return
    }
    if (linkUrl.trim() && !safeHref(linkUrl)) {
      toast(L(lang, 'Link must start with https://', 'Hanya dole ta fara da https://'), 'error'); return
    }
    setBusy(true)
    try {
      const form = new FormData()
      form.append('note', note.trim())
      form.append('linkUrl', linkUrl.trim())
      if (file) form.append('file', file)
      await multipart(`/api/contracts/${contractId}/dispute/evidence`, form)
      setNote(''); setLinkUrl(''); setFile(null)
      if (fileRef.current) fileRef.current.value = ''
      toast(L(lang, 'Evidence submitted', 'An aika shaida'), 'success')
      await load()
    } catch (e) { toast(errText(e), 'error') }
    finally { setBusy(false) }
  }

  if (!events && !error) return <LoadingCard label={L(lang, 'Loading dispute timeline…', 'Ana ɗaukar tarihin jayayya…')} />
  if (error && !events) return <ErrorCard lang={lang} message={error} onRetry={() => void load()} />
  return (
    <section className={card} aria-label={L(lang, 'Dispute timeline and evidence', 'Tarihin jayayya da shaida')}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">
        {L(lang, 'Dispute timeline & evidence', 'Tarihin jayayya da shaida')}
      </h2>
      {error && <p role="status" className="mt-1 text-sm text-red-600 dark:text-red-400">{error}</p>}
      {(events ?? []).length === 0 && looseEvidence.length === 0 ? (
        <p className="mt-2 text-sm text-slate-500">
          {L(lang, 'No dispute activity yet. Anything submitted here becomes part of the case record both sides and the reviewer can see.',
            'Babu wani abu a jayayya tukuna. Duk abin da aka aika nan zai zama cikin bayanan ƙara da ɓangarorin biyu da mai dubawa za su gani.')}
        </p>
      ) : (
        <ol className="relative mt-4 space-y-4 border-l-2 border-slate-200 pl-5 dark:border-slate-700">
          {(events ?? []).map((ev, i) => (
            <li key={ev.id || i} className="relative">
              <span aria-hidden="true" className="absolute -left-[1.65rem] top-1 h-3 w-3 rounded-full bg-amber-500 ring-4 ring-white dark:ring-slate-900" />
              <p className="font-semibold text-slate-900 dark:text-white">
                {ev.title || ev.kind.replaceAll('_', ' ') || L(lang, 'Update', 'Sabuntawa')}
              </p>
              <p className="text-xs text-slate-500">
                {[ev.actorName, ev.createdAt ? fmtDate(ev.createdAt) : ''].filter(Boolean).join(' · ')}
              </p>
              {ev.body && <p className="mt-1 text-sm text-slate-600 dark:text-slate-300">{ev.body}</p>}
              {ev.evidence.length > 0 && (
                <ul className="mt-2 space-y-2">
                  {ev.evidence.map((item, j) => <EvidenceRow key={item.id || j} item={item} lang={lang} />)}
                </ul>
              )}
            </li>
          ))}
        </ol>
      )}
      {looseEvidence.length > 0 && (
        <div className="mt-4">
          <h3 className="font-bold text-slate-900 dark:text-white">{L(lang, 'Submitted evidence', 'Shaidar da aka aika')}</h3>
          <ul className="mt-2 space-y-2">
            {looseEvidence.map((item, j) => <EvidenceRow key={item.id || j} item={item} lang={lang} />)}
          </ul>
        </div>
      )}

      <form className="mt-5 border-t border-slate-100 pt-4 dark:border-slate-800"
        onSubmit={(e) => { e.preventDefault(); void submit() }}>
        <h3 className="font-bold text-slate-900 dark:text-white">{L(lang, 'Add evidence', 'Ƙara shaida')}</h3>
        <label className="mt-2 block text-sm font-semibold text-slate-700 dark:text-slate-200">
          {L(lang, 'Note — what happened, in your own words', 'Bayani — abin da ya faru, da kalmominka')}
          <textarea className={`${input} mt-1`} value={note} rows={3} maxLength={2000}
            onChange={(e) => setNote(e.target.value)} />
        </label>
        <label className="mt-2 block text-sm font-semibold text-slate-700 dark:text-slate-200">
          {L(lang, 'Link (optional)', 'Hanya (ba dole ba)')}
          <input className={`${input} mt-1`} value={linkUrl} inputMode="url" autoCapitalize="none"
            onChange={(e) => setLinkUrl(e.target.value)} placeholder="https://…" />
        </label>
        <label className="mt-2 block text-sm font-semibold text-slate-700 dark:text-slate-200">
          {L(lang, 'File (optional) — screenshot, receipt or document', 'Fayil (ba dole ba) — hoton allo, rasit ko takarda')}
          <input ref={fileRef} type="file" className="mt-1 block min-h-11 w-full text-sm text-slate-600 dark:text-slate-300"
            aria-label={L(lang, 'Evidence file', 'Fayil ɗin shaida')}
            onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
        </label>
        {file && <p className="mt-1 text-xs text-slate-500">{file.name}</p>}
        <button type="submit" className={`${btn} mt-3`} disabled={busy}>
          {busy ? L(lang, 'Submitting…', 'Ana aikawa…') : L(lang, 'Submit evidence', 'Aika shaida')}
        </button>
      </form>
    </section>
  )
}

// --- BusinessVerification -------------------------------------------------

export type BusinessVerificationStatus = 'none' | 'pending' | 'approved' | 'rejected'
type BusinessVerificationData = {
  status: BusinessVerificationStatus; businessName: string
  registrationNumber: string; adminNote: string
  submittedAt: string; reviewedAt: string; documentName: string
}
const toStatus = (v: unknown): BusinessVerificationStatus =>
  v === 'pending' || v === 'approved' || v === 'rejected' ? v : 'none'
function toBusinessVerification(r: Rec): BusinessVerificationData {
  const inner = asRec(r.verification ?? r.latest ?? r)
  return {
    status: toStatus(inner.status), businessName: str(inner.businessName),
    registrationNumber: str(inner.registrationNumber ?? inner.regNumber),
    adminNote: str(inner.adminNote ?? inner.reviewNote ?? inner.note),
    submittedAt: str(inner.submittedAt ?? inner.createdAt),
    reviewedAt: str(inner.reviewedAt), documentName: str(inner.documentName ?? inner.docName),
  }
}
const STATUS_STYLE: Record<BusinessVerificationStatus, string> = {
  none: 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300',
  pending: 'bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-300',
  approved: 'bg-green-100 text-green-800 dark:bg-green-950 dark:text-green-300',
  rejected: 'bg-red-100 text-red-700 dark:bg-red-950 dark:text-red-300',
}
function StatusPill({ status, lang }: { status: BusinessVerificationStatus; lang: Language }) {
  const label = {
    none: L(lang, 'Not submitted', 'Ba a aika ba'),
    pending: L(lang, 'Pending review', 'Ana jira a duba'),
    approved: L(lang, 'Approved', 'An amince'),
    rejected: L(lang, 'Rejected', 'An ƙi'),
  }[status]
  return <span className={`inline-flex min-h-8 items-center rounded-full px-3 py-1 text-xs font-extrabold ${STATUS_STYLE[status]}`}>{label}</span>
}

export function BusinessVerification({ lang = 'en' }: { lang?: Language }) {
  const [data, setData] = useState<BusinessVerificationData | null>(null)
  const [error, setError] = useState('')
  const [businessName, setBusinessName] = useState('')
  const [registrationNumber, setRegistrationNumber] = useState('')
  const [note, setNote] = useState('')
  const [documentFile, setDocumentFile] = useState<File | null>(null)
  const [busy, setBusy] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)

  const load = useCallback(async () => {
    setError('')
    try {
      const raw = asRec(await api<unknown>('/api/me/business-verification'))
      const parsed = toBusinessVerification(raw)
      setData(parsed)
      setBusinessName((prev) => prev || parsed.businessName)
      setRegistrationNumber((prev) => prev || parsed.registrationNumber)
    } catch (e) {
      if ((e as { status?: number })?.status === 404) {
        setData({ status: 'none', businessName: '', registrationNumber: '', adminNote: '', submittedAt: '', reviewedAt: '', documentName: '' })
      } else setError(errText(e))
    }
  }, [])
  useEffect(() => { void load() }, [load])

  const submit = async () => {
    if (!businessName.trim()) {
      toast(L(lang, 'Enter your registered business name', 'Shigar da sunan kasuwancinka da aka yi wa rajista'), 'error'); return
    }
    if (!documentFile) {
      toast(L(lang, 'Attach your registration document (CAC certificate or similar)', 'Haɗa takardar rajistarka (takardar CAC ko makamanciyarta)'), 'error'); return
    }
    setBusy(true)
    try {
      const form = new FormData()
      form.append('businessName', businessName.trim())
      form.append('regNumber', registrationNumber.trim())
      form.append('docType', 'cac_certificate')
      form.append('note', note.trim())
      form.append('file', documentFile)
      await multipart('/api/me/business-verification', form)
      setDocumentFile(null); setNote('')
      if (fileRef.current) fileRef.current.value = ''
      toast(L(lang, 'Business verification submitted for review', 'An aika tabbatar da kasuwanci don dubawa'), 'success')
      await load()
    } catch (e) { toast(errText(e), 'error') }
    finally { setBusy(false) }
  }

  if (!data && !error) return <LoadingCard label={L(lang, 'Loading business verification…', 'Ana ɗaukar tabbatar da kasuwanci…')} />
  if (error && !data) return <ErrorCard lang={lang} message={error} onRetry={() => void load()} />
  const canSubmit = data?.status === 'none' || data?.status === 'rejected'
  return (
    <section className={card} aria-label={L(lang, 'Business verification', 'Tabbatar da kasuwanci')}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="min-w-0 flex-1 font-extrabold text-slate-900 dark:text-white">
          {L(lang, 'Business verification', 'Tabbatar da kasuwanci')}
        </h2>
        {data && <StatusPill status={data.status} lang={lang} />}
      </div>
      <p className="mt-1 text-sm text-slate-500">
        {L(lang, 'Verify your registered business to earn a business badge clients can trust.',
          'Tabbatar da kasuwancinka da aka yi wa rajista don samun alamar kasuwanci da abokan ciniki za su amince da ita.')}
      </p>
      {data && data.status !== 'none' && (
        <dl className="mt-3 space-y-1 text-sm">
          {data.businessName && (
            <div className="flex gap-2"><dt className="text-slate-500">{L(lang, 'Business', 'Kasuwanci')}:</dt>
              <dd className="font-semibold text-slate-900 dark:text-white">{data.businessName}</dd></div>
          )}
          {data.registrationNumber && (
            <div className="flex gap-2"><dt className="text-slate-500">{L(lang, 'Registration no.', 'Lambar rajista')}:</dt>
              <dd className="font-semibold text-slate-900 dark:text-white">{data.registrationNumber}</dd></div>
          )}
          {data.submittedAt && (
            <div className="flex gap-2"><dt className="text-slate-500">{L(lang, 'Submitted', 'An aika')}:</dt>
              <dd className="font-semibold text-slate-900 dark:text-white">{fmtDate(data.submittedAt)}</dd></div>
          )}
          {data.documentName && (
            <div className="flex gap-2"><dt className="text-slate-500">{L(lang, 'Document', 'Takarda')}:</dt>
              <dd className="font-semibold text-slate-900 dark:text-white">{data.documentName}</dd></div>
          )}
          {data.adminNote && (
            <p className="rounded-2xl bg-slate-50 px-4 py-3 text-slate-600 dark:bg-slate-800/60 dark:text-slate-300">
              {L(lang, 'Reviewer note', 'Bayanan mai dubawa')}: {data.adminNote}
            </p>
          )}
        </dl>
      )}
      {data?.status === 'pending' && (
        <p className="mt-3 text-sm text-slate-500">
          {L(lang, 'Your documents are being reviewed. We will notify you when there is a decision.',
            'Ana duba takardunka. Za mu sanar da kai idan an yanke shawara.')}
        </p>
      )}
      {data?.status === 'approved' && (
        <p className="mt-3 text-sm font-semibold text-green-700 dark:text-green-400">
          ✓ {L(lang, 'Your business is verified.', 'An tabbatar da kasuwancinka.')}
        </p>
      )}
      {canSubmit && (
        <form className="mt-4 border-t border-slate-100 pt-4 dark:border-slate-800"
          onSubmit={(e) => { e.preventDefault(); void submit() }}>
          {data?.status === 'rejected' && (
            <p className="mb-2 text-sm text-slate-500">
              {L(lang, 'Fix the issue in the reviewer note above, then submit again.',
                'Gyara matsalar da ke cikin bayanan mai dubawa a sama, sannan ka sake aikawa.')}
            </p>
          )}
          <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200">
            {L(lang, 'Registered business name', 'Sunan kasuwanci da aka yi wa rajista')}
            <input className={`${input} mt-1`} value={businessName} maxLength={120} required
              onChange={(e) => setBusinessName(e.target.value)} autoComplete="organization" />
          </label>
          <label className="mt-2 block text-sm font-semibold text-slate-700 dark:text-slate-200">
            {L(lang, 'Registration number (e.g. CAC RC number)', 'Lambar rajista (misali lambar CAC RC)')}
            <input className={`${input} mt-1`} value={registrationNumber} maxLength={60}
              onChange={(e) => setRegistrationNumber(e.target.value)} autoCapitalize="characters" />
          </label>
          <label className="mt-2 block text-sm font-semibold text-slate-700 dark:text-slate-200">
            {L(lang, 'Note for the reviewer (optional)', 'Bayani ga mai dubawa (ba dole ba)')}
            <textarea className={`${input} mt-1`} value={note} rows={2} maxLength={1000}
              onChange={(e) => setNote(e.target.value)} />
          </label>
          <label className="mt-2 block text-sm font-semibold text-slate-700 dark:text-slate-200">
            {L(lang, 'Registration document (photo or PDF)', 'Takardar rajista (hoto ko PDF)')}
            <input ref={fileRef} type="file" accept="image/*,application/pdf"
              className="mt-1 block min-h-11 w-full text-sm text-slate-600 dark:text-slate-300"
              aria-label={L(lang, 'Registration document file', 'Fayil ɗin takardar rajista')}
              onChange={(e) => setDocumentFile(e.target.files?.[0] ?? null)} />
          </label>
          {documentFile && <p className="mt-1 text-xs text-slate-500">{documentFile.name}</p>}
          <p className="mt-2 text-xs text-slate-500">
            {L(lang, 'Your document is only used for this review and is never shown publicly.',
              'Ana amfani da takardarka ne kawai don wannan dubawa, ba a nuna ta a bainar jama’a.')}
          </p>
          <button type="submit" className={`${btn} mt-3`} disabled={busy}>
            {busy ? L(lang, 'Submitting…', 'Ana aikawa…') : L(lang, 'Submit for verification', 'Aika don tabbatarwa')}
          </button>
        </form>
      )}
    </section>
  )
}

type AdminBusinessRow = BusinessVerificationData & {
  id: number; userId: number; userName: string; username: string; downloadUrl: string
}

export function AdminBusinessVerifications({ lang = 'en' }: { lang?: Language }) {
  const { withStepUp, stepUpSheet } = useStepUp()
  const [rows, setRows] = useState<AdminBusinessRow[] | null>(null)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState<'all' | BusinessVerificationStatus>('pending')
  const [notes, setNotes] = useState<Record<number, string>>({})
  const [busyId, setBusyId] = useState(0)

  const load = useCallback(async () => {
    setError('')
    try {
      const data = await api<unknown>('/api/admin/business-verifications?status=all')
      setRows(asList(data, 'verifications', 'items').map((r) => ({
        ...toBusinessVerification(r),
        id: num(r.id), userId: num(r.userId),
        userName: str(r.userName ?? r.name), username: str(r.username),
        downloadUrl: str(r.downloadUrl),
      })))
    } catch (e) { setError(errText(e)) }
  }, [])
  useEffect(() => { void load() }, [load])

  const decide = async (row: AdminBusinessRow, action: 'approve' | 'reject') => {
    if (action === 'reject' && !window.confirm(
      L(lang, `Reject business verification for ${row.businessName || row.userName}?`,
        `A ƙi tabbatar da kasuwancin ${row.businessName || row.userName}?`))) return
    setBusyId(row.id)
    try {
      await withStepUp(action === 'approve' ? 'approve this business' : 'reject this business verification', (creds) =>
        api(`/api/admin/business-verifications/${row.id}/review`, {
          method: 'POST', body: JSON.stringify({ decision: action === 'approve' ? 'approved' : 'rejected', note: (notes[row.id] ?? '').trim(), ...creds }),
        }))
      toast(action === 'approve'
        ? L(lang, 'Business approved', 'An amince da kasuwanci')
        : L(lang, 'Business verification rejected', 'An ƙi tabbatar da kasuwanci'), 'success')
      await load()
    } catch (e) { if (!isStepUpCancelled(e)) toast(errText(e), 'error') }
    finally { setBusyId(0) }
  }

  if (!rows && !error) return <LoadingCard label={L(lang, 'Loading business verifications…', 'Ana ɗaukar tabbatar da kasuwanci…')} />
  if (error && !rows) return <ErrorCard lang={lang} message={error} onRetry={() => void load()} />
  const visible = (rows ?? []).filter((r) => filter === 'all' || r.status === filter)
  const filters: { key: 'all' | BusinessVerificationStatus; label: string }[] = [
    { key: 'pending', label: L(lang, 'Pending', 'Ana jira') },
    { key: 'approved', label: L(lang, 'Approved', 'An amince') },
    { key: 'rejected', label: L(lang, 'Rejected', 'An ƙi') },
    { key: 'all', label: L(lang, 'All', 'Duka') },
  ]
  return (
    <section className={card} aria-label={L(lang, 'Business verification reviews', 'Dubawar tabbatar da kasuwanci')}>
      {stepUpSheet}
      <h2 className="font-extrabold text-slate-900 dark:text-white">
        {L(lang, 'Business verifications', 'Tabbatar da kasuwanci')}
      </h2>
      {error && <p role="status" className="mt-1 text-sm text-red-600 dark:text-red-400">{error}</p>}
      <div className="mt-3 flex flex-wrap gap-2" role="group" aria-label={L(lang, 'Filter by status', 'Tace bisa matsayi')}>
        {filters.map((f) => (
          <button key={f.key} type="button" aria-pressed={filter === f.key}
            className={filter === f.key ? btn : chip} onClick={() => setFilter(f.key)}>
            {f.label} ({f.key === 'all' ? (rows ?? []).length : (rows ?? []).filter((r) => r.status === f.key).length})
          </button>
        ))}
        <button type="button" className={chip} onClick={() => void load()}
          aria-label={L(lang, 'Refresh business verifications', 'Sabunta jerin')}>
          {L(lang, 'Refresh', 'Sabunta')}
        </button>
      </div>
      {visible.length === 0 ? (
        <p className="mt-3 text-sm text-slate-500">
          {L(lang, 'Nothing here right now.', 'Babu komai a nan yanzu.')}
        </p>
      ) : (
        <ul className="mt-3 space-y-3">
          {visible.map((row) => {
            const download = safeHref(row.downloadUrl) ?? `/api/admin/business-verifications/${row.id}/document`
            return (
              <li key={row.id} className="rounded-2xl border border-slate-200 p-4 dark:border-slate-700">
                <div className="flex flex-wrap items-center gap-2">
                  <p className="min-w-0 flex-1 font-extrabold text-slate-900 dark:text-white">
                    {row.businessName || L(lang, 'Unnamed business', 'Kasuwanci ba suna')}
                  </p>
                  <StatusPill status={row.status} lang={lang} />
                </div>
                <p className="mt-1 text-sm text-slate-500">
                  {[row.userName, row.username ? `@${row.username}` : '',
                    row.registrationNumber ? `${L(lang, 'Reg.', 'Rajista')} ${row.registrationNumber}` : '',
                    row.submittedAt ? fmtDate(row.submittedAt) : ''].filter(Boolean).join(' · ')}
                </p>
                {row.adminNote && <p className="mt-1 text-sm text-slate-500">{L(lang, 'Note', 'Bayani')}: {row.adminNote}</p>}
                <div className="mt-3 flex flex-wrap gap-2">
                  <a className={chip} href={download} download={row.documentName || undefined}
                    aria-label={L(lang, `Download document for ${row.businessName}`, `Sauke takardar ${row.businessName}`)}>
                    ⬇ {row.documentName || L(lang, 'Document', 'Takarda')}
                  </a>
                </div>
                {row.status === 'pending' && (
                  <>
                    <label className="mt-3 block text-sm font-semibold text-slate-700 dark:text-slate-200">
                      {L(lang, 'Reviewer note (sent to the user)', 'Bayanan mai dubawa (za a aika wa mai amfani)')}
                      <input className={`${input} mt-1`} value={notes[row.id] ?? ''} maxLength={500}
                        onChange={(e) => setNotes({ ...notes, [row.id]: e.target.value })}
                        placeholder={L(lang, 'e.g. Certificate name does not match', 'misali: Sunan takarda bai dace ba')} />
                    </label>
                    <div className="mt-3 flex flex-wrap gap-2">
                      <button type="button" className={btn} disabled={busyId === row.id}
                        aria-label={L(lang, `Approve ${row.businessName}`, `Amince da ${row.businessName}`)}
                        onClick={() => void decide(row, 'approve')}>
                        {L(lang, 'Approve', 'Amince')}
                      </button>
                      <button type="button" className={btnDanger} disabled={busyId === row.id}
                        aria-label={L(lang, `Reject ${row.businessName}`, `Ƙi ${row.businessName}`)}
                        onClick={() => void decide(row, 'reject')}>
                        {L(lang, 'Reject', 'Ƙi')}
                      </button>
                    </div>
                  </>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}

// --- Ask Kudi voice helpers -----------------------------------------------
export { speakText, stopSpeaking, VoiceInputButton, installClientErrorReporting } from './voice'

type AdminClientError = {
  id: number; kind: string; message: string; stack: string
  path: string; createdAt: string; resolved: boolean; count: number
}

export function AdminClientErrors({ lang = 'en' }: { lang?: Language }) {
  const [rows, setRows] = useState<AdminClientError[] | null>(null)
  const [error, setError] = useState('')
  const [showResolved, setShowResolved] = useState(false)
  const [busyId, setBusyId] = useState(0)

  const load = useCallback(async () => {
    setError('')
    try {
      const data = await api<unknown>('/api/admin/client-errors')
      setRows(asList(data, 'errors', 'items').map((r) => ({
        id: num(r.id), kind: str(r.kind), message: str(r.message),
        stack: str(r.stack), path: str(r.path), createdAt: str(r.createdAt),
        resolved: r.resolved === true || str(r.resolvedAt) !== '',
        count: num(r.count),
      })))
    } catch (e) { setError(errText(e)) }
  }, [])
  useEffect(() => { void load() }, [load])

  const resolve = async (row: AdminClientError) => {
    setBusyId(row.id)
    try {
      await api(`/api/admin/client-errors/${row.id}/resolve`, { method: 'POST', body: '{}' })
      setRows((prev) => (prev ?? []).map((r) => r.id === row.id ? { ...r, resolved: true } : r))
      toast(L(lang, 'Error marked resolved', 'An yi wa kuskure alamar an gyara'), 'success')
    } catch (e) { toast(errText(e), 'error') }
    finally { setBusyId(0) }
  }

  if (!rows && !error) return <LoadingCard label={L(lang, 'Loading client errors…', 'Ana ɗaukar kurakuran app…')} />
  if (error && !rows) return <ErrorCard lang={lang} message={error} onRetry={() => void load()} />
  const visible = (rows ?? []).filter((r) => showResolved || !r.resolved)
  const openCount = (rows ?? []).filter((r) => !r.resolved).length
  return (
    <section className={card} aria-label={L(lang, 'Client errors', 'Kurakuran app')}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="min-w-0 flex-1 font-extrabold text-slate-900 dark:text-white">
          {L(lang, 'Client errors', 'Kurakuran app')} ({openCount} {L(lang, 'open', 'a buɗe')})
        </h2>
        <button type="button" className={chip} aria-pressed={showResolved}
          onClick={() => setShowResolved((v) => !v)}>
          {showResolved ? L(lang, 'Hide resolved', 'Ɓoye waɗanda aka gyara') : L(lang, 'Show resolved', 'Nuna waɗanda aka gyara')}
        </button>
        <button type="button" className={chip} onClick={() => void load()}
          aria-label={L(lang, 'Refresh client errors', 'Sabunta kurakuran app')}>
          {L(lang, 'Refresh', 'Sabunta')}
        </button>
      </div>
      {error && <p role="status" className="mt-1 text-sm text-red-600 dark:text-red-400">{error}</p>}
      {visible.length === 0 ? (
        <p className="mt-3 text-sm text-slate-500">
          {openCount === 0
            ? L(lang, 'No open client errors. 🎉', 'Babu kurakuran app da ke buɗe. 🎉')
            : L(lang, 'Nothing to show with this filter.', 'Babu abin nunawa da wannan tacewa.')}
        </p>
      ) : (
        <ul className="mt-3 space-y-3">
          {visible.map((row) => (
            <li key={row.id} className={`rounded-2xl border p-4 ${row.resolved
              ? 'border-slate-200 opacity-60 dark:border-slate-700'
              : 'border-red-200 dark:border-red-900'}`}>
              <p className="break-words font-semibold text-slate-900 dark:text-white">{row.message || '(no message)'}</p>
              <p className="mt-1 flex flex-wrap gap-x-3 text-xs text-slate-500">
                {row.path && <span>{row.path}</span>}
                {row.kind && <span>{row.kind}</span>}
                {row.createdAt && <span>{fmtDate(row.createdAt)}</span>}
                {row.count > 1 && <span>×{row.count}</span>}
                {row.resolved && <span className="font-bold text-green-700 dark:text-green-400">{L(lang, 'Resolved', 'An gyara')}</span>}
              </p>
              {row.stack && (
                <details className="mt-2">
                  <summary className="flex min-h-11 cursor-pointer items-center text-sm font-semibold text-amber-700 dark:text-amber-400">
                    {L(lang, 'Stack trace', 'Bayanan kuskure')}
                  </summary>
                  <pre className="mt-1 max-h-56 overflow-auto rounded-2xl bg-slate-50 p-3 text-xs text-slate-600 dark:bg-slate-800/60 dark:text-slate-300">{row.stack}</pre>
                </details>
              )}
              {!row.resolved && (
                <button type="button" className={`${chip} mt-2`} disabled={busyId === row.id}
                  aria-label={L(lang, `Mark error resolved: ${row.message}`, 'Yi wa kuskure alamar an gyara')}
                  onClick={() => void resolve(row)}>
                  {L(lang, 'Mark resolved', 'Yi alamar an gyara')}
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

// --- WebRTC calls ---------------------------------------------------------
// Poll-based signaling (contracts in the file header). A single shared
// poller fans signals out to every mounted CallButton/IncomingCalls, so
// a signal is fetched once even when both are mounted, and the cursor
// never double-advances. One call at a time per tab: `activeCallId`
// is the module-level lock; a second incoming offer while busy gets an
// automatic 'busy' reply. Note: if the component that started a call
// unmounts (e.g. leaving Messages), the call ends — keep it mounted
// for the call's duration, or lift CallButton higher in the tree.

export type CallMedia = 'audio' | 'video'
type SignalKind = 'offer' | 'answer' | 'ice' | 'end' | 'decline' | 'busy'
type CallSignal = {
  id: string; callId: string; kind: SignalKind; fromUserId: number
  fromName: string; media: CallMedia; payload: unknown; createdAt: string
}

const SIGNAL_POLL_MS = 1800
const RING_TIMEOUT_MS = 45000
let activeCallId: string | null = null

function parseSignal(raw: Rec): CallSignal | null {
  const kind = str(raw.kind ?? raw.type)
  if (!['offer', 'answer', 'ice', 'end', 'decline', 'busy'].includes(kind)) return null
  const callId = str(raw.callId)
  const fromUserId = num(raw.fromUserId ?? raw.fromId ?? raw.senderId)
  if (!callId || !fromUserId) return null
  let payload: unknown = raw.payload ?? raw.data ?? null
  if (typeof payload === 'string') {
    try { payload = JSON.parse(payload) as unknown } catch { /* keep string */ }
  }
  return {
    id: str(raw.id), callId, kind: kind as SignalKind, fromUserId,
    fromName: str(raw.fromName ?? raw.fromUsername),
    media: raw.media === 'video' ? 'video' : 'audio',
    payload, createdAt: str(raw.createdAt),
  }
}

type SignalHandler = (signal: CallSignal) => void
const signalBus = {
  handlers: new Set<SignalHandler>(),
  timer: undefined as number | undefined,
  cursor: 0,
  seen: new Set<string>(),
  polling: false,
  failures: 0,
  myId: 0,
  myIdTried: false,
}

async function pollSignals(): Promise<void> {
  if (signalBus.polling || signalBus.handlers.size === 0) return
  signalBus.polling = true
  try {
    if (!signalBus.myIdTried) {
      signalBus.myIdTried = true
      // Plain fetch: a signed-out 401 here must not sign anyone out.
      const me = await fetch('/api/me', { credentials: 'same-origin' })
        .then((r) => (r.ok ? r.json() as Promise<Rec> : null)).catch(() => null)
      if (me) signalBus.myId = num(me.id)
    }
    const res = await fetch(`/api/calls/signals?since=${signalBus.cursor}`, {
      credentials: 'same-origin', headers: { Accept: 'application/json' },
      signal: AbortSignal.timeout(10000),
    })
    if (!res.ok) throw new Error(`signals ${res.status}`)
    const data = asRec(await res.json().catch(() => ({})))
    const rows = asList(data, 'signals')
    let maxId = signalBus.cursor
    for (const row of rows) {
      const idNum = num(row.id)
      if (idNum > maxId) maxId = idNum
      const signal = parseSignal(row)
      if (!signal) continue
      if (signal.id) {
        if (signalBus.seen.has(signal.id)) continue
        signalBus.seen.add(signal.id)
        if (signalBus.seen.size > 500) signalBus.seen = new Set([...signalBus.seen].slice(-250))
      }
      if (signalBus.myId && signal.fromUserId === signalBus.myId) continue // own echo
      for (const handler of [...signalBus.handlers]) {
        try { handler(signal) } catch { /* one handler must not break the bus */ }
      }
    }
    const serverCursor = num(data.cursor ?? data.nextSince)
    signalBus.cursor = Math.max(signalBus.cursor, serverCursor, maxId)
    signalBus.failures = 0
  } catch {
    signalBus.failures += 1
  } finally {
    signalBus.polling = false
    if (signalBus.handlers.size > 0) {
      // Back off on failure (signed out / endpoint missing): 1.8s -> 30s cap.
      const delay = signalBus.failures === 0
        ? SIGNAL_POLL_MS
        : Math.min(30000, SIGNAL_POLL_MS * 2 ** signalBus.failures)
      signalBus.timer = window.setTimeout(() => void pollSignals(), delay)
    }
  }
}

function subscribeSignals(handler: SignalHandler): () => void {
  signalBus.handlers.add(handler)
  if (signalBus.handlers.size === 1) void pollSignals()
  return () => {
    signalBus.handlers.delete(handler)
    if (signalBus.handlers.size === 0 && signalBus.timer !== undefined) {
      window.clearTimeout(signalBus.timer)
      signalBus.timer = undefined
    }
  }
}

/** Returns false when the signal could not be delivered. */
async function sendSignal(
  toUserId: number, callId: string, kind: SignalKind, media: CallMedia, payload: unknown,
): Promise<boolean> {
  try {
    const res = await fetch('/api/calls/signal', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      // kind/type and payload/data aliases: either backend naming works.
      body: JSON.stringify({ toUserId, callId, kind, type: kind, media, payload, data: payload }),
      signal: AbortSignal.timeout(10000),
    })
    return res.ok
  } catch { return false }
}

async function fetchIceServers(): Promise<RTCIceServer[]> {
  const fallback: RTCIceServer[] = [{ urls: 'stun:stun.l.google.com:19302' }]
  try {
    const res = await fetch('/api/calls/ice-config', {
      credentials: 'same-origin', headers: { Accept: 'application/json' },
      signal: AbortSignal.timeout(10000),
    })
    if (!res.ok) return fallback
    const data: unknown = await res.json().catch(() => null)
    const list = Array.isArray(data)
      ? data
      : asRec(data).iceServers ?? asRec(data).servers
        ?? asRec(asRec(data).config).iceServers
    if (!Array.isArray(list)) return fallback
    const servers = list
      .map((raw) => asRec(raw))
      .filter((s) => typeof s.urls === 'string' || Array.isArray(s.urls))
      .map((s) => ({
        urls: s.urls as string | string[],
        ...(typeof s.username === 'string' ? { username: s.username } : {}),
        ...(typeof s.credential === 'string' ? { credential: s.credential } : {}),
      }))
    return servers.length > 0 ? servers : fallback
  } catch { return fallback }
}

function extractSdp(payload: unknown): RTCSessionDescriptionInit | null {
  const root = asRec(payload)
  const inner = asRec(root.sdp && typeof root.sdp === 'object' ? root.sdp : root)
  const type = str(inner.type)
  const sdp = typeof inner.sdp === 'string' ? inner.sdp : ''
  if ((type === 'offer' || type === 'answer') && sdp) return { type, sdp }
  return null
}
function extractIce(payload: unknown): RTCIceCandidateInit | null {
  const root = asRec(payload)
  const inner = asRec(root.candidate && typeof root.candidate === 'object' ? root.candidate : root)
  if (typeof inner.candidate === 'string') {
    return {
      candidate: inner.candidate,
      sdpMid: typeof inner.sdpMid === 'string' ? inner.sdpMid : null,
      sdpMLineIndex: typeof inner.sdpMLineIndex === 'number' ? inner.sdpMLineIndex : null,
      usernameFragment: typeof inner.usernameFragment === 'string' ? inner.usernameFragment : undefined,
    }
  }
  return null
}

type CallPhase = 'idle' | 'calling' | 'ringing' | 'connecting' | 'active'
type IncomingOffer = {
  callId: string; fromUserId: number; fromName: string
  media: CallMedia; sdp: RTCSessionDescriptionInit
}

function useCallEngine(lang: Language, role: 'caller' | 'callee') {
  const [phase, setPhaseState] = useState<CallPhase>('idle')
  const [peer, setPeer] = useState<{ id: number; name: string } | null>(null)
  const [media, setMedia] = useState<CallMedia>('audio')
  const [incoming, setIncomingState] = useState<IncomingOffer | null>(null)
  const [muted, setMuted] = useState(false)
  const [cameraOff, setCameraOff] = useState(false)
  const [localStream, setLocalStream] = useState<MediaStream | null>(null)
  const [remoteStream, setRemoteStream] = useState<MediaStream | null>(null)
  const [seconds, setSeconds] = useState(0)

  const phaseRef = useRef<CallPhase>('idle')
  const incomingRef = useRef<IncomingOffer | null>(null)
  const pcRef = useRef<RTCPeerConnection | null>(null)
  const localRef = useRef<MediaStream | null>(null)
  const callIdRef = useRef('')
  const peerIdRef = useRef(0)
  const mediaRef = useRef<CallMedia>('audio')
  const remoteDescSetRef = useRef(false)
  const iceQueueRef = useRef<RTCIceCandidateInit[]>([])
  const ringTimerRef = useRef<number | undefined>(undefined)
  const langRef = useRef(lang)
  langRef.current = lang
  const t = useCallback((en: string, ha: string) => L(langRef.current, en, ha), [])

  const setPhase = useCallback((next: CallPhase) => {
    phaseRef.current = next
    setPhaseState(next)
  }, [])
  const setIncoming = useCallback((next: IncomingOffer | null) => {
    incomingRef.current = next
    setIncomingState(next)
  }, [])

  const cleanup = useCallback((opts?: { notify?: SignalKind; message?: string }) => {
    const callId = callIdRef.current
    const peerId = peerIdRef.current
    if (opts?.notify && callId && peerId) {
      void sendSignal(peerId, callId, opts.notify, mediaRef.current, null)
    }
    if (ringTimerRef.current !== undefined) {
      window.clearTimeout(ringTimerRef.current)
      ringTimerRef.current = undefined
    }
    try { navigator.vibrate?.(0) } catch { /* unsupported */ }
    if (pcRef.current) {
      pcRef.current.onicecandidate = null
      pcRef.current.ontrack = null
      pcRef.current.onconnectionstatechange = null
      pcRef.current.oniceconnectionstatechange = null
      try { pcRef.current.close() } catch { /* already closed */ }
      pcRef.current = null
    }
    localRef.current?.getTracks().forEach((track) => track.stop())
    localRef.current = null
    if (activeCallId && activeCallId === callId) activeCallId = null
    callIdRef.current = ''
    peerIdRef.current = 0
    remoteDescSetRef.current = false
    iceQueueRef.current = []
    setLocalStream(null)
    setRemoteStream(null)
    setIncoming(null)
    setPeer(null)
    setMuted(false)
    setCameraOff(false)
    setSeconds(0)
    setPhase('idle')
    if (opts?.message) toast(opts.message, 'info')
  }, [setIncoming, setPhase])

  const acquireMedia = useCallback(async (
    requested: CallMedia,
  ): Promise<{ stream: MediaStream; media: CallMedia } | null> => {
    if (!navigator.mediaDevices?.getUserMedia) {
      toast(t('Calls need a secure connection (HTTPS) and a browser with microphone access.',
        'Kira yana buƙatar amintacciyar haɗi (HTTPS) da browser mai makirufo.'), 'error')
      return null
    }
    const audio: MediaTrackConstraints = { echoCancellation: true, noiseSuppression: true }
    try {
      const stream = await navigator.mediaDevices.getUserMedia(
        requested === 'video' ? { audio, video: { facingMode: 'user' } } : { audio })
      return { stream, media: requested }
    } catch (e) {
      const name = e instanceof Error ? e.name : ''
      if (requested === 'video') {
        // Camera denied/missing but mic may still work: fall back to audio.
        try {
          const stream = await navigator.mediaDevices.getUserMedia({ audio })
          toast(t('Camera unavailable — continuing with audio only.',
            'Kamera ba ta samuwa — za a ci gaba da murya kawai.'), 'info')
          return { stream, media: 'audio' }
        } catch { /* fall through to the denial message */ }
      }
      toast(name === 'NotAllowedError' || name === 'SecurityError'
        ? t('Microphone permission was denied — allow it in your browser to make calls.',
            'An ƙi izinin makirufo — ka ba da izini a browser ɗinka don yin kira.')
        : name === 'NotFoundError' || name === 'OverconstrainedError'
          ? t('No microphone was found on this device.', 'Ba a sami makirufo a wannan na’ura ba.')
          : t('Could not start the microphone or camera.', 'Ba a iya fara makirufo ko kamera ba.'), 'error')
      return null
    }
  }, [t])

  const createPeerConnection = useCallback(async (
    peerId: number, callId: string, callMedia: CallMedia,
  ): Promise<RTCPeerConnection> => {
    const pc = new RTCPeerConnection({ iceServers: await fetchIceServers() })
    pc.onicecandidate = (e) => {
      if (e.candidate) void sendSignal(peerId, callId, 'ice', callMedia, e.candidate.toJSON())
    }
    pc.ontrack = (e) => {
      const stream = e.streams[0] ?? new MediaStream([e.track])
      setRemoteStream(stream)
      if (phaseRef.current === 'connecting' || phaseRef.current === 'calling') {
        if (ringTimerRef.current !== undefined) {
          window.clearTimeout(ringTimerRef.current)
          ringTimerRef.current = undefined
        }
        setPhase('active')
      }
    }
    pc.onconnectionstatechange = () => {
      if (pc.connectionState === 'connected') {
        if (ringTimerRef.current !== undefined) {
          window.clearTimeout(ringTimerRef.current)
          ringTimerRef.current = undefined
        }
        if (phaseRef.current === 'connecting' || phaseRef.current === 'calling') setPhase('active')
      } else if (pc.connectionState === 'failed') {
        cleanup({ notify: 'end', message: t('Call connection failed — check your network and try again.',
          'Haɗin kira ya kasa — duba network ɗinka ka sake gwadawa.') })
      } else if (pc.connectionState === 'closed' && phaseRef.current !== 'idle') {
        cleanup()
      }
    }
    return pc
  }, [cleanup, setPhase, t])

  const flushIceQueue = useCallback(async () => {
    const pc = pcRef.current
    if (!pc || !remoteDescSetRef.current) return
    const queued = iceQueueRef.current
    iceQueueRef.current = []
    for (const candidate of queued) {
      try { await pc.addIceCandidate(candidate) } catch { /* stale candidate */ }
    }
  }, [])

  const startCall = useCallback(async (peerId: number, peerName: string, requested: CallMedia) => {
    if (phaseRef.current !== 'idle') return
    if (activeCallId) {
      toast(t('You are already in a call.', 'Kana cikin kira tuni.'), 'info')
      return
    }
    const callId = typeof crypto !== 'undefined' && 'randomUUID' in crypto
      ? crypto.randomUUID()
      : `${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
    activeCallId = callId
    callIdRef.current = callId
    peerIdRef.current = peerId
    mediaRef.current = requested
    setPeer({ id: peerId, name: peerName })
    setMedia(requested)
    setPhase('calling')
    const acquired = await acquireMedia(requested)
    if (!acquired || callIdRef.current !== callId) {
      acquired?.stream.getTracks().forEach((track) => track.stop())
      if (callIdRef.current === callId) cleanup()
      return
    }
    mediaRef.current = acquired.media
    setMedia(acquired.media)
    localRef.current = acquired.stream
    setLocalStream(acquired.stream)
    try {
      const pc = await createPeerConnection(peerId, callId, acquired.media)
      if (callIdRef.current !== callId) { pc.close(); return }
      pcRef.current = pc
      acquired.stream.getTracks().forEach((track) => pc.addTrack(track, acquired.stream))
      const offer = await pc.createOffer()
      await pc.setLocalDescription(offer)
      const sent = await sendSignal(peerId, callId, 'offer', acquired.media,
        { type: offer.type, sdp: offer.sdp })
      if (!sent) {
        cleanup({ message: t('Could not reach the call service — try again.',
          'Ba a iya kaiwa ga hidimar kira ba — sake gwadawa.') })
        return
      }
      ringTimerRef.current = window.setTimeout(() => {
        cleanup({ notify: 'end', message: t(`${peerName} did not answer.`, `${peerName} bai amsa ba.`) })
      }, RING_TIMEOUT_MS)
    } catch {
      cleanup({ notify: 'end', message: t('Could not start the call.', 'Ba a iya fara kiran ba.') })
    }
  }, [acquireMedia, cleanup, createPeerConnection, setPhase, t])

  const acceptCall = useCallback(async () => {
    const offer = incomingRef.current
    if (!offer || phaseRef.current !== 'ringing') return
    if (ringTimerRef.current !== undefined) {
      window.clearTimeout(ringTimerRef.current)
      ringTimerRef.current = undefined
    }
    try { navigator.vibrate?.(0) } catch { /* unsupported */ }
    setIncoming(null)
    setPhase('connecting')
    const acquired = await acquireMedia(offer.media)
    if (!acquired || callIdRef.current !== offer.callId) {
      acquired?.stream.getTracks().forEach((track) => track.stop())
      if (callIdRef.current === offer.callId) cleanup({ notify: 'decline' })
      return
    }
    mediaRef.current = acquired.media
    setMedia(acquired.media)
    localRef.current = acquired.stream
    setLocalStream(acquired.stream)
    try {
      const pc = await createPeerConnection(offer.fromUserId, offer.callId, acquired.media)
      if (callIdRef.current !== offer.callId) { pc.close(); return }
      pcRef.current = pc
      acquired.stream.getTracks().forEach((track) => pc.addTrack(track, acquired.stream))
      await pc.setRemoteDescription(offer.sdp)
      remoteDescSetRef.current = true
      await flushIceQueue()
      const answer = await pc.createAnswer()
      await pc.setLocalDescription(answer)
      const sent = await sendSignal(offer.fromUserId, offer.callId, 'answer', acquired.media,
        { type: answer.type, sdp: answer.sdp })
      if (!sent) {
        cleanup({ message: t('Could not reach the call service — try again.',
          'Ba a iya kaiwa ga hidimar kira ba — sake gwadawa.') })
      }
    } catch {
      cleanup({ notify: 'end', message: t('Could not connect the call.', 'Ba a iya haɗa kiran ba.') })
    }
  }, [acquireMedia, cleanup, createPeerConnection, flushIceQueue, setIncoming, setPhase, t])

  const declineCall = useCallback(() => {
    if (phaseRef.current === 'ringing') cleanup({ notify: 'decline' })
  }, [cleanup])

  const endCall = useCallback(() => {
    if (phaseRef.current === 'ringing') cleanup({ notify: 'decline' })
    else if (phaseRef.current !== 'idle') cleanup({ notify: 'end' })
  }, [cleanup])

  const handleSignal = useCallback((signal: CallSignal) => {
    if (role === 'callee' && signal.kind === 'offer') {
      if (phaseRef.current !== 'idle' || incomingRef.current
        || (activeCallId && activeCallId !== signal.callId)) {
        void sendSignal(signal.fromUserId, signal.callId, 'busy', signal.media, null)
        return
      }
      const sdp = extractSdp(signal.payload)
      if (!sdp) return
      // A replayed/backlogged offer (first poll starts at since=0)
      // must not ring minutes later.
      if (signal.createdAt) {
        const at = new Date(signal.createdAt.includes('T')
          ? signal.createdAt : signal.createdAt.replace(' ', 'T') + 'Z').getTime()
        if (!Number.isNaN(at) && Date.now() - at > 120000) return
      }
      const offer: IncomingOffer = {
        callId: signal.callId, fromUserId: signal.fromUserId,
        fromName: signal.fromName || t('KudiCircle member', 'Memba na KudiCircle'),
        media: signal.media, sdp,
      }
      activeCallId = signal.callId
      callIdRef.current = signal.callId
      peerIdRef.current = signal.fromUserId
      mediaRef.current = signal.media
      setPeer({ id: signal.fromUserId, name: offer.fromName })
      setMedia(signal.media)
      setIncoming(offer)
      setPhase('ringing')
      try { navigator.vibrate?.([250, 120, 250, 120, 250]) } catch { /* unsupported */ }
      ringTimerRef.current = window.setTimeout(() => {
        cleanup({ notify: 'decline', message: t(`Missed call from ${offer.fromName}.`,
          `Kiran da ka rasa daga ${offer.fromName}.`) })
      }, RING_TIMEOUT_MS)
      return
    }
    if (!callIdRef.current || signal.callId !== callIdRef.current) return
    switch (signal.kind) {
      case 'answer': {
        const pc = pcRef.current
        const sdp = extractSdp(signal.payload)
        if (!pc || !sdp || remoteDescSetRef.current) return
        if (ringTimerRef.current !== undefined) {
          window.clearTimeout(ringTimerRef.current)
          ringTimerRef.current = undefined
        }
        setPhase('connecting')
        void pc.setRemoteDescription(sdp)
          .then(() => { remoteDescSetRef.current = true; return flushIceQueue() })
          .catch(() => cleanup({ notify: 'end', message: t('Could not connect the call.', 'Ba a iya haɗa kiran ba.') }))
        break
      }
      case 'ice': {
        const candidate = extractIce(signal.payload)
        if (!candidate) return
        if (pcRef.current && remoteDescSetRef.current) {
          void pcRef.current.addIceCandidate(candidate).catch(() => { /* stale */ })
        } else {
          iceQueueRef.current.push(candidate)
        }
        break
      }
      case 'end':
        cleanup({
          message: phaseRef.current === 'ringing'
            ? t(`Missed call from ${peer?.name ?? ''}.`.replace(' .', '.'), 'Kiran da ka rasa.')
            : t('Call ended.', 'Kira ya ƙare.'),
        })
        break
      case 'decline':
        cleanup({ message: t(`${peer?.name ?? 'They'} declined the call.`,
          `${peer?.name ?? 'Su'} sun ƙi kiran.`) })
        break
      case 'busy':
        cleanup({ message: t(`${peer?.name ?? 'They'} is busy on another call.`,
          `${peer?.name ?? 'Su'} suna cikin wani kira.`) })
        break
      default:
        break
    }
  }, [cleanup, flushIceQueue, peer, role, setIncoming, setPhase, t])

  const handlerRef = useRef(handleSignal)
  useEffect(() => { handlerRef.current = handleSignal })
  useEffect(() => subscribeSignals((signal) => handlerRef.current(signal)), [])

  const cleanupRef = useRef(cleanup)
  useEffect(() => { cleanupRef.current = cleanup })
  useEffect(() => () => {
    // Unmount mid-call: tell the peer and release camera/mic.
    if (phaseRef.current !== 'idle') cleanupRef.current({ notify: 'end' })
  }, [])

  useEffect(() => {
    if (phase !== 'active') return
    const timer = window.setInterval(() => setSeconds((s) => s + 1), 1000)
    return () => window.clearInterval(timer)
  }, [phase])

  const toggleMute = useCallback(() => {
    const tracks = localRef.current?.getAudioTracks() ?? []
    if (tracks.length === 0) return
    const next = !tracks[0].enabled
    tracks.forEach((track) => { track.enabled = next })
    setMuted(!next)
  }, [])
  const toggleCamera = useCallback(() => {
    const tracks = localRef.current?.getVideoTracks() ?? []
    if (tracks.length === 0) {
      toast(t('No camera track in this call.', 'Babu kamera a wannan kira.'), 'info')
      return
    }
    const next = !tracks[0].enabled
    tracks.forEach((track) => { track.enabled = next })
    setCameraOff(!next)
  }, [t])

  return {
    phase, peer, media, incoming, muted, cameraOff,
    localStream, remoteStream, seconds,
    startCall, acceptCall, declineCall, endCall, toggleMute, toggleCamera,
  }
}
type CallEngine = ReturnType<typeof useCallEngine>

function fmtDuration(total: number): string {
  const m = Math.floor(total / 60)
  const s = total % 60
  return `${m}:${String(s).padStart(2, '0')}`
}

function CallOverlay({ engine, lang }: { engine: CallEngine; lang: Language }) {
  const localVideoRef = useRef<HTMLVideoElement>(null)
  const remoteVideoRef = useRef<HTMLVideoElement>(null)
  const { phase, peer, media, localStream, remoteStream, seconds } = engine

  useEffect(() => {
    const el = localVideoRef.current
    if (el && el.srcObject !== localStream) el.srcObject = localStream
  }, [localStream, phase, engine.cameraOff])
  useEffect(() => {
    const el = remoteVideoRef.current
    if (el && el.srcObject !== remoteStream) {
      el.srcObject = remoteStream
      void el.play().catch(() => { /* autoplay policy: user tap resumes */ })
    }
  }, [remoteStream, phase])

  if (phase === 'idle' || phase === 'ringing' || !peer) return null
  const status = phase === 'calling'
    ? L(lang, `Calling ${peer.name}…`, `Ana kiran ${peer.name}…`)
    : phase === 'connecting'
      ? L(lang, 'Connecting…', 'Ana haɗawa…')
      : fmtDuration(seconds)
  const controlBtn = 'grid h-14 w-14 touch-manipulation place-items-center rounded-full text-xl transition active:scale-95'
  return createPortal(
    <div role="dialog" aria-modal="true"
      aria-label={L(lang, `Call with ${peer.name}`, `Kira tare da ${peer.name}`)}
      className="fixed inset-0 z-[90] flex flex-col bg-slate-950 text-white">
      <div className="relative min-h-0 flex-1">
        {media === 'video' && remoteStream ? (
          <video ref={remoteVideoRef} autoPlay playsInline
            aria-label={L(lang, `${peer.name}'s video`, `Bidiyon ${peer.name}`)}
            className="absolute inset-0 h-full w-full object-cover" />
        ) : (
          <>
            {/* Remote audio still needs an element to play through. */}
            <video ref={remoteVideoRef} autoPlay playsInline className="hidden"
              aria-hidden="true" />
            <div className="absolute inset-0 grid place-items-center">
              <div className="text-center">
                <span aria-hidden="true" className="mx-auto grid h-24 w-24 place-items-center rounded-full bg-amber-600 text-4xl font-extrabold">
                  {peer.name.charAt(0).toUpperCase()}
                </span>
                <p className="mt-4 text-xl font-extrabold">{peer.name}</p>
                <p role="status" aria-live="polite" className="mt-1 text-sm text-slate-300">{status}</p>
              </div>
            </div>
          </>
        )}
        {media === 'video' && (
          <p role="status" aria-live="polite"
            className="absolute left-1/2 top-[max(1rem,env(safe-area-inset-top))] -translate-x-1/2 rounded-full bg-slate-950/60 px-4 py-1.5 text-sm font-semibold">
            {peer.name} · {status}
          </p>
        )}
        {media === 'video' && localStream && !engine.cameraOff && (
          <video ref={localVideoRef} autoPlay playsInline muted
            aria-label={L(lang, 'Your video preview', 'Bidiyonka')}
            className="absolute bottom-4 right-4 h-36 w-24 rounded-2xl border-2 border-white/40 object-cover shadow-lg" />
        )}
        {media === 'video' && engine.cameraOff && (
          <p className="absolute bottom-4 right-4 grid h-36 w-24 place-items-center rounded-2xl bg-slate-800 px-2 text-center text-xs font-semibold text-slate-300">
            {L(lang, 'Camera off', 'Kamera a kashe')}
          </p>
        )}
      </div>
      <div className="flex items-center justify-center gap-4 px-4 pb-[max(1.5rem,env(safe-area-inset-bottom))] pt-4">
        <button type="button" onClick={engine.toggleMute} aria-pressed={engine.muted}
          aria-label={engine.muted ? L(lang, 'Unmute microphone', 'Buɗe makirufo') : L(lang, 'Mute microphone', 'Rufe makirufo')}
          className={`${controlBtn} ${engine.muted ? 'bg-white text-slate-900' : 'bg-slate-800 text-white'}`}>
          <span aria-hidden="true">{engine.muted ? '🔇' : '🎤'}</span>
        </button>
        {media === 'video' && (
          <button type="button" onClick={engine.toggleCamera} aria-pressed={engine.cameraOff}
            aria-label={engine.cameraOff ? L(lang, 'Turn camera on', 'Kunna kamera') : L(lang, 'Turn camera off', 'Kashe kamera')}
            className={`${controlBtn} ${engine.cameraOff ? 'bg-white text-slate-900' : 'bg-slate-800 text-white'}`}>
            <span aria-hidden="true">{engine.cameraOff ? '🚫' : '🎥'}</span>
          </button>
        )}
        <button type="button" onClick={engine.endCall}
          aria-label={L(lang, 'End call', 'Ƙare kira')}
          className={`${controlBtn} bg-red-600 text-white`}>
          <span aria-hidden="true" className="inline-block rotate-[135deg]">📞</span>
        </button>
      </div>
    </div>,
    document.body,
  )
}

/** Audio/video call buttons for a chat peer. Mount inside Messages. */
export function CallButton({ peerId, peerName, lang = 'en' }: {
  peerId: number
  peerName: string
  lang?: Language
}) {
  const engine = useCallEngine(lang, 'caller')
  const busy = engine.phase !== 'idle'
  return (
    <>
      <span className="inline-flex items-center gap-1">
        <button type="button" disabled={busy}
          aria-label={L(lang, `Audio call ${peerName}`, `Kiran murya zuwa ${peerName}`)}
          title={L(lang, `Audio call ${peerName}`, `Kiran murya zuwa ${peerName}`)}
          onClick={() => void engine.startCall(peerId, peerName, 'audio')}
          className="touch-target touch-manipulation rounded-full text-lg text-slate-600 transition hover:bg-slate-100 disabled:opacity-40 dark:text-slate-300 dark:hover:bg-slate-800">
          <span aria-hidden="true">📞</span>
        </button>
        <button type="button" disabled={busy}
          aria-label={L(lang, `Video call ${peerName}`, `Kiran bidiyo zuwa ${peerName}`)}
          title={L(lang, `Video call ${peerName}`, `Kiran bidiyo zuwa ${peerName}`)}
          onClick={() => void engine.startCall(peerId, peerName, 'video')}
          className="touch-target touch-manipulation rounded-full text-lg text-slate-600 transition hover:bg-slate-100 disabled:opacity-40 dark:text-slate-300 dark:hover:bg-slate-800">
          <span aria-hidden="true">🎥</span>
        </button>
      </span>
      <CallOverlay engine={engine} lang={lang} />
    </>
  )
}

/**
 * Global incoming-call listener: mount once in App (signed-in shell).
 * Polls for signals, shows the ring UI, and owns the callee-side call.
 */
export function IncomingCalls({ lang = 'en' }: { lang?: Language }) {
  const engine = useCallEngine(lang, 'callee')
  const { phase, incoming } = engine
  return (
    <>
      {phase === 'ringing' && incoming && createPortal(
        <div role="alertdialog" aria-modal="true"
          aria-label={L(lang,
            `Incoming ${incoming.media} call from ${incoming.fromName}`,
            `Kiran ${incoming.media === 'video' ? 'bidiyo' : 'murya'} daga ${incoming.fromName}`)}
          className="fixed inset-0 z-[90] flex flex-col bg-slate-950 text-white">
          <div className="grid flex-1 place-items-center px-4">
            <div className="text-center">
              <span aria-hidden="true" className="mx-auto grid h-24 w-24 animate-pulse place-items-center rounded-full bg-amber-600 text-4xl font-extrabold">
                {incoming.fromName.charAt(0).toUpperCase()}
              </span>
              <p className="mt-4 text-xl font-extrabold">{incoming.fromName}</p>
              <p role="status" aria-live="polite" className="mt-1 text-sm text-slate-300">
                {incoming.media === 'video'
                  ? L(lang, 'Incoming video call…', 'Kiran bidiyo yana shigowa…')
                  : L(lang, 'Incoming audio call…', 'Kiran murya yana shigowa…')}
              </p>
            </div>
          </div>
          <div className="flex items-center justify-center gap-10 px-4 pb-[max(2rem,env(safe-area-inset-bottom))] pt-4">
            <span className="text-center">
              <button type="button" onClick={engine.declineCall}
                aria-label={L(lang, `Decline call from ${incoming.fromName}`, `Ƙi kiran ${incoming.fromName}`)}
                className="grid h-16 w-16 touch-manipulation place-items-center rounded-full bg-red-600 text-2xl transition active:scale-95">
                <span aria-hidden="true" className="inline-block rotate-[135deg]">📞</span>
              </button>
              <span className="mt-2 block text-sm font-semibold">{L(lang, 'Decline', 'Ƙi')}</span>
            </span>
            <span className="text-center">
              <button type="button" onClick={() => void engine.acceptCall()}
                aria-label={L(lang, `Accept call from ${incoming.fromName}`, `Amsa kiran ${incoming.fromName}`)}
                className="grid h-16 w-16 animate-bounce touch-manipulation place-items-center rounded-full bg-green-600 text-2xl transition active:scale-95">
                <span aria-hidden="true">{incoming.media === 'video' ? '🎥' : '📞'}</span>
              </button>
              <span className="mt-2 block text-sm font-semibold">{L(lang, 'Accept', 'Amsa')}</span>
            </span>
          </div>
        </div>,
        document.body,
      )}
      <CallOverlay engine={engine} lang={lang} />
    </>
  )
}

// --- Hub page (More → Grow & trust) ---------------------------------------

export function AutopilotHub({ lang = 'en', isStaff = false, referralLink }: {
  lang?: Language; isStaff?: boolean; referralLink?: string
}) {
  return (
    <div className="grid gap-5">
      <InviteShare lang={lang} referralLink={referralLink} />
      <JobsDigestSettings lang={lang} />
      <BusinessVerification lang={lang} />
      <PublicFreelancers lang={lang} />
      <TestimonialsWall lang={lang} />
      {isStaff && <AdminVerificationQueue />}
      {isStaff && <AdminBusinessVerifications lang={lang} />}
      {isStaff && <AdminClientErrors lang={lang} />}
    </div>
  )
}
