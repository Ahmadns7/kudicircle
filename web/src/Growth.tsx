import { useCallback, useEffect, useState } from 'react'
import { EmptyState, NavCard, ProfileLink, ViewSkeleton, api, btn, card, chip, input, navigateTo, toast, type NavTarget } from './ui'
import { whatsappShareUrl } from './Share'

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

export function AdminDashboard() {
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
        <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">Admin dashboard</h1>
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

// --- Referrals ---

type Referrals = {
  code: string; link: string; bonusKobo: number; cap: number
  counts: { pending: number; rewarded: number; capped: number; total: number }
  earnedKobo: number
  referrals: { name: string; username: string; status: string; createdAt: string; rewardedAt?: string }[]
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

export function ReferralCard() {
  const [data, setData] = useState<Referrals | null>(null)
  const [affiliate, setAffiliate] = useState<Affiliate | null>(null)
  useEffect(() => {
    api<Affiliate>('/api/affiliate').then(setAffiliate).catch(() => {})
  }, [])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [copied, setCopied] = useState(false)
  const load = useCallback(async () => {
    setLoading(true); setError('')
    try { setData(await api<Referrals>('/api/me/referrals')) }
    catch (e) { setError(errText(e)) }
    finally { setLoading(false) }
  }, [])
  useEffect(() => { load() }, [load])

  if (loading && !data) return <ViewSkeleton label="Loading your referral link…" />
  if (error && !data) {
    return <CardMessage title="Could not load referrals." hint={error}
      action={<button className={btn} onClick={load}>Try again</button>} />
  }
  if (!data) return <CardMessage title="Referrals are not available yet." />

  const fullLink = /^https?:\/\//.test(data.link)
    ? data.link
    : window.location.origin + (data.link.startsWith('/') ? data.link : `/${data.link}`)
  const canShare = typeof navigator.share === 'function'
  return (
    <section className={card} aria-label="Invite friends and earn">
      <h2 className="font-extrabold text-slate-900 dark:text-white">🎁 Invite friends, earn {naira(data.bonusKobo)} each</h2>
      <p className="mt-1 text-sm text-slate-500">
        Share your link. When someone joins with it and completes their first contract, you both
        receive {naira(data.bonusKobo)} in your wallet (test mode)
        {data.cap > 0 ? ` — for up to ${num(data.cap)} rewarded referrals` : ''}.
      </p>

      <label className="mt-4 block text-xs font-semibold text-slate-500" htmlFor="referral-link">Your referral link</label>
      <div className="mt-1 flex flex-wrap gap-2">
        <input id="referral-link" readOnly value={fullLink} onFocus={(e) => e.target.select()}
          className={`${input} min-w-0 flex-1 basis-56`} />
        <button className={btn} onClick={async () => {
          if (await copyText(fullLink)) {
            setCopied(true)
            toast('Referral link copied', 'success')
            window.setTimeout(() => setCopied(false), 2500)
          } else {
            toast('Copy failed — select the link and copy it manually', 'error')
          }
        }}>{copied ? '✓ Copied' : 'Copy link'}</button>
        <a
          href={whatsappShareUrl(
            `🎁 Join me on KudiCircle! Sign up with my link and we both earn ${naira(data.bonusKobo)} after your first completed contract.`,
            fullLink)}
          target="_blank"
          rel="noreferrer"
          aria-label="Invite friends on WhatsApp"
          className="inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full bg-[#25d366] px-4 py-1.5 text-sm font-bold text-[#07351a] transition hover:brightness-95 active:scale-[0.98]"
        >
          Invite on WhatsApp
        </a>
        {canShare && (
          <button className={chip} onClick={async () => {
            try {
              await navigator.share({
                title: 'Join me on KudiCircle',
                text: `Join KudiCircle with my link and we both earn ${naira(data.bonusKobo)} after your first completed contract.`,
                url: fullLink,
              })
            } catch { /* user dismissed the share sheet */ }
          }}>Share…</button>
        )}
      </div>
      <p className="mt-2 text-xs text-slate-500">
        Your code: <b className="text-slate-900 dark:text-white">{data.code}</b>
      </p>

      {affiliate && (
        <div className="mt-4 rounded-2xl bg-amber-50 px-4 py-3 text-sm dark:bg-amber-950/40">
          <p className="font-bold text-slate-900 dark:text-white">🤝 Affiliate links (Telegram-ready)</p>
          <p className="mt-1 text-slate-600 dark:text-slate-300">
            Same code, every surface — attribution is automatic. Commission share on platform
            revenue is tracked as pending for review (test mode, no real-money payouts yet).
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            {([
              ['✈️ Bot link', affiliate.links.bot],
              ['📱 Mini App link', affiliate.links.miniApp],
              ['📣 Jobs channel', affiliate.links.channel],
            ] as const).map(([label, url]) => (
              <button key={label} type="button" className={`${chip} min-h-11`}
                onClick={async () => {
                  if (await copyText(url)) toast(`${label} copied`, 'success')
                  else toast('Copy failed — long-press to copy manually', 'error')
                }}>{label}</button>
            ))}
          </div>
          <p className="mt-2 text-xs text-slate-500">
            Pending commission: <b>{naira(affiliate.byStatus.pending?.commissionKobo ?? 0)}</b>
            {' · '}Stars purchases: {affiliate.terms.starsEnabled ? 'enabled' : 'not open yet (test mode)'}
          </p>
        </div>
      )}

      <div className="mt-4 grid grid-cols-3 gap-3 text-center">
        <div className="rounded-2xl bg-slate-50 px-3 py-3 dark:bg-slate-800/60">
          <p className="text-xl font-extrabold text-slate-900 dark:text-white">{num(data.counts.pending)}</p>
          <p className="text-xs font-semibold text-slate-500">Pending</p>
        </div>
        <div className="rounded-2xl bg-slate-50 px-3 py-3 dark:bg-slate-800/60">
          <p className="text-xl font-extrabold text-slate-900 dark:text-white">{num(data.counts.rewarded)}</p>
          <p className="text-xs font-semibold text-slate-500">Rewarded</p>
        </div>
        <div className="rounded-2xl bg-slate-50 px-3 py-3 dark:bg-slate-800/60">
          <p className="break-words text-xl font-extrabold text-slate-900 dark:text-white">{naira(data.earnedKobo)}</p>
          <p className="text-xs font-semibold text-slate-500">Earned</p>
        </div>
      </div>
      {(data.counts.capped > 0 || data.counts.total > 0) && (
        <p className="mt-2 text-xs text-slate-500">
          {num(data.counts.total)} total referral{data.counts.total === 1 ? '' : 's'}
          {data.counts.capped > 0 && ` · ${num(data.counts.capped)} past the reward cap`}
        </p>
      )}

      <h3 className="mt-5 font-bold text-slate-900 dark:text-white">Your referrals</h3>
      {data.referrals.length === 0
        ? <p className="mt-1 text-sm text-slate-500">Nobody has joined with your link yet — tap “Invite on WhatsApp” above and send it to a friend or group to get started.</p>
        : (
          <ul className="mt-2 space-y-2 text-sm">
            {data.referrals.map((r, i) => (
              <li key={`${r.username}-${i}`} className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <span className="min-w-0 flex-1">
                  <span className="font-semibold text-slate-900 dark:text-white">{r.name}</span>{' '}
                  <span className="text-xs text-slate-500">@{r.username} · joined {r.createdAt} UTC</span>
                  {r.rewardedAt && <span className="block text-xs text-slate-500">Rewarded {r.rewardedAt} UTC</span>}
                </span>
                <span className={`rounded-full px-2.5 py-1 text-xs font-bold capitalize ${
                  r.status === 'rewarded'
                    ? 'bg-green-100 text-green-700 dark:bg-green-950 dark:text-green-300'
                    : r.status === 'capped'
                      ? 'bg-slate-100 text-slate-500 dark:bg-slate-800'
                      : 'bg-amber-100 text-amber-700 dark:bg-amber-950 dark:text-amber-300'}`}>
                  {labelize(r.status)}
                </span>
              </li>
            ))}
          </ul>
        )}
    </section>
  )
}
