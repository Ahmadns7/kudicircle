import { useCallback, useEffect, useRef, useState } from 'react'

type User = { id: number; email?: string; name: string; bio: string; location: string; status: string; avatarUrl: string; online: boolean; isAdmin: boolean; friendStatus?: string }
type Post = { id: number; authorId: number; author: string; authorAvatar: string; authorStatus: string; title: string; body: string; type: string; imageUrl: string; groupId: number; groupName: string; createdAt: string; likes: number; liked: boolean; saved: boolean; comments: number }
type Comment = { id: number; authorId: number; author: string; body: string; createdAt: string }
type Message = { id: number; fromId: number; toId: number; body: string; createdAt: string }
type Group = { id: number; name: string; description: string; ownerId: number; owner: string; members: number; joined: boolean; createdAt: string }
type Notif = { id: number; kind: string; text: string; actorId: number; actor: string; refId: number; read: boolean; createdAt: string }
type Shout = { id: number; authorId: number; author: string; body: string; createdAt: string }
type View = { kind: 'home' } | { kind: 'groups' } | { kind: 'group'; group: Group } | { kind: 'profile'; userId: number } | { kind: 'saved' } | { kind: 'search'; q: string }

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, { headers: { 'Content-Type': 'application/json' }, ...init })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error ?? 'Something went wrong')
  return data as T
}

async function upload(file: File): Promise<string> {
  const form = new FormData()
  form.append('image', file)
  const res = await fetch('/api/upload', { method: 'POST', body: form })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error ?? 'Upload failed')
  return (data as { url: string }).url
}

const card = 'rounded-3xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-800 dark:bg-slate-900'
const input = 'w-full rounded-2xl border border-slate-300 px-4 py-2.5 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800'
const btn = 'rounded-full bg-amber-500 px-5 py-2 text-sm font-bold text-white transition enabled:hover:bg-amber-600 disabled:opacity-40'
const chip = 'rounded-full bg-slate-100 px-4 py-1.5 text-sm font-semibold dark:bg-slate-800'

function Avatar({ user, size = 'h-10 w-10' }: { user: { name: string; avatarUrl?: string; online?: boolean }; size?: string }) {
  return (
    <span className="relative inline-block shrink-0">
      {user.avatarUrl
        ? <img src={user.avatarUrl} alt="" className={`${size} rounded-full object-cover`} />
        : <span className={`grid ${size} place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950`}>{user.name.charAt(0).toUpperCase()}</span>}
      {user.online && <span aria-label="online" className="absolute bottom-0 right-0 h-3 w-3 rounded-full border-2 border-white bg-green-500 dark:border-slate-900" />}
    </span>
  )
}

