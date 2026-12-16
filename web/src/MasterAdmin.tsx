import {
  Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState,
  type ReactNode,
} from 'react'
import {
  ActionSheet, EmptyState, ErrorBoundary, UserPicker, ViewSkeleton,
  api, btn, btnDanger, btnGhost, card, chip, input, toast,
  type ApiError, type PickerUser,
} from './ui'
import { isStepUpCancelled, useStepUp } from './StepUp'

// Master admin panel: one mobile-first surface for staff roles.
//   moderator: overview + content/groups/jobs/services/market + reports
//   admin:     + users (view), badges, escrow & money, site, audit, classic
//   master:    + system, role changes, badge threshold tuning
// The server is the authority for every action; tab hiding here is UX,
// not security. Money stays test mode (existing escrow/cash-out tools).
//
// Backend contract (built in parallel, shapes tolerated defensively):
//   GET  /api/master/overview
//   GET  /api/master/users?q=
//   POST /api/master/users/{id}/role {role, ...stepUp}  (master only)
//   GET|POST /api/master/badges
//   PUT|DELETE /api/master/badges/{key}  (delete: step-up, see StepUp.tsx)
//   POST /api/master/badges/{key}/award {userId, note}
//   POST /api/master/badges/{key}/revoke {userId}
//   GET  /api/master/badges/{key}/holders
//   GET|PUT /api/master/badge-settings                  (master only)
//   GET  /api/master/content?type=posts|groups|jobs|services|market|reports&q=
//   POST /api/master/content/{type}/{id}/delete  (groups: step-up)
//   POST /api/admin/backup/latest {password|totpCode} (master + step-up)
// Lists may arrive as a bare array or wrapped ({users}/{badges}/{items}…).

const EscrowAdmin = lazy(() =>
  import('./EscrowAdmin').then((m) => ({ default: m.EscrowAdmin })))
const CashoutQueue = lazy(() =>
  import('./AdminOps').then((m) => ({ default: m.CashoutQueue })))
const MaintenanceCard = lazy(() =>
  import('./Platform').then((m) => ({ default: m.MaintenanceCard })))
// Per-user assign/revoke badges bottom sheet (Users & Roles rows).
const AuditDetailSheet = lazy(() =>
  import('./AdminOps').then((m) => ({ default: m.AuditDetailSheet })))
const AdminUserBadgesSheet = lazy(() =>
  import('./Badges').then((m) => ({ default: m.AdminUserBadgesSheet })))
const AnalyticsTab = lazy(() =>
  import('./Analytics').then((m) => ({ default: m.AnalyticsTab })))

export type StaffRole = 'moderator' | 'admin' | 'master'

export type MasterMe = {
  id: number
  name: string
  username: string
  isAdmin?: boolean
  staffRole?: string
}

const ROLE_RANK: Record<StaffRole, number> = { moderator: 1, admin: 2, master: 3 }
const ROLE_LABEL: Record<StaffRole, string> = {
  moderator: 'Moderator', admin: 'Admin', master: 'Master admin',
}

/** Normalise a staffRole value from the API (aliases tolerated). */
export function normalizeStaffRole(value: unknown): StaffRole | null {
  if (typeof value !== 'string') return null
  const v = value.trim().toLowerCase().replace(/[\s-]+/g, '_')
  if (v === 'master' || v === 'master_admin' || v === 'superadmin' ||
      v === 'super_admin' || v === 'owner' || v === 'founder') return 'master'
  if (v === 'admin' || v === 'administrator') return 'admin'
  if (v === 'moderator' || v === 'mod') return 'moderator'
  return null
}

/** me.staffRole wins; fallback: the founder account is master,
 *  legacy isAdmin accounts are admin. */
export function staffRoleOf(me: MasterMe | null | undefined): StaffRole | null {
  if (!me) return null
  if (me.username?.toLowerCase() === 'sadiqahmadnasir7') return 'master'
  return normalizeStaffRole(me.staffRole) ?? (me.isAdmin ? 'admin' : null)
}

// --- Small shared helpers ---

type Rec = Record<string, unknown>

const isRec = (v: unknown): v is Rec =>
  !!v && typeof v === 'object' && !Array.isArray(v)
const errText = (e: unknown) =>
  e instanceof Error && e.message ? e.message : 'Something went wrong'
const str = (v: unknown) => (typeof v === 'string' ? v : '')
const num = (v: unknown) =>
  typeof v === 'number' && Number.isFinite(v) ? v : null

/** Accept a bare array or a wrapped list ({users: [...]}, {items: [...]}…). */
function asList<T = Rec>(data: unknown, keys: string[]): T[] {
  if (Array.isArray(data)) return data as T[]
  if (isRec(data)) {
    for (const key of keys) {
      if (Array.isArray(data[key])) return data[key] as T[]
    }
    // Last resort: first array value in the object.
    for (const value of Object.values(data)) {
      if (Array.isArray(value)) return value as T[]
    }
  }
  return []
}

function prettyKey(key: string): string {
  return key
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/[_-]+/g, ' ')
    .replace(/\b\w/g, (c) => c.toUpperCase())
    .replace(/\bKobo\b/g, '(test ₦)')
    .replace(/\bId\b/g, 'ID')
}

function formatValue(key: string, value: unknown): string {
  if (value === null || value === undefined || value === '') return '—'
  if (typeof value === 'boolean') return value ? 'Yes' : 'No'
  if (typeof value === 'number') {
    if (/kobo/i.test(key)) {
      return '₦' + (value / 100).toLocaleString(undefined, {
        minimumFractionDigits: 2, maximumFractionDigits: 2,
      })
    }
    return value.toLocaleString()
  }
  if (Array.isArray(value)) return `${value.length.toLocaleString()} item${value.length === 1 ? '' : 's'}`
  return String(value)
}

type Stat = { label: string; value: string; key: string }

const SYSTEM_KEY = /backup|uptime|system|health|version|database|\bdb\b|disk|storage|memory|\bcpu\b|server|deploy|build/i
const SKIP_KEY = /^(role|staffRole|me|user|password|token|secret)$/i

/** Flatten scalar leaves of a nested overview object into stat rows. */
function collectStats(
  obj: Rec, prefix: string, depth: number, out: Stat[],
  mode: 'overview' | 'system',
) {
  for (const [key, value] of Object.entries(obj)) {
    const path = prefix ? `${prefix}.${key}` : key
    if (SKIP_KEY.test(key)) continue
    const systemish = SYSTEM_KEY.test(path)
    if (mode === 'overview' && systemish) continue
    if (isRec(value)) {
      if (depth < 2) collectStats(value, path, depth + 1, out, mode)
      continue
    }
    if (mode === 'system' && !systemish) continue
    if (Array.isArray(value) && value.some(isRec)) {
      out.push({ key: path, label: prettyKey(path.split('.').slice(-2).join(' ')), value: formatValue(key, value) })
      continue
    }
    if (typeof value === 'object' && value !== null && !Array.isArray(value)) continue
    const labelParts = path.split('.')
    out.push({
      key: path,
      label: prettyKey(labelParts.slice(-2).join(' ')),
      value: formatValue(key, value),
    })
  }
}

function RoleChip({ role }: { role: StaffRole }) {
  const styles: Record<StaffRole, string> = {
    master: 'bg-gradient-to-r from-amber-300 to-orange-400 text-amber-950',
    admin: 'bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200',
    moderator: 'bg-sky-100 text-sky-800 dark:bg-sky-950 dark:text-sky-200',
  }
  return (
    <span className={`inline-flex shrink-0 items-center rounded-full px-3 py-1 text-xs font-extrabold ${styles[role]}`}>
      {role === 'master' ? '👑 ' : role === 'admin' ? '🛡️ ' : '🧹 '}{ROLE_LABEL[role]}
    </span>
  )
}

function ErrorCard({ title, error, onRetry }: {
  title: string; error: string; onRetry: () => void
}) {
  return (
    <div className={card} role="alert">
      <p className="font-extrabold text-slate-900 dark:text-white">{title}</p>
      <p className="mt-1 break-words text-sm text-slate-500">{error}</p>
      <button type="button" className={`${btn} mt-3`} onClick={onRetry}>Try again</button>
    </div>
  )
}

function statTab(key: string): TabKey | null {
  const k = key.toLowerCase()
  if (/analytic|dau|wau|mau|retention|geography|heatmap/.test(k)) return 'analytics'
  if (/user|signup|member|freelancer|client/.test(k)) return 'users'
  if (/badge/.test(k)) return 'badges'
  if (/post|content|comment/.test(k)) return 'posts'
  if (/group/.test(k)) return 'groups'
  if (/job/.test(k)) return 'jobs'
  if (/service/.test(k)) return 'services'
  if (/market|listing/.test(k)) return 'market'
  if (/escrow|money|wallet|cashout|contract|dispute|fee|gmv|revenue|referral|platform.*balance|paid/.test(k)) return 'money'
  if (/report|moderation|abuse|flag/.test(k)) return 'reports'
  if (/audit/.test(k)) return 'audit'
  if (/backup|uptime|health|system|disk|memory/.test(k)) return 'system'
  if (/maintenance|announcement|site|flag/.test(k)) return 'site'
  return null
}

function StatGrid({ stats, goTab }: { stats: Stat[]; goTab?: (tab: TabKey) => void }) {
  return (
    <div className="grid grid-cols-2 gap-3 lg:grid-cols-3">
      {stats.map((s) => {
        const tab = goTab ? statTab(s.key) : null
        const inner = (<>
          <p className="break-words text-xs font-semibold text-slate-500">{s.label}</p>
          <p className="mt-0.5 break-words text-xl font-extrabold text-slate-900 dark:text-white">{s.value}</p>
          {tab && <span className="mt-1 block text-xs font-bold text-amber-700 dark:text-amber-400">Open ›</span>}
        </>)
        return tab ? (
          <button key={s.key} type="button" onClick={() => goTab?.(tab)}
            aria-label={`${s.label}: ${s.value}. Open ${tab}`}
            className="min-h-11 min-w-0 touch-manipulation rounded-2xl bg-slate-50 px-4 py-3 text-left transition hover:bg-amber-50 active:scale-[0.99] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:bg-slate-800/60 dark:hover:bg-amber-950/40">
            {inner}
          </button>
        ) : (
          <div key={s.key} className="min-w-0 rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">{inner}</div>
        )
      })}
    </div>
  )
}

