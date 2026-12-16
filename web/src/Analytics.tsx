import { Fragment, useCallback, useEffect, useState } from 'react'
import { EmptyState, ViewSkeleton, api, card, chip } from './ui'

// Master panel → 📈 Analytics. Aggregate-only, mobile-first charts
// (pure CSS bars + heatmap, no chart library). Data: GET
// /api/master/analytics?days=7|30|90 (admin+). Times are WAT.

type LabelCount = { label: string; count: number }
type DayPoint = { date: string; signups: number; active: number; pageViews: number }
type Analytics = {
  days: number
  timezone: string
  users: {
    total: number; onlineNow: number; dau: number; wau: number; mau: number
    signups7d: number; signups30d: number; freelancers: number; verified: number
  }
  series: DayPoint[]
  heatmap: number[][]
  hourTotals: number[]
  peakHour: number
  geography: {
    countries: LabelCount[]; regions: LabelCount[]; cities: LabelCount[]
    timezones: LabelCount[]; profileLocations: LabelCount[]; geoSource: string
  }
  retention: { day: number; eligible: number; returned: number; pct: number }[]
  cohorts: { week: string; size: number; retainedNextWeek: number; pct: number }[]
  topPages: LabelCount[]
  topFeatures: LabelCount[]
  work: Record<string, number>
  telegram: Record<string, number>
  recent: { kind: string; name: string; username: string; createdAt: string }[]
  privacyNote: string
}

const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { maximumFractionDigits: 0 })
const hourLabel = (h: number) =>
  h === 0 ? '12am' : h === 12 ? '12pm' : h < 12 ? `${h}am` : `${h - 12}pm`

function Section({ title, hint, children }: {
  title: string; hint?: string; children: React.ReactNode
}) {
  return (
    <section className={card} aria-label={title}>
      <h2 className="text-base font-extrabold text-slate-900 dark:text-white">{title}</h2>
      {hint && <p className="mt-0.5 text-xs text-slate-500">{hint}</p>}
      <div className="mt-3 min-w-0">{children}</div>
    </section>
  )
}

function Kpi({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <div className="min-w-0 rounded-2xl bg-slate-50 px-3 py-3 dark:bg-slate-800/60">
      <p className="truncate text-[11px] font-bold uppercase tracking-wide text-slate-500">{label}</p>
      <p className="mt-0.5 truncate text-xl font-extrabold text-slate-900 dark:text-white">{value}</p>
      {hint && <p className="truncate text-[11px] text-slate-500">{hint}</p>}
    </div>
  )
}

function BarList({ items, empty }: { items: LabelCount[]; empty: string }) {
  if (!items.length) return <p className="text-sm text-slate-500">{empty}</p>
  const max = Math.max(1, ...items.map((i) => i.count))
  return (
    <ul className="space-y-2">
      {items.map((i) => (
        <li key={i.label} className="min-w-0">
          <div className="flex items-baseline justify-between gap-2 text-sm">
            <span className="min-w-0 truncate font-semibold text-slate-700 dark:text-slate-200">{i.label}</span>
            <span className="shrink-0 font-extrabold text-slate-900 dark:text-white">{i.count.toLocaleString()}</span>
          </div>
          <div className="mt-1 h-2 overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800"
            role="img" aria-label={`${i.label}: ${i.count}`}>
            <div className="h-full rounded-full bg-gradient-to-r from-amber-500 to-orange-500"
              style={{ width: `${Math.max(3, (i.count / max) * 100)}%` }} />
          </div>
        </li>
      ))}
    </ul>
  )
}

const DOW = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']

