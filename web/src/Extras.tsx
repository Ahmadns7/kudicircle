import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { act, api, btn, btnGhost, card, chip, input, passwordStrength, smallBtn, toast } from './ui'

// Toolbox (docs/features-100-more.md): small, useful, mostly
// client-side tools grouped by the same categories as the More menu.
// Only notes / tasks / reading-list / summary talk to the server
// (/api/extras/*, private to the signed-in user). Money tools are
// educational calculators — test mode only, no real money moves, and
// nothing here asks for card or bank details. Password tools run
// entirely on-device and never send what you type anywhere.

export type ToolsSection = 'profile' | 'work' | 'money' | 'social' | 'discover' | 'fun' | 'admin'

const SECTIONS: { key: ToolsSection; label: string; icon: string }[] = [
  { key: 'profile', label: 'Profile', icon: '👤' },
  { key: 'work', label: 'Work', icon: '💼' },
  { key: 'money', label: 'Money', icon: '👛' },
  { key: 'social', label: 'Social', icon: '👥' },
  { key: 'discover', label: 'Discover', icon: '🧭' },
  { key: 'fun', label: 'Fun', icon: '🎡' },
  { key: 'admin', label: 'Admin', icon: '🛡️' },
]

type Summary = {
  notes: number; openTasks: number; overdueTasks: number; links: number
  savedPosts: number; groupsJoined: number; unreadNotifs: number
  activeContracts: number; kudiPoints: number
}

function naira(n: number): string {
  if (!Number.isFinite(n)) return '₦0'
  return '₦' + n.toLocaleString('en-NG', { maximumFractionDigits: 2 })
}
function num(v: string): number {
  const n = parseFloat(v.replace(/,/g, ''))
  return Number.isFinite(n) ? n : 0
}
async function copyText(text: string, label = 'Copied') {
  try {
    await navigator.clipboard.writeText(text)
    toast(label, 'success')
  } catch {
    toast('Copy failed — long-press the text to copy it manually', 'error')
  }
}
function dayIndex(len: number): number {
  const now = new Date()
  const start = new Date(now.getFullYear(), 0, 0)
  const day = Math.floor((now.getTime() - start.getTime()) / 86400000)
  return len ? day % len : 0
}

function Tool({ icon, title, hint, children }: { icon: string; title: string; hint?: string; children: ReactNode }) {
  return (
    <section className={card} aria-label={title}>
      <h3 className="font-extrabold text-slate-900 dark:text-white">{icon} {title}</h3>
      {hint && <p className="mt-1 text-sm text-slate-500">{hint}</p>}
      <div className="mt-3 space-y-3">{children}</div>
    </section>
  )
}
function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="block">
      <span className="mb-1 block text-xs font-bold text-slate-500">{label}</span>
      {children}
    </label>
  )
}
function Output({ text, label = 'Copy' }: { text: string; label?: string }) {
  if (!text) return null
  return (
    <div className="rounded-2xl bg-slate-50 p-3 dark:bg-slate-800/60">
      <p className="whitespace-pre-wrap break-words text-sm">{text}</p>
      <button type="button" className={`${smallBtn} mt-2`} onClick={() => void copyText(text)}>{label}</button>
    </div>
  )
}
function Result({ children }: { children: ReactNode }) {
  return <p className="rounded-2xl bg-amber-50 px-3 py-2 text-sm font-semibold text-amber-900 dark:bg-amber-950 dark:text-amber-100">{children}</p>
}

export default function ExtrasHub({ user, isStaff, initialSection }: {
  user: { id: number; name: string; username: string }
  isStaff: boolean
  initialSection?: string
}) {
  const start = (SECTIONS.some((s) => s.key === initialSection) ? initialSection : 'discover') as ToolsSection
  const [section, setSection] = useState<ToolsSection>(start === 'admin' && !isStaff ? 'discover' : start)
  const [summary, setSummary] = useState<Summary | null>(null)
  const refreshSummary = useCallback(() => {
    api<Summary>('/api/extras/summary').then(setSummary).catch(() => {})
  }, [])
  useEffect(refreshSummary, [refreshSummary])

  return (
    <div className="space-y-4">
      <div className={card}>
        <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">🧰 Toolbox</h1>
        <p className="mt-1 text-sm text-slate-500">
          Small tools for your profile, work, money planning, social posts and everyday
          productivity. Money tools are calculators only — KudiCircle money is test mode.
        </p>
        {summary && (
          <dl className="mt-3 grid grid-cols-3 gap-2 text-center sm:grid-cols-5">
            {([
              ['📝 Notes', summary.notes], ['✅ Open tasks', summary.openTasks],
              ['⏰ Overdue', summary.overdueTasks], ['🔗 Saved links', summary.links],
              ['🔖 Saved posts', summary.savedPosts], ['👥 Groups', summary.groupsJoined],
              ['💼 Contracts', summary.activeContracts], ['⭐ Kudi Points', summary.kudiPoints],
              ['🔔 Unread', summary.unreadNotifs],
            ] as [string, number][]).map(([label, value]) => (
              <div key={label} className="rounded-2xl bg-slate-50 px-2 py-2 dark:bg-slate-800/60">
                <dt className="text-[11px] font-bold text-slate-500">{label}</dt>
                <dd className="text-base font-extrabold text-slate-900 dark:text-white">{value}</dd>
              </div>
            ))}
          </dl>
        )}
        <nav aria-label="Toolbox categories" className="mt-4 flex flex-wrap gap-1.5">
          {SECTIONS.filter((s) => s.key !== 'admin' || isStaff).map((s) => (
            <button key={s.key} type="button" onClick={() => setSection(s.key)}
              aria-current={section === s.key ? 'page' : undefined}
              className={`min-h-11 rounded-full px-4 py-2 text-sm font-bold transition active:scale-[0.98] ${section === s.key ? 'bg-amber-700 text-white' : 'border border-slate-200/80 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800'}`}>
              {s.icon} {s.label}
            </button>
          ))}
        </nav>
      </div>

      {section === 'profile' && <ProfileTools user={user} />}
      {section === 'work' && <WorkTools refreshSummary={refreshSummary} />}
      {section === 'money' && <MoneyTools />}
      {section === 'social' && <SocialTools />}
      {section === 'discover' && <DiscoverTools refreshSummary={refreshSummary} />}
      {section === 'fun' && <FunTools />}
      {section === 'admin' && isStaff && <AdminTools />}
    </div>
  )
}

// ---------------- Profile ----------------

