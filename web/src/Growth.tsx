import { useCallback, useEffect, useRef, useState } from 'react'
import { EmptyState, NavCard, ProfileLink, ViewSkeleton, api, btn, card, chip, input, navigateTo, toast, type NavTarget } from './ui'
import { whatsappShareUrl } from './Share'
import { useI18n } from './i18n'

// Growth + admin UI: admin analytics dashboard, web-push settings and
// referrals. Lazy-loaded from App/Freelance so none of this lands in the
// main bundle. Shared api/style helpers come from ui.tsx.

const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const num = (n: number) => n.toLocaleString()
const labelize = (s: string) => s.replaceAll('_', ' ').replace(/\b\w/g, (c) => c.toUpperCase())
const errText = (e: unknown) => (e instanceof Error ? e.message : 'Something went wrong')

function CardMessage({ title, hint, action }: { title: string; hint?: string; action?: React.ReactNode }) {
  return (
    <div className={card} role="status">
      <p className="font-semibold text-slate-600 dark:text-slate-300">{title}</p>
      {hint && <p className="mt-1 text-sm text-slate-500">{hint}</p>}
      {action && <div className="mt-3">{action}</div>}
    </div>
  )
}

// --- Admin dashboard ---

type Analytics = {
  totals: {
    users: number; freelancers: number; services: number; jobs: number
    disputesOpen: number; cashoutsPending: number
    platformBalanceKobo: number; escrowKobo: number; paidOutKobo: number
    gmvKobo: number; completedGmvKobo: number
    referrals: number; referralBonusesKobo: number; pushSubscriptions: number
  }
  contractsByState: Record<string, number>
  feeTotalsKobo: Record<string, number>
  series: { date: string; signups: number; contracts: number }[]
  recentSignups: { id: number; name: string; username: string; email: string; createdAt: string; isAdmin: boolean; isBanned: boolean }[]
  queues: { disputes: number; cashouts: number; passwordResets: number }
}

function StatCard({ label, value, hint, target }: { label: string; value: string; hint?: string; target: NavTarget }) {
  return (
    <NavCard target={target} label={`${label}: ${value}. Open relevant section`} className={card}>
      <p className="text-xs font-semibold text-slate-500">{label}</p>
      <p className="mt-1 break-words text-2xl font-extrabold text-slate-900 dark:text-white">{value}</p>
      {hint && <p className="mt-0.5 text-xs text-slate-500">{hint}</p>}
    </NavCard>
  )
}

