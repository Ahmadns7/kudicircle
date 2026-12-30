import { useEffect, useState } from 'react'
import { ActionSheet, ViewSkeleton, api, btn, btnDanger, btnGhost, card, input, toast } from './ui'
import { useI18n } from './i18n'

// Items 5, 7, 8 (frontend): shared report/block menu surfaced on posts,
// comments, profiles, messages, jobs, services and marketplace listings;
// the step-up prompt (fresh TOTP code, or password re-entry without 2FA);
// and the public verified-badge criteria page with the viewer's progress.

export type ReportTargetType =
  | 'user' | 'post' | 'comment' | 'wall_comment' | 'message' | 'service' | 'job' | 'listing'

const REPORT_REASONS: [string, string][] = [
  ['spam', 'Spam'],
  ['scam_fraud', 'Scam or fraud'],
  ['harassment', 'Harassment'],
  ['hate', 'Hate speech'],
  ['sexual_content', 'Sexual content'],
  ['violence', 'Violence'],
  ['impersonation', 'Impersonation'],
  ['copyright', 'Copyright'],
  ['off_platform_payment', 'Asking for off-platform payment'],
  ['other', 'Other'],
]

const TARGET_LABEL: Record<ReportTargetType, string> = {
  user: 'profile', post: 'post', comment: 'comment', wall_comment: 'wall comment',
  message: 'message', service: 'service', job: 'job', listing: 'listing',
}

/**
 * "•••" menu with Report and (when the owner is someone else) Block.
 * Renders nothing for your own content. `onBlocked` lets the host view
 * refresh/hide content after a block.
 */
