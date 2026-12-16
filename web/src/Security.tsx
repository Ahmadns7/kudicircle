import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { EmptyState, LogDetailSheet, PasswordField, ProfileLink, ViewSkeleton, act, api, btn, btnDanger, btnGhost, card, input, toast, type ApiError } from './ui'
import { isStepUpCancelled, useStepUp } from './StepUp'
import { VerifiedBadgePage } from './Trust'
import { ProviderIcon } from './oauthIcons'
import { passkeysSupported, registerPasskey, stepUpWithPasskey } from './passkey'

// Batch A (features 1-20): Security Center — 2FA + recovery codes,
// security activity, password/email change, deactivation, data export,
// privacy, block/mute, reporting + admin moderation queue, password and
// username checks, session device labels, login alerts, panic freeze,
// and the security checkup score. Self-contained; coordinator mounts it.

const labelCls = 'block text-sm font-semibold text-slate-700 dark:text-slate-200'

const errText = (e: unknown) => (e instanceof Error ? e.message : 'Something went wrong')
const pretty = (s: string) => s.replaceAll('_', ' ').replace(/\b\w/g, (c) => c.toUpperCase())

type Privacy = { visibility: string; discoverable: boolean; messagePolicy: string }
type Status = {
  hasPassword: boolean
  totpEnabled: boolean
  recoveryCodesRemaining: number
  emailVerified: boolean
  email: string
  deactivated: boolean
  walletFrozen: boolean
  privacy: Privacy
  loginAlerts: { enabled: boolean; newDeviceOnly: boolean }
}
type CheckupItem = { key: string; label: string; done: boolean; points: number; maxPoints: number; hint: string; target?: string }

// Security checkup milestones are tappable: each deep-links to the
// section that fixes/reviews it (server sends `target`; this map is
// the fallback + fallback chain when a sub-section is not rendered,
// e.g. recovery codes before 2FA is on -> the 2FA section).
const CHECKUP_TARGETS: Record<string, string[]> = {
  email_verified: ['security-email'],
  password_recent: ['security-password'],
  totp: ['security-2fa'],
  recovery_codes: ['security-recovery', 'security-2fa'],
  passkey: ['security-passkeys'],
  login_alerts: ['security-login-alerts', 'security-privacy'],
  privacy: ['security-privacy'],
  sessions: ['security-sessions'],
  connected_accounts: ['security-connected'],
}
const SECURITY_ANCHORS = new Set([
  'security-checkup', ...Object.values(CHECKUP_TARGETS).flat(),
])

function securityAnchorFromHash(): string | null {
  const anchor = window.location.hash.replace(/^#/, '')
  return SECURITY_ANCHORS.has(anchor) ? anchor : null
}
type Checkup = { score: number; maxScore: number; grade: string; items: CheckupItem[]; walletFrozen: boolean; deactivated: boolean }
type SecEvent = { id: number; kind: string; detail: string; ip: string; device: string; createdAt: string }
type Relation = { userId: number; name: string; username: string; avatarUrl: string; createdAt: string }
type Report = {
  id: number; reporter?: string; targetType: string; targetId: number; targetUser?: string
  reason: string; details: string; snapshot?: string; status: string; adminNote?: string; createdAt: string
}
type Session = { id: number; device: string; ip: string; createdAt: string; lastUsedAt: string; lastSeenAt?: string; expiresAt?: string; remember: boolean; current: boolean }

const REPORT_REASONS = [
  'spam', 'scam_fraud', 'harassment', 'hate', 'sexual_content', 'violence',
  'impersonation', 'copyright', 'off_platform_payment', 'other',
]

function Section({ title, hint, id, children }: { title: string; hint?: string; id?: string; children: ReactNode }) {
  return (
    <section id={id} tabIndex={id ? -1 : undefined}
      className={`${card} scroll-mt-24 outline-none transition-shadow duration-500`}>
      <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">{title}</h2>
      {hint && <p className="mt-1 text-sm text-slate-500">{hint}</p>}
      <div className="mt-4 space-y-3">{children}</div>
    </section>
  )
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="block space-y-1">
      <span className={labelCls}>{label}</span>
      {children}
    </label>
  )
}

type OAuthIdentity = {
  provider: string; label: string; enabled: boolean; linked: boolean
  email?: string; displayName?: string; linkedAt?: string
}

function ConnectedAccounts() {
  const { withStepUp, stepUpSheet } = useStepUp()
  const [providers, setProviders] = useState<OAuthIdentity[]>([])
  const [loaded, setLoaded] = useState(false)
  const params = new URLSearchParams(window.location.search)
  const justLinked = params.get('oauth') === 'linked' ? params.get('provider') : null
  const linkError = params.get('oauthError')

  const load = useCallback(async () => {
    try {
      const r = await api<{ providers: OAuthIdentity[]; hasPassword: boolean }>('/api/auth/oauth/identities')
      setProviders(r.providers)
    } catch { /* section stays empty */ } finally { setLoaded(true) }
  }, [])
  useEffect(() => { void load() }, [load])

  if (!loaded) return null
  const anyEnabled = providers.some((p) => p.enabled || p.linked)
  if (!anyEnabled) return null

  return (
    <Section id="security-connected" title="Connected accounts"
      hint="Sign in with Google, GitHub, Facebook or X — no password needed. Linking is safe: we never merge accounts without a verified email or your signed-in session.">
      {justLinked && (
        <p role="status" className="rounded-2xl bg-green-50 px-4 py-3 text-sm font-semibold text-green-700 dark:bg-green-950 dark:text-green-300">
          ✓ {providers.find((p) => p.provider === justLinked)?.label ?? 'Account'} linked. You can now sign in with it.
        </p>
      )}
      {linkError && (
        <p role="alert" className="rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-600 dark:bg-red-950">
          Linking did not finish ({linkError.replaceAll('_', ' ')}). Please try again.
        </p>
      )}
      <ul className="space-y-2">
        {providers.filter((p) => p.enabled || p.linked).map((p) => (
          <li key={p.provider} className="flex flex-wrap items-center gap-3 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
            <ProviderIcon provider={p.provider} />
            <span className="min-w-0 flex-1">
              <span className="block font-semibold text-slate-900 dark:text-white">{p.label}</span>
              <span className="block truncate text-xs text-slate-500">
                {p.linked
                  ? `Linked${p.displayName ? ` as ${p.displayName}` : ''}${p.email ? ` · ${p.email}` : ''}`
                  : 'Not linked'}
              </span>
            </span>
            {p.linked ? (
              <button type="button" className={btnDanger}
                onClick={() => {
                  if (!window.confirm(`Unlink ${p.label}? You will no longer be able to sign in with it.`)) return
                  void act(async () => {
                    await withStepUp(`unlink ${p.label}`, (creds) =>
                      api(`/api/auth/oauth/${p.provider}`, { method: 'DELETE', body: JSON.stringify(creds) }))
                    toast(`${p.label} unlinked`)
                    await load()
                  }, `Could not unlink ${p.label}`)
                }}>
                Unlink
              </button>
            ) : (
              <a href={`/api/auth/oauth/${p.provider}/start?mode=link`} className={btn}>
                Link {p.label}
              </a>
            )}
          </li>
        ))}
      </ul>
      {stepUpSheet}
    </Section>
  )
}

type TelegramStatus = {
  enabled: boolean; botUsername: string; linked: boolean
  tgUsername?: string; notificationsEnabled?: boolean; linkedAt?: string; publicLink?: boolean
  channel?: {
    configured: boolean; channelUrl: string; channelName: string; rewardPoints: number
    linked: boolean; following: boolean; claimed: boolean; skipped: boolean
  }
}

