import { useCallback, useEffect, useState } from 'react'
import { api, btn, card, chip, input, toast } from './ui'
import { LanguageToggle, useI18n } from './i18n'

// Items 9–12 UI that did not exist yet:
//  - EngageSettingsCard: email-digest opt-in (10), login-alert
//    toggles (9, also in Security), language toggle (11). Rendered
//    under Settings → Notifications (Platform.tsx), next to the
//    existing per-category push prefs + quiet hours.
//  - SavedSearchesPanel: save-from-jobs-page form is in Freelance
//    JobsTab; this panel lists/manages alerts with pause/resume,
//    delete, match counts and a live match preview (12).

const errText = (e: unknown) => (e instanceof Error ? e.message : 'Something went wrong')
const heading = 'text-lg font-extrabold text-slate-900 dark:text-white'

type DigestState = {
  frequency: 'off' | 'daily' | 'weekly'
  lastSentAt: string
  smtpConfigured: boolean
  emailVerified: boolean
}

export function EngageSettingsCard() {
  const { t } = useI18n()
  const [digest, setDigest] = useState<DigestState | null>(null)
  const [alerts, setAlerts] = useState({ enabled: true, newDeviceOnly: false })
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api<DigestState>('/api/me/email-digest').then(setDigest).catch(() => {})
    api<{ enabled: boolean; newDeviceOnly: boolean }>('/api/security/login-alerts')
      .then(setAlerts).catch(() => {})
  }, [])

  const setFrequency = async (frequency: DigestState['frequency']) => {
    setBusy(true)
    try {
      setDigest(await api<DigestState>('/api/me/email-digest', {
        method: 'PUT', body: JSON.stringify({ frequency }),
      }))
      toast(t('set.saved'), 'success')
    } catch (e) { toast(errText(e), 'error') } finally { setBusy(false) }
  }

  const sendNow = async () => {
    setBusy(true)
    try {
      const r = await api<{ message: string }>('/api/me/email-digest/send-now', { method: 'POST' })
      toast(r.message, 'info')
    } catch (e) { toast(errText(e), 'error') } finally { setBusy(false) }
  }

  const saveAlerts = async (next: { enabled: boolean; newDeviceOnly: boolean }) => {
    setAlerts(next)
    try {
      await api('/api/security/login-alerts', { method: 'PUT', body: JSON.stringify(next) })
      toast(t('set.saved'), 'success')
    } catch (e) { toast(errText(e), 'error') }
  }

  const seg = (active: boolean) =>
    `min-h-11 flex-1 rounded-full px-4 py-1.5 text-sm font-semibold ${
      active ? 'bg-amber-500 text-white' : 'bg-slate-100 dark:bg-slate-800'}`

  return (
    <div className="space-y-6">
      <section className={card} aria-labelledby="kc-language">
        <h2 id="kc-language" className={heading}>{t('lang.language')} / Language</h2>
        <p className="mt-1 text-sm text-slate-500">{t('lang.choose')} — English / Hausa.</p>
        <div className="mt-3"><LanguageToggle /></div>
      </section>

      <section className={card} aria-labelledby="kc-login-alerts">
        <h2 id="kc-login-alerts" className={heading}>{t('set.loginAlerts')}</h2>
        <p className="mt-1 text-sm text-slate-500">{t('set.loginAlertsHint')}</p>
        <label className="mt-3 flex items-center gap-3 text-sm font-semibold">
          <input type="checkbox" className="h-5 w-5 accent-amber-500" checked={alerts.enabled}
            onChange={(e) => void saveAlerts({ ...alerts, enabled: e.target.checked })} />
          {t('set.loginAlertsOn')}
        </label>
        <label className="mt-2 flex items-center gap-3 text-sm font-semibold">
          <input type="checkbox" className="h-5 w-5 accent-amber-500"
            checked={alerts.newDeviceOnly} disabled={!alerts.enabled}
            onChange={(e) => void saveAlerts({ ...alerts, newDeviceOnly: e.target.checked })} />
          {t('set.loginAlertsNewOnly')}
        </label>
      </section>

      <section className={card} aria-labelledby="kc-email-digest">
        <h2 id="kc-email-digest" className={heading}>{t('set.emailDigest')}</h2>
        <p className="mt-1 text-sm text-slate-500">{t('set.digestHint')}</p>
        {digest && !digest.smtpConfigured && (
          <p className="mt-2 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
            {t('set.digestNoSmtp')}
          </p>
        )}
        {digest && !digest.emailVerified && (
          <p className="mt-2 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
            {t('set.digestVerifyFirst')}
          </p>
        )}
        <div className="mt-3 flex gap-2" role="group" aria-label={t('set.emailDigest')}>
          {([['off', t('set.digestOff')], ['daily', t('set.digestDaily')], ['weekly', t('set.digestWeekly')]] as const)
            .map(([freq, label]) => (
              <button key={freq} type="button" disabled={busy || !digest}
                aria-pressed={digest?.frequency === freq}
                onClick={() => void setFrequency(freq)} className={seg(digest?.frequency === freq)}>
                {label}
              </button>
            ))}
        </div>
        {digest && digest.frequency !== 'off' && (
          <button type="button" disabled={busy} onClick={() => void sendNow()} className={`${btn} mt-3`}>
            {t('set.digestSendNow')}
          </button>
        )}
        {digest?.lastSentAt && (
          <p className="mt-2 text-xs text-slate-500">Last sent {digest.lastSentAt} UTC</p>
        )}
      </section>
    </div>
  )
}