function ProfileTools({ user }: { user: { name: string; username: string } }) {
  const [role, setRole] = useState('')
  const [skill, setSkill] = useState('')
  const [proof, setProof] = useState('')
  const [cta, setCta] = useState('Message me to start your project')
  const bio = [role && `${role}.`, skill && `I help clients with ${skill}.`,
    proof && proof.endsWith('.') ? proof : proof && `${proof}.`, cta && `${cta}.`]
    .filter(Boolean).join(' ')
  const headline = [role, skill].filter(Boolean).join(' · ')
  const base = (user.name || user.username).toLowerCase().replace(/[^a-z0-9 ]/g, '').split(/\s+/).filter(Boolean)
  const usernameIdeas = useMemo(() => {
    const first = base[0] ?? 'kudi'
    const second = base[1] ?? 'circle'
    const s = skill.toLowerCase().replace(/[^a-z0-9]/g, '')
    return [...new Set([
      `${first}${second}`, `${first}_${second}`, `${first}builds`, `the${first}`,
      s && `${first}${s}`, s && `${s}by${first}`, `${first}hq`, `${first}works`,
    ].filter(Boolean) as string[])].slice(0, 8)
  }, [base, skill])
  const profileUrl = `${window.location.origin}/@${user.username}`
  const shareText = `Find me on KudiCircle — @${user.username}: ${profileUrl}`
  const readme = `# Hi, I'm ${user.name} 👋\n\n${bio || 'Tell people what you do and who you help.'}\n\n## What I do\n- ${skill || 'Your main skill'}\n- \n\n## Currently\n- Open to new projects on KudiCircle\n\n## Find me\n- KudiCircle: @${user.username}\n`
  const [pw, setPw] = useState('')
  const strength = passwordStrength(pw)
  const [passphrase, setPassphrase] = useState('')
  const makePassphrase = () => {
    const words = ['mango', 'river', 'tiger', 'solar', 'kudi', 'bridge', 'harvest', 'echo',
      'velvet', 'orbit', 'palm', 'cinder', 'lagoon', 'market', 'signal', 'amber',
      'zebra', 'harbor', 'meadow', 'quartz', 'saffron', 'tundra', 'willow', 'yonder']
    const pick = () => words[crypto.getRandomValues(new Uint32Array(1))[0] % words.length]
    const digit = crypto.getRandomValues(new Uint32Array(1))[0] % 100
    setPassphrase(`${pick()}-${pick()}-${pick()}-${pick()}-${digit}`)
  }

  return (
    <div className="space-y-4">
      <Tool icon="✍️" title="Bio builder" hint="Role + skill + proof + call to action. Copy it into your profile.">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Your role"><input className={input} value={role} onChange={(e) => setRole(e.target.value)} placeholder="Web designer & developer" /></Field>
          <Field label="Main skill / service"><input className={input} value={skill} onChange={(e) => setSkill(e.target.value)} placeholder="fast landing pages for startups" /></Field>
          <Field label="Proof (optional)"><input className={input} value={proof} onChange={(e) => setProof(e.target.value)} placeholder="Built 20+ sites for small businesses" /></Field>
          <Field label="Call to action"><input className={input} value={cta} onChange={(e) => setCta(e.target.value)} /></Field>
        </div>
        <Output text={bio} label="Copy bio" />
        {headline && <Result>Headline: {headline} <span className="font-normal">({headline.length} characters)</span></Result>}
      </Tool>

      <Tool icon="🏷️" title="Username ideas" hint="Tap one to copy. Check availability when you edit your profile.">
        <div className="flex flex-wrap gap-1.5">
          {usernameIdeas.map((u) => (
            <button key={u} type="button" className={chip} onClick={() => void copyText(u, `@${u} copied`)}>@{u}</button>
          ))}
        </div>
      </Tool>

      <Tool icon="🔗" title="Share your profile">
        <Output text={shareText} label="Copy share text" />
        <div className="flex flex-wrap gap-1.5">
          <a className={chip} target="_blank" rel="noreferrer" href={`https://wa.me/?text=${encodeURIComponent(shareText)}`}>WhatsApp</a>
          <a className={chip} target="_blank" rel="noreferrer" href={`https://twitter.com/intent/tweet?text=${encodeURIComponent(shareText)}`}>X</a>
          <a className={chip} target="_blank" rel="noreferrer" href={`https://t.me/share/url?url=${encodeURIComponent(profileUrl)}&text=${encodeURIComponent(`Find me on KudiCircle — @${user.username}`)}`}>Telegram</a>
        </div>
      </Tool>

      <Tool icon="📄" title="Profile README starter" hint="Paste into Profile → README, then make it yours.">
        <Output text={readme} label="Copy README starter" />
      </Tool>

      <Tool icon="🔐" title="Passphrase generator" hint="Generated on this device only — never sent anywhere. Save it in a password manager.">
        <button type="button" className={btn} onClick={makePassphrase}>Generate passphrase</button>
        <Output text={passphrase} label="Copy passphrase" />
      </Tool>

      <Tool icon="🛡️" title="Password strength checker" hint="Checked on this device only. Don't type your real password into any website — use a similar made-up one to test the pattern.">
        <Field label="Test a password pattern">
          <input className={input} type="password" autoComplete="off" value={pw} onChange={(e) => setPw(e.target.value)} placeholder="Made-up example only" />
        </Field>
        {pw && <Result>Strength: {strength.label} ({strength.score}/4) — {strength.checks.map((c) => `${c.ok ? '✓' : '○'} ${c.label}`).join(' · ')}</Result>}
      </Tool>
    </div>
  )
}

// ---------------- Work ----------------

type KcTask = { id: number; title: string; due: string; priority: string; done: boolean }

function TasksTool({ refreshSummary }: { refreshSummary: () => void }) {
  const [tasks, setTasks] = useState<KcTask[]>([])
  const [title, setTitle] = useState('')
  const [due, setDue] = useState('')
  const [priority, setPriority] = useState('normal')
  const load = useCallback(async () => {
    setTasks(await api<KcTask[]>('/api/extras/tasks'))
  }, [])
  useEffect(() => { void act(load, 'Could not load tasks') }, [load])
  const today = new Date().toISOString().slice(0, 10)
  const add = async () => {
    if (!title.trim()) return
    const ok = await act(async () => {
      await api('/api/extras/tasks', { method: 'POST', body: JSON.stringify({ title: title.trim(), due, priority }) })
      setTitle(''); setDue('')
      await load(); refreshSummary()
    }, 'Could not add task')
    if (ok) toast('Task added', 'success')
  }
  const toggle = (t: KcTask) => void act(async () => {
    await api(`/api/extras/tasks/${t.id}`, { method: 'PATCH', body: JSON.stringify({ done: !t.done }) })
    await load(); refreshSummary()
  }, 'Could not update task')
  const remove = (t: KcTask) => void act(async () => {
    await api(`/api/extras/tasks/${t.id}`, { method: 'DELETE' })
    await load(); refreshSummary()
  }, 'Could not delete task')
  const clearDone = () => void act(async () => {
    await api('/api/extras/tasks/clear-done', { method: 'POST' })
    await load(); refreshSummary()
  }, 'Could not clear tasks')

  return (
    <Tool icon="✅" title="My tasks" hint="Private to you. Overdue tasks are highlighted.">
      <div className="grid gap-2 sm:grid-cols-[1fr_auto_auto_auto]">
        <input className={input} value={title} onChange={(e) => setTitle(e.target.value)}
          placeholder="New task…" aria-label="New task title"
          onKeyDown={(e) => { if (e.key === 'Enter') void add() }} />
        <input className={input} type="date" value={due} onChange={(e) => setDue(e.target.value)} aria-label="Due date" />
        <select className={input} value={priority} onChange={(e) => setPriority(e.target.value)} aria-label="Priority">
          <option value="low">Low</option><option value="normal">Normal</option><option value="high">High</option>
        </select>
        <button type="button" className={btn} onClick={() => void add()} disabled={!title.trim()}>Add</button>
      </div>
      {tasks.length === 0 && <p className="text-sm text-slate-500">No tasks yet — add your next step above.</p>}
      <ul className="space-y-1.5">
        {tasks.map((t) => {
          const overdue = !t.done && t.due && t.due < today
          return (
            <li key={t.id} className={`flex items-center gap-2 rounded-2xl px-3 py-2 ${overdue ? 'bg-red-50 dark:bg-red-950/50' : 'bg-slate-50 dark:bg-slate-800/60'}`}>
              <input type="checkbox" checked={t.done} onChange={() => toggle(t)}
                aria-label={`Mark “${t.title}” ${t.done ? 'not done' : 'done'}`} className="h-5 w-5 shrink-0 accent-amber-700" />
              <span className={`min-w-0 flex-1 break-words text-sm ${t.done ? 'text-slate-400 line-through' : 'font-semibold'}`}>
                {t.title}
                {t.priority === 'high' && <span className="ml-1.5 rounded-full bg-red-100 px-2 py-0.5 text-[11px] font-bold text-red-700 dark:bg-red-950 dark:text-red-200">high</span>}
                {t.due && <span className={`block text-xs font-normal ${overdue ? 'font-bold text-red-600' : 'text-slate-500'}`}>Due {t.due}{overdue ? ' — overdue' : ''}</span>}
              </span>
              <button type="button" className={smallBtn} aria-label={`Delete task ${t.title}`} onClick={() => remove(t)}>Delete</button>
            </li>
          )
        })}
      </ul>
      {tasks.some((t) => t.done) && (
        <button type="button" className={btnGhost} onClick={clearDone}>Clear completed</button>
      )}
    </Tool>
  )
}

