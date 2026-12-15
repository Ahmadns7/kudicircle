import { useCallback, useEffect, useRef, useState } from 'react'
import { EmptyState, toast } from './ui'

// Batch C (41-60): jobs/contracts/messaging hub. Lazy-load from App like
// Growth/Market:  const WorkHub = lazy(() => import('./Work'))
// Style constants + api/naira helpers duplicated locally (same pattern as
// App/Freelance/Market/Growth) to avoid circular imports.

const card = 'rounded-3xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-800 dark:bg-slate-900'
const input = 'w-full rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800'
const btn = 'inline-flex min-h-11 items-center justify-center rounded-full bg-amber-500 px-5 py-2 text-sm font-bold text-white transition enabled:hover:bg-amber-600 disabled:opacity-40'
const chip = 'inline-flex min-h-11 items-center justify-center rounded-full bg-slate-100 px-4 py-1.5 text-sm font-semibold dark:bg-slate-800'
const smallBtn = 'inline-flex min-h-9 items-center justify-center rounded-full bg-slate-100 px-3 py-1 text-xs font-semibold dark:bg-slate-800'

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, { headers: { 'Content-Type': 'application/json' }, ...init })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error ?? 'Something went wrong')
  return data as T
}
const post = <T,>(path: string, body?: unknown, idem?: string) =>
  api<T>(path, {
    method: 'POST',
    body: body === undefined ? undefined : JSON.stringify(body),
    headers: { 'Content-Type': 'application/json', ...(idem ? { 'Idempotency-Key': idem } : {}) },
  })

const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const errText = (e: unknown) => (e instanceof Error ? e.message : 'Something went wrong')
const when = (s?: string) => {
  if (!s) return ''
  const d = new Date(s.includes('T') ? s : s.replace(' ', 'T') + 'Z')
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString()
}
const newKey = () =>
  typeof crypto !== 'undefined' && 'randomUUID' in crypto
    ? crypto.randomUUID()
    : `${Date.now()}-${Math.random().toString(36).slice(2)}`

type Job = { id: number; clientId: number; title: string; budgetKobo: number; status: string; proposalCount: number }
type Question = { id: number; question: string; required: boolean; answer?: string }
type Template = { id: number; name: string; message: string; priceKobo: number; deliveryDays: number }
type Contract = { id: number; title: string; status: string; clientId: number; freelancerId: number; amountKobo: number }
type Person = { id: number; name: string; username: string }
type Msg = {
  id: number; fromId: number; toId: number; body: string; createdAt: string
  editedAt?: string; deleted: boolean; pinned: boolean; readByPeer: boolean
  reactions: Record<string, number>; myReaction?: string
}
type Quick = { id: number; title: string; body: string }
type Interview = {
  id: number; proposer: string; recipient: string; title: string; jobTitle?: string
  times: string[]; chosenTime?: string; status: string; mine: boolean
}

