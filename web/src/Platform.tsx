import { Suspense, lazy, useCallback, useEffect, useRef, useState } from 'react'
import { EmptyState, api, btn, card, chip, input, toast } from './ui'
import { EngageSettingsCard } from './Engage'
import { isStepUpCancelled, useStepUp } from './StepUp'

// Batch E (features 81–100): notifications center, admin platform
// tools, help/rules/transparency, theme + accessibility settings,
// data-saver, keyboard shortcuts, offline draft queue.
// Lazy-load from App like Growth/Freelance; shared api/style helpers
// come from ui.tsx.
//
// Coordinator integration (App.tsx / index.css / main.tsx):
//   import PlatformHub, { applyTheme, AnnouncementBanner,
//     MaintenanceNotice, SkipLink, KeyboardShortcutsHelp,
//     OnlineIndicator } from './Platform'   (lazy() the default)
//   - call applyTheme() once in main.tsx before render (no flash)
//   - render <SkipLink/> first in the shell (replaces/augments the
//     existing skip link; target #main-content already exists)
//   - render <AnnouncementBanner/> + <MaintenanceNotice/> under the
//     header; <OnlineIndicator/> in the header; mount
//     <KeyboardShortcutsHelp/> once (it binds the "?" key itself)
//   - add a "Settings"/"More" view rendering <PlatformHub user={me}/>
//   - CSS: see the token/class notes in the batch report; classes
//     used here: html.dark / html.light, html.kc-text-lg|xl,
//     html.kc-reduce-motion, html.kc-data-saver.

const heading = 'text-lg font-extrabold text-slate-900 dark:text-white'

// Per-user assign/revoke badges bottom sheet (lazy, as in AdminOps).
const AuditDetailSheet = lazy(() =>
  import('./AdminOps').then((m) => ({ default: m.AuditDetailSheet })))
const AdminUserBadgesSheet = lazy(() =>
  import('./Badges').then((m) => ({ default: m.AdminUserBadgesSheet })))

const errText = (e: unknown) => (e instanceof Error ? e.message : 'Something went wrong')

// --- 95/96/97: theme, text size, reduced motion, data saver ---

export type ThemeChoice = 'light' | 'dark' | 'system'
export type TextSize = 'normal' | 'large' | 'xlarge'

const LS = {
  theme: 'kc-theme',
  textSize: 'kc-text-size',
  reduceMotion: 'kc-reduce-motion',
  dataSaver: 'kc-data-saver',
  drafts: 'kc-offline-drafts',
} as const

function lsGet(key: string): string | null {
  try { return window.localStorage.getItem(key) } catch { return null }
}
function lsSet(key: string, value: string) {
  try { window.localStorage.setItem(key, value) } catch { /* private mode */ }
}

export function getThemeChoice(): ThemeChoice {
  const v = lsGet(LS.theme)
  return v === 'light' || v === 'dark' ? v : 'system'
}
export function getTextSize(): TextSize {
  const v = lsGet(LS.textSize)
  return v === 'large' || v === 'xlarge' ? v : 'normal'
}
export function getReduceMotion(): boolean {
  const v = lsGet(LS.reduceMotion)
  if (v !== null) return v === '1'
  return window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false
}
/** Data-saver flag (97): other views can call this to skip heavy media. */
export function isDataSaverOn(): boolean {
  const v = lsGet(LS.dataSaver)
  if (v !== null) return v === '1'
  const conn = (navigator as { connection?: { saveData?: boolean } }).connection
  return conn?.saveData ?? false
}

/**
 * Apply persisted display settings to <html> (95/96/97).
 * Sets .dark/.light (for a class-based Tailwind dark variant),
 * data-theme, color-scheme, and kc-* classes for text size,
 * reduced motion and data saver. Call once before first render and
 * whenever a setting changes; also re-applies on OS theme change
 * while the choice is "system".
 */
let themeListenerInstalled = false
export function applyTheme(choice: ThemeChoice = getThemeChoice()) {
  if (!themeListenerInstalled && window.matchMedia) {
    themeListenerInstalled = true
    window.matchMedia('(prefers-color-scheme: dark)')
      .addEventListener?.('change', () => { if (getThemeChoice() === 'system') applyTheme('system') })
  }
  const root = document.documentElement
  const systemDark = window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false
  const dark = choice === 'dark' || (choice === 'system' && systemDark)
  root.classList.toggle('dark', dark)
  root.classList.toggle('light', !dark)
  root.dataset.theme = dark ? 'dark' : 'light'
  root.dataset.themeChoice = choice
  root.style.colorScheme = dark ? 'dark' : 'light'
  const size = getTextSize()
  root.classList.toggle('kc-text-lg', size === 'large')
  root.classList.toggle('kc-text-xl', size === 'xlarge')
  root.classList.toggle('kc-reduce-motion', getReduceMotion())
  root.classList.toggle('kc-data-saver', isDataSaverOn())
  return dark
}

export function setThemeChoice(choice: ThemeChoice) {
  lsSet(LS.theme, choice)
  applyTheme(choice)
}
export function setTextSize(size: TextSize) {
  lsSet(LS.textSize, size)
  applyTheme()
}
export function setReduceMotion(on: boolean) {
  lsSet(LS.reduceMotion, on ? '1' : '0')
  applyTheme()
}
export function setDataSaver(on: boolean) {
  lsSet(LS.dataSaver, on ? '1' : '0')
  applyTheme()
  window.dispatchEvent(new CustomEvent('kudicircle:data-saver', { detail: on }))
}

// --- 100: online/offline status + offline draft queue ---

export function useOnlineStatus(): boolean {
  const [online, setOnline] = useState(() => navigator.onLine)
  useEffect(() => {
    const on = () => setOnline(true)
    const off = () => setOnline(false)
    window.addEventListener('online', on)
    window.addEventListener('offline', off)
    return () => {
      window.removeEventListener('online', on)
      window.removeEventListener('offline', off)
    }
  }, [])
  return online
}

export function OnlineIndicator() {
  const online = useOnlineStatus()
  if (online) return null
  return (
    <p role="status" className="bg-slate-900 px-4 py-2 text-center text-sm font-semibold text-white dark:bg-slate-100 dark:text-slate-900">
      You are offline. Drafts are saved on this device and can be sent when you reconnect.
    </p>
  )
}

export type OfflineDraft = {
  id: string
  kind: 'post' | 'message'
  body: string
  /** message recipient user id (kind=message) */
  toUserId?: number
  toName?: string
  createdAt: string
}