function SearchBar({ label, placeholder, value, onChange, onSubmit, busy }: {
  label: string; placeholder: string; value: string
  onChange: (v: string) => void; onSubmit: () => void; busy?: boolean
}) {
  return (
    <form
      className="flex flex-wrap gap-2"
      onSubmit={(e) => { e.preventDefault(); onSubmit() }}
    >
      <input
        type="search" inputMode="search" enterKeyHint="search" autoComplete="off"
        aria-label={label} placeholder={placeholder} value={value}
        onChange={(e) => onChange(e.target.value)}
        className={`${input} min-w-0 flex-1 basis-48`}
      />
      <button type="submit" className={`${btn} shrink-0`} disabled={busy}>
        {busy ? 'Searching…' : 'Search'}
      </button>
      {value && (
        <button type="button" className={`${btnGhost} shrink-0`}
          onClick={() => { onChange(''); }}>
          Clear
        </button>
      )}
    </form>
  )
}

function LazySection({ label, children }: { label: string; children: ReactNode }) {
  return (
    <ErrorBoundary>
      <Suspense fallback={<ViewSkeleton label={label} />}>{children}</Suspense>
    </ErrorBoundary>
  )
}

// --- Overview / System (shared /api/master/overview payload) ---

type OverviewState = {
  data: Rec | null
  error: string
  loading: boolean
  refresh: () => void
}

function OverviewTab({ overview, role, goTab, tabs }: {
  overview: OverviewState
  role: StaffRole
  goTab: (tab: TabKey) => void
  tabs: TabDef[]
}) {
  const { data, error, loading, refresh } = overview
  const sections = useMemo(() => {
    if (!data) return []
    const out: { title: string; stats: Stat[] }[] = []
    const general: Stat[] = []
    for (const [key, value] of Object.entries(data)) {
      if (SKIP_KEY.test(key) || SYSTEM_KEY.test(key)) continue
      if (isRec(value)) {
        const stats: Stat[] = []
        collectStats(value, key, 1, stats, 'overview')
        if (stats.length) out.push({ title: prettyKey(key), stats })
      } else if (value !== null && value !== undefined) {
        general.push({ key, label: prettyKey(key), value: formatValue(key, value) })
      }
    }
    return general.length ? [{ title: 'At a glance', stats: general }, ...out] : out
  }, [data])

  return (
    <div className="space-y-4">
      <section className={card} aria-label="Panel overview">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="min-w-0 flex-1 text-lg font-extrabold text-slate-900 dark:text-white">
            Overview
          </h2>
          <RoleChip role={role} />
          <button type="button" className={`${chip} shrink-0`} disabled={loading}
            onClick={refresh}>
            {loading ? 'Refreshing…' : '↻ Refresh'}
          </button>
        </div>
        <p className="mt-1 text-sm text-slate-500">
          {role === 'moderator'
            ? 'You can review content and reports. Money, badges and site controls stay with admins.'
            : role === 'admin'
              ? 'You can manage badges, money queues and site controls. Role changes and system tools stay with the master admin.'
              : 'Full control: roles, badges and thresholds, content, money, site and system.'}
          {' '}All money is test mode — no real funds move here.
        </p>
        <div className="mt-3 flex flex-wrap gap-2">
          {tabs.filter((t) => t.key !== 'overview').slice(0, 8).map((t) => (
            <button key={t.key} type="button" className={chip}
              onClick={() => goTab(t.key)}>
              {t.icon} {t.label}
            </button>
          ))}
        </div>
      </section>

      {loading && !data && <ViewSkeleton label="Loading overview…" />}
      {error && !data && (
        <ErrorCard title="Could not load the master overview." error={error}
          onRetry={refresh} />
      )}
      {data && sections.length === 0 && (
        <EmptyState title="No overview numbers yet."
          hint="The overview endpoint answered, but sent no counts to show." />
      )}
      {sections.map((section) => (
        <section key={section.title} className={card} aria-label={section.title}>
          <h3 className="mb-3 font-extrabold text-slate-900 dark:text-white">
            {section.title}
          </h3>
          <StatGrid stats={section.stats} goTab={goTab} />
        </section>
      ))}
    </div>
  )
}

function SystemTab({ overview, role }: { overview: OverviewState; role: StaffRole }) {
  const { data, error, loading, refresh } = overview
  const { withStepUp, stepUpSheet } = useStepUp()
  const [downloading, setDownloading] = useState(false)
  async function downloadBackup() {
    setDownloading(true)
    try {
      const { blob, filename } = await withStepUp('download the latest backup', async (creds) => {
        const res = await fetch('/api/admin/backup/latest', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(creds),
        })
        if (!res.ok) {
          const data = await res.json().catch(() => ({})) as { error?: string; stepUpRequired?: boolean; totpRequired?: boolean }
          const err = new Error(data.error ?? 'Backup download failed') as ApiError
          err.status = res.status
          err.stepUpRequired = data.stepUpRequired
          err.totpRequired = data.totpRequired
          throw err
        }
        const match = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') ?? '')
        return { blob: await res.blob(), filename: match?.[1] ?? 'kudicircle-backup.db.gz' }
      })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = filename
      a.click()
      URL.revokeObjectURL(url)
      toast('Backup downloaded — store it somewhere private.', 'success')
    } catch (e) {
      if (!isStepUpCancelled(e)) toast(e instanceof Error ? e.message : 'Backup download failed', 'error')
    } finally {
      setDownloading(false)
    }
  }
  const stats = useMemo(() => {
    if (!data) return []
    const out: Stat[] = []
    collectStats(data, '', 0, out, 'system')
    // Backup/uptime first — that is what this tab is for.
    return out.sort((a, b) =>
      Number(/backup|uptime/i.test(b.key)) - Number(/backup|uptime/i.test(a.key)))
  }, [data])
  const backup = stats.filter((s) => /backup/i.test(s.key))
  const uptime = stats.filter((s) => /uptime|health/i.test(s.key))
  const rest = stats.filter((s) => !/backup|uptime|health/i.test(s.key))

  return (
    <div className="space-y-4">
      <section className={card} aria-label="System status">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="min-w-0 flex-1 text-lg font-extrabold text-slate-900 dark:text-white">
            ⚙️ System
          </h2>
          <button type="button" className={`${chip} shrink-0`} disabled={loading}
            onClick={refresh}>
            {loading ? 'Refreshing…' : '↻ Refresh'}
          </button>
        </div>
        <p className="mt-1 text-sm text-slate-500">
          Backup and uptime status reported by the master overview.
          Master admin only.
        </p>
      </section>
      {loading && !data && <ViewSkeleton label="Loading system status…" />}
      {error && !data && (
        <ErrorCard title="Could not load system status." error={error}
          onRetry={refresh} />
      )}
      {data && stats.length === 0 && (
        <EmptyState title="No backup or uptime status reported yet."
          hint="When the overview endpoint includes backup/uptime fields, they will appear here automatically." />
      )}
      {(backup.length > 0 || role === 'master') && (
        <section className={card} aria-label="Backups">
          <h3 className="mb-3 font-extrabold text-slate-900 dark:text-white">💾 Backups</h3>
          {backup.length > 0 && <StatGrid stats={backup} />}
          {/* Download is master-only (full DB export); the server
              enforces it too — non-master staff never see the link. */}
          {role === 'master' && (
            <div className="mt-3">
              <button type="button" className={btn} disabled={downloading}
                onClick={() => void downloadBackup()}>
                {downloading ? 'Preparing…' : '⬇ Download latest backup'}
              </button>
              {stepUpSheet}
              <p className="mt-2 text-xs text-slate-500">
                Master admin only, with password/authenticator confirmation.
                The backup contains the full database — store it somewhere
                private. Downloads are audit-logged.
              </p>
            </div>
          )}
        </section>
      )}
      {uptime.length > 0 && (
        <section className={card} aria-label="Uptime">
          <h3 className="mb-3 font-extrabold text-slate-900 dark:text-white">📈 Uptime &amp; health</h3>
          <StatGrid stats={uptime} />
        </section>
      )}
      {rest.length > 0 && (
        <section className={card} aria-label="Server details">
          <h3 className="mb-3 font-extrabold text-slate-900 dark:text-white">Server details</h3>
          <StatGrid stats={rest} />
        </section>
      )}
    </div>
  )
}

// --- Users & roles ---

type MasterUser = Rec & {
  id: number; name?: string; username?: string; email?: string
  avatarUrl?: string; isAdmin?: boolean; isBanned?: boolean
  emailVerified?: boolean; identityVerified?: boolean
  staffRole?: string; role?: string; createdAt?: string; lastSeen?: string
}

function userRole(u: MasterUser): StaffRole | 'member' {
  if (str(u.username).toLowerCase() === 'sadiqahmadnasir7') return 'master'
  return normalizeStaffRole(u.staffRole) ?? normalizeStaffRole(u.role)
    ?? (u.isAdmin ? 'admin' : 'member')
}

const ROLE_OPTIONS: { value: StaffRole | 'member'; label: string; hint: string }[] = [
  { value: 'member', label: 'Member', hint: 'No staff access.' },
  { value: 'moderator', label: 'Moderator', hint: 'Content and reports only.' },
  { value: 'admin', label: 'Admin', hint: 'Badges, money queues and site controls.' },
  { value: 'master', label: 'Master admin', hint: 'Everything, including roles and system.' },
]