function WorkTools({ refreshSummary }: { refreshSummary: () => void }) {
  const [job, setJob] = useState('')
  const [plan, setPlan] = useState('')
  const [days, setDays] = useState('7')
  const [price, setPrice] = useState('')
  const proposal = job || plan ? `Hello! I can help with ${job || 'your project'}.\n\nMy plan: ${plan || '…'}\nTimeline: ${days || '…'} days\nPrice: ${price ? naira(num(price)) : '…'}\n\nI communicate daily and deliver on time. Happy to start with a small paid test so you can judge the quality risk-free.` : ''
  const [hourly, setHourly] = useState('5000')
  const [hours, setHours] = useState('20')
  const rate = num(hourly)
  const [yesterday, setYesterday] = useState('')
  const [todayPlan, setTodayPlan] = useState('')
  const [blocker, setBlocker] = useState('')
  const standup = (yesterday || todayPlan) ? `Yesterday: ${yesterday || '—'}\nToday: ${todayPlan || '—'}\nBlockers: ${blocker || 'None'}` : ''
  const [meeting, setMeeting] = useState('')
  const agenda = meeting ? `Meeting: ${meeting}\n1. Goal of this meeting (2 min)\n2. Updates (10 min)\n3. Decisions needed (10 min)\n4. Next steps + owners (5 min)\nPlease come with your update ready.` : ''
  const [invTo, setInvTo] = useState('')
  const [invItem, setInvItem] = useState('')
  const [invAmount, setInvAmount] = useState('')
  const invoice = (invTo || invItem) ? `INVOICE (KudiCircle test mode — practice only, not a payment demand)\nTo: ${invTo || '…'}\nItem: ${invItem || '…'}\nAmount: ${invAmount ? naira(num(invAmount)) : '…'}\nDate: ${new Date().toISOString().slice(0, 10)}\nThank you for your business!` : ''
  const [briefGoal, setBriefGoal] = useState('')
  const [briefScope, setBriefScope] = useState('')
  const [briefBudget, setBriefBudget] = useState('')
  const brief = (briefGoal || briefScope) ? `Project brief\nGoal: ${briefGoal || '…'}\nScope: ${briefScope || '…'}\nBudget: ${briefBudget ? naira(num(briefBudget)) : '…'}\nDeadline: ${days || '…'} days\nSuccess looks like: delivered on time, communicated daily, revisions included.` : ''
  const [skillsRaw, setSkillsRaw] = useState('')
  const skills = [...new Set(skillsRaw.split(/[,\n]/).map((s) => s.trim()).filter(Boolean)
    .map((s) => s.replace(/\b\w/g, (c) => c.toUpperCase())))].join(', ')
  const checklist = `Delivery checklist\n☐ Final files/links ready\n☐ Tested on mobile + desktop\n☐ Short summary of what was done\n☐ How to use / maintain it\n☐ Ask for review + rating\n☐ Thank the client`

  return (
    <div className="space-y-4">
      <TasksTool refreshSummary={refreshSummary} />
      <Tool icon="📨" title="Proposal builder" hint="A clear, short proposal you can paste into a job application.">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Job / project"><input className={input} value={job} onChange={(e) => setJob(e.target.value)} placeholder="a landing page for your bakery" /></Field>
          <Field label="Your plan"><input className={input} value={plan} onChange={(e) => setPlan(e.target.value)} placeholder="Design, build, 2 revision rounds" /></Field>
          <Field label="Delivery days"><input className={input} inputMode="numeric" value={days} onChange={(e) => setDays(e.target.value)} /></Field>
          <Field label="Price (₦)"><input className={input} inputMode="numeric" value={price} onChange={(e) => setPrice(e.target.value)} placeholder="150000" /></Field>
        </div>
        <Output text={proposal} label="Copy proposal" />
      </Tool>
      <Tool icon="🧮" title="Rate calculator">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Hourly rate (₦)"><input className={input} inputMode="numeric" value={hourly} onChange={(e) => setHourly(e.target.value)} /></Field>
          <Field label="Project hours"><input className={input} inputMode="numeric" value={hours} onChange={(e) => setHours(e.target.value)} /></Field>
        </div>
        <Result>Project: {naira(rate * num(hours))} · Day (8h): {naira(rate * 8)} · Week (40h): {naira(rate * 40)} · Month (~160h): {naira(rate * 160)}</Result>
      </Tool>
      <Tool icon="📋" title="Project brief builder">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Goal"><input className={input} value={briefGoal} onChange={(e) => setBriefGoal(e.target.value)} placeholder="More orders from Instagram" /></Field>
          <Field label="Scope"><input className={input} value={briefScope} onChange={(e) => setBriefScope(e.target.value)} placeholder="Landing page + WhatsApp order button" /></Field>
          <Field label="Budget (₦)"><input className={input} inputMode="numeric" value={briefBudget} onChange={(e) => setBriefBudget(e.target.value)} /></Field>
        </div>
        <Output text={brief} label="Copy brief" />
      </Tool>
      <Tool icon="🧾" title="Invoice text generator" hint="For practice/test-mode records. Real KudiCircle payments happen through escrow contracts.">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Billed to"><input className={input} value={invTo} onChange={(e) => setInvTo(e.target.value)} /></Field>
          <Field label="Item / service"><input className={input} value={invItem} onChange={(e) => setInvItem(e.target.value)} /></Field>
          <Field label="Amount (₦)"><input className={input} inputMode="numeric" value={invAmount} onChange={(e) => setInvAmount(e.target.value)} /></Field>
        </div>
        <Output text={invoice} label="Copy invoice" />
      </Tool>
      <Tool icon="🌅" title="Daily standup builder">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Yesterday"><input className={input} value={yesterday} onChange={(e) => setYesterday(e.target.value)} /></Field>
          <Field label="Today"><input className={input} value={todayPlan} onChange={(e) => setTodayPlan(e.target.value)} /></Field>
          <Field label="Blockers"><input className={input} value={blocker} onChange={(e) => setBlocker(e.target.value)} placeholder="None" /></Field>
        </div>
        <Output text={standup} label="Copy standup" />
      </Tool>
      <Tool icon="🗓️" title="Meeting agenda builder">
        <Field label="Meeting title"><input className={input} value={meeting} onChange={(e) => setMeeting(e.target.value)} placeholder="Weekly project check-in" /></Field>
        <Output text={agenda} label="Copy agenda" />
      </Tool>
      <Tool icon="🏷️" title="Skill-tag cleaner" hint="Paste skills separated by commas or lines — get a clean, deduped list.">
        <textarea className={input} rows={3} value={skillsRaw} onChange={(e) => setSkillsRaw(e.target.value)} placeholder="react, React, tailwind css, node" aria-label="Skills to clean" />
        <Output text={skills} label="Copy skills" />
      </Tool>
      <Tool icon="🚚" title="Delivery checklist">
        <Output text={checklist} label="Copy checklist" />
      </Tool>
    </div>
  )
}

