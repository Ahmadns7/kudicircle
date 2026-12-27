import { Suspense, lazy, useCallback, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { EmptyState, LogDetailSheet, ProfileLink, ViewSkeleton, api, btn, btnDanger, btnGhost, card, chip, input, toast } from './ui'
import { MaintenanceCard } from './Platform'
import { isStepUpCancelled, useStepUp } from './StepUp'
import { EscrowAdmin } from './EscrowAdmin'

// Items 13–16 UI: public fee transparency page (15), admin cash-out
// queue with filters/totals/audit (14), and the extended admin
// dashboard — users/search/ban, disputes, moderation, abuse/referral
// flags, analytics (16). All money is ; amounts are kobo.

const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const num = (n: number) => (n ?? 0).toLocaleString()
const idem = () => (crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}-${Math.random()}`)
const err = (e: unknown) => { if (!isStepUpCancelled(e)) toast(e instanceof Error ? e.message : 'Something went wrong', 'error') }
const pretty = (s: string) => s.replaceAll('_', ' ').replace(/:/g, ': ')

// Per-user assign/revoke badges bottom sheet (lazy: keeps the badge
// catalog/gallery code out of this chunk until a Badges button is tapped).
const AdminUserBadgesSheet = lazy(() =>
  import('./Badges').then((m) => ({ default: m.AdminUserBadgesSheet })))

// --- 15: public fee transparency page (live admin fee settings) ---

type PublicFees = {
  testMode: boolean; updatedAt: string; note: string
  fees: { commissionBps: number; depositBps: number; cashoutFlatKobo: number; featuredFlatKobo: number; featuredDays: number }
  items: { key: string; label: string; detail: string; bps?: number; percent?: number; flatKobo?: number; days?: number }[]
  limits: Record<string, number>
  workedExample: {
    amountKobo: number
    contract: { commissionKobo: number; freelancerReceivesKobo: number }
    deposit: { feeKobo: number; netKobo: number }
    cashout: { feeKobo: number; netKobo: number }
    featured: { feeKobo: number; days: number }
  }
}

export function FeesPage({ headingLevel = 1 }: { headingLevel?: 1 | 2 } = {}) {
  const H = headingLevel === 2 ? 'h2' : 'h1'
  const [data, setData] = useState<PublicFees | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    api<PublicFees>('/api/public/fees').then(setData).catch((e) => setError(e instanceof Error ? e.message : 'Could not load fees'))
  }, [])
  if (error) return <div className={card} role="alert"><p className="font-semibold">Could not load the fee list.</p><p className="mt-1 text-sm text-slate-500">{error}</p></div>
  if (!data) return <ViewSkeleton label="Loading fees…" />
  const ex = data.workedExample
  const lim = data.limits
  return (
    <div>
      <H className="mb-2 text-2xl font-extrabold text-slate-900 dark:text-white">Fees &amp; limits</H>
      <p className="mb-4 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-bold text-amber-700 dark:bg-amber-950 dark:text-amber-300">
        🧪 {data.note}
      </p>
      <section className={card} aria-label="Fee list">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Every fee, up front</h2>
        <ul className="mt-3 divide-y divide-slate-100 dark:divide-slate-800">
          {data.items.map((f) => (
            <li key={f.key} className="flex flex-wrap items-baseline gap-x-4 gap-y-1 py-3">
              <span className="min-w-0 flex-1 font-bold text-slate-900 dark:text-white">{f.label}</span>
              <span className="font-extrabold text-amber-700 dark:text-amber-400">
                {f.percent !== undefined ? `${f.percent.toFixed(2).replace(/\.?0+$/, '')}%` : naira(f.flatKobo ?? 0)}
                {f.days ? ` / ${f.days} days` : ''}
              </span>
              <span className="w-full text-sm text-slate-500">{f.detail}</span>
            </li>
          ))}
        </ul>
        {data.updatedAt && <p className="mt-2 text-xs text-slate-500">Live settings, last updated {data.updatedAt} UTC. The fee you see before confirming is the fee you pay.</p>}
      </section>

      <section className={`${card} mt-4`} aria-label="Worked example">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Worked example — {naira(ex.amountKobo)}</h2>
        <ul className="mt-3 space-y-2 text-sm">
          <li>💼 <b>Contract:</b> client funds {naira(ex.amountKobo)} in escrow → commission {naira(ex.contract.commissionKobo)} → freelancer receives <b>{naira(ex.contract.freelancerReceivesKobo)}</b>.</li>
          <li>⬇️ <b>Deposit:</b> add {naira(ex.amountKobo)} money → fee {naira(ex.deposit.feeKobo)} → wallet credited <b>{naira(ex.deposit.netKobo)}</b>.</li>
          <li>⬆️ <b>Cash-out:</b> request {naira(ex.amountKobo)} → flat fee {naira(ex.cashout.feeKobo)} → you receive <b>{naira(ex.cashout.netKobo)}</b> if an admin approves.</li>
          <li>⭐ <b>Featured:</b> {naira(ex.featured.feeKobo)} promotes a service or job for {ex.featured.days} days.</li>
        </ul>
      </section>

      <section className={`${card} mt-4`} aria-label="Money limits">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Safety limits </h2>
        <ul className="mt-3 list-disc space-y-1 pl-5 text-sm text-slate-600 dark:text-slate-300">
          <li>Deposits: minimum {naira(lim.depositMinKobo)}, no daily or hourly limit.</li>
          <li>Cash-outs: minimum {naira(lim.cashoutMinKobo)}, no daily limit, one pending at a time.</li>
          <li>Cash-outs need a verified email and an account at least {lim.cashoutMinAccountAgeHours} hours old, plus admin approval.</li>
          <li>Referral bonuses are capped (50 lifetime, 10 per 30 days) and held for review if accounts look duplicated.</li>
        </ul>
      </section>
    </div>
  )
}

// --- 14: admin cash-out queue (filters, totals, reason, audit) ---

type Cashout = {
  id: number; userId: number; user?: string; username?: string; email?: string
  amountKobo: number; feeKobo: number; netKobo: number; status: string; reason: string
  riskFlags?: string; reviewedBy?: string; emailVerified: boolean; accountAgeDays: number
  createdAt: string; updatedAt: string
  bankName?: string; accountLast4?: string; transferStatus?: string
}
type CashoutSummary = {
  byStatus: Record<string, { count: number; amountKobo: number; feeKobo: number; netKobo: number }>
  pendingRiskFlagged: number; approvedTodayKobo: number; requestedTodayKobo: number
  audit: { id: number; admin: string; action: string; cashoutId: number; detail: string; createdAt: string }[]
}

export function CashoutQueue() {
  const [rows, setRows] = useState<Cashout[]>([])
  const [summary, setSummary] = useState<CashoutSummary | null>(null)
  const [cashoutLog, setCashoutLog] = useState<CashoutSummary['audit'][number] | null>(null)
  const [status, setStatus] = useState('pending')
  const [q, setQ] = useState('')
  const [sort, setSort] = useState('oldest')
  const [flagged, setFlagged] = useState(false)
  const [reason, setReason] = useState('')
  const [busy, setBusy] = useState(false)
  const { withStepUp, stepUpSheet } = useStepUp()
  const load = useCallback(async () => {
    const params = new URLSearchParams({ status, sort, limit: '200' })
    if (q.trim()) params.set('q', q.trim())
    if (flagged) params.set('flagged', '1')
    const [list, sum] = await Promise.all([
      api<Cashout[]>(`/api/admin/cashouts?${params}`),
      api<CashoutSummary>('/api/admin/cashouts/summary'),
    ])
    setRows(list); setSummary(sum)
  }, [status, q, sort, flagged])
  useEffect(() => { load().catch(err) }, [load])

  const review = async (c: Cashout, approve: boolean) => {
    if (!approve && !reason.trim()) { toast('A reason is required to reject a cash-out', 'error'); return }
    if (!window.confirm(`${approve ? 'Approve' : 'Reject'} ${naira(c.amountKobo)} cash-out for ${c.user}? `)) return
    setBusy(true)
    const key = idem() // same key on the step-up retry
    try {
      await withStepUp(`${approve ? 'approve' : 'reject'} this ${naira(c.amountKobo)} cash-out`, (creds) =>
        api(`/api/admin/cashouts/${c.id}/review`, {
          method: 'POST', body: JSON.stringify({ approve, reason: reason.trim(), ...creds }),
        }, key))
      setReason(''); toast(`Cash-out ${approve ? 'approved' : 'rejected'}`, 'success'); await load()
    } catch (e) { err(e) } finally { setBusy(false) }
  }

  const totals = rows.reduce((a, c) => ({ amount: a.amount + c.amountKobo, fee: a.fee + c.feeKobo, net: a.net + c.netKobo }), { amount: 0, fee: 0, net: 0 })
  return (
    <section className={card} aria-label="Admin cash-out queue">
      <h2 className="font-extrabold text-slate-900 dark:text-white">Cash-out queue </h2>
      {summary && (
        <ul className="mt-3 grid grid-cols-2 gap-2 text-sm lg:grid-cols-4">
          {(['pending', 'approved', 'rejected', 'cancelled', 'refunded'] as const).map((s) => (
            <li key={s} className="rounded-2xl bg-slate-50 px-3 py-2 dark:bg-slate-800/60">
              <b className="capitalize text-slate-900 dark:text-white">{s}</b>{' '}
              {num(summary.byStatus[s]?.count ?? 0)} · {naira(summary.byStatus[s]?.amountKobo ?? 0)}
              <span className="block text-xs text-slate-500">net {naira(summary.byStatus[s]?.netKobo ?? 0)} · fees {naira(summary.byStatus[s]?.feeKobo ?? 0)}</span>
            </li>
          ))}
        </ul>
      )}
      {summary && (
        <p className="mt-2 text-xs text-slate-500">
          {num(summary.pendingRiskFlagged)} pending with risk flags · approved today {naira(summary.approvedTodayKobo)} · requested today {naira(summary.requestedTodayKobo)}
        </p>
      )}
      <div className="mt-4 flex flex-wrap gap-2">
        <select aria-label="Cash-out status filter" value={status} onChange={(e) => setStatus(e.target.value)}
          className="min-h-11 w-full rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800">
          {['pending', 'approved', 'rejected', 'cancelled', 'refunded', 'all'].map((s) => <option key={s} value={s}>{s}</option>)}
        </select>
        <select aria-label="Cash-out sort" value={sort} onChange={(e) => setSort(e.target.value)}
          className="min-h-11 w-full rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800">
          <option value="oldest">Oldest first</option>
          <option value="newest">Newest first</option>
          <option value="amount_desc">Largest first</option>
          <option value="amount_asc">Smallest first</option>
        </select>
        <input aria-label="Search cash-outs by name, username or email" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search name, @username or email…" className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
        <label className="flex min-h-11 items-center gap-2 text-sm font-semibold">
          <input type="checkbox" checked={flagged} onChange={(e) => setFlagged(e.target.checked)} /> Risk-flagged only
        </label>
        <button className={chip} onClick={() => load().catch(err)}>↻ Refresh</button>
      </div>
      <p className="mt-3 text-sm text-slate-500">
        Showing {rows.length}: total {naira(totals.amount)} · fees {naira(totals.fee)} · net {naira(totals.net)}
      </p>
      <label className="mt-3 block text-xs font-semibold text-slate-500">
        Reason (required to reject, recorded in the audit log either way)
        <input value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500}
          placeholder="e.g. duplicate account under review" className={`${input} mt-1`} />
      </label>
      {rows.length === 0 ? <div className="mt-4"><EmptyState title="No cash-outs match these filters." /></div> : (
        <ul className="mt-4 space-y-3">
          {rows.map((c) => (
            <li key={c.id} className="break-words rounded-2xl border border-slate-200 p-4 text-sm dark:border-slate-800">
              <p>
                <b className="text-slate-900 dark:text-white">{c.user}</b>{' '}
                <span className="text-slate-500">@{c.username} · {c.email} · account {c.accountAgeDays.toFixed(1)}d old · {c.emailVerified ? 'email verified' : '⚠ email unverified'}</span>
              </p>
              <p className="mt-1">
                <b>{naira(c.amountKobo)}</b> <span className="text-slate-500">(fee {naira(c.feeKobo)}, net {naira(c.netKobo)})</span>{' '}
                <span className="capitalize">{c.status}</span> <span className="text-xs text-slate-500">#{c.id} · {c.createdAt} UTC</span>
              </p>
              {c.riskFlags && (
                <p className="mt-1 flex flex-wrap gap-1">
                  {c.riskFlags.split(',').map((f) => (
                    <span key={f} className="rounded-full bg-red-100 px-2 py-0.5 text-xs font-bold text-red-700 dark:bg-red-950 dark:text-red-300">⚠ {pretty(f)}</span>
                  ))}
                </p>
              )}
              {c.reason && <p className="mt-1 text-slate-500">Reason: {c.reason}{c.reviewedBy ? ` — reviewed by ${c.reviewedBy}` : ''}</p>}
              <p className="mt-1 text-slate-500">
                🏦 {c.bankName ? `${c.bankName} ••••••${c.accountLast4 ?? ''}` : 'No bank account on file'}
                {c.transferStatus ? ` · transfer: ${pretty(c.transferStatus)}` : ''}
              </p>
              {c.status === 'approved' && c.transferStatus !== 'success' && (
                <div className="mt-3 flex flex-wrap gap-2">
                  <button className={btn} disabled={busy} onClick={async () => {
                    if (!window.confirm(`Send ${naira(c.netKobo)} to ${c.user}'s bank via Paystack?`)) return
                    setBusy(true)
                    try {
                      await withStepUp(`send this ${naira(c.netKobo)} payout`, (creds) =>
                        api(`/api/admin/cashouts/${c.id}/pay`, { method: 'POST', body: JSON.stringify(creds) }))
                      toast('Payout sent', 'success'); await load()
                    } catch (e) { err(e) } finally { setBusy(false) }
                  }}>{c.transferStatus ? 'Retry payout' : 'Send payout'} {naira(c.netKobo)}</button>
                  {c.transferStatus === 'otp' && (
                    <button className={btn} disabled={busy} onClick={async () => {
                      const otp = window.prompt('Enter the Paystack transfer OTP sent to the business owner')
                      if (!otp?.trim()) return
                      setBusy(true)
                      try {
                        await withStepUp(`finalize this ${naira(c.netKobo)} payout`, (creds) =>
                          api(`/api/admin/cashouts/${c.id}/finalize`, { method: 'POST', body: JSON.stringify({ otp: otp.trim(), ...creds }) }))
                        toast('Payout finalized', 'success'); await load()
                      } catch (e) { err(e) } finally { setBusy(false) }
                    }}>Finalize with OTP</button>
                  )}
                  {(!c.transferStatus || c.transferStatus === 'failed' || c.transferStatus === 'reversed') && (
                    <button className={btnDanger} disabled={busy} onClick={async () => {
                      if (!reason.trim()) { toast('Type a reason above first — it is shown to the user', 'error'); return }
                      if (!window.confirm(`Refund full ${naira(c.amountKobo)} (fee included) to ${c.user}'s wallet? Only if the payout definitively did not pay.`)) return
                      setBusy(true)
                      const key = idem()
                      try {
                        await withStepUp(`refund this ${naira(c.amountKobo)} cash-out`, (creds) =>
                          api(`/api/admin/cashouts/${c.id}/refund`, { method: 'POST', body: JSON.stringify({ reason: reason.trim(), ...creds }) }, key))
                        setReason(''); toast('Cash-out refunded to wallet', 'success'); await load()
                      } catch (e) { err(e) } finally { setBusy(false) }
                    }}>Refund to wallet {naira(c.amountKobo)}</button>
                  )}
                </div>
              )}
              {c.status === 'pending' && (
                <div className="mt-3 flex flex-wrap gap-2">
                  <button className={btn} disabled={busy} onClick={() => void review(c, true)}>Approve {naira(c.netKobo)} net</button>
                  <button className={btnDanger} disabled={busy} onClick={() => void review(c, false)}>Reject</button>
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
      {stepUpSheet}
      {summary && summary.audit.length > 0 && (
        <details className="mt-4">
          <summary className="cursor-pointer text-sm font-bold text-amber-700 dark:text-amber-400">Cash-out audit log ({summary.audit.length})</summary>
          <ul className="mt-2 space-y-1 text-xs text-slate-500">
            {summary.audit.map((a) => (
              <li key={a.id}>
                <button type="button" onClick={() => setCashoutLog(a)}
                  aria-label={`View cash-out log detail: ${pretty(a.action)} by ${a.admin}`}
                  className="min-h-11 w-full rounded-2xl px-2 py-2 text-left hover:bg-slate-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:hover:bg-slate-800">
                  {a.createdAt} UTC · <b>{a.admin}</b> {pretty(a.action)} cash-out #{a.cashoutId} — {a.detail}
                  <span className="block text-xs font-bold text-amber-700 dark:text-amber-400">Tap for detail ›</span>
                </button>
              </li>
            ))}
          </ul>
        </details>
      )}
      {cashoutLog && (
        <LogDetailSheet title={`${pretty(cashoutLog.action)} — cash-out #${cashoutLog.cashoutId}`}
          subtitle={`Cash-out audit #${cashoutLog.id}`}
          rows={[
            { label: 'Admin', value: cashoutLog.admin },
            { label: 'Action', value: cashoutLog.action },
            { label: 'Cash-out', value: `#${cashoutLog.cashoutId}` },
            { label: 'Detail', value: cashoutLog.detail },
            { label: 'When (UTC)', value: cashoutLog.createdAt },
          ]}
          onClose={() => setCashoutLog(null)} />
      )}
    </section>
  )
}