function UsersTab({ me, role }: { me: MasterMe; role: StaffRole }) {
  const [users, setUsers] = useState<MasterUser[] | null>(null)
  const [q, setQ] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [target, setTarget] = useState<MasterUser | null>(null)
  const [newRole, setNewRole] = useState<StaffRole | 'member'>('member')
  const [saving, setSaving] = useState(false)
  const { withStepUp, stepUpSheet } = useStepUp()
  const [sheetError, setSheetError] = useState('')
  const [badgeUser, setBadgeUser] = useState<MasterUser | null>(null)

  const load = useCallback(async (query: string) => {
    setBusy(true); setError('')
    try {
      const data = await api<unknown>(
        `/api/master/users?q=${encodeURIComponent(query.trim())}`)
      setUsers(asList<MasterUser>(data, ['users', 'items', 'results']))
    } catch (e) {
      setError(errText(e))
    } finally { setBusy(false) }
  }, [])

  useEffect(() => { void load('') }, [load])

  const openRoleSheet = (u: MasterUser) => {
    setTarget(u); setNewRole(userRole(u)); setSheetError('')
  }

  const saveRole = async () => {
    if (!target) return
    setSaving(true); setSheetError('')
    try {
      await withStepUp(
        str(target.username)
          ? `change @${str(target.username)}'s staff role`
          : 'change this staff role',
        (creds) => api(`/api/master/users/${target.id}/role`, {
          method: 'POST',
          body: JSON.stringify({ role: newRole, ...creds }),
        }))
      toast(
        `${str(target.name) || `@${str(target.username)}`} is now ${
          newRole === 'member' ? 'a member (no staff role)' : ROLE_LABEL[newRole]}`,
        'success')
      setTarget(null)
      await load(q)
    } catch (e) {
      if (!isStepUpCancelled(e)) setSheetError(errText(e))
    } finally { setSaving(false) }
  }

  return (
    <div className="space-y-4">
      <section className={card} aria-label="Users and roles">
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">
          👥 Users &amp; roles
        </h2>
        <p className="mb-3 mt-1 text-sm text-slate-500">
          {role === 'master'
            ? 'Search anyone, then change their staff role. A step-up confirmation (password or authenticator code) protects every change.'
            : 'Search anyone and see their staff role. Only the master admin can change roles.'}
        </p>
        <SearchBar label="Search users" placeholder="Search name, @username or email…"
          value={q} onChange={setQ} onSubmit={() => void load(q)} busy={busy} />
      </section>

      {users === null && !error && <ViewSkeleton label="Loading users…" />}
      {error && (
        <ErrorCard title="Could not load users." error={error}
          onRetry={() => void load(q)} />
      )}
      {users !== null && users.length === 0 && !error && (
        <EmptyState title="No users match." hint="Try a shorter search." />
      )}
      {users !== null && users.length > 0 && (
        <section className={card} aria-label="User results">
          <ul className="divide-y divide-slate-100 dark:divide-slate-800">
            {users.map((u) => {
              const r = userRole(u)
              return (
                <li key={u.id} className="flex flex-col gap-2 py-3 sm:flex-row sm:items-center">
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    {str(u.avatarUrl)
                      ? <img src={str(u.avatarUrl)} alt="" width={80} height={80}
                          loading="lazy" className="h-10 w-10 shrink-0 rounded-full object-cover" />
                      : <span aria-hidden="true" className="grid h-10 w-10 shrink-0 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950">
                          {(str(u.name) || str(u.username) || '?').charAt(0).toUpperCase()}
                        </span>}
                    <div className="min-w-0">
                      <p className="flex flex-wrap items-center gap-1.5 font-bold text-slate-900 dark:text-white">
                        <span className="min-w-0 break-words">{str(u.name) || 'Unnamed'}</span>
                        {r !== 'member' && <RoleChip role={r} />}
                        {u.isBanned === true && (
                          <span className="rounded-full bg-red-100 px-2 py-0.5 text-xs font-bold text-red-700 dark:bg-red-950 dark:text-red-200">banned</span>
                        )}
                      </p>
                      <p className="break-all text-xs text-slate-500">
                        @{str(u.username)}{str(u.email) ? ` · ${str(u.email)}` : ''}
                        {str(u.createdAt) ? ` · joined ${str(u.createdAt)}` : ''}
                        {u.emailVerified === true ? ' · ✓ email' : ''}
                        {u.identityVerified === true ? ' · ✓ identity' : ''}
                      </p>
                    </div>
                  </div>
                  <span className="flex shrink-0 flex-wrap gap-2">
                    <button type="button" className={`${btnGhost} min-h-11 whitespace-nowrap`}
                      aria-label={`Assign or revoke badges for ${str(u.name) || str(u.username)}`}
                      onClick={() => setBadgeUser(u)}>
                      🏅 Badges
                    </button>
                    {role === 'master' && (
                      <button type="button" className={`${btnGhost} min-h-11 whitespace-nowrap`}
                        disabled={u.id === me.id}
                        title={u.id === me.id ? 'You cannot change your own role here' : undefined}
                        onClick={() => openRoleSheet(u)}>
                        {u.id === me.id ? 'Your role' : 'Change role'}
                      </button>
                    )}
                  </span>
                </li>
              )
            })}
          </ul>
        </section>
      )}

      {badgeUser && (
        <Suspense fallback={null}>
          <AdminUserBadgesSheet
            userId={badgeUser.id}
            userName={str(badgeUser.name) || str(badgeUser.username) || 'Unnamed'}
            username={str(badgeUser.username) || undefined}
            onClose={() => setBadgeUser(null)}
          />
        </Suspense>
      )}

      {target && (
        <ActionSheet label={`Change role for ${str(target.name) || str(target.username)}`}
          title="Change staff role" onClose={() => { if (!saving) setTarget(null) }}>
          <p className="break-words text-sm text-slate-500">
            <b className="text-slate-900 dark:text-white">
              {str(target.name) || 'Unnamed'}
            </b>{' '}
            <span className="break-all">@{str(target.username)}</span> is currently{' '}
            <b>{userRole(target) === 'member' ? 'a member' : ROLE_LABEL[userRole(target) as StaffRole]}</b>.
          </p>
          <div className="mt-3 space-y-2" role="radiogroup" aria-label="New staff role">
            {ROLE_OPTIONS.map((opt) => (
              <button key={opt.value} type="button" role="radio"
                aria-checked={newRole === opt.value}
                onClick={() => setNewRole(opt.value)}
                className={`flex min-h-11 w-full items-center gap-3 rounded-2xl border px-4 py-2.5 text-left transition ${
                  newRole === opt.value
                    ? 'border-amber-500 bg-amber-50 dark:border-amber-600 dark:bg-amber-950/40'
                    : 'border-slate-200 dark:border-slate-700'}`}>
                <span aria-hidden="true" className={`grid h-5 w-5 shrink-0 place-items-center rounded-full border-2 ${
                  newRole === opt.value ? 'border-amber-600 bg-amber-600 text-white' : 'border-slate-300 dark:border-slate-600'}`}>
                  {newRole === opt.value ? '✓' : ''}
                </span>
                <span className="min-w-0">
                  <span className="block text-sm font-extrabold text-slate-900 dark:text-white">{opt.label}</span>
                  <span className="block text-xs text-slate-500">{opt.hint}</span>
                </span>
              </button>
            ))}
          </div>
          <p className="mt-4 text-xs text-slate-500">
            Saving asks for a step-up confirmation (your password, or a
            fresh authenticator code if you use 2FA). Role changes are
            audit-logged.
          </p>
          {sheetError && (
            <p role="alert" className="mt-3 break-words rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-700 dark:bg-red-950 dark:text-red-200">
              {sheetError}
            </p>
          )}
          <div className="mt-4 flex flex-wrap gap-2">
            <button type="button" className={btn} disabled={saving}
              onClick={() => void saveRole()}>
              {saving ? 'Saving…' : 'Save role'}
            </button>
            <button type="button" className={btnGhost} disabled={saving}
              onClick={() => setTarget(null)}>
              Cancel
            </button>
          </div>
        </ActionSheet>
      )}
      {stepUpSheet}
    </div>
  )
}

// --- Badge threshold tuning (Top Fan / Social Star, master only) ---
//
// GET/PUT /api/master/badge-settings. The payload shape is tolerated:
// a flat object, nested groups ({topFan:{weekly,monthly,allTime},…}),
// a wrapper ({settings:{…}} / {thresholds:{…}}), or a list of
// {key, value} rows. Saving sends the same shape back with only the
// edited values changed, so unknown fields are preserved.

type SettingField = {
  id: string
  path: (string | number)[]
  group: string
  label: string
  kind: 'number' | 'boolean' | 'text'
  original: unknown
}

const SETTING_GROUP_LABEL: Record<string, string> = {
  topFan: '🔥 Top Fan',
  top_fan: '🔥 Top Fan',
  socialStar: '🌟 Social Star (Top Interaction)',
  social_star: '🌟 Social Star (Top Interaction)',
  topInteraction: '🌟 Social Star (Top Interaction)',
  top_interaction: '🌟 Social Star (Top Interaction)',
  weekly: '📅 Weekly',
  monthly: '🗓️ Monthly',
  allTime: '🏆 All-time',
  all_time: '🏆 All-time',
}

function settingGroup(path: (string | number)[], label: string): string {
  const joined = `${path.join(' ')} ${label}`
  if (/top.?fan/i.test(joined)) return '🔥 Top Fan'
  if (/social.?star|top.?interaction/i.test(joined)) {
    return '🌟 Social Star (Top Interaction)'
  }
  const first = String(path[0] ?? '')
  return SETTING_GROUP_LABEL[first] ?? prettyKey(first || 'Thresholds')
}

function collectSettingFields(
  value: unknown, path: (string | number)[], out: SettingField[],
) {
  if (Array.isArray(value)) {
    value.forEach((item, i) => {
      if (isRec(item)) {
        const valueKey = ['value', 'threshold', 'min', 'minimum', 'count', 'amount']
          .find((k) => k in item)
        const label = str(item.label) || str(item.name) || str(item.key) || `Setting ${i + 1}`
        if (valueKey) {
          const v = item[valueKey]
          out.push({
            id: [...path, i, valueKey].join('.'),
            path: [...path, i, valueKey],
            group: settingGroup([...path, str(item.key)], label),
            label: prettyKey(label),
            kind: typeof v === 'boolean' ? 'boolean'
              : typeof v === 'number' ? 'number' : 'text',
            original: v,
          })
          return
        }
      }
      collectSettingFields(item, [...path, i], out)
    })
    return
  }
  if (isRec(value)) {
    for (const [key, v] of Object.entries(value)) {
      if (isRec(v) || Array.isArray(v)) {
        collectSettingFields(v, [...path, key], out)
      } else if (v !== null && v !== undefined) {
        out.push({
          id: [...path, key].join('.'),
          path: [...path, key],
          group: settingGroup([...path, key], key),
          label: prettyKey(key),
          kind: typeof v === 'boolean' ? 'boolean'
            : typeof v === 'number' ? 'number' : 'text',
          original: v,
        })
      }
    }
  }
}

const CANONICAL_BADGE_SETTINGS = {
  topFan: { weekly: 10, monthly: 25, allTime: 100 },
  socialStar: { weekly: 20, monthly: 50, allTime: 200 },
}

