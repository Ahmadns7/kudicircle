import { useEffect, useMemo, useState } from 'react'
import { InfiniteSentinel, ViewSkeleton, act, api, btn, btnGhost, card, chip, input, responsiveImg, toast, useInfiniteList } from './ui'
import { GuidedEmptyState } from './Onboarding'
import type { ChatPeer } from './Messages'
import { BadgeChips } from './Badges'
import { useI18n } from './i18n'

// Dedicated Friends section (/people): three separate tabs — Friends,
// Requests, Find friends — so friend discovery lives in one place
// instead of cards scattered across the feed and other pages. App owns
// routing; this module owns the directory list, search within the
// active tab, and the friend/follow/message actions on each person.
//
// API contract: GET /api/users -> Person[] (headline/isDemo may be
// absent until the backend ships them, so both are optional here),
// POST /api/friends/{id}, POST /api/friends/{id}/accept,
// POST /api/users/{id}/follow (toggle).

export type FriendStatus = 'none' | 'pending_out' | 'pending_in' | 'accepted'

export type Person = {
  id: number; name: string; username: string
  bio: string; location: string; status: string
  headline: string; avatarUrl: string
  online: boolean; isAdmin: boolean; verified: boolean; isDemo: boolean
  friendStatus: FriendStatus
  followers: number; following: number; isFollowing: boolean
}

type Tab = 'friends' | 'requests' | 'find'
type BusyAction = 'friend' | 'follow'

function num(v: unknown): number { return typeof v === 'number' && Number.isFinite(v) ? v : 0 }
function str(v: unknown): string { return typeof v === 'string' ? v : '' }

/** Fill defaults so partial payloads (e.g. no headline/isDemo yet)
 *  never crash the page, and drop anything without a usable id. */
function normalizePeople(raw: unknown, meId: number): Person[] {
  const list = Array.isArray(raw)
    ? raw
    : (raw && typeof raw === 'object' && Array.isArray((raw as { users?: unknown }).users)
      ? (raw as { users: unknown[] }).users
      : [])
  const seen = new Set<number>()
  const people: Person[] = []
  for (const item of list) {
    const r = (item ?? {}) as Partial<Person> & { isVerified?: unknown }
    const id = num(r.id)
    // Exclude self defensively: the directory is other people, even if
    // the backend ever includes the viewer in /api/users.
    if (id <= 0 || id === meId || seen.has(id)) continue
    seen.add(id)
    const friendStatus = str(r.friendStatus)
    people.push({
      id,
      name: str(r.name) || str(r.username) || 'KudiCircle member',
      username: str(r.username),
      bio: str(r.bio), location: str(r.location), status: str(r.status),
      headline: str(r.headline), avatarUrl: str(r.avatarUrl),
      online: r.online === true, isAdmin: r.isAdmin === true,
      verified: r.verified === true || r.isVerified === true,
      isDemo: r.isDemo === true,
      friendStatus: friendStatus === 'pending_out' || friendStatus === 'pending_in'
        || friendStatus === 'accepted' ? friendStatus : 'none',
      followers: num(r.followers), following: num(r.following),
      isFollowing: r.isFollowing === true,
    })
  }
  return people
}

function isDemoPerson(person: Person): boolean {
  return person.isDemo
    || person.username.toLowerCase().startsWith('demo_')
    || person.name.includes('(Demo)')
}

function PersonAvatar({ person }: { person: Person }) {
  return (
    <span className="relative inline-block shrink-0">
      {person.avatarUrl
        ? <img src={person.avatarUrl} {...responsiveImg(person.avatarUrl, '56px', [112, 224])} alt="" width={112} height={112} loading="lazy" decoding="async" className="h-14 w-14 rounded-full object-cover" />
        : <span aria-hidden="true" className="grid h-14 w-14 place-items-center rounded-full bg-amber-100 text-xl font-extrabold text-amber-700 dark:bg-amber-950 dark:text-amber-300">{person.name.charAt(0).toUpperCase()}</span>}
      {person.online && (
        <span aria-hidden="true" className="absolute bottom-0 right-0 h-3.5 w-3.5 rounded-full border-2 border-white bg-green-500 dark:border-slate-900" />
      )}
    </span>
  )
}

