import { useCallback, useEffect, useState } from 'react'
import { api, btn, card, chip, toast } from './ui'
import { useI18n, type I18nKey } from './i18n'

// Onboarding checklist + guided empty states (growth).
// Checklist state comes from GET /api/me/onboarding, which derives every
// step from real rows (email verified, freelancer profile, active service,
// non-withdrawn proposal) — nothing here is client-side guesswork.

export type OnboardingTarget = 'verify' | 'freelance:mine' | 'freelance:jobs'

/** Where a checklist step / shared link should land inside Freelance. */
export type FreelanceTarget = { tab: 'jobs' | 'services' | 'mine'; jobId?: number; serviceId?: number }

type Step = { key: string; label: string; hint: string; target: OnboardingTarget; done: boolean }
type OnboardingState = {
  steps: Step[]; completed: number; total: number; percent: number
  allDone: boolean; dismissed: boolean
}

const STEP_ICON: Record<string, string> = {
  verify_email: '✉️',
  freelancer_profile: '🧑🏾‍💻',
  list_service: '🛠️',
  apply_job: '💼',
}

export function OnboardingChecklist({ onNavigate }: {
  /** Called for steps that navigate; 'verify' is handled inline (resend). */
  onNavigate: (target: OnboardingTarget) => void
}) {
  const { t, lang } = useI18n()
  const [state, setState] = useState<OnboardingState | null>(null)
  const [busy, setBusy] = useState('')
  const load = useCallback(async () => {
    try { setState(await api<OnboardingState>('/api/me/onboarding')) }
    catch { setState(null) } // never block the feed on the checklist
  }, [])
  useEffect(() => { load() }, [load])

  if (!state || state.dismissed) return null

  async function dismiss() {
    setBusy('dismiss')
    try {
      setState(await api<OnboardingState>('/api/me/onboarding/dismiss', {
        method: 'POST', body: JSON.stringify({ dismissed: true }),
      }))
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not dismiss', 'error')
    } finally { setBusy('') }
  }

  async function act(step: Step) {
    if (step.target === 'verify') {
      setBusy(step.key)
      try {
        const r = await api<{ message: string }>('/api/auth/resend-verification', { method: 'POST' })
        toast(r.message, 'success')
      } catch (e) {
        toast(e instanceof Error ? e.message : 'Could not resend the verification email', 'error')
      } finally { setBusy('') }
      return
    }
    onNavigate(step.target)
  }

  return (
    <section className={`${card} mb-6`} aria-label="Getting started checklist">
      <div className="flex flex-wrap items-start gap-3">
        <div className="min-w-0 flex-1">
          <h2 className="font-extrabold text-slate-900 dark:text-white">
            {state.allDone ? t('onb.allSet') : t('onb.gettingStarted')}
          </h2>
          <p className="mt-0.5 text-sm text-slate-500">
            {state.allDone
              ? t('onb.allSetHint')
              : `${state.completed} ${t('onb.of')} ${state.total} ${t('onb.doneOf')}`}
          </p>
        </div>
        <button
          type="button"
          aria-label="Refresh checklist progress"
          onClick={load}
          className="touch-target rounded-full px-2 text-slate-500 hover:text-slate-600 dark:hover:text-slate-200"
        >
          ↻
        </button>
        <button
          type="button"
          aria-label="Dismiss getting started checklist"
          disabled={busy === 'dismiss'}
          onClick={dismiss}
          className="touch-target rounded-full px-2 text-slate-500 hover:text-slate-600 dark:hover:text-slate-200"
        >
          ✕
        </button>
      </div>

      <div
        className="mt-3 h-2.5 overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800"
        role="progressbar"
        aria-valuenow={state.percent}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-label={`Onboarding ${state.percent}% complete`}
      >
        <div
          className="h-full rounded-full bg-gradient-to-r from-amber-400 to-orange-600 transition-[width] duration-500"
          style={{ width: `${state.percent}%` }}
        />
      </div>
      <p className="mt-1 text-right text-xs font-bold text-amber-700 dark:text-amber-400">{state.percent}%</p>

      <ol className="mt-2 space-y-2">
        {state.steps.map((step) => (
          <li
            key={step.key}
            className={`flex flex-wrap items-center gap-3 rounded-2xl px-3.5 py-3 ${
              step.done ? 'bg-green-50 dark:bg-green-950/40' : 'bg-slate-50 dark:bg-slate-800/60'}`}
          >
            <span
              aria-hidden="true"
              className={`grid h-9 w-9 shrink-0 place-items-center rounded-full text-base ${
                step.done ? 'bg-green-500 text-white' : 'bg-white dark:bg-slate-900'}`}
            >
              {step.done ? '✓' : STEP_ICON[step.key] ?? '•'}
            </span>
            <span className="min-w-0 flex-1">
              <span className={`block font-bold ${step.done
                ? 'text-green-700 line-through decoration-green-400 dark:text-green-300'
                : 'text-slate-900 dark:text-white'}`}>
                {lang === 'ha' && step.key in STEP_ICON ? t(`onb.step.${step.key}` as I18nKey) : step.label}
              </span>
              {!step.done && <span className="block text-xs text-slate-500">{step.hint}</span>}
            </span>
            {!step.done && (
              <button type="button" className={btn} disabled={busy === step.key} onClick={() => act(step)}>
                {step.target === 'verify'
                  ? (busy === step.key ? t('onb.sending') : t('onb.resendEmail'))
                  : step.key === 'apply_job' ? t('onb.browseJobs') : t('onb.start')}
              </button>
            )}
          </li>
        ))}
      </ol>

      {state.allDone && (
        <button type="button" className={`${chip} mt-3`} disabled={busy === 'dismiss'} onClick={dismiss}>
          {t('onb.hideChecklist')}
        </button>
      )}
    </section>
  )
}

/** Re-show a dismissed checklist (own-profile action). */
export async function undismissOnboarding(): Promise<void> {
  await api('/api/me/onboarding/dismiss', {
    method: 'POST', body: JSON.stringify({ dismissed: false }),
  })
}

// --- Guided empty states ---

export type EmptyAction = { label: string; onClick: () => void; primary?: boolean }

/**
 * Empty state that tells a new user what to do first, with the action
 * right there — used for feed/jobs/services/messages/notifications.
 */
export function GuidedEmptyState({ icon, title, hint, actions }: {
  icon: string
  title: string
  hint: string
  actions: EmptyAction[]
}) {
  return (
    <div className="rounded-3xl border border-dashed border-slate-300 p-8 text-center dark:border-slate-700">
      <p aria-hidden="true" className="text-4xl">{icon}</p>
      <p className="mt-3 font-extrabold text-slate-900 dark:text-white">{title}</p>
      <p className="mx-auto mt-1 max-w-md text-sm text-slate-500">{hint}</p>
      {actions.length > 0 && (
        <div className="mt-4 flex flex-wrap justify-center gap-2">
          {actions.map((a) => (
            <button key={a.label} type="button" onClick={a.onClick} className={a.primary ? btn : chip}>
              {a.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