// --- 16: extended admin dashboard ---

type Dashboard = {
  queues: Record<string, number>
  analytics: Record<string, number>
  contractsByState: Record<string, number>
  volumeKobo: Record<string, number>
}
type AdminUser = {
  id: number; email: string; name: string; username: string; location: string
  isAdmin: boolean; isBanned: boolean; emailVerified: boolean; identityVerified: boolean; createdAt: string
}
type Dispute = {
  id: number; title: string; amountKobo: number; remainingKobo?: number
  client: string; freelancer: string; clientId: number; freelancerId: number; status: string
  statements?: { id: number; user: string; kind: string; body: string; createdAt: string }[]
}
type Report = {
  id: number; reporter?: string; targetType: string; targetId: number; targetUser?: string
  reason: string; details: string; snapshot?: string; status: string; createdAt: string
}
type AbuseFlag = { id: number; userId: number; user: string; username: string; email: string; reason: string; detail: string; status: string; createdAt: string }
type FlaggedReferral = { id: number; referrer: string; referrerUsername: string; referee: string; refereeUsername: string; status: string; flagReason: string; createdAt: string }

function Stat({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <div className="rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
      <p className="text-xs font-semibold text-slate-500">{label}</p>
      <p className="mt-0.5 break-words text-xl font-extrabold text-slate-900 dark:text-white">{value}</p>
      {hint && <p className="text-xs text-slate-500">{hint}</p>}
    </div>
  )
}