// ---------------- Money (calculators only, test mode) ----------------

const ONES = ['', 'one', 'two', 'three', 'four', 'five', 'six', 'seven', 'eight', 'nine',
  'ten', 'eleven', 'twelve', 'thirteen', 'fourteen', 'fifteen', 'sixteen', 'seventeen', 'eighteen', 'nineteen']
const TENS = ['', '', 'twenty', 'thirty', 'forty', 'fifty', 'sixty', 'seventy', 'eighty', 'ninety']
function wordsUnder1000(n: number): string {
  const parts: string[] = []
  if (n >= 100) parts.push(`${ONES[Math.floor(n / 100)]} hundred`)
  const rest = n % 100
  if (rest >= 20) parts.push(TENS[Math.floor(rest / 10)] + (rest % 10 ? `-${ONES[rest % 10]}` : ''))
  else if (rest > 0) parts.push(ONES[rest])
  return parts.join(' ')
}
export function nairaInWords(amount: number): string {
  const whole = Math.floor(Math.abs(amount))
  if (whole === 0) return 'Zero naira'
  const scales: [number, string][] = [[1e9, 'billion'], [1e6, 'million'], [1e3, 'thousand'], [1, '']]
  const parts: string[] = []
  let rest = whole
  for (const [value, label] of scales) {
    const chunk = Math.floor(rest / value)
    if (chunk > 0) {
      parts.push(wordsUnder1000(chunk) + (label ? ` ${label}` : ''))
      rest -= chunk * value
    }
  }
  const text = parts.join(' ') + ' naira'
  return text.charAt(0).toUpperCase() + text.slice(1)
}

function MoneyTools() {
  const [amount, setAmount] = useState('100000')
  const amt = num(amount)
  const commission = amt * 0.05
  const [goal, setGoal] = useState('500000')
  const [months, setMonths] = useState('10')
  const [income, setIncome] = useState('300000')
  const [loan, setLoan] = useState('1000000')
  const [loanRate, setLoanRate] = useState('24')
  const [loanMonths, setLoanMonths] = useState('12')
  const r = num(loanRate) / 100 / 12
  const n = Math.max(1, Math.round(num(loanMonths)))
  const monthlyLoan = r > 0 ? (num(loan) * r) / (1 - Math.pow(1 + r, -n)) : num(loan) / n
  const [discount, setDiscount] = useState('20')
  const [cost, setCost] = useState('8000')
  const [sell, setSell] = useState('10000')
  const margin = num(sell) > 0 ? ((num(sell) - num(cost)) / num(sell)) * 100 : 0
  const [people, setPeople] = useState('4')
  const [tipPct, setTipPct] = useState('10')

  return (
    <div className="space-y-4">
      <p className="rounded-3xl border border-amber-200 bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-900 dark:border-amber-900 dark:bg-amber-950 dark:text-amber-100">
        🧪 Test mode: these are planning calculators only. No real money moves here,
        and never enter card or bank details anywhere on KudiCircle.
      </p>
      <Tool icon="🔐" title="Escrow fee calculator" hint="Default KudiCircle test-mode fees: 5% commission on release, ₦100 flat cash-out.">
        <Field label="Contract amount (₦)"><input className={input} inputMode="numeric" value={amount} onChange={(e) => setAmount(e.target.value)} /></Field>
        <Result>Commission (5%): {naira(commission)} · Freelancer receives: {naira(amt - commission)} · After ₦100 cash-out fee: {naira(Math.max(0, amt - commission - 100))}</Result>
        <Result>In words: {nairaInWords(amt)}</Result>
      </Tool>
      <Tool icon="🎯" title="Savings-goal calculator">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Goal amount (₦)"><input className={input} inputMode="numeric" value={goal} onChange={(e) => setGoal(e.target.value)} /></Field>
          <Field label="Months to save"><input className={input} inputMode="numeric" value={months} onChange={(e) => setMonths(e.target.value)} /></Field>
        </div>
        <Result>Save {naira(num(months) > 0 ? num(goal) / num(months) : 0)} per month · {naira(num(months) > 0 ? num(goal) / num(months) / 4.33 : 0)} per week</Result>
      </Tool>
      <Tool icon="🥧" title="50/30/20 budget splitter" hint="A simple starting point: needs / wants / savings.">
        <Field label="Monthly income (₦)"><input className={input} inputMode="numeric" value={income} onChange={(e) => setIncome(e.target.value)} /></Field>
        <Result>Needs (50%): {naira(num(income) * 0.5)} · Wants (30%): {naira(num(income) * 0.3)} · Savings (20%): {naira(num(income) * 0.2)}</Result>
      </Tool>
      <Tool icon="🏦" title="Loan repayment calculator" hint="Educational estimate only — always check a lender's real terms before borrowing.">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Loan amount (₦)"><input className={input} inputMode="numeric" value={loan} onChange={(e) => setLoan(e.target.value)} /></Field>
          <Field label="Annual rate (%)"><input className={input} inputMode="numeric" value={loanRate} onChange={(e) => setLoanRate(e.target.value)} /></Field>
          <Field label="Months"><input className={input} inputMode="numeric" value={loanMonths} onChange={(e) => setLoanMonths(e.target.value)} /></Field>
        </div>
        <Result>Monthly payment: {naira(monthlyLoan)} · Total repaid: {naira(monthlyLoan * n)} · Interest: {naira(monthlyLoan * n - num(loan))}</Result>
      </Tool>
      <Tool icon="🏷️" title="Discount, margin, split & tip">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Price (₦)"><input className={input} inputMode="numeric" value={sell} onChange={(e) => setSell(e.target.value)} /></Field>
          <Field label="Discount (%)"><input className={input} inputMode="numeric" value={discount} onChange={(e) => setDiscount(e.target.value)} /></Field>
          <Field label="Your cost (₦)"><input className={input} inputMode="numeric" value={cost} onChange={(e) => setCost(e.target.value)} /></Field>
          <Field label="Split between (people)"><input className={input} inputMode="numeric" value={people} onChange={(e) => setPeople(e.target.value)} /></Field>
          <Field label="Tip (%)"><input className={input} inputMode="numeric" value={tipPct} onChange={(e) => setTipPct(e.target.value)} /></Field>
        </div>
        <Result>
          Sale price: {naira(num(sell) * (1 - num(discount) / 100))} · Profit margin: {margin.toFixed(1)}% ·
          Each person: {naira(num(people) > 0 ? num(sell) / num(people) : 0)} · Tip: {naira(num(sell) * num(tipPct) / 100)}
        </Result>
      </Tool>
    </div>
  )
}

// ---------------- Social ----------------

const POST_IDEAS = [
  'Share one lesson you learned this week in your work.',
  'Show a before/after of something you built or fixed.',
  'Ask your circle: what is your biggest challenge right now?',
  'Celebrate a small win — progress counts.',
  'Share a tool or resource that saves you time.',
  'Tell the story of how you started your hustle.',
  'Post a tip your clients always thank you for.',
  'Ask for feedback on something you are working on.',
  'Shout out someone who helped you recently.',
  'Share your goal for this month and invite accountability.',
  'Explain a common mistake in your field — and the fix.',
  'Post a photo of your workspace and your routine.',
  'Share a quote that keeps you going, in your own words.',
  'Offer a free mini-tip thread in your skill area.',
]
const ICEBREAKERS = [
  'What is one skill you want to learn this year?',
  'Tea or coffee — and how do you take it?',
  'What was your first ever job or hustle?',
  'Which Nigerian city would you love to work from for a month?',
  'What song gets you into work mode?',
  'If money was no object, what would you build?',
  'What is the best advice you ever received?',
  'Morning person or night owl?',
  'What small thing made you smile this week?',
  'Which app can you not live without?',
]
const POLL_IDEAS = [
  'What should I post more of: tips, behind-the-scenes, or client stories?',
  'Best time for a live session: morning, afternoon, or evening?',
  'Which service should I launch next?',
  'Remote work or office — which do you prefer?',
  'What is your biggest freelancing challenge: clients, pricing, or time?',
]

