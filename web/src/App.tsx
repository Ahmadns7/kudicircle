import { Suspense, lazy, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { track } from './analytics'
import { EmptyState, ErrorBoundary, InfiniteSentinel, OUTBOX_FLUSHED_EVENT, OutboxIndicator, PullIndicator, NAVIGATE_EVENT, ProfileLink, openProfile, ToastProvider, UNAUTHORIZED_EVENT, type NavTarget, ViewSkeleton, act, api, btn, card, chip, enqueueOutbox, input, isNetworkError, responsiveImg, toast, useInfiniteList, usePullToRefresh } from './ui'
import { LanguageProvider, LanguageToggle, syncLanguageFromServer, useI18n, type I18nKey } from './i18n'
import { GuidedEmptyState, OnboardingChecklist, undismissOnboarding, type FreelanceTarget, type OnboardingTarget } from './Onboarding'
import type { MePatch } from './Profile'
import { ReportBlockMenu, VerifiedBadgePage } from './Trust'
import type { ChatPeer } from './Messages'
import { VideoPicker, VideoPlayer, type VideoRef } from './Video'
import { TranslateButton } from './Translate'

// Code-split (item 2 audit): every heavy view is its own chunk —
// Freelance/Wallet, Auth, Landing, Admin/Growth/AdminOps, Security,
// Discovery, Work, Social, Platform, Messages, People, and now also
// Profile (largest file) and Stories, which used to ship in the main
// bundle. Eager on purpose: ui/i18n/Onboarding/Trust (report menu is
// on every post card) and Video (small, used by the composer/feed).
// Named loaders double as prefetchers: nav hover/focus/touchstart and
// idle time warm the chunk before the tap (see prefetchView below).
const loadFreelance = () => import('./Freelance')
const loadAuth = () => import('./Auth')
const loadLanding = () => import('./Landing')
const loadGrowth = () => import('./Growth')
const loadAdminOps = () => import('./AdminOps')
const loadSecurity = () => import('./Security')
const loadDiscovery = () => import('./Discovery')
const loadWork = () => import('./Work')
const loadSocial = () => import('./Social2')
const loadPlatform = () => import('./Platform')
const loadMessages = () => import('./Messages')
const loadPeople = () => import('./People')
const loadProfile = () => import('./Profile')
const loadProfileSettings = () => import('./ProfileSettings')
const loadStories = () => import('./Stories')
const loadBadges = () => import('./Badges')
const loadFun = () => import('./Fun')
const loadMasterAdmin = () => import('./MasterAdmin')
const loadExtras = () => import('./Extras')
const loadPublicPages = () => import('./PublicPages')
const loadEscrowGame = () => import('./EscrowGame')
const loadAutopilot = () => import('./Autopilot')
const AutopilotHub = lazy(() => loadAutopilot().then((m) => ({ default: m.AutopilotHub })))
const IncomingCalls = lazy(() => loadAutopilot().then((m) => ({ default: m.IncomingCalls })))
const PublicFreelancers = lazy(() => loadAutopilot().then((m) => ({ default: m.PublicFreelancers })))
const TestimonialsWall = lazy(() => loadAutopilot().then((m) => ({ default: m.TestimonialsWall })))
const BadgeGalleryPage = lazy(() => loadBadges().then((m) => ({ default: m.BadgeGalleryPage })))
const BadgeChips = lazy(() => loadBadges().then((m) => ({ default: m.BadgeChips })))
const FunHubPage = lazy(() => loadFun().then((m) => ({ default: m.FunHubPage })))
const FunEntryCard = lazy(() => loadFun().then((m) => ({ default: m.FunEntryCard })))
const MasterAdminPanel = lazy(() => loadMasterAdmin().then((m) => ({ default: m.MasterAdminPanel })))
const ExtrasHub = lazy(() => loadExtras().then((m) => ({ default: m.default })))
const FreelanceView = lazy(() => loadFreelance().then((m) => ({ default: m.FreelanceView })))
const WalletView = lazy(() => loadFreelance().then((m) => ({ default: m.WalletView })))
const AuthScreen = lazy(() => loadAuth().then((m) => ({ default: m.AuthScreen })))
const SessionsCard = lazy(() => loadAuth().then((m) => ({ default: m.SessionsCard })))
const Landing = lazy(loadLanding)
const AdminDashboard = lazy(() => loadGrowth().then((m) => ({ default: m.AdminDashboard })))
const AdminOpsDashboard = lazy(() => loadAdminOps().then((m) => ({ default: m.AdminOpsDashboard })))
const FeesPage = lazy(() => loadAdminOps().then((m) => ({ default: m.FeesPage })))
const ReferralCard = lazy(() => loadGrowth().then((m) => ({ default: m.ReferralCard })))
const PushSettingsCard = lazy(() => loadGrowth().then((m) => ({ default: m.PushSettingsCard })))
const SecurityCenter = lazy(loadSecurity)
const DiscoveryHub = lazy(loadDiscovery)
const WorkHub = lazy(loadWork)
const SocialHub = lazy(loadSocial)
const PlatformHub = lazy(loadPlatform)
const AnnouncementBanner = lazy(() => loadPlatform().then((m) => ({ default: m.AnnouncementBanner })))
const MaintenanceNotice = lazy(() => loadPlatform().then((m) => ({ default: m.MaintenanceNotice })))
const OnlineIndicator = lazy(() => loadPlatform().then((m) => ({ default: m.OnlineIndicator })))
const KeyboardShortcutsHelp = lazy(() => loadPlatform().then((m) => ({ default: m.KeyboardShortcutsHelp })))
const MessagesPage = lazy(loadMessages)
const PeoplePage = lazy(loadPeople)
const ProfilePage = lazy(() => loadProfile().then((m) => ({ default: m.ProfilePage })))
const ProfileSettingsPage = lazy(loadProfileSettings)
const StoryTray = lazy(() => loadStories().then((m) => ({ default: m.StoryTray })))
const PublicJobs = lazy(() => loadPublicPages().then((m) => ({ default: m.PublicJobs })))
const LegalPage = lazy(() => loadPublicPages().then((m) => ({ default: m.LegalPage })))
const NotFound = lazy(() => loadPublicPages().then((m) => ({ default: m.NotFound })))
const EscrowGame = lazy(loadEscrowGame)

type User = { id: number; email?: string; emailVerified?: boolean; name: string; username: string; bio: string; location: string; status: string; avatarUrl: string; online: boolean; isAdmin: boolean; staffRole?: string; friendStatus?: string; followers: number; following: number; isFollowing: boolean }
type PollOption = { id: number; label: string; votes: number; percent: number }
type Poll = { options: PollOption[]; totalVotes: number; myVote: number }
type Post = { id: number; authorId: number; author: string; authorAvatar: string; authorStatus: string; authorUsername: string; title: string; body: string; type: string; imageUrl: string; videoUrl: string; videoPosterUrl: string; groupId: number; groupName: string; createdAt: string; likes: number; liked: boolean; saved: boolean; comments: number; audience: string; editedAt?: string; sharedPostId?: number; sharedPost?: Post; shares: number; reactions: Record<string, number>; myReaction?: string; poll?: Poll }
type Comment = { id: number; authorId: number; author: string; authorAvatar: string; username: string; parentId: number; body: string; createdAt: string; queued?: boolean }
type EventItem = { id: number; creatorId: number; creator: string; title: string; description: string; location: string; startsAt: string; going: number; interested: number; myRsvp: string }
type Listing = { id: number; sellerId: number; seller: string; sellerAvatar: string; username: string; title: string; description: string; priceNaira: number; category: string; imageUrl: string; videoUrl: string; videoPosterUrl: string; sold: boolean; createdAt: string }
type Group = { id: number; name: string; description: string; ownerId: number; owner: string; members: number; joined: boolean; createdAt: string; joinApproval?: boolean; joinPending?: boolean; myRole?: string }
type Notif = { id: number; kind: string; text: string; actorId: number; actor: string; refId: number; read: boolean; createdAt: string }
type Shout = { id: number; authorId: number; author: string; body: string; createdAt: string }
type ShareTarget =
  | { kind: 'freelance'; target: FreelanceTarget }
  | { kind: 'profile'; userId: number }
  | { kind: 'profileUsername'; username: string }

const SHARE_TARGET_KEY = 'kudicircle:shareTarget'

/** Deep link from a shared /share/... URL (or legacy ?profile= from the
 *  Discovery share card). Persisted in sessionStorage so a logged-out
 *  visitor who signs up first still lands on the shared job/profile. */
function captureShareTarget(): ShareTarget | null {
  let target: ShareTarget | null = null
  const path = window.location.pathname
  const job = path.match(/^\/share\/jobs\/(\d+)\/?$/)
  const service = path.match(/^\/share\/services\/(\d+)\/?$/)
  const profile = path.match(/^\/share\/profile\/([A-Za-z0-9_]+)\/?$/)
  const legacy = new URLSearchParams(window.location.search).get('profile')
  if (job) target = { kind: 'freelance', target: { tab: 'jobs', jobId: Number(job[1]) } }
  else if (service) target = { kind: 'freelance', target: { tab: 'services', serviceId: Number(service[1]) } }
  else if (profile) {
    target = /^\d+$/.test(profile[1])
      ? { kind: 'profile', userId: Number(profile[1]) }
      : { kind: 'profileUsername', username: profile[1].toLowerCase() }
  } else if (legacy) {
    target = /^\d+$/.test(legacy)
      ? { kind: 'profile', userId: Number(legacy) }
      : { kind: 'profileUsername', username: legacy.toLowerCase() }
  }
  if (target) {
    try { window.sessionStorage.setItem(SHARE_TARGET_KEY, JSON.stringify(target)) } catch { /* private mode */ }
    return target
  }
  try {
    const stored = window.sessionStorage.getItem(SHARE_TARGET_KEY)
    return stored ? JSON.parse(stored) as ShareTarget : null
  } catch { return null }
}

function clearShareTarget() {
  try { window.sessionStorage.removeItem(SHARE_TARGET_KEY) } catch { /* private mode */ }
  if (window.location.pathname.startsWith('/share/') ||
      new URLSearchParams(window.location.search).has('profile')) {
    window.history.replaceState(null, '', '/')
  }
}

/** Direct profile URL: /@username (canonical) or /profile/username. */
function parseProfileRoute(pathname: string): string | null {
  const m = pathname.match(/^\/@([A-Za-z0-9_]+)\/?$/)
    ?? pathname.match(/^\/profile\/([A-Za-z0-9_]+)\/?$/)
  return m ? m[1].toLowerCase() : null
}

/** Direct Find People URL: /people. */
function isPeopleRoute(pathname: string): boolean {
  return /^\/people\/?$/.test(pathname)
}

/** Auth deep links: /login and /signup open the matching auth mode. */
function authRouteOf(pathname: string): 'login' | 'signup' | null {
  if (/^\/login\/?$/.test(pathname)) return 'login'
  if (/^\/signup\/?$/.test(pathname)) return 'signup'
  return null
}

/** Profile settings: /settings/profile (signed-in; logged-out
 *  visitors get the landing/auth flow and land here after sign-in
 *  only via the header avatar / More entry). */
function isProfileSettingsRoute(pathname: string): boolean {
  return /^\/settings\/profile\/?$/.test(pathname)
}

/** Escrow learning game: /escrow-game (signed-in; demo money only). */
function isEscrowGameRoute(pathname: string): boolean {
  return /^\/escrow-game\/?$/.test(pathname)
}

/** Public open-jobs board: /jobs. */
function isJobsRoute(pathname: string): boolean {
  return /^\/jobs\/?$/.test(pathname)
}

/** Public legal pages: /privacy and /terms (logged-out reachable). */
function legalRouteOf(pathname: string): 'privacy' | 'terms' | null {
  if (/^\/privacy\/?$/.test(pathname)) return 'privacy'
  if (/^\/terms\/?$/.test(pathname)) return 'terms'
  return null
}

/** Every path the SPA itself owns. Anything else is a real 404: the
 *  server returns the shell with HTTP 404 and we render NotFound. */
function isKnownRoute(pathname: string): boolean {
  return pathname === '/' || authRouteOf(pathname) !== null || isJobsRoute(pathname) || legalRouteOf(pathname) !== null || /^\/(freelancers|services)\/?$/.test(pathname)
    || isPeopleRoute(pathname) || parseProfileRoute(pathname) !== null || isProfileSettingsRoute(pathname) || isEscrowGameRoute(pathname)
    || /^\/share\/(jobs|services)\/\d+\/?$/.test(pathname)
    || /^\/share\/profile\/[A-Za-z0-9_]+\/?$/.test(pathname)
}

type View = { kind: 'home' } | { kind: 'messages' } | { kind: 'people' } | { kind: 'groups' } | { kind: 'group'; group: Group } | { kind: 'profile'; userId: number; username?: string } | { kind: 'saved' } | { kind: 'search'; q: string } | { kind: 'events' } | { kind: 'marketplace' } | { kind: 'freelance' } | { kind: 'wallet' } | { kind: 'admin' } | { kind: 'fees' } | { kind: 'more'; tab: string } | { kind: 'profileSettings' } | { kind: 'escrowGame' }

/** Warm the lazy chunk for a view before navigation (item 2). */
function prefetchView(v: View) {
  const loaders: Partial<Record<View['kind'], () => Promise<unknown>>> = {
    home: loadStories, messages: loadMessages, people: loadPeople,
    freelance: loadFreelance, wallet: loadFreelance, admin: loadMasterAdmin,
    fees: loadAdminOps, profile: loadProfile, profileSettings: loadProfileSettings, escrowGame: loadEscrowGame,
  }
  if (v.kind === 'more') {
    const tabLoaders: Record<string, () => Promise<unknown>> = {
      discover: loadDiscovery, fun: loadFun, work: loadWork, social: loadSocial,
      security: loadSecurity, settings: loadPlatform, badges: loadBadges,
    }
    if (v.tab.startsWith('tools')) { void loadExtras().catch(() => {}); return }
    void tabLoaders[v.tab]?.().catch(() => {})
    return
  }
  void loaders[v.kind]?.().catch(() => {})
}

/** Spread on nav buttons: prefetch on hover, keyboard focus, touch. */
function prefetchProps(v: View) {
  const run = () => prefetchView(v)
  return { onMouseEnter: run, onFocus: run, onTouchStart: run }
}

async function upload(file: File): Promise<string> {
  const form = new FormData()
  form.append('image', file)
  let res: Response
  try {
    res = await fetch('/api/upload', { method: 'POST', body: form, signal: AbortSignal.timeout(30000) })
  } catch {
    throw new Error('Upload timed out — check your connection and try again')
  }
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    if (res.status === 401) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT))
    throw new Error((data as { error?: string }).error ?? 'Upload failed')
  }
  return (data as { url: string }).url
}

function Avatar({ user, size = 'h-10 w-10' }: { user: { name: string; avatarUrl?: string; online?: boolean }; size?: string }) {
  return (
    <span className="relative inline-block shrink-0">
      {user.avatarUrl
        ? <img src={user.avatarUrl} {...responsiveImg(user.avatarUrl, '40px', [80, 160])} alt="" width={80} height={80} loading="lazy" decoding="async" className={`${size} rounded-full object-cover`} />
        : <span className={`grid ${size} place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950`}>{user.name.charAt(0).toUpperCase()}</span>}
      {user.online && <span aria-hidden="true" className="absolute bottom-0 right-0 h-3 w-3 rounded-full border-2 border-white bg-green-500 dark:border-slate-900" />}
    </span>
  )
}

function RichText({ text }: { text: string }) {
  const parts = text.split(/(@[a-z0-9_]{3,30})/g)
  return <>{parts.map((part, i) => part.startsWith('@')
    ? <ProfileLink key={i} username={part.slice(1)} name={part} className="font-semibold text-amber-700 dark:text-amber-400">{part}</ProfileLink>
    : <span key={i}>{part}</span>)}</>
}

const AssistantWidget = lazy(() => import('./Assistant'))
const TelegramWidget = lazy(() => import('./TelegramWidget'))

export default function App() {
  return (
    <LanguageProvider>
      <ToastProvider>
        <AppInner />
        <ErrorBoundary>
          <Suspense fallback={null}><AssistantWidget /></Suspense>
          <Suspense fallback={null}><TelegramWidget /></Suspense>
        </ErrorBoundary>
      </ToastProvider>
    </LanguageProvider>
  )
}

// Item 11: desktop nav labels -> i18n keys (unknown labels, e.g. new
// sections from other batches, fall back to their English label).
const NAV_KEYS: Record<string, I18nKey> = {
  Feed: 'nav.feed', Messages: 'nav.messages', People: 'nav.people', Groups: 'nav.groups', Saved: 'nav.saved',
  Events: 'nav.events', Marketplace: 'nav.marketplace',
  Freelance: 'nav.freelance', Wallet: 'nav.wallet',
  Discover: 'nav.discover', Work: 'nav.work', Social: 'nav.social',
  Security: 'nav.security', Settings: 'nav.settings',
  'My profile': 'nav.myProfile', Admin: 'nav.admin', Verify: 'nav.verify', More: 'nav.more',
}

// Staff role for nav/entry gating. Mirrors staffRoleOf in
// MasterAdmin.tsx (kept tiny here so the panel stays a lazy chunk):
// me.staffRole wins, the founder account is master, legacy isAdmin
// accounts are admin.
function staffRoleOfMe(me: User | null): 'moderator' | 'admin' | 'master' | null {
  if (!me) return null
  if (me.username.toLowerCase() === 'sadiqahmadnasir7') return 'master'
  const v = (me.staffRole ?? '').trim().toLowerCase().replace(/[\s-]+/g, '_')
  if (['master', 'master_admin', 'superadmin', 'super_admin', 'owner', 'founder'].includes(v)) return 'master'
  if (v === 'admin' || v === 'administrator') return 'admin'
  if (v === 'moderator' || v === 'mod') return 'moderator'
  return me.isAdmin ? 'admin' : null
}