export function ReportBlockMenu({ targetType, targetId, ownerId, meId, ownerName, onBlocked }: {
  targetType: ReportTargetType
  targetId: number
  ownerId: number
  meId: number
  ownerName?: string
  onBlocked?: () => void
}) {
  const [open, setOpen] = useState(false)
  const [mode, setMode] = useState<'menu' | 'report' | 'block'>('menu')
  const [reason, setReason] = useState('spam')
  const [details, setDetails] = useState('')
  const [busy, setBusy] = useState(false)
  if (!ownerId || ownerId === meId || targetId <= 0) return null
  const label = TARGET_LABEL[targetType]

  async function submitReport() {
    setBusy(true)
    try {
      const r = await api<{ message: string }>('/api/reports', {
        method: 'POST',
        body: JSON.stringify({ targetType, targetId, reason, details: details.trim() }),
      })
      toast(r.message, 'success')
      setOpen(false); setMode('menu'); setDetails('')
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not submit report', 'error')
    } finally { setBusy(false) }
  }

  async function submitBlock() {
    setBusy(true)
    try {
      await api('/api/security/blocks', { method: 'POST', body: JSON.stringify({ userId: ownerId }) })
      toast(`${ownerName ?? 'That user'} blocked. They can no longer interact with you.`, 'success')
      setOpen(false); setMode('menu')
      onBlocked?.()
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not block user', 'error')
    } finally { setBusy(false) }
  }

  return (
    <span className="inline-block">
      <button type="button" aria-haspopup="dialog" aria-expanded={open}
        aria-label={`Report or block this ${label}`}
        onClick={() => { setOpen(true); setMode('menu') }}
        className="touch-target rounded-full px-2 py-1 text-sm font-bold text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800">
        •••
      </button>
      {open && (
        <ActionSheet label={`Actions for this ${label}`}
          title={`${label[0].toUpperCase()}${label.slice(1)} options`}
          onClose={() => { setOpen(false); setMode('menu') }}>
          {mode === 'menu' && (
            <span className="flex flex-col gap-2">
              <button type="button" className={`${btnGhost} w-full justify-start whitespace-normal text-left`} onClick={() => setMode('report')}>
                🚩 Report this {label}
              </button>
              <button type="button" className={`${btnGhost} w-full justify-start whitespace-normal text-left break-words`} onClick={() => setMode('block')}>
                🚫 Block {ownerName ?? 'this user'}
              </button>
            </span>
          )}
          {mode === 'report' && (
            <span className="flex flex-col gap-2">
              <label className="text-sm font-semibold text-slate-700 dark:text-slate-200">
                Why are you reporting this {label}?
                <select aria-label="Report reason" className={`${input} mt-1`} value={reason}
                  onChange={(e) => setReason(e.target.value)}>
                  {REPORT_REASONS.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
                </select>
              </label>
              <textarea aria-label="Report details (optional)" className={input} rows={3} maxLength={1000}
                placeholder="Details (optional)" value={details}
                onChange={(e) => setDetails(e.target.value)} />
              <span className="flex flex-wrap gap-2">
                <button type="button" className={btn} disabled={busy} onClick={() => void submitReport()}>
                  Submit report
                </button>
                <button type="button" className={btnGhost} disabled={busy}
                  onClick={() => { setOpen(false); setMode('menu') }}>Cancel</button>
              </span>
              <span className="text-xs text-slate-500">
                We keep a copy of the {label} for review. Track it under Security → My reports.
              </span>
            </span>
          )}
          {mode === 'block' && (
            <span className="flex flex-col gap-2">
              <span className="break-words text-sm">
                Block <strong>{ownerName ?? 'this user'}</strong>? They will not be able to
                message or interact with you, and you will stop seeing each other.
                You can unblock any time in Security settings.
              </span>
              <span className="flex flex-wrap gap-2">
                <button type="button" className={btnDanger} disabled={busy} onClick={() => void submitBlock()}>
                  Block
                </button>
                <button type="button" className={btnGhost} disabled={busy}
                  onClick={() => { setOpen(false); setMode('menu') }}>Cancel</button>
              </span>
            </span>
          )}
        </ActionSheet>
      )}
    </span>
  )
}

/**
 * Step-up confirmation field for sensitive actions (item 5): a fresh
 * authenticator code when 2FA is on, otherwise password re-entry.
 * `totpEnabled === null` while the status check is still loading.
 */
export function StepUpPrompt({ totpEnabled, password, setPassword, code, setCode, actionLabel }: {
  totpEnabled: boolean | null
  password: string
  setPassword: (v: string) => void
  code: string
  setCode: (v: string) => void
  actionLabel: string
}) {
  if (totpEnabled === null) {
    return <p className="text-sm text-slate-500">Checking your security settings…</p>
  }
  if (totpEnabled) {
    return (
      <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200">
        Authenticator code
        <input aria-label={`Authenticator code to confirm ${actionLabel}`} className={`${input} mt-1 w-44`}
          inputMode="numeric" autoComplete="one-time-code" maxLength={6} placeholder="6-digit code"
          value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))} />
        <span className="mt-1 block text-xs font-normal text-slate-500">
          Enter a fresh code from your authenticator app to confirm {actionLabel}.
        </span>
      </label>
    )
  }
  return (
    <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200">
      Confirm your password
      <input aria-label={`Password to confirm ${actionLabel}`} type="password"
        className={`${input} mt-1 w-64`} autoComplete="current-password"
        value={password} onChange={(e) => setPassword(e.target.value)} />
      <span className="mt-1 block text-xs font-normal text-slate-500">
        Re-enter your password to confirm {actionLabel}. Tip: turn on 2FA in Security settings for stronger protection.
      </span>
    </label>
  )
}

/** Whether the step-up prompt currently holds a usable confirmation. */
export function stepUpReady(totpEnabled: boolean | null, password: string, code: string): boolean {
  if (totpEnabled === null) return false
  return totpEnabled ? code.length === 6 : password.length > 0
}

// --- Item 8: verified badge criteria page ---

type BadgeCriterion = { key: string; label: string; detail: string; done?: boolean }
type BadgeData = {
  title: string
  about: string
  criteria: BadgeCriterion[]
  progress?: {
    signedIn: boolean; hasBadge: boolean; eligible: boolean
    completed: number; total: number; accountAgeDays: number; nextStep: string
  }
}