function SeriesChart({ series }: { series: Analytics['series'] }) {
  const totalSignups = series.reduce((a, d) => a + d.signups, 0)
  const totalContracts = series.reduce((a, d) => a + d.contracts, 0)
  if (series.length === 0) {
    return <EmptyState title="No activity data yet." hint="Daily signups and contracts will chart here." />
  }
  const W = 640, H = 220, PAD_L = 36, PAD_R = 8, PAD_T = 12, PAD_B = 28
  const plotW = W - PAD_L - PAD_R
  const plotH = H - PAD_T - PAD_B
  const max = Math.max(1, ...series.map((d) => Math.max(d.signups, d.contracts)))
  const step = plotW / series.length
  const barW = Math.max(2, Math.min(14, step * 0.6))
  const x = (i: number) => PAD_L + step * i + step / 2
  const y = (v: number) => PAD_T + plotH - (v / max) * plotH
  const line = series.map((d, i) => `${x(i).toFixed(1)},${y(d.contracts).toFixed(1)}`).join(' ')
  const ticks = [0, Math.ceil(max / 2), max].filter((v, i, a) => a.indexOf(v) === i)
  const labelIdx = [0, Math.floor((series.length - 1) / 2), series.length - 1]
    .filter((v, i, a) => a.indexOf(v) === i)
  const shortDate = (d: string) => d.slice(5) // YYYY-MM-DD -> MM-DD
  return (
    <div>
      <p className="flex flex-wrap gap-x-4 gap-y-1 text-xs font-semibold text-slate-500" aria-hidden="true">
        <span><span className="mr-1.5 inline-block h-2.5 w-2.5 rounded-sm bg-amber-500 align-middle" />Signups (bars) · {num(totalSignups)}</span>
        <span><span className="mr-1.5 inline-block h-0.5 w-4 bg-emerald-500 align-middle" />Contracts (line) · {num(totalContracts)}</span>
      </p>
      <svg viewBox={`0 0 ${W} ${H}`} className="mt-2 h-auto w-full" role="img"
        aria-label={`Last ${series.length} days: ${totalSignups} signups and ${totalContracts} contracts. Peak day ${max}.`}>
        <title>Signups and contracts, last {series.length} days</title>
        <desc>Amber bars are daily signups; the green line is daily contracts. A data table follows the chart.</desc>
        {ticks.map((t) => (
          <g key={t}>
            <line x1={PAD_L} x2={W - PAD_R} y1={y(t)} y2={y(t)} className="stroke-slate-200 dark:stroke-slate-800" strokeWidth="1" />
            <text x={PAD_L - 6} y={y(t) + 4} textAnchor="end" fontSize="11" className="fill-slate-500">{t}</text>
          </g>
        ))}
        {series.map((d, i) => (
          <rect key={d.date} x={x(i) - barW / 2} y={y(d.signups)} width={barW}
            height={Math.max(0, PAD_T + plotH - y(d.signups))} rx="2" className="fill-amber-500">
            <title>{d.date}: {d.signups} signups, {d.contracts} contracts</title>
          </rect>
        ))}
        <polyline points={line} fill="none" strokeWidth="2.5" strokeLinejoin="round" strokeLinecap="round" className="stroke-emerald-500" />
        {series.map((d, i) => (
          <circle key={`c-${d.date}`} cx={x(i)} cy={y(d.contracts)} r="2.5" className="fill-emerald-500">
            <title>{d.date}: {d.signups} signups, {d.contracts} contracts</title>
          </circle>
        ))}
        {labelIdx.map((i) => (
          <text key={`x-${i}`} x={x(i)} y={H - 8} textAnchor="middle" fontSize="11" className="fill-slate-500">
            {shortDate(series[i].date)}
          </text>
        ))}
      </svg>
      {totalSignups === 0 && totalContracts === 0 && (
        <p className="text-sm text-slate-500">No signups or contracts in this period yet.</p>
      )}
      <details className="mt-2">
        <summary className="cursor-pointer text-xs font-semibold text-amber-700 dark:text-amber-400">Chart data as a table</summary>
        <div className="mt-2 max-h-56 overflow-auto">
          <table className="w-full text-left text-xs">
            <thead><tr className="text-slate-500"><th className="py-1 pr-3 font-semibold">Date</th><th className="py-1 pr-3 font-semibold">Signups</th><th className="py-1 font-semibold">Contracts</th></tr></thead>
            <tbody>
              {series.map((d) => (
                <tr key={d.date} className="border-t border-slate-100 dark:border-slate-800">
                  <td className="py-1 pr-3">{d.date}</td><td className="py-1 pr-3">{d.signups}</td><td className="py-1">{d.contracts}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </details>
    </div>
  )
}

function BreakdownList({ title, entries, format }: {
  title: string; entries: [string, number][]; format: (v: number) => string
}) {
  const sorted = [...entries].sort((a, b) => b[1] - a[1])
  return (
    <section className={card} aria-label={title}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">{title}</h2>
      {sorted.length === 0
        ? <p className="mt-2 text-sm text-slate-500">Nothing yet.</p>
        : (
          <ul className="mt-3 space-y-2 text-sm">
            {sorted.map(([k, v]) => (
              <li key={k} className="flex items-baseline justify-between gap-3">
                <span className="min-w-0 break-words">{labelize(k)}</span>
                <span className="shrink-0 font-bold text-slate-900 dark:text-white">{format(v)}</span>
              </li>
            ))}
          </ul>
        )}
    </section>
  )
}

export function AdminDashboard({ headingLevel = 1 }: { headingLevel?: 1 | 2 } = {}) {
  const H = headingLevel === 2 ? 'h2' : 'h1'
  const [data, setData] = useState<Analytics | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const load = useCallback(async () => {
    setLoading(true); setError('')
    try { setData(await api<Analytics>('/api/admin/analytics')) }
    catch (e) { setError(errText(e)) }
    finally { setLoading(false) }
  }, [])
  useEffect(() => { load() }, [load])

  if (loading && !data) return <ViewSkeleton label="Loading admin dashboard…" />
  if (error && !data) {
    return <CardMessage title="Could not load admin analytics." hint={error}
      action={<button className={btn} onClick={load}>Try again</button>} />
  }
  if (!data) return <CardMessage title="No analytics available." />
  const t = data.totals
  return (
    <div>
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <H className="text-2xl font-extrabold text-slate-900 dark:text-white">Admin dashboard</H>
        <button className={`${chip} ml-auto`} onClick={load} disabled={loading}>
          {loading ? 'Refreshing…' : '↻ Refresh'}
        </button>
      </div>
      {error && <p role="alert" className="mb-4 rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-600 dark:bg-red-950">{error}</p>}

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard target={{ kind: 'people' }} label="Users" value={num(t.users)} hint={`${num(t.freelancers)} freelancers`} />
        <StatCard target={{ kind: 'freelance' }} label="Services" value={num(t.services)} hint={`${num(t.jobs)} jobs posted`} />
        <StatCard target={{ kind: 'admin' }} label="Open disputes" value={num(t.disputesOpen)} hint={`${num(t.cashoutsPending)} cash-outs pending`} />
        <StatCard target={{ kind: 'more', tab: 'work' }} label="Referrals" value={num(t.referrals)} hint={`${num(t.pushSubscriptions)} push subscriptions`} />
        <StatCard target={{ kind: 'admin' }} label="GMV (all contracts)" value={naira(t.gmvKobo)} hint={`Completed: ${naira(t.completedGmvKobo)}`} />
        <StatCard target={{ kind: 'wallet' }} label="Platform balance" value={naira(t.platformBalanceKobo)} hint="Test-mode ledger" />
        <StatCard target={{ kind: 'admin' }} label="Held in escrow" value={naira(t.escrowKobo)} hint={`Paid out: ${naira(t.paidOutKobo)}`} />
        <StatCard target={{ kind: 'wallet' }} label="Referral bonuses paid" value={naira(t.referralBonusesKobo)} />
      </div>

      <section className={`${card} mt-4`} aria-label="Signups and contracts chart">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Last 30 days</h2>
        <div className="mt-3"><SeriesChart series={data.series ?? []} /></div>
      </section>

      <div className="mt-4 grid gap-4 sm:grid-cols-2">
        <BreakdownList title="Contracts by state" entries={Object.entries(data.contractsByState ?? {})} format={num} />
        <BreakdownList title="Fee totals" entries={Object.entries(data.feeTotalsKobo ?? {})} format={naira} />
      </div>

      <section className={`${card} mt-4`} aria-label="Admin queues">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Queues needing attention</h2>
        <ul className="mt-3 grid gap-3 text-sm sm:grid-cols-3">
          <li><button type="button" onClick={() => navigateTo({ kind: 'admin' })} aria-label="Open disputes in admin" className="min-h-11 w-full rounded-2xl bg-slate-50 px-4 py-3 text-left hover:bg-amber-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:bg-slate-800/60 dark:hover:bg-amber-950/40"><b className="text-lg text-slate-900 dark:text-white">{num(data.queues.disputes)}</b><span className="block text-slate-500">Disputes open</span><span className="text-xs font-bold text-amber-700 dark:text-amber-400">Open ›</span></button></li>
          <li><button type="button" onClick={() => navigateTo({ kind: 'wallet' })} aria-label="Open cash-outs in wallet" className="min-h-11 w-full rounded-2xl bg-slate-50 px-4 py-3 text-left hover:bg-amber-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:bg-slate-800/60 dark:hover:bg-amber-950/40"><b className="text-lg text-slate-900 dark:text-white">{num(data.queues.cashouts)}</b><span className="block text-slate-500">Cash-outs pending</span><span className="text-xs font-bold text-amber-700 dark:text-amber-400">Open ›</span></button></li>
          <li><button type="button" onClick={() => navigateTo({ kind: 'admin' })} aria-label="Open password resets in admin" className="min-h-11 w-full rounded-2xl bg-slate-50 px-4 py-3 text-left hover:bg-amber-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:bg-slate-800/60 dark:hover:bg-amber-950/40"><b className="text-lg text-slate-900 dark:text-white">{num(data.queues.passwordResets)}</b><span className="block text-slate-500">Password resets</span><span className="text-xs font-bold text-amber-700 dark:text-amber-400">Open ›</span></button></li>
        </ul>
        <p className="mt-3 text-sm text-slate-500">
          Cash-out and dispute queues are actioned in the Wallet admin section — open Wallet to approve
          cash-outs and resolve disputes.
        </p>
      </section>

      <section className={`${card} mt-4`} aria-label="Recent signups">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Recent signups</h2>
        {(data.recentSignups ?? []).length === 0
          ? <p className="mt-2 text-sm text-slate-500">No signups yet.</p>
          : (
            <>
            {/* Phone: stacked cards, no sideways-scrolling table. */}
            <ul className="mt-3 divide-y divide-slate-100 dark:divide-slate-800 sm:hidden">
              {data.recentSignups.map((u) => (
                <li key={u.id} className="py-3 text-sm">
                  <p className="break-words font-semibold text-slate-900 dark:text-white">
                    <ProfileLink userId={u.id} username={u.username} name={u.name}>{u.name}</ProfileLink>
                    {u.isAdmin && <span className="ml-2 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 dark:bg-amber-950">admin</span>}
                    {u.isBanned && <span className="ml-2 rounded-full bg-red-100 px-2 py-0.5 text-xs font-bold text-red-600 dark:bg-red-950">banned</span>}
                  </p>
                  <p className="break-all text-xs text-slate-500">@{u.username} · #{u.id} · {u.email}</p>
                  <p className="text-xs text-slate-500">Joined {u.createdAt} UTC</p>
                </li>
              ))}
            </ul>
            <div className="mt-3 hidden overflow-x-auto sm:block">
              <table className="w-full text-left text-sm">
                <thead>
                  <tr className="text-xs text-slate-500">
                    <th className="py-2 pr-3 font-semibold">Member</th>
                    <th className="py-2 pr-3 font-semibold">Email</th>
                    <th className="py-2 pr-3 font-semibold">Joined</th>
                    <th className="py-2 font-semibold">Flags</th>
                  </tr>
                </thead>
                <tbody>
                  {data.recentSignups.map((u) => (
                    <tr key={u.id} className="border-t border-slate-100 align-top dark:border-slate-800">
                      <td className="py-2 pr-3">
                        <span className="font-semibold text-slate-900 dark:text-white">{u.name}</span>
                        <span className="block text-xs text-slate-500">@{u.username} · #{u.id}</span>
                      </td>
                      <td className="break-all py-2 pr-3">{u.email}</td>
                      <td className="whitespace-nowrap py-2 pr-3 text-slate-500">{u.createdAt} UTC</td>
                      <td className="py-2">
                        {u.isAdmin && <span className="mr-1 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 dark:bg-amber-950">admin</span>}
                        {u.isBanned && <span className="rounded-full bg-red-100 px-2 py-0.5 text-xs font-bold text-red-600 dark:bg-red-950">banned</span>}
                        {!u.isAdmin && !u.isBanned && <span className="text-slate-500">—</span>}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            </>
          )}
      </section>
    </div>
  )
}

// --- Web push settings ---

function urlBase64ToUint8Array(base64url: string): Uint8Array<ArrayBuffer> {
  const padding = '='.repeat((4 - (base64url.length % 4)) % 4)
  const base64 = (base64url + padding).replace(/-/g, '+').replace(/_/g, '/')
  const raw = window.atob(base64)
  const bytes = new Uint8Array(new ArrayBuffer(raw.length))
  for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i)
  return bytes
}

/** navigator.serviceWorker.ready never settles when no SW is registered
 *  (e.g. dev builds register none), so always race it against a timeout. */
function serviceWorkerReady(timeoutMs: number): Promise<ServiceWorkerRegistration> {
  return Promise.race([
    navigator.serviceWorker.ready,
    new Promise<never>((_, reject) =>
      window.setTimeout(() => reject(new Error('Service worker is not active yet')), timeoutMs)),
  ])
}

function subscriptionBody(sub: PushSubscription) {
  const json = sub.toJSON()
  if (!json.endpoint || !json.keys?.p256dh || !json.keys?.auth) {
    throw new Error('This browser returned an incomplete push subscription')
  }
  return { endpoint: json.endpoint, keys: { p256dh: json.keys.p256dh, auth: json.keys.auth } }
}

const pushSupported = () =>
  'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window

function isIosNotInstalled() {
  const ua = navigator.userAgent
  const ios = /iPad|iPhone|iPod/.test(ua) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  const standalone = window.matchMedia('(display-mode: standalone)').matches ||
    (navigator as { standalone?: boolean }).standalone === true
  return ios && !standalone
}

export function PushSettingsCard() {
  const [supported] = useState(pushSupported)
  const [iosHint] = useState(isIosNotInstalled)
  const [permission, setPermission] = useState<NotificationPermission | 'unsupported'>(
    () => ('Notification' in window ? Notification.permission : 'unsupported'))
  const [subscribed, setSubscribed] = useState<boolean | null>(null)
  const [serverCount, setServerCount] = useState<number | null>(null)
  const [swNote, setSwNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const refresh = useCallback(async () => {
    if ('Notification' in window) setPermission(Notification.permission)
    try {
      const r = await api<{ count: number }>('/api/push/subscriptions')
      setServerCount(r.count)
    } catch { setServerCount(null) }
    if (!pushSupported()) { setSubscribed(false); return }
    try {
      const reg = await serviceWorkerReady(4000)
      setSwNote('')
      setSubscribed(Boolean(await reg.pushManager.getSubscription()))
    } catch {
      setSubscribed(null)
      setSwNote('The app service worker is not active in this browser session yet (it registers on the production site). Reload the page, then try again.')
    }
  }, [])
  useEffect(() => { refresh() }, [refresh])

  async function enable() {
    setBusy(true); setError('')
    try {
      const perm = Notification.permission === 'default'
        ? await Notification.requestPermission()
        : Notification.permission
      setPermission(perm)
      if (perm !== 'granted') {
        throw new Error(perm === 'denied'
          ? 'Notifications are blocked for this site. Allow them in your browser site settings, then try again.'
          : 'Notification permission was not granted.')
      }
      const { publicKey } = await api<{ publicKey: string }>('/api/push/vapid-public-key')
      if (!publicKey) throw new Error('Push is not configured on the server yet.')
      const reg = await serviceWorkerReady(8000)
      const existing = await reg.pushManager.getSubscription()
      const sub = existing ?? await reg.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: urlBase64ToUint8Array(publicKey),
      })
      await api('/api/push/subscriptions', { method: 'POST', body: JSON.stringify(subscriptionBody(sub)) })
      toast('Push notifications enabled on this device', 'success')
      await refresh()
    } catch (e) {
      setError(errText(e))
      await refresh().catch(() => {})
    } finally { setBusy(false) }
  }

  async function disable() {
    setBusy(true); setError('')
    try {
      const reg = await serviceWorkerReady(8000)
      const sub = await reg.pushManager.getSubscription()
      if (sub) {
        // Server identifies the subscription by endpoint alone; the
        // p256dh/auth keys are only needed when subscribing.
        await api('/api/push/subscriptions', { method: 'DELETE', body: JSON.stringify({ endpoint: sub.endpoint }) })
        await sub.unsubscribe()
      }
      toast('Push notifications disabled on this device', 'success')
      await refresh()
    } catch (e) {
      setError(errText(e))
      await refresh().catch(() => {})
    } finally { setBusy(false) }
  }

  return (
    <section className={card} aria-label="Push notification settings">
      <h2 className="font-extrabold text-slate-900 dark:text-white">🔔 Push notifications</h2>
      {!supported ? (
        <div className="mt-2 text-sm text-slate-500">
          <p>This browser does not support web push notifications.</p>
          {iosHint && (
            <p className="mt-2 rounded-2xl bg-amber-50 px-4 py-3 font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
              On iPhone/iPad, push only works in the installed app: tap Share → “Add to Home Screen”,
              open KudiCircle from your home screen, then enable notifications here.
            </p>
          )}
        </div>
      ) : (
        <>
          <p className="mt-1 text-sm text-slate-500">
            Get notified on this device about messages, contracts and wallet activity — even when
            KudiCircle is closed.
          </p>
          <p className="mt-3 text-sm" role="status">
            {subscribed === null && 'Checking this device…'}
            {subscribed === true && <span className="font-semibold text-green-700">✓ Enabled on this device</span>}
            {subscribed === false && permission !== 'denied' && 'Not enabled on this device.'}
            {permission === 'denied' && (
              <span className="font-semibold text-red-600">
                Notifications are blocked for this site — allow them in your browser site settings to enable push.
              </span>
            )}
            {serverCount !== null && (
              <span className="block text-xs text-slate-500">
                {serverCount} device{serverCount === 1 ? '' : 's'} registered to your account.
              </span>
            )}
          </p>
          {iosHint && (
            <p className="mt-2 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
              On iPhone/iPad, install KudiCircle first (Share → “Add to Home Screen”) and enable
              notifications from the installed app.
            </p>
          )}
          {swNote && <p className="mt-2 text-sm text-slate-500">{swNote}</p>}
          {error && <p role="alert" className="mt-2 text-sm font-semibold text-red-600">{error}</p>}
          <div className="mt-3 flex flex-wrap gap-2">
            {subscribed
              ? <button className={chip} disabled={busy} onClick={disable}>{busy ? 'Working…' : 'Disable on this device'}</button>
              : <button className={btn} disabled={busy || permission === 'denied'} onClick={enable}>{busy ? 'Working…' : 'Enable push notifications'}</button>}
          </div>
        </>
      )}
    </section>
  )
}

// --- Referrals: full Refer & Earn page ---
//
// Consumes the extended GET /api/me/referrals payload. Nested objects
// are read defensively (optional fields / common aliases) so the page
// still renders against the older payload while the backend rolls
// out: missing sections fall back to the published plan prices and
// empty states instead of crashing. All money is test-mode Kudi
// Credit / test wallet money — never presented as withdrawable cash.

type ReferralPerson = {
  id?: number; userId?: number; name?: string; username?: string
  avatarUrl?: string; status?: string; createdAt?: string; rewardedAt?: string
}

type CreditLot = {
  id?: number | string; status?: string; source?: string; reason?: string; trigger?: string
  amountKobo?: number; originalKobo?: number; remainingKobo?: number; availableKobo?: number
  createdAt?: string; availableAt?: string; releaseAt?: string; expiresAt?: string; reference?: string
}

type ReferralReward = {
  id?: number | string; status?: string; trigger?: string; type?: string; source?: string
  amountKobo?: number; creditKobo?: number; bonusKobo?: number
  refereeName?: string; refereeUsername?: string; name?: string; username?: string
  createdAt?: string; availableAt?: string; releaseAt?: string; expiresAt?: string; reference?: string
}

type LeaderboardEntry = {
  rank?: number; id?: number; userId?: number; name?: string; username?: string; avatarUrl?: string
  rewarded?: number; rewardedReferrals?: number; referrals?: number; earnedKobo?: number; isMe?: boolean
}

type ReferralProduct = {
  id?: string; product?: string; key?: string; name?: string; title?: string; description?: string
  priceKobo?: number; amountKobo?: number; discountedPriceKobo?: number; firstPriceKobo?: number
  payableKobo?: number; discountKobo?: number; period?: string
  owned?: boolean; active?: boolean; purchased?: boolean; expiresAt?: string
}

type ProtectDeal = {
  id: number | string; status?: string; description?: string; reference?: string
  amountKobo?: number; feeKobo?: number; totalKobo?: number; creditAppliedKobo?: number
  counterpartyName?: string; counterpartyUsername?: string; counterparty?: string
  creatorName?: string; creatorUsername?: string; role?: string
  isCreator?: boolean; isCounterparty?: boolean; canRelease?: boolean; canRefund?: boolean
  createdAt?: string; releasedAt?: string; refundedAt?: string
}

type Referrals = {
  code: string; link: string; qrUrl?: string; profileLink?: string; profileQrUrl?: string; bonusKobo?: number; cap?: number
  counts: {
    invited?: number; joined?: number; pending?: number; rewarded?: number
    capped?: number; total?: number
  }
  earnedKobo: number
  referrals?: ReferralPerson[]
  credit?: {
    availableKobo?: number; pendingKobo?: number; expiredKobo?: number; lots?: CreditLot[]
  }
  tier?: { name?: string; rewarded?: number; nextAt?: number | null; nextName?: string; bonusBps?: number }
  leaderboard?: LeaderboardEntry[]
  rewards?: ReferralReward[]
  products?: ReferralProduct[]
  subscription?: { plan?: string; name?: string; status?: string; expiresAt?: string; renewsAt?: string; currentPeriodEnd?: string } | string | null
  verification?: {
    identity?: boolean | string; business?: boolean | string
    identityStatus?: string; businessStatus?: string; level?: string; status?: string
  } | string | null
  protectDeals?: ProtectDeal[]
}

async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    let ok = false
    try { ok = document.execCommand('copy') } catch { ok = false }
    ta.remove()
    return ok
  }
}

type Affiliate = {
  code: string
  links: { site: string; bot: string; miniApp: string; channel: string }
  byStatus: Record<string, { events: number; commissionKobo: number; commissionStars: number }>
  terms: { testMode: boolean; starsEnabled: boolean; note: string }
}

const idemKey = () =>
  typeof crypto !== 'undefined' && 'randomUUID' in crypto
    ? crypto.randomUUID()
    : `${Date.now()}-${Math.random().toString(36).slice(2)}`

function fmtDate(value?: string): string {
  if (!value) return ''
  const raw = value.trim()
  const parsed = new Date(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}/.test(raw) ? `${raw.replace(' ', 'T')}Z` : raw)
  if (Number.isNaN(parsed.getTime())) return raw
  return parsed.toLocaleString(undefined, {
    day: 'numeric', month: 'short', year: 'numeric', hour: 'numeric', minute: '2-digit',
  })
}

function daysUntil(value?: string): number | null {
  if (!value) return null
  const raw = value.trim()
  const parsed = new Date(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}/.test(raw) ? `${raw.replace(' ', 'T')}Z` : raw)
  if (Number.isNaN(parsed.getTime())) return null
  return Math.ceil((parsed.getTime() - Date.now()) / 86_400_000)
}

