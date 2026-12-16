import {
  useCallback, useEffect, useRef, useState,
  type ReactNode,
} from 'react'
import { createPortal } from 'react-dom'
import {
  EmptyState, UNAUTHORIZED_EVENT, ViewSkeleton,
  act, api, btn, btnGhost, card, chip, input, navigateTo, responsiveImg, toast,
} from './ui'
import { ShareButtons } from './Share'
import { ReportBlockMenu } from './Trust'
import { HighlightsRow } from './Stories'
import { VideoPlayer } from './Video'
import { AdminBadgePanel, BadgeChips, ProfileReadme } from './Badges'
import { PortfolioGallery } from './Autopilot'

// Dedicated full profile page (/@username). App owns routing, the post
// composer/list (passed in as `postsContent`, shown on the Posts tab)
// and the own-profile manage cards (passed in as `manageContent`,
// shown in About); this module owns the profile header, tabs, wall,
// media/work/saved/likes and the edit-profile sheet.
//
// API contract: GET /api/profiles/{username} | GET /api/users/{id}/profile,
// PATCH /api/me/profile, POST|DELETE /api/me/cover, POST|DELETE
// /api/me/avatar, GET /api/me/liked-posts, GET /api/saved,
// GET|POST /api/users/{id}/wall.

export type PrivacyLevel = 'public' | 'friends' | 'only_me'
export type PrivacySection = 'about' | 'links' | 'skills' | 'work' | 'media' | 'services' | 'wall'
export type ProfilePrivacy = Record<PrivacySection, PrivacyLevel>

export type SocialPlatform =
  | 'x' | 'instagram' | 'linkedin' | 'github'
  | 'facebook' | 'youtube' | 'tiktok' | 'whatsapp'
export type SocialLinks = Partial<Record<SocialPlatform, string>>

export type ProfileService = {
  id: number; title: string; description: string
  priceKobo: number; deliveryDays: number; status: string
}
export type ProfileJob = {
  id: number; title: string; description: string
  budgetKobo: number; status: string; deadline: string
}
export type ProfileMedia = {
  id: number; imageUrl: string; videoUrl?: string; videoPosterUrl?: string; body: string; createdAt: string; title?: string
}
export type FreelancerSummary = {
  headline: string; ratingAvg: number; ratingCount: number; completedCount: number
}

export type TopFanInfo = { label: string; period: string; icon: string }

export type ProfileData = {
  id: number; name: string; username: string
  bio: string; location: string; status: string
  avatarUrl: string; coverUrl: string; headline: string; website: string
  skills: string[]; languages: string[]; socialLinks: SocialLinks
  pronouns: string; work: string; education: string; joinedAt: string
  friends: number; followers: number; following: number
  isFollowing: boolean; friendStatus: string; online: boolean
  isAdmin: boolean; emailVerified: boolean; verified: boolean
  isFreelancer: boolean; freelancer: FreelancerSummary | null
  postsCount: number; mediaCount: number
  services: ProfileService[]; jobs: ProfileJob[]; media: ProfileMedia[]
  completion: { percent: number; missing: string[] }
  privacy: ProfilePrivacy; hiddenSections: string[]
  restricted: boolean; isMe: boolean
  /** Present only when the API flags this member as a Top Fan /
   *  Social Star (weekly, monthly or all-time). */
  topFan: TopFanInfo | null
  socialStar: TopFanInfo | null
}

export type WallComment = {
  id: number; authorId: number; author: string
  authorAvatar?: string; username?: string; body: string; createdAt: string
}

/** Loose post shape for Saved/Likes cards (full Post lives in App). */
export type SimplePost = {
  id: number; authorId?: number; author?: string; authorAvatar?: string
  authorUsername?: string; title?: string; body?: string
  imageUrl?: string; videoUrl?: string; videoPosterUrl?: string; createdAt?: string
}

export type ProfileMe = {
  id: number; name: string; username: string; avatarUrl: string
  isAdmin: boolean; emailVerified?: boolean
}

export type ProfileChatPeer = {
  id: number; name: string; username: string; avatarUrl: string
  online: boolean; status: string
}

/** Fields App merges back into its `me` state after an edit/upload. */
export type MePatch = Partial<{
  name: string; username: string; bio: string; location: string
  status: string; avatarUrl: string; online: boolean; isAdmin: boolean
  followers: number; following: number; isFollowing: boolean
  emailVerified: boolean
}>

const PRIVACY_SECTIONS: { key: PrivacySection; label: string }[] = [
  { key: 'about', label: 'About' },
  { key: 'links', label: 'Links' },
  { key: 'skills', label: 'Skills & languages' },
  { key: 'work', label: 'Work & education' },
  { key: 'media', label: 'Media' },
  { key: 'services', label: 'Services & jobs' },
  { key: 'wall', label: 'Wall' },
]
const PRIVACY_OPTIONS: { value: PrivacyLevel; label: string }[] = [
  { value: 'public', label: '🌍 Public' },
  { value: 'friends', label: '👥 Friends only' },
  { value: 'only_me', label: '🔒 Only me' },
]
const SECTION_LABEL: Record<string, string> = {
  about: 'About', links: 'Links', skills: 'Skills & languages',
  work: 'Work & education', media: 'Media', services: 'Services & jobs',
  wall: 'Wall', posts: 'Posts',
}

const SOCIAL_PLATFORMS: { key: SocialPlatform; label: string; placeholder: string }[] = [
  { key: 'x', label: 'X (Twitter)', placeholder: '@handle or https://x.com/handle' },
  { key: 'instagram', label: 'Instagram', placeholder: '@handle or profile URL' },
  { key: 'linkedin', label: 'LinkedIn', placeholder: 'username or profile URL' },
  { key: 'github', label: 'GitHub', placeholder: 'username or profile URL' },
  { key: 'facebook', label: 'Facebook', placeholder: 'username or profile URL' },
  { key: 'youtube', label: 'YouTube', placeholder: '@handle or channel URL' },
  { key: 'tiktok', label: 'TikTok', placeholder: '@handle or profile URL' },
  { key: 'whatsapp', label: 'WhatsApp', placeholder: 'Phone number, e.g. +234…' },
]

// --- Small helpers ---

const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const count = (n: number) => n.toLocaleString()

function parseDate(value: string): Date | null {
  if (!value) return null
  // Backend timestamps may be "2026-12-15 10:30:00" (UTC, no zone) or ISO.
  const iso = /^\d{4}-\d{2}-\d{2}[ ]\d{2}:\d{2}/.test(value)
    ? value.replace(' ', 'T') + (/([zZ]|[+-]\d{2}:?\d{2})$/.test(value) ? '' : 'Z')
    : value
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? null : d
}
function formatJoined(value: string): string {
  const d = parseDate(value)
  return d ? d.toLocaleDateString(undefined, { month: 'long', year: 'numeric' }) : value
}
function formatDate(value?: string): string {
  if (!value) return ''
  const d = parseDate(value)
  return d ? d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' }) : value
}

