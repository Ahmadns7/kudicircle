import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { act, ActionSheet, api, btn, btnGhost, card, chip, EmptyState, input, navigateTo, openProfile, toast, ViewSkeleton } from './ui'

// Badges (catalog / gallery / admin awarding) + profile README.
//
// The README markdown renderer below builds React elements only — it
// never uses dangerouslySetInnerHTML and never interprets raw HTML, so
// markup in a README shows up as literal text. Links are limited to
// http/https/mailto and images to https or same-origin /uploads/.

export type Badge = {
  key: string
  name: string
  icon: string
  description: string
  criteria: string
  category: 'admin' | 'user' | 'work' | 'community'
  tier: 'bronze' | 'silver' | 'gold' | 'platinum' | 'special'
  earned?: boolean
  awardedAt?: string
  source?: string
  note?: string
  progress?: { current: number; target: number; label: string }
  holders?: number
  manual?: boolean
  /** Top Fan / Social Star period badges: 'weekly' | 'monthly' | 'all-time'. */
  period?: string
  window?: string
}

type UserBadgesResponse = { userId: number; username: string; badges: Badge[] }
type CatalogResponse = { catalog: Badge[]; mine: Badge[] }
type ReadmeResponse = { markdown: string; updatedAt?: string }

const CATEGORIES: { key: Badge['category']; label: string; hint: string }[] = [
  { key: 'admin', label: 'Admin', hint: 'Roles and honours granted by the KudiCircle team.' },
  { key: 'user', label: 'User', hint: 'Milestones for showing up and building your profile.' },
  { key: 'work', label: 'Work', hint: 'Earned through jobs, hiring and getting paid.' },
  { key: 'community', label: 'Community', hint: 'Earned by helping other people in the circle.' },
]

const TIER_LABEL: Record<Badge['tier'], string> = {
  bronze: 'Bronze', silver: 'Silver', gold: 'Gold', platinum: 'Platinum', special: 'Special',
}

/** Founder/Admin (and any admin-category) badges get the gold treatment. */
function isStandout(b: Badge): boolean {
  return b.category === 'admin' || /founder|admin/i.test(`${b.key} ${b.name}`)
}

/** Top Fan / Top Interaction (Social Star) period badges. */
export function isTopFanBadge(b: Badge): boolean {
  return /top.?fan|social.?star|top.?interaction/i.test(`${b.key} ${b.name}`)
}

export function badgePeriodLabel(b: Badge): string {
  const raw = b.period || b.window || ''
  const m = raw.match(/weekly|monthly|all.?time/i)
    ?? `${b.key} ${b.name}`.match(/weekly|monthly|all.?time/i)
  if (!m) return ''
  return /weekly/i.test(m[0]) ? 'Weekly'
    : /monthly/i.test(m[0]) ? 'Monthly' : 'All-time'
}

function tierLabel(b: Badge): string {
  return TIER_LABEL[b.tier]
    ?? (b.tier ? b.tier.replace(/[_-]+/g, ' ').replace(/\b\w/g, (c) => c.toUpperCase()) : 'Badge')
}

function tierClasses(b: Badge): string {
  if (isTopFanBadge(b)) {
    return 'border-pink-300/80 bg-gradient-to-r from-pink-100 via-rose-50 to-violet-100 text-pink-900 shadow-[0_1px_6px_rgb(236_72_153/0.35)] dark:border-pink-700/60 dark:from-pink-900/70 dark:via-rose-900/60 dark:to-violet-900/70 dark:text-pink-100'
  }
  if (isStandout(b)) {
    return 'border-amber-400/70 bg-gradient-to-r from-amber-300 via-yellow-200 to-amber-400 text-amber-950 shadow-[0_1px_6px_rgb(245_158_11/0.45)] dark:border-amber-500/60 dark:from-amber-500 dark:via-yellow-400 dark:to-amber-600 dark:text-amber-950'
  }
  switch (b.tier) {
    case 'gold':
      return 'border-yellow-400/70 bg-gradient-to-r from-yellow-100 to-amber-200 text-amber-900 dark:border-yellow-600/60 dark:from-yellow-900/70 dark:to-amber-900/70 dark:text-yellow-100'
    case 'platinum':
      return 'border-cyan-300/80 bg-gradient-to-r from-slate-100 via-cyan-50 to-slate-200 text-slate-800 dark:border-cyan-700/60 dark:from-slate-800 dark:via-cyan-950 dark:to-slate-800 dark:text-cyan-100'
    case 'special':
      return 'border-violet-300/80 bg-gradient-to-r from-violet-100 to-fuchsia-100 text-violet-900 dark:border-violet-700/60 dark:from-violet-950 dark:to-fuchsia-950 dark:text-violet-100'
    case 'silver':
      return 'border-slate-300 bg-gradient-to-r from-slate-50 to-slate-200 text-slate-700 dark:border-slate-600 dark:from-slate-800 dark:to-slate-700 dark:text-slate-100'
    default: // bronze
      return 'border-orange-300/80 bg-gradient-to-r from-orange-50 to-amber-100 text-orange-900 dark:border-orange-800/70 dark:from-orange-950/70 dark:to-amber-950/70 dark:text-orange-100'
  }
}

/** Badge name plus its period (Weekly/Monthly/All-time) when not already in the name. */
function badgeDisplayName(b: Badge): string {
  const period = badgePeriodLabel(b)
  return period && !new RegExp(period.replace('-', '.?'), 'i').test(b.name)
    ? `${b.name} · ${period}`
    : b.name
}

function badgeTitle(b: Badge): string {
  const parts = [badgeDisplayName(b), `${tierLabel(b)} badge`, b.description || b.criteria]
  if (b.awardedAt) parts.push(`Awarded ${formatDate(b.awardedAt)}`)
  if (b.note) parts.push(b.note)
  return parts.filter(Boolean).join(' — ')
}

function badgeAriaLabel(b: Badge): string {
  const parts = [`${badgeDisplayName(b)}, ${tierLabel(b)} badge`, b.description || b.criteria]
  if (b.awardedAt) parts.push(`Awarded ${formatDate(b.awardedAt)}`)
  if (b.note) parts.push(b.note)
  return parts.filter(Boolean).join('. ')
}

function formatDate(value?: string): string {
  if (!value) return ''
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
}

function sortBadges(badges: Badge[]): Badge[] {
  const tierRank = (b: Badge) =>
    ({ special: 0, platinum: 1, gold: 2, silver: 3, bronze: 4 } as Record<string, number>)[b.tier] ?? 5
  const rank = (b: Badge) =>
    (isStandout(b) ? 0 : isTopFanBadge(b) ? 1 : 2) * 10 + tierRank(b)
  return [...badges].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name))
}

// --- Per-user badge cache (module-level, in-flight deduped) ---
// BadgeChips mounts in many places at once (feed, comments, people);
// without this every avatar row would refetch the same user's badges.

const badgeCache = new Map<number, Badge[]>()
const badgeInflight = new Map<number, Promise<Badge[]>>()

function fetchUserBadges(userId: number): Promise<Badge[]> {
  const cached = badgeCache.get(userId)
  if (cached) return Promise.resolve(cached)
  const pending = badgeInflight.get(userId)
  if (pending) return pending
  const req = api<UserBadgesResponse>(`/api/users/${userId}/badges`)
    .then((res) => {
      const badges = Array.isArray(res?.badges) ? res.badges : []
      badgeCache.set(userId, badges)
      return badges
    })
    .finally(() => { badgeInflight.delete(userId) })
  badgeInflight.set(userId, req)
  return req
}

/** Drop cached chips after an award/revoke (or all of them). */
export function invalidateBadgeCache(userId?: number) {
  if (userId === undefined) badgeCache.clear()
  else badgeCache.delete(userId)
}

/**
 * Inline badge chips next to a name / on a profile.
 *
 * `overflow: 'chip'` (default, posts/search/people) caps at `max` and
 * folds the rest into a "+N" chip. `overflow: 'none'` (profile) never
 * renders that "+N more" chip — it shows up to `max` badges (10 on
 * profiles) and, if the user somehow holds more, names the remainder
 * only in the container's title/aria-label (full list lives in the
 * badge gallery). Either way chips shrink as the count grows and wrap
 * within their container, so a badge-heavy profile compacts instead of
 * pushing the surrounding UI around.
 */

type BadgeHolder = { userId?: number; id?: number; name?: string; username?: string; awardedAt?: string }

