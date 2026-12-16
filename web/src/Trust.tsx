import { useEffect, useState } from 'react'
import { ActionSheet, ViewSkeleton, api, btn, btnDanger, btnGhost, card, input, toast } from './ui'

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