function BadgeSettingsCard() {
  const [raw, setRaw] = useState<unknown>(null)
  const [wrapperKey, setWrapperKey] = useState<string | null>(null)
  const [fields, setFields] = useState<SettingField[]>([])
  const [draft, setDraft] = useState<Record<string, string | boolean>>({})
  const [created, setCreated] = useState(false)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)

  const applyData = useCallback((data: unknown) => {
    let payload: unknown = data
    let wrapper: string | null = null
    if (isRec(data)) {
      for (const key of ['settings', 'thresholds', 'badgeSettings', 'data', 'config']) {
        if (isRec(data[key]) || Array.isArray(data[key])) {
          payload = data[key]; wrapper = key; break
        }
      }
    }
    const found: SettingField[] = []
    collectSettingFields(payload, [], found)
    const isNew = found.length === 0
    const effective = isNew ? CANONICAL_BADGE_SETTINGS : payload
    const effectiveFields: SettingField[] = []
    collectSettingFields(effective, [], effectiveFields)
    setRaw(effective)
    setWrapperKey(isNew ? null : wrapper)
    setFields(effectiveFields)
    setCreated(isNew)
    setDraft(Object.fromEntries(effectiveFields.map((f) => [
      f.id,
      f.kind === 'boolean' ? f.original === true : String(f.original ?? ''),
    ])))
  }, [])

  const load = useCallback(async () => {
    setLoading(true); setError('')
    try {
      applyData(await api<unknown>('/api/master/badge-settings'))
    } catch (e) {
      setError(errText(e))
    } finally { setLoading(false) }
  }, [applyData])

  useEffect(() => { void load() }, [load])

  const dirty = fields.some((f) => {
    const v = draft[f.id]
    return f.kind === 'boolean'
      ? v !== (f.original === true)
      : String(v ?? '') !== String(f.original ?? '')
  })

  const save = async () => {
    for (const f of fields) {
      if (f.kind !== 'number') continue
      const n = Number(draft[f.id])
      if (String(draft[f.id]).trim() === '' || !Number.isFinite(n) || n < 0) {
        toast(`“${f.label}” must be a number of 0 or more`, 'error')
        return
      }
    }
    setSaving(true)
    try {
      const payload = JSON.parse(JSON.stringify(raw ?? {})) as Rec
      for (const f of fields) {
        let node: unknown = payload
        for (const seg of f.path.slice(0, -1)) {
          node = (node as Rec)[seg as string]
        }
        const last = f.path[f.path.length - 1]
        const v = draft[f.id]
        ;(node as Rec)[last as string] = f.kind === 'number' ? Number(v) : v
      }
      const body = wrapperKey ? { [wrapperKey]: payload } : payload
      const res = await api<unknown>('/api/master/badge-settings', {
        method: 'PUT', body: JSON.stringify(body),
      })
      toast('Badge thresholds saved', 'success')
      // Re-read from the response when it carries settings, else reload.
      const resKeys = isRec(res) ? Object.keys(res) : []
      const onlyAck = resKeys.length > 0 &&
        resKeys.every((k) => ['ok', 'success', 'message'].includes(k))
      if (res && !onlyAck && (isRec(res) || Array.isArray(res)) &&
          Object.keys(res as Rec).length > 0) applyData(res)
      else await load()
    } catch (e) {
      toast(errText(e), 'error')
    } finally { setSaving(false) }
  }

  const groups = useMemo(() => {
    const map = new Map<string, SettingField[]>()
    for (const f of fields) {
      const rows = map.get(f.group) ?? []
      rows.push(f); map.set(f.group, rows)
    }
    return [...map.entries()]
  }, [fields])

  return (
    <section className={card} aria-label="Top Fan and Social Star thresholds">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="min-w-0 flex-1 font-extrabold text-slate-900 dark:text-white">
          🎚️ Top Fan &amp; Social Star thresholds
        </h3>
        <span className="rounded-full bg-gradient-to-r from-amber-300 to-orange-400 px-3 py-1 text-xs font-extrabold text-amber-950">
          Master only
        </span>
      </div>
      <p className="mt-1 text-sm text-slate-500">
        Tune how much interaction earns the weekly, monthly and all-time
        Top Fan and Social Star (Top Interaction) badges. Lower numbers
        make the badges easier to earn; 0 usually disables a period —
        the server has the final say.
      </p>
      {loading && <div className="mt-3"><ViewSkeleton label="Loading badge thresholds…" /></div>}
      {error && !loading && (
        <div className="mt-3">
          <ErrorCard title="Could not load badge thresholds." error={error}
            onRetry={() => void load()} />
        </div>
      )}
      {!loading && !error && created && (
        <p role="status" className="mt-3 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
          No thresholds were returned yet, so starter values are shown.
          Saving creates them.
        </p>
      )}
      {!loading && !error && groups.map(([group, rows]) => (
        <div key={group} className="mt-4">
          <h4 className="text-sm font-extrabold text-slate-900 dark:text-white">{group}</h4>
          <div className="mt-2 grid gap-3 sm:grid-cols-3">
            {rows.map((f) => (
              f.kind === 'boolean' ? (
                <button key={f.id} type="button" aria-pressed={draft[f.id] === true}
                  onClick={() => setDraft({ ...draft, [f.id]: draft[f.id] !== true })}
                  className={`flex min-h-11 items-center justify-between gap-2 rounded-2xl border px-4 py-2.5 text-left text-sm font-bold ${
                    draft[f.id] === true
                      ? 'border-amber-500 bg-amber-50 text-amber-900 dark:border-amber-600 dark:bg-amber-950/40 dark:text-amber-100'
                      : 'border-slate-200 text-slate-600 dark:border-slate-700 dark:text-slate-300'}`}>
                  <span className="min-w-0 break-words">{f.label}</span>
                  <span aria-hidden="true">{draft[f.id] === true ? 'On' : 'Off'}</span>
                </button>
              ) : (
                <label key={f.id} className="block text-sm font-semibold">
                  <span className="break-words">{f.label}</span>
                  <input
                    className={`${input} mt-1`}
                    type={f.kind === 'number' ? 'number' : 'text'}
                    inputMode={f.kind === 'number' ? 'numeric' : undefined}
                    min={f.kind === 'number' ? 0 : undefined}
                    step={f.kind === 'number' ? 1 : undefined}
                    value={String(draft[f.id] ?? '')}
                    onChange={(e) => setDraft({ ...draft, [f.id]: e.target.value })}
                    aria-label={`${group} — ${f.label}`}
                  />
                </label>
              )
            ))}
          </div>
        </div>
      ))}
      {!loading && !error && fields.length > 0 && (
        <div className="mt-4 flex flex-wrap gap-2">
          <button type="button" className={btn} disabled={saving || !dirty}
            onClick={() => void save()}>
            {saving ? 'Saving…' : 'Save thresholds'}
          </button>
          <button type="button" className={btnGhost} disabled={saving || !dirty}
            onClick={() => void load()}>
            Reset
          </button>
        </div>
      )}
    </section>
  )
}

// --- Badges ---

type MasterBadge = Rec & {
  key: string; name?: string; icon?: string; description?: string
  desc?: string; criteria?: string; category?: string; tier?: string
  period?: string; window?: string; holders?: number; holderCount?: number
  manual?: boolean; custom?: boolean; isCustom?: boolean
}

const isTopBadge = (b: MasterBadge) =>
  /top.?fan|social.?star|top.?interaction/i.test(`${b.key} ${str(b.name)}`)

function badgePeriod(b: MasterBadge): string {
  const p = str(b.period) || str(b.window)
  if (p) return prettyKey(p)
  const m = `${b.key} ${str(b.name)}`.match(/weekly|monthly|all.?time/i)
  return m ? prettyKey(m[0]) : ''
}

type BadgeForm = {
  key: string; name: string; icon: string; description: string; criteria: string
}

const ICON_PRESETS = ['🏅', '🔥', '🌟', '👑', '💎', '🚀', '🎯', '🤝', '💼', '📣', '❤️', '⚡']