function AppInner() {
  const { t, lang } = useI18n()
  const [me, setMe] = useState<User | null>(null)
  const [loading, setLoading] = useState(true)
  const [view, setView] = useState<View>({ kind: 'home' })
  const staffRole = staffRoleOfMe(me)
  const isStaff = staffRole !== null
  const [posts, setPosts] = useState<Post[]>([])
  const [people, setPeople] = useState<User[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const [shouts, setShouts] = useState<Shout[]>([])
  const [notifs, setNotifs] = useState<Notif[]>([])
  const [unread, setUnread] = useState(0)
  const [showNotifs, setShowNotifs] = useState(false)
  const [initialPeer, setInitialPeer] = useState<ChatPeer | null>(null)
  const [msgUnread, setMsgUnread] = useState(0)
  const [searchQ, setSearchQ] = useState('')
  const [freelanceTarget, setFreelanceTarget] = useState<FreelanceTarget | null>(null)
  const [shareTarget] = useState<ShareTarget | null>(() => captureShareTarget())
  // Direct /@username (or /profile/username) link, captured once; it is
  // applied after auth (boot session check or sign-in) below.
  const [profileRoute] = useState<string | null>(() => parseProfileRoute(window.location.pathname))
  // Direct /people link, captured once and applied after auth below.
  const [peopleRoute] = useState<boolean>(() => isPeopleRoute(window.location.pathname))
  // Security deep link (/#security-2fa, /#security-passkeys, … from a
  // tapped checkup milestone): open the Security tab after auth; the
  // SecurityCenter then scrolls to + highlights that section.
  const [securityAnchor] = useState<boolean>(
    () => /^#security(-[a-z-]+)?$/.test(window.location.hash),
  )
  const [newCount, setNewCount] = useState(0)
  const [postsLoading, setPostsLoading] = useState(false)
  // Logged-out routing: Landing by default; a CTA sets authMode to open
  // AuthScreen. Captured once so ?reset=/?verify= links go straight to
  // AuthScreen (and stay there after AuthScreen strips the params).
  const [authMode, setAuthMode] = useState<'login' | 'signup' | null>(
    () => authRouteOf(window.location.pathname),
  )
  // Public /jobs board and the 404 view for unknown routes.
  const [publicRoute, setPublicRoute] = useState<'jobs' | 'freelancers' | 'privacy' | 'terms' | 'notfound' | null>(() => {
    const legal = legalRouteOf(window.location.pathname)
    if (legal) return legal
    if (/^\/(freelancers|services)\/?$/.test(window.location.pathname)) return 'freelancers'
    if (isJobsRoute(window.location.pathname)) return 'jobs'
    if (!isKnownRoute(window.location.pathname)) return 'notfound'
    return null
  })
  const [authEntry, setAuthEntry] = useState(() => {
    const p = new URLSearchParams(window.location.search)
    return p.has('reset') || p.has('verify') || p.has('ref') || p.has('oauthError') || p.has('oauth2fa')
  })
  // A referral link (?ref=CODE) goes straight to signup; AuthScreen
  // persists the code in sessionStorage from there.
  const [refEntry] = useState(() => {
    const p = new URLSearchParams(window.location.search)
    return p.has('ref') && !p.has('reset') && !p.has('verify')
  })

  // Side loads (people/groups/shouts/notifications) settle independently:
  // one failing must not discard the others or sign the user out.
  const refreshSide = useCallback(async () => {
    const [users, grps, sh, nt] = await Promise.allSettled([
      api<User[]>('/api/users'), api<Group[]>('/api/groups'),
      api<Shout[]>('/api/shouts'), api<{ notifications: Notif[]; unread: number }>('/api/notifications'),
    ])
    if (users.status === 'fulfilled') setPeople(users.value)
    if (grps.status === 'fulfilled') setGroups(grps.value)
    if (sh.status === 'fulfilled') setShouts(sh.value)
    if (nt.status === 'fulfilled') { setNotifs(nt.value.notifications); setUnread(nt.value.unread) }
    const failed = [users, grps, sh, nt].some(
      (r) => r.status === 'rejected' && (r.reason as { status?: number })?.status !== 401)
    if (failed) toast('Some content could not load — check your connection and try again', 'error')
  }, [])

  const headerRef = useRef<HTMLElement | null>(null)
  const meRef = useRef<User | null>(null)
  const peopleRef = useRef<User[]>([])
  const viewRef = useRef<View>(view)

  const loadPosts = useCallback(async (v: View, showSkeleton = false) => {
    if (showSkeleton) setPostsLoading(true)
    try {
      if (v.kind === 'home') setPosts(await api<Post[]>('/api/posts'))
      else if (v.kind === 'group') setPosts(await api<Post[]>(`/api/groups/${v.group.id}/posts`))
      else if (v.kind === 'profile' && v.userId > 0) setPosts(await api<Post[]>(`/api/users/${v.userId}/posts`))
      else if (v.kind === 'profile') setPosts([])
      else if (v.kind === 'saved') setPosts(await api<Post[]>('/api/saved'))
      else if (v.kind === 'search') setPosts((await api<{ posts: Post[] }>(`/api/search?q=${encodeURIComponent(v.q)}`)).posts)
    } finally {
      if (showSkeleton) setPostsLoading(false)
    }
  }, [])

  const go = useCallback(async (v: View) => {
    // URL sync: profiles live at /@username, Find People at /people,
    // everything else at /. Only the pathname is touched, so
    // ?reset/?verify/?ref auth entry and /share/... capture are never
    // clobbered here. A profile whose username is not known yet keeps
    // the current URL until the profile page resolves it and replaces
    // it (onProfileResolved). Navigating to the URL already shown
    // (boot, back button) never stacks another history entry.
    if (v.kind === 'profileSettings') {
      if (!isProfileSettingsRoute(window.location.pathname)) {
        window.history.pushState(null, '', '/settings/profile')
      }
    } else if (v.kind === 'escrowGame') {
      if (!isEscrowGameRoute(window.location.pathname)) {
        window.history.pushState(null, '', '/escrow-game')
      }
    } else if (v.kind === 'people') {
      if (!isPeopleRoute(window.location.pathname)) {
        window.history.pushState(null, '', '/people')
      }
    } else if (v.kind === 'profile' && v.username) {
      const target = `/@${v.username}`
      if (window.location.pathname !== target) {
        // Already on a profile URL for this person (/profile/x, boot,
        // back button): canonicalise in place instead of stacking
        // another history entry.
        if (parseProfileRoute(window.location.pathname) === v.username.toLowerCase()) {
          window.history.replaceState(null, '', target)
        } else {
          window.history.pushState(null, '', target)
        }
      }
    } else if (v.kind !== 'profile' && window.location.pathname !== '/') {
      window.history.pushState(null, '', '/')
    }
    setPublicRoute(null)
    setView(v)
    window.scrollTo({ top: 0 })
    const ok = await act(() => loadPosts(v, true), 'Could not load posts')
    if (!ok) setPosts([])
  }, [loadPosts])

  // Existing goProfile(id) callers keep working: resolve the username
  // from me/people when known so the URL updates immediately.
  const goProfile = useCallback((id: number) => {
    const known = meRef.current?.id === id
      ? meRef.current
      : peopleRef.current.find((person) => person.id === id)
    void go({ kind: 'profile', userId: id, username: known?.username })
  }, [go])

  // The ONLY sign-out path in the shell: Profile Settings danger
  // zone, behind its confirmation dialog. The header avatar opens
  // settings and must never log anyone out (25 Dec 2026 bug: the
  // mobile header's unlabelled power glyph was an instant logout).
  const doLogout = useCallback(async () => {
    await act(() => api('/api/auth/logout', { method: 'POST' }), 'Could not sign out on the server')
    meRef.current = null
    setShowNotifs(false)
    setAuthMode(null); setMe(null)
    if (window.location.pathname !== '/') {
      window.history.replaceState(null, '', '/')
    }
    setView({ kind: 'home' })
  }, [])

  // Tap-navigation bus: badges, cards, mentions, logs anywhere in the
  // app dispatch NAVIGATE_EVENT; the shell routes to the relevant page.
  useEffect(() => {
    const onNavigate = (e: Event) => {
      if (!meRef.current) return
      const t = (e as CustomEvent<NavTarget>).detail
      if (!t) return
      if (t.kind === 'profile') {
        if (t.userId && t.userId > 0) goProfile(t.userId)
        else if (t.username) void go({ kind: 'profile', userId: 0, username: t.username.toLowerCase() })
      } else if (t.kind === 'more') void go({ kind: 'more', tab: t.tab })
      else if (t.kind === 'search') void go({ kind: 'search', q: t.q })
      else void go({ kind: t.kind } as View)
    }
    window.addEventListener(NAVIGATE_EVENT, onNavigate)
    return () => window.removeEventListener(NAVIGATE_EVENT, onNavigate)
  }, [go, goProfile])

  // --- Public route navigation (login/signup/jobs/404 deep links) ---
  // URLs stay in sync so links can be shared and back/forward works.
  const openAuth = useCallback((mode: 'login' | 'signup' | 'forgot') => {
    setPublicRoute(null)
    if (mode !== 'forgot') setAuthMode(mode)
    const target = mode === 'forgot' ? '/login' : `/${mode}`
    if (window.location.pathname !== target) {
      const ref = new URLSearchParams(window.location.search).get('ref')
      window.history.pushState(null, '', ref ? `${target}?ref=${encodeURIComponent(ref)}` : target)
    }
    window.scrollTo({ top: 0 })
  }, [])
  const openPublicHome = useCallback(() => {
    setPublicRoute(null); setAuthMode(null); setAuthEntry(false)
    if (window.location.pathname !== '/') window.history.pushState(null, '', '/')
    window.scrollTo({ top: 0 })
  }, [])
  const openPublicJobs = useCallback(() => {
    setAuthMode(null); setAuthEntry(false); setPublicRoute('jobs')
    if (!isJobsRoute(window.location.pathname)) window.history.pushState(null, '', '/jobs')
    window.scrollTo({ top: 0 })
  }, [])

  // Document title per view (auth/public pages set their own).
  useEffect(() => {
    if (!me) {
      if (!authMode && !authEntry && !publicRoute) {
        document.title = 'KudiCircle — Social, Freelancing, Wallet & Escrow'
      }
      return
    }
    if (publicRoute === 'notfound') return // NotFound sets its own
    const titles: Record<string, string> = {
      home: 'Feed', messages: 'Messages', people: 'Find people', groups: 'Groups',
      group: view.kind === 'group' ? view.group.name : 'Group',
      profile: view.kind === 'profile' && view.username ? `@${view.username}` : 'Profile',
      saved: 'Saved posts', search: 'Search', events: 'Events', marketplace: 'Marketplace',
      freelance: 'Freelance', wallet: 'Wallet', admin: 'Admin', fees: 'Fees', profileSettings: 'Profile settings', escrowGame: 'Escrow game',
      more: view.kind === 'more' ? (MORE_TAB_LABELS[view.tab]?.replace(/^\S+ /, '') ?? 'More') : 'More',
    }
    document.title = `${titles[view.kind] ?? 'KudiCircle'} · KudiCircle`
  }, [me, view, authMode, authEntry, publicRoute])

  const clearFreelanceTarget = useCallback(() => setFreelanceTarget(null), [])
  const goFreelance = useCallback((target?: FreelanceTarget) => {
    if (target) setFreelanceTarget(target)
    void go({ kind: 'freelance' })
  }, [go])

  // Land a shared-link visitor on the job/service/profile they opened.
  const applyShareTarget = useCallback(async (target: ShareTarget) => {
    clearShareTarget()
    if (target.kind === 'freelance') { goFreelance(target.target); return }
    if (target.kind === 'profile') { void go({ kind: 'profile', userId: target.userId }); return }
    void go({ kind: 'profile', userId: 0, username: target.username })
  }, [go, goFreelance])

  useEffect(() => { meRef.current = me }, [me])
  useEffect(() => {
    const el = headerRef.current
    if (!el) return
    const set = () => document.documentElement.style.setProperty('--kc-header-h', `${el.offsetHeight}px`)
    set()
    const ro = new ResizeObserver(set)
    ro.observe(el)
    return () => ro.disconnect()
  }, [me])
  useEffect(() => { peopleRef.current = people }, [people])

  // Privacy-respecting analytics beacon: page name + timezone only
  // (server adds coarse country/region/city, never stores IPs).
  // Disclosed in About KudiCircle. Fire-and-forget.
  useEffect(() => {
    if (!me) return
    const page = view.kind === 'more' ? `more/${view.tab}` : view.kind
    const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone ?? ''
    void fetch('/api/analytics/visit', {
      method: 'POST', credentials: 'same-origin', keepalive: true,
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ page, timezone }),
    }).catch(() => { /* analytics must never break the app */ })
  }, [me, view])
  useEffect(() => { viewRef.current = view }, [view])

  // Profile page resolved its canonical id/username: fix the URL in
  // place and load that person's posts if we arrived by username.
  const onProfileResolved = useCallback((p: { id: number; username: string }) => {
    const current = viewRef.current
    if (current.kind !== 'profile') return
    const target = `/@${p.username}`
    if (window.location.pathname !== target) {
      window.history.replaceState(null, '', target)
    }
    if (current.userId !== p.id || current.username !== p.username) {
      const next: View = { kind: 'profile', userId: p.id, username: p.username }
      viewRef.current = next
      setView(next)
      if (current.userId !== p.id) {
        void act(() => loadPosts(next, true), 'Could not load posts')
      }
    }
  }, [loadPosts])

  const mergeMe = useCallback((patch: MePatch) => {
    setMe((prev) => {
      if (!prev) return prev
      const next = { ...prev }
      for (const [key, value] of Object.entries(patch)) {
        if (value !== undefined) (next as Record<string, unknown>)[key] = value
      }
      meRef.current = next
      return next
    })
  }, [])

  // Back/forward across every route: /login + /signup reopen that auth
  // mode, /jobs the public board (or freelance jobs when signed in),
  // /@username that profile, /people Find People, / home/landing, and
  // unknown paths the 404 view.
  useEffect(() => {
    const onPopState = () => {
      const path = window.location.pathname
      const auth = authRouteOf(path)
      if (!meRef.current) {
        if (auth) { setPublicRoute(null); setAuthMode(auth) }
        else if (legalRouteOf(path)) { setAuthMode(null); setAuthEntry(false); setPublicRoute(legalRouteOf(path)) }
        else if (isJobsRoute(path)) { setAuthMode(null); setAuthEntry(false); setPublicRoute('jobs') }
        else if (!isKnownRoute(path)) { setAuthMode(null); setPublicRoute('notfound') }
        else { setAuthMode(null); setAuthEntry(false); setPublicRoute(null) }
        return
      }
      if (legalRouteOf(path)) { setPublicRoute(legalRouteOf(path)); return }
      if (isJobsRoute(path)) {
        setPublicRoute(null); setFreelanceTarget({ tab: 'jobs' }); setView({ kind: 'freelance' })
        return
      }
      if (!isKnownRoute(path)) { setPublicRoute('notfound'); return }
      setPublicRoute(null)
      const route = parseProfileRoute(path)
      if (route) {
        const known = meRef.current.username.toLowerCase() === route
          ? meRef.current
          : peopleRef.current.find((person) => person.username.toLowerCase() === route)
        void go({ kind: 'profile', userId: known?.id ?? 0, username: route })
      } else if (isProfileSettingsRoute(path)) {
        void go({ kind: 'profileSettings' })
      } else if (isPeopleRoute(path)) {
        void go({ kind: 'people' })
      } else if (isEscrowGameRoute(path)) {
        void go({ kind: 'escrowGame' })
      } else if (auth || path === '/') {
        if (viewRef.current.kind !== 'home') void go({ kind: 'home' })
      }
    }
    window.addEventListener('popstate', onPopState)
    return () => window.removeEventListener('popstate', onPopState)
  }, [go])

  // Security deep link pasted/opened while the app is already running:
  // route to the Security tab (SecurityCenter scrolls + highlights).
  // Tapping a checkup milestone uses replaceState, which does not fire
  // hashchange, so this never fights the in-page scroll.
  useEffect(() => {
    const onHashChange = () => {
      if (!meRef.current) return
      if (!/^#security(-[a-z-]+)?$/.test(window.location.hash)) return
      const v = viewRef.current
      if (v.kind === 'more' && v.tab === 'security') return
      void go({ kind: 'more', tab: 'security' })
    }
    window.addEventListener('hashchange', onHashChange)
    return () => window.removeEventListener('hashchange', onHashChange)
  }, [go])
  // Item 11: account language preference wins on sign-in/boot.
  const meId = me?.id
  useEffect(() => { if (meId) void syncLanguageFromServer() }, [meId])

  // Any 401 while signed in (expired/revoked session) signs out + toasts.
  // Guarded by meRef so the boot check / failed logins stay quiet, and
  // cleared immediately so parallel 401s toast only once.
  useEffect(() => {
    const onUnauthorized = () => {
      if (!meRef.current) return
      meRef.current = null
      setMe(null)
      setShowNotifs(false)
      toast('Your session expired — please sign in again', 'error')
    }
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized)
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized)
  }, [])

  // Boot session probe: guests get 200 { user: null } (no 401 noise on
  // the landing page); signed-in gets the user object. Loading ends as
  // soon as /api/me settles; feed + side loads run after and fail
  // independently without signing the user out.
  useEffect(() => {
    api<User | { user: null }>('/api/me')
      .then((probe) => {
        if (!('id' in probe)) { setMe(null); meRef.current = null; return }
        const user = probe
        setMe(user)
        meRef.current = user
        if (profileRoute) {
          clearShareTarget()
          void go({
            kind: 'profile',
            userId: user.username.toLowerCase() === profileRoute ? user.id : 0,
            username: profileRoute,
          })
        } else if (isJobsRoute(window.location.pathname)) {
          clearShareTarget()
          setPublicRoute(null); setFreelanceTarget({ tab: 'jobs' }); setView({ kind: 'freelance' })
        } else if (authRouteOf(window.location.pathname)) {
          // Already signed in: /login and /signup go home.
          window.history.replaceState(null, '', '/')
          void act(() => loadPosts({ kind: 'home' }), 'Could not load your feed')
        } else if (isProfileSettingsRoute(window.location.pathname)) {
          clearShareTarget()
          void go({ kind: 'profileSettings' })
        } else if (peopleRoute) {
          clearShareTarget()
          void go({ kind: 'people' })
        } else if (isEscrowGameRoute(window.location.pathname)) {
          clearShareTarget()
          void go({ kind: 'escrowGame' })
        } else if (securityAnchor) {
          clearShareTarget()
          const hash = window.location.hash
          void go({ kind: 'more', tab: 'security' })
          // go() canonicalises the pathname to / and would drop the
          // anchor; restore it so SecurityCenter can scroll/highlight.
          if (window.location.hash !== hash) {
            window.history.replaceState(null, '', `/${window.location.search}${hash}`)
          }
        } else if (shareTarget) void applyShareTarget(shareTarget)
        else void act(() => loadPosts({ kind: 'home' }), 'Could not load your feed')
        void refreshSide()
      })
      .catch((e: unknown) => {
        if ((e as { status?: number })?.status === 401) setMe(null)
        else toast('Could not check your session — check your connection and reload', 'error')
      })
      .finally(() => setLoading(false))
  }, [loadPosts, refreshSide, shareTarget, applyShareTarget, profileRoute, peopleRoute, securityAnchor, go])

  // Idle prefetch (item 2): warm the most likely next chunk when the
  // browser is free — Auth for logged-out visitors, Messages/People
  // when signed in. Skipped on data-saver / 2G connections.
  useEffect(() => {
    if (loading) return
    const conn = (navigator as { connection?: { saveData?: boolean; effectiveType?: string } }).connection
    if (conn?.saveData || /(^|-)2g$/.test(conn?.effectiveType ?? '')) return
    const warm = () => {
      if (!meRef.current) void loadAuth().catch(() => {})
      else { void loadMessages().catch(() => {}); void loadPeople().catch(() => {}) }
    }
    const ric = (window as { requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number }).requestIdleCallback
    if (ric) { const id = ric(warm, { timeout: 4000 }); return () => window.cancelIdleCallback?.(id) }
    const t = window.setTimeout(warm, 3000)
    return () => window.clearTimeout(t)
  }, [loading, me])

  // Desktop keyboard shortcuts (item 7): g then f/c/j/w navigates,
  // "/" focuses search, "?" help + Esc are handled in Platform/App.
  // Never fires while typing or with modifier keys held.
  useEffect(() => {
    if (!me) return
    let gAt = 0
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement | null
      const typing = !!el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.tagName === 'SELECT' || el.isContentEditable)
      if (typing || e.metaKey || e.ctrlKey || e.altKey) return
      if (e.key === '/') {
        e.preventDefault()
        document.getElementById('kc-global-search')?.focus()
        return
      }
      if (e.key === 'g') { gAt = Date.now(); return }
      if (Date.now() - gAt > 800) return
      const dest: Record<string, View> = {
        f: { kind: 'home' }, c: { kind: 'messages' },
        j: { kind: 'freelance' }, w: { kind: 'wallet' },
      }
      const target = dest[e.key]
      if (target) { gAt = 0; e.preventDefault(); prefetchView(target); void go(target) }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [me, go])

  // A queued post/comment just went out: refresh the visible feed.
  useEffect(() => {
    const onFlushed = () => {
      if (meRef.current) void act(() => loadPosts(viewRef.current), 'Could not refresh your feed')
    }
    window.addEventListener(OUTBOX_FLUSHED_EVENT, onFlushed)
    return () => window.removeEventListener(OUTBOX_FLUSHED_EVENT, onFlushed)
  }, [loadPosts])

  // Pull-to-refresh on the home feed (item 7).
  const pullRefresh = usePullToRefresh(async () => {
    await loadPosts({ kind: 'home' })
    await refreshSide()
    setNewCount(0)
  }, view.kind === 'home')

  // Notifications dropdown: close on outside tap/click or Escape.
  const notifsRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!showNotifs) return
    const onPointerDown = (e: PointerEvent) => {
      if (notifsRef.current && !notifsRef.current.contains(e.target as Node)) setShowNotifs(false)
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setShowNotifs(false) }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [showNotifs])

  // Unread-message badge for the nav, refreshed while signed in.
  useEffect(() => {
    if (!me) return
    const load = () => {
      api<{ unread: number }[]>('/api/conversations')
        .then((list) => setMsgUnread(list.reduce((sum, c) => sum + c.unread, 0)))
        .catch(() => {})
    }
    load()
    const t = window.setInterval(load, 30000)
    return () => window.clearInterval(t)
  }, [me])

  // Live-ish feed: poll every 30s for newer posts while on the home feed.
  useEffect(() => {
    if (!me || view.kind !== 'home') return
    const timer = setInterval(async () => {
      try {
        const since = posts.length ? Math.max(...posts.map((p) => p.id)) : 0
        const fresh = await api<Post[]>(`/api/posts?since=${since}`)
        setNewCount(fresh.filter((p) => p.authorId !== me.id).length)
      } catch { /* keep polling */ }
    }, 30000)
    return () => clearInterval(timer)
  }, [me, view.kind, posts])

  function onAuthed(user: User) {
    setAuthMode(null)
    setAuthEntry(false)
    setPublicRoute(null)
    setMe(user)
    meRef.current = user
    if (isJobsRoute(window.location.pathname)) {
      setFreelanceTarget({ tab: 'jobs' }); setView({ kind: 'freelance' })
      void refreshSide()
      return
    }
    if (authRouteOf(window.location.pathname)) {
      window.history.replaceState(null, '', '/')
    }
    const route = parseProfileRoute(window.location.pathname)
    if (route) {
      clearShareTarget()
      void go({
        kind: 'profile',
        userId: user.username.toLowerCase() === route ? user.id : 0,
        username: route,
      })
    } else if (isPeopleRoute(window.location.pathname)) {
      clearShareTarget()
      void go({ kind: 'people' })
    } else if (isEscrowGameRoute(window.location.pathname)) {
      clearShareTarget()
      void go({ kind: 'escrowGame' })
    } else {
      const target = shareTarget ?? captureShareTarget()
      if (target) void applyShareTarget(target)
      else void act(() => loadPosts({ kind: 'home' }), 'Could not load your feed')
    }
    void refreshSide()
  }

  // Chat lives on its own Messages page; "Message" buttons anywhere in
  // the app land there with that conversation already open.
  function openChat(person: User) {
    setInitialPeer({
      id: person.id, name: person.name, username: person.username,
      avatarUrl: person.avatarUrl, online: person.online, status: person.status,
    })
    void go({ kind: 'messages' })
  }
  const consumeInitialPeer = useCallback(() => setInitialPeer(null), [])
  const onMsgUnreadTotal = useCallback((total: number) => setMsgUnread(total), [])

  // Profile page: App keeps owning the composer/post list and the
  // own-profile manage cards; ProfilePage renders them in its Posts
  // tab and About > Manage section respectively.
  const isOwnProfile = !!me && view.kind === 'profile'
    && (view.userId === me.id
      || (!!view.username && view.username === me.username.toLowerCase()))
  const composerNode = me && (view.kind === 'home'
    || (view.kind === 'group' && view.group.joined) || isOwnProfile)
    ? <Composer me={me} groupId={view.kind === 'group' ? view.group.id : 0}
        onPosted={async () => { await loadPosts(view) }} />
    : null
  const postSection = !me ? null
    : postsLoading && !['groups', 'events', 'marketplace', 'freelance', 'wallet', 'admin', 'fees', 'messages', 'more', 'people', 'profileSettings', 'escrowGame'].includes(view.kind)
      ? <ViewSkeleton label="Loading posts…" />
      : <>
          {!['groups', 'search', 'events', 'marketplace', 'freelance', 'wallet', 'admin', 'fees', 'messages', 'more', 'people', 'profileSettings', 'escrowGame'].includes(view.kind) && (
            <PostList me={me} posts={posts}
              groupContext={view.kind === 'group' ? { groupId: view.group.id, myRole: view.group.myRole ?? '' } : undefined}
              listKey={`${view.kind}-${view.kind === 'group' ? view.group.id : view.kind === 'profile' ? view.userId : ''}`}
              reload={async () => { await loadPosts(view); await refreshSide() }}
              goProfile={goProfile}
              empty={view.kind === 'home' ? (
                <GuidedEmptyState icon="👋" title="Your feed is quiet — start something"
                  hint="Introduce yourself, browse open jobs, or invite friends to KudiCircle (you both earn ₦500 after their first contract)."
                  actions={[
                    { label: '✍️ Write your first post', primary: true, onClick: focusComposer },
                    { label: '💼 Browse jobs', onClick: () => goFreelance({ tab: 'jobs' }) },
                    { label: '🎁 Invite friends', onClick: () => goProfile(me.id) },
                  ]} />
              ) : view.kind === 'saved' ? (
                <GuidedEmptyState icon="🔖" title="No saved posts yet"
                  hint="Tap Save on any post and it will wait for you here."
                  actions={[{ label: 'Browse your feed', primary: true, onClick: () => go({ kind: 'home' }) }]} />
              ) : isOwnProfile ? (
                <GuidedEmptyState icon="📣" title="You have not posted yet"
                  hint="Share what you are working on — clients check profiles before they hire."
                  actions={[
                    { label: '✍️ Write a post', primary: true, onClick: focusComposer },
                    { label: '🛠️ List a service', onClick: () => goFreelance({ tab: 'mine' }) },
                  ]} />
              ) : view.kind === 'group' ? (
                <GuidedEmptyState icon="💬" title="No posts in this group yet"
                  hint={view.group.joined ? 'Be the first to say hello to the group.' : 'Join the group to start the conversation.'}
                  actions={view.group.joined ? [{ label: '✍️ Write the first post', primary: true, onClick: focusComposer }] : []} />
              ) : undefined} />
          )}
          {view.kind === 'search' && (
            <PostList me={me} posts={posts} listKey={`search-${view.q}`} reload={async () => loadPosts(view)} goProfile={goProfile}
              empty={<GuidedEmptyState icon="🔍" title={`No posts match “${view.q}”`}
                hint="Try a shorter search, or browse what is happening instead."
                actions={[
                  { label: 'Browse your feed', primary: true, onClick: () => go({ kind: 'home' }) },
                  { label: '💼 Browse jobs', onClick: () => goFreelance({ tab: 'jobs' }) },
                ]} />} />
          )}
        </>
  const manageContent = isOwnProfile && me ? (<>
    {isStaff && (
      <button onClick={() => go({ kind: 'admin' })} {...prefetchProps({ kind: 'admin' })}
        className="block min-h-11 w-full rounded-3xl border border-amber-200 bg-amber-50 px-5 py-4 text-left font-semibold text-amber-800 dark:border-amber-900 dark:bg-amber-950 dark:text-amber-200">
        🛡️ {staffRole === 'master' ? 'Master panel' : 'Staff panel'} — users, badges, content, money and site controls →
      </button>
    )}
    <div className={card}>
      <h3 className="font-extrabold text-slate-900 dark:text-white">🚀 Getting started</h3>
      <p className="mt-1 text-sm text-slate-500">
        Bring back the getting-started checklist on your feed.
      </p>
      <button className={`${chip} mt-3`} onClick={async () => {
        try {
          await undismissOnboarding()
          toast('Getting-started checklist is back on your feed', 'success')
          void go({ kind: 'home' })
        } catch (e) {
          toast(e instanceof Error ? e.message : 'Could not restore the checklist', 'error')
        }
      }}>Show checklist</button>
    </div>
    <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading referrals…" />}><ReferralCard /></Suspense></ErrorBoundary>
    <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading notification settings…" />}><PushSettingsCard /></Suspense></ErrorBoundary>
    <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading signed-in devices…" />}><SessionsCard /></Suspense></ErrorBoundary>
  </>) : undefined

  if (loading) return (
    <div className="min-h-dvh bg-slate-50 px-5 py-8 dark:bg-slate-950">
      <div className="mx-auto max-w-6xl">
        <p className="mb-6 flex items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
          <span aria-hidden="true" className="grid h-9 w-9 place-items-center rounded-full bg-gradient-to-br from-amber-400 to-orange-600 text-white">◉</span>
          KudiCircle
        </p>
        <ViewSkeleton label="Loading KudiCircle…" />
      </div>
    </div>
  )
  if (!me) {
    if (publicRoute) return (
      <ErrorBoundary>
        <Suspense fallback={<div className="min-h-dvh bg-slate-50 px-5 py-8 dark:bg-slate-950"><div className="mx-auto max-w-4xl"><ViewSkeleton label="Loading…" /></div></div>}>
          {publicRoute === 'privacy' || publicRoute === 'terms'
            ? <LegalPage kind={publicRoute} onHome={openPublicHome} />
            : publicRoute === 'jobs'
            ? <PublicJobs onSignup={() => openAuth('signup')} onLogin={() => openAuth('login')} onHome={openPublicHome} />
            : publicRoute === 'freelancers'
              ? <div className="mx-auto grid max-w-5xl gap-5 px-3 py-6 sm:px-5"><button onClick={openPublicHome} className="justify-self-start min-h-11 rounded-full border border-slate-300 bg-white px-4 py-2 text-sm font-bold dark:border-slate-700 dark:bg-slate-900 dark:text-white">← KudiCircle home</button><PublicFreelancers lang={lang} /><TestimonialsWall lang={lang} /></div>
              : <NotFound onHome={openPublicHome} onJobs={openPublicJobs} />}
        </Suspense>
      </ErrorBoundary>
    )
    if (authMode || authEntry) return (
      <div className="relative">
        {!authEntry && (
          <button onClick={openPublicHome}
            className="relative z-10 m-4 mb-0 inline-flex min-h-11 items-center rounded-full border border-slate-300 bg-white/90 px-4 py-2 text-sm font-bold text-slate-800 backdrop-blur hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900/90 dark:text-white dark:hover:bg-slate-800">
            ← KudiCircle home
          </button>
        )}
        <ErrorBoundary>
          <Suspense fallback={<div className="min-h-dvh bg-slate-50 px-5 py-8 dark:bg-slate-950"><div className="mx-auto max-w-md"><ViewSkeleton label="Loading sign-in…" /></div></div>}>
            <AuthScreen onAuthed={onAuthed} initialMode={authMode ?? (refEntry ? 'signup' : 'login')}
              onModeChange={openAuth} />
          </Suspense>
        </ErrorBoundary>
      </div>
    )
    return (
      <ErrorBoundary>
        <Suspense fallback={<div className="min-h-dvh bg-slate-50 px-5 py-8 dark:bg-slate-950"><div className="mx-auto max-w-6xl"><ViewSkeleton label="Loading KudiCircle…" /></div></div>}>
          <Landing onSignup={() => openAuth('signup')} onLogin={() => openAuth('login')} onJobs={openPublicJobs} />
        </Suspense>
      </ErrorBoundary>
    )
  }

  if (publicRoute === 'privacy' || publicRoute === 'terms') return (
    <ErrorBoundary>
      <Suspense fallback={null}>
        <LegalPage kind={publicRoute} onHome={() => { setPublicRoute(null); window.history.pushState(null, '', '/'); void go({ kind: 'home' }) }} />
      </Suspense>
    </ErrorBoundary>
  )

  if (publicRoute === 'freelancers') return (
    <div className="min-h-dvh bg-slate-50 px-3 py-6 dark:bg-slate-950 sm:px-5"><div className="mx-auto grid max-w-5xl gap-5">
      <button onClick={() => { setPublicRoute(null); window.history.pushState(null, '', '/'); void go({ kind: 'home' }) }} className="justify-self-start min-h-11 rounded-full border border-slate-300 bg-white px-4 py-2 text-sm font-bold dark:border-slate-700 dark:bg-slate-900 dark:text-white">← KudiCircle home</button>
      <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading freelancers…" />}><PublicFreelancers lang={lang} /><TestimonialsWall lang={lang} /></Suspense></ErrorBoundary>
    </div></div>
  )

  if (publicRoute === 'notfound') return (
    <ErrorBoundary>
      <Suspense fallback={null}>
        <NotFound onHome={() => { setPublicRoute(null); void go({ kind: 'home' }) }}
          onJobs={() => { setPublicRoute(null); window.history.pushState(null, '', '/jobs'); setFreelanceTarget({ tab: 'jobs' }); setView({ kind: 'freelance' }) }} />
      </Suspense>
    </ErrorBoundary>
  )

  return (
    <div className="min-h-dvh overflow-x-clip bg-slate-50 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <a href="#main-content" className="skip-link">Skip to content</a>
      <header ref={headerRef} className="sticky top-0 z-40 border-b border-slate-200/70 bg-white/95 backdrop-blur-md dark:border-slate-800 dark:bg-slate-950/95">
        <div className="relative mx-auto flex max-w-6xl flex-wrap items-center gap-x-1.5 gap-y-2 pb-2.5 pl-[max(0.75rem,env(safe-area-inset-left))] pr-[max(0.75rem,env(safe-area-inset-right))] pt-[max(0.5rem,env(safe-area-inset-top))] sm:px-5 md:gap-2 md:pb-2.5 md:pt-[max(0.75rem,env(safe-area-inset-top))]">
          <button onClick={() => go({ kind: 'home' })} className="order-1 flex min-h-11 shrink-0 items-center gap-2 text-[17px] font-extrabold tracking-tight text-slate-900 md:order-1 dark:text-white">
            <span aria-hidden="true" className="grid h-8 w-8 place-items-center rounded-full bg-gradient-to-br from-amber-400 to-orange-600 text-sm text-white shadow-[0_1px_2px_rgb(217_119_6/0.35)]">◉</span>
            KudiCircle
          </button>
          <nav aria-label="Primary" className="hidden min-w-0 flex-nowrap gap-0.5 overflow-x-auto text-[13px] font-semibold text-slate-600 [scrollbar-width:none] md:order-last md:flex md:basis-full 2xl:order-2 2xl:basis-auto 2xl:flex-1 dark:text-slate-300">
            {([
              ['Feed', { kind: 'home' }], ['Messages', { kind: 'messages' }], ['People', { kind: 'people' }], ['Groups', { kind: 'groups' }], ['Saved', { kind: 'saved' }],
              ['Events', { kind: 'events' }], ['Marketplace', { kind: 'marketplace' }],
              ['Freelance', { kind: 'freelance' }], ['Wallet', { kind: 'wallet' }], ['Verify', '/verify'], ['More', { kind: 'more', tab: 'menu' }],
              ['My profile', { kind: 'profile', userId: me.id, username: me.username }],
              ...(isStaff ? [['Admin', { kind: 'admin' }] as [string, View]] : []),
            ] as [string, View | '/verify'][]).map(([label, target]) => {
              const navClass = 'inline-flex min-h-10 shrink-0 items-center whitespace-nowrap rounded-full px-2.5 py-1.5 transition hover:bg-slate-100/80 hover:text-slate-900 dark:hover:bg-slate-800 dark:hover:text-white'
              // Verify is a public standalone page (/verify), not an
              // in-app view, so it renders as a real link in the nav.
              if (target === '/verify') {
                return (
                  <a key={label} href="/verify" aria-label={t('nav.verifyTransaction')} title={t('nav.verifyTransaction')} className={navClass}>
                    <span aria-hidden="true" className="mr-1">🔎</span>{t('nav.verify')}
                  </a>
                )
              }
              const active = view.kind === target.kind && (target.kind !== 'profile' || view.kind !== 'profile' || view.userId === me.id || view.username === me.username.toLowerCase())
              return (
                <button key={label} onClick={() => go(target)} {...prefetchProps(target)} aria-current={active ? 'page' : undefined}
                  className={`${navClass} ${active ? 'bg-amber-50 text-amber-700 ring-1 ring-inset ring-amber-200/70 hover:bg-amber-50 hover:text-amber-700 dark:bg-amber-950 dark:text-amber-200 dark:ring-amber-900 dark:hover:bg-amber-950 dark:hover:text-amber-200' : ''}`}>
                  {NAV_KEYS[label] ? t(NAV_KEYS[label]) : label}
                  {label === 'Messages' && msgUnread > 0 && (
                    <span aria-label={`${msgUnread} unread messages`} className="ml-1.5 inline-grid h-5 min-w-5 place-items-center rounded-full bg-red-500 px-1 align-middle text-[11px] font-bold text-white">{msgUnread > 99 ? '99+' : msgUnread}</span>
                  )}
                </button>
              )
            })}
          </nav>
          {/* Mobile: search gets its own full-width row (order-5, beside the
              language toggle) instead of being squeezed beside the logo.
              Desktop keeps the original single-row layout. */}
          <form role="search" className="order-5 flex min-w-0 flex-1 basis-40 items-center gap-2 md:order-3 md:ml-auto md:flex-none md:basis-auto" onSubmit={(e) => { e.preventDefault(); if (searchQ.trim()) { setShowNotifs(false); (document.activeElement as HTMLElement | null)?.blur(); go({ kind: 'search', q: searchQ.trim() }) } }}>
            <div className="relative min-w-0 flex-1 md:flex-none">
              <span aria-hidden="true" className="pointer-events-none absolute left-3.5 top-1/2 -translate-y-1/2 text-sm">🔍</span>
              <input id="kc-global-search" type="search" inputMode="search" enterKeyHint="search" autoComplete="off" aria-label={t('nav.search')} value={searchQ} onChange={(e) => setSearchQ(e.target.value)} placeholder={t('nav.searchPlaceholder')} className="min-h-11 w-full min-w-0 rounded-full border border-transparent bg-slate-100/80 py-1.5 pl-10 pr-11 text-base outline-none transition placeholder:text-slate-500 focus:border-amber-500 focus:bg-white focus:ring-4 focus:ring-amber-500/10 md:w-44 md:text-sm dark:bg-slate-800 dark:placeholder:text-slate-500 dark:focus:bg-slate-900 [&::-webkit-search-cancel-button]:hidden" />
              {searchQ && (
                <button type="button" aria-label={t('nav.clearSearch')} onClick={() => setSearchQ('')} className="touch-target absolute right-0 top-1/2 -translate-y-1/2 rounded-full text-slate-500 dark:text-slate-400">✕</button>
              )}
            </div>
            <button type="submit" aria-label={`${t('nav.search')} KudiCircle`} className="min-h-11 shrink-0 rounded-full bg-amber-700 px-4 py-1.5 text-sm font-bold text-white active:bg-amber-700 md:hidden">{t('nav.search')}</button>
          </form>
          <div className="order-2 ml-auto md:relative md:order-4 md:ml-0" ref={notifsRef}>
            <button aria-label={unread > 0 ? `Notifications, ${unread} unread` : 'Notifications'} aria-expanded={showNotifs} onClick={() => {
              const opening = !showNotifs
              setShowNotifs(opening)
              if (opening) void act(async () => { await api('/api/notifications/read', { method: 'POST' }); setUnread(0) }, 'Could not mark notifications as read')
            }} className="touch-target relative shrink-0 rounded-full bg-slate-100/80 px-3 py-1.5 transition hover:bg-slate-200/80 dark:bg-slate-800 dark:hover:bg-slate-700">
              <span aria-hidden="true">🔔</span>{unread > 0 && <span className="absolute -right-1 -top-1 grid h-5 min-w-5 place-items-center rounded-full bg-red-500 px-1 text-[11px] font-bold text-white">{unread > 99 ? '99+' : unread}</span>}
            </button>
            {showNotifs && (
              /* Mobile: full-width sheet anchored to the header container
                 (the bell wrapper is static below md), so it can never
                 spill off-screen. Desktop: original bell dropdown. */
              <div role="dialog" aria-label={t('nav.notifications')} className="sheet-in absolute inset-x-3 top-full z-40 mt-2 max-h-[min(32rem,calc(100dvh-11rem))] overflow-y-auto overscroll-contain rounded-3xl border border-slate-200/80 bg-white p-4 pb-[max(1rem,env(safe-area-inset-bottom))] shadow-lg sm:inset-x-5 md:inset-x-auto md:right-0 md:max-h-96 md:w-80 md:pb-4 dark:border-slate-800 dark:bg-slate-900">
                <div className="flex items-center justify-between gap-2">
                  <h2 className="font-extrabold text-slate-900 dark:text-white">{t('nav.notifications')}</h2>
                  <button aria-label={t('nav.closeNotifications')} onClick={() => setShowNotifs(false)} className="touch-target -my-2 -mr-2 shrink-0 rounded-full text-slate-500 dark:text-slate-400">✕</button>
                </div>
                {notifs.length === 0 && (
                  <div className="mt-2">
                    <p className="text-sm text-slate-500">
                      🔔 Nothing yet. Apply to a job, list a service or invite friends —
                      replies, hires and referral bonuses will land here.
                    </p>
                    <div className="mt-3 flex flex-wrap gap-2">
                      <button className={chip} onClick={() => { setShowNotifs(false); goFreelance({ tab: 'jobs' }) }}>💼 Browse jobs</button>
                      <button className={chip} onClick={() => { setShowNotifs(false); goProfile(me.id) }}>🎁 Invite friends</button>
                    </div>
                  </div>
                )}
                <ul className="mt-2 space-y-1 text-sm">
                  {notifs.map((n) => (
                    <li key={n.id} className={n.read ? 'text-slate-500' : 'font-semibold text-slate-900 dark:text-white'}>
                      <button className="block min-h-11 w-full break-words rounded-2xl px-3 py-2.5 text-left hover:bg-slate-100 active:bg-slate-200 dark:hover:bg-slate-800 dark:active:bg-slate-700" onClick={() => { setShowNotifs(false); goProfile(n.actorId) }}>
                        {n.text}
                        <span className="mt-0.5 block text-xs font-normal text-slate-500">{n.createdAt} UTC</span>
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
          {/* Mobile: Verify lives in the header (icon, 44px target) so
              it's one tap away without crowding the 7-item bottom nav.
              Desktop gets the labelled link in the primary nav above;
              More also keeps its Verify chip. */}
          <a href="/verify" aria-label={t('nav.verifyTransaction')} title={t('nav.verifyTransaction')}
            className="order-3 grid min-h-11 min-w-11 shrink-0 place-items-center rounded-full bg-slate-100/80 px-3 py-1.5 transition hover:bg-slate-200/80 active:scale-[0.98] md:hidden dark:bg-slate-800 dark:hover:bg-slate-700">
            <span aria-hidden="true">🔎</span>
          </a>
          <div className="order-6 shrink-0 md:order-5"><LanguageToggle compact /></div>
          {/* Profile avatar = Profile Settings, every screen size.
              Never a logout: sign-out lives in settings' danger zone
              behind a confirmation (25 Dec 2026 logout bug). */}
          <button type="button" aria-label="Profile settings" title="Profile settings"
            aria-current={view.kind === 'profileSettings' ? 'page' : undefined}
            onClick={() => go({ kind: 'profileSettings' })} {...prefetchProps({ kind: 'profileSettings' })}
            className={`order-4 flex min-h-11 min-w-11 shrink-0 items-center justify-center gap-2 rounded-full text-sm font-semibold transition hover:bg-slate-100/80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 md:order-6 md:justify-start md:px-1.5 dark:hover:bg-slate-800 ${view.kind === 'profileSettings' ? 'ring-2 ring-amber-500' : ''}`}>
            <Avatar user={me} size="h-9 w-9" />
            <span className="hidden max-w-32 truncate md:inline">{me.name}</span>
            {staffRole && <span className="hidden rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 lg:inline dark:bg-amber-950">{staffRole === 'master' ? 'master admin' : staffRole}</span>}
          </button>
        </div>
      </header>

      <ErrorBoundary fallback={null}>
        <Suspense fallback={null}><AnnouncementBanner /><MaintenanceNotice /><OnlineIndicator /><KeyboardShortcutsHelp /></Suspense>
      </ErrorBoundary>
      <OutboxIndicator />
      {me.emailVerified === false && (
        <div className="mx-auto mt-4 flex max-w-6xl flex-wrap items-center gap-3 px-5">
          <p className="flex-1 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
            {lang === 'ha'
              ? 'Mataki ɗaya ya rage: tabbatar da imel ɗinka. Membobin da aka tabbatar za su iya saka aiki, jera hidima da fitar da kuɗi. Duba inbox da spam — saƙo daga KudiCircle. Ba ka samu ba? Sake aikawa.'
              : "One tap left: verify your email. Verified members can post jobs, list services and cash out. Check inbox + spam/promotions — link from KudiCircle. Didn't get it? Resend."}
          </p>
          <button className="min-h-11 shrink-0 rounded-full bg-amber-700 px-5 py-2.5 font-bold text-white hover:bg-amber-600" onClick={async () => { track('verify_resend_click', { lang, surface: 'banner' }); try { const r = await api<{ message: string }>('/api/auth/resend-verification', { method: 'POST' }); toast(r.message, 'success') } catch (e) { toast(e instanceof Error ? e.message : 'Could not resend', 'error') } }}>{lang === 'ha' ? 'Sake aikawa' : 'Resend'}</button>
        </div>
      )}
      <main id="main-content" tabIndex={-1} {...pullRefresh.handlers} className={`mx-auto grid max-w-6xl gap-5 px-3 pt-4 pb-[calc(6.75rem+env(safe-area-inset-bottom))] outline-none sm:px-5 md:pb-24 md:pt-6 lg:gap-6 ${view.kind === 'messages' ? 'lg:grid-cols-[minmax(0,1fr)]' : 'lg:grid-cols-[minmax(0,1fr)_320px]'}`}>
        <section key={`${view.kind}-${view.kind === 'more' ? view.tab : view.kind === 'profile' ? 'profile' : view.kind === 'group' ? view.group.id : ''}`} className="view-in min-w-0">
          {view.kind === 'home' && <PullIndicator pull={pullRefresh.pull} refreshing={pullRefresh.refreshing} threshold={pullRefresh.threshold} />}
          {view.kind === 'home' && (
            <ErrorBoundary fallback={null}><OnboardingChecklist onNavigate={(target: OnboardingTarget) =>
              target === 'security' ? void go({ kind: 'more', tab: 'security' })
                : target === 'escrow_game' ? void go({ kind: 'escrowGame' })
                : goFreelance({ tab: target === 'freelance:jobs' ? 'jobs' : 'mine' })} /></ErrorBoundary>
          )}
          {view.kind === 'home' && <ErrorBoundary fallback={null}><Suspense fallback={<ViewSkeleton label="Loading stories…" />}><StoryTray me={me} goProfile={goProfile} /></Suspense></ErrorBoundary>}
          {view.kind === 'home' && <ErrorBoundary fallback={null}><MemoriesCard me={me} reload={async () => { await loadPosts(view); await refreshSide() }} goProfile={goProfile} /></ErrorBoundary>}
          {view.kind === 'home' && <ErrorBoundary fallback={null}><Suspense fallback={null}><FunEntryCard /></Suspense></ErrorBoundary>}
          {view.kind === 'home' && newCount > 0 && (
            <button onClick={() => { setNewCount(0); void act(() => loadPosts({ kind: 'home' }), 'Could not refresh your feed') }} className="mb-4 min-h-11 w-full rounded-full bg-amber-700 py-2.5 text-sm font-bold text-white shadow-[0_1px_2px_rgb(217_119_6/0.25)]">
              ↑ {newCount} new post{newCount === 1 ? '' : 's'} — tap to refresh
            </button>
          )}
          {view.kind === 'messages' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading messages…" />}><MessagesPage me={me} initialPeer={initialPeer} onInitialPeerConsumed={consumeInitialPeer} goProfile={goProfile} onUnreadTotal={onMsgUnreadTotal} /></Suspense></ErrorBoundary>}
          {view.kind === 'people' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading people…" />}><PeoplePage me={me} openChat={(peer) => openChat(peer as User)} goProfile={goProfile} refreshSide={refreshSide} /></Suspense></ErrorBoundary>}
          {view.kind === 'events' && <EventsView me={me} />}
          {view.kind === 'marketplace' && <MarketplaceView me={me} openChat={openChat} goProfile={goProfile} />}
          {view.kind === 'freelance' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading freelance…" />}><FreelanceView me={me} target={freelanceTarget} onTargetConsumed={clearFreelanceTarget} goProfile={goProfile} openChat={(u) => openChat(u as User)} /></Suspense></ErrorBoundary>}
          {view.kind === 'wallet' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading wallet…" />}><WalletView me={me} /></Suspense></ErrorBoundary>}
          {view.kind === 'admin' && isStaff && (
            <ErrorBoundary>
              <Suspense fallback={<ViewSkeleton label="Loading master panel…" />}>
                <MasterAdminPanel me={me} legacyAdmin={(
                  <ErrorBoundary>
                    <Suspense fallback={<ViewSkeleton label="Loading classic admin…" />}>
                      <AdminDashboard headingLevel={2} /><AdminOpsDashboard />
                    </Suspense>
                  </ErrorBoundary>
                )} />
              </Suspense>
            </ErrorBoundary>
          )}
          {view.kind === 'fees' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading fees…" />}><FeesPage /></Suspense></ErrorBoundary>}
          {view.kind === 'escrowGame' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading escrow game…" />}><EscrowGame onExit={() => void go({ kind: 'home' })} /></Suspense></ErrorBoundary>}
          {view.kind === 'more' && (<>
            {view.tab === 'menu' || view.tab === '' ? (
              <MoreMenu me={me} isStaff={isStaff} staffRole={staffRole} go={go} />
            ) : (<>
              <nav aria-label="More breadcrumb" className="mb-4 flex flex-wrap items-center gap-2">
                <button onClick={() => go({ kind: 'more', tab: 'menu' })}
                  className="min-h-11 rounded-full border border-slate-200/80 bg-white px-4 py-2 text-sm font-bold text-slate-600 transition hover:bg-slate-100 active:scale-[0.98] dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800">
                  ← All categories
                </button>
                <span aria-current="page" className="min-h-11 content-center rounded-full bg-amber-700 px-4 py-2 text-sm font-bold text-white">
                  {MORE_TAB_LABELS[view.tab] ?? (view.tab.startsWith('tools') ? '🧰 Toolbox' : view.tab)}
                </span>
              </nav>
              <ErrorBoundary>
                <Suspense fallback={<ViewSkeleton label="Loading…" />}>
                  {view.tab === 'discover' && <DiscoveryHub user={me} />}
                  {view.tab === 'fun' && <FunHubPage />}
                  {view.tab === 'work' && <WorkHub user={me} />}
                  {view.tab === 'social' && <SocialHub user={me} onCreateGroup={() => { void go({ kind: 'groups' }) }} />}
                  {view.tab === 'security' && <SecurityCenter user={me} />}
                  {view.tab === 'verified' && <VerifiedBadgePage />}
                  {view.tab === 'badges' && <BadgeGalleryPage meId={me.id} isAdmin={isStaff} />}
                  {view.tab === 'about' && <AboutKudiCircle />}
                  {view.tab === 'settings' && <PlatformHub user={me} />}
                  {view.tab === 'grow' && <AutopilotHub lang={lang} isStaff={isStaff} />}
                  {view.tab.startsWith('tools') && (
                    <ExtrasHub user={me} isStaff={isStaff}
                      initialSection={view.tab.replace('tools-', '')} />
                  )}
                </Suspense>
              </ErrorBoundary>
            </>)}
          </>)}
          {view.kind === 'groups' && <GroupsView groups={groups} refresh={refreshSide} open={(g) => go({ kind: 'group', group: g })} />}
          {view.kind === 'group' && (
            <>
            <div className={`${card} mb-6`}>
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="min-w-0 break-words text-2xl font-extrabold text-slate-900 dark:text-white">{view.group.name}</h1>
                {view.group.myRole && (
                  <span className="rounded-full bg-amber-100 px-2.5 py-0.5 text-xs font-bold capitalize text-amber-800 dark:bg-amber-950 dark:text-amber-200">{view.group.myRole}</span>
                )}
                {view.group.joinApproval && (
                  <span className="rounded-full bg-slate-100 px-2.5 py-0.5 text-xs font-bold dark:bg-slate-800">Approval to join</span>
                )}
                {view.group.joinPending && (
                  <span className="rounded-full bg-red-100 px-2.5 py-0.5 text-xs font-bold text-red-700 dark:bg-red-950 dark:text-red-200">Request pending</span>
                )}
              </div>
              <p className="mt-1 break-words text-sm">{view.group.description}</p>
              <p className="mt-2 text-xs text-slate-500">{view.group.members} members · created by {view.group.owner}</p>
              {view.group.myRole !== 'owner' && (
                <button className={`${view.group.joined || view.group.joinPending ? chip : btn} mt-3`}
                  onClick={() => void act(async () => {
                    const res = await api<{ status?: string }>(
                      `/api/groups/${view.group.id}/${view.group.joined || view.group.joinPending ? 'leave' : 'join'}`,
                      { method: 'POST' })
                    if (res.status === 'pending') toast('Join request sent — a moderator will review it', 'success')
                    const g = await api<Group>(`/api/groups/${view.group.id}`)
                    setView({ kind: 'group', group: g })
                    await refreshSide(); await loadPosts({ kind: 'group', group: g })
                  }, 'Could not update group membership')}>
                  {view.group.joined ? 'Leave group' : view.group.joinPending ? 'Cancel request' : view.group.joinApproval ? 'Request to join' : 'Join group'}
                </button>
              )}
            </div>
            <GroupManagePanel group={view.group} me={me}
              onChanged={async () => {
                const g = await api<Group>(`/api/groups/${view.group.id}`)
                setView({ kind: 'group', group: g })
                await refreshSide(); await loadPosts({ kind: 'group', group: g })
              }}
              onDeleted={async () => { await refreshSide(); await go({ kind: 'groups' }) }} />
            </>
          )}
          {view.kind === 'profile' && (
            <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading profile…" />}>
            <ProfilePage me={me} userId={view.userId} username={view.username}
              postsContent={<>{composerNode}{postSection}</>}
              manageContent={manageContent}
              openChat={(peer) => openChat(peer as User)}
              refreshSide={refreshSide} goProfile={goProfile}
              goFreelance={() => goFreelance()}
              onResolved={onProfileResolved} onMeUpdated={mergeMe} />
            </Suspense></ErrorBoundary>
          )}
          {view.kind === 'profileSettings' && (
            <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading profile settings…" />}>
              <ProfileSettingsPage me={me} onMeUpdated={mergeMe}
                onViewProfile={() => goProfile(me.id)}
                onOpenSecurity={() => void go({ kind: 'more', tab: 'security' })}
                onOpenNotifications={() => void go({ kind: 'more', tab: 'settings' })}
                onLogout={doLogout} />
            </Suspense></ErrorBoundary>
          )}
          {view.kind === 'saved' && <h1 className="mb-6 text-2xl font-extrabold text-slate-900 dark:text-white">Saved posts</h1>}
          {view.kind === 'search' && <SearchView q={view.q} posts={posts} goProfile={goProfile} />}

          {view.kind !== 'profile' && <>{composerNode}{postSection}</>}
        </section>

        <aside aria-label="People and shoutbox" className={`min-w-0 space-y-4 ${view.kind === 'messages' ? 'hidden' : ''}`}>
          <section className={card}>
            <div className="flex items-center justify-between gap-2">
              <h2 className="font-extrabold text-slate-900 dark:text-white">People</h2>
              <button onClick={() => go({ kind: 'people' })}
                className="-my-2 inline-flex min-h-11 shrink-0 items-center rounded-full px-2 text-sm font-bold text-amber-700 transition hover:bg-amber-50 hover:text-amber-800 dark:text-amber-300 dark:hover:bg-amber-950 dark:hover:text-amber-200">
                Find people →
              </button>
            </div>
            {people.length === 0 && (
              <div className="mt-3">
                <p className="text-sm text-slate-500">No other members yet — your circle starts with one invite.</p>
                <button className={`${btn} mt-3`} onClick={() => goProfile(me.id)}>🎁 Invite friends & earn ₦500</button>
              </div>
            )}
            <ul className="mt-3 space-y-3">
              {people.map((person) => (
                <li key={person.id} className="flex items-center gap-3">
                  <button className="kc-compact -m-1.5 shrink-0 rounded-full p-1.5" aria-label={`View ${person.name}'s profile`} onClick={() => goProfile(person.id)}><Avatar user={person} size="h-9 w-9" /></button>
                  <span className="min-w-0 flex-1">
                    <button onClick={() => goProfile(person.id)} className="block truncate font-semibold text-slate-900 dark:text-white">{person.name}</button>
                    <span className="block truncate text-xs text-slate-500">@{person.username}{person.status ? ` · ${person.status}` : ''}{person.online ? ' · online' : ''}</span>
                  </span>
                  <button onClick={() => openChat(person)} aria-label={`Message ${person.name}`} className="min-h-9 shrink-0 rounded-full bg-slate-100/80 px-3.5 py-1.5 text-xs font-semibold text-slate-700 transition hover:bg-amber-50 hover:text-amber-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-amber-950 dark:hover:text-amber-200">Message</button>
                </li>
              ))}
            </ul>
          </section>

          <Shoutbox shouts={shouts} refresh={refreshSide} goProfile={goProfile} />
          <p className="px-1 text-xs leading-relaxed text-slate-500 dark:text-slate-400">
            <a href="https://mercurealtechsolutions.gt.tc" target="_blank" rel="noreferrer"
              className="font-bold text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">
              KudiCircle by MercuReal Tech Solutions
            </a>
            {' '}· © {new Date().getFullYear()} · Payments via Paystack escrow · <a href="/verify" className="font-bold text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">🔎 Verify a transaction</a>
          </p>

        </aside>
      </main>
      <MobileNav view={view} meId={me.id} meUsername={me.username} go={go} msgUnread={msgUnread} />
      <ErrorBoundary fallback={null}><Suspense fallback={null}><IncomingCalls lang={lang} /></Suspense></ErrorBoundary>
    </div>
  )
}

// --- More, reorganised into smart categories (16 Dec 2026) ---
// Related things sit together: Profile (profile, security, settings,
// master panel, badges, README), Work, Money, Social, Discover, Fun
// and Admin (staff only). Search filters every entry, ⭐ pins and
// recents are kept on-device, and categories collapse. Every entry is
// a big tap target and keeps the existing tap-navigation (go/href).

const MORE_TAB_LABELS: Record<string, string> = {
  discover: '🧭 Discover', fun: '🎡 Fun', work: '💼 Work hub', social: '👥 Social hub',
  security: '🔐 Security', verified: '✓ Verified badge', badges: '🏅 Badges',
  about: 'ℹ️ About KudiCircle', settings: '⚙️ Settings', grow: '🚀 Grow & trust',
  'tools-profile': '🧰 Toolbox · Profile', 'tools-work': '🧰 Toolbox · Work',
  'tools-money': '🧰 Toolbox · Money', 'tools-social': '🧰 Toolbox · Social',
  'tools-discover': '🧰 Toolbox · Discover', 'tools-fun': '🧰 Toolbox · Fun',
  'tools-admin': '🧰 Toolbox · Admin',
}

type MoreItem = {
  id: string; icon: string; label: string; desc: string; keywords: string
  target?: View; href?: string; staffOnly?: boolean
}
type MoreCategory = { key: string; icon: string; title: string; desc: string; items: MoreItem[] }

function moreCategories(me: User, isStaff: boolean, staffRole: string | null): MoreCategory[] {
  const profile: View = { kind: 'profile', userId: me.id, username: me.username }
  const cats: MoreCategory[] = [
    {
      key: 'profile', icon: '👤', title: 'Profile & account',
      desc: 'You, your badges, security and settings',
      items: [
        { id: 'my-profile', icon: '👤', label: 'My profile', desc: 'Posts, about, referrals & manage', keywords: 'me account page wall', target: profile },
        { id: 'profile-settings', icon: '⚙️', label: 'Profile settings', desc: 'Photo, name, bio, privacy, language, log out', keywords: 'edit profile avatar cover username headline bio privacy sign out logout account', target: { kind: 'profileSettings' } },
        { id: 'readme', icon: '📄', label: 'Profile README', desc: 'Edit the README on your profile', keywords: 'markdown about bio', target: profile },
        { id: 'badges', icon: '🏅', label: 'Badges', desc: 'Your badges & the full gallery', keywords: 'achievements awards founder', target: { kind: 'more', tab: 'badges' } },
        { id: 'verified', icon: '✓', label: 'Verified badge', desc: 'How verification works', keywords: 'trust identity check', target: { kind: 'more', tab: 'verified' } },
        { id: 'security', icon: '🔐', label: 'Security', desc: 'Password, 2FA, passkeys, sessions', keywords: 'password totp login safety telegram', target: { kind: 'more', tab: 'security' } },
        { id: 'settings', icon: '⚙️', label: 'Settings', desc: 'Theme, language, notifications, privacy', keywords: 'dark mode hausa preferences', target: { kind: 'more', tab: 'settings' } },
        { id: 'tools-profile', icon: '🧰', label: 'Profile tools', desc: 'Bio builder, share links, passphrase', keywords: 'bio headline username password', target: { kind: 'more', tab: 'tools-profile' } },
        ...(isStaff ? [{
          id: 'master-panel', icon: '🛡️', label: staffRole === 'master' ? 'Master panel' : 'Staff panel',
          desc: 'Users, badges, content, money, site', keywords: 'admin master moderation',
          target: { kind: 'admin' } as View,
        }] : []),
      ],
    },
    {
      key: 'work', icon: '💼', title: 'Work',
      desc: 'Jobs, services, contracts and selling',
      items: [
        { id: 'freelance', icon: '💼', label: 'Freelance', desc: 'Jobs, services, proposals, contracts', keywords: 'hire gig escrow apply', target: { kind: 'freelance' } },
        { id: 'work-hub', icon: '🛠️', label: 'Work hub', desc: 'Your work dashboard & tools', keywords: 'dashboard analytics', target: { kind: 'more', tab: 'work' } },
        { id: 'marketplace', icon: '🛍️', label: 'Marketplace', desc: 'Buy and sell listings', keywords: 'shop sell buy market', target: { kind: 'marketplace' } },
        { id: 'grow', icon: '🚀', label: 'Grow & trust', desc: 'Invite friends, job alerts, business verification, testimonials', keywords: 'invite whatsapp contacts digest alerts verify business testimonials portfolio calls', target: { kind: 'more', tab: 'grow' } },
        { id: 'escrow-game', icon: '🎮', label: 'Escrow game', desc: 'Learn escrow by playing — demo money, EN/HA', keywords: 'escrow game learn help play graduate badge demo', target: { kind: 'escrowGame' } },
        { id: 'tools-work', icon: '🧰', label: 'Work tools', desc: 'Tasks, proposals, rates, invoices', keywords: 'todo proposal rate invoice brief checklist', target: { kind: 'more', tab: 'tools-work' } },
      ],
    },
    {
      key: 'money', icon: '👛', title: 'Money',
      desc: 'Wallet, live Paystack escrow and fees',
      items: [
        { id: 'wallet', icon: '👛', label: 'Wallet', desc: 'Balance, escrow, history ', keywords: 'balance cash out deposit', target: { kind: 'wallet' } },
        { id: 'verify', icon: '🔎', label: 'Verify transaction', desc: 'Check a KC-TXN reference publicly', keywords: 'receipt proof txn invoice qr', href: '/verify' },
        { id: 'fees', icon: '🧾', label: 'Fees', desc: 'What KudiCircle charges, clearly', keywords: 'commission charges pricing', target: { kind: 'fees' } },
        { id: 'referrals', icon: '🎁', label: 'Referrals', desc: 'Invite friends, earn ₦500 credit', keywords: 'invite bonus earn', target: profile },
        { id: 'tools-money', icon: '🧰', label: 'Money tools', desc: 'Fee, savings, budget calculators', keywords: 'calculator escrow savings budget loan', target: { kind: 'more', tab: 'tools-money' } },
      ],
    },
    {
      key: 'social', icon: '👥', title: 'Social',
      desc: 'People, groups, messages and events',
      items: [
        { id: 'people', icon: '🧑‍🤝‍🧑', label: 'Find people', desc: 'Discover members to follow & friend', keywords: 'friends follow members', target: { kind: 'people' } },
        { id: 'groups', icon: '👥', label: 'Groups', desc: 'Your communities', keywords: 'community join', target: { kind: 'groups' } },
        { id: 'messages', icon: '💬', label: 'Messages', desc: 'Private chats', keywords: 'chat dm inbox', target: { kind: 'messages' } },
        { id: 'events', icon: '🎉', label: 'Events', desc: 'Meetups and RSVPs', keywords: 'meetup party rsvp', target: { kind: 'events' } },
        { id: 'social-hub', icon: '🌐', label: 'Social hub', desc: 'Hashtags, bookmarks & more', keywords: 'trending saved drafts', target: { kind: 'more', tab: 'social' } },
        { id: 'saved', icon: '🔖', label: 'Saved posts', desc: 'Posts you bookmarked', keywords: 'bookmarks reading', target: { kind: 'saved' } },
        { id: 'tools-social', icon: '🧰', label: 'Social tools', desc: 'Captions, shoutouts, invites, polls', keywords: 'caption hashtag icebreaker', target: { kind: 'more', tab: 'tools-social' } },
      ],
    },
    {
      key: 'discover', icon: '🧭', title: 'Discover',
      desc: 'Explore KudiCircle and useful tools',
      items: [
        { id: 'discover-hub', icon: '🧭', label: 'Discover hub', desc: 'People, skills & trending', keywords: 'explore search recommendations', target: { kind: 'more', tab: 'discover' } },
        { id: 'tools-discover', icon: '🧰', label: 'Notes, links & tools', desc: 'Private notes, reading list, text tools', keywords: 'notes tasks links timezone units colour', target: { kind: 'more', tab: 'tools-discover' } },
        { id: 'about', icon: 'ℹ️', label: 'About KudiCircle', desc: 'Who builds it,  note', keywords: 'mercureal founder info', target: { kind: 'more', tab: 'about' } },
      ],
    },
    {
      key: 'fun', icon: '🎡', title: 'Fun',
      desc: 'Streaks, quiz, wheel and little joys',
      items: [
        { id: 'fun-hub', icon: '🎡', label: 'Fun hub', desc: 'Check-in, quiz, wheel, leaderboard', keywords: 'points streak game rewards', target: { kind: 'more', tab: 'fun' } },
        { id: 'feed', icon: '🏠', label: 'Feed & stories', desc: 'Back to your home feed', keywords: 'home posts stories', target: { kind: 'home' } },
        { id: 'tools-fun', icon: '🧰', label: 'Fun tools', desc: 'Hausa phrase, pomodoro, dice, picker', keywords: 'hausa proverb breathing timer game', target: { kind: 'more', tab: 'tools-fun' } },
      ],
    },
  ]
  if (isStaff) {
    cats.push({
      key: 'admin', icon: '🛡️', title: 'Admin',
      desc: 'Staff only — moderation and site controls',
      items: [
        { id: 'admin-panel', icon: '🛡️', label: staffRole === 'master' ? 'Master panel' : 'Staff panel', desc: 'Users, escrow, badges, audit, maintenance', keywords: 'admin master moderation escrow', target: { kind: 'admin' } },
        { id: 'admin-fees', icon: '🧾', label: 'Fees', desc: 'Fee schedule & settings', keywords: 'commission charges', target: { kind: 'fees' } },
        { id: 'admin-verify', icon: '🔎', label: 'Verify transaction', desc: 'Public transaction check', keywords: 'txn receipt', href: '/verify' },
        { id: 'tools-admin', icon: '🧰', label: 'Admin tools', desc: 'Announcement & reply templates', keywords: 'announcement moderation templates', target: { kind: 'more', tab: 'tools-admin' } },
      ],
    })
  }
  return cats
}

function loadMoreList(key: string): string[] {
  try {
    const raw = window.localStorage.getItem(key)
    const parsed = raw ? JSON.parse(raw) as unknown : []
    return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
  } catch { return [] }
}
function saveMoreList(key: string, value: string[]) {
  try { window.localStorage.setItem(key, JSON.stringify(value.slice(0, 24))) } catch { /* private mode */ }
}

function MoreMenu({ me, isStaff, staffRole, go }: {
  me: User; isStaff: boolean; staffRole: string | null; go: (v: View) => Promise<void>
}) {
  const [query, setQuery] = useState('')
  const [pins, setPins] = useState<string[]>(() => loadMoreList('kc:morePins'))
  const [recents, setRecents] = useState<string[]>(() => loadMoreList('kc:moreRecents'))
  const [collapsed, setCollapsed] = useState<string[]>(() => loadMoreList('kc:moreCollapsed'))
  const categories = moreCategories(me, isStaff, staffRole)
  const allItems = categories.flatMap((c) => c.items)
  const byId = new Map(allItems.map((i) => [i.id, i]))
  const q = query.trim().toLowerCase()
  const matches = (cat: MoreCategory, item: MoreItem) =>
    !q || `${cat.title} ${item.label} ${item.desc} ${item.keywords}`.toLowerCase().includes(q)

  const open = (item: MoreItem) => {
    const next = [item.id, ...recents.filter((id) => id !== item.id)].slice(0, 6)
    setRecents(next)
    saveMoreList('kc:moreRecents', next)
    if (item.target) void go(item.target)
  }
  const togglePin = (item: MoreItem) => {
    const next = pins.includes(item.id) ? pins.filter((id) => id !== item.id) : [item.id, ...pins]
    setPins(next)
    saveMoreList('kc:morePins', next)
  }
  const toggleCategory = (key: string) => {
    const next = collapsed.includes(key) ? collapsed.filter((k) => k !== key) : [...collapsed, key]
    setCollapsed(next)
    saveMoreList('kc:moreCollapsed', next)
  }

  const renderItem = (item: MoreItem) => {
    const pinned = pins.includes(item.id)
    const inner = (
      <>
        <span aria-hidden="true" className="grid h-10 w-10 shrink-0 place-items-center rounded-2xl bg-amber-50 text-lg dark:bg-amber-950">{item.icon}</span>
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-extrabold text-slate-900 dark:text-white">{item.label}</span>
          <span className="block truncate text-xs text-slate-500">{item.desc}</span>
        </span>
        <span aria-hidden="true" className="shrink-0 font-bold text-slate-400">›</span>
      </>
    )
    const cls = 'flex min-h-14 min-w-0 flex-1 items-center gap-3 rounded-3xl px-3 py-2.5 text-left transition hover:bg-slate-50 active:scale-[0.99] dark:hover:bg-slate-800/70'
    return (
      <li key={item.id} className="flex items-stretch gap-1">
        {item.href ? (
          <a href={item.href} className={cls} onClick={() => open(item)}>{inner}</a>
        ) : (
          <button type="button" className={cls}
            {...(item.target ? prefetchProps(item.target) : {})}
            onClick={() => open(item)}>{inner}</button>
        )}
        <button type="button" onClick={() => togglePin(item)}
          aria-label={`${pinned ? 'Unpin' : 'Pin'} ${item.label}`}
          aria-pressed={pinned} title={pinned ? 'Unpin' : 'Pin to top'}
          className="grid w-11 shrink-0 place-items-center rounded-3xl text-base transition hover:bg-slate-50 active:scale-95 dark:hover:bg-slate-800/70">
          <span aria-hidden="true" className={pinned ? '' : 'opacity-30 grayscale'}>⭐</span>
        </button>
      </li>
    )
  }

  const pinnedItems = pins.map((id) => byId.get(id)).filter((i): i is MoreItem => !!i)
  const recentItems = recents.map((id) => byId.get(id)).filter((i): i is MoreItem => !!i && !pins.includes(i.id))
  const visibleCats = categories
    .map((cat) => ({ cat, items: cat.items.filter((item) => matches(cat, item)) }))
    .filter(({ items }) => items.length > 0)

  return (
    <div className="space-y-4">
      <div className={card}>
        <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">✦ More</h1>
        <p className="mt-1 text-sm text-slate-500">
          Everything, grouped by what it is for. ⭐ pins a shortcut to the top.
        </p>
        <div className="relative mt-3">
          <span aria-hidden="true" className="pointer-events-none absolute left-3.5 top-1/2 -translate-y-1/2 text-sm">🔍</span>
          <input type="search" value={query} onChange={(e) => setQuery(e.target.value)}
            placeholder="Search sections — try “badges”, “fees”, “notes”…"
            aria-label="Search More sections"
            className="min-h-11 w-full rounded-full border border-transparent bg-slate-100/80 py-2 pl-10 pr-4 text-base outline-none transition placeholder:text-slate-500 focus:border-amber-500 focus:bg-white focus:ring-4 focus:ring-amber-500/10 sm:text-sm dark:bg-slate-800 dark:focus:bg-slate-900" />
        </div>
      </div>

      {!q && pinnedItems.length > 0 && (
        <section className={card} aria-label="Pinned shortcuts">
          <h2 className="font-extrabold text-slate-900 dark:text-white">⭐ Pinned</h2>
          <ul className="mt-2 grid gap-1 sm:grid-cols-2">{pinnedItems.map(renderItem)}</ul>
        </section>
      )}
      {!q && recentItems.length > 0 && (
        <section className={card} aria-label="Recently used">
          <h2 className="font-extrabold text-slate-900 dark:text-white">🕐 Recently used</h2>
          <ul className="mt-2 grid gap-1 sm:grid-cols-2">{recentItems.map(renderItem)}</ul>
        </section>
      )}

      {visibleCats.length === 0 && (
        <div className={card}>
          <p className="text-sm text-slate-500">
            Nothing matches “{query}”. Try “wallet”, “groups”, “security” or “fun”.
          </p>
        </div>
      )}
      {visibleCats.map(({ cat, items }) => {
        const isCollapsed = !q && collapsed.includes(cat.key)
        return (
          <section key={cat.key} className={card} aria-label={cat.title}>
            <button type="button" onClick={() => toggleCategory(cat.key)}
              aria-expanded={!isCollapsed}
              className="flex min-h-11 w-full items-center gap-3 text-left">
              <span aria-hidden="true" className="grid h-10 w-10 shrink-0 place-items-center rounded-2xl bg-amber-100 text-lg dark:bg-amber-950">{cat.icon}</span>
              <span className="min-w-0 flex-1">
                <span className="block font-extrabold text-slate-900 dark:text-white">{cat.title}</span>
                <span className="block truncate text-xs text-slate-500">{cat.desc}</span>
              </span>
              <span aria-hidden="true" className="shrink-0 text-slate-400">{isCollapsed ? '▸' : '▾'}</span>
            </button>
            {!isCollapsed && (
              <ul className="mt-2 grid gap-1 sm:grid-cols-2">{items.map(renderItem)}</ul>
            )}
          </section>
        )
      })}
    </div>
  )
}

function AboutKudiCircle() {
  return (
    <div className={card}>
      <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">About KudiCircle</h1>
      <p className="mt-3 text-sm leading-relaxed">
        KudiCircle brings your social circle and your hustle together: post, join
        groups and message friends, hire freelancers or sell services, and pay
        through a wallet with escrow — in English or Hausa.
      </p>
      <h2 className="mt-6 text-base font-extrabold text-slate-900 dark:text-white">Who builds it</h2>
      <p className="mt-2 text-sm leading-relaxed">
        KudiCircle is built by{' '}
        <a href="https://mercurealtechsolutions.gt.tc" target="_blank" rel="noreferrer"
          className="font-bold text-amber-700 underline-offset-2 hover:underline dark:text-amber-400">
          MercuReal Tech Solutions
        </a>
        , founded by Ahmad Nasir Sadiq in Kano, Nigeria. MercuReal builds landing
        pages, web apps and AI tools for startups.
      </p>
      <h2 className="mt-6 text-base font-extrabold text-slate-900 dark:text-white">Privacy &amp; analytics</h2>
      <p className="mt-2 text-sm leading-relaxed">
        We count page visits and activity in aggregate to understand what
        people use — page name, coarse country/region/city and timezone
       only. We never store your IP address in analytics, never track
        precise location, and never sell your data. Analytics records are
        deleted after 180 days.
      </p>
      <p className="mt-4 text-sm leading-relaxed">
        Contract escrow payments are processed through Paystack. Kudi Credit is a platform credit for use on KudiCircle.
      </p>
      <p className="mt-6 border-t border-slate-200 pt-4 text-xs text-slate-500 dark:border-slate-800 dark:text-slate-400">
        © {new Date().getFullYear()} MercuReal Tech Solutions
      </p>
    </div>
  )
}

function MobileNav({ view, meId, meUsername, go, msgUnread }: { view: View; meId: number; meUsername: string; go: (v: View) => Promise<void>; msgUnread: number }) {
  const { t } = useI18n()
  const items: { label: string; icon: string; target: View; active: boolean; badge?: number }[] = [
    { label: t('nav.feed'), icon: '🏠', target: { kind: 'home' }, active: view.kind === 'home' },
    { label: t('nav.chats'), icon: '💬', target: { kind: 'messages' }, active: view.kind === 'messages', badge: msgUnread },
    { label: t('nav.jobs'), icon: '💼', target: { kind: 'freelance' }, active: view.kind === 'freelance' },
    { label: t('nav.wallet'), icon: '👛', target: { kind: 'wallet' }, active: view.kind === 'wallet' },
    { label: t('nav.market'), icon: '🛍️', target: { kind: 'marketplace' }, active: view.kind === 'marketplace' },
    { label: t('nav.more'), icon: '✦', target: { kind: 'more', tab: 'menu' }, active: view.kind === 'more' || view.kind === 'people' || view.kind === 'admin' },
    { label: t('nav.profile'), icon: '👤', target: { kind: 'profile', userId: meId, username: meUsername }, active: view.kind === 'profileSettings' || (view.kind === 'profile' && (view.userId === meId || view.username === meUsername.toLowerCase())) },
  ]
  return (
    <nav aria-label="Mobile" className="fixed inset-x-0 bottom-0 z-30 border-t border-slate-200/70 bg-white/92 pb-[env(safe-area-inset-bottom)] backdrop-blur-md md:hidden dark:border-slate-800 dark:bg-slate-950/92">
      <ul className="mx-auto grid max-w-full grid-cols-7 sm:max-w-lg">
        {items.map((item) => (
          <li key={item.label}>
            <button
              onClick={() => go(item.target)}
              {...prefetchProps(item.target)}
              aria-label={item.badge ? `${item.label}, ${item.badge} unread` : item.label}
              aria-current={item.active ? 'page' : undefined}
              className={`flex min-h-14 w-full min-w-0 flex-col items-center justify-center gap-0.5 px-0.5 py-1.5 text-[10px] font-semibold transition min-[360px]:px-1 min-[360px]:text-[11px] ${item.active ? 'text-amber-700 dark:text-amber-300' : 'text-slate-500 dark:text-slate-400'}`}
            >
              <span aria-hidden="true" className={`relative grid h-7 w-10 max-w-full place-items-center rounded-full text-base leading-none transition min-[360px]:w-11 ${item.active ? 'bg-amber-50 ring-1 ring-inset ring-amber-200/70 dark:bg-amber-950 dark:ring-amber-900' : ''}`}>{item.icon}
                {!!item.badge && item.badge > 0 && (
                  <span className="absolute -right-0.5 -top-1 grid h-5 min-w-5 place-items-center rounded-full bg-red-500 px-1 text-[11px] font-bold text-white">{item.badge > 99 ? '99+' : item.badge}</span>
                )}
              </span>
              <span className="w-full truncate text-center">{item.label}</span>
            </button>
          </li>
        ))}
      </ul>
    </nav>
  )
}

function focusComposer() {
  const el = document.querySelector<HTMLTextAreaElement>('[aria-label="Share something"]')
  el?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  el?.focus()
}

function Composer({ me, groupId, onPosted }: { me: User; groupId: number; onPosted: () => Promise<void> }) {
  const [draft, setDraft] = useState('')
  const [title, setTitle] = useState('')
  const [note, setNote] = useState(false)
  const [imageUrl, setImageUrl] = useState('')
  const [video, setVideo] = useState<VideoRef>({ videoUrl: '', videoPosterUrl: '' })
  const [audience, setAudience] = useState('public')
  const [pollOn, setPollOn] = useState(false)
  const [pollOptions, setPollOptions] = useState(['', ''])
  const [busy, setBusy] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)
  async function post() {
    const payload = { body: draft, title, type: note ? 'note' : 'post', imageUrl, videoUrl: video.videoUrl, videoPosterUrl: video.videoPosterUrl, groupId, audience, pollOptions: pollOn ? pollOptions.filter((o) => o.trim()) : [] }
    const clear = () => { setDraft(''); setTitle(''); setImageUrl(''); setVideo({ videoUrl: '', videoPosterUrl: '' }); setNote(false); setPollOn(false); setPollOptions(['', '']) }
    if (!navigator.onLine) {
      if (enqueueOutbox('post', '/api/posts', payload, note ? 'Note' : 'Post')) {
        clear(); toast('You are offline — your post is queued and will send automatically', 'info')
      }
      return
    }
    setBusy(true)
    try {
      await api('/api/posts', { method: 'POST', body: JSON.stringify(payload) })
      clear(); toast(note ? 'Note published' : 'Post published', 'success')
      await onPosted()
    } catch (e) {
      if (isNetworkError(e) && enqueueOutbox('post', '/api/posts', payload, note ? 'Note' : 'Post')) {
        clear(); toast('Connection dropped — your post is queued and will send automatically', 'info')
      } else toast(e instanceof Error ? e.message : 'Could not post', 'error')
    } finally { setBusy(false) }
  }
  return (
    <div className={`${card} mb-4`}>
      {note && <input aria-label="Note title" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Note title" className={`${input} mb-3`} />}
      <textarea aria-label="Share something" value={draft} onChange={(e) => setDraft(e.target.value)} rows={note ? 6 : 3}
        placeholder={note ? 'Write your note…' : `What's on your mind, ${me.name.split(' ')[0]}?`}
        className="w-full resize-none rounded-2xl border border-slate-300 p-4 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
      {imageUrl && <img src={imageUrl} {...responsiveImg(imageUrl)} alt="Attached photo preview" loading="lazy" decoding="async" className="mt-3 aspect-[16/10] max-h-64 w-full rounded-2xl object-cover" />}
      {video.videoUrl && <VideoPlayer src={video.videoUrl} poster={video.videoPosterUrl} label="Attached video preview" className="mt-3" />}
      {pollOn && (
        <div className="mt-3 space-y-2">
          {pollOptions.map((opt, i) => (
            <input key={i} aria-label={`Poll option ${i + 1}`} value={opt}
              onChange={(e) => setPollOptions(pollOptions.map((o, j) => j === i ? e.target.value : o))}
              placeholder={`Option ${i + 1}`} className={input} />
          ))}
          {pollOptions.length < 6 && <button onClick={() => setPollOptions([...pollOptions, ''])} className="text-xs font-semibold text-amber-700">+ Add option</button>}
        </div>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
          onChange={async (e) => { const f = e.target.files?.[0]; if (f) { try { setImageUrl(await upload(f)) } catch (err) { toast(err instanceof Error ? err.message : 'Upload failed', 'error') } } }} />
        <button onClick={() => fileRef.current?.click()} className={chip}>📷 Photo</button>
        <VideoPicker value={video} onChange={setVideo} />
        <button onClick={() => setNote(!note)} className={`${chip} ${note ? 'bg-amber-700 text-white' : ''}`}>📝 Note</button>
        <button onClick={() => setPollOn(!pollOn)} className={`${chip} ${pollOn ? 'bg-amber-700 text-white' : ''}`}>📊 Poll</button>
        <select aria-label="Audience" value={audience} onChange={(e) => setAudience(e.target.value)} className="rounded-full bg-slate-100 px-3 py-1.5 text-sm font-semibold dark:bg-slate-800">
          <option value="public">🌍 Public</option>
          <option value="friends">👥 Friends</option>
          <option value="only_me">🔒 Only me</option>
        </select>
        {imageUrl && <button onClick={() => setImageUrl('')} className="text-xs font-semibold text-red-600">Remove photo</button>}
        <button onClick={post} disabled={busy || (!draft.trim() && !imageUrl && !video.videoUrl) || (note && !title.trim()) || (pollOn && pollOptions.filter((o) => o.trim()).length < 2)} className={`${btn} ml-auto`}>{note ? 'Publish note' : 'Post'}</button>
      </div>
    </div>
  )
}

const REACTIONS: [string, string][] = [['like', '👍'], ['love', '❤️'], ['haha', '😆'], ['wow', '😮'], ['sad', '😢'], ['angry', '😠']]
const AUDIENCE_LABEL: Record<string, string> = { public: '🌍 Public', friends: '👥 Friends', only_me: '🔒 Only me' }

function PostList({ me, posts, reload, goProfile, empty, listKey = '', groupContext }: { me: User; posts: Post[]; reload: () => Promise<void>; goProfile: (id: number) => void; empty?: ReactNode; listKey?: string; groupContext?: { groupId: number; myRole: string } }) {
  const [openComments, setOpenComments] = useState<number | null>(null)
  const [comments, setComments] = useState<Comment[]>([])
  const [commentDraft, setCommentDraft] = useState('')
  const [replyTo, setReplyTo] = useState<Comment | null>(null)
  const [pickerFor, setPickerFor] = useState<number | null>(null)
  // Reaction picker closes on any outside tap / Escape (backdrop close
  // without a fixed overlay, which transformed cards would mis-anchor).
  useEffect(() => {
    if (pickerFor === null) return
    const onPointer = (e: PointerEvent) => {
      if (!(e.target as HTMLElement | null)?.closest('[data-reaction-picker]')) setPickerFor(null)
    }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setPickerFor(null) }
    document.addEventListener('pointerdown', onPointer)
    document.addEventListener('keydown', onKey)
    return () => { document.removeEventListener('pointerdown', onPointer); document.removeEventListener('keydown', onKey) }
  }, [pickerFor])
  const [shareFor, setShareFor] = useState<number | null>(null)
  const [shareDraft, setShareDraft] = useState('')
  const [editFor, setEditFor] = useState<Post | null>(null)
  // Optimistic overrides (item 5): applied instantly, cleared once the
  // server round-trip + reload confirms, rolled back on error.
  const [overrides, setOverrides] = useState<Record<number, Partial<Post>>>({})
  const merged = posts.map((p) => (overrides[p.id] ? { ...p, ...overrides[p.id] } : p))
  const { visible, hasMore, showMore, sentinelRef } = useInfiniteList(merged, 15, listKey)
  const clearOverride = (id: number) =>
    setOverrides((prev) => { const next = { ...prev }; delete next[id]; return next })

  async function react(p: Post, kind: string) {
    const reactions = { ...p.reactions }
    if (p.myReaction) reactions[p.myReaction] = Math.max(0, (reactions[p.myReaction] ?? 1) - 1)
    const myReaction = p.myReaction === kind ? '' : kind
    if (myReaction) reactions[kind] = (reactions[kind] ?? 0) + 1
    setOverrides((prev) => ({ ...prev, [p.id]: { ...prev[p.id], reactions, myReaction } }))
    setPickerFor(null)
    try {
      await api(`/api/posts/${p.id}/react`, { method: 'POST', body: JSON.stringify({ kind }) })
      await reload(); clearOverride(p.id)
    } catch (e) {
      clearOverride(p.id) // rollback
      toast(e instanceof Error ? e.message : 'Could not react', 'error')
    }
  }

  async function toggleSave(p: Post) {
    setOverrides((prev) => ({ ...prev, [p.id]: { ...prev[p.id], saved: !p.saved } }))
    try {
      await api(`/api/posts/${p.id}/save`, { method: 'POST' })
      await reload(); clearOverride(p.id)
    } catch (e) {
      clearOverride(p.id) // rollback
      toast(e instanceof Error ? e.message : 'Could not save post', 'error')
    }
  }

  // Queued comment flushed: refresh the open thread's comments.
  useEffect(() => {
    const onFlushed = () => {
      if (openComments !== null) {
        void api<Comment[]>(`/api/posts/${openComments}/comments`).then(setComments).catch(() => {})
      }
    }
    window.addEventListener(OUTBOX_FLUSHED_EVENT, onFlushed)
    return () => window.removeEventListener(OUTBOX_FLUSHED_EVENT, onFlushed)
  }, [openComments])

  async function toggleComments(postId: number) {
    if (openComments === postId) { setOpenComments(null); return }
    setOpenComments(postId); setReplyTo(null)
    await act(async () => {
      setComments(await api<Comment[]>(`/api/posts/${postId}/comments`))
    }, 'Could not load comments')
  }
  async function sendComment(postId: number) {
    const body = commentDraft.trim()
    if (!body) return
    const parentId = replyTo?.id ?? 0
    // Optimistic comment (item 5): shows instantly; queued offline,
    // rolled back (draft restored) on a server refusal.
    const temp: Comment = {
      id: -Date.now(), authorId: me.id, author: me.name, authorAvatar: me.avatarUrl,
      username: me.username, parentId, body, createdAt: 'now',
    }
    setComments((prev) => [...prev, temp])
    setCommentDraft(''); setReplyTo(null)
    const payload = { body, parentId }
    if (!navigator.onLine) {
      if (enqueueOutbox('comment', `/api/posts/${postId}/comments`, payload, 'Comment')) {
        setComments((prev) => prev.map((c) => (c.id === temp.id ? { ...c, queued: true } : c)))
        toast('You are offline — your comment is queued', 'info')
      }
      return
    }
    try {
      await api(`/api/posts/${postId}/comments`, { method: 'POST', body: JSON.stringify(payload) })
      setComments(await api<Comment[]>(`/api/posts/${postId}/comments`))
      await reload()
    } catch (e) {
      if (isNetworkError(e) && enqueueOutbox('comment', `/api/posts/${postId}/comments`, payload, 'Comment')) {
        setComments((prev) => prev.map((c) => (c.id === temp.id ? { ...c, queued: true } : c)))
        toast('Connection dropped — your comment is queued', 'info')
      } else {
        setComments((prev) => prev.filter((c) => c.id !== temp.id)) // rollback
        setCommentDraft(body)
        toast(e instanceof Error ? e.message : 'Could not post comment', 'error')
      }
    }
  }
  if (posts.length === 0) return <>{empty ?? <EmptyState title="Nothing here yet." hint="Posts will appear here once there is something to show." />}</>

  const roots = comments.filter((c) => !c.parentId)
  const repliesOf = (id: number) => comments.filter((c) => c.parentId === id)

  return (
    <div className="list-stagger space-y-4">
      {visible.map((p) => {
        const totalReactions = Object.values(p.reactions ?? {}).reduce((a, b) => a + b, 0)
        const topReactions = REACTIONS.filter(([kind]) => (p.reactions?.[kind] ?? 0) > 0)
        return (
        <article key={p.id} className={`${card} list-in kc-cv`}>
          <div className="flex items-center gap-3">
            <button className="kc-compact -m-1.5 shrink-0 rounded-full p-1.5" aria-label={`View ${p.author}'s profile`} onClick={() => goProfile(p.authorId)}><Avatar user={{ name: p.author, avatarUrl: p.authorAvatar }} /></button>
            <div className="min-w-0 flex-1">
              <button onClick={() => goProfile(p.authorId)} className="font-bold text-slate-900 dark:text-white">{p.author}</button>
              <ProfileLink userId={p.authorId} username={p.authorUsername} name={p.author} className="ml-1.5 text-xs text-slate-500">@{p.authorUsername}</ProfileLink>
              <span className="ml-1.5 inline-flex align-middle"><Suspense fallback={null}><BadgeChips userId={p.authorId} max={2} /></Suspense></span>
              {p.authorStatus && <span className="ml-2 text-xs text-slate-500">· {p.authorStatus}</span>}
              <p className="text-xs text-slate-500">{p.createdAt} UTC · {AUDIENCE_LABEL[p.audience] ?? p.audience}{p.editedAt ? ' · edited' : ''}{p.groupName ? ` · in ${p.groupName}` : ''}{p.type === 'note' ? ' · note' : ''}{p.sharedPost ? ' · shared a post' : ''}</p>
            </div>
            <span className="ml-auto flex shrink-0 flex-wrap items-center justify-end gap-2 sm:gap-3">
              <ReportBlockMenu targetType="post" targetId={p.id} ownerId={p.authorId} meId={me.id} ownerName={p.author} onBlocked={() => void reload()} />
              {p.authorId === me.id && <button onClick={() => setEditFor(editFor?.id === p.id ? null : p)} className="text-xs font-semibold text-slate-500">Edit</button>}
              {groupContext && p.groupId === groupContext.groupId &&
                (groupRoleRank(groupContext.myRole) >= 2 || me.isAdmin) && (
                <button onClick={() => void act(async () => { await api(`/api/groups/${groupContext.groupId}/pinned-post`, { method: 'PUT', body: JSON.stringify({ postId: p.id }) }); await reload() }, 'Could not pin post')} className="text-xs font-semibold text-amber-700 dark:text-amber-300">📌 Pin</button>
              )}
              {groupContext && p.groupId === groupContext.groupId &&
                (p.authorId === me.id || groupRoleRank(groupContext.myRole) >= 2 || me.isAdmin) ? (
                <button onClick={() => void act(async () => { await api(`/api/groups/${groupContext.groupId}/posts/${p.id}`, { method: 'DELETE' }); await reload() }, 'Could not remove post')} className="text-xs font-semibold text-red-600">
                  {p.authorId === me.id ? 'Delete' : 'Remove post'}
                </button>
              ) : (p.authorId === me.id || me.isAdmin) && (
                <button onClick={() => void act(async () => { await api(`/api/posts/${p.id}`, { method: 'DELETE' }); await reload() }, 'Could not delete post')} className="text-xs font-semibold text-red-600">Delete</button>
              )}
            </span>
          </div>

          {editFor?.id === p.id
            ? <EditPost post={p} done={async () => { setEditFor(null); await reload() }} />
            : <>
              {p.title && <h2 className="mt-4 text-xl font-extrabold text-slate-900 dark:text-white">{p.title}</h2>}
              {p.body && <><p className="mt-3 whitespace-pre-wrap break-words leading-relaxed"><RichText text={p.body} /></p><TranslateButton text={p.body} context="post" /></>}
              {p.imageUrl && <img src={p.imageUrl} {...responsiveImg(p.imageUrl)} alt={p.title ? `Photo for ${p.title}` : `Photo shared by ${p.author}`} loading="lazy" decoding="async" className="mt-4 aspect-[16/10] max-h-[28rem] w-full rounded-2xl object-cover" />}
              {p.videoUrl && <VideoPlayer src={p.videoUrl} poster={p.videoPosterUrl} label={`Video shared by ${p.author}`} className="mt-4" />}
              {p.sharedPost && <SharedEmbed post={p.sharedPost} goProfile={goProfile} meId={me.id} />}
              {p.poll && <PollView post={p} reload={reload} />}
            </>}

          {totalReactions > 0 && (
            <p className="mt-3 text-xs text-slate-500">
              {topReactions.map(([kind, emoji]) => `${emoji} ${p.reactions[kind]}`).join('  ')}
              {p.shares > 0 && ` · ${p.shares} share${p.shares === 1 ? '' : 's'}`}
            </p>
          )}
          <div className="relative mt-3 flex flex-wrap gap-2">
            <button key={p.myReaction ?? 'none'} data-reaction-picker aria-haspopup="true" aria-expanded={pickerFor === p.id}
              aria-label={p.myReaction ? `Your reaction: ${p.myReaction}. Change reaction` : 'React to this post'}
              onClick={() => setPickerFor(pickerFor === p.id ? null : p.id)}
              className={`min-h-11 rounded-full px-4 py-1.5 text-sm font-semibold ${p.myReaction ? 'pop bg-amber-700 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>
              {p.myReaction ? `${REACTIONS.find(([k]) => k === p.myReaction)?.[1]} ${p.myReaction}` : '👍 React'} · {totalReactions}
            </button>
            {pickerFor === p.id && (
              <span role="group" data-reaction-picker aria-label="Choose a reaction" className="absolute -top-12 left-0 z-10 flex max-w-[calc(100vw-2.5rem)] flex-wrap gap-1 rounded-3xl border border-slate-200 bg-white px-2 py-1 shadow-lg sm:rounded-full dark:border-slate-700 dark:bg-slate-900">
                {REACTIONS.map(([kind, emoji]) => (
                  <button key={kind} title={kind} aria-label={`React ${kind}`}
                    aria-pressed={p.myReaction === kind}
                    onClick={() => void react(p, kind)}
                    className={`grid min-h-11 min-w-11 place-items-center rounded-full px-1.5 text-xl transition hover:scale-125 ${p.myReaction === kind ? 'bg-amber-100 dark:bg-amber-950' : ''}`}>{emoji}</button>
                ))}
              </span>
            )}
            <button onClick={() => toggleComments(p.id)} aria-expanded={openComments === p.id} className={chip}>Comments ({p.comments})</button>
            <button onClick={() => { setShareFor(shareFor === p.id ? null : p.id); setShareDraft('') }} className={chip}>↗ Share{p.shares ? ` (${p.shares})` : ''}</button>
            <button aria-pressed={p.saved} onClick={() => void toggleSave(p)} className={`rounded-full px-4 py-1.5 text-sm font-semibold ${p.saved ? 'bg-slate-900 text-white dark:bg-white dark:text-slate-900' : 'bg-slate-100 dark:bg-slate-800'}`}>{p.saved ? 'Saved' : 'Save'}</button>
          </div>

          {shareFor === p.id && (
            <div className="mt-3 flex gap-2">
              <input aria-label="Share comment" value={shareDraft} onChange={(e) => setShareDraft(e.target.value)} placeholder="Say something about this (optional)…"
                className="min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
              <button onClick={async () => {
                try { await api(`/api/posts/${p.id}/share`, { method: 'POST', body: JSON.stringify({ body: shareDraft }) }); setShareFor(null); await reload() }
                catch (e) { toast(e instanceof Error ? e.message : 'Could not share', 'error') }
              }} className="rounded-full bg-amber-700 px-4 py-2 text-sm font-bold text-white">Share now</button>
            </div>
          )}

          {openComments === p.id && (
            <div className="mt-4 space-y-3 border-t border-slate-200 pt-4 dark:border-slate-800">
              {roots.map((c) => (
                <div key={c.id}>
                  <p className="text-sm">
                    <button onClick={() => goProfile(c.authorId)} className="font-bold text-slate-900 dark:text-white">{c.author}</button>
                    <span className="ml-1 text-xs text-slate-500">@{c.username}</span>{': '}<RichText text={c.body} />
                    {c.queued && <span className="ml-2 text-xs font-semibold text-amber-700 dark:text-amber-300">⏳ queued</span>}
                    <button onClick={() => setReplyTo(c)} className="ml-2 text-xs font-semibold text-amber-700">Reply</button>
                    <ReportBlockMenu targetType="comment" targetId={c.id} ownerId={c.authorId} meId={me.id} ownerName={c.author} />
                  </p>
                  <div className="ml-6 mt-1.5 space-y-1.5 border-l-2 border-slate-100 pl-3 dark:border-slate-800">
                    {repliesOf(c.id).map((r) => (
                      <p key={r.id} className="text-sm">
                        <button onClick={() => goProfile(r.authorId)} className="font-bold text-slate-900 dark:text-white">{r.author}</button>
                        <span className="ml-1 text-xs text-slate-500">@{r.username}</span>{': '}<RichText text={r.body} />
                        <ReportBlockMenu targetType="comment" targetId={r.id} ownerId={r.authorId} meId={me.id} ownerName={r.author} />
                      </p>
                    ))}
                  </div>
                </div>
              ))}
              {replyTo && (
                <p className="text-xs text-slate-500">Replying to <strong>{replyTo.author}</strong>
                  <button onClick={() => setReplyTo(null)} className="ml-2 font-semibold text-red-600">cancel</button></p>
              )}
              <div className="flex gap-2">
                <input aria-label={replyTo ? `Reply to ${replyTo.author}` : 'Write a comment'} value={commentDraft} onChange={(e) => setCommentDraft(e.target.value)}
                  onKeyDown={(e) => e.key === 'Enter' && sendComment(p.id)}
                  placeholder={replyTo ? `Reply to ${replyTo.author}…` : 'Write a comment… (@username to mention)'}
                  className="min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
                <button onClick={() => sendComment(p.id)} className="rounded-full bg-slate-900 px-4 py-2 text-sm font-bold text-white dark:bg-white dark:text-slate-900">Send</button>
              </div>
            </div>
          )}
        </article>
        )
      })}
      <InfiniteSentinel sentinelRef={sentinelRef} hasMore={hasMore} showMore={showMore} label="Show more posts" />
    </div>
  )
}

function SharedEmbed({ post, goProfile, meId }: { post: Post; goProfile: (id: number) => void; meId: number }) {
  return (
    <div className="mt-4 rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
      <div className="flex items-center gap-2.5">
        <button className="kc-compact -m-1.5 shrink-0 rounded-full p-1.5" aria-label={`View ${post.author}'s profile`} onClick={() => goProfile(post.authorId)}><Avatar user={{ name: post.author, avatarUrl: post.authorAvatar }} size="h-8 w-8" /></button>
        <span className="min-w-0 flex-1 text-sm">
          <button onClick={() => goProfile(post.authorId)} className="font-bold text-slate-900 dark:text-white">{post.author}</button>
          <ProfileLink userId={post.authorId} username={post.authorUsername} name={post.author} className="ml-1.5 text-xs text-slate-500">@{post.authorUsername}</ProfileLink><span className="text-xs text-slate-500"> · {post.createdAt} UTC</span>
        </span>
        <span className="ml-auto shrink-0"><ReportBlockMenu targetType="post" targetId={post.id} ownerId={post.authorId} meId={meId} ownerName={post.author} /></span>
      </div>
      {post.title && <h3 className="mt-2.5 font-extrabold text-slate-900 dark:text-white">{post.title}</h3>}
      {post.body && <p className="mt-1.5 whitespace-pre-wrap break-words text-sm leading-relaxed"><RichText text={post.body} /></p>}
      {post.imageUrl && <img src={post.imageUrl} {...responsiveImg(post.imageUrl)} alt={`Photo shared by ${post.author}`} loading="lazy" decoding="async" className="mt-3 aspect-[16/10] max-h-80 w-full rounded-xl object-cover" />}
      {post.videoUrl && <VideoPlayer src={post.videoUrl} poster={post.videoPosterUrl} label={`Video shared by ${post.author}`} className="mt-3" />}
    </div>
  )
}

function PollView({ post, reload }: { post: Post; reload: () => Promise<void> }) {
  const poll = post.poll!
  return (
    <div className="mt-4 space-y-2">
      {poll.options.map((o) => (
        <button key={o.id} onClick={() => void act(async () => { await api(`/api/posts/${post.id}/poll/vote`, { method: 'POST', body: JSON.stringify({ optionId: o.id }) }); await reload() }, 'Could not vote')}
          className={`relative block w-full overflow-hidden rounded-2xl border px-4 py-2.5 text-left text-sm font-semibold ${poll.myVote === o.id ? 'border-amber-500' : 'border-slate-200 dark:border-slate-700'}`}>
          <span className="absolute inset-y-0 left-0 bg-amber-100 dark:bg-amber-950" style={{ width: `${o.percent}%` }} />
          <span className="relative flex justify-between"><span>{poll.myVote === o.id ? '✓ ' : ''}{o.label}</span><span>{o.percent.toFixed(0)}% · {o.votes}</span></span>
        </button>
      ))}
      <p className="text-xs text-slate-500">{poll.totalVotes} vote{poll.totalVotes === 1 ? '' : 's'}{poll.myVote ? ' · tap another option to change your vote' : ' · tap to vote'}</p>
    </div>
  )
}

function EditPost({ post, done }: { post: Post; done: () => Promise<void> }) {
  const [body, setBody] = useState(post.body)
  const [title, setTitle] = useState(post.title)
  const [audience, setAudience] = useState(post.audience || 'public')
  return (
    <div className="mt-4 space-y-2">
      {post.type === 'note' && <input aria-label="Title" value={title} onChange={(e) => setTitle(e.target.value)} className={input} />}
      <textarea aria-label="Edit post" value={body} onChange={(e) => setBody(e.target.value)} rows={3}
        className="w-full resize-none rounded-2xl border border-slate-300 p-4 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
      <div className="flex flex-wrap items-center gap-2">
        <select aria-label="Audience" value={audience} onChange={(e) => setAudience(e.target.value)} className="rounded-full bg-slate-100 px-3 py-1.5 text-sm font-semibold dark:bg-slate-800">
          <option value="public">🌍 Public</option>
          <option value="friends">👥 Friends</option>
          <option value="only_me">🔒 Only me</option>
        </select>
        <button onClick={async () => {
          try { await api(`/api/posts/${post.id}`, { method: 'PATCH', body: JSON.stringify({ body, title, audience }) }); await done() }
          catch (e) { toast(e instanceof Error ? e.message : 'Could not save', 'error') }
        }} className={btn}>Save changes</button>
        <button onClick={done} className={chip}>Cancel</button>
      </div>
    </div>
  )
}

function GroupsView({ groups, refresh, open }: { groups: Group[]; refresh: () => Promise<void>; open: (g: Group) => void }) {
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [joinApproval, setJoinApproval] = useState(false)
  const [showCreate, setShowCreate] = useState(groups.length === 0)
  return (
    <div>
      <div className="mb-6 flex flex-wrap items-center gap-3">
        <h1 className="flex-1 text-2xl font-extrabold text-slate-900 dark:text-white">Groups</h1>
        <button aria-expanded={showCreate} onClick={() => setShowCreate(!showCreate)}
          className={`${btn} min-h-12 px-6 text-base`}>
          {showCreate ? 'Close' : '+ Create group'}
        </button>
      </div>
      {showCreate && (
        <div className={`${card} mb-6`}>
          <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">Create a group</h2>
          <p className="mt-1 text-sm text-slate-500">
            You will be the owner. You can grant admin/moderator roles, set rules,
            pin posts and approve members from the group's Manage panel.
          </p>
          <label className="mt-3 block text-sm font-semibold" htmlFor="new-group-name">Group name</label>
          <input id="new-group-name" value={name} maxLength={100}
            onChange={(e) => setName(e.target.value)} placeholder="e.g. Kano Builders" className={`${input} mt-1`} />
          <label className="mt-3 block text-sm font-semibold" htmlFor="new-group-description">Description</label>
          <input id="new-group-description" value={description} maxLength={500}
            onChange={(e) => setDescription(e.target.value)} placeholder="What is it about?" className={`${input} mt-1`} />
          <label className="mt-2 flex min-h-11 items-center gap-2 text-sm font-semibold">
            <input type="checkbox" checked={joinApproval}
              onChange={(e) => setJoinApproval(e.target.checked)} className="h-5 w-5 shrink-0" />
            Require approval to join
          </label>
          <button disabled={!name.trim()} className={`${btn} mt-2 min-h-12 w-full text-base sm:w-auto`}
            onClick={() => void act(async () => {
              const created = await api<{ id: number }>('/api/groups', {
                method: 'POST', body: JSON.stringify({ name, description, joinApproval }),
              })
              setName(''); setDescription(''); setJoinApproval(false); setShowCreate(false)
              await refresh()
              open(await api<Group>(`/api/groups/${created.id}`))
              toast('Group created — you are the owner', 'success')
            }, 'Could not create group')}>Create group</button>
        </div>
      )}
      <div className="space-y-4">
        {groups.length === 0 && !showCreate && <EmptyState title="No groups yet." hint="Tap Create group to start the first one." />}
        {groups.map((g) => (
          <article key={g.id} className={card}>
            <div className="flex flex-wrap items-center gap-2">
              <button onClick={() => open(g)} className="min-w-0 break-words text-left text-lg font-extrabold text-slate-900 dark:text-white">{g.name}</button>
              {g.myRole && (
                <span className="rounded-full bg-amber-100 px-2.5 py-0.5 text-xs font-bold capitalize text-amber-800 dark:bg-amber-950 dark:text-amber-200">{g.myRole}</span>
              )}
              {g.joinApproval && (
                <span className="rounded-full bg-slate-100 px-2.5 py-0.5 text-xs font-bold dark:bg-slate-800">Approval to join</span>
              )}
              {g.joinPending && (
                <span className="rounded-full bg-red-100 px-2.5 py-0.5 text-xs font-bold text-red-700 dark:bg-red-950 dark:text-red-200">Request pending</span>
              )}
            </div>
            <p className="mt-1 break-words text-sm">{g.description}</p>
            <p className="mt-2 text-xs text-slate-500"><button type="button" onClick={() => open(g)} aria-label={`Open ${g.name}, ${g.members} members`} className="min-h-11 font-semibold hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 rounded">{g.members} members</button> · by {g.owner}</p>
            <div className="mt-3 flex flex-wrap gap-2">
              <button onClick={() => open(g)} className={chip}>Open</button>
              {g.myRole !== 'owner' && (
                <button className={g.joined || g.joinPending ? chip : btn}
                  onClick={() => void act(async () => {
                    const res = await api<{ status?: string }>(
                      `/api/groups/${g.id}/${g.joined || g.joinPending ? 'leave' : 'join'}`, { method: 'POST' })
                    if (res.status === 'pending') toast('Join request sent — a moderator will review it', 'success')
                    await refresh()
                  }, 'Could not update group membership')}>
                  {g.joined ? 'Leave' : g.joinPending ? 'Cancel request' : g.joinApproval ? 'Request to join' : 'Join'}
                </button>
              )}
            </div>
          </article>
        ))}
      </div>
    </div>
  )
}

type GroupMemberRow = { userId: number; name: string; username: string; avatarUrl: string; role: string }
type GroupJoinRequest = { userId: number; name: string; username: string; avatarUrl: string; createdAt: string }
type GroupInfo = { rules: string; pinnedPost: Post | null; myRole: string; pendingRequests: number }

const groupRoleRank = (role: string) =>
  role === 'owner' ? 4 : role === 'admin' ? 3 : role === 'moderator' ? 2 : role === 'member' ? 1 : 0

/** Per-group manage panel. Controls are shown by role for usability;
 *  the server re-checks every action (owner > admin > moderator >
 *  member), so a hidden button is never the only guard. */
function GroupManagePanel({ group, me, onChanged, onDeleted }: {
  group: Group; me: User; onChanged: () => Promise<void>; onDeleted: () => Promise<void>
}) {
  const [info, setInfo] = useState<GroupInfo | null>(null)
  const [members, setMembers] = useState<GroupMemberRow[]>([])
  const [requests, setRequests] = useState<GroupJoinRequest[]>([])
  const [rules, setRules] = useState('')
  const [name, setName] = useState(group.name)
  const [description, setDescription] = useState(group.description)
  const [joinApproval, setJoinApproval] = useState(!!group.joinApproval)
  const myRole = info?.myRole ?? group.myRole ?? ''
  const rank = groupRoleRank(myRole)
  const canModerate = rank >= 2 || me.isAdmin
  const canAdmin = rank >= 3 || me.isAdmin
  const isOwner = myRole === 'owner'

  const load = useCallback(async () => {
    try {
      const [i, r] = await Promise.all([
        api<GroupInfo>(`/api/groups/${group.id}/info`),
        api<{ members: GroupMemberRow[] }>(`/api/groups/${group.id}/roles`),
      ])
      setInfo(i); setRules(i.rules ?? ''); setMembers(r.members ?? [])
      if (groupRoleRank(i.myRole) >= 2 || me.isAdmin) {
        const req = await api<{ requests: GroupJoinRequest[] }>(`/api/groups/${group.id}/requests`)
        setRequests(req.requests ?? [])
      } else setRequests([])
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not load group tools', 'error')
    }
  }, [group.id, me.isAdmin])
  useEffect(() => { void load() }, [load])
  useEffect(() => {
    setName(group.name); setDescription(group.description); setJoinApproval(!!group.joinApproval)
  }, [group.name, group.description, group.joinApproval])

  const run = (fn: () => Promise<unknown>, fallback: string, okMsg?: string) =>
    void act(async () => { await fn(); if (okMsg) toast(okMsg, 'success'); await load(); await onChanged() }, fallback)

  if (!group.joined && !me.isAdmin) {
    return info?.rules ? (
      <div className={`${card} mb-6`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">Group rules</h2>
        <p className="mt-2 whitespace-pre-wrap break-words text-sm">{info.rules}</p>
      </div>
    ) : null
  }

  return (
    <div className={`${card} mb-6 space-y-5`} aria-label="Manage group">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">Manage group</h2>
        <span className="rounded-full bg-amber-100 px-2.5 py-0.5 text-xs font-bold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
          Your role: {myRole || (me.isAdmin ? 'site admin' : 'member')}
        </span>
        {canModerate && requests.length > 0 && (
          <span className="rounded-full bg-red-100 px-2.5 py-0.5 text-xs font-bold text-red-700 dark:bg-red-950 dark:text-red-200">
            {requests.length} join request{requests.length === 1 ? '' : 's'}
          </span>
        )}
      </div>

      {info?.pinnedPost && (
        <section aria-label="Pinned post" className="rounded-2xl bg-slate-50 p-3 dark:bg-slate-800/60">
          <p className="text-xs font-bold uppercase tracking-wide text-slate-500">📌 Pinned post</p>
          <p className="mt-1 break-words text-sm"><strong>{info.pinnedPost.author}</strong>: {info.pinnedPost.body}</p>
          {canModerate && (
            <button className={`${chip} mt-2`} onClick={() => run(
              () => api(`/api/groups/${group.id}/pinned-post`, { method: 'DELETE' }),
              'Could not unpin post', 'Post unpinned')}>Unpin</button>
          )}
        </section>
      )}

      <section aria-label="Group rules">
        <h3 className="font-extrabold text-slate-900 dark:text-white">Rules</h3>
        {canAdmin ? (
          <>
            <label className="sr-only" htmlFor="group-rules">Group rules</label>
            <textarea id="group-rules" rows={4} maxLength={4000} value={rules}
              onChange={(e) => setRules(e.target.value)}
              placeholder="e.g. Be kind. No spam. Keep payment in escrow."
              className={`${input} mt-2`} />
            <button className={`${btn} mt-2 w-full sm:w-auto`} onClick={() => run(
              () => api(`/api/groups/${group.id}/rules`, { method: 'PUT', body: JSON.stringify({ rules }) }),
              'Could not save rules', 'Rules saved')}>Save rules</button>
          </>
        ) : (
          <p className="mt-1 whitespace-pre-wrap break-words text-sm">
            {info?.rules || 'This group has not set rules yet.'}
          </p>
        )}
        {canModerate && !info?.pinnedPost && (
          <p className="mt-2 text-xs text-slate-500">Tip: use the Pin button on any group post to pin it here.</p>
        )}
      </section>

      {canAdmin && (
        <section aria-label="Group settings" className="space-y-2">
          <h3 className="font-extrabold text-slate-900 dark:text-white">Group settings</h3>
          <label className="block text-sm font-semibold" htmlFor="group-name">Name</label>
          <input id="group-name" value={name} maxLength={100}
            onChange={(e) => setName(e.target.value)} className={input} />
          <label className="block text-sm font-semibold" htmlFor="group-description">Description</label>
          <input id="group-description" value={description} maxLength={500}
            onChange={(e) => setDescription(e.target.value)} className={input} />
          <label className="flex min-h-11 items-center gap-2 text-sm font-semibold">
            <input type="checkbox" checked={joinApproval}
              onChange={(e) => setJoinApproval(e.target.checked)} className="h-5 w-5 shrink-0" />
            Require approval to join (moderators approve requests)
          </label>
          <button className={`${btn} w-full sm:w-auto`} disabled={!name.trim()} onClick={() => run(
            () => api(`/api/groups/${group.id}`, {
              method: 'PUT', body: JSON.stringify({ name, description, joinApproval }),
            }), 'Could not save group settings', 'Group settings saved')}>Save settings</button>
        </section>
      )}

      {canModerate && (
        <section aria-label="Pending join requests">
          <h3 className="font-extrabold text-slate-900 dark:text-white">Join requests</h3>
          {requests.length === 0
            ? <p className="mt-1 text-sm text-slate-500">No pending requests.</p>
            : (
              <ul className="mt-2 space-y-2">
                {requests.map((req) => (
                  <li key={req.userId} className="flex flex-wrap items-center gap-2">
                    <button type="button" aria-label={`View ${req.name}'s profile`} onClick={() => openProfile(req.userId, req.username)} className="min-h-11 min-w-0 flex-1 rounded-2xl text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500">
                      <span className="block truncate font-semibold text-slate-900 dark:text-white">{req.name}</span>
                      <span className="block truncate text-xs text-slate-500">@{req.username} · {req.createdAt} UTC</span>
                    </button>
                    <button className={btn} onClick={() => run(
                      () => api(`/api/groups/${group.id}/requests/${req.userId}/approve`, { method: 'POST' }),
                      'Could not approve request', `${req.name} approved`)}>Approve</button>
                    <button className={chip} onClick={() => run(
                      () => api(`/api/groups/${group.id}/requests/${req.userId}/deny`, { method: 'POST' }),
                      'Could not deny request', 'Request denied')}>Deny</button>
                  </li>
                ))}
              </ul>
            )}
        </section>
      )}

      <section aria-label="Group members">
        <h3 className="font-extrabold text-slate-900 dark:text-white">Members</h3>
        <p className="mt-1 text-xs text-slate-500">
          Owner grants admin/moderator. Admins can set moderators and remove
          moderators/members. Moderators pin posts, remove posts and approve requests.
        </p>
        <ul className="mt-3 space-y-2">
          {members.map((m) => {
            const canSetRole = m.role !== 'owner' && m.userId !== me.id && (
              isOwner || me.isAdmin ||
              (myRole === 'admin' && (m.role === 'member' || m.role === 'moderator')))
            const canRemove = m.role !== 'owner' && m.userId !== me.id && (
              isOwner || me.isAdmin ||
              (myRole === 'admin' && (m.role === 'member' || m.role === 'moderator')))
            return (
              <li key={m.userId} className="flex flex-wrap items-center gap-2">
                <button type="button" aria-label={`View ${m.name}'s profile`} onClick={() => openProfile(m.userId, m.username)} className="flex min-h-11 min-w-0 flex-1 items-center gap-2 rounded-2xl text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500">
                  <Avatar user={{ name: m.name, avatarUrl: m.avatarUrl }} size="h-9 w-9" />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-semibold text-slate-900 dark:text-white">{m.name}</span>
                    <span className="block truncate text-xs text-slate-500">@{m.username}</span>
                  </span>
                </button>
                <span className="rounded-full bg-slate-100 px-2.5 py-0.5 text-xs font-bold capitalize dark:bg-slate-800">{m.role}</span>
                {canSetRole && (
                  <label className="text-sm">
                    <span className="sr-only">Set role for {m.name}</span>
                    <select value={m.role} aria-label={`Role for ${m.name}`}
                      className="min-h-11 rounded-full border border-slate-300 px-3 dark:border-slate-700 dark:bg-slate-800"
                      onChange={(e) => run(
                        () => api(`/api/groups/${group.id}/roles/${m.userId}`, {
                          method: 'PUT', body: JSON.stringify({ role: e.target.value }),
                        }), 'Could not change role', 'Role updated')}>
                      {(isOwner || me.isAdmin) && <option value="admin">Admin</option>}
                      <option value="moderator">Moderator</option>
                      <option value="member">Member</option>
                    </select>
                  </label>
                )}
                {canRemove && (
                  <button className="min-h-11 rounded-full px-3 text-sm font-semibold text-red-600"
                    onClick={() => {
                      if (!window.confirm(`Remove ${m.name} from this group?`)) return
                      run(() => api(`/api/groups/${group.id}/members/${m.userId}`, { method: 'DELETE' }),
                        'Could not remove member', `${m.name} removed`)
                    }}>Remove</button>
                )}
              </li>
            )
          })}
        </ul>
      </section>

      {isOwner && (
        <section aria-label="Danger zone" className="border-t border-slate-200 pt-4 dark:border-slate-800">
          <button className="min-h-11 rounded-full bg-red-600 px-5 py-2 text-sm font-bold text-white"
            onClick={() => {
              if (!window.confirm(`Delete "${group.name}" and all its posts? This cannot be undone.`)) return
              void act(async () => {
                await api(`/api/groups/${group.id}`, { method: 'DELETE' })
                toast('Group deleted', 'success')
                await onDeleted()
              }, 'Could not delete group')
            }}>Delete group</button>
          <p className="mt-1 text-xs text-slate-500">Only the owner can delete the group. Owners cannot leave instead.</p>
        </section>
      )}
    </div>
  )
}

function SearchView({ q, goProfile }: { q: string; posts: Post[]; goProfile: (id: number) => void }) {
  const [users, setUsers] = useState<User[]>([])
  useEffect(() => { api<{ users: User[] }>(`/api/search?q=${encodeURIComponent(q)}`).then((d) => setUsers(d.users)).catch(() => setUsers([])) }, [q])
  return (
    <div className="mb-6">
      <h1 className="mb-4 break-words text-2xl font-extrabold text-slate-900 dark:text-white">Results for “{q}”</h1>
      {users.length > 0 && (
        <div className={`${card} mb-4`}>
          <h2 className="font-extrabold text-slate-900 dark:text-white">People</h2>
          <ul className="mt-3 space-y-1">
            {users.map((u) => (
              <li key={u.id}>
                <div className="flex min-h-11 w-full items-center gap-3 rounded-2xl px-2 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">
                  <button aria-label={`View ${u.name}'s profile`} onClick={() => goProfile(u.id)} className="flex min-w-0 items-center gap-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-500 rounded-2xl">
                    <Avatar user={u} size="h-9 w-9" />
                    <span className="min-w-0">
                      <span className="block truncate font-semibold text-slate-900 dark:text-white">{u.name}</span>
                      <span className="block truncate text-xs text-slate-500">@{u.username}{u.status ? ` · ${u.status}` : ''}</span>
                    </span>
                  </button>
                  <Suspense fallback={null}><BadgeChips userId={u.id} max={3} /></Suspense>
                </div>
              </li>
            ))}
          </ul>
        </div>
      )}
      <h2 className="mb-4 font-extrabold text-slate-900 dark:text-white">Posts</h2>
    </div>
  )
}

function Shoutbox({ shouts, refresh, goProfile }: { shouts: Shout[]; refresh: () => Promise<void>; goProfile: (id: number) => void }) {
  const [draft, setDraft] = useState('')
  async function send() {
    if (!draft.trim()) return
    await act(async () => {
      await api('/api/shouts', { method: 'POST', body: JSON.stringify({ body: draft }) })
      setDraft(''); await refresh()
    }, 'Could not shout')
  }
  return (
    <section className={card}>
      <h2 className="font-extrabold text-slate-900 dark:text-white">Shoutbox</h2>
      <div className="mt-3 max-h-64 space-y-2 overflow-y-auto text-sm">
        {shouts.length === 0 && <p className="text-slate-500">No shouts yet.</p>}
        {shouts.map((s) => (
          <p key={s.id}><button onClick={() => goProfile(s.authorId)} className="font-bold text-slate-900 dark:text-white">{s.author}:</button> {s.body}</p>
        ))}
      </div>
      <div className="mt-3 flex gap-2">
        <input value={draft} onChange={(e) => setDraft(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter') void send() }} aria-label="Shout something" placeholder="Shout something…" className="min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        <button onClick={() => void send()} className="rounded-full bg-amber-700 px-4 py-2 text-sm font-bold text-white">Shout</button>
      </div>
    </section>
  )
}

function MemoriesCard({ me, reload, goProfile }: { me: User; reload: () => Promise<void>; goProfile: (id: number) => void }) {
  const [data, setData] = useState<{ memories: Post[]; fallback: boolean } | null>(null)
  const [dismissed, setDismissed] = useState(false)
  useEffect(() => { api<{ memories: Post[]; fallback: boolean }>('/api/memories').then(setData).catch(() => setData(null)) }, [])
  if (!data || data.memories.length === 0 || dismissed) return null
  return (
    <div className="mb-6 rounded-3xl border border-amber-200 bg-amber-50 p-5 dark:border-amber-900 dark:bg-amber-950/40">
      <div className="flex items-center justify-between">
        <h2 className="font-extrabold text-slate-900 dark:text-white">🕰️ {data.fallback ? 'From your archive' : 'On this day'}</h2>
        <button aria-label="Dismiss memories" onClick={() => setDismissed(true)} className="touch-target rounded-full text-slate-500">✕</button>
      </div>
      <p className="mb-4 mt-1 text-sm text-slate-500">{data.fallback ? 'Posts from over a month ago.' : 'Your posts from this day in past years.'}</p>
      <PostList me={me} posts={data.memories} reload={reload} goProfile={goProfile} />
    </div>
  )
}

function EventsView({ me }: { me: User }) {
  const [events, setEvents] = useState<EventItem[]>([])
  const [form, setForm] = useState({ title: '', description: '', location: '', startsAt: '' })
  const load = useCallback(async () => { setEvents(await api<EventItem[]>('/api/events')) }, [])
  useEffect(() => { load().catch(() => setEvents([])) }, [load])
  return (
    <div>
      <h1 className="mb-6 text-2xl font-extrabold text-slate-900 dark:text-white">Events</h1>
      <div className={`${card} mb-6`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">Create an event</h2>
        <input aria-label="Event title" value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} placeholder="Event title" className={`${input} mt-3`} />
        <input aria-label="Event description" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} placeholder="Description" className={`${input} mt-2`} />
        <div className="mt-2 flex flex-wrap gap-2">
          <input aria-label="Location" value={form.location} onChange={(e) => setForm({ ...form, location: e.target.value })} placeholder="Location" className={`${input} min-w-0 flex-1`} />
          <input aria-label="Starts at" type="datetime-local" value={form.startsAt} onChange={(e) => setForm({ ...form, startsAt: e.target.value })} className="rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        </div>
        <button disabled={!form.title.trim() || !form.startsAt} onClick={async () => {
          const startsAt = new Date(form.startsAt)
          if (Number.isNaN(startsAt.getTime())) { toast('Pick a valid date and time', 'error'); return }
          try {
            await api('/api/events', { method: 'POST', body: JSON.stringify({ ...form, startsAt: startsAt.toISOString() }) })
            setForm({ title: '', description: '', location: '', startsAt: '' }); await load()
          } catch (e) { toast(e instanceof Error ? e.message : 'Could not create event', 'error') }
        }} className={`${btn} mt-3`}>Create event</button>
      </div>
      <div className="space-y-4">
        {events.length === 0 && <EmptyState title="No upcoming events." hint="Create the first one above." />}
        {events.map((e) => (
          <article key={e.id} className={card}>
            <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">{e.title}</h2>
            {e.description && <p className="mt-1 text-sm">{e.description}</p>}
            <p className="mt-2 text-xs text-slate-500">🗓️ {e.startsAt} UTC{e.location ? ` · 📍 ${e.location}` : ''} · by {e.creator}</p>
            <p className="mt-1 text-xs text-slate-500">{e.going} going · {e.interested} interested</p>
            <div className="mt-3 flex flex-wrap gap-2">
              {(['going', 'interested'] as const).map((status) => (
                <button key={status} onClick={() => void act(async () => { await api(`/api/events/${e.id}/rsvp`, { method: 'POST', body: JSON.stringify({ status: e.myRsvp === status ? 'none' : status }) }); await load() }, 'Could not update RSVP')}
                  className={e.myRsvp === status ? btn : chip}>{status === 'going' ? '✓ Going' : '☆ Interested'}</button>
              ))}
              {(e.creatorId === me.id || me.isAdmin) && (
                <button onClick={() => void act(async () => { await api(`/api/events/${e.id}`, { method: 'DELETE' }); await load() }, 'Could not delete event')} className="text-xs font-semibold text-red-600">Delete</button>
              )}
            </div>
          </article>
        ))}
      </div>
    </div>
  )
}

const CATEGORIES = ['general', 'electronics', 'fashion', 'home', 'vehicles', 'property', 'services', 'other']

function MarketplaceView({ me, openChat, goProfile }: { me: User; openChat: (u: User) => void; goProfile: (id: number) => void }) {
  const [listings, setListings] = useState<Listing[]>([])
  const [q, setQ] = useState('')
  const [category, setCategory] = useState('')
  const [form, setForm] = useState({ title: '', description: '', priceNaira: '', category: 'general', imageUrl: '', videoUrl: '', videoPosterUrl: '' })
  const fileRef = useRef<HTMLInputElement>(null)
  const load = useCallback(async () => {
    setListings(await api<Listing[]>(`/api/listings?q=${encodeURIComponent(q)}&category=${encodeURIComponent(category)}`))
  }, [q, category])
  useEffect(() => { load().catch(() => setListings([])) }, [load])
  return (
    <div>
      <h1 className="mb-6 text-2xl font-extrabold text-slate-900 dark:text-white">Marketplace</h1>
      <div className={`${card} mb-6`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">Sell something</h2>
        <input aria-label="Listing title" value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} placeholder="What are you selling?" className={`${input} mt-3`} />
        <input aria-label="Listing description" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} placeholder="Description" className={`${input} mt-2`} />
        <div className="mt-2 flex flex-wrap gap-2">
          <input aria-label="Price in naira" type="number" min="0" step="1" inputMode="numeric" value={form.priceNaira} onChange={(e) => setForm({ ...form, priceNaira: e.target.value.replace(/[^0-9]/g, '') })} placeholder="Price (₦, whole naira)" className="max-w-full w-44 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <select aria-label="Category" value={form.category} onChange={(e) => setForm({ ...form, category: e.target.value })} className="rounded-2xl border border-slate-300 px-4 py-2.5 capitalize dark:border-slate-700 dark:bg-slate-800">
            {CATEGORIES.map((c) => <option key={c} value={c}>{c}</option>)}
          </select>
          <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
            onChange={async (e) => { const f = e.target.files?.[0]; if (f) { try { setForm({ ...form, imageUrl: await upload(f) }) } catch (err) { toast(err instanceof Error ? err.message : 'Upload failed', 'error') } } }} />
          <button onClick={() => fileRef.current?.click()} className={chip}>📷 Photo</button>
          <VideoPicker value={form} onChange={(v) => setForm({ ...form, ...v })} label="🎬 Product video" />
        </div>
        {form.imageUrl && <img src={form.imageUrl} {...responsiveImg(form.imageUrl, '(max-width: 640px) 100vw, 480px')} alt="Listing photo preview" loading="lazy" decoding="async" className="mt-3 aspect-[16/10] max-h-48 w-full rounded-2xl object-cover" />}
        {form.videoUrl && <VideoPlayer src={form.videoUrl} poster={form.videoPosterUrl} label="Listing video preview" className="mt-3" />}
        <button disabled={!form.title.trim() || form.priceNaira === ''} onClick={async () => {
          const priceNaira = Number(form.priceNaira)
          if (!Number.isInteger(priceNaira) || priceNaira < 0) { toast('Price must be a whole number of naira (0 or more)', 'error'); return }
          try {
            await api('/api/listings', { method: 'POST', body: JSON.stringify({ ...form, priceNaira }) })
            setForm({ title: '', description: '', priceNaira: '', category: 'general', imageUrl: '', videoUrl: '', videoPosterUrl: '' }); toast('Listing published', 'success'); await load()
          } catch (e) { toast(e instanceof Error ? e.message : 'Could not create listing', 'error') }
        }} className={`${btn} mt-3`}>Publish listing</button>
      </div>
      <div className="mb-4 flex flex-wrap gap-2">
        <input aria-label="Search listings" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search listings…" className="min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        <select aria-label="Filter category" value={category} onChange={(e) => setCategory(e.target.value)} className="rounded-full border border-slate-300 px-4 py-2 text-sm capitalize dark:border-slate-700 dark:bg-slate-800">
          <option value="">All categories</option>
          {CATEGORIES.map((c) => <option key={c} value={c}>{c}</option>)}
        </select>
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        {listings.length === 0 && <div className="sm:col-span-2"><EmptyState title="No listings match." hint="Try another search, or be the first to sell." /></div>}
        {listings.map((l) => (
          <article key={l.id} className={card}>
            {l.videoUrl
              ? <VideoPlayer src={l.videoUrl} poster={l.videoPosterUrl} label={`Video of ${l.title}`} className="mb-3" />
              : l.imageUrl && <img src={l.imageUrl} {...responsiveImg(l.imageUrl, '(max-width: 640px) 100vw, 480px')} alt={`Photo of ${l.title}`} loading="lazy" decoding="async" width={640} height={352} className={`mb-3 h-44 w-full rounded-2xl object-cover ${l.sold ? 'opacity-50 grayscale' : ''}`} />}
            <p className="text-xl font-extrabold text-slate-900 dark:text-white">₦{l.priceNaira.toLocaleString()}{l.sold && <span className="ml-2 rounded-full bg-red-100 px-2 py-0.5 text-xs font-bold text-red-600 dark:bg-red-950">SOLD</span>}</p>
            <h2 className="mt-1 font-bold text-slate-900 dark:text-white">{l.title}</h2>
            {l.description && <p className="mt-1 text-sm">{l.description}</p>}
            <p className="mt-2 text-xs capitalize text-slate-500">{l.category} · {l.createdAt} UTC</p>
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <button onClick={() => goProfile(l.sellerId)} className="flex min-w-0 max-w-full items-center gap-2 text-sm font-semibold">
                <Avatar user={{ name: l.seller, avatarUrl: l.sellerAvatar }} size="h-7 w-7 shrink-0" /><span className="truncate">{l.seller}</span>
              </button>
              {l.sellerId !== me.id && !l.sold && <>
                <button onClick={() => openChat({ id: l.sellerId, name: l.seller, username: l.username, avatarUrl: l.sellerAvatar } as User)} className={chip}>Message seller</button>
                {l.priceNaira > 0 && <button onClick={() => void act(async () => {
                  if (!window.confirm(`Buy "${l.title}" for ₦${l.priceNaira.toLocaleString()}?  — paid from your wallet/Kudi Credit, 3% marketplace commission (waived up to ₦1,000 on a referred seller's first sale).`)) return
                  await api(`/api/listings/${l.id}/buy`, { method: 'POST', body: JSON.stringify({ useCredit: true, idempotencyKey: crypto.randomUUID() }) })
                  toast('Purchase complete ', 'success'); await load()
                }, 'Could not complete purchase')} className={`${btn} ml-auto`}>Buy now</button>}
              </>}
              <ReportBlockMenu targetType="listing" targetId={l.id} ownerId={l.sellerId} meId={me.id} ownerName={l.seller} onBlocked={() => void load()} />
              {l.sellerId === me.id && <>
                <button onClick={() => void act(async () => { await api(`/api/listings/${l.id}`, { method: 'PATCH', body: JSON.stringify({ sold: !l.sold }) }); await load() }, l.sold ? 'Could not mark available' : 'Could not mark sold')} className={`${chip} ml-auto`}>{l.sold ? 'Mark available' : 'Mark sold'}</button>
                <button onClick={() => void act(async () => { await api(`/api/listings/${l.id}`, { method: 'DELETE' }); await load() }, 'Could not delete listing')} className="text-xs font-semibold text-red-600">Delete</button>
              </>}
            </div>
          </article>
        ))}
      </div>
    </div>
  )
}

