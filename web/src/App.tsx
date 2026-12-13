import { useCallback, useEffect, useState } from 'react'

type User = { id: number; email?: string; name: string; bio: string; location: string }
type Post = { id: number; authorId: number; author: string; body: string; createdAt: string; likes: number; liked: boolean; comments: number }
type Comment = { id: number; author: string; body: string; createdAt: string }
type Message = { id: number; fromId: number; toId: number; body: string; createdAt: string }

async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, { headers: { 'Content-Type': 'application/json' }, ...init })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error ?? 'Something went wrong')
  return data as T
}

export default function App() {
  const [me, setMe] = useState<User | null>(null)
  const [loading, setLoading] = useState(true)
  const [posts, setPosts] = useState<Post[]>([])
  const [people, setPeople] = useState<User[]>([])
  const [draft, setDraft] = useState('')
  const [error, setError] = useState('')
  const [chatWith, setChatWith] = useState<User | null>(null)
  const [messages, setMessages] = useState<Message[]>([])
  const [messageDraft, setMessageDraft] = useState('')
  const [openComments, setOpenComments] = useState<number | null>(null)
  const [comments, setComments] = useState<Comment[]>([])
  const [commentDraft, setCommentDraft] = useState('')

  const refresh = useCallback(async () => {
    const [feed, users] = await Promise.all([api<Post[]>('/api/posts'), api<User[]>('/api/users')])
    setPosts(feed)
    setPeople(users)
  }, [])

  useEffect(() => {
    api<User>('/api/me')
      .then(async (user) => { setMe(user); await refresh() })
      .catch(() => setMe(null))
      .finally(() => setLoading(false))
  }, [refresh])

  async function auth(mode: 'login' | 'signup', email: string, name: string, password: string) {
    setError('')
    try {
      const user = await api<User>(`/api/auth/${mode}`, { method: 'POST', body: JSON.stringify({ email, name, password }) })
      setMe(user)
      await refresh()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not sign in')
    }
  }

  async function post() {
    if (!draft.trim()) return
    await api('/api/posts', { method: 'POST', body: JSON.stringify({ body: draft }) })
    setDraft('')
    await refresh()
  }

  async function openChat(person: User) {
    setChatWith(person)
    setMessages(await api<Message[]>(`/api/messages/${person.id}`))
  }

  async function sendMessage() {
    if (!chatWith || !messageDraft.trim()) return
    await api(`/api/messages/${chatWith.id}`, { method: 'POST', body: JSON.stringify({ body: messageDraft }) })
    setMessageDraft('')
    setMessages(await api<Message[]>(`/api/messages/${chatWith.id}`))
  }

  async function toggleComments(postId: number) {
    if (openComments === postId) { setOpenComments(null); return }
    setOpenComments(postId)
    setComments(await api<Comment[]>(`/api/posts/${postId}/comments`))
  }

  if (loading) return <div className="grid min-h-screen place-items-center bg-slate-50 text-slate-600 dark:bg-slate-950 dark:text-slate-300">Loading MercuReal Chat…</div>
  if (!me) return <AuthScreen error={error} onAuth={auth} />

  return (
    <div className="min-h-screen bg-slate-50 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <header className="sticky top-0 border-b border-slate-200 bg-white/90 backdrop-blur dark:border-slate-800 dark:bg-slate-950/90">
        <div className="mx-auto flex max-w-6xl items-center justify-between px-5 py-4">
          <p className="flex items-center gap-2 text-lg font-extrabold text-slate-900 dark:text-white">
            <span className="grid h-9 w-9 place-items-center rounded-full bg-gradient-to-br from-amber-400 to-orange-600 text-white">◉</span>
            MercuReal Chat
          </p>
          <div className="flex items-center gap-3 text-sm">
            <span className="hidden font-semibold sm:block">{me.name}</span>
            <button onClick={async () => { await api('/api/auth/logout', { method: 'POST' }); setMe(null) }} className="rounded-full border border-slate-300 px-4 py-1.5 font-semibold dark:border-slate-700">Sign out</button>
          </div>
        </div>
      </header>

      <main className="mx-auto grid max-w-6xl gap-6 px-5 py-8 lg:grid-cols-[1fr_320px]">
        <section>
          <div className="rounded-3xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-800 dark:bg-slate-900">
            <label className="sr-only" htmlFor="post">Share something</label>
            <textarea id="post" value={draft} onChange={(e) => setDraft(e.target.value)} rows={3} placeholder={`What's on your mind, ${me.name.split(' ')[0]}?`} className="w-full resize-none rounded-2xl border border-slate-300 p-4 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
            <div className="mt-3 flex justify-end">
              <button onClick={post} disabled={!draft.trim()} className="rounded-full bg-amber-500 px-6 py-2.5 text-sm font-bold text-white transition enabled:hover:bg-amber-600 disabled:opacity-40">Post</button>
            </div>
          </div>

          <div className="mt-6 space-y-4">
            {posts.length === 0 && <p className="rounded-3xl border border-dashed border-slate-300 p-10 text-center dark:border-slate-700">No posts yet. Start the conversation.</p>}
            {posts.map((p) => (
              <article key={p.id} className="rounded-3xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-800 dark:bg-slate-900">
                <div className="flex items-center gap-3">
                  <span className="grid h-10 w-10 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950">{p.author.charAt(0).toUpperCase()}</span>
                  <div>
                    <p className="font-bold text-slate-900 dark:text-white">{p.author}</p>
                    <p className="text-xs text-slate-500">{p.createdAt} UTC</p>
                  </div>
                  {p.authorId === me.id && (
                    <button onClick={async () => { await api(`/api/posts/${p.id}`, { method: 'DELETE' }); await refresh() }} className="ml-auto text-xs font-semibold text-red-500">Delete</button>
                  )}
                </div>
                <p className="mt-4 whitespace-pre-wrap leading-relaxed">{p.body}</p>
                <div className="mt-4 flex gap-2 text-sm font-semibold">
                  <button onClick={async () => { await api(`/api/posts/${p.id}/like`, { method: 'POST' }); await refresh() }} className={`rounded-full px-4 py-1.5 ${p.liked ? 'bg-amber-500 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>♥ {p.likes}</button>
                  <button onClick={() => toggleComments(p.id)} className="rounded-full bg-slate-100 px-4 py-1.5 dark:bg-slate-800">Comments ({p.comments})</button>
                </div>
                {openComments === p.id && (
                  <div className="mt-4 space-y-3 border-t border-slate-200 pt-4 dark:border-slate-800">
                    {comments.map((c) => (
                      <p key={c.id} className="text-sm"><span className="font-bold text-slate-900 dark:text-white">{c.author}:</span> {c.body}</p>
                    ))}
                    <div className="flex gap-2">
                      <input value={commentDraft} onChange={(e) => setCommentDraft(e.target.value)} placeholder="Write a comment…" className="flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
                      <button onClick={async () => { if (!commentDraft.trim()) return; await api(`/api/posts/${p.id}/comments`, { method: 'POST', body: JSON.stringify({ body: commentDraft }) }); setCommentDraft(''); setComments(await api<Comment[]>(`/api/posts/${p.id}/comments`)); await refresh() }} className="rounded-full bg-slate-900 px-4 py-2 text-sm font-bold text-white dark:bg-white dark:text-slate-900">Send</button>
                    </div>
                  </div>
                )}
              </article>
            ))}
          </div>
        </section>

        <aside className="space-y-6">
          <section className="rounded-3xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-800 dark:bg-slate-900">
            <h2 className="font-extrabold text-slate-900 dark:text-white">People</h2>
            {people.length === 0 && <p className="mt-3 text-sm text-slate-500">No other members yet. Invite someone to join.</p>}
            <ul className="mt-3 space-y-3">
              {people.map((person) => (
                <li key={person.id} className="flex items-center gap-3">
                  <span className="grid h-9 w-9 place-items-center rounded-full bg-slate-200 font-bold dark:bg-slate-800">{person.name.charAt(0).toUpperCase()}</span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-semibold text-slate-900 dark:text-white">{person.name}</span>
                    <span className="block truncate text-xs text-slate-500">{person.location || person.bio}</span>
                  </span>
                  <button onClick={() => openChat(person)} className="rounded-full bg-amber-100 px-3.5 py-1.5 text-xs font-bold text-amber-700 dark:bg-amber-950 dark:text-amber-300">Message</button>
                </li>
              ))}
            </ul>
          </section>

          {chatWith && (
            <section className="rounded-3xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-800 dark:bg-slate-900" aria-live="polite">
              <h2 className="font-extrabold text-slate-900 dark:text-white">Chat with {chatWith.name}</h2>
              <div className="mt-4 max-h-72 space-y-2 overflow-y-auto">
                {messages.length === 0 && <p className="text-sm text-slate-500">No messages yet. Say hello.</p>}
                {messages.map((m) => (
                  <p key={m.id} className={`max-w-[85%] rounded-2xl px-3.5 py-2 text-sm ${m.fromId === me.id ? 'ml-auto bg-amber-500 text-white' : 'bg-slate-100 dark:bg-slate-800'}`}>{m.body}</p>
                ))}
              </div>
              <div className="mt-4 flex gap-2">
                <input value={messageDraft} onChange={(e) => setMessageDraft(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && sendMessage()} placeholder="Message…" className="flex-1 rounded-full border border-slate-300 px-4 py-2 text-sm outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
                <button onClick={sendMessage} className="rounded-full bg-amber-500 px-4 py-2 text-sm font-bold text-white">Send</button>
              </div>
              <button onClick={() => openChat(chatWith)} className="mt-3 text-xs font-semibold text-slate-500">Refresh messages</button>
            </section>
          )}
        </aside>
      </main>
    </div>
  )
}

function AuthScreen({ error, onAuth }: { error: string; onAuth: (mode: 'login' | 'signup', email: string, name: string, password: string) => void }) {
  const [mode, setMode] = useState<'login' | 'signup'>('signup')
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const input = 'w-full rounded-2xl border border-slate-300 px-4 py-3 outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800'
  return (
    <div className="grid min-h-screen place-items-center bg-slate-50 px-5 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <div className="w-full max-w-md rounded-3xl border border-slate-200 bg-white p-8 shadow-sm dark:border-slate-800 dark:bg-slate-900">
        <p className="text-4xl" aria-hidden="true">◉</p>
        <h1 className="mt-3 text-3xl font-extrabold text-slate-900 dark:text-white">MercuReal Chat</h1>
        <p className="mt-2 text-sm">A modern social core by MercuReal Tech Solutions — feed, friends, and private messaging.</p>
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