// --- 12: saved searches / job alerts management ---

export type SavedSearch = {
  id: number; keyword: string; skills: string[]
  minBudgetKobo: number; maxBudgetKobo: number
  alerts: boolean; createdAt: string
  lastMatchedAt: string; matchCount: number
}

type JobMatch = { id: number; title: string; budgetKobo: number; skills: string[]; createdAt: string }

const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })

export function SavedSearchesPanel({ reloadKey = 0 }: { reloadKey?: number }) {
  const { t } = useI18n()
  const [searches, setSearches] = useState<SavedSearch[]>([])
  const [previewFor, setPreviewFor] = useState<number | null>(null)
  const [matches, setMatches] = useState<JobMatch[]>([])
  const [busyId, setBusyId] = useState<number | null>(null)

  const load = useCallback(async () => {
    setSearches(await api<SavedSearch[]>('/api/saved-searches'))
  }, [])
  useEffect(() => { load().catch(() => {}) }, [load, reloadKey])

  const patch = async (id: number, body: Record<string, unknown>) => {
    setBusyId(id)
    try {
      await api(`/api/saved-searches/${id}`, { method: 'PATCH', body: JSON.stringify(body) })
      await load()
    } catch (e) { toast(errText(e), 'error') } finally { setBusyId(null) }
  }

  const remove = async (id: number) => {
    setBusyId(id)
    try {
      await api(`/api/saved-searches/${id}`, { method: 'DELETE' })
      if (previewFor === id) setPreviewFor(null)
      await load()
    } catch (e) { toast(errText(e), 'error') } finally { setBusyId(null) }
  }

  const preview = async (id: number) => {
    if (previewFor === id) { setPreviewFor(null); return }
    try {
      const d = await api<{ matches: JobMatch[] }>(`/api/saved-searches/${id}/matches`)
      setMatches(d.matches)
      setPreviewFor(id)
    } catch (e) { toast(errText(e), 'error') }
  }

  return (
    <section className={`${card} mb-5`} aria-labelledby="kc-saved-searches">
      <h2 id="kc-saved-searches" className={heading}>🔔 {t('jobs.savedSearches')}</h2>
      <p className="mt-1 text-sm text-slate-500">{t('jobs.savedSearchHint')}</p>
      {searches.length === 0
        ? <p className="mt-3 text-sm text-slate-500">{t('jobs.noSavedSearches')}</p>
        : (
          <ul className="mt-3 space-y-3">
            {searches.map((s) => (
              <li key={s.id} className="rounded-2xl bg-slate-50 p-3 dark:bg-slate-800/60">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="min-w-0 flex-1">
                    <span className="block font-semibold text-slate-900 dark:text-white">
                      {s.keyword || t('jobs.anyKeyword')} · {s.skills.join(', ') || t('jobs.anySkill')}
                      {(s.minBudgetKobo > 0 || s.maxBudgetKobo > 0) && (
                        <span className="text-slate-500">
                          {' '}· {s.minBudgetKobo > 0 ? naira(s.minBudgetKobo) : '₦0'}
                          {s.maxBudgetKobo > 0 ? `–${naira(s.maxBudgetKobo)}` : '+'}
                        </span>
                      )}
                    </span>
                    <span className="block text-xs text-slate-500">
                      {s.alerts ? `🟢 ${t('jobs.alertsOn')}` : `⏸️ ${t('jobs.alertsPaused')}`}
                      {s.matchCount > 0 && ` · ${s.matchCount} ${t('jobs.matchesSoFar')}`}
                      {s.lastMatchedAt && ` · ${t('jobs.lastMatch')} ${s.lastMatchedAt} UTC`}
                    </span>
                  </span>
                  <button type="button" className={chip} disabled={busyId === s.id}
                    onClick={() => void preview(s.id)}>
                    {previewFor === s.id ? t('jobs.hideMatches') : t('jobs.previewMatches')}
                  </button>
                  <button type="button" className={chip} disabled={busyId === s.id}
                    onClick={() => void patch(s.id, { alerts: !s.alerts })}>
                    {s.alerts ? t('jobs.pause') : t('jobs.resume')}
                  </button>
                  <button type="button" className={chip} disabled={busyId === s.id}
                    onClick={() => void remove(s.id)}>
                    {t('jobs.delete')}
                  </button>
                </div>
                {previewFor === s.id && (
                  matches.length === 0
                    ? <p className="mt-2 text-sm text-slate-500">{t('jobs.noMatches')}</p>
                    : (
                      <ul className="mt-2 space-y-1 text-sm">
                        {matches.map((m) => (
                          <li key={m.id} className="flex flex-wrap gap-2">
                            <b className="text-slate-900 dark:text-white">{m.title}</b>
                            <span>{naira(m.budgetKobo)}</span>
                            <span className="text-slate-500">{m.skills.join(', ')}</span>
                          </li>
                        ))}
                      </ul>
                    )
                )}
              </li>
            ))}
          </ul>
        )}
    </section>
  )
}

