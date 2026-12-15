import { Suspense, lazy, useCallback, useEffect, useRef, useState } from 'react'
import { ErrorBoundary, Skeleton, ViewSkeleton, api, btn, card, chip, input, toast } from './ui'
import { GuidedEmptyState, type FreelanceTarget } from './Onboarding'
import { ShareButtons } from './Share'
import { ReportBlockMenu, StepUpPrompt, stepUpReady } from './Trust'
import { useI18n } from './i18n'
import { SaveSearchForm, SavedSearchesPanel } from './Engage'

// All Market UI is a separate chunk, loaded when Freelance first opens
// (a static import of any Market export would defeat the split).
const ContestsTab = lazy(() => import('./Market').then((m) => ({ default: m.ContestsTab })))
const OffersTab = lazy(() => import('./Market').then((m) => ({ default: m.OffersTab })))
const MarketMoreTab = lazy(() => import('./Market').then((m) => ({ default: m.MarketMoreTab })))
const ServiceExtrasView = lazy(() => import('./Market').then((m) => ({ default: m.ServiceExtrasView })))
const ContractMarketTools = lazy(() => import('./Market').then((m) => ({ default: m.ContractMarketTools })))
const BadgesLine = lazy(() => import('./Market').then((m) => ({ default: m.BadgesLine })))
const FavoriteButton = lazy(() => import('./Market').then((m) => ({ default: m.FavoriteButton })))
const SendOfferButton = lazy(() => import('./Market').then((m) => ({ default: m.SendOfferButton })))
// Growth cards (referrals + push) are their own chunk too.
const CashoutQueue = lazy(() => import('./AdminOps').then((m) => ({ default: m.CashoutQueue })))
const ReferralCard = lazy(() => import('./Growth').then((m) => ({ default: m.ReferralCard })))
const PushSettingsCard = lazy(() => import('./Growth').then((m) => ({ default: m.PushSettingsCard })))

// Freelancing + test-mode wallet for KudiCircle. Original UI.
// All money is integer kobo from the API; displayed as ₦ with 2 decimals.

export type Me = { id: number; name: string; username: string; avatarUrl: string; isAdmin: boolean }