export function VerifiedBadgePage({ headingLevel = 1 }: { headingLevel?: 1 | 2 } = {}) {
  const H = headingLevel === 2 ? 'h2' : 'h1'
  const [data, setData] = useState<BadgeData | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    api<BadgeData>('/api/public/verified-badge')
      .then(setData)
      .catch((e: unknown) => setError(e instanceof Error ? e.message : 'Could not load'))
  }, [])
  if (error) return <p role="alert" className={card}>Could not load the verified badge criteria — {error}</p>
  if (!data) return <ViewSkeleton label="Loading verified badge criteria…" />
  const p = data.progress
  return (
    <div className="space-y-4">
      <header>
        <H className="text-2xl font-extrabold text-slate-900 dark:text-white">✓ {data.title}</H>
        <p className="mt-1 text-sm text-slate-500">{data.about}</p>
      </header>
      {p && (
        <section className={card} aria-label="Your progress">
          <h2 className="font-extrabold text-slate-900 dark:text-white">
            {p.hasBadge ? 'You have the verified badge ✓' : `Your progress — ${p.completed}/${p.total}`}
          </h2>
          <div className="mt-3 h-3 overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800" role="progressbar"
            aria-valuenow={p.completed} aria-valuemin={0} aria-valuemax={p.total} aria-label="Criteria completed">
            <div className="h-full rounded-full bg-amber-500 transition-all"
              style={{ width: `${Math.round((p.completed / Math.max(1, p.total)) * 100)}%` }} />
          </div>
          <p className="mt-3 text-sm">{p.nextStep}</p>
        </section>
      )}
      <VerificationCenter />
      <section className={card} aria-label="Criteria">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Criteria</h2>
        <ul className="mt-3 space-y-3">
          {data.criteria.map((c) => (
            <li key={c.key} className="flex items-start gap-2.5 text-sm">
              <span aria-hidden="true" className={c.done ? 'text-green-700' : 'text-slate-500'}>
                {c.done === undefined ? '•' : c.done ? '✓' : '○'}
              </span>
              <span>
                <span className="font-semibold text-slate-900 dark:text-white">{c.label}</span>
                {c.done !== undefined && <span className="sr-only">{c.done ? ' (done)' : ' (not done yet)'}</span>}
                <span className="block text-slate-500">{c.detail}</span>
              </span>
            </li>
          ))}
        </ul>
        {!p && (
          <p className="mt-4 text-sm text-slate-500">
            Sign in to see your own progress toward the badge.
          </p>
        )}
      </section>
    </div>
  )
}


// --- Tiered verification centre (email / phone / NIN / business) ---
// Optional and skippable: never gates basic use. Identity inputs are
// only shown when a provider is configured on the server; until then
// nothing is collected. Raw NIN/phone/CAC values are never stored by
// KudiCircle (hash + last-4 only, see verification.go).

type VerificationTier = {
  tier: number; kind: string; verified: boolean; available: boolean
  providerAvailable?: boolean; documentStatus?: string
  check?: { status: string; last4?: string } | null
}
type VerificationData = {
  tier: number; providerConfigured: boolean; providerMode: string
  tiers: VerificationTier[]
}