/** Only http(s) URLs are ever linked; bare domains get https://. */
export function safeHttpUrl(value: string): string | null {
  const v = value.trim()
  if (!v || v.startsWith('//')) return null
  const candidate = /^[a-z][a-z0-9+.-]*:/i.test(v) ? v : `https://${v}`
  try {
    const url = new URL(candidate)
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return null
    if (!url.hostname.includes('.')) return null
    return url.href
  } catch { return null }
}
function displayUrl(href: string): string {
  return href.replace(/^https?:\/\//, '').replace(/\/$/, '')
}

/** Social values may be a full URL, an @handle, or a WhatsApp number. */
function socialUrl(platform: SocialPlatform, value: string): string | null {
  const v = value.trim()
  if (!v) return null
  if (/^https?:\/\//i.test(v)) return safeHttpUrl(v)
  if (platform === 'whatsapp') {
    const digits = v.replace(/\D/g, '')
    return digits.length >= 7 ? `https://wa.me/${digits}` : null
  }
  const handle = v.replace(/^@/, '')
  if (!/^[A-Za-z0-9_.-]+$/.test(handle)) return null
  switch (platform) {
    case 'x': return `https://x.com/${handle}`
    case 'instagram': return `https://www.instagram.com/${handle}`
    case 'linkedin': return `https://www.linkedin.com/in/${handle}`
    case 'github': return `https://github.com/${handle}`
    case 'facebook': return `https://www.facebook.com/${handle}`
    case 'youtube': return `https://www.youtube.com/@${handle}`
    case 'tiktok': return `https://www.tiktok.com/@${handle}`
    default: return null
  }
}

const MISSING_LABEL: Record<string, string> = {
  avatar: 'Add a profile photo', avatarUrl: 'Add a profile photo',
  cover: 'Add a cover photo', coverUrl: 'Add a cover photo',
  headline: 'Add a headline', bio: 'Write a short bio',
  location: 'Add your location', website: 'Add your website',
  skills: 'Add your skills', languages: 'Add languages you speak',
  pronouns: 'Add your pronouns', work: 'Add where you work',
  education: 'Add your education', socialLinks: 'Add social links',
  status: 'Set a status', name: 'Add your name', username: 'Pick a username',
  emailVerified: 'Verify your email',
}
function missingLabel(key: string): string {
  return MISSING_LABEL[key]
    ?? key.replace(/([a-z])([A-Z])/g, '$1 $2').replace(/^./, (c) => c.toUpperCase())
}

function num(v: unknown): number { return typeof v === 'number' && Number.isFinite(v) ? v : 0 }

/** Tolerate topFan/socialStar as boolean, period string, or object. */
function normalizeTopFan(raw: unknown, fallbackLabel: string, fallbackIcon: string): TopFanInfo | null {
  const periodOf = (v: string) => {
    const m = v.match(/weekly|monthly|all.?time/i)
    return m ? (/weekly/i.test(m[0]) ? 'Weekly' : /monthly/i.test(m[0]) ? 'Monthly' : 'All-time') : ''
  }
  if (raw === true) return { label: fallbackLabel, period: '', icon: fallbackIcon }
  if (typeof raw === 'string' && raw.trim()) {
    return { label: fallbackLabel, period: periodOf(raw), icon: fallbackIcon }
  }
  if (raw && typeof raw === 'object') {
    const o = raw as Record<string, unknown>
    if (o.isTopFan === false || o.earned === false || o.active === false) return null
    const label = typeof o.label === 'string' && o.label.trim() ? o.label.trim()
      : typeof o.name === 'string' && o.name.trim() ? o.name.trim() : fallbackLabel
    const periodRaw = [o.period, o.window, o.label, o.name]
      .find((v) => typeof v === 'string') as string | undefined
    return {
      label,
      period: periodRaw ? periodOf(periodRaw) : '',
      icon: typeof o.icon === 'string' && o.icon ? o.icon : fallbackIcon,
    }
  }
  return null
}
function str(v: unknown): string { return typeof v === 'string' ? v : '' }
function strArray(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []
}

/** Fill defaults so restricted/partial payloads never crash the page. */
function normalizeProfile(raw: unknown, meId: number): ProfileData {
  const r = (raw ?? {}) as Partial<ProfileData>
  const privacy = { ...Object.fromEntries(PRIVACY_SECTIONS.map((s) => [s.key, 'public'])),
    ...r.privacy } as ProfilePrivacy
  const id = num(r.id)
  return {
    id, name: str(r.name), username: str(r.username),
    bio: str(r.bio), location: str(r.location), status: str(r.status),
    avatarUrl: str(r.avatarUrl), coverUrl: str(r.coverUrl),
    headline: str(r.headline), website: str(r.website),
    skills: strArray(r.skills), languages: strArray(r.languages),
    socialLinks: (r.socialLinks && typeof r.socialLinks === 'object') ? r.socialLinks : {},
    pronouns: str(r.pronouns), work: str(r.work), education: str(r.education),
    joinedAt: str(r.joinedAt),
    friends: num(r.friends), followers: num(r.followers), following: num(r.following),
    isFollowing: r.isFollowing === true,
    friendStatus: str(r.friendStatus) || 'none',
    online: r.online === true, isAdmin: r.isAdmin === true,
    emailVerified: r.emailVerified === true, verified: r.verified === true,
    isFreelancer: r.isFreelancer === true || !!r.freelancer,
    freelancer: r.freelancer ?? null,
    postsCount: num(r.postsCount),
    mediaCount: num(r.mediaCount) || (Array.isArray(r.media) ? r.media.length : 0),
    services: Array.isArray(r.services) ? r.services : [],
    jobs: Array.isArray(r.jobs) ? r.jobs : [],
    media: Array.isArray(r.media) ? r.media : [],
    completion: {
      percent: Math.min(100, Math.max(0, num(r.completion?.percent))),
      missing: strArray(r.completion?.missing),
    },
    privacy,
    hiddenSections: strArray(r.hiddenSections),
    restricted: r.restricted === true,
    isMe: r.isMe === true || (id > 0 && id === meId),
    topFan: normalizeTopFan(
      (r as Record<string, unknown>).topFan, 'Top Fan', '🔥'),
    socialStar: normalizeTopFan(
      (r as Record<string, unknown>).socialStar
        ?? (r as Record<string, unknown>).topInteraction,
      'Social Star', '🌟'),
  }
}

/** Saved/liked endpoints return Post[]; tolerate a wrapped shape too. */
function extractPosts(data: unknown): SimplePost[] {
  if (Array.isArray(data)) return data as SimplePost[]
  if (data && typeof data === 'object') {
    const o = data as Record<string, unknown>
    for (const key of ['posts', 'saved', 'liked', 'items']) {
      if (Array.isArray(o[key])) return o[key] as SimplePost[]
    }
  }
  return []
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
    throw new Error(typeof data.error === 'string' && data.error ? data.error : 'Upload failed')
  }
  return data
}

function unwrapProfile(data: unknown): Record<string, unknown> | null {
  if (!data || typeof data !== 'object') return null
  const o = data as Record<string, unknown>
  for (const key of ['profile', 'user', 'me']) {
    const inner = o[key]
    if (inner && typeof inner === 'object') return inner as Record<string, unknown>
  }
  return o
}

// --- Small components ---

function VerifiedBadge() {
  return (
    <span role="img" aria-label="Verified" title="Verified"
      className="ml-1.5 inline-grid h-5 w-5 shrink-0 place-items-center rounded-full bg-sky-500 align-middle text-[11px] font-extrabold text-white">
      ✓
    </span>
  )
}

function ProfileAvatar({ profile, size = 'h-24 w-24 sm:h-28 sm:w-28' }: {
  profile: { name: string; avatarUrl: string; online: boolean }; size?: string
}) {
  return (
    <span className="relative inline-block shrink-0">
      {profile.avatarUrl
        ? <img src={profile.avatarUrl} {...responsiveImg(profile.avatarUrl, '112px', [112, 224])} alt="" width={112} height={112} decoding="async" fetchPriority="high"
            className={`${size} rounded-full object-cover ring-4 ring-white dark:ring-slate-900`} />
        : <span aria-hidden="true"
            className={`grid ${size} place-items-center rounded-full bg-amber-100 text-4xl font-extrabold text-amber-700 ring-4 ring-white dark:bg-amber-950 dark:ring-slate-900`}>
            {(profile.name || '?').charAt(0).toUpperCase()}
          </span>}
      {profile.online && (
        <span aria-label="Online now" title="Online now"
          className="absolute bottom-1 right-1 h-4 w-4 rounded-full border-2 border-white bg-green-500 dark:border-slate-900" />
      )}
    </span>
  )
}

function CompletionMeter({ profile, onEdit }: { profile: ProfileData; onEdit?: (field?: string) => void }) {
  const { percent, missing } = profile.completion
  return (
    <section className={card} aria-label="Profile completion">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <h2 className="font-extrabold text-slate-900 dark:text-white">
            Your profile is {percent}% complete
          </h2>
          <p className="mt-0.5 text-sm text-slate-500">
            Complete profiles get more trust, friends and clients.
          </p>
        </div>
        {onEdit && <button type="button" className={btn} onClick={() => onEdit()}>Complete profile</button>}
      </div>
      <div className="mt-3 h-2.5 overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800"
        role="progressbar" aria-valuenow={percent} aria-valuemin={0} aria-valuemax={100}
        aria-label={`Profile ${percent}% complete`}>
        <div className="h-full rounded-full bg-gradient-to-r from-amber-400 to-orange-600 transition-[width] duration-500"
          style={{ width: `${percent}%` }} />
      </div>
      {missing.length > 0 && (
        <ul className="mt-3 flex flex-wrap gap-2" aria-label="Still missing">
          {missing.map((m) => (
            <li key={m}>
              {onEdit ? (
                <button type="button" onClick={() => onEdit(m)}
                  className="min-h-11 rounded-full bg-amber-50 px-3 py-1 text-xs font-semibold text-amber-700 transition hover:bg-amber-100 active:scale-[0.98] dark:bg-amber-950 dark:text-amber-300 dark:hover:bg-amber-900">
                  {missingLabel(m)}
                </button>
              ) : (
                <span className="inline-block rounded-full bg-amber-50 px-3 py-1 text-xs font-semibold text-amber-700 dark:bg-amber-950 dark:text-amber-300">
                  {missingLabel(m)}
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function SimplePostCard({ post, goProfile }: { post: SimplePost; goProfile: (id: number) => void }) {
  const author = post.author || 'KudiCircle member'
  return (
    <article className={`${card} list-in kc-cv`}>
      <div className="flex items-center gap-3">
        {post.authorAvatar
          ? <img src={post.authorAvatar} alt="" width={40} height={40} loading="lazy" decoding="async" className="h-10 w-10 shrink-0 rounded-full object-cover" />
          : <span aria-hidden="true" className="grid h-10 w-10 shrink-0 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950">{author.charAt(0).toUpperCase()}</span>}
        <div className="min-w-0">
          {post.authorId
            ? <button type="button" onClick={() => goProfile(post.authorId!)} className="block max-w-full truncate font-bold text-slate-900 dark:text-white">{author}</button>
            : <span className="block truncate font-bold text-slate-900 dark:text-white">{author}</span>}
          <p className="truncate text-xs text-slate-500">
            {post.authorUsername ? `@${post.authorUsername}` : ''}
            {post.createdAt ? `${post.authorUsername ? ' · ' : ''}${formatDate(post.createdAt)}` : ''}
          </p>
        </div>
      </div>
      {post.title && <h3 className="mt-3 font-extrabold text-slate-900 dark:text-white">{post.title}</h3>}
      {post.body && <p className="mt-1.5 whitespace-pre-wrap break-words text-sm leading-relaxed">{post.body}</p>}
      {post.imageUrl && (
        <img src={post.imageUrl} {...responsiveImg(post.imageUrl)} alt={`Photo shared by ${author}`} loading="lazy" decoding="async"
          className="mt-3 aspect-[16/10] max-h-80 w-full rounded-2xl object-cover" />
      )}
      {post.videoUrl && <VideoPlayer src={post.videoUrl} poster={post.videoPosterUrl} label={`Video shared by ${author}`} className="mt-3" />}
    </article>
  )
}

function HiddenNote({ section, name, isMe }: { section: string; name: string; isMe: boolean }) {
  return (
    <p className="rounded-2xl bg-slate-50 px-4 py-3 text-sm text-slate-500 dark:bg-slate-800/60">
      🔒 {SECTION_LABEL[section] ?? section}{' '}
      {isMe
        ? 'is hidden from some visitors by your privacy settings below.'
        : `is hidden by ${name}'s privacy settings.`}
    </p>
  )
}

// --- Edit profile sheet ---

type EditForm = {
  name: string; username: string; headline: string; bio: string
  location: string; status: string; website: string; pronouns: string
  work: string; education: string; skills: string; languages: string
  socialLinks: Record<SocialPlatform, string>; privacy: ProfilePrivacy
}

function formFromProfile(p: ProfileData): EditForm {
  return {
    name: p.name, username: p.username, headline: p.headline, bio: p.bio,
    location: p.location, status: p.status, website: p.website,
    pronouns: p.pronouns, work: p.work, education: p.education,
    skills: p.skills.join(', '), languages: p.languages.join(', '),
    socialLinks: Object.fromEntries(
      SOCIAL_PLATFORMS.map((s) => [s.key, p.socialLinks[s.key] ?? '']),
    ) as Record<SocialPlatform, string>,
    privacy: { ...p.privacy },
  }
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

export type ImageKind = 'avatar' | 'cover'

function EditProfileSheet({ profile, imageBusy, focusField, onClose, onSaved, onImageChange, onImageRemove }: {
  profile: ProfileData
  imageBusy: string
  /** Completion-hint key to scroll to + focus when the sheet opens. */
  focusField?: string
  onClose: () => void
  /** next = fresh profile from the server, or null to refetch. */
  onSaved: (next: ProfileData | null, form: EditForm) => Promise<void>
  onImageChange: (kind: ImageKind, file: File) => Promise<void>
  onImageRemove: (kind: ImageKind) => Promise<void>
}) {
  const [form, setForm] = useState<EditForm>(() => formFromProfile(profile))
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const avatarRef = useRef<HTMLInputElement>(null)
  const coverRef = useRef<HTMLInputElement>(null)
  const dialogRef = useRef<HTMLDivElement>(null)
  const set = (patch: Partial<EditForm>) => setForm((f) => ({ ...f, ...patch }))

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('keydown', onKey)
    const prevOverflow = document.documentElement.style.overflow
    document.documentElement.style.overflow = 'hidden'
    return () => {
      document.removeEventListener('keydown', onKey)
      document.documentElement.style.overflow = prevOverflow
    }
  }, [onClose])

  // Hint chips open the sheet on the relevant field: scroll it into
  // view inside the sheet and focus it (buttons for avatar/cover).
  useEffect(() => {
    if (!focusField) return
    const aliases: Record<string, string> = {
      avatarUrl: 'avatar', coverUrl: 'cover', emailVerified: 'name',
    }
    const key = aliases[focusField] ?? focusField
    const timer = window.setTimeout(() => {
      const el = dialogRef.current?.querySelector<HTMLElement>(
        `[data-profile-field="${key}"]`)
      if (!el) return
      el.scrollIntoView({ block: 'center', behavior: 'smooth' })
      el.focus({ preventScroll: true })
    }, 80)
    return () => window.clearTimeout(timer)
  }, [focusField])

  async function save() {
    const name = form.name.trim()
    const username = form.username.trim().toLowerCase().replace(/^@/, '')
    if (!name) { setError('Your name cannot be empty.'); return }
    if (!/^[a-z0-9_]{3,30}$/.test(username)) {
      setError('Username must be 3–30 lowercase letters, numbers or underscores.')
      return
    }
    const website = form.website.trim()
    if (website && !safeHttpUrl(website)) {
      setError('Website must be a valid address, e.g. https://example.com')
      return
    }
    setError('')
    setSaving(true)
    try {
      const split = (v: string) => v.split(',').map((s) => s.trim()).filter(Boolean)
      const data = await api<unknown>('/api/me/profile', {
        method: 'PATCH',
        body: JSON.stringify({
          name, username,
          headline: form.headline.trim(), bio: form.bio.trim(),
          location: form.location.trim(), status: form.status.trim(),
          website: website ? safeHttpUrl(website) : '',
          pronouns: form.pronouns.trim(), work: form.work.trim(),
          education: form.education.trim(),
          skills: split(form.skills), languages: split(form.languages),
          socialLinks: Object.fromEntries(
            SOCIAL_PLATFORMS.map((s) => [s.key, form.socialLinks[s.key].trim()]),
          ),
          privacy: form.privacy,
        }),
      })
      const raw = unwrapProfile(data)
      const next = raw && num(raw.id) > 0
        ? normalizeProfile({ ...profile, ...raw }, profile.id)
        : null
      await onSaved(next, { ...form, name, username })
      toast('Profile saved', 'success')
      onClose()
    } catch (e) {
      const message = e instanceof Error ? e.message : 'Could not save your profile'
      setError(message)
      toast(message, 'error')
    } finally { setSaving(false) }
  }

  const imagePicker = (kind: ImageKind, ref: React.RefObject<HTMLInputElement | null>) => (
    <input ref={ref} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
      aria-label={kind === 'avatar' ? 'Upload profile photo' : 'Upload cover photo'}
      onChange={(e) => {
        const f = e.target.files?.[0]
        e.target.value = ''
        if (f) void onImageChange(kind, f)
      }} />
  )

  // Portal to <body>: ancestors with a transform (the .view-in page
  // entrance animation) become the containing block for fixed
  // descendants, which anchored this sheet to the bottom of the whole
  // page instead of the viewport — tapping Complete profile mid-page
  // looked like nothing happened.
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-end justify-center bg-slate-950/50 sm:items-center sm:p-6"
      onClick={onClose}>
      <div ref={dialogRef} role="dialog" aria-modal="true" aria-label="Edit profile"
        className="sheet-in max-h-[92dvh] w-full max-w-2xl overflow-y-auto overscroll-contain rounded-t-3xl bg-white pb-[max(1.25rem,env(safe-area-inset-bottom))] shadow-xl sm:rounded-3xl sm:pb-6 dark:bg-slate-900"
        onClick={(e) => e.stopPropagation()}>
        <div className="sticky top-0 z-10 flex items-center gap-3 border-b border-slate-200 bg-white/95 px-5 py-3 backdrop-blur dark:border-slate-800 dark:bg-slate-900/95">
          <h2 className="min-w-0 flex-1 truncate text-lg font-extrabold text-slate-900 dark:text-white">
            Edit profile
          </h2>
          <button type="button" className={btn} disabled={saving} onClick={() => void save()}>
            {saving ? 'Saving…' : 'Save'}
          </button>
          <button type="button" aria-label="Close edit profile" onClick={onClose}
            className="touch-target shrink-0 rounded-full text-slate-500 dark:text-slate-400">✕</button>
        </div>

        <div className="space-y-5 px-5 pt-4">
          {error && (
            <p role="alert" className="rounded-2xl border border-red-300 bg-red-50 px-4 py-3 text-sm font-semibold text-red-700 dark:border-red-800 dark:bg-red-950 dark:text-red-200">
              {error}
            </p>
          )}

          {/* Cover + avatar */}
          <section aria-label="Profile photos">
            <div className="relative h-28 overflow-hidden rounded-2xl">
              {profile.coverUrl
                ? <img src={profile.coverUrl} {...responsiveImg(profile.coverUrl, '(max-width: 640px) 100vw, 720px')} alt="Your cover photo" loading="lazy" decoding="async" className="h-full w-full object-cover" />
                : <div aria-hidden="true" className="h-full w-full bg-gradient-to-br from-amber-400 via-orange-500 to-amber-600" />}
              <div className="absolute bottom-2 right-2 flex gap-2">
                <button type="button" className={chip} disabled={!!imageBusy} data-profile-field="cover"
                  onClick={() => coverRef.current?.click()}>
                  {imageBusy === 'cover' ? 'Uploading…' : '🖼️ Change cover'}
                </button>
                {profile.coverUrl && (
                  <button type="button" className={chip} disabled={!!imageBusy}
                    onClick={() => void onImageRemove('cover')}>
                    {imageBusy === 'cover-remove' ? 'Removing…' : 'Remove'}
                  </button>
                )}
              </div>
            </div>
            <div className="relative z-10 -mt-10 flex flex-wrap items-end gap-3 px-2">
              <ProfileAvatar profile={profile} size="h-20 w-20" />
              <div className="flex flex-wrap gap-2 pb-1">
                <button type="button" className={chip} disabled={!!imageBusy} data-profile-field="avatar"
                  onClick={() => avatarRef.current?.click()}>
                  {imageBusy === 'avatar' ? 'Uploading…' : '📷 Change photo'}
                </button>
                {profile.avatarUrl && (
                  <button type="button" className={chip} disabled={!!imageBusy}
                    onClick={() => void onImageRemove('avatar')}>
                    {imageBusy === 'avatar-remove' ? 'Removing…' : 'Remove photo'}
                  </button>
                )}
              </div>
            </div>
            {imagePicker('avatar', avatarRef)}
            {imagePicker('cover', coverRef)}
          </section>

          {profile.completion.percent < 100 && <CompletionMeter profile={profile} />}

          <section aria-label="Basic details" className="grid gap-4 sm:grid-cols-2">
            <Field label="Name">
              <input aria-label="Name" data-profile-field="name" value={form.name} maxLength={80}
                onChange={(e) => set({ name: e.target.value })} className={`${input} mt-1`} />
            </Field>
            <Field label="Username" hint={`Your profile link: /@${form.username.trim().toLowerCase().replace(/^@/, '') || 'username'}`}>
              <input aria-label="Username" data-profile-field="username" value={form.username} maxLength={30}
                autoCapitalize="none" autoCorrect="off" spellCheck={false}
                onChange={(e) => set({ username: e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, '') })}
                className={`${input} mt-1`} />
            </Field>
            <Field label="Headline / tagline">
              <input aria-label="Headline" data-profile-field="headline" value={form.headline} maxLength={120}
                placeholder="e.g. Web designer helping startups launch"
                onChange={(e) => set({ headline: e.target.value })} className={`${input} mt-1`} />
            </Field>
            <Field label="Status / mood">
              <input aria-label="Status" data-profile-field="status" value={form.status} maxLength={80}
                placeholder="e.g. Open to new projects"
                onChange={(e) => set({ status: e.target.value })} className={`${input} mt-1`} />
            </Field>
          </section>

          <Field label="Bio">
            <textarea aria-label="Bio" data-profile-field="bio" value={form.bio} rows={4} maxLength={500}
              placeholder="Tell people who you are and what you do…"
              onChange={(e) => set({ bio: e.target.value })}
              className="mt-1 w-full resize-none rounded-2xl border border-slate-300 p-4 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          </Field>

          <section aria-label="More details" className="grid gap-4 sm:grid-cols-2">
            <Field label="Location">
              <input aria-label="Location" data-profile-field="location" value={form.location} maxLength={80}
                placeholder="e.g. Kano, Nigeria"
                onChange={(e) => set({ location: e.target.value })} className={`${input} mt-1`} />
            </Field>
            <Field label="Website">
              <input aria-label="Website" data-profile-field="website" value={form.website} inputMode="url"
                autoCapitalize="none" autoCorrect="off" spellCheck={false}
                placeholder="https://example.com"
                onChange={(e) => set({ website: e.target.value })} className={`${input} mt-1`} />
            </Field>
            <Field label="Pronouns">
              <input aria-label="Pronouns" data-profile-field="pronouns" value={form.pronouns} maxLength={40}
                placeholder="e.g. he/him"
                onChange={(e) => set({ pronouns: e.target.value })} className={`${input} mt-1`} />
            </Field>
            <Field label="Work">
              <input aria-label="Work" data-profile-field="work" value={form.work} maxLength={120}
                placeholder="e.g. Founder at MercuReal Tech Solutions"
                onChange={(e) => set({ work: e.target.value })} className={`${input} mt-1`} />
            </Field>
            <Field label="Education">
              <input aria-label="Education" data-profile-field="education" value={form.education} maxLength={120}
                placeholder="e.g. BSc Computer Science"
                onChange={(e) => set({ education: e.target.value })} className={`${input} mt-1`} />
            </Field>
            <Field label="Skills" hint="Separate with commas">
              <input aria-label="Skills" data-profile-field="skills" value={form.skills}
                placeholder="React, TypeScript, UI design"
                onChange={(e) => set({ skills: e.target.value })} className={`${input} mt-1`} />
            </Field>
            <Field label="Languages" hint="Separate with commas">
              <input aria-label="Languages" data-profile-field="languages" value={form.languages}
                placeholder="English, Hausa"
                onChange={(e) => set({ languages: e.target.value })} className={`${input} mt-1`} />
            </Field>
          </section>

          <section aria-label="Social links">
            <h3 className="font-extrabold text-slate-900 dark:text-white">Social links</h3>
            <div className="mt-3 grid gap-4 sm:grid-cols-2">
              {SOCIAL_PLATFORMS.map((s) => (
                <Field key={s.key} label={s.label}>
                  <input aria-label={s.label} data-profile-field={s.key === 'x' ? 'socialLinks' : undefined} value={form.socialLinks[s.key]}
                    autoCapitalize="none" autoCorrect="off" spellCheck={false}
                    placeholder={s.placeholder}
                    onChange={(e) => set({
                      socialLinks: { ...form.socialLinks, [s.key]: e.target.value },
                    })}
                    className={`${input} mt-1`} />
                </Field>
              ))}
            </div>
          </section>

          <section aria-label="Privacy">
            <h3 className="font-extrabold text-slate-900 dark:text-white">Who can see each section?</h3>
            <div className="mt-3 grid gap-4 sm:grid-cols-2">
              {PRIVACY_SECTIONS.map((s) => (
                <Field key={s.key} label={s.label}>
                  <select aria-label={`${s.label} privacy`} value={form.privacy[s.key]}
                    onChange={(e) => set({
                      privacy: { ...form.privacy, [s.key]: e.target.value as PrivacyLevel },
                    })}
                    className={`${input} mt-1`}>
                    {PRIVACY_OPTIONS.map((o) => (
                      <option key={o.value} value={o.value}>{o.label}</option>
                    ))}
                  </select>
                </Field>
              ))}
            </div>
          </section>

          <div className="flex flex-wrap gap-2 pb-1">
            <button type="button" className={btn} disabled={saving} onClick={() => void save()}>
              {saving ? 'Saving…' : 'Save profile'}
            </button>
            <button type="button" className={btnGhost} disabled={saving} onClick={onClose}>Cancel</button>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}

// --- Profile page ---

type ProfileTab = 'posts' | 'about' | 'media' | 'work' | 'wall' | 'saved' | 'likes'
type PostListState = { items: SimplePost[]; loading: boolean; error: string; loaded: boolean }

const EMPTY_POST_LIST: PostListState = { items: [], loading: false, error: '', loaded: false }

export function ProfilePage({ me, userId, username, postsContent, manageContent,
  openChat, refreshSide, goProfile, goFreelance, onResolved, onMeUpdated }: {
  me: ProfileMe
  /** 0 when arriving via /@username before the id is resolved. */
  userId: number
  username?: string
  /** Composer (own profile) + post list from App, shown on Posts tab. */
  postsContent: ReactNode
  /** Own-only manage cards from App (referrals, push, sessions, …). */
  manageContent?: ReactNode
  openChat: (peer: ProfileChatPeer) => void
  refreshSide: () => Promise<void>
  goProfile: (id: number) => void
  goFreelance: () => void
  /** Tell App the canonical id/username so it can fix the URL + posts. */
  onResolved: (p: { id: number; username: string }) => void
  onMeUpdated: (patch: MePatch) => void
}) {
  const [profile, setProfile] = useState<ProfileData | null>(null)
  const [loadError, setLoadError] = useState('')
  const [tab, setTab] = useState<ProfileTab>('posts')
  const [editing, setEditing] = useState(false)
  const [editFocus, setEditFocus] = useState<string | undefined>(undefined)
  const [actionBusy, setActionBusy] = useState('')
  const [imageBusy, setImageBusy] = useState('')
  const [wall, setWall] = useState<WallComment[]>([])
  const [wallState, setWallState] = useState<'idle' | 'loading' | 'ready' | 'hidden'>('idle')
  const [wallDraft, setWallDraft] = useState('')
  const [wallBusy, setWallBusy] = useState(false)
  const [saved, setSaved] = useState<PostListState>(EMPTY_POST_LIST)
  const [likes, setLikes] = useState<PostListState>(EMPTY_POST_LIST)
  const [lightbox, setLightbox] = useState<ProfileMedia | null>(null)
  const avatarRef = useRef<HTMLInputElement>(null)
  const coverRef = useRef<HTMLInputElement>(null)

  const openEditor = useCallback((field?: string) => {
    try {
      setEditFocus(field)
      setEditing(true)
    } catch {
      toast('Could not open the profile editor — please refresh and try again', 'error')
    }
  }, [])

  // The same person can be addressed by id or by username (and the
  // username can change after an edit). Remember every key that maps
  // to the loaded profile so App canonicalising the URL/props does
  // not trigger a refetch + skeleton flash.
  const targetKey = username ? `u:${username.toLowerCase()}` : `id:${userId}`
  const loadedKeysRef = useRef<Set<string>>(new Set())
  const profileRef = useRef<ProfileData | null>(null)
  const requestSeqRef = useRef(0)
  const onResolvedRef = useRef(onResolved)
  onResolvedRef.current = onResolved

  const applyProfile = useCallback((p: ProfileData) => {
    profileRef.current = p
    loadedKeysRef.current = new Set([`id:${p.id}`, `u:${p.username.toLowerCase()}`])
    setProfile(p)
    setLoadError('')
    if (p.id > 0 && p.username) onResolvedRef.current({ id: p.id, username: p.username })
  }, [])

  const fetchById = useCallback(async (id: number): Promise<ProfileData> => {
    try {
      return normalizeProfile(await api<unknown>(`/api/users/${id}/profile`), me.id)
    } catch (e) {
      // Backend profile endpoint not landed yet: fall back to the
      // legacy user payload so the page still renders.
      if ((e as { status?: number })?.status !== 404) throw e
      return normalizeProfile(await api<unknown>(`/api/users/${id}`), me.id)
    }
  }, [me.id])

  const fetchProfile = useCallback(async (): Promise<ProfileData> => {
    if (!username) return fetchById(userId)
    try {
      return normalizeProfile(
        await api<unknown>(`/api/profiles/${encodeURIComponent(username)}`), me.id)
    } catch (e) {
      if ((e as { status?: number })?.status !== 404) throw e
      if (/^\d+$/.test(username)) return fetchById(Number(username))
      const found = (await api<{ users: { id: number; username: string }[] }>(
        `/api/search?q=${encodeURIComponent(username)}`)).users
      const match = found.find((u) => u.username.toLowerCase() === username.toLowerCase())
      if (match) return fetchById(match.id)
      throw e
    }
  }, [username, userId, me.id, fetchById])

  const load = useCallback(async () => {
    const seq = ++requestSeqRef.current
    try {
      const p = await fetchProfile()
      if (requestSeqRef.current === seq) applyProfile(p)
    } catch (e) {
      if (requestSeqRef.current !== seq) return
      profileRef.current = null
      setProfile(null)
      setLoadError((e as { status?: number })?.status === 404
        ? 'This profile could not be found. The username may have changed.'
        : 'Could not load this profile — check your connection and try again.')
    }
  }, [fetchProfile, applyProfile])

  /** Refresh the already-loaded profile in place (follow, edit, …). */
  const reload = useCallback(async () => {
    const current = profileRef.current
    if (!current) { await load(); return }
    const seq = ++requestSeqRef.current
    try {
      const p = await fetchById(current.id)
      if (requestSeqRef.current === seq) applyProfile(p)
    } catch { /* keep showing the current profile */ }
  }, [fetchById, applyProfile, load])

  useEffect(() => {
    if (loadedKeysRef.current.has(targetKey) && profileRef.current) return
    // A different person: reset per-profile state before fetching.
    loadedKeysRef.current = new Set()
    profileRef.current = null
    setProfile(null)
    setLoadError('')
    setTab('posts')
    setEditing(false)
    setWall([])
    setWallState('idle')
    setWallDraft('')
    setSaved(EMPTY_POST_LIST)
    setLikes(EMPTY_POST_LIST)
    setLightbox(null)
    void load()
  }, [targetKey, load])

  useEffect(() => {
    if (!lightbox) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setLightbox(null) }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [lightbox])

  const isMe = !!profile && (profile.isMe || profile.id === me.id)
  const profileId = profile?.id ?? 0

  // Wall loads lazily the first time its tab opens.
  useEffect(() => {
    if (tab !== 'wall' || !profileId || wallState !== 'idle') return
    setWallState('loading')
    api<WallComment[]>(`/api/users/${profileId}/wall`)
      .then((items) => { setWall(items); setWallState('ready') })
      .catch(() => setWallState('hidden'))
  }, [tab, profileId, wallState])

  // Saved / Likes (own profile only), also lazy per tab.
  useEffect(() => {
    if (!isMe) return
    const loadList = async (
      path: string, set: (s: PostListState) => void, fallback: string,
    ) => {
      set({ items: [], loading: true, error: '', loaded: false })
      try {
        set({ items: extractPosts(await api<unknown>(path)), loading: false, error: '', loaded: true })
      } catch (e) {
        set({ items: [], loading: false, loaded: true,
          error: e instanceof Error ? e.message : fallback })
      }
    }
    if (tab === 'saved' && !saved.loaded && !saved.loading) {
      void loadList('/api/saved', setSaved, 'Could not load saved posts')
    }
    if (tab === 'likes' && !likes.loaded && !likes.loading) {
      void loadList('/api/me/liked-posts', setLikes, 'Could not load liked posts')
    }
  }, [tab, isMe, saved.loaded, saved.loading, likes.loaded, likes.loading])

  // --- Actions ---

  async function runAction(key: string, fn: () => Promise<void>, fallback: string) {
    if (actionBusy) return
    setActionBusy(key)
    await act(fn, fallback)
    setActionBusy('')
  }

  const handleImageChange = useCallback(async (kind: ImageKind, file: File) => {
    setImageBusy(kind)
    try {
      const data = await uploadImage(`/api/me/${kind}`, file)
      const raw = unwrapProfile(data) ?? {}
      const url = str(raw[`${kind}Url`]) || str(raw.url)
      if (url && profileRef.current) {
        const next = { ...profileRef.current, [`${kind}Url`]: url } as ProfileData
        profileRef.current = next
        setProfile(next)
      } else {
        await reload()
      }
      if (kind === 'avatar' && url) onMeUpdated({ avatarUrl: url })
      toast(kind === 'avatar' ? 'Profile photo updated' : 'Cover photo updated', 'success')
      void refreshSide()
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Upload failed', 'error')
    } finally { setImageBusy('') }
  }, [reload, onMeUpdated, refreshSide])

  const handleImageRemove = useCallback(async (kind: ImageKind) => {
    if (!confirm(kind === 'avatar' ? 'Remove your profile photo?' : 'Remove your cover photo?')) return
    setImageBusy(`${kind}-remove`)
    try {
      await api(`/api/me/${kind}`, { method: 'DELETE' })
      if (profileRef.current) {
        const next = { ...profileRef.current, [`${kind}Url`]: '' } as ProfileData
        profileRef.current = next
        setProfile(next)
      }
      if (kind === 'avatar') onMeUpdated({ avatarUrl: '' })
      toast(kind === 'avatar' ? 'Profile photo removed' : 'Cover photo removed', 'success')
      void refreshSide()
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not remove photo', 'error')
    } finally { setImageBusy('') }
  }, [onMeUpdated, refreshSide])

  const handleSaved = useCallback(async (next: ProfileData | null, form: EditForm) => {
    if (next) applyProfile(next)
    else await reload()
    const fresh = profileRef.current
    onMeUpdated({
      name: fresh?.name ?? form.name,
      username: fresh?.username ?? form.username,
      bio: fresh?.bio, location: fresh?.location, status: fresh?.status,
      avatarUrl: fresh?.avatarUrl,
    })
    void refreshSide()
  }, [applyProfile, reload, onMeUpdated, refreshSide])

  if (loadError) {
    return (
      <div className={card} role="alert">
        <h1 className="text-xl font-extrabold text-slate-900 dark:text-white">Profile unavailable</h1>
        <p className="mt-1 text-sm text-slate-500">{loadError}</p>
        <button type="button" className={`${btn} mt-4`} onClick={() => void load()}>Try again</button>
      </div>
    )
  }
  if (!profile) return <ViewSkeleton label="Loading profile…" />

  const showWork = isMe || profile.isFreelancer
    || profile.services.length > 0 || profile.jobs.length > 0
  const tabs: { key: ProfileTab; label: string }[] = [
    { key: 'posts', label: `Posts${profile.postsCount ? ` · ${count(profile.postsCount)}` : ''}` },
    { key: 'about', label: 'About' },
    { key: 'media', label: `Media${profile.mediaCount ? ` · ${count(profile.mediaCount)}` : ''}` },
    ...(showWork ? [{ key: 'work' as ProfileTab, label: 'Work' }] : []),
    { key: 'wall', label: 'Wall' },
    ...(isMe ? [
      { key: 'saved' as ProfileTab, label: 'Saved' },
      { key: 'likes' as ProfileTab, label: 'Likes' },
    ] : []),
  ]
  const activeTab = tabs.some((t) => t.key === tab) ? tab : 'posts'
  const websiteHref = profile.website ? safeHttpUrl(profile.website) : null
  const hidden = new Set(profile.hiddenSections)
  const socialEntries = SOCIAL_PLATFORMS
    .map((s) => ({ ...s, value: profile.socialLinks[s.key]?.trim() ?? '' }))
    .filter((s) => s.value)

  const stats: [number, string][] = [
    [profile.postsCount, 'Posts'],
    [profile.friends, 'Friends'],
    [profile.followers, 'Followers'],
    [profile.following, 'Following'],
  ]

  return (
    <div className="space-y-4">
      {/* Header card: cover, avatar, identity, counts, actions */}
      <section className="overflow-hidden rounded-3xl border border-slate-200/80 bg-white shadow-[0_1px_2px_rgb(15_23_42/0.04)] dark:border-slate-800 dark:bg-slate-900 dark:shadow-none"
        aria-label={`${profile.name}'s profile`}>
        <div className="relative h-32 sm:h-44">
          {profile.coverUrl
            ? <img src={profile.coverUrl} {...responsiveImg(profile.coverUrl, '(max-width: 640px) 100vw, 720px', [320, 640, 1024])} alt="" decoding="async" fetchPriority="high" className="h-full w-full object-cover" />
            : <div aria-hidden="true" className="h-full w-full bg-gradient-to-br from-amber-400 via-orange-500 to-amber-600">
                <span className="absolute -right-8 -top-10 h-36 w-36 rounded-full bg-white/15" />
                <span className="absolute right-24 top-10 h-16 w-16 rounded-full bg-white/10" />
              </div>}
          {isMe && (
            <>
              <button type="button" aria-label="Change cover photo" disabled={!!imageBusy}
                onClick={() => coverRef.current?.click()}
                className="absolute bottom-3 right-3 inline-flex min-h-11 items-center rounded-full bg-slate-950/55 px-4 py-1.5 text-sm font-bold text-white backdrop-blur transition active:scale-[0.98] disabled:opacity-40">
                {imageBusy === 'cover' ? 'Uploading…' : '🖼️ Cover'}
              </button>
              <input ref={coverRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp"
                className="hidden" aria-label="Upload cover photo"
                onChange={(e) => {
                  const f = e.target.files?.[0]; e.target.value = ''
                  if (f) void handleImageChange('cover', f)
                }} />
            </>
          )}
        </div>

        <div className="px-4 pb-5 sm:px-6">
          {/* Avatar overlaps the cover; identity sits fully below it so a
              long name/badges can never slide up behind the cover image. */}
          <div className="relative z-[1] -mt-12 sm:-mt-14">
            <span className="relative inline-block">
              <ProfileAvatar profile={profile} />
              {isMe && (
                <>
                  <button type="button" aria-label="Change profile photo" disabled={!!imageBusy}
                    onClick={() => avatarRef.current?.click()}
                    className="kc-compact absolute bottom-0 right-0 grid h-9 w-9 place-items-center rounded-full border-2 border-white bg-amber-700 text-sm text-white shadow disabled:opacity-40 dark:border-slate-900">
                    📷
                  </button>
                  <input ref={avatarRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp"
                    className="hidden" aria-label="Upload profile photo"
                    onChange={(e) => {
                      const f = e.target.files?.[0]; e.target.value = ''
                      if (f) void handleImageChange('avatar', f)
                    }} />
                </>
              )}
            </span>
          </div>
          <div className="mt-3 min-w-0">
            <h1 className="break-words text-2xl font-extrabold leading-tight text-slate-900 dark:text-white">
              {profile.name}
              {profile.verified && <VerifiedBadge />}
              {profile.isAdmin && (
                <span className="ml-2 rounded-full bg-amber-100 px-2 py-0.5 align-middle text-xs font-bold text-amber-700 dark:bg-amber-950 dark:text-amber-300">admin</span>
              )}
              {profile.isFreelancer && (
                <span className="ml-2 rounded-full bg-slate-100 px-2 py-0.5 align-middle text-xs font-bold text-slate-600 dark:bg-slate-800 dark:text-slate-300">💼 Freelancer</span>
              )}
              {profile.topFan && (
                <span title={`${profile.topFan.label}${profile.topFan.period ? ` (${profile.topFan.period.toLowerCase()})` : ''}`}
                  className="ml-2 inline-flex items-center gap-1 rounded-full border border-pink-300 bg-gradient-to-r from-pink-100 to-violet-100 px-2.5 py-0.5 align-middle text-xs font-extrabold text-pink-900 dark:border-pink-700 dark:from-pink-900/70 dark:to-violet-900/70 dark:text-pink-100">
                  <span aria-hidden="true">{profile.topFan.icon}</span>
                  {profile.topFan.label}
                  {profile.topFan.period &&
                    !new RegExp(profile.topFan.period.replace('-', '.?'), 'i').test(profile.topFan.label)
                    ? ` · ${profile.topFan.period}` : ''}
                </span>
              )}
              {profile.socialStar && (
                <span title={`${profile.socialStar.label}${profile.socialStar.period ? ` (${profile.socialStar.period.toLowerCase()})` : ''}`}
                  className="ml-2 inline-flex items-center gap-1 rounded-full border border-violet-300 bg-gradient-to-r from-violet-100 to-pink-100 px-2.5 py-0.5 align-middle text-xs font-extrabold text-violet-900 dark:border-violet-700 dark:from-violet-900/70 dark:to-pink-900/70 dark:text-violet-100">
                  <span aria-hidden="true">{profile.socialStar.icon}</span>
                  {profile.socialStar.label}
                  {profile.socialStar.period &&
                    !new RegExp(profile.socialStar.period.replace('-', '.?'), 'i').test(profile.socialStar.label)
                    ? ` · ${profile.socialStar.period}` : ''}
                </span>
              )}
            </h1>
            <p className="mt-0.5 break-words text-sm text-slate-500">
              @{profile.username}
              {profile.pronouns ? ` · ${profile.pronouns}` : ''}
              {profile.online ? ' · online now' : ''}
            </p>
            {/* Up to 10 badges, no "+N more" chip: chips shrink/wrap to fit. */}
            <div className="mt-2 min-w-0 max-w-full"><BadgeChips userId={profile.id} max={10} size="md" overflow="none" /></div>
          </div>

          {profile.headline && (
            <p className="mt-3 break-words font-semibold text-slate-800 dark:text-slate-100">{profile.headline}</p>
          )}
          {profile.status && <p className="mt-1 break-words text-sm font-semibold text-amber-700 dark:text-amber-400">{profile.status}</p>}
          {profile.bio && (
            <p className="mt-2 whitespace-pre-wrap break-words text-sm leading-relaxed">{profile.bio}</p>
          )}

          {(profile.location || websiteHref || profile.joinedAt) && (
            <p className="mt-3 flex flex-wrap gap-x-4 gap-y-1 text-sm text-slate-500">
              {profile.location && <span>📍 {profile.location}</span>}
              {websiteHref && (
                <a href={websiteHref} target="_blank" rel="noopener noreferrer"
                  className="min-w-0 break-all font-semibold text-amber-700 hover:underline dark:text-amber-400">
                  🔗 {displayUrl(websiteHref)}
                </a>
              )}
              {profile.joinedAt && <span>📅 Joined {formatJoined(profile.joinedAt)}</span>}
            </p>
          )}

          <dl className="mt-4 grid max-w-md grid-cols-2 gap-2 min-[420px]:grid-cols-4" aria-label="Profile counts">
            {stats.map(([value, label]) => (
              <button key={label} type="button"
                aria-label={`${label}: ${count(value)}. ${label === 'Posts' ? 'View posts' : 'Find people'}`}
                onClick={() => { if (label === 'Posts') setTab('posts'); else navigateTo({ kind: 'people' }) }}
                className="min-h-11 touch-manipulation rounded-2xl bg-slate-50 px-2 py-2.5 text-center transition hover:bg-amber-50 active:scale-[0.98] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 dark:bg-slate-800/60 dark:hover:bg-amber-950/40">
                <dd className="font-extrabold text-slate-900 dark:text-white">{count(value)}</dd>
                <dt className="text-xs text-slate-500">{label}</dt>
              </button>
            ))}
          </dl>

          <div className="mt-4 flex flex-wrap items-center gap-2">
            {isMe ? (
              <button type="button" className={btn} onClick={() => openEditor()}>Edit profile</button>
            ) : (
              <>
                <button type="button" disabled={!!actionBusy}
                  className={profile.isFollowing ? chip : btn}
                  onClick={() => void runAction('follow', async () => {
                    await api(`/api/users/${profile.id}/follow`, { method: 'POST' })
                    await reload(); await refreshSide()
                  }, profile.isFollowing ? 'Could not unfollow' : 'Could not follow')}>
                  {profile.isFollowing ? 'Following ✓' : 'Follow'}
                </button>
                <button type="button" className={chip}
                  onClick={() => openChat({
                    id: profile.id, name: profile.name, username: profile.username,
                    avatarUrl: profile.avatarUrl, online: profile.online, status: profile.status,
                  })}>
                  Message
                </button>
                {profile.friendStatus === 'none' && (
                  <button type="button" className={btn} disabled={!!actionBusy}
                    onClick={() => void runAction('friend', async () => {
                      await api(`/api/friends/${profile.id}`, { method: 'POST' })
                      await reload()
                    }, 'Could not send friend request')}>
                    Add friend
                  </button>
                )}
                {profile.friendStatus === 'pending_out' && <span className={chip}>Request sent</span>}
                {profile.friendStatus === 'pending_in' && (
                  <button type="button" className={btn} disabled={!!actionBusy}
                    onClick={() => void runAction('friend', async () => {
                      await api(`/api/friends/${profile.id}/accept`, { method: 'POST' })
                      await reload(); await refreshSide()
                    }, 'Could not accept friend request')}>
                    Accept friend request
                  </button>
                )}
                {profile.friendStatus === 'accepted' && <span className={chip}>Friends ✓</span>}
                <button type="button" className={chip} disabled={!!actionBusy}
                  onClick={() => void runAction('poke', async () => {
                    await api(`/api/users/${profile.id}/poke`, { method: 'POST' })
                    toast(`You poked ${profile.name}`, 'success')
                  }, 'Could not poke')}>
                  👉 Poke
                </button>
              </>
            )}
            <ShareButtons
              path={`/share/profile/${profile.username || profile.id}`}
              label={isMe ? 'Share my profile' : `Share ${profile.name}'s profile`}
              text={isMe
                ? `Find me on KudiCircle — @${profile.username}. Social, freelancing and escrow in one place:`
                : `${profile.name} (@${profile.username}) on KudiCircle:`}
            />
            {!isMe && (
              <ReportBlockMenu targetType="user" targetId={profile.id} ownerId={profile.id}
                meId={me.id} ownerName={profile.name} onBlocked={() => void refreshSide()} />
            )}
            {!isMe && me.isAdmin && (
              <button type="button" disabled={!!actionBusy}
                className="inline-flex min-h-11 items-center rounded-full bg-red-100 px-4 py-1.5 text-sm font-semibold text-red-600 disabled:opacity-40 dark:bg-red-950"
                onClick={() => {
                  if (confirm(`Ban ${profile.name}?`)) {
                    void runAction('ban', async () => {
                      await api(`/api/admin/users/${profile.id}/ban`, {
                        method: 'POST', body: JSON.stringify({ banned: true }),
                      })
                      await refreshSide()
                      toast('User banned', 'success')
                    }, 'Could not ban user')
                  }
                }}>
                Ban user
              </button>
            )}
          </div>
        </div>
      </section>

      {isMe && profile.completion.percent < 100 && (
        <CompletionMeter profile={profile} onEdit={openEditor} />
      )}

      {profile.restricted && !isMe ? (
        <section className={card} role="status">
          <h2 className="font-extrabold text-slate-900 dark:text-white">🔒 This profile is restricted</h2>
          <p className="mt-1 text-sm text-slate-500">
            {profile.name} limits who can see their posts and details.
            {profile.friendStatus === 'accepted'
              ? ' Some sections are still hidden by their privacy settings.'
              : ' Send a friend request — if they accept, you will see more here.'}
          </p>
        </section>
      ) : (
        <>
          {/* Sticky tab bar (below the app header) */}
          <div className="sticky top-[var(--kc-header-h,7.5rem)] z-[5] -mx-1 bg-slate-50/95 px-1 py-2 backdrop-blur dark:bg-slate-950/95">
            <div role="tablist" aria-label="Profile sections"
              className="flex gap-1.5 overflow-x-auto pb-0.5 [-ms-overflow-style:none] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
              {tabs.map((t) => (
                <button key={t.key} type="button" role="tab"
                  aria-selected={activeTab === t.key}
                  onClick={() => setTab(t.key)}
                  className={`min-h-11 shrink-0 whitespace-nowrap rounded-full px-4 py-2 text-sm font-bold transition active:scale-[0.98] ${
                    activeTab === t.key
                      ? 'bg-amber-700 text-white'
                      : 'border border-slate-200 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800'}`}>
                  {t.label}
                </button>
              ))}
            </div>
          </div>

          <div key={activeTab} role="tabpanel" className="view-in">
            <HighlightsRow userId={profile.id} meId={me.id} goProfile={goProfile} />
            {activeTab === 'posts' && postsContent}

            {activeTab === 'about' && (
              <div className="space-y-4">
                <ProfileReadme userId={profile.id} username={profile.username} isMe={isMe} />
                {!isMe && me.isAdmin && <AdminBadgePanel userId={profile.id} userName={profile.name} />}
                <section className={card} aria-label="About">
                  <h2 className="font-extrabold text-slate-900 dark:text-white">About</h2>
                  {hidden.has('about') && !profile.bio && !profile.headline
                    ? <div className="mt-3"><HiddenNote section="about" name={profile.name} isMe={isMe} /></div>
                    : (
                      <dl className="mt-3 space-y-2.5 text-sm">
                        {profile.headline && <div><dt className="font-bold text-slate-900 dark:text-white">Headline</dt><dd className="break-words">{profile.headline}</dd></div>}
                        {profile.bio && <div><dt className="font-bold text-slate-900 dark:text-white">Bio</dt><dd className="whitespace-pre-wrap break-words">{profile.bio}</dd></div>}
                        {profile.status && <div><dt className="font-bold text-slate-900 dark:text-white">Status</dt><dd className="break-words">{profile.status}</dd></div>}
                        {profile.location && <div><dt className="font-bold text-slate-900 dark:text-white">Location</dt><dd>📍 {profile.location}</dd></div>}
                        {profile.pronouns && <div><dt className="font-bold text-slate-900 dark:text-white">Pronouns</dt><dd>{profile.pronouns}</dd></div>}
                        {profile.joinedAt && <div><dt className="font-bold text-slate-900 dark:text-white">Joined</dt><dd>📅 {formatJoined(profile.joinedAt)}</dd></div>}
                        {profile.emailVerified && <div><dt className="font-bold text-slate-900 dark:text-white">Email</dt><dd>✉️ Verified</dd></div>}
                        {!profile.headline && !profile.bio && !profile.status && !profile.location && (
                          <p className="text-slate-500">
                            {isMe ? 'Add a headline and bio so people know who you are.' : `${profile.name} has not added any details yet.`}
                          </p>
                        )}
                      </dl>
                    )}
                  {isMe && (
                    <button type="button" className={`${chip} mt-4`} onClick={() => openEditor()}>
                      ✏️ Edit details
                    </button>
                  )}
                </section>

                {(profile.work || profile.education || hidden.has('work')) && (
                  <section className={card} aria-label="Work and education">
                    <h2 className="font-extrabold text-slate-900 dark:text-white">Work &amp; education</h2>
                    {profile.work || profile.education ? (
                      <dl className="mt-3 space-y-2.5 text-sm">
                        {profile.work && <div><dt className="font-bold text-slate-900 dark:text-white">Work</dt><dd className="break-words">💼 {profile.work}</dd></div>}
                        {profile.education && <div><dt className="font-bold text-slate-900 dark:text-white">Education</dt><dd className="break-words">🎓 {profile.education}</dd></div>}
                      </dl>
                    ) : <div className="mt-3"><HiddenNote section="work" name={profile.name} isMe={isMe} /></div>}
                  </section>
                )}

                {(profile.skills.length > 0 || profile.languages.length > 0 || hidden.has('skills')) && (
                  <section className={card} aria-label="Skills and languages">
                    <h2 className="font-extrabold text-slate-900 dark:text-white">Skills &amp; languages</h2>
                    {profile.skills.length > 0 && (
                      <ul className="mt-3 flex flex-wrap gap-2" aria-label="Skills">
                        {profile.skills.map((s) => (
                          <li key={s} className="rounded-full bg-amber-50 px-3 py-1.5 text-sm font-semibold text-amber-700 dark:bg-amber-950 dark:text-amber-300">{s}</li>
                        ))}
                      </ul>
                    )}
                    {profile.languages.length > 0 && (
                      <p className="mt-3 text-sm text-slate-500">🗣️ {profile.languages.join(' · ')}</p>
                    )}
                    {profile.skills.length === 0 && profile.languages.length === 0 && (
                      <div className="mt-3"><HiddenNote section="skills" name={profile.name} isMe={isMe} /></div>
                    )}
                  </section>
                )}

                {(websiteHref || socialEntries.length > 0 || hidden.has('links')) && (
                  <section className={card} aria-label="Links">
                    <h2 className="font-extrabold text-slate-900 dark:text-white">Links</h2>
                    {websiteHref || socialEntries.length > 0 ? (
                      <ul className="mt-3 space-y-1 text-sm">
                        {websiteHref && (
                          <li>
                            <a href={websiteHref} target="_blank" rel="noopener noreferrer"
                              className="flex min-h-11 items-center gap-2 break-all font-semibold text-amber-700 hover:underline dark:text-amber-400">
                              🔗 {displayUrl(websiteHref)}
                            </a>
                          </li>
                        )}
                        {socialEntries.map((s) => {
                          const href = socialUrl(s.key, s.value)
                          return (
                            <li key={s.key} className="flex min-h-11 flex-wrap items-center gap-x-2">
                              <span className="font-bold text-slate-900 dark:text-white">{s.label}</span>
                              {href
                                ? <a href={href} target="_blank" rel="noopener noreferrer"
                                    className="break-all font-semibold text-amber-700 hover:underline dark:text-amber-400">
                                    {s.key === 'whatsapp' ? s.value : displayUrl(href)}
                                  </a>
                                : <span className="break-all text-slate-500">{s.value}</span>}
                            </li>
                          )
                        })}
                      </ul>
                    ) : <div className="mt-3"><HiddenNote section="links" name={profile.name} isMe={isMe} /></div>}
                  </section>
                )}

                {profile.hiddenSections
                  .filter((s) => !['about', 'work', 'skills', 'links'].includes(s))
                  .map((s) => (
                    <HiddenNote key={s} section={s} name={profile.name} isMe={isMe} />
                  ))}

                {isMe && manageContent && (
                  <section aria-label="Manage your account" className="space-y-4">
                    <h2 className="px-1 text-lg font-extrabold text-slate-900 dark:text-white">Manage</h2>
                    {manageContent}
                  </section>
                )}
              </div>
            )}

            {activeTab === 'media' && (
              profile.media.length === 0
                ? (hidden.has('media')
                    ? <HiddenNote section="media" name={profile.name} isMe={isMe} />
                    : <EmptyState title="No media yet."
                        hint={isMe ? 'Photos and videos from your posts will appear here.' : `${profile.name} has not shared any media yet.`} />)
                : (
                  <ul className="list-stagger grid grid-cols-3 gap-1.5 sm:gap-2" aria-label="Photos">
                    {profile.media.map((m) => (
                      <li key={m.id} className="list-in">
                        <button type="button" onClick={() => setLightbox(m)}
                          aria-label={`View ${m.videoUrl ? 'video' : 'photo'}${m.body ? `: ${m.body.slice(0, 60)}` : ''}`}
                          className="relative block w-full overflow-hidden rounded-2xl">
                          <img src={m.videoPosterUrl || m.imageUrl} {...responsiveImg(m.videoPosterUrl || m.imageUrl, '(max-width: 640px) 33vw, 240px', [160, 320, 640])} alt={m.body || `Media by ${profile.name}`}
                            loading="lazy" decoding="async"
                            className="aspect-square w-full bg-slate-900 object-cover transition hover:opacity-90" />
                          {m.videoUrl && <span aria-hidden="true" className="absolute left-1.5 top-1.5 rounded-full bg-black/60 px-2 py-0.5 text-[11px] font-bold text-white">▶ VIDEO</span>}
                        </button>
                      </li>
                    ))}
                  </ul>
                )
            )}

            {activeTab === 'work' && (
              <div className="space-y-4">
                {profile.freelancer && (
                  <section className={card} aria-label="Freelancer summary">
                    <h2 className="font-extrabold text-slate-900 dark:text-white">💼 Freelancer</h2>
                    {profile.freelancer.headline && (
                      <p className="mt-1 break-words font-semibold">{profile.freelancer.headline}</p>
                    )}
                    <p className="mt-1 text-sm text-slate-500">
                      {profile.freelancer.ratingCount > 0
                        ? `★ ${profile.freelancer.ratingAvg.toFixed(1)} (${count(profile.freelancer.ratingCount)} reviews) · `
                        : 'No reviews yet · '}
                      {count(profile.freelancer.completedCount)} completed contracts
                    </p>
                  </section>
                )}

                <PortfolioGallery userId={profile.id} username={profile.username} editable={isMe} />

                <section aria-label="Services" className="space-y-3">
                  <h2 className="px-1 font-extrabold text-slate-900 dark:text-white">Services</h2>
                  {profile.services.length === 0
                    ? (hidden.has('services')
                        ? <HiddenNote section="services" name={profile.name} isMe={isMe} />
                        : <EmptyState title="No services listed yet."
                            hint={isMe ? 'List a service in Freelance so clients can hire you.' : undefined} />)
                    : (
                      <div className="list-stagger space-y-3">
                        {profile.services.map((sv) => (
                          <article key={sv.id} className={`${card} list-in`}>
                            <div className="flex flex-wrap items-start gap-2">
                              <h3 className="min-w-0 flex-1 break-words font-extrabold text-slate-900 dark:text-white">{sv.title}</h3>
                              {sv.status && (
                                <span className="rounded-full bg-slate-100 px-2.5 py-0.5 text-xs font-bold capitalize text-slate-600 dark:bg-slate-800 dark:text-slate-300">{sv.status}</span>
                              )}
                            </div>
                            {sv.description && (
                              <p className="mt-1 line-clamp-3 break-words text-sm text-slate-500">{sv.description}</p>
                            )}
                            <p className="mt-2 text-sm">
                              <span className="text-lg font-extrabold text-slate-900 dark:text-white">{naira(sv.priceKobo)}</span>
                              {sv.deliveryDays > 0 && <span className="text-slate-500"> · {sv.deliveryDays}-day delivery</span>}
                            </p>
                          </article>
                        ))}
                      </div>
                    )}
                </section>

                <section aria-label="Jobs" className="space-y-3">
                  <h2 className="px-1 font-extrabold text-slate-900 dark:text-white">Jobs posted</h2>
                  {profile.jobs.length === 0
                    ? <EmptyState title="No jobs posted yet."
                        hint={isMe ? 'Post a job in Freelance to hire someone.' : undefined} />
                    : (
                      <div className="list-stagger space-y-3">
                        {profile.jobs.map((job) => (
                          <article key={job.id} className={`${card} list-in`}>
                            <div className="flex flex-wrap items-start gap-2">
                              <h3 className="min-w-0 flex-1 break-words font-extrabold text-slate-900 dark:text-white">{job.title}</h3>
                              {job.status && (
                                <span className="rounded-full bg-slate-100 px-2.5 py-0.5 text-xs font-bold capitalize text-slate-600 dark:bg-slate-800 dark:text-slate-300">{job.status}</span>
                              )}
                            </div>
                            {job.description && (
                              <p className="mt-1 line-clamp-3 break-words text-sm text-slate-500">{job.description}</p>
                            )}
                            <p className="mt-2 text-sm">
                              <span className="text-lg font-extrabold text-slate-900 dark:text-white">{naira(job.budgetKobo)}</span>
                              <span className="text-slate-500"> budget</span>
                              {job.deadline && <span className="text-slate-500"> · deadline {formatDate(job.deadline)}</span>}
                            </p>
                          </article>
                        ))}
                      </div>
                    )}
                </section>

                <button type="button" className={btn} onClick={goFreelance}>
                  {isMe ? 'Open Freelance — manage services & jobs' : 'View in Freelance →'}
                </button>
              </div>
            )}

            {activeTab === 'wall' && (
              <section className={card} aria-label="Wall">
                <h2 className="font-extrabold text-slate-900 dark:text-white">
                  {isMe ? 'Your wall' : `${profile.name}'s wall`}
                </h2>
                {wallState === 'loading' && <p className="mt-3 text-sm text-slate-500" role="status">Loading wall…</p>}
                {wallState === 'hidden' && (
                  <div className="mt-3"><HiddenNote section="wall" name={profile.name} isMe={isMe} /></div>
                )}
                {wallState === 'ready' && (
                  <>
                    <div className="list-stagger mt-3 space-y-3">
                      {wall.length === 0 && (
                        <p className="text-sm text-slate-500">
                          No wall comments yet — {isMe ? 'friends can sign your wall here.' : 'be the first to sign it.'}
                        </p>
                      )}
                      {wall.map((c) => (
                        <div key={c.id} className="list-in flex items-start gap-2.5 text-sm">
                          {c.authorAvatar
                            ? <img src={c.authorAvatar} alt="" width={32} height={32} loading="lazy" decoding="async" className="h-8 w-8 shrink-0 rounded-full object-cover" />
                            : <span aria-hidden="true" className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-amber-100 text-xs font-extrabold text-amber-700 dark:bg-amber-950">{(c.author || '?').charAt(0).toUpperCase()}</span>}
                          <div className="min-w-0 flex-1">
                            <button type="button" onClick={() => goProfile(c.authorId)}
                              className="font-bold text-slate-900 dark:text-white">{c.author}</button>{' '}
                            <span className="break-words">{c.body}</span>
                            <span className="block text-xs text-slate-500">{formatDate(c.createdAt)}</span>
                          </div>
                          <ReportBlockMenu targetType="wall_comment" targetId={c.id}
                            ownerId={c.authorId} meId={me.id} ownerName={c.author} />
                        </div>
                      ))}
                    </div>
                    <form className="mt-4 flex gap-2"
                      onSubmit={(e) => {
                        e.preventDefault()
                        if (!wallDraft.trim() || wallBusy) return
                        setWallBusy(true)
                        void act(async () => {
                          await api(`/api/users/${profile.id}/wall`, {
                            method: 'POST', body: JSON.stringify({ body: wallDraft.trim() }),
                          })
                          setWallDraft('')
                          setWall(await api<WallComment[]>(`/api/users/${profile.id}/wall`))
                        }, 'Could not sign wall').finally(() => setWallBusy(false))
                      }}>
                      <input aria-label={`Write on ${isMe ? 'your' : `${profile.name}'s`} wall`}
                        value={wallDraft} onChange={(e) => setWallDraft(e.target.value)}
                        placeholder={`Write on ${isMe ? 'your' : `${profile.name}'s`} wall…`}
                        className="min-h-11 min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-base outline-none focus:border-amber-500 sm:text-sm dark:border-slate-700 dark:bg-slate-800" />
                      <button type="submit" disabled={wallBusy || !wallDraft.trim()}
                        className="min-h-11 shrink-0 rounded-full bg-slate-900 px-4 py-2 text-sm font-bold text-white disabled:opacity-40 dark:bg-white dark:text-slate-900">
                        {wallBusy ? 'Signing…' : 'Sign wall'}
                      </button>
                    </form>
                  </>
                )}
              </section>
            )}

            {activeTab === 'saved' && isMe && (
              <PostCardList state={saved} goProfile={goProfile}
                emptyTitle="No saved posts yet."
                emptyHint="Tap Save on any post and it will wait for you here."
                onRetry={() => setSaved(EMPTY_POST_LIST)} />
            )}
            {activeTab === 'likes' && isMe && (
              <PostCardList state={likes} goProfile={goProfile}
                emptyTitle="No liked posts yet."
                emptyHint="Posts you react to will appear here."
                onRetry={() => setLikes(EMPTY_POST_LIST)} />
            )}
          </div>
        </>
      )}

      {editing && isMe && (
        <EditProfileSheet
          profile={profile}
          imageBusy={imageBusy}
          focusField={editFocus}
          onClose={() => { setEditing(false); setEditFocus(undefined) }}
          onSaved={handleSaved}
          onImageChange={handleImageChange}
          onImageRemove={handleImageRemove}
        />
      )}

      {lightbox && createPortal(
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/80 p-4"
          onClick={() => setLightbox(null)}>
          <figure role="dialog" aria-modal="true" aria-label="Photo"
            className="sheet-in w-full max-w-lg overflow-hidden rounded-3xl bg-white shadow-xl dark:bg-slate-900"
            onClick={(e) => e.stopPropagation()}>
            {lightbox.videoUrl
              ? <VideoPlayer src={lightbox.videoUrl} poster={lightbox.videoPosterUrl} label={lightbox.body || `Video by ${profile.name}`} />
              : <img src={lightbox.imageUrl} {...responsiveImg(lightbox.imageUrl, '(max-width: 640px) 100vw, 512px')} alt={lightbox.body || `Photo by ${profile.name}`} decoding="async"
                  className="max-h-[70dvh] w-full object-contain bg-slate-950" />}
            <figcaption className="flex items-start gap-3 px-5 py-4">
              <span className="min-w-0 flex-1">
                {lightbox.body && <span className="block break-words text-sm">{lightbox.body}</span>}
                <span className="block text-xs text-slate-500">
                  {profile.name}{lightbox.createdAt ? ` · ${formatDate(lightbox.createdAt)}` : ''}
                </span>
              </span>
              <button type="button" aria-label="Close photo" onClick={() => setLightbox(null)}
                className="touch-target shrink-0 rounded-full text-slate-500 dark:text-slate-400">✕</button>
            </figcaption>
          </figure>
        </div>,
        document.body,
      )}
    </div>
  )
}

function PostCardList({ state, goProfile, emptyTitle, emptyHint, onRetry }: {
  state: PostListState
  goProfile: (id: number) => void
  emptyTitle: string
  emptyHint: string
  onRetry: () => void
}) {
  if (state.loading) return <ViewSkeleton label="Loading posts…" />
  if (state.error) {
    return (
      <div className={card} role="alert">
        <p className="text-sm font-semibold text-red-600 dark:text-red-400">{state.error}</p>
        <button type="button" className={`${btn} mt-3`} onClick={onRetry}>Try again</button>
      </div>
    )
  }
  if (state.items.length === 0) return <EmptyState title={emptyTitle} hint={emptyHint} />
  return (
    <div className="list-stagger space-y-4">
      {state.items.map((p) => <SimplePostCard key={p.id} post={p} goProfile={goProfile} />)}
    </div>
  )
}
