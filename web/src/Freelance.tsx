import { Suspense, lazy, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ErrorBoundary, InfiniteSentinel, Skeleton, UserPicker, ViewSkeleton, api, btn, card, chip, input, responsiveImg, smallBtn, toast, useInfiniteList, type PickerUser } from './ui'
import { GuidedEmptyState, type FreelanceTarget } from './Onboarding'
import { ShareButtons } from './Share'
import { ReportBlockMenu, StepUpPrompt, stepUpReady } from './Trust'
import { isStepUpCancelled, useStepUp } from './StepUp'
import { useI18n } from './i18n'
import { SaveSearchForm, SavedSearchesPanel } from './Engage'
import { budgetBucket, track } from './analytics'
import { VideoPicker, VideoPlayer } from './Video'
import { DisputeEvidence } from './Autopilot'
import { TranslateButton } from './Translate'

// All Market UI is a separate chunk, loaded when Freelance first opens
// (a static import of any Market export would defeat the split).
// Named loaders double as tab-hover/touch prefetchers (item 2).
const loadMarket = () => import('./Market')
const loadAdminOps = () => import('./AdminOps')
const loadGrowth = () => import('./Growth')
const ContestsTab = lazy(() => loadMarket().then((m) => ({ default: m.ContestsTab })))
const OffersTab = lazy(() => loadMarket().then((m) => ({ default: m.OffersTab })))
const MarketMoreTab = lazy(() => loadMarket().then((m) => ({ default: m.MarketMoreTab })))
const ServiceExtrasView = lazy(() => loadMarket().then((m) => ({ default: m.ServiceExtrasView })))
const ContractMarketTools = lazy(() => loadMarket().then((m) => ({ default: m.ContractMarketTools })))
const BadgesLine = lazy(() => loadMarket().then((m) => ({ default: m.BadgesLine })))
const FavoriteButton = lazy(() => loadMarket().then((m) => ({ default: m.FavoriteButton })))
const SendOfferButton = lazy(() => loadMarket().then((m) => ({ default: m.SendOfferButton })))
// Growth cards (referrals + push) are their own chunk too.
const CashoutQueue = lazy(() => loadAdminOps().then((m) => ({ default: m.CashoutQueue })))
const ReferralCard = lazy(() => loadGrowth().then((m) => ({ default: m.ReferralCard })))
const PushSettingsCard = lazy(() => loadGrowth().then((m) => ({ default: m.PushSettingsCard })))

// Freelancing +  wallet for KudiCircle. Original UI.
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
      💳 Contract escrow payments via Paystack. Card details go only on Paystack checkout; payout bank details go only in Wallet → Cash out.
    </p>
  )
}

function Stars({ avg, count }: { avg: number; count: number }) {
  if (!count) return <span className="text-xs text-slate-500">No ratings yet</span>
  return <span className="text-xs font-semibold text-amber-700">★ {avg.toFixed(1)} ({count} review{count === 1 ? '' : 's'})</span>
}

// --- types ---

type Fees = { commissionBps: number; depositBps: number; cashoutFlatKobo: number; featuredFlatKobo: number; featuredDays: number }
type WalletTx = { id: number; kind: string; amountKobo: number; feeKobo: number; balanceAfterKobo: number; contractId: number; memo: string; createdAt: string; reference?: string }
type Cashout = { id: number; userId: number; user?: string; amountKobo: number; feeKobo: number; status: string; reason: string; createdAt: string; bankName?: string; accountLast4?: string; transferStatus?: string }
type BankAccount = { bankCode: string; bankName: string; accountName: string; maskedNumber: string; verified: boolean; updatedAt: string }
type MoneyGates = {
  emailVerified: boolean; accountAgeHours: number; cashoutEligible: boolean; cashoutBlockers: string[]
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
  videoUrl: string; videoPosterUrl: string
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

const err = (e: unknown) => { if (!isStepUpCancelled(e)) toast(e instanceof Error ? e.message : 'Something went wrong', 'error') }

// --- Wallet ---
//
//  wallet. Money logic is unchanged by the redesign: same
// endpoints, idempotency keys, validation thresholds, fee previews and
// step-up (password / fresh TOTP) flow as before. The only extra read
// is GET /api/contracts, used solely to list active escrow holds; if it
// fails the section falls back to the wallet's own escrow totals.

type WalletIconName =
  | 'deposit' | 'cashout' | 'history' | 'lock' | 'unlock' | 'clock'
  | 'check' | 'alert' | 'percent' | 'star' | 'gift' | 'refund'
  | 'wallet' | 'shield' | 'in' | 'out' | 'x'

const WALLET_ICONS: Record<WalletIconName, ReactNode> = {
  deposit: <path d="M12 3v11m0 0 4.5-4.5M12 14 7.5 9.5M4 19h16" />,
  cashout: <path d="M12 14V3m0 0L7.5 7.5M12 3l4.5 4.5M4 19h16" />,
  history: <><path d="M6 3h12v18l-2-1.5L14 21l-2-1.5L10 21l-2-1.5L6 21z" /><path d="M9 8h6M9 12h6" /></>,
  lock: <><rect x="5" y="11" width="14" height="9" rx="2" /><path d="M8 11V8a4 4 0 0 1 8 0v3" /></>,
  unlock: <><rect x="5" y="11" width="14" height="9" rx="2" /><path d="M8 11V8a4 4 0 0 1 7.8-1.3" /></>,
  clock: <><circle cx="12" cy="12" r="8.5" /><path d="M12 7.5V12l3 2" /></>,
  check: <path d="m5 12.5 4.5 4.5L19 7.5" />,
  alert: <><path d="M12 4 2.8 20h18.4z" /><path d="M12 10v4M12 17.2h.01" /></>,
  percent: <><path d="M19 5 5 19" /><circle cx="7.5" cy="7.5" r="2.5" /><circle cx="16.5" cy="16.5" r="2.5" /></>,
  star: <path d="m12 3.5 2.6 5.3 5.9.9-4.3 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8L3.5 9.7l5.9-.9z" />,
  gift: <><path d="M4 11h16v9a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1zM4 7h16v4H4zM12 7v14" /><path d="M12 7a3 3 0 1 1 3-3c0 2-3 3-3 3zm0 0a3 3 0 1 0-3-3c0 2 3 3 3 3z" /></>,
  refund: <><path d="M3 12a9 9 0 1 0 2.6-6.4L3 8" /><path d="M3 3v5h5" /></>,
  wallet: <><path d="M5 6V5a2 2 0 0 1 2-2h11v3" /><rect x="3" y="6" width="18" height="13" rx="3" /><circle cx="16.5" cy="12.5" r="1" fill="currentColor" stroke="none" /></>,
  shield: <><path d="M12 3l7 3v5c0 4.5-3 8.2-7 10-4-1.8-7-5.5-7-10V6z" /><path d="m9 11.5 2.2 2.2L15.5 9.5" /></>,
  in: <path d="M17 7 7 17m0 0h6M7 17v-6" />,
  out: <path d="M7 17 17 7m0 0h-6m6 0v6" />,
  x: <path d="M6 6l12 12M18 6 6 18" />,
}

function WalletIcon({ name, className = 'h-5 w-5' }: { name: WalletIconName; className?: string }) {
  return (
    <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={className}>
      {WALLET_ICONS[name]}
    </svg>
  )
}

/** Icon + chip label + tint for a ledger entry, from its kind string. */
function txMeta(kind: string, amountKobo: number): { icon: WalletIconName; label: string; tint: string } {
  const k = kind.toLowerCase()
  if (k.includes('refund')) return { icon: 'refund', label: 'Refund', tint: 'bg-emerald-50 text-emerald-600 dark:bg-emerald-950 dark:text-emerald-300' }
  if (k.includes('deposit')) return { icon: 'deposit', label: 'Deposit', tint: 'bg-emerald-50 text-emerald-600 dark:bg-emerald-950 dark:text-emerald-300' }
  if (k.includes('cashout') || k.includes('cash_out') || k.includes('withdraw')) return { icon: 'cashout', label: 'Cash-out', tint: 'bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300' }
  if (k.includes('escrow') && (k.includes('release') || k.includes('payout') || k.includes('paid'))) return { icon: 'unlock', label: 'Escrow release', tint: 'bg-emerald-50 text-emerald-600 dark:bg-emerald-950 dark:text-emerald-300' }
  if (k.includes('escrow') || k.includes('hold')) return { icon: 'lock', label: 'Escrow', tint: 'bg-orange-50 text-orange-600 dark:bg-orange-950 dark:text-orange-300' }
  if (k.includes('commission') || k.includes('fee')) return { icon: 'percent', label: 'Fee', tint: 'bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-300' }
  if (k.includes('featured')) return { icon: 'star', label: 'Featured', tint: 'bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300' }
  if (k.includes('referral') || k.includes('bonus') || k.includes('reward')) return { icon: 'gift', label: 'Reward', tint: 'bg-emerald-50 text-emerald-600 dark:bg-emerald-950 dark:text-emerald-300' }
  if (k.includes('contest') || k.includes('prize')) return { icon: 'star', label: 'Contest', tint: 'bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300' }
  return amountKobo >= 0
    ? { icon: 'in', label: 'Money in', tint: 'bg-emerald-50 text-emerald-600 dark:bg-emerald-950 dark:text-emerald-300' }
    : { icon: 'out', label: 'Money out', tint: 'bg-rose-50 text-rose-500 dark:bg-rose-950 dark:text-rose-300' }
}

/** Coloured status pill for cash-out requests and contract holds. */
function statusChipClass(status: string): string {
  const s = status.toLowerCase()
  if (s === 'pending' || s === 'pending_acceptance' || s === 'delivered') return 'bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200'
  if (s === 'approved' || s === 'paid' || s === 'completed' || s === 'in_progress') return 'bg-emerald-100 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-200'
  if (s === 'rejected' || s === 'disputed') return 'bg-rose-100 text-rose-700 dark:bg-rose-950 dark:text-rose-200'
  return 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300'
}

const prettyStatus = (status: string) => status.replaceAll('_', ' ')

/** API timestamps are UTC ("YYYY-MM-DD HH:MM:SS"); show them local. */
function formatTxDate(value: string): string {
  const iso = value.includes('T') ? value : value.replace(' ', 'T') + 'Z'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return `${value} UTC`
  return d.toLocaleString(undefined, { day: 'numeric', month: 'short', year: 'numeric', hour: 'numeric', minute: '2-digit' })
}

const ACTIVE_ESCROW_STATUSES = ['pending_acceptance', 'in_progress', 'delivered', 'disputed']

// --- Transaction detail card (tap a history row) ---
// Mobile bottom-sheet (centred dialog on sm+), portalled to body so
// animated ancestors cannot trap it. Shows amount/type/fee/balance
// after/date/KC-TXN ref/status, contract parties for escrow rows, and
// a QR to the public verify page. Share via ShareButtons (WhatsApp /
// copy link / native share); Print opens a clean receipt document.

type TxDetail = {
  reference: string; kind: string; grossKobo: number; feeKobo: number
  memo: string; createdAt: string; status: string; testMode: boolean
  myAmountKobo?: number; myBalanceAfterKobo?: number
  contractId: number; contractTitle?: string; contractStatus?: string
  clientName?: string; freelancerName?: string; verifyUrl?: string
}

function printTxReceipt(tx: WalletTx, detail: TxDetail | null) {
  const esc = (v: string) => v.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string))
  const amount = detail?.myAmountKobo ?? tx.amountKobo
  const balance = detail?.myBalanceAfterKobo ?? tx.balanceAfterKobo
  const verifyUrl = detail?.verifyUrl ?? (tx.reference ? `${window.location.origin}/verify/transaction/${tx.reference}` : '')
  const rows: [string, string][] = [
    ['Type', prettyStatus(tx.kind)],
    ['Amount', `${amount >= 0 ? '+' : '−'}${naira(Math.abs(amount))}`],
    ['Fee', naira(detail?.feeKobo ?? tx.feeKobo)],
    ['Balance after', naira(balance)],
    ['Status', detail?.status ?? 'completed'],
    ['Date', formatTxDate(tx.createdAt)],
  ]
  if (tx.reference) rows.push(['Reference', tx.reference])
  if (detail?.contractTitle) rows.push(['Contract', `#${detail.contractId} · ${detail.contractTitle}`])
  if (detail?.clientName) rows.push(['Client', detail.clientName])
  if (detail?.freelancerName) rows.push(['Freelancer', detail.freelancerName])
  if (tx.memo) rows.push(['Memo', tx.memo])
  const qrImg = tx.reference
    ? `<img src="${window.location.origin}/api/me/transactions/${encodeURIComponent(tx.reference)}/qr.svg" alt="QR code to verify this transaction" width="112" height="112">`
    : ''
  const doc = `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">
<title>KudiCircle transaction ${esc(tx.reference ?? '')}</title>
<style>
body{font-family:system-ui,sans-serif;margin:0;padding:24px;color:#14181f}
main{max-width:26rem;margin:0 auto;border:1px solid #e2e5ea;border-radius:16px;padding:20px}
h1{font-size:1.15rem;margin:0 0 4px}.sub{color:#5a6270;font-size:.85rem;margin:0 0 14px}
dl{display:grid;grid-template-columns:auto 1fr;gap:.5rem 1rem;margin:0}
dt{color:#5a6270}dd{margin:0;font-weight:600;word-break:break-word;text-align:right}
.qr{text-align:center;margin-top:16px}.qr p{color:#5a6270;font-size:.8rem;word-break:break-all}
@media print{body{padding:0}@page{margin:14mm}main{border:none}}
</style></head><body><main>
<h1>KudiCircle transaction receipt</h1>
<p class="sub">Verify this receipt on KudiCircle.</p>
<dl>${rows.map(([k, v]) => `<dt>${esc(k)}</dt><dd>${esc(v)}</dd>`).join('')}</dl>
${qrImg ? `<div class="qr">${qrImg}<p>Scan to verify<br>${esc(verifyUrl)}</p></div>` : ''}
</main>
<script>(function(){var done=false;function go(){if(done)return;done=true;window.print()}
var img=document.querySelector('img');if(img&&!img.complete){img.onload=go;img.onerror=go;setTimeout(go,1500)}else{setTimeout(go,100)}})()</` + `script>
</body></html>`
  const win = window.open('', '_blank')
  if (!win) { toast('Allow pop-ups to print the receipt', 'error'); return }
  win.document.write(doc)
  win.document.close()
}

