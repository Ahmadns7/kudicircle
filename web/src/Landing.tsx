import { Suspense, lazy, useEffect, useState, useSyncExternalStore } from 'react'
import { clearInstallPrompt, getInstallPrompt, subscribeInstallPrompt } from './install'
import { btnBase, card, responsiveImg } from './ui'
import { VerifiedBadgePage } from './Trust'
import { LanguageToggle, useI18n } from './i18n'
import { funnelProps, track } from './analytics'

const FeesPage = lazy(() => import('./AdminOps').then((m) => ({ default: m.FeesPage })))
const TestimonialsWall = lazy(() => import('./Autopilot').then((m) => ({ default: m.TestimonialsWall })))

// Public landing page for logged-out visitors.
// Data: GET /api/public/landing (built in parallel with this page). If it
// 404s/fails — e.g. in dev against an older backend — we fall back to
// clearly-labelled static preview cards instead of an empty page.
// No external assets: inline SVG/CSS art only (CSP img-src self/data/blob).

type Stats = { users: number; freelancers: number; services: number; openJobs: number }
type LandingFreelancer = {
  userId: number; name: string; username: string; avatarUrl: string; online: boolean
  headline: string; skills: string[]; availability: string
  ratingAvg: number; ratingCount: number; completedCount: number; featured: boolean
}
type LandingService = {
  id: number; freelancer: string; username: string; title: string; description: string
  skills: string[]; priceKobo: number; deliveryDays: number; featured: boolean
  ratingAvg: number; ratingCount: number
}
type LandingData = { stats: Stats | null; freelancers: LandingFreelancer[]; services: LandingService[] }

// --- Defensive parsing: the endpoint may be absent or evolve. ---
function num(v: unknown): number {
  return typeof v === 'number' && Number.isFinite(v) ? v : 0
}
function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}
function strArr(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string' && x.trim() !== '') : []
}
function parseLanding(raw: unknown): LandingData | null {
  if (!raw || typeof raw !== 'object') return null
  const r = raw as Record<string, unknown>
  const s = (r.stats && typeof r.stats === 'object' ? r.stats : null) as Record<string, unknown> | null
  const stats: Stats | null = s
    ? { users: num(s.users), freelancers: num(s.freelancers), services: num(s.services), openJobs: num(s.openJobs) }
    : null
  const freelancers: LandingFreelancer[] = (Array.isArray(r.freelancers) ? r.freelancers : [])
    .filter((f): f is Record<string, unknown> => !!f && typeof f === 'object')
    .map((f) => ({
      userId: num(f.userId), name: str(f.name), username: str(f.username),
      avatarUrl: str(f.avatarUrl), online: f.online === true, headline: str(f.headline),
      skills: strArr(f.skills), availability: str(f.availability),
      ratingAvg: num(f.ratingAvg), ratingCount: num(f.ratingCount),
      completedCount: num(f.completedCount), featured: f.featured === true,
    }))
    .filter((f) => f.name !== '')
  const services: LandingService[] = (Array.isArray(r.services) ? r.services : [])
    .filter((f): f is Record<string, unknown> => !!f && typeof f === 'object')
    .map((f) => ({
      id: num(f.id), freelancer: str(f.freelancer), username: str(f.username),
      title: str(f.title), description: str(f.description), skills: strArr(f.skills),
      priceKobo: num(f.priceKobo), deliveryDays: num(f.deliveryDays),
      featured: f.featured === true, ratingAvg: num(f.ratingAvg), ratingCount: num(f.ratingCount),
    }))
    .filter((f) => f.title !== '')
  if (!stats && freelancers.length === 0 && services.length === 0) return null
  return { stats, freelancers, services }
}

// Static preview cards shown until the public API answers (or if it fails).
// Labelled as samples in the UI — never presented as real members.
const PREVIEW_FREELANCERS: LandingFreelancer[] = [
  { userId: -1, name: 'Sample freelancer', username: 'preview', avatarUrl: '', online: false, headline: 'Brand & logo designer for small businesses', skills: ['Logo design', 'Branding', 'Flyers'], availability: 'Available now', ratingAvg: 0, ratingCount: 0, completedCount: 0, featured: false },
  { userId: -2, name: 'Sample freelancer', username: 'preview', avatarUrl: '', online: false, headline: 'Web developer — landing pages & online shops', skills: ['React', 'Websites', 'E-commerce'], availability: 'Available this week', ratingAvg: 0, ratingCount: 0, completedCount: 0, featured: false },
  { userId: -3, name: 'Sample freelancer', username: 'preview', avatarUrl: '', online: false, headline: 'Social media manager & content writer', skills: ['Content', 'Instagram', 'Copywriting'], availability: 'Available now', ratingAvg: 0, ratingCount: 0, completedCount: 0, featured: false },
]
const PREVIEW_SERVICES: LandingService[] = [
  { id: -1, freelancer: 'Sample freelancer', username: 'preview', title: 'Logo + brand starter pack', description: 'A clean logo, colour palette and social profile kit for your new business.', skills: ['Branding', 'Logo'], priceKobo: 2500000, deliveryDays: 3, featured: false, ratingAvg: 0, ratingCount: 0 },
  { id: -2, freelancer: 'Sample freelancer', username: 'preview', title: 'One-page website for your business', description: 'Mobile-first landing page with WhatsApp contact button and your services listed.', skills: ['Websites', 'Landing pages'], priceKobo: 5500000, deliveryDays: 5, featured: false, ratingAvg: 0, ratingCount: 0 },
  { id: -3, freelancer: 'Sample freelancer', username: 'preview', title: '30 days of social media content', description: 'Captions, flyer designs and a posting calendar tailored to your audience.', skills: ['Content', 'Design'], priceKobo: 4000000, deliveryDays: 7, featured: false, ratingAvg: 0, ratingCount: 0 },
]