function statusPill(status?: string): string {
  const s = (status ?? '').toLowerCase()
  if (['rewarded', 'available', 'released', 'active', 'verified', 'completed', 'paid'].includes(s)) {
    return 'bg-green-100 text-green-700 dark:bg-green-950 dark:text-green-300'
  }
  if (['expired', 'cancelled', 'canceled', 'refunded', 'clawed_back', 'rejected', 'capped'].includes(s)) {
    return 'bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400'
  }
  return 'bg-amber-100 text-amber-700 dark:bg-amber-950 dark:text-amber-300'
}

const PRODUCT_FALLBACKS: (ReferralProduct & { key: string })[] = [
  {
    key: 'identity', name: 'Identity verification', priceKobo: 150_000, discountedPriceKobo: 120_000,
    description: 'Verify who you are and earn a verified badge. Referred users save ₦300 where eligible.',
  },
  {
    key: 'business', name: 'Business verification', priceKobo: 500_000, discountedPriceKobo: 450_000,
    description: 'Verify your business for extra trust. Referred users save ₦500 where eligible.',
  },
  {
    key: 'plus', name: 'KudiCircle Plus', priceKobo: 199_900, discountedPriceKobo: 99_900, period: 'month',
    description: 'Plus subscription. Referred users pay ₦999 for the first month where eligible.',
  },
  {
    key: 'pro', name: 'KudiCircle Pro', priceKobo: 499_900, discountedPriceKobo: 299_900, period: 'month',
    description: 'Pro subscription. Referred users pay ₦2,999 for the first month where eligible.',
  },
]

function productKeyOf(p: ReferralProduct): string {
  const raw = `${p.key ?? p.product ?? p.id ?? p.name ?? p.title ?? ''}`.toLowerCase()
  if (raw.includes('business')) return 'business'
  if (raw.includes('identity')) return 'identity'
  if (raw.includes('pro')) return 'pro'
  if (raw.includes('plus')) return 'plus'
  return raw.replace(/[^a-z0-9_-]/g, '')
}