export function listOfflineDrafts(): OfflineDraft[] {
  try {
    const raw = lsGet(LS.drafts)
    const parsed = raw ? (JSON.parse(raw) as OfflineDraft[]) : []
    return Array.isArray(parsed) ? parsed.filter((d) => d && typeof d.body === 'string') : []
  } catch {
    return []
  }
}
function saveOfflineDrafts(drafts: OfflineDraft[]) {
  lsSet(LS.drafts, JSON.stringify(drafts.slice(-50))) // cap queue at 50
  window.dispatchEvent(new CustomEvent('kudicircle:drafts'))
}
/** Queue a post/message draft locally (100). Returns the draft id. */
export function queueOfflineDraft(draft: Omit<OfflineDraft, 'id' | 'createdAt'>): string {
  const id = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
  saveOfflineDrafts([...listOfflineDrafts(), { ...draft, id, createdAt: new Date().toISOString() }])
  return id
}
export function removeOfflineDraft(id: string) {
  saveOfflineDrafts(listOfflineDrafts().filter((d) => d.id !== id))
}

// --- 99: skip link + focus/ARIA helpers ---

export function SkipLink({ targetId = 'main-content' }: { targetId?: string }) {
  return (
    <a
      href={`#${targetId}`}
      className="skip-link"
      onClick={(e) => {
        const el = document.getElementById(targetId)
        if (el) {
          e.preventDefault()
          el.focus({ preventScroll: false })
          el.scrollIntoView()
        }
      }}
    >
      Skip to content
    </a>
  )
}

/** Visually-hidden live region for screen-reader announcements. */
export function AriaAnnouncer({ message }: { message: string }) {
  return (
    <span aria-live="polite" role="status" className="sr-only">
      {message}
    </span>
  )
}

// --- 88/89: announcement banner + maintenance notice ---

type Announcement = { text: string; level: 'info' | 'warning' | 'critical'; updatedAt: string }

export function AnnouncementBanner() {
  const [ann, setAnn] = useState<Announcement | null>(null)
  const [dismissed, setDismissed] = useState(() => lsGet('kc-ann-dismissed') ?? '')
  useEffect(() => {
    let live = true
    api<{ announcement: Announcement | null }>('/api/public/announcement')
      .then((d) => { if (live) setAnn(d.announcement) })
      .catch(() => { /* banner is best-effort */ })
    return () => { live = false }
  }, [])
  if (!ann || dismissed === ann.text + ann.updatedAt) return null
  const styles = {
    info: 'bg-amber-50 text-amber-900 dark:bg-amber-950 dark:text-amber-100',
    warning: 'bg-orange-100 text-orange-900 dark:bg-orange-950 dark:text-orange-100',
    critical: 'bg-red-100 text-red-900 dark:bg-red-950 dark:text-red-100',
  }[ann.level]
  return (
    <div role={ann.level === 'critical' ? 'alert' : 'status'} className={`flex items-start gap-3 px-4 py-2.5 text-sm font-semibold ${styles}`}>
      <p className="min-w-0 flex-1">{ann.text}</p>
      <button
        type="button"
        aria-label="Dismiss announcement"
        onClick={() => { const key = ann.text + ann.updatedAt; setDismissed(key); lsSet('kc-ann-dismissed', key) }}
        className="touch-target -my-1 shrink-0 rounded-full px-1 leading-none opacity-70 hover:opacity-100"
      >
        ✕
      </button>
    </div>
  )
}

export type MaintenanceState = {
  enabled: boolean; configured: boolean; mode: 'maintenance' | 'test'
  message: string; startsAt: string; endsAt: string; updatedBy: string; updatedAt: string
}

export function MaintenanceNotice() {
  const [state, setState] = useState<MaintenanceState | null>(null)
  useEffect(() => {
    let live = true
    const load = () => api<MaintenanceState>('/api/public/maintenance')
      .then((d) => { if (live) setState(d) })
      .catch(() => { /* best-effort */ })
    load()
    const t = window.setInterval(load, 60000)
    return () => { live = false; window.clearInterval(t) }
  }, [])
  if (!state?.enabled) return null
  const test = state.mode === 'test'
  return (
    <div role="alert" className={`px-4 py-2.5 text-center text-sm font-bold text-white ${test ? 'bg-violet-600' : 'bg-red-600'}`}>
      {test ? '🧪 Test mode: ' : '🛠️ Maintenance: '}
      {state.message}
      {state.endsAt && <span className="font-semibold"> (until {new Date(state.endsAt).toLocaleString()})</span>}
    </div>
  )
}

/** Admin toggle for test/maintenance mode: on/off, mode, custom banner
 *  message, optional schedule. Persisted server-side, audit-logged. */
