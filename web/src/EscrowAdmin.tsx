import { useCallback, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { EmptyState, ViewSkeleton, api, btn, btnDanger, btnGhost, card, chip, input, smallBtn, toast } from './ui'
import { StepUpPrompt, stepUpReady } from './Trust'

// Admin escrow dashboard: summary cards, searchable/filterable contract
// list (the dispute queue is the "Disputed" filter), a detail drawer
// with parties/timeline/ledger references, and release / refund /
// freeze / unfreeze actions behind confirm + step-up. All money is
// test mode; amounts are kobo. The server is the authority — buttons
// follow the can* flags it returns and every action is re-checked
// (admin, state machine, frozen, step-up, idempotency) server-side.

const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const num = (n: number) => (n ?? 0).toLocaleString()
const idem = () => (crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}-${Math.random()}`)
const err = (e: unknown) => toast(e instanceof Error ? e.message : 'Something went wrong', 'error')
const pretty = (s: string) => s.replaceAll('_', ' ')

type Party = { id: number; name: string; username: string; email: string }
type EscrowRow = {
  contractId: number; title: string; sourceType: string; kind: string
  status: string; escrowState: string; frozen: boolean; frozenAt?: string; freezeReason?: string
  client: Party; freelancer: Party
  amountKobo: number; releasedKobo: number; refundedKobo: number; remainingKobo: number
  commissionBps: number; reference: string; latestReference: string
  resolution?: string; deliveredAt?: string; createdAt: string; updatedAt: string
  canRelease: boolean; canRefund: boolean; canFreeze: boolean; canUnfreeze: boolean; canSplit: boolean; selfParty: boolean
}
type Bucket = { count: number; amountKobo: number }
type Summary = {
  testMode: boolean; held: Bucket; disputed: Bucket; frozen: Bucket
  released: Bucket; refunded: Bucket
  escrowAccountKobo: number; platformKobo: number; byStatus: Record<string, number>
}
type LedgerTx = {
  id: number; reference: string; kind: string; actor: string
  grossKobo: number; feeKobo: number; memo: string; createdAt: string
  entries: { accountId: string; amountKobo: number; balanceAfterKobo: number }[]
}
type Detail = {
  contract: EscrowRow
  deliveries?: { id: number; note: string; linkUrl: string; createdAt: string }[]
  statements?: { id: number; user: string; kind: string; body: string; createdAt: string }[]
  ledger: LedgerTx[]
  timeline: { kind: string; title: string; detail?: string; actor?: string; reference?: string; createdAt: string }[]
}

type Filter = 'all' | 'held' | 'disputed' | 'frozen' | 'released' | 'refunded'
type Action = 'release' | 'refund' | 'freeze' | 'unfreeze' | 'split'
type Sort = 'queue' | 'newest' | 'oldest' | 'amount_desc' | 'amount_asc'

const STATE_STYLE: Record<string, string> = {
  held: 'bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-300',
  disputed: 'bg-red-100 text-red-700 dark:bg-red-950 dark:text-red-300',
  frozen: 'bg-sky-100 text-sky-800 dark:bg-sky-950 dark:text-sky-300',
  released: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300',
  refunded: 'bg-slate-200 text-slate-700 dark:bg-slate-800 dark:text-slate-300',
  resolved: 'bg-violet-100 text-violet-700 dark:bg-violet-950 dark:text-violet-300',
}

function StatePill({ row }: { row: EscrowRow }) {
  return (
    <span className={`inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-xs font-bold capitalize ${STATE_STYLE[row.escrowState] ?? STATE_STYLE.held}`}>
      {row.frozen && row.escrowState !== 'frozen' ? '❄ ' : ''}{pretty(row.escrowState)}
      {row.escrowState === 'held' || row.escrowState === 'frozen'
        ? <span className="font-semibold normal-case opacity-75">· {pretty(row.status)}</span> : null}
    </span>
  )
}

export function EscrowAdmin() {
  const [summary, setSummary] = useState<Summary | null>(null)
  const [rows, setRows] = useState<EscrowRow[]>([])
  const [total, setTotal] = useState(0)
  const [filter, setFilter] = useState<Filter>('all')
  const [q, setQ] = useState('')
  const [sort, setSort] = useState<Sort>('queue')
  const [splitPct, setSplitPct] = useState(50)
  const [exporting, setExporting] = useState(false)
  const [loading, setLoading] = useState(true)
  const [detail, setDetail] = useState<Detail | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [pending, setPending] = useState<{ row: EscrowRow; action: Action } | null>(null)
  const [reason, setReason] = useState('')
  const [busy, setBusy] = useState(false)
  const [totpEnabled, setTotpEnabled] = useState<boolean | null>(null)
  const [stepPassword, setStepPassword] = useState('')
  const [stepCode, setStepCode] = useState('')

  const load = useCallback(async () => {
    const params = new URLSearchParams({ status: filter, limit: '50', sort })
    if (q.trim()) params.set('q', q.trim())
    const [sum, list] = await Promise.all([
      api<Summary>('/api/admin/escrow/summary'),
      api<{ total: number; contracts: EscrowRow[] }>(`/api/admin/escrow?${params}`),
    ])
    setSummary(sum); setRows(list.contracts); setTotal(list.total)
  }, [filter, q, sort])

  // Debounce search/filter reloads a touch so typing doesn't spam.
  useEffect(() => {
    const t = setTimeout(() => {
      load().catch(err).finally(() => setLoading(false))
    }, q ? 300 : 0)
    return () => clearTimeout(t)
  }, [load, q])

  useEffect(() => {
    if (!detail && !pending) return
    const prev = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') { setDetail(null); if (!busy) setPending(null) }
    }
    window.addEventListener('keydown', onKey)
    return () => { document.body.style.overflow = prev; window.removeEventListener('keydown', onKey) }
  }, [detail, pending, busy])

  useEffect(() => {
    api<{ totpEnabled: boolean }>('/api/security/status')
      .then((st) => setTotpEnabled(st.totpEnabled))
      .catch(() => setTotpEnabled(false))
  }, [])

  const openDetail = async (row: EscrowRow) => {
    setDetailLoading(true)
    try {
      setDetail(await api<Detail>(`/api/admin/escrow/${row.contractId}`))
    } catch (e) { err(e) } finally { setDetailLoading(false) }
  }

  const loadMore = async () => {
    const params = new URLSearchParams({ status: filter, limit: '50', sort, offset: String(rows.length) })
    if (q.trim()) params.set('q', q.trim())
    try {
      const list = await api<{ total: number; contracts: EscrowRow[] }>(`/api/admin/escrow?${params}`)
      setRows((prev) => [...prev, ...list.contracts]); setTotal(list.total)
    } catch (e) { err(e) }
  }

  const exportCsv = async () => {
    setExporting(true)
    try {
      const params = new URLSearchParams({ status: filter, sort })
      if (q.trim()) params.set('q', q.trim())
      const res = await fetch(`/api/admin/escrow/export?${params}`, { credentials: 'same-origin' })
      if (!res.ok) throw new Error('Export failed')
      const url = URL.createObjectURL(await res.blob())
      const a = document.createElement('a')
      a.href = url; a.download = 'kudicircle-escrow.csv'; a.click()
      URL.revokeObjectURL(url)
      toast('Escrow CSV exported (test mode)', 'success')
    } catch (e) { err(e) } finally { setExporting(false) }
  }

  const startAction = (row: EscrowRow, action: Action) => {
    setPending({ row, action }); setReason(''); setStepPassword(''); setStepCode(''); setSplitPct(50)
  }

  const reasonRequired = pending !== null &&
    (pending.action === 'refund' || pending.action === 'freeze' || pending.action === 'split' || pending.row.status === 'disputed')

  const runAction = async () => {
    if (!pending) return
    const { row, action } = pending
    if (reasonRequired && !reason.trim()) { toast('A written reason is required for this action', 'error'); return }
    setBusy(true)
    try {
      const res = await api<{ status: string; reference?: string }>(
        `/api/admin/escrow/${row.contractId}/${action}`,
        {
          method: 'POST',
          body: JSON.stringify({
            reason: reason.trim(),
            password: totpEnabled ? undefined : stepPassword,
            twoFactorCode: totpEnabled ? stepCode : undefined,
            freelancerKobo: action === 'split'
              ? Math.round(row.remainingKobo * splitPct / 100) : undefined,
          }),
        }, idem())
      toast(
        action === 'release' ? `Escrow released for contract #${row.contractId}${res.reference ? ` · ${res.reference}` : ''} (test mode)`
          : action === 'refund' ? `Escrow refunded for contract #${row.contractId}${res.reference ? ` · ${res.reference}` : ''} (test mode)`
            : action === 'split' ? `Escrow split for contract #${row.contractId}${res.reference ? ` · ${res.reference}` : ''} (test mode)`
            : action === 'freeze' ? `Escrow frozen for contract #${row.contractId} — release is blocked`
              : `Escrow unfrozen for contract #${row.contractId}`,
        'success')
      setPending(null); setStepPassword(''); setStepCode('')
      await load()
      if (detail?.contract.contractId === row.contractId) await openDetail(row)
    } catch (e) { err(e) } finally { setBusy(false) }
  }

  const cards: { key: Filter; label: string; bucket?: Bucket; hint: string; alert?: boolean }[] = [
    { key: 'held', label: 'Held in escrow', bucket: summary?.held, hint: 'awaiting delivery / review' },
    { key: 'disputed', label: 'Dispute queue', bucket: summary?.disputed, hint: 'needs an admin decision', alert: (summary?.disputed.count ?? 0) > 0 },
    { key: 'frozen', label: 'Frozen', bucket: summary?.frozen, hint: 'release blocked by admin' },
    { key: 'released', label: 'Released', bucket: summary?.released, hint: 'paid to freelancers (gross)' },
    { key: 'refunded', label: 'Refunded', bucket: summary?.refunded, hint: 'returned to clients' },
  ]
  const filters: [Filter, string][] = [
    ['all', 'All'], ['held', 'Held'], ['disputed', `Disputed${summary?.disputed.count ? ` (${summary.disputed.count})` : ''}`],
    ['frozen', 'Frozen'], ['released', 'Released'], ['refunded', 'Refunded'],
  ]

  const actionButtons = (row: EscrowRow, big = false) => (
    <div className="flex flex-wrap gap-2">
      <button className={big ? btnGhost : smallBtn} onClick={() => void openDetail(row)}>Details</button>
      {row.canRelease && (
        <button className={big ? btn : smallBtn} onClick={() => startAction(row, 'release')}>
          {row.status === 'disputed' ? 'Resolve: release' : 'Release'}
        </button>
      )}
      {row.canRefund && (
        <button className={big ? btnDanger : smallBtn} onClick={() => startAction(row, 'refund')}>
          {row.status === 'disputed' ? 'Resolve: refund' : 'Refund'}
        </button>
      )}
      {row.canSplit && (
        <button className={big ? btnGhost : smallBtn} onClick={() => startAction(row, 'split')}>
          {row.status === 'disputed' ? 'Resolve: split' : 'Split'}
        </button>
      )}
      {row.canFreeze && <button className={big ? btnGhost : smallBtn} onClick={() => startAction(row, 'freeze')}>❄ Freeze</button>}
      {row.canUnfreeze && <button className={big ? btnGhost : smallBtn} onClick={() => startAction(row, 'unfreeze')}>Unfreeze</button>}
      {row.selfParty && (row.status === 'disputed' || row.remainingKobo > 0) && (
        <span className="self-center text-xs font-semibold text-slate-500">Your contract — another admin must act</span>
      )}
    </div>
  )

  return (
    <section aria-label="Admin escrow dashboard">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">Escrow</h2>
        <p className="text-sm text-slate-500">
          🧪 Test mode — no real money.
          {summary && <> Escrow account {naira(summary.escrowAccountKobo)} · platform {naira(summary.platformKobo)}.</>}
        </p>
        <span className="ml-auto flex gap-2">
          <button className={chip} disabled={exporting} onClick={() => void exportCsv()}>
            {exporting ? 'Exporting…' : '⬇ Export CSV'}
          </button>
          <button className={chip} onClick={() => load().catch(err)}>↻ Refresh</button>
        </span>
      </div>

      {/* Summary cards double as filters */}
      <div className="mt-3 grid grid-cols-2 gap-2 sm:grid-cols-3 xl:grid-cols-5">
        {cards.map((c) => (
          <button key={c.key} aria-pressed={filter === c.key} onClick={() => setFilter(filter === c.key ? 'all' : c.key)}
            className={`rounded-3xl border p-3 text-left transition sm:p-4 ${
              filter === c.key
                ? 'border-amber-600 bg-amber-50 dark:border-amber-500 dark:bg-amber-950/40'
                : 'border-slate-200/80 bg-white hover:border-amber-300 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-amber-700'}`}>
            <span className={`text-xs font-bold uppercase tracking-wide ${c.alert ? 'text-red-600 dark:text-red-400' : 'text-slate-500'}`}>
              {c.label}{c.alert ? ' ⚠' : ''}
            </span>
            <span className="mt-1 block text-lg font-extrabold text-slate-900 dark:text-white">
              {c.bucket ? naira(c.bucket.amountKobo) : '…'}
            </span>
            <span className="block text-xs text-slate-500">
              {c.bucket ? `${num(c.bucket.count)} contract${c.bucket.count === 1 ? '' : 's'} · ` : ''}{c.hint}
            </span>
          </button>
        ))}
      </div>

      {/* Filters + search */}
      <div className="mt-4 flex flex-wrap gap-2">
        {filters.map(([key, label]) => (
          <button key={key} aria-pressed={filter === key} onClick={() => setFilter(key)}
            className={`min-h-11 shrink-0 whitespace-nowrap rounded-full px-4 py-2 text-sm font-bold ${
              filter === key ? 'bg-amber-700 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>{label}</button>
        ))}
        <input aria-label="Search escrow by reference, contract id, title or party"
          value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="Search KC-TXN-…, #contract, title, name, @username, email…"
          className="min-h-11 min-w-0 w-full flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm sm:w-auto dark:border-slate-700 dark:bg-slate-800" />
        <select aria-label="Sort escrow contracts" value={sort}
          onChange={(e) => setSort(e.target.value as Sort)}
          className="min-h-11 shrink-0 rounded-full border border-slate-300 px-3 py-2 text-sm font-semibold dark:border-slate-700 dark:bg-slate-800">
          <option value="queue">Disputes first</option>
          <option value="newest">Newest</option>
          <option value="oldest">Oldest</option>
          <option value="amount_desc">Largest held</option>
          <option value="amount_asc">Smallest held</option>
        </select>
      </div>
      {filter === 'disputed' && (
        <p className="mt-3 rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-700 dark:bg-red-950 dark:text-red-300">
          Dispute queue — oldest first. Open a contract to read both statements, then resolve by releasing to the freelancer or refunding the client (a written reason is required and both parties are notified).
        </p>
      )}
      <p className="mt-3 text-sm text-slate-500">
        Showing {num(rows.length)} of {num(total)} contract{total === 1 ? '' : 's'}
        {filter !== 'all' ? ` · ${pretty(filter)}` : ''}{q.trim() ? ` · matching “${q.trim()}”` : ''}
      </p>

      {loading && rows.length === 0 ? <ViewSkeleton label="Loading escrow…" />
        : rows.length === 0 ? (
          <div className="mt-4"><EmptyState title="No escrow contracts match." hint="Try another filter or clear the search." /></div>
        ) : (
          <ul className="mt-3 space-y-3">
            {rows.map((row) => (
              <li key={row.contractId} className={`${card} !p-4`}>
                <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
                  <div className="min-w-0 flex-1">
                    <p className="break-words font-bold text-slate-900 dark:text-white">
                      {row.title} <span className="font-semibold text-slate-400">#{row.contractId}</span>
                    </p>
                    <p className="mt-0.5 break-words text-sm text-slate-500">
                      {row.client.name} <span className="text-slate-400">@{row.client.username}</span>
                      {' → '}{row.freelancer.name} <span className="text-slate-400">@{row.freelancer.username}</span>
                    </p>
                    <p className="mt-0.5 break-all font-mono text-xs text-slate-400">
                      {row.reference || 'no ledger reference yet'}
                      {row.latestReference && row.latestReference !== row.reference ? ` · latest ${row.latestReference}` : ''}
                    </p>
                  </div>
                  <div className="text-right">
                    <p className="text-lg font-extrabold text-slate-900 dark:text-white">
                      {naira(row.remainingKobo)}
                      <span className="block text-xs font-semibold text-slate-500">
                        of {naira(row.amountKobo)} still held
                      </span>
                    </p>
                    <StatePill row={row} />
                  </div>
                </div>
                {(row.releasedKobo > 0 || row.refundedKobo > 0 || row.frozen) && (
                  <p className="mt-2 text-xs text-slate-500">
                    {row.releasedKobo > 0 && <>Released {naira(row.releasedKobo)} </>}
                    {row.refundedKobo > 0 && <>· Refunded {naira(row.refundedKobo)} </>}
                    {row.frozen && <>· ❄ Frozen{row.frozenAt ? ` ${row.frozenAt} UTC` : ''}{row.freezeReason ? `: ${row.freezeReason}` : ''}</>}
                  </p>
                )}
                <p className="mt-1 text-xs text-slate-400">Updated {row.updatedAt} UTC · created {row.createdAt} UTC</p>
                <div className="mt-3">{actionButtons(row)}</div>
              </li>
            ))}
          </ul>
        )}

      {rows.length < total && (
        <button className={`${btnGhost} mt-4 w-full sm:w-auto`} onClick={() => void loadMore()}>
          Load more ({num(rows.length)} of {num(total)})
        </button>
      )}

      {/* Detail drawer */}
      {(detail || detailLoading) && createPortal(
        <div className="fixed inset-0 z-40 flex justify-end bg-slate-950/50" role="dialog" aria-modal="true"
          aria-label="Escrow contract detail" onClick={() => setDetail(null)}>
          <div className="h-full w-full max-w-xl overflow-y-auto bg-white p-4 shadow-xl sm:p-6 dark:bg-slate-900"
            onClick={(e) => e.stopPropagation()}>
            <div className="flex items-start gap-3">
              <h3 className="min-w-0 flex-1 break-words text-lg font-extrabold text-slate-900 dark:text-white">
                {detail ? `${detail.contract.title} #${detail.contract.contractId}` : 'Loading…'}
              </h3>
              <button className={chip} aria-label="Close detail" onClick={() => setDetail(null)}>✕</button>
            </div>
            {detailLoading && !detail ? <ViewSkeleton label="Loading contract…" /> : detail && (
              <div className="mt-3 space-y-5 text-sm">
                <div className="flex flex-wrap items-center gap-2">
                  <StatePill row={detail.contract} />
                  <span className="break-all font-mono text-xs text-slate-400">{detail.contract.reference}</span>
                </div>
                <dl className="grid grid-cols-2 gap-2">
                  {[
                    ['Contract amount', naira(detail.contract.amountKobo)],
                    ['Still in escrow', naira(detail.contract.remainingKobo)],
                    ['Released', naira(detail.contract.releasedKobo)],
                    ['Refunded', naira(detail.contract.refundedKobo)],
                    ['Commission', `${(detail.contract.commissionBps / 100).toFixed(2).replace(/\.?0+$/, '')}% on release`],
                    ['Freelancer would net', naira(detail.contract.remainingKobo -
                      Math.floor(detail.contract.remainingKobo * detail.contract.commissionBps / 10000))],
                  ].map(([k, v]) => (
                    <div key={k} className="rounded-2xl bg-slate-50 px-3 py-2 dark:bg-slate-800/60">
                      <dt className="text-xs font-bold uppercase tracking-wide text-slate-500">{k}</dt>
                      <dd className="font-extrabold text-slate-900 dark:text-white">{v}</dd>
                    </div>
                  ))}
                </dl>
                <div className="grid gap-2 sm:grid-cols-2">
                  {([['Client', detail.contract.client], ['Freelancer', detail.contract.freelancer]] as const).map(([label, p]) => (
                    <div key={label} className="rounded-2xl border border-slate-200 p-3 dark:border-slate-800">
                      <p className="text-xs font-bold uppercase tracking-wide text-slate-500">{label}</p>
                      <p className="break-words font-bold text-slate-900 dark:text-white">{p.name}</p>
                      <p className="break-all text-xs text-slate-500">@{p.username} · {p.email} · #{p.id}</p>
                    </div>
                  ))}
                </div>
                {detail.contract.frozen && (
                  <p className="rounded-2xl bg-sky-50 px-4 py-3 font-semibold text-sky-800 dark:bg-sky-950 dark:text-sky-300">
                    ❄ Frozen{detail.contract.frozenAt ? ` since ${detail.contract.frozenAt} UTC` : ''}
                    {detail.contract.freezeReason ? ` — ${detail.contract.freezeReason}` : ''}. Release is blocked; refund or unfreeze to proceed.
                  </p>
                )}
                {detail.contract.resolution && (
                  <p className="rounded-2xl bg-violet-50 px-4 py-3 text-violet-800 dark:bg-violet-950 dark:text-violet-300">
                    <b>Resolution:</b> {detail.contract.resolution}
                  </p>
                )}
                <div>{actionButtons(detail.contract, true)}</div>

                {!!detail.statements?.length && (
                  <section aria-label="Dispute statements">
                    <h4 className="font-extrabold text-slate-900 dark:text-white">Statements</h4>
                    <ul className="mt-2 space-y-2">
                      {detail.statements.map((st) => (
                        <li key={st.id} className="rounded-2xl bg-slate-50 px-3 py-2 dark:bg-slate-800/60">
                          <b>{st.user}</b> <span className="text-xs text-slate-500">· {pretty(st.kind)} · {st.createdAt} UTC</span>
                          <span className="block whitespace-pre-wrap break-words text-slate-600 dark:text-slate-300">{st.body}</span>
                        </li>
                      ))}
                    </ul>
                  </section>
                )}

                <section aria-label="Ledger entries">
                  <h4 className="font-extrabold text-slate-900 dark:text-white">Ledger</h4>
                  {detail.ledger.length === 0 ? <p className="mt-1 text-slate-500">No ledger transactions yet.</p> : (
                    <ul className="mt-2 space-y-2">
                      {detail.ledger.map((tx) => (
                        <li key={tx.id} className="rounded-2xl border border-slate-200 p-3 dark:border-slate-800">
                          <p className="flex flex-wrap items-baseline gap-x-2">
                            <b className="capitalize text-slate-900 dark:text-white">{pretty(tx.kind)}</b>
                            <span className="font-bold">{naira(tx.grossKobo)}</span>
                            {tx.feeKobo > 0 && <span className="text-xs text-slate-500">fee {naira(tx.feeKobo)}</span>}
                            <span className="break-all font-mono text-xs text-slate-400">{tx.reference}</span>
                          </p>
                          <p className="text-xs text-slate-500">{tx.memo} · by {tx.actor} · {tx.createdAt} UTC</p>
                          <ul className="mt-1 space-y-0.5 font-mono text-xs text-slate-500">
                            {tx.entries.map((e, i) => (
                              <li key={i} className="flex justify-between gap-2">
                                <span className="break-all">{e.accountId}</span>
                                <span className={e.amountKobo >= 0 ? 'text-emerald-600 dark:text-emerald-400' : 'text-red-600 dark:text-red-400'}>
                                  {e.amountKobo >= 0 ? '+' : '−'}{naira(Math.abs(e.amountKobo))}
                                </span>
                              </li>
                            ))}
                          </ul>
                        </li>
                      ))}
                    </ul>
                  )}
                </section>

                <section aria-label="Timeline">
                  <h4 className="font-extrabold text-slate-900 dark:text-white">Timeline</h4>
                  <ol className="mt-2 space-y-2 border-l-2 border-slate-200 pl-4 dark:border-slate-800">
                    {detail.timeline.map((ev, i) => (
                      <li key={i} className="relative">
                        <span className="absolute -left-[21px] top-1.5 h-2.5 w-2.5 rounded-full bg-amber-600" />
                        <p className="break-words"><b className="capitalize text-slate-900 dark:text-white">{ev.title}</b>
                          {ev.actor && <span className="text-slate-500"> · {ev.actor}</span>}
                          <span className="block text-xs text-slate-400">
                            {ev.createdAt} UTC{ev.reference ? ` · ${ev.reference}` : ''}
                          </span>
                        </p>
                        {ev.detail && <p className="whitespace-pre-wrap break-words text-slate-500">{ev.detail}</p>}
                      </li>
                    ))}
                  </ol>
                </section>
              </div>
            )}
          </div>
        </div>, document.body)}

      {/* Confirm + step-up modal */}
      {pending && createPortal(
        <div className="fixed inset-0 z-50 flex items-end justify-center bg-slate-950/50 p-3 sm:items-center"
          role="dialog" aria-modal="true" aria-label={`Confirm escrow ${pending.action}`}
          onClick={() => !busy && setPending(null)}>
          <div className="max-h-[92dvh] w-full max-w-md overflow-y-auto overscroll-contain rounded-3xl bg-white p-5 shadow-xl dark:bg-slate-900"
            onClick={(e) => e.stopPropagation()}>
            <h3 className="text-lg font-extrabold capitalize text-slate-900 dark:text-white">
              {pending.row.status === 'disputed' && (pending.action === 'release' || pending.action === 'refund')
                ? `Resolve dispute: ${pending.action}` : `${pending.action} escrow`}
            </h3>
            <p className="mt-2 break-words text-sm text-slate-600 dark:text-slate-300">
              Contract <b>#{pending.row.contractId}</b> “{pending.row.title}” — {naira(pending.row.remainingKobo)} held
              ({pending.row.client.name} → {pending.row.freelancer.name}).{' '}
              {pending.action === 'release' && <>The freelancer receives {naira(pending.row.remainingKobo -
                Math.floor(pending.row.remainingKobo * pending.row.commissionBps / 10000))} after commission. This cannot be undone.</>}
              {pending.action === 'refund' && <>The full held amount returns to the client. This cannot be undone.</>}
              {pending.action === 'freeze' && <>Release will be blocked until you unfreeze. Refund stays available.</>}
              {pending.action === 'unfreeze' && <>Release will be possible again.</>}
              {pending.action === 'split' && <>Part goes to the freelancer, the rest refunds to the client. This cannot be undone.</>}
              {' '}Test mode.
            </p>
            {pending.action === 'split' && (
              <div className="mt-4 rounded-2xl bg-slate-50 p-3 dark:bg-slate-800/60">
                <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200">
                  Freelancer share: {splitPct}% ({naira(Math.round(pending.row.remainingKobo * splitPct / 100))} before commission)
                  <input type="range" min={1} max={99} value={splitPct} aria-label="Freelancer share percent"
                    onChange={(e) => setSplitPct(Number(e.target.value))} className="mt-2 w-full" />
                </label>
                <p className="mt-1 text-sm text-slate-500">
                  Client refunded {naira(pending.row.remainingKobo - Math.round(pending.row.remainingKobo * splitPct / 100))}.
                </p>
              </div>
            )}
            <label className="mt-4 block text-sm font-semibold text-slate-700 dark:text-slate-200">
              Reason{reasonRequired ? ' (required, shown to both parties and audit-logged)' : ' (optional, audit-logged)'}
              <textarea aria-label="Reason for this escrow action" value={reason}
                onChange={(e) => setReason(e.target.value)} maxLength={2000} rows={3}
                placeholder={pending.action === 'freeze' ? 'e.g. fraud check on the client account'
                  : pending.action === 'refund' ? 'e.g. delivery did not match the agreed scope'
                    : 'e.g. work delivered as agreed'}
                className={`${input} mt-1`} />
            </label>
            <div className="mt-4">
              <StepUpPrompt totpEnabled={totpEnabled} password={stepPassword} setPassword={setStepPassword}
                code={stepCode} setCode={setStepCode} actionLabel={`this escrow ${pending.action}`} />
            </div>
            <div className="mt-5 flex flex-wrap gap-2">
              <button className={pending.action === 'refund' ? btnDanger : btn} disabled={busy ||
                !stepUpReady(totpEnabled, stepPassword, stepCode) || (reasonRequired && !reason.trim())}
                onClick={() => void runAction()}>
                {busy ? 'Working…' : `Confirm ${pending.action}`}
              </button>
              <button className={btnGhost} disabled={busy} onClick={() => setPending(null)}>Cancel</button>
            </div>
          </div>
        </div>, document.body)}
    </section>
  )
}