function TxDetailSheet({ tx, onClose }: { tx: WalletTx; onClose: () => void }) {
  const [detail, setDetail] = useState<TxDetail | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('keydown', onKey)
    document.body.style.overflow = 'hidden'
    return () => { document.removeEventListener('keydown', onKey); document.body.style.overflow = '' }
  }, [onClose])
  useEffect(() => {
    if (!tx.reference) return
    let live = true
    api<TxDetail>(`/api/me/transactions/${encodeURIComponent(tx.reference)}`)
      .then((d) => { if (live) setDetail(d) })
      .catch(() => { if (live) setFailed(true) })
    return () => { live = false }
  }, [tx.reference])

  const meta = txMeta(tx.kind, tx.amountKobo)
  const amount = detail?.myAmountKobo ?? tx.amountKobo
  const balance = detail?.myBalanceAfterKobo ?? tx.balanceAfterKobo
  const verifyUrl = detail?.verifyUrl ?? (tx.reference ? `${window.location.origin}/verify/transaction/${tx.reference}` : '')
  const row = 'flex items-baseline justify-between gap-4 py-2 text-sm'
  const label = 'shrink-0 text-slate-500'
  const value = 'min-w-0 break-words text-right font-semibold text-slate-900 dark:text-white'

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-end justify-center bg-black/60 sm:items-center sm:p-4"
      role="dialog" aria-modal="true" aria-label={`Transaction ${tx.reference ?? prettyStatus(tx.kind)}`} onClick={onClose}>
      <div className="sheet-in max-h-[92dvh] w-full max-w-md overflow-y-auto overscroll-contain rounded-t-3xl bg-white p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] shadow-xl dark:bg-slate-900 sm:rounded-3xl"
        onClick={(e) => e.stopPropagation()}>
        <div className="mx-auto mb-3 h-1.5 w-12 rounded-full bg-slate-200 dark:bg-slate-700 sm:hidden" aria-hidden="true" />
        <div className="flex items-start gap-3">
          <span aria-hidden="true" className={`grid h-12 w-12 shrink-0 place-items-center rounded-full ${meta.tint}`}>
            <WalletIcon name={meta.icon} className="h-6 w-6" />
          </span>
          <div className="min-w-0 flex-1">
            <h3 className="truncate text-lg font-extrabold capitalize text-slate-900 dark:text-white">{prettyStatus(tx.kind)}</h3>
            <p className="text-sm text-slate-500">{meta.label} · {detail?.status ?? 'completed'} · </p>
          </div>
          <button type="button" className={chip} onClick={onClose} aria-label="Close transaction details">Close</button>
        </div>

        <p className={`mt-4 text-center text-3xl font-extrabold tabular-nums ${amount >= 0 ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-500 dark:text-rose-400'}`}>
          {amount >= 0 ? '+' : '−'}{naira(Math.abs(amount))}
        </p>

        <dl className="mt-3 divide-y divide-slate-100 dark:divide-slate-800">
          <div className={row}><dt className={label}>Fee</dt><dd className={value}>{naira(detail?.feeKobo ?? tx.feeKobo)}</dd></div>
          <div className={row}><dt className={label}>Balance after</dt><dd className={value}>{naira(balance)}</dd></div>
          <div className={row}><dt className={label}>Date</dt><dd className={value}><time title={`${tx.createdAt} UTC`}>{formatTxDate(tx.createdAt)}</time></dd></div>
          <div className={row}><dt className={label}>Status</dt><dd className={`${value} capitalize`}>{detail?.status ?? 'completed'}</dd></div>
          {tx.reference && (
            <div className={row}><dt className={label}>Reference</dt>
              <dd className={`${value} break-all font-mono text-xs`}>{tx.reference}</dd></div>
          )}
          {(detail?.contractTitle || tx.contractId > 0) && (
            <div className={row}><dt className={label}>Contract</dt>
              <dd className={value}>#{detail?.contractId ?? tx.contractId}{detail?.contractTitle ? ` · ${detail.contractTitle}` : ''}
                {detail?.contractStatus ? ` (${prettyStatus(detail.contractStatus)})` : ''}</dd></div>
          )}
          {detail?.clientName && <div className={row}><dt className={label}>Client</dt><dd className={value}>{detail.clientName}</dd></div>}
          {detail?.freelancerName && <div className={row}><dt className={label}>Freelancer</dt><dd className={value}>{detail.freelancerName}</dd></div>}
          {tx.memo && <div className={row}><dt className={label}>Memo</dt><dd className={value}>{tx.memo}</dd></div>}
        </dl>
        {failed && <p className="mt-2 text-xs text-slate-500">Full detail could not load — showing your history row.</p>}

        {tx.reference && (
          <div className="mt-4 flex flex-col items-center gap-2">
            <img src={`/api/me/transactions/${encodeURIComponent(tx.reference)}/qr.svg`}
              alt={`QR code to verify transaction ${tx.reference}`}
              width={112} height={112} loading="lazy" className="rounded-2xl border border-slate-200 bg-white p-1 dark:border-slate-700" />
            <p className="max-w-full break-all text-center text-xs text-slate-500">Scan to verify · {verifyUrl}</p>
          </div>
        )}

        <div className="mt-4 flex flex-wrap items-center gap-2">
          {tx.reference && (
            <ShareButtons path={verifyUrl} label="Share receipt"
              text={`🧾 KudiCircle transaction ${tx.reference} — ${amount >= 0 ? '+' : '−'}${naira(Math.abs(amount))} (${prettyStatus(tx.kind)}, ). Verify:`} />
          )}
          <button type="button" className={chip} onClick={() => printTxReceipt(tx, detail)}>Print receipt</button>
        </div>
      </div>
    </div>,
    document.body,
  )
}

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
  // UI-only state: which money form is open, and the escrow-hold list.
  const [panel, setPanel] = useState<'deposit' | 'cashout'>('deposit')
  // History search: matches the traceable reference (also kind/memo).
  // While searching, results come from the 100 most recent ledger
  // entries so a reference from an older page still finds its row.
  const [txQuery, setTxQuery] = useState('')
  const [selectedTx, setSelectedTx] = useState<WalletTx | null>(null)
  const [searchTxs, setSearchTxs] = useState<WalletTx[] | null>(null)
  const [searchingTxs, setSearchingTxs] = useState(false)
  const [bankAccount, setBankAccount] = useState<BankAccount | null>(null)
  const [banks, setBanks] = useState<{ name: string; code: string }[]>([])
  const [bankCode, setBankCode] = useState('')
  const [bankAcctName, setBankAcctName] = useState('')
  const [bankAcctNum, setBankAcctNum] = useState('')
  const [editingBank, setEditingBank] = useState(false)
  useEffect(() => {
    api<{ bankAccount: BankAccount | null }>('/api/wallet/bank-account')
      .then((d) => setBankAccount(d.bankAccount)).catch(() => {})
    api<{ banks: { name: string; code: string }[] }>('/api/wallet/banks')
      .then((d) => setBanks(d.banks ?? [])).catch(() => {})
  }, [])
  useEffect(() => {
    if (!txQuery.trim()) { setSearchTxs(null); setSearchingTxs(false); return }
    setSearchingTxs(true)
    const id = setTimeout(() => {
      api<{ transactions: WalletTx[] }>('/api/wallet/transactions?limit=100')
        .then((d) => setSearchTxs(d.transactions ?? []))
        .catch(() => setSearchTxs(null))
        .finally(() => setSearchingTxs(false))
    }, 300)
    return () => clearTimeout(id)
  }, [txQuery])
  const [contracts, setContracts] = useState<Contract[] | null>(null)
  const [contractsFailed, setContractsFailed] = useState(false)
  const panelRef = useRef<HTMLElement | null>(null)
  const historyRef = useRef<HTMLElement | null>(null)
  useEffect(() => {
    api<{ totpEnabled: boolean }>('/api/security/status')
      .then((st) => setTotpEnabled(st.totpEnabled))
      .catch(() => setTotpEnabled(false))
  }, [])
  useEffect(() => {
    // Read-only, for the escrow holds list; the wallet itself never
    // depends on it (totals below come from /api/wallet).
    api<Contract[]>('/api/contracts')
      .then(setContracts)
      .catch(() => setContractsFailed(true))
  }, [])
  const load = useCallback(async () => {
    setWallet(await api<Wallet>(`/api/wallet?page=${page}`))
  }, [page])
  useEffect(() => { load().catch(() => setWallet(null)) }, [load])
  useEffect(() => {
    const ref = new URLSearchParams(window.location.search).get('reference')
      ?? new URLSearchParams(window.location.search).get('trxref')
    if (!ref) return
    api<{ status: string }>(`/api/payments/verify/${encodeURIComponent(ref)}`)
      .then((r) => {
        toast(r.status === 'credited' || r.status === 'funded' ? 'Payment confirmed ✅' : `Payment status: ${r.status}`, 'success')
        window.history.replaceState(null, '', window.location.pathname)
        return load()
      })
      .catch((e) => err(e))
  }, [load])
  const scrollTo = (ref: { current: HTMLElement | null }) => {
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ref.current?.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth', block: 'start' })
  }
  if (!wallet) {
    return (
      <div role="status" aria-label={t('wallet.loading')} className="space-y-4">
        <Skeleton className="h-52 rounded-3xl" />
        <Skeleton className="h-24 rounded-3xl" />
        <Skeleton className="h-64 rounded-3xl" />
        <span className="sr-only">{t('wallet.loading')}</span>
      </div>
    )
  }
  const dep = parseFloat(depositAmt) || 0
  const depFee = Math.floor(dep * 100 * wallet.fees.depositBps / 10000) / 100
  const cash = parseFloat(cashoutAmt) || 0
  const activeHolds = (contracts ?? []).filter((c) => ACTIVE_ESCROW_STATUSES.includes(c.status))
  const escrowTotalKobo = wallet.escrowHeldKobo + wallet.escrowEarningKobo
  const quickAction = (active: boolean) =>
    `flex min-h-[4.75rem] min-w-0 flex-col items-center justify-center gap-1.5 rounded-3xl border px-2 py-3 text-sm font-bold transition active:scale-[0.98] ${
      active
        ? 'border-amber-500 bg-amber-50 text-amber-800 ring-1 ring-amber-500/40 dark:border-amber-500 dark:bg-amber-950 dark:text-amber-200'
        : 'border-slate-200/80 bg-white text-slate-700 shadow-[0_1px_2px_rgb(15_23_42/0.04)] enabled:hover:bg-slate-50 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-200 dark:shadow-none dark:enabled:hover:bg-slate-800'}`
  const summaryRow = 'flex items-baseline justify-between gap-3 py-1.5 text-sm'
  const txNeedle = txQuery.trim().toLowerCase()
  const txMatches = (tx: WalletTx) => !txNeedle ||
    [tx.reference, tx.kind, tx.memo].some((v) => v?.toLowerCase().includes(txNeedle))
  const displayedTxs = (searchTxs ?? wallet.history).filter(txMatches)
  return (
    <div className="list-stagger min-w-0 space-y-4">
      <header className="list-in">
        <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">{t('wallet.wallet')}</h1>
        <p className="mt-0.5 text-sm text-slate-500">Wallet, escrow, fees and cash-outs — contract payments via Paystack.</p>
        <a href="/verify" className="mt-2 inline-flex min-h-11 items-center rounded-full border border-amber-300 bg-amber-50 px-4 py-2 text-sm font-bold text-amber-800 transition hover:bg-amber-100 active:scale-[0.98] dark:border-amber-800 dark:bg-amber-950 dark:text-amber-200 dark:hover:bg-amber-900">🔎 Verify a transaction</a>
      </header>

      {/* Balance hero */}
      <section aria-label="Wallet balance" className="list-in relative overflow-hidden rounded-3xl bg-gradient-to-br from-amber-700 via-orange-700 to-amber-800 p-5 text-white shadow-[0_8px_24px_rgb(217_119_6/0.25)] dark:from-amber-700 dark:via-orange-700 dark:to-amber-800 sm:p-6">
        <div aria-hidden="true" className="pointer-events-none absolute -right-16 -top-20 h-56 w-56 rounded-full bg-white/10" />
        <div aria-hidden="true" className="pointer-events-none absolute -bottom-24 -left-10 h-48 w-48 rounded-full bg-black/10" />
        <div className="relative">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="flex items-center gap-2 text-sm font-semibold text-amber-50">
              <WalletIcon name="wallet" className="h-5 w-5" /> {t('wallet.available')}
            </p>
            <span className="inline-flex min-h-7 items-center gap-1.5 rounded-full bg-white/20 px-3 py-1 text-xs font-extrabold uppercase tracking-wide ring-1 ring-white/30">
              <WalletIcon name="shield" className="h-3.5 w-3.5" /> Paystack escrow
            </span>
          </div>
          <p className="mt-2 break-words text-[clamp(2.25rem,10vw,3.25rem)] font-extrabold leading-none tracking-tight tabular-nums">
            {naira(wallet.availableKobo)}
          </p>
          <p className="mt-2 text-sm text-amber-50/90">Card details go only on Paystack checkout. Payout bank details go only in Wallet → Cash out.</p>
          <dl className="mt-5 grid gap-2 sm:grid-cols-3">
            {([
              [t('wallet.heldEscrow'), wallet.escrowHeldKobo, 'lock'],
              ['Earning in escrow', wallet.escrowEarningKobo, 'unlock'],
              [t('wallet.pendingCashouts'), wallet.pendingCashoutKobo, 'clock'],
            ] as [string, number, WalletIconName][]).map(([label, kobo, icon]) => (
              <div key={label} className="flex items-center justify-between gap-3 rounded-2xl bg-white/10 px-4 py-3 ring-1 ring-white/15 sm:block">
                <dt className="flex min-w-0 items-center gap-1.5 text-xs font-semibold text-amber-50/90">
                  <WalletIcon name={icon} className="h-4 w-4 shrink-0" /> <span className="min-w-0">{label}</span>
                </dt>
                <dd className="shrink-0 text-base font-extrabold tabular-nums sm:mt-1 sm:text-lg">{naira(kobo)}</dd>
              </div>
            ))}
          </dl>
        </div>
      </section>

      {/* Quick actions */}
      <nav aria-label="Wallet actions" className="list-in grid grid-cols-3 gap-2 sm:gap-3">
        <button type="button" aria-pressed={panel === 'deposit'} className={quickAction(panel === 'deposit')}
          onClick={() => { setPanel('deposit'); scrollTo(panelRef) }}>
          <span className="grid h-10 w-10 place-items-center rounded-full bg-amber-700 text-white"><WalletIcon name="deposit" /></span>
          {t('wallet.deposit')}
        </button>
        <button type="button" aria-pressed={panel === 'cashout'} className={quickAction(panel === 'cashout')}
          onClick={() => { setPanel('cashout'); scrollTo(panelRef) }}>
          <span className="grid h-10 w-10 place-items-center rounded-full bg-orange-500 text-white"><WalletIcon name="cashout" /></span>
          {t('wallet.cashOutShort')}
        </button>
        <button type="button" className={quickAction(false)} onClick={() => scrollTo(historyRef)}>
          <span className="grid h-10 w-10 place-items-center rounded-full bg-slate-700 text-white dark:bg-slate-600"><WalletIcon name="history" /></span>
          {t('wallet.history')}
        </button>
      </nav>

      {/* Deposit / cash-out panel */}
      <section ref={panelRef} aria-label={panel === 'deposit' ? t('wallet.addTestMoney') : t('wallet.cashOut')}
        className={`${card} list-in scroll-mt-24`}>
        <div key={panel} className="view-in">
          {panel === 'deposit' ? (
            <>
              <h2 className="flex items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
                <span className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300"><WalletIcon name="deposit" /></span>
                {t('wallet.addTestMoney')}
              </h2>
              <p className="mt-2 text-sm text-slate-500">
                Fee {(wallet.fees.depositBps / 100).toFixed(2)}% · min ₦100 · no daily deposit limit.
              </p>
              <label className="mt-4 block text-sm font-semibold text-slate-700 dark:text-slate-200">
                {t('wallet.amount')}
                <span className="relative mt-1.5 block">
                  <span aria-hidden="true" className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-lg font-extrabold text-slate-500">₦</span>
                  <input aria-label="Deposit amount in naira" inputMode="decimal" value={depositAmt}
                    onChange={(e) => setDepositAmt(e.target.value)} placeholder="0.00"
                    className={`${input} h-14 pl-9 text-lg font-extrabold tabular-nums sm:text-lg`} />
                </span>
              </label>
              <div className="mt-2.5 flex flex-wrap gap-2" aria-label="Quick deposit amounts">
                {[500, 1000, 5000, 10000].map((amt) => (
                  <button key={amt} type="button" className={chip} aria-pressed={depositAmt === String(amt)}
                    onClick={() => setDepositAmt(String(amt))}>{naira(amt * 100)}</button>
                ))}
              </div>
              {dep > 0 && dep < 100 && (
                <p role="alert" className="mt-2.5 text-sm font-semibold text-amber-700 dark:text-amber-300">Minimum deposit is ₦100.</p>
              )}
              {dep > 0 && (
                <dl aria-label="Deposit fee preview" className="mt-4 rounded-2xl bg-slate-50 px-4 py-2.5 dark:bg-slate-800/60">
                  <div className={summaryRow}><dt className="text-slate-500">You add</dt><dd className="font-semibold tabular-nums">{naira(Math.round(dep * 100))}</dd></div>
                  <div className={summaryRow}><dt className="text-slate-500">Fee ({(wallet.fees.depositBps / 100).toFixed(2)}%)</dt><dd className="font-semibold tabular-nums">−{naira(Math.round(depFee * 100))}</dd></div>
                  <div className={`${summaryRow} border-t border-slate-200 dark:border-slate-700`}>
                    <dt className="font-bold text-slate-900 dark:text-white">You receive</dt>
                    <dd className="text-base font-extrabold tabular-nums text-slate-900 dark:text-white">{naira(Math.round((dep - depFee) * 100))}</dd>
                  </div>
                </dl>
              )}
              <button disabled={busy || dep < 100} className={`${btn} mt-4 min-h-12 w-full sm:w-auto`} onClick={async () => {
                setBusy(true)
                try {
                  const r = await api<{ authorizationUrl?: string }>('/api/wallet/deposit', { method: 'POST', body: JSON.stringify({ amount: depositAmt }) }, idem())
                  if (r.authorizationUrl) { window.location.assign(r.authorizationUrl); return }
                  setDepositAmt(''); await load()
                } catch (e) { err(e) } finally { setBusy(false) }
              }}>{busy ? 'Opening Paystack…' : 'Deposit with Paystack'}</button>
            </>
          ) : (
            <>
              <h2 className="flex items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
                <span className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-orange-50 text-orange-600 dark:bg-orange-950 dark:text-orange-300"><WalletIcon name="cashout" /></span>
                {t('wallet.cashOut')}
              </h2>
              <p className="mt-2 text-sm text-slate-500">
                Flat fee {naira(wallet.fees.cashoutFlatKobo)} · min ₦500 · admin approval required.
              </p>
              {wallet.gates && (
                <div className="mt-3 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
                  <ul className="space-y-2 text-sm" aria-label="Cash-out eligibility">
                    {([
                      [wallet.gates.emailVerified, 'Email verified'],
                      [wallet.gates.accountAgeHours >= 24, `Account at least 24 hours old (${wallet.gates.accountAgeHours.toFixed(1)}h)`],
                      [!wallet.gates.pendingCashout, wallet.gates.pendingCashout ? 'A cash-out is already waiting for admin review' : 'No cash-out waiting for review'],
                    ] as [boolean, string][]).map(([ok, label]) => (
                      <li key={label} className="flex items-center gap-2.5">
                        <span aria-hidden="true" className={`grid h-6 w-6 shrink-0 place-items-center rounded-full ${ok ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300' : 'bg-amber-100 text-amber-700 dark:bg-amber-950 dark:text-amber-300'}`}>
                          <WalletIcon name={ok ? 'check' : 'clock'} className="h-3.5 w-3.5" />
                        </span>
                        <span className={ok ? '' : 'font-semibold'}>{label}</span>
                      </li>
                    ))}
                  </ul>
                  {!wallet.gates.cashoutEligible && wallet.gates.cashoutBlockers.length > 0 && (
                    <ul className="mt-3 space-y-1.5">
                      {wallet.gates.cashoutBlockers.map((b) => (
                        <li key={b} className="flex items-start gap-2 text-sm font-semibold text-amber-700 dark:text-amber-300">
                          <WalletIcon name="alert" className="mt-0.5 h-4 w-4 shrink-0" /> {b}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              )}
              <div className="mt-4 rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
                <p className="text-sm font-extrabold text-slate-900 dark:text-white">🏦 Payout bank account</p>
                {bankAccount && !editingBank ? (
                  <div className="mt-2 flex flex-wrap items-center gap-2 text-sm">
                    <span className="font-semibold">{bankAccount.bankName} {bankAccount.maskedNumber}</span>
                    <span className="text-slate-500">{bankAccount.accountName}{bankAccount.verified ? ' · verified ✓' : ''}</span>
                    <button type="button" className={chip} onClick={() => setEditingBank(true)}>Change</button>
                  </div>
                ) : (
                  <div className="mt-3 space-y-3">
                    <select aria-label="Bank" value={bankCode} onChange={(e) => setBankCode(e.target.value)} className={`${input} w-full`}>
                      <option value="">Select your bank…</option>
                      {banks.map((b) => <option key={b.code} value={b.code}>{b.name}</option>)}
                    </select>
                    <input aria-label="Account name" value={bankAcctName} onChange={(e) => setBankAcctName(e.target.value)}
                      placeholder="Account name" className={`${input} w-full`} />
                    <input aria-label="Account number" inputMode="numeric" maxLength={10} value={bankAcctNum}
                      onChange={(e) => setBankAcctNum(e.target.value.replace(/\D/g, ''))}
                      placeholder="10-digit account number" className={`${input} w-full`} />
                    <p className="text-xs text-slate-500">We verify the account name with your bank. Confirm it&apos;s you below, then save.</p>
                    <button type="button" disabled={busy || !bankCode || bankAcctNum.length !== 10 || !bankAcctName.trim() || !stepUpReady(totpEnabled, stepPassword, stepCode)}
                      className={`${btn} min-h-11 w-full sm:w-auto`} onClick={async () => {
                        setBusy(true)
                        try {
                          const r = await api<{ bankAccount: BankAccount }>('/api/wallet/bank-account', {
                            method: 'PUT',
                            body: JSON.stringify({
                              bankCode, bankName: banks.find((b) => b.code === bankCode)?.name ?? '',
                              accountName: bankAcctName, accountNumber: bankAcctNum,
                              password: totpEnabled ? undefined : stepPassword,
                              twoFactorCode: totpEnabled ? stepCode : undefined,
                            }),
                          })
                          setBankAccount(r.bankAccount); setEditingBank(false); setBankAcctNum('')
                          setStepPassword(''); setStepCode(''); toast('Bank account saved ✅', 'success')
                        } catch (e) { err(e) } finally { setBusy(false) }
                      }}>Verify &amp; save bank account</button>
                  </div>
                )}
              </div>
              <label className="mt-4 block text-sm font-semibold text-slate-700 dark:text-slate-200">
                {t('wallet.amount')}
                <span className="relative mt-1.5 block">
                  <span aria-hidden="true" className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-lg font-extrabold text-slate-500">₦</span>
                  <input aria-label="Cash-out amount in naira" inputMode="decimal" value={cashoutAmt}
                    onChange={(e) => setCashoutAmt(e.target.value)} placeholder="0.00"
                    className={`${input} h-14 pl-9 text-lg font-extrabold tabular-nums sm:text-lg`} />
                </span>
              </label>
              <div className="mt-2.5 flex flex-wrap gap-2" aria-label="Quick cash-out amounts">
                {[500, 1000, 5000].map((amt) => (
                  <button key={amt} type="button" className={chip} aria-pressed={cashoutAmt === String(amt)}
                    onClick={() => setCashoutAmt(String(amt))}>{naira(amt * 100)}</button>
                ))}
              </div>
              {cash > 0 && cash < 500 && (
                <p role="alert" className="mt-2.5 text-sm font-semibold text-amber-700 dark:text-amber-300">Minimum cash-out is ₦500.</p>
              )}
              {cash > 0 && (
                <dl aria-label="Cash-out fee preview" className="mt-4 rounded-2xl bg-slate-50 px-4 py-2.5 dark:bg-slate-800/60">
                  <div className={summaryRow}><dt className="text-slate-500">You request</dt><dd className="font-semibold tabular-nums">{naira(Math.round(cash * 100))}</dd></div>
                  <div className={summaryRow}><dt className="text-slate-500">Flat fee</dt><dd className="font-semibold tabular-nums">−{naira(wallet.fees.cashoutFlatKobo)}</dd></div>
                  <div className={`${summaryRow} border-t border-slate-200 dark:border-slate-700`}>
                    <dt className="font-bold text-slate-900 dark:text-white">You receive if approved</dt>
                    <dd className="text-base font-extrabold tabular-nums text-slate-900 dark:text-white">{naira(Math.round(cash * 100) - wallet.fees.cashoutFlatKobo)}</dd>
                  </div>
                </dl>
              )}
              <div className="mt-4 rounded-2xl border border-slate-200 p-4 [&_input]:max-w-full dark:border-slate-800">
                <p className="mb-3 flex items-center gap-2 text-sm font-extrabold text-slate-900 dark:text-white">
                  <WalletIcon name="shield" className="h-5 w-5 text-amber-700 dark:text-amber-400" /> Confirm it&apos;s you
                </p>
                <StepUpPrompt totpEnabled={totpEnabled} password={stepPassword} setPassword={setStepPassword}
                  code={stepCode} setCode={setStepCode} actionLabel="this cash-out" />
              </div>
              <button disabled={busy || cash < 500 || !bankAccount || !stepUpReady(totpEnabled, stepPassword, stepCode)} className={`${btn} mt-4 min-h-12 w-full sm:w-auto`} onClick={async () => {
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
              }}>{busy ? 'Requesting…' : t('wallet.requestCashOut')}</button>
            </>
          )}
        </div>
      </section>

      {/* Cash-out requests */}
      {wallet.cashouts.length > 0 && (
        <section aria-label="Your cash-out requests" className={`${card} list-in`}>
          <h2 className="flex items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
            <span className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-orange-50 text-orange-600 dark:bg-orange-950 dark:text-orange-300"><WalletIcon name="clock" /></span>
            Cash-out requests
          </h2>
          <ul className="list-stagger mt-2 divide-y divide-slate-100 dark:divide-slate-800">
            {wallet.cashouts.map((c) => (
              <li key={c.id} className="list-in flex items-center gap-3 py-3">
                <span aria-hidden="true" className="grid h-11 w-11 shrink-0 place-items-center rounded-full bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300">
                  <WalletIcon name="cashout" />
                </span>
                <div className="min-w-0 flex-1">
                  <p className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span className="font-extrabold tabular-nums text-slate-900 dark:text-white">{naira(c.amountKobo)}</span>
                    <span className={`rounded-full px-2.5 py-0.5 text-[11px] font-extrabold capitalize ${statusChipClass(c.status)}`}>{prettyStatus(c.status)}</span>
                  </p>
                  <p className="mt-0.5 text-xs text-slate-500">
                    {formatTxDate(c.createdAt)}{c.feeKobo > 0 ? ` · fee ${naira(c.feeKobo)}` : ''}{c.reason ? ` · ${c.reason}` : ''}
                  </p>
                </div>
                {c.status === 'pending' && (
                  <button className={`${chip} shrink-0`} onClick={async () => {
                    try { await api(`/api/wallet/cashout/${c.id}/cancel`, { method: 'POST', body: '{}' }, idem()); await load() } catch (e) { err(e) }
                  }}>{t('wallet.cancel')}</button>
                )}
              </li>
            ))}
          </ul>
        </section>
      )}

      {/* Escrow holds */}
      <section aria-label="Escrow holds" className={`${card} list-in`}>
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="flex min-w-0 flex-1 items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
            <span className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-orange-50 text-orange-600 dark:bg-orange-950 dark:text-orange-300"><WalletIcon name="lock" /></span>
            Escrow holds
          </h2>
          {escrowTotalKobo > 0 && (
            <span className="rounded-full bg-orange-50 px-3 py-1 text-xs font-extrabold tabular-nums text-orange-700 dark:bg-orange-950 dark:text-orange-200">
              {naira(escrowTotalKobo)} held
            </span>
          )}
        </div>
        {contracts === null && !contractsFailed && <Skeleton className="mt-4 h-20 rounded-2xl" />}
        {activeHolds.length > 0 && (
          <ul className="list-stagger mt-2 divide-y divide-slate-100 dark:divide-slate-800">
            {activeHolds.map((c) => {
              const funded = c.clientId === me.id
              return (
                <li key={c.id} className="list-in flex items-center gap-3 py-3">
                  <span aria-hidden="true" className="grid h-11 w-11 shrink-0 place-items-center rounded-full bg-orange-50 text-orange-600 dark:bg-orange-950 dark:text-orange-300">
                    <WalletIcon name="lock" />
                  </span>
                  <div className="min-w-0 flex-1">
                    <p className="truncate font-bold text-slate-900 dark:text-white">{c.title}</p>
                    <p className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-slate-500">
                      <span>{funded ? `Freelancer: ${c.freelancer}` : `Client: ${c.client}`}</span>
                      <span className={`rounded-full px-2 py-0.5 text-[11px] font-extrabold capitalize ${statusChipClass(c.status)}`}>{prettyStatus(c.status)}</span>
                      <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-extrabold text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                        {funded ? 'You funded' : 'Earning'}
                      </span>
                    </p>
                    <p className="mt-0.5 text-xs text-slate-500">Contract #{c.id} · {(c.commissionBps / 100).toFixed(2)}% commission on release</p>
                  </div>
                  <p className="shrink-0 text-right">
                    <span className="block font-extrabold tabular-nums text-slate-900 dark:text-white">{naira(c.remainingKobo ?? c.amountKobo)}</span>
                    <span className="block text-[11px] font-semibold text-slate-500">in escrow</span>
                  </p>
                </li>
              )
            })}
          </ul>
        )}
        {(contractsFailed || (contracts !== null && activeHolds.length === 0)) && (
          escrowTotalKobo > 0 ? (
            <dl className="mt-3 rounded-2xl bg-slate-50 px-4 py-2.5 dark:bg-slate-800/60">
              <div className={summaryRow}><dt className="text-slate-500">{t('wallet.heldEscrow')}</dt><dd className="font-semibold tabular-nums">{naira(wallet.escrowHeldKobo)}</dd></div>
              <div className={summaryRow}><dt className="text-slate-500">Earning in escrow</dt><dd className="font-semibold tabular-nums">{naira(wallet.escrowEarningKobo)}</dd></div>
              <p className="py-1.5 text-xs text-slate-500">
                {contractsFailed
                  ? 'Contract details could not load — these totals are from your wallet.'
                  : 'Held outside an active contract (for example a contest prize).'}
              </p>
            </dl>
          ) : (
            <div className="mt-4 rounded-3xl border border-dashed border-slate-300/80 px-6 py-8 text-center dark:border-slate-700">
              <span aria-hidden="true" className="mx-auto grid h-12 w-12 place-items-center rounded-full bg-orange-50 text-orange-500 dark:bg-orange-950 dark:text-orange-300">
                <WalletIcon name="lock" className="h-6 w-6" />
              </span>
              <p className="mt-3 font-extrabold text-slate-900 dark:text-white">No escrow holds right now</p>
              <p className="mx-auto mt-1 max-w-md text-sm text-slate-500">
                When you hire someone — or a client hires you — the  payment sits here until the work is delivered and approved.
              </p>
            </div>
          )
        )}
      </section>

      {/* Fee summary */}
      <section aria-label="Fees" className={`${card} list-in`}>
        <h2 className="flex items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
          <span className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-300"><WalletIcon name="percent" /></span>
          Fees <span className="text-sm font-semibold text-slate-500"></span>
        </h2>
        <dl className="mt-3 grid grid-cols-2 gap-2">
          {([
            ['Deposit fee', `${(wallet.fees.depositBps / 100).toFixed(2)}%`, 'deposit'],
            ['Cash-out fee', `${naira(wallet.fees.cashoutFlatKobo)} flat`, 'cashout'],
            ['Contract commission', `${(wallet.fees.commissionBps / 100).toFixed(2)}%`, 'lock'],
            ['Featured listing', `${naira(wallet.fees.featuredFlatKobo)} / ${wallet.fees.featuredDays} days`, 'star'],
          ] as [string, string, WalletIconName][]).map(([label, value, icon]) => (
            <div key={label} className="min-w-0 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
              <dt className="flex items-center gap-1.5 text-xs font-semibold text-slate-500">
                <WalletIcon name={icon} className="h-4 w-4 shrink-0 text-amber-700 dark:text-amber-400" /> {label}
              </dt>
              <dd className="mt-1 break-words font-extrabold tabular-nums text-slate-900 dark:text-white">{value}</dd>
            </div>
          ))}
        </dl>
        <p className="mt-3 text-xs text-slate-500">Commission is taken from the contract amount when escrow is released to the freelancer.</p>
      </section>

      {/* Transaction history / statement */}
      <section ref={historyRef} aria-label={t('wallet.history')} className={`${card} list-in scroll-mt-24`}>
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="flex min-w-0 flex-1 items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
            <span className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-300"><WalletIcon name="history" /></span>
            {t('wallet.history')}
          </h2>
          <span className="rounded-full bg-slate-100 px-3 py-1 text-xs font-extrabold text-slate-500 dark:bg-slate-800 dark:text-slate-300">
            {txNeedle ? `${displayedTxs.length} match${displayedTxs.length === 1 ? '' : 'es'}` : `Page ${page}`}
          </span>
        </div>
        <div className="mt-3">
          <label className="sr-only" htmlFor="wallet-tx-search">Search transactions by reference</label>
          <input id="wallet-tx-search" type="search" autoComplete="off"
            className={input} placeholder="Search by reference, kind or memo…"
            value={txQuery} onChange={(e) => setTxQuery(e.target.value)} />
          {txNeedle && (
            <p className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-slate-500" role="status">
              {searchingTxs
                ? 'Searching your 100 most recent transactions…'
                : 'Searched your 100 most recent transactions.'}
              <button type="button" className={smallBtn + ' min-h-11 px-3 text-[11px]'}
                onClick={() => setTxQuery('')}>Clear search</button>
            </p>
          )}
        </div>
        {wallet.history.length === 0 && !txNeedle ? (
          <div className="mt-4">
            <GuidedEmptyState icon="🧾" title={t('wallet.noTransactions')}
              hint="Add money, hire someone, or finish a contract — every movement will show up here."
              actions={[{ label: t('wallet.addTestMoney'), primary: true, onClick: () => { setPanel('deposit'); scrollTo(panelRef) } }]} />
          </div>
        ) : displayedTxs.length === 0 ? (
          <p className="mt-4 text-sm text-slate-500" role="status">
            No transaction matches “{txQuery.trim()}”. Check the reference and try again.
          </p>
        ) : (
          <ul className="list-stagger mt-2 divide-y divide-slate-100 dark:divide-slate-800">
            {displayedTxs.map((tx) => {
              const meta = txMeta(tx.kind, tx.amountKobo)
              return (
                <li key={tx.id} className="list-in">
                <button type="button" onClick={() => setSelectedTx(tx)}
                  aria-label={`View transaction details: ${prettyStatus(tx.kind)} ${tx.reference ?? ''}`}
                  className="flex min-h-14 w-full touch-manipulation items-start gap-3 rounded-2xl py-3 text-left active:bg-slate-50 dark:active:bg-slate-800/60">
                  <span aria-hidden="true" className={`grid h-11 w-11 shrink-0 place-items-center rounded-full ${meta.tint}`}>
                    <WalletIcon name={meta.icon} />
                  </span>
                  <div className="min-w-0 flex-1">
                    <p className="flex flex-wrap items-center gap-x-2 gap-y-1">
                      <span className="font-bold capitalize text-slate-900 dark:text-white">{prettyStatus(tx.kind)}</span>
                      <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-extrabold text-slate-500 dark:bg-slate-800 dark:text-slate-300">{meta.label}</span>
                      {tx.feeKobo > 0 && (
                        <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-extrabold tabular-nums text-slate-500 dark:bg-slate-800 dark:text-slate-300">fee {naira(tx.feeKobo)}</span>
                      )}
                    </p>
                    {tx.memo && <p className="mt-0.5 break-words text-sm text-slate-500">{tx.memo}</p>}
                    <p className="mt-0.5 text-xs text-slate-500">
                      <time title={`${tx.createdAt} UTC`}>{formatTxDate(tx.createdAt)}</time>
                      {tx.contractId > 0 ? ` · contract #${tx.contractId}` : ''} · balance {naira(tx.balanceAfterKobo)}
                    </p>
                    {tx.reference && (
                      <p className="mt-1.5 flex max-w-full flex-wrap items-center gap-1.5">
                        <span className="text-[11px] font-extrabold uppercase tracking-wide text-slate-400">Ref</span>
                        <code className="min-w-0 break-all rounded-lg bg-slate-100 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                          {tx.reference}
                        </code>
                      </p>
                    )}
                  </div>
                  <p className={`shrink-0 pt-0.5 text-right font-extrabold tabular-nums ${tx.amountKobo >= 0 ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-500 dark:text-rose-400'}`}>
                    {tx.amountKobo >= 0 ? '+' : '−'}{naira(Math.abs(tx.amountKobo))}
                  </p>
                </button>
                </li>
              )
            })}
          </ul>
        )}
        {!txNeedle && (
          <div className="mt-4 flex items-center justify-between gap-2">
            <button disabled={page <= 1} className={chip} onClick={() => setPage(page - 1)}>{t('wallet.newer')}</button>
            <button disabled={!wallet.hasMore} className={chip} onClick={() => setPage(page + 1)}>{t('wallet.older')}</button>
          </div>
        )}
      </section>

      <div className="list-in space-y-4">
        <ErrorBoundary><Suspense fallback={<Skeleton className="h-40 rounded-3xl" />}><ReferralCard /></Suspense></ErrorBoundary>
        <ErrorBoundary><Suspense fallback={<Skeleton className="h-40 rounded-3xl" />}><PushSettingsCard /></Suspense></ErrorBoundary>
      </div>
      {me.isAdmin && <AdminMoney />}
      {selectedTx && <TxDetailSheet tx={selectedTx} onClose={() => setSelectedTx(null)} />}
    </div>
  )
}

function AdminMoney() {
  const [platform, setPlatform] = useState<{ balanceKobo: number; escrowKobo: number; pendingCashoutKobo: number; paidOutKobo: number; feeTotalsKobo: Record<string, number>; fees: Fees } | null>(null)
  const [disputes, setDisputes] = useState<Contract[]>([])
  const [books, setBooks] = useState<{ ok: boolean; problems: string[] } | null>(null)
  const [feeForm, setFeeForm] = useState<Fees | null>(null)
  const { withStepUp, stepUpSheet } = useStepUp()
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
      <h2 className="font-extrabold text-slate-900 dark:text-white">Admin · Platform wallet </h2>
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
      {books && <p className={`mt-2 text-sm font-semibold ${books.ok ? 'text-green-700' : 'text-red-600'}`}>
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
            try {
              await withStepUp('update platform fees', (creds) =>
                api('/api/admin/fees', { method: 'PUT', body: JSON.stringify({ ...feeForm, ...creds }) }))
              await load(); toast('Fees updated', 'success')
            } catch (e) { err(e) }
          }}>Save fees</button>
          {stepUpSheet}
        </div>
      )}
    </div>
  )
}

