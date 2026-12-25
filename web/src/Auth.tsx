import { useCallback, useEffect, useRef, useState } from 'react'
import { act, api, btn, input, type ApiError } from './ui'
import { LanguageToggle, useI18n } from './i18n'
import { ProviderIcon } from './oauthIcons'
import { loginWithPasskey, passkeysSupported } from './passkey'
import { funnelProps, track } from './analytics'

export type AuthUser = {
  id: number; email?: string; emailVerified?: boolean; name: string; username: string
  bio: string; location: string; status: string; avatarUrl: string; online: boolean
  isAdmin: boolean; friendStatus?: string; followers: number; following: number; isFollowing: boolean
}

const label = 'block text-left text-sm font-semibold text-slate-600 dark:text-slate-300'

function passwordScore(pw: string): { score: number; text: string } {
  let score = 0
  if (pw.length >= 8) score++
  if (pw.length >= 12) score++
  if (/[a-z]/.test(pw) && /[A-Z]/.test(pw)) score++
  if (/\d/.test(pw)) score++
  if (/[^A-Za-z0-9]/.test(pw)) score++
  return { score, text: ['Too weak', 'Weak', 'Okay', 'Good', 'Strong', 'Excellent'][score] }
}

function Captcha({ value, onChange, onToken, reloadKey, purpose, identifier, emailCode, onEmailCode }: {
  value: string; onChange: (v: string) => void; onToken: (t: string) => void; reloadKey: number
  /** Accessible alternative: a 6-digit code emailed instead of the
   *  visual maths question (screen readers cannot solve the picture,
   *  and the question is never exposed as machine-readable text). */
  purpose: 'signup' | 'login' | 'forgot'; identifier: string
  emailCode: string; onEmailCode: (v: string) => void
}) {
  const [image, setImage] = useState('')
  const [useEmail, setUseEmail] = useState(false)
  const [emailStatus, setEmailStatus] = useState('')
  const [sending, setSending] = useState(false)
  const load = useCallback(async () => {
    try {
      const c = await api<{ token: string; image: string }>('/api/auth/captcha')
      onToken(c.token)
      setImage(c.image)
      onChange('')
    } catch { /* keep previous challenge */ }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => { load() }, [load, reloadKey])
  const sendCode = async () => {
    if (!identifier.trim()) {
      setEmailStatus(purpose === 'signup'
        ? 'Enter your email address above first, then request a code.'
        : 'Enter your email or username above first, then request a code.')
      return
    }
    setSending(true)
    try {
      const r = await api<{ message: string }>('/api/auth/captcha/email-code', {
        method: 'POST', body: JSON.stringify({ purpose, identifier: identifier.trim() }),
      })
      setEmailStatus(r.message)
    } catch (e) {
      setEmailStatus(e instanceof Error ? e.message : 'Could not send a code — please try again.')
    } finally { setSending(false) }
  }
  return (
    <div className="rounded-2xl border border-slate-200 bg-slate-50 p-3 dark:border-slate-700 dark:bg-slate-800/60">
      {!useEmail ? (
        <>
          <label className={label} htmlFor="captcha-answer">Security check — solve the maths question</label>
          <div className="mt-2 flex flex-col items-stretch gap-2 min-[420px]:flex-row min-[420px]:items-center">
            {image
              ? <img src={image} alt="Maths security question. If you cannot see it, use the email code option below." width={220} height={64} decoding="async" className="h-auto w-full max-w-[220px] rounded-xl border border-amber-200" />
              : <span className="grid h-16 w-full max-w-[220px] place-items-center rounded-xl bg-amber-50 text-sm text-slate-500">Loading…</span>}
            <button type="button" onClick={load} aria-label="New security question"
              className="min-h-11 shrink-0 self-start rounded-full border border-slate-300 px-3 py-2 text-sm font-semibold min-[420px]:self-auto dark:border-slate-600"><span aria-hidden="true">↻</span> New</button>
          </div>
          <input id="captcha-answer" inputMode="numeric" autoComplete="off" required
            value={value} onChange={(e) => onChange(e.target.value)} placeholder="Your answer" className={`${input} mt-2`} />
          <button type="button" onClick={() => { setUseEmail(true); setEmailStatus('') }}
            className="mt-2 min-h-11 text-left text-sm font-semibold text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">
            Can’t see the question? Email me a code instead
          </button>
        </>
      ) : (
        <>
          <label className={label} htmlFor="captcha-email-code">Security check — enter the 6-digit code we email you</label>
          <p className="mt-1 text-left text-xs text-slate-500">
            We email the code to {purpose === 'signup' ? 'the email address above' : 'the email address on your account'}. It expires in 10 minutes.
          </p>
          <div className="mt-2 flex flex-wrap gap-2">
            <button type="button" onClick={sendCode} disabled={sending}
              className="min-h-11 rounded-full border border-slate-300 px-4 py-2 text-sm font-semibold disabled:opacity-50 dark:border-slate-600">
              {sending ? 'Sending…' : 'Email me a code'}
            </button>
            <button type="button" onClick={() => { setUseEmail(false); onEmailCode('') }}
              className="min-h-11 rounded-full px-3 py-2 text-sm font-semibold text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">
              Use the picture question instead
            </button>
          </div>
          {emailStatus && <p role="status" className="mt-2 text-left text-sm font-semibold text-slate-600 dark:text-slate-300">{emailStatus}</p>}
          <input id="captcha-email-code" inputMode="numeric" autoComplete="one-time-code" required
            pattern="[0-9]{6}" maxLength={6}
            value={emailCode} onChange={(e) => onEmailCode(e.target.value.replace(/[^0-9]/g, ''))}
            placeholder="6-digit code" className={`${input} mt-2`} />
        </>
      )}
    </div>
  )
}

function PasswordField({ id, labelText, value, onChange, autoComplete, hint }: {
  id: string; labelText: string; value: string; onChange: (v: string) => void; autoComplete: string; hint?: string
}) {
  const { t } = useI18n()
  const [show, setShow] = useState(false)
  return (
    <div>
      <label className={label} htmlFor={id}>{labelText}</label>
      <div className="relative mt-1">
        <input id={id} type={show ? 'text' : 'password'} autoComplete={autoComplete} required value={value}
          onChange={(e) => onChange(e.target.value)} className={`${input} pr-16`} />
        <button type="button" onClick={() => setShow(!show)} aria-label={show ? `Hide ${labelText.toLowerCase()}` : `Show ${labelText.toLowerCase()}`}
          className="absolute right-3 top-1/2 -translate-y-1/2 text-sm font-semibold text-slate-500">
          {show ? t('auth.hide') : t('auth.show')}
        </button>
      </div>
      {hint && <p className="mt-1 text-left text-xs text-slate-500">{hint}</p>}
    </div>
  )
}

type Mode = 'login' | 'signup' | 'forgot' | 'reset'

const REFERRAL_STORAGE_KEY = 'kudicircle:referralCode'

/** Referral code from ?ref=CODE, persisted in sessionStorage so it
 *  survives landing -> signup navigation (and mode switches) in this tab. */
/** Accept a bare code or a pasted referral link (…?ref=CODE). */
function normalizeReferralCode(value: string): string {
  const trimmed = value.trim().slice(0, 512)
  const fromLink = trimmed.match(/[?&]ref=([^&#\s]+)/)?.[1]
  if (fromLink) {
    try { return decodeURIComponent(fromLink).trim().slice(0, 64) } catch { return fromLink.slice(0, 64) }
  }
  return trimmed.replace(/\s+/g, '').slice(0, 64)
}

function initialReferralCode(): string {
  try {
    const fromUrl = new URLSearchParams(window.location.search).get('ref')?.trim().slice(0, 64) ?? ''
    if (fromUrl) {
      window.sessionStorage.setItem(REFERRAL_STORAGE_KEY, fromUrl)
      return fromUrl
    }
    return window.sessionStorage.getItem(REFERRAL_STORAGE_KEY) ?? ''
  } catch {
    return ''
  }
}


// --- Social sign-in (Google / GitHub / Facebook / X) ---
// Buttons render only for providers the owner has configured server-side
// (GET /api/auth/oauth/providers). The flow itself is a full-page
// redirect to /api/auth/oauth/{provider}/start; no secrets in the browser.

export type OAuthProviderInfo = { provider: string; label: string; enabled: boolean }


export function useOAuthProviders(): OAuthProviderInfo[] {
  const [providers, setProviders] = useState<OAuthProviderInfo[]>([])
  useEffect(() => {
    api<{ providers: OAuthProviderInfo[] }>('/api/auth/oauth/providers')
      .then((r) => setProviders(r.providers.filter((p) => p.enabled)))
      .catch(() => setProviders([]))
  }, [])
  return providers
}

export function SocialButtons({ referralCode }: { referralCode?: string }) {
  const providers = useOAuthProviders()
  if (providers.length === 0) return null
  return (
    <div className="mt-6">
      <div className="flex items-center gap-3" aria-hidden="true">
        <span className="h-px flex-1 bg-slate-200 dark:bg-slate-700" />
        <span className="text-xs font-semibold text-slate-500">or continue with</span>
        <span className="h-px flex-1 bg-slate-200 dark:bg-slate-700" />
      </div>
      <div className="mt-4 grid gap-2">
        {providers.map((p) => (
          <a key={p.provider}
            href={`/api/auth/oauth/${p.provider}/start${referralCode ? `?ref=${encodeURIComponent(referralCode)}` : ''}`}
            className="flex min-h-11 items-center justify-center gap-3 rounded-full border border-slate-300 bg-white px-4 py-2.5 font-semibold text-slate-800 transition hover:bg-slate-50 active:scale-[0.98] dark:border-slate-600 dark:bg-slate-800 dark:text-slate-100 dark:hover:bg-slate-700">
            <ProviderIcon provider={p.provider} />
            Continue with {p.label}
          </a>
        ))}
      </div>
      <p className="mt-3 text-center text-xs text-slate-500">
        No password needed. We only receive your name, email and profile photo from the provider.
      </p>
    </div>
  )
}

const OAUTH_ERRORS: Record<string, string> = {
  cancelled: 'Social sign-in was cancelled. You can try again or use your email and password.',
  not_configured: 'That sign-in option is not set up yet. Please use your email and password.',
  unknown_provider: 'That sign-in option is not available.',
  bad_state: 'That sign-in link expired or was already used. Please try again.',
  provider_failed: 'The provider could not confirm your account. Please try again.',
  account_exists_link: 'An account with that email already exists. Sign in with your password first, then link this account in Settings → Security → Connected accounts.',
  already_linked_other: 'That social account is already linked to a different KudiCircle account.',
  provider_already_linked: 'You already linked a different account from that provider. Unlink it first in Settings → Security.',
  link_needs_login: 'Sign in first, then link the account from Settings → Security.',
  banned: 'This account is banned.',
  deactivated: 'This account is deactivated. Sign in with your password to reactivate it.',
  rate_limited: 'Too many attempts. Please wait a few minutes and try again.',
  server: 'Something went wrong on our side. Please try again.',
}

export function AuthScreen({ onAuthed, initialMode = 'login', onModeChange }: {
  onAuthed: (user: AuthUser) => void
  /** Landing-page CTA / deep-link target. A ?reset= / ?verify= link still wins over this. */
  initialMode?: 'login' | 'signup' | 'forgot'
  /** Keeps the URL (/login, /signup) in sync when the mode switches. */
  onModeChange?: (mode: 'login' | 'signup' | 'forgot') => void
}) {
  const { t, lang } = useI18n()
  const params = new URLSearchParams(window.location.search)
  const resetToken = params.get('reset') ?? ''
  const verifyToken = params.get('verify') ?? ''
  const oauthError = params.get('oauthError') ?? ''
  const oauth2fa = params.get('oauth2fa') === '1'
  const [mode, setMode] = useState<Mode>(resetToken ? 'reset' : initialMode)
  // Back/forward between /login and /signup changes initialMode from
  // the parent; follow it (without remounting and losing typed fields).
  const prevInitialMode = useRef(initialMode)
  useEffect(() => {
    if (prevInitialMode.current !== initialMode) {
      prevInitialMode.current = initialMode
      setMode((m) => (m === 'reset' ? m : initialMode))
    }
  }, [initialMode])
  const [name, setName] = useState('')
  const [username, setUsername] = useState('')
  const [usernameState, setUsernameState] = useState('')
  const [identifier, setIdentifier] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [remember, setRemember] = useState(false) // opt-in only, never pre-checked
  const [captcha, setCaptcha] = useState('')
  const [captchaEmailCode, setCaptchaEmailCode] = useState('')
  const [captchaToken, setCaptchaToken] = useState('')
  const [captchaReload, setCaptchaReload] = useState(0)
  const [needCaptcha, setNeedCaptcha] = useState(false)
  const [need2fa, setNeed2fa] = useState(false)
  const [deactivated, setDeactivated] = useState(false)
  const [twoFactorCode, setTwoFactorCode] = useState('')
  const [error, setError] = useState(oauthError ? (OAUTH_ERRORS[oauthError] ?? OAUTH_ERRORS.server) : '')
  const [oauthCode, setOauthCode] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [honeypot, setHoneypot] = useState('')
  const [referralCode, setReferralCode] = useState(initialReferralCode)
  const updateReferralCode = (value: string) => {
    const code = normalizeReferralCode(value)
    setReferralCode(code)
    try {
      if (code) window.sessionStorage.setItem(REFERRAL_STORAGE_KEY, code)
      else window.sessionStorage.removeItem(REFERRAL_STORAGE_KEY)
    } catch { /* private mode */ }
  }
  const formStartedAt = useRef(Date.now())

  const switchMode = (m: Mode) => {
    setMode(m); setError(''); setNotice(''); setDeactivated(false); formStartedAt.current = Date.now()
    setCaptchaReload((n) => n + 1); setCaptchaEmailCode('')
    if (m !== 'reset') onModeChange?.(m)
  }

  // Distinct document title per auth view (deep links + tabs + SRs).
  useEffect(() => {
    const heading = mode === 'login' ? t('auth.loginHeading')
      : mode === 'signup' ? t('auth.signupHeading')
      : mode === 'forgot' ? t('auth.forgotHeading') : t('auth.resetHeading')
    document.title = `${heading} · KudiCircle`
  }, [mode, t])

  useEffect(() => {
    if (!verifyToken) return
    api('/api/auth/verify-email', { method: 'POST', body: JSON.stringify({ token: verifyToken }) })
      .then(() => { track('verify_complete', { lang }); setNotice('Email verified — you can sign in now.') })
      .catch((e) => setError(e instanceof Error ? e.message : 'Verification failed'))
    window.history.replaceState({}, '', window.location.pathname)
  }, [verifyToken])

  useEffect(() => {
    if (mode !== 'signup' || !username.trim()) { setUsernameState(''); return }
    const t = setTimeout(async () => {
      try {
        const r = await api<{ available: boolean; reason?: string }>(
          `/api/auth/username-available?username=${encodeURIComponent(username.trim())}`)
        setUsernameState(r.available ? '✓ Username available' : `✗ ${r.reason ?? 'That username is taken'}`)
      } catch { setUsernameState('') }
    }, 400)
    return () => clearTimeout(t)
  }, [username, mode])

  const botFields = () => ({
    captchaToken,
    captchaAnswer: captcha.trim(),
    captchaEmailCode: captchaEmailCode.trim(),
    website: honeypot,
    formStartedAt: formStartedAt.current,
  })

  function handleAuthError(err: unknown) {
    const e2 = err as ApiError
    setNotice('')
    setError(e2.message || 'Something went wrong')
    if (e2.deactivated) setDeactivated(true)
    if (e2.twoFactorRequired) setNeed2fa(true)
    if (e2.captchaRequired) {
      setNeedCaptcha(true)
      setCaptchaReload((n) => n + 1)
    }
  }

  async function attemptLogin() {
    const user = await api<AuthUser>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({
        identifier: identifier.trim(), password, rememberMe: remember,
        captchaToken, captchaAnswer: captcha.trim(), captchaEmailCode: captchaEmailCode.trim(), website: honeypot, twoFactorCode: twoFactorCode.trim(),
      }),
    })
    onAuthed(user)
  }

  // Deactivated account: reactivate with the credentials already typed,
  // then sign straight in (2FA/captcha, if required, surface as usual).
  async function reactivate() {
    setError(''); setNotice(''); setBusy(true)
    try {
      await api('/api/security/reactivate', {
        method: 'POST',
        body: JSON.stringify({
          identifier: identifier.trim(), password,
          twoFactorCode: twoFactorCode.trim(),
          captchaToken, captchaAnswer: captcha.trim(), captchaEmailCode: captchaEmailCode.trim(), website: honeypot,
        }),
      })
      setDeactivated(false)
      setNotice('Account reactivated — signing you in…')
      await attemptLogin()
    } catch (err) {
      handleAuthError(err)
    } finally {
      setBusy(false)
    }
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setError(''); setNotice(''); setBusy(true)
    try {
      if (mode === 'signup') {
        track('signup_start', { method: 'email', ...funnelProps(lang) })
        if (password !== confirm) throw new Error('Passwords do not match')
        const user = await api<AuthUser>('/api/auth/signup', {
          method: 'POST',
          body: JSON.stringify({
            name: name.trim(), username: username.trim(), email: email.trim(),
            password, confirmPassword: confirm, rememberMe: remember,
            ...(referralCode.trim() ? { referralCode: referralCode.trim() } : {}), ...botFields(),
          }),
        })
        track('signup_complete', { method: 'email', ...funnelProps(lang) })
        try { window.sessionStorage.removeItem(REFERRAL_STORAGE_KEY) } catch { /* private mode */ }
        setReferralCode('')
        onAuthed(user)
      } else if (mode === 'login') {
        await attemptLogin()
      } else if (mode === 'forgot') {
        const r = await api<{ message: string }>('/api/auth/forgot-password', {
          method: 'POST',
          body: JSON.stringify({ identifier: identifier.trim(), ...botFields() }),
        })
        setNotice(r.message)
        setCaptchaReload((n) => n + 1)
      } else {
        if (password !== confirm) throw new Error('Passwords do not match')
        const r = await api<{ message: string }>('/api/auth/reset-password', {
          method: 'POST',
          body: JSON.stringify({ token: resetToken, password, confirmPassword: confirm }),
        })
        window.history.replaceState({}, '', window.location.pathname)
        setNotice(r.message)
        setMode('login')
      }
    } catch (err) {
      handleAuthError(err)
    } finally {
      setBusy(false)
    }
  }

  const strength = passwordScore(password)
  const showCaptcha = mode === 'signup' || mode === 'forgot' || (mode === 'login' && needCaptcha)

  return (
    <main className="grid min-h-dvh place-items-center overflow-x-clip bg-slate-50 px-4 pt-8 pb-28 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <div className="w-full max-w-md rounded-3xl border border-slate-200 bg-white p-6 shadow-sm sm:p-8 dark:border-slate-800 dark:bg-slate-900">
        <div className="flex items-start justify-between gap-3">
          <p className="text-4xl" aria-hidden="true">◉</p>
          <LanguageToggle compact />
        </div>
        <p className="mt-3 text-lg font-extrabold tracking-tight text-slate-900 dark:text-white">KudiCircle</p>
        <h1 className="mt-1 text-3xl font-extrabold text-slate-900 dark:text-white">
          {mode === 'login' && t('auth.loginHeading')}
          {mode === 'signup' && t('auth.signupHeading')}
          {mode === 'forgot' && t('auth.forgotHeading')}
          {mode === 'reset' && t('auth.resetHeading')}
        </h1>
        <p className="mt-1 text-xs font-semibold text-slate-500 dark:text-slate-400">
          by{' '}
          <a href="https://mercurealtechsolutions.gt.tc" target="_blank" rel="noreferrer"
            className="text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">
            MercuReal Tech Solutions
          </a>
        </p>
        <p className="mt-2 text-sm">
          {mode === 'login' && t('auth.welcomeBack')}
          {mode === 'signup' && t('auth.createIntro')}
          {mode === 'forgot' && t('auth.forgotIntro')}
          {mode === 'reset' && t('auth.resetIntro')}
        </p>
        {error && <p role="alert" className="mt-4 rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-600 dark:bg-red-950">{error}</p>}
        {notice && <p role="status" className="mt-4 rounded-2xl bg-green-50 px-4 py-3 text-sm font-semibold text-green-700 dark:bg-green-950 dark:text-green-300">{notice}</p>}
        {deactivated && mode === 'login' && (
          <div role="alert" className="mt-4 rounded-2xl bg-amber-50 px-4 py-3 text-left text-sm dark:bg-amber-950">
            <p className="font-semibold text-amber-800 dark:text-amber-200">
              This account is deactivated. Reactivate it with the email/username and password above, then sign in.
            </p>
            <button type="button" disabled={busy || !identifier.trim() || !password} onClick={reactivate}
              className={`${btn} mt-3 w-full`}>
              {busy ? 'Please wait…' : 'Reactivate my account'}
            </button>
          </div>
        )}
        {mode === 'signup' && referralCode && (
          <p role="status" className="mt-4 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
            {lang === 'ha' ? `🎁 An saka code na gayyata: ${referralCode} — kai da mai gayyatarka za ku samu credit idan ka yi aiki na gaske (misali contract na farko). .` : `🎁 Referral code applied: ${referralCode} — you and your inviter can each earn credit when you do real business (for example, your first completed contract). .`}
          </p>
        )}

        {oauth2fa && (
          <form className="mt-6 space-y-3" onSubmit={async (e) => {
            e.preventDefault(); setError(''); setBusy(true)
            try {
              await api('/api/auth/oauth/2fa', { method: 'POST', body: JSON.stringify({ code: oauthCode.trim() }) })
              const user = await api<AuthUser>('/api/me')
              window.history.replaceState({}, '', window.location.pathname)
              onAuthed(user)
            } catch (err) {
              setError(err instanceof Error ? err.message : 'That code was not correct')
            } finally { setBusy(false) }
          }}>
            <p className="text-sm font-semibold">One more step — enter the 6-digit code from your authenticator app (or a recovery code) to finish signing in.</p>
            <label className={label} htmlFor="oauth-two-factor-code">Authenticator code</label>
            <input id="oauth-two-factor-code" inputMode="numeric" autoComplete="one-time-code" required
              value={oauthCode} onChange={(e) => setOauthCode(e.target.value)} placeholder="6-digit code" className={`${input} w-full max-w-64`} />
            <button type="submit" disabled={busy}
              className="w-full rounded-full bg-amber-700 py-3.5 font-bold text-white transition enabled:hover:bg-amber-600 active:scale-[0.98] disabled:opacity-50">
              {busy ? t('auth.pleaseWait') : 'Verify and sign in'}
            </button>
          </form>
        )}

        <form onSubmit={submit} className="mt-6 space-y-3" noValidate={false}>
          {/* honeypot: hidden from humans, bots fill it */}
          <input aria-hidden="true" tabIndex={-1} autoComplete="off" value={honeypot}
            readOnly onFocus={(e) => { e.currentTarget.readOnly = false }}
            onChange={(e) => setHoneypot(e.target.value)} name="kc_field_9f3"
            data-lpignore="true" data-1p-ignore="true" data-form-type="other"
            className="absolute -left-[9999px] h-0 w-0 opacity-0" />
          {mode === 'signup' && (
            <>
              <div>
                <label className={label} htmlFor="name">{t('auth.yourName')}</label>
                <input id="name" autoComplete="name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="e.g. Ahmad Nasir Sadiq" className={`${input} mt-1`} />
              </div>
              <div>
                <label className={label} htmlFor="username">{t('auth.username')}</label>
                <input id="username" autoComplete="username" required value={username}
                  onChange={(e) => setUsername(e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, ''))}
                  placeholder="e.g. ahmad_dev" className={`${input} mt-1`} />
                <p className="mt-1 text-left text-xs text-slate-500">
                  3–30 lowercase letters, numbers, underscores. {usernameState && <span className="font-semibold">{usernameState}</span>}
                </p>
              </div>
              <div>
                <label className={label} htmlFor="email">{t('auth.email')}</label>
                <input id="email" type="email" autoComplete="email" required value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" className={`${input} mt-1`} />
              </div>
              <div>
                <label className={label} htmlFor="referral-code">
                  {lang === 'ha' ? 'Code na gayyata (idan akwai)' : 'Referral code (optional)'}
                </label>
                <input id="referral-code" autoComplete="off" autoCapitalize="none" autoCorrect="off"
                  spellCheck={false} maxLength={512} value={referralCode}
                  onChange={(e) => updateReferralCode(e.target.value)}
                  placeholder={lang === 'ha' ? 'Saka code ko link ɗin gayyata' : 'Enter a code or paste a referral link'}
                  aria-describedby="referral-code-hint" className={`${input} mt-1`} />
                <p id="referral-code-hint" className="mt-1 text-left text-xs text-slate-500">
                  {lang === 'ha'
                    ? 'Idan wani ya gayyace ka, saka code ɗinsa a nan. Ana tabbatar da mai gayyata lokacin rajista — ba za a iya ƙara shi daga baya ba.'
                    : 'Invited by someone? Enter their code here. Your referrer is fixed at signup and cannot be added later.'}
                </p>
              </div>
            </>
          )}
          {(mode === 'login' || mode === 'forgot') && (
            <div>
              <label className={label} htmlFor="identifier">{t('auth.emailOrUsername')}</label>
              <input id="identifier" autoComplete="username" required value={identifier}
                onChange={(e) => { setIdentifier(e.target.value); setDeactivated(false) }} placeholder="you@example.com or ahmad_dev" className={`${input} mt-1`} />
            </div>
          )}
          {mode !== 'forgot' && (
            <PasswordField id="password" labelText={mode === 'reset' ? t('auth.newPassword') : t('auth.password')}
              value={password} onChange={setPassword}
              autoComplete={mode === 'login' ? 'current-password' : 'new-password'}
              hint={mode === 'login' ? undefined : t('auth.passwordHint')} />
          )}
          {(mode === 'signup' || mode === 'reset') && (
            <>
              <div aria-hidden="true" className="flex items-center gap-2">
                <div className="h-2 flex-1 overflow-hidden rounded-full bg-slate-200 dark:bg-slate-700">
                  <div className={`h-full transition-all ${strength.score <= 1 ? 'bg-red-500' : strength.score <= 3 ? 'bg-amber-500' : 'bg-green-500'}`}
                    style={{ width: `${(strength.score / 5) * 100}%` }} />
                </div>
                <span className="text-xs font-semibold text-slate-500">{password ? strength.text : ''}</span>
              </div>
              <PasswordField id="confirm" labelText={t('auth.confirmPassword')} value={confirm} onChange={setConfirm} autoComplete="new-password" />
              {confirm && confirm !== password && <p className="text-left text-xs font-semibold text-red-600">Passwords do not match</p>}
            </>
          )}
          {showCaptcha && (
            <Captcha value={captcha} onChange={setCaptcha} onToken={setCaptchaToken} reloadKey={captchaReload}
              purpose={mode === 'forgot' ? 'forgot' : mode === 'signup' ? 'signup' : 'login'} identifier={mode === 'signup' ? email : identifier}
              emailCode={captchaEmailCode} onEmailCode={setCaptchaEmailCode} />
          )}
          {mode === 'login' && need2fa && (
            <div>
              <label className={label} htmlFor="two-factor-code">Authenticator code</label>
              <input id="two-factor-code" inputMode="numeric" autoComplete="one-time-code" required value={twoFactorCode}
                onChange={(e) => setTwoFactorCode(e.target.value)} placeholder="6-digit code or recovery code" className={`${input} mt-1 w-full max-w-64`} />
            </div>
          )}
          {(mode === 'login' || mode === 'signup') && (
            <label className="flex items-center gap-2 text-sm font-medium">
              <input type="checkbox" checked={remember} onChange={(e) => setRemember(e.target.checked)}
                className="h-4 w-4 accent-amber-500" />
              {t('auth.rememberMe')}
            </label>
          )}
          <button type="submit" disabled={busy}
            className="w-full touch-manipulation rounded-full bg-amber-700 py-3.5 font-bold text-white transition [-webkit-tap-highlight-color:transparent] [touch-action:manipulation] enabled:hover:bg-amber-600 active:scale-[0.98] active:bg-amber-700 disabled:opacity-50">
            {busy ? t('auth.pleaseWait') : mode === 'signup' ? t('auth.createAccount') : mode === 'login' ? t('auth.signIn') : mode === 'forgot' ? t('auth.createResetLink') : t('auth.setNewPassword')}
          </button>
        </form>

        {mode === 'login' && !oauth2fa && passkeysSupported() && (
          <button type="button" disabled={busy}
            onClick={async () => {
              setError(''); setNotice(''); setBusy(true)
              try {
                const user = await loginWithPasskey<AuthUser>(remember)
                onAuthed(user)
              } catch (err) {
                setError(err instanceof Error ? err.message : 'Passkey sign-in did not work')
              } finally { setBusy(false) }
            }}
            className="mt-4 flex min-h-11 w-full items-center justify-center gap-3 rounded-full border border-amber-600 bg-amber-50 px-4 py-3 font-bold text-amber-800 transition hover:bg-amber-100 active:scale-[0.98] disabled:opacity-50 dark:border-amber-500 dark:bg-amber-950 dark:text-amber-200">
            <span aria-hidden="true">🔐</span> Sign in with passkey (fingerprint / face / PIN)
          </button>
        )}

        {(mode === 'login' || mode === 'signup') && !oauth2fa && <SocialButtons referralCode={referralCode} />}

        <div className="mt-4 space-y-2 text-center text-sm font-semibold text-slate-500">
          {mode === 'login' && (
            <>
              <button onClick={() => switchMode('forgot')} className="block w-full">{t('auth.forgotPassword')}</button>
              <button onClick={() => switchMode('signup')} className="block w-full">{t('auth.newHere')}</button>
            </>
          )}
          {mode === 'signup' && <button onClick={() => switchMode('login')} className="block w-full">{t('auth.alreadyHave')}</button>}
          {mode === 'reset' && <button onClick={() => switchMode('forgot')} className="block w-full">Link expired? Request a new reset link</button>}
          {(mode === 'forgot' || mode === 'reset') && <button onClick={() => switchMode('login')} className="block w-full">{t('auth.backToSignIn')}</button>}
        </div>
      </div>
    </main>
  )
}

type Session = {
  id: number; createdAt: string; lastUsedAt: string; userAgent: string
  ip: string; remember: boolean; current: boolean; expiresAt: string
}

export function SessionsCard() {
  const [sessions, setSessions] = useState<Session[]>([])
  const [message, setMessage] = useState('')
  const load = useCallback(async () => {
    try { setSessions(await api<Session[]>('/api/auth/sessions')) } catch { setSessions([]) }
  }, [])
  useEffect(() => { load() }, [load])
  return (
    <div className="mt-6 border-t border-slate-200 pt-4 dark:border-slate-800">
      <h2 className="font-extrabold text-slate-900 dark:text-white">Signed-in devices</h2>
      {message && <p className="mt-2 text-sm font-semibold text-green-700">{message}</p>}
      <ul className="mt-3 space-y-2 text-sm">
        {sessions.map((s) => (
          <li key={s.id} className="flex flex-wrap items-center gap-2 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
            <span className="min-w-0 flex-1">
              <span className="block truncate font-semibold">{s.userAgent || 'Unknown device'}{s.current && ' · this device'}</span>
              <span className="block text-xs text-slate-500">
                {s.ip && `${s.ip} · `}signed in {s.createdAt || '—'} UTC · expires {s.expiresAt} UTC{s.remember ? ' · remembered' : ''}
              </span>
            </span>
            {!s.current && (
              <button className="rounded-full bg-red-100 px-3 py-1 text-xs font-bold text-red-600 dark:bg-red-950"
                onClick={() => void act(async () => { await api(`/api/auth/sessions/${s.id}`, { method: 'DELETE' }); setMessage('Device signed out.'); await load() }, 'Could not sign out that device')}>
                Sign out
              </button>
            )}
          </li>
        ))}
        {sessions.length === 0 && <li className="text-slate-500">No active sessions found.</li>}
      </ul>
      {sessions.length > 1 && (
        <button className="mt-3 rounded-full border border-slate-300 px-4 py-1.5 text-sm font-semibold dark:border-slate-700"
          onClick={() => void act(async () => { await api('/api/auth/logout-all?keepCurrent=1', { method: 'POST' }); setMessage('All other devices signed out.'); await load() }, 'Could not sign out other devices')}>
          Sign out all other devices
        </button>
      )}
    </div>
  )
}