/** Save-current-search form for the jobs page (keyword comes from the
 *  jobs search box; skills/budget are optional refinements). */
export function SaveSearchForm({ keyword, onSaved }: {
  keyword: string
  onSaved: () => void
}) {
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const [skills, setSkills] = useState('')
  const [minBudget, setMinBudget] = useState('')
  const [maxBudget, setMaxBudget] = useState('')
  const [busy, setBusy] = useState(false)

  const save = async () => {
    setBusy(true)
    try {
      await api('/api/saved-searches', {
        method: 'POST',
        body: JSON.stringify({
          keyword: keyword.trim(),
          skills: skills.split(',').map((s) => s.trim()).filter(Boolean),
          minBudgetKobo: Math.round((parseFloat(minBudget) || 0) * 100),
          maxBudgetKobo: Math.round((parseFloat(maxBudget) || 0) * 100),
          alerts: true,
        }),
      })
      toast(t('jobs.searchSaved'), 'success')
      setOpen(false)
      onSaved()
    } catch (e) { toast(errText(e), 'error') } finally { setBusy(false) }
  }

  if (!open) {
    return (
      <button type="button" className={`${chip} mb-4`} onClick={() => setOpen(true)}>
        {t('jobs.saveSearch')}{keyword.trim() ? `: “${keyword.trim()}”` : ''}
      </button>
    )
  }
  return (
    <div className="mb-4 rounded-3xl border border-amber-200 bg-amber-50 p-4 dark:border-amber-900 dark:bg-amber-950/40">
      <p className="font-bold text-slate-900 dark:text-white">
        {t('jobs.saveSearch')}{keyword.trim() ? `: “${keyword.trim()}”` : ''}
      </p>
      <div className="mt-3 grid gap-2 sm:grid-cols-3">
        <input aria-label={t('jobs.skills')} value={skills} onChange={(e) => setSkills(e.target.value)}
          placeholder={t('jobs.skills')} className={input} />
        <input aria-label={t('jobs.minBudget')} inputMode="decimal" value={minBudget}
          onChange={(e) => setMinBudget(e.target.value)} placeholder={t('jobs.minBudget')} className={input} />
        <input aria-label={t('jobs.maxBudget')} inputMode="decimal" value={maxBudget}
          onChange={(e) => setMaxBudget(e.target.value)} placeholder={t('jobs.maxBudget')} className={input} />
      </div>
      <div className="mt-3 flex flex-wrap gap-2">
        <button type="button" disabled={busy} onClick={() => void save()} className={btn}>
          {t('jobs.saveSearch')}
        </button>
        <button type="button" disabled={busy} onClick={() => setOpen(false)} className={chip}>
          {t('wallet.cancel')}
        </button>
      </div>
    </div>
  )
}