function ReferralInstructions({ ha }: { ha: boolean }) {
  const triggers: [string, string, string][] = ha
    ? [
        ['Ya kammala contract/aiki na farko', 'Credit ₦500*', 'Credit ₦500*'],
        ['Ya sayi identity verification (₦1,500)', 'Rangwame ₦300', 'Credit ₦300'],
        ['Ya sayi business verification (₦5,000)', 'Rangwame ₦500', 'Credit ₦500'],
        ['Ya yi Plus (₦1,999/wata)', 'Wata na farko ₦999', 'Credit ₦500 + 10% na subscription na wata 6'],
        ['Ya yi Pro (₦4,999/wata)', 'Wata na farko ₦2,999', 'Credit ₦1,000 + 10% na subscription na wata 6'],
        ['Ya sayi featured boost na farko (₦1,000)', 'Rangwame ₦200', 'Credit ₦200'],
        ['Sayarwa na farko a marketplace ta escrow (₦10,000+)', 'An yafe commission (har ₦1,000)', 'Credit ₦250'],
        ['Protect escrow na farko', 'An raba kuɗin sabis gida biyu', 'Credit ₦250'],
        ['Commission da abokinka ya samar a tsawon lokaci', '—', '5% na commission ɗinsa a matsayin credit, kowane wata na wata 12, har ₦25,000 ga kowane aboki'],
      ]
    : [
        ['Completes first contract/job', '₦500 credit*', '₦500 credit*'],
        ['Buys identity verification (₦1,500)', '₦300 discount', '₦300 credit'],
        ['Buys business verification (₦5,000)', '₦500 discount', '₦500 credit'],
        ['Subscribes to Plus (₦1,999/month)', 'First month ₦999', '₦500 credit + 10% of their subscription as credit for 6 months'],
        ['Subscribes to Pro (₦4,999/month)', 'First month ₦2,999', '₦1,000 credit + 10% of their subscription as credit for 6 months'],
        ['Buys first featured boost (₦1,000)', '₦200 discount', '₦200 credit'],
        ['First marketplace sale through escrow (₦10,000+)', 'Commission waived (up to ₦1,000)', '₦250 credit'],
        ['First KudiCircle Protect escrow deal', 'Fee halved', '₦250 credit'],
        ["Referee's lifetime commission milestone", '—', "5% of their commission as credit, monthly for 12 months, capped at ₦25,000 per referee"],
      ]
  const timelines: [string, string][] = ha
    ? [
        ['Contract/aiki na farko', 'Kwana 7 bayan an kammala, an miƙa, kuma an ba da rating — idan babu jayayya ko refund'],
        ['Verification / boost', 'Bayan an tabbatar da biya kuma lokacin refund ya wuce'],
        ['Subscription', 'Bayan sabuntawa na farko, ko kwana 30, gwargwadon abin da tsarin ya nuna'],
        ['Marketplace / Protect escrow', 'Bayan an saki escrow ga mai sayarwa kuma lokacin jayayya ya wuce'],
        ['Kasafin shiri na wata ya cika', 'Bonus zai tsaya Pending, ya saku a wata mai zuwa'],
      ]
    : [
        ['First contract/job', '7 days after completion, delivery and rating — if there is no dispute or refund'],
        ['Verification / boost purchase', 'After payment is confirmed and the refund window passes'],
        ['Subscription', 'After the first renewal, or 30 days, whichever the system shows'],
        ['Marketplace / Protect escrow', 'After escrow is released to the seller and the dispute window passes'],
        ['Monthly programme budget full', 'The bonus stays Pending and releases the next month'],
      ]
  const tiers: [string, string, string][] = ha
    ? [
        ['🌱 Connector', '1+', 'Bonus na asali, ci gaban badge na Connector'],
        ['🔗 Ambassador', '10+', '+10% a duk credit na gayyata, badge na Ambassador'],
        ['📣 Community Builder', '25+', '+20% credit, Plus kyauta yayin da kake aiki (aƙalla gayyata 5 da aka ba da lada a kowane kwata), fitowa a Find People'],
        ['👑 Circle Champion', '50+', '+30% credit, Pro kyauta, badge na Champion, samun dama da wuri'],
      ]
    : [
        ['🌱 Connector', '1+', 'Base bonuses, Connector badge progress'],
        ['🔗 Ambassador', '10+', '+10% on all referral credits, Ambassador badge'],
        ['📣 Community Builder', '25+', '+20% credits, free Plus while active (≥5 rewarded referrals per quarter), featured in Find People'],
        ['👑 Circle Champion', '50+', '+30% credits, free Pro, Champion badge, early access'],
      ]
  const faqs: [string, string][] = ha
    ? [
        ['Abokina ya yi rajista. Ina bonus ɗina?', 'Rajista kaɗai ba ta sakin bonus. Dole ne abokinka ya kammala aiki da ya cancanta, sannan lokacin tsaro ya wuce.'],
        ['Abokina ya kammala aiki amma bonus har yanzu Pending ne. Me ya sa?', 'Bonus na contract ana sakin shi kwana 7 bayan kammalawa, miƙawa, da rating, idan babu jayayya. Duba ranar sakin a wannan shafin.'],
        ['Zan iya cire credit ɗina a matsayin kuɗin hannu?', "A'a. Kudi Credit za a iya kashe shi a cikin KudiCircle kaɗai. Ba kuɗin hannu ba ne kuma ba za a iya tura shi ba."],
        ['Yaushe credit ɗina zai ƙare?', 'Kwanaki 90 bayan an saki shi. Za ka samu tunatarwa kwana 7 kafin ya ƙare. Credit da ya ƙare ba za a iya dawo da shi ba.'],
        ['Abokina ya manta ya yi amfani da link ɗina. Za ku iya ƙara ni yanzu?', "A'a. Ana tabbatar da mai gayyata lokacin rajista kuma ba za a iya canza shi ba. Wannan doka tana kare kowa daga jayayya."],
        ['Zan iya gayyatar mutane a wajen Najeriya?', 'I, kowa zai iya shiga. Bonus zai saku ta hanya ɗaya idan sun yi aiki na gaske a KudiCircle.'],
        ['Wannan tsari ne na pyramid / multi-level?', "A'a. Kana samu ne kawai daga mutanen da kai da kanka ka gayyata kai tsaye. Ba ka samu daga abokan abokanka."],
        ['Kuɗin yana test mode. Bonus ɗina na gaske ne?', 'A yanzu, bonus test credit ne yayin da KudiCircle ke kammala shirin biyan kuɗi na gaske. Za mu sanar a fili idan an fara biyan kuɗi na gaske.'],
        ['Wa zan tuntuɓa idan bonus ɗina ya ɓace?', 'Da farko duba wannan shafin don matsayi (Invited / Pending / Available). Idan har yanzu yana da matsala bayan ranar sakin, tura feedback daga cikin shafin tare da username na abokinka da lambar transaction (KC-TXN-…) domin admin ya iya bin diddigi.'],
      ]
    : [
        ['My friend signed up. Where is my bonus?', 'Signup alone does not release a bonus. Your friend must complete a qualifying action, then the safety period must pass.'],
        ['My friend completed a job but the bonus is still Pending. Why?', 'Contract bonuses release 7 days after completion, delivery, and rating, if there is no dispute. Check the release date on this page.'],
        ['Can I withdraw my credit as cash?', 'No. Kudi Credit can only be spent inside KudiCircle. It is not cash and cannot be transferred.'],
        ['When does my credit expire?', '90 days after release. You get a reminder 7 days before expiry. Expired credit cannot be restored.'],
        ['My friend forgot to use my link. Can you add me as referrer now?', 'No. The referrer is fixed at signup and cannot be changed. This rule protects everyone from disputes.'],
        ['Can I invite people outside Nigeria?', 'Yes, anyone can join. Bonuses release the same way when they do real business on KudiCircle.'],
        ['Is this a pyramid / multi-level scheme?', 'No. You earn only from people you directly invited. You do not earn from your friends’ friends.'],
        ['The money is in test mode. Is my bonus real?', 'For now, bonuses are test credits while KudiCircle finishes real-payment setup. We will announce clearly when real payments and real credits begin.'],
        ['Who do I contact if my bonus is missing?', 'First check this page for the status (Invited / Pending / Available). If it still looks wrong after the release date, send feedback from inside the site with your friend’s username and the transaction reference (KC-TXN-…) so admin can trace it.'],
      ]
  const section = 'rounded-2xl bg-slate-50 p-4 dark:bg-slate-800/60'
  const h4 = 'font-extrabold text-slate-900 dark:text-white'
  const list = 'mt-2 list-disc space-y-1.5 pl-5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'
  const tableWrap = 'mt-3 overflow-x-auto rounded-2xl border border-slate-200 dark:border-slate-700'
  const th = 'px-3 py-2 text-left text-xs font-extrabold uppercase tracking-wide text-slate-500'
  const td = 'border-t border-slate-200 px-3 py-2 align-top text-sm dark:border-slate-700'

  return (
    <div className="mt-4 space-y-4">
      <div className="rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
        {ha
          ? 'Muhimmi: ba za ka samu bonus ba idan abokinka ya yi rajista kawai. Dukanku za ku samu idan abokinka ya yi aiki na gaske — misali, ya kammala aiki/contract na farko. Kuɗi yana test mode tukuna: bonus test credit ne, ba kuɗi na gaske ba.'
          : 'Important: you do not earn a bonus when your friend only signs up. You both earn when your friend does real business — for example, completes their first job/contract. Money is still in test mode: bonuses are test credits, not real cash yet.'}
      </div>

      <div className={section}>
        <h4 className={h4}>{ha ? '1. Menene Kudi Credit?' : '1. What is Kudi Credit?'}</h4>
        <ul className={list}>
          {(ha
            ? ['Ana iya kashe shi a cikin KudiCircle kaɗai — boost, verification, subscription, ko rage commission.', 'Ba kuɗin hannu ba ne, ba za a iya cire shi zuwa banki ba, ba za a iya tura shi ga wani ba.', 'Yana aiki na kwana 90 daga ranar da aka saki shi; bayan haka credit da ba a yi amfani da shi ba zai ƙare kuma ba za a dawo da shi ba.', 'Za ka samu tunatarwa kwana 7 kafin ya ƙare.']
            : ['Spendable inside KudiCircle only — boosts, verification, subscription, or commission offset.', 'Not cash, not withdrawable to a bank account, and not transferable to another person.', 'Valid for 90 days from release; unused credit then expires and cannot be restored.', 'You get a reminder 7 days before expiry.']
          ).map((line) => <li key={line}>{line}</li>)}
        </ul>
      </div>

      <div className="grid gap-4 md:grid-cols-2">
        <div className={section}>
          <h4 className={h4}>{ha ? '2. Ga mai gayyata (referrer)' : '2. For the person inviting (referrer)'}</h4>
          <ol className="mt-2 list-decimal space-y-1.5 pl-5 text-sm leading-relaxed text-slate-600 dark:text-slate-300">
            {(ha
              ? ['Kwafi link ɗinka ko QR code ɗinka a wannan shafin.', 'Raba shi a WhatsApp, Telegram, X, ko kai tsaye ga mutum.', 'Abokinka dole ne ya yi rajista ta link ɗinka ko ya saka code ɗinka lokacin rajista — ba za a iya ƙara shi daga baya ba.', 'Jira abokinka ya yi aiki na gaske (sashe na 4), sannan lokacin tsaro ya wuce (sashe na 5).', 'Duba Invited / Pending / Available da ranar ƙarewa a wannan shafin; za ka samu sanarwa idan an saki bonus.', 'Kashe credit ɗinka cikin kwana 90.']
              : ['Copy your link or QR code on this page.', 'Share it on WhatsApp, Telegram, X, or in person.', 'Your friend must sign up through your link or enter your code at signup — it cannot be added later.', 'Wait for your friend to do real business (section 4), then for the safety period (section 5).', 'Check Invited / Pending / Available and expiry dates here; you are notified when a bonus releases.', 'Spend your credit within 90 days.']
            ).map((line) => <li key={line}>{line}</li>)}
          </ol>
        </div>
        <div className={section}>
          <h4 className={h4}>{ha ? '3. Ga wanda aka gayyata (referee)' : '3. For the person invited (referee)'}</h4>
          <ol className="mt-2 list-decimal space-y-1.5 pl-5 text-sm leading-relaxed text-slate-600 dark:text-slate-300">
            {(ha
              ? ['Buɗe link ɗin abokinka ka yi rajista, ko saka code ɗinsa a fom ɗin rajista. Mai gayyata ɗaya kaɗai, kuma ana tabbatar da shi lokacin rajista.', 'Tabbatar da email ɗinka; asusunka dole ne ya kai aƙalla awa 24 kafin bonus ya ƙirgu.', 'Cika profile ɗinka — hoto, headline, ƙwarewa ko ayyuka.', 'Yi aiki na gaske tare da mutum daban — ba asusunka na biyu ba, ba shiri na ƙarya da mai gayyatarka ba.', 'Credit ɗin maraba zai bayyana a matsayin Available bayan lokacin tsaro; kashe shi cikin kwana 90.']
              : ['Open your friend’s link and sign up, or enter their code on the signup form. One referrer only, fixed at signup.', 'Verify your email; your account must be at least 24 hours old before any bonus can count.', 'Complete your profile — photo, headline, skills or services.', 'Do real business with a different person — not your own second account, and not a fake arrangement with your inviter.', 'Your welcome credit appears as Available after the safety period; spend it within 90 days.']
            ).map((line) => <li key={line}>{line}</li>)}
          </ol>
        </div>
      </div>

      <div className={section}>
        <h4 className={h4}>{ha ? '4. Waɗanne ayyuka ne ke sakin bonus?' : '4. What actions release a bonus?'}</h4>
        <div className={tableWrap}>
          <table className="w-full min-w-[34rem] text-left">
            <thead><tr>
              <th className={th}>{ha ? 'Abokinka ya yi wannan' : 'Your friend does this'}</th>
              <th className={th}>{ha ? 'Aboki ya samu' : 'Friend (referee) gets'}</th>
              <th className={th}>{ha ? 'Kai ka samu' : 'You (referrer) get'}</th>
            </tr></thead>
            <tbody>
              {triggers.map(([a, b, c]) => (
                <tr key={a}><td className={`${td} font-semibold`}>{a}</td><td className={td}>{b}</td><td className={td}>{c}</td></tr>
              ))}
            </tbody>
          </table>
        </div>
        <ul className={list}>
          <li>{ha
            ? '* Dokar ƙaramin aiki na farko: idan contract na farko bai kai ₦20,000 ba, kowane ɓangare zai samu credit daidai da 10% na darajar contract — mafi ƙanƙanta ₦100, mafi girma ₦500. Misali: aiki na ₦3,000 = ₦300 ga kowane ɓangare.'
            : '* Small first job rule: if the first contract is below ₦20,000, each side gets credit equal to 10% of the contract value — minimum ₦100, maximum ₦500. Example: a ₦3,000 first job = ₦300 each.'}</li>
          <li>{ha
            ? 'Abokinka zai iya jawo bonus fiye da ɗaya a tsawon lokaci (verification, sannan subscription, sannan aiki) — ana ba da lada ga kowanne daban.'
            : 'Your friend can trigger more than one bonus over time (verify, then subscribe, then complete a job) — each is rewarded separately.'}</li>
          <li>{ha
            ? 'Iyakoki: gayyata 50 da aka ba da lada ga kowane mai gayyata (fiye da haka ga Circle Champions); credit ₦25,000 gaba ɗaya daga aboki ɗaya; idan kasafin wata ya cika, bonus zai tsaya Pending har wata mai zuwa.'
            : 'Limits: 50 rewarded referrals per referrer (higher for Circle Champions); ₦25,000 total credit from any one friend; if the monthly budget is full, bonuses stay Pending until next month.'}</li>
        </ul>
      </div>

      <div className={section}>
        <h4 className={h4}>{ha ? '5. Yaushe ake sakin bonus?' : '5. When is the bonus released?'}</h4>
        <div className={tableWrap}>
          <table className="w-full min-w-[28rem] text-left">
            <thead><tr><th className={th}>{ha ? 'Aiki' : 'Action'}</th><th className={th}>{ha ? 'Ana sakin bonus' : 'Bonus released'}</th></tr></thead>
            <tbody>
              {timelines.map(([a, b]) => (
                <tr key={a}><td className={`${td} font-semibold`}>{a}</td><td className={td}>{b}</td></tr>
              ))}
            </tbody>
          </table>
        </div>
        <p className="mt-2 text-sm leading-relaxed text-slate-600 dark:text-slate-300">
          {ha
            ? 'Idan contract ya sami jayayya, refund, ko soke shi, za a soke bonus da ke Pending. Idan an riga an saki bonus kuma daga baya aka dawo da kuɗin, za a iya karɓe credit ɗin baya (clawback).'
            : 'If a contract is disputed, refunded, or cancelled, the pending bonus is cancelled. If a bonus was already released and the payment is later refunded or charged back, the credit may be taken back (clawback).'}
        </p>
      </div>

      <div className="grid gap-4 md:grid-cols-2">
        <div className={section}>
          <h4 className={h4}>{ha ? '6. Dokokin cancanta' : '6. Eligibility rules'}</h4>
          <ul className={list}>
            {(ha
              ? ['Asusunka yana cikin kyakkyawan hali (ba a hana ka ba, ba a dakatar da kai ba).', 'Abokinka mutum ne na gaske, daban — ba kai ba, ba asusunka na biyu ba.', 'Ya shiga ta link/code ɗinka, email ɗinsa a tabbatar, asusunsa ya kai awa 24.', 'Kasuwancin na gaske ne: aiki na gaske, miƙawa na gaske, biya ta escrow na KudiCircle.', 'Ba ka kai iyakokin gayyata ba. Ba za a iya sake gayyatar masu amfani da suke akwai ba.']
              : ['Your account is in good standing (not banned or suspended).', 'Your friend is a real, different person — not you, not your second account.', 'They joined through your link/code, are email-verified, and their account is 24+ hours old.', 'The business is real: real job, real delivery, real payment through KudiCircle escrow.', 'You have not reached the referral limits. Existing users cannot be “re-referred.”']
            ).map((line) => <li key={line}>{line}</li>)}
          </ul>
        </div>
        <div className={section}>
          <h4 className={h4}>{ha ? '7. Dokokin hana zamba' : '7. Anti-fraud rules'}</h4>
          <p className="mt-2 text-sm text-slate-600 dark:text-slate-300">
            {ha
              ? 'Waɗannan za su soke bonus, su cire credit, kuma za su iya sa a hana asusunka:'
              : 'These will cancel pending bonuses, remove released credit, and may get your account banned:'}
          </p>
          <ul className={list}>
            {(ha
              ? ['Gayyatar kanka da asusu na biyu, waya ta biyu, ko asusun da kake sarrafawa', 'Contract na ƙarya ba tare da aiki na gaske ba; wash trading', 'Neman refund bayan karɓar bonus (refund farming)', 'Ƙirƙirar asusu da yawa don credit na maraba', 'Spam na link ɗinka inda ba a maraba da shi ba', 'Sayarwa, bayarwa kyauta, ko tura credit ga wani']
              : ['Inviting yourself with a second account, phone, or an account you control', 'Fake contracts with no real work delivered; wash trading', 'Refund farming: paying, collecting the bonus, then asking for a refund', 'Creating many accounts to collect welcome credits', 'Spamming your link where it is not welcome', 'Selling, gifting, or transferring referral credit']
            ).map((line) => <li key={line}>❌ {line}</li>)}
          </ul>
          <p className="mt-2 text-sm font-semibold text-slate-600 dark:text-slate-300">
            {ha
              ? 'KudiCircle yana duba na’ura, lambar waya, identity, da bayanan biya. Bonus da aka yi wa alama zai je bincike na hannu. Idan kana shakka, tambayi admin kafin ka yi aiki.'
              : 'KudiCircle checks device, phone number, verified identity, and payment details. Flagged bonuses go to manual review. If in doubt, ask admin before you act.'}
          </p>
        </div>
      </div>

      <div className={section}>
        <h4 className={h4}>{ha ? '8. Matakan mai gayyata' : '8. Referrer tiers'}</h4>
        <div className={tableWrap}>
          <table className="w-full min-w-[28rem] text-left">
            <thead><tr>
              <th className={th}>{ha ? 'Mataki' : 'Tier'}</th>
              <th className={th}>{ha ? 'Gayyata da aka ba da lada' : 'Rewarded referrals'}</th>
              <th className={th}>{ha ? 'Ƙarin fa’idodi' : 'Extra benefits'}</th>
            </tr></thead>
            <tbody>
              {tiers.map(([a, b, c]) => (
                <tr key={a}><td className={`${td} font-semibold`}>{a}</td><td className={td}>{b}</td><td className={td}>{c}</td></tr>
              ))}
            </tbody>
          </table>
        </div>
        <p className="mt-2 text-sm text-slate-600 dark:text-slate-300">
          {ha
            ? '“Gayyata da aka ba da lada” yana nufin abokan da suka kammala aiki da ya cancanta — ba rajista kawai ba. Jerin jagora (leaderboard) na wata yana ƙidaya gayyata da aka ba da lada ne, ba rajista ba.'
            : '“Rewarded referrals” means friends who completed a qualifying action — not just signups. The monthly leaderboard also ranks rewarded referrals, not raw signups.'}
        </p>
      </div>

      <div className={section}>
        <h4 className={h4}>{ha ? '9. Tambayoyin da ake yawan yi' : '9. Frequently asked questions'}</h4>
        <div className="mt-2 divide-y divide-slate-200 dark:divide-slate-700">
          {faqs.map(([q, a]) => (
            <details key={q} className="py-2">
              <summary className="min-h-11 cursor-pointer py-2 font-semibold text-slate-900 dark:text-white">{q}</summary>
              <p className="pb-2 text-sm leading-relaxed text-slate-600 dark:text-slate-300">{a}</p>
            </details>
          ))}
        </div>
      </div>
    </div>
  )
}