function BadgesTab({ role }: { role: StaffRole }) {
  const [badges, setBadges] = useState<MasterBadge[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [form, setForm] = useState<BadgeForm | null>(null)
  const [editingKey, setEditingKey] = useState<string | null>(null)
  const [formError, setFormError] = useState('')
  const [deleting, setDeleting] = useState<MasterBadge | null>(null)
  const [deleteError, setDeleteError] = useState('')
  const { withStepUp, stepUpSheet } = useStepUp()
  const [managing, setManaging] = useState<MasterBadge | null>(null)
  const [holders, setHolders] = useState<MasterUser[] | null>(null)
  const [holdersError, setHoldersError] = useState('')
  const [picked, setPicked] = useState<PickerUser | null>(null)
  const [note, setNote] = useState('')
  const [actionBusy, setActionBusy] = useState('')

  const load = useCallback(async () => {
    setBusy(true); setError('')
    try {
      const data = await api<unknown>('/api/master/badges')
      const rows = asList<MasterBadge>(data, ['badges', 'catalog', 'items'])
      rows.sort((a, b) =>
        Number(isTopBadge(b)) - Number(isTopBadge(a)) ||
        str(a.name).localeCompare(str(b.name)))
      setBadges(rows)
    } catch (e) {
      setError(errText(e))
    } finally { setBusy(false) }
  }, [])

  useEffect(() => { void load() }, [load])

  const loadHolders = useCallback(async (badge: MasterBadge) => {
    setHolders(null); setHoldersError('')
    try {
      const data = await api<unknown>(
        `/api/master/badges/${encodeURIComponent(badge.key)}/holders`)
      setHolders(asList<MasterUser>(data, ['holders', 'users', 'items']))
    } catch (e) {
      setHoldersError(errText(e)); setHolders([])
    }
  }, [])

  const openManage = (badge: MasterBadge) => {
    setManaging(badge); setPicked(null); setNote('')
    void loadHolders(badge)
  }

  const invalidateChips = (userId: number) => {
    void import('./Badges')
      .then((m) => m.invalidateBadgeCache(userId))
      .catch(() => { /* chips refresh on next load anyway */ })
  }

  const awardOrRevoke = async (action: 'award' | 'revoke', userId: number, label: string) => {
    if (!managing) return
    setActionBusy(`${action}-${userId}`)
    try {
      await api(
        `/api/master/badges/${encodeURIComponent(managing.key)}/${action}`,
        {
          method: 'POST',
          body: JSON.stringify(action === 'award'
            ? { userId, note: note.trim() }
            : { userId }),
        })
      toast(
        action === 'award'
          ? `${str(managing.name) || managing.key} awarded to ${label}`
          : `${str(managing.name) || managing.key} revoked from ${label}`,
        'success')
      invalidateChips(userId)
      if (action === 'award') { setPicked(null); setNote('') }
      await Promise.all([loadHolders(managing), load()])
    } catch (e) {
      toast(errText(e), 'error')
    } finally { setActionBusy('') }
  }

  const openCreate = () => {
    setEditingKey(null); setFormError('')
    setForm({ key: '', name: '', icon: '🏅', description: '', criteria: '' })
  }
  const openEdit = (b: MasterBadge) => {
    setEditingKey(b.key); setFormError('')
    setForm({
      key: b.key, name: str(b.name), icon: str(b.icon) || '🏅',
      description: str(b.description) || str(b.desc), criteria: str(b.criteria),
    })
  }

  const saveBadge = async () => {
    if (!form) return
    const key = form.key.trim().toLowerCase().replace(/[^a-z0-9_]+/g, '_')
    if (!key || !form.name.trim()) {
      setFormError('A badge needs a key and a name.')
      return
    }
    setBusy(true); setFormError('')
    const payload = {
      key, name: form.name.trim(), icon: form.icon.trim() || '🏅',
      description: form.description.trim(), desc: form.description.trim(),
      criteria: form.criteria.trim(),
    }
    try {
      if (editingKey) {
        await api(`/api/master/badges/${encodeURIComponent(editingKey)}`, {
          method: 'PUT', body: JSON.stringify(payload),
        })
        toast(`Badge “${payload.name}” updated`, 'success')
      } else {
        await api('/api/master/badges', {
          method: 'POST', body: JSON.stringify(payload),
        })
        toast(`Badge “${payload.name}” created`, 'success')
      }
      setForm(null); setEditingKey(null)
      await load()
    } catch (e) {
      setFormError(errText(e))
    } finally { setBusy(false) }
  }

  const deleteBadge = async () => {
    if (!deleting) return
    setBusy(true); setDeleteError('')
    try {
      await withStepUp(`delete the “${str(deleting.name) || deleting.key}” badge`, (creds) =>
        api(`/api/master/badges/${encodeURIComponent(deleting.key)}`, {
          method: 'DELETE',
          body: JSON.stringify({ ...creds }),
        }))
      toast(`Badge “${str(deleting.name) || deleting.key}” deleted`, 'success')
      setDeleting(null)
      await load()
    } catch (e) {
      if (!isStepUpCancelled(e)) setDeleteError(errText(e))
    } finally { setBusy(false) }
  }

  return (
    <div className="space-y-4">
      {role === 'master' && <BadgeSettingsCard />}

      <section className={card} aria-label="Badge catalog">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="min-w-0 flex-1 text-lg font-extrabold text-slate-900 dark:text-white">
            🏅 Badges
          </h2>
          <button type="button" className={`${chip} shrink-0`} disabled={busy}
            onClick={() => void load()}>
            ↻ Refresh
          </button>
          <button type="button" className={`${btn} shrink-0`} onClick={openCreate}>
            + New badge
          </button>
        </div>
        <p className="mt-1 text-sm text-slate-500">
          Create custom badges, edit them, and award or revoke them for
          any member. Top Fan and Social Star badges are pinned first.
        </p>
      </section>

      {badges === null && !error && <ViewSkeleton label="Loading badges…" />}
      {error && (
        <ErrorCard title="Could not load badges." error={error}
          onRetry={() => void load()} />
      )}
      {badges !== null && badges.length === 0 && !error && (
        <EmptyState title="No badges yet."
          hint="Create the first custom badge with the button above." />
      )}
      {badges !== null && badges.length > 0 && (
        <div className="grid gap-3 sm:grid-cols-2">
          {badges.map((b) => {
            const period = badgePeriod(b)
            const holderCount = num(b.holders) ?? num(b.holderCount)
            return (
              <article key={b.key} className={card}
                aria-label={`${str(b.name) || b.key} badge`}>
                <div className="flex items-start gap-3">
                  <span aria-hidden="true" className={`grid h-12 w-12 shrink-0 place-items-center rounded-2xl border text-2xl ${
                    isTopBadge(b)
                      ? 'border-pink-300 bg-gradient-to-br from-pink-100 to-violet-100 dark:border-pink-800 dark:from-pink-950 dark:to-violet-950'
                      : 'border-amber-200 bg-amber-50 dark:border-amber-900 dark:bg-amber-950'}`}>
                    {str(b.icon) || '🏅'}
                  </span>
                  <div className="min-w-0 flex-1">
                    <h3 className="break-words font-extrabold text-slate-900 dark:text-white">
                      {str(b.name) || b.key}
                    </h3>
                    <p className="break-all font-mono text-xs text-slate-500">{b.key}</p>
                    <p className="mt-1 flex flex-wrap gap-1.5">
                      {period && (
                        <span className="rounded-full bg-pink-100 px-2 py-0.5 text-[11px] font-extrabold text-pink-700 dark:bg-pink-950 dark:text-pink-200">{period}</span>
                      )}
                      {str(b.category) && (
                        <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-extrabold capitalize text-slate-600 dark:bg-slate-800 dark:text-slate-300">{str(b.category)}</span>
                      )}
                      {str(b.tier) && (
                        <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-extrabold capitalize text-slate-600 dark:bg-slate-800 dark:text-slate-300">{str(b.tier)}</span>
                      )}
                      {(b.custom === true || b.isCustom === true) && (
                        <span className="rounded-full bg-violet-100 px-2 py-0.5 text-[11px] font-extrabold text-violet-700 dark:bg-violet-950 dark:text-violet-200">Custom</span>
                      )}
                      {holderCount !== null && (
                        <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-extrabold text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                          {holderCount.toLocaleString()} holder{holderCount === 1 ? '' : 's'}
                        </span>
                      )}
                    </p>
                  </div>
                </div>
                {(str(b.description) || str(b.desc)) && (
                  <p className="mt-2 break-words text-sm text-slate-600 dark:text-slate-300">
                    {str(b.description) || str(b.desc)}
                  </p>
                )}
                {str(b.criteria) && (
                  <p className="mt-1 break-words text-sm text-slate-500">
                    <b className="text-slate-700 dark:text-slate-200">How to earn:</b> {str(b.criteria)}
                  </p>
                )}
                <div className="mt-3 flex flex-wrap gap-2">
                  <button type="button" className={btn} onClick={() => openManage(b)}>
                    Holders / award
                  </button>
                  <button type="button" className={btnGhost} onClick={() => openEdit(b)}>
                    Edit
                  </button>
                  <button type="button" className={btnDanger}
                    onClick={() => { setDeleting(b); setDeleteError('') }}>
                    Delete
                  </button>
                </div>
              </article>
            )
          })}
        </div>
      )}

      {form && (
        <ActionSheet label={editingKey ? 'Edit badge' : 'Create custom badge'}
          title={editingKey ? 'Edit badge' : 'Create custom badge'}
          onClose={() => { if (!busy) setForm(null) }}>
          <div className="space-y-3">
            <label className="block text-sm font-semibold">
              Key {editingKey && <span className="font-normal text-slate-500">(cannot change)</span>}
              <input className={`${input} mt-1 font-mono`} value={form.key}
                disabled={!!editingKey} autoCapitalize="none" autoCorrect="off"
                spellCheck={false} placeholder="e.g. community_helper"
                onChange={(e) => setForm({ ...form, key: e.target.value })} />
            </label>
            <label className="block text-sm font-semibold">
              Name
              <input className={`${input} mt-1`} value={form.name} maxLength={80}
                placeholder="e.g. Community Helper"
                onChange={(e) => setForm({ ...form, name: e.target.value })} />
            </label>
            <div>
              <label className="block text-sm font-semibold" htmlFor="master-badge-icon">
                Icon
              </label>
              <div className="mt-1 flex flex-wrap items-center gap-2">
                <input id="master-badge-icon" className={`${input} w-20 shrink-0 text-center text-xl`}
                  value={form.icon} maxLength={8}
                  onChange={(e) => setForm({ ...form, icon: e.target.value })} />
                {ICON_PRESETS.map((icon) => (
                  <button key={icon} type="button" aria-label={`Use ${icon} icon`}
                    aria-pressed={form.icon === icon}
                    onClick={() => setForm({ ...form, icon })}
                    className={`grid h-11 w-11 shrink-0 place-items-center rounded-full text-xl transition ${
                      form.icon === icon
                        ? 'bg-amber-100 ring-2 ring-amber-500 dark:bg-amber-950'
                        : 'bg-slate-100 dark:bg-slate-800'}`}>
                    {icon}
                  </button>
                ))}
              </div>
            </div>
            <label className="block text-sm font-semibold">
              Description
              <textarea className={`${input} mt-1`} rows={2} maxLength={300}
                value={form.description}
                placeholder="What this badge celebrates"
                onChange={(e) => setForm({ ...form, description: e.target.value })} />
            </label>
            <label className="block text-sm font-semibold">
              Criteria
              <textarea className={`${input} mt-1`} rows={2} maxLength={300}
                value={form.criteria}
                placeholder="How a member earns it"
                onChange={(e) => setForm({ ...form, criteria: e.target.value })} />
            </label>
            {formError && (
              <p role="alert" className="break-words rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-700 dark:bg-red-950 dark:text-red-200">
                {formError}
              </p>
            )}
            <div className="flex flex-wrap gap-2">
              <button type="button" className={btn} disabled={busy}
                onClick={() => void saveBadge()}>
                {busy ? 'Saving…' : editingKey ? 'Save badge' : 'Create badge'}
              </button>
              <button type="button" className={btnGhost} disabled={busy}
                onClick={() => setForm(null)}>
                Cancel
              </button>
            </div>
          </div>
        </ActionSheet>
      )}

      {deleting && (
        <ActionSheet label={`Delete ${str(deleting.name) || deleting.key} badge`}
          title="Delete badge"
          onClose={() => { if (!busy) setDeleting(null) }}>
          <p className="break-words text-sm text-slate-500">
            Delete <b className="text-slate-900 dark:text-white">
              {str(deleting.icon)} {str(deleting.name) || deleting.key}
            </b>? Members who hold it may lose it. This cannot be undone
            from here.
          </p>
          <p className="mt-4 text-xs text-slate-500">
            Deleting asks for a step-up confirmation (your password, or a
            fresh authenticator code if you use 2FA).
          </p>
          {deleteError && (
            <p role="alert" className="mt-3 break-words rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-700 dark:bg-red-950 dark:text-red-200">
              {deleteError}
            </p>
          )}
          <div className="mt-4 flex flex-wrap gap-2">
            <button type="button" className={btnDanger}
              disabled={busy}
              onClick={() => void deleteBadge()}>
              {busy ? 'Deleting…' : 'Delete badge'}
            </button>
            <button type="button" className={btnGhost} disabled={busy}
              onClick={() => setDeleting(null)}>
              Cancel
            </button>
          </div>
        </ActionSheet>
      )}

      {stepUpSheet}

      {managing && (
        <ActionSheet
          label={`${str(managing.name) || managing.key} holders and awarding`}
          title={`${str(managing.icon) || '🏅'} ${str(managing.name) || managing.key}`}
          onClose={() => setManaging(null)}>
          <div className="space-y-4">
            <div>
              <UserPicker label="Award to / revoke from"
                placeholder="Search by name or @username…"
                selected={picked} onSelect={setPicked} />
              <label className="mt-3 block text-sm font-semibold">
                Note (optional, shown with the badge)
                <input className={`${input} mt-1`} value={note} maxLength={200}
                  placeholder="e.g. Top fan this week — thank you!"
                  onChange={(e) => setNote(e.target.value)} />
              </label>
              <div className="mt-3 flex flex-wrap gap-2">
                <button type="button" className={btn} disabled={!picked || !!actionBusy}
                  onClick={() => picked && void awardOrRevoke('award', picked.id, picked.name)}>
                  {actionBusy.startsWith('award') ? 'Awarding…' : 'Award badge'}
                </button>
                <button type="button" className={btnGhost} disabled={!picked || !!actionBusy}
                  onClick={() => picked && void awardOrRevoke('revoke', picked.id, picked.name)}>
                  {actionBusy.startsWith('revoke') ? 'Revoking…' : 'Revoke from picked user'}
                </button>
              </div>
            </div>
            <div>
              <h3 className="text-sm font-extrabold text-slate-900 dark:text-white">
                Holders{holders ? ` (${holders.length})` : ''}
              </h3>
              {holders === null && (
                <p role="status" className="mt-2 text-sm text-slate-500">Loading holders…</p>
              )}
              {holdersError && (
                <p role="alert" className="mt-2 break-words text-sm font-semibold text-red-600 dark:text-red-300">
                  {holdersError}
                </p>
              )}
              {holders !== null && holders.length === 0 && !holdersError && (
                <p className="mt-2 text-sm text-slate-500">Nobody holds this badge yet.</p>
              )}
              {holders !== null && holders.length > 0 && (
                <ul className="mt-2 divide-y divide-slate-100 dark:divide-slate-800">
                  {holders.map((h) => (
                    <li key={h.id} className="flex flex-wrap items-center gap-2 py-2.5">
                      <span className="min-w-0 flex-1">
                        <span className="block break-words text-sm font-bold text-slate-900 dark:text-white">
                          {str(h.name) || 'Unnamed'}
                        </span>
                        <span className="block break-all text-xs text-slate-500">
                          @{str(h.username)}
                          {str(h.awardedAt) ? ` · awarded ${str(h.awardedAt)}` : ''}
                          {str(h.note) ? ` · ${str(h.note)}` : ''}
                        </span>
                      </span>
                      <button type="button" className={btnGhost}
                        disabled={!!actionBusy}
                        onClick={() => void awardOrRevoke(
                          'revoke', h.id, str(h.name) || `@${str(h.username)}`)}>
                        {actionBusy === `revoke-${h.id}` ? 'Revoking…' : 'Revoke'}
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </div>
        </ActionSheet>
      )}
    </div>
  )
}

// --- Content moderation (posts / groups / jobs / services / market / reports) ---

type ContentType = 'posts' | 'groups' | 'jobs' | 'services' | 'market' | 'reports'

const CONTENT_META: Record<ContentType, {
  label: string; icon: string; singular: string; hint: string
}> = {
  posts: { label: 'Content', icon: '📝', singular: 'post', hint: 'Search and remove posts that break the rules.' },
  groups: { label: 'Groups', icon: '👨‍👩‍👧', singular: 'group', hint: 'Search groups and remove ones that break the rules.' },
  jobs: { label: 'Jobs', icon: '💼', singular: 'job', hint: 'Search job posts and remove scams or spam.' },
  services: { label: 'Services', icon: '🛠️', singular: 'service', hint: 'Search freelancer services and remove bad listings.' },
  market: { label: 'Market', icon: '🛍️', singular: 'listing', hint: 'Search marketplace listings and remove bad ones.' },
  reports: { label: 'Reports', icon: '🚩', singular: 'report', hint: 'Member reports waiting for a moderator. Deleting a report clears it from the queue.' },
}

const CONTENT_TITLE_KEYS = ['title', 'name', 'subject', 'reason', 'headline']
const CONTENT_BODY_KEYS = ['body', 'description', 'details', 'snapshot', 'text', 'bio']
const CONTENT_META_KEYS = [
  'author', 'authorUsername', 'username', 'owner', 'seller', 'creator',
  'reporter', 'targetType', 'targetId', 'targetUser', 'status', 'category',
  'priceNaira', 'priceKobo', 'budgetKobo', 'members', 'createdAt',
]

function contentTitle(item: Rec, type: ContentType): string {
  for (const key of CONTENT_TITLE_KEYS) {
    if (str(item[key])) return str(item[key])
  }
  const body = CONTENT_BODY_KEYS.map((k) => str(item[k])).find(Boolean)
  if (body) return body.length > 80 ? `${body.slice(0, 80)}…` : body
  return `${prettyKey(CONTENT_META[type].singular)} #${String(item.id ?? '?')}`
}

function ContentTab({ type }: { type: ContentType }) {
  const meta = CONTENT_META[type]
  const [items, setItems] = useState<Rec[] | null>(null)
  const [q, setQ] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [deleting, setDeleting] = useState<Rec | null>(null)
  const [deleteBusy, setDeleteBusy] = useState(false)
  const [deleteError, setDeleteError] = useState('')
  const { withStepUp, stepUpSheet } = useStepUp()

  const load = useCallback(async (query: string) => {
    setBusy(true); setError('')
    try {
      const params = new URLSearchParams({ type, q: query.trim() })
      const data = await api<unknown>(`/api/master/content?${params}`)
      setItems(asList<Rec>(data, ['items', 'content', 'results', type, 'reports']))
    } catch (e) {
      setError(errText(e))
    } finally { setBusy(false) }
  }, [type])

  useEffect(() => { void load('') }, [load])

  const deleteItem = async () => {
    if (!deleting) return
    setDeleteBusy(true); setDeleteError('')
    try {
      // Group hard-delete requires step-up; other types succeed on
      // the first attempt and never see the prompt.
      await withStepUp(`delete this ${meta.singular}`, (creds) =>
        api(
          `/api/master/content/${type}/${encodeURIComponent(String(deleting.id))}/delete`,
          { method: 'POST', body: JSON.stringify({ ...creds }) }))
      toast(`${prettyKey(meta.singular)} deleted`, 'success')
      setItems((rows) => (rows ?? []).filter((r) => r.id !== deleting.id))
      setDeleting(null)
    } catch (e) {
      if (!isStepUpCancelled(e)) setDeleteError(errText(e))
    } finally { setDeleteBusy(false) }
  }

  return (
    <div className="space-y-4">
      <section className={card} aria-label={`${meta.label} moderation`}>
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">
          {meta.icon} {meta.label}
        </h2>
        <p className="mb-3 mt-1 text-sm text-slate-500">{meta.hint}</p>
        <SearchBar label={`Search ${meta.label.toLowerCase()}`}
          placeholder={`Search ${meta.label.toLowerCase()}…`}
          value={q} onChange={setQ} onSubmit={() => void load(q)} busy={busy} />
      </section>

      {items === null && !error && <ViewSkeleton label={`Loading ${meta.label.toLowerCase()}…`} />}
      {error && (
        <ErrorCard title={`Could not load ${meta.label.toLowerCase()}.`}
          error={error} onRetry={() => void load(q)} />
      )}
      {items !== null && items.length === 0 && !error && (
        <EmptyState
          title={type === 'reports' ? 'No reports waiting. 🎉' : `No ${meta.label.toLowerCase()} match.`}
          hint={q ? 'Try a shorter search.' : undefined} />
      )}
      {items !== null && items.length > 0 && (
        <section className={card} aria-label={`${meta.label} results`}>
          <p className="mb-1 text-sm font-semibold text-slate-500">
            {items.length.toLocaleString()} {meta.singular}{items.length === 1 ? '' : 's'}
          </p>
          <ul className="divide-y divide-slate-100 dark:divide-slate-800">
            {items.map((item, i) => {
              const title = contentTitle(item, type)
              const body = CONTENT_BODY_KEYS.map((k) => str(item[k])).find(Boolean) ?? ''
              const metaLine = CONTENT_META_KEYS
                .filter((k) => item[k] !== undefined && item[k] !== '' && item[k] !== null)
                .slice(0, 6)
                .map((k) => `${prettyKey(k)}: ${formatValue(k, item[k])}`)
                .join(' · ')
              return (
                <li key={String(item.id ?? i)} className="py-3">
                  <div className="flex flex-wrap items-start gap-2">
                    <div className="min-w-0 flex-1">
                      <p className="break-words font-bold text-slate-900 dark:text-white">
                        {title}
                        <span className="ml-2 text-xs font-semibold text-slate-400">
                          #{String(item.id ?? '?')}
                        </span>
                      </p>
                      {body && body !== title && (
                        <p className="mt-1 line-clamp-3 whitespace-pre-wrap break-words text-sm text-slate-600 dark:text-slate-300">
                          {body}
                        </p>
                      )}
                      {metaLine && (
                        <p className="mt-1 break-words text-xs text-slate-500">{metaLine}</p>
                      )}
                    </div>
                    <button type="button" className={`${btnDanger} shrink-0`}
                      onClick={() => { setDeleting(item); setDeleteError('') }}>
                      {type === 'reports' ? 'Clear report' : 'Delete'}
                    </button>
                  </div>
                </li>
              )
            })}
          </ul>
        </section>
      )}

      {deleting && (
        <ActionSheet
          label={`Delete ${meta.singular} ${String(deleting.id ?? '')}`}
          title={type === 'reports' ? 'Clear this report?' : `Delete this ${meta.singular}?`}
          onClose={() => { if (!deleteBusy) setDeleting(null) }}>
          <p className="break-words text-sm text-slate-500">
            <b className="text-slate-900 dark:text-white">
              {contentTitle(deleting, type)}
            </b>{' '}
            (#{String(deleting.id ?? '?')}) will be removed
            {type === 'reports'
              ? ' from the moderation queue.'
              : ' for everyone. This cannot be undone from here.'}
          </p>
          {deleteError && (
            <p role="alert" className="mt-3 break-words rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-700 dark:bg-red-950 dark:text-red-200">
              {deleteError}
            </p>
          )}
          <div className="mt-4 flex flex-wrap gap-2">
            <button type="button" className={btnDanger} disabled={deleteBusy}
              onClick={() => void deleteItem()}>
              {deleteBusy ? 'Deleting…' : type === 'reports' ? 'Clear report' : `Delete ${meta.singular}`}
            </button>
            <button type="button" className={btnGhost} disabled={deleteBusy}
              onClick={() => setDeleting(null)}>
              Cancel
            </button>
          </div>
        </ActionSheet>
      )}
      {stepUpSheet}
    </div>
  )
}

// --- Site: maintenance (reused card) + announcement + feature flags ---
// Announcement/flags components are not exported from Platform.tsx, so
// this talks to the same existing endpoints the Settings admin uses.

type FeatureFlag = { key: string; enabled: boolean; description: string }

// --- Social sign-in config status (master only; secrets stay in env) ---

type OAuthProviderStatus = {
  provider: string; label: string; configured: boolean; callbackUrl: string
  clientIdEnv: string; secretEnv: string; linkedCount: number
}

function SocialLoginCard() {
  const [providers, setProviders] = useState<OAuthProviderStatus[] | null>(null)
  useEffect(() => {
    api<{ providers: OAuthProviderStatus[] }>('/api/master/oauth')
      .then((r) => setProviders(r.providers))
      .catch(() => setProviders(null)) // admins below master simply don't see it
  }, [])
  if (!providers) return null
  return (
    <section className={card} aria-label="Social sign-in">
      <h2 className="font-extrabold text-slate-900 dark:text-white">🔐 Social sign-in</h2>
      <p className="mt-1 text-sm text-slate-500">
        Google, GitHub, Facebook and X sign-in. A provider goes live when its client ID and
        secret are set in the server environment — secrets are never stored in the database or
        shown here. Full steps: <span className="font-mono">docs/social-login-setup.md</span> in the repo.
      </p>
      <ul className="mt-3 space-y-3">
        {providers.map((p) => (
          <li key={p.provider} className="rounded-2xl bg-slate-50 px-4 py-3 dark:bg-slate-800/60">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-bold text-slate-900 dark:text-white">{p.label}</span>
              <span className={`rounded-full px-2.5 py-0.5 text-xs font-bold ${p.configured
                ? 'bg-green-100 text-green-700 dark:bg-green-950 dark:text-green-300'
                : 'bg-slate-200 text-slate-600 dark:bg-slate-700 dark:text-slate-300'}`}>
                {p.configured ? '● Live' : '○ Not configured'}
              </span>
              <span className="text-xs text-slate-500">{p.linkedCount} linked account(s)</span>
            </div>
            <p className="mt-2 break-all text-xs text-slate-500">
              Callback URL: <span className="font-mono">{p.callbackUrl}</span>
            </p>
            {!p.configured && (
              <p className="mt-1 break-all text-xs text-slate-500">
                Set <span className="font-mono">{p.clientIdEnv}</span> and{' '}
                <span className="font-mono">{p.secretEnv}</span> on the server, then restart.
              </p>
            )}
          </li>
        ))}
      </ul>
    </section>
  )
}

function SiteTab() {
  const [annText, setAnnText] = useState('')
  const [annLevel, setAnnLevel] = useState('info')
  const [flags, setFlags] = useState<FeatureFlag[]>([])
  const [flagKey, setFlagKey] = useState('')
  const [flagDesc, setFlagDesc] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    setError('')
    const [ann, fl] = await Promise.all([
      api<{ announcement: { text: string; level: string } | null }>(
        '/api/public/announcement'),
      api<{ flags: FeatureFlag[] }>('/api/admin/platform/feature-flags'),
    ])
    if (ann.announcement) {
      setAnnText(ann.announcement.text)
      setAnnLevel(ann.announcement.level || 'info')
    }
    setFlags(fl.flags ?? [])
  }, [])

  useEffect(() => {
    load().catch((e) => setError(errText(e)))
  }, [load])

  const run = async (fn: () => Promise<unknown>, ok: string) => {
    setBusy(true)
    try {
      await fn()
      toast(ok, 'success')
      await load()
    } catch (e) {
      toast(errText(e), 'error')
    } finally { setBusy(false) }
  }

  return (
    <div className="space-y-4">
      <LazySection label="Loading maintenance controls…">
        <MaintenanceCard />
      </LazySection>

      <SocialLoginCard />

      <section className={card} aria-label="Announcement banner">
        <h2 className="font-extrabold text-slate-900 dark:text-white">
          📣 Announcement banner
        </h2>
        <p className="mt-1 text-sm text-slate-500">
          Shown to everyone, signed in or not. Empty text clears it.
        </p>
        <label className="mt-3 block text-sm font-semibold">
          Announcement
          <input className={`${input} mt-1`} value={annText} maxLength={500}
            placeholder="e.g. New badges are live — check your profile!"
            onChange={(e) => setAnnText(e.target.value)} />
        </label>
        <div className="mt-3 flex flex-wrap items-end gap-2">
          <label className="text-sm font-semibold">
            Level
            <select className={`${input} mt-1 w-auto`} value={annLevel}
              onChange={(e) => setAnnLevel(e.target.value)}>
              <option value="info">Info</option>
              <option value="warning">Warning</option>
              <option value="critical">Critical</option>
            </select>
          </label>
          <button type="button" className={btn} disabled={busy}
            onClick={() => void run(
              () => api('/api/admin/platform/announcement', {
                method: 'PUT',
                body: JSON.stringify({ text: annText, level: annLevel }),
              }),
              annText.trim() ? 'Announcement saved' : 'Announcement cleared')}>
            Save announcement
          </button>
          {annText && (
            <button type="button" className={btnGhost} disabled={busy}
              onClick={() => void run(
                () => api('/api/admin/platform/announcement', {
                  method: 'PUT',
                  body: JSON.stringify({ text: '', level: annLevel }),
                }),
                'Announcement cleared')}>
              Clear
            </button>
          )}
        </div>
      </section>

      <section className={card} aria-label="Feature flags">
        <h2 className="font-extrabold text-slate-900 dark:text-white">
          🚦 Feature flags
        </h2>
        {error && (
          <p role="alert" className="mt-2 break-words text-sm font-semibold text-red-600 dark:text-red-300">
            {error}
          </p>
        )}
        {flags.length === 0 && !error && (
          <p className="mt-2 text-sm text-slate-500">No feature flags yet.</p>
        )}
        <ul className="mt-2 divide-y divide-slate-100 dark:divide-slate-800">
          {flags.map((f) => (
            <li key={f.key} className="flex flex-wrap items-center gap-2 py-2.5">
              <span className="min-w-0 flex-1">
                <span className="block break-all font-mono text-sm font-bold text-slate-900 dark:text-white">
                  {f.key}
                </span>
                {f.description && (
                  <span className="block break-words text-sm text-slate-500">{f.description}</span>
                )}
              </span>
              <button type="button" aria-pressed={f.enabled} disabled={busy}
                aria-label={`Feature flag ${f.key}, currently ${f.enabled ? 'on' : 'off'}`}
                onClick={() => void run(
                  () => api(`/api/admin/platform/feature-flags/${encodeURIComponent(f.key)}`, {
                    method: 'PUT',
                    body: JSON.stringify({ enabled: !f.enabled, description: f.description }),
                  }),
                  `Flag ${f.key} turned ${f.enabled ? 'off' : 'on'}`)}
                className={`min-h-11 shrink-0 rounded-full px-4 py-2 text-sm font-extrabold ${
                  f.enabled
                    ? 'bg-green-100 text-green-800 dark:bg-green-950 dark:text-green-200'
                    : 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300'}`}>
                {f.enabled ? 'On' : 'Off'}
              </button>
              <button type="button" className={`${btnGhost} shrink-0`} disabled={busy}
                aria-label={`Delete flag ${f.key}`}
                onClick={() => void run(
                  () => api(`/api/admin/platform/feature-flags/${encodeURIComponent(f.key)}`,
                    { method: 'DELETE' }),
                  'Flag deleted')}>
                Delete
              </button>
            </li>
          ))}
        </ul>
        <form className="mt-4 grid gap-2 sm:grid-cols-[1fr_1fr_auto]"
          onSubmit={(e) => {
            e.preventDefault()
            void run(async () => {
              await api(
                `/api/admin/platform/feature-flags/${encodeURIComponent(flagKey.trim())}`,
                {
                  method: 'PUT',
                  body: JSON.stringify({ enabled: false, description: flagDesc }),
                })
              setFlagKey(''); setFlagDesc('')
            }, 'Flag created (off)')
          }}>
          <label className="text-sm font-semibold">
            New flag key
            <input className={`${input} mt-1 font-mono`} value={flagKey}
              autoCapitalize="none" autoCorrect="off" spellCheck={false}
              placeholder="e.g. new_checkout"
              onChange={(e) => setFlagKey(e.target.value)} />
          </label>
          <label className="text-sm font-semibold">
            Description
            <input className={`${input} mt-1`} value={flagDesc} maxLength={300}
              onChange={(e) => setFlagDesc(e.target.value)} />
          </label>
          <button type="submit" className={`${btn} self-end`}
            disabled={busy || !flagKey.trim()}>
            Add flag
          </button>
        </form>
      </section>
    </div>
  )
}

// --- Audit (existing audit-log endpoints) ---

type AuditEntry = Rec & {
  id: number; adminName?: string; adminUsername?: string; action?: string
  targetType?: string; targetId?: number; detail?: string; createdAt?: string
}

function AuditTab() {
  const [entries, setEntries] = useState<AuditEntry[] | null>(null)
  const [q, setQ] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [selected, setSelected] = useState<AuditEntry | null>(null)

  const load = useCallback(async (query: string) => {
    setBusy(true); setError('')
    try {
      const params = new URLSearchParams({ limit: '50' })
      if (query.trim()) params.set('q', query.trim())
      try {
        const data = await api<{ entries: AuditEntry[] }>(
          `/api/admin/audit-log?${params}`)
        setEntries(data.entries ?? [])
      } catch (e) {
        if ((e as { status?: number }).status !== 404) throw e
        const data = await api<{ entries: AuditEntry[] }>(
          '/api/admin/platform/audit-log?limit=50')
        setEntries(data.entries ?? [])
      }
    } catch (e) {
      setError(errText(e))
    } finally { setBusy(false) }
  }, [])

  useEffect(() => { void load('') }, [load])

  return (
    <div className="space-y-4">
      <section className={card} aria-label="Audit log">
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">
          🧾 Audit log
        </h2>
        <p className="mb-3 mt-1 text-sm text-slate-500">
          Recorded staff actions, newest first. The full filterable log
          with detail cards lives in the Classic admin tab.
        </p>
        <SearchBar label="Search audit log"
          placeholder="Search action, detail or admin…"
          value={q} onChange={setQ} onSubmit={() => void load(q)} busy={busy} />
      </section>
      {entries === null && !error && <ViewSkeleton label="Loading audit log…" />}
      {error && (
        <ErrorCard title="Could not load the audit log." error={error}
          onRetry={() => void load(q)} />
      )}
      {entries !== null && entries.length === 0 && !error && (
        <EmptyState title="No audit entries match." />
      )}
      {entries !== null && entries.length > 0 && (
        <section className={card} aria-label="Audit entries">
          <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
            {entries.map((e) => (
              <li key={e.id}>
                <button type="button" onClick={() => setSelected(e)}
                  aria-label={`View audit detail: ${str(e.action) || 'action'} by ${str(e.adminName) || 'staff'}`}
                  className="min-h-11 w-full break-words rounded-2xl px-2 py-2.5 text-left hover:bg-slate-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:hover:bg-slate-800">
                  <span className="font-mono font-semibold text-slate-900 dark:text-white">
                    {str(e.action) || 'action'}
                  </span>{' '}
                  by {str(e.adminName) || 'staff'}
                  {str(e.adminUsername) ? ` (@${str(e.adminUsername)})` : ''}
                  {str(e.targetType)
                    ? ` · ${str(e.targetType)}${e.targetId ? ` #${e.targetId}` : ''}`
                    : ''}
                  {str(e.detail) && (
                    <span className="text-slate-500"> · {str(e.detail)}</span>
                  )}
                  <span className="block text-xs text-slate-500">
                    {str(e.createdAt)} UTC
                  </span>
                  <span className="mt-1 block text-xs font-bold text-amber-700 dark:text-amber-400">Tap for detail ›</span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {selected && (
        <Suspense fallback={null}>
          <AuditDetailSheet
            entry={{
              id: selected.id,
              adminId: Number((selected as Rec).adminId ?? 0),
              adminName: str(selected.adminName), adminUsername: str(selected.adminUsername) || undefined,
              action: str(selected.action), targetType: str(selected.targetType),
              targetId: selected.targetId ?? 0, detail: str(selected.detail),
              createdAt: str(selected.createdAt),
            }}
            onClose={() => setSelected(null)} />
        </Suspense>
      )}
    </div>
  )
}

// --- Panel shell ---

type TabKey =
  | 'overview' | 'analytics' | 'users' | 'badges' | 'posts' | 'groups' | 'jobs'
  | 'services' | 'market' | 'money' | 'reports' | 'site' | 'audit'
  | 'system' | 'classic'

type TabDef = { key: TabKey; label: string; icon: string; minRank: number }

const TABS: TabDef[] = [
  { key: 'overview', label: 'Overview', icon: '🏠', minRank: 1 },
  { key: 'analytics', label: 'Analytics', icon: '📈', minRank: 2 },
  { key: 'money', label: 'Escrow', icon: '🔐', minRank: 2 },
  { key: 'users', label: 'Users & Roles', icon: '👥', minRank: 2 },
  { key: 'badges', label: 'Badges', icon: '🏅', minRank: 2 },
  { key: 'posts', label: 'Content', icon: '📝', minRank: 1 },
  { key: 'groups', label: 'Groups', icon: '👨‍👩‍👧', minRank: 1 },
  { key: 'jobs', label: 'Jobs', icon: '💼', minRank: 1 },
  { key: 'services', label: 'Services', icon: '🛠️', minRank: 1 },
  { key: 'market', label: 'Market', icon: '🛍️', minRank: 1 },
  { key: 'reports', label: 'Reports', icon: '🚩', minRank: 1 },
  { key: 'site', label: 'Site', icon: '🌐', minRank: 2 },
  { key: 'audit', label: 'Audit', icon: '🧾', minRank: 2 },
  { key: 'system', label: 'System', icon: '⚙️', minRank: 3 },
  { key: 'classic', label: 'Classic admin', icon: '🗂️', minRank: 2 },
]

export function MasterAdminPanel({ me, legacyAdmin }: {
  me: MasterMe
  /** The pre-existing admin view (analytics + ops dashboard), kept
   *  reachable inside the panel instead of as a separate page. */
  legacyAdmin?: ReactNode
}) {
  const baseRole = staffRoleOf(me)
  const [tab, setTab] = useState<TabKey>('overview')
  const [overviewData, setOverviewData] = useState<Rec | null>(null)
  const [overviewError, setOverviewError] = useState('')
  const [overviewLoading, setOverviewLoading] = useState(true)
  const tabsRef = useRef<HTMLElement | null>(null)

  const loadOverview = useCallback(async () => {
    setOverviewLoading(true); setOverviewError('')
    try {
      const data = await api<unknown>('/api/master/overview')
      setOverviewData(isRec(data) ? data : { overview: data })
    } catch (e) {
      setOverviewError(errText(e))
    } finally { setOverviewLoading(false) }
  }, [])

  useEffect(() => { void loadOverview() }, [loadOverview])

  // The overview may carry the authoritative role; trust it over the
  // me-fallback (except the founder account, which is always master).
  const overviewRole = overviewData
    ? normalizeStaffRole(overviewData.staffRole)
      ?? normalizeStaffRole(overviewData.role)
      ?? (isRec(overviewData.me)
        ? normalizeStaffRole(overviewData.me.staffRole)
        : null)
    : null
  const role: StaffRole | null =
    me.username?.toLowerCase() === 'sadiqahmadnasir7'
      ? 'master'
      : overviewRole ?? baseRole

  const visibleTabs = useMemo(
    () => (role ? TABS.filter((t) => ROLE_RANK[role] >= t.minRank) : []),
    [role])

  useEffect(() => {
    if (role && !visibleTabs.some((t) => t.key === tab)) setTab('overview')
  }, [role, tab, visibleTabs])

  useEffect(() => {
    tabsRef.current
      ?.querySelector<HTMLElement>('[aria-selected="true"]')
      ?.scrollIntoView({ behavior: 'smooth', block: 'nearest', inline: 'nearest' })
  }, [tab])

  if (!role) {
    return (
      <EmptyState title="Staff only."
        hint="This panel is for moderators, admins and the master admin." />
    )
  }

  const overview: OverviewState = {
    data: overviewData, error: overviewError,
    loading: overviewLoading, refresh: () => void loadOverview(),
  }

  return (
    <div className="min-w-0">
      <header className="mb-4">
        <div className="flex flex-wrap items-center gap-2">
          <h1 className="min-w-0 flex-1 break-words text-2xl font-extrabold text-slate-900 dark:text-white">
            🛡️ {role === 'master' ? 'Master panel' : 'Staff panel'}
          </h1>
          <RoleChip role={role} />
        </div>
        <p className="mt-1 break-words text-sm text-slate-500">
          Signed in as {me.name} (@{me.username}) · {ROLE_LABEL[role]} ·
          test-mode money only
        </p>
      </header>

      <nav ref={tabsRef} aria-label="Master panel sections" role="tablist"
        className="-mx-1 mb-4 flex gap-1.5 overflow-x-auto px-1 pb-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
        {visibleTabs.map((t) => (
          <button key={t.key} type="button" role="tab"
            aria-selected={tab === t.key}
            onClick={() => setTab(t.key)}
            className={`min-h-11 shrink-0 touch-manipulation whitespace-nowrap rounded-full px-4 py-2 text-sm font-bold transition active:scale-[0.98] ${
              tab === t.key
                ? 'bg-amber-700 text-white'
                : 'border border-slate-200/80 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800'}`}>
            {t.icon} {t.label}
          </button>
        ))}
      </nav>

      <div key={tab} className="min-w-0">
        {tab === 'overview' && (
          <OverviewTab overview={overview} role={role}
            goTab={setTab} tabs={visibleTabs} />
        )}
        {tab === 'analytics' && (
          <LazySection label="Loading analytics…"><AnalyticsTab /></LazySection>
        )}
        {tab === 'users' && <UsersTab me={me} role={role} />}
        {tab === 'badges' && <BadgesTab role={role} />}
        {(tab === 'posts' || tab === 'groups' || tab === 'jobs' ||
          tab === 'services' || tab === 'market' || tab === 'reports') && (
          <ContentTab type={tab} />
        )}
        {tab === 'money' && (
          <div className="space-y-4">
            <section className={card} aria-label="Escrow and money">
              <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">
                🔐 Escrow
              </h2>
              <p className="mt-1 text-sm text-slate-500">
                Test mode only — practice funds, no real money. Escrow
                actions keep their existing confirm + step-up checks.
              </p>
            </section>
            <LazySection label="Loading escrow admin…">
              <EscrowAdmin />
            </LazySection>
            <LazySection label="Loading cash-out queue…">
              <CashoutQueue />
            </LazySection>
          </div>
        )}
        {tab === 'site' && <SiteTab />}
        {tab === 'audit' && <AuditTab />}
        {tab === 'system' && <SystemTab overview={overview} role={role} />}
        {tab === 'classic' && (
          <div className="space-y-4">
            <section className={card} aria-label="Classic admin">
              <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">
                🗂️ Classic admin
              </h2>
              <p className="mt-1 text-sm text-slate-500">
                The previous admin dashboard, kept reachable inside this
                panel: analytics, queues, disputes, abuse flags and the
                full audit log.
              </p>
            </section>
            {legacyAdmin ?? (
              <EmptyState title="Classic admin is not available here." />
            )}
          </div>
        )}
      </div>
    </div>
  )
}

export default MasterAdminPanel
