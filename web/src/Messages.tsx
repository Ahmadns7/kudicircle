import { useCallback, useEffect, useRef, useState } from 'react'
import { OUTBOX_FLUSHED_EVENT, Skeleton, act, api, btn, chip, enqueueOutbox, isNetworkError, responsiveImg, toast } from './ui'
import { ReportBlockMenu } from './Trust'
import { GuidedEmptyState } from './Onboarding'

// Dedicated Messages page (Messenger-style): conversation list is its own
// full page on mobile; opening a thread swaps to a full-screen view with a
// sticky header (back, avatar, name, presence) and a sticky composer, the
// message list scrolling between them. Desktop keeps both panes side by
// side. All messaging features are preserved: send, reactions, pin,
// edit/delete own, typing, read receipts, report/block, scam warnings.

export type ChatPeer = {
  id: number; name: string; username: string; avatarUrl: string
  online?: boolean; status?: string
}

type Conversation = {
  peerId: number; peerName: string; peerUsername: string; peerAvatar: string
  peerStatus: string; peerOnline: boolean; lastMessageId: number
  lastFromId: number; lastBody: string; lastDeleted: boolean
  lastAt: string; unread: number
}

type Msg = {
  id: number; fromId: number; toId: number; body: string; createdAt: string
  editedAt?: string; deleted: boolean; pinned: boolean; readByPeer: boolean
  reactions: Record<string, number>; myReaction?: string
  /** Optimistic local bubble (negative id): sending or queued offline. */
  pending?: 'sending' | 'queued'
}

type ScamWarning = { code: string; severity: string; message: string }

const REACTIONS = ['❤️', '👍', '😂', '😮', '😢', '🙏']

function peerOf(c: Conversation): ChatPeer {
  return {
    id: c.peerId, name: c.peerName, username: c.peerUsername,
    avatarUrl: c.peerAvatar, online: c.peerOnline, status: c.peerStatus,
  }
}

function Avatar({ peer, size = 'h-11 w-11' }: { peer: ChatPeer; size?: string }) {
  return (
    <span className="relative inline-block shrink-0">
      {peer.avatarUrl
        ? <img src={peer.avatarUrl} {...responsiveImg(peer.avatarUrl, '44px', [88, 176])} alt="" width={88} height={88} loading="lazy" decoding="async" className={`${size} rounded-full object-cover`} />
        : <span className={`grid ${size} place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950`}>{peer.name.charAt(0).toUpperCase()}</span>}
      {peer.online && <span aria-hidden="true" className="absolute bottom-0 right-0 h-3 w-3 rounded-full border-2 border-white bg-green-500 dark:border-slate-900" />}
    </span>
  )
}

// Server timestamps are UTC "YYYY-MM-DD HH:MM:SS"; show a short local label.
function shortTime(utc: string): string {
  const d = new Date(utc.replace(' ', 'T') + 'Z')
  if (Number.isNaN(d.getTime())) return utc
  const now = new Date()
  const sameDay = d.toDateString() === now.toDateString()
  if (sameDay) return d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
  const yesterday = new Date(now); yesterday.setDate(now.getDate() - 1)
  if (d.toDateString() === yesterday.toDateString()) return 'Yesterday'
  return d.toLocaleDateString([], { day: 'numeric', month: 'short' })
}

