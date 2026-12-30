import { useCallback, useEffect, useState } from 'react'
import { PasswordField, api, btn, btnGhost, card, chip, input, toast } from './ui'
import { useI18n, type I18nKey } from './i18n'
import { track } from './analytics'

// Onboarding checklist + guided empty states (growth).
// Checklist state comes from GET /api/me/onboarding, which derives every
// step from real rows (email verified, freelancer profile, active service,
// non-withdrawn proposal) — nothing here is client-side guesswork.

export type OnboardingTarget = 'verify' | 'freelance:mine' | 'freelance:jobs' | 'set_password' | 'telegram_channel' | 'security' | 'escrow_game'

/** Where a checklist step / shared link should land inside Freelance. */
export type FreelanceTarget = { tab: 'jobs' | 'services' | 'mine'; jobId?: number; serviceId?: number }

type Step = { key: string; label: string; hint: string; target: OnboardingTarget; done: boolean }
type ProfileStep = { key: string; target: string; done: boolean; skipped: boolean }
type OnboardingState = {
  steps: Step[]; completed: number; total: number; percent: number
  allDone: boolean; dismissed: boolean
  profileChecklist?: { steps: ProfileStep[]; dismissed: boolean }
  escrowGame?: { completed: boolean; skipped: boolean; score: number; completedAt: string }
}

const STEP_ICON: Record<string, string> = {
  verify_email: '✉️',
  freelancer_profile: '🧑🏾‍💻',
  list_service: '🛠️',
  apply_job: '💼',
  set_password: '🔑',
  follow_channel: '📣',
  escrow_game: '🎮',
  profile_photo: '📷', profile_bio: '✍️', profile_headline: '🏷️',
  profile_skills: '🧰', profile_location: '📍', post_first_job: '📝',
}