const idem = () => (crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}-${Math.random()}`)
export const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })

async function upload(file: File): Promise<string> {
  const form = new FormData()
  form.append('image', file)
  const res = await fetch('/api/upload', { method: 'POST', body: form })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error ?? 'Upload failed')
  return (data as { url: string }).url
}

function TestModeBanner() {
  return (
    <p className="mb-4 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-bold text-amber-700 dark:bg-amber-950 dark:text-amber-300">
      🧪 Test mode: no real money. Balances are for trying the platform only — never enter card or bank details.
    </p>
  )
}

function Stars({ avg, count }: { avg: number; count: number }) {
  if (!count) return <span className="text-xs text-slate-400">No ratings yet</span>
  return <span className="text-xs font-semibold text-amber-600">★ {avg.toFixed(1)} ({count} review{count === 1 ? '' : 's'})</span>
}

// --- types ---

type Fees = { commissionBps: number; depositBps: number; cashoutFlatKobo: number; featuredFlatKobo: number; featuredDays: number }
type WalletTx = { id: number; kind: string; amountKobo: number; feeKobo: number; balanceAfterKobo: number; contractId: number; memo: string; createdAt: string }
type Cashout = { id: number; userId: number; user?: string; amountKobo: number; feeKobo: number; status: string; reason: string; createdAt: string }
type MoneyGates = {
  emailVerified: boolean; accountAgeHours: number; cashoutEligible: boolean; cashoutBlockers: string[]
  depositHourCount: number; depositHourMax: number; depositHourKobo: number; depositHourMaxKobo: number
  cashoutDayCount: number; cashoutDayMax: number; cashoutDayKobo: number; cashoutDayMaxKobo: number
  pendingCashout: boolean
}
type Wallet = {
  availableKobo: number; escrowHeldKobo: number; escrowEarningKobo: number; pendingCashoutKobo: number
  fees: Fees; history: WalletTx[]; page: number; hasMore: boolean; cashouts: Cashout[]; gates?: MoneyGates
}
type PortfolioItem = { id?: number; title: string; description: string; imageUrl: string; linkUrl: string }
type Review = { id: number; reviewerId: number; reviewer: string; stars: number; body: string; createdAt: string }
type Freelancer = {
  userId: number; name: string; username: string; avatarUrl: string; online: boolean
  headline: string; about: string; skills: string[]; availability: string
  portfolio: PortfolioItem[]; ratingAvg: number; ratingCount: number; completedCount: number
  featured: boolean; reviews?: Review[]; services?: Service[]
}
type Service = {
  id: number; freelancerId: number; freelancer: string; username: string; avatarUrl: string
  title: string; description: string; skills: string[]; priceKobo: number; deliveryDays: number
  status: string; featured: boolean; featuredUntil: string; images: string[]
  ratingAvg: number; ratingCount: number
}
type Job = {
  id: number; clientId: number; client: string; username: string; title: string; description: string
  skills: string[]; budgetKobo: number; deadline: string; status: string; featured: boolean
  proposalCount: number; createdAt: string; myProposal?: Proposal; proposals?: Proposal[]
}
type Proposal = {
  id: number; jobId: number; freelancerId: number; freelancer: string; username: string
  message: string; priceKobo: number; deliveryDays: number; status: string
  ratingAvg: number; ratingCount: number
}
type Contract = {
  id: number; sourceType: string; jobId: number; clientId: number; client: string
  freelancerId: number; freelancer: string; title: string; amountKobo: number
  commissionBps: number; deliveryDays: number; status: string; deliveredAt: string
  resolution: string; createdAt: string; myReview: boolean; kind?: string; remainingKobo?: number; packageName?: string; revisions?: number
  deliveries?: { id: number; note: string; linkUrl: string; createdAt: string; files: { id: number; url: string; contentType: string }[] }[]
  statements?: { id: number; user: string; kind: string; body: string; createdAt: string }[]
  reviews?: Review[]
}

const err = (e: unknown) => toast(e instanceof Error ? e.message : 'Something went wrong', 'error')

// --- Wallet ---

export function WalletView({ me }: { me: Me }) {
  const { t } = useI18n()
  const [wallet, setWallet] = useState<Wallet | null>(null)
  const [page, setPage] = useState(1)
  const [depositAmt, setDepositAmt] = useState('')
  const [cashoutAmt, setCashoutAmt] = useState('')
  const [busy, setBusy] = useState(false)
  // Step-up (item 5): fresh TOTP code when 2FA is on, else password.
  const [totpEnabled, setTotpEnabled] = useState<boolean | null>(null)
  const [stepPassword, setStepPassword] = useState('')
  const [stepCode, setStepCode] = useState('')
  useEffect(() => {
    api<{ totpEnabled: boolean }>('/api/security/status')
      .then((st) => setTotpEnabled(st.totpEnabled))
      .catch(() => setTotpEnabled(false))
  }, [])
  const load = useCallback(async () => {
    setWallet(await api<Wallet>(`/api/wallet?page=${page}`))
  }, [page])
  useEffect(() => { load().catch(() => setWallet(null)) }, [load])
  if (!wallet) return <p className={card}>{t('wallet.loading')}</p>
  const dep = parseFloat(depositAmt) || 0
  const depFee = Math.floor(dep * 100 * wallet.fees.depositBps / 10000) / 100
  const cash = parseFloat(cashoutAmt) || 0
  return (
    <div>
      <h1 className="mb-4 text-2xl font-extrabold text-slate-900 dark:text-white">{t('wallet.wallet')}</h1>
      <TestModeBanner />
      <div className="grid gap-4 sm:grid-cols-3">
        <div className={card}><p className="text-xs font-semibold text-slate-500">{t('wallet.available')}</p>
          <p className="mt-1 text-2xl font-extrabold text-slate-900 dark:text-white">{naira(wallet.availableKobo)}</p></div>
        <div className={card}><p className="text-xs font-semibold text-slate-500">{t('wallet.heldEscrow')}</p>
          <p className="mt-1 text-2xl font-extrabold text-slate-900 dark:text-white">{naira(wallet.escrowHeldKobo)}</p>
          <p className="text-xs text-slate-500">Earning in escrow: {naira(wallet.escrowEarningKobo)}</p></div>
        <div className={card}><p className="text-xs font-semibold text-slate-500">{t('wallet.pendingCashouts')}</p>
          <p className="mt-1 text-2xl font-extrabold text-slate-900 dark:text-white">{naira(wallet.pendingCashoutKobo)}</p></div>
      </div>

      <div className={`${card} mt-4`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">{t('wallet.addTestMoney')}</h2>
        <p className="mt-1 text-sm text-slate-500">
          Fee {(wallet.fees.depositBps / 100).toFixed(2)}% · min ₦100 · max ₦100,000/day · at most 5 deposits and ₦50,000 per hour.
          {wallet.gates && <> Used this hour: {wallet.gates.depositHourCount}/{wallet.gates.depositHourMax} deposits, {naira(wallet.gates.depositHourKobo)}.</>}
          {dep > 0 && <> You add {naira(Math.round(dep * 100))}, fee {naira(Math.round(depFee * 100))}, you receive <b>{naira(Math.round((dep - depFee) * 100))}</b>.</>}
        </p>
        <div className="mt-3 flex flex-wrap gap-2">
          <input aria-label="Deposit amount in naira" inputMode="decimal" value={depositAmt}
            onChange={(e) => setDepositAmt(e.target.value)} placeholder={t('wallet.amount')} className="w-44 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <button disabled={busy || dep < 100} className={btn} onClick={async () => {
            setBusy(true)
            try {
              await api('/api/wallet/deposit', { method: 'POST', body: JSON.stringify({ amount: depositAmt }) }, idem())
              setDepositAmt(''); await load()
            } catch (e) { err(e) } finally { setBusy(false) }
          }}>{t('wallet.addTestMoney')}</button>
        </div>
      </div>

      <div className={`${card} mt-4`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">{t('wallet.cashOut')}</h2>
        <p className="mt-1 text-sm text-slate-500">
          Flat fee {naira(wallet.fees.cashoutFlatKobo)} · min ₦500 · admin approval required.
          {cash > 0 && <> You request {naira(Math.round(cash * 100))}, you receive <b>{naira(Math.round(cash * 100) - wallet.fees.cashoutFlatKobo)}</b> if approved.</>}
        </p>
        {wallet.gates && (
          <ul className="mt-2 space-y-1 text-sm" aria-label="Cash-out eligibility">
            <li>{wallet.gates.emailVerified ? '✅' : '⬜'} Email verified</li>
            <li>{wallet.gates.accountAgeHours >= 24 ? '✅' : '⬜'} Account at least 24 hours old ({wallet.gates.accountAgeHours.toFixed(1)}h)</li>
            <li>{wallet.gates.pendingCashout ? '⬜ A cash-out is already waiting for admin review' : '✅ No cash-out waiting for review'}</li>
            <li className="text-slate-500">Today: {wallet.gates.cashoutDayCount}/{wallet.gates.cashoutDayMax} requests · {naira(wallet.gates.cashoutDayKobo)} of {naira(wallet.gates.cashoutDayMaxKobo)} per 24h</li>
            {!wallet.gates.cashoutEligible && wallet.gates.cashoutBlockers.map((b) => (
              <li key={b} className="font-semibold text-amber-700 dark:text-amber-300">⚠ {b}</li>
            ))}
          </ul>
        )}
        <div className="mt-3">
          <StepUpPrompt totpEnabled={totpEnabled} password={stepPassword} setPassword={setStepPassword}
            code={stepCode} setCode={setStepCode} actionLabel="this cash-out" />
        </div>
        <div className="mt-3 flex flex-wrap gap-2">
          <input aria-label="Cash-out amount in naira" inputMode="decimal" value={cashoutAmt}
            onChange={(e) => setCashoutAmt(e.target.value)} placeholder={t('wallet.amount')} className="w-44 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <button disabled={busy || cash < 500 || !stepUpReady(totpEnabled, stepPassword, stepCode)} className={btn} onClick={async () => {
            setBusy(true)
            try {
              await api('/api/wallet/cashout', {
                method: 'POST',
                body: JSON.stringify({
                  amount: cashoutAmt,
                  password: totpEnabled ? undefined : stepPassword,
                  twoFactorCode: totpEnabled ? stepCode : undefined,
                }),
              }, idem())
              setCashoutAmt(''); setStepPassword(''); setStepCode(''); await load()
            } catch (e) { err(e) } finally { setBusy(false) }
          }}>{t('wallet.requestCashOut')}</button>
        </div>
        {wallet.cashouts.length > 0 && (
          <ul className="mt-4 space-y-2 text-sm">
            {wallet.cashouts.map((c) => (
              <li key={c.id} className="flex flex-wrap items-center gap-2">
                <span className="font-semibold">{naira(c.amountKobo)}</span>
                <span className="capitalize text-slate-500">{c.status}</span>
                {c.reason && <span className="text-slate-500">— {c.reason}</span>}
                <span className="text-xs text-slate-400">{c.createdAt} UTC</span>
                {c.status === 'pending' && (
                  <button className={chip} onClick={async () => {
                    try { await api(`/api/wallet/cashout/${c.id}/cancel`, { method: 'POST', body: '{}' }, idem()); await load() } catch (e) { err(e) }
                  }}>{t('wallet.cancel')}</button>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>

      <div className={`${card} mt-4`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">{t('wallet.history')}</h2>
        {wallet.history.length === 0 && <p className="mt-2 text-sm text-slate-500">{t('wallet.noTransactions')}</p>}
        <ul className="mt-3 space-y-2 text-sm">
          {wallet.history.map((t) => (
            <li key={t.id} className="flex flex-wrap items-baseline gap-x-3">
              <span className={`font-bold ${t.amountKobo >= 0 ? 'text-green-600' : 'text-red-500'}`}>
                {t.amountKobo >= 0 ? '+' : '−'}{naira(Math.abs(t.amountKobo))}
              </span>
              <span className="capitalize">{t.kind.replaceAll('_', ' ')}</span>
              {t.feeKobo > 0 && <span className="text-xs text-slate-500">fee {naira(t.feeKobo)}</span>}
              {t.contractId > 0 && <span className="text-xs text-slate-500">contract #{t.contractId}</span>}
              <span className="text-xs text-slate-400">balance {naira(t.balanceAfterKobo)} · {t.createdAt} UTC</span>
              {t.memo && <span className="block w-full text-xs text-slate-500">{t.memo}</span>}
            </li>
          ))}
        </ul>
        <div className="mt-4 flex gap-2">
          <button disabled={page <= 1} className={chip} onClick={() => setPage(page - 1)}>{t('wallet.newer')}</button>
          <button disabled={!wallet.hasMore} className={chip} onClick={() => setPage(page + 1)}>{t('wallet.older')}</button>
        </div>
      </div>
      <div className="mt-4 space-y-4">
        <ErrorBoundary><Suspense fallback={<Skeleton className="h-40 rounded-3xl" />}><ReferralCard /></Suspense></ErrorBoundary>
        <ErrorBoundary><Suspense fallback={<Skeleton className="h-40 rounded-3xl" />}><PushSettingsCard /></Suspense></ErrorBoundary>
      </div>
      {me.isAdmin && <AdminMoney />}
    </div>
  )
}

function AdminMoney() {
  const [platform, setPlatform] = useState<{ balanceKobo: number; escrowKobo: number; pendingCashoutKobo: number; paidOutKobo: number; feeTotalsKobo: Record<string, number>; fees: Fees } | null>(null)
  const [disputes, setDisputes] = useState<Contract[]>([])
  const [books, setBooks] = useState<{ ok: boolean; problems: string[] } | null>(null)
  const [feeForm, setFeeForm] = useState<Fees | null>(null)
  const load = useCallback(async () => {
    const [p, d] = await Promise.all([
      api<typeof platform>('/api/admin/platform-wallet'),
      api<Contract[]>('/api/admin/disputes'),
    ])
    setPlatform(p); setDisputes(d)
    if (p) setFeeForm(p.fees)
  }, [])
  useEffect(() => { load().catch(() => {}) }, [load])
  if (!platform) return null
  return (
    <div className={`${card} mt-4`}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">Admin · Platform wallet (test mode)</h2>
      <p className="mt-2 text-sm">
        Balance <b>{naira(platform.balanceKobo)}</b> · Escrow {naira(platform.escrowKobo)} ·
        Pending cash-outs {naira(platform.pendingCashoutKobo)} · Paid out {naira(platform.paidOutKobo)}
      </p>
      <p className="mt-1 text-sm text-slate-500">
        Fees earned: {Object.entries(platform.feeTotalsKobo).map(([k, v]) => `${k.replaceAll('_', ' ')} ${naira(v)}`).join(' · ') || 'none yet'}
      </p>
      <button className={`${chip} mt-3`} onClick={async () => {
        try { setBooks(await api('/api/admin/check-books')) } catch (e) { err(e) }
      }}>Check books</button>
      {books && <p className={`mt-2 text-sm font-semibold ${books.ok ? 'text-green-600' : 'text-red-500'}`}>
        {books.ok ? '✓ Ledger balances and stored balances match.' : '⚠ ' + books.problems.join('; ')}
      </p>}

      <div className="mt-5">
        <ErrorBoundary><Suspense fallback={<Skeleton className="h-40 rounded-3xl" />}><CashoutQueue /></Suspense></ErrorBoundary>
      </div>

      <h3 className="mt-5 font-bold text-slate-900 dark:text-white">Dispute queue ({disputes.length})</h3>
      {disputes.map((d) => <AdminDispute key={d.id} contract={d} reload={load} />)}

      {feeForm && (
        <div className="mt-5">
          <h3 className="font-bold text-slate-900 dark:text-white">Fee settings</h3>
          <div className="mt-2 grid gap-2 sm:grid-cols-2">
            {([
              ['commissionBps', 'Commission (basis points, 500 = 5%)'],
              ['depositBps', 'Deposit fee (basis points, 100 = 1%)'],
              ['cashoutFlatKobo', 'Cash-out flat fee (kobo)'],
              ['featuredFlatKobo', 'Featured flat fee (kobo)'],
              ['featuredDays', 'Featured days'],
            ] as [keyof Fees, string][]).map(([key, label]) => (
              <label key={key} className="text-xs font-semibold text-slate-500">{label}
                <input type="number" value={feeForm[key]} className={`${input} mt-1`}
                  onChange={(e) => setFeeForm({ ...feeForm, [key]: Number(e.target.value) })} />
              </label>
            ))}
          </div>
          <button className={`${btn} mt-3`} onClick={async () => {
            try { await api('/api/admin/fees', { method: 'PUT', body: JSON.stringify(feeForm) }); await load(); toast('Fees updated', 'success') } catch (e) { err(e) }
          }}>Save fees</button>
        </div>
      )}
    </div>
  )
}

function AdminDispute({ contract, reload }: { contract: Contract; reload: () => Promise<void> }) {
  const [outcome, setOutcome] = useState('split')
  const [percent, setPercent] = useState('50')
  const [reason, setReason] = useState('')
  return (
    <div className="mt-3 rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
      <p className="text-sm"><b>{contract.title}</b> · {naira(contract.amountKobo)} · {contract.client} → {contract.freelancer}</p>
      {contract.statements?.map((st) => (
        <p key={st.id} className="mt-1 text-sm text-slate-500"><b>{st.user}</b> ({st.kind.replaceAll('_', ' ')}): {st.body}</p>
      ))}
      <div className="mt-3 flex flex-wrap gap-2">
        <select aria-label="Outcome" value={outcome} onChange={(e) => setOutcome(e.target.value)}
          className="rounded-full border border-slate-300 px-4 py-2 text-sm dark:border-slate-700 dark:bg-slate-800">
          <option value="release">Release to freelancer</option>
          <option value="refund">Refund client</option>
          <option value="split">Split</option>
        </select>
        {outcome === 'split' && (
          <input aria-label="Freelancer percent" type="number" min="0" max="100" value={percent}
            onChange={(e) => setPercent(e.target.value)} className="w-28 rounded-full border border-slate-300 px-4 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
        )}
        <input aria-label="Resolution reason" value={reason} onChange={(e) => setReason(e.target.value)}
          placeholder="Written reason (required)" className="min-w-48 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
        <button className={btn} disabled={!reason.trim()} onClick={async () => {
          try {
            await api(`/api/admin/contracts/${contract.id}/resolve`, {
              method: 'POST',
              body: JSON.stringify({ outcome, freelancerBps: Math.round((parseFloat(percent) || 0) * 100), reason }),
            }, idem())
            await reload()
          } catch (e) { err(e) }
        }}>Resolve</button>
      </div>
    </div>
  )
}

// --- Freelance hub ---

export function FreelanceView({ me, goProfile, openChat, target, onTargetConsumed }: {
  me: Me; goProfile: (id: number) => void; openChat: (u: { id: number; name: string; username: string; avatarUrl: string }) => void
  target?: FreelanceTarget | null; onTargetConsumed?: () => void
}) {
  const { t } = useI18n()
  const [tab, setTab] = useState<'freelancers' | 'services' | 'jobs' | 'contests' | 'offers' | 'contracts' | 'more' | 'mine'>(target?.tab ?? 'freelancers')
  const [pendingJobId, setPendingJobId] = useState<number | undefined>(target?.jobId)
  const [pendingServiceId, setPendingServiceId] = useState<number | undefined>(target?.serviceId)
  // Checklist steps and /share/... deep links land here via `target`.
  useEffect(() => {
    if (!target) return
    setTab(target.tab)
    setPendingJobId(target.jobId)
    setPendingServiceId(target.serviceId)
    onTargetConsumed?.()
  }, [target, onTargetConsumed])
  return (
    <div>
      <h1 className="mb-4 text-2xl font-extrabold text-slate-900 dark:text-white">{t('nav.freelance')}</h1>
      <TestModeBanner />
      <div className="mb-5 flex flex-wrap gap-2">
        {([['freelancers', t('jobs.freelancers')], ['services', t('jobs.services')], ['jobs', t('jobs.jobs')], ['contests', t('jobs.contests')], ['offers', t('jobs.offers')], ['contracts', t('jobs.myContracts')], ['more', t('jobs.alertsAnalytics')], ['mine', t('jobs.myProfile')]] as const).map(([key, label]) => (
          <button key={key} onClick={() => setTab(key)} aria-pressed={tab === key} className={tab === key ? btn : chip}>{label}</button>
        ))}
      </div>
      {tab === 'freelancers' && <FreelancersTab goProfile={goProfile} me={me} goMine={() => setTab('mine')} />}
      {tab === 'services' && <ServicesTab me={me} goProfile={goProfile} focusServiceId={pendingServiceId} goMine={() => setTab('mine')} goJobs={() => setTab('jobs')} />}
      {tab === 'jobs' && <JobsTab me={me} goProfile={goProfile} openChat={openChat} goMine={() => setTab('mine')} openJobId={pendingJobId} />}
      {tab === 'contests' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading contests…" />}><ContestsTab me={me} /></Suspense></ErrorBoundary>}
      {tab === 'offers' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading offers…" />}><OffersTab me={me} /></Suspense></ErrorBoundary>}
      {tab === 'contracts' && <ContractsTab me={me} openChat={openChat} goJobs={() => setTab('jobs')} goServices={() => setTab('services')} />}
      {tab === 'more' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading alerts and analytics…" />}><MarketMoreTab me={me} /></Suspense></ErrorBoundary>}
      {tab === 'mine' && <MyFreelanceTab me={me} />}
    </div>
  )
}

function FreelancerCard({ f, goProfile, me }: { f: Freelancer; goProfile: (id: number) => void; me?: Me }) {
  return (
    <article className={card}>
      <div className="flex items-center gap-3">
        {f.avatarUrl
          ? <img loading="lazy" decoding="async" src={f.avatarUrl} alt="" width={48} height={48} className="h-12 w-12 rounded-full object-cover" />
          : <span className="grid h-12 w-12 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950">{f.name.charAt(0).toUpperCase()}</span>}
        <div className="min-w-0 flex-1">
          <button onClick={() => goProfile(f.userId)} className="block truncate font-extrabold text-slate-900 dark:text-white">
            {f.name}{f.featured && <span className="ml-2 rounded-full bg-amber-500 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}
          </button>
          <p className="truncate text-sm text-slate-500">{f.headline}</p>
          <p className="text-xs text-slate-500">@{f.username} · {f.availability}{f.online ? ' · online' : ''} · {f.completedCount} completed</p>
          <Stars avg={f.ratingAvg} count={f.ratingCount} />
          <ErrorBoundary fallback={null}><Suspense fallback={null}><BadgesLine userId={f.userId} /></Suspense></ErrorBoundary>
        </div>
      </div>
      {f.about && <p className="mt-3 break-words text-sm">{f.about}</p>}
      {f.skills.length > 0 && (
        <p className="mt-3 flex flex-wrap gap-1.5">
          {f.skills.map((sk) => <span key={sk} className="rounded-full bg-slate-100 px-2.5 py-1 text-xs font-semibold dark:bg-slate-800">{sk}</span>)}
        </p>
      )}
      {f.portfolio.length > 0 && (
        <div className="mt-3 grid grid-cols-3 gap-2">
          {f.portfolio.slice(0, 6).map((p, i) => (
            <div key={i} className="min-w-0">
              {p.imageUrl && <img loading="lazy" decoding="async" src={p.imageUrl} alt={p.title ? `Portfolio: ${p.title}` : 'Portfolio image'} width={320} height={160} className="h-20 w-full rounded-2xl object-cover" />}
              <p className="mt-1 truncate text-xs font-semibold">{p.linkUrl
                ? <a href={p.linkUrl} target="_blank" rel="noreferrer" className="text-amber-600 underline">{p.title}</a>
                : p.title}</p>
            </div>
          ))}
        </div>
      )}
      <div className="mt-3">
        <ShareButtons path={`/share/profile/${f.username || f.userId}`} label={`Share ${f.name}'s profile`}
          text={`${f.name} — ${f.headline} on KudiCircle:`} />
      </div>
      {me && me.id !== f.userId && (
        <div className="mt-3 flex flex-wrap gap-2">
          <ErrorBoundary fallback={null}>
            <Suspense fallback={<Skeleton className="h-11 w-28 rounded-full" />}>
              <FavoriteButton freelancerId={f.userId} />
              <SendOfferButton freelancerId={f.userId} freelancerName={f.name} />
              <ReportBlockMenu targetType="user" targetId={f.userId} ownerId={f.userId} meId={me.id} ownerName={f.name} />
            </Suspense>
          </ErrorBoundary>
        </div>
      )}
      {f.reviews && f.reviews.length > 0 && (
        <ul className="mt-3 space-y-1 text-sm">
          {f.reviews.slice(0, 3).map((r) => (
            <li key={r.id}><span className="font-semibold text-amber-600">{'★'.repeat(r.stars)}</span> {r.body} <span className="text-xs text-slate-400">— {r.reviewer}</span></li>
          ))}
        </ul>
      )}
    </article>
  )
}