export function VerificationCenter() {
  const { lang } = useI18n()
  const ha = lang === 'ha'
  const L = (en: string, h: string) => (ha ? h : en)
  const [data, setData] = useState<VerificationData | null>(null)
  const [signedOut, setSignedOut] = useState(false)
  const [consent, setConsent] = useState(false)
  const [nin, setNin] = useState('')
  const [phone, setPhone] = useState('')
  const [code, setCode] = useState('')
  const [checkId, setCheckId] = useState(0)
  const [bizName, setBizName] = useState('')
  const [regNumber, setRegNumber] = useState('')
  const [busy, setBusy] = useState(false)

  const load = () => {
    api<VerificationData>('/api/me/verification')
      .then(setData)
      .catch(() => setSignedOut(true))
  }
  useEffect(load, [])

  if (signedOut) return null
  if (!data) return <ViewSkeleton label={L('Loading verification…', 'Ana ɗaukar tabbatarwa…')} />

  const tierLabel = (t: VerificationTier) => ({
    email: L('Tier 0 · Email', 'Mataki 0 · Email'),
    phone: L('Tier 1 · Phone', 'Mataki 1 · Waya'),
    nin: L('Tier 2 · NIN identity', 'Mataki 2 · NIN'),
    business: L('Tier 3 · Business (CAC)', 'Mataki 3 · Kasuwanci (CAC)'),
  }[t.kind] ?? t.kind)

  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    try { await fn(); load() } catch (e) {
      toast(e instanceof Error ? e.message : L('Verification failed', 'Tabbatarwa ta gaza'), 'error')
    } finally { setBusy(false) }
  }

  return (
    <section className={card} aria-label={L('Verification', 'Tabbatarwa')}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">
        🪪 {L('Verification tiers', 'Matakan tabbatarwa')}
      </h2>
      <p className="mt-1 text-sm text-slate-500">
        {L('Optional — skip any tier and keep using KudiCircle. Higher tiers build trust for jobs, escrow and cash-out.',
          'Zaɓi ne — tsallake kowane mataki ka ci gaba da amfani da KudiCircle. Matakai masu girma na ƙara amana don jobs, escrow da cash-out.')}
      </p>
      <ul className="mt-3 space-y-2">
        {data.tiers.map((t) => (
          <li key={t.kind} className="flex flex-wrap items-center gap-2 text-sm">
            <span aria-hidden="true">{t.verified ? '✓' : '○'}</span>
            <span className="font-semibold text-slate-900 dark:text-white">{tierLabel(t)}</span>
            <span className="text-slate-500">
              {t.verified
                ? L('Verified', 'An tabbatar')
                : t.check?.status === 'review'
                  ? L('In admin review', 'Admin na dubawa')
                  : t.kind === 'business' && t.documentStatus && t.documentStatus !== 'none'
                    ? `${L('Document', 'Takarda')}: ${t.documentStatus}`
                    : L('Not verified yet', 'Ba a tabbatar ba tukuna')}
              {t.check?.last4 ? ` · ••••${t.check.last4}` : ''}
            </span>
          </li>
        ))}
      </ul>

      {!data.providerConfigured ? (
        <p className="mt-4 rounded-2xl bg-amber-50 p-3 text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-100">
          {L('Phone, NIN and CAC provider checks are not switched on yet, so we are not collecting those details. Business document verification is available in More → Grow. We will announce here when a licensed provider is connected.',
            'Binciken waya, NIN da CAC ta provider bai kunna ba tukuna, don haka ba mu tattara waɗannan bayanai. Tabbatar da takardar kasuwanci na nan a More → Grow. Za mu sanar a nan idan an haɗa provider mai lasisi.')}
        </p>
      ) : (
        <div className="mt-4 space-y-4">
          {data.providerMode === 'sandbox' && (
            <p className="rounded-2xl bg-slate-100 p-3 text-sm dark:bg-slate-800">
              {L('Sandbox test mode — do not enter a real NIN.', 'Yanayin gwaji ne — kada ka shigar da NIN na gaske.')}
            </p>
          )}
          <label className="flex items-start gap-2 text-sm">
            <input type="checkbox" className="mt-1 h-5 w-5" checked={consent}
              onChange={(e) => setConsent(e.target.checked)} />
            <span>{L('I consent to KudiCircle sending these details to its licensed verification provider to confirm my identity/business. KudiCircle stores only the result, a secure hash and the last 4 digits — never the full number.',
              'Na yarda KudiCircle ya aika waɗannan bayanai zuwa provider mai lasisi don tabbatar da ni/kasuwancina. KudiCircle na adana sakamako, hash mai tsaro da lambobi 4 na ƙarshe kawai — ba cikakkiyar lamba ba.')}</span>
          </label>

          <div className="space-y-2">
            <label className="block text-sm font-semibold">{L('Phone number', 'Lambar waya')}
              <input className={`${input} mt-1`} inputMode="tel" autoComplete="tel"
                placeholder="0803 123 4567" value={phone} onChange={(e) => setPhone(e.target.value)} />
            </label>
            {checkId === 0 ? (
              <button type="button" className={btn} disabled={busy || !consent || !phone.trim()}
                onClick={() => void run(async () => {
                  const r = await api<{ checkId: number; devCode?: string }>('/api/me/verification/phone/start', {
                    method: 'POST', body: JSON.stringify({ phone, consent }),
                  })
                  setCheckId(r.checkId)
                  toast(r.devCode ? `${L('Sandbox code', 'Lambar gwaji')}: ${r.devCode}`
                    : L('Code sent', 'An aika lamba'), 'success')
                })}>
                {L('Send code', 'Aika lamba')}
              </button>
            ) : (
              <div className="flex flex-wrap gap-2">
                <input aria-label={L('Verification code', 'Lambar tabbatarwa')} className={`${input} w-40`}
                  inputMode="numeric" autoComplete="one-time-code" maxLength={6}
                  value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))} />
                <button type="button" className={btn} disabled={busy || code.length < 4}
                  onClick={() => void run(async () => {
                    await api('/api/me/verification/phone/confirm', {
                      method: 'POST', body: JSON.stringify({ checkId, code }),
                    })
                    setCheckId(0); setCode(''); setPhone('')
                    toast(L('Phone verified ✓', 'An tabbatar da waya ✓'), 'success')
                  })}>
                  {L('Confirm code', 'Tabbatar da lamba')}
                </button>
              </div>
            )}
          </div>

          <div className="space-y-2">
            <label className="block text-sm font-semibold">NIN
              <input className={`${input} mt-1`} inputMode="numeric" autoComplete="off"
                maxLength={11} placeholder="11 digits" value={nin}
                onChange={(e) => setNin(e.target.value.replace(/\D/g, ''))} />
            </label>
            <button type="button" className={btn} disabled={busy || !consent || nin.length !== 11}
              onClick={() => void run(async () => {
                await api('/api/me/verification/nin', {
                  method: 'POST', body: JSON.stringify({ nin, consent }),
                })
                setNin('')
                toast(L('NIN check submitted', 'An aika binciken NIN'), 'success')
              })}>
              {L('Verify NIN', 'Tabbatar da NIN')}
            </button>
          </div>

          <div className="space-y-2">
            <label className="block text-sm font-semibold">{L('Registered business name', 'Sunan kasuwanci da aka yi rajista')}
              <input className={`${input} mt-1`} maxLength={120} value={bizName}
                onChange={(e) => setBizName(e.target.value)} />
            </label>
            <label className="block text-sm font-semibold">{L('CAC registration number', 'Lambar rajistar CAC')}
              <input className={`${input} mt-1`} autoComplete="off" maxLength={32}
                value={regNumber} onChange={(e) => setRegNumber(e.target.value)} />
            </label>
            <button type="button" className={btn}
              disabled={busy || !consent || !bizName.trim() || regNumber.trim().length < 5}
              onClick={() => void run(async () => {
                await api('/api/me/verification/business', {
                  method: 'POST',
                  body: JSON.stringify({ businessName: bizName, regNumber, consent }),
                })
                setRegNumber('')
                toast(L('Business check submitted', 'An aika binciken kasuwanci'), 'success')
              })}>
              {L('Verify business', 'Tabbatar da kasuwanci')}
            </button>
            <p className="text-xs text-slate-500">
              {L('Or submit business documents for admin review in More → Grow.',
                'Ko aika takardun kasuwanci don admin ya duba a More → Grow.')}
            </p>
          </div>
        </div>
      )}
    </section>
  )
}