// Money is integer kobo from the API; displayed as ₦ with 2 decimals
// (same formatting as Freelance.tsx).
const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })

const btnPrimary = `${btnBase} bg-amber-700 px-6 py-2.5 font-bold text-white hover:bg-amber-600 active:bg-amber-700`
const btnGhost = `${btnBase} border border-slate-300 px-6 py-2.5 font-bold text-slate-800 hover:bg-slate-100 active:bg-slate-200 dark:border-slate-700 dark:text-white dark:hover:bg-slate-800 dark:active:bg-slate-700`

function Logo({ size = 'h-9 w-9' }: { size?: string }) {
  return (
    <svg viewBox="0 0 100 100" className={size} aria-hidden="true" focusable="false">
      <defs>
        <linearGradient id="kc-logo-g" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#fbbf24" />
          <stop offset="1" stopColor="#ea580c" />
        </linearGradient>
      </defs>
      <circle cx="50" cy="50" r="48" fill="url(#kc-logo-g)" />
      <circle cx="50" cy="50" r="30" fill="none" stroke="#fff" strokeWidth="5" opacity="0.9" />
      <path d="M43 37v26M57 38 45 49l13 13" fill="none" stroke="#fff" strokeWidth="6.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

// Small stroke icons (decorative; adjacent text carries the meaning).
function Icon({ d, extra }: { d: string; extra?: React.ReactNode }) {
  return (
    <svg viewBox="0 0 24 24" className="h-6 w-6" fill="none" stroke="currentColor" strokeWidth="1.8"
      strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
      <path d={d} />
      {extra}
    </svg>
  )
}

const FEATURE_GROUPS: { title: string; blurb: string; items: { icon: React.ReactNode; title: string; text: string }[] }[] = [
  {
    title: 'Your social circle',
    blurb: 'The people side of KudiCircle — familiar, friendly, and built for community.',
    items: [
      { icon: <Icon d="M4 5h16M4 10h16M4 15h10" extra={<rect x="3" y="3" width="18" height="18" rx="3" />} />, title: 'Feed, notes & polls', text: 'Post updates and long-form notes, react, comment, share and vote in polls.' },
      { icon: <Icon d="M16 20v-1.5c0-2-1.8-3.5-4-3.5s-4 1.5-4 3.5V20" extra={<><circle cx="12" cy="8" r="3.5" /><path d="M19 20v-1.2c0-1.6-1-2.9-2.6-3.3M16.8 4.9a3.5 3.5 0 0 1 0 6.2" /></>} />, title: 'Groups & friends', text: 'Join groups around your trade or town, follow people, and keep a wall for shout-outs.' },
      { icon: <Icon d="M12 21a9 9 0 1 1 0-18 9 9 0 0 1 0 18Z" extra={<circle cx="12" cy="12" r="3.5" />} />, title: 'Stories & messaging', text: 'Share a quick story, see who is online, and message privately without leaving the app.' },
    ],
  },
  {
    title: 'Work that finds you',
    blurb: 'A freelancing marketplace inside the same community you already talk to.',
    items: [
      { icon: <Icon d="M4 8h16v11a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1Z" extra={<path d="M9 8V6a3 3 0 0 1 6 0v2M4 13h16" />} />, title: 'Services & packages', text: 'Freelancers list services with clear prices and delivery times; clients order in a tap.' },
      { icon: <Icon d="M11 5a6 6 0 1 0 0 12 6 6 0 0 0 0-12Z" extra={<path d="m20 20-3.8-3.8" />} />, title: 'Jobs & proposals', text: 'Post a job with your budget, compare proposals, and hire the person who fits.' },
      { icon: <Icon d="M8 21h8M12 17v4M7 4h10v5a5 5 0 0 1-10 0Z" extra={<path d="M7 6H4a3 3 0 0 0 3 4M17 6h3a3 3 0 0 1-3 4" />} />, title: 'Contests & ratings', text: 'Run a contest for design ideas, and build trust with reviews, badges and completed-work counts.' },
    ],
  },
  {
    title: 'Wallet & escrow',
    blurb: 'Money moves are recorded step by step, so both sides can see where funds stand.',
    items: [
      { icon: <Icon d="M4 7a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2Z" extra={<path d="M16 12.5h.01M4 10h16" />} />, title: 'Built-in wallet', text: 'Deposit, hold a balance, and cash out with admin approval — every movement in your history.' },
      { icon: <Icon d="M12 3l7 3v5c0 4.5-3 8.2-7 10-4-1.8-7-5.5-7-10V6Z" extra={<path d="m9 11.5 2.2 2.2L15.5 9.5" />} />, title: 'Escrow protection', text: 'Payment is held in escrow when work starts and only released when the client approves delivery.' },
      { icon: <Icon d="M5 21V4" extra={<path d="M5 4h11l-2.5 3.5L16 11H5" />} />, title: 'Milestones & disputes', text: 'Split bigger jobs into milestones, and raise a dispute for admin review if something goes wrong.' },
    ],
  },
]

const ESCROW_STEPS = [
  { title: 'Agree the work', text: 'Order a service, accept a proposal, or pick a contest winner — price and delivery time are set up front.' },
  { title: 'Funds go to escrow', text: 'The amount leaves the client wallet and is held in escrow. The freelancer can see it is secured before starting.' },
  { title: 'Freelancer delivers', text: 'Chat, share progress and deliver in milestones for larger jobs, all inside KudiCircle.' },
  { title: 'Review & release', text: 'The client approves and escrow releases to the freelancer. Not happy? Raise a dispute for admin review instead.' },
]

function Rating({ avg, count }: { avg: number; count: number }) {
  if (count <= 0) return <span className="text-xs font-semibold text-slate-500 dark:text-slate-400">New on KudiCircle</span>
  return (
    <span className="text-xs font-semibold text-slate-600 dark:text-slate-300">
      <span aria-hidden="true" className="text-amber-500">★</span>{' '}
      <span className="sr-only">Rated </span>{avg.toFixed(1)}
      <span className="font-normal text-slate-500 dark:text-slate-400"> ({count} review{count === 1 ? '' : 's'})</span>
    </span>
  )
}

function SkillChips({ skills }: { skills: string[] }) {
  if (skills.length === 0) return null
  const shown = skills.slice(0, 4)
  return (
    <ul aria-label="Skills" className="mt-3 flex flex-wrap gap-1.5">
      {shown.map((s) => (
        <li key={s} className="rounded-full bg-amber-50 px-2.5 py-1 text-xs font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">{s}</li>
      ))}
      {skills.length > shown.length && (
        <li className="rounded-full bg-slate-100 px-2.5 py-1 text-xs font-semibold text-slate-500 dark:bg-slate-800">+{skills.length - shown.length} more</li>
      )}
    </ul>
  )
}

// Only same-origin / data: / blob: avatars can load under the CSP; anything
// else (or a missing avatar) falls back to an initials circle.
function safeAvatar(url: string): string {
  if (!url) return ''
  if (url.startsWith('/') && !url.startsWith('//')) return url
  if (url.startsWith('data:') || url.startsWith('blob:')) return url
  return ''
}

function FreelancerCard({ f, preview, onSignup }: { f: LandingFreelancer; preview: boolean; onSignup: () => void }) {
  const avatar = safeAvatar(f.avatarUrl)
  return (
    <li className={`${card} flex flex-col`}>
      <div className="flex items-start gap-3">
        <span className="relative shrink-0">
          {avatar
            ? <img src={avatar} {...responsiveImg(avatar, '48px', [96, 192])} alt="" width={48} height={48} loading="lazy" decoding="async" className="h-12 w-12 rounded-full object-cover" />
            : <span aria-hidden="true" className="grid h-12 w-12 place-items-center rounded-full bg-amber-100 text-lg font-extrabold text-amber-700 dark:bg-amber-950 dark:text-amber-300">{(f.name.charAt(0) || 'K').toUpperCase()}</span>}
          {f.online && <span aria-hidden="true" className="absolute bottom-0 right-0 h-3 w-3 rounded-full border-2 border-white bg-green-500 dark:border-slate-900" />}
        </span>
        <div className="min-w-0 flex-1">
          <h3 className="truncate font-extrabold text-slate-900 dark:text-white">{f.name}</h3>
          <p className="truncate text-xs text-slate-500 dark:text-slate-400">@{f.username}{f.online ? ' · online now' : ''}</p>
        </div>
        {f.featured && <span className="shrink-0 rounded-full bg-amber-700 px-2.5 py-1 text-[11px] font-bold text-white">Featured</span>}
        {(preview || f.username.startsWith('demo_')) && <span className="shrink-0 rounded-full bg-slate-100 px-2.5 py-1 text-[11px] font-bold text-slate-500 dark:bg-slate-800">Illustration</span>}
      </div>
      {f.headline && <p className="mt-3 text-sm leading-relaxed">{f.headline}</p>}
      <SkillChips skills={f.skills} />
      <p className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1">
        <Rating avg={f.ratingAvg} count={f.ratingCount} />
        {f.completedCount > 0 && <span className="text-xs text-slate-500 dark:text-slate-400">{f.completedCount} job{f.completedCount === 1 ? '' : 's'} completed</span>}
        {f.availability && <span className="text-xs font-semibold text-green-700 dark:text-green-400">{f.availability}</span>}
      </p>
      <button type="button" onClick={onSignup} className={`${btnGhost} mt-4 w-full`}
        aria-label={preview ? 'Create an account to hire freelancers like this' : `Create an account to hire ${f.name}`}>
        Join to hire
      </button>
    </li>
  )
}

function ServiceCard({ s, preview, onSignup }: { s: LandingService; preview: boolean; onSignup: () => void }) {
  return (
    <li className={`${card} flex flex-col`}>
      <div className="flex items-start justify-between gap-2">
        <h3 className="font-extrabold leading-snug text-slate-900 dark:text-white">{s.title}</h3>
        {s.featured && <span className="shrink-0 rounded-full bg-amber-700 px-2.5 py-1 text-[11px] font-bold text-white">Featured</span>}
        {(preview || s.username.startsWith('demo_')) && <span className="shrink-0 rounded-full bg-slate-100 px-2.5 py-1 text-[11px] font-bold text-slate-500 dark:bg-slate-800">Illustration</span>}
      </div>
      <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">by {s.freelancer} · @{s.username}</p>
      {s.description && <p className="mt-2 line-clamp-3 text-sm leading-relaxed">{s.description}</p>}
      <SkillChips skills={s.skills} />
      <p className="mt-3"><Rating avg={s.ratingAvg} count={s.ratingCount} /></p>
      <div className="mt-auto flex items-end justify-between gap-2 pt-4">
        <p>
          <span className="block text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">From</span>
          <span className="text-xl font-extrabold text-slate-900 dark:text-white">{naira(s.priceKobo)}</span>
        </p>
        {s.deliveryDays > 0 && <p className="text-xs font-semibold text-slate-500 dark:text-slate-400">{s.deliveryDays}-day delivery</p>}
      </div>
      <button type="button" onClick={onSignup} className={`${btnGhost} mt-3 w-full`}
        aria-label={preview ? 'Create an account to order services like this' : `Create an account to order: ${s.title}`}>
        Join to order
      </button>
    </li>
  )
}

function CardSkeletons({ label }: { label: string }) {
  return (
    <ul aria-label={label} aria-busy="true" className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
      {[0, 1, 2].map((i) => (
        <li key={i} aria-hidden="true" className={card}>
          <div className="skeleton h-12 w-12 rounded-full" />
          <div className="skeleton mt-4 h-4 w-2/3 rounded-full" />
          <div className="skeleton mt-2 h-4 w-full rounded-full" />
          <div className="skeleton mt-2 h-4 w-1/2 rounded-full" />
        </li>
      ))}
    </ul>
  )
}

const INSTALL_DISMISSED_KEY = 'kudicircle-install-dismissed'

function InstallBanner() {
  const promptEvent = useSyncExternalStore(subscribeInstallPrompt, getInstallPrompt, () => null)
  const [dismissed, setDismissed] = useState(() => {
    try { return window.localStorage.getItem(INSTALL_DISMISSED_KEY) === '1' } catch { return false }
  })
  if (!promptEvent || dismissed) return null
  return (
    <>
    {/* Bottom padding in flow: the fixed banner below would otherwise
        cover the footer when scrolled to the end of the page. */}
    <div aria-hidden="true" className="h-36 sm:h-32" />
    <div role="region" aria-label="Install KudiCircle"
      className="fixed inset-x-4 bottom-[calc(9.75rem+env(safe-area-inset-bottom))] z-40 mx-auto flex max-w-md items-center gap-3 rounded-3xl border border-slate-200 bg-white p-4 shadow-xl sm:inset-x-auto sm:bottom-[calc(1.5rem+env(safe-area-inset-bottom))] sm:left-6 sm:mx-0 dark:border-slate-700 dark:bg-slate-900">
      <Logo size="h-11 w-11 shrink-0" />
      <p className="min-w-0 flex-1 text-sm">
        <span className="block font-extrabold text-slate-900 dark:text-white">Install KudiCircle</span>
        <span className="text-slate-500 dark:text-slate-400">Add it to your home screen for one-tap access.</span>
      </p>
      <button type="button" className={`${btnPrimary} shrink-0 px-5`}
        onClick={async () => {
          const evt = promptEvent
          clearInstallPrompt() // a deferred prompt can only be used once
          try { await evt.prompt(); await evt.userChoice } catch { /* user agent declined to show it */ }
        }}>
        Install
      </button>
      <button type="button" aria-label="Dismiss install suggestion"
        className="touch-target shrink-0 rounded-full text-lg font-bold text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800"
        onClick={() => {
          setDismissed(true)
          try { window.localStorage.setItem(INSTALL_DISMISSED_KEY, '1') } catch { /* storage unavailable */ }
        }}>
        <span aria-hidden="true">×</span>
      </button>
    </div>
    </>
  )
}

export default function Landing({ onSignup, onLogin, onJobs }: { onSignup: () => void; onLogin: () => void; onJobs?: () => void }) {
  const { lang } = useI18n()
  const ha = lang === 'ha'
  useEffect(() => { track('landing_view', funnelProps(lang)) }, []) // eslint-disable-line react-hooks/exhaustive-deps
  const signup = (cta: string) => { track('cta_click', { cta_id: cta, ...funnelProps(lang) }); onSignup() }
  const [data, setData] = useState<LandingData | null>(null)
  const [loaded, setLoaded] = useState(false)
  const [showFees, setShowFees] = useState(false)
  const [showVerified, setShowVerified] = useState(false)

  useEffect(() => {
    const ctrl = new AbortController()
    fetch('/api/public/landing', { headers: { Accept: 'application/json' }, signal: ctrl.signal })
      .then(async (res) => {
        if (!res.ok) throw new Error(`landing ${res.status}`)
        return parseLanding(await res.json())
      })
      .then((parsed) => { if (parsed) setData(parsed) })
      .catch(() => { /* graceful fallback to preview cards below */ })
      .finally(() => { if (!ctrl.signal.aborted) setLoaded(true) })
    return () => ctrl.abort()
  }, [])

  const freelancers = data && data.freelancers.length > 0 ? data.freelancers : PREVIEW_FREELANCERS
  const services = data && data.services.length > 0 ? data.services : PREVIEW_SERVICES
  const freelancersArePreview = !(data && data.freelancers.length > 0)
  const servicesArePreview = !(data && data.services.length > 0)
  const stats = data?.stats && (data.stats.users > 0 || data.stats.freelancers > 0 || data.stats.services > 0 || data.stats.openJobs > 0)
    ? data.stats : null

  return (
    <div className="min-h-dvh overflow-x-clip bg-slate-50 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <a href="#main-content" className="skip-link">Skip to content</a>

      <header className="sticky top-0 z-30 border-b border-slate-200 bg-white/90 backdrop-blur dark:border-slate-800 dark:bg-slate-950/90">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-x-2 gap-y-1 px-3 py-3 min-[400px]:px-5">
          <a href="#top" className="flex min-h-11 min-w-0 items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white" aria-label="KudiCircle — back to top">
            <Logo size="h-9 w-9 shrink-0" />
            <span className="hidden min-[400px]:inline">KudiCircle</span>
          </a>
          <nav aria-label="On this page" className="ml-2 hidden min-w-0 flex-wrap gap-1 text-sm font-semibold xl:flex">
            {[['Features', '#features'], ['How escrow works', '#escrow'], ['Freelancers', '#freelancers'], ['Services', '#services']].map(([label, href]) => (
              <a key={href} href={href} className="inline-flex min-h-11 items-center rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">{label}</a>
            ))}
            <a href="#fees" onClick={() => setShowFees(true)} className="inline-flex min-h-11 items-center rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">Fees</a>
            <a href="#verified" onClick={() => setShowVerified(true)} className="inline-flex min-h-11 items-center rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">Verified badge</a>
            <a href="/jobs" onClick={onJobs ? (e) => { e.preventDefault(); onJobs() } : undefined} className="inline-flex min-h-11 items-center rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">Open jobs</a>
            <a href="/verify" className="inline-flex min-h-11 items-center rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800"><span aria-hidden="true" className="mr-1">🔎</span>Verify transaction</a>
          </nav>
          <div className="ml-auto flex shrink-0 items-center gap-1 min-[400px]:gap-2">
            {/* Mobile: icon-only Verify in the header; the labelled
                link is in the desktop nav above. */}
            <a href="/verify" aria-label="Verify transaction" title="Verify transaction" className="grid min-h-11 min-w-11 shrink-0 place-items-center rounded-full hover:bg-slate-100 active:scale-[0.98] xl:hidden dark:hover:bg-slate-800"><span aria-hidden="true">🔎</span></a>
            <button type="button" onClick={onLogin} aria-label="Log in to KudiCircle" className="inline-flex min-h-11 items-center rounded-full px-2.5 py-2 text-sm font-bold text-slate-800 hover:bg-slate-100 min-[400px]:px-4 dark:text-white dark:hover:bg-slate-800">Log in</button>
            <LanguageToggle compact />
            <button type="button" onClick={() => signup('header_signup')} className={`${btnPrimary} px-3.5 min-[400px]:px-6`}>{ha ? 'Shiga kyauta' : 'Join free'}</button>
          </div>
        </div>
      </header>

      <main id="main-content" tabIndex={-1} className="outline-none">
        {/* ---------- Hero ---------- */}
        <section id="top" aria-labelledby="hero-heading" className="relative">
          <div aria-hidden="true" className="pointer-events-none absolute inset-0 overflow-hidden">
            <div className="absolute -top-32 right-[-6rem] h-80 w-80 rounded-full bg-amber-200/50 blur-3xl dark:bg-amber-500/10" />
            <div className="absolute left-[-8rem] top-64 h-72 w-72 rounded-full bg-orange-200/40 blur-3xl dark:bg-orange-500/10" />
          </div>
          <div className="relative mx-auto grid max-w-6xl items-center gap-10 px-5 pb-16 pt-12 sm:pt-16 lg:grid-cols-2 lg:pb-24">
            <div className="animate-fade-up">
              <p className="inline-flex items-center gap-2 rounded-full bg-amber-100 px-3.5 py-1.5 text-xs font-bold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
                <span aria-hidden="true" className="h-2 w-2 rounded-full bg-amber-500" />
                Live — wallet &amp; escrow, contract payments via Paystack
              </p>
              <h1 id="hero-heading" className="mt-5 text-4xl font-extrabold leading-[1.08] tracking-tight text-slate-900 sm:text-5xl dark:text-white">
                {ha ? <>Ɗauki ma'aikata. Karɓi kuɗinka lafiya. <span className="bg-gradient-to-r from-amber-500 to-orange-600 bg-clip-text text-transparent">KudiCircle ɗaya.</span></>
                    : <>Hire freelancers. Get paid safely. <span className="bg-gradient-to-r from-amber-500 to-orange-600 bg-clip-text text-transparent">One KudiCircle.</span></>}
              </h1>
              <p className="mt-5 max-w-xl text-base leading-relaxed sm:text-lg">
                {ha ? "Kasuwar aikin kai ta Najeriya: saka aiki ko sayar da hidimarka, yi hira da Turanci ko Hausa, escrow zai riƙe kuɗin har sai an amince da aikin."
                    : "Nigeria's social freelancing marketplace: post a job or sell your service, chat in English or Hausa, and escrow holds the money until work is approved."}
              </p>
              <div className="mt-7 flex flex-wrap gap-3">
                <button type="button" onClick={() => signup('hero_signup')} aria-label="Create free account to get started" className={`${btnPrimary} px-7 py-3 text-base`}>{ha ? 'Shiga kyauta — minti 2' : 'Join free — 2 minutes'}</button>
                <a href="/jobs" onClick={(e) => { track('cta_click', { cta_id: 'hero_jobs', ...funnelProps(lang) }); if (onJobs) { e.preventDefault(); onJobs() } }} className={`${btnGhost} inline-flex items-center px-7 py-3 text-base`}>{ha ? 'Duba ayyukan da ke buɗe' : 'Browse open jobs'}</a>
              </div>
              <p className="mt-4 text-sm font-semibold text-slate-600 dark:text-slate-400">
                {ha ? 'Shiga kyauta · Escrow a kowane oda · Za ka ga kuɗin hidima kafin biya · Fitar da kuɗi zuwa bankinka'
                    : 'Free to join · Escrow on every order · Fees shown before you pay · Cash out to your bank'}
              </p>
              <p className="mt-5 text-sm text-slate-500 dark:text-slate-400">
                Built by{' '}
                <a href="https://mercurealtechsolutions.gt.tc" target="_blank" rel="noreferrer"
                  className="font-bold text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">
                  MercuReal Tech Solutions
                </a>
                {' '}in Nigeria.
              </p>
            </div>

            {/* Real founder card (QW1): no mock testimonials or balances. */}
            <div className="relative mx-auto w-full max-w-md lg:max-w-none">
              <svg viewBox="0 0 100 100" aria-hidden="true" className="absolute -right-4 -top-10 h-40 w-40 opacity-25 sm:h-56 sm:w-56" focusable="false">
                <circle cx="50" cy="50" r="46" fill="none" stroke="#f59e0b" strokeWidth="2" strokeDasharray="4 5" />
                <circle cx="50" cy="50" r="32" fill="none" stroke="#ea580c" strokeWidth="2" />
              </svg>
              <div className={`${card} animate-fade-up relative`}>
                <div className="flex items-center gap-3">
                  {(() => { const f = data?.freelancers.find((x) => x.username === 'sadiqahmadnasir7'); const av = f ? safeAvatar(f.avatarUrl) : ''; return av
                    ? <img src={av} alt="Ahmad Nasir Sadiq" width={56} height={56} loading="lazy" decoding="async" className="h-14 w-14 shrink-0 rounded-full object-cover" />
                    : <span aria-hidden="true" className="grid h-14 w-14 shrink-0 place-items-center rounded-full bg-amber-100 text-xl font-extrabold text-amber-700 dark:bg-amber-950 dark:text-amber-300">A</span> })()}
                  <div className="min-w-0">
                    <p className="font-extrabold text-slate-900 dark:text-white">Ahmad Nasir Sadiq</p>
                    <p className="text-xs text-slate-500 dark:text-slate-400">{ha ? 'Wanda ya kafa KudiCircle · Kano' : 'Founder · Kano'} · @sadiqahmadnasir7</p>
                  </div>
                </div>
                <p className="mt-3 text-sm leading-relaxed">
                  {ha ? "Na gina KudiCircle domin ma'aikatan Hausa da Turanci su sami aiki kuma su karɓi kuɗinsu lafiya — escrow zai riƙe kuɗin har sai an amince da aikin."
                      : 'I built KudiCircle so Hausa and English freelancers can find work and get paid safely — escrow holds the money until work is approved.'}
                </p>
                <a href="/@sadiqahmadnasir7" className="mt-3 inline-flex min-h-11 items-center text-sm font-bold text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">
                  {ha ? 'Duba bayanin wanda ya kafa shi ›' : 'View founder profile ›'}
                </a>
              </div>
              <div className={`${card} relative ml-6 mt-4 sm:ml-16`}>
                <p className="flex flex-wrap items-center gap-2 text-xs font-bold uppercase tracking-wide text-slate-500 dark:text-slate-400">
                  <svg viewBox="0 0 24 24" aria-hidden="true" className="h-5 w-5 text-amber-500" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" focusable="false">
                    <path d="M12 3l7 3v5c0 4.5-3 8.2-7 10-4-1.8-7-5.5-7-10V6Z" /><path d="m9 11.5 2.2 2.2L15.5 9.5" />
                  </svg>
                  Escrow
                  <span className="rounded-full bg-slate-100 px-2.5 py-1 text-[11px] font-bold normal-case tracking-normal text-slate-500 dark:bg-slate-800">{ha ? 'Misali ne — yadda KudiCircle ke aiki' : 'Illustration — how KudiCircle works'}</span>
                </p>
                <ol className="mt-3 space-y-1.5 text-sm font-semibold">
                  <li>1. {ha ? 'Abokin ciniki ya biya cikin escrow' : 'Client pays into escrow'}</li>
                  <li>2. {ha ? "Ma'aikaci ya yi aikin" : 'Freelancer delivers the work'}</li>
                  <li>3. {ha ? 'An amince, an saki kuɗin' : 'Approved — money is released'}</li>
                </ol>
              </div>
            </div>
          </div>

          {stats && (
            <div className="relative mx-auto max-w-6xl px-5 pb-4">
              <dl aria-label="KudiCircle in numbers" className={`${card} grid grid-cols-2 gap-4 text-center sm:grid-cols-4`}>
                {([
                  ['Members', stats.users, '#freelancers'], ['Freelancers', stats.freelancers, '#freelancers'],
                  ['Services listed', stats.services, '#services'], ['Open jobs', stats.openJobs, '#services'],
                ] as [string, number, string][]).map(([label, value, href]) => (
                  <a key={label} href={href} aria-label={`${label}: ${value.toLocaleString()}. Jump to section`}
                    className="block min-h-11 touch-manipulation rounded-2xl py-1 transition hover:bg-amber-50 active:scale-[0.98] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:hover:bg-amber-950/40">
                    <dd className="text-2xl font-extrabold text-slate-900 sm:text-3xl dark:text-white">{value.toLocaleString()}</dd>
                    <dt className="mt-1 text-xs font-bold uppercase tracking-wide text-slate-500 dark:text-slate-400">{label}</dt>
                    <span aria-hidden="true" className="text-xs font-bold text-amber-700 dark:text-amber-400">View ›</span>
                  </a>
                ))}
                <p className="col-span-2 mt-1 text-sm font-semibold text-slate-600 sm:col-span-4 dark:text-slate-400">
                  {ha ? `Da'irar farko: membobi ${stats.users} cikin 100 na farko sun shiga. Membobin farko za su sami lambar girmamawa ta Early Adopter.`
                      : `Founding circle: ${stats.users} of first 100 members joined. Early members get the Early Adopter badge.`}
                </p>
              </dl>
            </div>
          )}
        </section>

        {/* ---------- Features ---------- */}
        <section id="features" aria-labelledby="features-heading" className="mx-auto max-w-6xl scroll-mt-24 px-5 py-14">
          <h2 id="features-heading" className="text-3xl font-extrabold tracking-tight text-slate-900 dark:text-white">Social, freelancing, and money — together</h2>
          <p className="mt-3 max-w-2xl leading-relaxed">
            Most platforms make you choose between community and work. KudiCircle keeps your
            people, your gigs and your wallet in one circle, so trust travels with you.
          </p>
          <div className="mt-10 space-y-12">
            {FEATURE_GROUPS.map((group) => (
              <div key={group.title}>
                <h3 className="text-xl font-extrabold text-slate-900 dark:text-white">{group.title}</h3>
                <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">{group.blurb}</p>
                <ul className="mt-5 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                  {group.items.map((item) => (
                    <li key={item.title} className={card}>
                      <span className="grid h-11 w-11 place-items-center rounded-2xl bg-amber-100 text-amber-700 dark:bg-amber-950 dark:text-amber-300">{item.icon}</span>
                      <h4 className="mt-3 font-extrabold text-slate-900 dark:text-white">{item.title}</h4>
                      <p className="mt-1.5 text-sm leading-relaxed">{item.text}</p>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        </section>

        {/* ---------- How escrow works ---------- */}
        <section id="escrow" aria-labelledby="escrow-heading" className="border-y border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900/50">
          <div className="mx-auto max-w-6xl scroll-mt-24 px-5 py-14">
            <h2 id="escrow-heading" className="text-3xl font-extrabold tracking-tight text-slate-900 dark:text-white">How escrow works</h2>
            <p className="mt-3 max-w-2xl leading-relaxed">
              Nobody has to trust a stranger with payment up front, and nobody works
              without knowing the money is secured. Contract payments are processed through
              <strong className="text-slate-900 dark:text-white">Paystack escrow</strong> — funds are
              held until the work is delivered and released.
            </p>
            <ol className="mt-10 grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
              {ESCROW_STEPS.map((step, i) => (
                <li key={step.title} className={`${card} relative`}>
                  <span aria-hidden="true" className="grid h-10 w-10 place-items-center rounded-full bg-gradient-to-br from-amber-400 to-orange-600 font-extrabold text-white">{i + 1}</span>
                  <h3 className="mt-3 font-extrabold text-slate-900 dark:text-white">
                    <span className="sr-only">Step {i + 1}: </span>{step.title}
                  </h3>
                  <p className="mt-1.5 text-sm leading-relaxed">{step.text}</p>
                </li>
              ))}
            </ol>
          </div>
        </section>

        {/* ---------- Freelancers preview ---------- */}
        <section id="freelancers" aria-labelledby="freelancers-heading" className="mx-auto max-w-6xl scroll-mt-24 px-5 py-14">
          <div className="flex flex-wrap items-end justify-between gap-3">
            <div>
              <h2 id="freelancers-heading" className="text-3xl font-extrabold tracking-tight text-slate-900 dark:text-white">Recommended freelancers</h2>
              <p className="mt-2 max-w-2xl leading-relaxed">
                {freelancersArePreview
                  ? 'A preview of the kinds of freelancers you will find inside — join free to see live members, ratings and availability.'
                  : 'Rated by completed work and reviews from real clients in the circle.'}
              </p>
            </div>
            <button type="button" onClick={onSignup} className={btnGhost}>See all freelancers</button>
          </div>
          <div className="mt-8">
            {!loaded
              ? <CardSkeletons label="Loading freelancers" />
              : (
                <ul className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                  {freelancers.slice(0, 6).map((f) => (
                    <FreelancerCard key={f.userId} f={f} preview={freelancersArePreview} onSignup={onSignup} />
                  ))}
                </ul>
              )}
          </div>
        </section>

        {/* ---------- Services preview ---------- */}
        <section id="services" aria-labelledby="services-heading" className="mx-auto max-w-6xl scroll-mt-24 px-5 pb-14">
          <div className="flex flex-wrap items-end justify-between gap-3">
            <div>
              <h2 id="services-heading" className="text-3xl font-extrabold tracking-tight text-slate-900 dark:text-white">Popular services</h2>
              <p className="mt-2 max-w-2xl leading-relaxed">
                {servicesArePreview
                  ? 'Sample listings to show how services look — join free to browse live services and order with escrow.'
                  : 'Fixed-price services with delivery times up front, paid through escrow.'}
              </p>
            </div>
            <button type="button" onClick={onSignup} className={btnGhost}>Browse services</button>
          </div>
          <div className="mt-8">
            {!loaded
              ? <CardSkeletons label="Loading services" />
              : (
                <ul className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                  {services.slice(0, 6).map((s) => (
                    <ServiceCard key={s.id} s={s} preview={servicesArePreview} onSignup={onSignup} />
                  ))}
                </ul>
              )}
          </div>
        </section>

        {/* ---------- Final CTA ---------- */}
        <section aria-labelledby="cta-heading" className="mx-auto max-w-6xl px-5 pb-16">
          <div className="relative overflow-hidden rounded-[2rem] bg-gradient-to-br from-amber-400 via-amber-500 to-orange-600 px-6 py-12 text-center text-white sm:px-12">
            <svg viewBox="0 0 100 100" aria-hidden="true" focusable="false" className="absolute -left-10 -top-10 h-48 w-48 opacity-20">
              <circle cx="50" cy="50" r="46" fill="none" stroke="#fff" strokeWidth="3" />
              <circle cx="50" cy="50" r="30" fill="none" stroke="#fff" strokeWidth="3" />
            </svg>
            <svg viewBox="0 0 100 100" aria-hidden="true" focusable="false" className="absolute -bottom-14 -right-10 h-56 w-56 opacity-20">
              <circle cx="50" cy="50" r="46" fill="none" stroke="#fff" strokeWidth="3" />
              <circle cx="50" cy="50" r="30" fill="none" stroke="#fff" strokeWidth="3" />
            </svg>
            <div className="relative">
              <h2 id="cta-heading" className="text-3xl font-extrabold tracking-tight sm:text-4xl">Join your circle today</h2>
              <p className="mx-auto mt-3 max-w-xl leading-relaxed text-amber-50">
                Create a free account to post, join groups, list a service or hire with
                escrow, with contract payments protected by Paystack.
              </p>
              <div className="mt-7 flex flex-wrap justify-center gap-3">
                <button type="button" onClick={() => signup('footer_signup')} aria-label="Create free account and join your circle"
                  className="inline-flex min-h-11 items-center justify-center rounded-full bg-white px-7 py-3 text-base font-bold text-orange-700 transition hover:bg-amber-50">
                  Create free account
                </button>
                <button type="button" onClick={onLogin} aria-label="Log in and join your circle"
                  className="inline-flex min-h-11 items-center justify-center rounded-full border-2 border-white/80 px-7 py-3 text-base font-bold text-white transition hover:bg-white/10">
                  Log in
                </button>
              </div>
            </div>
          </div>
        </section>
        {showFees && (
          <section id="fees" className="mx-auto max-w-6xl px-5 pb-16" aria-label="Fees and limits">
            <Suspense fallback={<div role="status" aria-label="Loading fees" className={card}><span className="skeleton block h-24 rounded-2xl" /></div>}><FeesPage headingLevel={2} /></Suspense>
          </section>
        )}
        {showVerified && (
          <section id="verified" className="mx-auto max-w-3xl px-5 pb-16" aria-label="Verified badge criteria">
            <VerifiedBadgePage headingLevel={2} />
          </section>
        )}
        <section id="testimonials" className="mx-auto max-w-6xl px-5 pb-16" aria-label="Testimonials from completed contracts">
          <Suspense fallback={null}><TestimonialsWall /></Suspense>
        </section>
      </main>

      {/* pb clears the floating Ask Kudi button so it never covers footer links */}
      <footer className="border-t border-slate-200 bg-white pb-24 dark:border-slate-800 dark:bg-slate-900/50">
        <div className="mx-auto grid max-w-6xl gap-8 px-5 py-10 sm:grid-cols-2 lg:grid-cols-4">
          <div>
            <p className="flex items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
              <Logo size="h-8 w-8" /> KudiCircle
            </p>
            <p className="mt-3 text-sm leading-relaxed">
              <a href="https://mercurealtechsolutions.gt.tc" target="_blank" rel="noreferrer"
                className="inline-flex min-h-11 items-center font-bold text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">
                KudiCircle by MercuReal Tech Solutions
              </a>
              {' '}— social + freelancing + wallet/escrow. Contract payments are processed via Paystack.
            </p>
          </div>
          <nav aria-label="Explore">
            <h2 className="text-sm font-extrabold uppercase tracking-wide text-slate-900 dark:text-white">Explore</h2>
            <ul className="mt-3 space-y-1 text-sm font-semibold">
              {[['Features', '#features'], ['How escrow works', '#escrow'], ['Freelancers', '#freelancers'], ['Services', '#services']].map(([label, href]) => (
                <li key={href}><a href={href} className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">{label}</a></li>
              ))}
              <li><a href="#fees" onClick={() => setShowFees(true)} className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">Fees &amp; limits</a></li>
              <li><a href="#verified" onClick={() => setShowVerified(true)} className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">Verified badge criteria</a></li>
              <li><a href="/jobs" onClick={onJobs ? (e) => { e.preventDefault(); onJobs() } : undefined} className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">💼 Open jobs</a></li>
              <li><a href="/verify" className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">🔎 Verify a transaction</a></li>
              <li><a href="/freelancers" className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">👥 Freelancers</a></li>
              <li><a href="/services" className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">🛠️ Services</a></li>
              <li><a href="/privacy" className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">Privacy Policy</a></li>
              <li><a href="/terms" className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">Terms of Use</a></li>
            </ul>
          </nav>
          <div>
            <h2 className="text-sm font-extrabold uppercase tracking-wide text-slate-900 dark:text-white">Get started</h2>
            <ul className="mt-3 space-y-1 text-sm font-semibold">
              <li><button type="button" onClick={onSignup} aria-label="Create free account (footer)" className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">Create free account</button></li>
              <li><button type="button" onClick={onLogin} aria-label="Log in (footer)" className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">Log in</button></li>
            </ul>
          </div>
          <div>
            <h2 className="text-sm font-extrabold uppercase tracking-wide text-slate-900 dark:text-white">Contact MercuReal</h2>
            <ul className="mt-3 space-y-1 text-sm font-semibold">
              <li>
                <a href="mailto:sadiqahmadnasir7@gmail.com" className="inline-flex min-h-11 items-center break-all hover:text-amber-700 dark:hover:text-amber-400">
                  sadiqahmadnasir7@gmail.com
                </a>
              </li>
              <li>
                <a href="https://wa.me/2347083947529" target="_blank" rel="noreferrer"
                  aria-label="Chat with MercuReal Tech Solutions on WhatsApp (opens in a new tab)"
                  className="inline-flex min-h-11 items-center hover:text-amber-700 dark:hover:text-amber-400">
                  WhatsApp: +234 708 394 7529
                </a>
              </li>
              <li>
                <a href="https://mercurealtechsolutions.gt.tc" target="_blank" rel="noreferrer"
                  aria-label="MercuReal Tech Solutions website (opens in a new tab)"
                  className="inline-flex min-h-11 items-center break-all hover:text-amber-700 dark:hover:text-amber-400">
                  mercurealtechsolutions.gt.tc
                </a>
              </li>
            </ul>
          </div>
        </div>
        <div className="border-t border-slate-200 dark:border-slate-800">
          <p className="mx-auto max-w-6xl px-5 py-5 text-xs text-slate-500 dark:text-slate-400">
            © {new Date().getFullYear()} MercuReal Tech Solutions · Contract payments via Paystack escrow.
          </p>
        </div>
      </footer>

      <InstallBanner />
    </div>
  )
}
