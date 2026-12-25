import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { UNAUTHORIZED_EVENT, ViewSkeleton, api, btn, btnDanger, btnGhost, card, chip, input, responsiveImg, toast } from './ui'
import { LanguageToggle, useI18n } from './i18n'
import type { MePatch } from './Profile'
import { track } from './analytics'

// Professional Profile Settings page (/settings/profile).
//
// Every control here persists through a real API:
//   GET  /api/users/{id}/profile   load own profile
//   PATCH /api/me/profile          name/username/headline/status/bio/
//                                  location/website/pronouns/work/
//                                  education/skills/languages/
//                                  socialLinks/privacy (partial-safe)
//   POST|DELETE /api/me/avatar, /api/me/cover
//   POST /api/auth/resend-verification
//   GET  /api/telegram/status, POST /api/telegram/notifications
// Language uses the shared LanguageToggle (localStorage + PUT
// /api/me/language). Notification categories + 2FA/passkey/password/
// deactivate live in their existing centres; this page links to them
// instead of duplicating (or faking) those flows. Log out lives ONLY
// in the Danger zone below, behind a confirmation dialog — the header
// profile icon opens this page and never signs anyone out.

export type SettingsMe = {
  id: number; name: string; username: string; avatarUrl: string
  email?: string; emailVerified?: boolean
}

type PrivacyLevel = 'public' | 'friends' | 'only_me'
const PRIVACY_SECTIONS = [
  ['about', 'About'], ['links', 'Links'], ['skills', 'Skills & languages'],
  ['work', 'Work & education'], ['media', 'Media'],
  ['services', 'Services & jobs'], ['wall', 'Wall'],
] as const
const SOCIALS = [
  ['x', 'X (Twitter)'], ['instagram', 'Instagram'], ['linkedin', 'LinkedIn'],
  ['github', 'GitHub'], ['facebook', 'Facebook'], ['youtube', 'YouTube'],
  ['tiktok', 'TikTok'], ['whatsapp', 'WhatsApp'],
] as const

type Form = {
  name: string; username: string; headline: string; status: string
  bio: string; location: string; website: string; pronouns: string
  work: string; education: string; skills: string; languages: string
  socialLinks: Record<string, string>
  privacy: Record<string, PrivacyLevel>
}

type Loaded = {
  form: Form; avatarUrl: string; coverUrl: string
  emailVerified: boolean; completion: number | null
}

const str = (v: unknown) => (typeof v === 'string' ? v : '')
const strArr = (v: unknown) => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [])

function unwrap(data: unknown): Record<string, unknown> {
  if (!data || typeof data !== 'object') return {}
  const o = data as Record<string, unknown>
  for (const k of ['profile', 'user', 'me']) {
    const inner = o[k]
    if (inner && typeof inner === 'object') return inner as Record<string, unknown>
  }
  return o
}

function toLoaded(raw: Record<string, unknown>, me: SettingsMe): Loaded {
  const privacyRaw = (raw.privacy && typeof raw.privacy === 'object')
    ? raw.privacy as Record<string, unknown> : {}
  const socialRaw = (raw.socialLinks && typeof raw.socialLinks === 'object')
    ? raw.socialLinks as Record<string, unknown> : {}
  const completion = raw.completion && typeof raw.completion === 'object'
    ? Number((raw.completion as Record<string, unknown>).percent) : NaN
  return {
    avatarUrl: str(raw.avatarUrl) || me.avatarUrl || '',
    coverUrl: str(raw.coverUrl),
    emailVerified: raw.emailVerified === true || me.emailVerified === true,
    completion: Number.isFinite(completion) ? completion : null,
    form: {
      name: str(raw.name) || me.name,
      username: str(raw.username) || me.username,
      headline: str(raw.headline), status: str(raw.status),
      bio: str(raw.bio), location: str(raw.location),
      website: str(raw.website), pronouns: str(raw.pronouns),
      work: str(raw.work), education: str(raw.education),
      skills: strArr(raw.skills).join(', '),
      languages: strArr(raw.languages).join(', '),
      socialLinks: Object.fromEntries(SOCIALS.map(([k]) => [k, str(socialRaw[k])])),
      privacy: Object.fromEntries(PRIVACY_SECTIONS.map(([k]) => [
        k, (['public', 'friends', 'only_me'].includes(str(privacyRaw[k]))
          ? str(privacyRaw[k]) : 'public') as PrivacyLevel,
      ])),
    },
  }
}