function useLoad<T>(path: string | null, deps: unknown[] = []) {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState('')
  const reload = useCallback(async () => {
    if (!path) { setData(null); return }
    try { setData(await api<T>(path)); setError('') } catch (e) { setError(errText(e)) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path, ...deps])
  useEffect(() => { void reload() }, [reload])
  return { data, error, reload, setData }
}

async function act(fn: () => Promise<unknown>, ok: string, after?: () => void) {
  try { await fn(); toast(ok, 'success'); after?.() } catch (e) { toast(errText(e), 'error') }
}

// ---------- Jobs & proposals (41-46) ----------

function JobsPanel({ user }: { user: any }) {
  const mine = useLoad<Job[]>('/api/jobs?mine=1')
  const open = useLoad<Job[]>('/api/jobs')
  const templates = useLoad<Template[]>('/api/me/proposal-templates')
  const [myJobId, setMyJobId] = useState(0)
  const [openJobId, setOpenJobId] = useState(0)
  const [draftQuestions, setDraftQuestions] = useState<{ question: string; required: boolean }[]>([])
  const [answers, setAnswers] = useState<Record<number, string>>({})
  const [edit, setEdit] = useState({ message: '', price: '', deliveryDays: 3 })

  const comparison = useLoad<any>(myJobId ? `/api/jobs/${myJobId}/proposal-comparison` : null)
  const myQuestions = useLoad<Question[]>(myJobId ? `/api/jobs/${myJobId}/screening-questions` : null)
  const openQuestions = useLoad<Question[]>(openJobId ? `/api/jobs/${openJobId}/screening-questions` : null)
  const openDetail = useLoad<any>(openJobId ? `/api/jobs/${openJobId}` : null)

  useEffect(() => {
    if (myQuestions.data) setDraftQuestions(myQuestions.data.map((q) => ({ question: q.question, required: q.required })))
  }, [myQuestions.data])
  useEffect(() => {
    const p = openDetail.data?.myProposal
    if (p) setEdit({ message: p.message, price: String(p.priceKobo / 100), deliveryDays: p.deliveryDays })
  }, [openDetail.data])

  const myProposal = openDetail.data?.myProposal

  return (
    <div className="space-y-4">
      <section className={card} aria-label="My jobs">
        <h2 className="text-lg font-extrabold">My jobs</h2>
        <label className="mt-3 block text-sm font-semibold">Job
          <select className={input} value={myJobId} onChange={(e) => setMyJobId(Number(e.target.value))}>
            <option value={0}>Choose one of your jobs…</option>
            {(mine.data ?? []).map((j) => (
              <option key={j.id} value={j.id}>{j.title} — {j.status} — {naira(j.budgetKobo)} — {j.proposalCount} proposals</option>
            ))}
          </select>
        </label>
        {mine.data?.length === 0 && <p className="mt-2 text-sm text-slate-500">No jobs yet. Post one from the Freelance tab.</p>}
        {myJobId > 0 && (
          <>
            <div className="mt-3 flex flex-wrap gap-2">
              {(['close', 'reopen', 'expire'] as const).map((a) => (
                <button key={a} className={chip} onClick={() => void act(
                  () => post(`/api/jobs/${myJobId}/${a}`), `Job ${a === 'reopen' ? 'reopened' : a + 'd'}`,
                  () => { void mine.reload(); void comparison.reload() })}>{a}</button>
              ))}
              <button className={chip} onClick={() => void act(
                () => post(`/api/jobs/${myJobId}/duplicate`), 'Job duplicated (screening questions copied)',
                () => void mine.reload())}>duplicate</button>
            </div>

            <h3 className="mt-5 font-bold">Screening questions</h3>
            <div className="mt-2 space-y-2">
              {draftQuestions.map((q, i) => (
                <div key={i} className="flex flex-wrap items-center gap-2">
                  <input className={`${input} min-w-52 flex-1`} value={q.question} maxLength={300}
                    aria-label={`Question ${i + 1}`} placeholder="e.g. Link to similar past work?"
                    onChange={(e) => setDraftQuestions(draftQuestions.map((x, j) => j === i ? { ...x, question: e.target.value } : x))} />
                  <label className="flex items-center gap-1 text-sm">
                    <input type="checkbox" checked={q.required}
                      onChange={(e) => setDraftQuestions(draftQuestions.map((x, j) => j === i ? { ...x, required: e.target.checked } : x))} />
                    required
                  </label>
                  <button className={smallBtn} onClick={() => setDraftQuestions(draftQuestions.filter((_, j) => j !== i))}>remove</button>
                </div>
              ))}
            </div>
            <div className="mt-2 flex flex-wrap gap-2">
              <button className={chip} disabled={draftQuestions.length >= 10}
                onClick={() => setDraftQuestions([...draftQuestions, { question: '', required: true }])}>+ question</button>
              <button className={btn} onClick={() => void act(
                () => api(`/api/jobs/${myJobId}/screening-questions`, {
                  method: 'PUT', body: JSON.stringify({ questions: draftQuestions.filter((q) => q.question.trim()) }),
                }), 'Screening questions saved', () => { void myQuestions.reload(); void comparison.reload() })}>
                Save questions</button>
            </div>

            <h3 className="mt-5 font-bold">Compare proposals</h3>
            {comparison.error && <p className="text-sm text-red-600">{comparison.error}</p>}
            {comparison.data?.summary && (
              <p className="mt-1 text-sm text-slate-500">
                {comparison.data.summary.count} proposals · budget {naira(comparison.data.summary.budgetKobo)}
                {comparison.data.summary.count > 0 && <> · prices {naira(comparison.data.summary.minPriceKobo)}–
                  {naira(comparison.data.summary.maxPriceKobo)} (median {naira(comparison.data.summary.medianPriceKobo)})
                  · avg {Number(comparison.data.summary.avgDeliveryDays).toFixed(1)} days</>}
              </p>
            )}
            <div className="mt-2 space-y-2">
              {(comparison.data?.proposals ?? []).map((p: any) => (
                <article key={p.proposalId} className="rounded-2xl border border-slate-200 p-3 dark:border-slate-700">
                  <p className="font-bold">{p.freelancer} <span className="font-normal text-slate-500">@{p.username}</span></p>
                  <p className="text-sm">{naira(p.priceKobo)} · {p.deliveryDays} days · {p.status}
                    {p.ratingCount > 0 && <> · ★ {Number(p.ratingAvg).toFixed(1)} ({p.ratingCount})</>}
                    {' '}· {p.completedCount} completed
                    {p.skillOverlap?.length > 0 && <> · matches {p.skillOverlap.join(', ')}</>}</p>
                  {p.message && <p className="mt-1 text-sm text-slate-600 dark:text-slate-300">{p.message}</p>}
                  {(p.answers ?? []).filter((a: Question) => a.answer).map((a: Question) => (
                    <p key={a.id} className="mt-1 text-sm"><span className="font-semibold">{a.question}</span> {a.answer}</p>
                  ))}
                </article>
              ))}
              {comparison.data?.proposals?.length === 0 && <EmptyState title="No proposals yet." />}
            </div>
          </>
        )}
      </section>

      <section className={card} aria-label="Open jobs and my proposal">
        <h2 className="text-lg font-extrabold">Open jobs — my proposal</h2>
        <label className="mt-3 block text-sm font-semibold">Job
          <select className={input} value={openJobId} onChange={(e) => setOpenJobId(Number(e.target.value))}>
            <option value={0}>Choose an open job…</option>
            {(open.data ?? []).filter((j) => j.clientId !== user?.id).map((j) => (
              <option key={j.id} value={j.id}>{j.title} — {naira(j.budgetKobo)}</option>
            ))}
          </select>
        </label>
        {openJobId > 0 && !myProposal && (
          <p className="mt-2 text-sm text-slate-500">You have no proposal on this job yet — send one from the Freelance tab,
            then answer its screening questions and manage it here.</p>
        )}
        {openJobId > 0 && myProposal && (
          <>
            <p className="mt-2 text-sm">Your proposal: <strong>{myProposal.status}</strong> · {naira(myProposal.priceKobo)} · {myProposal.deliveryDays} days</p>
            {(openQuestions.data ?? []).length > 0 && (
              <div className="mt-3 space-y-2">
                <h3 className="font-bold">Screening questions</h3>
                {(openQuestions.data ?? []).map((q) => (
                  <label key={q.id} className="block text-sm font-semibold">{q.question}{q.required ? ' *' : ''}
                    <textarea className={input} rows={2} maxLength={2000} value={answers[q.id] ?? ''}
                      onChange={(e) => setAnswers({ ...answers, [q.id]: e.target.value })} />
                  </label>
                ))}
                <button className={btn} disabled={myProposal.status !== 'pending'} onClick={() => void act(
                  () => post(`/api/jobs/${openJobId}/screening-answers`, {
                    answers: Object.entries(answers).map(([questionId, answer]) => ({ questionId: Number(questionId), answer })),
                  }), 'Answers saved')}>Save answers</button>
              </div>
            )}
            <div className="mt-4 space-y-2">
              <h3 className="font-bold">Edit / withdraw (pending only)</h3>
              {(templates.data ?? []).length > 0 && (
                <label className="block text-sm font-semibold">Apply a template
                  <select className={input} defaultValue="" onChange={(e) => {
                    const t = (templates.data ?? []).find((x) => x.id === Number(e.target.value))
                    if (t) setEdit({ message: t.message, price: t.priceKobo ? String(t.priceKobo / 100) : edit.price, deliveryDays: t.deliveryDays || edit.deliveryDays })
                  }}>
                    <option value="">Choose template…</option>
                    {(templates.data ?? []).map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
                  </select>
                </label>
              )}
              <textarea className={input} rows={3} maxLength={2000} value={edit.message} aria-label="Proposal message"
                onChange={(e) => setEdit({ ...edit, message: e.target.value })} />
              <div className="flex flex-wrap gap-2">
                <input className={`${input} w-36`} inputMode="decimal" value={edit.price} aria-label="Price in naira"
                  onChange={(e) => setEdit({ ...edit, price: e.target.value })} />
                <input className={`${input} w-28`} type="number" min={1} max={90} value={edit.deliveryDays} aria-label="Delivery days"
                  onChange={(e) => setEdit({ ...edit, deliveryDays: Number(e.target.value) })} />
                <button className={btn} disabled={myProposal.status !== 'pending'} onClick={() => void act(
                  () => post(`/api/proposals/${myProposal.id}/edit`, edit), 'Proposal updated',
                  () => void openDetail.reload())}>Save edit</button>
                <button className={chip} disabled={myProposal.status !== 'pending'} onClick={() => void act(
                  () => post(`/api/proposals/${myProposal.id}/withdraw`), 'Proposal withdrawn',
                  () => void openDetail.reload())}>Withdraw</button>
              </div>
            </div>
          </>
        )}
      </section>
    </div>
  )
}

// ---------- Contracts (47-52) ----------

function ContractsPanel({ user }: { user: any }) {
  const contracts = useLoad<Contract[]>('/api/contracts')
  const [id, setId] = useState(0)
  const [tip, setTip] = useState({ amount: '', note: '' })
  const [revisionNote, setRevisionNote] = useState('')
  const [resubmitNote, setResubmitNote] = useState('')
  const [noteBody, setNoteBody] = useState('')
  const [now, setNow] = useState(Date.now())

  const timeline = useLoad<any>(id ? `/api/contracts/${id}/timeline` : null)
  const revisions = useLoad<any>(id ? `/api/contracts/${id}/revisions` : null)
  const auto = useLoad<any>(id ? `/api/contracts/${id}/auto-approval` : null)
  const tips = useLoad<any>(id ? `/api/contracts/${id}/tips` : null)
  const notes = useLoad<any[]>(id ? `/api/contracts/${id}/notes` : null)
  const versions = useLoad<any>(id ? `/api/contracts/${id}/delivery-versions` : null)
  const refreshAll = () => { void timeline.reload(); void revisions.reload(); void auto.reload(); void tips.reload(); void notes.reload(); void versions.reload(); void contracts.reload() }

  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(t)
  }, [])

  const contract = (contracts.data ?? []).find((c) => c.id === id)
  const isClient = contract?.clientId === user?.id
  const deadlineMs = auto.data?.deadline ? new Date(auto.data.deadline).getTime() : 0
  const remainingH = deadlineMs ? Math.max(0, (deadlineMs - now) / 3600000) : 0

  return (
    <section className={card} aria-label="Contracts">
      <h2 className="text-lg font-extrabold">Contracts</h2>
      <label className="mt-3 block text-sm font-semibold">Contract
        <select className={input} value={id} onChange={(e) => setId(Number(e.target.value))}>
          <option value={0}>Choose a contract…</option>
          {(contracts.data ?? []).map((c) => (
            <option key={c.id} value={c.id}>{c.title} — {c.status} — {naira(c.amountKobo)}</option>
          ))}
        </select>
      </label>
      {contracts.data?.length === 0 && <p className="mt-2 text-sm text-slate-500">No contracts yet.</p>}
      {id > 0 && contract && (
        <div className="mt-4 space-y-5">
          {auto.data?.deadline && (
            <div className="rounded-2xl bg-amber-50 p-3 text-sm dark:bg-amber-950" role="status">
              <strong>Review window:</strong> delivered {when(auto.data.deliveredAt)} · ends {when(auto.data.deadline)}
              {remainingH > 0 ? <> · about {remainingH.toFixed(1)} hours left</> : <> · window passed</>}
              <br />{auto.data.note}
            </div>
          )}

          <div>
            <h3 className="font-bold">Activity timeline</h3>
            <ol className="mt-2 space-y-1.5 text-sm">
              {(timeline.data?.events ?? []).map((e: any, i: number) => (
                <li key={i}><span className="text-slate-500">{when(e.createdAt)}</span>{' '}
                  <strong className="capitalize">{e.title}</strong>{e.detail ? <> — {e.detail}</> : null}</li>
              ))}
            </ol>
          </div>

          <div>
            <h3 className="font-bold">Revisions ({revisions.data?.count ?? 0}
              {revisions.data?.allowance > 0 ? ` of ${revisions.data.allowance} included` : ''})</h3>
            <ul className="mt-1 space-y-1 text-sm">
              {(revisions.data?.revisions ?? []).map((r: any) => (
                <li key={r.id}>{when(r.createdAt)} — {r.note} <em>({r.status})</em>
                  {r.resubmitNote ? <> · resubmitted: {r.resubmitNote}</> : null}</li>
              ))}
            </ul>
            {isClient && contract.status === 'delivered' && (
              <div className="mt-2 flex flex-wrap gap-2">
                <input className={`${input} min-w-52 flex-1`} value={revisionNote} maxLength={2000}
                  placeholder="What should change?" aria-label="Revision note"
                  onChange={(e) => setRevisionNote(e.target.value)} />
                <button className={btn} onClick={() => void act(
                  () => post(`/api/contracts/${id}/revisions`, { note: revisionNote }),
                  'Revision requested', refreshAll)}>Request revision</button>
              </div>
            )}
            {!isClient && (revisions.data?.revisions ?? []).some((r: any) => r.status === 'pending') && (
              <div className="mt-2 flex flex-wrap gap-2">
                <input className={`${input} min-w-52 flex-1`} value={resubmitNote} maxLength={3000}
                  placeholder="What did you change?" aria-label="Resubmit note"
                  onChange={(e) => setResubmitNote(e.target.value)} />
                <button className={btn} onClick={() => void act(
                  () => post(`/api/contracts/${id}/revisions/resubmit`, { note: resubmitNote }),
                  'Resubmitted for review', refreshAll)}>Resubmit</button>
              </div>
            )}
          </div>

          <div>
            <h3 className="font-bold">Delivery versions</h3>
            {(versions.data?.versions ?? []).map((v: any) => (
              <div key={v.id} className="mt-1 text-sm">
                <strong>v{v.version}</strong> · {when(v.createdAt)}{v.note ? <> — {v.note}</> : null}
                {v.linkUrl ? <> · <a className="underline" href={v.linkUrl} target="_blank" rel="noreferrer">link</a></> : null}
                {(v.files ?? []).map((f: any) => (
                  <span key={f.id}> · <a className="underline" href={f.url}>file ({f.contentType}, {Math.ceil(f.sizeBytes / 1024)} KB)</a></span>
                ))}
              </div>
            ))}
            {versions.data?.versions?.length === 0 && <p className="text-sm text-slate-500">Nothing delivered yet.</p>}
          </div>

          <div>
            <h3 className="font-bold">Tips & bonuses {tips.data ? `(${naira(tips.data.totalKobo)} total)` : ''}</h3>
            <ul className="mt-1 space-y-1 text-sm">
              {(tips.data?.tips ?? []).map((t: any) => (
                <li key={t.id}>{when(t.createdAt)} — {naira(t.amountKobo)} · {t.memo}</li>
              ))}
            </ul>
            {isClient && (contract.status === 'in_progress' || contract.status === 'completed') && (
              <div className="mt-2 flex flex-wrap gap-2">
                <input className={`${input} w-32`} inputMode="decimal" value={tip.amount}
                  placeholder="₦ amount" aria-label="Tip amount in naira"
                  onChange={(e) => setTip({ ...tip, amount: e.target.value })} />
                <input className={`${input} min-w-40 flex-1`} value={tip.note} maxLength={500}
                  placeholder="Note (optional)" aria-label="Tip note"
                  onChange={(e) => setTip({ ...tip, note: e.target.value })} />
                <button className={btn} onClick={() => void act(
                  () => post(`/api/contracts/${id}/tip`, tip, newKey()),
                  'Tip sent from your wallet (test mode)', refreshAll)}>Send tip</button>
              </div>
            )}
            {isClient && contract.status === 'delivered' &&
              <p className="mt-1 text-sm text-slate-500">Tips open again once the contract is completed (or back in progress).</p>}
          </div>

          <div>
            <h3 className="font-bold">My private notes</h3>
            <p className="text-xs text-slate-500">Only you can see these — not the other party.</p>
            <ul className="mt-1 space-y-1 text-sm">
              {(notes.data ?? []).map((n: any) => (
                <li key={n.id} className="flex items-start gap-2">
                  <span className="flex-1">{n.body} <span className="text-slate-500">({when(n.updatedAt)})</span></span>
                  <button className={smallBtn} onClick={() => void act(
                    () => api(`/api/contracts/${id}/notes/${n.id}`, { method: 'DELETE' }),
                    'Note deleted', refreshAll)}>delete</button>
                </li>
              ))}
            </ul>
            <div className="mt-2 flex flex-wrap gap-2">
              <input className={`${input} min-w-52 flex-1`} value={noteBody} maxLength={3000}
                placeholder="Private note…" aria-label="Private note"
                onChange={(e) => setNoteBody(e.target.value)} />
              <button className={btn} onClick={() => void act(
                () => post(`/api/contracts/${id}/notes`, { body: noteBody }),
                'Note saved', () => { setNoteBody(''); refreshAll() })}>Add note</button>
            </div>
          </div>
        </div>
      )}
    </section>
  )
}