function FreelancersTab({ goProfile, me, goMine }: { goProfile: (id: number) => void; me: Me; goMine: () => void }) {
  const [recommended, setRecommended] = useState<Freelancer[]>([])
  const [list, setList] = useState<Freelancer[]>([])
  const [q, setQ] = useState('')
  const [skill, setSkill] = useState('')
  const load = useCallback(async () => {
    const [rec, all] = await Promise.all([
      api<Freelancer[]>('/api/freelancers/recommended'),
      api<Freelancer[]>(`/api/freelancers?q=${encodeURIComponent(q)}&skill=${encodeURIComponent(skill)}`),
    ])
    setRecommended(rec); setList(all)
  }, [q, skill])
  useEffect(() => { load().catch(() => {}) }, [load])
  return (
    <div>
      {recommended.length > 0 && (
        <>
          <h2 className="mb-3 text-lg font-extrabold text-slate-900 dark:text-white">⭐ Recommended freelancers</h2>
          <p className="mb-3 text-xs text-slate-500">Top active profiles by completed contracts, ratings, and recent activity. Featured first.</p>
          <div className="mb-6 grid gap-4 sm:grid-cols-2">
            {recommended.map((f) => <FreelancerCard key={f.userId} f={f} goProfile={goProfile} me={me} />)}
          </div>
        </>
      )}
      <h2 className="mb-3 text-lg font-extrabold text-slate-900 dark:text-white">All freelancers</h2>
      <div className="mb-4 flex flex-wrap gap-2">
        <input aria-label="Search freelancers" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search keyword…" className="min-w-44 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        <input aria-label="Filter by skill" value={skill} onChange={(e) => setSkill(e.target.value)}
          placeholder="Exact skill (e.g. React)" className="w-48 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        {list.length === 0 && (
          <div className="sm:col-span-2">
            <GuidedEmptyState icon="🧑🏾‍💻" title={q || skill ? 'No freelancers match that search' : 'No freelancers here yet'}
              hint={q || skill ? 'Try a different keyword or skill.' : 'Be the first: create your freelancer profile and clients can hire you.'}
              actions={q || skill
                ? [{ label: 'Clear search', primary: true, onClick: () => { setQ(''); setSkill('') } }]
                : [{ label: 'Create my freelancer profile', primary: true, onClick: goMine }]} />
          </div>
        )}
        {list.map((f) => <FreelancerCard key={f.userId} f={f} goProfile={goProfile} me={me} />)}
      </div>
    </div>
  )
}