function SocialTools() {
  const [topic, setTopic] = useState('')
  const hashtags = topic.toLowerCase().replace(/[^a-z0-9 ]/g, '').split(/\s+/).filter((w) => w.length > 2)
    .slice(0, 5).map((w) => `#${w}`).join(' ')
  const caption = topic ? `${topic}\n\nWhat do you think? Drop your thoughts below 👇\n${hashtags} #KudiCircle` : ''
  const [friend, setFriend] = useState('')
  const [reason, setReason] = useState('')
  const shoutout = friend ? `🌟 Shoutout to ${friend}! ${reason || 'Thank you for being part of this circle.'} Show them some love 👇` : ''
  const [eventName, setEventName] = useState('')
  const [eventWhen, setEventWhen] = useState('')
  const [eventWhere, setEventWhere] = useState('')
  const invite = eventName ? `🎉 You're invited: ${eventName}\n🗓️ ${eventWhen || 'Date TBC'}\n📍 ${eventWhere || 'Location TBC'}\nRSVP on KudiCircle Events — see you there!` : ''
  const [ice, setIce] = useState(ICEBREAKERS[dayIndex(ICEBREAKERS.length)])
  const groupRules = `Group rules\n1. Be kind — no insults, spam or scams.\n2. Keep posts on-topic.\n3. No sharing other people's private info.\n4. Money deals go through KudiCircle escrow (test mode).\n5. Admins may remove posts that break these rules.`

  return (
    <div className="space-y-4">
      <Tool icon="💡" title="Post idea of the day">
        <Result>{POST_IDEAS[dayIndex(POST_IDEAS.length)]}</Result>
      </Tool>
      <Tool icon="✍️" title="Caption + hashtag builder">
        <Field label="What is your post about?"><input className={input} value={topic} onChange={(e) => setTopic(e.target.value)} placeholder="Just launched my new portfolio website" /></Field>
        <Output text={caption} label="Copy caption" />
      </Tool>
      <Tool icon="🌟" title="Shoutout builder">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Who (@username)"><input className={input} value={friend} onChange={(e) => setFriend(e.target.value)} placeholder="@username" /></Field>
          <Field label="Why"><input className={input} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Delivered amazing work, ahead of time!" /></Field>
        </div>
        <Output text={shoutout} label="Copy shoutout" />
      </Tool>
      <Tool icon="🎉" title="Event invite builder">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Event name"><input className={input} value={eventName} onChange={(e) => setEventName(e.target.value)} /></Field>
          <Field label="When"><input className={input} value={eventWhen} onChange={(e) => setEventWhen(e.target.value)} placeholder="Sat 20 Dec, 4pm WAT" /></Field>
          <Field label="Where"><input className={input} value={eventWhere} onChange={(e) => setEventWhere(e.target.value)} placeholder="Online / Kano" /></Field>
        </div>
        <Output text={invite} label="Copy invite" />
      </Tool>
      <Tool icon="🧊" title="Icebreaker question">
        <Result>{ice}</Result>
        <button type="button" className={btnGhost}
          onClick={() => setIce(ICEBREAKERS[Math.floor(Math.random() * ICEBREAKERS.length)])}>
          Another question
        </button>
      </Tool>
      <Tool icon="📊" title="Poll ideas">
        <ul className="space-y-1.5 text-sm">
          {POLL_IDEAS.map((p) => (
            <li key={p} className="flex items-center gap-2 rounded-2xl bg-slate-50 px-3 py-2 dark:bg-slate-800/60">
              <span className="min-w-0 flex-1">{p}</span>
              <button type="button" className={smallBtn} onClick={() => void copyText(p)}>Copy</button>
            </li>
          ))}
        </ul>
      </Tool>
      <Tool icon="📜" title="Group rules template">
        <Output text={groupRules} label="Copy group rules" />
      </Tool>
    </div>
  )
}

// ---------------- Discover & productivity ----------------

type KcNote = { id: number; title: string; body: string; pinned: boolean; updatedAt: string }
type KcLink = { id: number; url: string; title: string; tag: string }

function NotesTool({ refreshSummary }: { refreshSummary: () => void }) {
  const [notes, setNotes] = useState<KcNote[]>([])
  const [title, setTitle] = useState('')
  const [body, setBody] = useState('')
  const [query, setQuery] = useState('')
  const load = useCallback(async (q = '') => {
    setNotes(await api<KcNote[]>(`/api/extras/notes${q ? `?q=${encodeURIComponent(q)}` : ''}`))
  }, [])
  useEffect(() => { void act(() => load(), 'Could not load notes') }, [load])
  const add = () => void act(async () => {
    await api('/api/extras/notes', { method: 'POST', body: JSON.stringify({ title: title.trim(), body }) })
    setTitle(''); setBody('')
    await load(query); refreshSummary()
    toast('Note saved', 'success')
  }, 'Could not save note')
  const togglePin = (n: KcNote) => void act(async () => {
    await api(`/api/extras/notes/${n.id}`, { method: 'PATCH', body: JSON.stringify({ pinned: !n.pinned }) })
    await load(query)
  }, 'Could not update note')
  const remove = (n: KcNote) => void act(async () => {
    await api(`/api/extras/notes/${n.id}`, { method: 'DELETE' })
    await load(query); refreshSummary()
  }, 'Could not delete note')

  return (
    <Tool icon="📝" title="Private notes" hint="Only you can see these. Pin the important ones.">
      <Field label="Title (optional)"><input className={input} value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Ideas for next week" /></Field>
      <Field label="Note">
        <textarea className={input} rows={3} value={body} onChange={(e) => setBody(e.target.value)} placeholder="Write it down before you forget…" />
      </Field>
      <button type="button" className={btn} onClick={add} disabled={!title.trim() && !body.trim()}>Save note</button>
      <Field label="Search notes">
        <input className={input} type="search" value={query} placeholder="Search…"
          onChange={(e) => { setQuery(e.target.value); void act(() => load(e.target.value.trim()), 'Search failed') }} />
      </Field>
      {notes.length === 0 && <p className="text-sm text-slate-500">No notes{query ? ' match your search' : ' yet'}.</p>}
      <ul className="space-y-2">
        {notes.map((n) => (
          <li key={n.id} className="rounded-2xl bg-slate-50 px-3 py-2.5 dark:bg-slate-800/60">
            <p className="break-words text-sm font-bold text-slate-900 dark:text-white">
              {n.pinned ? '📌 ' : ''}{n.title || 'Untitled note'}
            </p>
            {n.body && <p className="mt-0.5 whitespace-pre-wrap break-words text-sm">{n.body}</p>}
            <div className="mt-2 flex flex-wrap gap-1.5">
              <button type="button" className={smallBtn} onClick={() => togglePin(n)}>{n.pinned ? 'Unpin' : 'Pin'}</button>
              <button type="button" className={smallBtn} onClick={() => void copyText([n.title, n.body].filter(Boolean).join('\n'))}>Copy</button>
              <button type="button" className={smallBtn} onClick={() => remove(n)}>Delete</button>
            </div>
          </li>
        ))}
      </ul>
    </Tool>
  )
}

