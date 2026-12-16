import { useCallback, useEffect, useRef, useState } from 'react'
import { EmptyState, ViewSkeleton, api, btn, card, chip, input, toast } from './ui'

// Batch B (features 21-40): profiles & discovery hub.
// Completeness, availability/languages/timezone, response + repeat-client
// stats, endorsements, recommendations, portfolio pins, profile views /
// who-viewed-me, people you may know, trending skills, category tree,
// faceted search + recent searches + autocomplete, compare, saved
// collections, and a shareable profile card. Shared api/style helpers
// come from ui.tsx.

const smallChip = 'inline-flex items-center rounded-full bg-slate-100 px-2.5 py-1 text-xs font-semibold dark:bg-slate-800'

const err = (e: unknown) => toast(e instanceof Error ? e.message : 'Something went wrong', 'error')
const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })

type Extras = {
  userId: number; availability: string; nextAvailable: string; languages: string[]
  timezone: string; localTime?: string; utcOffset?: string; viewPrivacy?: string
}
type CheckItem = { key: string; label: string; done: boolean; points: number; earned: number; hint: string }
type Completeness = { userId: number; score: number; maxScore: number; items: CheckItem[] }
type SearchUser = {
  userId: number; name: string; username: string; avatarUrl: string; location: string; online: boolean
  headline: string; skills: string[]; availability: string; ratingAvg: number; ratingCount: number
  completedCount: number; minPriceKobo?: number
}
type SearchService = {
  id: number; freelancerId: number; freelancer: string; username: string; title: string
  description: string; skills: string[]; priceKobo: number; deliveryDays: number
  featured: boolean; ratingAvg: number; ratingCount: number
}
type SearchJob = {
  id: number; clientId: number; client: string; username: string; title: string
  description: string; skills: string[]; budgetKobo: number; deadline: string
  featured: boolean; ratingAvg: number; ratingCount: number
}
type SearchResult = {
  query: string; category: string; type: string; total: number
  users: SearchUser[]; services: SearchService[]; jobs: SearchJob[]
  facets: { categories: { name: string; count: number }[] }
}
type SkillAgg = { skill: string; category: string; freelancers: number; services: number; jobs: number; total: number; recent: number }
type Category = { name: string; freelancers: number; services: number; jobs: number; total: number; children: SkillAgg[] }
type Person = {
  userId: number; name: string; username: string; avatarUrl: string; headline: string
  mutualFriends: number; sharedSkills: string[]; reasons: string[]; score: number
}
type Recommendation = {
  id: number; authorId: number; author: string; username: string; avatarUrl: string
  subjectId: number; subject: string; body: string; status: string; createdAt: string
}
type CollectionItem = { itemType: string; itemId: number; title: string; subtitle: string; priceKobo?: number; createdAt: string }
type Collection = { id: number; name: string; createdAt: string; items: CollectionItem[] }
type PortfolioItem = { id: number; title: string; description: string; imageUrl: string; linkUrl: string }
type Summary = {
  userId: number; name: string; username: string; avatarUrl: string; location: string; online: boolean
  headline: string; skills: string[]; availability: string; nextAvailable: string; languages: string[]
  timezone: string; localTime?: string; ratingAvg: number; ratingCount: number; completedCount: number
  repeatClientRate: number; responseLabel: string; responseMedianMinutes: number; endorsements: number
  recommendations: number; profileViews: number; completeness: number; minPriceKobo?: number
  activeServices: number; pinnedPortfolio: PortfolioItem[]
}
type ShareCard = {
  userId: number; name: string; username: string; avatarUrl: string; headline: string
  skills: string[]; availability: string; ratingAvg: number; ratingCount: number
  completedCount: number; profilePath: string; summary: string; shareText: string
}

const AVAILABILITY_LABEL: Record<string, string> = {
  available: '🟢 Available', busy: '🟠 Busy', unavailable: '🔴 Unavailable', away: '⚪ Away',
}
const TIMEZONES = ['Africa/Lagos', 'Africa/Accra', 'Africa/Nairobi', 'Africa/Johannesburg',
  'Europe/London', 'Europe/Berlin', 'America/New_York', 'America/Chicago', 'America/Los_Angeles',
  'Asia/Dubai', 'Asia/Kolkata', 'Asia/Singapore', 'Asia/Tokyo', 'Australia/Sydney', 'UTC']

function localTimeLabel(extras: Extras | null): string {
  if (!extras?.timezone) return ''
  try {
    const time = new Intl.DateTimeFormat(undefined, {
      hour: 'numeric', minute: '2-digit', timeZone: extras.timezone,
    }).format(new Date())
    return `${time} local (${extras.timezone}${extras.utcOffset ? `, UTC${extras.utcOffset}` : ''})`
  } catch {
    return extras.timezone
  }
}

async function copyText(text: string, label: string) {
  try {
    await navigator.clipboard.writeText(text)
    toast(`${label} copied`, 'success')
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    document.body.appendChild(ta)
    ta.select()
    document.execCommand('copy')
    ta.remove()
    toast(`${label} copied`, 'success')
  }
}

function Stars({ avg, count }: { avg: number; count: number }) {
  if (!count) return <span className="text-xs text-slate-500">No ratings yet</span>
  return <span className="text-xs font-semibold text-amber-700">★ {avg.toFixed(1)} ({count})</span>
}

