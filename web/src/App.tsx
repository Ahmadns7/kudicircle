import { Suspense, lazy, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { EmptyState, ErrorBoundary, ToastProvider, UNAUTHORIZED_EVENT, ViewSkeleton, act, api, btn, card, chip, input, toast } from './ui'
import { LanguageProvider, LanguageToggle, syncLanguageFromServer, useI18n, type I18nKey } from './i18n'
import { GuidedEmptyState, OnboardingChecklist, undismissOnboarding, type FreelanceTarget, type OnboardingTarget } from './Onboarding'
import { ShareButtons } from './Share'
import { ReportBlockMenu, VerifiedBadgePage } from './Trust'

// Code-split: Freelance (+ Market, which it imports), Wallet and Auth are
// separate chunks, fetched only when those views are first opened.
const FreelanceView = lazy(() => import('./Freelance').then((m) => ({ default: m.FreelanceView })))
const WalletView = lazy(() => import('./Freelance').then((m) => ({ default: m.WalletView })))
const AuthScreen = lazy(() => import('./Auth').then((m) => ({ default: m.AuthScreen })))
const SessionsCard = lazy(() => import('./Auth').then((m) => ({ default: m.SessionsCard })))
const Landing = lazy(() => import('./Landing'))
const AdminDashboard = lazy(() => import('./Growth').then((m) => ({ default: m.AdminDashboard })))
const AdminOpsDashboard = lazy(() => import('./AdminOps').then((m) => ({ default: m.AdminOpsDashboard })))
const FeesPage = lazy(() => import('./AdminOps').then((m) => ({ default: m.FeesPage })))
const ReferralCard = lazy(() => import('./Growth').then((m) => ({ default: m.ReferralCard })))
const PushSettingsCard = lazy(() => import('./Growth').then((m) => ({ default: m.PushSettingsCard })))
const SecurityCenter = lazy(() => import('./Security'))
const DiscoveryHub = lazy(() => import('./Discovery'))
const WorkHub = lazy(() => import('./Work'))
const SocialHub = lazy(() => import('./Social2'))
const PlatformHub = lazy(() => import('./Platform'))
const AnnouncementBanner = lazy(() => import('./Platform').then((m) => ({ default: m.AnnouncementBanner })))
const MaintenanceNotice = lazy(() => import('./Platform').then((m) => ({ default: m.MaintenanceNotice })))
const OnlineIndicator = lazy(() => import('./Platform').then((m) => ({ default: m.OnlineIndicator })))
const KeyboardShortcutsHelp = lazy(() => import('./Platform').then((m) => ({ default: m.KeyboardShortcutsHelp })))

type User = { id: number; email?: string; emailVerified?: boolean; name: string; username: string; bio: string; location: string; status: string; avatarUrl: string; online: boolean; isAdmin: boolean; friendStatus?: string; followers: number; following: number; isFollowing: boolean }
type PollOption = { id: number; label: string; votes: number; percent: number }
type Poll = { options: PollOption[]; totalVotes: number; myVote: number }
type Post = { id: number; authorId: number; author: string; authorAvatar: string; authorStatus: string; authorUsername: string; title: string; body: string; type: string; imageUrl: string; groupId: number; groupName: string; createdAt: string; likes: number; liked: boolean; saved: boolean; comments: number; audience: string; editedAt?: string; sharedPostId?: number; sharedPost?: Post; shares: number; reactions: Record<string, number>; myReaction?: string; poll?: Poll }
type Comment = { id: number; authorId: number; author: string; authorAvatar: string; username: string; parentId: number; body: string; createdAt: string }
type Story = { id: number; authorId: number; author: string; authorAvatar: string; username: string; body: string; imageUrl: string; createdAt: string; expiresAt: string; viewed: boolean; views: number }
type EventItem = { id: number; creatorId: number; creator: string; title: string; description: string; location: string; startsAt: string; going: number; interested: number; myRsvp: string }
type Listing = { id: number; sellerId: number; seller: string; sellerAvatar: string; username: string; title: string; description: string; priceNaira: number; category: string; imageUrl: string; sold: boolean; createdAt: string }
type Message = { id: number; fromId: number; toId: number; body: string; createdAt: string }
type Group = { id: number; name: string; description: string; ownerId: number; owner: string; members: number; joined: boolean; createdAt: string }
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

type View = { kind: 'home' } | { kind: 'groups' } | { kind: 'group'; group: Group } | { kind: 'profile'; userId: number } | { kind: 'saved' } | { kind: 'search'; q: string } | { kind: 'events' } | { kind: 'marketplace' } | { kind: 'freelance' } | { kind: 'wallet' } | { kind: 'admin' } | { kind: 'fees' } | { kind: 'more'; tab: string }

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
        ? <img src={user.avatarUrl} alt="" width={80} height={80} loading="lazy" decoding="async" className={`${size} rounded-full object-cover`} />
        : <span className={`grid ${size} place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950`}>{user.name.charAt(0).toUpperCase()}</span>}
      {user.online && <span aria-hidden="true" className="absolute bottom-0 right-0 h-3 w-3 rounded-full border-2 border-white bg-green-500 dark:border-slate-900" />}
    </span>
  )
}

function RichText({ text }: { text: string }) {
  const parts = text.split(/(@[a-z0-9_]{3,30})/g)
  return <>{parts.map((part, i) => part.startsWith('@')
    ? <span key={i} className="font-semibold text-amber-600 dark:text-amber-400">{part}</span>
    : <span key={i}>{part}</span>)}</>
}

export default function App() {
  return (
    <LanguageProvider>
      <ToastProvider>
        <AppInner />
      </ToastProvider>
    </LanguageProvider>
  )
}

// Item 11: desktop nav labels -> i18n keys (unknown labels, e.g. new
// sections from other batches, fall back to their English label).
const NAV_KEYS: Record<string, I18nKey> = {
  Feed: 'nav.feed', Groups: 'nav.groups', Saved: 'nav.saved',
  Events: 'nav.events', Marketplace: 'nav.marketplace',
  Freelance: 'nav.freelance', Wallet: 'nav.wallet',
  Discover: 'nav.discover', Work: 'nav.work', Social: 'nav.social',
  Security: 'nav.security', Settings: 'nav.settings',
  'My profile': 'nav.myProfile', Admin: 'nav.admin',
}