function LinksTool({ refreshSummary }: { refreshSummary: () => void }) {
  const [links, setLinks] = useState<KcLink[]>([])
  const [url, setUrl] = useState('')
  const [title, setTitle] = useState('')
  const [tag, setTag] = useState('')
  const load = useCallback(async () => {
    setLinks(await api<KcLink[]>('/api/extras/links'))
  }, [])
  useEffect(() => { void act(load, 'Could not load reading list') }, [load])
  const add = () => void act(async () => {
    await api('/api/extras/links', {
      method: 'POST',
      body: JSON.stringify({ url: url.trim(), title: title.trim(), tag: tag.trim() }),
    })
    setUrl(''); setTitle(''); setTag('')
    await load(); refreshSummary()
    toast('Link saved', 'success')
  }, 'Could not save link')
  const remove = (l: KcLink) => void act(async () => {
    await api(`/api/extras/links/${l.id}`, { method: 'DELETE' })
    await load(); refreshSummary()
  }, 'Could not delete link')

  return (
    <Tool icon="🔗" title="Reading list" hint="Save links to read later. Only http/https links; KudiCircle never opens them for you.">
      <div className="grid gap-2 sm:grid-cols-[1fr_1fr_auto]">
        <input className={input} type="url" inputMode="url" value={url} onChange={(e) => setUrl(e.target.value)}
          placeholder="https://…" aria-label="Link URL" />
        <input className={input} value={title} onChange={(e) => setTitle(e.target.value)}
          placeholder="Title (optional)" aria-label="Link title" />
        <input className={input} value={tag} onChange={(e) => setTag(e.target.value)}
          placeholder="Tag" aria-label="Link tag" />
      </div>
      <button type="button" className={btn} onClick={add} disabled={!url.trim()}>Save link</button>
      {links.length === 0 && <p className="text-sm text-slate-500">Your reading list is empty.</p>}
      <ul className="space-y-1.5">
        {links.map((l) => (
          <li key={l.id} className="flex items-center gap-2 rounded-2xl bg-slate-50 px-3 py-2 dark:bg-slate-800/60">
            <span className="min-w-0 flex-1">
              <a href={l.url} target="_blank" rel="noreferrer noopener"
                className="block truncate text-sm font-bold text-amber-700 hover:underline dark:text-amber-300">
                {l.title || l.url}
              </a>
              <span className="block truncate text-xs text-slate-500">{l.url}{l.tag ? ` · #${l.tag}` : ''}</span>
            </span>
            <button type="button" className={smallBtn} onClick={() => void copyText(l.url)}>Copy</button>
            <button type="button" className={smallBtn} aria-label={`Delete link ${l.title || l.url}`} onClick={() => remove(l)}>Delete</button>
          </li>
        ))}
      </ul>
    </Tool>
  )
}

const TIMEZONES = ['Africa/Lagos', 'Africa/Accra', 'Africa/Nairobi', 'Africa/Johannesburg',
  'Europe/London', 'Europe/Paris', 'America/New_York', 'America/Chicago', 'America/Los_Angeles',
  'Asia/Dubai', 'Asia/Kolkata', 'Asia/Singapore', 'Australia/Sydney', 'UTC']