function AdminDispute({ contract, reload }: { contract: Contract; reload: () => Promise<void> }) {
  const { withStepUp, stepUpSheet } = useStepUp()
  const [outcome, setOutcome] = useState('split')
  const [percent, setPercent] = useState('50')
  const [reason, setReason] = useState('')
  return (
    <div className="mt-3 break-words rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
      <p className="text-sm"><b>{contract.title}</b> · {naira(contract.amountKobo)} · {contract.client} → {contract.freelancer}</p>
      {contract.statements?.map((st) => (
        <p key={st.id} className="mt-1 text-sm text-slate-500"><b>{st.user}</b> ({st.kind.replaceAll('_', ' ')}): {st.body}</p>
      ))}
      <div className="mt-3 flex flex-wrap gap-2">
        <select aria-label="Outcome" value={outcome} onChange={(e) => setOutcome(e.target.value)}
          className="min-h-11 w-full rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800">
          <option value="release">Release to freelancer</option>
          <option value="refund">Refund client</option>
          <option value="split">Split</option>
        </select>
        {outcome === 'split' && (
          <input aria-label="Freelancer percent" type="number" min="0" max="100" value={percent}
            onChange={(e) => setPercent(e.target.value)} className="min-h-11 w-24 shrink-0 rounded-full border border-slate-300 px-4 py-2 text-sm dark:border-slate-700 dark:bg-slate-800" />
        )}
        <input aria-label="Resolution reason" value={reason} onChange={(e) => setReason(e.target.value)}
          placeholder="Written reason (required)" className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
        <button className={btn} disabled={!reason.trim()} onClick={async () => {
          const key = idem() // same key on the step-up retry
          try {
            await withStepUp('resolve this dispute', (creds) =>
              api(`/api/admin/contracts/${contract.id}/resolve`, {
                method: 'POST',
                body: JSON.stringify({
                  outcome,
                  freelancerBps: Math.round((parseFloat(percent) || 0) * 100),
                  reason,
                  ...creds,
                }),
              }, key))
            await reload()
          } catch (e) { err(e) }
        }}>Resolve</button>
      </div>
      {stepUpSheet}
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
          <button key={key} onClick={() => setTab(key)} aria-pressed={tab === key}
            onMouseEnter={() => { if (key === 'contests' || key === 'offers' || key === 'more') void loadMarket().catch(() => {}) }}
            onTouchStart={() => { if (key === 'contests' || key === 'offers' || key === 'more') void loadMarket().catch(() => {}) }}
            onFocus={() => { if (key === 'contests' || key === 'offers' || key === 'more') void loadMarket().catch(() => {}) }}
            className={tab === key ? btn : chip}>{label}</button>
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
        <button type="button" aria-label={`View ${f.name}'s profile`} onClick={() => goProfile(f.userId)} className="shrink-0 rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500">
          {f.avatarUrl
            ? <img loading="lazy" decoding="async" src={f.avatarUrl} {...responsiveImg(f.avatarUrl, '48px', [96, 192])} alt="" width={48} height={48} className="h-12 w-12 rounded-full object-cover" />
            : <span className="grid h-12 w-12 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950">{f.name.charAt(0).toUpperCase()}</span>}
        </button>
        <div className="min-w-0 flex-1">
          <button onClick={() => goProfile(f.userId)} className="block truncate font-extrabold text-slate-900 dark:text-white">
            {f.name}{f.featured && <span className="ml-2 rounded-full bg-amber-700 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}
          </button>
          <p className="truncate text-sm text-slate-500">{f.headline}</p>
          <p className="text-xs text-slate-500"><button type="button" onClick={() => goProfile(f.userId)} className="font-semibold hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 rounded">@{f.username}</button> · {f.availability}{f.online ? ' · online' : ''} · {f.completedCount} completed</p>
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
              {p.imageUrl && <img loading="lazy" decoding="async" src={p.imageUrl} {...responsiveImg(p.imageUrl, '(max-width: 640px) 100vw, 320px')} alt={p.title ? `Portfolio: ${p.title}` : 'Portfolio image'} width={320} height={160} className="h-20 w-full rounded-2xl object-cover" />}
              <p className="mt-1 truncate text-xs font-semibold">{p.linkUrl
                ? <a href={p.linkUrl} target="_blank" rel="noreferrer" className="text-amber-700 underline">{p.title}</a>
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
            <li key={r.id}><span className="font-semibold text-amber-700">{'★'.repeat(r.stars)}</span> {r.body} <span className="text-xs text-slate-500">— {r.reviewer}</span></li>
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
          placeholder="Search keyword…" className="min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        <input aria-label="Filter by skill" value={skill} onChange={(e) => setSkill(e.target.value)}
          placeholder="Exact skill (e.g. React)" className="max-w-full w-48 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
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
  const windowed = useInfiniteList(services, 12, q)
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
        {windowed.visible.map((sv) => (
          <article key={sv.id} id={`service-${sv.id}`}
            className={`${card} kc-cv ${focusServiceId === sv.id ? 'ring-2 ring-amber-500' : ''}`}>
            {sv.videoUrl
              ? <VideoPlayer src={sv.videoUrl} poster={sv.videoPosterUrl} label={`Video for ${sv.title}`} className="mb-3" />
              : sv.images[0] && <img loading="lazy" decoding="async" src={sv.images[0]} {...responsiveImg(sv.images[0], '(max-width: 640px) 100vw, 480px')} alt={`Photo for ${sv.title}`} width={640} height={320} className="mb-3 h-40 w-full rounded-2xl object-cover" />}
            <p className="text-xl font-extrabold text-slate-900 dark:text-white">{naira(sv.priceKobo)}
              {sv.featured && <span className="ml-2 rounded-full bg-amber-700 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}</p>
            <h3 className="mt-1 font-bold text-slate-900 dark:text-white">{sv.title}</h3>
            <p className="mt-1 text-sm">{sv.description}</p><TranslateButton text={sv.description} context="job" />
            <p className="mt-2 text-xs text-slate-500">{sv.deliveryDays}-day delivery · {sv.skills.join(', ')}</p>
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <button onClick={() => goProfile(sv.freelancerId)} className="text-sm font-semibold">{sv.freelancer}</button>
              <Stars avg={sv.ratingAvg} count={sv.ratingCount} />
              <ReportBlockMenu targetType="service" targetId={sv.id} ownerId={sv.freelancerId} meId={me.id} ownerName={sv.freelancer} onBlocked={() => void load()} />
              {sv.freelancerId !== me.id && (
                <button disabled={busy === sv.id} className={`${btn} ml-auto`} onClick={async () => {
                  if (!confirm(`Hire for ${naira(sv.priceKobo)}? The amount moves to escrow  until you release it.`)) return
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
      <InfiniteSentinel sentinelRef={windowed.sentinelRef} hasMore={windowed.hasMore}
        showMore={windowed.showMore} label="Show more services" />
    </div>
  )
}

function JobsTab({ me, goProfile, openChat, goMine, openJobId }: {
  me: Me; goProfile: (id: number) => void; goMine: () => void; openJobId?: number
  openChat: (u: { id: number; name: string; username: string; avatarUrl: string }) => void
}) {
  const { t, lang } = useI18n()
  const ha = lang === 'ha'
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
  const windowed = useInfiniteList(jobs, 15, q)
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
        <h2 className="font-extrabold text-slate-900 dark:text-white">{ha ? 'Saka aikinka na farko — kyauta, escrow zai kare kuɗinka' : 'Post your first job — free, escrow protects your money'}</h2>
        <div className="mt-3 flex flex-wrap gap-2" aria-label={ha ? 'Misalan aiki' : 'Job templates'}>
          {(ha
            ? [['Logo & branding', 'Logo da branding'], ['Website', 'Shafin yanar gizo'], ['Social media', 'Kafofin sada zumunta'], ['Writing', 'Rubutu'], ['Video editing', 'Gyaran bidiyo']]
            : [['Logo & branding', 'Logo & branding'], ['Website', 'Website'], ['Social media', 'Social media'], ['Writing', 'Writing'], ['Video editing', 'Video editing']]
          ).map(([skill, label]) => (
            <button key={skill} type="button" className={chip} onClick={() => { track('job_post_start', { lang, template: skill }); setForm((f) => ({ ...f, title: f.title || label, skills: skill })) }}>{label}</button>
          ))}
        </div>
        <input aria-label="Job title" value={form.title} onFocus={() => track('job_post_start', { lang })} onChange={(e) => setForm({ ...form, title: e.target.value })} placeholder={ha ? 'Me kake buƙatar a yi maka? Misali: Logo na shagon burodi, ₦25,000, kwana 3.' : 'What do you need done? e.g. Logo for my bakery, ₦25,000, 3 days.'} className={`${input} mt-3`} />
        <textarea aria-label="Job description" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} placeholder={t('jobs.describeWork')} rows={3} className={`${input} mt-2`} />
        <p className="mt-2 text-sm font-semibold text-slate-600 dark:text-slate-400">{ha ? 'Za ka biya cikin escrow ne kawai idan ka amince da tayin ma\'aikaci. Ba ka gamsu da aikin ba? Ka kai ƙara don binciken admin.' : 'You only pay into escrow when you accept a proposal. Not happy with delivery? Dispute for admin review.'}</p>
        <div className="mt-2 flex flex-wrap gap-2">
          <input aria-label="Skills" value={form.skills} onChange={(e) => setForm({ ...form, skills: e.target.value })} placeholder={t('jobs.skills')} className="min-w-0 flex-1 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <input aria-label="Budget in naira" inputMode="decimal" value={form.budget} onChange={(e) => setForm({ ...form, budget: e.target.value })} placeholder={ha ? 'Kasafin kuɗi (₦) misali 25000' : 'Budget (₦) e.g. 25000'} className="max-w-full w-36 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <input aria-label="Deadline" type="date" value={form.deadline} onChange={(e) => setForm({ ...form, deadline: e.target.value })} className="rounded-2xl border border-slate-300 px-4 py-2.5 dark:border-slate-700 dark:bg-slate-800" />
        </div>
        <button disabled={!form.title.trim() || !form.budget} className={`${btn} mt-3`} onClick={async () => {
          try {
            await api('/api/jobs', {
              method: 'POST',
              body: JSON.stringify({ title: form.title, description: form.description, skills: form.skills.split(',').map((s) => s.trim()).filter(Boolean), budget: form.budget, deadline: form.deadline }),
            })
            track('job_post_complete', { lang, budget_bucket: budgetBucket(Number(form.budget)) })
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
                  {j.featured && <span className="ml-2 rounded-full bg-amber-700 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}</p>
                <p className="text-sm text-slate-500">{naira(j.budgetKobo)} · {j.status} · {j.proposalCount} proposals</p>
                <div className="mt-2 flex flex-wrap gap-2">
                  <button className={chip} disabled={openingId === j.id} onClick={() => open(j.id)}>{openingId === j.id ? t('jobs.opening') : t('jobs.viewProposals')}</button>
                  {j.status === 'open' && <button className={chip} onClick={async () => {
                    try { await api(`/api/jobs/${j.id}/feature`, { method: 'POST', body: JSON.stringify({ useCredit: true }) }, idem()); await load() } catch (e) { err(e) }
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
        {windowed.visible.map((j) => (
          <article key={j.id} className={`${card} kc-cv`}>
            <p className="text-lg font-extrabold text-slate-900 dark:text-white">{naira(j.budgetKobo)}
              {j.featured && <span className="ml-2 rounded-full bg-amber-700 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}</p>
            <h3 className="mt-1 font-bold text-slate-900 dark:text-white">{j.title}</h3>
            <p className="mt-1 text-sm">{j.description}</p><TranslateButton text={j.description} context="job" />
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
      <InfiniteSentinel sentinelRef={windowed.sentinelRef} hasMore={windowed.hasMore}
        showMore={windowed.showMore} label="Show more jobs" />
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
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-end justify-center bg-black/60 p-0 sm:items-center sm:p-4" role="dialog" aria-modal="true" aria-label={job.title} onClick={close}>
    <div className="max-h-[92dvh] w-full max-w-2xl overflow-y-auto rounded-t-3xl bg-white p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] shadow-xl dark:bg-slate-900 sm:rounded-3xl" onClick={(e) => e.stopPropagation()}>
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <h3 className="min-w-0 break-words text-lg font-extrabold text-slate-900 dark:text-white">{job.title}</h3>
          <p className="text-sm text-slate-500">{naira(job.budgetKobo)} · {job.status} · by {job.client}</p>
        </div>
        <span className="flex shrink-0 items-center gap-2">
          <ReportBlockMenu targetType="job" targetId={job.id} ownerId={job.clientId} meId={me.id} ownerName={job.client} />
          <button className={chip} onClick={close} aria-label={`Close job ${job.title}`}>Close</button>
        </span>
      </div>
      <p className="mt-2 text-sm">{job.description}</p><TranslateButton text={job.description} context="job" />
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
                  className="max-w-full w-40 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
                <input aria-label="Delivery days" type="number" min="1" max="90" value={form.deliveryDays}
                  onChange={(e) => setForm({ ...form, deliveryDays: Number(e.target.value) })}
                  className="max-w-full w-32 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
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
                    if (!confirm(`Hire ${p.freelancer} for ${naira(p.priceKobo)}? Funds move to escrow .`)) return
                    try { await api(`/api/proposals/${p.id}/hire`, { method: 'POST', body: '{}' }, idem()); await reload() } catch (e) { err(e) }
                  }}>Hire</button>
                  <button className={chip} aria-label={`Message ${p.freelancer}`} onClick={() => openChat({ id: p.freelancerId, name: p.freelancer, username: p.username, avatarUrl: '' })}>Message</button>
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
    </div>, document.body)
}

function InviteForm({ jobId }: { jobId: number }) {
  const [freelancer, setFreelancer] = useState<PickerUser | null>(null)
  const [message, setMessage] = useState('')
  return (
    <div className="mt-4 rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
      <p className="font-bold text-slate-900 dark:text-white">✉️ Invite a freelancer</p>
      <div className="mt-2 space-y-2">
        <UserPicker label="Freelancer" placeholder="Search by name or @username…"
          selected={freelancer} onSelect={setFreelancer} />
        <div className="flex flex-wrap gap-2">
          <input aria-label="Invite message" value={message} onChange={(e) => setMessage(e.target.value)}
            placeholder="Message (optional)" className="min-h-11 min-w-0 flex-1 rounded-2xl border border-slate-300 px-3 py-2 text-base sm:text-sm dark:border-slate-700 dark:bg-slate-800" />
          <button className={btn} disabled={!freelancer} onClick={async () => {
            if (!freelancer) return
            try {
              await api(`/api/jobs/${jobId}/invite`, { method: 'POST', body: JSON.stringify({ freelancerId: freelancer.id, message }) })
              toast('Invite sent!', 'success'); setFreelancer(null); setMessage('')
            } catch (e) { err(e) }
          }}>Invite</button>
        </div>
      </div>
      <p className="mt-1 text-xs text-slate-500">Search by name or @username; shortlisted freelancers are in Alerts & analytics.</p>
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
          hint="Contracts start when you hire a service or a client accepts your proposal. Money sits in escrow until work is delivered."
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
  const [released, setReleased] = useState(false)
  const { lang } = useI18n()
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
      {released && (
        <div role="status" aria-live="polite"
          className="escrow-success mt-3 flex items-start gap-3 rounded-2xl bg-emerald-50 p-4 dark:bg-emerald-950">
          <span aria-hidden="true"
            className="escrow-check flex h-11 w-11 shrink-0 items-center justify-center rounded-full bg-emerald-600 text-xl font-bold text-white">✓</span>
          <div className="min-w-0 flex-1">
            <p className="escrow-line escrow-line-1 font-bold text-emerald-900 dark:text-emerald-100">
              {lang === 'ha' ? 'An saki escrow ✅' : 'Escrow released ✅'}
            </p>
            <p className="escrow-line escrow-line-2 mt-0.5 text-sm text-emerald-800 dark:text-emerald-200">
              {lang === 'ha'
                ? `${c.freelancer} ya karɓi ${naira(c.amountKobo - Math.floor(c.amountKobo * c.commissionBps / 10000))} a wallet ɗinsa.`
                : `${c.freelancer} received ${naira(c.amountKobo - Math.floor(c.amountKobo * c.commissionBps / 10000))} in their wallet.`}
            </p>
          </div>
          <button type="button" aria-label={lang === 'ha' ? 'Rufe' : 'Dismiss'}
            className="flex min-h-11 min-w-11 shrink-0 items-center justify-center rounded-full text-lg text-emerald-800 dark:text-emerald-200"
            onClick={() => setReleased(false)}>✕</button>
        </div>
      )}
      {c.resolution && <p className="mt-1 text-sm"><b>Resolution:</b> {c.resolution}</p>}
      {c.deliveries?.map((d) => (
        <div key={d.id} className="mt-3 rounded-2xl bg-slate-50 p-4 dark:bg-slate-800">
          <p className="text-sm"><b>Delivery</b> · {d.createdAt} UTC</p>
          {d.note && <p className="mt-1 text-sm">{d.note}</p>}
          {d.linkUrl && <a href={d.linkUrl} target="_blank" rel="noreferrer" className="text-sm font-semibold text-amber-700 underline">{d.linkUrl}</a>}
          <div className="mt-2 flex flex-wrap gap-2">
            {d.files.map((f) => (
              <a key={f.id} href={f.url} target="_blank" rel="noreferrer">
                <img loading="lazy" decoding="async" src={f.url} {...responsiveImg(f.url, '96px', [96, 192])} alt="Delivery file" width={96} height={96} className="h-24 w-24 rounded-2xl object-cover" />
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
        {isClient && (c.status === 'pending_acceptance' || c.status === 'in_progress') && (
          <button className={btn} onClick={() => act(async () => {
            const r = await api<{ authorizationUrl?: string; alreadyFunded?: boolean }>(`/api/contracts/${c.id}/paystack/fund`, { method: 'POST', body: '{}' }, idem())
            if (r.authorizationUrl) { window.location.assign(r.authorizationUrl); return }
            if (r.alreadyFunded) toast('Escrow already funded ✅', 'success')
          })}>💳 Fund with Paystack</button>
        )}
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
              // Success panel only after server confirms — never imply
              // money moved before the release call resolves.
              act(async () => {
                await api(`/api/contracts/${c.id}/release`, { method: 'POST', body: '{}' }, idem())
                setReleased(true)
              })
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
            placeholder="Changes needed…" className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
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
            placeholder="Dispute reason…" className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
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
            placeholder="Add your statement…" className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
          <button className={chip} disabled={!statement.trim()} onClick={() =>
            act(() => api(`/api/contracts/${c.id}/statement`, { method: 'POST', body: JSON.stringify({ body: statement }) }))}>
            Add statement
          </button>
        </div>
      )}

      {c.status === 'disputed' && <div className="mt-4"><DisputeEvidence contractId={c.id} /></div>}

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
          <span className="font-semibold text-amber-700">{'★'.repeat(r.stars)}</span> {r.body}
          <span className="text-xs text-slate-500"> — {r.reviewer}</span>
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
  const [svc, setSvc] = useState({ title: '', description: '', skills: '', price: '', deliveryDays: 3, status: 'active', images: [] as string[], videoUrl: '', videoPosterUrl: '' })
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
  if (!loaded) return <ViewSkeleton label="Loading contracts…" />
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
            placeholder="Skills (comma separated, max 10)" className="min-w-0 flex-1 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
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
              className="min-w-0 flex-1 rounded-2xl border border-slate-300 px-4 py-2 outline-none dark:border-slate-700 dark:bg-slate-800" />
            <input aria-label="Portfolio link" value={p.linkUrl} placeholder="https://…"
              onChange={(e) => setPortfolio(portfolio.map((x, j) => j === i ? { ...x, linkUrl: e.target.value } : x))}
              className="min-w-0 flex-1 rounded-2xl border border-slate-300 px-4 py-2 outline-none dark:border-slate-700 dark:bg-slate-800" />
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
          {profile && <button className="text-sm font-semibold text-red-600" onClick={async () => {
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
            placeholder="Skills (comma separated)" className="min-w-0 flex-1 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none dark:border-slate-700 dark:bg-slate-800" />
          <input aria-label="Service price in naira" inputMode="decimal" value={svc.price} onChange={(e) => setSvc({ ...svc, price: e.target.value })}
            placeholder="Price (₦500–₦1,000,000)" className="max-w-full w-48 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none dark:border-slate-700 dark:bg-slate-800" />
          <input aria-label="Delivery days" type="number" min="1" max="90" value={svc.deliveryDays}
            onChange={(e) => setSvc({ ...svc, deliveryDays: Number(e.target.value) })}
            className="max-w-full w-32 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none dark:border-slate-700 dark:bg-slate-800" />
          <select aria-label="Service status" value={svc.status} onChange={(e) => setSvc({ ...svc, status: e.target.value })}
            className="rounded-2xl border border-slate-300 px-4 py-2.5 capitalize dark:border-slate-700 dark:bg-slate-800">
            <option value="active">Active</option><option value="paused">Paused</option>
          </select>
        </div>
        <div className="mt-3 flex flex-wrap items-center gap-2">
          {svc.images.map((img) => <img loading="lazy" decoding="async" key={img} src={img} {...responsiveImg(img, '64px', [64, 128])} alt="Service photo" width={64} height={64} className="h-16 w-16 rounded-2xl object-cover" />)}
          <label className={`${chip} cursor-pointer`}>📷 Images (max 3)
            <input type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
              onChange={async (e) => {
                const f = e.target.files?.[0]
                if (!f || svc.images.length >= 3) return
                try { setSvc({ ...svc, images: [...svc.images, await upload(f)] }) } catch (err2) { err(err2) }
              }} />
          </label>
          {svc.images.length > 0 && <button className={chip} onClick={() => setSvc({ ...svc, images: [] })}>Clear images</button>}
          <VideoPicker value={svc} onChange={(v) => setSvc({ ...svc, ...v })} label="🎬 Showcase video" />
        </div>
        <div className="mt-3 flex flex-wrap gap-2">
          <button className={btn} disabled={!profile || !svc.title.trim() || !svc.price} onClick={async () => {
            const payload = { ...svc, skills: svc.skills.split(',').map((s) => s.trim()).filter(Boolean) }
            try {
              if (editingSvc) await api(`/api/services/${editingSvc}`, { method: 'PATCH', body: JSON.stringify(payload) })
              else await api('/api/services', { method: 'POST', body: JSON.stringify(payload) })
              setSvc({ title: '', description: '', skills: '', price: '', deliveryDays: 3, status: 'active', images: [], videoUrl: '', videoPosterUrl: '' })
              setEditingSvc(null); await load()
            } catch (e) { err(e) }
          }}>{editingSvc ? 'Save service' : 'Publish service'}</button>
          {editingSvc && <button className={chip} onClick={() => {
            setEditingSvc(null)
            setSvc({ title: '', description: '', skills: '', price: '', deliveryDays: 3, status: 'active', images: [], videoUrl: '', videoPosterUrl: '' })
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
                {sv.featured && <span className="ml-2 rounded-full bg-amber-700 px-2 py-0.5 text-[11px] font-bold text-white">Featured</span>}
              </span>
              <button className={chip} onClick={() => {
                setEditingSvc(sv.id)
                setSvc({ title: sv.title, description: sv.description, skills: sv.skills.join(', '), price: String(sv.priceKobo / 100), deliveryDays: sv.deliveryDays, status: sv.status, images: sv.images, videoUrl: sv.videoUrl ?? '', videoPosterUrl: sv.videoPosterUrl ?? '' })
              }}>Edit</button>
              {sv.status === 'active' && (
                <button className={chip} onClick={async () => {
                  try { await api(`/api/services/${sv.id}/feature`, { method: 'POST', body: JSON.stringify({ useCredit: true }) }, idem()); await load() } catch (e) { err(e) }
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