function AppInner() {
  const { t } = useI18n()
  const [me, setMe] = useState<User | null>(null)
  const [loading, setLoading] = useState(true)
  const [view, setView] = useState<View>({ kind: 'home' })
  const [posts, setPosts] = useState<Post[]>([])
  const [people, setPeople] = useState<User[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const [shouts, setShouts] = useState<Shout[]>([])
  const [notifs, setNotifs] = useState<Notif[]>([])
  const [unread, setUnread] = useState(0)
  const [showNotifs, setShowNotifs] = useState(false)
  const [chatWith, setChatWith] = useState<User | null>(null)
  const [messages, setMessages] = useState<Message[]>([])
  const [searchQ, setSearchQ] = useState('')
  const [freelanceTarget, setFreelanceTarget] = useState<FreelanceTarget | null>(null)
  const [shareTarget] = useState<ShareTarget | null>(() => captureShareTarget())
  const [newCount, setNewCount] = useState(0)
  const [postsLoading, setPostsLoading] = useState(false)
  // Logged-out routing: Landing by default; a CTA sets authMode to open
  // AuthScreen. Captured once so ?reset=/?verify= links go straight to
  // AuthScreen (and stay there after AuthScreen strips the params).
  const [authMode, setAuthMode] = useState<'login' | 'signup' | null>(null)
  const [authEntry, setAuthEntry] = useState(() => {
    const p = new URLSearchParams(window.location.search)
    return p.has('reset') || p.has('verify') || p.has('ref')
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

  const loadPosts = useCallback(async (v: View, showSkeleton = false) => {
    if (showSkeleton) setPostsLoading(true)
    try {
      if (v.kind === 'home') setPosts(await api<Post[]>('/api/posts'))
      else if (v.kind === 'group') setPosts(await api<Post[]>(`/api/groups/${v.group.id}/posts`))
      else if (v.kind === 'profile') setPosts(await api<Post[]>(`/api/users/${v.userId}/posts`))
      else if (v.kind === 'saved') setPosts(await api<Post[]>('/api/saved'))
      else if (v.kind === 'search') setPosts((await api<{ posts: Post[] }>(`/api/search?q=${encodeURIComponent(v.q)}`)).posts)
    } finally {
      if (showSkeleton) setPostsLoading(false)
    }
  }, [])

  const go = useCallback(async (v: View) => {
    setView(v)
    window.scrollTo({ top: 0 })
    const ok = await act(() => loadPosts(v, true), 'Could not load posts')
    if (!ok) setPosts([])
  }, [loadPosts])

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
    try {
      const found = (await api<{ users: User[] }>(`/api/search?q=${encodeURIComponent(target.username)}`)).users
      const match = found.find((u) => u.username.toLowerCase() === target.username)
      if (match) { void go({ kind: 'profile', userId: match.id }); return }
    } catch { /* fall through to feed */ }
    void act(() => loadPosts({ kind: 'home' }), 'Could not load your feed')
  }, [go, goFreelance, loadPosts])

  const meRef = useRef<User | null>(null)
  useEffect(() => { meRef.current = me }, [me])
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

  // Boot: only a 401 from /api/me itself clears the session. Loading
  // ends as soon as /api/me settles; feed + side loads run after and
  // fail independently without signing the user out.
  useEffect(() => {
    api<User>('/api/me')
      .then((user) => {
        setMe(user)
        if (shareTarget) void applyShareTarget(shareTarget)
        else void act(() => loadPosts({ kind: 'home' }), 'Could not load your feed')
        void refreshSide()
      })
      .catch((e: unknown) => {
        if ((e as { status?: number })?.status === 401) setMe(null)
        else toast('Could not check your session — check your connection and reload', 'error')
      })
      .finally(() => setLoading(false))
  }, [loadPosts, refreshSide, shareTarget, applyShareTarget])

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
    setMe(user)
    const target = shareTarget ?? captureShareTarget()
    if (target) void applyShareTarget(target)
    else void act(() => loadPosts({ kind: 'home' }), 'Could not load your feed')
    void refreshSide()
  }

  async function openChat(person: User) {
    setChatWith(person)
    await act(async () => {
      setMessages(await api<Message[]>(`/api/messages/${person.id}`))
    }, 'Could not load messages')
  }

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
    if (authMode || authEntry) return (
      <div className="relative">
        {!authEntry && (
          <button onClick={() => setAuthMode(null)}
            className="absolute left-4 top-4 z-10 inline-flex min-h-11 items-center rounded-full border border-slate-300 bg-white/90 px-4 py-2 text-sm font-bold text-slate-800 backdrop-blur hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900/90 dark:text-white dark:hover:bg-slate-800">
            ← KudiCircle home
          </button>
        )}
        <ErrorBoundary>
          <Suspense fallback={<div className="min-h-dvh bg-slate-50 px-5 py-8 dark:bg-slate-950"><div className="mx-auto max-w-md"><ViewSkeleton label="Loading sign-in…" /></div></div>}>
            <AuthScreen onAuthed={onAuthed} initialMode={authMode ?? (refEntry ? 'signup' : 'login')} />
          </Suspense>
        </ErrorBoundary>
      </div>
    )
    return (
      <ErrorBoundary>
        <Suspense fallback={<div className="min-h-dvh bg-slate-50 px-5 py-8 dark:bg-slate-950"><div className="mx-auto max-w-6xl"><ViewSkeleton label="Loading KudiCircle…" /></div></div>}>
          <Landing onSignup={() => setAuthMode('signup')} onLogin={() => setAuthMode('login')} />
        </Suspense>
      </ErrorBoundary>
    )
  }

  return (
    <div className="min-h-dvh overflow-x-clip bg-slate-50 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <a href="#main-content" className="skip-link">Skip to content</a>
      <header className="sticky top-0 z-10 border-b border-slate-200 bg-white/90 backdrop-blur dark:border-slate-800 dark:bg-slate-950/90">
        <div className="relative mx-auto flex max-w-6xl flex-wrap items-center gap-x-2 gap-y-2 pb-2 pl-[max(0.75rem,env(safe-area-inset-left))] pr-[max(0.75rem,env(safe-area-inset-right))] pt-[max(0.5rem,env(safe-area-inset-top))] sm:px-5 md:gap-3 md:pb-3 md:pt-[max(0.75rem,env(safe-area-inset-top))]">
          <button onClick={() => go({ kind: 'home' })} className="order-1 flex min-h-11 shrink-0 items-center gap-2 text-base font-extrabold text-slate-900 sm:text-lg md:order-1 dark:text-white">
            <span aria-hidden="true" className="grid h-8 w-8 place-items-center rounded-full bg-gradient-to-br from-amber-400 to-orange-600 text-white sm:h-9 sm:w-9">◉</span>
            KudiCircle
          </button>
          <nav aria-label="Primary" className="hidden gap-1 text-sm font-semibold md:order-2 md:flex">
            {([
              ['Feed', { kind: 'home' }], ['Groups', { kind: 'groups' }], ['Saved', { kind: 'saved' }],
              ['Events', { kind: 'events' }], ['Marketplace', { kind: 'marketplace' }],
              ['Freelance', { kind: 'freelance' }], ['Wallet', { kind: 'wallet' }], ['Fees', { kind: 'fees' }], ['Discover', { kind: 'more', tab: 'discover' }], ['Work', { kind: 'more', tab: 'work' }], ['Social', { kind: 'more', tab: 'social' }], ['Security', { kind: 'more', tab: 'security' }], ['Settings', { kind: 'more', tab: 'settings' }],
              ['My profile', { kind: 'profile', userId: me.id }],
              ...(me.isAdmin ? [['Admin', { kind: 'admin' }] as [string, View]] : []),
            ] as [string, View][]).map(([label, target]) => {
              const active = view.kind === target.kind && (target.kind !== 'profile' || view.kind !== 'profile' || view.userId === me.id)
              return (
                <button key={label} onClick={() => go(target)} aria-current={active ? 'page' : undefined}
                  className={`min-h-11 rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800 ${active ? 'bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200' : ''}`}>
                  {NAV_KEYS[label] ? t(NAV_KEYS[label]) : label}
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
              <input type="search" inputMode="search" enterKeyHint="search" autoComplete="off" aria-label={t('nav.search')} value={searchQ} onChange={(e) => setSearchQ(e.target.value)} placeholder={t('nav.searchPlaceholder')} className="min-h-11 w-full min-w-0 rounded-full border border-slate-300 py-1.5 pl-10 pr-11 text-base outline-none focus:border-amber-500 md:w-44 md:text-sm dark:border-slate-700 dark:bg-slate-800 [&::-webkit-search-cancel-button]:hidden" />
              {searchQ && (
                <button type="button" aria-label={t('nav.clearSearch')} onClick={() => setSearchQ('')} className="touch-target absolute right-0 top-1/2 -translate-y-1/2 rounded-full text-slate-500 dark:text-slate-400">✕</button>
              )}
            </div>
            <button type="submit" className="min-h-11 shrink-0 rounded-full bg-amber-500 px-4 py-1.5 text-sm font-bold text-white active:bg-amber-700 md:hidden">{t('nav.search')}</button>
          </form>
          <div className="order-2 ml-auto md:relative md:order-4 md:ml-0" ref={notifsRef}>
            <button aria-label={unread > 0 ? `Notifications, ${unread} unread` : 'Notifications'} aria-expanded={showNotifs} onClick={() => {
              const opening = !showNotifs
              setShowNotifs(opening)
              if (opening) void act(async () => { await api('/api/notifications/read', { method: 'POST' }); setUnread(0) }, 'Could not mark notifications as read')
            }} className="touch-target relative shrink-0 rounded-full border border-slate-300 px-3 py-1.5 dark:border-slate-700">
              <span aria-hidden="true">🔔</span>{unread > 0 && <span className="absolute -right-1 -top-1 grid h-5 min-w-5 place-items-center rounded-full bg-red-500 px-1 text-[11px] font-bold text-white">{unread > 99 ? '99+' : unread}</span>}
            </button>
            {showNotifs && (
              /* Mobile: full-width sheet anchored to the header container
                 (the bell wrapper is static below md), so it can never
                 spill off-screen. Desktop: original bell dropdown. */
              <div role="dialog" aria-label={t('nav.notifications')} className="absolute inset-x-3 top-full z-40 mt-2 max-h-[min(32rem,calc(100dvh-11rem))] overflow-y-auto overscroll-contain rounded-3xl border border-slate-200 bg-white p-4 pb-[max(1rem,env(safe-area-inset-bottom))] shadow-xl sm:inset-x-5 md:inset-x-auto md:right-0 md:max-h-96 md:w-80 md:pb-4 dark:border-slate-800 dark:bg-slate-900">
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
                      <button className={chip} onClick={() => { setShowNotifs(false); go({ kind: 'profile', userId: me.id }) }}>🎁 Invite friends</button>
                    </div>
                  </div>
                )}
                <ul className="mt-2 space-y-1 text-sm">
                  {notifs.map((n) => (
                    <li key={n.id} className={n.read ? 'text-slate-500' : 'font-semibold text-slate-900 dark:text-white'}>
                      <button className="block min-h-11 w-full break-words rounded-2xl px-3 py-2.5 text-left hover:bg-slate-100 active:bg-slate-200 dark:hover:bg-slate-800 dark:active:bg-slate-700" onClick={() => { setShowNotifs(false); go({ kind: 'profile', userId: n.actorId }) }}>
                        {n.text}
                        <span className="mt-0.5 block text-xs font-normal text-slate-400">{n.createdAt} UTC</span>
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
          <div className="order-6 shrink-0 md:order-5"><LanguageToggle compact /></div>
          <span className="order-7 hidden min-w-0 items-center gap-2 text-sm font-semibold md:order-6 md:flex"><Avatar user={me} size="h-8 w-8" /><span className="max-w-32 truncate">{me.name}</span>{me.isAdmin && <span className="rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 dark:bg-amber-950">admin</span>}</span>
          <button onClick={async () => {
            await act(() => api('/api/auth/logout', { method: 'POST' }), 'Could not sign out on the server')
            meRef.current = null
            setAuthMode(null); setMe(null)
          }} className="order-4 min-h-11 shrink-0 rounded-full border border-slate-300 px-3 py-1.5 text-sm font-semibold sm:px-4 md:order-7 dark:border-slate-700">{t('nav.signOut')}</button>
        </div>
      </header>

      <ErrorBoundary fallback={null}>
        <Suspense fallback={null}><AnnouncementBanner /><MaintenanceNotice /><OnlineIndicator /><KeyboardShortcutsHelp /></Suspense>
      </ErrorBoundary>
      {me.emailVerified === false && (
        <div className="mx-auto mt-4 flex max-w-6xl flex-wrap items-center gap-3 px-5">
          <p className="flex-1 rounded-2xl bg-amber-50 px-4 py-3 text-sm font-semibold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
            Please verify your email address — check your inbox (and spam) for the verification link.
          </p>
          <button className={chip} onClick={async () => { try { const r = await api<{ message: string }>('/api/auth/resend-verification', { method: 'POST' }); toast(r.message, 'success') } catch (e) { toast(e instanceof Error ? e.message : 'Could not resend', 'error') } }}>Resend link</button>
        </div>
      )}
      <main id="main-content" tabIndex={-1} className="mx-auto grid max-w-6xl gap-6 px-5 pt-8 pb-[calc(6.75rem+env(safe-area-inset-bottom))] outline-none md:pb-8 lg:grid-cols-[minmax(0,1fr)_320px]">
        <section className="min-w-0">
          {view.kind === 'home' && (
            <OnboardingChecklist onNavigate={(target: OnboardingTarget) =>
              goFreelance({ tab: target === 'freelance:jobs' ? 'jobs' : 'mine' })} />
          )}
          {view.kind === 'home' && <StoryTray me={me} goProfile={(id) => go({ kind: 'profile', userId: id })} />}
          {view.kind === 'home' && <MemoriesCard me={me} reload={async () => { await loadPosts(view); await refreshSide() }} goProfile={(id) => go({ kind: 'profile', userId: id })} />}
          {view.kind === 'home' && newCount > 0 && (
            <button onClick={() => { setNewCount(0); void act(() => loadPosts({ kind: 'home' }), 'Could not refresh your feed') }} className="mb-4 w-full rounded-full bg-amber-500 py-2.5 text-sm font-bold text-white shadow">
              ↑ {newCount} new post{newCount === 1 ? '' : 's'} — tap to refresh
            </button>
          )}
          {view.kind === 'events' && <EventsView me={me} />}
          {view.kind === 'marketplace' && <MarketplaceView me={me} openChat={openChat} goProfile={(id) => go({ kind: 'profile', userId: id })} />}
          {view.kind === 'freelance' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading freelance…" />}><FreelanceView me={me} target={freelanceTarget} onTargetConsumed={clearFreelanceTarget} goProfile={(id) => go({ kind: 'profile', userId: id })} openChat={(u) => openChat(u as User)} /></Suspense></ErrorBoundary>}
          {view.kind === 'wallet' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading wallet…" />}><WalletView me={me} /></Suspense></ErrorBoundary>}
          {view.kind === 'admin' && me.isAdmin && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading admin dashboard…" />}><AdminDashboard /><AdminOpsDashboard /></Suspense></ErrorBoundary>}
          {view.kind === 'fees' && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading fees…" />}><FeesPage /></Suspense></ErrorBoundary>}
          {view.kind === 'more' && (<>
            <nav aria-label="More sections" className="mb-4 flex flex-wrap gap-2">
              {([['discover','Discover'],['work','Work'],['social','Social'],['security','Security'],['verified','Verified ✓'],['settings','Settings']] as [string,string][]).map(([tab,label]) => (
                <button key={tab} onClick={() => go({ kind: 'more', tab })} aria-current={view.tab === tab ? 'page' : undefined}
                  className={`min-h-11 rounded-full px-4 py-2 text-sm font-bold ${view.tab === tab ? 'bg-amber-500 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>{NAV_KEYS[label] ? t(NAV_KEYS[label]) : label}</button>
              ))}
            </nav>
            <ErrorBoundary>
              <Suspense fallback={<ViewSkeleton label="Loading…" />}>
                {view.tab === 'discover' && <DiscoveryHub user={me} />}
                {view.tab === 'work' && <WorkHub user={me} />}
                {view.tab === 'social' && <SocialHub user={me} />}
                {view.tab === 'security' && <SecurityCenter user={me} />}
                {view.tab === 'verified' && <VerifiedBadgePage />}
                {view.tab === 'settings' && <PlatformHub user={me} />}
              </Suspense>
            </ErrorBoundary></>
          )}
          {view.kind === 'groups' && <GroupsView groups={groups} refresh={refreshSide} open={(g) => go({ kind: 'group', group: g })} />}
          {view.kind === 'group' && (
            <div className={`${card} mb-6`}>
              <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">{view.group.name}</h1>
              <p className="mt-1 break-words text-sm">{view.group.description}</p>
              <p className="mt-2 text-xs text-slate-500">{view.group.members} members · created by {view.group.owner}</p>
              <button onClick={() => void act(async () => { await api(`/api/groups/${view.group.id}/${view.group.joined ? 'leave' : 'join'}`, { method: 'POST' }); await refreshSide(); await go({ kind: 'groups' }) }, view.group.joined ? 'Could not leave group' : 'Could not join group')} className={`${btn} mt-3`}>
                {view.group.joined ? 'Leave group' : 'Join group'}
              </button>
            </div>
          )}
          {view.kind === 'profile' && <ProfileView me={me} userId={view.userId} setMe={setMe} openChat={openChat} refreshSide={refreshSide} goProfile={(id) => go({ kind: 'profile', userId: id })} goFreelance={() => goFreelance()} goAdmin={() => go({ kind: 'admin' })} goHome={() => go({ kind: 'home' })} />}
          {view.kind === 'saved' && <h1 className="mb-6 text-2xl font-extrabold text-slate-900 dark:text-white">Saved posts</h1>}
          {view.kind === 'search' && <SearchView q={view.q} posts={posts} goProfile={(id) => go({ kind: 'profile', userId: id })} />}

          {(view.kind === 'home' || (view.kind === 'group' && view.group.joined) || (view.kind === 'profile' && view.userId === me.id)) && (
            <Composer me={me} groupId={view.kind === 'group' ? view.group.id : 0} onPosted={async () => { await loadPosts(view) }} />
          )}

          {postsLoading && view.kind !== 'groups' && view.kind !== 'events' && view.kind !== 'marketplace' && view.kind !== 'freelance' && view.kind !== 'wallet' && view.kind !== 'admin' && view.kind !== 'fees'
            ? <ViewSkeleton label="Loading posts…" />
            : <>
              {view.kind !== 'groups' && view.kind !== 'search' && view.kind !== 'events' && view.kind !== 'marketplace' && view.kind !== 'freelance' && view.kind !== 'wallet' && view.kind !== 'admin' && view.kind !== 'fees' && (
                <PostList me={me} posts={posts} reload={async () => { await loadPosts(view); await refreshSide() }} goProfile={(id) => go({ kind: 'profile', userId: id })}
                  empty={view.kind === 'home' ? (
                    <GuidedEmptyState icon="👋" title="Your feed is quiet — start something"
                      hint="Introduce yourself, browse open jobs, or invite friends to KudiCircle (you both earn ₦500 after their first contract)."
                      actions={[
                        { label: '✍️ Write your first post', primary: true, onClick: focusComposer },
                        { label: '💼 Browse jobs', onClick: () => goFreelance({ tab: 'jobs' }) },
                        { label: '🎁 Invite friends', onClick: () => go({ kind: 'profile', userId: me.id }) },
                      ]} />
                  ) : view.kind === 'saved' ? (
                    <GuidedEmptyState icon="🔖" title="No saved posts yet"
                      hint="Tap Save on any post and it will wait for you here."
                      actions={[{ label: 'Browse your feed', primary: true, onClick: () => go({ kind: 'home' }) }]} />
                  ) : view.kind === 'profile' && view.userId === me.id ? (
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
              {view.kind === 'search' && <PostList me={me} posts={posts} reload={async () => loadPosts(view)} goProfile={(id) => go({ kind: 'profile', userId: id })}
                empty={<GuidedEmptyState icon="🔍" title={`No posts match “${view.q}”`}
                  hint="Try a shorter search, or browse what is happening instead."
                  actions={[
                    { label: 'Browse your feed', primary: true, onClick: () => go({ kind: 'home' }) },
                    { label: '💼 Browse jobs', onClick: () => goFreelance({ tab: 'jobs' }) },
                  ]} />} />}
            </>}
        </section>

        <aside aria-label="People, shoutbox and chat" className="min-w-0 space-y-6">
          <section className={card}>
            <h2 className="font-extrabold text-slate-900 dark:text-white">People</h2>
            {people.length === 0 && (
              <div className="mt-3">
                <p className="text-sm text-slate-500">No other members yet — your circle starts with one invite.</p>
                <button className={`${btn} mt-3`} onClick={() => go({ kind: 'profile', userId: me.id })}>🎁 Invite friends & earn ₦500</button>
              </div>
            )}
            <ul className="mt-3 space-y-3">
              {people.map((person) => (
                <li key={person.id} className="flex items-center gap-3">
                  <button aria-label={`View ${person.name}'s profile`} onClick={() => go({ kind: 'profile', userId: person.id })}><Avatar user={person} size="h-9 w-9" /></button>
                  <span className="min-w-0 flex-1">
                    <button onClick={() => go({ kind: 'profile', userId: person.id })} className="block truncate font-semibold text-slate-900 dark:text-white">{person.name}</button>
                    <span className="block truncate text-xs text-slate-500">@{person.username}{person.status ? ` · ${person.status}` : ''}{person.online ? ' · online' : ''}</span>
                  </span>
                  <button onClick={() => openChat(person)} className="rounded-full bg-amber-100 px-3.5 py-1.5 text-xs font-bold text-amber-700 dark:bg-amber-950 dark:text-amber-300">Message</button>
                </li>
              ))}
            </ul>
          </section>

          <Shoutbox shouts={shouts} refresh={refreshSide} goProfile={(id) => go({ kind: 'profile', userId: id })} />

          {chatWith && <ChatPanel me={me} person={chatWith} messages={messages} reload={() => openChat(chatWith)} />}
        </aside>
      </main>
      <MobileNav view={view} meId={me.id} go={go} />
    </div>
  )
}

function MobileNav({ view, meId, go }: { view: View; meId: number; go: (v: View) => Promise<void> }) {
  const { t } = useI18n()
  const items: { label: string; icon: string; target: View; active: boolean }[] = [
    { label: t('nav.feed'), icon: '🏠', target: { kind: 'home' }, active: view.kind === 'home' },
    { label: t('nav.freelance'), icon: '💼', target: { kind: 'freelance' }, active: view.kind === 'freelance' },
    { label: t('nav.wallet'), icon: '👛', target: { kind: 'wallet' }, active: view.kind === 'wallet' },
    { label: t('nav.market'), icon: '🛍️', target: { kind: 'marketplace' }, active: view.kind === 'marketplace' },
    { label: t('nav.more'), icon: '✦', target: { kind: 'more', tab: 'discover' }, active: view.kind === 'more' },
    { label: t('nav.profile'), icon: '👤', target: { kind: 'profile', userId: meId }, active: view.kind === 'profile' && view.userId === meId },
  ]
  return (
    <nav aria-label="Primary" className="fixed inset-x-0 bottom-0 z-30 border-t border-slate-200 bg-white/95 pb-[env(safe-area-inset-bottom)] backdrop-blur md:hidden dark:border-slate-800 dark:bg-slate-950/95">
      <ul className="mx-auto grid max-w-lg grid-cols-6">
        {items.map((item) => (
          <li key={item.label}>
            <button
              onClick={() => go(item.target)}
              aria-label={item.label}
              aria-current={item.active ? 'page' : undefined}
              className={`flex min-h-14 w-full flex-col items-center justify-center gap-0.5 px-1 py-1.5 text-[11px] font-semibold ${item.active ? 'text-amber-700 dark:text-amber-300' : 'text-slate-500 dark:text-slate-400'}`}
            >
              <span aria-hidden="true" className={`grid h-7 w-12 place-items-center rounded-full text-base leading-none ${item.active ? 'bg-amber-100 dark:bg-amber-950' : ''}`}>{item.icon}</span>
              {item.label}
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
  const [audience, setAudience] = useState('public')
  const [pollOn, setPollOn] = useState(false)
  const [pollOptions, setPollOptions] = useState(['', ''])
  const [busy, setBusy] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)
  async function post() {
    setBusy(true)
    try {
      await api('/api/posts', { method: 'POST', body: JSON.stringify({ body: draft, title, type: note ? 'note' : 'post', imageUrl, groupId, audience, pollOptions: pollOn ? pollOptions.filter((o) => o.trim()) : [] }) })
      setDraft(''); setTitle(''); setImageUrl(''); setNote(false); setPollOn(false); setPollOptions(['', '']); toast(note ? 'Note published' : 'Post published', 'success')
      await onPosted()
    } catch (e) { toast(e instanceof Error ? e.message : 'Could not post', 'error') } finally { setBusy(false) }
  }
  return (
    <div className={`${card} mb-6`}>
      {note && <input aria-label="Note title" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Note title" className={`${input} mb-3`} />}
      <textarea aria-label="Share something" value={draft} onChange={(e) => setDraft(e.target.value)} rows={note ? 6 : 3}
        placeholder={note ? 'Write your note…' : `What's on your mind, ${me.name.split(' ')[0]}?`}
        className="w-full resize-none rounded-2xl border border-slate-300 p-4 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
      {imageUrl && <img src={imageUrl} alt="Attached photo preview" loading="lazy" decoding="async" className="mt-3 aspect-[16/10] max-h-64 w-full rounded-2xl object-cover" />}
      {pollOn && (
        <div className="mt-3 space-y-2">
          {pollOptions.map((opt, i) => (
            <input key={i} aria-label={`Poll option ${i + 1}`} value={opt}
              onChange={(e) => setPollOptions(pollOptions.map((o, j) => j === i ? e.target.value : o))}
              placeholder={`Option ${i + 1}`} className={input} />
          ))}
          {pollOptions.length < 6 && <button onClick={() => setPollOptions([...pollOptions, ''])} className="text-xs font-semibold text-amber-600">+ Add option</button>}
        </div>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
          onChange={async (e) => { const f = e.target.files?.[0]; if (f) { try { setImageUrl(await upload(f)) } catch (err) { toast(err instanceof Error ? err.message : 'Upload failed', 'error') } } }} />
        <button onClick={() => fileRef.current?.click()} className={chip}>📷 Photo</button>
        <button onClick={() => setNote(!note)} className={`${chip} ${note ? 'bg-amber-500 text-white' : ''}`}>📝 Note</button>
        <button onClick={() => setPollOn(!pollOn)} className={`${chip} ${pollOn ? 'bg-amber-500 text-white' : ''}`}>📊 Poll</button>
        <select aria-label="Audience" value={audience} onChange={(e) => setAudience(e.target.value)} className="rounded-full bg-slate-100 px-3 py-1.5 text-sm font-semibold dark:bg-slate-800">
          <option value="public">🌍 Public</option>
          <option value="friends">👥 Friends</option>
          <option value="only_me">🔒 Only me</option>
        </select>
        {imageUrl && <button onClick={() => setImageUrl('')} className="text-xs font-semibold text-red-500">Remove photo</button>}
        <button onClick={post} disabled={busy || (!draft.trim() && !imageUrl) || (note && !title.trim()) || (pollOn && pollOptions.filter((o) => o.trim()).length < 2)} className={`${btn} ml-auto`}>{note ? 'Publish note' : 'Post'}</button>
      </div>
    </div>
  )
}

const REACTIONS: [string, string][] = [['like', '👍'], ['love', '❤️'], ['haha', '😆'], ['wow', '😮'], ['sad', '😢'], ['angry', '😠']]
const AUDIENCE_LABEL: Record<string, string> = { public: '🌍 Public', friends: '👥 Friends', only_me: '🔒 Only me' }

function PostList({ me, posts, reload, goProfile, empty }: { me: User; posts: Post[]; reload: () => Promise<void>; goProfile: (id: number) => void; empty?: ReactNode }) {
  const [openComments, setOpenComments] = useState<number | null>(null)
  const [comments, setComments] = useState<Comment[]>([])
  const [commentDraft, setCommentDraft] = useState('')
  const [replyTo, setReplyTo] = useState<Comment | null>(null)
  const [pickerFor, setPickerFor] = useState<number | null>(null)
  const [shareFor, setShareFor] = useState<number | null>(null)
  const [shareDraft, setShareDraft] = useState('')
  const [editFor, setEditFor] = useState<Post | null>(null)

  async function toggleComments(postId: number) {
    if (openComments === postId) { setOpenComments(null); return }
    setOpenComments(postId); setReplyTo(null)
    await act(async () => {
      setComments(await api<Comment[]>(`/api/posts/${postId}/comments`))
    }, 'Could not load comments')
  }
  async function sendComment(postId: number) {
    if (!commentDraft.trim()) return
    await act(async () => {
      await api(`/api/posts/${postId}/comments`, { method: 'POST', body: JSON.stringify({ body: commentDraft, parentId: replyTo?.id ?? 0 }) })
      setCommentDraft(''); setReplyTo(null)
      setComments(await api<Comment[]>(`/api/posts/${postId}/comments`))
      await reload()
    }, 'Could not post comment')
  }
  if (posts.length === 0) return <>{empty ?? <EmptyState title="Nothing here yet." hint="Posts will appear here once there is something to show." />}</>

  const roots = comments.filter((c) => !c.parentId)
  const repliesOf = (id: number) => comments.filter((c) => c.parentId === id)

  return (
    <div className="space-y-4">
      {posts.map((p) => {
        const totalReactions = Object.values(p.reactions ?? {}).reduce((a, b) => a + b, 0)
        const topReactions = REACTIONS.filter(([kind]) => (p.reactions?.[kind] ?? 0) > 0)
        return (
        <article key={p.id} className={card}>
          <div className="flex items-center gap-3">
            <button aria-label={`View ${p.author}'s profile`} onClick={() => goProfile(p.authorId)}><Avatar user={{ name: p.author, avatarUrl: p.authorAvatar }} /></button>
            <div className="min-w-0">
              <button onClick={() => goProfile(p.authorId)} className="font-bold text-slate-900 dark:text-white">{p.author}</button>
              <span className="ml-1.5 text-xs text-slate-400">@{p.authorUsername}</span>
              {p.authorStatus && <span className="ml-2 text-xs text-slate-500">· {p.authorStatus}</span>}
              <p className="text-xs text-slate-500">{p.createdAt} UTC · {AUDIENCE_LABEL[p.audience] ?? p.audience}{p.editedAt ? ' · edited' : ''}{p.groupName ? ` · in ${p.groupName}` : ''}{p.type === 'note' ? ' · note' : ''}{p.sharedPost ? ' · shared a post' : ''}</p>
            </div>
            <span className="ml-auto flex items-center gap-3">
              <ReportBlockMenu targetType="post" targetId={p.id} ownerId={p.authorId} meId={me.id} ownerName={p.author} onBlocked={() => void reload()} />
              {p.authorId === me.id && <button onClick={() => setEditFor(editFor?.id === p.id ? null : p)} className="text-xs font-semibold text-slate-500">Edit</button>}
              {(p.authorId === me.id || me.isAdmin) && (
                <button onClick={() => void act(async () => { await api(`/api/posts/${p.id}`, { method: 'DELETE' }); await reload() }, 'Could not delete post')} className="text-xs font-semibold text-red-500">Delete</button>
              )}
            </span>
          </div>

          {editFor?.id === p.id
            ? <EditPost post={p} done={async () => { setEditFor(null); await reload() }} />
            : <>
              {p.title && <h2 className="mt-4 text-xl font-extrabold text-slate-900 dark:text-white">{p.title}</h2>}
              {p.body && <p className="mt-3 whitespace-pre-wrap break-words leading-relaxed"><RichText text={p.body} /></p>}
              {p.imageUrl && <img src={p.imageUrl} alt={p.title ? `Photo for ${p.title}` : `Photo shared by ${p.author}`} loading="lazy" decoding="async" className="mt-4 aspect-[16/10] max-h-[28rem] w-full rounded-2xl object-cover" />}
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
            <button onClick={() => setPickerFor(pickerFor === p.id ? null : p.id)}
              className={`rounded-full px-4 py-1.5 text-sm font-semibold ${p.myReaction ? 'bg-amber-500 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>
              {p.myReaction ? `${REACTIONS.find(([k]) => k === p.myReaction)?.[1]} ${p.myReaction}` : '👍 React'} · {totalReactions}
            </button>
            {pickerFor === p.id && (
              <span className="absolute -top-11 left-0 z-10 flex gap-1 rounded-full border border-slate-200 bg-white px-2 py-1 shadow-lg dark:border-slate-700 dark:bg-slate-900">
                {REACTIONS.map(([kind, emoji]) => (
                  <button key={kind} title={kind} aria-label={`React ${kind}`}
                    onClick={() => void act(async () => { await api(`/api/posts/${p.id}/react`, { method: 'POST', body: JSON.stringify({ kind }) }); setPickerFor(null); await reload() }, 'Could not react')}
                    className={`rounded-full px-1.5 text-xl transition hover:scale-125 ${p.myReaction === kind ? 'bg-amber-100 dark:bg-amber-950' : ''}`}>{emoji}</button>
                ))}
              </span>
            )}
            <button onClick={() => toggleComments(p.id)} className={chip}>Comments ({p.comments})</button>
            <button onClick={() => { setShareFor(shareFor === p.id ? null : p.id); setShareDraft('') }} className={chip}>↗ Share{p.shares ? ` (${p.shares})` : ''}</button>
            <button onClick={() => void act(async () => { await api(`/api/posts/${p.id}/save`, { method: 'POST' }); await reload() }, 'Could not save post')} className={`rounded-full px-4 py-1.5 text-sm font-semibold ${p.saved ? 'bg-slate-900 text-white dark:bg-white dark:text-slate-900' : 'bg-slate-100 dark:bg-slate-800'}`}>{p.saved ? 'Saved' : 'Save'}</button>
          </div>

          {shareFor === p.id && (
            <div className="mt-3 flex gap-2">
              <input aria-label="Share comment" value={shareDraft} onChange={(e) => setShareDraft(e.target.value)} placeholder="Say something about this (optional)…"
                className="min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
              <button onClick={async () => {
                try { await api(`/api/posts/${p.id}/share`, { method: 'POST', body: JSON.stringify({ body: shareDraft }) }); setShareFor(null); await reload() }
                catch (e) { toast(e instanceof Error ? e.message : 'Could not share', 'error') }
              }} className="rounded-full bg-amber-500 px-4 py-2 text-sm font-bold text-white">Share now</button>
            </div>
          )}

          {openComments === p.id && (
            <div className="mt-4 space-y-3 border-t border-slate-200 pt-4 dark:border-slate-800">
              {roots.map((c) => (
                <div key={c.id}>
                  <p className="text-sm">
                    <button onClick={() => goProfile(c.authorId)} className="font-bold text-slate-900 dark:text-white">{c.author}</button>
                    <span className="ml-1 text-xs text-slate-400">@{c.username}</span>{': '}<RichText text={c.body} />
                    <button onClick={() => setReplyTo(c)} className="ml-2 text-xs font-semibold text-amber-600">Reply</button>
                    <ReportBlockMenu targetType="comment" targetId={c.id} ownerId={c.authorId} meId={me.id} ownerName={c.author} />
                  </p>
                  <div className="ml-6 mt-1.5 space-y-1.5 border-l-2 border-slate-100 pl-3 dark:border-slate-800">
                    {repliesOf(c.id).map((r) => (
                      <p key={r.id} className="text-sm">
                        <button onClick={() => goProfile(r.authorId)} className="font-bold text-slate-900 dark:text-white">{r.author}</button>
                        <span className="ml-1 text-xs text-slate-400">@{r.username}</span>{': '}<RichText text={r.body} />
                        <ReportBlockMenu targetType="comment" targetId={r.id} ownerId={r.authorId} meId={me.id} ownerName={r.author} />
                      </p>
                    ))}
                  </div>
                </div>
              ))}
              {replyTo && (
                <p className="text-xs text-slate-500">Replying to <strong>{replyTo.author}</strong>
                  <button onClick={() => setReplyTo(null)} className="ml-2 font-semibold text-red-500">cancel</button></p>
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
    </div>
  )
}

function SharedEmbed({ post, goProfile, meId }: { post: Post; goProfile: (id: number) => void; meId: number }) {
  return (
    <div className="mt-4 rounded-2xl border border-slate-200 p-4 dark:border-slate-800">
      <div className="flex items-center gap-2.5">
        <button aria-label={`View ${post.author}'s profile`} onClick={() => goProfile(post.authorId)}><Avatar user={{ name: post.author, avatarUrl: post.authorAvatar }} size="h-8 w-8" /></button>
        <span className="text-sm">
          <button onClick={() => goProfile(post.authorId)} className="font-bold text-slate-900 dark:text-white">{post.author}</button>
          <span className="ml-1.5 text-xs text-slate-400">@{post.authorUsername} · {post.createdAt} UTC</span>
        </span>
        <span className="ml-auto"><ReportBlockMenu targetType="post" targetId={post.id} ownerId={post.authorId} meId={meId} ownerName={post.author} /></span>
      </div>
      {post.title && <h3 className="mt-2.5 font-extrabold text-slate-900 dark:text-white">{post.title}</h3>}
      {post.body && <p className="mt-1.5 whitespace-pre-wrap break-words text-sm leading-relaxed"><RichText text={post.body} /></p>}
      {post.imageUrl && <img src={post.imageUrl} alt={`Photo shared by ${post.author}`} loading="lazy" decoding="async" className="mt-3 aspect-[16/10] max-h-80 w-full rounded-xl object-cover" />}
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
  return (
    <div>
      <h1 className="mb-6 text-2xl font-extrabold text-slate-900 dark:text-white">Groups</h1>
      <div className={`${card} mb-6`}>
        <h2 className="font-extrabold text-slate-900 dark:text-white">Create a group</h2>
        <input aria-label="Group name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Group name" className={`${input} mt-3`} />
        <input aria-label="Group description" value={description} onChange={(e) => setDescription(e.target.value)} placeholder="What is it about?" className={`${input} mt-2`} />
        <button disabled={!name.trim()} onClick={() => void act(async () => { await api('/api/groups', { method: 'POST', body: JSON.stringify({ name, description }) }); setName(''); setDescription(''); await refresh() }, 'Could not create group')} className={`${btn} mt-3`}>Create group</button>
      </div>
      <div className="space-y-4">
        {groups.length === 0 && <EmptyState title="No groups yet." hint="Start the first one above." />}
        {groups.map((g) => (
          <article key={g.id} className={card}>
            <button onClick={() => open(g)} className="text-lg font-extrabold text-slate-900 dark:text-white">{g.name}</button>
            <p className="mt-1 text-sm">{g.description}</p>
            <p className="mt-2 text-xs text-slate-500">{g.members} members · by {g.owner}</p>
            <div className="mt-3 flex gap-2">
              <button onClick={() => open(g)} className={chip}>Open</button>
              <button onClick={() => void act(async () => { await api(`/api/groups/${g.id}/${g.joined ? 'leave' : 'join'}`, { method: 'POST' }); await refresh() }, g.joined ? 'Could not leave group' : 'Could not join group')} className={btn}>{g.joined ? 'Leave' : 'Join'}</button>
            </div>
          </article>
        ))}
      </div>
    </div>
  )
}

function ProfileView({ me, userId, setMe, openChat, refreshSide, goProfile, goFreelance, goAdmin, goHome }: {
  me: User; userId: number; setMe: (u: User) => void; openChat: (u: User) => void; refreshSide: () => Promise<void>; goProfile: (id: number) => void; goFreelance: () => void; goAdmin: () => void; goHome: () => void
}) {
  const [freelancer, setFreelancer] = useState<{ headline: string; ratingAvg: number; ratingCount: number; completedCount: number } | null>(null)
  useEffect(() => {
    api<{ headline: string; ratingAvg: number; ratingCount: number; completedCount: number }>(`/api/freelancers/${userId}`)
      .then(setFreelancer).catch(() => setFreelancer(null))
  }, [userId])
  const [profile, setProfile] = useState<User | null>(null)
  const [profileError, setProfileError] = useState(false)
  const [wall, setWall] = useState<Comment[]>([])
  const [wallDraft, setWallDraft] = useState('')
  const [editing, setEditing] = useState(false)
  const [form, setForm] = useState({ name: '', bio: '', location: '', status: '', username: '' })
  const fileRef = useRef<HTMLInputElement>(null)
  const load = useCallback(async () => {
    const [u, w] = await Promise.all([api<User>(`/api/users/${userId}`), api<Comment[]>(`/api/users/${userId}/wall`)])
    setProfile(u); setWall(w)
    setForm({ name: u.name, bio: u.bio, location: u.location, status: u.status, username: u.username })
  }, [userId])
  useEffect(() => {
    setProfileError(false)
    load().catch(() => { setProfile(null); setProfileError(true) })
  }, [load])
  if (profileError) return <p role="alert" className={`${card} mb-6`}>Could not load this profile — check your connection and try again.</p>
  if (!profile) return <p className={`${card} mb-6`}>Loading profile…</p>
  const isMe = profile.id === me.id
  return (
    <div className={`${card} mb-6`}>
      <div className="flex flex-wrap items-center gap-4">
        <Avatar user={profile} size="h-20 w-20" />
        <div className="min-w-0 flex-1">
          <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">{profile.name}{profile.isAdmin && <span className="ml-2 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 dark:bg-amber-950">admin</span>}</h1>
          <p className="text-sm text-slate-500">@{profile.username} · {profile.followers} follower{profile.followers === 1 ? '' : 's'} · {profile.following} following</p>
          {profile.status && <p className="text-sm font-semibold text-amber-600">{profile.status}</p>}
          <p className="break-words text-sm">{profile.bio}</p>
          <p className="text-xs text-slate-500">{profile.location}{profile.online ? ' · online now' : ''}</p>
        </div>
      </div>
      <div className="mt-4 flex flex-wrap gap-2">
        {isMe && <>
          <button onClick={() => setEditing(!editing)} className={chip}>Edit profile</button>
          <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
            onChange={(e) => {
              const f = e.target.files?.[0]
              if (!f) return
              void act(async () => {
                const formData = new FormData(); formData.append('image', f)
                const res = await fetch('/api/me/avatar', { method: 'POST', body: formData, signal: AbortSignal.timeout(30000) })
                const data = await res.json().catch(() => ({}))
                if (!res.ok) {
                  if (res.status === 401) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT))
                  throw new Error((data as { error?: string }).error ?? 'Avatar upload failed')
                }
                setMe(data as User); await load(); await refreshSide()
              }, 'Could not upload avatar')
            }} />
          <button onClick={() => fileRef.current?.click()} className={chip}>📷 Avatar</button>
          <button onClick={async () => {
            try { await undismissOnboarding(); toast('Getting-started checklist is back on your feed', 'success'); goHome() }
            catch (e) { toast(e instanceof Error ? e.message : 'Could not restore the checklist', 'error') }
          }} className={chip}>🚀 Getting started</button>
        </>}
        <ShareButtons
          path={`/share/profile/${profile.username || profile.id}`}
          label={isMe ? 'Share my profile' : `Share ${profile.name}'s profile`}
          text={isMe
            ? `Find me on KudiCircle — @${profile.username}. Social, freelancing and escrow in one place:`
            : `${profile.name} (@${profile.username}) on KudiCircle:`}
        />
        {!isMe && <>
          {profile.friendStatus === 'none' && <button onClick={() => void act(async () => { await api(`/api/friends/${profile.id}`, { method: 'POST' }); await load() }, 'Could not send friend request')} className={btn}>Add friend</button>}
          {profile.friendStatus === 'pending_out' && <span className={chip}>Request sent</span>}
          {profile.friendStatus === 'pending_in' && <button onClick={() => void act(async () => { await api(`/api/friends/${profile.id}/accept`, { method: 'POST' }); await load() }, 'Could not accept friend request')} className={btn}>Accept friend request</button>}
          {profile.friendStatus === 'accepted' && <span className={chip}>Friends ✓</span>}
          <button onClick={() => void act(async () => { await api(`/api/users/${profile.id}/follow`, { method: 'POST' }); await load(); await refreshSide() }, profile.isFollowing ? 'Could not unfollow' : 'Could not follow')}
            className={profile.isFollowing ? chip : btn}>{profile.isFollowing ? 'Following ✓' : 'Follow'}</button>
          <button onClick={() => openChat(profile)} className={chip}>Message</button>
          <ReportBlockMenu targetType="user" targetId={profile.id} ownerId={profile.id} meId={me.id} ownerName={profile.name} onBlocked={() => void refreshSide()} />
          <button onClick={() => void act(async () => { await api(`/api/users/${profile.id}/poke`, { method: 'POST' }); toast(`You poked ${profile.name}`, 'success') }, 'Could not poke')} className={chip}>👉 Poke</button>
          {me.isAdmin && <button onClick={() => { if (confirm(`Ban ${profile.name}?`)) void act(async () => { await api(`/api/admin/users/${profile.id}/ban`, { method: 'POST', body: JSON.stringify({ banned: true }) }); await refreshSide(); toast('User banned', 'success') }, 'Could not ban user') }} className="rounded-full bg-red-100 px-4 py-1.5 text-sm font-semibold text-red-600 dark:bg-red-950">Ban user</button>}
        </>}
      </div>
      {editing && isMe && (
        <div className="mt-4 space-y-2">
          <input aria-label="Name" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="Name" className={input} />
          <input aria-label="Username" value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} placeholder="Username (lowercase, for @mentions)" className={input} />
          <input aria-label="Status" value={form.status} onChange={(e) => setForm({ ...form, status: e.target.value })} placeholder="Status / mood" className={input} />
          <input aria-label="Bio" value={form.bio} onChange={(e) => setForm({ ...form, bio: e.target.value })} placeholder="Bio" className={input} />
          <input aria-label="Location" value={form.location} onChange={(e) => setForm({ ...form, location: e.target.value })} placeholder="Location" className={input} />
          <button onClick={async () => { try { const u = await api<User>('/api/me', { method: 'PATCH', body: JSON.stringify(form) }); setMe(u); setEditing(false); await load(); await refreshSide() } catch (e) { toast(e instanceof Error ? e.message : 'Could not save', 'error') } }} className={btn}>Save profile</button>
        </div>
      )}
      {freelancer && (
        <button onClick={goFreelance} className="mt-5 block w-full rounded-2xl bg-amber-50 px-4 py-3 text-left dark:bg-amber-950">
          <span className="font-extrabold text-amber-700 dark:text-amber-300">💼 Freelancer:</span>{' '}
          <span className="font-semibold">{freelancer.headline}</span>
          <span className="block text-xs text-slate-500">
            {freelancer.ratingCount > 0 ? `★ ${freelancer.ratingAvg.toFixed(1)} (${freelancer.ratingCount} reviews) · ` : ''}
            {freelancer.completedCount} completed contracts · View in Freelance →
          </span>
        </button>
      )}
      {isMe && me.isAdmin && (
        <button onClick={goAdmin} className="mt-5 block w-full rounded-2xl bg-amber-50 px-4 py-3 text-left font-semibold text-amber-700 dark:bg-amber-950 dark:text-amber-300">
          🛡️ Admin dashboard — analytics, queues and recent signups →
        </button>
      )}
      {isMe && (
        <div className="mt-5 space-y-4">
          <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading referrals…" />}><ReferralCard /></Suspense></ErrorBoundary>
          <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading notification settings…" />}><PushSettingsCard /></Suspense></ErrorBoundary>
        </div>
      )}
      {isMe && <ErrorBoundary><Suspense fallback={<ViewSkeleton label="Loading signed-in devices…" />}><SessionsCard /></Suspense></ErrorBoundary>}
      <div className="mt-6 border-t border-slate-200 pt-4 dark:border-slate-800">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Wall</h2>
        <div className="mt-3 space-y-2">
          {wall.length === 0 && <p className="text-sm text-slate-500">No wall comments yet.</p>}
          {wall.map((c) => (
            <p key={c.id} className="text-sm">
              <button onClick={() => goProfile(c.authorId)} className="font-bold text-slate-900 dark:text-white">{c.author}:</button> {c.body}
              <ReportBlockMenu targetType="wall_comment" targetId={c.id} ownerId={c.authorId} meId={me.id} ownerName={c.author} />
              <span className="block text-xs text-slate-400">{c.createdAt} UTC</span>
            </p>
          ))}
        </div>
        <div className="mt-3 flex gap-2">
          <input aria-label={`Write on ${isMe ? 'your' : profile.name + "'s"} wall`} value={wallDraft} onChange={(e) => setWallDraft(e.target.value)} placeholder={`Write on ${isMe ? 'your' : profile.name + "'s"} wall…`} className="min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <button onClick={() => { if (!wallDraft.trim()) return; void act(async () => { await api(`/api/users/${profile.id}/wall`, { method: 'POST', body: JSON.stringify({ body: wallDraft }) }); setWallDraft(''); await load() }, 'Could not sign wall') }} className="rounded-full bg-slate-900 px-4 py-2 text-sm font-bold text-white dark:bg-white dark:text-slate-900">Sign wall</button>
        </div>
      </div>
      <h2 className="mb-4 mt-6 font-extrabold text-slate-900 dark:text-white">Posts by {profile.name}</h2>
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
                <button aria-label={`View ${u.name}'s profile`} onClick={() => goProfile(u.id)} className="flex min-h-11 w-full items-center gap-3 rounded-2xl px-2 py-1.5 text-left hover:bg-slate-100 active:bg-slate-200 dark:hover:bg-slate-800 dark:active:bg-slate-700">
                  <Avatar user={u} size="h-9 w-9" />
                  <span className="min-w-0">
                    <span className="block truncate font-semibold text-slate-900 dark:text-white">{u.name}</span>
                    <span className="block truncate text-xs text-slate-500">@{u.username}{u.status ? ` · ${u.status}` : ''}</span>
                  </span>
                </button>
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
        <button onClick={() => void send()} className="rounded-full bg-amber-500 px-4 py-2 text-sm font-bold text-white">Shout</button>
      </div>
    </section>
  )
}

function ChatPanel({ me, person, messages, reload }: { me: User; person: User; messages: Message[]; reload: () => Promise<void> }) {
  const [draft, setDraft] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)
  async function send() {
    if (!draft.trim()) return
    await act(async () => {
      await api(`/api/messages/${person.id}`, { method: 'POST', body: JSON.stringify({ body: draft }) })
      setDraft('')
      await reload()
    }, 'Could not send message')
  }
  return (
    <section className={card} aria-live="polite">
      <div className="flex items-center gap-2">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Chat with {person.name}</h2>
        <span className="ml-auto"><ReportBlockMenu targetType="user" targetId={person.id} ownerId={person.id} meId={me.id} ownerName={person.name} /></span>
      </div>
      <div className="mt-4 max-h-72 space-y-2 overflow-y-auto">
        {messages.length === 0 && (
          <div className="rounded-2xl border border-dashed border-slate-300 p-4 text-center dark:border-slate-700">
            <p aria-hidden="true" className="text-2xl">💬</p>
            <p className="mt-1 text-sm font-bold text-slate-900 dark:text-white">No messages with {person.name.split(' ')[0]} yet</p>
            <p className="mt-0.5 text-xs text-slate-500">A short hello and what you need (or offer) gets replies fastest.</p>
            <button className={`${btn} mt-3`} onClick={() => {
              setDraft(`Hi ${person.name.split(' ')[0]}! `)
              inputRef.current?.focus()
            }}>👋 Start with a hello</button>
          </div>
        )}
        {messages.map((m) => (
          <div key={m.id} className={m.fromId === me.id ? 'flex justify-end' : 'flex items-start gap-1'}>
            <p className={`max-w-[85%] break-words rounded-2xl px-3.5 py-2 text-sm ${m.fromId === me.id ? 'bg-amber-500 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>{m.body}</p>
            {m.fromId !== me.id && (
              <ReportBlockMenu targetType="message" targetId={m.id} ownerId={m.fromId} meId={me.id} ownerName={person.name} />
            )}
          </div>
        ))}
      </div>
      <div className="mt-4 flex gap-2">
        <input ref={inputRef} value={draft} onChange={(e) => setDraft(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && send()} aria-label={`Message ${person.name}`} placeholder="Message…" className="min-w-0 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        <button onClick={send} className="rounded-full bg-amber-500 px-4 py-2 text-sm font-bold text-white">Send</button>
      </div>
      <button onClick={reload} className="mt-3 text-xs font-semibold text-slate-500">Refresh messages</button>
    </section>
  )
}

function StoryTray({ me, goProfile }: { me: User; goProfile: (id: number) => void }) {
  const [stories, setStories] = useState<Story[]>([])
  const [viewing, setViewing] = useState<Story | null>(null)
  const [draft, setDraft] = useState('')
  const [imageUrl, setImageUrl] = useState('')
  const [adding, setAdding] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)
  const load = useCallback(async () => { setStories(await api<Story[]>('/api/stories')) }, [])
  useEffect(() => { load().catch(() => setStories([])) }, [load])
  // one tray entry per author (their latest story), unseen first
  const byAuthor = new Map<number, Story>()
  for (const st of stories) if (!byAuthor.has(st.authorId)) byAuthor.set(st.authorId, st)
  const tray = [...byAuthor.values()].sort((a, b) => Number(a.viewed) - Number(b.viewed))
  async function open(st: Story) {
    setViewing(st)
    await api(`/api/stories/${st.id}/view`, { method: 'POST' }).catch(() => {})
    await load().catch(() => {})
  }
  return (
    <div className={`${card} mb-6`}>
      <div className="flex gap-4 overflow-x-auto pb-1">
        <button onClick={() => setAdding(!adding)} className="flex w-16 shrink-0 flex-col items-center gap-1.5 text-xs font-semibold">
          <span className="grid h-14 w-14 place-items-center rounded-full border-2 border-dashed border-amber-500 text-2xl text-amber-600">+</span>
          Your story
        </button>
        {tray.map((st) => (
          <button key={st.id} onClick={() => open(st)} className="flex w-16 shrink-0 flex-col items-center gap-1.5 text-xs font-semibold">
            <span className={`rounded-full p-0.5 ${st.viewed ? 'bg-slate-300 dark:bg-slate-700' : 'bg-gradient-to-tr from-amber-400 to-orange-600'}`}>
              <Avatar user={{ name: st.author, avatarUrl: st.authorAvatar }} size="h-14 w-14" />
            </span>
            <span className="w-full truncate text-center">{st.authorId === me.id ? 'You' : st.author.split(' ')[0]}</span>
          </button>
        ))}
        {tray.length === 0 && <p className="self-center text-sm text-slate-500">No stories yet — they last 24 hours.</p>}
      </div>
      {adding && (
        <div className="mt-4 space-y-2">
          <input aria-label="Story text" value={draft} onChange={(e) => setDraft(e.target.value)} maxLength={280} placeholder="Story text…" className={input} />
          {imageUrl && <img src={imageUrl} alt="Story photo preview" loading="lazy" decoding="async" className="aspect-[16/10] max-h-48 w-full rounded-2xl object-cover" />}
          <div className="flex flex-wrap gap-2">
            <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
              onChange={async (e) => { const f = e.target.files?.[0]; if (f) { try { setImageUrl(await upload(f)) } catch (err) { toast(err instanceof Error ? err.message : 'Upload failed', 'error') } } }} />
            <button onClick={() => fileRef.current?.click()} className={chip}>📷 Photo</button>
            <button disabled={!draft.trim() && !imageUrl} onClick={() => void act(async () => {
              await api('/api/stories', { method: 'POST', body: JSON.stringify({ body: draft, imageUrl }) })
              setDraft(''); setImageUrl(''); setAdding(false); await load()
            }, 'Could not post story')} className={btn}>Post story (24h)</button>
          </div>
        </div>
      )}
      {viewing && (
        <div role="dialog" aria-modal="true" aria-label={`Story by ${viewing.author}`} className="fixed inset-0 z-40 grid place-items-center overflow-y-auto bg-black/70 px-5 py-6" onClick={() => setViewing(null)}>
          <div className="w-full max-w-sm rounded-3xl bg-slate-900 p-5 text-white" onClick={(e) => e.stopPropagation()}>
            <div className="flex items-center gap-3">
              <Avatar user={{ name: viewing.author, avatarUrl: viewing.authorAvatar }} size="h-10 w-10" />
              <span className="min-w-0 flex-1">
                <button onClick={() => { setViewing(null); goProfile(viewing.authorId) }} className="block truncate font-bold">{viewing.author}</button>
                <span className="block text-xs text-slate-400">@{viewing.username} · {viewing.createdAt} UTC{viewing.authorId === me.id ? ` · ${viewing.views} views` : ''}</span>
              </span>
              <button aria-label="Close story" onClick={() => setViewing(null)} className="touch-target rounded-full text-xl">✕</button>
            </div>
            {viewing.imageUrl && <img src={viewing.imageUrl} alt={`Story photo by ${viewing.author}`} decoding="async" className="mt-4 aspect-[4/5] max-h-[60vh] w-full rounded-2xl object-cover" />}
            {viewing.body && <p className="mt-4 whitespace-pre-wrap break-words text-lg font-semibold"><RichText text={viewing.body} /></p>}
            {viewing.authorId === me.id && (
              <button onClick={() => void act(async () => { await api(`/api/stories/${viewing.id}`, { method: 'DELETE' }); setViewing(null); await load() }, 'Could not delete story')}
                className="mt-4 text-sm font-semibold text-red-400">Delete story</button>
            )}
          </div>
        </div>
      )}
    </div>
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
          <input aria-label="Location" value={form.location} onChange={(e) => setForm({ ...form, location: e.target.value })} placeholder="Location" className={`${input} min-w-40 flex-1`} />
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
                <button onClick={() => void act(async () => { await api(`/api/events/${e.id}`, { method: 'DELETE' }); await load() }, 'Could not delete event')} className="text-xs font-semibold text-red-500">Delete</button>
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
  const [form, setForm] = useState({ title: '', description: '', priceNaira: '', category: 'general', imageUrl: '' })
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
          <input aria-label="Price in naira" type="number" min="0" step="1" inputMode="numeric" value={form.priceNaira} onChange={(e) => setForm({ ...form, priceNaira: e.target.value.replace(/[^0-9]/g, '') })} placeholder="Price (₦, whole naira)" className="w-44 rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <select aria-label="Category" value={form.category} onChange={(e) => setForm({ ...form, category: e.target.value })} className="rounded-2xl border border-slate-300 px-4 py-2.5 capitalize dark:border-slate-700 dark:bg-slate-800">
            {CATEGORIES.map((c) => <option key={c} value={c}>{c}</option>)}
          </select>
          <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
            onChange={async (e) => { const f = e.target.files?.[0]; if (f) { try { setForm({ ...form, imageUrl: await upload(f) }) } catch (err) { toast(err instanceof Error ? err.message : 'Upload failed', 'error') } } }} />
          <button onClick={() => fileRef.current?.click()} className={chip}>📷 Photo</button>
        </div>
        {form.imageUrl && <img src={form.imageUrl} alt="Listing photo preview" loading="lazy" decoding="async" className="mt-3 aspect-[16/10] max-h-48 w-full rounded-2xl object-cover" />}
        <button disabled={!form.title.trim() || form.priceNaira === ''} onClick={async () => {
          const priceNaira = Number(form.priceNaira)
          if (!Number.isInteger(priceNaira) || priceNaira < 0) { toast('Price must be a whole number of naira (0 or more)', 'error'); return }
          try {
            await api('/api/listings', { method: 'POST', body: JSON.stringify({ ...form, priceNaira }) })
            setForm({ title: '', description: '', priceNaira: '', category: 'general', imageUrl: '' }); toast('Listing published', 'success'); await load()
          } catch (e) { toast(e instanceof Error ? e.message : 'Could not create listing', 'error') }
        }} className={`${btn} mt-3`}>Publish listing</button>
      </div>
      <div className="mb-4 flex flex-wrap gap-2">
        <input aria-label="Search listings" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search listings…" className="min-w-44 flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        <select aria-label="Filter category" value={category} onChange={(e) => setCategory(e.target.value)} className="rounded-full border border-slate-300 px-4 py-2 text-sm capitalize dark:border-slate-700 dark:bg-slate-800">
          <option value="">All categories</option>
          {CATEGORIES.map((c) => <option key={c} value={c}>{c}</option>)}
        </select>
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        {listings.length === 0 && <div className="sm:col-span-2"><EmptyState title="No listings match." hint="Try another search, or be the first to sell." /></div>}
        {listings.map((l) => (
          <article key={l.id} className={card}>
            {l.imageUrl && <img src={l.imageUrl} alt={`Photo of ${l.title}`} loading="lazy" decoding="async" width={640} height={352} className={`mb-3 h-44 w-full rounded-2xl object-cover ${l.sold ? 'opacity-50 grayscale' : ''}`} />}
            <p className="text-xl font-extrabold text-slate-900 dark:text-white">₦{l.priceNaira.toLocaleString()}{l.sold && <span className="ml-2 rounded-full bg-red-100 px-2 py-0.5 text-xs font-bold text-red-600 dark:bg-red-950">SOLD</span>}</p>
            <h2 className="mt-1 font-bold text-slate-900 dark:text-white">{l.title}</h2>
            {l.description && <p className="mt-1 text-sm">{l.description}</p>}
            <p className="mt-2 text-xs capitalize text-slate-500">{l.category} · {l.createdAt} UTC</p>
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <button onClick={() => goProfile(l.sellerId)} className="flex items-center gap-2 text-sm font-semibold">
                <Avatar user={{ name: l.seller, avatarUrl: l.sellerAvatar }} size="h-7 w-7" />{l.seller}
              </button>
              {l.sellerId !== me.id && !l.sold && (
                <button onClick={() => openChat({ id: l.sellerId, name: l.seller, username: l.username, avatarUrl: l.sellerAvatar } as User)} className={`${btn} ml-auto`}>Message seller</button>
              )}
              <ReportBlockMenu targetType="listing" targetId={l.id} ownerId={l.sellerId} meId={me.id} ownerName={l.seller} onBlocked={() => void load()} />
              {l.sellerId === me.id && <>
                <button onClick={() => void act(async () => { await api(`/api/listings/${l.id}`, { method: 'PATCH', body: JSON.stringify({ sold: !l.sold }) }); await load() }, l.sold ? 'Could not mark available' : 'Could not mark sold')} className={`${chip} ml-auto`}>{l.sold ? 'Mark available' : 'Mark sold'}</button>
                <button onClick={() => void act(async () => { await api(`/api/listings/${l.id}`, { method: 'DELETE' }); await load() }, 'Could not delete listing')} className="text-xs font-semibold text-red-500">Delete</button>
              </>}
            </div>
          </article>
        ))}
      </div>
    </div>
  )
}