export function MaintenanceCard() {
  const [state, setState] = useState<MaintenanceState | null>(null)
  const [form, setForm] = useState({ enabled: false, mode: 'maintenance' as 'maintenance' | 'test', message: '', startsAt: '', endsAt: '' })
  const [busy, setBusy] = useState(false)
  const { withStepUp, stepUpSheet } = useStepUp()
  const toLocal = (iso: string) => {
    if (!iso) return ''
    const d = new Date(iso)
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
  }
  const load = useCallback(async () => {
    const d = await api<MaintenanceState>('/api/admin/platform/maintenance')
    setState(d)
    setForm({ enabled: d.configured, mode: d.mode, message: d.message, startsAt: toLocal(d.startsAt), endsAt: toLocal(d.endsAt) })
  }, [])
  useEffect(() => { load().catch((e) => toast(errText(e), 'error')) }, [load])
  const save = async (enabled: boolean) => {
    setBusy(true)
    try {
      const d = await withStepUp(
        enabled ? `turn ${form.mode} mode on` : 'turn this mode off',
        (creds) => api<MaintenanceState>('/api/admin/platform/maintenance', {
          method: 'PUT',
          body: JSON.stringify({
            enabled, mode: form.mode, message: form.message,
            startsAt: form.startsAt ? new Date(form.startsAt).toISOString() : '',
            endsAt: form.endsAt ? new Date(form.endsAt).toISOString() : '',
            ...creds,
          }),
        }))
      setState(d); setForm({ ...form, enabled: d.configured })
      toast(enabled ? `${d.mode === 'test' ? '🧪 Test' : '🛠️ Maintenance'} mode ${d.enabled ? 'ON' : 'scheduled'}` : 'Mode turned off', 'success')
    } catch (e) { if (!isStepUpCancelled(e)) toast(errText(e), 'error') } finally { setBusy(false) }
  }
  const status = !state ? 'Loading…'
    : state.enabled ? (state.mode === 'test' ? '🧪 TEST MODE ON — banner showing, site usable, payments live' : '🛠️ MAINTENANCE ON — non-admin writes blocked')
    : state.configured ? `⏰ Scheduled (${state.mode})${state.startsAt ? ` from ${new Date(state.startsAt).toLocaleString()}` : ''}`
    : '✅ Off — site running normally'
  return (
    <section className={card} aria-labelledby="kc-admin-maint">
      <div className="flex flex-wrap items-center gap-3">
        <h2 id="kc-admin-maint" className={heading}>Test / maintenance mode</h2>
        <span role="status" className={`rounded-full px-3 py-1 text-xs font-extrabold ${state?.enabled ? (state.mode === 'test' ? 'bg-violet-100 text-violet-700 dark:bg-violet-950 dark:text-violet-300' : 'bg-red-100 text-red-700 dark:bg-red-950 dark:text-red-300') : 'bg-green-100 text-green-700 dark:bg-green-950 dark:text-green-300'}`}>
          {status}
        </span>
      </div>
      <p className="mt-1 text-sm text-slate-500">
        You decide: <b>Maintenance</b> blocks non-admin posting/changes (reads still work, admins unaffected).
        <b>Test</b> only shows the banner (payments stay live via Paystack). Changes are saved on the server and audit-logged.
        {state?.updatedBy && <> Last changed by {state.updatedBy}{state.updatedAt ? ` · ${new Date(state.updatedAt).toLocaleString()}` : ''}.</>}
      </p>
      <div className="mt-3 flex flex-wrap gap-2" role="group" aria-label="Mode">
        {(['maintenance', 'test'] as const).map((m) => (
          <button key={m} type="button" aria-pressed={form.mode === m} onClick={() => setForm({ ...form, mode: m })}
            className={`min-h-11 rounded-full px-4 py-2 text-sm font-bold ${form.mode === m ? 'bg-amber-700 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>
            {m === 'maintenance' ? '🛠️ Maintenance' : '🧪 Test'}
          </button>
        ))}
      </div>
      <label className="mt-3 block text-sm font-semibold">Banner message
        <input value={form.message} onChange={(e) => setForm({ ...form, message: e.target.value })} maxLength={500}
          placeholder={form.mode === 'test' ? 'e.g. Testing new features' : 'e.g. Upgrading servers, back soon'}
          className={`${input} mt-1`} />
      </label>
      <div className="mt-3 flex flex-wrap gap-3">
        <label className="text-sm font-semibold">Starts (optional)
          <input type="datetime-local" value={form.startsAt} onChange={(e) => setForm({ ...form, startsAt: e.target.value })} className={`${input} mt-1 w-auto`} />
        </label>
        <label className="text-sm font-semibold">Ends (optional)
          <input type="datetime-local" value={form.endsAt} onChange={(e) => setForm({ ...form, endsAt: e.target.value })} className={`${input} mt-1 w-auto`} />
        </label>
        {(form.startsAt || form.endsAt) && (
          <button type="button" className={`${chip} self-end`} onClick={() => setForm({ ...form, startsAt: '', endsAt: '' })}>Clear schedule</button>
        )}
      </div>
      <div className="mt-4 flex flex-wrap gap-2">
        <button type="button" disabled={busy} className={btn} onClick={() => void save(true)}>
          {form.mode === 'test' ? '🧪 Turn test mode on' : '🛠️ Turn maintenance on'}
        </button>
        <button type="button" disabled={busy || !state?.configured} className={chip} onClick={() => void save(false)}>
          Turn off
        </button>
      </div>
      {stepUpSheet}
    </section>
  )
}

// --- 98: keyboard shortcuts help ("?" key) ---

const SHORTCUTS: [string, string][] = [
  ['g then f', 'Go to Feed'],
  ['g then c', 'Go to Messages (chats)'],
  ['g then j', 'Go to Freelance (jobs)'],
  ['g then w', 'Go to Wallet'],
  ['/', 'Focus search'],
  ['?', 'Open this keyboard shortcuts help'],
  ['Esc', 'Close dialogs and menus'],
  ['Tab / Shift+Tab', 'Move between controls'],
  ['Enter / Space', 'Activate the focused control'],
  ['Skip to content', 'First Tab stop jumps past the header to the main content'],
]

export function KeyboardShortcutsHelp() {
  const [open, setOpen] = useState(false)
  const closeRef = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement | null
      const typing = !!el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.tagName === 'SELECT' || el.isContentEditable)
      if (e.key === '?' && !typing && !e.metaKey && !e.ctrlKey && !e.altKey) {
        e.preventDefault()
        setOpen((v) => !v)
      }
      if (e.key === 'Escape') setOpen(false)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
  useEffect(() => {
    if (open) closeRef.current?.focus()
  }, [open ])
  if (!open) return null
  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-slate-950/60 p-4" onClick={() => setOpen(false)}>
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="kc-shortcuts-title"
        className={`${card} max-h-[92dvh] w-full max-w-md overflow-y-auto overscroll-contain`}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-start justify-between gap-3">
          <h2 id="kc-shortcuts-title" className={heading}>Keyboard shortcuts</h2>
          <button ref={closeRef} type="button" aria-label="Close keyboard shortcuts" onClick={() => setOpen(false)} className="touch-target rounded-full px-2">
            ✕
          </button>
        </div>
        <dl className="mt-4 space-y-3">
          {SHORTCUTS.map(([keys, what]) => (
            <div key={keys} className="flex items-baseline justify-between gap-4">
              <dt><kbd className="rounded-lg bg-slate-100 px-2 py-1 font-mono text-sm font-bold dark:bg-slate-800">{keys}</kbd></dt>
              <dd className="flex-1 text-right text-sm">{what}</dd>
            </div>
          ))}
        </dl>
      </div>
    </div>
  )
}

// --- 81–85: notification preferences, quiet hours, grouped list, digest ---

type CatPref = { category: string; label: string; description: string; locked: boolean; inApp: boolean; push: boolean }
type QuietHours = { enabled: boolean; start: string; end: string; timezone: string }
type NotifGroup = {
  key: string; category: string; kind: string; count: number; unread: number
  actors: string[]; summary: string
  latest: { id: number; text: string; read: boolean; createdAt: string }
}
type Digest = {
  total: number; unread: number; summary: string
  byCategory: { category: string; label: string; count: number; unread: number; items: { id: number; text: string }[] }[]
}

const COMMON_TIMEZONES = [
  'Africa/Lagos', 'Africa/Accra', 'Africa/Nairobi', 'Africa/Johannesburg',
  'Europe/London', 'Europe/Berlin', 'America/New_York', 'America/Chicago',
  'America/Los_Angeles', 'Asia/Dubai', 'Asia/Karachi', 'Asia/Dhaka', 'UTC',
]

function Toggle({ label, checked, disabled, onChange }: {
  label: string; checked: boolean; disabled?: boolean; onChange: (v: boolean) => void
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={`kc-compact relative h-7 w-12 shrink-0 rounded-full transition disabled:opacity-40 ${checked ? 'bg-amber-500' : 'bg-slate-300 dark:bg-slate-700'}`}
    >
      <span aria-hidden="true" className={`absolute top-0.5 h-6 w-6 rounded-full bg-white shadow transition-all ${checked ? 'left-[1.375rem]' : 'left-0.5'}`} />
    </button>
  )
}

function NotificationsSection() {
  const [cats, setCats] = useState<CatPref[]>([])
  const [quiet, setQuiet] = useState<QuietHours>({ enabled: false, start: '22:00', end: '07:00', timezone: 'Africa/Lagos' })
  const [groups, setGroups] = useState<NotifGroup[]>([])
  const [archived, setArchived] = useState(false)
  const [digest, setDigest] = useState<Digest | null>(null)
  const [busy, setBusy] = useState(false)

  const loadGroups = useCallback(async (arch: boolean) => {
    const d = await api<{ groups: NotifGroup[] }>(`/api/notifications/grouped?archived=${arch ? 1 : 0}`)
    setGroups(d.groups)
  }, [])

  useEffect(() => {
    let live = true
    Promise.all([
      api<{ categories: CatPref[]; quietHours: QuietHours }>('/api/notifications/prefs'),
      api<Digest>('/api/notifications/digest'),
    ]).then(([prefs, dig]) => {
      if (!live) return
      setCats(prefs.categories)
      setQuiet(prefs.quietHours)
      setDigest(dig)
    }).catch((e) => toast(errText(e), 'error'))
    loadGroups(false).catch((e) => toast(errText(e), 'error'))
    return () => { live = false }
  }, [loadGroups])

  const save = async (nextCats: CatPref[], nextQuiet: QuietHours) => {
    setBusy(true)
    try {
      const d = await api<{ categories: CatPref[]; quietHours: QuietHours }>('/api/notifications/prefs', {
        method: 'PUT',
        body: JSON.stringify({
          categories: nextCats.map((c) => ({ category: c.category, inApp: c.inApp, push: c.push })),
          quietHours: nextQuiet,
        }),
      })
      setCats(d.categories)
      setQuiet(d.quietHours)
      toast('Notification preferences saved', 'success')
    } catch (e) {
      toast(errText(e), 'error')
    } finally {
      setBusy(false)
    }
  }

  const actOn = async (id: number, action: 'read' | 'archive' | 'unarchive') => {
    try {
      await api(`/api/notifications/${id}/${action}`, { method: 'POST' })
      await loadGroups(archived)
    } catch (e) {
      toast(errText(e), 'error')
    }
  }

  return (
    <div className="space-y-6">
      <section className={card} aria-labelledby="kc-notif-prefs">
        <h2 id="kc-notif-prefs" className={heading}>Notification preferences</h2>
        <p className="mt-1 text-sm text-slate-500">Choose in-app and push alerts per category. Security alerts always stay on.</p>
        <ul className="mt-4 divide-y divide-slate-100 dark:divide-slate-800">
          {cats.map((c) => (
            <li key={c.category} className="flex flex-wrap items-center gap-3 py-3">
              <div className="min-w-0 flex-1">
                <p className="font-semibold text-slate-900 dark:text-white">{c.label}{c.locked && <span className="ml-2 text-xs font-bold text-slate-500">always on</span>}</p>
                <p className="text-sm text-slate-500">{c.description}</p>
              </div>
              <label className="flex items-center gap-2 text-sm font-semibold">
                In-app
                <Toggle label={`${c.label} in-app notifications`} checked={c.inApp} disabled={c.locked || busy}
                  onChange={(v) => { const next = cats.map((x) => x.category === c.category ? { ...x, inApp: v } : x); setCats(next); void save(next, quiet) }} />
              </label>
              <label className="flex items-center gap-2 text-sm font-semibold">
                Push
                <Toggle label={`${c.label} push notifications`} checked={c.push} disabled={c.locked || busy}
                  onChange={(v) => { const next = cats.map((x) => x.category === c.category ? { ...x, push: v } : x); setCats(next); void save(next, quiet) }} />
              </label>
            </li>
          ))}
        </ul>
        <div className="mt-4 rounded-2xl bg-slate-50 p-4 dark:bg-slate-800/60">
          <div className="flex items-center justify-between gap-3">
            <div>
              <p className="font-semibold text-slate-900 dark:text-white">Quiet hours</p>
              <p className="text-sm text-slate-500">Pause push notifications overnight. In-app notifications still arrive.</p>
            </div>
            <Toggle label="Quiet hours" checked={quiet.enabled} disabled={busy}
              onChange={(v) => { const next = { ...quiet, enabled: v }; setQuiet(next); void save(cats, next) }} />
          </div>
          {quiet.enabled && (
            <div className="mt-3 grid grid-cols-2 gap-3 sm:grid-cols-3">
              <label className="text-sm font-semibold">From
                <input type="time" value={quiet.start} className={`${input} mt-1`}
                  onChange={(e) => setQuiet({ ...quiet, start: e.target.value })} />
              </label>
              <label className="text-sm font-semibold">Until
                <input type="time" value={quiet.end} className={`${input} mt-1`}
                  onChange={(e) => setQuiet({ ...quiet, end: e.target.value })} />
              </label>
              <label className="col-span-2 text-sm font-semibold sm:col-span-1">Timezone
                <select value={quiet.timezone} className={`${input} mt-1`}
                  onChange={(e) => setQuiet({ ...quiet, timezone: e.target.value })}>
                  {[...new Set([quiet.timezone, ...COMMON_TIMEZONES])].map((tz) => <option key={tz} value={tz}>{tz}</option>)}
                </select>
              </label>
              <button type="button" disabled={busy} onClick={() => void save(cats, quiet)} className={`${btn} col-span-2 sm:col-span-3`}>
                Save quiet hours
              </button>
            </div>
          )}
        </div>
      </section>

      <EngageSettingsCard />

      {digest && (
        <section className={card} aria-labelledby="kc-digest">
          <h2 id="kc-digest" className={heading}>Your last 24 hours</h2>
          <p className="mt-1 text-sm text-slate-500">{digest.summary}</p>
          {digest.byCategory.map((b) => (
            <div key={b.category} className="mt-3">
              <p className="text-sm font-bold text-slate-900 dark:text-white">{b.label} · {b.count}{b.unread > 0 ? ` (${b.unread} unread)` : ''}</p>
              <ul className="mt-1 list-disc space-y-0.5 pl-5 text-sm text-slate-600 dark:text-slate-300">
                {b.items.map((i) => <li key={i.id}>{i.text}</li>)}
              </ul>
            </div>
          ))}
        </section>
      )}

      <section className={card} aria-labelledby="kc-notif-list">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 id="kc-notif-list" className={heading}>{archived ? 'Archived notifications' : 'Notifications'}</h2>
          <button type="button" className={chip} aria-pressed={archived}
            onClick={() => { const next = !archived; setArchived(next); loadGroups(next).catch((e) => toast(errText(e), 'error')) }}>
            {archived ? 'Show active' : 'Show archived'}
          </button>
        </div>
        {groups.length === 0
          ? <div className="mt-4"><EmptyState title={archived ? 'Nothing archived.' : 'No notifications yet.'} /></div>
          : (
            <ul className="mt-3 divide-y divide-slate-100 dark:divide-slate-800">
              {groups.map((g) => (
                <li key={g.key} className="flex flex-wrap items-center gap-2 py-3">
                  <div className="min-w-0 flex-1">
                    <p className={g.unread > 0 ? 'font-semibold text-slate-900 dark:text-white' : 'text-slate-600 dark:text-slate-300'}>
                      {g.summary}
                      {g.count > 1 && <span className="ml-2 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-800 dark:bg-amber-950 dark:text-amber-200">×{g.count}</span>}
                    </p>
                    <p className="text-xs text-slate-500">{g.latest.createdAt} UTC</p>
                  </div>
                  {g.unread > 0 && (
                    <button type="button" className={chip} onClick={() => void actOn(g.latest.id, 'read')}>Mark read</button>
                  )}
                  <button type="button" className={chip} onClick={() => void actOn(g.latest.id, archived ? 'unarchive' : 'archive')}>
                    {archived ? 'Unarchive' : 'Archive'}
                  </button>
                </li>
              ))}
            </ul>
          )}
      </section>
    </div>
  )
}

// --- 95/96/97/100: display & accessibility settings + draft queue ---

function DisplaySection() {
  const [theme, setTheme] = useState<ThemeChoice>(() => getThemeChoice())
  const [size, setSize] = useState<TextSize>(() => getTextSize())
  const [motion, setMotion] = useState<boolean>(() => getReduceMotion())
  const [saver, setSaver] = useState<boolean>(() => isDataSaverOn())
  const [drafts, setDrafts] = useState<OfflineDraft[]>(() => listOfflineDrafts())
  const [draftBody, setDraftBody] = useState('')
  const online = useOnlineStatus()

  useEffect(() => {
    const refresh = () => setDrafts(listOfflineDrafts())
    window.addEventListener('kudicircle:drafts', refresh)
    return () => window.removeEventListener('kudicircle:drafts', refresh)
  }, [])

  const sendDraft = async (d: OfflineDraft) => {
    try {
      if (d.kind === 'post') {
        await api('/api/posts', { method: 'POST', body: JSON.stringify({ body: d.body, type: 'post', audience: 'public' }) })
      } else if (d.toUserId) {
        await api(`/api/messages/${d.toUserId}`, { method: 'POST', body: JSON.stringify({ body: d.body }) })
      } else {
        toast('This message draft has no recipient saved.', 'error')
        return
      }
      removeOfflineDraft(d.id)
      toast('Draft sent', 'success')
    } catch (e) {
      toast(errText(e), 'error')
    }
  }

  const seg = (active: boolean) =>
    `min-h-11 flex-1 rounded-full px-4 py-1.5 text-sm font-semibold ${active ? 'bg-amber-700 text-white' : 'bg-slate-100 dark:bg-slate-800'}`

  return (
    <div className="space-y-6">
      <section className={card} aria-labelledby="kc-display">
        <h2 id="kc-display" className={heading}>Display &amp; accessibility</h2>
        <p className="mt-1 text-sm text-slate-500" role="status">{online ? 'You are online.' : 'You are offline — drafts below are saved on this device.'}</p>

        <p className="mt-5 text-sm font-bold text-slate-900 dark:text-white" id="kc-theme-label">Theme</p>
        <div className="mt-2 flex gap-2" role="group" aria-labelledby="kc-theme-label">
          {(['light', 'dark', 'system'] as ThemeChoice[]).map((t) => (
            <button key={t} type="button" aria-pressed={theme === t} className={seg(theme === t)}
              onClick={() => { setTheme(t); setThemeChoice(t) }}>
              {t[0].toUpperCase() + t.slice(1)}
            </button>
          ))}
        </div>

        <p className="mt-5 text-sm font-bold text-slate-900 dark:text-white" id="kc-text-label">Text size</p>
        <div className="mt-2 flex gap-2" role="group" aria-labelledby="kc-text-label">
          {([['normal', 'Normal'], ['large', 'Large'], ['xlarge', 'Extra large']] as [TextSize, string][]).map(([v, label]) => (
            <button key={v} type="button" aria-pressed={size === v} className={seg(size === v)}
              onClick={() => { setSize(v); setTextSize(v) }}>
              {label}
            </button>
          ))}
        </div>

        <div className="mt-5 flex items-center justify-between gap-3">
          <div>
            <p className="font-semibold text-slate-900 dark:text-white">Reduce motion</p>
            <p className="text-sm text-slate-500">Minimise animations and transitions.</p>
          </div>
          <Toggle label="Reduce motion" checked={motion} onChange={(v) => { setMotion(v); setReduceMotion(v) }} />
        </div>
        <div className="mt-4 flex items-center justify-between gap-3">
          <div>
            <p className="font-semibold text-slate-900 dark:text-white">Data saver</p>
            <p className="text-sm text-slate-500">Load fewer images and lighter pages on slow or metered connections.</p>
          </div>
          <Toggle label="Data saver" checked={saver} onChange={(v) => { setSaver(v); setDataSaver(v) }} />
        </div>
        <p className="mt-5 text-sm text-slate-500">
          Tip: press <kbd className="rounded-lg bg-slate-100 px-2 py-0.5 font-mono font-bold dark:bg-slate-800">?</kbd> anywhere for keyboard shortcuts.
        </p>
      </section>

      <section className={card} aria-labelledby="kc-drafts">
        <h2 id="kc-drafts" className={heading}>Offline drafts</h2>
        <p className="mt-1 text-sm text-slate-500">Saved on this device only. Send them when you are back online.</p>
        <label className="mt-4 block text-sm font-semibold" htmlFor="kc-draft-body">New post draft</label>
        <textarea id="kc-draft-body" value={draftBody} onChange={(e) => setDraftBody(e.target.value)} rows={3}
          placeholder="Write now, send later…" className={`${input} mt-1 resize-none`} />
        <button type="button" disabled={!draftBody.trim()} className={`${btn} mt-3`}
          onClick={() => { queueOfflineDraft({ kind: 'post', body: draftBody.trim() }); setDraftBody(''); toast('Draft saved on this device', 'success') }}>
          Save draft
        </button>
        {drafts.length === 0
          ? <div className="mt-4"><EmptyState title="No saved drafts." /></div>
          : (
            <ul className="mt-4 divide-y divide-slate-100 dark:divide-slate-800">
              {drafts.map((d) => (
                <li key={d.id} className="flex flex-wrap items-center gap-2 py-3">
                  <div className="min-w-0 flex-1">
                    <p className="break-words font-medium text-slate-900 dark:text-white">{d.body}</p>
                    <p className="text-xs text-slate-500">
                      {d.kind === 'post' ? 'Post' : `Message${d.toName ? ` to ${d.toName}` : ''}`} · {new Date(d.createdAt).toLocaleString()}
                    </p>
                  </div>
                  <button type="button" disabled={!online} className={chip} onClick={() => void sendDraft(d)}>
                    {online ? 'Send now' : 'Waiting for connection'}
                  </button>
                  <button type="button" className={chip} aria-label="Delete draft" onClick={() => removeOfflineDraft(d.id)}>Delete</button>
                </li>
              ))}
            </ul>
          )}
      </section>
    </div>
  )
}

// --- 91/92/93/94: feedback, help, rules, transparency ---

type FeedbackItem = { id: number; kind: string; subject: string; body: string; status: string; createdAt: string }
type HelpArticle = { id: string; category: string; question: string; answer: string }

function FeedbackSection() {
  const [kind, setKind] = useState('bug')
  const [subject, setSubject] = useState('')
  const [body, setBody] = useState('')
  const [mine, setMine] = useState<FeedbackItem[]>([])
  const load = useCallback(() => {
    api<{ feedback: FeedbackItem[] }>('/api/feedback/mine')
      .then((d) => setMine(d.feedback))
      .catch(() => { /* list is secondary */ })
  }, [])
  useEffect(load, [load])
  const submit = async () => {
    try {
      await api('/api/feedback', { method: 'POST', body: JSON.stringify({ kind, subject, body, page: 'platform' }) })
      setSubject(''); setBody('')
      toast('Thanks — your report was sent', 'success')
      load()
    } catch (e) {
      toast(errText(e), 'error')
    }
  }
  return (
    <section className={card} aria-labelledby="kc-feedback">
      <h2 id="kc-feedback" className={heading}>Feedback &amp; bug reports</h2>
      <div className="mt-4 grid gap-3 sm:grid-cols-[10rem_1fr]">
        <label className="text-sm font-semibold">Type
          <select value={kind} onChange={(e) => setKind(e.target.value)} className={`${input} mt-1`}>
            <option value="bug">Bug</option>
            <option value="feedback">Feedback</option>
            <option value="idea">Idea</option>
            <option value="other">Other</option>
          </select>
        </label>
        <label className="text-sm font-semibold">Subject
          <input value={subject} onChange={(e) => setSubject(e.target.value)} maxLength={140} className={`${input} mt-1`} placeholder="Short summary" />
        </label>
      </div>
      <label className="mt-3 block text-sm font-semibold">Details
        <textarea value={body} onChange={(e) => setBody(e.target.value)} rows={4} maxLength={4000}
          className={`${input} mt-1 resize-none`} placeholder="What happened? What did you expect?" />
      </label>
      <button type="button" disabled={subject.trim().length < 3 || body.trim().length < 10} onClick={() => void submit()} className={`${btn} mt-3`}>
        Send report
      </button>
      {mine.length > 0 && (
        <>
          <h3 className="mt-6 font-bold text-slate-900 dark:text-white">Your reports</h3>
          <ul className="mt-2 divide-y divide-slate-100 dark:divide-slate-800">
            {mine.map((f) => (
              <li key={f.id} className="flex flex-wrap items-center gap-2 py-2.5">
                <span className="min-w-0 flex-1 font-medium text-slate-900 dark:text-white">{f.subject}</span>
                <span className="rounded-full bg-slate-100 px-2.5 py-1 text-xs font-bold dark:bg-slate-800">{f.kind} · {f.status.replaceAll('_', ' ')}</span>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  )
}

function HelpSection() {
  const [q, setQ] = useState('')
  const [articles, setArticles] = useState<HelpArticle[]>([])
  const [rules, setRules] = useState<{ title: string; body: string }[]>([])
  const [stats, setStats] = useState<Record<string, number> | null>(null)
  const [note, setNote] = useState('')

  useEffect(() => {
    const t = window.setTimeout(() => {
      api<{ articles: HelpArticle[] }>(`/api/public/help${q.trim() ? `?q=${encodeURIComponent(q.trim())}` : ''}`)
        .then((d) => setArticles(d.articles))
        .catch((e) => toast(errText(e), 'error'))
    }, 250)
    return () => window.clearTimeout(t)
  }, [q])

  useEffect(() => {
    api<{ rules: { title: string; body: string }[] }>('/api/public/rules')
      .then((d) => setRules(d.rules)).catch(() => { /* static content, best-effort */ })
    api<{ stats: Record<string, number>; note: string }>('/api/public/transparency')
      .then((d) => { setStats(d.stats); setNote(d.note) }).catch(() => { /* best-effort */ })
  }, [])

  const statLabels: Record<string, string> = {
    users: 'Members', freelancers: 'Freelancers', services: 'Services', jobs: 'Jobs posted',
    contracts: 'Contracts', contractsCompleted: 'Contracts completed',
    disputesResolved: 'Disputes resolved', disputesOpen: 'Disputes open',
    feedbackResolved: 'Feedback resolved', reportsActioned: 'Reports actioned',
  }

  return (
    <div className="space-y-6">
      <section className={card} aria-labelledby="kc-help">
        <h2 id="kc-help" className={heading}>Help center</h2>
        <label className="mt-3 block text-sm font-semibold" htmlFor="kc-help-q">Search help</label>
        <input id="kc-help-q" type="search" value={q} onChange={(e) => setQ(e.target.value)}
          placeholder="e.g. escrow, quiet hours, scams…" className={`${input} mt-1`} />
        {articles.length === 0
          ? <div className="mt-4"><EmptyState title="No help articles match." hint="Try a different search, or send feedback below." /></div>
          : (
            <div className="mt-4 space-y-2">
              {articles.map((a) => (
                <details key={a.id} className="rounded-2xl border border-slate-200 px-4 py-3 dark:border-slate-800">
                  <summary className="cursor-pointer font-semibold text-slate-900 dark:text-white">
                    {a.question} <span className="ml-1 text-xs font-bold text-slate-500">{a.category}</span>
                  </summary>
                  <p className="mt-2 text-sm leading-relaxed text-slate-600 dark:text-slate-300">{a.answer}</p>
                </details>
              ))}
            </div>
          )}
      </section>

      <section className={card} aria-labelledby="kc-rules">
        <h2 id="kc-rules" className={heading}>Community rules</h2>
        <ol className="mt-3 list-decimal space-y-3 pl-5">
          {rules.map((r) => (
            <li key={r.title}>
              <p className="font-semibold text-slate-900 dark:text-white">{r.title}</p>
              <p className="text-sm text-slate-600 dark:text-slate-300">{r.body}</p>
            </li>
          ))}
        </ol>
      </section>

      {stats && (
        <section className={card} aria-labelledby="kc-transparency">
          <h2 id="kc-transparency" className={heading}>KudiCircle in numbers</h2>
          <dl className="mt-4 grid grid-cols-2 gap-3 sm:grid-cols-3">
            {Object.entries(stats).map(([k, v]) => (
              <div key={k} className="rounded-2xl bg-slate-50 p-3 text-center dark:bg-slate-800/60">
                <dd className="text-xl font-extrabold text-slate-900 dark:text-white">{v.toLocaleString()}</dd>
                <dt className="text-xs font-semibold text-slate-500">{statLabels[k] ?? k}</dt>
              </div>
            ))}
          </dl>
          {note && <p className="mt-3 text-xs text-slate-500">{note}</p>}
        </section>
      )}

      <FeedbackSection />
    </div>
  )
}

// --- 86–91 (admin): users, audit log, announcement, maintenance, flags, feedback triage ---

type AdminUser = {
  id: number; email: string; name: string; username: string; location: string
  isAdmin: boolean; isBanned: boolean; emailVerified: boolean; identityVerified: boolean
  createdAt: string; lastSeen: string
}
type AuditEntry = { id: number; adminName: string; action: string; targetType: string; targetId: number; detail: string; createdAt: string }
type Flag = { key: string; enabled: boolean; description: string; updatedAt: string }
type AdminFeedback = FeedbackItem & { userName: string; page: string; adminNote: string }

function AdminSection() {
  const [q, setQ] = useState('')
  const [users, setUsers] = useState<AdminUser[]>([])
  const [audit, setAudit] = useState<AuditEntry[]>([])
  const [annText, setAnnText] = useState('')
  const [annLevel, setAnnLevel] = useState('info')
  const [flags, setFlags] = useState<Flag[]>([])
  const [badgeUser, setBadgeUser] = useState<AdminUser | null>(null)
  const [flagKey, setFlagKey] = useState('')
  const [flagDesc, setFlagDesc] = useState('')
  const [feedback, setFeedback] = useState<AdminFeedback[]>([])
  const [auditSel, setAuditSel] = useState<AuditEntry | null>(null)

  const loadUsers = useCallback(async (query: string) => {
    const d = await api<{ users: AdminUser[] }>(`/api/admin/platform/users${query.trim() ? `?q=${encodeURIComponent(query.trim())}` : ''}`)
    setUsers(d.users)
  }, [])
  const loadRest = useCallback(async () => {
    const [a, f, fb, ann] = await Promise.all([
      api<{ entries: AuditEntry[] }>('/api/admin/platform/audit-log?limit=50'),
      api<{ flags: Flag[] }>('/api/admin/platform/feature-flags'),
      api<{ feedback: AdminFeedback[] }>('/api/admin/platform/feedback'),
      api<{ announcement: Announcement | null }>('/api/public/announcement'),
    ])
    setAudit(a.entries); setFlags(f.flags); setFeedback(fb.feedback)
    if (ann.announcement) { setAnnText(ann.announcement.text); setAnnLevel(ann.announcement.level) }
  }, [])

  useEffect(() => {
    loadUsers('').catch((e) => toast(errText(e), 'error'))
    loadRest().catch((e) => toast(errText(e), 'error'))
  }, [loadUsers, loadRest])

  const run = async (fn: () => Promise<unknown>, ok: string) => {
    try {
      await fn()
      toast(ok, 'success')
      await Promise.all([loadUsers(q), loadRest()])
    } catch (e) {
      toast(errText(e), 'error')
    }
  }

  return (
    <div className="space-y-6">
      <section className={card} aria-labelledby="kc-admin-users">
        <h2 id="kc-admin-users" className={heading}>Admin · Users</h2>
        <form className="mt-3 flex gap-2" onSubmit={(e) => { e.preventDefault(); loadUsers(q).catch((err) => toast(errText(err), 'error')) }}>
          <label className="sr-only" htmlFor="kc-admin-q">Search users</label>
          <input id="kc-admin-q" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search name, username or email…" className={`${input} min-w-0 flex-1`} />
          <button type="submit" aria-label="Search users in admin" className={`${btn} shrink-0 whitespace-nowrap`}>Search</button>
        </form>
        {users.length === 0
          ? <div className="mt-4"><EmptyState title="No users match." /></div>
          : (
            <ul className="mt-3 divide-y divide-slate-100 dark:divide-slate-800">
              {users.map((u) => (
                <li key={u.id} className="flex flex-col gap-2 py-3 sm:flex-row sm:flex-wrap sm:items-center">
                  <div className="min-w-0 w-full sm:w-auto sm:flex-1">
                    <p className="break-words font-semibold text-slate-900 dark:text-white">
                      {u.name} <span className="break-all font-normal text-slate-500">@{u.username}</span>
                      {u.isAdmin && <span className="ml-2 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-800 dark:bg-amber-950 dark:text-amber-200">admin</span>}
                      {u.isBanned && <span className="ml-2 rounded-full bg-red-100 px-2 py-0.5 text-xs font-bold text-red-700 dark:bg-red-950 dark:text-red-200">banned</span>}
                      {u.identityVerified && <span className="ml-2 text-xs font-bold text-green-700">✓ identity</span>}
                      {u.emailVerified && <span className="ml-2 text-xs font-bold text-green-700">✓ email</span>}
                    </p>
                    <p className="break-all text-xs text-slate-500">{u.email} · joined {u.createdAt}{u.location ? ` · ${u.location}` : ''}</p>
                  </div>
                  <div className="flex w-full flex-wrap gap-2 sm:w-auto">
                  {!u.isAdmin && (
                    <button type="button" className={`${chip} whitespace-nowrap`}
                      onClick={() => void run(() => api(`/api/admin/platform/users/${u.id}/ban`, { method: 'POST', body: JSON.stringify({ banned: !u.isBanned }) }), u.isBanned ? 'User unbanned' : 'User banned')}>
                      {u.isBanned ? 'Unban' : 'Ban'}
                    </button>
                  )}
                  <button type="button" className={`${chip} whitespace-nowrap`}
                    onClick={() => void run(() => api(`/api/admin/platform/users/${u.id}/verify`, { method: 'POST', body: JSON.stringify({ emailVerified: !u.emailVerified }) }), 'Email verification updated')}>
                    {u.emailVerified ? 'Unverify email' : 'Verify email'}
                  </button>
                  <button type="button" className={`${chip} whitespace-nowrap`}
                    onClick={() => void run(() => api(`/api/admin/platform/users/${u.id}/verify`, { method: 'POST', body: JSON.stringify({ identityVerified: !u.identityVerified }) }), 'Identity verification updated')}>
                    {u.identityVerified ? 'Remove badge' : 'Verify identity'}
                  </button>
                  <button type="button" className={`${chip} min-h-11 whitespace-nowrap`}
                    aria-label={`Assign or revoke badges for ${u.name}`}
                    onClick={() => setBadgeUser(u)}>
                    🏅 Badges
                  </button>
                  </div>
                </li>
              ))}
            </ul>
          )}
        {badgeUser && (
          <Suspense fallback={null}>
            <AdminUserBadgesSheet
              userId={badgeUser.id}
              userName={badgeUser.name}
              username={badgeUser.username}
              onClose={() => setBadgeUser(null)}
            />
          </Suspense>
        )}
      </section>

      <MaintenanceCard />

      <section className={card} aria-labelledby="kc-admin-ann">
        <h2 id="kc-admin-ann" className={heading}>Admin · Announcement &amp; maintenance</h2>
        <label className="mt-3 block text-sm font-semibold">Announcement banner (empty clears it)
          <input value={annText} onChange={(e) => setAnnText(e.target.value)} maxLength={500} className={`${input} mt-1`} placeholder="Shown to everyone, signed in or not" />
        </label>
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <label className="text-sm font-semibold">Level
            <select value={annLevel} onChange={(e) => setAnnLevel(e.target.value)} className={`${input} mt-1 w-auto`}>
              <option value="info">Info</option>
              <option value="warning">Warning</option>
              <option value="critical">Critical</option>
            </select>
          </label>
          <button type="button" className={btn}
            onClick={() => void run(() => api('/api/admin/platform/announcement', { method: 'PUT', body: JSON.stringify({ text: annText, level: annLevel }) }), 'Announcement saved')}>
            Save announcement
          </button>
        </div>
      </section>

      <section className={card} aria-labelledby="kc-admin-flags">
        <h2 id="kc-admin-flags" className={heading}>Admin · Feature flags</h2>
        <ul className="mt-3 divide-y divide-slate-100 dark:divide-slate-800">
          {flags.map((f) => (
            <li key={f.key} className="flex flex-col gap-2 py-2.5 sm:flex-row sm:flex-wrap sm:items-center">
              <div className="min-w-0 w-full sm:w-auto sm:flex-1">
                <p className="break-all font-mono font-semibold text-slate-900 dark:text-white">{f.key}</p>
                {f.description && <p className="text-sm text-slate-500">{f.description}</p>}
              </div>
              <div className="flex items-center gap-2">
              <Toggle label={`Feature flag ${f.key}`} checked={f.enabled}
                onChange={(v) => void run(() => api(`/api/admin/platform/feature-flags/${f.key}`, { method: 'PUT', body: JSON.stringify({ enabled: v, description: f.description }) }), 'Flag updated')} />
              <button type="button" className={chip} aria-label={`Delete flag ${f.key}`}
                onClick={() => void run(() => api(`/api/admin/platform/feature-flags/${f.key}`, { method: 'DELETE' }), 'Flag deleted')}>
                Delete
              </button>
              </div>
            </li>
          ))}
        </ul>
        <form className="mt-4 grid gap-2 sm:grid-cols-[1fr_1fr_auto]"
          onSubmit={(e) => {
            e.preventDefault()
            void run(async () => {
              await api(`/api/admin/platform/feature-flags/${flagKey.trim()}`, { method: 'PUT', body: JSON.stringify({ enabled: false, description: flagDesc }) })
              setFlagKey(''); setFlagDesc('')
            }, 'Flag created (disabled)')
          }}>
          <label className="text-sm font-semibold">New flag key
            <input value={flagKey} onChange={(e) => setFlagKey(e.target.value)} placeholder="e.g. new_checkout" className={`${input} mt-1`} />
          </label>
          <label className="text-sm font-semibold">Description
            <input value={flagDesc} onChange={(e) => setFlagDesc(e.target.value)} maxLength={300} className={`${input} mt-1`} />
          </label>
          <button type="submit" disabled={!flagKey.trim()} className={`${btn} self-end`}>Add flag</button>
        </form>
      </section>

      <section className={card} aria-labelledby="kc-admin-feedback">
        <h2 id="kc-admin-feedback" className={heading}>Admin · Feedback triage</h2>
        {feedback.length === 0
          ? <div className="mt-4"><EmptyState title="No feedback yet." /></div>
          : (
            <ul className="mt-3 divide-y divide-slate-100 dark:divide-slate-800">
              {feedback.map((f) => (
                <li key={f.id} className="py-3">
                  <p className="font-semibold text-slate-900 dark:text-white">{f.subject}
                    <span className="ml-2 rounded-full bg-slate-100 px-2 py-0.5 text-xs font-bold dark:bg-slate-800">{f.kind} · {f.status.replaceAll('_', ' ')}</span>
                  </p>
                  <p className="mt-1 break-words text-sm text-slate-600 dark:text-slate-300">{f.body}</p>
                  <p className="mt-1 text-xs text-slate-500">by {f.userName}{f.page ? ` · ${f.page}` : ''} · {f.createdAt}</p>
                  <div className="mt-2 flex flex-wrap gap-2">
                    {(['triaged', 'in_progress', 'resolved', 'closed'] as const).map((st) => (
                      <button key={st} type="button" className={chip} disabled={f.status === st}
                        onClick={() => void run(() => api(`/api/admin/platform/feedback/${f.id}`, { method: 'PATCH', body: JSON.stringify({ status: st, adminNote: f.adminNote }) }), `Marked ${st.replaceAll('_', ' ')}`)}>
                        {st.replaceAll('_', ' ')}
                      </button>
                    ))}
                  </div>
                </li>
              ))}
            </ul>
          )}
      </section>

      <section className={card} aria-labelledby="kc-admin-audit">
        <h2 id="kc-admin-audit" className={heading}>Admin · Audit log</h2>
        {audit.length === 0
          ? <div className="mt-4"><EmptyState title="No admin actions recorded yet." /></div>
          : (
            <ul className="mt-3 divide-y divide-slate-100 text-sm dark:divide-slate-800">
              {audit.map((e) => (
                <li key={e.id}>
                  <button type="button" onClick={() => setAuditSel(e)}
                    aria-label={`View audit detail: ${e.action} by ${e.adminName}`}
                    className="min-h-11 w-full break-words rounded-2xl px-2 py-2.5 text-left hover:bg-slate-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:hover:bg-slate-800">
                    <span className="font-mono font-semibold text-slate-900 dark:text-white">{e.action}</span>
                    {' '}by {e.adminName}
                    {e.targetType && <> · {e.targetType}{e.targetId ? ` #${e.targetId}` : ''}</>}
                    {e.detail && <span className="text-slate-500"> · {e.detail}</span>}
                    <span className="block text-xs text-slate-500">{e.createdAt} UTC</span>
                    <span className="mt-1 block text-xs font-bold text-amber-700 dark:text-amber-400">Tap for detail ›</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        {auditSel && (
          <Suspense fallback={null}>
            <AuditDetailSheet
              entry={{ ...auditSel, adminId: (auditSel as AuditEntry & { adminId?: number }).adminId ?? 0 }}
              onClose={() => setAuditSel(null)} />
          </Suspense>
        )}
      </section>
    </div>
  )
}

// --- PlatformHub: tabbed settings/help/admin surface ---

export default function PlatformHub({ user }: { user: any }) {
  const isAdmin = !!user?.isAdmin
  const tabs = [
    ['notifications', 'Notifications'],
    ['display', 'Display & drafts'],
    ['help', 'Help & rules'],
    ...(isAdmin ? [['admin', 'Admin'] as [string, string]] : []),
  ] as [string, string][]
  const [tab, setTab] = useState('notifications')
  useEffect(() => { applyTheme() }, [])
  return (
    <div>
      <h1 className="mb-1 text-2xl font-extrabold text-slate-900 dark:text-white">Settings &amp; help</h1>
      <p className="mb-5 text-sm text-slate-500">Notifications, display, accessibility, help{isAdmin ? ' and admin tools' : ''}.</p>
      <div role="tablist" aria-label="Settings sections" className="mb-5 flex flex-wrap gap-2">
        {tabs.map(([key, label]) => (
          <button
            key={key}
            type="button"
            role="tab"
            aria-selected={tab === key}
            onClick={() => setTab(key)}
            className={`min-h-11 rounded-full px-4 py-1.5 text-sm font-semibold ${tab === key ? 'bg-amber-700 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}
          >
            {label}
          </button>
        ))}
      </div>
      {tab === 'notifications' && <NotificationsSection />}
      {tab === 'display' && <DisplaySection />}
      {tab === 'help' && <HelpSection />}
      {tab === 'admin' && isAdmin && <AdminSection />}
    </div>
  )
}
