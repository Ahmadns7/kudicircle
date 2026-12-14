import { useCallback, useEffect, useState } from 'react'
import type { Me } from './Freelance'
import { toast } from './ui'

// Marketplace upgrades UI: milestones, packages, hourly diary, contests,
// invites/shortlists, saved-search alerts, skill tests/badges/levels,
// analytics, custom offers. Original MercuReal UI, test-mode money.

const card = 'rounded-3xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-800 dark:bg-slate-900'
const input = 'w-full rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800'
const btn = 'inline-flex min-h-11 items-center justify-center rounded-full bg-amber-500 px-5 py-2 text-sm font-bold text-white transition enabled:hover:bg-amber-600 disabled:opacity-40'
const chip = 'inline-flex min-h-11 items-center justify-center rounded-full bg-slate-100 px-4 py-1.5 text-sm font-semibold dark:bg-slate-800'
const small = 'w-36 rounded-2xl border border-slate-300 px-3 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800'

async function api<T>(path: string, init?: RequestInit, idemKey?: string): Promise<T> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (idemKey) headers['Idempotency-Key'] = idemKey
  const res = await fetch(path, { headers, ...init })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error ?? 'Something went wrong')
  return data as T
}
const idem = () => (crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}-${Math.random()}`)
export const nairaFmt = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const err = (e: unknown) => toast(e instanceof Error ? e.message : 'Something went wrong', 'error')
const post = (path: string, body: unknown, money = false) =>
  api(path, { method: 'POST', body: JSON.stringify(body) }, money ? idem() : undefined)

// --- Service packages / add-ons / FAQ ---

type Pkg = { id: number; name: string; description: string; priceKobo: number; deliveryDays: number; revisions: number }
type Addon = { id: number; title: string; priceKobo: number; extraDays: number }
type Faq = { id: number; question: string; answer: string }
type Extras = { packages: Pkg[]; addons: Addon[]; faqs: Faq[] }

export function ServiceExtrasView({ serviceId, isOwner, canHire, basePrice }: {
  serviceId: number; isOwner: boolean; canHire: boolean; basePrice: number
}) {
  const [extras, setExtras] = useState<Extras | null>(null)
  const [open, setOpen] = useState(false)
  const [pkgId, setPkgId] = useState(0)
  const [addonIds, setAddonIds] = useState<number[]>([])
  const [editing, setEditing] = useState(false)
  const [form, setForm] = useState('')
  const load = useCallback(async () => {
    const e = await api<Extras>(`/api/services/${serviceId}/packages`)
    setExtras(e)
    if (e.packages.length) setPkgId(e.packages[0].id)
  }, [serviceId])
  useEffect(() => { if (open) load().catch(() => {}) }, [open, load])
  if (!open) return <button className={`${chip} mt-3`} onClick={() => setOpen(true)}>📦 Packages, add-ons & FAQ</button>
  if (!extras) return <p className="mt-3 text-sm text-slate-500">Loading packages…</p>
  const pkg = extras.packages.find((p) => p.id === pkgId)
  const total = (pkg ? pkg.priceKobo : basePrice) +
    extras.addons.filter((a) => addonIds.includes(a.id)).reduce((s, a) => s + a.priceKobo, 0)
  return (
    <div className="mt-3 rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
      {extras.packages.length === 0 && <p className="text-sm text-slate-500">No packages yet — base price applies.</p>}
      <div className="grid gap-2 sm:grid-cols-3">
        {extras.packages.map((p) => (
          <button key={p.id} onClick={() => setPkgId(p.id)}
            className={`rounded-2xl border p-3 text-left ${pkgId === p.id ? 'border-amber-500 bg-amber-50 dark:bg-amber-950' : 'border-slate-200 dark:border-slate-700'}`}>
            <p className="font-extrabold">{p.name}</p>
            <p className="text-lg font-extrabold text-slate-900 dark:text-white">{nairaFmt(p.priceKobo)}</p>
            <p className="text-xs text-slate-500">{p.deliveryDays}-day delivery · {p.revisions} revisions</p>
            <p className="mt-1 text-sm">{p.description}</p>
          </button>
        ))}
      </div>
      {extras.addons.length > 0 && (
        <div className="mt-3 space-y-1">
          <p className="text-sm font-bold">Add-ons</p>
          {extras.addons.map((a) => (
            <label key={a.id} className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={addonIds.includes(a.id)}
                onChange={(e) => setAddonIds(e.target.checked ? [...addonIds, a.id] : addonIds.filter((x) => x !== a.id))} />
              {a.title} — {nairaFmt(a.priceKobo)}{a.extraDays ? ` (+${a.extraDays} days)` : ''}
            </label>
          ))}
        </div>
      )}
      {extras.faqs.length > 0 && (
        <div className="mt-3 space-y-2">
          <p className="text-sm font-bold">FAQ</p>
          {extras.faqs.map((f) => (
            <details key={f.id} className="text-sm"><summary className="cursor-pointer font-semibold">{f.question}</summary>
              <p className="mt-1 text-slate-600 dark:text-slate-300">{f.answer}</p></details>
          ))}
        </div>
      )}
      {canHire && (extras.packages.length > 0 || extras.addons.length > 0) && (
        <button className={`${btn} mt-3`} onClick={async () => {
          if (!confirm(`Hire for ${nairaFmt(total)}? Funds move to escrow (test mode).`)) return
          try {
            await post(`/api/services/${serviceId}/hire`, { packageId: pkgId, addonIds }, true)
            toast('Hired! Funds are in escrow. See My contracts.', 'success')
          } catch (e) { err(e) }
        }}>Hire package · {nairaFmt(total)}</button>
      )}
      {isOwner && (
        <div className="mt-3">
          <button className={chip} onClick={() => {
            setEditing(!editing)
            setForm(JSON.stringify({
              packages: extras.packages.map((p) => ({ name: p.name, description: p.description, price: String(p.priceKobo / 100), deliveryDays: p.deliveryDays, revisions: p.revisions })),
              addons: extras.addons.map((a) => ({ title: a.title, price: String(a.priceKobo / 100), extraDays: a.extraDays })),
              faqs: extras.faqs.map((f) => ({ question: f.question, answer: f.answer })),
            }, null, 2))
          }}>{editing ? 'Cancel edit' : '✏️ Edit packages (JSON)'}</button>
          {editing && (
            <div className="mt-2">
              <p className="text-xs text-slate-500">Up to 3 tiers (Basic/Standard/Premium), 10 add-ons, 10 FAQs. Prices in ₦.</p>
              <textarea aria-label="Packages JSON" value={form} onChange={(e) => setForm(e.target.value)} rows={12} className={`${input} mt-2 font-mono text-xs`} />
              <button className={`${btn} mt-2`} onClick={async () => {
                try {
                  await api(`/api/services/${serviceId}/packages`, { method: 'PUT', body: form })
                  setEditing(false); await load()
                } catch (e) { err(e) }
              }}>Save packages</button>
            </div>
          )}
        </div>
      )}
    </div>
  )
}

// --- Contract tools: milestones + hourly diary + rehire ---

type Milestone = { id: number; title: string; amountKobo: number; status: string; note: string }
type TimeEntry = { id: number; minutes: number; memo: string; workDate: string; status: string; amountKobo: number }

export function ContractMarketTools({ me, contract, refresh }: {
  me: Me
  contract: { id: number; clientId: number; freelancerId: number; status: string; kind?: string; remainingKobo?: number; amountKobo: number }
  refresh: () => Promise<void>
}) {
  const [milestones, setMilestones] = useState<Milestone[]>([])
  const [entries, setEntries] = useState<TimeEntry[]>([])
  const [mForm, setMForm] = useState({ title: '', amount: '' })
  const [tForm, setTForm] = useState({ minutes: 60, memo: '' })
  const isClient = contract.clientId === me.id
  const load = useCallback(async () => {
    const [m, t] = await Promise.all([
      api<Milestone[]>(`/api/contracts/${contract.id}/milestones`),
      api<TimeEntry[]>(`/api/contracts/${contract.id}/time`),
    ])
    setMilestones(m); setEntries(t)
  }, [contract.id])
  useEffect(() => { load().catch(() => {}) }, [load])
  const act = async (fn: () => Promise<unknown>) => { try { await fn(); await load(); await refresh() } catch (e) { err(e) } }
  return (
    <div className="mt-4 space-y-4">
      <div className="rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
        <p className="font-bold text-slate-900 dark:text-white">🎯 Milestones
          <span className="ml-2 text-xs font-normal text-slate-500">escrow remaining {nairaFmt(contract.remainingKobo ?? contract.amountKobo)}</span></p>
        {milestones.length === 0 && <p className="mt-1 text-sm text-slate-500">No milestones — full escrow releases on delivery approval.</p>}
        <ul className="mt-2 space-y-2 text-sm">
          {milestones.map((m) => (
            <li key={m.id} className="flex flex-wrap items-center gap-2">
              <span className="font-semibold">{m.title}</span><span>{nairaFmt(m.amountKobo)}</span>
              <span className="capitalize text-slate-500">{m.status}</span>
              {m.note && <span className="text-xs text-slate-500">— {m.note}</span>}
              {!isClient && m.status === 'pending' && (
                <button className={chip} onClick={() => act(() => post(`/api/milestones/${m.id}/submit`, { note: 'Milestone complete' }))}>Submit</button>
              )}
              {isClient && m.status === 'submitted' && (
                <button className={btn} onClick={() => act(() => post(`/api/milestones/${m.id}/approve`, {}, true))}>Approve & pay</button>
              )}
            </li>
          ))}
        </ul>
        {isClient && (contract.status === 'in_progress' || contract.status === 'delivered') && (
          <div className="mt-3 flex flex-wrap gap-2">
            <input aria-label="Milestone title" value={mForm.title} onChange={(e) => setMForm({ ...mForm, title: e.target.value })} placeholder="Milestone title" className={small} />
            <input aria-label="Milestone amount" inputMode="decimal" value={mForm.amount} onChange={(e) => setMForm({ ...mForm, amount: e.target.value })} placeholder="₦ amount" className={small} />
            <button className={chip} disabled={!mForm.title || !mForm.amount}
              onClick={() => act(async () => { await post(`/api/contracts/${contract.id}/milestones`, mForm); setMForm({ title: '', amount: '' }) })}>
              Add milestone</button>
          </div>
        )}
      </div>

      {contract.kind === 'hourly' && (
        <div className="rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
          <p className="font-bold text-slate-900 dark:text-white">⏱️ Work diary</p>
          <ul className="mt-2 space-y-2 text-sm">
            {entries.map((t) => (
              <li key={t.id} className="flex flex-wrap items-center gap-2">
                <span className="font-semibold">{(t.minutes / 60).toFixed(2)}h</span>
                <span>{nairaFmt(t.amountKobo)}</span><span className="capitalize text-slate-500">{t.status}</span>
                <span className="text-xs text-slate-500">{t.workDate} · {t.memo}</span>
                {isClient && t.status === 'pending' && (
                  <>
                    <button className={btn} onClick={() => act(() => post(`/api/time/${t.id}/review`, { approve: true }, true))}>Approve & pay</button>
                    <button className={chip} onClick={() => act(() => post(`/api/time/${t.id}/review`, { approve: false }, true))}>Reject</button>
                  </>
                )}
              </li>
            ))}
            {entries.length === 0 && <li className="text-slate-500">No time logged yet.</li>}
          </ul>
          {!isClient && contract.status === 'in_progress' && (
            <div className="mt-3 flex flex-wrap gap-2">
              <input aria-label="Minutes worked" type="number" min="1" max="960" value={tForm.minutes}
                onChange={(e) => setTForm({ ...tForm, minutes: Number(e.target.value) })} className={small} />
              <input aria-label="Work memo" value={tForm.memo} onChange={(e) => setTForm({ ...tForm, memo: e.target.value })} placeholder="What did you work on?" className={`${small} flex-1`} />
              <button className={chip} onClick={() => act(async () => { await post(`/api/contracts/${contract.id}/time`, tForm); setTForm({ minutes: 60, memo: '' }) })}>Log time</button>
            </div>
          )}
          {contract.status === 'in_progress' && (
            <button className={`${chip} mt-3`} onClick={() => {
              if (confirm('End this hourly contract? Unused escrow refunds to the client.'))
                act(() => post(`/api/contracts/${contract.id}/end-hourly`, {}, true))
            }}>End hourly contract</button>
          )}
        </div>
      )}

      {isClient && (contract.status === 'completed' || contract.status === 'resolved') && (
        <button className={btn} onClick={() => act(async () => {
          await post(`/api/contracts/${contract.id}/rehire`, {})
          toast('Rehire offer sent — see Offers tab.', 'success')
        })}>🔁 Rehire freelancer</button>
      )}
    </div>
  )
}

// --- Contests ---

type Contest = {
  id: number; clientId: number; client: string; title: string; brief: string; skills: string[]
  prizeKobo: number; deadline: string; blind: boolean; status: string; entryCount: number
  entries?: { id: number; freelancerId: number; freelancer: string; message: string; imageUrl: string; linkUrl: string; status: string }[]
}

export function ContestsTab({ me }: { me: Me }) {
  const [contests, setContests] = useState<Contest[]>([])
  const [open, setOpen] = useState<Contest | null>(null)
  const [form, setForm] = useState({ title: '', brief: '', skills: '', prize: '', deadline: '', blind: false })
  const [entry, setEntry] = useState({ message: '', linkUrl: '' })
  const load = useCallback(async () => { setContests(await api<Contest[]>('/api/contests')) }, [])
  useEffect(() => { load().catch(() => {}) }, [load])
  const openContest = async (id: number) => { try { setOpen(await api<Contest>(`/api/contests/${id}`)) } catch (e) { err(e) } }
  return (
    <div>
      <div className={`${card} mb-5`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">🏆 Start a contest</h2>
        <p className="text-sm text-slate-500">Prize is held in escrow (test mode) and paid to the winner minus commission.</p>
        <input aria-label="Contest title" value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} placeholder="Contest title" className={`${input} mt-3`} />
        <textarea aria-label="Contest brief" value={form.brief} onChange={(e) => setForm({ ...form, brief: e.target.value })} placeholder="Brief…" rows={3} className={`${input} mt-2`} />
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <input aria-label="Skills" value={form.skills} onChange={(e) => setForm({ ...form, skills: e.target.value })} placeholder="Skills (comma separated)" className={`${small} flex-1`} />
          <input aria-label="Prize in naira" inputMode="decimal" value={form.prize} onChange={(e) => setForm({ ...form, prize: e.target.value })} placeholder="Prize (₦)" className={small} />
          <input aria-label="Deadline" type="date" value={form.deadline} onChange={(e) => setForm({ ...form, deadline: e.target.value })} className={small} />
          <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={form.blind}
            onChange={(e) => setForm({ ...form, blind: e.target.checked })} /> Blind entries</label>
        </div>
        <button className={`${btn} mt-3`} disabled={!form.title || !form.prize} onClick={async () => {
          try {
            await post('/api/contests', { ...form, skills: form.skills.split(',').map((s) => s.trim()).filter(Boolean) }, true)
            setForm({ title: '', brief: '', skills: '', prize: '', deadline: '', blind: false }); await load()
          } catch (e) { err(e) }
        }}>Fund prize & open contest</button>
      </div>
      <div className="space-y-3">
        {contests.length === 0 && <p className="rounded-3xl border border-dashed border-slate-300 p-10 text-center dark:border-slate-700">No contests yet.</p>}
        {contests.map((c) => (
          <article key={c.id} className={card}>
            <p className="text-lg font-extrabold text-slate-900 dark:text-white">{nairaFmt(c.prizeKobo)} prize
              <span className="ml-2 text-sm font-semibold capitalize text-slate-500">{c.status}</span></p>
            <h3 className="mt-1 font-bold text-slate-900 dark:text-white">{c.title}</h3>
            <p className="mt-1 text-sm">{c.brief}</p>
            <p className="mt-2 text-xs text-slate-500">{c.skills.join(', ')}{c.deadline ? ` · deadline ${c.deadline}` : ''} · {c.entryCount} entries{c.blind ? ' · blind' : ''} · by {c.client}</p>
            <button className={`${chip} mt-3`} onClick={() => openContest(c.id)}>View entries</button>
            {c.clientId === me.id && c.status === 'open' && (
              <button className={`${chip} ml-2 mt-3`} onClick={async () => {
                if (!confirm('Cancel contest and refund the prize?')) return
                try { await post(`/api/contests/${c.id}/cancel`, {}, true); await load(); setOpen(null) } catch (e) { err(e) }
              }}>Cancel & refund</button>
            )}
          </article>
        ))}
      </div>
      {open && (
        <div className={`${card} mt-5`}>
          <div className="flex items-start justify-between"><h3 className="font-extrabold text-slate-900 dark:text-white">{open.title}</h3>
            <button className={chip} onClick={() => setOpen(null)}>Close</button></div>
          <div className="mt-3 space-y-3">
            {(open.entries ?? []).map((e) => (
              <div key={e.id} className="rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
                <p className="text-sm"><b>{e.freelancer}</b> · <span className="capitalize">{e.status.replaceAll('_', ' ')}</span></p>
                <p className="mt-1 text-sm">{e.message}</p>
                {e.imageUrl && <img loading="lazy" decoding="async" src={e.imageUrl} alt={`Contest entry by ${e.freelancer}`} width={640} height={320} className="mt-2 aspect-[2/1] h-40 w-full rounded-2xl object-cover" />}
                {e.linkUrl && <a href={e.linkUrl} target="_blank" rel="noreferrer" className="text-sm text-amber-600 underline">{e.linkUrl}</a>}
                {open.clientId === me.id && open.status === 'open' && (
                  <button className={`${btn} mt-2`} onClick={async () => {
                    if (!confirm(`Award ${nairaFmt(open.prizeKobo)} prize to ${e.freelancer}?`)) return
                    try { await post(`/api/contests/${open.id}/award`, { entryId: e.id }, true); await load(); await openContest(open.id) } catch (ex) { err(ex) }
                  }}>🏆 Award prize</button>
                )}
              </div>
            ))}
            {(open.entries ?? []).length === 0 && <p className="text-sm text-slate-500">No entries visible yet.</p>}
          </div>
          {open.clientId !== me.id && open.status === 'open' && (
            <div className="mt-4">
              <h4 className="font-bold text-slate-900 dark:text-white">Enter contest</h4>
              <textarea aria-label="Entry message" value={entry.message} onChange={(e) => setEntry({ ...entry, message: e.target.value })}
                placeholder="Describe your concept…" rows={3} className={`${input} mt-2`} />
              <input aria-label="Entry link" value={entry.linkUrl} onChange={(e) => setEntry({ ...entry, linkUrl: e.target.value })}
                placeholder="Link to your work (https://…)" className={`${input} mt-2`} />
              <button className={`${btn} mt-3`} onClick={async () => {
                try { await post(`/api/contests/${open.id}/entries`, entry); await openContest(open.id); await load() } catch (e) { err(e) }
              }}>Submit entry</button>
            </div>
          )}
        </div>
      )}
    </div>
  )
}

// --- Offers ---

type Offer = {
  id: number; senderId: number; recipientId: number; clientId: number; freelancerId: number
  otherName: string; title: string; message: string; amountKobo: number; deliveryDays: number
  kind: string; hourlyRateKobo: number; status: string; contractId: number
}

export function OffersTab({ me }: { me: Me }) {
  const [offers, setOffers] = useState<Offer[]>([])
  const load = useCallback(async () => { setOffers(await api<Offer[]>('/api/offers')) }, [])
  useEffect(() => { load().catch(() => {}) }, [load])
  return (
    <div className="space-y-3">
      <p className="text-sm text-slate-500">Custom offers & rehires. Accepting funds escrow from the client (test mode). Send offers from a freelancer's profile card in the Freelancers tab, or rehire from a completed contract.</p>
      {offers.length === 0 && <p className="rounded-3xl border border-dashed border-slate-300 p-10 text-center dark:border-slate-700">No offers yet.</p>}
      {offers.map((o) => (
        <article key={o.id} className={card}>
          <p className="font-bold text-slate-900 dark:text-white">{o.title}
            <span className="ml-2 text-sm font-semibold capitalize text-slate-500">{o.status}</span></p>
          <p className="text-sm text-slate-500">
            {nairaFmt(o.amountKobo)}{o.kind === 'hourly' ? ` escrow cap · ${nairaFmt(o.hourlyRateKobo)}/hr` : ''} ·
            {o.deliveryDays} days · with {o.otherName} · you are the {o.clientId === me.id ? 'client' : 'freelancer'}
          </p>
          {o.message && <p className="mt-1 text-sm">{o.message}</p>}
          {o.recipientId === me.id && o.status === 'pending' && (
            <div className="mt-3 flex gap-2">
              <button className={btn} onClick={async () => {
                try { await post(`/api/offers/${o.id}/respond`, { accept: true }, true); await load() } catch (e) { err(e) }
              }}>Accept</button>
              <button className={chip} onClick={async () => {
                try { await post(`/api/offers/${o.id}/respond`, { accept: false }, true); await load() } catch (e) { err(e) }
              }}>Decline</button>
            </div>
          )}
        </article>
      ))}
    </div>
  )
}

export function SendOfferButton({ freelancerId, freelancerName }: { freelancerId: number; freelancerName: string }) {
  const [open, setOpen] = useState(false)
  const [form, setForm] = useState({ title: '', message: '', amount: '', deliveryDays: 7, kind: 'fixed', hourlyRate: '', weeklyHours: 10 })
  if (!open) return <button className={chip} onClick={() => setOpen(true)}>💌 Custom offer</button>
  return (
    <div className="mt-3 w-full rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
      <p className="font-bold text-slate-900 dark:text-white">Custom offer to {freelancerName}</p>
      <input aria-label="Offer title" value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} placeholder="Title" className={`${input} mt-2`} />
      <textarea aria-label="Offer message" value={form.message} onChange={(e) => setForm({ ...form, message: e.target.value })} placeholder="Scope / message…" rows={2} className={`${input} mt-2`} />
      <div className="mt-2 flex flex-wrap gap-2">
        <select aria-label="Offer kind" value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value })} className={small}>
          <option value="fixed">Fixed price</option><option value="hourly">Hourly</option>
        </select>
        <input aria-label="Amount" inputMode="decimal" value={form.amount} onChange={(e) => setForm({ ...form, amount: e.target.value })}
          placeholder={form.kind === 'hourly' ? 'Escrow cap (₦)' : 'Amount (₦)'} className={small} />
        {form.kind === 'hourly' && (
          <>
            <input aria-label="Hourly rate" inputMode="decimal" value={form.hourlyRate} onChange={(e) => setForm({ ...form, hourlyRate: e.target.value })} placeholder="₦/hour" className={small} />
            <input aria-label="Weekly hours" type="number" min="1" max="60" value={form.weeklyHours}
              onChange={(e) => setForm({ ...form, weeklyHours: Number(e.target.value) })} className={small} />
          </>
        )}
        <input aria-label="Delivery days" type="number" min="1" max="90" value={form.deliveryDays}
          onChange={(e) => setForm({ ...form, deliveryDays: Number(e.target.value) })} className={small} />
      </div>
      <div className="mt-3 flex gap-2">
        <button className={btn} disabled={!form.title || !form.amount} onClick={async () => {
          try {
            await post('/api/offers', {
              recipientId: freelancerId, title: form.title, message: form.message, amount: form.amount,
              deliveryDays: form.deliveryDays, kind: form.kind, hourlyRate: form.hourlyRate,
              weeklyLimitMinutes: form.weeklyHours * 60,
            })
            toast('Offer sent!', 'success'); setOpen(false)
          } catch (e) { err(e) }
        }}>Send offer</button>
        <button className={chip} onClick={() => setOpen(false)}>Cancel</button>
      </div>
    </div>
  )
}

export function FavoriteButton({ freelancerId }: { freelancerId: number }) {
  const [fav, setFav] = useState<boolean | null>(null)
  return (
    <button className={chip} onClick={async () => {
      try {
        const r = await post(`/api/freelancers/${freelancerId}/favorite`, {}) as { favorite: boolean }
        setFav(r.favorite)
      } catch (e) { err(e) }
    }}>{fav ? '⭐ Shortlisted' : '☆ Shortlist'}</button>
  )
}

export function BadgesLine({ userId }: { userId: number }) {
  const [stats, setStats] = useState<{ level: string; successScore: number; badges: string[]; responseHours: number } | null>(null)
  useEffect(() => {
    api<typeof stats>(`/api/freelancers/${userId}/badges`).then(setStats).catch(() => {})
  }, [userId])
  if (!stats) return null
  return (
    <p className="mt-1 flex flex-wrap gap-1.5 text-xs">
      <span className="rounded-full bg-amber-100 px-2 py-0.5 font-bold text-amber-700 dark:bg-amber-950 dark:text-amber-300">{stats.level}</span>
      {stats.successScore >= 0 && <span className="rounded-full bg-green-100 px-2 py-0.5 font-bold text-green-700 dark:bg-green-950 dark:text-green-300">{stats.successScore}% success</span>}
      {stats.badges.map((b) => (
        <span key={b} className="rounded-full bg-sky-100 px-2 py-0.5 font-bold text-sky-700 dark:bg-sky-950 dark:text-sky-300">✓ {b}</span>
      ))}
      {stats.responseHours >= 0 && <span className="text-slate-500">responds in ~{stats.responseHours.toFixed(1)}h</span>}
    </p>
  )
}

// --- More tab: alerts, invites, shortlist, tests, analytics ---

export function MarketMoreTab({ me }: { me: Me }) {
  const [invites, setInvites] = useState<{ id: number; jobTitle: string; client: string; message: string; status: string }[]>([])
  const [searches, setSearches] = useState<{ id: number; keyword: string; skills: string[]; alerts: boolean }[]>([])
  const [recommended, setRecommended] = useState<{ job: { id: number; title: string; budgetKobo: number; skills: string[] }; matchScore: number }[]>([])
  const [tests, setTests] = useState<{ skill: string; questions: { q: string; options: string[] }[]; myScore: number; passed: boolean }[]>([])
  const [analytics, setAnalytics] = useState<{
    months: { month: string; earnedKobo: number; spentKobo: number }[]
    proposals: number; hired: number; proposalConversionPct: number; jobsPosted: number
    stats: { level: string; successScore: number; completed: number; earnedKobo: number; repeatClients: number }
  } | null>(null)
  const [searchForm, setSearchForm] = useState({ keyword: '', skills: '' })
  const [answers, setAnswers] = useState<Record<string, number[]>>({})
  const load = useCallback(async () => {
    const [i, s, r, t, a] = await Promise.all([
      api<typeof invites>('/api/invites'), api<typeof searches>('/api/saved-searches'),
      api<typeof recommended>('/api/jobs/recommended'), api<typeof tests>('/api/skill-tests'),
      api<typeof analytics>('/api/me/analytics'),
    ])
    setInvites(i); setSearches(s); setRecommended(r); setTests(t); setAnalytics(a)
  }, [])
  useEffect(() => { load().catch(() => {}) }, [load])
  const maxMonth = Math.max(1, ...(analytics?.months.map((m) => Math.max(m.earnedKobo, m.spentKobo)) ?? [1]))
  return (
    <div className="space-y-5">
      <section className={card}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">📊 Earnings analytics (test mode)</h2>
        {analytics && (
          <>
            <p className="mt-1 text-sm text-slate-500">
              {analytics.stats.level} · {analytics.stats.completed} completed · earned {nairaFmt(analytics.stats.earnedKobo)} ·
              proposals {analytics.proposals} ({analytics.proposalConversionPct}% hired) · jobs posted {analytics.jobsPosted} ·
              repeat clients {analytics.stats.repeatClients}
              {analytics.stats.successScore >= 0 && <> · success score {analytics.stats.successScore}%</>}
            </p>
            <div className="mt-3 space-y-1">
              {analytics.months.map((m) => (
                <div key={m.month} className="flex items-center gap-2 text-xs">
                  <span className="w-16">{m.month}</span>
                  <div className="h-3 rounded bg-green-500" style={{ width: `${Math.max(2, m.earnedKobo / maxMonth * 40)}%` }} />
                  <span>{nairaFmt(m.earnedKobo)} in</span>
                  <div className="h-3 rounded bg-red-400" style={{ width: `${Math.max(2, m.spentKobo / maxMonth * 40)}%` }} />
                  <span>{nairaFmt(m.spentKobo)} out</span>
                </div>
              ))}
              {analytics.months.length === 0 && <p className="text-sm text-slate-500">No money movement yet.</p>}
            </div>
          </>
        )}
      </section>

      <section className={card}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">🎯 Jobs matched to your skills</h2>
        <ul className="mt-2 space-y-2 text-sm">
          {recommended.map(({ job, matchScore }) => (
            <li key={job.id} className="flex flex-wrap gap-2"><b>{job.title}</b><span>{nairaFmt(job.budgetKobo)}</span>
              <span className="text-slate-500">{job.skills.join(', ')} · match {matchScore}</span></li>
          ))}
          {recommended.length === 0 && <li className="text-slate-500">No matching open jobs yet — add skills to your freelancer profile.</li>}
        </ul>
        <h3 className="mt-4 font-bold text-slate-900 dark:text-white">🔔 Saved searches & job alerts</h3>
        <ul className="mt-2 space-y-1 text-sm">
          {searches.map((s) => (
            <li key={s.id} className="flex flex-wrap items-center gap-2">
              <span>{s.keyword || 'Any keyword'} · {s.skills.join(', ') || 'any skill'} {s.alerts ? '· alerts on' : ''}</span>
              <button className={chip} onClick={async () => {
                try { await api(`/api/saved-searches/${s.id}`, { method: 'DELETE' }); await load() } catch (e) { err(e) }
              }}>Delete</button>
            </li>
          ))}
        </ul>
        <div className="mt-3 flex flex-wrap gap-2">
          <input aria-label="Alert keyword" value={searchForm.keyword} onChange={(e) => setSearchForm({ ...searchForm, keyword: e.target.value })} placeholder="Keyword" className={small} />
          <input aria-label="Alert skills" value={searchForm.skills} onChange={(e) => setSearchForm({ ...searchForm, skills: e.target.value })} placeholder="Skills (comma separated)" className={`${small} flex-1`} />
          <button className={btn} onClick={async () => {
            try {
              await post('/api/saved-searches', {
                keyword: searchForm.keyword,
                skills: searchForm.skills.split(',').map((s) => s.trim()).filter(Boolean), alerts: true,
              })
              setSearchForm({ keyword: '', skills: '' }); await load()
            } catch (e) { err(e) }
          }}>Save & alert me</button>
        </div>
      </section>

      <section className={card}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">✉️ Job invites</h2>
        <ul className="mt-2 space-y-2 text-sm">
          {invites.map((i) => (
            <li key={i.id} className="flex flex-wrap items-center gap-2">
              <span><b>{i.jobTitle}</b> from {i.client} · <span className="capitalize">{i.status}</span>{i.message ? ` — ${i.message}` : ''}</span>
              {i.status === 'pending' && (
                <>
                  <button className={btn} onClick={async () => { try { await post(`/api/invites/${i.id}/respond`, { accept: true }); await load() } catch (e) { err(e) } }}>Accept</button>
                  <button className={chip} onClick={async () => { try { await post(`/api/invites/${i.id}/respond`, { accept: false }); await load() } catch (e) { err(e) } }}>Decline</button>
                </>
              )}
            </li>
          ))}
          {invites.length === 0 && <li className="text-slate-500">No invites yet.</li>}
        </ul>
        <p className="mt-2 text-xs text-slate-500">Tip: shortlist freelancers with ☆ on their cards; invite them from your job's proposal view.</p>
      </section>

      <section className={card}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">🧪 Skill tests & badges</h2>
        <p className="text-sm text-slate-500">Score 80%+ to earn a tested badge on your profile. Identity verification is granted by admins.</p>
        {tests.map((t) => (
          <details key={t.skill} className="mt-3 rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
            <summary className="cursor-pointer font-bold">{t.skill} {t.passed ? `✓ passed (${t.myScore}%)` : t.myScore ? `· best ${t.myScore}%` : ''}</summary>
            <div className="mt-3 space-y-3">
              {t.questions.map((q, qi) => (
                <div key={qi}>
                  <p className="text-sm font-semibold">{qi + 1}. {q.q}</p>
                  <div className="mt-1 flex flex-wrap gap-2">
                    {q.options.map((opt, oi) => (
                      <button key={oi} className={(answers[t.skill]?.[qi] === oi) ? btn : chip}
                        onClick={() => {
                          const next = [...(answers[t.skill] ?? [])]
                          next[qi] = oi
                          setAnswers({ ...answers, [t.skill]: next })
                        }}>{opt}</button>
                    ))}
                  </div>
                </div>
              ))}
              <button className={btn} disabled={(answers[t.skill]?.filter((a) => a !== undefined).length ?? 0) < t.questions.length}
                onClick={async () => {
                  try {
                    const r = await post(`/api/skill-tests/${encodeURIComponent(t.skill)}/submit`, { answers: answers[t.skill] }) as { score: number; passed: boolean }
                    toast(r.passed ? `Passed with ${r.score}% — badge earned!` : `Scored ${r.score}% — 80% needed. Try again.`, r.passed ? 'success' : 'info')
                    await load()
                  } catch (e) { err(e) }
                }}>Submit test</button>
            </div>
          </details>
        ))}
      </section>
      <p className="text-xs text-slate-400">Signed in as {me.name}. Test mode: no real money.</p>
    </div>
  )
}