function TelegramConnect() {
  const [status, setStatus] = useState<TelegramStatus | null>(null)
  const [busy, setBusy] = useState(false)
  const load = useCallback(async () => {
    try { setStatus(await api<TelegramStatus>('/api/telegram/status')) } catch { /* hidden */ }
  }, [])
  useEffect(() => { void load() }, [load])
  if (!status?.enabled) return null
  return (
    <Section title="✈️ Telegram alerts"
      hint={`Link @${status.botUsername} for instant proposal, escrow, dispute and badge alerts — plus /balance, /escrow, /refer and transaction verification in Telegram. The bot never asks for your password or OTP.`}>
      {status.linked ? (
        <>
          <p role="status" className="rounded-2xl bg-green-50 px-4 py-3 text-sm font-semibold text-green-700 dark:bg-green-950 dark:text-green-300">
            ✓ Linked{status.tgUsername ? ` as @${status.tgUsername}` : ''} · notifications {status.notificationsEnabled ? 'on' : 'off'}
          </p>
          {status.channel?.configured && (
            <div className="rounded-2xl bg-amber-50 px-4 py-3 text-sm dark:bg-amber-950/40">
              <p className="font-bold">📣 {status.channel.channelName} — job alerts channel</p>
              <p className="mt-1 text-slate-600 dark:text-slate-300">
                {status.channel.claimed
                  ? `✓ Following verified — your +${status.channel.rewardPoints} Kudi Points were paid. New jobs alert you on Telegram.`
                  : `Optional, never required: follow the channel for new-job alerts and earn +${status.channel.rewardPoints} Kudi Points once (score only, never money). We verify with your linked Telegram.`}
              </p>
              {!status.channel.claimed && (
                <div className="mt-3 flex flex-wrap gap-2">
                  <a href={status.channel.channelUrl} target="_blank" rel="noreferrer" className={`${btn} min-h-11`}>Follow channel</a>
                  <button type="button" className={`${btnGhost} min-h-11`} disabled={busy}
                    onClick={() => void act(async () => {
                      setBusy(true)
                      try {
                        const r = await api<{ message: string; awarded?: boolean }>('/api/telegram/channel/claim', { method: 'POST', body: '{}' })
                        toast(r.message, r.awarded ? 'success' : 'info')
                        await load()
                      } finally { setBusy(false) }
                    }, 'Could not verify channel follow')}>
                    I&apos;ve followed · claim +{status.channel.rewardPoints} pts
                  </button>
                </div>
              )}
            </div>
          )}
          <label className="flex cursor-pointer items-start gap-3 rounded-2xl bg-slate-50 px-4 py-3 text-sm dark:bg-slate-900">
            <input type="checkbox" className="mt-0.5 h-5 w-5 shrink-0 accent-orange-500" disabled={busy}
              checked={Boolean(status.publicLink)}
              onChange={(e) => void act(async () => {
                setBusy(true)
                try {
                  await api('/api/telegram/public-link', { method: 'POST', body: JSON.stringify({ enabled: e.target.checked }) })
                  toast(e.target.checked ? 'Public Telegram link on' : 'Public Telegram link off')
                  await load()
                } finally { setBusy(false) }
              }, 'Could not update Telegram link privacy')} />
            <span>
              <span className="font-semibold">Public Telegram link</span>
              <span className="block text-slate-500 dark:text-slate-400">
                Off by default. When on, your @username on bot job/service cards links to your Telegram
                {status.tgUsername ? ` (@${status.tgUsername})` : ''} instead of your KudiCircle profile — anyone in a group can tap through and message you.
              </span>
            </span>
          </label>
          <div className="flex flex-wrap gap-2">
            <button type="button" className={btnGhost} disabled={busy}
              onClick={() => void act(async () => {
                setBusy(true)
                try {
                  await api('/api/telegram/notifications', { method: 'POST', body: JSON.stringify({ enabled: !status.notificationsEnabled }) })
                  await load()
                } finally { setBusy(false) }
              }, 'Could not update Telegram notifications')}>
              {status.notificationsEnabled ? 'Pause notifications' : 'Resume notifications'}
            </button>
            <button type="button" className={btnDanger} disabled={busy}
              onClick={() => {
                if (!window.confirm('Unlink Telegram? Alerts will stop immediately.')) return
                void act(async () => {
                  await api('/api/telegram/link', { method: 'DELETE' })
                  toast('Telegram unlinked')
                  await load()
                }, 'Could not unlink Telegram')
              }}>
              Unlink Telegram
            </button>
          </div>
        </>
      ) : (
        <button type="button" className={btn} disabled={busy}
          onClick={() => void act(async () => {
            setBusy(true)
            try {
              const r = await api<{ url: string }>('/api/telegram/link-code', { method: 'POST', body: '{}' })
              window.open(r.url, '_blank', 'noopener')
              toast('Telegram opened — tap Start to finish linking (code valid 10 minutes)')
              window.setTimeout(() => void load(), 8000)
            } finally { setBusy(false) }
          }, 'Could not create a Telegram link code')}>
          Connect Telegram
        </button>
      )}
    </Section>
  )
}

type PasskeyInfo = {
  id: number; name: string; transports: string; synced: boolean
  createdAt: string; lastUsedAt: string
}

function Passkeys({ hasPassword, totpEnabled }: { hasPassword: boolean; totpEnabled: boolean }) {
  const { withStepUp, stepUpSheet } = useStepUp()
  const [keys, setKeys] = useState<PasskeyInfo[]>([])
  const [loaded, setLoaded] = useState(false)
  const [supported, setSupported] = useState(true)
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      const r = await api<{ passkeys: PasskeyInfo[]; supported: boolean }>('/api/security/passkeys')
      setKeys(r.passkeys)
      setSupported(r.supported)
    } catch { /* section stays empty */ } finally { setLoaded(true) }
  }, [])
  useEffect(() => { void load() }, [load])

  if (!loaded) return null
  const deviceSupported = passkeysSupported()

  return (
    <Section id="security-passkeys" title="🔐 Passkeys — fingerprint, face or PIN"
      hint="Sign in and confirm sensitive actions with your fingerprint, face, or device PIN/password. The check happens on your device — KudiCircle never receives your fingerprint, face or PIN, only a signature. Passkeys can't be phished: they only work on the real KudiCircle site. Your password and authenticator app stay as backup.">
      {!deviceSupported && (
        <p role="status" className="rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-100">
          This browser or device doesn't support passkeys yet. Try a recent Chrome, Safari, Edge or
          Samsung Internet on your phone or computer. Your password and 2FA still work as normal.
        </p>
      )}
      {deviceSupported && !supported && (
        <p role="status" className="rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-100">
          Passkeys work on the main address — open https://kudicircle.qd.je to add one.
        </p>
      )}
      {keys.length > 0 && (
        <ul className="space-y-2">
          {keys.map((k) => (
            <li key={k.id} className="flex flex-wrap items-center gap-3 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
              <span aria-hidden="true" className="text-xl">🔐</span>
              <span className="min-w-0 flex-1">
                <span className="block font-semibold text-slate-900 dark:text-white">{k.name}</span>
                <span className="block text-xs text-slate-500">
                  Added {k.createdAt} UTC{k.synced ? ' · synced passkey' : ''}
                  {k.lastUsedAt ? ` · last used ${k.lastUsedAt} UTC` : ' · not used yet'}
                </span>
              </span>
              <button type="button" className={btnGhost} disabled={busy}
                onClick={() => {
                  const next = window.prompt('Rename this passkey', k.name)?.trim()
                  if (!next || next === k.name) return
                  void act(async () => {
                    await api(`/api/security/passkeys/${k.id}/rename`, {
                      method: 'POST', body: JSON.stringify({ name: next }),
                    })
                    await load()
                  }, 'Could not rename passkey')
                }}>
                Rename
              </button>
              <button type="button" className={btnDanger} disabled={busy}
                onClick={() => {
                  if (!window.confirm(`Remove "${k.name}"? That device will no longer sign in with fingerprint/face/PIN. Your password still works.`)) return
                  void act(async () => {
                    await withStepUp('remove this passkey', (creds) =>
                      api(`/api/security/passkeys/${k.id}/delete`, {
                        method: 'POST', body: JSON.stringify(creds),
                      }))
                    toast('Passkey removed')
                    await load()
                  }, 'Could not remove passkey')
                }}>
                Remove
              </button>
            </li>
          ))}
        </ul>
      )}
      {deviceSupported && supported && (
        <div className="space-y-3">
          {!hasPassword && !totpEnabled && (
            <p className="rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-100">
              Set up a password first in the Password section below (Getting Started step 5) —
              then you can add a passkey. This stops anyone with your signed-in session from
              planting their own fingerprint on your account.
            </p>
          )}
          <Field label="Name this passkey (optional)">
            <input className={`${input} min-h-12 text-base`} value={name} maxLength={60}
              placeholder="e.g. My phone, Laptop" onChange={(e) => setName(e.target.value)} />
          </Field>
          <button type="button" className={`${btn} min-h-11 w-full sm:w-auto`}
            disabled={busy || (!hasPassword && !totpEnabled)}
            onClick={() => void act(async () => {
              setBusy(true)
              try {
                // Step-up first: password, or fresh authenticator code
                // when 2FA is on. withStepUp retries with credentials;
                // a fresh passkey grant also satisfies the server.
                await withStepUp('add a passkey', async (creds) => {
                  await registerPasskey(name.trim() || 'Passkey', creds)
                })
                setName('')
                toast('Passkey added — you can now sign in with fingerprint, face or PIN', 'success')
                await load()
              } finally { setBusy(false) }
            }, 'Could not add passkey')}>
            {busy ? 'Waiting for your device…' : '＋ Add a passkey'}
          </button>
          {keys.length > 0 && (
            <button type="button" className={`${btnGhost} min-h-11 w-full sm:w-auto`} disabled={busy}
              onClick={() => void act(async () => {
                setBusy(true)
                try {
                  await stepUpWithPasskey()
                  toast('Confirmed with passkey — sensitive actions are unlocked for 5 minutes', 'success')
                } finally { setBusy(false) }
              }, 'Passkey confirmation did not work')}>
              Test passkey confirmation
            </button>
          )}
          <p className="text-xs text-slate-500">
            Tip: add a passkey on each device you use. Synced passkeys (Google Password Manager,
            iCloud Keychain) follow you to new devices automatically.
          </p>
        </div>
      )}
      {stepUpSheet}
    </Section>
  )
}