async function uploadImage(path: string, file: File): Promise<Record<string, unknown>> {
  const form = new FormData()
  form.append('image', file)
  let res: Response
  try {
    res = await fetch(path, {
      method: 'POST', body: form, credentials: 'same-origin',
      signal: AbortSignal.timeout(30000),
    })
  } catch {
    throw new Error('Upload timed out — check your connection and try again')
  }
  const data = (await res.json().catch(() => ({}))) as Record<string, unknown>
  if (!res.ok) {
    if (res.status === 401) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT))
    throw new Error(str(data.error) || 'Upload failed')
  }
  return data
}

function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <label className="block text-sm font-semibold text-slate-700 dark:text-slate-200">
      {label}
      {children}
      {hint && <span className="mt-1 block text-xs font-normal text-slate-500">{hint}</span>}
    </label>
  )
}

function Section({ title, hint, children }: { title: string; hint?: string; children: ReactNode }) {
  return (
    <section className={card} aria-label={title}>
      <h2 className="text-base font-extrabold text-slate-900 dark:text-white">{title}</h2>
      {hint && <p className="mt-0.5 text-sm text-slate-500">{hint}</p>}
      <div className="mt-4 space-y-4">{children}</div>
    </section>
  )
}

type TelegramStatus = {
  enabled: boolean; botUsername: string; linked: boolean
  tgUsername?: string; notificationsEnabled?: boolean
}