export default function PeoplePage({ me, openChat, goProfile, refreshSide }: {
  me: { id: number; name: string; username: string }
  openChat: (peer: ChatPeer) => void
  goProfile: (id: number) => void
  refreshSide: () => Promise<void>
}) {
  const [people, setPeople] = useState<Person[] | null>(null)
  const [loadError, setLoadError] = useState(false)
  const [reloadKey, setReloadKey] = useState(0)
  const { lang } = useI18n()
  const ha = lang === 'ha'
  const tx = (en: string, haText: string) => (ha ? haText : en)
  const [query, setQuery] = useState('')
  const [tab, setTab] = useState<Tab>('friends')
  // Per-person busy state: one slow request never freezes the list.
  const [busy, setBusy] = useState<Record<number, BusyAction>>({})

  useEffect(() => {
    let cancelled = false
    setLoadError(false)
    api<unknown>('/api/users')
      .then((data) => { if (!cancelled) setPeople(normalizePeople(data, me.id)) })
      .catch((e: unknown) => {
        if (cancelled) return
        setLoadError(true)
        // 401s are toasted by App's session-expired listener.
        if ((e as { status?: number })?.status !== 401) {
          toast(e instanceof Error && e.message ? e.message : tx('Could not load people', 'Ba a iya loda mutane ba'), 'error')
        }
      })
    return () => { cancelled = true }
  }, [me.id, reloadKey])

  const counts = useMemo(() => ({
    friends: people?.filter((p) => p.friendStatus === 'accepted').length ?? 0,
    requests: people?.filter((p) => p.friendStatus === 'pending_in' || p.friendStatus === 'pending_out').length ?? 0,
    incoming: people?.filter((p) => p.friendStatus === 'pending_in').length ?? 0,
    find: people?.filter((p) => p.friendStatus === 'none').length ?? 0,
    online: people?.filter((p) => p.friendStatus === 'accepted' && p.online).length ?? 0,
  }), [people])

  const visible = useMemo(() => {
    if (!people) return []
    const q = query.trim().toLowerCase().replace(/^@/, '')
    return people
      .filter((p) => tab === 'friends' ? p.friendStatus === 'accepted'
        : tab === 'requests' ? (p.friendStatus === 'pending_in' || p.friendStatus === 'pending_out')
        : p.friendStatus === 'none')
      .filter((p) => !q || [p.name, p.username, p.headline, p.bio, p.location]
        .some((field) => field.toLowerCase().includes(q)))
      .sort((a, b) => Number(b.friendStatus === 'pending_in') - Number(a.friendStatus === 'pending_in')
        || Number(b.online) - Number(a.online)
        || a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }))
  }, [people, query, tab])

  const windowed = useInfiniteList(visible, 20, `${tab}:${query}`)

  function patchPerson(id: number, patch: Partial<Person>) {
    setPeople((prev) => prev?.map((p) => (p.id === id ? { ...p, ...patch } : p)) ?? prev)
  }

  async function runAction(person: Person, action: BusyAction, fn: () => Promise<void>, fallback: string,
    optimistic?: Partial<Person>) {
    if (busy[person.id]) return
    setBusy((prev) => ({ ...prev, [person.id]: action }))
    // Optimistic update (item 5); rolled back if the request fails.
    if (optimistic) patchPerson(person.id, optimistic)
    try {
      const ok = await act(fn, fallback)
      if (ok) void refreshSide()
      else if (optimistic) {
        const rollback: Partial<Person> = {}
        for (const k of Object.keys(optimistic) as (keyof Person)[]) {
          (rollback as Record<string, unknown>)[k] = person[k]
        }
        patchPerson(person.id, rollback)
      }
    } finally {
      setBusy((prev) => {
        const next = { ...prev }
        delete next[person.id]
        return next
      })
    }
  }

  function friendButton(person: Person) {
    const action = busy[person.id]
    const busyHere = action === 'friend'
    // Buttons sit three-across on a phone, so keep padding tight and
    // labels on one line; min-h-11 (from btn/chip) keeps 44px targets.
    const sizing = 'w-full min-w-0 whitespace-nowrap px-1.5 text-xs min-[400px]:px-2 min-[400px]:text-[13px] sm:text-sm'
    switch (person.friendStatus) {
      case 'pending_out':
        return (
          <button type="button" disabled aria-label={`Friend request sent to ${person.name}`}
            className={`${chip} ${sizing}`}>{tx('Requested', 'An aika')}</button>
        )
      case 'pending_in':
        return (
          <button type="button" disabled={!!action} aria-busy={busyHere}
            aria-label={`Accept ${person.name}'s friend request`}
            className={`${btn} ${sizing}`}
            onClick={() => void runAction(person, 'friend', async () => {
              await api(`/api/friends/${person.id}/accept`, { method: 'POST' })
              toast(`You and ${person.name} are now friends`, 'success')
            }, 'Could not accept friend request', { friendStatus: 'accepted' })}>
            {busyHere ? tx('Accepting…', 'Ana karɓa…') : tx('Accept', 'Karɓa')}
          </button>
        )
      case 'accepted':
        // Static chip (like Profile), not a disabled button, so it
        // doesn't render faded by the disabled opacity.
        return <span className={`${chip} ${sizing}`}>{tx('Friends ✓', 'Abokai ✓')}</span>
      default:
        return (
          <button type="button" disabled={!!action} aria-busy={busyHere}
            aria-label={`Add ${person.name} as a friend`}
            className={`${btn} ${sizing}`}
            onClick={() => void runAction(person, 'friend', async () => {
              await api(`/api/friends/${person.id}`, { method: 'POST' })
              toast(`Friend request sent to ${person.name}`, 'success')
            }, 'Could not send friend request', { friendStatus: 'pending_out' })}>
            {busyHere ? tx('Sending…', 'Ana aikawa…') : tx('Add Friend', 'Ƙara aboki')}
          </button>
        )
    }
  }

  const inviteAction = {
    label: tx('🎁 Invite friends from your profile', '🎁 Gayyaci abokai daga profile ɗinka'),
    primary: true,
    onClick: () => goProfile(me.id),
  }

  const tabs: { key: Tab; label: string; count: number; badge?: number }[] = [
    { key: 'friends', label: tx('Friends', 'Abokai'), count: counts.friends },
    { key: 'requests', label: tx('Requests', 'Buƙatu'), count: counts.requests, badge: counts.incoming },
    { key: 'find', label: tx('Find friends', 'Nemo abokai'), count: counts.find },
  ]

  return (
    <div>
      <div className="rounded-3xl bg-gradient-to-br from-amber-700 via-amber-600 to-orange-600 px-5 py-5 text-white shadow-[0_2px_10px_rgb(217_119_6/0.25)]">
        <h1 className="text-2xl font-extrabold">{tx('Friends', 'Abokai')}</h1>
        <p className="mt-1 max-w-xl text-sm text-amber-50">
          {tab === 'friends'
            ? tx('Your accepted friends in one place — message them from here.', 'Abokanka da aka karɓa a wuri ɗaya — aika musu saƙo daga nan.')
            : tab === 'requests'
              ? tx('Friend requests waiting for you, and ones you sent.', 'Buƙatun abota da ke jiranka, da waɗanda ka aika.')
              : tx('Discover members, add friends and follow people.', 'Gano membobi, ƙara abokai, bi mutane.')}
          {people !== null && counts.online > 0 && (
            <span className="font-semibold"> · {counts.online} {tx('friend(s) online now', 'aboki a online yanzu')}</span>
          )}
        </p>
      </div>

      <div className="mt-4 grid grid-cols-3 gap-1 rounded-full border border-slate-200/80 bg-white p-1 dark:border-slate-800 dark:bg-slate-900"
        role="tablist" aria-label={tx('Friends sections', 'Sassan abokai')}>
        {tabs.map(({ key, label, count, badge }) => (
          <button key={key} type="button" role="tab" aria-selected={tab === key}
            onClick={() => setTab(key)}
            className={`relative min-h-11 min-w-0 rounded-full px-1.5 py-2 text-[13px] font-bold transition active:scale-[0.98] min-[400px]:text-sm ${tab === key
              ? 'bg-amber-700 text-white'
              : 'text-slate-600 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800'}`}>
            <span className="block truncate">{label}</span>
            {people !== null && (
              <span className={`text-[11px] font-semibold ${tab === key ? 'text-amber-100' : 'text-slate-400'}`}>{count}</span>
            )}
            {!!badge && badge > 0 && (
              <span aria-label={`${badge} ${tx('new friend requests', 'sabbin buƙatun abota')}`}
                className="absolute -right-0.5 -top-1 grid h-5 min-w-5 place-items-center rounded-full bg-red-500 px-1 text-[11px] font-bold text-white">{badge}</span>
            )}
          </button>
        ))}
      </div>

      <div className="relative mt-3">
        <span aria-hidden="true" className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-sm">🔍</span>
        <input
          type="search" inputMode="search" enterKeyHint="search" autoComplete="off"
          aria-label={tx('Search in this section by name, username, headline, bio or location', 'Nema a wannan sashe da suna, username, headline, bio ko wuri')}
          placeholder={tx('Search name, @username, headline, location…', 'Nemi suna, @username, headline, wuri…')}
          value={query} onChange={(e) => setQuery(e.target.value)}
          className={`${input} pl-11 pr-12 [&::-webkit-search-cancel-button]:hidden`}
        />
        {query && (
          <button type="button" aria-label={tx('Clear people search', 'Goge neman mutane')} onClick={() => setQuery('')}
            className="touch-target absolute right-1 top-1/2 -translate-y-1/2 rounded-full text-slate-500 dark:text-slate-400">✕</button>
        )}
      </div>

      <div className="mt-4">
        {people === null && !loadError && <ViewSkeleton label={tx('Loading people…', 'Ana loda mutane…')} />}

        {loadError && people === null && (
          <div role="alert" className={`${card} text-center`}>
            <p className="font-extrabold text-slate-900 dark:text-white">{tx('People could not load.', 'Ba a iya loda mutane ba.')}</p>
            <p className="mt-1 text-sm text-slate-500">{tx('Check your connection and try again.', 'Duba haɗin ka, sake gwadawa.')}</p>
            <button type="button" className={`${btn} mt-4`} onClick={() => setReloadKey((k) => k + 1)}>
              {tx('Try again', 'Sake gwadawa')}
            </button>
          </div>
        )}

        {people !== null && visible.length === 0 && (
          <GuidedEmptyState icon={tab === 'find' ? '🧑‍🤝‍🧑' : tab === 'requests' ? '✉️' : '👥'}
            title={query.trim()
              ? tx(`No one matches “${query.trim()}” here`, `Babu wanda ya dace da “${query.trim()}” a nan`)
              : tab === 'friends' ? tx('No friends yet', 'Babu abokai tukuna')
              : tab === 'requests' ? tx('No friend requests', 'Babu buƙatun abota')
              : tx('No new people to add right now', 'Babu sabbin mutane da za a ƙara yanzu')}
            hint={query.trim()
              ? tx('Try a shorter search, or check another tab above.', 'Gwada nema gajere, ko duba wani tab a sama.')
              : tab === 'friends'
                ? tx('Find people you know in Find friends — accepted friends will show up here.', 'Nemo waɗanda ka sani a Nemo abokai — abokan da aka karɓa za su bayyana a nan.')
                : tab === 'requests'
                  ? tx('When someone sends you a friend request, it will wait for you here.', 'Idan wani ya aika maka buƙatar abota, za ta jira ka a nan.')
                  : tx('Invite someone new to KudiCircle — you both earn ₦500 after their first contract.', 'Gayyaci sabon mutum zuwa KudiCircle — dukanku za ku samu ₦500 bayan contract ɗinsa na farko.')}
            actions={query.trim()
              ? [{ label: tx('Clear search', 'Goge nema'), primary: true, onClick: () => setQuery('') }]
              : tab === 'find' ? [inviteAction]
              : [{ label: tx('🧑‍🤝‍🧑 Find friends', '🧑‍🤝‍🧑 Nemo abokai'), primary: true, onClick: () => setTab('find') }]} />
        )}

        {visible.length > 0 && (
          <ul className="list-stagger space-y-3" aria-label={tx('People in this section', 'Mutane a wannan sashe')}>
            {windowed.visible.map((person) => {
              const action = busy[person.id]
              const snippet = person.headline || person.status || person.bio
              const demo = isDemoPerson(person)
              return (
                <li key={person.id} className={`${card} list-in kc-cv`}>
                  <div className="flex items-start gap-3">
                    <button type="button" aria-label={`View ${person.name}'s profile`}
                      onClick={() => goProfile(person.id)}
                      className="kc-compact -m-1.5 shrink-0 rounded-full p-1.5">
                      <PersonAvatar person={person} />
                    </button>
                    <div className="min-w-0 flex-1">
                      <button type="button" onClick={() => goProfile(person.id)}
                        aria-label={`View ${person.name}'s profile`}
                        className="block min-h-11 w-full min-w-0 text-left">
                        <span className="flex min-w-0 items-center gap-1.5">
                          <span className="truncate font-extrabold text-slate-900 dark:text-white">{person.name}</span>
                          {person.verified && (
                            <span role="img" aria-label="Verified" title="Verified"
                              className="grid h-5 w-5 shrink-0 place-items-center rounded-full bg-sky-500 text-[11px] font-extrabold text-white">✓</span>
                          )}
                          {person.isAdmin && (
                            <span className="shrink-0 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 dark:bg-amber-950 dark:text-amber-300">admin</span>
                          )}
                          {demo && (
                            <span className="shrink-0 rounded-full border border-slate-300 px-2 py-0.5 text-xs font-bold text-slate-500 dark:border-slate-700 dark:text-slate-400">Demo</span>
                          )}
                        </span>
                        {person.username && (
                          <span className="block truncate text-sm text-slate-500 dark:text-slate-400">@{person.username}</span>
                        )}
                      </button>

                      <div className="mt-1"><BadgeChips userId={person.id} max={3} /></div>
                      {snippet && (
                        <p className={`mt-1 line-clamp-2 break-words text-sm ${person.headline
                          ? 'font-semibold text-slate-800 dark:text-slate-100'
                          : 'text-slate-600 dark:text-slate-300'}`}>
                          {snippet}
                        </p>
                      )}
                      {(person.location || person.online || person.followers > 0) && (
                        <p className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-slate-500 dark:text-slate-400">
                          {person.online && <span className="font-semibold text-green-700 dark:text-green-400">● {tx('Online now', 'A online yanzu')}</span>}
                          {person.location && <span className="min-w-0 break-words">📍 {person.location}</span>}
                          {person.followers > 0 && (
                            <span>{person.followers.toLocaleString()} {tx(person.followers === 1 ? 'follower' : 'followers', 'masu bi')}</span>
                          )}
                        </p>
                      )}
                    </div>
                  </div>

                  <div className={`mt-3 grid gap-2 ${person.friendStatus === 'accepted' ? 'grid-cols-2' : 'grid-cols-2'}`}>
                    {person.friendStatus === 'accepted' ? (
                      <button type="button" aria-label={`Message ${person.name}`}
                        className={`${btn} w-full min-w-0 whitespace-nowrap px-1.5 text-xs min-[400px]:px-2 min-[400px]:text-[13px] sm:text-sm`}
                        onClick={() => openChat({
                          id: person.id, name: person.name, username: person.username,
                          avatarUrl: person.avatarUrl, online: person.online, status: person.status,
                        })}>
                        {tx('Message', 'Saƙo')}
                      </button>
                    ) : friendButton(person)}
                    <button type="button" disabled={!!action} aria-busy={action === 'follow'}
                      aria-pressed={person.isFollowing}
                      aria-label={person.isFollowing ? `Unfollow ${person.name}` : `Follow ${person.name}`}
                      className={`${person.isFollowing ? chip : btnGhost} w-full min-w-0 whitespace-nowrap px-1.5 text-xs min-[400px]:px-2 min-[400px]:text-[13px] sm:text-sm`}
                      onClick={() => void runAction(person, 'follow', async () => {
                        await api(`/api/users/${person.id}/follow`, { method: 'POST' })
                        toast(person.isFollowing
                          ? `Unfollowed ${person.name}`
                          : `Following ${person.name}`, 'success')
                      }, person.isFollowing ? 'Could not unfollow' : 'Could not follow', {
                        isFollowing: !person.isFollowing,
                        followers: Math.max(0, person.followers + (person.isFollowing ? -1 : 1)),
                      })}>
                      {action === 'follow' ? tx('Updating…', 'Ana sabuntawa…') : person.isFollowing ? tx('Following ✓', 'Kana bi ✓') : tx('Follow', 'Bi')}
                    </button>
                  </div>
                </li>
              )
            })}
          </ul>
        )}
        <InfiniteSentinel sentinelRef={windowed.sentinelRef} hasMore={windowed.hasMore}
          showMore={windowed.showMore} label={tx('Show more people', 'Nuna ƙarin mutane')} />
      </div>
    </div>
  )
}