export default function DiscoveryHub({ user }: { user: any }) {
  const meId: number = user?.id ?? 0
  const [tab, setTab] = useState<'discover' | 'profile' | 'collections'>('discover')
  const [loading, setLoading] = useState(true)

  // Discover
  const [q, setQ] = useState('')
  const [category, setCategory] = useState('')
  const [kind, setKind] = useState('all')
  const [maxPrice, setMaxPrice] = useState('')
  const [minRating, setMinRating] = useState('')
  const [suggestions, setSuggestions] = useState<{ text: string; type: string; id?: number }[]>([])
  const [result, setResult] = useState<SearchResult | null>(null)
  const [recent, setRecent] = useState<{ id: number; query: string; category: string; kind: string }[]>([])
  const [categories, setCategories] = useState<Category[]>([])
  const [trending, setTrending] = useState<SkillAgg[]>([])
  const [people, setPeople] = useState<Person[]>([])
  const [compareIds, setCompareIds] = useState<number[]>([])
  const [compared, setCompared] = useState<Summary[]>([])

  // Selected profile
  const [selectedId, setSelectedId] = useState<number>(0)
  const [selExtras, setSelExtras] = useState<Extras | null>(null)
  const [selStats, setSelStats] = useState<any>(null)
  const [selRepeat, setSelRepeat] = useState<any>(null)
  const [selEndorsements, setSelEndorsements] = useState<any>(null)
  const [selRecs, setSelRecs] = useState<Recommendation[]>([])
  const [selPins, setSelPins] = useState<PortfolioItem[]>([])
  const [selViews, setSelViews] = useState<any>(null)
  const [selShare, setSelShare] = useState<ShareCard | null>(null)
  const [selSkills, setSelSkills] = useState<string[]>([])
  const [recDraft, setRecDraft] = useState('')
  const profileDetailRef = useRef<HTMLElement | null>(null)

  // The detail card renders above the search results, so on a phone tapping
  // a name in the results would otherwise open it off-screen (same bug class
  // as the jobs Apply/View proposals fix). Bring it into view when it opens.
  useEffect(() => {
    if (selectedId > 0 && selShare) {
      profileDetailRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    }
  }, [selectedId, selShare])

  // My profile
  const [completeness, setCompleteness] = useState<Completeness | null>(null)
  const [extras, setExtras] = useState<Extras | null>(null)
  const [extrasForm, setExtrasForm] = useState({ availability: '', nextAvailable: '', languages: '', timezone: '', viewPrivacy: 'visible' })
  const [viewers, setViewers] = useState<any[]>([])
  const [anonymousCount, setAnonymousCount] = useState(0)
  const [myViews, setMyViews] = useState<any>(null)
  const [myRecs, setMyRecs] = useState<{ aboutMe: Recommendation[]; requestsToWrite: Recommendation[]; writtenByMe: Recommendation[] }>(
    { aboutMe: [], requestsToWrite: [], writtenByMe: [] })
  const [myPortfolio, setMyPortfolio] = useState<PortfolioItem[]>([])
  const [pinnedIds, setPinnedIds] = useState<number[]>([])
  const [myShare, setMyShare] = useState<ShareCard | null>(null)

  // Collections
  const [collections, setCollections] = useState<Collection[]>([])
  const [newCollection, setNewCollection] = useState('')
  const [saveTarget, setSaveTarget] = useState<number>(0)

  const loadCollections = useCallback(async () => {
    const data = await api<{ collections: Collection[] }>('/api/discovery/me/collections')
    setCollections(data.collections)
    setSaveTarget((prev) => prev || data.collections[0]?.id || 0)
  }, [])
  const loadRecent = useCallback(async () => {
    const data = await api<{ searches: typeof recent }>('/api/discovery/me/recent-searches')
    setRecent(data.searches)
  }, [])
  const loadMyRecs = useCallback(async () => {
    setMyRecs(await api('/api/discovery/me/recommendations'))
  }, [])

  const runSearch = useCallback(async (overrides?: { q?: string; category?: string }) => {
    const params = new URLSearchParams()
    const query = overrides?.q ?? q
    const cat = overrides?.category ?? category
    if (query.trim()) params.set('q', query.trim())
    if (cat) params.set('category', cat)
    if (kind !== 'all') params.set('type', kind)
    if (maxPrice) params.set('maxPrice', maxPrice)
    if (minRating) params.set('minRating', minRating)
    setResult(await api<SearchResult>(`/api/discovery/search?${params.toString()}`))
    loadRecent().catch(() => {})
  }, [q, category, kind, maxPrice, minRating, loadRecent])

  useEffect(() => {
    let cancelled = false
    ;(async () => {
      try {
        const [comp, ex, cats, trend, pymk, viewerData, views, share, pins] = await Promise.all([
          api<Completeness>('/api/discovery/me/completeness'),
          api<Extras>('/api/discovery/me/profile-extras'),
          api<{ categories: Category[] }>('/api/discovery/categories'),
          api<{ skills: SkillAgg[] }>('/api/discovery/trending-skills?limit=15'),
          api<{ people: Person[] }>('/api/discovery/people-you-may-know'),
          api<{ viewers: any[]; anonymousCount: number }>('/api/discovery/me/viewers'),
          api<any>(`/api/discovery/users/${meId}/views`),
          api<ShareCard>(`/api/discovery/users/${meId}/share-card`),
          api<{ pinned: PortfolioItem[] }>(`/api/discovery/users/${meId}/portfolio-pins`),
        ])
        if (cancelled) return
        setCompleteness(comp); setExtras(ex); setCategories(cats.categories)
        setTrending(trend.skills); setPeople(pymk.people)
        setViewers(viewerData.viewers); setAnonymousCount(viewerData.anonymousCount)
        setMyViews(views); setMyShare(share)
        setPinnedIds(pins.pinned.map((p) => p.id))
        setExtrasForm({
          availability: ex.availability, nextAvailable: ex.nextAvailable,
          languages: ex.languages.join(', '), timezone: ex.timezone,
          viewPrivacy: ex.viewPrivacy ?? 'visible',
        })
        await Promise.all([loadCollections(), loadRecent(), loadMyRecs()])
        // Own portfolio (for pins) — 404 if no freelancer profile yet.
        try {
          const f = await api<{ portfolio: PortfolioItem[] }>(`/api/freelancers/${meId}`)
          if (!cancelled) setMyPortfolio(f.portfolio ?? [])
        } catch { /* no freelancer profile */ }
        if (!cancelled) await runSearch({ q: '', category: '' })
      } catch (e) {
        if (!cancelled) err(e)
      } finally {
        if (!cancelled) setLoading(false)
      }
    })()
    return () => { cancelled = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [meId])

  // Autocomplete (37), debounced.
  useEffect(() => {
    if (q.trim().length < 1) { setSuggestions([]); return }
    const t = window.setTimeout(() => {
      api<{ suggestions: typeof suggestions }>(`/api/discovery/suggest?q=${encodeURIComponent(q.trim())}`)
        .then((d) => setSuggestions(d.suggestions)).catch(() => setSuggestions([]))
    }, 250)
    return () => window.clearTimeout(t)
  }, [q])

  const openProfile = useCallback(async (id: number) => {
    setSelectedId(id)
    setRecDraft('')
    try {
      if (id !== meId) {
        api(`/api/discovery/users/${id}/view`, { method: 'POST', body: '{}' }).catch(() => {})
      }
      const [ex, stats, repeat, endorsements, recs, pins, views, share] = await Promise.all([
        api<Extras>(`/api/discovery/users/${id}/profile-extras`),
        api<any>(`/api/discovery/users/${id}/response-stats`),
        api<any>(`/api/discovery/users/${id}/repeat-clients`),
        api<any>(`/api/discovery/users/${id}/endorsements`),
        api<{ recommendations: Recommendation[] }>(`/api/discovery/users/${id}/recommendations`),
        api<{ pinned: PortfolioItem[] }>(`/api/discovery/users/${id}/portfolio-pins`),
        api<any>(`/api/discovery/users/${id}/views`),
        api<ShareCard>(`/api/discovery/users/${id}/share-card`),
      ])
      setSelExtras(ex); setSelStats(stats); setSelRepeat(repeat)
      setSelEndorsements(endorsements); setSelRecs(recs.recommendations)
      setSelPins(pins.pinned); setSelViews(views); setSelShare(share)
      setSelSkills(share.skills ?? [])
      window.scrollTo({ top: 0, behavior: 'smooth' })
    } catch (e) { err(e) }
  }, [meId])

  const saveToCollection = async (itemType: string, itemId: number) => {
    if (!saveTarget) { toast('Create a collection first (Collections tab)', 'error'); setTab('collections'); return }
    try {
      await api(`/api/discovery/me/collections/${saveTarget}/items`, {
        method: 'POST', body: JSON.stringify({ itemType, itemId }),
      })
      toast('Saved to collection', 'success')
      await loadCollections()
    } catch (e) { err(e) }
  }

  const toggleCompare = (id: number) => {
    setCompareIds((prev) => {
      if (prev.includes(id)) return prev.filter((x) => x !== id)
      if (prev.length >= 4) { toast('Compare up to 4 freelancers', 'error'); return prev }
      return [...prev, id]
    })
  }

  if (loading) return <ViewSkeleton label="Loading discovery…" />

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <h1 className="mr-2 text-2xl font-extrabold text-slate-900 dark:text-white">Discover</h1>
        {([['discover', 'Search & explore'], ['profile', 'My profile'], ['collections', 'Collections']] as const).map(([key, label]) => (
          <button key={key} onClick={() => setTab(key)} aria-pressed={tab === key}
            className={tab === key ? btn : chip}>{label}</button>
        ))}
      </div>

      {tab === 'discover' && (
        <>
          {/* 35 faceted search + 37 autocomplete + 36 recent searches */}
          <section className={card} aria-label="Search">
            <div className="relative">
              <label className="sr-only" htmlFor="disc-q">Search people, services and jobs</label>
              <input id="disc-q" value={q} onChange={(e) => setQ(e.target.value)}
                onKeyDown={(e) => { if (e.key === 'Enter') runSearch().catch(err) }}
                placeholder="Search people, services, jobs, skills…" className={input} autoComplete="off" />
              {suggestions.length > 0 && (
                <ul className="absolute inset-x-0 top-full z-10 mt-1 overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-lg dark:border-slate-700 dark:bg-slate-900" aria-label="Suggestions">
                  {suggestions.map((s, i) => (
                    <li key={`${s.type}-${s.text}-${i}`}>
                      <button className="flex min-h-11 w-full items-center justify-between px-4 text-left text-sm hover:bg-slate-50 dark:hover:bg-slate-800"
                        onClick={() => { setQ(s.text.replace(/^@/, '')); setSuggestions([]); runSearch({ q: s.text.replace(/^@/, '') }).catch(err) }}>
                        <span className="min-w-0 truncate">{s.text}</span><span className="shrink-0 text-xs capitalize text-slate-500">{s.type}</span>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
            <div className="mt-3 grid gap-2 sm:grid-cols-2 lg:grid-cols-5">
              <label className="text-xs font-semibold text-slate-500">Category / skill
                <select aria-label="Category" value={category} onChange={(e) => setCategory(e.target.value)} className={input}>
                  <option value="">All categories</option>
                  {categories.map((c) => (
                    <optgroup key={c.name} label={c.name}>
                      <option value={c.name}>{c.name} (all)</option>
                      {c.children.map((child) => <option key={child.skill} value={child.skill}>{child.skill}</option>)}
                    </optgroup>
                  ))}
                </select>
              </label>
              <label className="text-xs font-semibold text-slate-500">Type
                <select aria-label="Result type" value={kind} onChange={(e) => setKind(e.target.value)} className={input}>
                  <option value="all">People, services & jobs</option>
                  <option value="users">People</option>
                  <option value="services">Services</option>
                  <option value="jobs">Jobs</option>
                </select>
              </label>
              <label className="text-xs font-semibold text-slate-500">Max price (₦)
                <input aria-label="Maximum price in naira" inputMode="decimal" value={maxPrice}
                  onChange={(e) => setMaxPrice(e.target.value)} placeholder="Any" className={input} />
              </label>
              <label className="text-xs font-semibold text-slate-500">Min rating
                <select aria-label="Minimum rating" value={minRating} onChange={(e) => setMinRating(e.target.value)} className={input}>
                  <option value="">Any</option><option value="3">3★+</option>
                  <option value="4">4★+</option><option value="4.5">4.5★+</option>
                </select>
              </label>
              <div className="flex items-end gap-2">
                <button className={btn} aria-label="Search directory" onClick={() => runSearch().catch(err)}>Search</button>
                <button className={chip} onClick={() => {
                  setQ(''); setCategory(''); setKind('all'); setMaxPrice(''); setMinRating('')
                  runSearch({ q: '', category: '' }).catch(err)
                }}>Clear</button>
              </div>
            </div>
            {recent.length > 0 && (
              <div className="mt-3 flex flex-wrap items-center gap-2">
                <span className="text-xs font-semibold text-slate-500">Recent:</span>
                {recent.map((r) => (
                  <span key={r.id} className={smallChip}>
                    <button onClick={() => { setQ(r.query); setCategory(r.category); runSearch({ q: r.query, category: r.category }).catch(err) }}>
                      {r.query}{r.category ? ` · ${r.category}` : ''}
                    </button>
                    <button aria-label={`Remove recent search ${r.query}`} className="ml-1.5 opacity-60 hover:opacity-100"
                      onClick={async () => {
                        await api(`/api/discovery/me/recent-searches/${r.id}`, { method: 'DELETE' }).catch(err)
                        loadRecent().catch(() => {})
                      }}>✕</button>
                  </span>
                ))}
                <button className="text-xs font-semibold text-red-600" onClick={async () => {
                  await api('/api/discovery/me/recent-searches', { method: 'DELETE' }).catch(err)
                  loadRecent().catch(() => {})
                }}>Clear all</button>
              </div>
            )}
            {result && result.facets.categories.length > 0 && (
              <p className="mt-3 text-xs text-slate-500">
                {result.total} result{result.total === 1 ? '' : 's'} ·{' '}
                {result.facets.categories.map((f) => `${f.name} (${f.count})`).join(' · ')}
              </p>
            )}
            {collections.length > 0 && (
              <label className="mt-3 block text-xs font-semibold text-slate-500">Save button saves to
                <select aria-label="Save to collection" value={saveTarget}
                  onChange={(e) => setSaveTarget(Number(e.target.value))} className={`${input} mt-1 max-w-xs`}>
                  {collections.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                </select>
              </label>
            )}
          </section>

          {/* Selected profile detail (22-31, 40) */}
          {selectedId > 0 && selShare && (
            <section ref={profileDetailRef} className={`${card} scroll-mt-24`} aria-label="Profile detail">
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div>
                  <h2 className="text-xl font-extrabold text-slate-900 dark:text-white">
                    {selShare.name} <span className="text-sm font-semibold text-slate-500">@{selShare.username}</span>
                  </h2>
                  {selShare.headline && <p className="text-sm text-slate-500">{selShare.headline}</p>}
                  <p className="mt-1 flex flex-wrap gap-2 text-xs">
                    <Stars avg={selShare.ratingAvg} count={selShare.ratingCount} />
                    <span>{selShare.completedCount} completed</span>
                    {selExtras?.availability && <span>{AVAILABILITY_LABEL[selExtras.availability] ?? selExtras.availability}
                      {selExtras.nextAvailable ? ` · next available ${selExtras.nextAvailable}` : ''}</span>}
                    {selViews && <span>👁 {selViews.totalViews} profile views</span>}
                  </p>
                  {selExtras && (selExtras.languages.length > 0 || selExtras.timezone) && (
                    <p className="mt-1 text-xs text-slate-500">
                      {selExtras.languages.length > 0 && <>🗣 {selExtras.languages.join(', ')} </>}
                      {selExtras.timezone && <>· 🕐 {localTimeLabel(selExtras)}</>}
                    </p>
                  )}
                  {selStats && <p className="mt-1 text-xs text-slate-500">
                    💬 {selStats.label}
                    {selStats.responses > 0 && <> · median {Math.round(selStats.medianMinutes)} min · {selStats.responseRate}% response rate</>}
                    {selRepeat && selRepeat.totalClients > 0 && <> · 🔁 {selRepeat.repeatClientRate}% repeat clients</>}
                  </p>}
                </div>
                <div className="flex flex-wrap gap-2">
                  <button className={chip} onClick={() => copyText(
                    `${window.location.origin}${selShare.profilePath}`, 'Profile link')}>🔗 Copy profile link</button>
                  <button className={chip} onClick={() => copyText(selShare.shareText, 'Profile summary')}>Copy summary</button>
                  <button className={chip} aria-label="Close profile details" onClick={() => setSelectedId(0)}>Close</button>
                </div>
              </div>

              {selSkills.length > 0 && (
                <div className="mt-4">
                  <h3 className="font-bold text-slate-900 dark:text-white">Skills & endorsements</h3>
                  <div className="mt-2 flex flex-wrap gap-2">
                    {selSkills.map((skill) => {
                      const group = selEndorsements?.skills?.find(
                        (g: any) => g.skill.toLowerCase() === skill.toLowerCase())
                      return (
                        <span key={skill} className={smallChip}>
                          {skill}{group ? ` · ${group.count} endorsement${group.count === 1 ? '' : 's'}` : ''}
                          {selectedId !== meId && (
                            <button className="ml-2 font-bold text-amber-700"
                              aria-label={`${group?.endorsedByMe ? 'Remove endorsement for' : 'Endorse'} ${skill}`}
                              onClick={async () => {
                                try {
                                  if (group?.endorsedByMe) {
                                    await api(`/api/discovery/users/${selectedId}/endorsements?skill=${encodeURIComponent(skill)}`, { method: 'DELETE' })
                                  } else {
                                    await api(`/api/discovery/users/${selectedId}/endorsements`, {
                                      method: 'POST', body: JSON.stringify({ skill }),
                                    })
                                    toast(`Endorsed ${skill}`, 'success')
                                  }
                                  openProfile(selectedId)
                                } catch (e) { err(e) }
                              }}>{group?.endorsedByMe ? 'Endorsed ✓' : 'Endorse'}</button>
                          )}
                        </span>
                      )
                    })}
                  </div>
                </div>
              )}

              {selPins.length > 0 && (
                <div className="mt-4">
                  <h3 className="font-bold text-slate-900 dark:text-white">📌 Featured portfolio</h3>
                  <ul className="mt-2 grid gap-2 sm:grid-cols-2">
                    {selPins.map((p) => (
                      <li key={p.id} className="rounded-2xl bg-slate-50 p-3 dark:bg-slate-800">
                        <p className="font-semibold">{p.title}</p>
                        {p.description && <p className="text-sm text-slate-500">{p.description}</p>}
                        {p.linkUrl && <a className="text-sm font-semibold text-amber-700" href={p.linkUrl} target="_blank" rel="noreferrer">View work ↗</a>}
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              <div className="mt-4">
                <h3 className="font-bold text-slate-900 dark:text-white">Recommendations</h3>
                {selRecs.length === 0
                  ? <p className="mt-1 text-sm text-slate-500">No recommendations yet.</p>
                  : <ul className="mt-2 space-y-2">{selRecs.map((rec) => (
                    <li key={rec.id} className="rounded-2xl bg-slate-50 p-3 dark:bg-slate-800">
                      <p className="text-sm">“{rec.body}”</p>
                      <p className="mt-1 text-xs text-slate-500">— {rec.author} (@{rec.username}){rec.status !== 'visible' ? ` · ${rec.status}` : ''}</p>
                      {(rec.subjectId === meId || rec.authorId === meId) && rec.status !== 'requested' && (
                        <button className="mt-1 text-xs font-semibold text-amber-700" onClick={async () => {
                          try {
                            await api(`/api/discovery/recommendations/${rec.id}`, {
                              method: 'PATCH', body: JSON.stringify({ hidden: rec.status !== 'hidden' }),
                            })
                            openProfile(selectedId); loadMyRecs().catch(() => {})
                          } catch (e) { err(e) }
                        }}>{rec.status === 'hidden' ? 'Unhide' : 'Hide'}</button>
                      )}
                    </li>
                  ))}</ul>}
                {selectedId !== meId && (
                  <div className="mt-3 space-y-2">
                    <label className="sr-only" htmlFor="rec-draft">Write a recommendation</label>
                    <textarea id="rec-draft" value={recDraft} onChange={(e) => setRecDraft(e.target.value)}
                      placeholder={`Recommend ${selShare.name}… (10-1,000 characters)`} className={input} rows={3} />
                    <div className="flex flex-wrap gap-2">
                      <button className={btn} disabled={recDraft.trim().length < 10} onClick={async () => {
                        try {
                          await api(`/api/discovery/users/${selectedId}/recommendations`, {
                            method: 'POST', body: JSON.stringify({ body: recDraft.trim() }),
                          })
                          toast('Recommendation saved', 'success'); openProfile(selectedId)
                        } catch (e) { err(e) }
                      }}>Write recommendation</button>
                      <button className={chip} onClick={async () => {
                        try {
                          await api('/api/discovery/recommendations/request', {
                            method: 'POST', body: JSON.stringify({ fromUserId: selectedId }),
                          })
                          toast('Recommendation requested', 'success')
                        } catch (e) { err(e) }
                      }}>Request one from them</button>
                    </div>
                  </div>
                )}
              </div>
            </section>
          )}

          {/* Search results */}
          {result && (
            <section className="space-y-4" aria-label="Search results">
              {result.users.length > 0 && (
                <div className={card}>
                  <h2 className="font-extrabold text-slate-900 dark:text-white">People</h2>
                  <ul className="mt-3 space-y-3">
                    {result.users.map((u) => (
                      <li key={u.userId} className="flex flex-wrap items-center gap-3">
                        <div className="min-w-0 flex-1">
                          <button className="font-bold text-slate-900 hover:underline dark:text-white"
                            onClick={() => openProfile(u.userId)}>{u.name}</button>
                          <span className="text-sm text-slate-500"> @{u.username}{u.online ? ' · online' : ''}</span>
                          {u.headline && <p className="truncate text-sm text-slate-500">{u.headline}</p>}
                          <p className="flex flex-wrap gap-2 text-xs text-slate-500">
                            <Stars avg={u.ratingAvg} count={u.ratingCount} />
                            <span>{u.completedCount} completed</span>
                            {u.availability && <span>{AVAILABILITY_LABEL[u.availability] ?? u.availability}</span>}
                            {u.minPriceKobo ? <span>from {naira(u.minPriceKobo)}</span> : null}
                            {u.skills.slice(0, 4).map((sk) => <span key={sk} className={smallChip}>{sk}</span>)}
                          </p>
                        </div>
                        <label className="flex min-h-11 items-center gap-1.5 text-sm font-semibold">
                          <input type="checkbox" checked={compareIds.includes(u.userId)}
                            onChange={() => toggleCompare(u.userId)} aria-label={`Compare ${u.name}`} /> Compare
                        </label>
                        <button className={chip} onClick={() => saveToCollection('user', u.userId)}>Save</button>
                      </li>
                    ))}
                  </ul>
                  {compareIds.length >= 2 && (
                    <button className={`${btn} mt-3`} onClick={async () => {
                      try {
                        const data = await api<{ freelancers: Summary[] }>(
                          `/api/discovery/compare?ids=${compareIds.join(',')}`)
                        setCompared(data.freelancers)
                      } catch (e) { err(e) }
                    }}>Compare {compareIds.length} freelancers side by side</button>
                  )}
                </div>
              )}

              {compared.length >= 2 && (
                <div className={`${card} min-w-0 overflow-x-auto`} aria-label="Freelancer comparison">
                  <h2 className="font-extrabold text-slate-900 dark:text-white">Compare freelancers</h2>
                  <table className="mt-3 hidden w-full min-w-[560px] text-left text-sm sm:table">
                    <thead><tr>
                      <th className="p-2 text-slate-500"> </th>
                      {compared.map((f) => (
                        <th key={f.userId} className="p-2">
                          <button className="font-extrabold hover:underline" onClick={() => openProfile(f.userId)}>{f.name}</button>
                          <span className="block text-xs font-semibold text-slate-500">@{f.username}</span>
                        </th>
                      ))}
                    </tr></thead>
                    <tbody>
                      {([
                        ['Headline', (f: Summary) => f.headline || '—'],
                        ['Rating', (f: Summary) => f.ratingCount ? `★ ${f.ratingAvg.toFixed(1)} (${f.ratingCount})` : 'No ratings'],
                        ['Completed', (f: Summary) => String(f.completedCount)],
                        ['Repeat clients', (f: Summary) => `${f.repeatClientRate}%`],
                        ['Response', (f: Summary) => f.responseLabel],
                        ['Availability', (f: Summary) => (AVAILABILITY_LABEL[f.availability] ?? f.availability ?? '—') +
                          (f.nextAvailable ? ` · next ${f.nextAvailable}` : '')],
                        ['Languages', (f: Summary) => f.languages.join(', ') || '—'],
                        ['Timezone', (f: Summary) => f.timezone || '—'],
                        ['Skills', (f: Summary) => f.skills.join(', ') || '—'],
                        ['Endorsements', (f: Summary) => String(f.endorsements)],
                        ['Recommendations', (f: Summary) => String(f.recommendations)],
                        ['Profile views', (f: Summary) => String(f.profileViews)],
                        ['Profile completeness', (f: Summary) => `${f.completeness}%`],
                        ['Services from', (f: Summary) => f.minPriceKobo ? naira(f.minPriceKobo) : '—'],
                      ] as [string, (f: Summary) => string][]).map(([label, get]) => (
                        <tr key={label} className="border-t border-slate-100 dark:border-slate-800">
                          <th className="p-2 font-semibold text-slate-500">{label}</th>
                          {compared.map((f) => <td key={f.userId} className="p-2">{get(f)}</td>)}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  <div className="mt-3 space-y-3 sm:hidden">
                    {compared.map((f) => (
                      <div key={f.userId} className="rounded-2xl border border-slate-200 p-3 dark:border-slate-800">
                        <button className="font-extrabold hover:underline" onClick={() => openProfile(f.userId)}>{f.name}</button>
                        <span className="block text-xs font-semibold text-slate-500">@{f.username}</span>
                        <dl className="mt-2 space-y-1 text-sm">
                          {([
                            ['Headline', f.headline || '—'],
                            ['Rating', f.ratingCount ? `★ ${f.ratingAvg.toFixed(1)} (${f.ratingCount})` : 'No ratings'],
                            ['Completed', String(f.completedCount)],
                            ['Repeat clients', `${f.repeatClientRate}%`],
                            ['Response', f.responseLabel],
                            ['Availability', (AVAILABILITY_LABEL[f.availability] ?? f.availability ?? '—') + (f.nextAvailable ? ` · next ${f.nextAvailable}` : '')],
                            ['Languages', f.languages.join(', ') || '—'],
                            ['Timezone', f.timezone || '—'],
                            ['Skills', f.skills.join(', ') || '—'],
                            ['Endorsements', String(f.endorsements)],
                            ['Recommendations', String(f.recommendations)],
                            ['Profile views', String(f.profileViews)],
                            ['Profile completeness', `${f.completeness}%`],
                            ['Services from', f.minPriceKobo ? naira(f.minPriceKobo) : '—'],
                          ] as [string, string][]).map(([label, value]) => (
                            <div key={label} className="flex gap-2">
                              <dt className="w-24 shrink-0 font-semibold text-slate-500 min-[420px]:w-32">{label}</dt>
                              <dd className="min-w-0 flex-1 break-words">{value}</dd>
                            </div>
                          ))}
                        </dl>
                      </div>
                    ))}
                  </div>
                  <button className={`${chip} mt-3`} onClick={() => { setCompared([]); setCompareIds([]) }}>Clear comparison</button>
                </div>
              )}

              {result.services.length > 0 && (
                <div className={card}>
                  <h2 className="font-extrabold text-slate-900 dark:text-white">Services</h2>
                  <ul className="mt-3 space-y-3">
                    {result.services.map((sv) => (
                      <li key={sv.id} className="flex flex-wrap items-center gap-3">
                        <div className="min-w-0 flex-1">
                          <p className="font-bold text-slate-900 dark:text-white">{sv.title}{sv.featured ? ' ⭐' : ''}</p>
                          <p className="truncate text-sm text-slate-500">{sv.description}</p>
                          <p className="flex flex-wrap gap-2 text-xs text-slate-500">
                            <button className="font-semibold text-amber-700" onClick={() => openProfile(sv.freelancerId)}>{sv.freelancer}</button>
                            <Stars avg={sv.ratingAvg} count={sv.ratingCount} />
                            <span>{sv.deliveryDays} day delivery</span>
                            {sv.skills.slice(0, 4).map((sk) => <span key={sk} className={smallChip}>{sk}</span>)}
                          </p>
                        </div>
                        <span className="font-extrabold">{naira(sv.priceKobo)}</span>
                        <button className={chip} onClick={() => saveToCollection('service', sv.id)}>Save</button>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {result.jobs.length > 0 && (
                <div className={card}>
                  <h2 className="font-extrabold text-slate-900 dark:text-white">Jobs</h2>
                  <ul className="mt-3 space-y-3">
                    {result.jobs.map((j) => (
                      <li key={j.id} className="flex flex-wrap items-center gap-3">
                        <div className="min-w-0 flex-1">
                          <p className="font-bold text-slate-900 dark:text-white">{j.title}{j.featured ? ' ⭐' : ''}</p>
                          <p className="truncate text-sm text-slate-500">{j.description}</p>
                          <p className="flex flex-wrap gap-2 text-xs text-slate-500">
                            <button className="font-semibold text-amber-700" onClick={() => openProfile(j.clientId)}>{j.client}</button>
                            <Stars avg={j.ratingAvg} count={j.ratingCount} />
                            {j.deadline && <span>by {j.deadline.slice(0, 10)}</span>}
                            {j.skills.slice(0, 4).map((sk) => <span key={sk} className={smallChip}>{sk}</span>)}
                          </p>
                        </div>
                        <span className="font-extrabold">{naira(j.budgetKobo)}</span>
                        <button className={chip} onClick={() => saveToCollection('job', j.id)}>Save</button>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {result.total === 0 && <EmptyState title="No matches" hint="Try a different search or clear the filters." />}
            </section>
          )}

          {/* 32 PYMK, 33 trending, 34 categories */}
          <div className="grid gap-4 lg:grid-cols-3">
            <section className={card} aria-label="People you may know">
              <h2 className="font-extrabold text-slate-900 dark:text-white">People you may know</h2>
              {people.length === 0
                ? <p className="mt-2 text-sm text-slate-500">Add friends or skills and suggestions will appear here.</p>
                : <ul className="mt-3 space-y-3">{people.map((p) => (
                  <li key={p.userId}>
                    <button className="font-bold hover:underline" onClick={() => openProfile(p.userId)}>{p.name}</button>
                    <span className="text-sm text-slate-500"> @{p.username}</span>
                    {p.headline && <p className="truncate text-sm text-slate-500">{p.headline}</p>}
                    <p className="text-xs text-slate-500">{p.reasons.join(' · ')}</p>
                  </li>
                ))}</ul>}
            </section>
            <section className={card} aria-label="Trending skills">
              <h2 className="font-extrabold text-slate-900 dark:text-white">🔥 Trending skills</h2>
              {trending.length === 0
                ? <p className="mt-2 text-sm text-slate-500">No skills listed yet.</p>
                : <div className="mt-3 flex flex-wrap gap-2">{trending.map((s) => (
                  <button key={s.skill} className={chip} onClick={() => {
                    setCategory(s.skill); runSearch({ category: s.skill }).catch(err)
                  }}>{s.skill} · {s.total}</button>
                ))}</div>}
            </section>
            <section className={card} aria-label="Browse categories">
              <h2 className="font-extrabold text-slate-900 dark:text-white">Browse categories</h2>
              {categories.length === 0
                ? <p className="mt-2 text-sm text-slate-500">Categories appear as services and jobs are posted.</p>
                : <ul className="mt-3 space-y-3">{categories.map((c) => (
                  <li key={c.name}>
                    <button className="font-bold hover:underline" onClick={() => {
                      setCategory(c.name); runSearch({ category: c.name }).catch(err)
                    }}>{c.name}</button>
                    <span className="text-xs text-slate-500"> · {c.services} services · {c.jobs} jobs · {c.freelancers} freelancers</span>
                    <div className="mt-1 flex flex-wrap gap-1.5">
                      {c.children.slice(0, 8).map((child) => (
                        <button key={child.skill} className={smallChip} onClick={() => {
                          setCategory(child.skill); runSearch({ category: child.skill }).catch(err)
                        }}>{child.skill} ({child.total})</button>
                      ))}
                    </div>
                  </li>
                ))}</ul>}
            </section>
          </div>
        </>
      )}

      {tab === 'profile' && (
        <div className="space-y-4">
          {/* 21 completeness */}
          {completeness && (
            <section className={card} aria-label="Profile completeness">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="font-extrabold text-slate-900 dark:text-white">Profile completeness</h2>
                <span className="text-2xl font-extrabold text-amber-700">{completeness.score}%</span>
              </div>
              <div className="mt-2 h-3 overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800" role="progressbar"
                aria-valuenow={completeness.score} aria-valuemin={0} aria-valuemax={100} aria-label="Profile completeness">
                <div className="h-full rounded-full bg-amber-500 transition-all" style={{ width: `${completeness.score}%` }} />
              </div>
              <ul className="mt-3 grid gap-2 sm:grid-cols-2">
                {completeness.items.map((item) => (
                  <li key={item.key} className="flex items-start gap-2 text-sm">
                    <span aria-hidden="true">{item.done ? '✅' : item.earned > 0 ? '🟡' : '⬜'}</span>
                    <span><b>{item.label}</b> <span className="text-slate-500">({item.earned}/{item.points})</span>
                      {!item.done && <span className="block text-xs text-slate-500">{item.hint}</span>}</span>
                  </li>
                ))}
              </ul>
            </section>
          )}

          {/* 22-24 extras + 31 viewer privacy */}
          <section className={card} aria-label="Availability, languages and timezone">
            <h2 className="font-extrabold text-slate-900 dark:text-white">Availability, languages & timezone</h2>
            {extras && (extras.availability || extras.timezone) && (
              <p className="mt-1 text-sm text-slate-500">
                {extras.availability && <>{AVAILABILITY_LABEL[extras.availability] ?? extras.availability}
                  {extras.nextAvailable ? ` · next available ${extras.nextAvailable}` : ''} </>}
                {extras.timezone && <>· 🕐 {localTimeLabel(extras)}</>}
              </p>
            )}
            <div className="mt-3 grid gap-3 sm:grid-cols-2">
              <label className="text-xs font-semibold text-slate-500">Availability
                <select aria-label="Availability" value={extrasForm.availability}
                  onChange={(e) => setExtrasForm({ ...extrasForm, availability: e.target.value })} className={input}>
                  <option value="">Not set</option><option value="available">Available</option>
                  <option value="busy">Busy</option><option value="unavailable">Unavailable</option>
                  <option value="away">Away</option>
                </select>
              </label>
              <label className="text-xs font-semibold text-slate-500">Next available
                <input aria-label="Next available date" type="date" value={extrasForm.nextAvailable}
                  onChange={(e) => setExtrasForm({ ...extrasForm, nextAvailable: e.target.value })} className={input} />
              </label>
              <label className="text-xs font-semibold text-slate-500">Languages (comma separated)
                <input aria-label="Languages" value={extrasForm.languages}
                  onChange={(e) => setExtrasForm({ ...extrasForm, languages: e.target.value })}
                  placeholder="English, Yoruba, Hausa" className={input} />
              </label>
              <label className="text-xs font-semibold text-slate-500">Timezone
                <input aria-label="Timezone" value={extrasForm.timezone} list="disc-timezones"
                  onChange={(e) => setExtrasForm({ ...extrasForm, timezone: e.target.value })}
                  placeholder="Africa/Lagos" className={input} />
                <datalist id="disc-timezones">{TIMEZONES.map((tz) => <option key={tz} value={tz} />)}</datalist>
              </label>
              <label className="text-xs font-semibold text-slate-500">When I view profiles
                <select aria-label="Profile view privacy" value={extrasForm.viewPrivacy}
                  onChange={(e) => setExtrasForm({ ...extrasForm, viewPrivacy: e.target.value })} className={input}>
                  <option value="visible">Show my name in who-viewed-me</option>
                  <option value="anonymous">View anonymously</option>
                </select>
              </label>
            </div>
            <button className={`${btn} mt-3`} onClick={async () => {
              try {
                const saved = await api<Extras>('/api/discovery/me/profile-extras', {
                  method: 'PUT',
                  body: JSON.stringify({
                    availability: extrasForm.availability,
                    nextAvailable: extrasForm.nextAvailable,
                    languages: extrasForm.languages.split(',').map((s) => s.trim()).filter(Boolean),
                    timezone: extrasForm.timezone.trim(),
                    viewPrivacy: extrasForm.viewPrivacy,
                  }),
                })
                setExtras(saved)
                setCompleteness(await api('/api/discovery/me/completeness'))
                toast('Profile details saved', 'success')
              } catch (e) { err(e) }
            }}>Save profile details</button>
          </section>

          {/* 30/31 views + who viewed me */}
          <section className={card} aria-label="Profile views">
            <h2 className="font-extrabold text-slate-900 dark:text-white">👁 Profile views</h2>
            {myViews && <p className="mt-1 text-sm text-slate-500">
              {myViews.totalViews} views · {myViews.uniqueViewers} people · {myViews.viewsLast30Days} in the last 30 days
              {anonymousCount > 0 && <> · {anonymousCount} anonymous viewer{anonymousCount === 1 ? '' : 's'}</>}
            </p>}
            {viewers.length === 0
              ? <p className="mt-2 text-sm text-slate-500">No one has viewed your profile yet.</p>
              : <ul className="mt-3 space-y-2">{viewers.map((v, i) => (
                <li key={i} className="flex flex-wrap items-center gap-2 text-sm">
                  {v.anonymous
                    ? <span className="font-semibold text-slate-500">Anonymous viewer</span>
                    : <button className="font-bold hover:underline" onClick={() => { setTab('discover'); openProfile(v.userId) }}>
                        {v.name} <span className="font-semibold text-slate-500">@{v.username}</span></button>}
                  <span className="text-xs text-slate-500">last viewed {v.viewedAt}</span>
                </li>
              ))}</ul>}
          </section>

          {/* 28 my recommendations */}
          <section className={card} aria-label="My recommendations">
            <h2 className="font-extrabold text-slate-900 dark:text-white">Recommendations</h2>
            {myRecs.requestsToWrite.length > 0 && (
              <div className="mt-3">
                <h3 className="font-bold">Asked of you</h3>
                <ul className="mt-2 space-y-2">{myRecs.requestsToWrite.map((rec) => (
                  <li key={rec.id} className="flex flex-wrap items-center gap-2 text-sm">
                    <span><b>{rec.subject}</b> asked you for a recommendation</span>
                    <button className={chip} onClick={() => { setTab('discover'); openProfile(rec.subjectId) }}>Write it</button>
                  </li>
                ))}</ul>
              </div>
            )}
            <h3 className="mt-4 font-bold">About you</h3>
            {myRecs.aboutMe.length === 0
              ? <p className="mt-1 text-sm text-slate-500">None yet — open someone's profile in Discover to request one.</p>
              : <ul className="mt-2 space-y-2">{myRecs.aboutMe.map((rec) => (
                <li key={rec.id} className="rounded-2xl bg-slate-50 p-3 dark:bg-slate-800">
                  <p className="text-sm">{rec.status === 'requested' ? '⏳ Requested from ' + rec.author : `“${rec.body}”`}</p>
                  <p className="mt-1 text-xs text-slate-500">— {rec.author} · {rec.status}</p>
                  {rec.status !== 'requested' && (
                    <button className="mt-1 text-xs font-semibold text-amber-700" onClick={async () => {
                      try {
                        await api(`/api/discovery/recommendations/${rec.id}`, {
                          method: 'PATCH', body: JSON.stringify({ hidden: rec.status !== 'hidden' }),
                        })
                        loadMyRecs().catch(() => {})
                      } catch (e) { err(e) }
                    }}>{rec.status === 'hidden' ? 'Unhide' : 'Hide'}</button>
                  )}
                </li>
              ))}</ul>}
          </section>

          {/* 29 pins + 40 share card */}
          <section className={card} aria-label="Featured portfolio pins">
            <h2 className="font-extrabold text-slate-900 dark:text-white">📌 Featured portfolio pins</h2>
            {myPortfolio.length === 0
              ? <p className="mt-2 text-sm text-slate-500">Add portfolio items to your freelancer profile, then pin up to 6 here.</p>
              : <>
                <ul className="mt-3 space-y-2">{myPortfolio.map((p) => (
                  <li key={p.id}>
                    <label className="flex min-h-11 items-center gap-2 text-sm font-semibold">
                      <input type="checkbox" checked={pinnedIds.includes(p.id)} aria-label={`Pin ${p.title}`}
                        onChange={(e) => setPinnedIds((prev) => e.target.checked
                          ? [...prev, p.id].slice(0, 6) : prev.filter((x) => x !== p.id))} />
                      {p.title}
                      {pinnedIds.includes(p.id) && <span className={smallChip}>pinned #{pinnedIds.indexOf(p.id) + 1}</span>}
                    </label>
                  </li>
                ))}</ul>
                <button className={`${btn} mt-2`} onClick={async () => {
                  try {
                    await api('/api/discovery/me/portfolio-pins', {
                      method: 'PUT', body: JSON.stringify({ portfolioItemIds: pinnedIds }),
                    })
                    toast('Featured pins saved', 'success')
                  } catch (e) { err(e) }
                }}>Save pins</button>
              </>}
          </section>

          {myShare && (
            <section className={card} aria-label="Shareable profile card">
              <h2 className="font-extrabold text-slate-900 dark:text-white">Share your profile</h2>
              <div className="mt-3 rounded-3xl bg-gradient-to-br from-amber-400 to-orange-500 p-5 text-white">
                <p className="text-xl font-extrabold">{myShare.name}</p>
                <p className="text-sm opacity-90">@{myShare.username}{myShare.headline ? ` · ${myShare.headline}` : ''}</p>
                {myShare.skills.length > 0 && <p className="mt-2 text-sm">{myShare.skills.join(' · ')}</p>}
                <p className="mt-2 text-sm font-semibold">
                  {myShare.ratingCount > 0 ? `★ ${myShare.ratingAvg.toFixed(1)} (${myShare.ratingCount}) · ` : ''}
                  {myShare.completedCount} completed on KudiCircle
                </p>
              </div>
              <p className="mt-3 break-all text-sm text-slate-500">{window.location.origin}{myShare.profilePath}</p>
              <div className="mt-2 flex flex-wrap gap-2">
                <button className={btn} onClick={() => copyText(
                  `${window.location.origin}${myShare.profilePath}`, 'Profile link')}>🔗 Copy profile link</button>
                <button className={chip} onClick={() => copyText(myShare.shareText, 'Profile summary')}>Copy summary</button>
                {typeof navigator !== 'undefined' && 'share' in navigator && (
                  <button className={chip} onClick={() => {
                    navigator.share({ title: myShare.name, text: myShare.shareText,
                      url: `${window.location.origin}${myShare.profilePath}` }).catch(() => {})
                  }}>Share…</button>
                )}
              </div>
            </section>
          )}
        </div>
      )}

      {tab === 'collections' && (
        <div className="space-y-4">
          <section className={card} aria-label="Create collection">
            <h2 className="font-extrabold text-slate-900 dark:text-white">Saved collections</h2>
            <p className="mt-1 text-sm text-slate-500">Folder your shortlisted people, services and jobs. Use the Save buttons in Discover.</p>
            <div className="mt-3 flex flex-wrap gap-2">
              <label className="sr-only" htmlFor="disc-collection-name">Collection name</label>
              <input id="disc-collection-name" value={newCollection} onChange={(e) => setNewCollection(e.target.value)}
                placeholder="e.g. Logo designers" className={`${input} max-w-xs`} />
              <button className={btn} disabled={!newCollection.trim()} onClick={async () => {
                try {
                  await api('/api/discovery/me/collections', {
                    method: 'POST', body: JSON.stringify({ name: newCollection.trim() }),
                  })
                  setNewCollection(''); await loadCollections()
                  toast('Collection created', 'success')
                } catch (e) { err(e) }
              }}>Create collection</button>
            </div>
          </section>
          {collections.length === 0 && <EmptyState title="No collections yet" hint="Create one above, then Save people, services or jobs from Discover." />}
          {collections.map((collection) => (
            <section key={collection.id} className={card} aria-label={`Collection ${collection.name}`}>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="font-extrabold text-slate-900 dark:text-white">
                  📁 {collection.name} <span className="text-sm font-semibold text-slate-500">({collection.items.length})</span>
                </h3>
                <button className="min-h-11 text-sm font-semibold text-red-600" onClick={async () => {
                  if (!confirm(`Delete collection “${collection.name}”?`)) return
                  try {
                    await api(`/api/discovery/me/collections/${collection.id}`, { method: 'DELETE' })
                    await loadCollections()
                  } catch (e) { err(e) }
                }}>Delete collection</button>
              </div>
              {collection.items.length === 0
                ? <p className="mt-2 text-sm text-slate-500">Nothing saved here yet.</p>
                : <ul className="mt-3 space-y-2">{collection.items.map((item) => (
                  <li key={`${item.itemType}-${item.itemId}`} className="flex flex-wrap items-center gap-2 text-sm">
                    <span className={smallChip}>{item.itemType}</span>
                    {item.itemType === 'user'
                      ? <button className="font-bold hover:underline" onClick={() => { setTab('discover'); openProfile(item.itemId) }}>{item.title}</button>
                      : <span className="font-bold">{item.title}</span>}
                    <span className="text-slate-500">{item.subtitle}</span>
                    {item.priceKobo ? <span className="font-semibold">{naira(item.priceKobo)}</span> : null}
                    <button className="ml-auto min-h-11 font-semibold text-red-600"
                      aria-label={`Remove ${item.title} from ${collection.name}`}
                      onClick={async () => {
                        try {
                          await api(`/api/discovery/me/collections/${collection.id}/items?itemType=${item.itemType}&itemId=${item.itemId}`,
                            { method: 'DELETE' })
                          await loadCollections()
                        } catch (e) { err(e) }
                      }}>Remove</button>
                  </li>
                ))}</ul>}
            </section>
          ))}
        </div>
      )}
    </div>
  )
}