function UsersTab() {
  const [users, setUsers] = useState<AdminUser[]>([])
  const [q, setQ] = useState('')
  const [badgeUser, setBadgeUser] = useState<AdminUser | null>(null)
  const load = useCallback(async (query: string) => {
    const d = await api<{ users: AdminUser[] }>(`/api/admin/platform/users?limit=100${query.trim() ? `&q=${encodeURIComponent(query.trim())}` : ''}`)
    setUsers(d.users)
  }, [])
  useEffect(() => { load('').catch(err) }, [load])
  const act = async (fn: () => Promise<unknown>, msg: string) => {
    try { await fn(); toast(msg, 'success'); await load(q) } catch (e) { err(e) }
  }
  return (
    <section className={card} aria-label="Admin users">
      <h2 className="font-extrabold text-slate-900 dark:text-white">Users</h2>
      <form className="mt-3 flex flex-wrap gap-2" onSubmit={(e) => { e.preventDefault(); load(q).catch(err) }}>
        <input aria-label="Search users" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search name, @username or email…" className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
        <button className={btn} type="submit" aria-label="Search admin users">Search</button>
      </form>
      {users.length === 0 ? <div className="mt-4"><EmptyState title="No users match." /></div> : (
        <ul className="mt-4 divide-y divide-slate-100 dark:divide-slate-800">
          {users.map((u) => (
            <li key={u.id} className="flex flex-col gap-2 py-3 text-sm sm:flex-row sm:flex-wrap sm:items-center">
              <span className="min-w-0 w-full sm:w-auto sm:flex-1">
                <b className="break-words text-slate-900 dark:text-white">{u.name}</b>{' '}
                <span className="break-all text-slate-500">@{u.username} · {u.email}</span>
                <span className="block text-xs text-slate-500">joined {u.createdAt} UTC</span>
                <span className="block text-xs text-slate-500">
                  {u.isAdmin ? 'admin · ' : ''}{u.isBanned ? 'banned · ' : ''}{u.emailVerified ? 'email verified' : 'email unverified'}{u.identityVerified ? ' · identity verified' : ''}{u.location ? ` · ${u.location}` : ''}
                </span>
              </span>
              <span className="flex w-full flex-wrap gap-2 sm:w-auto">
              {!u.isAdmin && (
                <button className={`${u.isBanned ? btnGhost : btnDanger} whitespace-nowrap`}
                  onClick={() => {
                    if (!u.isBanned && !window.confirm(`Ban ${u.name}? Their sessions are revoked.`)) return
                    void act(() => api(`/api/admin/platform/users/${u.id}/ban`, { method: 'POST', body: JSON.stringify({ banned: !u.isBanned }) }), u.isBanned ? 'User unbanned' : 'User banned')
                  }}>
                  {u.isBanned ? 'Unban' : 'Ban'}
                </button>
              )}
              <button className={`${btnGhost} whitespace-nowrap`}
                onClick={() => void act(() => api(`/api/admin/platform/users/${u.id}/verify`, { method: 'POST', body: JSON.stringify({ emailVerified: !u.emailVerified }) }), 'Email verification updated')}>
                {u.emailVerified ? 'Unverify email' : 'Verify email'}
              </button>
              <button type="button" className={`${btnGhost} min-h-11 whitespace-nowrap`}
                aria-label={`Assign or revoke badges for ${u.name}`}
                onClick={() => setBadgeUser(u)}>
                🏅 Badges
              </button>
              </span>
            </li>
          ))}
        </ul>
      )}
      {badgeUser && (
        <Suspense fallback={null}>
          <AdminUserBadgesSheet
            userId={badgeUser.id}
            userName={badgeUser.name}
            username={badgeUser.username}
            onClose={() => setBadgeUser(null)}
          />
        </Suspense>
      )}
    </section>
  )
}