/** Tap-a-badge info card: name, criteria, earned date, holders. */
export function BadgeInfoSheet({ badge, ownerName, onClose }: {
  badge: Badge; ownerName?: string; onClose: () => void
}) {
  const [catalogBadge, setCatalogBadge] = useState<Badge | null>(null)
  const [holders, setHolders] = useState<BadgeHolder[] | null>(null)
  useEffect(() => {
    let live = true
    api<CatalogResponse>('/api/badges')
      .then((res) => { if (live) setCatalogBadge((res.catalog ?? []).find((b) => b.key === badge.key) ?? null) })
      .catch(() => {})
    // Holders list is staff-visible; non-staff simply see the count.
    api<unknown>(`/api/master/badges/${encodeURIComponent(badge.key)}/holders`)
      .then((res) => {
        if (!live) return
        const rows = Array.isArray(res) ? res
          : ((res as { holders?: BadgeHolder[]; users?: BadgeHolder[] })?.holders
            ?? (res as { users?: BadgeHolder[] })?.users ?? [])
        setHolders(rows as BadgeHolder[])
      })
      .catch(() => { if (live) setHolders([]) })
    return () => { live = false }
  }, [badge.key])
  const b: Badge = { ...catalogBadge, ...badge, holders: badge.holders ?? catalogBadge?.holders,
    criteria: badge.criteria || catalogBadge?.criteria || '', description: badge.description || catalogBadge?.description || '',
    manual: badge.manual ?? catalogBadge?.manual, progress: badge.progress ?? catalogBadge?.progress }
  const holderCount = b.holders ?? (holders && holders.length > 0 ? holders.length : undefined)
  const row = 'flex items-baseline justify-between gap-4 py-2 text-sm'
  const label = 'shrink-0 text-slate-500'
  const value = 'min-w-0 break-words text-right font-semibold text-slate-900 dark:text-white'
  return (
    <ActionSheet label={`${badgeDisplayName(b)} badge info`} title={`${b.icon || '🏅'} ${badgeDisplayName(b)}`} onClose={onClose}>
      <div className="flex items-start gap-3">
        <span aria-hidden="true" className={`grid h-16 w-16 shrink-0 place-items-center rounded-3xl border text-4xl ${tierClasses(b)}`}>{b.icon || '🏅'}</span>
        <div className="min-w-0 flex-1">
          <p className="flex flex-wrap gap-1.5">
            <span className={`rounded-full border px-2 py-0.5 text-[11px] font-extrabold ${tierClasses(b)}`}>{tierLabel(b)}</span>
            <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-extrabold capitalize text-slate-600 dark:bg-slate-800 dark:text-slate-300">{b.category}</span>
            {badgePeriodLabel(b) && <span className="rounded-full bg-pink-100 px-2 py-0.5 text-[11px] font-extrabold text-pink-700 dark:bg-pink-950 dark:text-pink-200">{badgePeriodLabel(b)}</span>}
          </p>
          {b.description && <p className="mt-2 text-sm text-slate-600 dark:text-slate-300">{b.description}</p>}
        </div>
      </div>
      {b.criteria && (
        <p className="mt-3 rounded-2xl bg-amber-50 px-3 py-2 text-sm text-amber-900 dark:bg-amber-950/40 dark:text-amber-100">
          <b>How to earn:</b> {b.criteria}
        </p>
      )}
      {b.progress && <ProgressBar progress={b.progress} />}
      <dl className="mt-2 divide-y divide-slate-100 dark:divide-slate-800">
        <div className={row}><dt className={label}>Holders</dt><dd className={value}>{holderCount === undefined ? '—' : holderCount === 0 ? 'No holders yet' : holderCount === 1 ? '1 holder' : `${holderCount} holders`}</dd></div>
        {ownerName && <div className={row}><dt className={label}>Held by</dt><dd className={value}>{ownerName}</dd></div>}
        {b.awardedAt && <div className={row}><dt className={label}>Earned</dt><dd className={value}>{formatDate(b.awardedAt)}</dd></div>}
        {b.source && <div className={row}><dt className={label}>Source</dt><dd className={value}>{b.source}</dd></div>}
        {b.manual !== undefined && <div className={row}><dt className={label}>Awarded</dt><dd className={value}>{b.manual ? 'By an admin' : 'Automatically'}</dd></div>}
        {b.note && <div className={row}><dt className={label}>Note</dt><dd className={value}>“{b.note}”</dd></div>}
      </dl>
      {holders && holders.length > 0 && (
        <div className="mt-3">
          <h3 className="text-sm font-extrabold text-slate-700 dark:text-slate-200">Holders — tap to view profile</h3>
          <ul className="mt-2 space-y-1">
            {holders.slice(0, 20).map((h, i) => (
              <li key={h.userId ?? h.id ?? i}>
                <button type="button" className="flex min-h-11 w-full items-center gap-2 rounded-2xl bg-slate-50 px-3 py-2 text-left text-sm font-semibold hover:bg-amber-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:bg-slate-800/60 dark:hover:bg-amber-950/40"
                  onClick={() => { onClose(); openProfile(h.userId ?? h.id, h.username) }}>
                  <span aria-hidden="true">🏅</span>
                  <span className="min-w-0 flex-1 truncate">{h.name || h.username || `User #${h.userId ?? h.id}`}{h.username ? <span className="text-slate-500"> @{h.username}</span> : null}</span>
                  {h.awardedAt && <span className="shrink-0 text-xs text-slate-500">{formatDate(h.awardedAt)}</span>}
                  <span aria-hidden="true" className="text-amber-700 dark:text-amber-400">›</span>
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
      <button type="button" className={`${btn} mt-4 min-h-11 w-full`}
        onClick={() => { onClose(); navigateTo({ kind: 'more', tab: 'badges' }) }}>
        🏅 View all badges
      </button>
    </ActionSheet>
  )
}

export function BadgeChips({ userId, max = 4, size = 'sm', overflow = 'chip' }: {
  userId: number
  max?: number
  size?: 'sm' | 'md'
  overflow?: 'chip' | 'none'
}) {
  const [badges, setBadges] = useState<Badge[] | null>(() => badgeCache.get(userId) ?? null)
  const [selected, setSelected] = useState<Badge | null>(null)
  const [showAll, setShowAll] = useState(false)

  useEffect(() => {
    let live = true
    setBadges(badgeCache.get(userId) ?? null)
    fetchUserBadges(userId)
      .then((rows) => { if (live) setBadges(rows) })
      .catch(() => { if (live) setBadges([]) }) // chips are decoration: fail silent
    return () => { live = false }
  }, [userId])

  if (!badges || badges.length === 0) return null
  const sorted = sortBadges(badges)
  const shown = sorted.slice(0, Math.max(0, max))
  if (shown.length === 0) return null
  const hidden = sorted.slice(shown.length)
  const extra = hidden.length

  // Density steps down with count (and a notch further on narrow
  // screens via the sm: bump back up), so 9–10 profile badges take
  // roughly the footprint 4–5 full-size chips used to.
  const count = shown.length
  const sizeCls = size === 'md'
    ? count <= 4
      ? 'min-h-8 gap-1.5 px-3 py-1 text-xs'
      : count <= 6
        ? 'min-h-7 gap-1 px-2.5 py-0.5 text-[11px] sm:min-h-8 sm:px-3 sm:text-xs'
        : count <= 8
          ? 'min-h-6 gap-1 px-2 py-0.5 text-[10px] sm:min-h-7 sm:px-2.5 sm:text-[11px]'
          : 'min-h-[22px] gap-0.5 px-1.5 py-0.5 text-[10px] sm:min-h-6 sm:gap-1 sm:px-2 sm:text-[11px]'
    : count <= 6
      ? 'min-h-6 gap-1 px-2 py-0.5 text-[11px]'
      : 'min-h-[22px] gap-0.5 px-1.5 py-0.5 text-[10px] sm:min-h-6 sm:gap-1 sm:px-2 sm:text-[11px]'
  const gapCls = count <= 4 ? 'gap-1.5' : count <= 8 ? 'gap-1 sm:gap-1.5' : 'gap-1'

  const listLabel = extra > 0 && overflow === 'none'
    ? `Badges: showing ${shown.length} of ${badges.length}. Also earned: ${hidden.map(badgeDisplayName).join(', ')}`
    : `Badges (${badges.length})`

  return (
    <span
      role="list"
      aria-label={listLabel}
      title={extra > 0 && overflow === 'none'
        ? `Also earned: ${hidden.map(badgeDisplayName).join(', ')}`
        : undefined}
      className={`inline-flex max-w-full flex-wrap items-center align-middle ${gapCls}`}
    >
      {shown.map((b) => (
        <button
          key={b.key}
          type="button"
          role="listitem"
          title={`${badgeTitle(b)} — tap for badge info`}
          aria-label={`${badgeAriaLabel(b)}. Tap for badge info`}
          onClick={(e) => { e.stopPropagation(); setSelected(b) }}
          className={`kc-compact inline-flex max-w-full touch-manipulation items-center rounded-full border font-extrabold leading-tight transition active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 ${sizeCls} ${tierClasses(b)}`}
        >
          <span aria-hidden="true" className="shrink-0">{b.icon || (isTopFanBadge(b) ? '🔥' : '🏅')}</span>
          <span className="min-w-0 [overflow-wrap:anywhere]">{badgeDisplayName(b)}</span>
        </button>
      ))}
      {extra > 0 && overflow === 'chip' && (
        <button
          type="button"
          role="listitem"
          title={`More badges: ${hidden.map(badgeDisplayName).join(', ')} — tap to see all`}
          aria-label={`and ${extra} more ${extra === 1 ? 'badge' : 'badges'}: ${hidden.map(badgeDisplayName).join(', ')}. Tap to see all badges`}
          onClick={(e) => { e.stopPropagation(); setShowAll(true) }}
          className={`kc-compact inline-flex max-w-full touch-manipulation items-center rounded-full border border-slate-300 bg-slate-100 font-extrabold leading-tight text-slate-600 transition active:scale-[0.97] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300 ${sizeCls}`}
        >
          +{extra}
        </button>
      )}
      {selected && <BadgeInfoSheet badge={selected} onClose={() => setSelected(null)} />}
      {showAll && (
        <ActionSheet label="All badges" title={`🏅 All badges (${badges.length})`} onClose={() => setShowAll(false)}>
          <ul className="space-y-1">
            {sorted.map((b) => (
              <li key={b.key}>
                <button type="button" onClick={() => { setShowAll(false); setSelected(b) }}
                  className="flex min-h-11 w-full items-center gap-2 rounded-2xl bg-slate-50 px-3 py-2 text-left text-sm font-semibold hover:bg-amber-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:bg-slate-800/60 dark:hover:bg-amber-950/40">
                  <span aria-hidden="true">{b.icon || '🏅'}</span>
                  <span className="min-w-0 flex-1 truncate">{badgeDisplayName(b)}</span>
                  <span aria-hidden="true" className="text-amber-700 dark:text-amber-400">›</span>
                </button>
              </li>
            ))}
          </ul>
        </ActionSheet>
      )}
    </span>
  )
}

// --- Badge gallery ---

function ProgressBar({ progress }: { progress: NonNullable<Badge['progress']> }) {
  const pct = progress.target > 0
    ? Math.min(100, Math.max(0, (progress.current / progress.target) * 100))
    : 0
  return (
    <div className="mt-3">
      <div
        role="progressbar"
        aria-valuemin={0}
        aria-valuemax={progress.target}
        aria-valuenow={Math.min(progress.current, progress.target)}
        aria-label={progress.label}
        className="h-2 overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800"
      >
        <div className="h-full rounded-full bg-amber-500 transition-[width]" style={{ width: `${pct}%` }} />
      </div>
      <p className="mt-1 text-xs font-semibold text-slate-500 dark:text-slate-400">
        {progress.label} · {progress.current}/{progress.target}
      </p>
    </div>
  )
}

function GalleryCard({ badge }: { badge: Badge }) {
  const earned = badge.earned === true
  const [open, setOpen] = useState(false)
  return (
    <article
      className={`${card} ${earned ? 'border-amber-300 dark:border-amber-800' : 'border-dashed'}`}
      aria-label={`${badge.name} badge, ${earned ? 'earned' : 'not earned yet'}`}
    >
      <button type="button" onClick={() => setOpen(true)}
        aria-label={`View ${badge.name} badge info`}
        className="block w-full touch-manipulation rounded-2xl text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500">
      <div className="flex items-start gap-3">
        <span
          aria-hidden="true"
          className={`grid h-12 w-12 shrink-0 place-items-center rounded-2xl border text-2xl ${tierClasses(badge)} ${earned ? '' : 'opacity-50 grayscale'}`}
        >
          {badge.icon || '🏅'}
        </span>
        <div className="min-w-0 flex-1">
          <h3 className="flex flex-wrap items-center gap-2 font-extrabold text-slate-900 dark:text-white">
            <span className="min-w-0 break-words">{badge.name}</span>
            <span className={`rounded-full border px-2 py-0.5 text-[11px] font-extrabold leading-none ${tierClasses(badge)}`}>
              {tierLabel(badge)}
            </span>
            {badgePeriodLabel(badge) && (
              <span className="rounded-full bg-pink-100 px-2 py-0.5 text-[11px] font-extrabold leading-none text-pink-700 dark:bg-pink-950 dark:text-pink-200">
                {badgePeriodLabel(badge)}
              </span>
            )}
            {earned && (
              <span className="rounded-full bg-green-100 px-2 py-0.5 text-[11px] font-extrabold leading-none text-green-800 dark:bg-green-950 dark:text-green-200">
                ✓ Earned
              </span>
            )}
          </h3>
          {badge.description && (
            <p className="mt-1 text-sm text-slate-600 dark:text-slate-300">{badge.description}</p>
          )}
        </div>
      </div>

      {badge.criteria && (
        <p className="mt-3 text-sm text-slate-500 dark:text-slate-400">
          <span className="font-bold text-slate-700 dark:text-slate-200">How to earn: </span>
          {badge.criteria}
        </p>
      )}
      {badge.manual !== undefined && (
        <p className="mt-1 text-xs font-semibold text-slate-400 dark:text-slate-500">
          {badge.manual ? 'Awarded by an admin' : 'Earned automatically'}
        </p>
      )}

      {!earned && badge.progress && <ProgressBar progress={badge.progress} />}

      <p className="mt-3 flex flex-wrap gap-x-3 gap-y-1 text-xs font-semibold text-slate-400 dark:text-slate-500">
        {badge.holders !== undefined && (
          <span>{badge.holders === 0 ? 'No holders yet' : badge.holders === 1 ? '1 holder' : `${badge.holders} holders`}</span>
        )}
        {earned && badge.awardedAt && <span>Awarded {formatDate(badge.awardedAt)}</span>}
        {earned && badge.source && <span>Source: {badge.source}</span>}
      </p>
      {earned && badge.note && (
        <p className="mt-2 rounded-2xl bg-amber-50 px-3 py-2 text-sm text-amber-900 dark:bg-amber-950/40 dark:text-amber-100">
          “{badge.note}”
        </p>
      )}
      <span className="mt-2 block text-xs font-bold text-amber-700 dark:text-amber-400">Tap for badge info ›</span>
      </button>
      {open && <BadgeInfoSheet badge={badge} onClose={() => setOpen(false)} />}
    </article>
  )
}

export function BadgeGalleryPage({ meId, isAdmin }: { meId: number; isAdmin?: boolean }) {
  const [data, setData] = useState<CatalogResponse | null>(null)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState<'all' | 'earned' | 'todo'>('all')

  const load = useCallback(async () => {
    setError('')
    try {
      const res = await api<CatalogResponse>('/api/badges')
      setData({ catalog: res?.catalog ?? [], mine: res?.mine ?? [] })
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not load badges')
    }
  }, [])

  useEffect(() => { void load() }, [load])

  if (!data && !error) return <ViewSkeleton label="Loading badges…" />
  if (!data) {
    return (
      <div className="space-y-4">
        <EmptyState title="Badges could not load" hint={error} />
        <div className="text-center">
          <button type="button" className={btn} onClick={() => void load()}>Try again</button>
        </div>
      </div>
    )
  }

  const earnedKeys = new Set(data.mine.map((b) => b.key))
  // Trust catalog.earned, but backfill from `mine` in case the catalog
  // rows arrive without the viewer fields.
  const catalog = data.catalog.map((b) => ({ ...b, earned: b.earned ?? earnedKeys.has(b.key) }))
  const earnedCount = catalog.filter((b) => b.earned).length
  const visible = (b: Badge) => filter === 'all' || (filter === 'earned') === (b.earned === true)

  return (
    <div className="space-y-6">
      <section className={card}>
        <h2 className="text-xl font-extrabold text-slate-900 dark:text-white">🏅 Badges</h2>
        <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
          You have earned {earnedCount} of {catalog.length} badges.
          {isAdmin ? ' As an admin you can award manual badges from any profile.' : ''}
        </p>
        <div className="mt-3">
          {data.mine.length > 0
            ? <BadgeChips userId={meId} max={12} size="md" />
            : <p className="text-sm text-slate-500 dark:text-slate-400">No badges yet — your first one is closer than you think.</p>}
        </div>
        <div className="mt-4 flex flex-wrap gap-2" role="group" aria-label="Filter badges">
          {([['all', 'All'], ['earned', 'Earned'], ['todo', 'Not yet']] as const).map(([key, label]) => (
            <button
              key={key}
              type="button"
              aria-pressed={filter === key}
              className={`${chip} ${filter === key ? 'bg-amber-700 text-white enabled:hover:bg-amber-800 dark:bg-amber-700 dark:enabled:hover:bg-amber-600' : ''}`}
              onClick={() => setFilter(key)}
            >
              {label}
            </button>
          ))}
        </div>
      </section>

      {catalog.length === 0 && <EmptyState title="No badges yet" hint="The badge catalog is empty for now." />}

      {CATEGORIES.map(({ key, label, hint }) => {
        const rows = catalog.filter((b) => b.category === key && visible(b))
        if (rows.length === 0) return null
        return (
          <section key={key} aria-label={`${label} badges`}>
            <h3 className="text-base font-extrabold text-slate-900 dark:text-white">{label}</h3>
            <p className="mb-3 text-sm text-slate-500 dark:text-slate-400">{hint}</p>
            <div className="grid gap-3 sm:grid-cols-2">
              {rows.map((b) => <GalleryCard key={b.key} badge={b} />)}
            </div>
          </section>
        )
      })}

      {(() => {
        // Badges whose category is not one of the known four (new
        // catalog entries such as Top Fan / Social Star) still show.
        const known = new Set<string>(CATEGORIES.map((c) => c.key))
        const rows = catalog.filter((b) => !known.has(b.category) && visible(b))
        if (rows.length === 0) return null
        return (
          <section aria-label="More badges">
            <h3 className="text-base font-extrabold text-slate-900 dark:text-white">More badges</h3>
            <p className="mb-3 text-sm text-slate-500 dark:text-slate-400">
              Special and seasonal honours, including Top Fan and Social Star.
            </p>
            <div className="grid gap-3 sm:grid-cols-2">
              {rows.map((b) => <GalleryCard key={b.key} badge={b} />)}
            </div>
          </section>
        )
      })()}
    </div>
  )
}

// --- Admin award / revoke panel (shown on a profile) ---

export function AdminBadgePanel({ userId, userName }: { userId: number; userName: string }) {
  const [catalog, setCatalog] = useState<Badge[] | null>(null)
  const [current, setCurrent] = useState<Badge[] | null>(null)
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const [busyKey, setBusyKey] = useState('')

  const load = useCallback(async () => {
    setError('')
    try {
      const [cat, mine] = await Promise.all([
        api<CatalogResponse>('/api/badges'),
        api<UserBadgesResponse>(`/api/users/${userId}/badges`),
      ])
      setCatalog(cat?.catalog ?? [])
      setCurrent(mine?.badges ?? [])
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not load badges')
    }
  }, [userId])

  useEffect(() => { void load() }, [load])

  const award = async (badge: Badge) => {
    setBusyKey(badge.key)
    const ok = await act(async () => {
      await api(`/api/admin/users/${userId}/badges`, {
        method: 'POST',
        body: JSON.stringify({ key: badge.key, note: note.trim() || undefined }),
      })
    }, 'Could not award that badge')
    setBusyKey('')
    if (!ok) return
    toast(`${badge.name} awarded to ${userName}`, 'success')
    setNote('')
    invalidateBadgeCache(userId)
    void load()
  }

  const revoke = async (badge: Badge) => {
    if (!window.confirm(`Revoke the ${badge.name} badge from ${userName}?`)) return
    setBusyKey(badge.key)
    const ok = await act(async () => {
      await api(`/api/admin/users/${userId}/badges/${encodeURIComponent(badge.key)}`, { method: 'DELETE' })
    }, 'Could not revoke that badge')
    setBusyKey('')
    if (!ok) return
    toast(`${badge.name} revoked from ${userName}`, 'success')
    invalidateBadgeCache(userId)
    void load()
  }

  if (!catalog || !current) {
    if (error) {
      return (
        <section className={card} aria-label={`Admin badges for ${userName}`}>
          <EmptyState title="Badge panel could not load" hint={error} />
          <div className="mt-3 text-center">
            <button type="button" className={btnGhost} onClick={() => void load()}>Try again</button>
          </div>
        </section>
      )
    }
    return <ViewSkeleton label="Loading badge panel…" />
  }

  const held = new Map(current.map((b) => [b.key, b]))
  const flaggedManual = catalog.filter((b) => b.manual)
  // If the backend does not flag manual badges yet, offer the whole
  // catalog rather than an empty panel; the server still has final say.
  const awardable = flaggedManual.length > 0 ? flaggedManual : catalog

  return (
    <section className={card} aria-label={`Admin badges for ${userName}`}>
      <h3 className="font-extrabold text-slate-900 dark:text-white">🛡️ Admin badges — {userName}</h3>
      <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
        Award or revoke manual badges. Automatic badges are earned by activity and cannot be revoked here.
      </p>

      <h4 className="mt-4 text-sm font-extrabold text-slate-700 dark:text-slate-200">
        Current badges ({current.length})
      </h4>
      {current.length === 0 ? (
        <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">{userName} has no badges yet.</p>
      ) : (
        <ul className="mt-2 space-y-2">
          {sortBadges(current).map((b) => (
            <li key={b.key} className="flex flex-wrap items-center gap-2 rounded-2xl bg-slate-50 px-3 py-2 dark:bg-slate-800/60">
              <span aria-hidden="true">{b.icon || '🏅'}</span>
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm font-bold text-slate-900 dark:text-white">{b.name}</span>
                <span className="block truncate text-xs text-slate-500 dark:text-slate-400">
                  {[b.source ? `Source: ${b.source}` : '', b.awardedAt ? formatDate(b.awardedAt) : '', b.note ?? '']
                    .filter(Boolean).join(' · ') || '—'}
                </span>
              </span>
              {b.manual ? (
                <button
                  type="button"
                  className={btnGhost}
                  disabled={busyKey === b.key}
                  onClick={() => void revoke(b)}
                >
                  {busyKey === b.key ? 'Revoking…' : 'Revoke'}
                </button>
              ) : (
                <span className="rounded-full bg-slate-200 px-2.5 py-1 text-[11px] font-extrabold text-slate-500 dark:bg-slate-700 dark:text-slate-300">
                  Automatic
                </span>
              )}
            </li>
          ))}
        </ul>
      )}

      <label className="mt-4 block text-sm font-semibold text-slate-700 dark:text-slate-200">
        Note (optional, shown with the badge)
        <input
          className={`${input} mt-1`}
          value={note}
          maxLength={200}
          placeholder="e.g. Helped launch the community in December"
          onChange={(e) => setNote(e.target.value)}
        />
      </label>

      <h4 className="mt-4 text-sm font-extrabold text-slate-700 dark:text-slate-200">Award a badge</h4>
      {awardable.length === 0 ? (
        <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">No manual badges in the catalog yet.</p>
      ) : (
        <ul className="mt-2 space-y-2">
          {awardable.map((b) => {
            const already = held.has(b.key)
            return (
              <li key={b.key} className="flex flex-wrap items-center gap-2 rounded-2xl border border-slate-200/80 px-3 py-2 dark:border-slate-800">
                <span aria-hidden="true" className="text-lg">{b.icon || '🏅'}</span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-bold text-slate-900 dark:text-white">
                    {b.name} <span className="font-semibold text-slate-400">· {tierLabel(b)}</span>
                  </span>
                  <span className="block truncate text-xs text-slate-500 dark:text-slate-400">
                    {b.description || b.criteria}
                  </span>
                </span>
                <button
                  type="button"
                  className={already ? btnGhost : btn}
                  disabled={already || busyKey === b.key}
                  onClick={() => void award(b)}
                >
                  {already ? 'Held' : busyKey === b.key ? 'Awarding…' : 'Award'}
                </button>
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}

// --- Admin per-user badges bottom sheet (Admin Users rows) ---
//
// Opened from the "Badges" button on each admin user row (MasterAdmin
// Users & Roles, AdminOps Users, Platform classic Admin · Users).
// Catalog + award/revoke prefer the master endpoints
// (GET /api/master/badges, POST /api/master/badges/{key}/award|revoke
// {userId}); if those routes are missing (404/405) it falls back to
// the existing catalog (GET /api/badges) and admin endpoints
// (POST /api/admin/users/{id}/badges {key},
//  DELETE /api/admin/users/{id}/badges/{key}).
// The user's current badges come from GET /api/users/{id}/badges.
// Only manual badges can be assigned/revoked; automatic ones are
// shown as held-only and the Founder badge is reserved (the server
// refuses both). All tap targets are >= 44px (min-h-11).

type BadgeListResponse = { badges?: Badge[]; catalog?: Badge[]; items?: Badge[] }

function badgeList(data: unknown): Badge[] {
  const rows = Array.isArray(data)
    ? data
    : ((data as BadgeListResponse | null)?.badges
      ?? (data as BadgeListResponse | null)?.catalog
      ?? (data as BadgeListResponse | null)?.items
      ?? [])
  return (rows as Badge[]).filter((b) => b && typeof b.key === 'string' && b.key)
}

const isMissingRoute = (e: unknown) => {
  const status = (e as { status?: number } | null)?.status
  return status === 404 || status === 405
}

export function AdminUserBadgesSheet({ userId, userName, username, onClose }: {
  userId: number
  userName: string
  username?: string
  onClose: () => void
}) {
  const [catalog, setCatalog] = useState<Badge[] | null>(null)
  const [current, setCurrent] = useState<Badge[] | null>(null)
  const [viaMaster, setViaMaster] = useState(true)
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const [query, setQuery] = useState('')
  const [busyKey, setBusyKey] = useState('')

  const load = useCallback(async () => {
    setError('')
    try {
      const [cat, mine] = await Promise.all([
        (async (): Promise<{ rows: Badge[]; master: boolean }> => {
          try {
            return { rows: badgeList(await api<unknown>('/api/master/badges')), master: true }
          } catch (e) {
            if (!isMissingRoute(e)) throw e
            const legacy = await api<CatalogResponse>('/api/badges')
            return { rows: badgeList(legacy), master: false }
          }
        })(),
        api<UserBadgesResponse>(`/api/users/${userId}/badges`),
      ])
      setCatalog(cat.rows)
      setViaMaster(cat.master)
      setCurrent(Array.isArray(mine?.badges) ? mine.badges : [])
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not load badges')
    }
  }, [userId])

  useEffect(() => { void load() }, [load])

  const refreshCurrent = useCallback(async (res: unknown) => {
    const rows = badgeList(res)
    // Award/revoke responses carry the refreshed badge list; only
    // trust it when it is actually present, else refetch.
    if (rows.length > 0 || (res as BadgeListResponse | null)?.badges) {
      setCurrent(rows)
      return
    }
    const mine = await api<UserBadgesResponse>(`/api/users/${userId}/badges`)
    setCurrent(Array.isArray(mine?.badges) ? mine.badges : [])
  }, [userId])

  const change = async (badge: Badge, assign: boolean) => {
    if (!assign && !window.confirm(`Revoke the ${badge.name} badge from ${userName}?`)) return
    setBusyKey(badge.key)
    try {
      const masterCall = () => api<unknown>(
        `/api/master/badges/${encodeURIComponent(badge.key)}/${assign ? 'award' : 'revoke'}`,
        {
          method: 'POST',
          body: JSON.stringify(assign
            ? { userId, note: note.trim() }
            : { userId }),
        })
      const legacyCall = () => (assign
        ? api<unknown>(`/api/admin/users/${userId}/badges`, {
          method: 'POST',
          body: JSON.stringify({ key: badge.key, note: note.trim() || undefined }),
        })
        : api<unknown>(
          `/api/admin/users/${userId}/badges/${encodeURIComponent(badge.key)}`,
          { method: 'DELETE' }))
      let res: unknown
      if (viaMaster) {
        try {
          res = await masterCall()
        } catch (e) {
          if (!isMissingRoute(e)) throw e
          setViaMaster(false)
          res = await legacyCall()
        }
      } else {
        res = await legacyCall()
      }
      toast(
        assign
          ? `${badge.name} assigned to ${userName}`
          : `${badge.name} revoked from ${userName}`,
        'success')
      if (assign) setNote('')
      invalidateBadgeCache(userId)
      await refreshCurrent(res)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not update that badge', 'error')
    } finally {
      setBusyKey('')
    }
  }

  const close = () => { if (!busyKey) onClose() }
  const held = new Map((current ?? []).map((b) => [b.key, b]))
  const flaggedManual = (catalog ?? []).filter((b) => b.manual)
  // Same fallback as AdminBadgePanel: if manual badges are not
  // flagged, offer the whole catalog; the server has the final say.
  const manualKeys = new Set(
    (flaggedManual.length > 0 ? flaggedManual : catalog ?? []).map((b) => b.key))
  const q = query.trim().toLowerCase()
  const assignable = sortBadges((catalog ?? []).filter((b) =>
    manualKeys.has(b.key) && b.key !== 'founder' && !held.has(b.key)
    && (!q || `${b.name} ${b.key} ${b.description ?? ''}`.toLowerCase().includes(q))))

  const row = 'flex min-h-11 flex-wrap items-center gap-2 rounded-2xl px-3 py-2'

  return (
    <ActionSheet
      label={`Badges for ${userName}`}
      title={`🏅 Badges — ${userName}`}
      onClose={close}
    >
      <p className="break-words text-sm text-slate-500 dark:text-slate-400">
        {username ? <span className="break-all">@{username} · </span> : null}
        Assign or revoke manual badges. Automatic badges are earned by
        activity and cannot be changed here.
      </p>

      {!catalog || !current ? (
        error ? (
          <div className="mt-4">
            <EmptyState title="Badges could not load" hint={error} />
            <button type="button" className={`${btnGhost} mt-3 min-h-11 w-full`}
              onClick={() => void load()}>
              Try again
            </button>
          </div>
        ) : <div className="mt-4"><ViewSkeleton label="Loading badges…" /></div>
      ) : (
        <>
          <h3 className="mt-4 text-sm font-extrabold text-slate-700 dark:text-slate-200">
            Current badges ({current.length})
          </h3>
          {current.length === 0 ? (
            <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
              {userName} has no badges yet.
            </p>
          ) : (
            <ul className="mt-2 space-y-2">
              {sortBadges(current).map((b) => {
                const revocable = b.key !== 'founder' && (b.manual || manualKeys.has(b.key))
                return (
                  <li key={b.key} className={`${row} bg-slate-50 dark:bg-slate-800/60`}>
                    <span aria-hidden="true" className="text-lg">{b.icon || '🏅'}</span>
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-sm font-bold text-slate-900 dark:text-white">
                        {badgeDisplayName(b)}{' '}
                        <span className="font-semibold text-slate-400">· {tierLabel(b)}</span>
                      </span>
                      <span className="block truncate text-xs text-slate-500 dark:text-slate-400">
                        {[b.source ? `Source: ${b.source}` : '',
                          b.awardedAt ? formatDate(b.awardedAt) : '', b.note ?? '']
                          .filter(Boolean).join(' · ') || b.description || b.criteria || '—'}
                      </span>
                    </span>
                    {revocable ? (
                      <button type="button" className={`${btnGhost} min-h-11 shrink-0`}
                        disabled={!!busyKey}
                        aria-label={`Revoke ${b.name} from ${userName}`}
                        onClick={() => void change(b, false)}>
                        {busyKey === b.key ? 'Revoking…' : 'Revoke'}
                      </button>
                    ) : (
                      <span className="shrink-0 rounded-full bg-slate-200 px-2.5 py-1 text-[11px] font-extrabold text-slate-500 dark:bg-slate-700 dark:text-slate-300">
                        {b.key === 'founder' ? 'Reserved' : 'Automatic'}
                      </span>
                    )}
                  </li>
                )
              })}
            </ul>
          )}

          <label className="mt-4 block text-sm font-semibold text-slate-700 dark:text-slate-200">
            Note (optional, shown with an assigned badge)
            <input className={`${input} mt-1 min-h-11`} value={note} maxLength={200}
              placeholder="e.g. Helped launch the community in December"
              onChange={(e) => setNote(e.target.value)} />
          </label>

          <h3 className="mt-4 text-sm font-extrabold text-slate-700 dark:text-slate-200">
            Assign a badge
          </h3>
          <input
            aria-label="Search badges to assign"
            className={`${input} mt-2 min-h-11`}
            value={query}
            placeholder="Search badges…"
            onChange={(e) => setQuery(e.target.value)}
          />
          {assignable.length === 0 ? (
            <p className="mt-2 text-sm text-slate-500 dark:text-slate-400">
              {q
                ? 'No assignable badges match that search.'
                : 'No manual badges left to assign — they already hold them all, or the catalog is empty.'}
            </p>
          ) : (
            <ul className="mt-2 space-y-2">
              {assignable.map((b) => (
                <li key={b.key} className={`${row} border border-slate-200/80 dark:border-slate-800`}>
                  <span aria-hidden="true" className="text-lg">{b.icon || '🏅'}</span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-bold text-slate-900 dark:text-white">
                      {badgeDisplayName(b)}{' '}
                      <span className="font-semibold text-slate-400">· {tierLabel(b)}</span>
                    </span>
                    <span className="block truncate text-xs text-slate-500 dark:text-slate-400">
                      {b.description || b.criteria || '—'}
                    </span>
                  </span>
                  <button type="button" className={`${btn} min-h-11 shrink-0`}
                    disabled={!!busyKey}
                    aria-label={`Assign ${b.name} to ${userName}`}
                    onClick={() => void change(b, true)}>
                    {busyKey === b.key ? 'Assigning…' : 'Assign'}
                  </button>
                </li>
              ))}
            </ul>
          )}

          <button type="button" className={`${btnGhost} mt-4 min-h-11 w-full`}
            disabled={!!busyKey} onClick={close}>
            Done
          </button>
        </>
      )}
    </ActionSheet>
  )
}

// --- Safe markdown renderer (React elements only, no raw HTML) ---

const LINK_SCHEMES = ['https:', 'http:', 'mailto:']

/** Returns the URL if it is safe to put in an <a href>, else null. */
function safeLinkUrl(raw: string): string | null {
  const url = raw.trim()
  // oxlint-disable-next-line no-control-regex -- rejecting control chars in URLs is the point
  if (!url || /[\s<>"'`\\]/.test(url) || /[\u0000-\u001f\u007f]/.test(url)) return null
  try {
    const parsed = new URL(url)
    return LINK_SCHEMES.includes(parsed.protocol) ? url : null
  } catch {
    return null // relative / protocol-relative / malformed: not allowed
  }
}

/** Images: https anywhere, or same-origin /uploads/ paths only. */
function safeImageUrl(raw: string): string | null {
  const url = raw.trim()
  // oxlint-disable-next-line no-control-regex -- rejecting control chars in URLs is the point
  if (!url || /[\s<>"'`\\]/.test(url) || /[\u0000-\u001f\u007f]/.test(url)) return null
  if (url.startsWith('/uploads/')) {
    // No traversal or protocol-relative tricks inside the upload path.
    return url.split('/').includes('..') ? null : url
  }
  try {
    return new URL(url).protocol === 'https:' ? url : null
  } catch {
    return null
  }
}

type KeyGen = { next: () => string }
function keyGen(prefix: string): KeyGen {
  let n = 0
  return { next: () => `${prefix}-${n++}` }
}

const LINK_CLS = 'font-semibold text-amber-700 underline decoration-amber-300 underline-offset-2 hover:text-amber-800 dark:text-amber-400 dark:decoration-amber-700 dark:hover:text-amber-300'

/** Inline markdown: code, images, links, bold/italic/strike, autolinks.
 *  Anything else — including raw HTML tags — stays literal text. */
function renderInline(text: string, kg: KeyGen): ReactNode[] {
  const out: ReactNode[] = []
  let buf = ''
  const flush = () => { if (buf) { out.push(buf); buf = '' } }
  let i = 0

  while (i < text.length) {
    const rest = text.slice(i)
    let m: RegExpExecArray | null

    // Backslash escape: \* \# etc. render the literal character.
    if (text[i] === '\\' && i + 1 < text.length && /[\\`*_{}[\]()#+\-.!|~<>]/.test(text[i + 1])) {
      buf += text[i + 1]
      i += 2
      continue
    }

    // Inline code (single or multi backtick run).
    if ((m = /^(`+)([\s\S]*?)\1/.exec(rest)) && m[2] !== undefined) {
      flush()
      out.push(
        <code key={kg.next()} className="rounded-md bg-slate-100 px-1.5 py-0.5 font-mono text-[0.85em] text-slate-800 dark:bg-slate-800 dark:text-slate-100">
          {m[2].replace(/^ | $/g, '')}
        </code>,
      )
      i += m[0].length
      continue
    }

    // Image ![alt](url) — unsafe URLs degrade to their alt text.
    if ((m = /^!\[([^\]]*)\]\(\s*((?:[^()\s]|\([^()\s]*\))+)(?:\s+"[^"]*")?\s*\)/.exec(rest))) {
      const src = safeImageUrl(m[2])
      flush()
      out.push(src ? (
        <img
          key={kg.next()}
          src={src}
          alt={m[1]}
          loading="lazy"
          referrerPolicy="no-referrer"
          className="my-2 block h-auto max-w-full rounded-2xl"
        />
      ) : (m[1] || ''))
      i += m[0].length
      continue
    }

    // Link [text](url) — unsafe URLs degrade to plain link text.
    if ((m = /^\[([^\]]+)\]\(\s*((?:[^()\s]|\([^()\s]*\))+)(?:\s+"[^"]*")?\s*\)/.exec(rest))) {
      const href = safeLinkUrl(m[2])
      flush()
      out.push(href ? (
        <a key={kg.next()} href={href} target="_blank" rel="noopener noreferrer nofollow" className={LINK_CLS}>
          {renderInline(m[1], kg)}
        </a>
      ) : renderInline(m[1], kg))
      i += m[0].length
      continue
    }

    // Autolink <https://…> / <mailto:…>
    if ((m = /^<((?:https?|mailto):[^>\s]+)>/i.exec(rest))) {
      const href = safeLinkUrl(m[1])
      if (href) {
        flush()
        out.push(
          <a key={kg.next()} href={href} target="_blank" rel="noopener noreferrer nofollow" className={`${LINK_CLS} break-all`}>
            {m[1].replace(/^mailto:/i, '')}
          </a>,
        )
        i += m[0].length
        continue
      }
    }

    // Bold **…** / __…__
    if ((m = /^(\*\*|__)(?=\S)([\s\S]*?\S)\1/.exec(rest))) {
      flush()
      out.push(<strong key={kg.next()} className="font-extrabold">{renderInline(m[2], kg)}</strong>)
      i += m[0].length
      continue
    }

    // Strikethrough ~~…~~
    if ((m = /^~~(?=\S)([\s\S]*?\S)~~/.exec(rest))) {
      flush()
      out.push(<del key={kg.next()}>{renderInline(m[1], kg)}</del>)
      i += m[0].length
      continue
    }

    // Italic *…* / _…_ (underscores only at word boundaries, so
    // snake_case_names stay literal).
    if ((m = /^\*(?=\S)([^*\n]*?\S)\*/.exec(rest)) ||
        (m = /^_(?=\S)([^_\n]*?\S)_(?![A-Za-z0-9])/.exec(rest)) && !(i > 0 && /[A-Za-z0-9]/.test(text[i - 1]))) {
      flush()
      out.push(<em key={kg.next()}>{renderInline(m[1], kg)}</em>)
      i += m[0].length
      continue
    }

    // Bare URL https://… (trailing sentence punctuation stays text).
    if ((m = /^https?:\/\/[^\s<>"']+/.exec(rest))) {
      const trimmed = m[0].replace(/[.,;:!?)\]]+$/, '')
      const href = safeLinkUrl(trimmed)
      if (href) {
        flush()
        out.push(
          <a key={kg.next()} href={href} target="_blank" rel="noopener noreferrer nofollow" className={`${LINK_CLS} break-all`}>
            {trimmed}
          </a>,
        )
        i += trimmed.length
        continue
      }
    }

    buf += text[i]
    i += 1
  }
  flush()
  return out
}

const HEADING_CLS = [
  'mt-5 text-2xl font-extrabold text-slate-900 first:mt-0 dark:text-white',
  'mt-5 text-xl font-extrabold text-slate-900 first:mt-0 dark:text-white',
  'mt-4 text-lg font-extrabold text-slate-900 first:mt-0 dark:text-white',
  'mt-4 text-base font-extrabold text-slate-900 first:mt-0 dark:text-white',
  'mt-3 text-sm font-extrabold uppercase tracking-wide text-slate-700 first:mt-0 dark:text-slate-200',
  'mt-3 text-sm font-extrabold text-slate-500 first:mt-0 dark:text-slate-400',
]

function splitTableRow(line: string): string[] {
  return line.trim().replace(/^\||\|$/g, '').split('|').map((c) => c.trim())
}

function isTableSeparator(line: string): boolean {
  const cells = splitTableRow(line)
  return cells.length > 0 && cells.every((c) => /^:?-{1,}:?$/.test(c))
}

type ListItem = { indent: number; ordered: boolean; task: boolean | null; text: string }

function parseListItem(line: string): ListItem | null {
  const m = /^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$/.exec(line)
  if (!m) return null
  const task = /^\[([ xX])\]\s+(.*)$/.exec(m[3])
  return {
    indent: m[1].replace(/\t/g, '  ').length,
    ordered: /\d/.test(m[2]),
    task: task ? task[1].toLowerCase() === 'x' : null,
    text: task ? task[2] : m[3],
  }
}

/** Render a run of list items, nesting by indentation. */
function renderList(items: ListItem[], start: number, baseIndent: number, kg: KeyGen): { node: ReactNode; next: number } {
  const ordered = items[start].ordered
  const rows: ReactNode[] = []
  let i = start
  while (i < items.length && items[i].indent >= baseIndent) {
    if (items[i].indent > baseIndent) break // handled as a child below
    const item = items[i]
    i += 1
    let child: ReactNode = null
    if (i < items.length && items[i].indent > baseIndent) {
      const sub = renderList(items, i, items[i].indent, kg)
      child = sub.node
      i = sub.next
    }
    rows.push(
      <li key={kg.next()} className={item.task !== null ? 'flex items-start gap-2' : undefined}>
        {item.task !== null && (
          <input
            type="checkbox"
            checked={item.task}
            disabled
            aria-label={item.task ? 'Done' : 'Not done'}
            className="mt-1 h-4 w-4 shrink-0 accent-amber-600"
          />
        )}
        <span className="min-w-0">
          <span className={item.task ? 'text-slate-400 line-through dark:text-slate-500' : undefined}>
            {renderInline(item.text, kg)}
          </span>
          {child}
        </span>
      </li>,
    )
  }
  const cls = ordered
    ? 'my-2 list-decimal space-y-1 pl-6 marker:font-bold marker:text-amber-600'
    : 'my-2 list-disc space-y-1 pl-6 marker:text-amber-600'
  return {
    node: ordered
      ? <ol key={kg.next()} className={cls}>{rows}</ol>
      : <ul key={kg.next()} className={cls}>{rows}</ul>,
    next: i,
  }
}

/** Block-level markdown -> React elements. Exported for reuse/preview. */
export function ReadmeMarkdown({ markdown }: { markdown: string }) {
  const kg = keyGen('md')
  const lines = markdown.replace(/\r\n?/g, '\n').split('\n')
  const blocks: ReactNode[] = []
  let i = 0

  const isBlockStart = (idx: number): boolean => {
    const line = lines[idx]
    return /^\s*```/.test(line) || /^#{1,6}\s/.test(line) || /^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line) ||
      /^\s*>/.test(line) || parseListItem(line) !== null ||
      (line.includes('|') && idx + 1 < lines.length && isTableSeparator(lines[idx + 1]))
  }

  while (i < lines.length) {
    const line = lines[i]
    if (!line.trim()) { i += 1; continue }
    let m: RegExpExecArray | null

    // Fenced code block ``` … ```
    if (/^\s*```/.test(line)) {
      const body: string[] = []
      i += 1
      while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) { body.push(lines[i]); i += 1 }
      i += 1 // closing fence (or EOF)
      blocks.push(
        <pre key={kg.next()} className="my-3 overflow-x-auto rounded-2xl bg-slate-900 p-4 font-mono text-[13px] leading-relaxed text-slate-100 dark:bg-slate-950 dark:ring-1 dark:ring-slate-800">
          <code>{body.join('\n')}</code>
        </pre>,
      )
      continue
    }

    // Heading # … ######
    if ((m = /^(#{1,6})\s+(.*?)\s*#*\s*$/.exec(line))) {
      const level = m[1].length
      const Tag = `h${level}` as 'h1' | 'h2' | 'h3' | 'h4' | 'h5' | 'h6'
      blocks.push(<Tag key={kg.next()} className={HEADING_CLS[level - 1]}>{renderInline(m[2], kg)}</Tag>)
      i += 1
      continue
    }

    // Horizontal rule
    if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
      blocks.push(<hr key={kg.next()} className="my-5 border-slate-200 dark:border-slate-800" />)
      i += 1
      continue
    }

    // Blockquote (consecutive > lines, rendered recursively)
    if (/^\s*>/.test(line)) {
      const inner: string[] = []
      while (i < lines.length && /^\s*>/.test(lines[i])) {
        inner.push(lines[i].replace(/^\s*>\s?/, ''))
        i += 1
      }
      blocks.push(
        <blockquote key={kg.next()} className="my-3 border-l-4 border-amber-400 bg-amber-50/60 py-1 pl-4 pr-3 text-slate-600 dark:bg-amber-950/20 dark:text-slate-300">
          <ReadmeMarkdown markdown={inner.join('\n')} />
        </blockquote>,
      )
      continue
    }

    // Pipe table: header row + --- separator + body rows
    if (line.includes('|') && i + 1 < lines.length && isTableSeparator(lines[i + 1])) {
      const head = splitTableRow(line)
      const aligns = splitTableRow(lines[i + 1]).map((c) =>
        c.startsWith(':') && c.endsWith(':') ? 'text-center' : c.endsWith(':') ? 'text-right' : 'text-left')
      i += 2
      const bodyRows: string[][] = []
      while (i < lines.length && lines[i].trim() && lines[i].includes('|')) {
        bodyRows.push(splitTableRow(lines[i]))
        i += 1
      }
      blocks.push(
        <div key={kg.next()} className="my-3 overflow-x-auto rounded-2xl border border-slate-200 dark:border-slate-800">
          <table className="w-full min-w-[260px] border-collapse text-left text-sm">
            <thead>
              <tr className="bg-slate-50 dark:bg-slate-800/60">
                {head.map((cell, c) => (
                  <th key={c} className={`px-3 py-2 font-extrabold text-slate-800 dark:text-slate-100 ${aligns[c] ?? ''}`}>
                    {renderInline(cell, kg)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {bodyRows.map((row, r) => (
                <tr key={r} className="border-t border-slate-100 dark:border-slate-800">
                  {head.map((_, c) => (
                    <td key={c} className={`px-3 py-2 align-top text-slate-600 dark:text-slate-300 ${aligns[c] ?? ''}`}>
                      {renderInline(row[c] ?? '', kg)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>,
      )
      continue
    }

    // List (possibly nested / task list)
    if (parseListItem(line)) {
      const items: ListItem[] = []
      while (i < lines.length) {
        const item = parseListItem(lines[i])
        if (!item) break
        items.push(item)
        i += 1
      }
      blocks.push(renderList(items, 0, items[0].indent, kg).node)
      continue
    }

    // Paragraph: consecutive plain lines, soft breaks preserved.
    const para: string[] = [line.trim()]
    i += 1
    while (i < lines.length && lines[i].trim() && !isBlockStart(i)) {
      para.push(lines[i].trim())
      i += 1
    }
    blocks.push(
      <p key={kg.next()} className="my-2 leading-relaxed text-slate-700 first:mt-0 dark:text-slate-200">
        {para.map((part, idx) => (
          <span key={idx}>
            {idx > 0 && <br />}
            {renderInline(part, kg)}
          </span>
        ))}
      </p>,
    )
  }

  return <div className="min-w-0 break-words text-[15px]">{blocks}</div>
}

// --- Profile README ---

const README_LIMIT = 10000

function readmeTemplates(username: string): { key: string; label: string; text: string }[] {
  const name = username ? `@${username}` : 'there'
  return [
    {
      key: 'freelancer',
      label: 'Freelancer',
      text: [
        `# Hi, I'm ${name} 👋`,
        '',
        'I help **startups and small businesses** ship fast, clean work.',
        '',
        '## What I do',
        '- Landing pages that convert',
        '- Web apps and dashboards',
        '- Fixes, polish and performance',
        '',
        '## Why hire me',
        '- [x] Fast replies and clear updates',
        '- [x] Fixed-price test project first',
        '- [ ] Your project here',
        '',
        '> Tell me what you are building — I will reply with a plan and a price.',
      ].join('\n'),
    },
    {
      key: 'developer',
      label: 'Developer',
      text: [
        `# ${name} — developer`,
        '',
        'I build with **React, TypeScript and Node**.',
        '',
        '## Stack',
        '',
        '| Area | Tools |',
        '| --- | --- |',
        '| Frontend | React · TypeScript · Tailwind |',
        '| Backend | Node · Go · PostgreSQL |',
        '',
        '## Currently',
        '- 🔭 Building something new',
        '- 🌱 Learning every week',
        '- 💬 Ask me about web apps',
        '',
        '```ts',
        "const hireMe = () => 'send me a message'",
        '```',
      ].join('\n'),
    },
    {
      key: 'business',
      label: 'Business',
      text: [
        `# Welcome to ${name}`,
        '',
        'We help customers **get results without the stress**.',
        '',
        '## Our services',
        '1. Consultation — free first chat',
        '2. Delivery — on time, every time',
        '3. Support — we stay after launch',
        '',
        '## Opening hours',
        '- Mon–Sat: 8am – 8pm',
        '- Sunday: closed',
        '',
        '---',
        '',
        '> Message us today for a quote.',
      ].join('\n'),
    },
    {
      key: 'minimal',
      label: 'Minimal',
      text: [
        `# ${name}`,
        '',
        'One line about what you do and who you help.',
        '',
        '- Skill one',
        '- Skill two',
        '- Skill three',
      ].join('\n'),
    },
  ]
}

export function ProfileReadme({ userId, username, isMe }: {
  userId: number
  username: string
  isMe?: boolean
}) {
  const [markdown, setMarkdown] = useState<string | null>(null)
  const [updatedAt, setUpdatedAt] = useState('')
  const [error, setError] = useState('')
  const [editing, setEditing] = useState(false)
  const [tab, setTab] = useState<'write' | 'preview'>('write')
  const [draft, setDraft] = useState('')
  const [saving, setSaving] = useState(false)
  const textareaRef = useRef<HTMLTextAreaElement | null>(null)

  const load = useCallback(async () => {
    setError('')
    try {
      const res = await api<ReadmeResponse>(`/api/users/${userId}/readme`)
      setMarkdown(res?.markdown ?? '')
      setUpdatedAt(res?.updatedAt ?? '')
    } catch (e) {
      // A missing README is just an empty one, not an error state.
      if ((e as { status?: number })?.status === 404) { setMarkdown(''); return }
      setError(e instanceof Error ? e.message : 'Could not load this README')
      setMarkdown('')
    }
  }, [userId])

  useEffect(() => { setEditing(false); void load() }, [load])

  const startEditing = () => {
    setDraft(markdown ?? '')
    setTab('write')
    setEditing(true)
    window.setTimeout(() => textareaRef.current?.focus(), 50)
  }

  const insertTemplate = (key: string) => {
    const tpl = readmeTemplates(username).find((t) => t.key === key)
    if (!tpl) return
    if (!draft.trim()) {
      setDraft(tpl.text)
    } else if (window.confirm('Replace your current draft with this template? Cancel appends it instead.')) {
      setDraft(tpl.text)
    } else {
      setDraft(`${draft.replace(/\n+$/, '')}\n\n${tpl.text}`)
    }
    setTab('write')
  }

  const save = async () => {
    if (draft.length > README_LIMIT) return
    setSaving(true)
    const ok = await act(async () => {
      const res = await api<ReadmeResponse>('/api/me/readme', {
        method: 'PUT',
        body: JSON.stringify({ markdown: draft }),
      })
      setMarkdown(res?.markdown ?? draft)
      setUpdatedAt(res?.updatedAt ?? new Date().toISOString())
    }, 'Could not save your README')
    setSaving(false)
    if (!ok) return
    toast('README saved', 'success')
    setEditing(false)
  }

  if (markdown === null) {
    // Keep the profile from jumping: a slim placeholder, not a full page.
    return (
      <section className={card} aria-label="Profile README" aria-busy="true">
        <div className="h-4 w-32 animate-pulse rounded-full bg-slate-200 dark:bg-slate-800" />
        <div className="mt-3 h-3.5 w-full animate-pulse rounded-full bg-slate-100 dark:bg-slate-800/70" />
        <div className="mt-2 h-3.5 w-2/3 animate-pulse rounded-full bg-slate-100 dark:bg-slate-800/70" />
      </section>
    )
  }

  if (editing && isMe) {
    const over = draft.length > README_LIMIT
    return (
      <section className={card} aria-label="Edit your profile README">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="min-w-0 flex-1 font-extrabold text-slate-900 dark:text-white">📄 Edit README</h3>
          <label className="text-sm font-semibold text-slate-600 dark:text-slate-300">
            <span className="sr-only">Insert a template</span>
            <select
              className="min-h-11 rounded-full border border-slate-300/80 bg-white px-3 py-2 text-sm font-semibold text-slate-700 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100"
              value=""
              onChange={(e) => { if (e.target.value) insertTemplate(e.target.value) }}
            >
              <option value="">Insert template…</option>
              {readmeTemplates(username).map((t) => (
                <option key={t.key} value={t.key}>{t.label}</option>
              ))}
            </select>
          </label>
        </div>

        <div className="mt-3 flex gap-2" role="tablist" aria-label="README editor">
          {([['write', 'Write'], ['preview', 'Preview']] as const).map(([key, label]) => (
            <button
              key={key}
              type="button"
              role="tab"
              aria-selected={tab === key}
              className={`${chip} ${tab === key ? 'bg-amber-700 text-white enabled:hover:bg-amber-800 dark:bg-amber-700 dark:enabled:hover:bg-amber-600' : ''}`}
              onClick={() => setTab(key)}
            >
              {label}
            </button>
          ))}
          <span
            aria-live="polite"
            className={`ml-auto self-center text-xs font-bold ${over ? 'text-red-600 dark:text-red-400' : 'text-slate-400'}`}
          >
            {draft.length.toLocaleString()}/{README_LIMIT.toLocaleString()}
          </span>
        </div>

        {tab === 'write' ? (
          <textarea
            ref={textareaRef}
            className={`${input} mt-3 min-h-72 resize-y font-mono text-sm leading-relaxed`}
            value={draft}
            aria-label="README markdown"
            placeholder={'# Hi, I’m …\n\nTell people what you do, your skills, and how to work with you.'}
            onChange={(e) => setDraft(e.target.value)}
          />
        ) : (
          <div className="mt-3 min-h-72 rounded-2xl border border-slate-200/80 p-4 dark:border-slate-800">
            {draft.trim()
              ? <ReadmeMarkdown markdown={draft} />
              : <p className="text-sm text-slate-500">Nothing to preview yet — write something first.</p>}
          </div>
        )}

        {over && (
          <p role="alert" className="mt-2 text-sm font-semibold text-red-600 dark:text-red-400">
            Your README is {(draft.length - README_LIMIT).toLocaleString()} characters over the limit.
          </p>
        )}

        <details className="mt-3 text-sm text-slate-500 dark:text-slate-400">
          <summary className="min-h-11 cursor-pointer py-2 font-bold text-slate-700 dark:text-slate-200">
            Markdown help
          </summary>
          <ul className="list-disc space-y-1 pl-5">
            <li><code># Heading</code>, <code>## Smaller heading</code></li>
            <li><code>**bold**</code>, <code>*italic*</code>, <code>~~strike~~</code>, <code>`code`</code></li>
            <li><code>- item</code> lists, <code>1. item</code> numbered, <code>- [x] done</code> checklists</li>
            <li><code>[text](https://example.com)</code> links and <code>![alt](https://…/image.png)</code> images</li>
            <li><code>&gt; quote</code>, <code>---</code> divider, <code>| a | b |</code> tables, triple-backtick code blocks</li>
            <li>Raw HTML is never run — tags show as plain text, and only safe links/images are kept.</li>
          </ul>
        </details>

        <div className="mt-4 flex flex-wrap gap-2">
          <button type="button" className={btn} disabled={saving || over} onClick={() => void save()}>
            {saving ? 'Saving…' : 'Save README'}
          </button>
          <button type="button" className={btnGhost} disabled={saving} onClick={() => setEditing(false)}>
            Cancel
          </button>
        </div>
      </section>
    )
  }

  if (!markdown.trim()) {
    if (!isMe) return null // empty README stays invisible to visitors
    return (
      <section className={card} aria-label="Profile README">
        <EmptyState
          title="📄 Add a profile README"
          hint="Introduce yourself like a GitHub profile: what you do, your skills, and why people should hire or follow you."
        />
        <div className="mt-4 text-center">
          <button type="button" className={btn} onClick={startEditing}>Write your README</button>
          {error && (
            <button type="button" className={`${btnGhost} ml-2`} onClick={() => void load()}>Retry load</button>
          )}
        </div>
      </section>
    )
  }

  return (
    <section className={card} aria-label={`${username ? `@${username}` : 'Profile'} README`}>
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <h3 className="min-w-0 flex-1 truncate text-sm font-extrabold uppercase tracking-wide text-slate-400 dark:text-slate-500">
          📄 README{username ? ` · @${username}` : ''}
        </h3>
        {updatedAt && (
          <span className="text-xs font-semibold text-slate-400">Updated {formatDate(updatedAt)}</span>
        )}
        {isMe && (
          <button type="button" className={btnGhost} onClick={startEditing}>✏️ Edit</button>
        )}
      </div>
      <ReadmeMarkdown markdown={markdown} />
    </section>
  )
}