export function ReferralCard() {
  const { lang, setLang } = useI18n()
  const ha = lang === 'ha'
  const tx = (en: string, haText: string) => (ha ? haText : en)
  const [data, setData] = useState<Referrals | null>(null)
  const [affiliate, setAffiliate] = useState<Affiliate | null>(null)
  const [error, setError] = useState('')
  const [actionError, setActionError] = useState('')
  const [loading, setLoading] = useState(true)
  const [copied, setCopied] = useState('')
  const [busy, setBusy] = useState('')
  const [useCredit, setUseCredit] = useState(true)
  const [protectForm, setProtectForm] = useState({ counterpartyUsername: '', amount: '', description: '' })
  const pendingKeys = useRef(new Map<string, string>())

  useEffect(() => {
    api<Affiliate>('/api/affiliate').then(setAffiliate).catch(() => {})
  }, [])
  const load = useCallback(async () => {
    setLoading(true); setError('')
    try { setData(await api<Referrals>('/api/me/referrals')) }
    catch (e) { setError(errText(e)) }
    finally { setLoading(false) }
  }, [])
  useEffect(() => { load() }, [load])

  // One idempotency key per logical action, kept across retries of
  // the same payload so a lost response cannot double-charge.
  const keyFor = (action: string) => {
    const existing = pendingKeys.current.get(action)
    if (existing) return existing
    const key = idemKey()
    pendingKeys.current.set(action, key)
    return key
  }

  async function runAction(action: string, fn: (idempotencyKey: string) => Promise<unknown>, success: string) {
    setBusy(action); setActionError('')
    try {
      const result = await fn(keyFor(action)) as { message?: string } | null
      pendingKeys.current.delete(action)
      toast(result?.message || success, 'success')
      await load()
      return true
    } catch (e) {
      setActionError(errText(e))
      toast(errText(e), 'error')
      return false
    } finally { setBusy('') }
  }

  if (loading && !data) return <ViewSkeleton label="Loading your referral link…" />
  if (error && !data) {
    return <CardMessage title="Could not load referrals." hint={error}
      action={<button className={btn} onClick={load}>Try again</button>} />
  }
  if (!data) return <CardMessage title="Referrals are not available yet." />

  const fullLink = /^https?:\/\//.test(data.link)
    ? data.link
    : window.location.origin + (data.link.startsWith('/') ? data.link : `/${data.link}`)
  const qrUrl = data.qrUrl
    ? (/^(https?:\/\/|data:)/.test(data.qrUrl)
        ? data.qrUrl
        : window.location.origin + (data.qrUrl.startsWith('/') ? data.qrUrl : `/${data.qrUrl}`))
    : ''
  const abs = (u?: string) => u ? (/^(https?:\/\/|data:)/.test(u) ? u : window.location.origin + (u.startsWith('/') ? u : `/${u}`)) : ''
  const profileLink = abs(data.profileLink)
  const profileQrUrl = abs(data.profileQrUrl)
  const bonusKobo = data.bonusKobo ?? 50_000
  const counts = data.counts ?? {}
  const invited = counts.invited ?? counts.joined ?? counts.total ?? (data.referrals?.length ?? 0)
  const pendingCount = counts.pending ?? 0
  const rewardedCount = counts.rewarded ?? data.tier?.rewarded ?? 0
  const credit = data.credit ?? {}
  const availableKobo = credit.availableKobo ?? 0
  const effectiveUseCredit = useCredit && availableKobo > 0
  const tier = data.tier
  const tierRewarded = tier?.rewarded ?? rewardedCount
  const tierNextAt = tier?.nextAt ?? null
  const tierProgress = tierNextAt && tierNextAt > 0
    ? Math.min(100, Math.round((tierRewarded / tierNextAt) * 100))
    : 100

  const shareEn = `I work/sell on KudiCircle — escrow protects your money. Join with my link and we both earn credit when you complete your first job: ${fullLink}`
  const shareHa = `Ina aiki/sayarwa a KudiCircle — escrow na kare kuɗinka. Shiga ta link ɗina, za mu samu credit idan ka kammala aiki na farko: ${fullLink}`
  const canShare = typeof navigator.share === 'function'

  const copy = async (label: string, text: string, done: string) => {
    if (await copyText(text)) {
      setCopied(label)
      toast(done, 'success')
      window.setTimeout(() => setCopied(''), 2500)
    } else {
      toast(tx('Copy failed — select and copy it manually', 'Kwafi ya gaza — zaɓi ka kwafa da hannu'), 'error')
    }
  }

  // Merge API products over the published-plan fallbacks so all four
  // purchase buttons always render, even before the backend ships.
  const apiProducts = new Map((data.products ?? []).map((p) => [productKeyOf(p), p]))
  const verification = typeof data.verification === 'object' && data.verification ? data.verification : {}
  const subscription = typeof data.subscription === 'object' && data.subscription ? data.subscription : {}
  const verifiedFor = (key: string) => {
    const v = key === 'identity'
      ? verification.identity ?? verification.identityStatus
      : verification.business ?? verification.businessStatus
    if (v === true || v === 'verified' || v === 'active') return true
    return key === 'business' && verification.level === 'business'
  }
  const products = PRODUCT_FALLBACKS.map((fallback) => {
    const p = { ...fallback, ...apiProducts.get(fallback.key) }
    const plan = (subscription.plan ?? subscription.name ?? '').toLowerCase()
    const subActive = ['active', 'trialing'].includes((subscription.status ?? '').toLowerCase())
    const owned = Boolean(p.owned ?? p.active ?? p.purchased)
      || ((fallback.key === 'identity' || fallback.key === 'business') && verifiedFor(fallback.key))
      || ((fallback.key === 'plus' || fallback.key === 'pro') && subActive && plan.includes(fallback.key))
    return { ...p, key: fallback.key, owned }
  })
  const subscriptionLabel = subscription.plan || subscription.name
    ? `${labelize(subscription.plan ?? subscription.name ?? '')}${subscription.status ? ` · ${labelize(subscription.status)}` : ''}`
    : tx('No active subscription', 'Babu subscription mai aiki')
  const subscriptionExpiry = subscription.expiresAt ?? subscription.renewsAt ?? subscription.currentPeriodEnd
  const verificationLabel = verifiedFor('business')
    ? tx('Business verified', 'An tabbatar da kasuwanci')
    : verifiedFor('identity')
      ? tx('Identity verified', 'An tabbatar da identity')
      : tx('Not verified yet', 'Ba a tabbatar ba tukuna')

  const buyProduct = async (p: (typeof products)[number]) => {
    const price = p.payableKobo ?? p.discountedPriceKobo ?? p.firstPriceKobo ?? p.priceKobo ?? p.amountKobo ?? 0
    const ok = window.confirm(tx(
      `Buy ${p.name ?? labelize(p.key)} for ${naira(price)}${p.period ? `/${p.period}` : ''} in test mode?${effectiveUseCredit ? ` Your available Kudi Credit (${naira(availableKobo)}) will be applied first.` : ''} This is test money, not a real charge.`,
      `Saye ${p.name ?? labelize(p.key)} akan ${naira(price)}${p.period ? `/${p.period}` : ''} a test mode?${effectiveUseCredit ? ` Za a yi amfani da Kudi Credit ɗinka (${naira(availableKobo)}) da farko.` : ''} Kuɗin gwaji ne, ba caji na gaske ba.`,
    ))
    if (!ok) return
    await runAction(
      `purchase:${p.key}:${effectiveUseCredit}`,
      (idempotencyKey) => api('/api/referral/purchase', {
        method: 'POST',
        body: JSON.stringify({ product: p.key, idempotencyKey, useCredit: effectiveUseCredit }),
      }, idempotencyKey),
      tx('Purchase complete (test mode)', 'An kammala saye (test mode)'),
    )
  }

  const createProtect = async (e: React.FormEvent) => {
    e.preventDefault()
    const counterpartyUsername = protectForm.counterpartyUsername.trim().replace(/^@/, '')
    const amount = protectForm.amount.trim()
    const description = protectForm.description.trim()
    if (!/^[a-zA-Z0-9_]{3,30}$/.test(counterpartyUsername)) {
      setActionError(tx('Enter the other person’s KudiCircle username (3–30 letters, numbers, underscores).', 'Saka username na ɗayan mutumin a KudiCircle (haruffa 3–30, lambobi, underscore).'))
      return
    }
    if (!(Number(amount) > 0)) {
      setActionError(tx('Enter an amount above ₦0.', 'Saka adadi sama da ₦0.'))
      return
    }
    if (description.length < 3) {
      setActionError(tx('Describe what this deal is for.', 'Bayyana abin da wannan yarjejeniyar take nufi.'))
      return
    }
    const ok = window.confirm(tx(
      `Start a Protect escrow deal of ₦${amount} with @${counterpartyUsername} in test mode? The fee is 2.5% (minimum ₦500, halved on your first deal).${effectiveUseCredit ? ' Available Kudi Credit will be applied.' : ''}`,
      `Fara Protect escrow na ₦${amount} tare da @${counterpartyUsername} a test mode? Kuɗin sabis 2.5% ne (aƙalla ₦500, rabi a yarjejeniyarka ta farko).${effectiveUseCredit ? ' Za a yi amfani da Kudi Credit da ke akwai.' : ''}`,
    ))
    if (!ok) return
    const done = await runAction(
      `protect:create:${counterpartyUsername}:${amount}:${description}:${effectiveUseCredit}`,
      (idempotencyKey) => api('/api/protect/deals', {
        method: 'POST',
        body: JSON.stringify({ counterpartyUsername, amount, description, idempotencyKey, useCredit: effectiveUseCredit }),
      }, idempotencyKey),
      tx('Protect deal created (test mode)', 'An ƙirƙiri Protect deal (test mode)'),
    )
    if (done) setProtectForm({ counterpartyUsername: '', amount: '', description: '' })
  }

  const dealAction = async (deal: ProtectDeal, action: 'release' | 'refund') => {
    const ok = window.confirm(action === 'release'
      ? tx('Release this escrow to the other person? Only do this when you have received what was agreed.', 'Saki wannan escrow zuwa ga ɗayan mutumin? Yi haka ne kawai idan ka karɓi abin da aka yarda.')
      : tx('Refund this escrow back to the payer?', 'Dawo da wannan escrow zuwa ga mai biya?'))
    if (!ok) return
    await runAction(
      `protect:${action}:${deal.id}`,
      (idempotencyKey) => api(`/api/protect/deals/${deal.id}/${action}`, {
        method: 'POST',
        body: JSON.stringify({ idempotencyKey }),
      }, idempotencyKey),
      action === 'release'
        ? tx('Escrow released (test mode)', 'An saki escrow (test mode)')
        : tx('Escrow refunded (test mode)', 'An dawo da escrow (test mode)'),
    )
  }

  const statBox = 'rounded-2xl bg-slate-50 px-3 py-3 dark:bg-slate-800/60'
  const sectionTitle = 'text-lg font-extrabold text-slate-900 dark:text-white'

  return (
    <section className={card} aria-label="Refer and Earn">
      <div className="flex flex-wrap items-start gap-3">
        <div className="min-w-0 flex-1">
          <h2 className="text-2xl font-extrabold text-slate-900 dark:text-white">🎁 {tx('Refer & Earn', 'Gayyata ka Samu')}</h2>
          <p className="mt-1 text-sm leading-relaxed text-slate-500">
            {tx(
              `Share your link. No bonus for signup alone — you both earn Kudi Credit when your friend does real business, starting with ${naira(bonusKobo)} each after their first completed contract${data.cap ? `, for up to ${num(data.cap)} rewarded referrals` : ''}.`,
              `Raba link ɗinka. Babu bonus don rajista kaɗai — dukanku za ku samu Kudi Credit idan abokinka ya yi aiki na gaske, farawa da ${naira(bonusKobo)} ga kowane ɓangare bayan contract na farko${data.cap ? `, har gayyata ${num(data.cap)} da aka ba da lada` : ''}.`,
            )}
          </p>
          <p className="mt-2 inline-block rounded-full bg-amber-100 px-3 py-1 text-xs font-extrabold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
            {tx('TEST MODE — test credits, not real cash, not withdrawable', 'TEST MODE — test credit ne, ba kuɗi na gaske ba, ba za a iya cirewa ba')}
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-2">
          <div role="group" aria-label={tx('Choose your language', 'Zaɓi harshenka')}
            className="inline-flex items-center gap-1 rounded-full border border-slate-300 p-0.5 dark:border-slate-700">
            <button type="button" aria-pressed={!ha} onClick={() => setLang('en')}
              className={`min-h-11 rounded-full px-3 py-1.5 text-sm font-bold ${!ha ? 'bg-amber-700 text-white' : 'text-slate-600 dark:text-slate-300'}`}>EN</button>
            <button type="button" aria-pressed={ha} onClick={() => setLang('ha')}
              className={`min-h-11 rounded-full px-3 py-1.5 text-sm font-bold ${ha ? 'bg-amber-700 text-white' : 'text-slate-600 dark:text-slate-300'}`}>Hausa</button>
          </div>
          <button type="button" className={chip} onClick={load} disabled={loading}>
            {loading ? tx('Refreshing…', 'Ana sabuntawa…') : `↻ ${tx('Refresh', 'Sabunta')}`}
          </button>
        </div>
      </div>
      {error && <p role="alert" className="mt-4 rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-600 dark:bg-red-950">{error}</p>}
      {actionError && <p role="alert" className="mt-4 rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-600 dark:bg-red-950">{actionError}</p>}

      {/* Share: link, code, QR, EN/Hausa messages */}
      <div className="mt-5 grid gap-4 md:grid-cols-[1fr_auto]">
        <div className="min-w-0">
          <label className="block text-xs font-semibold text-slate-500" htmlFor="referral-link">
            {tx('Your referral link', 'Link ɗin gayyatarka')}
          </label>
          <div className="mt-1 flex flex-wrap gap-2">
            <input id="referral-link" readOnly value={fullLink} onFocus={(e) => e.target.select()}
              className={`${input} min-w-0 flex-1 basis-56`} />
            <button type="button" className={btn} onClick={() => copy('link', fullLink, tx('Referral link copied', 'An kwafi link ɗin gayyata'))}>
              {copied === 'link' ? `✓ ${tx('Copied', 'An kwafa')}` : tx('Copy link', 'Kwafi link')}
            </button>
          </div>
          <p className="mt-2 flex flex-wrap items-center gap-2 text-sm text-slate-500">
            <span>{tx('Your code:', 'Code ɗinka:')} <b className="break-all text-slate-900 dark:text-white">{data.code}</b></span>
            <button type="button" className={chip} onClick={() => copy('code', data.code, tx('Referral code copied', 'An kwafi code ɗin gayyata'))}>
              {copied === 'code' ? `✓ ${tx('Copied', 'An kwafa')}` : tx('Copy code', 'Kwafi code')}
            </button>
            <span className="text-xs">{tx('Friends can also type this code on the signup form.', 'Abokai za su iya saka wannan code a fom ɗin rajista ma.')}</span>
          </p>

          <div className="mt-4 flex flex-wrap gap-2">
            <a href={whatsappShareUrl(shareEn.replace(`: ${fullLink}`, ':'), fullLink)} target="_blank" rel="noreferrer"
              aria-label="Invite on WhatsApp in English"
              className="inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full bg-[#25d366] px-4 py-1.5 text-sm font-bold text-[#07351a] transition hover:brightness-95 active:scale-[0.98]">
              WhatsApp (EN)
            </a>
            <a href={whatsappShareUrl(shareHa.replace(`: ${fullLink}`, ':'), fullLink)} target="_blank" rel="noreferrer"
              aria-label="Gayyata a WhatsApp da Hausa"
              className="inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full bg-[#25d366] px-4 py-1.5 text-sm font-bold text-[#07351a] transition hover:brightness-95 active:scale-[0.98]">
              WhatsApp (Hausa)
            </a>
            <a href={`https://t.me/share/url?url=${encodeURIComponent(fullLink)}&text=${encodeURIComponent(ha ? shareHa.replace(`: ${fullLink}`, '') : shareEn.replace(`: ${fullLink}`, ''))}`}
              target="_blank" rel="noreferrer" className={chip}>Telegram</a>
            <a href={`https://twitter.com/intent/tweet?text=${encodeURIComponent(ha ? shareHa : shareEn)}`}
              target="_blank" rel="noreferrer" className={chip}>X</a>
            {canShare && (
              <button type="button" className={chip} onClick={async () => {
                try {
                  await navigator.share({
                    title: tx('Join me on KudiCircle', 'Shiga KudiCircle tare da ni'),
                    text: ha ? shareHa.replace(`: ${fullLink}`, '') : shareEn.replace(`: ${fullLink}`, ''),
                    url: fullLink,
                  })
                } catch { /* user dismissed the share sheet */ }
              }}>{tx('Share…', 'Raba…')}</button>
            )}
          </div>
          <div className="mt-3 grid gap-2 sm:grid-cols-2">
            {([['en', 'English message', shareEn], ['ha', 'Saƙon Hausa', shareHa]] as const).map(([key, label, message]) => (
              <div key={key} className="rounded-2xl bg-slate-50 p-3 dark:bg-slate-800/60">
                <p className="text-xs font-extrabold uppercase tracking-wide text-slate-500">{label}</p>
                <p className="mt-1 break-words text-sm leading-relaxed text-slate-600 dark:text-slate-300">{message}</p>
                <button type="button" className={`${chip} mt-2`}
                  onClick={() => copy(`msg-${key}`, message, tx('Share message copied', 'An kwafi saƙon gayyata'))}>
                  {copied === `msg-${key}` ? `✓ ${tx('Copied', 'An kwafa')}` : tx('Copy message', 'Kwafi saƙo')}
                </button>
              </div>
            ))}
          </div>
        </div>

        <div className="mx-auto text-center md:mx-0">
          {qrUrl ? (
            <>
              <img src={qrUrl} alt={tx('QR code for your referral link', 'QR code na link ɗin gayyatarka')}
                width={192} height={192}
                className="h-48 w-48 rounded-3xl border border-slate-200 bg-white object-contain p-2 dark:border-slate-700" />
              <p className="mt-2 text-xs font-semibold text-slate-500">
                {tx('Scan to join with your code', 'Duba (scan) don shiga da code ɗinka')}
              </p>
              <a href={qrUrl} download="kudicircle-referral-qr.png" target="_blank" rel="noreferrer" className={`${chip} mt-2`}>
                ⬇ {tx('Download QR', 'Sauke QR')}
              </a>
            </>
          ) : (
            <div className="grid h-48 w-48 place-items-center rounded-3xl border border-dashed border-slate-300 px-4 text-center text-sm text-slate-500 dark:border-slate-700">
              {tx('Your QR code will appear here.', 'QR code ɗinka zai bayyana a nan.')}
            </div>
          )}
        </div>
        <div className="mx-auto w-full max-w-xs text-center md:col-start-2">
          <p className="mb-2 text-sm font-extrabold">{tx('Profile QR', 'QR na profile')}</p>
          {profileQrUrl && <img src={profileQrUrl} alt={tx('QR code for your profile', 'QR code na profile ɗinka')} width={192} height={192} className="mx-auto h-48 w-48 rounded-3xl border border-slate-200 bg-white object-contain p-2 dark:border-slate-700" />}
          <p className="mt-2 break-all text-xs font-semibold text-slate-500">{profileLink}</p>
          <div className="mt-2 flex flex-wrap justify-center gap-2">
            <button type="button" className={chip} onClick={() => copy('profile-link', profileLink, tx('Profile link copied', 'An kwafi link ɗin profile'))}>{copied === 'profile-link' ? `✓ ${tx('Copied','An kwafa')}` : tx('Copy profile link','Kwafi link ɗin profile')}</button>
            {profileQrUrl && <a href={profileQrUrl} download="kudicircle-profile-qr.svg" target="_blank" rel="noreferrer" className={chip}>⬇ {tx('Download QR','Sauke QR')}</a>}
          </div>
        </div>
      </div>

      {affiliate && (
        <div className="mt-4 rounded-2xl bg-amber-50 px-4 py-3 text-sm dark:bg-amber-950/40">
          <p className="font-bold text-slate-900 dark:text-white">🤝 {tx('Affiliate links (Telegram-ready)', 'Affiliate links (na Telegram)')}</p>
          <p className="mt-1 text-slate-600 dark:text-slate-300">
            {tx(
              'Same code, every surface — attribution is automatic. Commission share on platform revenue is tracked as pending for review (test mode, no real-money payouts yet).',
              'Code ɗaya a ko’ina — ana gane mai gayyata kai tsaye. Ana bin diddigin rabon commission a matsayin pending don bincike (test mode, babu biyan kuɗi na gaske tukuna).',
            )}
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            {([
              ['✈️ Bot link', affiliate.links.bot],
              ['📱 Mini App link', affiliate.links.miniApp],
              ['📣 Jobs channel', affiliate.links.channel],
            ] as const).map(([label, url]) => (
              <button key={label} type="button" className={`${chip} min-h-11`}
                onClick={() => copy(label, url, `${label} ${tx('copied', 'an kwafa')}`)}>
                {copied === label ? '✓ ' : ''}{label}
              </button>
            ))}
          </div>
          <p className="mt-2 text-xs text-slate-500">
            {tx('Pending commission:', 'Commission da ke Pending:')} <b>{naira(affiliate.byStatus.pending?.commissionKobo ?? 0)}</b>
            {' · '}{tx('Stars purchases:', 'Sayen Stars:')} {affiliate.terms.starsEnabled ? tx('enabled', 'a kunne') : tx('not open yet (test mode)', 'ba a buɗe ba tukuna (test mode)')}
          </p>
        </div>
      )}

      {/* Stats + credit + tier */}
      <h3 className={`${sectionTitle} mt-6`}>{tx('Your numbers', 'Lambobinka')}</h3>
      <div className="mt-3 grid grid-cols-2 gap-3 text-center sm:grid-cols-4">
        <div className={statBox}>
          <p className="text-xl font-extrabold text-slate-900 dark:text-white">{num(invited)}</p>
          <p className="text-xs font-semibold text-slate-500">{tx('Invited / joined', 'An gayyata / sun shiga')}</p>
        </div>
        <div className={statBox}>
          <p className="text-xl font-extrabold text-slate-900 dark:text-white">{num(pendingCount)}</p>
          <p className="text-xs font-semibold text-slate-500">{tx('Pending', 'Pending')}</p>
        </div>
        <div className={statBox}>
          <p className="text-xl font-extrabold text-slate-900 dark:text-white">{num(rewardedCount)}</p>
          <p className="text-xs font-semibold text-slate-500">{tx('Rewarded', 'An ba da lada')}</p>
        </div>
        <div className={statBox}>
          <p className="break-words text-xl font-extrabold text-slate-900 dark:text-white">{naira(data.earnedKobo ?? 0)}</p>
          <p className="text-xs font-semibold text-slate-500">{tx('Earned (credit)', 'An samu (credit)')}</p>
        </div>
        <div className={statBox}>
          <p className="break-words text-xl font-extrabold text-green-700 dark:text-green-400">{naira(availableKobo)}</p>
          <p className="text-xs font-semibold text-slate-500">{tx('Credit available', 'Credit da ke akwai')}</p>
        </div>
        <div className={statBox}>
          <p className="break-words text-xl font-extrabold text-amber-700 dark:text-amber-400">{naira(credit.pendingKobo ?? 0)}</p>
          <p className="text-xs font-semibold text-slate-500">{tx('Credit pending', 'Credit Pending')}</p>
        </div>
        <div className={statBox}>
          <p className="break-words text-xl font-extrabold text-slate-500">{naira(credit.expiredKobo ?? 0)}</p>
          <p className="text-xs font-semibold text-slate-500">{tx('Credit expired', 'Credit da ya ƙare')}</p>
        </div>
        <div className={statBox}>
          <p className="text-xl font-extrabold text-slate-900 dark:text-white">{num(counts.capped ?? 0)}</p>
          <p className="text-xs font-semibold text-slate-500">{tx('Past reward cap', 'Sun wuce iyaka')}</p>
        </div>
      </div>

      <div className="mt-4 rounded-2xl bg-slate-50 p-4 dark:bg-slate-800/60">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <p className="font-extrabold text-slate-900 dark:text-white">
            {tier?.name ? labelize(tier.name) : tx('Connector path', 'Hanyar Connector')}
          </p>
          <p className="text-sm text-slate-500">
            {num(tierRewarded)} {tx('rewarded referrals', 'gayyata da aka ba da lada')}
            {tier?.bonusBps ? ` · +${(tier.bonusBps / 100).toLocaleString()}% ${tx('tier bonus on credits', 'ƙarin mataki a credit')}` : ''}
          </p>
        </div>
        <div className="mt-3 h-3 overflow-hidden rounded-full bg-slate-200 dark:bg-slate-700"
          role="progressbar" aria-valuenow={tierProgress} aria-valuemin={0} aria-valuemax={100}
          aria-label={tx('Tier progress', 'Ci gaban mataki')}>
          <div className="h-full rounded-full bg-amber-500 transition-all" style={{ width: `${tierProgress}%` }} />
        </div>
        <p className="mt-2 text-sm text-slate-500">
          {tierNextAt && tierRewarded < tierNextAt
            ? tx(
                `${num(tierNextAt - tierRewarded)} more rewarded referral${tierNextAt - tierRewarded === 1 ? '' : 's'} to reach ${tier?.nextName ? labelize(tier.nextName) : 'the next tier'} (${num(tierNextAt)}).`,
                `Sauran gayyata ${num(tierNextAt - tierRewarded)} da aka ba da lada don kaiwa ${tier?.nextName ? labelize(tier.nextName) : 'mataki na gaba'} (${num(tierNextAt)}).`,
              )
            : tx('Top tier reached — thank you for growing KudiCircle! 👑', 'Ka kai mataki na sama — godiya don girma KudiCircle! 👑')}
        </p>
      </div>

      {/* Credit lots */}
      <h3 className={`${sectionTitle} mt-6`}>{tx('Your Kudi Credit', 'Kudi Credit ɗinka')}</h3>
      <p className="mt-1 text-sm text-slate-500">
        {tx(
          'Credit is spendable inside KudiCircle only, expires 90 days after release, and cannot be withdrawn or transferred.',
          'Credit ana kashe shi a cikin KudiCircle kaɗai, yana ƙarewa kwana 90 bayan an saki shi, ba za a iya cire shi ko tura shi ba.',
        )}
      </p>
      {(credit.lots ?? []).length === 0 ? (
        <p className="mt-3 text-sm text-slate-500">
          {tx('No credit lots yet — your first released bonus will appear here with its expiry date.', 'Babu credit tukuna — bonus ɗinka na farko da aka saki zai bayyana a nan tare da ranar ƙarewarsa.')}
        </p>
      ) : (
        <ul className="mt-3 space-y-2 text-sm">
          {(credit.lots ?? []).map((lot, i) => {
            const amount = lot.remainingKobo ?? lot.availableKobo ?? lot.amountKobo ?? lot.originalKobo ?? 0
            const expiryDays = daysUntil(lot.expiresAt)
            return (
              <li key={lot.id ?? i} className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
                <span className="min-w-0 flex-1">
                  <b className="text-slate-900 dark:text-white">{naira(amount)}</b>
                  {lot.originalKobo && lot.originalKobo !== amount && (
                    <span className="text-slate-500"> / {naira(lot.originalKobo)}</span>
                  )}
                  <span className="block break-words text-xs text-slate-500">
                    {labelize(lot.source ?? lot.trigger ?? lot.reason ?? tx('Referral credit', 'Credit na gayyata'))}
                    {lot.createdAt && ` · ${fmtDate(lot.createdAt)}`}
                    {lot.reference && ` · ${lot.reference}`}
                  </span>
                  {(lot.releaseAt ?? lot.availableAt) && (
                    <span className="block text-xs text-slate-500">
                      {tx('Releases', 'Zai saku')}: {fmtDate(lot.releaseAt ?? lot.availableAt)}
                    </span>
                  )}
                  {lot.expiresAt && (
                    <span className={`block text-xs font-semibold ${expiryDays !== null && expiryDays <= 7 && expiryDays >= 0 ? 'text-red-600' : 'text-slate-500'}`}>
                      {tx('Expires', 'Zai ƙare')}: {fmtDate(lot.expiresAt)}
                      {expiryDays !== null && expiryDays >= 0 && ` (${expiryDays} ${tx(expiryDays === 1 ? 'day left' : 'days left', 'kwana ya rage')})`}
                    </span>
                  )}
                </span>
                <span className={`rounded-full px-2.5 py-1 text-xs font-bold ${statusPill(lot.status)}`}>
                  {labelize(lot.status ?? 'available')}
                </span>
              </li>
            )
          })}
        </ul>
      )}

      {/* Spend credit: products */}
      <h3 className={`${sectionTitle} mt-6`}>{tx('Spend credit & upgrade', 'Kashe credit, ka haɓaka')}</h3>
      <p className="mt-1 text-sm text-slate-500">
        {verificationLabel} · {subscriptionLabel}
        {subscriptionExpiry && ` · ${tx('until', 'har zuwa')} ${fmtDate(subscriptionExpiry)}`}
        {' · '}{tx('Test mode: purchases use test wallet money and Kudi Credit — no real charge.', 'Test mode: saye yana amfani da kuɗin gwaji da Kudi Credit — babu caji na gaske.')}
      </p>
      <label className="mt-3 flex min-h-11 cursor-pointer items-center gap-2.5 rounded-2xl bg-amber-50 px-4 py-2.5 text-sm font-semibold text-amber-900 dark:bg-amber-950/40 dark:text-amber-100">
        <input type="checkbox" checked={effectiveUseCredit} disabled={availableKobo <= 0}
          onChange={(e) => setUseCredit(e.target.checked)} className="h-5 w-5 shrink-0 accent-amber-600" />
        <span>
          {availableKobo > 0
            ? tx(`Use my available Kudi Credit (${naira(availableKobo)}) on purchases and Protect deals`, `Yi amfani da Kudi Credit ɗina (${naira(availableKobo)}) a saye da Protect deals`)
            : tx('No available Kudi Credit to apply yet', 'Babu Kudi Credit da ke akwai tukuna')}
        </span>
      </label>
      <div className="mt-3 grid gap-3 sm:grid-cols-2">
        {products.map((p) => {
          const price = p.priceKobo ?? p.amountKobo ?? 0
          const payable = p.payableKobo ?? p.discountedPriceKobo ?? p.firstPriceKobo
          const action = `purchase:${p.key}:${effectiveUseCredit}`
          return (
            <div key={p.key} className="flex flex-col rounded-2xl border border-slate-200 p-4 dark:border-slate-700">
              <p className="font-extrabold text-slate-900 dark:text-white">{p.name ?? p.title ?? labelize(p.key)}</p>
              {p.description && <p className="mt-1 flex-1 text-sm leading-relaxed text-slate-500">{p.description}</p>}
              <p className="mt-3 text-sm">
                {payable !== undefined && payable < price ? (
                  <>
                    <b className="text-lg text-slate-900 dark:text-white">{naira(payable)}</b>{' '}
                    <s className="text-slate-400">{naira(price)}</s>
                    {p.period && <span className="text-slate-500"> /{p.period} {tx('first period', 'lokaci na farko')}</span>}
                  </>
                ) : (
                  <b className="text-lg text-slate-900 dark:text-white">{naira(price)}{p.period ? ` /${p.period}` : ''}</b>
                )}
                {p.discountKobo ? <span className="block text-xs font-semibold text-green-700 dark:text-green-400">−{naira(p.discountKobo)} {tx('referral discount', 'rangwamen gayyata')}</span> : null}
                {p.expiresAt && <span className="block text-xs text-slate-500">{tx('Active until', 'Mai aiki har zuwa')} {fmtDate(p.expiresAt)}</span>}
              </p>
              <button type="button" className={`${p.owned ? chip : btn} mt-3 w-full`}
                disabled={p.owned || busy !== ''} onClick={() => buyProduct(p)}>
                {p.owned
                  ? `✓ ${tx('Already active', 'Ya riga yana aiki')}`
                  : busy === action
                    ? tx('Working…', 'Ana aiki…')
                    : `${tx('Buy', 'Saye')} ${p.name ?? labelize(p.key)} (${tx('test mode', 'test mode')})`}
              </button>
            </div>
          )
        })}
      </div>

      {/* Protect escrow */}
      <h3 className={`${sectionTitle} mt-6`}>🛡️ KudiCircle Protect</h3>
      <p className="mt-1 text-sm leading-relaxed text-slate-500">
        {tx(
          'Doing a deal outside a contract? Hold the money in Protect escrow (fee 2.5%, minimum ₦500, halved on your first deal) and release it only when you receive what was agreed. Test mode.',
          'Kana yin yarjejeniya a wajen contract? Riƙe kuɗin a Protect escrow (kuɗin sabis 2.5%, aƙalla ₦500, rabi a yarjejeniyarka ta farko), ka saki shi ne kawai idan ka karɓi abin da aka yarda. Test mode.',
        )}
      </p>
      <form onSubmit={createProtect} className="mt-3 grid gap-3 rounded-2xl bg-slate-50 p-4 dark:bg-slate-800/60 sm:grid-cols-2">
        <div>
          <label className="block text-sm font-semibold" htmlFor="protect-username">
            {tx('Other person’s username', 'Username na ɗayan mutumin')}
          </label>
          <input id="protect-username" autoComplete="off" autoCapitalize="none" spellCheck={false}
            value={protectForm.counterpartyUsername}
            onChange={(e) => setProtectForm({ ...protectForm, counterpartyUsername: e.target.value })}
            placeholder="@username" className={`${input} mt-1`} />
        </div>
        <div>
          <label className="block text-sm font-semibold" htmlFor="protect-amount">
            {tx('Amount (₦, test mode)', 'Adadi (₦, test mode)')}
          </label>
          <input id="protect-amount" inputMode="decimal" value={protectForm.amount}
            onChange={(e) => setProtectForm({ ...protectForm, amount: e.target.value.replace(/[^0-9.]/g, '') })}
            placeholder="e.g. 50000" className={`${input} mt-1`} />
        </div>
        <div className="sm:col-span-2">
          <label className="block text-sm font-semibold" htmlFor="protect-description">
            {tx('What is this deal for?', 'Menene wannan yarjejeniyar?')}
          </label>
          <textarea id="protect-description" rows={2} maxLength={500} value={protectForm.description}
            onChange={(e) => setProtectForm({ ...protectForm, description: e.target.value })}
            placeholder={tx('e.g. Logo design, delivery by Friday', 'misali: Zane na logo, miƙawa ranar Juma’a')}
            className={`${input} mt-1`} />
        </div>
        <div className="sm:col-span-2">
          <button type="submit" className={`${btn} w-full sm:w-auto`} disabled={busy !== ''}>
            {busy.startsWith('protect:create')
              ? tx('Creating…', 'Ana ƙirƙira…')
              : `🛡️ ${tx('Create Protect deal', 'Ƙirƙiri Protect deal')}${effectiveUseCredit ? ` (${tx('with credit', 'da credit')})` : ''}`}
          </button>
        </div>
      </form>

      {(data.protectDeals ?? []).length === 0 ? (
        <p className="mt-3 text-sm text-slate-500">
          {tx('No Protect deals yet — create your first one above.', 'Babu Protect deal tukuna — ƙirƙiri na farko a sama.')}
        </p>
      ) : (
        <ul className="mt-3 space-y-2 text-sm">
          {(data.protectDeals ?? []).map((deal) => {
            const status = (deal.status ?? '').toLowerCase()
            const open = ['held', 'funded', 'active', 'pending', 'escrow', 'open'].includes(status)
            const isCounterparty = deal.isCounterparty || deal.role === 'counterparty' || deal.role === 'seller'
            const showRelease = open && (deal.canRelease ?? !isCounterparty)
            const showRefund = open && (deal.canRefund ?? !isCounterparty)
            const counterparty = deal.counterpartyUsername ?? deal.counterparty ?? deal.creatorUsername
            return (
              <li key={deal.id} className="rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <span className="min-w-0 flex-1">
                    <b className="text-slate-900 dark:text-white">{naira(deal.amountKobo ?? 0)}</b>
                    {counterparty && (
                      <span className="text-slate-500"> · @{counterparty.replace(/^@/, '')}</span>
                    )}
                    {deal.description && <span className="block break-words text-slate-600 dark:text-slate-300">{deal.description}</span>}
                    <span className="block text-xs text-slate-500">
                      {deal.feeKobo !== undefined && `${tx('Fee', 'Kuɗin sabis')} ${naira(deal.feeKobo)}`}
                      {deal.totalKobo !== undefined && ` · ${tx('Total held', 'Jimla')} ${naira(deal.totalKobo)}`}
                      {deal.creditAppliedKobo ? ` · ${tx('Credit applied', 'Credit da aka yi amfani')} ${naira(deal.creditAppliedKobo)}` : ''}
                      {deal.createdAt && ` · ${fmtDate(deal.createdAt)}`}
                      {deal.reference && ` · ${deal.reference}`}
                    </span>
                  </span>
                  <span className={`rounded-full px-2.5 py-1 text-xs font-bold ${statusPill(deal.status)}`}>
                    {labelize(deal.status ?? 'held')}
                  </span>
                </div>
                {(showRelease || showRefund) && (
                  <div className="mt-3 flex flex-wrap gap-2">
                    {showRelease && (
                      <button type="button" className={btn} disabled={busy !== ''}
                        onClick={() => dealAction(deal, 'release')}>
                        {busy === `protect:release:${deal.id}` ? tx('Working…', 'Ana aiki…') : `✓ ${tx('Release escrow', 'Saki escrow')}`}
                      </button>
                    )}
                    {showRefund && (
                      <button type="button" className={chip} disabled={busy !== ''}
                        onClick={() => dealAction(deal, 'refund')}>
                        {busy === `protect:refund:${deal.id}` ? tx('Working…', 'Ana aiki…') : `↩ ${tx('Refund', 'Dawo da kuɗi')}`}
                      </button>
                    )}
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}

      {/* Rewards history */}
      <h3 className={`${sectionTitle} mt-6`}>{tx('Rewards', 'Lada')}</h3>
      {(data.rewards ?? []).length === 0 ? (
        <p className="mt-2 text-sm text-slate-500">
          {tx('No rewards yet. When a friend you invited does real business, the reward and its release date show here.', 'Babu lada tukuna. Idan abokin da ka gayyata ya yi aiki na gaske, lada da ranar sakin za su bayyana a nan.')}
        </p>
      ) : (
        <ul className="mt-3 space-y-2 text-sm">
          {(data.rewards ?? []).map((reward, i) => {
            const amount = reward.amountKobo ?? reward.creditKobo ?? reward.bonusKobo ?? 0
            const who = reward.refereeUsername ?? reward.username
            return (
              <li key={reward.id ?? i} className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
                <span className="min-w-0 flex-1">
                  <b className="text-slate-900 dark:text-white">+{naira(amount)}</b>{' '}
                  <span className="text-slate-600 dark:text-slate-300">
                    {labelize(reward.trigger ?? reward.type ?? reward.source ?? tx('Referral reward', 'Ladar gayyata'))}
                  </span>
                  <span className="block break-words text-xs text-slate-500">
                    {(reward.refereeName ?? reward.name) && `${reward.refereeName ?? reward.name} `}
                    {who && `@${who.replace(/^@/, '')} · `}
                    {reward.createdAt && fmtDate(reward.createdAt)}
                    {reward.reference && ` · ${reward.reference}`}
                  </span>
                  {(reward.releaseAt ?? reward.availableAt) && (
                    <span className="block text-xs text-slate-500">
                      {tx('Releases', 'Zai saku')}: {fmtDate(reward.releaseAt ?? reward.availableAt)}
                    </span>
                  )}
                  {reward.expiresAt && (
                    <span className="block text-xs text-slate-500">{tx('Expires', 'Zai ƙare')}: {fmtDate(reward.expiresAt)}</span>
                  )}
                </span>
                <span className={`rounded-full px-2.5 py-1 text-xs font-bold ${statusPill(reward.status)}`}>
                  {labelize(reward.status ?? 'pending')}
                </span>
              </li>
            )
          })}
        </ul>
      )}

      {/* Your referrals */}
      <h3 className={`${sectionTitle} mt-6`}>{tx('Your referrals', 'Gayyata ɗinka')}</h3>
      {(data.referrals ?? []).length === 0
        ? <p className="mt-2 text-sm text-slate-500">{tx('Nobody has joined with your link yet — tap “WhatsApp” above and send it to a friend or group to get started.', 'Babu wanda ya shiga ta link ɗinka tukuna — danna “WhatsApp” a sama ka tura wa aboki ko ƙungiya don farawa.')}</p>
        : (
          <ul className="mt-3 space-y-2 text-sm">
            {(data.referrals ?? []).map((r, i) => (
              <li key={`${r.username ?? i}-${i}`} className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <span className="min-w-0 flex-1">
                  <span className="font-semibold text-slate-900 dark:text-white">
                    <ProfileLink userId={r.id ?? r.userId} username={r.username} name={r.name}>{r.name ?? r.username}</ProfileLink>
                  </span>{' '}
                  <span className="text-xs text-slate-500">
                    {r.username && `@${r.username}`}
                    {r.createdAt && ` · ${tx('joined', 'ya shiga')} ${fmtDate(r.createdAt)}`}
                  </span>
                  {r.rewardedAt && <span className="block text-xs text-slate-500">{tx('Rewarded', 'An ba da lada')} {fmtDate(r.rewardedAt)}</span>}
                </span>
                <span className={`rounded-full px-2.5 py-1 text-xs font-bold ${statusPill(r.status)}`}>
                  {labelize(r.status ?? 'pending')}
                </span>
              </li>
            ))}
          </ul>
        )}

      {/* Leaderboard */}
      <h3 className={`${sectionTitle} mt-6`}>🏆 {tx('Leaderboard', 'Jerin jagora')}</h3>
      <p className="mt-1 text-sm text-slate-500">
        {tx('Ranked by rewarded referrals — friends who did real business, not raw signups.', 'Ana jera su da gayyata da aka ba da lada — abokan da suka yi aiki na gaske, ba rajista kawai ba.')}
      </p>
      {(data.leaderboard ?? []).length === 0 ? (
        <p className="mt-3 text-sm text-slate-500">
          {tx('The leaderboard is empty for now — be the first name on it.', 'Jerin jagora babu kowa a yanzu — zama na farko a ciki.')}
        </p>
      ) : (
        <ol className="mt-3 space-y-2 text-sm">
          {(data.leaderboard ?? []).map((entry, i) => (
            <li key={entry.userId ?? entry.id ?? entry.username ?? i}
              className={`flex flex-wrap items-center gap-x-3 gap-y-1 rounded-2xl px-4 py-3 ${entry.isMe ? 'bg-amber-50 ring-1 ring-amber-300 dark:bg-amber-950/40 dark:ring-amber-800' : 'bg-slate-50 dark:bg-slate-800/60'}`}>
              <span aria-hidden="true" className="w-8 shrink-0 text-center font-extrabold text-slate-500">
                {['🥇', '🥈', '🥉'][i] ?? `#${entry.rank ?? i + 1}`}
              </span>
              {entry.avatarUrl && <img src={entry.avatarUrl} alt="" className="h-9 w-9 shrink-0 rounded-full object-cover" />}
              <span className="min-w-0 flex-1">
                <span className="font-semibold text-slate-900 dark:text-white">
                  <ProfileLink userId={entry.userId ?? entry.id} username={entry.username} name={entry.name}>
                    {entry.name ?? entry.username}
                  </ProfileLink>
                  {entry.isMe && <span className="ml-2 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 dark:bg-amber-950 dark:text-amber-300">{tx('You', 'Kai')}</span>}
                </span>
                {entry.username && <span className="block text-xs text-slate-500">@{entry.username}</span>}
              </span>
              <span className="shrink-0 text-right">
                <b className="text-slate-900 dark:text-white">{num(entry.rewarded ?? entry.rewardedReferrals ?? entry.referrals ?? 0)}</b>
                <span className="block text-xs text-slate-500">{tx('rewarded', 'an ba da lada')}</span>
                {entry.earnedKobo !== undefined && (
                  <span className="block text-xs font-semibold text-green-700 dark:text-green-400">{naira(entry.earnedKobo)}</span>
                )}
              </span>
            </li>
          ))}
        </ol>
      )}

      {/* Full instructions */}
      <h3 className={`${sectionTitle} mt-6`}>📖 {tx('How Refer & Earn works', 'Yadda Gayyata ka Samu ke aiki')}</h3>
      <p className="mt-1 text-sm text-slate-500">
        {tx('Full instructions — triggers, timelines, rules and FAQ.', 'Cikakken umurni — abubuwan da ke sakin bonus, lokuta, dokoki da tambayoyi.')}
      </p>
      <ReferralInstructions ha={ha} />
    </section>
  )
}