export function AnalyticsTab() {
  const [days, setDays] = useState(30)
  const [data, setData] = useState<Analytics | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [metric, setMetric] = useState<'active' | 'signups' | 'pageViews'>('active')

  const load = useCallback(async (d: number) => {
    setLoading(true); setError('')
    try {
      setData(await api<Analytics>(`/api/master/analytics?days=${d}`))
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not load analytics')
    } finally { setLoading(false) }
  }, [])

  useEffect(() => { void load(days) }, [days, load])

  if (loading && !data) return <ViewSkeleton label="Loading analytics…" />
  if (error && !data) {
    return (
      <div className={card} role="alert">
        <p className="font-extrabold text-slate-900 dark:text-white">Could not load analytics.</p>
        <p className="mt-1 text-sm text-slate-500">{error}</p>
        <button type="button" className={`${chip} mt-3`} onClick={() => void load(days)}>Try again</button>
      </div>
    )
  }
  if (!data) return <EmptyState title="No analytics yet." />

  const u = data.users
  const maxSeries = Math.max(1, ...data.series.map((p) => p[metric]))
  const maxHeat = Math.max(1, ...data.heatmap.flat())
  const stickiness = u.mau > 0 ? Math.round((u.dau / u.mau) * 100) : 0

  return (
    <div className="min-w-0 space-y-4">
      <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Date range">
        {[7, 30, 90].map((d) => (
          <button key={d} type="button" aria-pressed={days === d}
            onClick={() => setDays(d)}
            className={`min-h-11 touch-manipulation rounded-full px-4 py-2 text-sm font-bold transition active:scale-[0.98] ${
              days === d
                ? 'bg-amber-700 text-white'
                : 'border border-slate-200/80 bg-white text-slate-600 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300'}`}>
            {d} days
          </button>
        ))}
        <span className="text-xs text-slate-500">Times in {data.timezone} · test-mode money</span>
        {loading && <span className="text-xs font-semibold text-amber-700 dark:text-amber-400">Refreshing…</span>}
      </div>

      <Section title="👥 Users" hint="Real accounts only — test/demo excluded">
        <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
          <Kpi label="Total users" value={u.total.toLocaleString()} hint={`${u.verified} email-verified`} />
          <Kpi label="Online now" value={u.onlineNow.toLocaleString()} hint="last 5 minutes" />
          <Kpi label="DAU" value={u.dau.toLocaleString()} hint="active 24h" />
          <Kpi label="WAU" value={u.wau.toLocaleString()} hint="active 7 days" />
          <Kpi label="MAU" value={u.mau.toLocaleString()} hint="active 30 days" />
          <Kpi label="Stickiness" value={`${stickiness}%`} hint="DAU ÷ MAU" />
          <Kpi label="Signups" value={`${u.signups7d} / ${u.signups30d}`} hint="7d / 30d" />
          <Kpi label="Freelancers" value={u.freelancers.toLocaleString()} />
        </div>
      </Section>

      <Section title="📈 Growth & activity" hint={`Last ${data.days} days (WAT dates)`}>
        <div className="mb-3 flex flex-wrap gap-1.5" role="group" aria-label="Chart metric">
          {([['active', 'Active users'], ['signups', 'Signups'], ['pageViews', 'Page views']] as const).map(([key, label]) => (
            <button key={key} type="button" aria-pressed={metric === key}
              onClick={() => setMetric(key)}
              className={`min-h-9 touch-manipulation rounded-full px-3 py-1 text-xs font-bold transition active:scale-[0.98] ${
                metric === key
                  ? 'bg-amber-700 text-white'
                  : 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300'}`}>
              {label}
            </button>
          ))}
        </div>
        <div className="flex h-32 items-end gap-[2px]" role="img"
          aria-label={`${metric} per day, peak ${maxSeries}`}>
          {data.series.map((p) => (
            <div key={p.date} title={`${p.date}: ${p[metric]}`}
              className="min-w-0 flex-1 rounded-t bg-gradient-to-t from-amber-600 to-orange-400"
              style={{ height: `${Math.max(2, (p[metric] / maxSeries) * 100)}%` }} />
          ))}
        </div>
        <div className="mt-1 flex justify-between text-[11px] text-slate-500">
          <span>{data.series[0]?.date}</span>
          <span>peak {maxSeries.toLocaleString()}/day</span>
          <span>{data.series[data.series.length - 1]?.date}</span>
        </div>
      </Section>

      <Section title="🕐 When users are active"
        hint={`Peak hour ${hourLabel(data.peakHour)} WAT · darker = more activity`}>
        <div className="overflow-x-auto pb-1">
          <div className="min-w-[560px]">
            <div className="grid grid-cols-[36px_repeat(24,1fr)] items-center gap-[2px] text-[10px] text-slate-500">
              <span />
              {Array.from({ length: 24 }, (_, h) => (
                <span key={h} className="text-center">{h % 3 === 0 ? hourLabel(h) : ''}</span>
              ))}
              {data.heatmap.map((row, d) => (
                <Fragment key={d}>
                  <span className="font-bold">{DOW[d]}</span>
                  {row.map((n, h) => (
                    <span key={`${d}-${h}`} title={`${DOW[d]} ${hourLabel(h)}: ${n} actions`}
                      className="aspect-square rounded-[3px]"
                      style={{
                        backgroundColor: n === 0
                          ? 'rgb(148 163 184 / 0.15)'
                          : `rgb(217 119 6 / ${0.25 + 0.75 * (n / maxHeat)})`,
                      }} />
                  ))}
                </Fragment>
              ))}
            </div>
          </div>
        </div>
        <p className="mt-1 text-[11px] text-slate-500">Scroll sideways on small phones. Based on posts, messages, jobs, visits and other actions.</p>
      </Section>

      <div className="grid min-w-0 gap-4 lg:grid-cols-2">
        <Section title="🌍 Geography" hint="Aggregate country / region / city — never precise location">
          <div className="space-y-4">
            <div>
              <h3 className="mb-2 text-sm font-extrabold text-slate-900 dark:text-white">Countries (visits)</h3>
              <BarList items={data.geography.countries} empty="No geo-tagged visits yet." />
            </div>
            <div>
              <h3 className="mb-2 text-sm font-extrabold text-slate-900 dark:text-white">Regions</h3>
              <BarList items={data.geography.regions} empty="No region data yet." />
            </div>
            <div>
              <h3 className="mb-2 text-sm font-extrabold text-slate-900 dark:text-white">Cities</h3>
              <BarList items={data.geography.cities} empty="No city data yet." />
            </div>
            <div>
              <h3 className="mb-2 text-sm font-extrabold text-slate-900 dark:text-white">Profile locations (self-reported)</h3>
              <BarList items={data.geography.profileLocations} empty="No profile locations set yet." />
            </div>
            <div>
              <h3 className="mb-2 text-sm font-extrabold text-slate-900 dark:text-white">Timezones (users)</h3>
              <BarList items={data.geography.timezones} empty="Fills in as users browse." />
            </div>
            <p className="text-[11px] leading-relaxed text-slate-500">{data.geography.geoSource}</p>
          </div>
        </Section>

        <div className="min-w-0 space-y-4">
          <Section title="🔁 Retention" hint="Share of users who came back after signup">
            <div className="grid grid-cols-3 gap-2.5">
              {data.retention.map((r) => (
                <Kpi key={r.day} label={`After day ${r.day}`}
                  value={`${r.pct.toFixed(0)}%`}
                  hint={`${r.returned}/${r.eligible} users`} />
              ))}
            </div>
            {data.cohorts.length > 0 && (
              <ul className="mt-3 space-y-1.5 text-sm">
                {data.cohorts.map((c) => (
                  <li key={c.week} className="flex items-baseline justify-between gap-2">
                    <span className="min-w-0 truncate text-slate-600 dark:text-slate-300">
                      Week of {c.week} · {c.size} joined
                    </span>
                    <span className="shrink-0 font-bold text-slate-900 dark:text-white">
                      {c.pct.toFixed(0)}% back next week
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </Section>

          <Section title="🧭 Top pages" hint={`Page views, last ${data.days} days`}>
            <BarList items={data.topPages} empty="Fills in as users browse the site." />
          </Section>

          <Section title="✨ Feature activity" hint={`Actions, last ${data.days} days`}>
            <BarList items={data.topFeatures} empty="No activity yet." />
          </Section>
        </div>
      </div>

      <div className="grid min-w-0 gap-4 lg:grid-cols-2">
        <Section title="💼 Jobs, contracts & escrow" hint="Test mode — practice funds">
          <div className="grid grid-cols-2 gap-2.5">
            <Kpi label="Jobs posted" value={String(data.work.jobsPosted ?? 0)} hint={`${data.work.jobsOpen ?? 0} open now`} />
            <Kpi label="Proposals" value={String(data.work.proposals ?? 0)} />
            <Kpi label="Contracts" value={String(data.work.contractsCreated ?? 0)} hint={`${data.work.contractsDone ?? 0} finished`} />
            <Kpi label="GMV" value={naira(data.work.gmvKobo ?? 0)} hint={`last ${data.days} days`} />
            <Kpi label="Escrow held" value={naira(data.work.escrowHeldKobo ?? 0)} hint={`${data.work.disputesOpen ?? 0} disputes open`} />
            <Kpi label="Released" value={naira(data.work.releasedKobo ?? 0)} hint="all time" />
            <Kpi label="Refunded" value={naira(data.work.refundedKobo ?? 0)} hint="all time" />
            <Kpi label="Platform fees" value={naira(data.work.platformFeesKobo ?? 0)} hint="balance" />
          </div>
        </Section>

        <Section title="✈️ Telegram" hint="@KudiCircleBot + @KudiCircleJobs">
          <div className="grid grid-cols-2 gap-2.5">
            <Kpi label="Linked users" value={String(data.telegram.linkedUsers ?? 0)} hint={`+${data.telegram.linkedInRange ?? 0} in range`} />
            <Kpi label="Alerts on" value={String(data.telegram.notificationsOn ?? 0)} />
            <Kpi label="Channel followers" value={String(data.telegram.channelFollowers ?? 0)} hint="reward claimed" />
            <Kpi label="Channel job posts" value={String(data.telegram.channelPosts ?? 0)} />
            <Kpi label="Bot updates" value={String(data.telegram.botUpdates ?? 0)} hint={`last ${data.days} days`} />
            <Kpi label="Alerts sent" value={String(data.telegram.outboxSent ?? 0)} hint={`${data.telegram.outboxPending ?? 0} pending`} />
            <Kpi label="Welcomed" value={String(data.telegram.welcomedUsers ?? 0)} />
          </div>
        </Section>
      </div>

      <Section title="🕘 Recent activity" hint="Latest signups, posts, jobs, contracts and links">
        {data.recent.length === 0
          ? <p className="text-sm text-slate-500">Nothing yet.</p>
          : (
            <ul className="divide-y divide-slate-100 dark:divide-slate-800">
              {data.recent.map((r, i) => (
                <li key={`${r.kind}-${r.username}-${r.createdAt}-${i}`}
                  className="flex min-w-0 items-baseline justify-between gap-2 py-2 text-sm">
                  <span className="min-w-0 truncate">
                    <span className="font-bold capitalize text-amber-700 dark:text-amber-400">{r.kind.replace('_', ' ')}</span>
                    {' · '}{r.name} <span className="text-slate-500">@{r.username}</span>
                  </span>
                  <span className="shrink-0 text-[11px] text-slate-500">
                    {new Date(r.createdAt.replace(' ', 'T') + 'Z').toLocaleString(undefined, {
                      month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit',
                    })}
                  </span>
                </li>
              ))}
            </ul>
          )}
      </Section>

      <p className="px-1 text-[11px] leading-relaxed text-slate-500">🔒 {data.privacyNote}</p>
    </div>
  )
}

export default AnalyticsTab