// ---------- Messages (53-58) ----------

const REACTIONS = ['❤️', '👍', '😂', '😮', '😢', '🙏']

function MessagesPanel({ user }: { user: any }) {
  const people = useLoad<Person[]>('/api/users')
  const prefs = useLoad<{ readReceipts: boolean }>('/api/me/message-prefs')
  const quick = useLoad<Quick[]>('/api/me/quick-replies')
  const [peerId, setPeerId] = useState(0)
  const [draft, setDraft] = useState('')
  const [query, setQuery] = useState('')
  const [hits, setHits] = useState<any[] | null>(null)
  const [typing, setTyping] = useState(false)
  const lastTypingSent = useRef(0)

  const convo = useLoad<Msg[]>(peerId ? `/api/conversations/${peerId}/messages` : null)
  const pinned = useLoad<Msg[]>(peerId ? `/api/conversations/${peerId}/pinned` : null)
  const refresh = useCallback(() => { void convo.reload(); void pinned.reload() }, [convo, pinned])

  // Poll typing + messages; mark read when a conversation is open.
  useEffect(() => {
    if (!peerId) return
    void post(`/api/conversations/${peerId}/read`).catch(() => {})
    const t = window.setInterval(() => {
      api<{ typing: boolean }>(`/api/conversations/${peerId}/typing`)
        .then((d) => setTyping(d.typing)).catch(() => {})
      void post(`/api/conversations/${peerId}/read`).catch(() => {})
      void convo.reload()
    }, 5000)
    return () => window.clearInterval(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [peerId])

  const onDraft = (v: string) => {
    setDraft(v)
    if (peerId && Date.now() - lastTypingSent.current > 3000) {
      lastTypingSent.current = Date.now()
      void post(`/api/conversations/${peerId}/typing`, { typing: v.length > 0 }).catch(() => {})
    }
  }

  const send = () => void act(async () => {
    await post(`/api/messages/${peerId}`, { body: draft })
    await post(`/api/conversations/${peerId}/typing`, { typing: false }).catch(() => {})
  }, 'Message sent', () => { setDraft(''); refresh() })

  return (
    <section className={card} aria-label="Messages">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-extrabold">Messages</h2>
        <label className="flex items-center gap-2 text-sm font-semibold">
          <input type="checkbox" checked={prefs.data?.readReceipts ?? true}
            onChange={(e) => void act(
              () => api('/api/me/message-prefs', { method: 'PUT', body: JSON.stringify({ readReceipts: e.target.checked }) }),
              e.target.checked ? 'Read receipts on' : 'Read receipts off — senders will not see when you read',
              () => void prefs.reload())} />
          Read receipts
        </label>
      </div>

      <div className="mt-3 flex flex-wrap gap-2">
        <input className={`${input} min-w-52 flex-1`} value={query} placeholder="Search your messages…"
          aria-label="Search your messages" onChange={(e) => setQuery(e.target.value)} />
        <button className={chip} onClick={() => void act(async () => {
          setHits(await api<any[]>(`/api/messages/search?q=${encodeURIComponent(query)}`))
        }, 'Search done')}>Search</button>
      </div>
      {hits && (
        <ul className="mt-2 space-y-1 text-sm">
          {hits.map((h) => (
            <li key={h.id}><button className="underline" onClick={() => setPeerId(h.peerId)}>{h.peerName}</button>
              {' '}· {when(h.createdAt)} — {h.body}</li>
          ))}
          {hits.length === 0 && <li className="text-slate-500">No matches in your conversations.</li>}
        </ul>
      )}

      <label className="mt-3 block text-sm font-semibold">Conversation with
        <select className={input} value={peerId} onChange={(e) => setPeerId(Number(e.target.value))}>
          <option value={0}>Choose a person…</option>
          {(people.data ?? []).filter((p) => p.id !== user?.id).map((p) => (
            <option key={p.id} value={p.id}>{p.name} (@{p.username})</option>
          ))}
        </select>
      </label>

      {peerId > 0 && (
        <>
          {(pinned.data ?? []).length > 0 && (
            <div className="mt-3 rounded-2xl bg-slate-50 p-3 text-sm dark:bg-slate-800" aria-label="Pinned messages">
              <strong>Pinned</strong>
              {(pinned.data ?? []).map((m) => <p key={m.id} className="mt-1">📌 {m.body}</p>)}
            </div>
          )}
          <div className="mt-3 space-y-2" aria-live="polite">
            {(convo.data ?? []).map((m) => {
              const mineMsg = m.fromId === user?.id
              return (
                <div key={m.id} className={`max-w-[85%] rounded-2xl p-3 text-sm ${mineMsg
                  ? 'ml-auto bg-amber-100 dark:bg-amber-900' : 'bg-slate-100 dark:bg-slate-800'}`}>
                  <p>{m.deleted ? <em className="text-slate-500">Message deleted</em> : m.body}</p>
                  <p className="mt-1 text-xs text-slate-500">{when(m.createdAt)}
                    {m.editedAt ? ' · edited' : ''}{m.pinned ? ' · 📌' : ''}
                    {mineMsg && !m.deleted ? (m.readByPeer ? ' · ✓✓ read' : ' · ✓ sent') : ''}</p>
                  {!m.deleted && (
                    <div className="mt-1 flex flex-wrap items-center gap-1">
                      {REACTIONS.map((kind) => (
                        <button key={kind} className={smallBtn} aria-label={`React ${kind}`}
                          aria-pressed={m.myReaction === kind}
                          onClick={() => void act(() => post(`/api/messages/item/${m.id}/reactions`, { kind }), 'Reaction updated', refresh)}>
                          {kind}{m.reactions[kind] ? ` ${m.reactions[kind]}` : ''}</button>
                      ))}
                      <button className={smallBtn} onClick={() => void act(
                        () => m.pinned
                          ? api(`/api/messages/item/${m.id}/pin`, { method: 'DELETE' })
                          : post(`/api/messages/item/${m.id}/pin`),
                        m.pinned ? 'Unpinned' : 'Pinned', refresh)}>{m.pinned ? 'unpin' : 'pin'}</button>
                      {mineMsg && (
                        <>
                          <button className={smallBtn} onClick={() => {
                            const body = window.prompt('Edit message', m.body)
                            if (body) void act(() => api(`/api/messages/item/${m.id}`, {
                              method: 'PATCH', body: JSON.stringify({ body }),
                            }), 'Message edited', refresh)
                          }}>edit</button>
                          <button className={smallBtn} onClick={() => void act(
                            () => api(`/api/messages/item/${m.id}`, { method: 'DELETE' }),
                            'Message deleted', refresh)}>delete</button>
                        </>
                      )}
                    </div>
                  )}
                </div>
              )
            })}
            {convo.data?.length === 0 && <EmptyState title="No messages yet." hint="Say hello below." />}
            {typing && <p className="text-sm italic text-slate-500">Typing…</p>}
          </div>

          {(quick.data ?? []).length > 0 && (
            <div className="mt-3 flex flex-wrap gap-2" aria-label="Quick replies">
              {(quick.data ?? []).map((q) => (
                <button key={q.id} className={chip} onClick={() => onDraft(q.body)}>{q.title}</button>
              ))}
            </div>
          )}
          <div className="mt-3 flex flex-wrap gap-2">
            <textarea className={`${input} min-w-52 flex-1`} rows={2} maxLength={2000} value={draft}
              placeholder="Write a message…" aria-label="Message"
              onChange={(e) => onDraft(e.target.value)} />
            <button className={btn} disabled={!draft.trim()} onClick={send}>Send</button>
          </div>
        </>
      )}
    </section>
  )
}

// ---------- Templates & quick replies (42, 59) ----------

function LibraryPanel() {
  const templates = useLoad<Template[]>('/api/me/proposal-templates')
  const quick = useLoad<Quick[]>('/api/me/quick-replies')
  const [tpl, setTpl] = useState({ name: '', message: '', price: '', deliveryDays: 3 })
  const [qr, setQr] = useState({ title: '', body: '' })

  return (
    <div className="space-y-4">
      <section className={card} aria-label="Proposal templates">
        <h2 className="text-lg font-extrabold">Proposal templates</h2>
        <ul className="mt-2 space-y-2 text-sm">
          {(templates.data ?? []).map((t) => (
            <li key={t.id} className="flex items-start gap-2">
              <span className="flex-1"><strong>{t.name}</strong>
                {t.priceKobo ? <> · {naira(t.priceKobo)}</> : null}
                {t.deliveryDays ? <> · {t.deliveryDays} days</> : null}
                <br />{t.message}</span>
              <button className={smallBtn} onClick={() => void act(
                () => api(`/api/me/proposal-templates/${t.id}`, { method: 'DELETE' }),
                'Template deleted', () => void templates.reload())}>delete</button>
            </li>
          ))}
          {templates.data?.length === 0 && <li className="text-slate-500">No templates yet.</li>}
        </ul>
        <div className="mt-3 space-y-2">
          <input className={input} value={tpl.name} maxLength={80} placeholder="Template name" aria-label="Template name"
            onChange={(e) => setTpl({ ...tpl, name: e.target.value })} />
          <textarea className={input} rows={3} maxLength={2000} value={tpl.message} placeholder="Proposal message…"
            aria-label="Template message" onChange={(e) => setTpl({ ...tpl, message: e.target.value })} />
          <div className="flex flex-wrap gap-2">
            <input className={`${input} w-36`} inputMode="decimal" value={tpl.price} placeholder="₦ price"
              aria-label="Template price in naira" onChange={(e) => setTpl({ ...tpl, price: e.target.value })} />
            <input className={`${input} w-28`} type="number" min={0} max={90} value={tpl.deliveryDays}
              aria-label="Template delivery days" onChange={(e) => setTpl({ ...tpl, deliveryDays: Number(e.target.value) })} />
            <button className={btn} onClick={() => void act(
              () => post('/api/me/proposal-templates', tpl), 'Template saved',
              () => { setTpl({ name: '', message: '', price: '', deliveryDays: 3 }); void templates.reload() })}>
              Save template</button>
          </div>
        </div>
      </section>

      <section className={card} aria-label="Quick replies">
        <h2 className="text-lg font-extrabold">Quick replies</h2>
        <ul className="mt-2 space-y-2 text-sm">
          {(quick.data ?? []).map((q) => (
            <li key={q.id} className="flex items-start gap-2">
              <span className="flex-1"><strong>{q.title}</strong><br />{q.body}</span>
              <button className={smallBtn} onClick={() => void act(
                () => api(`/api/me/quick-replies/${q.id}`, { method: 'DELETE' }),
                'Quick reply deleted', () => void quick.reload())}>delete</button>
            </li>
          ))}
          {quick.data?.length === 0 && <li className="text-slate-500">No quick replies yet.</li>}
        </ul>
        <div className="mt-3 space-y-2">
          <input className={input} value={qr.title} maxLength={80} placeholder="Short label, e.g. Thanks"
            aria-label="Quick reply title" onChange={(e) => setQr({ ...qr, title: e.target.value })} />
          <textarea className={input} rows={2} maxLength={2000} value={qr.body} placeholder="Reply text…"
            aria-label="Quick reply body" onChange={(e) => setQr({ ...qr, body: e.target.value })} />
          <button className={btn} onClick={() => void act(
            () => post('/api/me/quick-replies', qr), 'Quick reply saved',
            () => { setQr({ title: '', body: '' }); void quick.reload() })}>Save quick reply</button>
        </div>
      </section>
    </div>
  )
}

// ---------- Interviews (60) ----------

function InterviewsPanel({ user }: { user: any }) {
  const interviews = useLoad<Interview[]>('/api/interviews')
  const people = useLoad<Person[]>('/api/users')
  const myJobs = useLoad<Job[]>('/api/jobs?mine=1')
  const [form, setForm] = useState({ recipientId: 0, jobId: 0, title: '', times: ['', '', ''] })
  const [choice, setChoice] = useState<Record<number, string>>({})

  return (
    <section className={card} aria-label="Interviews">
      <h2 className="text-lg font-extrabold">Interview scheduling</h2>
      <div className="mt-3 space-y-2">
        {(interviews.data ?? []).map((iv) => (
          <article key={iv.id} className="rounded-2xl border border-slate-200 p-3 text-sm dark:border-slate-700">
            <p><strong>{iv.title}</strong>{iv.jobTitle ? <> · {iv.jobTitle}</> : null} · {iv.status}</p>
            <p className="text-slate-500">{iv.mine ? `You proposed to ${iv.recipient}` : `${iv.proposer} proposed to you`}</p>
            <p>Times: {iv.times.map((t) => when(t)).join(' · ')}</p>
            {iv.chosenTime && <p>Chosen: <strong>{when(iv.chosenTime)}</strong></p>}
            {iv.status === 'pending' && !iv.mine && (
              <div className="mt-2 flex flex-wrap gap-2">
                <select className={`${input} w-auto`} aria-label="Choose a time"
                  value={choice[iv.id] ?? iv.times[0] ?? ''}
                  onChange={(e) => setChoice({ ...choice, [iv.id]: e.target.value })}>
                  {iv.times.map((t) => <option key={t} value={t}>{when(t)}</option>)}
                </select>
                <button className={btn} onClick={() => void act(
                  () => post(`/api/interviews/${iv.id}/respond`, { action: 'accept', chosenTime: choice[iv.id] ?? iv.times[0] }),
                  'Interview accepted', () => void interviews.reload())}>Accept</button>
                <button className={chip} onClick={() => void act(
                  () => post(`/api/interviews/${iv.id}/respond`, { action: 'decline' }),
                  'Interview declined', () => void interviews.reload())}>Decline</button>
              </div>
            )}
            {iv.status === 'pending' && iv.mine && (
              <button className={`${chip} mt-2`} onClick={() => void act(
                () => post(`/api/interviews/${iv.id}/cancel`), 'Interview proposal cancelled',
                () => void interviews.reload())}>Cancel proposal</button>
            )}
          </article>
        ))}
        {interviews.data?.length === 0 && <EmptyState title="No interview proposals yet." />}
      </div>

      <h3 className="mt-5 font-bold">Propose times</h3>
      <div className="mt-2 space-y-2">
        <select className={input} value={form.recipientId} aria-label="Interview with"
          onChange={(e) => setForm({ ...form, recipientId: Number(e.target.value) })}>
          <option value={0}>Interview with…</option>
          {(people.data ?? []).filter((p) => p.id !== user?.id).map((p) => (
            <option key={p.id} value={p.id}>{p.name} (@{p.username})</option>
          ))}
        </select>
        <select className={input} value={form.jobId} aria-label="Related job (optional)"
          onChange={(e) => setForm({ ...form, jobId: Number(e.target.value) })}>
          <option value={0}>No related job</option>
          {(myJobs.data ?? []).map((j) => <option key={j.id} value={j.id}>{j.title}</option>)}
        </select>
        <input className={input} value={form.title} maxLength={150} placeholder="e.g. Intro call about the landing page"
          aria-label="Interview title" onChange={(e) => setForm({ ...form, title: e.target.value })} />
        {form.times.map((t, i) => (
          <input key={i} className={input} type="datetime-local" value={t} aria-label={`Proposed time ${i + 1}`}
            onChange={(e) => setForm({ ...form, times: form.times.map((x, j) => j === i ? e.target.value : x) })} />
        ))}
        <button className={btn} onClick={() => void act(
          () => post('/api/interviews', {
            recipientId: form.recipientId, jobId: form.jobId, title: form.title,
            times: form.times.filter(Boolean).map((t) => new Date(t).toISOString()),
          }), 'Interview times proposed', () => void interviews.reload())}>
          Propose interview</button>
      </div>
    </section>
  )
}

// ---------- Hub ----------

const TABS = [
  ['jobs', 'Jobs & proposals'],
  ['contracts', 'Contracts'],
  ['messages', 'Messages'],
  ['library', 'Templates & replies'],
  ['interviews', 'Interviews'],
] as const

export default function WorkHub({ user }: { user: any }) {
  const [tab, setTab] = useState<(typeof TABS)[number][0]>('jobs')
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap gap-2" role="tablist" aria-label="Work hub">
        {TABS.map(([key, label]) => (
          <button key={key} role="tab" aria-selected={tab === key}
            className={tab === key ? btn : chip} onClick={() => setTab(key)}>{label}</button>
        ))}
      </div>
      {tab === 'jobs' && <JobsPanel user={user} />}
      {tab === 'contracts' && <ContractsPanel user={user} />}
      {tab === 'messages' && <MessagesPanel user={user} />}
      {tab === 'library' && <LibraryPanel />}
      {tab === 'interviews' && <InterviewsPanel user={user} />}
    </div>
  )
}