function DiscoverTools({ refreshSummary }: { refreshSummary: () => void }) {
  const [text, setText] = useState('')
  const words = text.trim() ? text.trim().split(/\s+/).length : 0
  const [caseOut, setCaseOut] = useState('')
  const slug = text.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '')
    .replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '')
  const [lines, setLines] = useState('')
  const [linesOut, setLinesOut] = useState('')
  const [dirtyLink, setDirtyLink] = useState('')
  const cleanLink = useMemo(() => {
    try {
      const u = new URL(dirtyLink.trim())
      // Snapshot keys first: deleting while iterating would skip entries.
      for (const key of [...u.searchParams.keys()]) {
        if (/^(utm_|fbclid|gclid|mc_|ref$|si$)/.test(key)) u.searchParams.delete(key)
      }
      return u.toString()
    } catch { return '' }
  }, [dirtyLink])
  const [tzFrom, setTzFrom] = useState('Africa/Lagos')
  const [tzTo, setTzTo] = useState('Europe/London')
  const [tzTime, setTzTime] = useState('12:00')
  const tzResult = useMemo(() => {
    try {
      const [h, m] = tzTime.split(':').map(Number)
      if (!Number.isFinite(h) || !Number.isFinite(m)) return ''
      // Anchor: today at that wall-clock time in tzFrom, via offset math.
      const now = new Date()
      const guess = new Date(Date.UTC(now.getFullYear(), now.getMonth(), now.getDate(), h, m))
      const inFrom = new Date(guess.toLocaleString('en-US', { timeZone: tzFrom }))
      const utc = new Date(guess.getTime() + (guess.getTime() - inFrom.getTime()))
      return new Intl.DateTimeFormat('en-GB', {
        timeZone: tzTo, hour: '2-digit', minute: '2-digit', weekday: 'short', day: 'numeric', month: 'short',
      }).format(utc)
    } catch { return '' }
  }, [tzFrom, tzTo, tzTime])
  const [deadline, setDeadline] = useState('')
  const [birth, setBirth] = useState('')
  const daysTo = deadline ? Math.ceil((new Date(deadline + 'T00:00:00').getTime() - Date.now()) / 86400000) : null
  const age = useMemo(() => {
    if (!birth) return null
    const b = new Date(birth + 'T00:00:00')
    const now = new Date()
    let years = now.getFullYear() - b.getFullYear()
    if (now < new Date(now.getFullYear(), b.getMonth(), b.getDate())) years -= 1
    return years >= 0 && years < 150 ? years : null
  }, [birth])
  const [unitVal, setUnitVal] = useState('10')
  const uv = num(unitVal)
  const [baseColor, setBaseColor] = useState('#d97706')
  const palette = useMemo(() => {
    const hex = baseColor.replace('#', '')
    if (!/^[0-9a-f]{6}$/i.test(hex)) return []
    const r = parseInt(hex.slice(0, 2), 16) / 255
    const g = parseInt(hex.slice(2, 4), 16) / 255
    const b = parseInt(hex.slice(4, 6), 16) / 255
    const max = Math.max(r, g, b); const min = Math.min(r, g, b)
    let h = 0; const l = (max + min) / 2
    const s = max === min ? 0 : (max - min) / (1 - Math.abs(2 * l - 1))
    if (max !== min) {
      if (max === r) h = ((g - b) / (max - min)) % 6
      else if (max === g) h = (b - r) / (max - min) + 2
      else h = (r - g) / (max - min) + 4
      h *= 60; if (h < 0) h += 360
    }
    const hsl = (hue: number, light: number) =>
      `hsl(${Math.round(((hue % 360) + 360) % 360)} ${Math.round(s * 100)}% ${Math.round(light * 100)}%)`
    return [hsl(h, l), hsl(h + 30, l), hsl(h + 180, l), hsl(h, Math.min(0.85, l + 0.25)), hsl(h, Math.max(0.15, l - 0.25))]
  }, [baseColor])

  return (
    <div className="space-y-4">
      <NotesTool refreshSummary={refreshSummary} />
      <LinksTool refreshSummary={refreshSummary} />
      <Tool icon="🔤" title="Text tools" hint="Word count, case converter and slug maker in one place.">
        <textarea className={input} rows={4} value={text} onChange={(e) => setText(e.target.value)}
          placeholder="Paste or type text…" aria-label="Text to analyse" />
        <Result>{words} words · {text.length} characters · ~{Math.max(words ? 1 : 0, Math.ceil(words / 200))} min read{slug ? ` · slug: ${slug}` : ''}</Result>
        <div className="flex flex-wrap gap-1.5">
          <button type="button" className={chip} onClick={() => setCaseOut(text.toUpperCase())}>UPPERCASE</button>
          <button type="button" className={chip} onClick={() => setCaseOut(text.toLowerCase())}>lowercase</button>
          <button type="button" className={chip} onClick={() => setCaseOut(text.replace(/\b\w/g, (c) => c.toUpperCase()))}>Title Case</button>
          <button type="button" className={chip} onClick={() => setCaseOut(text.replace(/(^\s*\w|[.!?]\s*\w)/g, (c) => c.toUpperCase()))}>Sentence case</button>
          {slug && <button type="button" className={chip} onClick={() => void copyText(slug, 'Slug copied')}>Copy slug</button>}
        </div>
        <Output text={caseOut} />
      </Tool>
      <Tool icon="🧹" title="Dedupe & sort lines">
        <textarea className={input} rows={4} value={lines} onChange={(e) => setLines(e.target.value)}
          placeholder={'One item per line…'} aria-label="Lines to clean" />
        <div className="flex flex-wrap gap-1.5">
          <button type="button" className={chip} onClick={() => setLinesOut([...new Set(lines.split('\n').map((l) => l.trim()).filter(Boolean))].join('\n'))}>Remove duplicates</button>
          <button type="button" className={chip} onClick={() => setLinesOut([...new Set(lines.split('\n').map((l) => l.trim()).filter(Boolean))].sort((a, b) => a.localeCompare(b)).join('\n'))}>Dedupe + sort A–Z</button>
        </div>
        <Output text={linesOut} />
      </Tool>
      <Tool icon="🧼" title="Link cleaner" hint="Strips utm/tracking parameters before you share a link.">
        <input className={input} type="url" inputMode="url" value={dirtyLink} onChange={(e) => setDirtyLink(e.target.value)}
          placeholder="https://example.com/page?utm_source=…" aria-label="Link to clean" />
        <Output text={cleanLink} label="Copy clean link" />
      </Tool>
      <Tool icon="🌍" title="Timezone converter" hint="Handy for client calls across timezones.">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Time"><input className={input} type="time" value={tzTime} onChange={(e) => setTzTime(e.target.value)} /></Field>
          <Field label="From">
            <select className={input} value={tzFrom} onChange={(e) => setTzFrom(e.target.value)}>
              {TIMEZONES.map((tz) => <option key={tz} value={tz}>{tz.replace('_', ' ')}</option>)}
            </select>
          </Field>
          <Field label="To">
            <select className={input} value={tzTo} onChange={(e) => setTzTo(e.target.value)}>
              {TIMEZONES.map((tz) => <option key={tz} value={tz}>{tz.replace('_', ' ')}</option>)}
            </select>
          </Field>
        </div>
        {tzResult && <Result>{tzTime} in {tzFrom.replace('_', ' ')} = {tzResult} in {tzTo.replace('_', ' ')}</Result>}
      </Tool>
      <Tool icon="⏳" title="Deadline countdown & age">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Deadline date"><input className={input} type="date" value={deadline} onChange={(e) => setDeadline(e.target.value)} /></Field>
          <Field label="Date of birth"><input className={input} type="date" value={birth} onChange={(e) => setBirth(e.target.value)} /></Field>
        </div>
        {daysTo !== null && <Result>{daysTo > 0 ? `${daysTo} day${daysTo === 1 ? '' : 's'} to go` : daysTo === 0 ? 'That is today!' : `${-daysTo} day${daysTo === -1 ? '' : 's'} ago`}</Result>}
        {age !== null && <Result>Age: {age} years</Result>}
      </Tool>
      <Tool icon="📐" title="Unit converter">
        <Field label="Value"><input className={input} inputMode="decimal" value={unitVal} onChange={(e) => setUnitVal(e.target.value)} /></Field>
        <Result>
          {uv} km = {(uv * 0.621371).toFixed(2)} miles · {uv} kg = {(uv * 2.20462).toFixed(2)} lb ·
          {' '}{uv}°C = {(uv * 9 / 5 + 32).toFixed(1)}°F · {uv} MB ≈ {(uv / 1024).toFixed(3)} GB
        </Result>
      </Tool>
      <Tool icon="🎨" title="Colour palette generator" hint="Pick a brand colour — get harmonious shades. Tap a swatch to copy.">
        <Field label="Base colour">
          <input className="h-11 w-full cursor-pointer rounded-2xl border border-slate-300 bg-white p-1 dark:border-slate-700 dark:bg-slate-800"
            type="color" value={baseColor} onChange={(e) => setBaseColor(e.target.value)} />
        </Field>
        <div className="flex flex-wrap gap-2">
          {palette.map((c) => (
            <button key={c} type="button" title={`Copy ${c}`} aria-label={`Copy colour ${c}`}
              className="h-12 w-16 rounded-2xl border border-black/10 transition active:scale-95"
              style={{ background: c }} onClick={() => void copyText(c, `${c} copied`)} />
          ))}
        </div>
      </Tool>
    </div>
  )
}

// ---------------- Fun ----------------

const HAUSA_PHRASES: [string, string][] = [
  ['Sannu!', 'Hello / greetings'],
  ['Na gode sosai', 'Thank you very much'],
  ['Lafiya kalau?', 'How is your health? (Are you well?)'],
  ['Ina kwana?', 'Good morning (how did you sleep?)'],
  ['Barka da rana', 'Good afternoon'],
  ['Sai gobe', 'See you tomorrow'],
  ['Allah ya sa mu dace', 'May God grant us success'],
  ['A hankali', 'Take it easy / gently'],
  ['Mu tafi', "Let's go"],
  ['Kudi', 'Money'],
  ['Aboki', 'Friend'],
  ['Gida', 'Home / house'],
  ['Aiki', 'Work'],
  ['Karatu', 'Study / reading'],
  ['Zaman lafiya', 'Peaceful living'],
  ['Hakuri', 'Patience'],
  ['Gaskiya', 'Truth'],
  ['Soyayya', 'Love'],
  ['Farin ciki', 'Happiness / joy'],
  ['Nasara', 'Victory / success'],
  ['Albarka', 'Blessing'],
]
const PROVERBS = [
  'Hakuri maganin zaman duniya — Patience is the medicine for living in this world.',
  'Komai nisan jifa, kasa zai fado — However far you throw, it lands on the ground. (Actions have consequences.)',
  'Abin da ka shuka, shi za ka girba — What you sow is what you reap.',
  'Kowa ya ci zomo, ya ci gudu — Whoever eats a hare must also run. (No reward without effort.)',
  'Ruwan dare, maganin mai jin kishi — Night rain is medicine for the jealous. (Good fortune comes quietly.)',
  'Idan ka ga gemun dan uwanka ya kama da wuta, shafa wa naka ruwa — If your brother’s beard catches fire, wet yours. (Learn from others’ mistakes.)',
  'Magana jari ce — Speech is capital. (Words have value; use them well.)',
  'Duk wanda ya ce zai yi, ya riga ya yi rabi — Whoever says “I will do it” has already done half.',
]
const AFFIRMATIONS = [
  'I am building something real, one day at a time.',
  'My skills are valuable and clients need them.',
  'Small consistent steps beat occasional big leaps.',
  'I communicate clearly and deliver with pride.',
  'Today I choose focus over worry.',
  'My circle grows stronger when I show up.',
  'I am allowed to rest and still succeed.',
]
const GRATITUDE = [
  'Name one person who helped you recently — thank them today.',
  'What is one thing your body did for you today?',
  'Which small comfort (food, music, shade) are you grateful for?',
  'What did you learn this week that you did not know before?',
  'Name one thing about your home or neighbourhood you appreciate.',
  'Who believed in you early? Send them a kind message.',
  'What progress — however small — can you celebrate today?',
]