function DisputesTab() {
  const [rows, setRows] = useState<Dispute[]>([])
  const [outcome, setOutcome] = useState<Record<number, string>>({})
  const [percent, setPercent] = useState<Record<number, string>>({})
  const [reason, setReason] = useState<Record<number, string>>({})
  const { withStepUp, stepUpSheet } = useStepUp()
  const load = useCallback(async () => setRows(await api<Dispute[]>('/api/admin/disputes')), [])
  useEffect(() => { load().catch(err) }, [load])
  return (
    <section className={card} aria-label="Admin disputes queue">
      <h2 className="font-extrabold text-slate-900 dark:text-white">Disputes queue ({rows.length})</h2>
      {stepUpSheet}
      {rows.length === 0 ? <div className="mt-4"><EmptyState title="No open disputes. 🎉" /></div> : rows.map((d) => (
        <div key={d.id} className="mt-3 break-words rounded-2xl border border-slate-200 p-4 text-sm dark:border-slate-800">
          <p><b>{d.title}</b> · {naira(d.amountKobo)} in escrow · {d.client} → {d.freelancer}</p>
          {d.statements?.map((st) => (
            <p key={st.id} className="mt-1 text-slate-500"><b>{st.user}</b> ({pretty(st.kind)}): {st.body}</p>
          ))}
          <div className="mt-3 flex flex-wrap gap-2">
            <select aria-label={`Outcome for dispute ${d.id}`} value={outcome[d.id] ?? 'split'}
              onChange={(e) => setOutcome({ ...outcome, [d.id]: e.target.value })}
              className="min-h-11 w-full rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800">
              <option value="release">Release to freelancer</option>
              <option value="refund">Refund client</option>
              <option value="split">Split</option>
            </select>
            {(outcome[d.id] ?? 'split') === 'split' && (
              <input aria-label="Freelancer percent" type="number" min="0" max="100" value={percent[d.id] ?? '50'}
                onChange={(e) => setPercent({ ...percent, [d.id]: e.target.value })}
                className="min-h-11 w-24 shrink-0 rounded-full border border-slate-300 px-4 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
            )}
            <input aria-label="Resolution reason" value={reason[d.id] ?? ''}
              onChange={(e) => setReason({ ...reason, [d.id]: e.target.value })}
              placeholder="Written reason (required)" className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
            <button className={btn} disabled={!(reason[d.id] ?? '').trim()} onClick={async () => {
              const key = idem() // same key on the step-up retry
              try {
                await withStepUp('resolve this dispute', (creds) =>
                  api(`/api/admin/contracts/${d.id}/resolve`, {
                    method: 'POST',
                    body: JSON.stringify({
                      outcome: outcome[d.id] ?? 'split',
                      freelancerBps: Math.round((parseFloat(percent[d.id] ?? '50') || 0) * 100),
                      reason: reason[d.id],
                      ...creds,
                    }),
                  }, key))
                toast('Dispute resolved', 'success'); await load()
              } catch (e) { err(e) }
            }}>Resolve</button>
          </div>
        </div>
      ))}
    </section>
  )
}