type AdminVerificationRow = {
  id: number; kind: string; status: string; last4?: string; reason?: string
  username?: string; displayName?: string; createdAt: string
}

/** Admin review queue: flag-only approve/reject of the check itself. */
export function AdminVerificationQueue() {
  const { lang } = useI18n()
  const ha = lang === 'ha'
  const L = (en: string, h: string) => (ha ? h : en)
  const [rows, setRows] = useState<AdminVerificationRow[] | null>(null)
  const [busy, setBusy] = useState(0)
  const load = () => {
    api<{ verifications: AdminVerificationRow[] }>('/api/admin/verifications?status=review')
      .then((d) => setRows(d.verifications))
      .catch(() => setRows([]))
  }
  useEffect(load, [])
  if (!rows || rows.length === 0) return null
  const review = async (id: number, decision: 'approve' | 'reject') => {
    setBusy(id)
    try {
      await api(`/api/admin/verifications/${id}/review`, {
        method: 'POST', body: JSON.stringify({ decision }),
      })
      toast(L('Verification reviewed', 'An duba tabbatarwa'), 'success')
      load()
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Failed', 'error')
    } finally { setBusy(0) }
  }
  return (
    <section className={card} aria-label={L('Verification review queue', 'Jerin duba tabbatarwa')}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">
        🪪 {L('Verification review queue', 'Jerin duba tabbatarwa')} ({rows.length})
      </h2>
      <p className="mt-1 text-sm text-slate-500">
        {L('Flag-only: approving/rejecting changes the badge only — never bans, freezes or moves money.',
          'Alama kawai: amincewa/ƙi na canza badge kawai — ba ya hana asusu, daskarewa ko motsa kuɗi.')}
      </p>
      <ul className="mt-3 space-y-3">
        {rows.map((r) => (
          <li key={r.id} className="flex flex-wrap items-center gap-2 text-sm">
            <span className="font-semibold">{r.displayName || r.username}</span>
            <span className="text-slate-500">
              {r.kind} · ••••{r.last4} · {r.reason || r.status} · {r.createdAt}
            </span>
            <button type="button" className={btn} disabled={busy === r.id}
              onClick={() => void review(r.id, 'approve')}>
              {L('Approve', 'Amince')}
            </button>
            <button type="button" className={btnGhost} disabled={busy === r.id}
              onClick={() => void review(r.id, 'reject')}>
              {L('Reject', 'Ƙi')}
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}
