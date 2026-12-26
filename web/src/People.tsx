import { useEffect, useMemo, useState } from 'react'
import { InfiniteSentinel, ViewSkeleton, act, api, btn, btnGhost, card, chip, input, responsiveImg, toast, useInfiniteList } from './ui'
import { GuidedEmptyState } from './Onboarding'
import type { ChatPeer } from './Messages'
import { BadgeChips } from './Badges'

// Dedicated Find People page (/people). App owns routing; this module
// owns the directory list, search/filter, and the friend/follow/message
// actions on each person.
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

type Filter = 'all' | 'online' | 'friends'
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
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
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
          toast(e instanceof Error && e.message ? e.message : 'Could not load people', 'error')
        }
      })
    return () => { cancelled = true }
  }, [me.id, reloadKey])

  const counts = useMemo(() => ({
    all: people?.length ?? 0,
    online: people?.filter((p) => p.online).length ?? 0,
    friends: people?.filter((p) => p.friendStatus === 'accepted').length ?? 0,
  }), [people])

  const visible = useMemo(() => {
    if (!people) return []
    const q = query.trim().toLowerCase().replace(/^@/, '')
    return people
      .filter((p) => filter === 'all'
        || (filter === 'online' ? p.online : p.friendStatus === 'accepted'))
      .filter((p) => !q || [p.name, p.username, p.headline, p.bio, p.location]
        .some((field) => field.toLowerCase().includes(q)))
      .sort((a, b) => Number(b.online) - Number(a.online)
        || a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }))
  }, [people, query, filter])

  const windowed = useInfiniteList(visible, 20, `${filter}:${query}`)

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
            className={`${chip} ${sizing}`}>Requested</button>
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
            {busyHere ? 'Accepting…' : 'Accept'}
          </button>
        )
      case 'accepted':
        // Static chip (like Profile), not a disabled button, so it
        // doesn't render faded by the disabled opacity.
        return <span className={`${chip} ${sizing}`}>Friends ✓</span>
      default:
        return (
          <button type="button" disabled={!!action} aria-busy={busyHere}
            aria-label={`Add ${person.name} as a friend`}
            className={`${btn} ${sizing}`}
            onClick={() => void runAction(person, 'friend', async () => {
              await api(`/api/friends/${person.id}`, { method: 'POST' })
              toast(`Friend request sent to ${person.name}`, 'success')
            }, 'Could not send friend request', { friendStatus: 'pending_out' })}>
            {busyHere ? 'Sending…' : 'Add Friend'}
          </button>
        )
    }
  }

  const inviteAction = {
    label: '🎁 Invite friends from your profile',
    primary: true,
    onClick: () => goProfile(me.id),
  }

  return (
    <div>
      <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">Find people</h1>
      <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
        {people === null
          ? 'Meet the KudiCircle community — add friends, follow people, or say hello.'
          : `${counts.all} ${counts.all === 1 ? 'person' : 'people'} on KudiCircle${counts.online > 0 ? ` · ${counts.online} online now` : ''}. Add friends, follow people, or say hello.`}
      </p>

      <div className="relative mt-4">
        <span aria-hidden="true" className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-sm">🔍</span>
        <input
          type="search" inputMode="search" enterKeyHint="search" autoComplete="off"
          aria-label="Search people by name, username, headline, bio or location"
          placeholder="Search name, @username, headline, location…"
          value={query} onChange={(e) => setQuery(e.target.value)}
          className={`${input} pl-11 pr-12 [&::-webkit-search-cancel-button]:hidden`}
        />
        {query && (
          <button type="button" aria-label="Clear people search" onClick={() => setQuery('')}
            className="touch-target absolute right-1 top-1/2 -translate-y-1/2 rounded-full text-slate-500 dark:text-slate-400">✕</button>
        )}
      </div>

      <div className="mt-3 flex flex-wrap gap-1.5" role="group" aria-label="Filter people">
        {([['all', 'All'], ['online', 'Online'], ['friends', 'Friends']] as [Filter, string][]).map(([key, label]) => (
          <button key={key} type="button" aria-pressed={filter === key}
            onClick={() => setFilter(key)}
            className={`min-h-11 rounded-full px-4 py-2 text-sm font-bold transition active:scale-[0.98] ${filter === key
              ? 'bg-amber-700 text-white'
              : 'border border-slate-200/80 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800'}`}>
            {key === 'online' && <span aria-hidden="true" className="mr-1.5 inline-block h-2 w-2 rounded-full bg-green-500 align-middle" />}
            {label}
            {people !== null && <span className="ml-1.5 font-semibold opacity-70">{counts[key]}</span>}
          </button>
        ))}
      </div>

      <div className="mt-4">
        {people === null && !loadError && <ViewSkeleton label="Loading people…" />}

        {loadError && people === null && (
          <div role="alert" className={`${card} text-center`}>
            <p className="font-extrabold text-slate-900 dark:text-white">People could not load.</p>
            <p className="mt-1 text-sm text-slate-500">Check your connection and try again.</p>
            <button type="button" className={`${btn} mt-4`} onClick={() => setReloadKey((k) => k + 1)}>
              Try again
            </button>
          </div>
        )}

        {people !== null && people.length === 0 && (
          <GuidedEmptyState icon="👥" title="No other members yet"
            hint="Your circle starts with one invite — share your profile link and you both earn ₦500 after their first contract."
            actions={[inviteAction]} />
        )}

        {people !== null && people.length > 0 && visible.length === 0 && (
          <GuidedEmptyState icon="🔍"
            title={query.trim()
              ? `No people match “${query.trim()}”`
              : filter === 'online' ? 'Nobody is online right now'
              : 'No friends yet'}
            hint={filter === 'friends' && !query.trim()
              ? 'Send a friend request and accepted friends will show up here.'
              : 'Try a different search or filter — or invite someone new to KudiCircle.'}
            actions={[
              {
                label: 'Show everyone', primary: true,
                onClick: () => { setQuery(''); setFilter('all') },
              },
              inviteAction,
            ]} />
        )}

        {visible.length > 0 && (
          <ul className="list-stagger space-y-3" aria-label="People on KudiCircle">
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
                          {person.online && <span className="font-semibold text-green-700 dark:text-green-400">● Online now</span>}
                          {person.location && <span className="min-w-0 break-words">📍 {person.location}</span>}
                          {person.followers > 0 && (
                            <span>{person.followers.toLocaleString()} follower{person.followers === 1 ? '' : 's'}</span>
                          )}
                        </p>
                      )}
                    </div>
                  </div>

                  <div className="mt-3 grid grid-cols-2 gap-2 sm:grid-cols-3">
                    {friendButton(person)}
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
                      {action === 'follow' ? 'Updating…' : person.isFollowing ? 'Following ✓' : 'Follow'}
                    </button>
                    <button type="button" aria-label={`Message ${person.name}`}
                      className={`${btnGhost} col-span-2 w-full min-w-0 whitespace-nowrap px-1.5 text-xs min-[400px]:px-2 min-[400px]:text-[13px] sm:col-span-1 sm:text-sm`}
                      onClick={() => openChat({
                        id: person.id, name: person.name, username: person.username,
                        avatarUrl: person.avatarUrl, online: person.online, status: person.status,
                      })}>
                      Message
                    </button>
                  </div>
                </li>
              )
            })}
          </ul>
        )}
        <InfiniteSentinel sentinelRef={windowed.sentinelRef} hasMore={windowed.hasMore}
          showMore={windowed.showMore} label="Show more people" />
      </div>
    </div>
  )
}