export default function SecurityCenter({ user }: { user: any }) {
  const [status, setStatus] = useState<Status | null>(null)
  const [checkup, setCheckup] = useState<Checkup | null>(null)
  const [events, setEvents] = useState<SecEvent[]>([])
  const [logSel, setLogSel] = useState<SecEvent | null>(null)
  const [blocks, setBlocks] = useState<Relation[]>([])
  const [mutes, setMutes] = useState<Relation[]>([])
  const [myReports, setMyReports] = useState<Report[]>([])
  const [sessions, setSessions] = useState<Session[]>([])
  const [adminReports, setAdminReports] = useState<Report[]>([])
  const [adminOpen, setAdminOpen] = useState(0)
  const [busy, setBusy] = useState(false)
  const [loadError, setLoadError] = useState('')

  // Form state
  const [totpPassword, setTotpPassword] = useState('')
  const [totpSecret, setTotpSecret] = useState('')
  const [totpUrl, setTotpUrl] = useState('')
  const [totpQrSvg, setTotpQrSvg] = useState('')
  const [totpCode, setTotpCode] = useState('')
  const [totpConfirmCode, setTotpConfirmCode] = useState('')
  const { withStepUp, stepUpSheet } = useStepUp()
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>([])
  const [curPw, setCurPw] = useState('')
  // Step-up (item 5): fresh TOTP codes for password/email change.
  const [pwCode, setPwCode] = useState('')
  const [emailCode, setEmailCode] = useState('')
  const [uploadQuota, setUploadQuota] = useState<{ usedToday: number; dailyLimit: number; bytesUsedToday: number; dailyByteLimit: number } | null>(null)
  const [newPw, setNewPw] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [newPwHint, setNewPwHint] = useState('')
  const [emailPw, setEmailPw] = useState('')
  const [newEmail, setNewEmail] = useState('')
  const [emailToken, setEmailToken] = useState(
    () => new URLSearchParams(window.location.search).get('emailChange') ?? '',
  )
  const [privacy, setPrivacy] = useState<Privacy>({ visibility: 'public', discoverable: true, messagePolicy: 'everyone' })
  const [alerts, setAlerts] = useState({ enabled: true, newDeviceOnly: false })
  const [blockName, setBlockName] = useState('')
  const [muteName, setMuteName] = useState('')
  const [reportType, setReportType] = useState('user')
  const [reportId, setReportId] = useState('')
  const [reportReason, setReportReason] = useState('spam')
  const [reportDetails, setReportDetails] = useState('')
  const [adminNote, setAdminNote] = useState('')
  const [dangerPw, setDangerPw] = useState('')
  const [freezeCode, setFreezeCode] = useState('')
  const [usernameCheck, setUsernameCheck] = useState('')
  const [usernameResult, setUsernameResult] = useState('')

  const load = useCallback(async () => {
    try {
      const [st, ck, ev, bl, mu, mr, se] = await Promise.all([
        api<Status>('/api/security/status'),
        api<Checkup>('/api/security/checkup'),
        api<SecEvent[]>('/api/security/events'),
        api<Relation[]>('/api/security/blocks'),
        api<Relation[]>('/api/security/mutes'),
        api<Report[]>('/api/reports/mine'),
        api<Session[]>('/api/security/sessions'),
      ])
      setStatus(st)
      setCheckup(ck)
      setEvents(ev)
      setBlocks(bl)
      setMutes(mu)
      setMyReports(mr)
      setSessions(se)
      setPrivacy(st.privacy)
      setAlerts(st.loginAlerts)
      api<{ usedToday: number; dailyLimit: number; bytesUsedToday: number; dailyByteLimit: number }>('/api/me/upload-quota')
        .then(setUploadQuota).catch(() => setUploadQuota(null))
      setLoadError('')
      if (user?.isAdmin) {
        const q = await api<{ reports: Report[]; openCount: number }>('/api/admin/reports?status=open')
        setAdminReports(q.reports)
        setAdminOpen(q.openCount)
      }
    } catch (e) {
      setLoadError(errText(e))
    }
  }, [user?.isAdmin])

  useEffect(() => { void load() }, [load])

  // Deep-link / tappable checkup milestones: scroll to the target
  // section, highlight it briefly, move focus there, and reflect the
  // anchor in the URL hash (e.g. /#security-2fa) so it can be shared
  // or reopened. Some sections load async (connected accounts,
  // passkeys), so retry briefly before giving up.
  const handledAnchorRef = useRef<string | null>(null)
  const highlightTimerRef = useRef<number | undefined>(undefined)
  const goToSection = useCallback((targets: string[], attempt = 0) => {
    const anchor = targets.find((t) => document.getElementById(t))
    if (!anchor) {
      if (attempt < 12) {
        window.setTimeout(() => goToSection(targets, attempt + 1), 150)
      } else {
        toast('That settings section is not available right now.', 'info')
      }
      return
    }
    const el = document.getElementById(anchor)!
    handledAnchorRef.current = anchor
    if (window.location.hash !== `#${anchor}`) {
      window.history.replaceState(null, '', `${window.location.pathname}${window.location.search}#${anchor}`)
    }
    const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    el.scrollIntoView({ behavior: reduceMotion ? 'auto' : 'smooth', block: 'start' })
    el.focus({ preventScroll: true })
    const prevShadow = el.style.boxShadow
    el.style.boxShadow = '0 0 0 3px rgb(245 158 11), 0 0 0 6px rgb(245 158 11 / 0.35)'
    window.clearTimeout(highlightTimerRef.current)
    highlightTimerRef.current = window.setTimeout(() => { el.style.boxShadow = prevShadow }, 2600)
  }, [])

  const goToCheckupItem = useCallback((item: CheckupItem) => {
    const targets = CHECKUP_TARGETS[item.key]
      ?? (item.target ? [item.target] : [])
    // Server target first, then the known fallback chain.
    const ordered = item.target
      ? [item.target, ...targets.filter((t) => t !== item.target)]
      : targets
    if (ordered.length === 0) return
    goToSection(ordered)
  }, [goToSection])

  // Arriving with /#security-<section> (or changing the hash while
  // here): once the sections have rendered, jump + highlight. Guarded
  // by handledAnchorRef so routine reloads after an action do not
  // yank the page back to the anchored section.
  const ready = Boolean(status && checkup)
  useEffect(() => {
    if (!ready) return
    const jump = () => {
      const anchor = securityAnchorFromHash()
      if (anchor && anchor !== handledAnchorRef.current) goToSection([anchor])
    }
    jump()
    window.addEventListener('hashchange', jump)
    return () => window.removeEventListener('hashchange', jump)
  }, [ready, goToSection])

  async function run(fn: () => Promise<void>, success?: string) {
    setBusy(true)
    try {
      await fn()
      if (success) toast(success, 'success')
    } catch (e) {
      if (!isStepUpCancelled(e)) toast(errText(e), 'error')
    } finally {
      setBusy(false)
    }
  }

  const post = <T,>(path: string, body: unknown) =>
    api<T>(path, { method: 'POST', body: JSON.stringify(body) })

  async function downloadExport() {
    await run(async () => {
      const blob = await withStepUp('download your data export', async (creds) => {
        const res = await fetch('/api/security/export', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(creds),
        })
        if (!res.ok) {
          const data = await res.json().catch(() => ({})) as { error?: string; stepUpRequired?: boolean; totpRequired?: boolean }
          const err = new Error(data.error ?? 'Export failed') as ApiError
          err.status = res.status
          err.stepUpRequired = data.stepUpRequired
          err.totpRequired = data.totpRequired
          throw err
        }
        return res.blob()
      })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = 'kudicircle-export.json'
      a.click()
      URL.revokeObjectURL(url)
      await load()
    }, 'Your data export has downloaded.')
  }

  async function checkNewPassword(pw: string) {
    setNewPw(pw)
    if (pw.length < 8) { setNewPwHint(''); return }
    try {
      const r = await post<{ common: boolean; problem: string }>('/api/security/password-check', { password: pw })
      setNewPwHint(r.common ? '⚠ That password is too common.' : r.problem || '✓ Looks acceptable.')
    } catch { setNewPwHint('') }
  }

  if (loadError && !status) {
    return (
      <div className="space-y-4">
        <EmptyState title="Security Center could not load." hint={loadError} />
        <button type="button" className={btn} onClick={() => void load()}>Try again</button>
      </div>
    )
  }
  if (!status || !checkup) {
    return <ViewSkeleton label="Loading your security settings…" />
  }

  const scorePct = Math.round((checkup.score / Math.max(1, checkup.maxScore)) * 100)

  return (
    <div className="space-y-4">
      <header>
        <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">Security &amp; privacy</h1>
        <p className="mt-1 text-sm text-slate-500">
          Protect your account, control who can reach you, and report problems.
          {status.walletFrozen && <span className="font-bold text-red-600"> Your wallet is currently frozen.</span>}
        </p>
      </header>
      {stepUpSheet}

      {/* 20. Security checkup — every milestone tappable -> its section */}
      <Section id="security-checkup" title={`Security checkup — ${checkup.score}/${checkup.maxScore} (${checkup.grade})`}>
        <div className="h-3 overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800" role="progressbar"
          aria-valuenow={scorePct} aria-valuemin={0} aria-valuemax={100} aria-label="Security score">
          <div className="h-full rounded-full bg-amber-500 transition-all" style={{ width: `${scorePct}%` }} />
        </div>
        <p className="text-sm text-slate-500">Tap a milestone to jump straight to its settings.</p>
        <ul className="space-y-1">
          {checkup.items.map((item) => (
            <li key={item.key}>
              <button type="button" onClick={() => goToCheckupItem(item)}
                aria-label={`${item.label} — ${item.done ? 'done' : 'not done yet'}. Go to its settings.`}
                className="flex min-h-11 w-full touch-manipulation items-start gap-2 rounded-2xl px-2 py-2 text-left text-sm [-webkit-tap-highlight-color:transparent] transition hover:bg-slate-100 active:bg-amber-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:hover:bg-slate-800 dark:active:bg-slate-800">
                <span aria-hidden="true" className={item.done ? 'font-bold text-green-600 dark:text-green-400' : 'text-slate-400'}>
                  {item.done ? '✓' : '○'}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="font-semibold">{item.label}</span>
                  {!item.done && <span className="block text-slate-500">{item.hint}</span>}
                </span>
                <span className="shrink-0 text-slate-500">{item.points}/{item.maxPoints}</span>
                <span aria-hidden="true" className="shrink-0 font-bold text-amber-700 dark:text-amber-400">›</span>
              </button>
            </li>
          ))}
        </ul>
      </Section>

      <ConnectedAccounts />

      <TelegramConnect />

      <Passkeys hasPassword={status.hasPassword} totpEnabled={status.totpEnabled} />

      {/* 4. Password: set up (social-only) or change/reset */}
      {!status.hasPassword ? (
        <Section id="security-password" title="🔑 Set up a password"
          hint="You signed up with Google/GitHub (or another social account), so you have no password yet. Set one to also sign in with your email or username, and to unlock unlinking and other sensitive actions. Other devices will be signed out.">
          <PasswordField label="New password" value={newPw} autoComplete="new-password"
            placeholder="Choose a password" hint="At least 8 characters with a letter and a number."
            showStrength onChange={(v) => void checkNewPassword(v)} />
          {newPwHint && <p className="text-sm text-slate-500" role="status">{newPwHint}</p>}
          <PasswordField label="Confirm password" value={confirmPw} autoComplete="new-password"
            placeholder="Type it again" onChange={setConfirmPw} />
          {confirmPw && confirmPw !== newPw && <p role="alert" className="text-sm font-semibold text-red-600 dark:text-red-400">Passwords do not match</p>}
          {confirmPw && confirmPw === newPw && newPw.length >= 8 && <p role="status" className="text-sm font-semibold text-green-700 dark:text-green-400">✓ Passwords match</p>}
          {status.totpEnabled && (
            <Field label="Authenticator code (2FA is on)">
              <input className={`${input} min-h-12 text-base`} inputMode="numeric" autoComplete="one-time-code" maxLength={6}
                placeholder="Fresh 6-digit code" value={pwCode}
                onChange={(e) => setPwCode(e.target.value.replace(/\D/g, ''))} />
            </Field>
          )}
          <button type="button" className={`${btn} min-h-11 w-full sm:w-auto`}
            disabled={busy || newPw.length < 8 || newPw !== confirmPw || (status.totpEnabled && pwCode.length !== 6)}
            onClick={() => void run(async () => {
              const r = await post<{ message: string }>('/api/auth/set-password', {
                password: newPw, confirmPassword: confirmPw,
                twoFactorCode: status.totpEnabled ? pwCode : undefined,
              })
              setNewPw(''); setConfirmPw(''); setNewPwHint(''); setPwCode('')
              toast(r.message, 'success')
              await load()
            })}>
            Set password
          </button>
        </Section>
      ) : (
        <Section id="security-password" title="🔑 Password"
          hint="Change your password here. Forgot it? Sign out, tap 'Forgot your password?' on the sign-in screen, and we will email you a reset link (expires in 1 hour). Changing or resetting signs out other devices.">
          <PasswordField label="Current password" value={curPw} autoComplete="current-password"
            placeholder="Your current password" onChange={setCurPw} />
          <PasswordField label="New password" value={newPw} autoComplete="new-password"
            placeholder="Choose a new password" hint="At least 8 characters with a letter and a number."
            showStrength onChange={(v) => void checkNewPassword(v)} />
          {newPwHint && <p className="text-sm text-slate-500" role="status">{newPwHint}</p>}
          <PasswordField label="Confirm new password" value={confirmPw} autoComplete="new-password"
            placeholder="Type it again" onChange={setConfirmPw} />
          {confirmPw && confirmPw !== newPw && <p role="alert" className="text-sm font-semibold text-red-600 dark:text-red-400">Passwords do not match</p>}
          {confirmPw && confirmPw === newPw && newPw.length >= 8 && <p role="status" className="text-sm font-semibold text-green-700 dark:text-green-400">✓ Passwords match</p>}
          {status.totpEnabled && (
            <Field label="Authenticator code (2FA is on)">
              <input className={`${input} min-h-12 text-base`} inputMode="numeric" autoComplete="one-time-code" maxLength={6}
                placeholder="Fresh 6-digit code" value={pwCode}
                onChange={(e) => setPwCode(e.target.value.replace(/\D/g, ''))} />
            </Field>
          )}
          <button type="button" className={`${btn} min-h-11 w-full sm:w-auto`}
            disabled={busy || !curPw || newPw.length < 8 || newPw !== confirmPw || (status.totpEnabled && pwCode.length !== 6)}
            onClick={() => void run(async () => {
              await post('/api/security/change-password', {
                currentPassword: curPw, newPassword: newPw, confirmPassword: confirmPw,
                twoFactorCode: status.totpEnabled ? pwCode : undefined,
              })
              setCurPw(''); setNewPw(''); setConfirmPw(''); setNewPwHint(''); setPwCode('')
              await load()
            }, 'Password changed. Other devices signed out.')}>
            Change password
          </button>
        </Section>
      )}

      {/* 1-2. TOTP 2FA + recovery codes */}
      <Section id="security-2fa" title="Two-factor authentication (2FA)"
        hint={status.totpEnabled
          ? `2FA is on. ${status.recoveryCodesRemaining} recovery code(s) remaining.`
          : 'Works with any authenticator app — Google Authenticator, Microsoft Authenticator, Authy, 1Password, Bitwarden and more. Standard 6-digit codes that refresh every 30 seconds.'}>
        {!status.totpEnabled && !status.hasPassword && (
          <p className="rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-100">
            You signed up with Google/GitHub and have no password yet. Set one up first in the
            Password section above (Getting Started step 5), then come back here to turn on 2FA.
          </p>
        )}
        {!status.totpEnabled && status.hasPassword && !totpSecret && (
          <div className="space-y-3">
            <ol className="list-decimal space-y-1 pl-5 text-sm text-slate-600 dark:text-slate-300">
              <li>Install an authenticator app if you don't have one (Google Authenticator, Microsoft Authenticator, Authy, 1Password or Bitwarden).</li>
              <li>Confirm your password below — we'll show a QR code.</li>
              <li>Scan it with the app, then enter the 6-digit code it shows.</li>
            </ol>
            <Field label="Confirm your password to start setup">
              <input type="password" className={input} value={totpPassword} autoComplete="current-password"
                onChange={(e) => setTotpPassword(e.target.value)} />
            </Field>
            <button type="button" className={btn} disabled={busy || !totpPassword}
              onClick={() => void run(async () => {
                const r = await post<{ secret: string; otpauthUrl: string; qrSvg?: string }>('/api/security/totp/setup', { password: totpPassword })
                setTotpSecret(r.secret)
                setTotpUrl(r.otpauthUrl)
                setTotpQrSvg(r.qrSvg ?? '')
                setTotpPassword('')
              })}>
              Set up 2FA
            </button>
          </div>
        )}
        {!status.totpEnabled && totpSecret && (
          <div className="space-y-3">
            <p className="text-sm font-semibold">Step 1 — Scan this QR code with your authenticator app</p>
            {totpQrSvg ? (
              <img
                src={`data:image/svg+xml;utf8,${encodeURIComponent(totpQrSvg)}`}
                alt="QR code to add KudiCircle to your authenticator app"
                width={208} height={208}
                className="mx-auto block rounded-2xl bg-white p-2"
              />
            ) : (
              <p className="text-sm text-slate-500">QR code unavailable — use the manual secret below.</p>
            )}
            <p className="text-center text-xs text-slate-500">
              On this same phone?{' '}
              <a href={totpUrl} className="font-semibold text-orange-600 underline dark:text-orange-400">
                Tap to open in your authenticator app
              </a>
            </p>
            <details className="rounded-2xl bg-slate-100 px-4 py-3 dark:bg-slate-800">
              <summary className="cursor-pointer text-sm font-semibold">Can't scan? Enter the secret manually</summary>
              <div className="mt-2 space-y-2 text-sm">
                <p className="break-all font-mono tracking-wider">
                  {totpSecret.replace(/(.{4})/g, '$1 ').trim()}
                </p>
                <button type="button" className={btnGhost}
                  onClick={() => void run(async () => {
                    await navigator.clipboard.writeText(totpSecret)
                  }, 'Secret copied.')}>
                  Copy secret
                </button>
                <ul className="list-disc space-y-1 pl-5 text-slate-600 dark:text-slate-300">
                  <li><strong>Google Authenticator:</strong> + → Enter a setup key → account name "KudiCircle", paste the key, type: Time-based.</li>
                  <li><strong>Microsoft Authenticator:</strong> + → Other account → Or enter code manually.</li>
                  <li><strong>Authy:</strong> Add Account → Enter key manually.</li>
                  <li><strong>1Password / Bitwarden:</strong> edit the KudiCircle login → one-time password → paste the key.</li>
                  <li>If the app asks: algorithm <strong>SHA1</strong>, digits <strong>6</strong>, period <strong>30 seconds</strong>.</li>
                </ul>
              </div>
            </details>
            <p className="text-sm font-semibold">Step 2 — Enter the 6-digit code your app shows</p>
            <Field label="6-digit code">
              <input className={input} inputMode="numeric" autoComplete="one-time-code" maxLength={7}
                placeholder="123 456"
                value={totpCode} onChange={(e) => setTotpCode(e.target.value.replace(/[^\d ]/g, ''))} />
            </Field>
            <p className="text-xs text-slate-500">Setup expires in 15 minutes. If a code is rejected, check your phone's clock is set to automatic time.</p>
            <button type="button" className={btn} disabled={busy || totpCode.replace(/\D/g, '').length !== 6}
              onClick={() => void run(async () => {
                const r = await post<{ recoveryCodes: string[] }>('/api/security/totp/enable', { code: totpCode })
                setRecoveryCodes(r.recoveryCodes)
                setTotpSecret('')
                setTotpUrl('')
                setTotpQrSvg('')
                setTotpCode('')
                await load()
              }, '2FA is on. Save your recovery codes now.')}>
              Confirm and enable 2FA
            </button>
          </div>
        )}
        {/* Recovery-codes anchor for the checkup milestone (falls back
            to the whole 2FA section while 2FA is still off). */}
        <div id={status.totpEnabled || recoveryCodes.length > 0 ? 'security-recovery' : undefined}
          tabIndex={status.totpEnabled ? -1 : undefined}
          className="scroll-mt-24 space-y-3 rounded-2xl outline-none transition-shadow duration-500">
        {status.totpEnabled && (
          <div className="space-y-3">
            <Field label="Confirm your password">
              <input type="password" className={input} value={totpPassword} autoComplete="current-password"
                onChange={(e) => setTotpPassword(e.target.value)} />
            </Field>
            <Field label="Authenticator or recovery code (required)">
              <input className={input} autoComplete="one-time-code" value={totpConfirmCode}
                placeholder="6-digit code or recovery code"
                onChange={(e) => setTotpConfirmCode(e.target.value.trim())} />
            </Field>
            <p className="text-xs text-slate-500">Regenerating codes or turning off 2FA also signs out your other devices.</p>
            <div className="flex flex-wrap gap-2">
              <button type="button" className={btnGhost} disabled={busy || !totpPassword || totpConfirmCode.length < 6}
                onClick={() => void run(async () => {
                  const r = await post<{ recoveryCodes: string[] }>('/api/security/recovery-codes/regenerate', { password: totpPassword, code: totpConfirmCode })
                  setRecoveryCodes(r.recoveryCodes)
                  setTotpPassword('')
                  setTotpConfirmCode('')
                  await load()
                }, 'New recovery codes created — old ones no longer work.')}>
                Regenerate recovery codes
              </button>
              <button type="button" className={btnDanger} disabled={busy || !totpPassword || totpConfirmCode.length < 6}
                onClick={() => {
                  if (!window.confirm('Turn off 2FA? Your account will rely on your password only.')) return
                  void run(async () => {
                    await post('/api/security/totp/disable', { password: totpPassword, code: totpConfirmCode })
                    setTotpPassword('')
                    setTotpConfirmCode('')
                    setRecoveryCodes([])
                    await load()
                  }, '2FA turned off.')
                }}>
                Turn off 2FA
              </button>
            </div>
          </div>
        )}
        {recoveryCodes.length > 0 && (
          <div className="rounded-2xl border border-amber-300 bg-amber-50 p-4 dark:border-amber-800 dark:bg-amber-950">
            <p className="text-sm font-bold">Save these recovery codes — shown only once. Each works one time if you lose your authenticator.</p>
            <ul className="mt-2 grid grid-cols-2 gap-1 font-mono text-sm">
              {recoveryCodes.map((c) => <li key={c}>{c}</li>)}
            </ul>
            <div className="mt-3 flex flex-wrap gap-2">
              <button type="button" className={btnGhost}
                onClick={() => void run(async () => {
                  await navigator.clipboard.writeText(recoveryCodes.join('\n'))
                }, 'Recovery codes copied.')}>
                Copy codes
              </button>
              <button type="button" className={btnGhost}
                onClick={() => {
                  const blob = new Blob(
                    [`KudiCircle recovery codes\nEach code works once if you lose your authenticator. Keep this file private.\n\n${recoveryCodes.join('\n')}\n`],
                    { type: 'text/plain' },
                  )
                  const url = URL.createObjectURL(blob)
                  const a = document.createElement('a')
                  a.href = url
                  a.download = 'kudicircle-recovery-codes.txt'
                  a.click()
                  URL.revokeObjectURL(url)
                }}>
                Download codes
              </button>
            </div>
          </div>
        )}
        </div>
      </Section>

      {/* 5. Change email */}
      <Section id="security-email" title="Change email"
        hint={`Current: ${status.email}${status.emailVerified ? ' (verified)' : ' (not verified)'}. We send a confirmation link to the new address; nothing changes until you confirm.`}>
        {!status.emailVerified && (
          <div className="rounded-2xl bg-amber-50 px-4 py-3 text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-100">
            <p className="font-semibold">Your email is not verified yet.</p>
            <p className="mt-1">Check your inbox (and spam) for the verification link, or resend it:</p>
            <button type="button" className={`${btn} mt-2 min-h-11 w-full sm:w-auto`} disabled={busy}
              onClick={() => void run(async () => {
                const r = await post<{ message: string }>('/api/auth/resend-verification', {})
                toast(r.message, 'success')
              })}>
              Resend verification link
            </button>
          </div>
        )}
        <Field label="New email">
          <input type="email" className={input} value={newEmail} autoComplete="email"
            onChange={(e) => setNewEmail(e.target.value)} />
        </Field>
        <Field label="Confirm your password">
          <input type="password" className={input} value={emailPw} autoComplete="current-password"
            onChange={(e) => setEmailPw(e.target.value)} />
        </Field>
        {status.totpEnabled && (
          <Field label="Authenticator code (2FA is on)">
            <input className={input} inputMode="numeric" autoComplete="one-time-code" maxLength={6}
              placeholder="Fresh 6-digit code" value={emailCode}
              onChange={(e) => setEmailCode(e.target.value.replace(/\D/g, ''))} />
          </Field>
        )}
        <button type="button" className={btn} disabled={busy || !newEmail || !emailPw || (status.totpEnabled && emailCode.length !== 6)}
          onClick={() => void run(async () => {
            const r = await post<{ message: string }>('/api/security/change-email', {
              password: emailPw, newEmail,
              twoFactorCode: status.totpEnabled ? emailCode : undefined,
            })
            setEmailPw(''); setEmailCode('')
            toast(r.message, 'info')
            await load()
          })}>
          Send confirmation link
        </button>
        <Field label="Confirmation token (from the link)">
          <input className={input} value={emailToken} onChange={(e) => setEmailToken(e.target.value)} />
        </Field>
        <button type="button" className={btnGhost} disabled={busy || !emailToken}
          onClick={() => void run(async () => {
            const r = await post<{ message: string }>('/api/security/change-email/confirm', { token: emailToken.trim() })
            setEmailToken('')
            toast(r.message, 'success')
            await load()
          })}>
          Confirm new email
        </button>
      </Section>

      {/* 8. Privacy + 17. login alerts */}
      <Section id="security-privacy" title="Privacy">
        <Field label="Who can see your profile">
          <select className={input} value={privacy.visibility}
            onChange={(e) => setPrivacy({ ...privacy, visibility: e.target.value })}>
            <option value="public">Everyone</option>
            <option value="friends">Friends only</option>
            <option value="private">Only me</option>
          </select>
        </Field>
        <Field label="Who can message you">
          <select className={input} value={privacy.messagePolicy}
            onChange={(e) => setPrivacy({ ...privacy, messagePolicy: e.target.value })}>
            <option value="everyone">Everyone</option>
            <option value="friends">Friends only</option>
            <option value="none">Nobody</option>
          </select>
        </Field>
        <label className="flex min-h-11 items-center gap-3 text-sm font-semibold">
          <input type="checkbox" className="h-5 w-5" checked={privacy.discoverable}
            onChange={(e) => setPrivacy({ ...privacy, discoverable: e.target.checked })} />
          Let people find me in search and people lists
        </label>
        <button type="button" className={btn} disabled={busy}
          onClick={() => void run(async () => {
            await api('/api/security/privacy', { method: 'PUT', body: JSON.stringify(privacy) })
            await load()
          }, 'Privacy settings saved.')}>
          Save privacy settings
        </button>
        <div id="security-login-alerts" tabIndex={-1}
          className="scroll-mt-24 rounded-2xl border-t border-slate-200 pt-3 outline-none transition-shadow duration-500 dark:border-slate-800">
          <label className="flex min-h-11 items-center gap-3 text-sm font-semibold">
            <input type="checkbox" className="h-5 w-5" checked={alerts.enabled}
              onChange={(e) => setAlerts({ ...alerts, enabled: e.target.checked })} />
            Login alerts
          </label>
          <label className="flex min-h-11 items-center gap-3 text-sm font-semibold">
            <input type="checkbox" className="h-5 w-5" checked={alerts.newDeviceOnly} disabled={!alerts.enabled}
              onChange={(e) => setAlerts({ ...alerts, newDeviceOnly: e.target.checked })} />
            Only alert me about new devices
          </label>
          <button type="button" className={btnGhost} disabled={busy}
            onClick={() => void run(async () => {
              await api('/api/security/login-alerts', { method: 'PUT', body: JSON.stringify(alerts) })
              await load()
            }, 'Login-alert preferences saved.')}>
            Save login alerts
          </button>
        </div>
      </Section>

      {/* 16. Sessions with device labels + revoke (item 12) */}
      <Section id="security-sessions" title="Active sessions" hint="Devices currently signed in to your account. Revoke any you do not recognise.">
        {sessions.length === 0 ? <EmptyState title="No active sessions found." /> : (
          <>
            <ul className="space-y-2">
              {sessions.map((s) => (
                <li key={s.id} className="flex flex-wrap items-center gap-2 rounded-2xl bg-slate-50 px-4 py-3 text-sm dark:bg-slate-800">
                  <span className="min-w-48 flex-1">
                    <span className="font-bold">{s.device}</span>
                    {s.current && <span className="ml-2 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-800 dark:bg-amber-900 dark:text-amber-100">This device</span>}
                    <span className="block text-slate-500">
                      {s.ip || 'unknown IP'} · signed in {s.createdAt || 'unknown'} UTC
                      {(s.lastSeenAt || s.lastUsedAt) ? ` · last seen ${s.lastSeenAt || s.lastUsedAt} UTC` : ''}
                      {s.remember ? ' · remember me' : ''}
                    </span>
                  </span>
                  <button type="button" className={btnDanger} disabled={busy}
                    onClick={() => {
                      if (!window.confirm(s.current
                        ? 'Sign out this device? You will need to sign in again.'
                        : `Sign out ${s.device}? That device will need to sign in again.`)) return
                      void run(async () => {
                        try {
                          await api(`/api/me/devices/${s.id}`, { method: 'DELETE' })
                        } catch (e) {
                          // Fallback until registerAuditLogRoutes is wired.
                          if ((e as { status?: number }).status !== 404) throw e
                          await api(`/api/auth/sessions/${s.id}`, { method: 'DELETE' })
                        }
                        if (s.current) { window.location.reload(); return }
                        await load()
                      }, 'Device signed out.')
                    }}>
                    Revoke
                  </button>
                </li>
              ))}
            </ul>
            {sessions.some((s) => !s.current) && (
              <button type="button" className={btnGhost} disabled={busy}
                onClick={() => {
                  if (!window.confirm('Sign out all other devices? This device stays signed in.')) return
                  void run(async () => {
                    try {
                      await post('/api/me/devices/revoke-others', {})
                    } catch (e) {
                      if ((e as { status?: number }).status !== 404) throw e
                      await post('/api/auth/logout-all?keepCurrent=1', {})
                    }
                    await load()
                  }, 'All other devices signed out.')
                }}>
                Sign out all other devices
              </button>
            )}
          </>
        )}
      </Section>

      {/* 3. Security activity */}
      <Section title="Security activity" hint="Recent sign-ins and security changes on your account.">
        {events.length === 0 ? <EmptyState title="No security events yet." /> : (
          <ul className="space-y-2">
            {events.slice(0, 30).map((e) => (
              <li key={e.id} className="text-sm">
                <button type="button" onClick={() => setLogSel(e)}
                  aria-label={`View security log detail: ${pretty(e.kind)}`}
                  className="min-h-11 w-full rounded-2xl px-2 py-2 text-left hover:bg-slate-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:hover:bg-slate-800">
                  <span className="font-semibold">{pretty(e.kind)}</span>
                  {e.detail && <span className="text-slate-500"> — {e.detail}</span>}
                  <span className="block text-xs text-slate-500">{e.createdAt} · {e.device}{e.ip ? ` · ${e.ip}` : ''}</span>
                  <span className="mt-1 block text-xs font-bold text-amber-700 dark:text-amber-400">Tap for detail ›</span>
                </button>
              </li>
            ))}
          </ul>
        )}
        {logSel && (
          <LogDetailSheet title={pretty(logSel.kind)} subtitle={`Security event #${logSel.id}`}
            rows={[
              { label: 'Event', value: pretty(logSel.kind) },
              { label: 'Detail', value: logSel.detail },
              { label: 'When', value: logSel.createdAt },
              { label: 'Device', value: logSel.device },
              { label: 'IP address', value: logSel.ip },
            ]}
            onClose={() => setLogSel(null)} />
        )}
      </Section>

      {/* 9-10. Block / mute */}
      <Section title="Blocked and muted people"
        hint="Blocked people cannot interact with you. Muted people stay hidden from you without knowing.">
        <div className="flex flex-wrap gap-2">
          <input className={`${input} min-w-0 flex-1`} placeholder="@username to block" value={blockName}
            aria-label="Username to block" onChange={(e) => setBlockName(e.target.value)} />
          <button type="button" className={btnDanger} disabled={busy || !blockName.trim()}
            onClick={() => void run(async () => {
              await post('/api/security/blocks', { username: blockName.trim() })
              setBlockName('')
              await load()
            }, 'User blocked.')}>
            Block
          </button>
        </div>
        {blocks.length === 0 ? <p className="text-sm text-slate-500">Nobody blocked.</p> : (
          <ul className="space-y-2">
            {blocks.map((b) => (
              <li key={b.userId} className="flex items-center gap-2 text-sm">
                <ProfileLink userId={b.userId} username={b.username} name={b.name} className="min-h-11 flex-1 font-semibold">{b.name} <span className="text-slate-500">@{b.username}</span></ProfileLink>
                <button type="button" className={btnGhost} disabled={busy}
                  onClick={() => void run(async () => {
                    await api(`/api/security/blocks/${b.userId}`, { method: 'DELETE' })
                    await load()
                  }, 'User unblocked.')}>
                  Unblock
                </button>
              </li>
            ))}
          </ul>
        )}
        <div className="flex flex-wrap gap-2 border-t border-slate-200 pt-3 dark:border-slate-800">
          <input className={`${input} min-w-0 flex-1`} placeholder="@username to mute" value={muteName}
            aria-label="Username to mute" onChange={(e) => setMuteName(e.target.value)} />
          <button type="button" className={btnGhost} disabled={busy || !muteName.trim()}
            onClick={() => void run(async () => {
              await post('/api/security/mutes', { username: muteName.trim() })
              setMuteName('')
              await load()
            }, 'User muted.')}>
            Mute
          </button>
        </div>
        {mutes.length === 0 ? <p className="text-sm text-slate-500">Nobody muted.</p> : (
          <ul className="space-y-2">
            {mutes.map((m) => (
              <li key={m.userId} className="flex items-center gap-2 text-sm">
                <ProfileLink userId={m.userId} username={m.username} name={m.name} className="min-h-11 flex-1 font-semibold">{m.name} <span className="text-slate-500">@{m.username}</span></ProfileLink>
                <button type="button" className={btnGhost} disabled={busy}
                  onClick={() => void run(async () => {
                    await api(`/api/security/mutes/${m.userId}`, { method: 'DELETE' })
                    await load()
                  }, 'User unmuted.')}>
                  Unmute
                </button>
              </li>
            ))}
          </ul>
        )}
      </Section>

      {/* 11-12. Report + my reports */}
      <Section title="Report a problem"
        hint="Tip: the ••• menu on any post, comment, profile, message, job, service or listing reports it in place. Or report by ID here — we keep a copy of the content for review.">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="What are you reporting?">
            <select className={input} value={reportType} onChange={(e) => setReportType(e.target.value)}>
              <option value="user">User / profile</option>
              <option value="post">Post</option>
              <option value="comment">Comment</option>
              <option value="wall_comment">Wall comment</option>
              <option value="message">Message</option>
              <option value="service">Service</option>
              <option value="job">Job</option>
              <option value="listing">Marketplace listing</option>
            </select>
          </Field>
          <Field label="ID">
            <input className={input} inputMode="numeric" value={reportId}
              onChange={(e) => setReportId(e.target.value.replace(/\D/g, ''))} />
          </Field>
        </div>
        <Field label="Reason">
          <select className={input} value={reportReason} onChange={(e) => setReportReason(e.target.value)}>
            {REPORT_REASONS.map((r) => <option key={r} value={r}>{pretty(r)}</option>)}
          </select>
        </Field>
        <Field label="Details (optional)">
          <textarea className={input} rows={3} maxLength={1000} value={reportDetails}
            onChange={(e) => setReportDetails(e.target.value)} />
        </Field>
        <button type="button" className={btn} disabled={busy || !reportId}
          onClick={() => void run(async () => {
            const r = await post<{ message: string }>('/api/reports', {
              targetType: reportType, targetId: Number(reportId),
              reason: reportReason, details: reportDetails,
            })
            setReportId(''); setReportDetails('')
            toast(r.message, 'success')
            await load()
          })}>
          Submit report
        </button>
        <h3 className="pt-2 text-sm font-extrabold">My reports</h3>
        {myReports.length === 0 ? <p className="text-sm text-slate-500">You have not reported anything.</p> : (
          <ul className="space-y-2">
            {myReports.map((r) => (
              <li key={r.id} className="rounded-2xl bg-slate-50 px-4 py-3 text-sm dark:bg-slate-800">
                <span className="font-bold">{pretty(r.targetType)} #{r.targetId}</span>
                <span className="ml-2 rounded-full bg-slate-200 px-2 py-0.5 text-xs font-bold dark:bg-slate-700">{pretty(r.status)}</span>
                <span className="block text-slate-500">{pretty(r.reason)} · {r.createdAt}</span>
                {r.adminNote && <span className="block text-slate-500">Team note: {r.adminNote}</span>}
              </li>
            ))}
          </ul>
        )}
      </Section>

      {/* 13-14. Admin moderation queue */}
      {user?.isAdmin && (
        <Section title={`Moderation queue (${adminOpen} open)`} hint="Admins only. Actions notify the reporter; warn/remove/ban also notify the reported user where applicable.">
          <Field label="Note for the next action (optional)">
            <input className={input} value={adminNote} maxLength={1000}
              onChange={(e) => setAdminNote(e.target.value)} />
          </Field>
          {adminReports.length === 0 ? <EmptyState title="No open reports. 🎉" /> : (
            <ul className="space-y-3">
              {adminReports.map((r) => (
                <li key={r.id} className="break-words rounded-2xl border border-slate-200 p-4 text-sm dark:border-slate-700">
                  <p className="font-bold">
                    #{r.id} · {pretty(r.targetType)} #{r.targetId}
                    {r.targetUser && <span className="text-slate-500"> by @{r.targetUser}</span>}
                  </p>
                  <p className="text-slate-500">
                    {pretty(r.reason)} · reported by @{r.reporter ?? '?'} · {r.createdAt}
                  </p>
                  {r.details && <p className="mt-1">{r.details}</p>}
                  {r.snapshot && (
                    <blockquote className="mt-2 whitespace-pre-wrap break-words rounded-xl bg-slate-50 px-3 py-2 text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                      {r.snapshot}
                    </blockquote>
                  )}
                  <div className="mt-3 flex flex-wrap gap-2">
                    {(['dismiss', 'warn', 'remove_content', 'ban_user'] as const).map((action) => (
                      <button key={action} type="button" disabled={busy}
                        className={action === 'ban_user' || action === 'remove_content' ? btnDanger : btnGhost}
                        onClick={() => {
                          if ((action === 'ban_user' || action === 'remove_content') &&
                            !window.confirm(`Really ${pretty(action)} for report #${r.id}?`)) return
                          void run(async () => {
                            if (action === 'ban_user') {
                              await withStepUp('ban this user', (creds) =>
                                post(`/api/admin/reports/${r.id}/action`, { action, note: adminNote, ...creds }))
                            } else {
                              await post(`/api/admin/reports/${r.id}/action`, { action, note: adminNote })
                            }
                            setAdminNote('')
                            await load()
                          }, `Report #${r.id}: ${pretty(action)} done.`)
                        }}>
                        {pretty(action)}
                      </button>
                    ))}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Section>
      )}

      {/* 19. Username guard check */}
      <Section title="Check a username" hint="Reserved and lookalike usernames (like adm1n) are not allowed, to prevent impersonation.">
        <div className="flex flex-wrap gap-2">
          <input className={`${input} min-w-0 flex-1`} placeholder="username" value={usernameCheck}
            aria-label="Username to check" onChange={(e) => setUsernameCheck(e.target.value)} />
          <button type="button" className={btnGhost} disabled={busy || !usernameCheck.trim()}
            onClick={() => void run(async () => {
              const r = await api<{ available: boolean; reason: string }>(
                `/api/security/username-check?username=${encodeURIComponent(usernameCheck.trim())}`)
              setUsernameResult(r.available ? '✓ Available' : `✗ ${r.reason}`)
            })}>
            Check
          </button>
        </div>
        {usernameResult && <p className="text-sm font-semibold" role="status">{usernameResult}</p>}
      </Section>

      {/* Item 6: upload quota */}
      <Section title="Image uploads"
        hint="Images are resized and compressed on the server (photo location data is stripped). Each file can be up to 5MB.">
        {uploadQuota
          ? <p className="text-sm">Today: <strong>{uploadQuota.usedToday}/{uploadQuota.dailyLimit}</strong> images · {(uploadQuota.bytesUsedToday / (1024 * 1024)).toFixed(1)}MB of {Math.round(uploadQuota.dailyByteLimit / (1024 * 1024))}MB used. Limits reset at midnight UTC.</p>
          : <p className="text-sm text-slate-500">Daily limit: 30 images, 30MB total. Limits reset at midnight UTC.</p>}
      </Section>

      {/* Item 8: verified badge criteria + progress */}
      <VerifiedBadgePage headingLevel={2} />

      {/* 7. Export */}
      <Section title="Download your data" hint="A JSON file with your profile, posts, messages, marketplace activity, wallet entries, reports, and security events. Secrets are never included.">
        <button type="button" className={btn} disabled={busy} onClick={() => void downloadExport()}>
          Download my data (JSON)
        </button>
      </Section>

      {/* 18. Panic freeze + 6. deactivate */}
      <Section title="Emergency &amp; account closure"
        hint="Panic freeze locks your wallet and signs out every device immediately. Deactivation hides your account until you reactivate with your password.">
        <Field label="Confirm your password">
          <input type="password" className={input} value={dangerPw} autoComplete="current-password"
            onChange={(e) => setDangerPw(e.target.value)} />
        </Field>
        {(
          <>
            <Field label="2FA or recovery code (if 2FA is on — needed to deactivate or release freeze)">
              <input className={input} value={freezeCode} autoComplete="one-time-code"
                onChange={(e) => setFreezeCode(e.target.value)} />
            </Field>
            {status.walletFrozen && <button type="button" className={btn} disabled={busy || !dangerPw}
              onClick={() => void run(async () => {
                await post('/api/security/panic-freeze/release', { password: dangerPw, code: freezeCode })
                setDangerPw(''); setFreezeCode('')
                await load()
              }, 'Freeze released — your wallet is usable again.')}>
              Release wallet freeze
            </button>}
          </>
        )}
        <div className="flex flex-wrap gap-2">
          {!status.walletFrozen && (
            <button type="button" className={btnDanger} disabled={busy || !dangerPw}
              onClick={() => {
                if (!window.confirm('Freeze your wallet and sign out everywhere right now?')) return
                void run(async () => {
                  const r = await post<{ message: string }>('/api/security/panic-freeze', { password: dangerPw })
                  toast(r.message, 'info')
                  window.setTimeout(() => window.location.reload(), 1200)
                })
              }}>
              🚨 Panic freeze
            </button>
          )}
          <button type="button" className={btnGhost} disabled={busy || !dangerPw}
            onClick={() => {
              if (!window.confirm('Deactivate your account? You can reactivate later with your email/username and password.')) return
              void run(async () => {
                const r = await post<{ message: string }>('/api/security/deactivate', { password: dangerPw, totpCode: freezeCode })
                toast(r.message, 'info')
                window.setTimeout(() => window.location.reload(), 1200)
              })
            }}>
            Deactivate account
          </button>
        </div>
      </Section>
    </div>
  )
}