export function OnboardingChecklist({ onNavigate }: {
  /** Called for steps that navigate; 'verify' is handled inline (resend). */
  onNavigate: (target: OnboardingTarget) => void
}) {
  const { t, lang } = useI18n()
  const [state, setState] = useState<OnboardingState | null>(null)
  const [busy, setBusy] = useState('')
  // Step 5 (social sign-ups): inline set-password form.
  const [pwOpen, setPwOpen] = useState(false)
  const [pw, setPw] = useState('')
  const [pwConfirm, setPwConfirm] = useState('')
  const [pwCode, setPwCode] = useState('')
  const [totpEnabled, setTotpEnabled] = useState(false)
  const load = useCallback(async () => {
    try { setState(await api<OnboardingState>('/api/me/onboarding')) }
    catch { setState(null) } // never block the feed on the checklist
  }, [])
  useEffect(() => { load() }, [load])
  const [channelUrl, setChannelUrl] = useState('https://t.me/KudiCircleJobs')
  useEffect(() => {
    api<{ channel?: { channelUrl?: string } }>('/api/telegram/status')
      .then((st) => { if (st.channel?.channelUrl) setChannelUrl(st.channel.channelUrl) })
      .catch(() => {})
  }, [])

  if (!state) return null
  const profileSteps = (state.profileChecklist?.steps ?? []).filter((st) => !st.done && !st.skipped)
  const showProfile = !state.profileChecklist?.dismissed && profileSteps.length > 0
  if (state.dismissed && !showProfile) return null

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

  async function openPasswordForm() {
    setPwOpen(true)
    try {
      const s = await api<{ totpEnabled: boolean }>('/api/security/status')
      setTotpEnabled(!!s.totpEnabled)
    } catch { setTotpEnabled(false) }
  }

  async function submitPassword() {
    setBusy('set_password')
    try {
      const r = await api<{ message: string }>('/api/auth/set-password', {
        method: 'POST',
        body: JSON.stringify({
          password: pw, confirmPassword: pwConfirm,
          twoFactorCode: totpEnabled ? pwCode : undefined,
        }),
      })
      setPw(''); setPwConfirm(''); setPwCode(''); setPwOpen(false)
      toast(r.message, 'success')
      await load() // step 5 disappears once the password is set
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not set password', 'error')
    } finally { setBusy('') }
  }

  async function skipPassword() {
    setBusy('skip_password')
    try {
      setState(await api<OnboardingState>('/api/me/onboarding/skip-password', { method: 'POST' }))
      setPwOpen(false)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not skip', 'error')
    } finally { setBusy('') }
  }

  async function claimChannel() {
    setBusy('follow_channel')
    try {
      const r = await api<{ message: string; awarded?: boolean; reason?: string }>('/api/telegram/channel/claim', { method: 'POST', body: '{}' })
      toast(r.message, r.awarded ? 'success' : 'info')
      if (r.reason === 'not_linked') onNavigate('security')
      await load()
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not verify channel follow', 'error')
    } finally { setBusy('') }
  }
  async function skipChannel() {
    setBusy('skip_channel')
    try {
      setState(await api<OnboardingState>('/api/me/onboarding/skip-channel', { method: 'POST' }))
      toast('Skipped — no wahala, the offer stays in Security → Telegram')
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not skip', 'error')
    } finally { setBusy('') }
  }

  async function skipGame() {
    setBusy('skip_game')
    try {
      track('escrow_game_skip', { lang, surface: 'checklist' })
      setState(await api<OnboardingState>('/api/me/onboarding/escrow-game/skip-game', { method: 'POST' }))
      toast(lang === 'ha' ? 'An tsallake — za ka iya sake wasa daga More → Escrow game' : 'Skipped — replay anytime from More → Escrow game')
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not skip', 'error')
    } finally { setBusy('') }
  }

  async function skipProfileStep(key: string) {
    setBusy(`profile:${key}`)
    try {
      setState(await api<OnboardingState>('/api/me/onboarding/profile/skip-step', {
        method: 'POST', body: JSON.stringify({ step: key }),
      }))
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not skip', 'error')
    } finally { setBusy('') }
  }

  async function dismissProfile() {
    setBusy('profile:dismiss')
    try {
      setState(await api<OnboardingState>('/api/me/onboarding/profile/dismiss', {
        method: 'POST', body: JSON.stringify({ dismissed: true }),
      }))
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not dismiss', 'error')
    } finally { setBusy('') }
  }

  async function actProfile(step: ProfileStep) {
    track('profile_checklist_step', { step: step.key, lang })
    if (step.target === 'profile_settings') { window.location.assign('/settings/profile'); return }
    if (step.target === 'verify') {
      setBusy(`profile:${step.key}`)
      try {
        const r = await api<{ message: string }>('/api/auth/resend-verification', { method: 'POST' })
        toast(r.message, 'success')
      } catch (e) {
        toast(e instanceof Error ? e.message : 'Could not resend the verification email', 'error')
      } finally { setBusy('') }
      return
    }
    onNavigate('freelance:jobs')
  }

  async function act(step: Step) {
    if (step.target === 'set_password') { void openPasswordForm(); return }
    track('checklist_step', { step: step.key, lang })
    if (step.key === 'freelancer_profile') { window.location.assign('/settings/profile'); return }
    if (step.target === 'verify') {
      track('verify_resend_click', { lang, surface: 'checklist' })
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
    <>
    {!state.dismissed && (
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
                {step.key in STEP_ICON ? t(`onb.step.${step.key}` as I18nKey) : step.label}
              </span>
              {!step.done && <span className="block text-xs text-slate-500">{step.hint}</span>}
            </span>
            {!step.done && step.key === 'set_password' && !pwOpen && (
              <span className="flex w-full gap-2 sm:w-auto">
                <button type="button" className={`${btn} min-h-11 flex-1 sm:flex-none`} onClick={() => act(step)}>
                  {t('onb.setPassword')}
                </button>
                <button type="button" className={`${btnGhost} min-h-11 flex-1 sm:flex-none`} disabled={busy === 'skip_password'} onClick={skipPassword}>
                  {t('onb.skip')}
                </button>
              </span>
            )}
            {!step.done && step.key === 'follow_channel' && (
              <span className="flex w-full flex-wrap gap-2 sm:w-auto">
                <a href={channelUrl} target="_blank" rel="noreferrer" className={`${btn} min-h-11 flex-1 text-center sm:flex-none`}>📣 Follow channel</a>
                <button type="button" className={`${btnGhost} min-h-11 flex-1 sm:flex-none`} disabled={busy === 'follow_channel'} onClick={claimChannel}>
                  {busy === 'follow_channel' ? 'Checking…' : "I've followed · +25 pts"}
                </button>
                <button type="button" className={`${btnGhost} min-h-11 flex-1 sm:flex-none`} disabled={busy === 'skip_channel'} onClick={skipChannel}>{t('onb.skip')}</button>
              </span>
            )}
            {!step.done && step.key === 'escrow_game' && (
              <span className="flex w-full gap-2 sm:w-auto">
                <button type="button" className={`${btn} min-h-11 flex-1 sm:flex-none`} onClick={() => act(step)}>
                  {t('onb.playGame')}
                </button>
                <button type="button" className={`${btnGhost} min-h-11 flex-1 sm:flex-none`} disabled={busy === 'skip_game'} onClick={skipGame}>
                  {t('onb.skip')}
                </button>
              </span>
            )}
            {!step.done && step.key !== 'set_password' && step.key !== 'follow_channel' && step.key !== 'escrow_game' && (
              <button type="button" className={btn} disabled={busy === step.key} onClick={() => act(step)}>
                {step.target === 'verify'
                  ? (busy === step.key ? t('onb.sending') : t('onb.resendEmail'))
                  : step.key === 'apply_job' ? t('onb.browseJobs') : t('onb.start')}
              </button>
            )}
            {!step.done && step.key === 'set_password' && pwOpen && (
              <div className="w-full space-y-4 rounded-2xl border border-slate-200 bg-white p-4 dark:border-slate-700 dark:bg-slate-900">
                <PasswordField
                  label={t('onb.newPassword')}
                  value={pw}
                  onChange={setPw}
                  autoComplete="new-password"
                  placeholder="Choose a password"
                  hint={t('auth.passwordHint')}
                  showStrength
                />
                <PasswordField
                  label={t('onb.confirmPassword')}
                  value={pwConfirm}
                  onChange={setPwConfirm}
                  autoComplete="new-password"
                  placeholder="Type it again"
                  onEnter={() => {
                    if (busy !== 'set_password' && pw.length >= 8 && pw === pwConfirm && (!totpEnabled || pwCode.length === 6)) void submitPassword()
                  }}
                />
                {pwConfirm && pwConfirm !== pw && (
                  <p role="alert" className="text-sm font-semibold text-red-600 dark:text-red-400">Passwords do not match</p>
                )}
                {pwConfirm && pwConfirm === pw && pw.length >= 8 && (
                  <p role="status" className="text-sm font-semibold text-green-700 dark:text-green-400">✓ Passwords match</p>
                )}
                {totpEnabled && (
                  <label className="block w-full space-y-1.5">
                    <span className="block text-sm font-bold text-slate-700 dark:text-slate-200">Authenticator code (2FA is on)</span>
                    <input className={`${input} min-h-12 text-base`} inputMode="numeric" autoComplete="one-time-code" maxLength={6}
                      placeholder="Fresh 6-digit code" value={pwCode}
                      onChange={(e) => setPwCode(e.target.value.replace(/\D/g, ''))} />
                  </label>
                )}
                <div className="flex flex-col gap-2 sm:flex-row">
                  <button type="button" className={`${btn} min-h-11 w-full sm:w-auto sm:flex-1`}
                    disabled={busy === 'set_password' || pw.length < 8 || pw !== pwConfirm || (totpEnabled && pwCode.length !== 6)}
                    onClick={submitPassword}>
                    {busy === 'set_password' ? t('onb.saving') : t('onb.setPassword')}
                  </button>
                  <button type="button" className={`${btnGhost} min-h-11 w-full sm:w-auto`} disabled={busy === 'skip_password'} onClick={skipPassword}>
                    {t('onb.skipForNow')}
                  </button>
                </div>
              </div>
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
    )}
    {showProfile && (
      <section className={`${card} mb-6`} aria-label={t('onb.profile.title')}>
        <div className="flex flex-wrap items-start gap-3">
          <div className="min-w-0 flex-1">
            <h2 className="font-extrabold text-slate-900 dark:text-white">{t('onb.profile.title')}</h2>
            <p className="mt-0.5 text-sm text-slate-500">{t('onb.profile.hint')}</p>
          </div>
          <button type="button" aria-label={t('onb.hideChecklist')} disabled={busy === 'profile:dismiss'}
            onClick={dismissProfile}
            className="touch-target rounded-full px-2 text-slate-500 hover:text-slate-600 dark:hover:text-slate-200">✕</button>
        </div>
        <ol className="mt-3 space-y-2">
          {profileSteps.map((step) => (
            <li key={step.key} className="flex flex-wrap items-center gap-3 rounded-2xl bg-slate-50 px-3.5 py-3 dark:bg-slate-800/60">
              <span aria-hidden="true" className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-white text-base dark:bg-slate-900">
                {STEP_ICON[step.key] ?? '•'}
              </span>
              <span className="min-w-0 flex-1 font-bold text-slate-900 dark:text-white">
                {step.key === 'verify_email'
                  ? t('onb.step.verify_email')
                  : t(`onb.profile.step.${step.key}` as I18nKey)}
              </span>
              <span className="flex w-full gap-2 sm:w-auto">
                <button type="button" className={`${btn} min-h-11 flex-1 sm:flex-none`}
                  disabled={busy === `profile:${step.key}`} onClick={() => actProfile(step)}>
                  {step.key === 'post_first_job' ? t('onb.profile.postJob')
                    : step.key === 'verify_email' ? t('onb.resendEmail') : t('onb.start')}
                </button>
                <button type="button" className={`${btnGhost} min-h-11 flex-1 sm:flex-none`}
                  disabled={busy === `profile:${step.key}`} onClick={() => skipProfileStep(step.key)}>
                  {t('onb.skip')}
                </button>
              </span>
            </li>
          ))}
        </ol>
      </section>
    )}
    </>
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