function ModerationTab() {
  const [rows, setRows] = useState<Report[]>([])
  const [status, setStatus] = useState('open')
  const [note, setNote] = useState('')
  const { withStepUp, stepUpSheet } = useStepUp()
  const load = useCallback(async () => {
    const d = await api<{ reports: Report[] }>(`/api/admin/reports?status=${status}`)
    setRows(d.reports)
  }, [status])
  useEffect(() => { load().catch(err) }, [load])
  return (
    <section className={card} aria-label="Admin moderation queue">
      <h2 className="font-extrabold text-slate-900 dark:text-white">Moderation queue</h2>
      {stepUpSheet}
      <div className="mt-3 flex flex-wrap gap-2">
        {['open', 'actioned', 'dismissed', 'all'].map((s) => (
          <button key={s} aria-pressed={status === s} onClick={() => setStatus(s)}
            className={`min-h-11 rounded-full px-4 py-2 text-sm font-bold capitalize ${status === s ? 'bg-amber-700 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>{s}</button>
        ))}
        <input aria-label="Moderator note for the next action" value={note} onChange={(e) => setNote(e.target.value)}
          maxLength={1000} placeholder="Note for the next action (optional)"
          className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
      </div>
      {rows.length === 0 ? <div className="mt-4"><EmptyState title="No reports with this status." /></div> : (
        <ul className="mt-4 space-y-3">
          {rows.map((r) => (
            <li key={r.id} className="break-words rounded-2xl border border-slate-200 p-4 text-sm dark:border-slate-800">
              <p className="font-bold">#{r.id} · {pretty(r.targetType)} #{r.targetId}
                {r.targetUser && <span className="text-slate-500"> by @{r.targetUser}</span>}</p>
              <p className="text-slate-500">{pretty(r.reason)} · reported by @{r.reporter ?? '?'} · {r.createdAt} UTC · {r.status}</p>
              {r.details && <p className="mt-1">{r.details}</p>}
              {r.snapshot && <blockquote className="mt-2 whitespace-pre-wrap break-words rounded-xl bg-slate-50 px-3 py-2 text-slate-600 dark:bg-slate-800 dark:text-slate-300">{r.snapshot}</blockquote>}
              {r.status === 'open' && (
                <div className="mt-3 flex flex-wrap gap-2">
                  {(['dismiss', 'warn', 'remove_content', 'ban_user'] as const).map((action) => (
                    <button key={action} className={action === 'ban_user' || action === 'remove_content' ? btnDanger : btnGhost}
                      onClick={async () => {
                        if ((action === 'ban_user' || action === 'remove_content') &&
                          !window.confirm(`Really ${pretty(action)} for report #${r.id}?`)) return
                        try {
                          if (action === 'ban_user') {
                            await withStepUp('ban this user', (creds) =>
                              api(`/api/admin/reports/${r.id}/action`, { method: 'POST', body: JSON.stringify({ action, note, ...creds }) }))
                          } else {
                            await api(`/api/admin/reports/${r.id}/action`, { method: 'POST', body: JSON.stringify({ action, note }) })
                          }
                          setNote(''); toast(`Report #${r.id}: ${pretty(action)} done`, 'success'); await load()
                        } catch (e) { if (!isStepUpCancelled(e)) err(e) }
                      }}>{pretty(action)}</button>
                  ))}
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function FlagsTab() {
  const [flags, setFlags] = useState<AbuseFlag[]>([])
  const [referrals, setReferrals] = useState<FlaggedReferral[]>([])
  const [rewards, setRewards] = useState<{ id: number; trigger: string; status: string; holdReason: string; referrerCreditKobo: number; refereeCreditKobo: number; releaseAt: string; referrer: string; referee: string }[]>([])
  const [verOrders, setVerOrders] = useState<{ id: number; kind: string; status: string; createdAt: string; name: string; username: string }[]>([])
  const { withStepUp, stepUpSheet } = useStepUp()
  const load = useCallback(async () => {
    const [f, r, rw, vo] = await Promise.all([
      api<{ flags: AbuseFlag[] }>('/api/admin/abuse-flags?status=open'),
      api<{ referrals: FlaggedReferral[] }>('/api/admin/referrals/flagged'),
      api<{ rewards: typeof rewards }>('/api/admin/referral-rewards').catch(() => ({ rewards: [] })),
      api<{ orders: typeof verOrders }>('/api/admin/verification-orders').catch(() => ({ orders: [] })),
    ])
    setFlags(f.flags); setReferrals(r.referrals); setRewards(rw.rewards); setVerOrders(vo.orders)
  }, [])
  useEffect(() => { load().catch(err) }, [load])
  const act = async (fn: () => Promise<unknown>, msg: string) => {
    try { await fn(); toast(msg, 'success'); await load() } catch (e) { err(e) }
  }
  return (
    <div className="space-y-4">
      <section className={card} aria-label="Duplicate-account and abuse flags">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Abuse / duplicate-account flags ({flags.length} open)</h2>
        <p className="mt-1 text-sm text-slate-500">Raised from shared IP/device signals and referral velocity. Signals are stored hashed only.</p>
        {flags.length === 0 ? <div className="mt-4"><EmptyState title="No open flags. 🎉" /></div> : (
          <ul className="mt-4 space-y-3">
            {flags.map((f) => (
              <li key={f.id} className="break-words rounded-2xl border border-slate-200 p-4 text-sm dark:border-slate-800">
                <p><b>{f.user}</b> <span className="text-slate-500">@{f.username} · {f.email} · {f.createdAt} UTC</span></p>
                <p className="mt-1"><span className="rounded-full bg-red-100 px-2 py-0.5 text-xs font-bold text-red-700 dark:bg-red-950 dark:text-red-300">{pretty(f.reason)}</span> {f.detail}</p>
                <div className="mt-3 flex flex-wrap gap-2">
                  <button className={btnGhost} onClick={() => void act(
                    () => api(`/api/admin/abuse-flags/${f.id}/review`, { method: 'POST', body: JSON.stringify({ status: 'reviewed', note: '' }) }), 'Flag marked reviewed')}>Mark reviewed</button>
                  <button className={btnGhost} onClick={() => void act(
                    () => api(`/api/admin/abuse-flags/${f.id}/review`, { method: 'POST', body: JSON.stringify({ status: 'dismissed', note: '' }) }), 'Flag dismissed')}>Dismiss</button>
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>
      {stepUpSheet}
      <section className={card} aria-label="Flagged referrals">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Flagged referrals ({referrals.length})</h2>
        <p className="mt-1 text-sm text-slate-500">Held rewards stay pending. Clear the flag if it looks like a shared household, then release the first-contract Kudi Credit (, non-withdrawable).</p>
        {referrals.length === 0 ? <div className="mt-4"><EmptyState title="No flagged referrals." /></div> : (
          <ul className="mt-4 space-y-3">
            {referrals.map((r) => (
              <li key={r.id} className="break-words rounded-2xl border border-slate-200 p-4 text-sm dark:border-slate-800">
                <p><b>{r.referrer}</b> <span className="text-slate-500">@{r.referrerUsername}</span> → <b>{r.referee}</b> <span className="text-slate-500">@{r.refereeUsername} · {r.status} · {r.createdAt} UTC</span></p>
                <p className="mt-1 text-slate-500">{r.flagReason}</p>
                <div className="mt-3 flex flex-wrap gap-2">
                  <button className={btnGhost} onClick={() => void act(
                    () => api(`/api/admin/referrals/${r.id}/clear-flag`, { method: 'POST', body: '{}' }), 'Referral flag cleared')}>Clear flag</button>
                  {r.status === 'pending' && (
                    <button className={btn} onClick={() => {
                      const key = idem() // same key on the step-up retry
                      void act(
                        () => withStepUp('release this referral bonus', (creds) =>
                          api(`/api/admin/referrals/${r.id}/release-reward`,
                            { method: 'POST', body: JSON.stringify({ ...creds }) }, key)),
                        'Referral bonus released ')
                    }}>Release bonus</button>
                  )}
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>
      <section className={card} aria-label="Referral rewards review">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Referral rewards ({rewards.length})</h2>
        <p className="mt-1 text-sm text-slate-500">Kudi Credit rewards by trigger. Release held rewards after review, or reject/claw back fraudulent ones.</p>
        {rewards.length === 0 ? <div className="mt-4"><EmptyState title="No referral rewards yet." /></div> : (
          <ul className="mt-4 space-y-3">
            {rewards.slice(0, 50).map((r) => (
              <li key={r.id} className="break-words rounded-2xl border border-slate-200 p-4 text-sm dark:border-slate-800">
                <p><b>{pretty(r.trigger)}</b> <span className="text-slate-500">@{r.referrer} ← @{r.referee} · {r.status} · releases {r.releaseAt} UTC</span></p>
                <p className="mt-1 text-slate-500">Referrer ₦{(r.referrerCreditKobo / 100).toLocaleString()} · Referee ₦{(r.refereeCreditKobo / 100).toLocaleString()}{r.holdReason ? ` · Held: ${r.holdReason}` : ''}</p>
                {(r.status === 'held' || r.status === 'pending' || r.status === 'available') && (
                  <div className="mt-3 flex flex-wrap gap-2">
                    {r.status !== 'available' && <button className={btn} onClick={() => {
                      const key = idem()
                      void act(() => withStepUp('release this referral reward', (creds) =>
                        api(`/api/admin/referral-rewards/${r.id}/review`, { method: 'POST', body: JSON.stringify({ action: 'release', ...creds }) }, key)), 'Reward released')
                    }}>Release</button>}
                    <button className={btnGhost} onClick={() => {
                      const key = idem()
                      void act(() => withStepUp('claw back this referral reward', (creds) =>
                        api(`/api/admin/referral-rewards/${r.id}/review`, { method: 'POST', body: JSON.stringify({ action: 'clawback', reason: 'admin review', ...creds }) }, key)), 'Reward clawed back')
                    }}>Reject / claw back</button>
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>
      <section className={card} aria-label="Verification orders">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Verification orders ({verOrders.filter((o) => o.status === 'pending_admin').length} pending)</h2>
        <p className="mt-1 text-sm text-slate-500">Identity/business verification is granted only after approval. Rejection refunds wallet + credit and claws back the referral reward.</p>
        {verOrders.length === 0 ? <div className="mt-4"><EmptyState title="No verification orders yet." /></div> : (
          <ul className="mt-4 space-y-3">
            {verOrders.slice(0, 50).map((o) => (
              <li key={o.id} className="break-words rounded-2xl border border-slate-200 p-4 text-sm dark:border-slate-800">
                <p><b>{o.name}</b> <span className="text-slate-500">@{o.username} · {o.kind} · {o.status} · {o.createdAt} UTC</span></p>
                {o.status === 'pending_admin' && (
                  <div className="mt-3 flex flex-wrap gap-2">
                    <button className={btn} onClick={() => void act(
                      () => api(`/api/admin/verification-orders/${o.id}/review`, { method: 'POST', body: JSON.stringify({ approve: true }) }), 'Verification approved')}>Approve</button>
                    <button className={btnGhost} onClick={() => void act(
                      () => api(`/api/admin/verification-orders/${o.id}/review`, { method: 'POST', body: JSON.stringify({ approve: false }) }), 'Verification rejected and refunded')}>Reject + refund</button>
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  )
}

// --- 12: admin audit log viewer (filterable, paged) ---

export type AuditEntry = {
  id: number; adminId: number; adminName: string; adminUsername?: string
  action: string; targetType: string; targetId: number; detail: string; createdAt: string
}

type AuditDetail = AuditEntry & {
  ip?: string; device?: string; userAgent?: string; targetName?: string
  summary: string; fields: { label: string; value: string }[]
  relatedIds?: Record<string, number>
}

function auditTimes(createdAt: string): { wat: string; utc: string } {
  const iso = createdAt.includes('T') ? createdAt : createdAt.replace(' ', 'T') + 'Z'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return { wat: createdAt, utc: createdAt }
  const fmt = (tz: string) => d.toLocaleString('en-GB', {
    timeZone: tz, day: 'numeric', month: 'short', year: 'numeric',
    hour: 'numeric', minute: '2-digit', second: '2-digit', hour12: true,
  })
  return { wat: `${fmt('Africa/Lagos')} WAT`, utc: `${fmt('UTC')} UTC` }
}

export function AuditDetailSheet({ entry, onClose }: { entry: AuditEntry; onClose: () => void }) {
  const [detail, setDetail] = useState<AuditDetail | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('keydown', onKey)
    document.body.style.overflow = 'hidden'
    return () => { document.removeEventListener('keydown', onKey); document.body.style.overflow = '' }
  }, [onClose])
  useEffect(() => {
    let live = true
    api<AuditDetail>(`/api/admin/audit-log/${entry.id}`)
      .then((d) => { if (live) setDetail(d) })
      .catch(() => { if (live) setFailed(true) })
    return () => { live = false }
  }, [entry.id])

  const d = detail ?? entry
  const times = auditTimes(d.createdAt)
  const summary = detail?.summary ?? pretty(d.action)
  const actor = `${d.adminName || `admin #${d.adminId}`}${d.adminUsername ? ` (@${d.adminUsername})` : ''} · #${d.adminId}`
  const target = d.targetType
    ? `${pretty(d.targetType)} #${d.targetId}${detail?.targetName ? ` · ${detail.targetName}` : ''}`
    : '—'
  const shareText = [
    `KudiCircle audit #${d.id}: ${summary}`,
    `Action: ${d.action}`,
    `Actor: ${actor}`,
    `Target: ${target}`,
    ...(detail?.fields ?? []).map((f) => `${f.label}: ${f.value || '—'}`),
    `When: ${times.wat} (${times.utc})`,
    detail?.ip ? `IP: ${detail.ip}` : '',
    detail?.device ? `Device: ${detail.device}` : '',
  ].filter(Boolean).join('\n')
  const copyShare = async () => {
    try {
      if (typeof navigator.share === 'function') {
        await navigator.share({ title: `KudiCircle audit #${d.id}`, text: shareText })
        return
      }
      throw new Error('no native share')
    } catch (e) {
      if (e instanceof Error && e.name === 'AbortError') return
      try {
        await navigator.clipboard.writeText(shareText)
        toast('Audit summary copied', 'success')
      } catch { toast(shareText, 'info') }
    }
  }
  const row = 'flex items-baseline justify-between gap-4 py-2 text-sm'
  const label = 'shrink-0 text-slate-500'
  const value = 'min-w-0 break-words text-right font-semibold text-slate-900 dark:text-white'

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-end justify-center bg-black/60 sm:items-center sm:p-4"
      role="dialog" aria-modal="true" aria-label={`Audit entry ${d.id}: ${summary}`} onClick={onClose}>
      <div className="sheet-in max-h-[92dvh] w-full max-w-md overflow-y-auto overscroll-contain rounded-t-3xl bg-white p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] shadow-xl dark:bg-slate-900 sm:rounded-3xl"
        onClick={(e) => e.stopPropagation()}>
        <div className="mx-auto mb-3 h-1.5 w-12 rounded-full bg-slate-200 dark:bg-slate-700 sm:hidden" aria-hidden="true" />
        <div className="flex items-start gap-3">
          <div className="min-w-0 flex-1">
            <h3 className="text-lg font-extrabold text-slate-900 dark:text-white">{summary}</h3>
            <p className="break-all text-xs text-slate-500">Audit #{d.id} · <code className="font-mono">{d.action}</code></p>
          </div>
          <button type="button" className={chip} onClick={onClose} aria-label="Close audit entry">Close</button>
        </div>

        <dl className="mt-3 divide-y divide-slate-100 dark:divide-slate-800">
          <div className={row}><dt className={label}>Actor</dt><dd className={value}>{actor}</dd></div>
          <div className={row}><dt className={label}>Target</dt><dd className={value}>{target}</dd></div>
          {(detail?.fields ?? []).map((f, i) => (
            <div key={i} className={row}><dt className={label}>{f.label}</dt><dd className={value}>{f.value || '—'}</dd></div>
          ))}
          {!detail && !failed && <div className={row}><dt className={label}>Detail</dt><dd className={value}>Loading…</dd></div>}
          {failed && d.detail && <div className={row}><dt className={label}>Detail</dt><dd className={value}>{d.detail}</dd></div>}
          <div className={row}><dt className={label}>When (WAT)</dt><dd className={value}>{times.wat}</dd></div>
          <div className={row}><dt className={label}>When (UTC)</dt><dd className={value}>{times.utc}</dd></div>
          <div className={row}><dt className={label}>IP address</dt>
            <dd className={value}>{detail?.ip || 'Not recorded for this entry'}</dd></div>
          <div className={row}><dt className={label}>Device</dt>
            <dd className={value}>{detail?.device || 'Not recorded for this entry'}</dd></div>
          {detail?.relatedIds && (
            <div className={row}><dt className={label}>Related IDs</dt>
              <dd className={value}>{Object.entries(detail.relatedIds).map(([k, v]) => `${pretty(k)} #${v}`).join(' · ')}</dd></div>
          )}
        </dl>
        {detail?.userAgent && (
          <p className="mt-2 break-all text-xs text-slate-500">{detail.userAgent}</p>
        )}

        <div className="mt-4 flex flex-wrap gap-2">
          {d.adminId > 0 && (
            <ProfileLink userId={d.adminId} username={d.adminUsername} name={d.adminName} className={`${chip} no-underline hover:no-underline`}>
              View actor profile ›
            </ProfileLink>
          )}
          {d.targetType === 'user' && d.targetId > 0 && (
            <ProfileLink userId={d.targetId} name={detail?.targetName} className={`${chip} no-underline hover:no-underline`}>
              View target profile ›
            </ProfileLink>
          )}
          <button type="button" className={btn} onClick={() => void copyShare()}>Share / copy summary</button>
          <a className={chip} target="_blank" rel="noreferrer"
            href={`https://wa.me/?text=${encodeURIComponent(shareText)}`}>WhatsApp</a>
        </div>
      </div>
    </div>,
    document.body,
  )
}

function AuditTab() {
  const [entries, setEntries] = useState<AuditEntry[]>([])
  const [total, setTotal] = useState<number | null>(null)
  const [q, setQ] = useState('')
  const [action, setAction] = useState('')
  const [targetType, setTargetType] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [busy, setBusy] = useState(false)
  const [selected, setSelected] = useState<AuditEntry | null>(null)
  const PAGE = 50

  const load = useCallback(async (offset: number) => {
    const params = new URLSearchParams({ limit: String(PAGE), offset: String(offset) })
    if (q.trim()) params.set('q', q.trim())
    if (action.trim()) params.set('action', action.trim())
    if (targetType.trim()) params.set('targetType', targetType.trim())
    if (from) params.set('from', from)
    if (to) params.set('to', to)
    try {
      const d = await api<{ entries: AuditEntry[]; total: number }>(`/api/admin/audit-log?${params}`)
      setTotal(d.total)
      setEntries((prev) => (offset === 0 ? d.entries : [...prev, ...d.entries]))
    } catch (e) {
      // Fallback until registerAuditLogRoutes is wired in app.go: the
      // older endpoint only supports an exact-action filter.
      if ((e as { status?: number }).status !== 404) throw e
      const old = new URLSearchParams({ limit: String(PAGE) })
      if (action.trim()) old.set('action', action.trim())
      const d = await api<{ entries: AuditEntry[] }>(`/api/admin/platform/audit-log?${old}`)
      setTotal(null)
      setEntries(d.entries)
    }
  }, [q, action, targetType, from, to])
  useEffect(() => { load(0).catch(err) }, [load])

  const field = 'min-h-11 w-full rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800'
  return (
    <section className={card} aria-label="Admin audit log">
      <h2 className="font-extrabold text-slate-900 dark:text-white">
        Audit log{total !== null ? ` (${num(total)} matching)` : ''}
      </h2>
      <p className="mt-1 text-sm text-slate-500">Every recorded admin action, newest first. Tap an entry for its detail card (WAT + UTC).</p>
      <form className="mt-3 flex flex-wrap gap-2" onSubmit={(e) => { e.preventDefault(); setBusy(true); load(0).catch(err).finally(() => setBusy(false)) }}>
        <input aria-label="Search audit log" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search action, detail or admin…" className={`${field} min-w-0 flex-1`} />
        <input aria-label="Exact action filter" value={action} onChange={(e) => setAction(e.target.value)}
          placeholder="action e.g. user.banned" className={field} />
        <input aria-label="Target type filter" value={targetType} onChange={(e) => setTargetType(e.target.value)}
          placeholder="target e.g. user" className={field} />
        <label className="flex items-center gap-1 text-xs font-semibold text-slate-500">
          From <input aria-label="Audit log from date" type="date" value={from} onChange={(e) => setFrom(e.target.value)} className={field} />
        </label>
        <label className="flex items-center gap-1 text-xs font-semibold text-slate-500">
          To <input aria-label="Audit log to date" type="date" value={to} onChange={(e) => setTo(e.target.value)} className={field} />
        </label>
        <button className={btn} type="submit" disabled={busy}>Filter</button>
        {(q || action || targetType || from || to) && (
          <button className={btnGhost} type="button"
            onClick={() => { setQ(''); setAction(''); setTargetType(''); setFrom(''); setTo('') }}>Clear</button>
        )}
      </form>
      {entries.length === 0 ? <div className="mt-4"><EmptyState title="No audit entries match these filters." /></div> : (
        <ul className="mt-4 space-y-2">
          {entries.map((a) => (
            <li key={a.id}>
              <button type="button" onClick={() => setSelected(a)}
                aria-label={`View audit detail: ${pretty(a.action)} by ${a.adminName || `admin #${a.adminId}`}`}
                className="min-h-14 w-full touch-manipulation rounded-2xl bg-slate-50 px-4 py-3 text-left text-sm active:bg-slate-100 dark:bg-slate-800/60 dark:active:bg-slate-800">
                <b className="text-slate-900 dark:text-white">{pretty(a.action)}</b>{' '}
                <span className="text-slate-500">
                  by {a.adminName || `admin #${a.adminId}`}{a.adminUsername ? ` (@${a.adminUsername})` : ''}
                  {a.targetType ? ` · ${pretty(a.targetType)} #${a.targetId}` : ''} · {a.createdAt} UTC
                </span>
                {a.detail && <span className="block break-words text-slate-500">{a.detail}</span>}
                <span className="mt-1 block text-xs font-bold text-amber-700 dark:text-amber-400">Tap for detail ›</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      {selected && <AuditDetailSheet entry={selected} onClose={() => setSelected(null)} />}
      {total !== null && entries.length < total && (
        <button className={`${btnGhost} mt-4`} disabled={busy}
          onClick={() => { setBusy(true); load(entries.length).catch(err).finally(() => setBusy(false)) }}>
          Load more ({num(entries.length)} of {num(total)})
        </button>
      )}
    </section>
  )
}

export function AdminOpsDashboard() {
  const [data, setData] = useState<Dashboard | null>(null)
  const [tab, setTab] = useState<'overview' | 'escrow' | 'cashouts' | 'users' | 'disputes' | 'moderation' | 'flags' | 'audit'>('overview')
  const load = useCallback(async () => setData(await api<Dashboard>('/api/admin/dashboard')), [])
  useEffect(() => { load().catch(err) }, [load])
  const q = data?.queues ?? {}
  const tabs: [typeof tab, string][] = [
    ['overview', 'Overview'],
    ['escrow', `Escrow${q.disputesOpen ? ` (${q.disputesOpen} disputed)` : ''}`],
    ['cashouts', `Cash-outs${q.cashoutsPending ? ` (${q.cashoutsPending})` : ''}`],
    ['users', 'Users'],
    ['disputes', `Disputes${q.disputesOpen ? ` (${q.disputesOpen})` : ''}`],
    ['moderation', `Moderation${q.reportsOpen ? ` (${q.reportsOpen})` : ''}`],
    ['flags', `Flags${(q.abuseFlagsOpen ?? 0) + (q.referralsFlagged ?? 0) ? ` (${(q.abuseFlagsOpen ?? 0) + (q.referralsFlagged ?? 0)})` : ''}`],
    ['audit', 'Audit log'],
  ]
  return (
    <div className="mt-4">
      <nav aria-label="Admin sections" className="mb-4 flex gap-2 overflow-x-auto pb-1 sm:flex-wrap sm:overflow-visible">
        {tabs.map(([key, label]) => (
          <button key={key} aria-pressed={tab === key} onClick={() => setTab(key)}
            className={`min-h-11 shrink-0 whitespace-nowrap rounded-full px-4 py-2 text-sm font-bold ${tab === key ? 'bg-amber-700 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>{label}</button>
        ))}
        <button className={`${chip} shrink-0 whitespace-nowrap sm:ml-auto`} onClick={() => load().catch(err)}>↻ Refresh</button>
      </nav>
      {tab === 'overview' && (
        data ? (
          <div className="space-y-4">
            <MaintenanceCard />
            <section className={card} aria-label="Admin queues">
              <h2 className="font-extrabold text-slate-900 dark:text-white">Queues needing attention</h2>
              <div className="mt-3 grid grid-cols-2 gap-3 lg:grid-cols-3">
                <Stat label="Disputes open" value={num(q.disputesOpen)} />
                <Stat label="Cash-outs pending" value={num(q.cashoutsPending)} hint={`${num(q.cashoutsFlagged)} with risk flags`} />
                <Stat label="Reports open" value={num(q.reportsOpen)} hint={`${num(data.analytics.reportsActioned)} actioned of ${num(data.analytics.reportsTotal)}`} />
                <Stat label="Abuse flags open" value={num(q.abuseFlagsOpen)} />
                <Stat label="Referrals flagged" value={num(q.referralsFlagged)} />
                <Stat label="Feedback open" value={num(q.feedbackOpen)} />
              </div>
            </section>
            <section className={card} aria-label="Admin analytics">
              <h2 className="font-extrabold text-slate-900 dark:text-white">Analytics</h2>
              <div className="mt-3 grid grid-cols-2 gap-3 lg:grid-cols-3">
                <Stat label="Users" value={num(data.analytics.users)} hint={`${num(data.analytics.usersBanned)} banned`} />
                <Stat label="Signups (7d / 30d)" value={`${num(data.analytics.signups7d)} / ${num(data.analytics.signups30d)}`} />
                <Stat label="Contracts" value={num(data.analytics.contracts)} hint={`${num(data.analytics.contracts30d)} in the last 30 days`} />
              </div>
              <p className="mt-3 text-sm text-slate-500">
                Contracts by state: {Object.entries(data.contractsByState).map(([k, v]) => `${pretty(k)} ${num(v)}`).join(' · ') || 'none yet'}
              </p>
            </section>
            <section className={card} aria-label=" volume">
              <h2 className="font-extrabold text-slate-900 dark:text-white">Volume (Paystack payments)</h2>
              <div className="mt-3 grid grid-cols-2 gap-3 lg:grid-cols-3">
                <Stat label="Deposits (all time)" value={naira(data.volumeKobo.deposits ?? 0)} hint={`${naira(data.volumeKobo.deposits30d ?? 0)} in 30 days`} />
                <Stat label="Contract GMV" value={naira(data.volumeKobo.gmv ?? 0)} />
                <Stat label="Cash-outs paid" value={naira(data.volumeKobo.cashoutsPaid ?? 0)} hint={`${naira(data.volumeKobo.pendingCashout ?? 0)} pending`} />
                <Stat label="Platform fees" value={naira(data.volumeKobo.platformFees ?? 0)} />
                <Stat label="Held in escrow" value={naira(data.volumeKobo.escrow ?? 0)} />
              </div>
            </section>
          </div>
        ) : <ViewSkeleton label="Loading admin overview…" />
      )}
      {tab === 'escrow' && <EscrowAdmin />}
      {tab === 'cashouts' && <CashoutQueue />}
      {tab === 'users' && <UsersTab />}
      {tab === 'disputes' && <DisputesTab />}
      {tab === 'moderation' && <ModerationTab />}
      {tab === 'flags' && <FlagsTab />}
      {tab === 'audit' && <AuditTab />}
    </div>
  )
}
