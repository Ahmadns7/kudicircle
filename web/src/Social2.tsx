import { useCallback, useEffect, useState } from 'react'
import { EmptyState, api, btn, card, chip, input, smallBtn, toast } from './ui'

// Batch D (features 61-80): social, wallet UX and trust.
//   61 hashtags/trending   62 bookmark collections  63 pinned post
//   64 quote share         65 drafts                66 scheduled posts
//   67 group rules/pin     68 group roles           69 event reminders
//   70 comment reactions   71 comment edit/delete   72 wallet search + CSV
//   73 monthly statement   74 escrow timeline       75 fee calculator
//   76 savings goals       77 payment requests      78 invoices (print)
//   79 trust score         80 scam-pattern detector
// Money is test-mode throughout: savings goals only track progress and
// payment requests are a labelled simulation — neither moves wallet
// money (real payment goes through contract escrow).

const post = <T,>(path: string, body: unknown = {}) =>
  api<T>(path, { method: 'POST', body: JSON.stringify(body) })
const naira = (kobo: number) =>
  '₦' + (kobo / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const errText = (e: unknown) => (e instanceof Error ? e.message : 'Something went wrong')
const tagsOf = (text: string) =>
  [...new Set([...text.matchAll(/#([A-Za-z0-9_]{2,50})/g)].map((m) => m[1].toLowerCase()))]
    .filter((t) => /[a-z_]/.test(t))

type AnyPost = {
  id: number; authorId: number; author: string; authorUsername: string
  title: string; body: string; type: string; createdAt: string
  sharedPost?: AnyPost | null; audience: string
}

/** Copy a traceable reference / link, with a toast fallback that shows
 *  the value so it can still be copied by hand. */
async function copyText(value: string, label: string) {
  try {
    await navigator.clipboard.writeText(value)
    toast(`${label} copied`, 'success')
  } catch { toast(value, 'info') }
}

/** Monospace traceable reference with a copy button (wallet txs, invoices). */
function ReferenceLine({ reference, label = 'Ref' }: { reference?: string; label?: string }) {
  if (!reference) return null
  return (
    <span className="inline-flex max-w-full flex-wrap items-center gap-1.5">
      <span className="text-[11px] font-extrabold uppercase tracking-wide text-slate-400">{label}</span>
      <code className="min-w-0 break-all rounded-lg bg-slate-100 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-slate-600 dark:bg-slate-800 dark:text-slate-300">
        {reference}
      </code>
      <button type="button" className={smallBtn + ' min-h-7 px-2 text-[11px]'}
        aria-label={`Copy reference ${reference}`}
        onClick={() => void copyText(reference, 'Reference')}>
        Copy
      </button>
    </span>
  )
}

/** Absolute verify URL for an invoice, '' when the API sent none. */
function invoiceVerifyUrl(inv: any): string {
  const raw = typeof inv?.verifyUrl === 'string' ? inv.verifyUrl.trim() : ''
  if (!raw) return ''
  try { return new URL(raw, window.location.origin).href } catch { return raw }
}

function TestModeNote({ children }: { children: React.ReactNode }) {
  return (
    <p className="rounded-2xl border border-amber-300 bg-amber-50 px-4 py-2.5 text-sm font-semibold text-amber-800 dark:border-amber-800 dark:bg-amber-950 dark:text-amber-200">
      Test mode: {children}
    </p>
  )
}

function PostCard({ p, user, onQuote, onPin, collections, onFile }: {
  p: AnyPost; user: any
  onQuote?: (p: AnyPost, body: string) => void
  onPin?: (p: AnyPost) => void
  collections?: { id: number; name: string }[]
  onFile?: (collectionId: number, postId: number) => void
}) {
  const [quoteBody, setQuoteBody] = useState('')
  const [quoting, setQuoting] = useState(false)
  const [collectionId, setCollectionId] = useState(0)
  return (
    <article className={card}>
      <p className="text-sm font-bold">{p.author} <span className="font-normal text-slate-500">@{p.authorUsername} · {p.createdAt} UTC</span></p>
      {p.title && <h4 className="mt-1 font-extrabold">{p.title}</h4>}
      <p className="mt-1 whitespace-pre-wrap break-words">{p.body}</p>
      {p.sharedPost && (
        <blockquote className="mt-3 rounded-2xl bg-slate-50 p-3 text-sm dark:bg-slate-800">
          <span className="font-bold">{p.sharedPost.author}</span>: {p.sharedPost.body}
        </blockquote>
      )}
      {tagsOf(p.title + ' ' + p.body).length > 0 && (
        <p className="mt-2 text-sm font-semibold text-amber-700 dark:text-amber-400">
          {tagsOf(p.title + ' ' + p.body).map((t) => `#${t}`).join(' ')}
        </p>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-2">
        {onQuote && <button type="button" className={smallBtn} onClick={() => setQuoting(!quoting)}>Quote</button>}
        {onPin && p.authorId === user.id && (
          <button type="button" className={smallBtn} onClick={() => onPin(p)}>Pin to my profile</button>
        )}
        {collections && collections.length > 0 && onFile && (
          <>
            <label className="sr-only" htmlFor={`col-${p.id}`}>Bookmark collection</label>
            <select id={`col-${p.id}`} className="min-h-9 rounded-full border border-slate-300 px-2 text-xs dark:border-slate-700 dark:bg-slate-800"
              value={collectionId} onChange={(e) => setCollectionId(Number(e.target.value))}>
              <option value={0}>File in collection…</option>
              {collections.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
            <button type="button" className={smallBtn} disabled={!collectionId}
              onClick={() => onFile(collectionId, p.id)}>Save</button>
          </>
        )}
      </div>
      {quoting && onQuote && (
        <div className="mt-3 space-y-2">
          <label className="sr-only" htmlFor={`quote-${p.id}`}>Your comment on this quote</label>
          <textarea id={`quote-${p.id}`} className={input} rows={2} maxLength={2000}
            placeholder="Add your comment…" value={quoteBody}
            onChange={(e) => setQuoteBody(e.target.value)} />
          <button type="button" className={btn} disabled={!quoteBody.trim()}
            onClick={() => { onQuote(p, quoteBody.trim()); setQuoteBody(''); setQuoting(false) }}>
            Post quote
          </button>
        </div>
      )}
    </article>
  )
}

// --- 61 hashtags, 63 pin, 64 quote, 62 file-into-collection ---

function Discover({ user }: { user: any }) {
  const [tags, setTags] = useState<{ tag: string; posts: number }[]>([])
  const [activeTag, setActiveTag] = useState('')
  const [posts, setPosts] = useState<AnyPost[]>([])
  const [collections, setCollections] = useState<{ id: number; name: string }[]>([])
  const [pinned, setPinned] = useState<AnyPost | null>(null)

  const loadTag = useCallback(async (tag: string) => {
    setActiveTag(tag)
    try {
      const data = await api<{ posts: AnyPost[] }>(`/api/hashtags/${encodeURIComponent(tag)}/posts`)
      setPosts(data.posts)
    } catch (e) { toast(errText(e), 'error') }
  }, [])

  useEffect(() => {
    api<{ tags: { tag: string; posts: number }[] }>('/api/hashtags/trending?days=7')
      .then((d) => { setTags(d.tags); if (d.tags[0]) void loadTag(d.tags[0].tag) })
      .catch((e) => toast(errText(e), 'error'))
    api<{ id: number; name: string }[]>('/api/me/bookmark-collections')
      .then(setCollections).catch(() => setCollections([]))
    api<{ post: AnyPost | null }>(`/api/users/${user.id}/pinned-post`)
      .then((d) => setPinned(d.post)).catch(() => setPinned(null))
  }, [loadTag, user.id])

  const quote = async (p: AnyPost, body: string) => {
    try {
      await post(`/api/posts/${p.id}/quote`, { body })
      toast('Quote posted', 'success')
      if (activeTag) void loadTag(activeTag)
    } catch (e) { toast(errText(e), 'error') }
  }
  const pin = async (p: AnyPost) => {
    try {
      await api('/api/me/pinned-post', { method: 'PUT', body: JSON.stringify({ postId: p.id }) })
      setPinned(p); toast('Pinned to your profile', 'success')
    } catch (e) { toast(errText(e), 'error') }
  }
  const file = async (collectionId: number, postId: number) => {
    try {
      await post(`/api/me/bookmark-collections/${collectionId}/posts`, { postId })
      toast('Saved to collection', 'success')
    } catch (e) { toast(errText(e), 'error') }
  }

  return (
    <div className="space-y-4">
      <section className={card} aria-label="Trending hashtags">
        <h3 className="font-extrabold">Trending hashtags (7 days)</h3>
        {tags.length === 0
          ? <p className="mt-2 text-sm text-slate-500">No hashtags yet. Add #tags to a post to start one.</p>
          : <div className="mt-3 flex flex-wrap gap-2">
              {tags.map((t) => (
                <button key={t.tag} type="button" onClick={() => void loadTag(t.tag)}
                  className={chip + (t.tag === activeTag ? ' ring-2 ring-amber-500' : '')}
                  aria-pressed={t.tag === activeTag}>
                  #{t.tag} · {t.posts}
                </button>
              ))}
            </div>}
      </section>
      {pinned && (
        <section aria-label="Your pinned post">
          <h3 className="mb-2 font-extrabold">📌 Your pinned post</h3>
          <PostCard p={pinned} user={user} />
          <button type="button" className={smallBtn + ' mt-2'} onClick={async () => {
            try {
              await api('/api/me/pinned-post', { method: 'DELETE' })
              setPinned(null); toast('Unpinned', 'success')
            } catch (e) { toast(errText(e), 'error') }
          }}>Unpin</button>
        </section>
      )}
      {activeTag && <h3 className="font-extrabold">Posts tagged #{activeTag}</h3>}
      {activeTag && posts.length === 0 && <EmptyState title={`No visible posts tagged #${activeTag}.`} />}
      {posts.map((p) => (
        <PostCard key={p.id} p={p} user={user} onQuote={quote} onPin={pin}
          collections={collections} onFile={file} />
      ))}
    </div>
  )
}

// --- 62 bookmark collections ---

function Bookmarks({ user }: { user: any }) {
  const [collections, setCollections] = useState<{ id: number; name: string; posts: number }[]>([])
  const [name, setName] = useState('')
  const [active, setActive] = useState(0)
  const [posts, setPosts] = useState<AnyPost[]>([])

  const load = useCallback(async () => {
    try { setCollections(await api('/api/me/bookmark-collections')) }
    catch (e) { toast(errText(e), 'error') }
  }, [])
  useEffect(() => { void load() }, [load])

  const open = async (id: number) => {
    setActive(id)
    try { setPosts(await api(`/api/me/bookmark-collections/${id}/posts`)) }
    catch (e) { toast(errText(e), 'error') }
  }

  return (
    <div className="space-y-4">
      <section className={card}>
        <h3 className="font-extrabold">Bookmark collections</h3>
        <p className="mt-1 text-sm text-slate-500">Folders for saved posts. Deleting a folder never unsaves the posts.</p>
        <div className="mt-3 flex flex-wrap gap-2">
          <label className="sr-only" htmlFor="s2-col-name">New collection name</label>
          <input id="s2-col-name" className={input + ' max-w-xs'} maxLength={60}
            placeholder="e.g. Design inspiration" value={name}
            onChange={(e) => setName(e.target.value)} />
          <button type="button" className={btn} disabled={!name.trim()} onClick={async () => {
            try {
              await post('/api/me/bookmark-collections', { name: name.trim() })
              setName(''); toast('Collection created', 'success'); void load()
            } catch (e) { toast(errText(e), 'error') }
          }}>Create</button>
        </div>
        <div className="mt-4 space-y-2">
          {collections.length === 0 && <EmptyState title="No collections yet." hint="Create one, then file posts into it from Discover." />}
          {collections.map((c) => (
            <div key={c.id} className="flex flex-wrap items-center gap-2">
              <button type="button" className={chip + (c.id === active ? ' ring-2 ring-amber-500' : '')}
                onClick={() => void open(c.id)}>{c.name} · {c.posts}</button>
              <button type="button" className={smallBtn} onClick={async () => {
                const next = window.prompt('Rename collection', c.name)
                if (!next?.trim()) return
                try {
                  await api(`/api/me/bookmark-collections/${c.id}`,
                    { method: 'PATCH', body: JSON.stringify({ name: next.trim() }) })
                  void load()
                } catch (e) { toast(errText(e), 'error') }
              }}>Rename</button>
              <button type="button" className={smallBtn} onClick={async () => {
                if (!window.confirm(`Delete collection "${c.name}"? Saved posts stay saved.`)) return
                try {
                  await api(`/api/me/bookmark-collections/${c.id}`, { method: 'DELETE' })
                  if (active === c.id) { setActive(0); setPosts([]) }
                  void load()
                } catch (e) { toast(errText(e), 'error') }
              }}>Delete</button>
            </div>
          ))}
        </div>
      </section>
      {active !== 0 && posts.length === 0 && <EmptyState title="This collection is empty." />}
      {posts.map((p) => (
        <div key={p.id} className="space-y-2">
          <PostCard p={p} user={user} />
          <button type="button" className={smallBtn} onClick={async () => {
            try {
              await api(`/api/me/bookmark-collections/${active}/posts/${p.id}`, { method: 'DELETE' })
              setPosts(posts.filter((x) => x.id !== p.id)); void load()
            } catch (e) { toast(errText(e), 'error') }
          }}>Remove from collection</button>
        </div>
      ))}
    </div>
  )
}

// --- 65 drafts + 66 scheduled posts ---

type Draft = {
  id: number; title: string; body: string; audience: string
  scheduledAt: string; status: string; publishedPostId: number; updatedAt: string
}

function Drafts() {
  const [drafts, setDrafts] = useState<Draft[]>([])
  const [editingId, setEditingId] = useState(0)
  const [title, setTitle] = useState('')
  const [body, setBody] = useState('')
  const [audience, setAudience] = useState('public')
  const [when, setWhen] = useState('')

  const load = useCallback(async () => {
    try { setDrafts(await api('/api/me/drafts')) }
    catch (e) { toast(errText(e), 'error') }
  }, [])
  useEffect(() => { void load() }, [load])

  const save = async (schedule: boolean) => {
    const payload = {
      title, body, audience,
      scheduledAt: schedule && when ? new Date(when).toISOString() : '',
    }
    try {
      if (editingId) {
        await api(`/api/me/drafts/${editingId}`, { method: 'PATCH', body: JSON.stringify(payload) })
      } else {
        await post('/api/me/drafts', payload)
      }
      setEditingId(0); setTitle(''); setBody(''); setWhen('')
      toast(schedule ? 'Post scheduled' : 'Draft saved', 'success')
      void load()
    } catch (e) { toast(errText(e), 'error') }
  }

  return (
    <div className="space-y-4">
      <section className={card}>
        <h3 className="font-extrabold">{editingId ? 'Edit draft' : 'New draft / scheduled post'}</h3>
        <div className="mt-3 space-y-2">
          <label className="sr-only" htmlFor="s2-draft-title">Title (optional)</label>
          <input id="s2-draft-title" className={input} maxLength={200} placeholder="Title (optional)"
            value={title} onChange={(e) => setTitle(e.target.value)} />
          <label className="sr-only" htmlFor="s2-draft-body">Post body</label>
          <textarea id="s2-draft-body" className={input} rows={4} maxLength={2000}
            placeholder="Write your post… #hashtags work here too"
            value={body} onChange={(e) => setBody(e.target.value)} />
          <div className="flex flex-wrap items-center gap-2">
            <label className="text-sm font-semibold" htmlFor="s2-draft-audience">Audience</label>
            <select id="s2-draft-audience" className="min-h-11 rounded-full border border-slate-300 px-3 dark:border-slate-700 dark:bg-slate-800"
              value={audience} onChange={(e) => setAudience(e.target.value)}>
              <option value="public">Public</option>
              <option value="friends">Friends</option>
              <option value="only_me">Only me</option>
            </select>
            <label className="text-sm font-semibold" htmlFor="s2-draft-when">Schedule for</label>
            <input id="s2-draft-when" type="datetime-local"
              className="min-h-11 rounded-full border border-slate-300 px-3 dark:border-slate-700 dark:bg-slate-800"
              value={when} onChange={(e) => setWhen(e.target.value)} />
          </div>
          <div className="flex flex-wrap gap-2">
            <button type="button" className={btn} onClick={() => void save(false)}>Save draft</button>
            <button type="button" className={btn} disabled={!when || !body.trim()}
              onClick={() => void save(true)}>Schedule</button>
            {editingId !== 0 && (
              <button type="button" className={chip} onClick={() => {
                setEditingId(0); setTitle(''); setBody(''); setWhen('')
              }}>Cancel edit</button>
            )}
          </div>
          <p className="text-xs text-slate-500">
            Scheduled posts publish when KudiCircle is next opened/polled after their time
            (no background cron), so they may appear a little after the set time.
          </p>
        </div>
      </section>
      <section className="space-y-3" aria-label="Your drafts and scheduled posts">
        <div className="flex items-center justify-between gap-2">
          <h3 className="font-extrabold">Your drafts &amp; scheduled posts</h3>
          <button type="button" className={smallBtn} onClick={async () => {
            try {
              const d = await post<{ published: number }>('/api/me/scheduled-posts/publish-due')
              toast(d.published ? `Published ${d.published} due post(s)` : 'Nothing due yet', 'success')
              void load()
            } catch (e) { toast(errText(e), 'error') }
          }}>Publish due now</button>
        </div>
        {drafts.length === 0 && <EmptyState title="No drafts yet." />}
        {drafts.map((d) => (
          <article key={d.id} className={card}>
            <p className="text-xs font-bold uppercase tracking-wide text-slate-500">
              {d.status}{d.scheduledAt ? ` · ${d.scheduledAt} UTC` : ''} · {d.audience}
            </p>
            {d.title && <h4 className="mt-1 font-extrabold">{d.title}</h4>}
            <p className="mt-1 whitespace-pre-wrap break-words">{d.body || '(empty)'}</p>
            {d.status !== 'published' && (
              <div className="mt-3 flex flex-wrap gap-2">
                <button type="button" className={smallBtn} onClick={() => {
                  setEditingId(d.id); setTitle(d.title); setBody(d.body); setAudience(d.audience)
                }}>Edit</button>
                <button type="button" className={smallBtn} disabled={!d.body.trim()} onClick={async () => {
                  try {
                    await post(`/api/me/drafts/${d.id}/publish`)
                    toast('Published', 'success'); void load()
                  } catch (e) { toast(errText(e), 'error') }
                }}>Publish now</button>
                <button type="button" className={smallBtn} onClick={async () => {
                  if (!window.confirm('Delete this draft?')) return
                  try {
                    await api(`/api/me/drafts/${d.id}`, { method: 'DELETE' })
                    void load()
                  } catch (e) { toast(errText(e), 'error') }
                }}>Delete</button>
              </div>
            )}
            {d.status === 'published' && (
              <p className="mt-2 text-sm text-slate-500">Published as post #{d.publishedPostId}</p>
            )}
          </article>
        ))}
      </section>
    </div>
  )
}

// --- 67 group rules/pinned + 68 group roles ---

function Groups({ user, onCreateGroup }: { user: any; onCreateGroup?: () => void }) {
  const [groups, setGroups] = useState<{ id: number; name: string; ownerId: number }[]>([])
  const [groupsLoaded, setGroupsLoaded] = useState(false)
  const [groupId, setGroupId] = useState(0)
  const [info, setInfo] = useState<any>(null)
  const [members, setMembers] = useState<any[]>([])
  const [rules, setRules] = useState('')
  const [pinPostId, setPinPostId] = useState('')

  useEffect(() => {
    api<{ id: number; name: string; ownerId: number }[]>('/api/groups')
      .then((g) => { setGroups(g); if (g[0]) setGroupId(g[0].id) })
      .catch((e) => toast(errText(e), 'error'))
      .finally(() => setGroupsLoaded(true))
  }, [])

  const load = useCallback(async (id: number) => {
    if (!id) return
    try {
      const [i, r] = await Promise.all([
        api<any>(`/api/groups/${id}/info`),
        api<any>(`/api/groups/${id}/roles`),
      ])
      setInfo(i); setRules(i.rules ?? ''); setMembers(r.members ?? [])
    } catch (e) { toast(errText(e), 'error') }
  }, [])
  useEffect(() => { void load(groupId) }, [groupId, load])

  const canAdmin = info && (info.myRole === 'owner' || info.myRole === 'admin' || user.isAdmin)
  const canModerate = info && (canAdmin || info.myRole === 'moderator')
  const isOwner = info && (info.myRole === 'owner' || user.isAdmin)

  return (
    <div className="space-y-4">
      <section className={card}>
        <h3 className="font-extrabold">Group rules, pinned post &amp; roles</h3>
        {!groupsLoaded ? (
          <p className="mt-3 text-sm text-slate-500" role="status">Loading groups…</p>
        ) : groups.length === 0 ? (
          <div className="list-in mt-3 rounded-3xl border-2 border-dashed border-amber-300 bg-amber-50 px-4 py-6 text-center dark:border-amber-800 dark:bg-amber-950/60">
            <p aria-hidden="true" className="text-3xl">👥</p>
            <p className="mt-2 text-base font-extrabold text-slate-900 dark:text-white">No groups yet</p>
            <p className="mx-auto mt-1 max-w-sm text-sm text-slate-600 dark:text-slate-300">
              Start a group for your trade, town or team — then set its rules,
              pin a post and assign roles right here.
            </p>
            <button type="button" className={btn + ' mt-4 w-full sm:w-auto'}
              onClick={() => onCreateGroup?.()}>
              Create a group →
            </button>
          </div>
        ) : (
          <>
            <label className="mt-3 block text-sm font-semibold" htmlFor="s2-group">Group</label>
            <select id="s2-group" className={input + ' mt-1'} value={groupId}
              onChange={(e) => setGroupId(Number(e.target.value))}>
              {groups.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
            </select>
          </>
        )}
        {info && <p className="mt-2 text-sm text-slate-500">Your role: <strong>{info.myRole || 'not a member'}</strong></p>}
      </section>
      {info?.pinnedPost && (
        <section aria-label="Group pinned post">
          <h3 className="mb-2 font-extrabold">📌 Pinned in this group</h3>
          <PostCard p={info.pinnedPost} user={user} />
        </section>
      )}
      <section className={card} aria-label="Group rules">
        <h3 className="font-extrabold">Rules</h3>
        {canAdmin ? (
          <>
            <label className="sr-only" htmlFor="s2-rules">Group rules</label>
            <textarea id="s2-rules" className={input + ' mt-2'} rows={4} maxLength={4000}
              placeholder="e.g. Be kind. No spam. Keep payment in escrow."
              value={rules} onChange={(e) => setRules(e.target.value)} />
            <button type="button" className={btn + ' mt-2'} onClick={async () => {
              try {
                await api(`/api/groups/${groupId}/rules`,
                  { method: 'PUT', body: JSON.stringify({ rules }) })
                toast('Rules saved', 'success'); void load(groupId)
              } catch (e) { toast(errText(e), 'error') }
            }}>Save rules</button>
          </>
        ) : (
          <p className="mt-2 whitespace-pre-wrap break-words">
            {info?.rules || (groupsLoaded && groups.length === 0
              ? 'Create or join a group first — its rules will show here.'
              : 'This group has not set rules yet.')}
          </p>
        )}
        {canModerate && (
            <div className="mt-4 flex flex-wrap items-center gap-2">
              <label className="text-sm font-semibold" htmlFor="s2-group-pin">Pin post ID</label>
              <input id="s2-group-pin" className={input + ' max-w-32'} inputMode="numeric"
                value={pinPostId} onChange={(e) => setPinPostId(e.target.value)} />
              <button type="button" className={smallBtn} disabled={!pinPostId} onClick={async () => {
                try {
                  await api(`/api/groups/${groupId}/pinned-post`,
                    { method: 'PUT', body: JSON.stringify({ postId: Number(pinPostId) }) })
                  toast('Post pinned in group', 'success'); void load(groupId)
                } catch (e) { toast(errText(e), 'error') }
              }}>Pin</button>
              <button type="button" className={smallBtn} onClick={async () => {
                try {
                  await api(`/api/groups/${groupId}/pinned-post`, { method: 'DELETE' })
                  toast('Group pin cleared', 'success'); void load(groupId)
                } catch (e) { toast(errText(e), 'error') }
              }}>Clear pin</button>
            </div>
        )}
      </section>
      <section className={card} aria-label="Group members and roles">
        <h3 className="font-extrabold">Members &amp; roles</h3>
        <p className="mt-1 text-sm text-slate-500">
          Owner grants admin/moderator; admins set moderators and manage rules;
          moderators pin posts, remove posts and approve join requests. Full
          controls live in each group's Manage panel.
        </p>
        {members.length === 0 && (
          <p className="mt-3 text-sm text-slate-500">
            {groupsLoaded && groups.length === 0
              ? 'Members and roles appear here once you have a group.'
              : 'No members to show for this group yet.'}
          </p>
        )}
        <ul className="mt-3 space-y-2">
          {members.map((m) => (
            <li key={m.userId} className="flex flex-wrap items-center gap-2">
              <span className="font-semibold">{m.name}</span>
              <span className="text-sm text-slate-500">@{m.username}</span>
              <span className={chip}>{m.role}</span>
              {m.role !== 'owner' && (isOwner || (info?.myRole === 'admin' && (m.role === 'member' || m.role === 'moderator'))) && (
                <label className="text-sm">
                  <span className="sr-only">Set role for {m.name}</span>
                  <select className="min-h-9 rounded-full border border-slate-300 px-2 dark:border-slate-700 dark:bg-slate-800"
                    value={m.role} onChange={async (e) => {
                      try {
                        await api(`/api/groups/${groupId}/roles/${m.userId}`,
                          { method: 'PUT', body: JSON.stringify({ role: e.target.value }) })
                        toast('Role updated', 'success'); void load(groupId)
                      } catch (err) { toast(errText(err), 'error') }
                    }}>
                    <option value="member">member</option>
                    <option value="moderator">moderator</option>
                    {isOwner && <option value="admin">admin</option>}
                  </select>
                </label>
              )}
            </li>
          ))}
        </ul>
      </section>
    </div>
  )
}

// --- 69 event reminders ---

function Events() {
  const [events, setEvents] = useState<any[]>([])
  const [reminders, setReminders] = useState<any[]>([])
  const [minutes, setMinutes] = useState(60)

  const load = useCallback(async () => {
    try {
      const [e, r] = await Promise.all([
        api<any[]>('/api/events'),
        api<any[]>('/api/me/event-reminders'),
      ])
      setEvents(e); setReminders(r)
    } catch (err) { toast(errText(err), 'error') }
  }, [])
  useEffect(() => { void load() }, [load])

  const reminded = new Set(reminders.map((r) => r.eventId))
  return (
    <div className="space-y-4">
      <section className={card}>
        <h3 className="font-extrabold">Event reminders</h3>
        <p className="mt-1 text-sm text-slate-500">
          Opt in per event. Due reminders arrive as a notification when you next
          open KudiCircle (no background cron).
        </p>
        <label className="mt-3 block text-sm font-semibold" htmlFor="s2-remind-mins">Remind me</label>
        <select id="s2-remind-mins" className={input + ' mt-1 max-w-xs'} value={minutes}
          onChange={(e) => setMinutes(Number(e.target.value))}>
          <option value={15}>15 minutes before</option>
          <option value={60}>1 hour before</option>
          <option value={1440}>1 day before</option>
          <option value={10080}>1 week before</option>
        </select>
      </section>
      {reminders.length > 0 && (
        <section className={card} aria-label="Your upcoming reminders">
          <h3 className="font-extrabold">Your upcoming reminders</h3>
          <ul className="mt-2 space-y-1 text-sm">
            {reminders.map((r) => (
              <li key={r.eventId}>
                <strong>{r.title}</strong> · {r.startsAt} UTC · {r.minutesBefore} min before
                {r.dueSoon ? ' · due soon' : ''}
              </li>
            ))}
          </ul>
        </section>
      )}
      {events.length === 0 && <EmptyState title="No upcoming events." />}
      {events.map((e) => (
        <article key={e.id} className={card}>
          <h4 className="font-extrabold">{e.title}</h4>
          <p className="text-sm text-slate-500">{e.startsAt} UTC{e.location ? ` · ${e.location}` : ''} · by {e.creator}</p>
          {e.description && <p className="mt-1 whitespace-pre-wrap break-words">{e.description}</p>}
          <div className="mt-3 flex flex-wrap gap-2">
            {reminded.has(e.id) ? (
              <button type="button" className={smallBtn} onClick={async () => {
                try {
                  await api(`/api/events/${e.id}/reminder`, { method: 'DELETE' })
                  toast('Reminder off', 'success'); void load()
                } catch (err) { toast(errText(err), 'error') }
              }}>Turn reminder off</button>
            ) : (
              <button type="button" className={smallBtn} onClick={async () => {
                try {
                  await api(`/api/events/${e.id}/reminder`,
                    { method: 'PUT', body: JSON.stringify({ minutesBefore: minutes }) })
                  toast('Reminder set', 'success'); void load()
                } catch (err) { toast(errText(err), 'error') }
              }}>Remind me</button>
            )}
          </div>
        </article>
      ))}
    </div>
  )
}

// --- 70 comment reactions + 71 comment edit/delete ---

const REACTIONS = ['like', 'love', 'haha', 'wow', 'sad', 'angry']

function Comments({ user }: { user: any }) {
  const [postId, setPostId] = useState('')
  const [comments, setComments] = useState<any[]>([])
  const [reactions, setReactions] = useState<Record<string, any>>({})
  const [editing, setEditing] = useState(0)
  const [editBody, setEditBody] = useState('')

  const load = useCallback(async (id: number) => {
    try {
      const [c, r] = await Promise.all([
        api<any[]>(`/api/posts/${id}/comments`),
        api<Record<string, any>>(`/api/posts/${id}/comment-reactions`),
      ])
      setComments(c); setReactions(r)
    } catch (e) { toast(errText(e), 'error') }
  }, [])

  return (
    <div className="space-y-4">
      <section className={card}>
        <h3 className="font-extrabold">Comment reactions &amp; editing</h3>
        <p className="mt-1 text-sm text-slate-500">
          Load a post's comments to react, or edit/delete your own comments.
        </p>
        <div className="mt-3 flex flex-wrap gap-2">
          <label className="sr-only" htmlFor="s2-comment-post">Post ID</label>
          <input id="s2-comment-post" className={input + ' max-w-40'} inputMode="numeric"
            placeholder="Post ID" value={postId} onChange={(e) => setPostId(e.target.value)} />
          <button type="button" className={btn} disabled={!postId}
            onClick={() => void load(Number(postId))}>Load comments</button>
        </div>
      </section>
      {comments.map((c) => {
        const summary = reactions[String(c.id)]
        const counts: Record<string, number> = summary?.reactions ?? {}
        return (
          <article key={c.id} className={card}>
            <p className="text-sm font-bold">{c.author} <span className="font-normal text-slate-500">@{c.username} · {c.createdAt} UTC</span></p>
            {editing === c.id ? (
              <div className="mt-2 space-y-2">
                <label className="sr-only" htmlFor={`s2-edit-${c.id}`}>Edit comment</label>
                <textarea id={`s2-edit-${c.id}`} className={input} rows={2} maxLength={1000}
                  value={editBody} onChange={(e) => setEditBody(e.target.value)} />
                <div className="flex gap-2">
                  <button type="button" className={btn} disabled={!editBody.trim()} onClick={async () => {
                    try {
                      await api(`/api/comments/${c.id}`,
                        { method: 'PATCH', body: JSON.stringify({ body: editBody.trim() }) })
                      setEditing(0); toast('Comment edited', 'success')
                      void load(Number(postId))
                    } catch (e) { toast(errText(e), 'error') }
                  }}>Save</button>
                  <button type="button" className={chip} onClick={() => setEditing(0)}>Cancel</button>
                </div>
              </div>
            ) : (
              <p className="mt-1 whitespace-pre-wrap break-words">{c.body}</p>
            )}
            <div className="mt-3 flex flex-wrap gap-2" aria-label="React to this comment">
              {REACTIONS.map((kind) => (
                <button key={kind} type="button"
                  className={smallBtn + (summary?.myReaction === kind ? ' ring-2 ring-amber-500' : '')}
                  aria-pressed={summary?.myReaction === kind}
                  onClick={async () => {
                    try {
                      await post(`/api/comments/${c.id}/react`, { kind })
                      void load(Number(postId))
                    } catch (e) { toast(errText(e), 'error') }
                  }}>
                  {kind}{counts[kind] ? ` ${counts[kind]}` : ''}
                </button>
              ))}
              {c.authorId === user.id && editing !== c.id && (
                <>
                  <button type="button" className={smallBtn}
                    onClick={() => { setEditing(c.id); setEditBody(c.body) }}>Edit</button>
                  <button type="button" className={smallBtn} onClick={async () => {
                    if (!window.confirm('Delete your comment? Replies stay visible.')) return
                    try {
                      await api(`/api/comments/${c.id}`, { method: 'DELETE' })
                      toast('Comment deleted', 'success'); void load(Number(postId))
                    } catch (e) { toast(errText(e), 'error') }
                  }}>Delete</button>
                </>
              )}
            </div>
          </article>
        )
      })}
    </div>
  )
}

// --- 72-78 wallet UX ---

function WalletTools({ user, initialPayCode }: { user: any; initialPayCode: string }) {
  // 72 transaction search
  const [q, setQ] = useState('')
  const [kind, setKind] = useState('')
  const [direction, setDirection] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [txs, setTxs] = useState<any[]>([])
  const txQuery = (includeQ = true) => {
    const p = new URLSearchParams()
    if (includeQ && q) p.set('q', q)
    if (kind) p.set('kind', kind)
    if (direction) p.set('direction', direction)
    if (from) p.set('from', from)
    if (to) p.set('to', to)
    return p.toString()
  }
  const loadTxs = useCallback(async () => {
    try {
      const d = await api<any>('/api/wallet/transactions?limit=50')
      setTxs(d.transactions ?? [])
    } catch (e) { toast(errText(e), 'error') }
  }, [])
  useEffect(() => { void loadTxs() }, [loadTxs])

  // 73 statement, 75 fee calculator
  const [month, setMonth] = useState(new Date().toISOString().slice(0, 7))
  const [statement, setStatement] = useState<any>(null)
  const [feeAmount, setFeeAmount] = useState('10000')
  const [fees, setFees] = useState<any>(null)

  // 76 savings goals
  const [goals, setGoals] = useState<any[]>([])
  const [goalName, setGoalName] = useState('')
  const [goalTarget, setGoalTarget] = useState('')
  const loadGoals = useCallback(async () => {
    try { setGoals((await api<any>('/api/me/savings-goals')).goals ?? []) }
    catch (e) { toast(errText(e), 'error') }
  }, [])
  useEffect(() => { void loadGoals() }, [loadGoals])

  // 77 payment requests
  const [payAmount, setPayAmount] = useState('')
  const [payNote, setPayNote] = useState('')
  const [payerId, setPayerId] = useState('')
  const [requests, setRequests] = useState<any[]>([])
  const [payCode, setPayCode] = useState(initialPayCode)
  const [payInfo, setPayInfo] = useState<any>(null)
  const loadRequests = useCallback(async () => {
    try { setRequests((await api<any>('/api/me/payment-requests')).requests ?? []) }
    catch (e) { toast(errText(e), 'error') }
  }, [])
  useEffect(() => { void loadRequests() }, [loadRequests])
  useEffect(() => {
    if (!initialPayCode) return
    api<any>(`/api/payment-requests/${encodeURIComponent(initialPayCode)}`)
      .then((d) => setPayInfo(d.request))
      .catch((e) => toast(errText(e), 'error'))
  }, [initialPayCode])

  // 78 invoices
  const [invoices, setInvoices] = useState<any[]>([])
  const [clientName, setClientName] = useState('')
  const [clientEmail, setClientEmail] = useState('')
  const [taxPercent, setTaxPercent] = useState('0')
  const [items, setItems] = useState([{ description: '', quantity: '1', unit: '' }])
  const loadInvoices = useCallback(async () => {
    try { setInvoices((await api<any>('/api/me/invoices')).invoices ?? []) }
    catch (e) { toast(errText(e), 'error') }
  }, [])
  useEffect(() => { void loadInvoices() }, [loadInvoices])

  const printInvoice = (inv: any) => {
    const esc = (v: unknown) => String(v ?? '')
      .replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
      .replaceAll('"', '&quot;')
    const verifyUrl = invoiceVerifyUrl(inv)
    const qrSrc = `/api/me/invoices/${encodeURIComponent(String(inv.id))}/qr.svg`
    const rows = (inv.items ?? []).map((i: any) =>
      `<tr><td class="desc">${esc(i.description)}</td><td class="num">${esc(i.quantity)}</td>` +
      `<td class="num">${esc(naira(i.unitKobo))}</td><td class="num strong">${esc(naira(i.lineKobo))}</td></tr>`).join('')
    const win = window.open('', '_blank')
    if (!win) { toast('Allow pop-ups to print the invoice', 'error'); return }
    // Mobile-first print sheet: viewport meta + fixed-layout table with
    // wrapping cells and tight padding, so the line-total column can
    // never be pushed off a phone screen. Paper is always light.
    win.document.write(`<!doctype html><html lang="en"><head>
      <meta charset="utf-8">
      <meta name="viewport" content="width=device-width, initial-scale=1">
      <title>Invoice ${esc(inv.number)} — KudiCircle</title>
      <style>
        *{box-sizing:border-box}
        body{font-family:system-ui,-apple-system,"Segoe UI",sans-serif;margin:0;padding:16px;color:#0f172a;font-size:14px;line-height:1.45}
        .sheet{max-width:720px;margin:0 auto}
        .brand{display:flex;flex-wrap:wrap;align-items:center;gap:6px 10px;border-bottom:3px solid #b45309;padding-bottom:10px}
        .brand .mark{display:grid;place-items:center;width:34px;height:34px;border-radius:10px;background:#b45309;color:#fff;font-weight:800;font-size:18px;-webkit-print-color-adjust:exact;print-color-adjust:exact}
        .brand .name{font-size:19px;font-weight:800}
        .brand .by{color:#64748b;font-size:12px;font-weight:600}
        .brand .test{margin-left:auto;border:1px solid #f59e0b;color:#92400e;background:#fffbeb;border-radius:999px;padding:2px 10px;font-size:11px;font-weight:800;-webkit-print-color-adjust:exact;print-color-adjust:exact}
        h1{font-size:22px;margin:16px 0 4px;overflow-wrap:anywhere}
        .meta{color:#334155;margin:0 0 14px;overflow-wrap:anywhere}
        .meta .ref{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12px;overflow-wrap:anywhere}
        table{width:100%;border-collapse:collapse;table-layout:fixed}
        th,td{border-bottom:1px solid #e2e8f0;padding:6px 4px;text-align:left;vertical-align:top;overflow-wrap:anywhere}
        th{font-size:11px;text-transform:uppercase;letter-spacing:.04em;color:#64748b}
        td.num,th.num{text-align:right;font-variant-numeric:tabular-nums;overflow-wrap:anywhere}
        td.desc{overflow-wrap:anywhere}
        .strong{font-weight:700}
        .totals{margin:12px 0 0 auto;width:min(280px,100%);text-align:right;font-variant-numeric:tabular-nums}
        .totals p{margin:2px 0}
        .total{font-size:19px;font-weight:800;border-top:2px solid #0f172a;padding-top:6px;margin-top:6px}
        .verify{display:flex;flex-wrap:wrap;gap:14px;align-items:center;margin-top:20px;border:1px solid #e2e8f0;border-radius:16px;padding:14px}
        .verify img{width:112px;height:112px;flex:0 0 auto;background:#fff}
        .verify .vtext{flex:1 1 200px;min-width:0}
        .verify .vtitle{font-weight:800;margin:0 0 4px}
        .verify a,.verify .vurl{color:#b45309;font-weight:600;overflow-wrap:anywhere;word-break:break-all}
        .verify p{margin:2px 0;color:#475569;font-size:13px}
        .note{color:#64748b;font-size:12px;margin-top:16px}
        @media (min-width:560px){body{padding:32px;font-size:15px}th,td{padding:8px}h1{font-size:26px}}
        @media print{body{padding:0}@page{margin:14mm}}
      </style></head><body><main class="sheet">
      <header class="brand">
        <span class="mark" aria-hidden="true">K</span>
        <span><span class="name">KudiCircle</span><br><span class="by">by MercuReal Tech Solutions</span></span>
        <span class="test">TEST MODE</span>
      </header>
      <h1>Invoice ${esc(inv.number)}</h1>
      <p class="meta">From: <strong>${esc(user.name)}</strong> (@${esc(user.username)})<br>
      To: <strong>${esc(inv.clientName)}</strong>${inv.clientEmail ? ` (${esc(inv.clientEmail)})` : ''}<br>
      Status: ${esc(inv.status)}${inv.createdAt ? `<br>Issued: ${esc(inv.createdAt)} UTC` : ''}${inv.dueDate ? `<br>Due: ${esc(inv.dueDate)}` : ''}${inv.reference ? `<br>Reference: <span class="ref">${esc(inv.reference)}</span>` : ''}</p>
      <table><colgroup><col style="width:40%"><col style="width:12%"><col style="width:24%"><col style="width:24%"></colgroup>
      <thead><tr><th>Description</th><th class="num">Qty</th><th class="num">Unit</th><th class="num">Line total</th></tr></thead>
      <tbody>${rows}</tbody></table>
      <div class="totals">
        <p>Subtotal: ${esc(naira(inv.subtotalKobo))}</p>
        <p>Tax (${esc((inv.taxBps / 100).toString())}%): ${esc(naira(inv.taxKobo))}</p>
        <p class="total">Total: ${esc(naira(inv.totalKobo))}</p>
      </div>
      ${inv.notes ? `<p>${esc(inv.notes)}</p>` : ''}
      <section class="verify" aria-label="Verify this invoice">
        <img id="inv-qr" src="${esc(qrSrc)}" alt="QR code to verify invoice ${esc(inv.number)}" width="112" height="112"
          onerror="this.style.display='none'">
        <div class="vtext">
          <p class="vtitle">Verify this invoice</p>
          <p>Scan the QR code${verifyUrl ? ' or open:' : ' — if it does not load, quote the invoice number'}${inv.reference ? ' and reference' : ''} below.</p>
          ${verifyUrl ? `<p><a href="${esc(verifyUrl)}">${esc(verifyUrl)}</a></p>` : ''}
          <p>Invoice: <strong>${esc(inv.number)}</strong>${inv.reference ? `<br>Reference: <span class="vurl">${esc(inv.reference)}</span>` : ''}</p>
        </div>
      </section>
      <p class="note">Generated with KudiCircle by MercuReal Tech Solutions (test mode). This invoice is a document only and does not move wallet money.</p>
      </main>
      <script>
        // Wait briefly for the QR image so it is not blank on paper,
        // but never block printing on it.
        (function(){var done=false;function go(){if(done)return;done=true;window.print()}
        var img=document.getElementById('inv-qr');
        if(!img||img.complete){setTimeout(go,50)}else{img.addEventListener('load',go);img.addEventListener('error',go);setTimeout(go,1500)}})();
      </script></body></html>`)
    win.document.close()
  }
  return (
    <div className="space-y-4">
      <TestModeNote>
        wallet tools below read your test-mode ledger. Savings goals only track
        progress and payment requests are a simulation — neither moves money.
      </TestModeNote>

      <section className={card} aria-label="Wallet transaction search">
        <h3 className="font-extrabold">Wallet transactions</h3>
        <div className="mt-3 grid gap-2 sm:grid-cols-2">
          <label className="text-sm font-semibold">Search
            <input className={input + ' mt-1'} placeholder="reference, kind or memo…" value={q}
              onChange={(e) => setQ(e.target.value)} /></label>
          <label className="text-sm font-semibold">Kind
            <input className={input + ' mt-1'} placeholder="e.g. deposit" value={kind}
              onChange={(e) => setKind(e.target.value)} /></label>
          <label className="text-sm font-semibold">Direction
            <select className={input + ' mt-1'} value={direction}
              onChange={(e) => setDirection(e.target.value)}>
              <option value="">In and out</option><option value="in">Money in</option>
              <option value="out">Money out</option>
            </select></label>
          <div className="grid grid-cols-2 gap-2">
            <label className="text-sm font-semibold">From
              <input type="date" className={input + ' mt-1'} value={from}
                onChange={(e) => setFrom(e.target.value)} /></label>
            <label className="text-sm font-semibold">To
              <input type="date" className={input + ' mt-1'} value={to}
                onChange={(e) => setTo(e.target.value)} /></label>
          </div>
        </div>
        <div className="mt-3 flex flex-wrap gap-2">
          <button type="button" className={btn} onClick={async () => {
            try {
              // q is matched client-side (reference included) so a
              // reference search works even if the server-side q
              // only covers kind/memo; other filters stay server-side.
              const d = await api<any>(`/api/wallet/transactions?limit=100&${txQuery(false)}`)
              const needle = q.trim().toLowerCase()
              const all: any[] = d.transactions ?? []
              setTxs(needle
                ? all.filter((t) => [t.reference, t.kind, t.memo]
                    .some((v) => typeof v === 'string' && v.toLowerCase().includes(needle)))
                : all)
            } catch (e) { toast(errText(e), 'error') }
          }}>Search</button>
          <a className={chip} href={`/api/wallet/transactions.csv?${txQuery()}`}
            download="kudicircle-wallet-test-mode.csv">Download CSV (test mode)</a>
        </div>
        {txs.length === 0
          ? <p className="mt-3 text-sm text-slate-500">No transactions match.</p>
          : <ul className="mt-3 space-y-2 text-sm">
              {txs.map((t) => (
                <li key={t.id} className="list-in border-t border-slate-100 pt-2 dark:border-slate-800">
                  <div className="flex flex-wrap justify-between gap-2">
                    <span className="min-w-0 break-words"><strong>{t.kind}</strong> · {t.memo} · {t.createdAt} UTC</span>
                    <span className={t.amountKobo >= 0 ? 'font-bold text-emerald-600 dark:text-emerald-400' : 'font-bold text-red-600 dark:text-red-400'}>
                      {t.amountKobo >= 0 ? '+' : ''}{naira(t.amountKobo)}
                      <span className="font-normal text-slate-500"> (bal {naira(t.balanceAfterKobo)})</span>
                    </span>
                  </div>
                  {t.reference && <p className="mt-1"><ReferenceLine reference={t.reference} /></p>}
                </li>
              ))}
            </ul>}
      </section>

      <section className={card} aria-label="Monthly statement">
        <h3 className="font-extrabold">Monthly statement (test mode)</h3>
        <div className="mt-3 flex flex-wrap gap-2">
          <label className="sr-only" htmlFor="s2-month">Month</label>
          <input id="s2-month" type="month" className={input + ' max-w-48'} value={month}
            onChange={(e) => setMonth(e.target.value)} />
          <button type="button" className={btn} onClick={async () => {
            try { setStatement(await api(`/api/wallet/statement?month=${month}`)) }
            catch (e) { toast(errText(e), 'error') }
          }}>Load statement</button>
        </div>
        {statement && (
          <dl className="mt-3 grid grid-cols-2 gap-2 text-sm sm:grid-cols-3">
            <div><dt className="text-slate-500">Opening</dt><dd className="font-bold">{naira(statement.openingBalanceKobo)}</dd></div>
            <div><dt className="text-slate-500">Money in</dt><dd className="font-bold">{naira(statement.totalInKobo)}</dd></div>
            <div><dt className="text-slate-500">Money out</dt><dd className="font-bold">{naira(statement.totalOutKobo)}</dd></div>
            <div><dt className="text-slate-500">Fees recorded</dt><dd className="font-bold">{naira(statement.feesKobo)}</dd></div>
            <div><dt className="text-slate-500">Transactions</dt><dd className="font-bold">{statement.transactionCount}</dd></div>
            <div><dt className="text-slate-500">Closing</dt><dd className="font-bold">{naira(statement.closingBalanceKobo)}</dd></div>
          </dl>
        )}
      </section>

      <section className={card} aria-label="Fee calculator">
        <h3 className="font-extrabold">Fee calculator</h3>
        <div className="mt-3 flex flex-wrap gap-2">
          <label className="sr-only" htmlFor="s2-fee-amount">Amount in naira</label>
          <input id="s2-fee-amount" className={input + ' max-w-48'} inputMode="decimal"
            value={feeAmount} onChange={(e) => setFeeAmount(e.target.value)} />
          <button type="button" className={btn} onClick={async () => {
            try { setFees(await post('/api/wallet/fee-calculator', { amount: feeAmount })) }
            catch (e) { toast(errText(e), 'error') }
          }}>Calculate</button>
        </div>
        {fees && (
          <ul className="mt-3 space-y-1 text-sm">
            <li>Deposit {naira(fees.amountKobo)}: fee {naira(fees.deposit.feeKobo)}, you receive <strong>{naira(fees.deposit.netKobo)}</strong></li>
            <li>Contract {naira(fees.amountKobo)}: commission {naira(fees.contract.commissionKobo)}, freelancer receives <strong>{naira(fees.contract.freelancerReceivesKobo)}</strong></li>
            <li>Cash-out {naira(fees.amountKobo)}: fee {naira(fees.cashout.feeKobo)}, net <strong>{naira(Math.max(0, fees.cashout.netKobo))}</strong>{fees.cashout.valid ? '' : ' (must be larger than the fee)'}</li>
            <li>Featured listing: {naira(fees.featured.feeKobo)} for {fees.featured.days} days</li>
          </ul>
        )}
      </section>

      <section className={card} aria-label="Savings goals">
        <h3 className="font-extrabold">Savings goals (tracking only)</h3>
        <div className="mt-3 flex flex-wrap gap-2">
          <label className="sr-only" htmlFor="s2-goal-name">Goal name</label>
          <input id="s2-goal-name" className={input + ' max-w-56'} placeholder="Goal name"
            value={goalName} onChange={(e) => setGoalName(e.target.value)} />
          <label className="sr-only" htmlFor="s2-goal-target">Target in naira</label>
          <input id="s2-goal-target" className={input + ' max-w-40'} inputMode="decimal"
            placeholder="Target ₦" value={goalTarget} onChange={(e) => setGoalTarget(e.target.value)} />
          <button type="button" className={btn} disabled={!goalName.trim() || !goalTarget} onClick={async () => {
            try {
              await post('/api/me/savings-goals', { name: goalName.trim(), target: goalTarget })
              setGoalName(''); setGoalTarget(''); void loadGoals()
            } catch (e) { toast(errText(e), 'error') }
          }}>Add goal</button>
        </div>
        <div className="mt-4 space-y-3">
          {goals.length === 0 && <p className="text-sm text-slate-500">No goals yet.</p>}
          {goals.map((g) => (
            <div key={g.id}>
              <p className="text-sm"><strong>{g.name}</strong> · {naira(g.savedKobo)} of {naira(g.targetKobo)}
                {' '}({Math.round(g.percent)}%, {naira(g.remainingKobo)} to go)</p>
              <div className="mt-1 h-3 overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800"
                role="progressbar" aria-valuenow={Math.round(g.percent)} aria-valuemin={0} aria-valuemax={100}
                aria-label={`${g.name} progress`}>
                <div className="h-full bg-amber-500" style={{ width: `${g.percent}%` }} />
              </div>
              <div className="mt-2 flex flex-wrap gap-2">
                <button type="button" className={smallBtn} onClick={async () => {
                  const amount = window.prompt('Add how much (₦) to this goal tracker? No wallet money moves.')
                  if (!amount) return
                  try {
                    await post(`/api/me/savings-goals/${g.id}/contribute`, { amount })
                    void loadGoals()
                  } catch (e) { toast(errText(e), 'error') }
                }}>Add progress</button>
                <button type="button" className={smallBtn} onClick={async () => {
                  if (!window.confirm(`Delete goal "${g.name}"?`)) return
                  try {
                    await api(`/api/me/savings-goals/${g.id}`, { method: 'DELETE' })
                    void loadGoals()
                  } catch (e) { toast(errText(e), 'error') }
                }}>Delete</button>
              </div>
            </div>
          ))}
        </div>
      </section>

      <section className={card} aria-label="Payment requests">
        <h3 className="font-extrabold">Payment request links (test-mode simulation)</h3>
        <p className="mt-1 text-sm text-slate-500">
          Paying a request only marks it paid in a simulation. Real payment happens
          through a contract escrow — direct transfers are not allowed.
        </p>
        <div className="mt-3 grid gap-2 sm:grid-cols-3">
          <label className="text-sm font-semibold">Amount ₦
            <input className={input + ' mt-1'} inputMode="decimal" value={payAmount}
              onChange={(e) => setPayAmount(e.target.value)} /></label>
          <label className="text-sm font-semibold">Note
            <input className={input + ' mt-1'} maxLength={280} value={payNote}
              onChange={(e) => setPayNote(e.target.value)} /></label>
          <label className="text-sm font-semibold">Payer user ID (optional)
            <input className={input + ' mt-1'} inputMode="numeric" value={payerId}
              onChange={(e) => setPayerId(e.target.value)} /></label>
        </div>
        <button type="button" className={btn + ' mt-3'} disabled={!payAmount} onClick={async () => {
          try {
            const d = await post<any>('/api/me/payment-requests', {
              amount: payAmount, note: payNote,
              payerId: payerId ? Number(payerId) : 0,
            })
            toast(`Request created: ${window.location.origin}${d.request.link}`, 'success')
            setPayAmount(''); setPayNote(''); setPayerId(''); void loadRequests()
          } catch (e) { toast(errText(e), 'error') }
        }}>Create request link</button>
        <ul className="mt-4 space-y-2 text-sm">
          {requests.map((r) => (
            <li key={r.id} className="flex flex-wrap items-center gap-2 border-t border-slate-100 pt-2 dark:border-slate-800">
              <span><strong>{naira(r.amountKobo)}</strong> · {r.note || 'payment request'} · {r.status}
                {' '}· from {r.requester}</span>
              <button type="button" className={smallBtn} onClick={async () => {
                try {
                  await navigator.clipboard.writeText(window.location.origin + r.link)
                  toast('Link copied', 'success')
                } catch { toast(window.location.origin + r.link, 'info') }
              }}>Copy link</button>
              {r.requesterId === user.id && r.status === 'pending' && (
                <button type="button" className={smallBtn} onClick={async () => {
                  try {
                    await post(`/api/me/payment-requests/${r.id}/cancel`)
                    void loadRequests()
                  } catch (e) { toast(errText(e), 'error') }
                }}>Cancel</button>
              )}
            </li>
          ))}
        </ul>
        <div className="mt-4 border-t border-slate-100 pt-4 dark:border-slate-800">
          <h4 className="font-bold">Pay a request (simulation)</h4>
          <div className="mt-2 flex flex-wrap gap-2">
            <label className="sr-only" htmlFor="s2-pay-code">Payment request code</label>
            <input id="s2-pay-code" className={input + ' max-w-64'} placeholder="Request code"
              value={payCode} onChange={(e) => setPayCode(e.target.value)} />
            <button type="button" className={chip} disabled={!payCode.trim()} onClick={async () => {
              try {
                const d = await api<any>(`/api/payment-requests/${encodeURIComponent(payCode.trim())}`)
                setPayInfo(d.request)
              } catch (e) { toast(errText(e), 'error') }
            }}>Look up</button>
            <button type="button" className={btn} disabled={!payCode.trim()} onClick={async () => {
              try {
                const d = await post<any>(`/api/payment-requests/${encodeURIComponent(payCode.trim())}/pay`)
                toast(d.note, 'success'); setPayInfo(null); void loadRequests()
              } catch (e) { toast(errText(e), 'error') }
            }}>Mark paid (simulation)</button>
          </div>
          {payInfo && (
            <p className="mt-2 text-sm">
              {payInfo.requester} requests <strong>{naira(payInfo.amountKobo)}</strong>
              {payInfo.note ? ` — ${payInfo.note}` : ''} · status {payInfo.status}
              {payInfo.expiresAt ? ` · expires ${payInfo.expiresAt} UTC` : ''}
            </p>
          )}
        </div>
      </section>

      <section className={card} aria-label="Invoices">
        <h3 className="font-extrabold">Invoice generator</h3>
        <p className="mt-1 text-sm text-slate-500">Documents only — invoices do not move wallet money.</p>
        <div className="mt-3 grid gap-2 sm:grid-cols-3">
          <label className="text-sm font-semibold">Client name
            <input className={input + ' mt-1'} value={clientName}
              onChange={(e) => setClientName(e.target.value)} /></label>
          <label className="text-sm font-semibold">Client email
            <input className={input + ' mt-1'} type="email" value={clientEmail}
              onChange={(e) => setClientEmail(e.target.value)} /></label>
          <label className="text-sm font-semibold">Tax %
            <input className={input + ' mt-1'} inputMode="decimal" value={taxPercent}
              onChange={(e) => setTaxPercent(e.target.value)} /></label>
        </div>
        <div className="mt-3 space-y-2">
          {items.map((item, i) => (
            <div key={i} className="grid gap-2 sm:grid-cols-[1fr_6rem_8rem_auto]">
              <label className="sr-only" htmlFor={`s2-inv-desc-${i}`}>Item {i + 1} description</label>
              <input id={`s2-inv-desc-${i}`} className={input} placeholder="Description"
                value={item.description} onChange={(e) => {
                  const next = [...items]; next[i] = { ...item, description: e.target.value }; setItems(next)
                }} />
              <label className="sr-only" htmlFor={`s2-inv-qty-${i}`}>Item {i + 1} quantity</label>
              <input id={`s2-inv-qty-${i}`} className={input} inputMode="numeric" placeholder="Qty"
                value={item.quantity} onChange={(e) => {
                  const next = [...items]; next[i] = { ...item, quantity: e.target.value }; setItems(next)
                }} />
              <label className="sr-only" htmlFor={`s2-inv-unit-${i}`}>Item {i + 1} unit price in naira</label>
              <input id={`s2-inv-unit-${i}`} className={input} inputMode="decimal" placeholder="Unit ₦"
                value={item.unit} onChange={(e) => {
                  const next = [...items]; next[i] = { ...item, unit: e.target.value }; setItems(next)
                }} />
              <button type="button" className={smallBtn} disabled={items.length === 1}
                onClick={() => setItems(items.filter((_, j) => j !== i))}>Remove</button>
            </div>
          ))}
          <button type="button" className={smallBtn}
            onClick={() => setItems([...items, { description: '', quantity: '1', unit: '' }])}>
            Add line item
          </button>
        </div>
        <button type="button" className={btn + ' mt-3'} disabled={!clientName.trim()} onClick={async () => {
          try {
            await post('/api/me/invoices', {
              clientName: clientName.trim(), clientEmail: clientEmail.trim(),
              taxBps: Math.round(Number(taxPercent || 0) * 100),
              items: items.map((i) => ({
                description: i.description, quantity: Number(i.quantity || 1), unit: i.unit,
              })),
            })
            toast('Invoice created', 'success')
            setClientName(''); setClientEmail('')
            setItems([{ description: '', quantity: '1', unit: '' }])
            void loadInvoices()
          } catch (e) { toast(errText(e), 'error') }
        }}>Create invoice</button>
        <ul className="mt-4 space-y-3 text-sm">
          {invoices.map((inv) => {
            const verifyUrl = invoiceVerifyUrl(inv)
            return (
            <li key={inv.id} className="list-in rounded-2xl border border-slate-100 p-3 dark:border-slate-800">
              <div className="flex flex-wrap items-center gap-2">
              <span className="min-w-0 break-words"><strong>{inv.number}</strong> · {inv.clientName} · {naira(inv.totalKobo)} · {inv.status}</span>
              <button type="button" className={smallBtn} onClick={() => printInvoice(inv)}>Print</button>
              <label className="sr-only" htmlFor={`s2-inv-status-${inv.id}`}>Status for {inv.number}</label>
              <select id={`s2-inv-status-${inv.id}`}
                className="min-h-9 rounded-full border border-slate-300 px-2 dark:border-slate-700 dark:bg-slate-800"
                value={inv.status} onChange={async (e) => {
                  try {
                    await api(`/api/me/invoices/${inv.id}`, {
                      method: 'PATCH',
                      body: JSON.stringify({
                        clientName: inv.clientName, clientEmail: inv.clientEmail,
                        taxBps: inv.taxBps, status: e.target.value, dueDate: inv.dueDate,
                        notes: inv.notes,
                        items: inv.items.map((i: any) => ({
                          description: i.description, quantity: i.quantity, unitKobo: i.unitKobo,
                        })),
                      }),
                    })
                    void loadInvoices()
                  } catch (err) { toast(errText(err), 'error') }
                }}>
                <option value="draft">draft</option><option value="sent">sent</option>
                <option value="paid">paid</option>
              </select>
              <button type="button" className={smallBtn} onClick={async () => {
                if (!window.confirm(`Delete invoice ${inv.number}?`)) return
                try {
                  await api(`/api/me/invoices/${inv.id}`, { method: 'DELETE' })
                  void loadInvoices()
                } catch (e) { toast(errText(e), 'error') }
              }}>Delete</button>
              </div>
              <div className="mt-3 flex items-start gap-3">
                <img src={`/api/me/invoices/${inv.id}/qr.svg`} width={76} height={76} loading="lazy"
                  alt={`QR code to verify invoice ${inv.number}`}
                  className="h-[76px] w-[76px] shrink-0 rounded-xl border border-slate-200 bg-white p-1 dark:border-slate-700"
                  onError={(e) => { e.currentTarget.style.display = 'none' }} />
                <div className="min-w-0 flex-1 space-y-1.5">
                  <p className="text-xs font-bold text-slate-500">Scan to verify, or share the link:</p>
                  {verifyUrl ? (
                    <p className="flex flex-wrap items-center gap-1.5">
                      <a href={verifyUrl} target="_blank" rel="noreferrer"
                        className="min-w-0 break-all text-xs font-semibold text-amber-700 underline dark:text-amber-400">
                        {verifyUrl}
                      </a>
                      <button type="button" className={smallBtn + ' min-h-7 px-2 text-[11px]'}
                        onClick={() => void copyText(verifyUrl, 'Verify link')}>Copy link</button>
                    </p>
                  ) : (
                    <p className="break-all text-xs text-slate-500">
                      Verify with invoice <strong>{inv.number}</strong>
                      {inv.reference ? <> · reference below</> : null}
                    </p>
                  )}
                  <ReferenceLine reference={inv.reference} />
                </div>
              </div>
            </li>
            )
          })}
        </ul>
      </section>
    </div>
  )
}

// --- 74 escrow timeline, 79 trust score, 80 scam detector ---

function TrustTools({ user }: { user: any }) {
  const [trust, setTrust] = useState<any>(null)
  const [lookupId, setLookupId] = useState('')
  const [contractId, setContractId] = useState('')
  const [timeline, setTimeline] = useState<any>(null)
  const [scamText, setScamText] = useState('')
  const [scam, setScam] = useState<any>(null)

  useEffect(() => {
    api<any>('/api/me/trust-score').then(setTrust).catch(() => setTrust(null))
  }, [])

  const trustCard = (t: any) => t && (
    <div className="mt-3">
      <p className="text-2xl font-extrabold">{t.score}<span className="text-base text-slate-500">/100 · {t.level}</span></p>
      <p className="text-sm text-slate-500">{t.name} (@{t.username})</p>
      <div className="mt-3 space-y-3">
        {t.components.map((c: any) => (
          <div key={c.key}>
            <p className="flex justify-between text-sm">
              <span className="font-semibold">{c.label}</span>
              <span>{c.points}/{c.max}</span>
            </p>
            <div className="mt-1 h-2.5 overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800"
              role="progressbar" aria-valuenow={c.points} aria-valuemin={0} aria-valuemax={c.max}
              aria-label={`${c.label} points`}>
              <div className="h-full bg-emerald-500"
                style={{ width: `${c.max ? (c.points / c.max) * 100 : 0}%` }} />
            </div>
            <p className="mt-0.5 text-xs text-slate-500">{c.detail}</p>
          </div>
        ))}
      </div>
      <p className="mt-3 text-xs text-slate-500">{t.note}</p>
    </div>
  )

  return (
    <div className="space-y-4">
      <section className={card} aria-label="Trust score">
        <h3 className="font-extrabold">Trust score breakdown</h3>
        {trustCard(trust)}
        <div className="mt-4 flex flex-wrap gap-2 border-t border-slate-100 pt-4 dark:border-slate-800">
          <label className="sr-only" htmlFor="s2-trust-id">User ID to look up</label>
          <input id="s2-trust-id" className={input + ' max-w-40'} inputMode="numeric"
            placeholder="User ID" value={lookupId} onChange={(e) => setLookupId(e.target.value)} />
          <button type="button" className={btn} disabled={!lookupId} onClick={async () => {
            try { setTrust(await api(`/api/users/${Number(lookupId)}/trust-score`)) }
            catch (e) { toast(errText(e), 'error') }
          }}>Look up</button>
          <button type="button" className={chip} onClick={async () => {
            try { setTrust(await api('/api/me/trust-score')) }
            catch (e) { toast(errText(e), 'error') }
          }}>Mine ({user.name})</button>
        </div>
      </section>

      <section className={card} aria-label="Escrow explainer">
        <h3 className="font-extrabold">Escrow explainer</h3>
        <p className="mt-1 text-sm text-slate-500">
          See exactly where a contract's escrow stands. Only the contract parties
          (and admins) can view this.
        </p>
        <div className="mt-3 flex flex-wrap gap-2">
          <label className="sr-only" htmlFor="s2-contract-id">Contract ID</label>
          <input id="s2-contract-id" className={input + ' max-w-40'} inputMode="numeric"
            placeholder="Contract ID" value={contractId}
            onChange={(e) => setContractId(e.target.value)} />
          <button type="button" className={btn} disabled={!contractId} onClick={async () => {
            try { setTimeline(await api(`/api/contracts/${Number(contractId)}/escrow-timeline`)) }
            catch (e) { toast(errText(e), 'error') }
          }}>Explain escrow</button>
        </div>
        {timeline && (
          <div className="mt-4 space-y-3 text-sm">
            <p><strong>{timeline.title}</strong> · {timeline.status.replaceAll('_', ' ')} ·
              you are the {timeline.yourRole}</p>
            <p>{timeline.explanation}</p>
            <dl className="grid grid-cols-2 gap-2 sm:grid-cols-4">
              <div><dt className="text-slate-500">Contract</dt><dd className="font-bold">{naira(timeline.amountKobo)}</dd></div>
              <div><dt className="text-slate-500">In escrow</dt><dd className="font-bold">{naira(timeline.remainingInEscrowKobo)}</dd></div>
              <div><dt className="text-slate-500">Released</dt><dd className="font-bold">{naira(timeline.releasedKobo)}</dd></div>
              <div><dt className="text-slate-500">Refunded</dt><dd className="font-bold">{naira(timeline.refundedKobo)}</dd></div>
            </dl>
            <p>Releasing the rest would pay the freelancer{' '}
              <strong>{naira(timeline.freelancerWouldReceiveKobo)}</strong> after{' '}
              {naira(timeline.commissionOnRemainingKobo)} commission.</p>
            <ol className="space-y-2">
              {timeline.steps.map((s: any) => (
                <li key={s.key} className="flex gap-2">
                  <span aria-hidden="true">
                    {s.state === 'done' ? '✅' : s.state === 'current' ? '🔵' : s.state === 'blocked' ? '⛔' : '⚪'}
                  </span>
                  <span><strong>{s.label}</strong> ({s.state}) — {s.detail}</span>
                </li>
              ))}
            </ol>
            {timeline.nextActions?.length > 0 && (
              <p><strong>Next:</strong> {timeline.nextActions.join(' · ')}</p>
            )}
            {timeline.ledger?.length > 0 && (
              <ul className="space-y-1 text-xs text-slate-500">
                {timeline.ledger.map((l: any) => (
                  <li key={l.id}>{l.createdAt} UTC · {l.kind} · {naira(l.grossKobo)}
                    {l.feeKobo ? ` (fee ${naira(l.feeKobo)})` : ''} · {l.memo}</li>
                ))}
              </ul>
            )}
          </div>
        )}
      </section>

      <section className={card} aria-label="Scam checker">
        <h3 className="font-extrabold">Scam-pattern checker</h3>
        <p className="mt-1 text-sm text-slate-500">
          Paste a suspicious message. We check for off-platform payment, gift cards,
          activation fees, external links and WhatsApp/phone patterns. Nothing is stored.
        </p>
        <label className="sr-only" htmlFor="s2-scam-text">Message to check</label>
        <textarea id="s2-scam-text" className={input + ' mt-3'} rows={4} maxLength={5000}
          placeholder="Paste the message here…" value={scamText}
          onChange={(e) => setScamText(e.target.value)} />
        <button type="button" className={btn + ' mt-2'} disabled={!scamText.trim()} onClick={async () => {
          try { setScam(await post('/api/trust/scam-scan', { text: scamText })) }
          catch (e) { toast(errText(e), 'error') }
        }}>Check message</button>
        {scam && (
          <div className="mt-3" role="status">
            <p className="font-extrabold">
              Risk: {scam.riskLevel} ({scam.riskScore}/100)
            </p>
            {scam.warnings.length === 0
              ? <p className="mt-1 text-sm text-emerald-600">No known scam patterns found. Still keep payment in escrow.</p>
              : <ul className="mt-2 space-y-2">
                  {scam.warnings.map((w: any) => (
                    <li key={w.code} className="rounded-2xl border border-red-200 bg-red-50 px-4 py-2.5 text-sm text-red-800 dark:border-red-900 dark:bg-red-950 dark:text-red-200">
                      <strong>{w.severity}:</strong> {w.message}
                    </li>
                  ))}
                </ul>}
            <p className="mt-2 text-xs text-slate-500">{scam.advice}</p>
          </div>
        )}
      </section>
    </div>
  )
}

// --- hub shell ---

const TABS = [
  ['discover', 'Discover'],
  ['bookmarks', 'Bookmarks'],
  ['drafts', 'Drafts & scheduled'],
  ['groups', 'Groups'],
  ['events', 'Events'],
  ['comments', 'Comments'],
  ['wallet', 'Wallet tools'],
  ['trust', 'Trust & safety'],
] as const

export default function SocialHub({ user, onCreateGroup }: { user: any; onCreateGroup?: () => void }) {
  const [tab, setTab] = useState<string>('discover')
  const [payCode] = useState(() =>
    new URLSearchParams(window.location.search).get('paymentRequest') ?? '')

  useEffect(() => {
    // No cron: publish due scheduled posts and deliver due event
    // reminders whenever the hub is opened.
    post('/api/me/scheduled-posts/publish-due').catch(() => {})
    api('/api/me/event-reminders').catch(() => {})
    if (payCode) setTab('wallet')
  }, [payCode])

  return (
    <div className="space-y-4">
      <div>
        <h2 className="text-xl font-extrabold">Social, wallet &amp; trust</h2>
        <p className="text-sm text-slate-500">
          Hashtags, bookmarks, drafts, group tools, wallet tools and safety checks.
          Money features are test-mode.
        </p>
      </div>
      <nav className="flex flex-wrap gap-2" aria-label="Social hub sections">
        {TABS.map(([key, label]) => (
          <button key={key} type="button" onClick={() => setTab(key)}
            aria-pressed={tab === key}
            className={chip + (tab === key ? ' ring-2 ring-amber-500' : '')}>
            {label}
          </button>
        ))}
      </nav>
      {tab === 'discover' && <Discover user={user} />}
      {tab === 'bookmarks' && <Bookmarks user={user} />}
      {tab === 'drafts' && <Drafts />}
      {tab === 'groups' && <Groups user={user} onCreateGroup={onCreateGroup} />}
      {tab === 'events' && <Events />}
      {tab === 'comments' && <Comments user={user} />}
      {tab === 'wallet' && <WalletTools user={user} initialPayCode={payCode} />}
      {tab === 'trust' && <TrustTools user={user} />}
    </div>
  )
}