export default function ProfileSettingsPage({ me, onMeUpdated, onViewProfile, onOpenSecurity, onOpenNotifications, onLogout }: {
  me: SettingsMe
  onMeUpdated: (patch: MePatch) => void
  onViewProfile: () => void
  onOpenSecurity: () => void
  onOpenNotifications: () => void
  onLogout: () => Promise<void>
}) {
  const { lang } = useI18n()
  const ha = lang === 'ha'
  const L = {
    title: ha ? 'Saitunan bayani' : 'Profile settings',
    sub: ha
      ? 'Gyara yadda mutane ke ganin ka a KudiCircle. Canje-canje suna ajiyewa a asusunka.'
      : 'Control how people see you on KudiCircle. Changes save to your account.',
    viewProfile: ha ? 'Duba bayani na' : 'View my profile',
    save: ha ? 'Ajiye canje-canje' : 'Save changes',
    saving: ha ? 'Ana ajiyewa…' : 'Saving…',
    saved: ha ? 'An ajiye saitunan bayani' : 'Profile settings saved',
    unsaved: ha ? 'Kana da canje-canjen da ba a ajiye ba' : 'You have unsaved changes',
    photos: ha ? 'Hotuna' : 'Photos',
    basic: ha ? 'Bayanan asali' : 'Basic details',
    about: ha ? 'Game da kai da aiki' : 'About & work',
    links: ha ? 'Hanyoyin sadarwa' : 'Links',
    privacy: ha ? 'Sirri' : 'Privacy',
    privacyHint: ha
      ? 'Zaɓi wanda zai iya ganin kowane sashe na bayananka.'
      : 'Choose who can see each section of your profile.',
    prefs: ha ? 'Zaɓuɓɓuka' : 'Preferences',
    account: ha ? 'Asusu da tsaro' : 'Account & security',
    danger: ha ? 'Yankin haɗari' : 'Danger zone',
    signOut: ha ? 'Fita' : 'Log out',
  }

  const [loaded, setLoaded] = useState<Loaded | null>(null)
  const [form, setForm] = useState<Form | null>(null)
  const [loadError, setLoadError] = useState('')
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [imageBusy, setImageBusy] = useState('')
  const [confirmLogout, setConfirmLogout] = useState(false)
  const [loggingOut, setLoggingOut] = useState(false)
  const [telegram, setTelegram] = useState<TelegramStatus | null>(null)
  const [tgBusy, setTgBusy] = useState(false)
  const avatarRef = useRef<HTMLInputElement>(null)
  const coverRef = useRef<HTMLInputElement>(null)
  const meRef = useRef(me)
  meRef.current = me

  const load = useCallback(async () => {
    const m = meRef.current
    let raw: Record<string, unknown> | null = null
    try {
      raw = unwrap(await api<unknown>(`/api/users/${m.id}/profile`))
    } catch {
      raw = unwrap(await api<unknown>(`/api/profiles/${encodeURIComponent(m.username)}`))
    }
    const next = toLoaded(raw, m)
    setLoaded(next)
    setForm(next.form)
    return next
  }, [])

  useEffect(() => {
    let alive = true
    load().catch((e: unknown) => {
      if (alive) setLoadError(e instanceof Error ? e.message : 'Could not load your profile settings')
    })
    api<TelegramStatus>('/api/telegram/status')
      .then((s) => { if (alive) setTelegram(s) })
      .catch(() => { /* Telegram section stays hidden */ })
    return () => { alive = false }
  }, [load])

  const dirty = useMemo(
    () => !!loaded && !!form && JSON.stringify(form) !== JSON.stringify(loaded.form),
    [loaded, form],
  )

  // Unsaved-changes guard for tab close / reload. In-app navigation is
  // covered by the sticky save bar staying visible while dirty.
  useEffect(() => {
    if (!dirty) return
    const onBeforeUnload = (e: BeforeUnloadEvent) => { e.preventDefault() }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [dirty])

  const set = (patch: Partial<Form>) => setForm((f) => (f ? { ...f, ...patch } : f))

  async function save() {
    if (!form || saving) return
    const name = form.name.trim()
    const username = form.username.trim().toLowerCase().replace(/^@/, '')
    if (!name) { setError('Your name cannot be empty.'); return }
    if (!/^[a-z0-9_]{3,30}$/.test(username)) {
      setError('Username must be 3–30 lowercase letters, numbers or underscores.')
      return
    }
    let website = form.website.trim()
    if (website) {
      if (!/^https?:\/\//i.test(website)) website = `https://${website}`
      let ok = false
      try {
        const u = new URL(website)
        ok = (u.protocol === 'http:' || u.protocol === 'https:') && u.hostname.includes('.')
      } catch { ok = false }
      if (!ok) { setError('Website must be a valid address, e.g. https://example.com'); return }
    }
    setError('')
    setSaving(true)
    try {
      const split = (v: string) => v.split(',').map((s) => s.trim()).filter(Boolean)
      await api<unknown>('/api/me/profile', {
        method: 'PATCH',
        body: JSON.stringify({
          name, username,
          headline: form.headline.trim(), status: form.status.trim(),
          bio: form.bio.trim(), location: form.location.trim(), website,
          pronouns: form.pronouns.trim(), work: form.work.trim(),
          education: form.education.trim(),
          skills: split(form.skills), languages: split(form.languages),
          socialLinks: Object.fromEntries(
            SOCIALS.map(([k]) => [k, (form.socialLinks[k] ?? '').trim()]),
          ),
          privacy: form.privacy,
        }),
      })
      // Reload from the server so the page shows exactly what persisted.
      const fresh = await load()
      onMeUpdated({
        name: fresh.form.name, username: fresh.form.username,
        bio: fresh.form.bio, location: fresh.form.location,
        status: fresh.form.status, avatarUrl: fresh.avatarUrl,
      })
      track('profile_complete', { fields_filled_count: [form.headline, form.skills, form.bio, form.location].filter((v) => v && String(v).trim()).length }); toast(L.saved, 'success')
    } catch (e) {
      const message = e instanceof Error ? e.message : 'Could not save your profile settings'
      setError(message)
      toast(message, 'error')
    } finally { setSaving(false) }
  }

  async function changeImage(kind: 'avatar' | 'cover', file: File) {
    setImageBusy(kind)
    try {
      const data = unwrap(await uploadImage(`/api/me/${kind}`, file))
      const url = str(data[`${kind}Url`]) || str(data.url)
      if (url) {
        setLoaded((prev) => (prev ? { ...prev, [`${kind}Url`]: url } : prev))
        if (kind === 'avatar') onMeUpdated({ avatarUrl: url })
      } else {
        await load()
      }
      toast(kind === 'avatar' ? 'Profile photo updated' : 'Cover photo updated', 'success')
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Upload failed', 'error')
    } finally { setImageBusy('') }
  }

  async function removeImage(kind: 'avatar' | 'cover') {
    if (!window.confirm(kind === 'avatar' ? 'Remove your profile photo?' : 'Remove your cover photo?')) return
    setImageBusy(`${kind}-remove`)
    try {
      await api(`/api/me/${kind}`, { method: 'DELETE' })
      setLoaded((prev) => (prev ? { ...prev, [`${kind}Url`]: '' } : prev))
      if (kind === 'avatar') onMeUpdated({ avatarUrl: '' })
      toast(kind === 'avatar' ? 'Profile photo removed' : 'Cover photo removed', 'success')
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not remove photo', 'error')
    } finally { setImageBusy('') }
  }

  if (loadError) {
    return (
      <div className={card} role="alert">
        <h1 className="text-xl font-extrabold text-slate-900 dark:text-white">{L.title}</h1>
        <p className="mt-2 text-sm font-semibold text-red-600 dark:text-red-300">{loadError}</p>
        <button type="button" className={`${btn} mt-4 min-h-11`} onClick={() => {
          setLoadError('')
          load().catch((e: unknown) => setLoadError(e instanceof Error ? e.message : 'Could not load'))
        }}>Try again</button>
      </div>
    )
  }
  if (!loaded || !form) return <ViewSkeleton label="Loading profile settings…" />

  const openToBusiness = /open to (business|work|projects)/i.test(form.status)
  const picker = (kind: 'avatar' | 'cover', ref: React.RefObject<HTMLInputElement | null>) => (
    <input ref={ref} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
      aria-label={kind === 'avatar' ? 'Upload profile photo' : 'Upload cover photo'}
      onChange={(e) => {
        const f = e.target.files?.[0]
        e.target.value = ''
        if (f) void changeImage(kind, f)
      }} />
  )

  return (
    <div className="mx-auto grid w-full max-w-3xl gap-5">
      <header className="flex flex-wrap items-start gap-3">
        <div className="min-w-0 flex-1">
          <h1 className="text-2xl font-extrabold tracking-tight text-slate-900 dark:text-white">{L.title}</h1>
          <p className="mt-1 text-sm text-slate-500">{L.sub}</p>
          {loaded.completion !== null && (
            <p className="mt-2 text-sm font-semibold text-amber-700 dark:text-amber-300">
              Profile {loaded.completion}% complete
            </p>
          )}
        </div>
        <button type="button" className={`${btnGhost} min-h-11 shrink-0`} onClick={onViewProfile}>
          {L.viewProfile}
        </button>
      </header>

      {error && (
        <p role="alert" className="rounded-2xl border border-red-300 bg-red-50 px-4 py-3 text-sm font-semibold text-red-700 dark:border-red-800 dark:bg-red-950 dark:text-red-200">
          {error}
        </p>
      )}

      <Section title={L.photos}>
        <div className="relative h-32 overflow-hidden rounded-2xl sm:h-40">
          {loaded.coverUrl
            ? <img src={loaded.coverUrl} {...responsiveImg(loaded.coverUrl, '(max-width: 768px) 100vw, 768px')} alt="Your cover photo" className="h-full w-full object-cover" />
            : <div aria-hidden="true" className="h-full w-full bg-gradient-to-br from-amber-400 via-orange-500 to-amber-600" />}
          <div className="absolute bottom-2 right-2 flex gap-2">
            <button type="button" className={`${chip} min-h-11`} disabled={!!imageBusy}
              onClick={() => coverRef.current?.click()}>
              {imageBusy === 'cover' ? 'Uploading…' : 'Change cover'}
            </button>
            {loaded.coverUrl && (
              <button type="button" className={`${chip} min-h-11`} disabled={!!imageBusy}
                onClick={() => void removeImage('cover')}>
                {imageBusy === 'cover-remove' ? 'Removing…' : 'Remove'}
              </button>
            )}
          </div>
        </div>
        <div className="relative z-10 -mt-12 flex flex-wrap items-end gap-3 px-2">
          {loaded.avatarUrl
            ? <img src={loaded.avatarUrl} {...responsiveImg(loaded.avatarUrl, '96px', [96, 192])} alt="Your profile photo" width={96} height={96} className="h-24 w-24 rounded-full border-4 border-white object-cover dark:border-slate-900" />
            : <span aria-hidden="true" className="grid h-24 w-24 place-items-center rounded-full border-4 border-white bg-amber-100 text-3xl font-extrabold text-amber-700 dark:border-slate-900 dark:bg-amber-950">
                {(form.name || me.name).charAt(0).toUpperCase()}
              </span>}
          <div className="flex flex-wrap gap-2 pb-1">
            <button type="button" className={`${chip} min-h-11`} disabled={!!imageBusy}
              onClick={() => avatarRef.current?.click()}>
              {imageBusy === 'avatar' ? 'Uploading…' : 'Change photo'}
            </button>
            {loaded.avatarUrl && (
              <button type="button" className={`${chip} min-h-11`} disabled={!!imageBusy}
                onClick={() => void removeImage('avatar')}>
                {imageBusy === 'avatar-remove' ? 'Removing…' : 'Remove photo'}
              </button>
            )}
          </div>
        </div>
        {picker('avatar', avatarRef)}
        {picker('cover', coverRef)}
      </Section>

      <Section title={L.basic}>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={ha ? 'Suna' : 'Display name'}>
            <input aria-label="Display name" value={form.name} maxLength={80}
              onChange={(e) => set({ name: e.target.value })} className={`${input} mt-1`} />
          </Field>
          <Field label="Username"
            hint={`Profile link: /@${form.username.trim().toLowerCase().replace(/^@/, '') || 'username'} — must be unique.`}>
            <input aria-label="Username" value={form.username} maxLength={30}
              autoCapitalize="none" autoCorrect="off" spellCheck={false}
              onChange={(e) => set({ username: e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, '') })}
              className={`${input} mt-1`} />
          </Field>
          <Field label={ha ? 'Taken aiki' : 'Headline / title'}>
            <input aria-label="Headline" value={form.headline} maxLength={120}
              placeholder="e.g. Founder, KudiCircle · Web designer"
              onChange={(e) => set({ headline: e.target.value })} className={`${input} mt-1`} />
          </Field>
          <Field label={ha ? 'Matsayi' : 'Status'}>
            <input aria-label="Status" value={form.status} maxLength={100}
              placeholder="e.g. Open to Business"
              onChange={(e) => set({ status: e.target.value })} className={`${input} mt-1`} />
          </Field>
        </div>
        <label className="flex min-h-11 cursor-pointer items-center justify-between gap-3 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
          <span className="text-sm">
            <span className="font-bold text-slate-800 dark:text-slate-100">
              {ha ? 'A buɗe nake ga aiki' : 'Open to business'}
            </span>
            <span className="block text-xs text-slate-500">
              Sets your status to “Open to Business” on your profile. Saved with the button below.
            </span>
          </span>
          <input type="checkbox" role="switch" aria-label="Open to business"
            className="h-6 w-6 shrink-0 accent-orange-500" checked={openToBusiness}
            onChange={(e) => set({ status: e.target.checked ? 'Open to Business' : '' })} />
        </label>
        <Field label="Bio">
          <textarea aria-label="Bio" value={form.bio} rows={4} maxLength={500}
            placeholder="Tell people who you are and what you do…"
            onChange={(e) => set({ bio: e.target.value })}
            className="mt-1 w-full resize-none rounded-2xl border border-slate-300 p-4 text-base outline-none focus:border-amber-500 sm:text-sm dark:border-slate-700 dark:bg-slate-800" />
          <span className="mt-1 block text-right text-xs font-normal text-slate-400">{form.bio.length}/500</span>
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={ha ? 'Wuri' : 'Location'}>
            <input aria-label="Location" value={form.location} maxLength={120}
              placeholder="e.g. Kano, Nigeria"
              onChange={(e) => set({ location: e.target.value })} className={`${input} mt-1`} />
          </Field>
          <Field label="Website">
            <input aria-label="Website" value={form.website} inputMode="url"
              autoCapitalize="none" autoCorrect="off" spellCheck={false}
              placeholder="https://example.com"
              onChange={(e) => set({ website: e.target.value })} className={`${input} mt-1`} />
          </Field>
        </div>
      </Section>

      <Section title={L.about}>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={ha ? 'Aiki' : 'Work'}>
            <input aria-label="Work" value={form.work} maxLength={160}
              placeholder="e.g. Founder at MercuReal Tech Solutions"
              onChange={(e) => set({ work: e.target.value })} className={`${input} mt-1`} />
          </Field>
          <Field label={ha ? 'Ilimi' : 'Education'}>
            <input aria-label="Education" value={form.education} maxLength={160}
              onChange={(e) => set({ education: e.target.value })} className={`${input} mt-1`} />
          </Field>
          <Field label={ha ? 'Ƙwarewa' : 'Skills'} hint="Separate with commas.">
            <input aria-label="Skills" value={form.skills}
              placeholder="React, TypeScript, Go"
              onChange={(e) => set({ skills: e.target.value })} className={`${input} mt-1`} />
          </Field>
          <Field label={ha ? 'Harsuna' : 'Languages'} hint="Separate with commas.">
            <input aria-label="Languages" value={form.languages}
              placeholder="English, Hausa"
              onChange={(e) => set({ languages: e.target.value })} className={`${input} mt-1`} />
          </Field>
          <Field label="Pronouns">
            <input aria-label="Pronouns" value={form.pronouns} maxLength={40}
              placeholder="e.g. he/him"
              onChange={(e) => set({ pronouns: e.target.value })} className={`${input} mt-1`} />
          </Field>
        </div>
      </Section>

      <Section title={L.links} hint="Full https:// links. Leave blank to hide.">
        <div className="grid gap-4 sm:grid-cols-2">
          {SOCIALS.map(([key, label]) => (
            <Field key={key} label={label}>
              <input aria-label={label} value={form.socialLinks[key] ?? ''} inputMode="url"
                autoCapitalize="none" autoCorrect="off" spellCheck={false}
                placeholder="https://…"
                onChange={(e) => set({ socialLinks: { ...form.socialLinks, [key]: e.target.value } })}
                className={`${input} mt-1`} />
            </Field>
          ))}
        </div>
      </Section>

      <Section title={L.privacy} hint={L.privacyHint}>
        <div className="grid gap-3 sm:grid-cols-2">
          {PRIVACY_SECTIONS.map(([key, label]) => (
            <Field key={key} label={label}>
              <select aria-label={`${label} visibility`} value={form.privacy[key] ?? 'public'}
                onChange={(e) => set({ privacy: { ...form.privacy, [key]: e.target.value as PrivacyLevel } })}
                className={`${input} mt-1 min-h-11`}>
                <option value="public">🌍 Public</option>
                <option value="friends">👥 Friends only</option>
                <option value="only_me">🔒 Only me</option>
              </select>
            </Field>
          ))}
        </div>
      </Section>

      <Section title={L.prefs}>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <span className="text-sm font-semibold text-slate-700 dark:text-slate-200">
            {ha ? 'Harshe / Language' : 'Language / Harshe'}
          </span>
          <LanguageToggle />
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <span className="min-w-0 text-sm">
            <span className="font-semibold text-slate-700 dark:text-slate-200">Notifications</span>
            <span className="block text-xs text-slate-500">Categories, quiet hours and push settings.</span>
          </span>
          <button type="button" className={`${btnGhost} min-h-11 shrink-0`} onClick={onOpenNotifications}>
            Notification settings
          </button>
        </div>
        {telegram?.enabled && (
          <div className="flex flex-wrap items-center justify-between gap-3">
            <span className="min-w-0 text-sm">
              <span className="font-semibold text-slate-700 dark:text-slate-200">Telegram</span>
              <span className="block text-xs text-slate-500">
                {telegram.linked
                  ? `Linked${telegram.tgUsername ? ` as @${telegram.tgUsername}` : ''} to @${telegram.botUsername} · alerts ${telegram.notificationsEnabled ? 'on' : 'off'}`
                  : `Not linked yet — connect @${telegram.botUsername} in Security.`}
              </span>
            </span>
            {telegram.linked ? (
              <button type="button" className={`${btnGhost} min-h-11 shrink-0`} disabled={tgBusy}
                onClick={() => {
                  setTgBusy(true)
                  api('/api/telegram/notifications', {
                    method: 'POST',
                    body: JSON.stringify({ enabled: !telegram.notificationsEnabled }),
                  }).then(() => {
                    setTelegram({ ...telegram, notificationsEnabled: !telegram.notificationsEnabled })
                    toast(telegram.notificationsEnabled ? 'Telegram alerts paused' : 'Telegram alerts resumed', 'success')
                  }).catch((e: unknown) => {
                    toast(e instanceof Error ? e.message : 'Could not update Telegram alerts', 'error')
                  }).finally(() => setTgBusy(false))
                }}>
                {telegram.notificationsEnabled ? 'Pause alerts' : 'Resume alerts'}
              </button>
            ) : (
              <button type="button" className={`${btnGhost} min-h-11 shrink-0`} onClick={onOpenSecurity}>
                Link Telegram
              </button>
            )}
          </div>
        )}
      </Section>

      <Section title={L.account}
        hint="Password, two-factor authentication, passkeys, sessions and account deactivation live in the Security centre.">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <span className="min-w-0 text-sm">
            <span className="font-semibold text-slate-700 dark:text-slate-200">Email</span>
            <span className="block break-all text-xs text-slate-500">
              {me.email ? `${me.email} · ` : ''}{loaded.emailVerified ? '✓ Verified' : 'Not verified yet'}
            </span>
          </span>
          {!loaded.emailVerified && (
            <button type="button" className={`${btnGhost} min-h-11 shrink-0`}
              onClick={() => {
                api<{ message: string }>('/api/auth/resend-verification', { method: 'POST' })
                  .then((r) => toast(r.message, 'success'))
                  .catch((e: unknown) => toast(e instanceof Error ? e.message : 'Could not resend', 'error'))
              }}>
              Resend verification link
            </button>
          )}
        </div>
        <div className="flex flex-wrap gap-2">
          <button type="button" className={`${btn} min-h-11`} onClick={onOpenSecurity}>
            🔐 Open Security centre
          </button>
          <button type="button" className={`${btnGhost} min-h-11`} onClick={onViewProfile}>
            {L.viewProfile}
          </button>
        </div>
      </Section>

      <section aria-label={L.danger}
        className="rounded-3xl border border-red-200 bg-red-50/60 p-4 sm:p-5 dark:border-red-900 dark:bg-red-950/30">
        <h2 className="text-base font-extrabold text-red-700 dark:text-red-300">{L.danger}</h2>
        <p className="mt-0.5 text-sm text-slate-500">
          Log out of KudiCircle on this device. You can sign back in anytime.
          Deactivating your account is in the Security centre.
        </p>
        {!confirmLogout ? (
          <button type="button" className={`${btnDanger} mt-4 min-h-11`}
            onClick={() => setConfirmLogout(true)}>
            {L.signOut}
          </button>
        ) : (
          <div role="alertdialog" aria-label="Confirm log out"
            className="mt-4 rounded-2xl border border-red-300 bg-white p-4 dark:border-red-800 dark:bg-slate-900">
            <p className="text-sm font-bold text-slate-900 dark:text-white">
              {ha ? 'Tabbas kana son fita?' : 'Log out of KudiCircle?'}
            </p>
            {dirty && (
              <p className="mt-1 text-sm font-semibold text-amber-700 dark:text-amber-300">
                ⚠️ {L.unsaved} — they will be lost if you log out now.
              </p>
            )}
            <div className="mt-3 flex flex-wrap gap-2">
              <button type="button" className={`${btnDanger} min-h-11`} disabled={loggingOut}
                onClick={() => {
                  setLoggingOut(true)
                  onLogout().catch(() => setLoggingOut(false))
                }}>
                {loggingOut ? 'Logging out…' : `Yes, ${L.signOut.toLowerCase()}`}
              </button>
              <button type="button" className={`${btnGhost} min-h-11`} disabled={loggingOut}
                onClick={() => setConfirmLogout(false)}>
                {ha ? 'Soke' : 'Cancel'}
              </button>
            </div>
          </div>
        )}
      </section>

      {/* Sticky save bar: visible whenever there is something to save,
          so edits are never silently lost by navigating away. */}
      <div className="sticky bottom-[calc(4.5rem+env(safe-area-inset-bottom))] z-20 md:bottom-4">
        <div className="flex items-center gap-3 rounded-full border border-slate-200 bg-white/95 py-2 pl-5 pr-2 shadow-lg backdrop-blur dark:border-slate-700 dark:bg-slate-900/95">
          <span className="min-w-0 flex-1 truncate text-sm font-semibold text-slate-600 dark:text-slate-300" role="status">
            {dirty ? `● ${L.unsaved}` : `✓ ${ha ? 'Duk an ajiye' : 'All changes saved'}`}
          </span>
          <button type="button" className={`${btn} min-h-11 shrink-0`} disabled={!dirty || saving}
            onClick={() => void save()}>
            {saving ? L.saving : L.save}
          </button>
        </div>
      </div>
    </div>
  )
}