function useCountdown() {
  const [left, setLeft] = useState(0)
  const [running, setRunning] = useState(false)
  const timer = useRef<number | null>(null)
  const stop = useCallback(() => {
    if (timer.current) window.clearInterval(timer.current)
    timer.current = null
    setRunning(false)
  }, [])
  const start = useCallback((seconds: number) => {
    stop()
    setLeft(seconds)
    setRunning(true)
    timer.current = window.setInterval(() => {
      setLeft((prev) => {
        if (prev <= 1) {
          stop()
          toast('Time! ⏰', 'success')
          return 0
        }
        return prev - 1
      })
    }, 1000)
  }, [stop])
  useEffect(() => stop, [stop])
  return { left, running, start, stop }
}
function mmss(total: number): string {
  return `${String(Math.floor(total / 60)).padStart(2, '0')}:${String(total % 60).padStart(2, '0')}`
}

function FunTools() {
  const [hausa, meaning] = HAUSA_PHRASES[dayIndex(HAUSA_PHRASES.length)]
  const pomodoro = useCountdown()
  const breathing = useCountdown()
  const [breathPhase, setBreathPhase] = useState('')
  const [dice, setDice] = useState<number | null>(null)
  const [coin, setCoin] = useState('')
  const [names, setNames] = useState('')
  const [winner, setWinner] = useState('')
  const pickWinner = () => {
    const list = names.split(/[,\n]/).map((s) => s.trim()).filter(Boolean)
    if (!list.length) { toast('Add some names first', 'error'); return }
    setWinner(list[Math.floor(Math.random() * list.length)])
  }
  const startBreathing = () => {
    // 4-4-4 box breathing for one minute, phase label updates each second.
    breathing.start(60)
    const phases = ['Breathe in…', 'Hold…', 'Breathe out…']
    let tick = 0
    setBreathPhase(phases[0])
    const id = window.setInterval(() => {
      tick += 1
      if (tick >= 60) { window.clearInterval(id); setBreathPhase('Done — well done 🌿'); return }
      setBreathPhase(phases[Math.floor(tick / 4) % 3])
    }, 1000)
  }

  return (
    <div className="space-y-4">
      <Tool icon="🗣️" title="Hausa phrase of the day">
        <Result>“{hausa}” — {meaning}</Result>
        <button type="button" className={smallBtn} onClick={() => void copyText(`${hausa} — ${meaning}`)}>Copy phrase</button>
      </Tool>
      <Tool icon="📜" title="Proverb of the day">
        <Result>{PROVERBS[dayIndex(PROVERBS.length)]}</Result>
      </Tool>
      <Tool icon="🌟" title="Affirmation & gratitude">
        <Result>{AFFIRMATIONS[dayIndex(AFFIRMATIONS.length)]}</Result>
        <Result>🙏 {GRATITUDE[dayIndex(GRATITUDE.length)]}</Result>
      </Tool>
      <Tool icon="🍅" title="Pomodoro focus timer" hint="25 minutes of focus, then a break. You have got this.">
        <p className="text-4xl font-extrabold tabular-nums text-slate-900 dark:text-white" aria-live="polite">
          {mmss(pomodoro.left)}
        </p>
        <div className="flex flex-wrap gap-1.5">
          <button type="button" className={btn} onClick={() => pomodoro.start(25 * 60)}>Focus 25 min</button>
          <button type="button" className={btnGhost} onClick={() => pomodoro.start(5 * 60)}>Break 5 min</button>
          {pomodoro.running && <button type="button" className={btnGhost} onClick={pomodoro.stop}>Stop</button>}
        </div>
      </Tool>
      <Tool icon="🌿" title="Breathing exercise" hint="One minute of 4-4-4 box breathing.">
        {breathPhase && <Result>{breathPhase}{breathing.running ? ` (${breathing.left}s)` : ''}</Result>}
        <button type="button" className={btn} onClick={startBreathing} disabled={breathing.running}>
          {breathing.running ? 'Breathing…' : 'Start 1 minute'}
        </button>
      </Tool>
      <Tool icon="🎲" title="Dice & coin">
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" className={btn} onClick={() => setDice(1 + Math.floor(Math.random() * 6))}>Roll dice</button>
          <button type="button" className={btnGhost} onClick={() => setCoin(Math.random() < 0.5 ? 'Heads 🪙' : 'Tails 🪙')}>Flip coin</button>
          {dice !== null && <span className="text-2xl font-extrabold" aria-live="polite">{['⚀', '⚁', '⚂', '⚃', '⚄', '⚅'][dice - 1]} {dice}</span>}
          {coin && <span className="font-extrabold" aria-live="polite">{coin}</span>}
        </div>
      </Tool>
      <Tool icon="🎡" title="Random name picker" hint="Paste names (one per line or comma-separated) and pick a winner — great for giveaways.">
        <textarea className={input} rows={4} value={names} onChange={(e) => setNames(e.target.value)}
          placeholder={'Aisha\nBello\nChidi'} aria-label="Names to pick from" />
        <button type="button" className={btn} onClick={pickWinner}>Pick a winner</button>
        {winner && <Result>🏆 {winner}</Result>}
      </Tool>
    </div>
  )
}

// ---------------- Admin (staff only) ----------------

function AdminTools() {
  const [annTitle, setAnnTitle] = useState('')
  const [annBody, setAnnBody] = useState('')
  const announcement = annTitle ? `📢 ${annTitle}\n${annBody}\n— KudiCircle team` : ''
  const templates: [string, string][] = [
    ['Friendly warning', 'Hello, a quick reminder to keep posts kind and on-topic so everyone enjoys KudiCircle. Thank you! 🙏'],
    ['Content removed', 'Hello, your recent post was removed because it broke our community rules. You are welcome to repost a version that follows the rules.'],
    ['Appeal reply', 'Thanks for reaching out. We reviewed your case again — here is what we found and what happens next: …'],
    ['Scam warning', '⚠️ Safety reminder: KudiCircle money is test mode only. Never send real money, card or bank details to anyone claiming to be staff.'],
  ]
  return (
    <div className="space-y-4">
      <Tool icon="📢" title="Announcement builder" hint="Draft it here, then paste into the admin announcement banner.">
        <Field label="Headline"><input className={input} value={annTitle} onChange={(e) => setAnnTitle(e.target.value)} placeholder="New: Toolbox is live!" /></Field>
        <Field label="Details">
          <textarea className={input} rows={3} value={annBody} onChange={(e) => setAnnBody(e.target.value)} placeholder="What changed, who it helps, where to find it…" />
        </Field>
        <Output text={announcement} label="Copy announcement" />
      </Tool>
      <Tool icon="💬" title="Moderation reply templates">
        <ul className="space-y-2">
          {templates.map(([label, text]) => (
            <li key={label} className="rounded-2xl bg-slate-50 px-3 py-2.5 dark:bg-slate-800/60">
              <p className="text-sm font-bold text-slate-900 dark:text-white">{label}</p>
              <p className="mt-0.5 text-sm">{text}</p>
              <button type="button" className={`${smallBtn} mt-2`} onClick={() => void copyText(text)}>Copy</button>
            </li>
          ))}
        </ul>
      </Tool>
    </div>
  )
}