function ServicesTab({ me, goProfile, focusServiceId, goMine, goJobs }: { me: Me; goProfile: (id: number) => void; focusServiceId?: number; goMine: () => void; goJobs: () => void }) {
  const [services, setServices] = useState<Service[]>([])
  const [q, setQ] = useState('')
  const [busy, setBusy] = useState(0)
  const load = useCallback(async () => {
    setServices(await api<Service[]>(`/api/services?q=${encodeURIComponent(q)}`))
  }, [q])
  useEffect(() => { load().catch(() => setServices([])) }, [load])
  // Arrived via a shared /share/services/{id} link: scroll to that card.
  useEffect(() => {
    if (!focusServiceId || services.length === 0) return
    document.getElementById(`service-${focusServiceId}`)
      ?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }, [focusServiceId, services])
  return (
    <div>
      <input aria-label="Search services" value={q} onChange={(e) => setQ(e.target.value)}
        placeholder="Search services…" className="mb-4 w-full rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
      <div className="grid gap-4 sm:grid-cols-2">
        {services.length === 0 && (
          <div className="sm:col-span-2">
            <GuidedEmptyState icon="🛠️" title={q ? 'No services match that search' : 'No services listed yet'}
              hint={q ? 'Try a different keyword.' : 'List what you offer with a price and delivery time — or browse open jobs and apply instead.'}
              actions={q
                ? [{ label: 'Clear search', primary: true, onClick: () => setQ('') }]
                : [
                    { label: '🛠️ List my service', primary: true, onClick: goMine },
                    { label: '💼 Browse jobs', onClick: goJobs },
                  ]} />
          </div>
        )}
        {services.map((sv) => (
          <article key={sv.id} id={`service-${sv.id}`}
            className={`${card} ${focusServiceId === sv.id ? 'ring-2 ring-amber-500' : ''}`}>
            {sv.images[0] && <img loading="lazy" decoding="async" src={sv.images[0]} alt={`Photo for ${sv.title}`} width={640} height={320} className="mb-3 h-40 w-full rounded-2xl object-cover" />}
            <p className="text-xl font-extrabold text-slate-900 dark:text-white">{naira(sv.priceKobo)}
              {sv.featured && <span className="ml-2 rounded-full bg-amber-500 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}</p>
            <h3 className="mt-1 font-bold text-slate-900 dark:text-white">{sv.title}</h3>
            <p className="mt-1 text-sm">{sv.description}</p>
            <p className="mt-2 text-xs text-slate-500">{sv.deliveryDays}-day delivery · {sv.skills.join(', ')}</p>
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <button onClick={() => goProfile(sv.freelancerId)} className="text-sm font-semibold">{sv.freelancer}</button>
              <Stars avg={sv.ratingAvg} count={sv.ratingCount} />
              <ReportBlockMenu targetType="service" targetId={sv.id} ownerId={sv.freelancerId} meId={me.id} ownerName={sv.freelancer} onBlocked={() => void load()} />
              {sv.freelancerId !== me.id && (
                <button disabled={busy === sv.id} className={`${btn} ml-auto`} onClick={async () => {
                  if (!confirm(`Hire for ${naira(sv.priceKobo)}? The amount moves to escrow (test mode) until you release it.`)) return
                  setBusy(sv.id)
                  try {
                    await api(`/api/services/${sv.id}/hire`, { method: 'POST', body: '{}' }, idem())
                    toast('Hired! Funds are in escrow. See My contracts.', 'success')
                  } catch (e) { err(e) } finally { setBusy(0) }
                }}>Hire</button>
              )}
            </div>
            <div className="mt-3">
              <ShareButtons path={`/share/services/${sv.id}`} label="Share this service"
                text={`🛠️ ${sv.title} — ${naira(sv.priceKobo)} by ${sv.freelancer} on KudiCircle:`} />
            </div>
            <ErrorBoundary fallback={null}><Suspense fallback={null}><ServiceExtrasView serviceId={sv.id} isOwner={sv.freelancerId === me.id} canHire={sv.freelancerId !== me.id} basePrice={sv.priceKobo} /></Suspense></ErrorBoundary>
          </article>
        ))}
      </div>
    </div>
  )
}

function JobsTab({ me, goProfile, openChat, goMine, openJobId }: {
  me: Me; goProfile: (id: number) => void; goMine: () => void; openJobId?: number
  openChat: (u: { id: number; name: string; username: string; avatarUrl: string }) => void
}) {
  const { t } = useI18n()
  const [savedReload, setSavedReload] = useState(0)
  const [jobs, setJobs] = useState<Job[]>([])
  const [mine, setMine] = useState<Job[]>([])
  const [q, setQ] = useState('')
  const [form, setForm] = useState({ title: '', description: '', skills: '', budget: '', deadline: '' })
  const [openJob, setOpenJob] = useState<Job | null>(null)
  const [openingId, setOpeningId] = useState<number | null>(null)
  const load = useCallback(async () => {
    const [all, my] = await Promise.all([
      api<Job[]>(`/api/jobs?q=${encodeURIComponent(q)}`),
      api<Job[]>('/api/jobs?mine=1'),
    ])
    setJobs(all); setMine(my)
  }, [q])
  useEffect(() => { load().catch(() => {}) }, [load])
  const open = useCallback(async (id: number) => { setOpeningId(id); try { setOpenJob(await api<Job>(`/api/jobs/${id}`)) } catch (e) { err(e) } finally { setOpeningId(null) } }, [])
  // Arrived via a shared /share/jobs/{id} link: open that job once.
  const openedDeepLink = useRef(0)
  useEffect(() => {
    if (openJobId && openedDeepLink.current !== openJobId) {
      openedDeepLink.current = openJobId
      void open(openJobId)
    }
  }, [openJobId, open])
  return (
    <div>
      <div className={`${card} mb-5`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">{t('jobs.postJob')}</h2>
        <input aria-label="Job title" value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} placeholder={t('jobs.jobTitle')} className={`${input} mt-3`} />
        <textarea aria-label="Job description" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} placeholder={t('jobs.describeWork')} rows={3} className={`${input} mt-2`} />
        <div className="mt-2 flex flex-wrap gap-2">
          <input aria-label="Skills" value={form.skills} onChange={(e) => setForm({ ...form, skills: e.target.value })} placeholder={t('jobs.skills')} className="min-w-44 flex-1 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <input aria-label="Budget in naira" inputMode="decimal" value={form.budget} onChange={(e) => setForm({ ...form, budget: e.target.value })} placeholder={t('jobs.budget')} className="w-36 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <input aria-label="Deadline" type="date" value={form.deadline} onChange={(e) => setForm({ ...form, deadline: e.target.value })} className="rounded-2xl border border-slate-300 px-4 py-2.5 dark:border-slate-700 dark:bg-slate-800" />
        </div>
        <button disabled={!form.title.trim() || !form.budget} className={`${btn} mt-3`} onClick={async () => {
          try {
            await api('/api/jobs', {
              method: 'POST',
              body: JSON.stringify({ title: form.title, description: form.description, skills: form.skills.split(',').map((s) => s.trim()).filter(Boolean), budget: form.budget, deadline: form.deadline }),
            })
            setForm({ title: '', description: '', skills: '', budget: '', deadline: '' }); await load()
          } catch (e) { err(e) }
        }}>{t('jobs.postJobBtn')}</button>
      </div>

      {mine.length > 0 && (
        <>
          <h2 className="mb-3 text-lg font-extrabold text-slate-900 dark:text-white">{t('jobs.myJobs')}</h2>
          <div className="mb-6 space-y-3">
            {mine.map((j) => (
              <article key={j.id} className={card}>
                <p className="font-bold text-slate-900 dark:text-white">{j.title}
                  {j.featured && <span className="ml-2 rounded-full bg-amber-500 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}</p>
                <p className="text-sm text-slate-500">{naira(j.budgetKobo)} · {j.status} · {j.proposalCount} proposals</p>
                <div className="mt-2 flex flex-wrap gap-2">
                  <button className={chip} disabled={openingId === j.id} onClick={() => open(j.id)}>{openingId === j.id ? t('jobs.opening') : t('jobs.viewProposals')}</button>
                  {j.status === 'open' && <button className={chip} onClick={async () => {
                    try { await api(`/api/jobs/${j.id}/feature`, { method: 'POST', body: '{}' }, idem()); await load() } catch (e) { err(e) }
                  }}>⭐ Feature (₦1,000 / 7 days)</button>}
                  {j.status !== 'filled' && <button className={chip} onClick={async () => {
                    try {
                      await api(`/api/jobs/${j.id}`, { method: 'PATCH', body: JSON.stringify({ status: j.status === 'open' ? 'closed' : 'open' }) })
                      await load()
                    } catch (e) { err(e) }
                  }}>{j.status === 'open' ? 'Close' : 'Reopen'}</button>}
                </div>
                {j.status === 'open' && (
                  <div className="mt-3">
                    <ShareButtons path={`/share/jobs/${j.id}`} label="Share my job"
                      text={`💼 I posted a job on KudiCircle: ${j.title} — budget ${naira(j.budgetKobo)}. Apply here:`} />
                  </div>
                )}
              </article>
            ))}
          </div>
        </>
      )}

      <h2 className="mb-3 text-lg font-extrabold text-slate-900 dark:text-white">{t('jobs.openJobs')}</h2>
      <input aria-label="Search jobs" value={q} onChange={(e) => setQ(e.target.value)} placeholder={t('jobs.searchJobs')}
        className="mb-4 w-full rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
      <SaveSearchForm keyword={q} onSaved={() => setSavedReload((n) => n + 1)} />
      <SavedSearchesPanel reloadKey={savedReload} />
      <div className="space-y-3">
        {jobs.length === 0 && (
          <GuidedEmptyState icon="💼" title={q ? 'No open jobs match that search' : 'No open jobs right now'}
            hint={q ? 'Try a different keyword.' : 'Post a job for the work you need done, or list a service so clients come to you.'}
            actions={q
              ? [{ label: 'Clear search', primary: true, onClick: () => setQ('') }]
              : [
                  { label: '📝 Post a job', primary: true, onClick: () => document.querySelector<HTMLInputElement>('[aria-label="Job title"]')?.focus() },
                  { label: '🛠️ List a service', onClick: goMine },
                ]} />
        )}
        {jobs.map((j) => (
          <article key={j.id} className={card}>
            <p className="text-lg font-extrabold text-slate-900 dark:text-white">{naira(j.budgetKobo)}
              {j.featured && <span className="ml-2 rounded-full bg-amber-500 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}</p>
            <h3 className="mt-1 font-bold text-slate-900 dark:text-white">{j.title}</h3>
            <p className="mt-1 text-sm">{j.description}</p>
            <p className="mt-2 text-xs text-slate-500">{j.skills.join(', ')}{j.deadline ? ` · deadline ${j.deadline}` : ''} · {j.proposalCount} proposals</p>
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <button onClick={() => goProfile(j.clientId)} className="text-sm font-semibold">{j.client}</button>
              <ReportBlockMenu targetType="job" targetId={j.id} ownerId={j.clientId} meId={me.id} ownerName={j.client} onBlocked={() => void load()} />
              <button className={`${btn} ml-auto`} disabled={openingId === j.id} onClick={() => open(j.id)}>{openingId === j.id ? t('jobs.opening') : j.clientId === me.id ? t('jobs.viewProposals') : j.myProposal ? t('jobs.yourProposal') : t('jobs.apply')}</button>
            </div>
            <div className="mt-3">
              <ShareButtons path={`/share/jobs/${j.id}`} label="Share this job"
                text={`💼 ${j.title} — budget ${naira(j.budgetKobo)} on KudiCircle. Apply here:`} />
            </div>
          </article>
        ))}
      </div>
      {openJob && <JobDetail me={me} job={openJob} close={() => setOpenJob(null)} reload={async () => { await load(); await open(openJob.id) }} openChat={openChat} goMine={() => { setOpenJob(null); goMine() }} />}
    </div>
  )
}

function JobDetail({ me, job, close, reload, openChat, goMine }: {
  me: Me; job: Job; close: () => void; reload: () => Promise<void>; goMine: () => void
  openChat: (u: { id: number; name: string; username: string; avatarUrl: string }) => void
}) {
  const [form, setForm] = useState({
    message: job.myProposal?.message ?? '',
    price: job.myProposal ? String(job.myProposal.priceKobo / 100) : '',
    deliveryDays: job.myProposal?.deliveryDays ?? 3,
  })
  const isOwner = job.clientId === me.id
  const [sending, setSending] = useState(false)
  const [hasProfile, setHasProfile] = useState<boolean | null>(null)
  useEffect(() => { if (!isOwner) api(`/api/freelancers/${me.id}`).then(() => setHasProfile(true)).catch(() => setHasProfile(false)) }, [me.id, isOwner])
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') close() }
    document.addEventListener('keydown', onKey)
    document.body.style.overflow = 'hidden'
    return () => { document.removeEventListener('keydown', onKey); document.body.style.overflow = '' }
  }, [close])
  return (
    <div className="fixed inset-0 z-50 flex items-end justify-center bg-black/60 p-0 sm:items-center sm:p-4" role="dialog" aria-modal="true" aria-label={job.title} onClick={close}>
    <div className="max-h-[92dvh] w-full max-w-2xl overflow-y-auto rounded-t-3xl bg-white p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] shadow-xl dark:bg-slate-900 sm:rounded-3xl" onClick={(e) => e.stopPropagation()}>
      <div className="flex items-start justify-between gap-3">
        <div>
          <h3 className="text-lg font-extrabold text-slate-900 dark:text-white">{job.title}</h3>
          <p className="text-sm text-slate-500">{naira(job.budgetKobo)} · {job.status} · by {job.client}</p>
        </div>
        <span className="flex items-center gap-2">
          <ReportBlockMenu targetType="job" targetId={job.id} ownerId={job.clientId} meId={me.id} ownerName={job.client} />
          <button className={chip} onClick={close}>Close</button>
        </span>
      </div>
      <p className="mt-2 text-sm">{job.description}</p>
      {job.status === 'open' && (
        <div className="mt-3">
          <ShareButtons path={`/share/jobs/${job.id}`} label="Share this job"
            text={`💼 ${job.title} — budget ${naira(job.budgetKobo)} on KudiCircle. Apply here:`} />
        </div>
      )}
      {!isOwner && job.status === 'open' && (
        <div className="mt-4">
          <h4 className="font-bold text-slate-900 dark:text-white">{job.myProposal ? 'Your proposal' : 'Send a proposal'}</h4>
          {hasProfile === false && !job.myProposal && (
            <div className="mt-2 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
              <p>You need a freelancer profile before you can apply.</p>
              <button className={`${btn} mt-2`} onClick={goMine}>Create my freelancer profile</button>
            </div>
          )}
          {job.myProposal && job.myProposal.status !== 'pending'
            ? <p className="mt-1 text-sm capitalize text-slate-500">Status: {job.myProposal.status}</p>
            : <>
              <textarea aria-label="Proposal message" value={form.message} onChange={(e) => setForm({ ...form, message: e.target.value })}
                placeholder="Why you, and how you'll do it…" rows={3} className={`${input} mt-2`} />
              <div className="mt-2 flex flex-wrap gap-2">
                <input aria-label="Your price in naira" inputMode="decimal" value={form.price}
                  onChange={(e) => setForm({ ...form, price: e.target.value })} placeholder="Your price (₦)"
                  className="w-40 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
                <input aria-label="Delivery days" type="number" min="1" max="90" value={form.deliveryDays}
                  onChange={(e) => setForm({ ...form, deliveryDays: Number(e.target.value) })}
                  className="w-32 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
              </div>
              <div className="mt-3 flex flex-wrap gap-2">
                <button className={btn} disabled={!form.price || sending} onClick={async () => {
                  setSending(true)
                  try {
                    if (job.myProposal) {
                      await api(`/api/proposals/${job.myProposal.id}`, { method: 'PATCH', body: JSON.stringify(form) })
                      toast('Proposal updated', 'success')
                    } else {
                      await api(`/api/jobs/${job.id}/proposals`, { method: 'POST', body: JSON.stringify(form) })
                      toast('Proposal sent!', 'success')
                    }
                    await reload()
                  } catch (e) { err(e) } finally { setSending(false) }
                }}>{sending ? 'Sending…' : job.myProposal ? 'Update proposal' : 'Send proposal'}</button>
                {job.myProposal && (
                  <button className={chip} onClick={async () => {
                    try { await api(`/api/proposals/${job.myProposal!.id}`, { method: 'PATCH', body: JSON.stringify({ status: 'withdrawn' }) }); await reload() } catch (e) { err(e) }
                  }}>Withdraw</button>
                )}
              </div>
            </>}
        </div>
      )}
      {isOwner && job.status === 'open' && <InviteForm jobId={job.id} />}
      {isOwner && (
        <div className="mt-4 space-y-3">
          <h4 className="font-bold text-slate-900 dark:text-white">Proposals ({job.proposals?.length ?? 0})</h4>
          {(job.proposals ?? []).map((p) => (
            <div key={p.id} className="rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
              <p className="text-sm"><b>{p.freelancer}</b> · {naira(p.priceKobo)} · {p.deliveryDays} days · <span className="capitalize">{p.status}</span></p>
              <Stars avg={p.ratingAvg} count={p.ratingCount} />
              <p className="mt-1 text-sm">{p.message}</p>
              {p.status === 'pending' && job.status === 'open' && (
                <div className="mt-2 flex gap-2">
                  <button className={btn} onClick={async () => {
                    if (!confirm(`Hire ${p.freelancer} for ${naira(p.priceKobo)}? Funds move to escrow (test mode).`)) return
                    try { await api(`/api/proposals/${p.id}/hire`, { method: 'POST', body: '{}' }, idem()); await reload() } catch (e) { err(e) }
                  }}>Hire</button>
                  <button className={chip} onClick={() => openChat({ id: p.freelancerId, name: p.freelancer, username: p.username, avatarUrl: '' })}>Message</button>
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
    </div>
  )
}

function InviteForm({ jobId }: { jobId: number }) {
  const [freelancerId, setFreelancerId] = useState('')
  const [message, setMessage] = useState('')
  return (
    <div className="mt-4 rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
      <p className="font-bold text-slate-900 dark:text-white">✉️ Invite a freelancer</p>
      <div className="mt-2 flex flex-wrap gap-2">
        <input aria-label="Freelancer user ID" inputMode="numeric" value={freelancerId}
          onChange={(e) => setFreelancerId(e.target.value)} placeholder="Freelancer user ID" className="w-44 rounded-2xl border border-slate-300 px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
        <input aria-label="Invite message" value={message} onChange={(e) => setMessage(e.target.value)}
          placeholder="Message (optional)" className="min-w-44 flex-1 rounded-2xl border border-slate-300 px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
        <button className={btn} disabled={!freelancerId} onClick={async () => {
          try {
            await api(`/api/jobs/${jobId}/invite`, { method: 'POST', body: JSON.stringify({ freelancerId: Number(freelancerId), message }) })
            toast('Invite sent!', 'success'); setFreelancerId(''); setMessage('')
          } catch (e) { err(e) }
        }}>Invite</button>
      </div>
      <p className="mt-1 text-xs text-slate-500">Find IDs on freelancer profiles; shortlisted freelancers are in Alerts & analytics.</p>
    </div>
  )
}

function ContractsTab({ me, openChat, goJobs, goServices }: {
  me: Me; openChat: (u: { id: number; name: string; username: string; avatarUrl: string }) => void
  goJobs: () => void; goServices: () => void
}) {
  const [contracts, setContracts] = useState<Contract[]>([])
  const [openId, setOpenId] = useState<number | null>(null)
  const [detail, setDetail] = useState<Contract | null>(null)
  const load = useCallback(async () => { setContracts(await api<Contract[]>('/api/contracts')) }, [])
  useEffect(() => { load().catch(() => setContracts([])) }, [load])
  const open = async (id: number) => {
    setOpenId(id)
    try { setDetail(await api<Contract>(`/api/contracts/${id}`)) } catch (e) { err(e) }
  }
  const refresh = async () => { await load(); if (openId) await open(openId) }
  return (
    <div className="space-y-3">
      {contracts.length === 0 && (
        <GuidedEmptyState icon="🤝" title="No contracts yet"
          hint="Contracts start when you hire a service or a client accepts your proposal. Money sits in test-mode escrow until work is delivered."
          actions={[
            { label: '💼 Apply to a job', primary: true, onClick: goJobs },
            { label: '🛠️ Browse services', onClick: goServices },
          ]} />
      )}
      {contracts.map((c) => (
        <article key={c.id} className={card}>
          <div className="flex flex-wrap items-center gap-2">
            <div className="min-w-0 flex-1">
              <p className="truncate font-bold text-slate-900 dark:text-white">{c.title}</p>
              <p className="text-xs text-slate-500">
                {naira(c.amountKobo)} · <span className="capitalize">{c.status.replaceAll('_', ' ')}</span> ·
                {c.clientId === me.id ? ` freelancer: ${c.freelancer}` : ` client: ${c.client}`}
              </p>
            </div>
            <button className={chip} onClick={() => (openId === c.id ? (setOpenId(null), setDetail(null)) : open(c.id))}>
              {openId === c.id ? 'Hide' : 'Open'}
            </button>
          </div>
          {openId === c.id && detail && <ContractDetail me={me} contract={detail} refresh={refresh} openChat={openChat} />}
        </article>
      ))}
    </div>
  )
}

function ContractDetail({ me, contract: c, refresh, openChat }: {
  me: Me; contract: Contract; refresh: () => Promise<void>
  openChat: (u: { id: number; name: string; username: string; avatarUrl: string }) => void
}) {
  const [note, setNote] = useState('')
  const [link, setLink] = useState('')
  const [files, setFiles] = useState<File[]>([])
  const [statement, setStatement] = useState('')
  const [stars, setStars] = useState(5)
  const [reviewBody, setReviewBody] = useState('')
  const isClient = c.clientId === me.id
  const other = isClient
    ? { id: c.freelancerId, name: c.freelancer, username: '', avatarUrl: '' }
    : { id: c.clientId, name: c.client, username: '', avatarUrl: '' }
  const act = async (fn: () => Promise<unknown>) => { try { await fn(); await refresh() } catch (e) { err(e) } }
  const canAskAdmin = !isClient && c.status === 'delivered' && c.deliveredAt &&
    Date.now() - new Date(c.deliveredAt.replace(' ', 'T') + 'Z').getTime() >= 72 * 3600 * 1000
  return (
    <div className="mt-4 border-t border-slate-200 pt-4 dark:border-slate-800">
      <p className="text-sm text-slate-500">
        Escrow {naira(c.amountKobo)} · commission {(c.commissionBps / 100).toFixed(2)}% on release ·
        freelancer receives {naira(c.amountKobo - Math.floor(c.amountKobo * c.commissionBps / 10000))}
      </p>
      {c.resolution && <p className="mt-1 text-sm"><b>Resolution:</b> {c.resolution}</p>}
      {c.deliveries?.map((d) => (
        <div key={d.id} className="mt-3 rounded-2xl bg-slate-50 p-4 dark:bg-slate-800">
          <p className="text-sm"><b>Delivery</b> · {d.createdAt} UTC</p>
          {d.note && <p className="mt-1 text-sm">{d.note}</p>}
          {d.linkUrl && <a href={d.linkUrl} target="_blank" rel="noreferrer" className="text-sm font-semibold text-amber-600 underline">{d.linkUrl}</a>}
          <div className="mt-2 flex flex-wrap gap-2">
            {d.files.map((f) => (
              <a key={f.id} href={f.url} target="_blank" rel="noreferrer">
                <img loading="lazy" decoding="async" src={f.url} alt="Delivery file" width={96} height={96} className="h-24 w-24 rounded-2xl object-cover" />
              </a>
            ))}
          </div>
        </div>
      ))}
      {c.statements?.map((st) => (
        <p key={st.id} className="mt-2 text-sm text-slate-500"><b>{st.user}</b> ({st.kind.replaceAll('_', ' ')}): {st.body}</p>
      ))}

      <div className="mt-4 flex flex-wrap gap-2">
        <button className={chip} onClick={() => openChat(other)}>💬 Message {other.name}</button>
        {!isClient && c.status === 'pending_acceptance' && <>
          <button className={btn} onClick={() => act(() => api(`/api/contracts/${c.id}/accept`, { method: 'POST', body: '{}' }))}>Accept order</button>
          <button className={chip} onClick={() => act(() => api(`/api/contracts/${c.id}/decline`, { method: 'POST', body: '{}' }, idem()))}>Decline (refund)</button>
        </>}
        {isClient && c.status === 'pending_acceptance' && (
          <button className={chip} onClick={() => act(() => api(`/api/contracts/${c.id}/cancel`, { method: 'POST', body: '{}' }, idem()))}>Cancel (full refund)</button>
        )}
        {!isClient && c.status === 'in_progress' && (
          <button className={chip} onClick={() => {
            if (confirm('Cancel this contract? The client gets a full refund.'))
              act(() => api(`/api/contracts/${c.id}/cancel`, { method: 'POST', body: '{}' }, idem()))
          }}>Cancel contract (refund client)</button>
        )}
        {isClient && c.status === 'delivered' && (
          <button className={btn} onClick={() => {
            if (confirm('Approve and release escrow to the freelancer?'))
              act(() => api(`/api/contracts/${c.id}/release`, { method: 'POST', body: '{}' }, idem()))
          }}>Approve & release</button>
        )}
        {canAskAdmin && (
          <button className={chip} onClick={() => act(() => api(`/api/contracts/${c.id}/ask-admin`, { method: 'POST', body: '{}' }))}>
            Ask admin to decide
          </button>
        )}
      </div>

      {!isClient && c.status === 'in_progress' && (
        <div className="mt-4">
          <h4 className="font-bold text-slate-900 dark:text-white">Deliver work</h4>
          <textarea aria-label="Delivery note" value={note} onChange={(e) => setNote(e.target.value)}
            placeholder="Delivery note…" rows={2} className={`${input} mt-2`} />
          <input aria-label="Delivery link" value={link} onChange={(e) => setLink(e.target.value)}
            placeholder="Link (https://…)" className={`${input} mt-2`} />
          <input aria-label="Delivery images" type="file" multiple accept="image/jpeg,image/png,image/gif,image/webp"
            className="mt-2 text-sm" onChange={(e) => setFiles(Array.from(e.target.files ?? []).slice(0, 3))} />
          <p className="text-xs text-slate-500">Up to 3 images. Delivery files are private to you and the client.</p>
          <button className={`${btn} mt-2`} onClick={() => act(async () => {
            const form = new FormData()
            form.append('note', note); form.append('linkUrl', link)
            files.forEach((f) => form.append('files', f))
            const res = await fetch(`/api/contracts/${c.id}/deliver`, { method: 'POST', body: form })
            if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error ?? 'Delivery failed')
          })}>Mark delivered</button>
        </div>
      )}

      {isClient && c.status === 'delivered' && (
        <div className="mt-4 flex flex-wrap gap-2">
          <input aria-label="Changes requested" value={statement} onChange={(e) => setStatement(e.target.value)}
            placeholder="Changes needed…" className="min-w-48 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
          <button className={chip} disabled={!statement.trim()} onClick={() =>
            act(() => api(`/api/contracts/${c.id}/request-changes`, { method: 'POST', body: JSON.stringify({ note: statement }) }))}>
            Request changes
          </button>
        </div>
      )}

      {((isClient && (c.status === 'in_progress' || c.status === 'delivered')) ||
        (!isClient && c.status === 'in_progress')) && (
        <div className="mt-4 flex flex-wrap gap-2">
          <input aria-label="Dispute reason" value={statement} onChange={(e) => setStatement(e.target.value)}
            placeholder="Dispute reason…" className="min-w-48 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
          <button className="rounded-full bg-red-100 px-4 py-1.5 text-sm font-semibold text-red-600 dark:bg-red-950"
            disabled={!statement.trim()} onClick={() => {
              if (confirm('Open a dispute? Escrow stays frozen until an admin resolves it.'))
                act(() => api(`/api/contracts/${c.id}/dispute`, { method: 'POST', body: JSON.stringify({ reason: statement }) }))
            }}>Open dispute</button>
        </div>
      )}

      {c.status === 'disputed' && (
        <div className="mt-4 flex flex-wrap gap-2">
          <input aria-label="Dispute statement" value={statement} onChange={(e) => setStatement(e.target.value)}
            placeholder="Add your statement…" className="min-w-48 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
          <button className={chip} disabled={!statement.trim()} onClick={() =>
            act(() => api(`/api/contracts/${c.id}/statement`, { method: 'POST', body: JSON.stringify({ body: statement }) }))}>
            Add statement
          </button>
        </div>
      )}

      {(c.status === 'completed' || c.status === 'resolved') && !c.myReview && (
        <div className="mt-4">
          <h4 className="font-bold text-slate-900 dark:text-white">Rate {other.name}</h4>
          <div className="mt-2 flex gap-1" role="radiogroup" aria-label="Stars">
            {[1, 2, 3, 4, 5].map((n) => (
              <button key={n} onClick={() => setStars(n)} aria-label={`${n} stars`}
                className={`text-2xl ${n <= stars ? 'text-amber-500' : 'text-slate-300'}`}>★</button>
            ))}
          </div>
          <textarea aria-label="Review" value={reviewBody} onChange={(e) => setReviewBody(e.target.value)}
            placeholder="How was working together?" rows={2} className={`${input} mt-2`} />
          <button className={`${btn} mt-2`} onClick={() =>
            act(() => api(`/api/contracts/${c.id}/review`, { method: 'POST', body: JSON.stringify({ stars, body: reviewBody }) }))}>
            Submit review
          </button>
        </div>
      )}
      <ErrorBoundary fallback={null}><Suspense fallback={null}><ContractMarketTools me={me} contract={c} refresh={refresh} /></Suspense></ErrorBoundary>
      {c.reviews?.map((r) => (
        <p key={r.id} className="mt-2 text-sm">
          <span className="font-semibold text-amber-600">{'★'.repeat(r.stars)}</span> {r.body}
          <span className="text-xs text-slate-400"> — {r.reviewer}</span>
        </p>
      ))}
    </div>
  )
}

function MyFreelanceTab({ me }: { me: Me }) {
  const [profile, setProfile] = useState<Freelancer | null>(null)
  const [loaded, setLoaded] = useState(false)
  const [form, setForm] = useState({ headline: '', about: '', skills: '', availability: 'available' })
  const [portfolio, setPortfolio] = useState<PortfolioItem[]>([])
  const [services, setServices] = useState<Service[]>([])
  const [svc, setSvc] = useState({ title: '', description: '', skills: '', price: '', deliveryDays: 3, status: 'active', images: [] as string[] })
  const [editingSvc, setEditingSvc] = useState<number | null>(null)
  const fileRef = useRef<HTMLInputElement>(null)
  const load = useCallback(async () => {
    try {
      const f = await api<Freelancer>(`/api/freelancers/${me.id}`)
      setProfile(f)
      setForm({ headline: f.headline, about: f.about, skills: f.skills.join(', '), availability: f.availability })
      setPortfolio(f.portfolio)
    } catch { setProfile(null) }
    setLoaded(true)
    setServices(await api<Service[]>('/api/services?mine=1').catch(() => []))
  }, [me.id])
  useEffect(() => { load() }, [load])
  if (!loaded) return <p className={card}>Loading…</p>
  return (
    <div>
      <div className={card}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">
          {profile ? 'Your freelancer profile' : 'Become a freelancer'}
        </h2>
        {profile && <p className="mt-1 text-sm"><Stars avg={profile.ratingAvg} count={profile.ratingCount} /> · {profile.completedCount} completed contracts</p>}
        <input aria-label="Headline" value={form.headline} onChange={(e) => setForm({ ...form, headline: e.target.value })}
          placeholder="Headline (e.g. React developer for startups)" maxLength={100} className={`${input} mt-3`} />
        <textarea aria-label="About" value={form.about} onChange={(e) => setForm({ ...form, about: e.target.value })}
          placeholder="About you…" rows={3} className={`${input} mt-2`} />
        <div className="mt-2 flex flex-wrap gap-2">
          <input aria-label="Skills" value={form.skills} onChange={(e) => setForm({ ...form, skills: e.target.value })}
            placeholder="Skills (comma separated, max 10)" className="min-w-44 flex-1 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <select aria-label="Availability" value={form.availability} onChange={(e) => setForm({ ...form, availability: e.target.value })}
            className="rounded-2xl border border-slate-300 px-4 py-2.5 capitalize dark:border-slate-700 dark:bg-slate-800">
            <option value="available">Available</option><option value="busy">Busy</option><option value="unavailable">Unavailable</option>
          </select>
        </div>
        <h3 className="mt-4 font-bold text-slate-900 dark:text-white">Portfolio (max 12)</h3>
        {portfolio.map((p, i) => (
          <div key={i} className="mt-2 flex flex-wrap gap-2">
            <input aria-label="Portfolio title" value={p.title} placeholder="Title"
              onChange={(e) => setPortfolio(portfolio.map((x, j) => j === i ? { ...x, title: e.target.value } : x))}
              className="min-w-36 flex-1 rounded-2xl border border-slate-300 px-4 py-2 outline-none dark:border-slate-700 dark:bg-slate-800" />
            <input aria-label="Portfolio link" value={p.linkUrl} placeholder="https://…"
              onChange={(e) => setPortfolio(portfolio.map((x, j) => j === i ? { ...x, linkUrl: e.target.value } : x))}
              className="min-w-36 flex-1 rounded-2xl border border-slate-300 px-4 py-2 outline-none dark:border-slate-700 dark:bg-slate-800" />
            {p.imageUrl && <img loading="lazy" decoding="async" src={p.imageUrl} alt="" width={40} height={40} className="h-10 w-10 rounded-xl object-cover" />}
            <button className={chip} onClick={() => setPortfolio(portfolio.filter((_, j) => j !== i))}>Remove</button>
          </div>
        ))}
        <div className="mt-3 flex flex-wrap gap-2">
          <button className={chip} disabled={portfolio.length >= 12}
            onClick={() => setPortfolio([...portfolio, { title: '', description: '', imageUrl: '', linkUrl: '' }])}>+ Portfolio item</button>
          <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
            onChange={async (e) => {
              const f = e.target.files?.[0]
              if (!f) return
              try {
                const url = await upload(f)
                setPortfolio((prev) => {
                  const next = [...prev]
                  const idx = next.findIndex((p) => !p.imageUrl)
                  if (idx >= 0) next[idx] = { ...next[idx], imageUrl: url }
                  else if (next.length < 12) next.push({ title: 'Work sample', description: '', imageUrl: url, linkUrl: '' })
                  return next
                })
              } catch (err2) { err(err2) }
            }} />
          <button className={chip} onClick={() => fileRef.current?.click()}>📷 Portfolio image</button>
        </div>
        <div className="mt-4 flex flex-wrap gap-2">
          <button className={btn} disabled={!form.headline.trim()} onClick={async () => {
            try {
              await api('/api/me/freelancer', {
                method: 'PUT',
                body: JSON.stringify({ ...form, skills: form.skills.split(',').map((s) => s.trim()).filter(Boolean), portfolio }),
              })
              await load(); toast('Freelancer profile saved', 'success')
            } catch (e) { err(e) }
          }}>Save profile</button>
          {profile && <button className="text-sm font-semibold text-red-500" onClick={async () => {
            if (!confirm('Remove your freelancer profile? Services will be paused.')) return
            try { await api('/api/me/freelancer', { method: 'DELETE' }); await load() } catch (e) { err(e) }
          }}>Remove profile</button>}
        </div>
      </div>

      <div className={`${card} mt-4`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">{editingSvc ? 'Edit service' : 'Create a service'}</h2>
        {!profile && <p className="mt-1 text-sm text-slate-500">Save a freelancer profile first.</p>}
        <input aria-label="Service title" value={svc.title} onChange={(e) => setSvc({ ...svc, title: e.target.value })}
          placeholder="Service title" maxLength={100} className={`${input} mt-3`} />
        <textarea aria-label="Service description" value={svc.description} onChange={(e) => setSvc({ ...svc, description: e.target.value })}
          placeholder="What the client gets…" rows={3} className={`${input} mt-2`} />
        <div className="mt-2 flex flex-wrap gap-2">
          <input aria-label="Service skills" value={svc.skills} onChange={(e) => setSvc({ ...svc, skills: e.target.value })}
            placeholder="Skills (comma separated)" className="min-w-40 flex-1 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none dark:border-slate-700 dark:bg-slate-800" />
          <input aria-label="Service price in naira" inputMode="decimal" value={svc.price} onChange={(e) => setSvc({ ...svc, price: e.target.value })}
            placeholder="Price (₦500–₦1,000,000)" className="w-48 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none dark:border-slate-700 dark:bg-slate-800" />
          <input aria-label="Delivery days" type="number" min="1" max="90" value={svc.deliveryDays}
            onChange={(e) => setSvc({ ...svc, deliveryDays: Number(e.target.value) })}
            className="w-32 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none dark:border-slate-700 dark:bg-slate-800" />
          <select aria-label="Service status" value={svc.status} onChange={(e) => setSvc({ ...svc, status: e.target.value })}
            className="rounded-2xl border border-slate-300 px-4 py-2.5 capitalize dark:border-slate-700 dark:bg-slate-800">
            <option value="active">Active</option><option value="paused">Paused</option>
          </select>
        </div>
        <div className="mt-3 flex flex-wrap items-center gap-2">
          {svc.images.map((img) => <img loading="lazy" decoding="async" key={img} src={img} alt="Service photo" width={64} height={64} className="h-16 w-16 rounded-2xl object-cover" />)}
          <label className={`${chip} cursor-pointer`}>📷 Images (max 3)
            <input type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
              onChange={async (e) => {
                const f = e.target.files?.[0]
                if (!f || svc.images.length >= 3) return
                try { setSvc({ ...svc, images: [...svc.images, await upload(f)] }) } catch (err2) { err(err2) }
              }} />
          </label>
          {svc.images.length > 0 && <button className={chip} onClick={() => setSvc({ ...svc, images: [] })}>Clear images</button>}
        </div>
        <div className="mt-3 flex flex-wrap gap-2">
          <button className={btn} disabled={!profile || !svc.title.trim() || !svc.price} onClick={async () => {
            const payload = { ...svc, skills: svc.skills.split(',').map((s) => s.trim()).filter(Boolean) }
            try {
              if (editingSvc) await api(`/api/services/${editingSvc}`, { method: 'PATCH', body: JSON.stringify(payload) })
              else await api('/api/services', { method: 'POST', body: JSON.stringify(payload) })
              setSvc({ title: '', description: '', skills: '', price: '', deliveryDays: 3, status: 'active', images: [] })
              setEditingSvc(null); await load()
            } catch (e) { err(e) }
          }}>{editingSvc ? 'Save service' : 'Publish service'}</button>
          {editingSvc && <button className={chip} onClick={() => {
            setEditingSvc(null)
            setSvc({ title: '', description: '', skills: '', price: '', deliveryDays: 3, status: 'active', images: [] })
          }}>Cancel edit</button>}
        </div>
        <div className="mt-5 space-y-3">
          {services.length === 0 && (
            <p className="text-sm text-slate-500">
              No services yet — publish your first one above, then share it on WhatsApp to get clients.
            </p>
          )}
          {services.map((sv) => (
            <div key={sv.id} className="flex flex-wrap items-center gap-2 text-sm">
              <span className="min-w-0 flex-1">
                <b>{sv.title}</b> · {naira(sv.priceKobo)} · {sv.status}
                {sv.featured && <span className="ml-2 rounded-full bg-amber-500 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}
              </span>
              <button className={chip} onClick={() => {
                setEditingSvc(sv.id)
                setSvc({ title: sv.title, description: sv.description, skills: sv.skills.join(', '), price: String(sv.priceKobo / 100), deliveryDays: sv.deliveryDays, status: sv.status, images: sv.images })
              }}>Edit</button>
              {sv.status === 'active' && (
                <button className={chip} onClick={async () => {
                  try { await api(`/api/services/${sv.id}/feature`, { method: 'POST', body: '{}' }, idem()); await load() } catch (e) { err(e) }
                }}>⭐ Feature (₦1,000 / 7 days)</button>
              )}
              {sv.status === 'active' && (
                <span className="w-full">
                  <ShareButtons path={`/share/services/${sv.id}`} label="Share my service"
                    text={`🛠️ ${sv.title} — ${naira(sv.priceKobo)} on KudiCircle. Hire me here:`} />
                </span>
              )}
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}