export default function MessagesPage({ me, people, initialPeer, onInitialPeerConsumed, goProfile, onUnreadTotal }: {
  me: { id: number; name: string }
  people: ChatPeer[]
  initialPeer: ChatPeer | null
  onInitialPeerConsumed: () => void
  goProfile: (id: number) => void
  onUnreadTotal: (total: number) => void
}) {
  const [conversations, setConversations] = useState<Conversation[]>([])
  const [listLoading, setListLoading] = useState(true)
  const [listError, setListError] = useState(false)
  const [active, setActive] = useState<ChatPeer | null>(null)
  const [messages, setMessages] = useState<Msg[]>([])
  const [pinned, setPinned] = useState<Msg[]>([])
  const [threadLoading, setThreadLoading] = useState(false)
  const [draft, setDraft] = useState('')
  const [sending, setSending] = useState(false)
  const [typing, setTyping] = useState(false)
  const [filter, setFilter] = useState('')
  const [showNew, setShowNew] = useState(false)
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [scamWarnings, setScamWarnings] = useState<ScamWarning[]>([])
  const [scamDismissedFor, setScamDismissedFor] = useState(0)

  const scrollRef = useRef<HTMLDivElement>(null)
  const composerRef = useRef<HTMLTextAreaElement>(null)
  const activeIdRef = useRef(0)
  const lastTypingSent = useRef(0)
  const nearBottomRef = useRef(true)
  const firstLoadRef = useRef(true)

  const loadList = useCallback(async () => {
    try {
      const list = await api<Conversation[]>('/api/conversations')
      setConversations(list)
      setListError(false)
      onUnreadTotal(list.reduce((sum, c) => sum + c.unread, 0))
    } catch {
      setListError(true)
    } finally {
      setListLoading(false)
    }
  }, [onUnreadTotal])

  useEffect(() => { void loadList() }, [loadList])
  // Keep the list + unread badges fresh while the page is open.
  useEffect(() => {
    const t = window.setInterval(() => { void loadList() }, 10000)
    return () => window.clearInterval(t)
  }, [loadList])

  const scrollToLatest = useCallback((smooth = false) => {
    const el = scrollRef.current
    if (el) el.scrollTo({ top: el.scrollHeight, behavior: smooth ? 'smooth' : 'auto' })
  }, [])

  const loadThread = useCallback(async (peerId: number, markRead: boolean) => {
    const [msgs, pins] = await Promise.all([
      api<Msg[]>(`/api/conversations/${peerId}/messages`),
      api<Msg[]>(`/api/conversations/${peerId}/pinned`).catch(() => [] as Msg[]),
    ])
    if (activeIdRef.current !== peerId) return
    setMessages((prev) => {
      // Keep optimistic bubbles until their server copy lands (same
      // body, timestamped at/after the temp, with clock-skew slack) —
      // an older identical message must not swallow a queued one.
      const temps = prev.filter((m) => m.id < 0 && m.pending &&
        !msgs.some((srv) => srv.fromId === m.fromId && srv.body === m.body &&
          Date.parse(srv.createdAt.replace(' ', 'T') + 'Z') >=
            Date.parse(m.createdAt.replace(' ', 'T') + 'Z') - 5 * 60_000))
      return [...msgs, ...temps]
    })
    setPinned(pins)
    if (markRead) {
      void api(`/api/conversations/${peerId}/read`, { method: 'POST' })
        .then(() => loadList()).catch(() => {})
    }
    // Scam-pattern warning over the peer's recent messages (server scan).
    const incoming = msgs.filter((m) => m.fromId === peerId && !m.deleted).slice(-5)
    const latestIncoming = incoming[incoming.length - 1]
    if (latestIncoming && latestIncoming.id !== scamDismissedFor) {
      try {
        const scan = await api<{ riskLevel: string; warnings: ScamWarning[] }>(
          '/api/trust/scam-scan',
          { method: 'POST', body: JSON.stringify({ text: incoming.map((m) => m.body).join('\n').slice(0, 5000) }) })
        if (activeIdRef.current === peerId) {
          setScamWarnings(scan.riskLevel === 'low' ? [] : scan.warnings)
        }
      } catch { /* warning is best-effort */ }
    } else {
      setScamWarnings([])
    }
  }, [loadList, scamDismissedFor])

  const openPeer = useCallback(async (peer: ChatPeer) => {
    setActive(peer)
    activeIdRef.current = peer.id
    setShowNew(false)
    setSelectedId(null)
    setDraft('')
    setTyping(false)
    setScamWarnings([])
    firstLoadRef.current = true
    nearBottomRef.current = true
    setThreadLoading(true)
    try {
      await loadThread(peer.id, true)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Could not load messages', 'error')
    } finally {
      setThreadLoading(false)
    }
  }, [loadThread])

  // "Message" buttons elsewhere in the app land here with a peer chosen.
  useEffect(() => {
    if (initialPeer) {
      onInitialPeerConsumed()
      void openPeer(initialPeer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialPeer])

  // Thread polling: new messages + typing, mark read while open.
  useEffect(() => {
    if (!active) return
    const peerId = active.id
    const t = window.setInterval(() => {
      api<{ typing: boolean }>(`/api/conversations/${peerId}/typing`)
        .then((d) => { if (activeIdRef.current === peerId) setTyping(d.typing) })
        .catch(() => {})
      void loadThread(peerId, true).catch(() => {})
    }, 5000)
    return () => window.clearInterval(t)
  }, [active, loadThread])

  // Auto-scroll to latest on open and when new messages arrive while the
  // reader is already near the bottom (never yank them mid-history).
  useEffect(() => {
    if (!active || messages.length === 0) return
    if (firstLoadRef.current) {
      firstLoadRef.current = false
      requestAnimationFrame(() => scrollToLatest())
    } else if (nearBottomRef.current) {
      requestAnimationFrame(() => scrollToLatest(true))
    }
  }, [active, messages, scrollToLatest])

  function closeThread() {
    setActive(null)
    activeIdRef.current = 0
    setMessages([])
    setPinned([])
    setTyping(false)
    void loadList()
  }

  const onDraft = (v: string) => {
    setDraft(v)
    if (active && Date.now() - lastTypingSent.current > 3000) {
      lastTypingSent.current = Date.now()
      void api(`/api/conversations/${active.id}/typing`, {
        method: 'POST', body: JSON.stringify({ typing: v.length > 0 }),
      }).catch(() => {})
    }
  }

  async function send() {
    if (!active || !draft.trim() || sending) return
    const peerId = active.id
    const body = draft.trim()
    // Optimistic bubble (item 5): appears instantly, queued when
    // offline (item 4), rolled back with the draft restored on a
    // server refusal. Never queued: anything but this message POST.
    const temp: Msg = {
      id: -Date.now(), fromId: me.id, toId: peerId, body,
      createdAt: new Date().toISOString().slice(0, 19).replace('T', ' '),
      deleted: false, pinned: false, readByPeer: false, reactions: {},
      pending: navigator.onLine ? 'sending' : 'queued',
    }
    setMessages((prev) => [...prev, temp])
    setDraft('')
    nearBottomRef.current = true
    requestAnimationFrame(() => scrollToLatest(true))
    composerRef.current?.focus()
    if (!navigator.onLine) {
      if (enqueueOutbox('message', `/api/messages/${peerId}`, { body }, 'Message')) {
        toast('You are offline — your message is queued', 'info')
      }
      return
    }
    setSending(true)
    try {
      await api(`/api/messages/${peerId}`, { method: 'POST', body: JSON.stringify({ body }) })
      void api(`/api/conversations/${peerId}/typing`, {
        method: 'POST', body: JSON.stringify({ typing: false }),
      }).catch(() => {})
      await loadThread(peerId, false)
      void loadList()
      requestAnimationFrame(() => scrollToLatest(true))
    } catch (e) {
      if (isNetworkError(e) && enqueueOutbox('message', `/api/messages/${peerId}`, { body }, 'Message')) {
        setMessages((prev) => prev.map((m) => (m.id === temp.id ? { ...m, pending: 'queued' } : m)))
        toast('Connection dropped — your message is queued', 'info')
      } else {
        setMessages((prev) => prev.filter((m) => m.id !== temp.id)) // rollback
        setDraft(body)
        toast(e instanceof Error ? e.message : 'Could not send message', 'error')
      }
    } finally {
      setSending(false)
    }
  }

  // Optimistic message reaction with rollback (item 5).
  async function reactTo(m: Msg, kind: string) {
    const snapshot = messages
    setMessages((prev) => prev.map((x) => {
      if (x.id !== m.id) return x
      const reactions = { ...x.reactions }
      if (x.myReaction) reactions[x.myReaction] = Math.max(0, (reactions[x.myReaction] ?? 1) - 1)
      const myReaction = x.myReaction === kind ? '' : kind
      if (myReaction) reactions[kind] = (reactions[kind] ?? 0) + 1
      return { ...x, reactions, myReaction }
    }))
    try {
      await api(`/api/messages/item/${m.id}/reactions`, { method: 'POST', body: JSON.stringify({ kind }) })
      await refreshThread()
    } catch (e) {
      setMessages(snapshot) // rollback
      toast(e instanceof Error ? e.message : 'Could not react', 'error')
    }
  }

  // A queued message just went out: pull the server copy in.
  useEffect(() => {
    const onFlushed = () => {
      if (activeIdRef.current) void loadThread(activeIdRef.current, false).catch(() => {})
      void loadList()
    }
    window.addEventListener(OUTBOX_FLUSHED_EVENT, onFlushed)
    return () => window.removeEventListener(OUTBOX_FLUSHED_EVENT, onFlushed)
  }, [loadThread, loadList])

  const refreshThread = useCallback(async () => {
    if (activeIdRef.current) await loadThread(activeIdRef.current, false).catch(() => {})
  }, [loadThread])

  const visibleConversations = conversations.filter((c) =>
    !filter.trim() ||
    c.peerName.toLowerCase().includes(filter.trim().toLowerCase()) ||
    c.peerUsername.toLowerCase().includes(filter.trim().toLowerCase()))
  const newPeople = people.filter((p) => p.id !== me.id &&
    !conversations.some((c) => c.peerId === p.id) &&
    (!filter.trim() || p.name.toLowerCase().includes(filter.trim().toLowerCase()) ||
      p.username.toLowerCase().includes(filter.trim().toLowerCase())))

  const latestIncomingId = [...messages].reverse().find((m) => active && m.fromId === active.id)?.id ?? 0

  return (
    <div className="overflow-hidden rounded-3xl border border-slate-200 bg-white shadow-sm md:grid md:h-[calc(100dvh-11.5rem)] md:min-h-[30rem] md:grid-cols-[19rem_minmax(0,1fr)] dark:border-slate-800 dark:bg-slate-900">
      {/* ---- Conversation list (full page on mobile) ---- */}
      <section aria-label="Conversations"
        className={`${active ? 'hidden md:flex' : 'flex'} min-h-0 flex-col md:border-r md:border-slate-200 dark:md:border-slate-800`}>
        <div className="flex items-center gap-2 px-4 pb-2 pt-4">
          <h1 className="text-xl font-extrabold text-slate-900 dark:text-white">Messages</h1>
          <button onClick={() => setShowNew(!showNew)} aria-expanded={showNew}
            className="ml-auto inline-flex min-h-11 items-center rounded-full bg-amber-100 px-4 py-1.5 text-sm font-bold text-amber-700 active:bg-amber-200 dark:bg-amber-950 dark:text-amber-300">
            ✎ New
          </button>
        </div>
        <div className="px-4 pb-3">
          <input type="search" inputMode="search" enterKeyHint="search" autoComplete="off"
            aria-label="Search conversations" value={filter}
            onChange={(e) => setFilter(e.target.value)}
            placeholder="Search conversations…"
            className="min-h-11 w-full rounded-full border border-slate-300 px-4 py-2 text-base outline-none focus:border-amber-500 md:text-sm dark:border-slate-700 dark:bg-slate-800 [&::-webkit-search-cancel-button]:hidden" />
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[env(safe-area-inset-bottom)]">
                      {listLoading && (
              <div role="status" aria-label="Loading conversations" className="space-y-3 px-4 py-4">
                {[0, 1, 2, 3].map((i) => (
                  <div key={i} className="flex items-center gap-3">
                    <Skeleton className="h-11 w-11 shrink-0 rounded-full" />
                    <div className="flex-1 space-y-2"><Skeleton className="h-3.5 w-1/3 rounded-full" /><Skeleton className="h-3 w-2/3 rounded-full" /></div>
                  </div>
                ))}
              </div>
            )}
          {!listLoading && listError && (
            <div className="px-4 py-6">
              <p className="text-sm font-semibold text-red-600">Could not load conversations.</p>
              <button className={`${chip} mt-3`} onClick={() => { setListLoading(true); void loadList() }}>Try again</button>
            </div>
          )}
          {!listLoading && !listError && visibleConversations.length === 0 && !showNew && (
            <div className="px-4 py-4">
              <GuidedEmptyState icon="💬" title={filter ? 'No conversations match' : 'No conversations yet'}
                hint={filter ? 'Try a different name.' : 'Start a chat with someone — a short hello and what you need gets replies fastest.'}
                actions={filter ? [] : [{ label: '✎ Start a conversation', primary: true, onClick: () => setShowNew(true) }]} />
            </div>
          )}
          <ul>
            {visibleConversations.map((c) => (
              <li key={c.peerId}>
                <button onClick={() => void openPeer(peerOf(c))}
                  aria-current={active?.id === c.peerId ? 'true' : undefined}
                  className={`kc-row flex min-h-16 w-full items-center gap-3 px-4 py-2.5 text-left active:bg-slate-100 dark:active:bg-slate-800 ${active?.id === c.peerId ? 'bg-amber-50 dark:bg-amber-950/40' : ''}`}>
                  <Avatar peer={peerOf(c)} />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-baseline gap-2">
                      <span className={`truncate ${c.unread > 0 ? 'font-extrabold text-slate-900 dark:text-white' : 'font-semibold text-slate-900 dark:text-white'}`}>{c.peerName}</span>
                      <span className={`ml-auto shrink-0 text-xs ${c.unread > 0 ? 'font-bold text-amber-700' : 'text-slate-500'}`}>{shortTime(c.lastAt)}</span>
                    </span>
                    <span className="mt-0.5 flex items-center gap-2">
                      <span className={`truncate text-sm ${c.unread > 0 ? 'font-semibold text-slate-800 dark:text-slate-100' : 'text-slate-500'}`}>
                        {c.lastDeleted ? 'Message deleted' : `${c.lastFromId === me.id ? 'You: ' : ''}${c.lastBody}`}
                      </span>
                      {c.unread > 0 && (
                        <span aria-label={`${c.unread} unread`} className="grid h-5 min-w-5 shrink-0 place-items-center rounded-full bg-amber-700 px-1 text-[11px] font-bold text-white">
                          {c.unread > 99 ? '99+' : c.unread}
                        </span>
                      )}
                    </span>
                  </span>
                </button>
              </li>
            ))}
          </ul>
          {showNew && (
            <div className="border-t border-slate-100 px-4 py-3 dark:border-slate-800">
              <h2 className="text-sm font-extrabold text-slate-900 dark:text-white">New conversation</h2>
              {newPeople.length === 0 && <p className="mt-2 text-sm text-slate-500">No other people to message yet — invite friends from your profile.</p>}
              <ul className="mt-1">
                {newPeople.map((p) => (
                  <li key={p.id}>
                    <button onClick={() => void openPeer(p)}
                      className="flex min-h-14 w-full items-center gap-3 rounded-2xl px-2 py-2 text-left active:bg-slate-100 dark:active:bg-slate-800">
                      <Avatar peer={p} size="h-10 w-10" />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-semibold text-slate-900 dark:text-white">{p.name}</span>
                        <span className="block truncate text-xs text-slate-500">@{p.username}{p.online ? ' · online' : ''}</span>
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      </section>

      {/* ---- Open thread: sticky header + sticky composer ---- */}
      {active ? (
        <section aria-label={`Conversation with ${active.name}`}
          className="thread-in flex h-[calc(100dvh-15.5rem)] min-h-[24rem] min-w-0 flex-col md:h-auto md:min-h-0">
          <header className="sticky top-0 z-10 flex shrink-0 items-center gap-1 border-b border-slate-200 bg-white/95 px-2 py-1.5 backdrop-blur dark:border-slate-800 dark:bg-slate-900/95">
            <button onClick={closeThread} aria-label="Back to conversations"
              className="touch-target shrink-0 rounded-full text-xl font-bold text-amber-700 md:hidden">←</button>
            <button onClick={() => goProfile(active.id)} className="flex min-h-11 min-w-0 flex-1 items-center gap-2.5 rounded-2xl px-1 text-left active:bg-slate-100 dark:active:bg-slate-800">
              <Avatar peer={active} size="h-10 w-10" />
              <span className="min-w-0">
                <span className="block truncate font-extrabold text-slate-900 dark:text-white">{active.name}</span>
                <span className="block truncate text-xs text-slate-500">
                  {typing ? 'Typing…' : active.online ? 'Online now' : `@${active.username}${active.status ? ` · ${active.status}` : ''}`}
                </span>
              </span>
            </button>
            <span className="shrink-0">
              <ReportBlockMenu targetType="user" targetId={active.id} ownerId={active.id}
                meId={me.id} ownerName={active.name} onBlocked={closeThread} />
            </span>
          </header>

          {pinned.length > 0 && (
            <div className="shrink-0 border-b border-slate-100 bg-slate-50 px-4 py-2 text-sm dark:border-slate-800 dark:bg-slate-800/60" aria-label="Pinned messages">
              {pinned.map((m) => <p key={m.id} className="truncate">📌 {m.body}</p>)}
            </div>
          )}
          {scamWarnings.length > 0 && (
            <div role="alert" className="shrink-0 border-b border-red-200 bg-red-50 px-4 py-2.5 text-sm text-red-800 dark:border-red-900 dark:bg-red-950/50 dark:text-red-200">
              <div className="flex items-start gap-2">
                <p className="min-w-0 flex-1"><strong>⚠️ Possible scam:</strong> {scamWarnings[0].message} Keep payment in KudiCircle escrow.</p>
                <button aria-label="Dismiss scam warning" className="touch-target -my-2 shrink-0 rounded-full"
                  onClick={() => { setScamDismissedFor(latestIncomingId); setScamWarnings([]) }}>✕</button>
              </div>
            </div>
          )}

          <div ref={scrollRef} aria-live="polite"
            onScroll={(e) => {
              const el = e.currentTarget
              nearBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 120
            }}
            className="min-h-0 flex-1 space-y-1.5 overflow-y-auto overscroll-contain px-3 py-3 sm:px-4">
                        {threadLoading && messages.length === 0 && (
              <div role="status" aria-label="Loading messages" className="space-y-3 py-6">
                <Skeleton className="h-10 w-3/5 rounded-3xl" />
                <Skeleton className="ml-auto h-10 w-1/2 rounded-3xl" />
                <Skeleton className="h-10 w-2/5 rounded-3xl" />
              </div>
            )}
            {!threadLoading && messages.length === 0 && (
              <div className="mx-auto mt-6 max-w-sm rounded-3xl border border-dashed border-slate-300 p-5 text-center dark:border-slate-700">
                <Avatar peer={active} size="h-14 w-14" />
                <p className="mt-2 font-extrabold text-slate-900 dark:text-white">{active.name}</p>
                <p className="text-xs text-slate-500">@{active.username}</p>
                <p className="mt-2 text-sm text-slate-500">No messages yet. A short hello and what you need (or offer) gets replies fastest.</p>
                <button className={`${btn} mt-3`} onClick={() => {
                  onDraft(`Hi ${active.name.split(' ')[0]}! `)
                  composerRef.current?.focus()
                }}>👋 Start with a hello</button>
              </div>
            )}
            {messages.map((m, i) => {
              const mine = m.fromId === me.id
              const showTime = i === 0 || messages[i - 1].fromId !== m.fromId ||
                m.createdAt.slice(0, 16) !== messages[i - 1].createdAt.slice(0, 16)
              const reactionEntries = Object.entries(m.reactions ?? {}).filter(([, n]) => n > 0)
              return (
                <div key={m.id}>
                  {showTime && <p className="py-1.5 text-center text-[11px] font-semibold text-slate-500">{shortTime(m.createdAt)} · {m.createdAt.slice(11, 16)} UTC</p>}
                  <div className={mine ? 'flex justify-end' : 'flex items-end gap-1.5'}>
                    {!mine && <Avatar peer={active} size="h-7 w-7" />}
                    <button type="button" aria-label={m.deleted ? 'Deleted message' : `Message: ${m.body}. Tap for actions`}
                      aria-expanded={selectedId === m.id}
                      onClick={() => setSelectedId(selectedId === m.id ? null : m.id)}
                      className={`msg-in max-w-[80%] break-words rounded-3xl px-3.5 py-2 text-left text-[15px] leading-snug sm:max-w-[70%] ${mine
                        ? 'rounded-br-md bg-amber-700 text-white active:bg-amber-800'
                        : 'rounded-bl-md bg-slate-100 text-slate-900 active:bg-slate-200 dark:bg-slate-800 dark:text-slate-100 dark:active:bg-slate-700'}`}>
                      {m.deleted ? <em className="opacity-70">Message deleted</em> : m.body}
                      {(m.editedAt || m.pinned) && !m.deleted && (
                        <span className={`mt-0.5 block text-[11px] ${mine ? 'text-amber-100' : 'text-slate-500'}`}>
                          {m.editedAt ? 'edited' : ''}{m.editedAt && m.pinned ? ' · ' : ''}{m.pinned ? '📌 pinned' : ''}
                        </span>
                      )}
                    </button>
                  </div>
                  {reactionEntries.length > 0 && (
                    <p className={`mt-0.5 text-xs ${mine ? 'pr-2 text-right' : 'pl-10'}`}>
                      {reactionEntries.map(([kind, n]) => `${kind}${n > 1 ? ` ${n}` : ''}`).join(' ')}
                    </p>
                  )}
                  {mine && m.pending && (
                    <p role="status" className="pr-2 pt-0.5 text-right text-[11px] font-semibold text-amber-700 dark:text-amber-300">
                      {m.pending === 'queued' ? '⏳ Queued — will send when online' : 'Sending…'}
                    </p>
                  )}
                  {mine && !m.pending && i === messages.length - 1 && !m.deleted && (
                    <p className="pr-2 pt-0.5 text-right text-[11px] text-slate-500">{m.readByPeer ? '✓✓ Read' : '✓ Sent'}</p>
                  )}
                  {selectedId === m.id && !m.deleted && (
                    <div className={`mt-1 flex flex-wrap items-center gap-1 ${mine ? 'justify-end' : 'pl-9'}`}>
                      {REACTIONS.map((kind) => (
                        <button key={kind} aria-label={`React ${kind}`} aria-pressed={m.myReaction === kind}
                          className={`touch-target rounded-full text-lg ${m.myReaction === kind ? 'pop bg-amber-100 dark:bg-amber-950' : ''}`}
                          onClick={() => void reactTo(m, kind)}>
                          {kind}
                        </button>
                      ))}
                      <button className={chip} onClick={() => void act(async () => {
                        await (m.pinned
                          ? api(`/api/messages/item/${m.id}/pin`, { method: 'DELETE' })
                          : api(`/api/messages/item/${m.id}/pin`, { method: 'POST' }))
                        toast(m.pinned ? 'Unpinned' : 'Pinned', 'success')
                        await refreshThread()
                      }, 'Could not update pin')}>
                        {m.pinned ? 'Unpin' : '📌 Pin'}
                      </button>
                      {mine && (
                        <>
                          <button className={chip} onClick={() => {
                            const body = window.prompt('Edit message', m.body)
                            if (body?.trim()) void act(async () => {
                              await api(`/api/messages/item/${m.id}`, { method: 'PATCH', body: JSON.stringify({ body }) })
                              toast('Message edited', 'success')
                              await refreshThread()
                            }, 'Could not edit message')
                          }}>Edit</button>
                          <button className={chip} onClick={() => void act(async () => {
                            await api(`/api/messages/item/${m.id}`, { method: 'DELETE' })
                            toast('Message deleted', 'success')
                            await refreshThread()
                          }, 'Could not delete message')}>Delete</button>
                        </>
                      )}
                      {!mine && (
                        <ReportBlockMenu targetType="message" targetId={m.id} ownerId={m.fromId}
                          meId={me.id} ownerName={active.name} onBlocked={closeThread} />
                      )}
                    </div>
                  )}
                </div>
              )
            })}
            {typing && <p className="pl-10 pt-1 text-sm italic text-slate-500">{active.name.split(' ')[0]} is typing…</p>}
          </div>

          <form className="sticky bottom-0 z-10 flex shrink-0 items-end gap-2 border-t border-slate-200 bg-white/95 px-3 pb-[max(0.625rem,env(safe-area-inset-bottom))] pt-2 backdrop-blur dark:border-slate-800 dark:bg-slate-900/95"
            onSubmit={(e) => { e.preventDefault(); void send() }}>
            <label className="sr-only" htmlFor="kc-composer">Message {active.name}</label>
            <textarea id="kc-composer" ref={composerRef} value={draft} rows={1} maxLength={2000}
              enterKeyHint="send" autoComplete="off"
              onChange={(e) => {
                onDraft(e.target.value)
                e.target.style.height = 'auto'
                e.target.style.height = `${Math.min(e.target.scrollHeight, 120)}px`
              }}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); void send() }
              }}
              onFocus={() => window.setTimeout(() => scrollToLatest(), 250)}
              placeholder={`Message ${active.name.split(' ')[0]}…`}
              className="max-h-[7.5rem] min-h-11 min-w-0 flex-1 resize-none rounded-3xl border border-slate-300 px-4 py-2.5 text-base outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
            <button type="submit" disabled={!draft.trim() || sending} aria-label="Send message"
              className="grid h-11 w-11 shrink-0 touch-manipulation place-items-center rounded-full bg-amber-700 text-lg font-bold text-white transition active:scale-95 active:bg-amber-700 disabled:opacity-40">
              {sending ? '…' : '➤'}
            </button>
          </form>
        </section>
      ) : (
        <section aria-label="No conversation open" className="hidden min-w-0 place-items-center p-8 text-center md:grid">
          <div>
            <p aria-hidden="true" className="text-5xl">💬</p>
            <h2 className="mt-3 text-lg font-extrabold text-slate-900 dark:text-white">Your messages</h2>
            <p className="mx-auto mt-1 max-w-xs text-sm text-slate-500">Pick a conversation on the left, or start a new one. Keep payment inside KudiCircle escrow.</p>
            <button className={`${btn} mt-4`} onClick={() => setShowNew(true)}>✎ New conversation</button>
          </div>
        </section>
      )}
    </div>
  )
}