export default function App() {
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
  const [error, setError] = useState('')
  const [chatWith, setChatWith] = useState<User | null>(null)
  const [messages, setMessages] = useState<Message[]>([])
  const [searchQ, setSearchQ] = useState('')

  const refreshSide = useCallback(async () => {
    const [users, grps, sh, nt] = await Promise.all([
      api<User[]>('/api/users'), api<Group[]>('/api/groups'),
      api<Shout[]>('/api/shouts'), api<{ notifications: Notif[]; unread: number }>('/api/notifications'),
    ])
    setPeople(users); setGroups(grps); setShouts(sh); setNotifs(nt.notifications); setUnread(nt.unread)
  }, [])

  const loadPosts = useCallback(async (v: View) => {
    if (v.kind === 'home') setPosts(await api<Post[]>('/api/posts'))
    else if (v.kind === 'group') setPosts(await api<Post[]>(`/api/groups/${v.group.id}/posts`))
    else if (v.kind === 'profile') setPosts(await api<Post[]>(`/api/users/${v.userId}/posts`))
    else if (v.kind === 'saved') setPosts(await api<Post[]>('/api/saved'))
    else if (v.kind === 'search') setPosts((await api<{ posts: Post[] }>(`/api/search?q=${encodeURIComponent(v.q)}`)).posts)
  }, [])

  const go = useCallback(async (v: View) => { setView(v); await loadPosts(v).catch(() => setPosts([])) }, [loadPosts])

  useEffect(() => {
    api<User>('/api/me')
      .then(async (user) => { setMe(user); await Promise.all([loadPosts({ kind: 'home' }), refreshSide()]) })
      .catch(() => setMe(null))
      .finally(() => setLoading(false))
  }, [loadPosts, refreshSide])

  async function auth(mode: 'login' | 'signup', email: string, name: string, password: string) {
    setError('')
    try {
      const user = await api<User>(`/api/auth/${mode}`, { method: 'POST', body: JSON.stringify({ email, name, password }) })
      setMe(user)
      await Promise.all([loadPosts({ kind: 'home' }), refreshSide()])
    } catch (e) { setError(e instanceof Error ? e.message : 'Could not sign in') }
  }

  async function openChat(person: User) {
    setChatWith(person)
    setMessages(await api<Message[]>(`/api/messages/${person.id}`))
  }

  if (loading) return <div className="grid min-h-screen place-items-center bg-slate-50 text-slate-600 dark:bg-slate-950 dark:text-slate-300">Loading MercuReal Chat…</div>
  if (!me) return <AuthScreen error={error} onAuth={auth} />

  return (
    <div className="min-h-screen bg-slate-50 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <header className="sticky top-0 z-10 border-b border-slate-200 bg-white/90 backdrop-blur dark:border-slate-800 dark:bg-slate-950/90">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-3 px-5 py-3">
          <button onClick={() => go({ kind: 'home' })} className="flex items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
            <span className="grid h-9 w-9 place-items-center rounded-full bg-gradient-to-br from-amber-400 to-orange-600 text-white">◉</span>
            MercuReal Chat
          </button>
          <nav className="flex gap-1 text-sm font-semibold">
            <button onClick={() => go({ kind: 'home' })} className="rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">Feed</button>
            <button onClick={() => go({ kind: 'groups' })} className="rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">Groups</button>
            <button onClick={() => go({ kind: 'saved' })} className="rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">Saved</button>
            <button onClick={() => go({ kind: 'profile', userId: me.id })} className="rounded-full px-3 py-1.5 hover:bg-slate-100 dark:hover:bg-slate-800">My profile</button>
          </nav>
          <form className="ml-auto flex gap-2" onSubmit={(e) => { e.preventDefault(); if (searchQ.trim()) go({ kind: 'search', q: searchQ.trim() }) }}>
            <input aria-label="Search" value={searchQ} onChange={(e) => setSearchQ(e.target.value)} placeholder="Search people & posts…" className="w-44 rounded-full border border-slate-300 px-4 py-1.5 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          </form>
          <div className="relative">
            <button aria-label="Notifications" onClick={async () => { setShowNotifs(!showNotifs); if (!showNotifs) { await api('/api/notifications/read', { method: 'POST' }); setUnread(0) } }} className="relative rounded-full border border-slate-300 px-3 py-1.5 dark:border-slate-700">
              🔔{unread > 0 && <span className="absolute -right-1 -top-1 grid h-5 w-5 place-items-center rounded-full bg-red-500 text-[11px] font-bold text-white">{unread}</span>}
            </button>
            {showNotifs && (
              <div className="absolute right-0 mt-2 max-h-96 w-80 overflow-y-auto rounded-3xl border border-slate-200 bg-white p-4 shadow-xl dark:border-slate-800 dark:bg-slate-900">
                <h2 className="font-extrabold text-slate-900 dark:text-white">Notifications</h2>
                {notifs.length === 0 && <p className="mt-2 text-sm text-slate-500">Nothing yet.</p>}
                <ul className="mt-2 space-y-2 text-sm">
                  {notifs.map((n) => (
                    <li key={n.id} className={n.read ? 'text-slate-500' : 'font-semibold text-slate-900 dark:text-white'}>
                      <button className="text-left" onClick={() => { setShowNotifs(false); go({ kind: 'profile', userId: n.actorId }) }}>{n.text}</button>
                      <span className="block text-xs font-normal text-slate-400">{n.createdAt} UTC</span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
          <span className="hidden items-center gap-2 text-sm font-semibold sm:flex"><Avatar user={me} size="h-8 w-8" />{me.name}{me.isAdmin && <span className="rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 dark:bg-amber-950">admin</span>}</span>
          <button onClick={async () => { await api('/api/auth/logout', { method: 'POST' }); setMe(null) }} className="rounded-full border border-slate-300 px-4 py-1.5 text-sm font-semibold dark:border-slate-700">Sign out</button>
        </div>
      </header>

      <main className="mx-auto grid max-w-6xl gap-6 px-5 py-8 lg:grid-cols-[1fr_320px]">
        <section className="min-w-0">
          {view.kind === 'groups' && <GroupsView groups={groups} refresh={refreshSide} open={(g) => go({ kind: 'group', group: g })} />}
          {view.kind === 'group' && (
            <div className={`${card} mb-6`}>
              <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">{view.group.name}</h1>
              <p className="mt-1 text-sm">{view.group.description}</p>
              <p className="mt-2 text-xs text-slate-500">{view.group.members} members · created by {view.group.owner}</p>
              <button onClick={async () => { await api(`/api/groups/${view.group.id}/${view.group.joined ? 'leave' : 'join'}`, { method: 'POST' }); await refreshSide(); go({ kind: 'groups' }) }} className={`${btn} mt-3`}>
                {view.group.joined ? 'Leave group' : 'Join group'}
              </button>
            </div>
          )}
          {view.kind === 'profile' && <ProfileView me={me} userId={view.userId} setMe={setMe} openChat={openChat} refreshSide={refreshSide} goProfile={(id) => go({ kind: 'profile', userId: id })} />}
          {view.kind === 'saved' && <h1 className="mb-6 text-2xl font-extrabold text-slate-900 dark:text-white">Saved posts</h1>}
          {view.kind === 'search' && <SearchView q={view.q} posts={posts} goProfile={(id) => go({ kind: 'profile', userId: id })} />}

          {(view.kind === 'home' || (view.kind === 'group' && view.group.joined) || (view.kind === 'profile' && view.userId === me.id)) && (
            <Composer me={me} groupId={view.kind === 'group' ? view.group.id : 0} onPosted={async () => { await loadPosts(view) }} />
          )}

          {view.kind !== 'groups' && view.kind !== 'search' && (
            <PostList me={me} posts={posts} reload={async () => { await loadPosts(view); await refreshSide() }} goProfile={(id) => go({ kind: 'profile', userId: id })} />
          )}
          {view.kind === 'search' && <PostList me={me} posts={posts} reload={async () => loadPosts(view)} goProfile={(id) => go({ kind: 'profile', userId: id })} />}
        </section>

        <aside className="space-y-6">
          <section className={card}>
            <h2 className="font-extrabold text-slate-900 dark:text-white">People</h2>
            {people.length === 0 && <p className="mt-3 text-sm text-slate-500">No other members yet. Invite someone to join.</p>}
            <ul className="mt-3 space-y-3">
              {people.map((person) => (
                <li key={person.id} className="flex items-center gap-3">
                  <button onClick={() => go({ kind: 'profile', userId: person.id })}><Avatar user={person} size="h-9 w-9" /></button>
                  <span className="min-w-0 flex-1">
                    <button onClick={() => go({ kind: 'profile', userId: person.id })} className="block truncate font-semibold text-slate-900 dark:text-white">{person.name}</button>
                    <span className="block truncate text-xs text-slate-500">{person.status || person.location || person.bio}{person.online ? ' · online' : ''}</span>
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
    </div>
  )
}

function Composer({ me, groupId, onPosted }: { me: User; groupId: number; onPosted: () => Promise<void> }) {
  const [draft, setDraft] = useState('')
  const [title, setTitle] = useState('')
  const [note, setNote] = useState(false)
  const [imageUrl, setImageUrl] = useState('')
  const [busy, setBusy] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)
  async function post() {
    setBusy(true)
    try {
      await api('/api/posts', { method: 'POST', body: JSON.stringify({ body: draft, title, type: note ? 'note' : 'post', imageUrl, groupId }) })
      setDraft(''); setTitle(''); setImageUrl(''); setNote(false)
      await onPosted()
    } catch (e) { alert(e instanceof Error ? e.message : 'Could not post') } finally { setBusy(false) }
  }
  return (
    <div className={`${card} mb-6`}>
      {note && <input aria-label="Note title" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Note title" className={`${input} mb-3`} />}
      <textarea aria-label="Share something" value={draft} onChange={(e) => setDraft(e.target.value)} rows={note ? 6 : 3}
        placeholder={note ? 'Write your note…' : `What's on your mind, ${me.name.split(' ')[0]}?`}
        className="w-full resize-none rounded-2xl border border-slate-300 p-4 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
      {imageUrl && <img src={imageUrl} alt="Attached" className="mt-3 max-h-64 rounded-2xl object-cover" />}
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
          onChange={async (e) => { const f = e.target.files?.[0]; if (f) { try { setImageUrl(await upload(f)) } catch (err) { alert(err instanceof Error ? err.message : 'Upload failed') } } }} />
        <button onClick={() => fileRef.current?.click()} className={chip}>📷 Photo</button>
        <button onClick={() => setNote(!note)} className={`${chip} ${note ? 'bg-amber-500 text-white' : ''}`}>📝 Note</button>
        {imageUrl && <button onClick={() => setImageUrl('')} className="text-xs font-semibold text-red-500">Remove photo</button>}
        <button onClick={post} disabled={busy || (!draft.trim() && !imageUrl) || (note && !title.trim())} className={`${btn} ml-auto`}>{note ? 'Publish note' : 'Post'}</button>
      </div>
    </div>
  )
}

function PostList({ me, posts, reload, goProfile }: { me: User; posts: Post[]; reload: () => Promise<void>; goProfile: (id: number) => void }) {
  const [openComments, setOpenComments] = useState<number | null>(null)
  const [comments, setComments] = useState<Comment[]>([])
  const [commentDraft, setCommentDraft] = useState('')
  async function toggleComments(postId: number) {
    if (openComments === postId) { setOpenComments(null); return }
    setOpenComments(postId)
    setComments(await api<Comment[]>(`/api/posts/${postId}/comments`))
  }
  if (posts.length === 0) return <p className="rounded-3xl border border-dashed border-slate-300 p-10 text-center dark:border-slate-700">Nothing here yet.</p>
  return (
    <div className="space-y-4">
      {posts.map((p) => (
        <article key={p.id} className={card}>
          <div className="flex items-center gap-3">
            <button onClick={() => goProfile(p.authorId)}><Avatar user={{ name: p.author, avatarUrl: p.authorAvatar }} /></button>
            <div className="min-w-0">
              <button onClick={() => goProfile(p.authorId)} className="font-bold text-slate-900 dark:text-white">{p.author}</button>
              {p.authorStatus && <span className="ml-2 text-xs text-slate-500">· {p.authorStatus}</span>}
              <p className="text-xs text-slate-500">{p.createdAt} UTC{p.groupName ? ` · in ${p.groupName}` : ''}{p.type === 'note' ? ' · note' : ''}</p>
            </div>
            {(p.authorId === me.id || me.isAdmin) && (
              <button onClick={async () => { await api(`/api/posts/${p.id}`, { method: 'DELETE' }); await reload() }} className="ml-auto text-xs font-semibold text-red-500">Delete</button>
            )}
          </div>
          {p.title && <h2 className="mt-4 text-xl font-extrabold text-slate-900 dark:text-white">{p.title}</h2>}
          {p.body && <p className="mt-3 whitespace-pre-wrap leading-relaxed">{p.body}</p>}
          {p.imageUrl && <img src={p.imageUrl} alt="" className="mt-4 max-h-[28rem] w-full rounded-2xl object-cover" />}
          <div className="mt-4 flex flex-wrap gap-2">
            <button onClick={async () => { await api(`/api/posts/${p.id}/like`, { method: 'POST' }); await reload() }} className={`rounded-full px-4 py-1.5 text-sm font-semibold ${p.liked ? 'bg-amber-500 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>♥ {p.likes}</button>
            <button onClick={() => toggleComments(p.id)} className={chip}>Comments ({p.comments})</button>
            <button onClick={async () => { await api(`/api/posts/${p.id}/save`, { method: 'POST' }); await reload() }} className={`rounded-full px-4 py-1.5 text-sm font-semibold ${p.saved ? 'bg-slate-900 text-white dark:bg-white dark:text-slate-900' : 'bg-slate-100 dark:bg-slate-800'}`}>{p.saved ? 'Saved' : 'Save'}</button>
          </div>
          {openComments === p.id && (
            <div className="mt-4 space-y-3 border-t border-slate-200 pt-4 dark:border-slate-800">
              {comments.map((c) => (
                <p key={c.id} className="text-sm">
                  <button onClick={() => goProfile(c.authorId)} className="font-bold text-slate-900 dark:text-white">{c.author}:</button> {c.body}
                </p>
              ))}
              <div className="flex gap-2">
                <input value={commentDraft} onChange={(e) => setCommentDraft(e.target.value)} placeholder="Write a comment…" className="flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
                <button onClick={async () => { if (!commentDraft.trim()) return; await api(`/api/posts/${p.id}/comments`, { method: 'POST', body: JSON.stringify({ body: commentDraft }) }); setCommentDraft(''); setComments(await api<Comment[]>(`/api/posts/${p.id}/comments`)); await reload() }} className="rounded-full bg-slate-900 px-4 py-2 text-sm font-bold text-white dark:bg-white dark:text-slate-900">Send</button>
              </div>
            </div>
          )}
        </article>
      ))}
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
        <button disabled={!name.trim()} onClick={async () => { await api('/api/groups', { method: 'POST', body: JSON.stringify({ name, description }) }); setName(''); setDescription(''); await refresh() }} className={`${btn} mt-3`}>Create group</button>
      </div>
      <div className="space-y-4">
        {groups.length === 0 && <p className="rounded-3xl border border-dashed border-slate-300 p-10 text-center dark:border-slate-700">No groups yet. Start the first one.</p>}
        {groups.map((g) => (
          <article key={g.id} className={card}>
            <button onClick={() => open(g)} className="text-lg font-extrabold text-slate-900 dark:text-white">{g.name}</button>
            <p className="mt-1 text-sm">{g.description}</p>
            <p className="mt-2 text-xs text-slate-500">{g.members} members · by {g.owner}</p>
            <div className="mt-3 flex gap-2">
              <button onClick={() => open(g)} className={chip}>Open</button>
              <button onClick={async () => { await api(`/api/groups/${g.id}/${g.joined ? 'leave' : 'join'}`, { method: 'POST' }); await refresh() }} className={btn}>{g.joined ? 'Leave' : 'Join'}</button>
            </div>
          </article>
        ))}
      </div>
    </div>
  )
}

function ProfileView({ me, userId, setMe, openChat, refreshSide, goProfile }: {
  me: User; userId: number; setMe: (u: User) => void; openChat: (u: User) => void; refreshSide: () => Promise<void>; goProfile: (id: number) => void
}) {
  const [profile, setProfile] = useState<User | null>(null)
  const [wall, setWall] = useState<Comment[]>([])
  const [wallDraft, setWallDraft] = useState('')
  const [editing, setEditing] = useState(false)
  const [form, setForm] = useState({ name: '', bio: '', location: '', status: '' })
  const fileRef = useRef<HTMLInputElement>(null)
  const load = useCallback(async () => {
    const [u, w] = await Promise.all([api<User>(`/api/users/${userId}`), api<Comment[]>(`/api/users/${userId}/wall`)])
    setProfile(u); setWall(w)
    setForm({ name: u.name, bio: u.bio, location: u.location, status: u.status })
  }, [userId])
  useEffect(() => { load().catch(() => setProfile(null)) }, [load])
  if (!profile) return <p className={`${card} mb-6`}>Loading profile…</p>
  const isMe = profile.id === me.id
  return (
    <div className={`${card} mb-6`}>
      <div className="flex flex-wrap items-center gap-4">
        <Avatar user={profile} size="h-20 w-20" />
        <div className="min-w-0 flex-1">
          <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">{profile.name}{profile.isAdmin && <span className="ml-2 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-bold text-amber-700 dark:bg-amber-950">admin</span>}</h1>
          {profile.status && <p className="text-sm font-semibold text-amber-600">{profile.status}</p>}
          <p className="text-sm">{profile.bio}</p>
          <p className="text-xs text-slate-500">{profile.location}{profile.online ? ' · online now' : ''}</p>
        </div>
      </div>
      <div className="mt-4 flex flex-wrap gap-2">
        {isMe && <>
          <button onClick={() => setEditing(!editing)} className={chip}>Edit profile</button>
          <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
            onChange={async (e) => { const f = e.target.files?.[0]; if (!f) return; const formData = new FormData(); formData.append('image', f); const res = await fetch('/api/me/avatar', { method: 'POST', body: formData }); if (res.ok) { setMe(await res.json()); await load(); await refreshSide() } }} />
          <button onClick={() => fileRef.current?.click()} className={chip}>📷 Avatar</button>
        </>}
        {!isMe && <>
          {profile.friendStatus === 'none' && <button onClick={async () => { await api(`/api/friends/${profile.id}`, { method: 'POST' }); await load() }} className={btn}>Add friend</button>}
          {profile.friendStatus === 'pending_out' && <span className={chip}>Request sent</span>}
          {profile.friendStatus === 'pending_in' && <button onClick={async () => { await api(`/api/friends/${profile.id}/accept`, { method: 'POST' }); await load() }} className={btn}>Accept friend request</button>}
          {profile.friendStatus === 'accepted' && <span className={chip}>Friends ✓</span>}
          <button onClick={() => openChat(profile)} className={chip}>Message</button>
          <button onClick={async () => { await api(`/api/users/${profile.id}/poke`, { method: 'POST' }); alert(`You poked ${profile.name}`) }} className={chip}>👉 Poke</button>
          {me.isAdmin && <button onClick={async () => { if (confirm(`Ban ${profile.name}?`)) { await api(`/api/admin/users/${profile.id}/ban`, { method: 'POST', body: JSON.stringify({ banned: true }) }); await refreshSide(); alert('User banned') } }} className="rounded-full bg-red-100 px-4 py-1.5 text-sm font-semibold text-red-600 dark:bg-red-950">Ban user</button>}
        </>}
      </div>
      {editing && isMe && (
        <div className="mt-4 space-y-2">
          <input aria-label="Name" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="Name" className={input} />
          <input aria-label="Status" value={form.status} onChange={(e) => setForm({ ...form, status: e.target.value })} placeholder="Status / mood" className={input} />
          <input aria-label="Bio" value={form.bio} onChange={(e) => setForm({ ...form, bio: e.target.value })} placeholder="Bio" className={input} />
          <input aria-label="Location" value={form.location} onChange={(e) => setForm({ ...form, location: e.target.value })} placeholder="Location" className={input} />
          <button onClick={async () => { const u = await api<User>('/api/me', { method: 'PATCH', body: JSON.stringify(form) }); setMe(u); setEditing(false); await load(); await refreshSide() }} className={btn}>Save profile</button>
        </div>
      )}
      <div className="mt-6 border-t border-slate-200 pt-4 dark:border-slate-800">
        <h2 className="font-extrabold text-slate-900 dark:text-white">Wall</h2>
        <div className="mt-3 space-y-2">
          {wall.length === 0 && <p className="text-sm text-slate-500">No wall comments yet.</p>}
          {wall.map((c) => (
            <p key={c.id} className="text-sm">
              <button onClick={() => goProfile(c.authorId)} className="font-bold text-slate-900 dark:text-white">{c.author}:</button> {c.body}
              <span className="block text-xs text-slate-400">{c.createdAt} UTC</span>
            </p>
          ))}
        </div>
        <div className="mt-3 flex gap-2">
          <input value={wallDraft} onChange={(e) => setWallDraft(e.target.value)} placeholder={`Write on ${isMe ? 'your' : profile.name + "'s"} wall…`} className="flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
          <button onClick={async () => { if (!wallDraft.trim()) return; await api(`/api/users/${profile.id}/wall`, { method: 'POST', body: JSON.stringify({ body: wallDraft }) }); setWallDraft(''); await load() }} className="rounded-full bg-slate-900 px-4 py-2 text-sm font-bold text-white dark:bg-white dark:text-slate-900">Sign wall</button>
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
      <h1 className="mb-4 text-2xl font-extrabold text-slate-900 dark:text-white">Results for “{q}”</h1>
      {users.length > 0 && (
        <div className={`${card} mb-4`}>
          <h2 className="font-extrabold text-slate-900 dark:text-white">People</h2>
          <ul className="mt-3 space-y-3">
            {users.map((u) => (
              <li key={u.id} className="flex items-center gap-3">
                <button onClick={() => goProfile(u.id)}><Avatar user={u} size="h-9 w-9" /></button>
                <span className="min-w-0">
                  <button onClick={() => goProfile(u.id)} className="block truncate font-semibold text-slate-900 dark:text-white">{u.name}</button>
                  <span className="block truncate text-xs text-slate-500">{u.status || u.location || u.bio}</span>
                </span>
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
        <input value={draft} onChange={(e) => setDraft(e.target.value)} onKeyDown={async (e) => { if (e.key === 'Enter' && draft.trim()) { await api('/api/shouts', { method: 'POST', body: JSON.stringify({ body: draft }) }); setDraft(''); await refresh() } }} placeholder="Shout something…" className="flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        <button onClick={async () => { if (!draft.trim()) return; await api('/api/shouts', { method: 'POST', body: JSON.stringify({ body: draft }) }); setDraft(''); await refresh() }} className="rounded-full bg-amber-500 px-4 py-2 text-sm font-bold text-white">Shout</button>
      </div>
    </section>
  )
}

function ChatPanel({ me, person, messages, reload }: { me: User; person: User; messages: Message[]; reload: () => Promise<void> }) {
  const [draft, setDraft] = useState('')
  async function send() {
    if (!draft.trim()) return
    await api(`/api/messages/${person.id}`, { method: 'POST', body: JSON.stringify({ body: draft }) })
    setDraft('')
    await reload()
  }
  return (
    <section className={card} aria-live="polite">
      <h2 className="font-extrabold text-slate-900 dark:text-white">Chat with {person.name}</h2>
      <div className="mt-4 max-h-72 space-y-2 overflow-y-auto">
        {messages.length === 0 && <p className="text-sm text-slate-500">No messages yet. Say hello.</p>}
        {messages.map((m) => (
          <p key={m.id} className={`max-w-[85%] rounded-2xl px-3.5 py-2 text-sm ${m.fromId === me.id ? 'ml-auto bg-amber-500 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>{m.body}</p>
        ))}
      </div>
      <div className="mt-4 flex gap-2">
        <input value={draft} onChange={(e) => setDraft(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && send()} placeholder="Message…" className="flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
        <button onClick={send} className="rounded-full bg-amber-500 px-4 py-2 text-sm font-bold text-white">Send</button>
      </div>
      <button onClick={reload} className="mt-3 text-xs font-semibold text-slate-500">Refresh messages</button>
    </section>
  )
}

function AuthScreen({ error, onAuth }: { error: string; onAuth: (mode: 'login' | 'signup', email: string, name: string, password: string) => void }) {
  const [mode, setMode] = useState<'login' | 'signup'>('signup')
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  return (
    <div className="grid min-h-screen place-items-center bg-slate-50 px-5 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <div className="w-full max-w-md rounded-3xl border border-slate-200 bg-white p-8 shadow-sm dark:border-slate-800 dark:bg-slate-900">
        <p className="text-4xl" aria-hidden="true">◉</p>
        <h1 className="mt-3 text-3xl font-extrabold text-slate-900 dark:text-white">MercuReal Chat</h1>
        <p className="mt-2 text-sm">A modern social core by MercuReal Tech Solutions — feed, groups, photos, notes, and private messaging.</p>
        {error && <p role="alert" className="mt-4 rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-600 dark:bg-red-950">{error}</p>}
        <div className="mt-6 space-y-3">
          {mode === 'signup' && <input aria-label="Name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Your name" className={input} />}
          <input aria-label="Email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="Email" className={input} />
          <input aria-label="Password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="Password (8+ characters)" className={input} />
          <button onClick={() => onAuth(mode, email, name, password)} className="w-full rounded-full bg-amber-500 py-3.5 font-bold text-white transition hover:bg-amber-600">
            {mode === 'signup' ? 'Create account' : 'Sign in'}
          </button>
          <button onClick={() => setMode(mode === 'signup' ? 'login' : 'signup')} className="w-full text-sm font-semibold text-slate-500">
            {mode === 'signup' ? 'Already have an account? Sign in' : 'New here? Create an account'}
          </button>
        </div>
      </div>
    </div>
  )
}
