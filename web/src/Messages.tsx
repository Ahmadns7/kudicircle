import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { OUTBOX_FLUSHED_EVENT, Skeleton, UserPicker, act, api, btn, chip, enqueueOutbox, isNetworkError, responsiveImg, toast } from './ui'
import { ReportBlockMenu } from './Trust'
import { CallButton } from './Autopilot'
import { useI18n } from './i18n'
import { GuidedEmptyState } from './Onboarding'
import { TranslateButton } from './Translate'

// Dedicated Messages page (Messenger-style): conversation list is its own
// full page on mobile; opening a thread swaps to a full-screen view with a
// sticky header (back, avatar, name, presence) and a sticky composer, the
// message list scrolling between them. Desktop keeps both panes side by
// side. All messaging features are preserved: send, reactions, pin,
// edit/delete own, typing, read receipts, report/block, scam warnings.
// DM media (chatmedia.go): photos, video, voice notes and documents via
// the attach sheet, drag-and-drop or paste, with a preview tray, upload
// progress and retry. Attachments are private — only the two people in
// the conversation can open them — and photo location data is stripped
// on the server.

export type ChatPeer = {
  id: number; name: string; username: string; avatarUrl: string
  online?: boolean; status?: string
}

type Conversation = {
  peerId: number; peerName: string; peerUsername: string; peerAvatar: string
  peerStatus: string; peerOnline: boolean; lastMessageId: number
  lastFromId: number; lastBody: string; lastDeleted: boolean
  lastAt: string; unread: number
  lastAttachmentKind?: string; lastAttachmentName?: string
}

export type ChatAttachment = {
  id: number; kind: 'image' | 'video' | 'audio' | 'file'; url: string
  name: string; contentType: string; sizeBytes: number
  width?: number; height?: number; durationSeconds?: number
}

type Msg = {
  id: number; fromId: number; toId: number; body: string; createdAt: string
  editedAt?: string; deleted: boolean; pinned: boolean; readByPeer: boolean
  reactions: Record<string, number>; myReaction?: string
  attachments?: ChatAttachment[]
  /** Optimistic local bubble (negative id): sending, queued offline, or failed (retryable for media). */
  pending?: 'sending' | 'queued' | 'failed'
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


const EMOJIS = ['😀', '😂', '🥰', '😍', '🤔', '👍', '🙏', '🔥', '🎉', '💯', '👏', '🙌', '💪', '🤝', '✅', '⭐', '❤️', '😢', '😮', '👀', '🚀', '💰', '📈', '🛠️']

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}

export function formatDuration(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) sec = 0
  const m = Math.floor(sec / 60)
  const s = Math.floor(sec % 60)
  return `${m}:${String(s).padStart(2, '0')}`
}

/** Preview label for a media message with no caption. */
export function mediaLabel(kind?: string, name?: string): string {
  switch (kind) {
    case 'image': return '📷 Photo'
    case 'video': return '🎬 Video'
    case 'audio': return '🎤 Voice note'
    case 'file': return `📎 ${name || 'File'}`
    default: return ''
  }
}

function fileIcon(name: string): string {
  const ext = name.toLowerCase().split('.').pop() ?? ''
  if (ext === 'pdf') return '📕'
  if (['doc', 'docx', 'txt', 'md'].includes(ext)) return '📄'
  if (['xls', 'xlsx', 'csv'].includes(ext)) return '📊'
  if (['ppt', 'pptx'].includes(ext)) return '📽️'
  if (ext === 'zip') return '🗜️'
  return '📎'
}

type PendingFile = {
  id: number; file: File; url: string
  kind: ChatAttachment['kind']; durationSeconds?: number
}

const DM_LIMITS: Record<ChatAttachment['kind'], number> = {
  image: 5 * 1024 * 1024, video: 25 * 1024 * 1024,
  audio: 10 * 1024 * 1024, file: 10 * 1024 * 1024,
}

function guessKind(file: File): ChatAttachment['kind'] {
  if (file.type.startsWith('image/')) return 'image'
  if (file.type.startsWith('video/')) return 'video'
  if (file.type.startsWith('audio/')) return 'audio'
  return 'file'
}

/** Upload one DM attachment with progress (XHR: fetch has no upload progress). */
function uploadMedia(peerId: number, pf: PendingFile, caption: string,
  onProgress: (pct: number) => void): Promise<void> {
  return new Promise((resolve, reject) => {
    const form = new FormData()
    form.append('file', pf.file, pf.file.name)
    if (caption) form.append('caption', caption)
    if (pf.kind === 'audio') form.append('kind', 'audio')
    if (pf.durationSeconds) form.append('durationSeconds', String(Math.round(pf.durationSeconds)))
    const xhr = new XMLHttpRequest()
    xhr.open('POST', `/api/messages/${peerId}/media`)
    xhr.withCredentials = true
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) onProgress(Math.round((e.loaded / e.total) * 100))
    }
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) { resolve(); return }
      let msg = 'Could not send that file'
      try {
        const data = JSON.parse(xhr.responseText) as { error?: string }
        if (data.error) msg = data.error
      } catch { /* keep default */ }
      if (xhr.status === 401) window.dispatchEvent(new Event('kudicircle:unauthorized'))
      reject(new Error(msg))
    }
    xhr.onerror = () => reject(new Error('Connection dropped — check your network and retry'))
    xhr.send(form)
  })
}

/** Voice-note player: play/pause, seek bar, time and speed toggle. */
function VoicePlayer({ att, mine }: { att: ChatAttachment; mine: boolean }) {
  const audioRef = useRef<HTMLAudioElement>(null)
  const [playing, setPlaying] = useState(false)
  const [pos, setPos] = useState(0)
  const [dur, setDur] = useState(att.durationSeconds ?? 0)
  const [speed, setSpeed] = useState(1)
  const bars = Array.from({ length: 28 }, (_, i) =>
    6 + ((att.id * 31 + i * 17) % 18))
  const pct = dur > 0 ? Math.min(100, (pos / dur) * 100) : 0
  return (
    <span className="flex min-w-52 items-center gap-2 py-0.5" onClick={(e) => e.stopPropagation()}>
      <audio ref={audioRef} src={att.url} preload="metadata"
        onPlay={() => setPlaying(true)} onPause={() => setPlaying(false)}
        onEnded={() => { setPlaying(false); setPos(0) }}
        onTimeUpdate={(e) => setPos(e.currentTarget.currentTime)}
        onLoadedMetadata={(e) => { if (Number.isFinite(e.currentTarget.duration)) setDur(e.currentTarget.duration) }} />
      <button type="button" aria-label={playing ? 'Pause voice note' : 'Play voice note'}
        className={`grid h-11 w-11 shrink-0 place-items-center rounded-full text-base ${mine ? 'bg-white/20 text-white' : 'bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200'}`}
        onClick={() => {
          const a = audioRef.current
          if (!a) return
          if (a.paused) void a.play().catch(() => toast('Could not play that voice note', 'error'))
          else a.pause()
        }}>
        {playing ? '⏸' : '▶'}
      </button>
      <span className="min-w-0 flex-1">
        <span className="relative flex h-7 items-center gap-[2px]" role="slider"
          aria-label="Voice note position" aria-valuemin={0} aria-valuemax={Math.round(dur)}
          aria-valuenow={Math.round(pos)} tabIndex={0}
          onClick={(e) => {
            const a = audioRef.current
            if (!a || !dur) return
            const r = e.currentTarget.getBoundingClientRect()
            a.currentTime = Math.max(0, Math.min(dur, ((e.clientX - r.left) / r.width) * dur))
          }}
          onKeyDown={(e) => {
            const a = audioRef.current
            if (!a) return
            if (e.key === 'ArrowRight') a.currentTime = Math.min(dur, a.currentTime + 5)
            if (e.key === 'ArrowLeft') a.currentTime = Math.max(0, a.currentTime - 5)
          }}>
          {bars.map((h, i) => (
            <span key={i} aria-hidden="true"
              className={`w-[3px] shrink-0 rounded-full ${i / bars.length * 100 <= pct
                ? (mine ? 'bg-white' : 'bg-amber-600')
                : (mine ? 'bg-white/40' : 'bg-slate-300 dark:bg-slate-600')}`}
              style={{ height: `${h}px` }} />
          ))}
        </span>
        <span className={`flex items-center gap-2 text-[11px] ${mine ? 'text-amber-100' : 'text-slate-500'}`}>
          <span>{formatDuration(playing || pos > 0 ? pos : dur)}</span>
          <button type="button" aria-label="Playback speed"
            className="min-h-6 rounded-full px-1.5 font-bold"
            onClick={() => {
              const next = speed === 1 ? 1.5 : speed === 1.5 ? 2 : 1
              setSpeed(next)
              if (audioRef.current) audioRef.current.playbackRate = next
            }}>
            {speed}×
          </button>
        </span>
      </span>
    </span>
  )
}

/** One attachment inside a bubble: photo, video, voice note or file card. */
function AttachmentView({ att, mine, onOpenImage }: {
  att: ChatAttachment; mine: boolean
  onOpenImage: (att: ChatAttachment) => void
}) {
  if (att.kind === 'image') {
    return (
      <button type="button" aria-label={`Photo ${att.name}. Tap to view full size`}
        className="block w-full overflow-hidden rounded-2xl"
        onClick={(e) => { e.stopPropagation(); onOpenImage(att) }}>
        <img src={att.url} alt={att.name} loading="lazy" decoding="async"
          width={att.width || undefined} height={att.height || undefined}
          className="max-h-80 w-full object-cover"
          style={att.width && att.height ? { aspectRatio: `${att.width}/${att.height}` } : undefined} />
      </button>
    )
  }
  if (att.kind === 'video') {
    return (
      <video src={att.url} controls playsInline preload="metadata"
        aria-label={`Video ${att.name}`}
        className="max-h-80 w-full rounded-2xl bg-black"
        onClick={(e) => e.stopPropagation()} />
    )
  }
  if (att.kind === 'audio') return <VoicePlayer att={att} mine={mine} />
  return (
    <a href={att.url} download={att.name}
      aria-label={`Download ${att.name}, ${formatBytes(att.sizeBytes)}`}
      onClick={(e) => e.stopPropagation()}
      className={`flex min-w-52 items-center gap-3 rounded-2xl px-3 py-2.5 ${mine ? 'bg-white/15' : 'bg-white dark:bg-slate-900'}`}>
      <span aria-hidden="true" className="text-2xl">{fileIcon(att.name)}</span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm font-bold">{att.name}</span>
        <span className={`block text-xs ${mine ? 'text-amber-100' : 'text-slate-500'}`}>
          {formatBytes(att.sizeBytes)} · Tap to download
        </span>
      </span>
      <span aria-hidden="true" className="text-lg">⬇</span>
    </a>
  )
}

export default function MessagesPage({ me, initialPeer, onInitialPeerConsumed, goProfile, onUnreadTotal }: {
  me: { id: number; name: string }
  initialPeer: ChatPeer | null
  onInitialPeerConsumed: () => void
  goProfile: (id: number) => void
  onUnreadTotal: (total: number) => void
}) {
  const { lang } = useI18n()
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
  const [pendingFiles, setPendingFiles] = useState<PendingFile[]>([])
  const [attachOpen, setAttachOpen] = useState(false)
  const [emojiOpen, setEmojiOpen] = useState(false)
  const [lightbox, setLightbox] = useState<ChatAttachment | null>(null)
  const [uploadPct, setUploadPct] = useState<number | null>(null)
  const [recording, setRecording] = useState(false)
  const [recordSecs, setRecordSecs] = useState(0)
  const [dragOver, setDragOver] = useState(false)
  const [showJump, setShowJump] = useState(false)

  const scrollRef = useRef<HTMLDivElement>(null)
  const composerRef = useRef<HTMLTextAreaElement>(null)
  const activeIdRef = useRef(0)
  const lastTypingSent = useRef(0)
  const nearBottomRef = useRef(true)
  const firstLoadRef = useRef(true)
  const mediaInputRef = useRef<HTMLInputElement>(null)
  const docInputRef = useRef<HTMLInputElement>(null)
  const recorderRef = useRef<MediaRecorder | null>(null)
  const recordChunksRef = useRef<Blob[]>([])
  const recordStreamRef = useRef<MediaStream | null>(null)
  const recordTimerRef = useRef(0)
  const recordStartRef = useRef(0)
  const recordDiscardRef = useRef(false)
  /** Failed media bubbles keep their file here for one-tap retry. */
  const retryRef = useRef(new Map<number, { pf: PendingFile; caption: string; peerId: number }>())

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
        (m.pending === 'failed' || (m.attachments?.length ?? 0) > 0 ||
        !msgs.some((srv) => srv.fromId === m.fromId && srv.body === m.body &&
          Date.parse(srv.createdAt.replace(' ', 'T') + 'Z') >=
            Date.parse(m.createdAt.replace(' ', 'T') + 'Z') - 5 * 60_000)))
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
    setPendingFiles((prev) => { prev.forEach((f) => URL.revokeObjectURL(f.url)); return [] })
    setAttachOpen(false)
    setEmojiOpen(false)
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
    cancelRecording()
    setPendingFiles((prev) => { prev.forEach((f) => URL.revokeObjectURL(f.url)); return [] })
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
    if (pendingFiles.length > 0) { await sendMedia(); return }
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


  function addFiles(files: FileList | File[]) {
    const incoming = Array.from(files)
    if (incoming.length === 0) return
    setPendingFiles((prev) => {
      const next = [...prev]
      for (const file of incoming) {
        if (next.length >= 5) {
          toast('You can send up to 5 files at a time', 'info')
          break
        }
        const kind = guessKind(file)
        if (file.size > DM_LIMITS[kind]) {
          toast(`${file.name} is too large — ${kind === 'image' ? 'photos up to 5MB' : kind === 'video' ? 'video up to 25MB' : 'files and voice notes up to 10MB'}`, 'error')
          continue
        }
        if (kind === 'file' && !/\.(pdf|txt|md|csv|docx|xlsx|pptx|zip)$/i.test(file.name)) {
          toast(`${file.name} can't be sent — PDF, documents and ZIP only`, 'error')
          continue
        }
        next.push({ id: Date.now() + next.length, file, url: URL.createObjectURL(file), kind })
      }
      return next
    })
    setAttachOpen(false)
    composerRef.current?.focus()
  }

  function removePending(id: number) {
    setPendingFiles((prev) => {
      const gone = prev.find((f) => f.id === id)
      if (gone) URL.revokeObjectURL(gone.url)
      return prev.filter((f) => f.id !== id)
    })
  }

  // Send the preview tray: one message per file (caption on the first),
  // optimistic bubbles with upload progress, failed ones stay retryable.
  async function sendMedia() {
    if (!active || pendingFiles.length === 0 || sending) return
    const peerId = active.id
    const caption = draft.trim()
    const files = pendingFiles
    setPendingFiles([])
    setDraft('')
    setEmojiOpen(false)
    setSending(true)
    nearBottomRef.current = true
    let failures = 0
    for (let i = 0; i < files.length; i++) {
      const pf = files[i]
      const cap = i === 0 ? caption : ''
      const temp: Msg = {
        id: -(Date.now() + i), fromId: me.id, toId: peerId, body: cap,
        createdAt: new Date().toISOString().slice(0, 19).replace('T', ' '),
        deleted: false, pinned: false, readByPeer: false, reactions: {},
        attachments: [{
          id: 0, kind: pf.kind, url: pf.url, name: pf.file.name,
          contentType: pf.file.type, sizeBytes: pf.file.size,
          durationSeconds: pf.durationSeconds,
        }],
        pending: 'sending',
      }
      setMessages((prev) => [...prev, temp])
      requestAnimationFrame(() => scrollToLatest(true))
      try {
        setUploadPct(0)
        await uploadMedia(peerId, pf, cap, setUploadPct)
        URL.revokeObjectURL(pf.url)
        setMessages((prev) => prev.filter((m) => m.id !== temp.id))
        await loadThread(peerId, false)
      } catch (e) {
        failures++
        retryRef.current.set(temp.id, { pf, caption: cap, peerId })
        setMessages((prev) => prev.map((m) => (m.id === temp.id ? { ...m, pending: 'failed' } : m)))
        toast(e instanceof Error ? e.message : 'Could not send that file', 'error')
      } finally {
        setUploadPct(null)
      }
    }
    setSending(false)
    void loadList()
    if (failures === 0) requestAnimationFrame(() => scrollToLatest(true))
  }

  async function retryMedia(tempId: number) {
    const job = retryRef.current.get(tempId)
    if (!job || sending) return
    setSending(true)
    setMessages((prev) => prev.map((m) => (m.id === tempId ? { ...m, pending: 'sending' } : m)))
    try {
      setUploadPct(0)
      await uploadMedia(job.peerId, job.pf, job.caption, setUploadPct)
      retryRef.current.delete(tempId)
      URL.revokeObjectURL(job.pf.url)
      setMessages((prev) => prev.filter((m) => m.id !== tempId))
      await loadThread(job.peerId, false)
      void loadList()
    } catch (e) {
      setMessages((prev) => prev.map((m) => (m.id === tempId ? { ...m, pending: 'failed' } : m)))
      toast(e instanceof Error ? e.message : 'Could not send that file', 'error')
    } finally {
      setUploadPct(null)
      setSending(false)
    }
  }

  // --- voice notes ---
  async function startRecording() {
    setAttachOpen(false)
    if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === 'undefined') {
      toast('Voice notes are not supported on this browser', 'error')
      return
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true })
      recordStreamRef.current = stream
      const mime = ['audio/webm;codecs=opus', 'audio/webm', 'audio/mp4', 'audio/ogg;codecs=opus']
        .find((m) => MediaRecorder.isTypeSupported(m)) ?? ''
      const rec = new MediaRecorder(stream, mime ? { mimeType: mime } : undefined)
      recordChunksRef.current = []
      recordDiscardRef.current = false
      rec.ondataavailable = (e) => { if (e.data.size > 0) recordChunksRef.current.push(e.data) }
      rec.onstop = () => {
        window.clearInterval(recordTimerRef.current)
        recordStreamRef.current?.getTracks().forEach((t) => t.stop())
        recordStreamRef.current = null
        setRecording(false)
        const secs = (Date.now() - recordStartRef.current) / 1000
        if (recordDiscardRef.current) return
        const type = rec.mimeType || 'audio/webm'
        const ext = type.includes('mp4') ? 'm4a' : type.includes('ogg') ? 'ogg' : 'webm'
        const blob = new Blob(recordChunksRef.current, { type })
        if (blob.size === 0 || secs < 0.5) {
          toast('That voice note was too short', 'info')
          return
        }
        const file = new File([blob], `voice-note.${ext}`, { type })
        setPendingFiles((prev) => [...prev, {
          id: Date.now(), file, url: URL.createObjectURL(file),
          kind: 'audio' as const, durationSeconds: secs,
        }])
      }
      recorderRef.current = rec
      recordStartRef.current = Date.now()
      setRecordSecs(0)
      rec.start()
      setRecording(true)
      recordTimerRef.current = window.setInterval(() => {
        const secs = (Date.now() - recordStartRef.current) / 1000
        setRecordSecs(secs)
        if (secs >= 300) stopRecording() // 5-minute cap, matches server
      }, 250)
    } catch {
      toast('Microphone access was blocked — allow it in your browser settings to send voice notes', 'error')
    }
  }

  function stopRecording() {
    if (recorderRef.current && recorderRef.current.state !== 'inactive') recorderRef.current.stop()
  }

  function cancelRecording() {
    recordDiscardRef.current = true
    stopRecording()
  }

  useEffect(() => {
    if (!attachOpen && !lightbox) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') { setAttachOpen(false); setLightbox(null) }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [attachOpen, lightbox])

  // Stop the mic if the page unmounts mid-recording.
  useEffect(() => () => {
    recordDiscardRef.current = true
    if (recorderRef.current && recorderRef.current.state !== 'inactive') recorderRef.current.stop()
    recordStreamRef.current?.getTracks().forEach((t) => t.stop())
  }, [])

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

  const latestIncomingId = [...messages].reverse().find((m) => active && m.fromId === active.id)?.id ?? 0

  return (
    <div className="overflow-hidden rounded-3xl border border-slate-200 bg-white shadow-sm md:grid md:h-[calc(100dvh-var(--kc-header-h,7.5rem)-4rem)] md:min-h-[30rem] md:grid-cols-[19rem_minmax(0,1fr)] dark:border-slate-800 dark:bg-slate-900">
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
                        {c.lastDeleted ? 'Message deleted' : `${c.lastFromId === me.id ? 'You: ' : ''}${c.lastBody || mediaLabel(c.lastAttachmentKind, c.lastAttachmentName)}`}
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
              <div className="mt-2">
                <UserPicker friendGate label="Message" placeholder="Search by name or @username…"
                  selected={null} excludeIds={[me.id]}
                  onSelect={(u) => { if (u) { setShowNew(false); void openPeer({ id: u.id, name: u.name, username: u.username, avatarUrl: u.avatarUrl, online: u.online }) } }} />
              </div>
            </div>
          )}
        </div>
      </section>

      {/* ---- Open thread: sticky header + sticky composer ---- */}
      {active ? (
        <section aria-label={`Conversation with ${active.name}`}
          onDragOver={(e) => { e.preventDefault(); setDragOver(true) }}
          onDragLeave={() => setDragOver(false)}
          onDrop={(e) => { e.preventDefault(); setDragOver(false); addFiles(e.dataTransfer.files) }}
          className={`thread-in relative flex h-[calc(100dvh-15.5rem)] min-h-[24rem] min-w-0 flex-col [@media(max-height:640px)]:min-h-0 md:h-auto md:min-h-0 ${dragOver ? 'outline-2 outline-dashed outline-amber-500 outline-offset-[-6px]' : ''}`}>
          {dragOver && (
            <div aria-hidden="true" className="pointer-events-none absolute inset-0 z-20 grid place-items-center bg-amber-50/80 dark:bg-amber-950/60">
              <p className="rounded-full bg-white px-5 py-2.5 font-extrabold text-amber-800 shadow dark:bg-slate-900 dark:text-amber-200">📎 Drop files to send</p>
            </div>
          )}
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
            <span className="shrink-0"><CallButton peerId={active.id} peerName={active.name} lang={lang} /></span>
            <span className="shrink-0">
              <ReportBlockMenu targetType="user" targetId={active.id} ownerId={active.id}
                meId={me.id} ownerName={active.name} onBlocked={closeThread} />
            </span>
          </header>

          {pinned.length > 0 && (
            <div className="shrink-0 border-b border-slate-100 bg-slate-50 px-4 py-2 text-sm dark:border-slate-800 dark:bg-slate-800/60" aria-label="Pinned messages">
              {pinned.map((m) => (
                <p key={m.id} className="truncate">📌 {m.body || mediaLabel(m.attachments?.[0]?.kind, m.attachments?.[0]?.name)}</p>
              ))}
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
              setShowJump(!nearBottomRef.current)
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
              const atts = m.deleted ? [] : (m.attachments ?? [])
              const hasMedia = atts.length > 0
              const dayKey = m.createdAt.slice(0, 10)
              const newDay = i === 0 || messages[i - 1].createdAt.slice(0, 10) !== dayKey
              const dayDate = new Date(m.createdAt.replace(' ', 'T') + 'Z')
              const dayLabel = Number.isNaN(dayDate.getTime()) ? dayKey
                : dayDate.toDateString() === new Date().toDateString() ? 'Today'
                : dayDate.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' })
              return (
                <div key={m.id}>
                  {newDay && (
                    <p className="py-2 text-center">
                      <span className="rounded-full bg-slate-100 px-3 py-1 text-[11px] font-bold text-slate-500 dark:bg-slate-800">{dayLabel}</span>
                    </p>
                  )}
                  {showTime && !newDay && <p className="py-1.5 text-center text-[11px] font-semibold text-slate-500">{shortTime(m.createdAt)} · {m.createdAt.slice(11, 16)} UTC</p>}
                  <div className={mine ? 'flex justify-end' : 'flex items-end gap-1.5'}>
                    {!mine && <Avatar peer={active} size="h-7 w-7" />}
                    <div role="button" tabIndex={0}
                      aria-label={m.deleted ? 'Deleted message' : `Message: ${m.body || mediaLabel(atts[0]?.kind, atts[0]?.name)}. Tap for actions`}
                      aria-expanded={selectedId === m.id}
                      onClick={(e) => {
                        if ((e.target as HTMLElement).closest('a,video,audio,input,select,textarea')) return
                        setSelectedId(selectedId === m.id ? null : m.id)
                      }}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' && e.target === e.currentTarget) {
                          setSelectedId(selectedId === m.id ? null : m.id)
                        }
                      }}
                      className={`msg-in min-w-0 max-w-[85%] cursor-pointer break-words rounded-3xl text-left text-[15px] leading-snug sm:max-w-[70%] ${hasMedia ? `${atts[0].kind === 'image' || atts[0].kind === 'video' ? 'w-72 ' : ''}p-1.5` : 'px-3.5 py-2'} ${mine
                        ? 'rounded-br-md bg-amber-700 text-white'
                        : 'rounded-bl-md bg-slate-100 text-slate-900 dark:bg-slate-800 dark:text-slate-100'}`}>
                      {atts.map((att) => (
                        <AttachmentView key={att.id || att.url} att={att} mine={mine}
                          onOpenImage={setLightbox} />
                      ))}
                      {m.deleted
                        ? <em className="opacity-70">Message deleted</em>
                         : m.body && <><span className={hasMedia ? 'block px-2 pb-1 pt-1.5' : undefined}>{m.body}</span><TranslateButton text={m.body} context="message" /></>}
                      {(m.editedAt || m.pinned) && !m.deleted && (
                        <span className={`mt-0.5 block text-[11px] ${hasMedia ? 'px-2 pb-1' : ''} ${mine ? 'text-amber-100' : 'text-slate-500'}`}>
                          {m.editedAt ? 'edited' : ''}{m.editedAt && m.pinned ? ' · ' : ''}{m.pinned ? '📌 pinned' : ''}
                        </span>
                      )}
                    </div>
                  </div>
                  {reactionEntries.length > 0 && (
                    <p className={`mt-0.5 text-xs ${mine ? 'pr-2 text-right' : 'pl-10'}`}>
                      {reactionEntries.map(([kind, n]) => `${kind}${n > 1 ? ` ${n}` : ''}`).join(' ')}
                    </p>
                  )}
                  {mine && m.pending === 'failed' && (
                    <p role="alert" className="pr-2 pt-0.5 text-right text-[11px] font-semibold text-red-600">
                      ⚠ Not sent{' '}
                      <button type="button" className="min-h-8 rounded-full bg-red-50 px-2.5 font-bold text-red-700 dark:bg-red-950 dark:text-red-200"
                        onClick={() => void retryMedia(m.id)}>
                        Retry
                      </button>
                    </p>
                  )}
                  {mine && m.pending && m.pending !== 'failed' && (
                    <p role="status" className="pr-2 pt-0.5 text-right text-[11px] font-semibold text-amber-700 dark:text-amber-300">
                      {m.pending === 'queued'
                        ? '⏳ Queued — will send when online'
                        : hasMedia && uploadPct !== null ? `Sending… ${uploadPct}%` : 'Sending…'}
                    </p>
                  )}
                  {mine && !m.pending && i === messages.length - 1 && !m.deleted && (
                    <p className="pr-2 pt-0.5 text-right text-[11px] text-slate-500">{m.readByPeer ? '✓✓ Read' : '✓ Sent'}</p>
                  )}
                  {selectedId === m.id && !m.deleted && m.id > 0 && (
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
                      {mine && m.id > 0 && (
                        <>
                          {m.body && <button className={chip} onClick={() => {
                            const body = window.prompt('Edit message', m.body)
                            if (body?.trim()) void act(async () => {
                              await api(`/api/messages/item/${m.id}`, { method: 'PATCH', body: JSON.stringify({ body }) })
                              toast('Message edited', 'success')
                              await refreshThread()
                            }, 'Could not edit message')
                          }}>Edit</button>}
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

          {/* Jump to latest when reading history */}
          {showJump && (
            <div className="pointer-events-none relative z-10 flex justify-center">
              <button type="button" aria-label="Jump to latest messages"
                onClick={() => { nearBottomRef.current = true; setShowJump(false); scrollToLatest(true) }}
                className="pointer-events-auto absolute -top-14 grid h-11 w-11 place-items-center rounded-full bg-white text-lg font-bold text-amber-700 shadow-lg ring-1 ring-slate-200 dark:bg-slate-800 dark:ring-slate-700">
                ↓
              </button>
            </div>
          )}

          {/* Preview tray: files picked/recorded, not yet sent */}
          {pendingFiles.length > 0 && (
            <div aria-label="Files ready to send"
              className="flex shrink-0 gap-2 overflow-x-auto border-t border-slate-200 bg-slate-50 px-3 py-2 dark:border-slate-800 dark:bg-slate-800/60">
              {pendingFiles.map((pf) => (
                <div key={pf.id} className="relative w-24 shrink-0">
                  {pf.kind === 'image'
                    ? <img src={pf.url} alt={pf.file.name} className="h-20 w-24 rounded-2xl object-cover" />
                    : pf.kind === 'video'
                      ? <video src={pf.url} muted playsInline preload="metadata" aria-label={pf.file.name} className="h-20 w-24 rounded-2xl bg-black object-cover" />
                      : pf.kind === 'audio'
                        ? <div className="grid h-20 w-24 place-items-center rounded-2xl bg-amber-100 text-center dark:bg-amber-950">
                            <span><span aria-hidden="true" className="block text-2xl">🎤</span>
                            <span className="text-xs font-bold">{formatDuration(pf.durationSeconds ?? 0)}</span></span>
                          </div>
                        : <div className="grid h-20 w-24 place-items-center rounded-2xl bg-white px-1 text-center dark:bg-slate-900">
                            <span><span aria-hidden="true" className="block text-2xl">{fileIcon(pf.file.name)}</span>
                            <span className="block max-w-full truncate text-[10px] font-semibold">{pf.file.name}</span></span>
                          </div>}
                  <button type="button" aria-label={`Remove ${pf.file.name}`}
                    onClick={() => removePending(pf.id)}
                    className="absolute -right-1.5 -top-1.5 grid h-8 w-8 place-items-center rounded-full bg-slate-900/80 text-sm font-bold text-white">
                    ✕
                  </button>
                  <p className="mt-0.5 truncate text-center text-[10px] text-slate-500">
                    {formatBytes(pf.file.size)}
                  </p>
                </div>
              ))}
              <p className="self-center text-xs text-slate-500">
                Add a caption below, then send. Only you and {active.name.split(' ')[0]} can open these.
              </p>
            </div>
          )}

          {emojiOpen && (
            <div aria-label="Emoji" className="grid shrink-0 grid-cols-8 gap-1 border-t border-slate-200 bg-white px-3 py-2 dark:border-slate-800 dark:bg-slate-900 sm:grid-cols-12">
              {EMOJIS.map((e) => (
                <button key={e} type="button" aria-label={`Insert ${e}`}
                  className="grid h-11 place-items-center rounded-2xl text-xl active:bg-slate-100 dark:active:bg-slate-800"
                  onClick={() => { onDraft(draft + e); composerRef.current?.focus() }}>
                  {e}
                </button>
              ))}
            </div>
          )}

          {recording ? (
            <div role="status" aria-label={`Recording voice note, ${formatDuration(recordSecs)}`}
              className="sticky bottom-0 z-10 flex shrink-0 items-center gap-2 border-t border-slate-200 bg-white/95 px-3 pb-[max(0.625rem,env(safe-area-inset-bottom))] pt-2 backdrop-blur dark:border-slate-800 dark:bg-slate-900/95">
              <button type="button" aria-label="Cancel recording" onClick={cancelRecording}
                className="grid h-11 w-11 shrink-0 place-items-center rounded-full bg-slate-100 text-lg dark:bg-slate-800">🗑</button>
              <span className="flex min-w-0 flex-1 items-center gap-2 font-bold text-red-600">
                <span aria-hidden="true" className="h-3 w-3 shrink-0 animate-pulse rounded-full bg-red-500" />
                {formatDuration(recordSecs)}
                <span className="truncate text-sm font-semibold text-slate-500">Recording… tap stop when done</span>
              </span>
              <button type="button" aria-label="Stop recording" onClick={stopRecording}
                className="grid h-11 w-11 shrink-0 place-items-center rounded-full bg-red-600 text-lg font-bold text-white active:scale-95">⏹</button>
            </div>
          ) : (
          <form className="sticky bottom-0 z-10 flex shrink-0 items-end gap-1.5 border-t border-slate-200 bg-white/95 px-2 pb-[max(0.625rem,env(safe-area-inset-bottom))] pt-2 backdrop-blur dark:border-slate-800 dark:bg-slate-900/95"
            onSubmit={(e) => { e.preventDefault(); void send() }}>
            <input ref={mediaInputRef} type="file" hidden multiple
              accept="image/jpeg,image/png,image/gif,image/webp,video/mp4,video/webm"
              aria-label="Choose photos or video"
              onChange={(e) => { if (e.target.files) addFiles(e.target.files); e.target.value = '' }} />
            <input ref={docInputRef} type="file" hidden multiple
              accept=".pdf,.txt,.md,.csv,.docx,.xlsx,.pptx,.zip"
              aria-label="Choose a document"
              onChange={(e) => { if (e.target.files) addFiles(e.target.files); e.target.value = '' }} />
            <button type="button" aria-label="Attach a photo, video, voice note or file"
              aria-expanded={attachOpen} onClick={() => { setAttachOpen(true); setEmojiOpen(false) }}
              className="grid h-11 w-11 shrink-0 touch-manipulation place-items-center rounded-full text-xl text-amber-700 active:bg-amber-50 dark:text-amber-300 dark:active:bg-amber-950">
              📎
            </button>
            <button type="button" aria-label="Emoji" aria-expanded={emojiOpen}
              onClick={() => setEmojiOpen(!emojiOpen)}
              className="grid h-11 w-11 shrink-0 touch-manipulation place-items-center rounded-full text-xl active:bg-slate-100 dark:active:bg-slate-800">
              😊
            </button>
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
              onPaste={(e) => {
                const files = Array.from(e.clipboardData.files)
                if (files.length > 0) { e.preventDefault(); addFiles(files) }
              }}
              onFocus={() => window.setTimeout(() => scrollToLatest(), 250)}
              placeholder={pendingFiles.length > 0 ? 'Add a caption…' : `Message ${active.name.split(' ')[0]}…`}
              className="max-h-[7.5rem] min-h-11 min-w-0 flex-1 resize-none rounded-3xl border border-slate-300 px-4 py-2.5 text-base outline-none focus:border-amber-500 dark:border-slate-700 dark:bg-slate-800" />
            {!draft.trim() && pendingFiles.length === 0 ? (
              <button type="button" aria-label="Record a voice note"
                onClick={() => void startRecording()}
                className="grid h-11 w-11 shrink-0 touch-manipulation place-items-center rounded-full bg-amber-700 text-lg text-white transition active:scale-95">
                🎤
              </button>
            ) : (
              <button type="submit" disabled={sending} aria-label="Send message"
                className="grid h-11 w-11 shrink-0 touch-manipulation place-items-center rounded-full bg-amber-700 text-lg font-bold text-white transition active:scale-95 active:bg-amber-700 disabled:opacity-40">
                {sending ? '…' : '➤'}
              </button>
            )}
          </form>
          )}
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

      {/* Attach sheet (portal: always inside the viewport) */}
      {attachOpen && active && createPortal(
        <div className="fixed inset-0 z-50 flex items-end justify-center bg-slate-950/50 sm:items-center"
          role="dialog" aria-modal="true" aria-label="Attach to message"
          onClick={() => setAttachOpen(false)}>
          <div className="w-full max-w-md rounded-t-3xl bg-white p-4 pb-[max(1rem,env(safe-area-inset-bottom))] shadow-xl dark:bg-slate-900 sm:rounded-3xl"
            onClick={(e) => e.stopPropagation()}>
            <div className="flex items-center gap-2">
              <h2 className="text-base font-extrabold text-slate-900 dark:text-white">Send to {active.name.split(' ')[0]}</h2>
              <button type="button" aria-label="Close attach menu" onClick={() => setAttachOpen(false)}
                className="ml-auto grid h-11 w-11 place-items-center rounded-full text-lg active:bg-slate-100 dark:active:bg-slate-800">✕</button>
            </div>
            <div className="mt-2 grid grid-cols-3 gap-2">
              <button type="button" onClick={() => mediaInputRef.current?.click()}
                className="flex min-h-24 flex-col items-center justify-center gap-1.5 rounded-3xl bg-amber-50 px-2 py-3 text-sm font-bold text-amber-900 active:bg-amber-100 dark:bg-amber-950/60 dark:text-amber-100">
                <span aria-hidden="true" className="text-3xl">🖼️</span>
                Photo / Video
                <span className="text-[11px] font-semibold text-slate-500">5MB / 25MB</span>
              </button>
              <button type="button" onClick={() => { setAttachOpen(false); void startRecording() }}
                className="flex min-h-24 flex-col items-center justify-center gap-1.5 rounded-3xl bg-red-50 px-2 py-3 text-sm font-bold text-red-900 active:bg-red-100 dark:bg-red-950/60 dark:text-red-100">
                <span aria-hidden="true" className="text-3xl">🎤</span>
                Voice note
                <span className="text-[11px] font-semibold text-slate-500">Up to 5 min</span>
              </button>
              <button type="button" onClick={() => docInputRef.current?.click()}
                className="flex min-h-24 flex-col items-center justify-center gap-1.5 rounded-3xl bg-sky-50 px-2 py-3 text-sm font-bold text-sky-900 active:bg-sky-100 dark:bg-sky-950/60 dark:text-sky-100">
                <span aria-hidden="true" className="text-3xl">📄</span>
                Document
                <span className="text-[11px] font-semibold text-slate-500">PDF, Word, ZIP · 10MB</span>
              </button>
            </div>
            <p className="mt-3 text-xs leading-relaxed text-slate-500">
              🔒 Private: only you and {active.name.split(' ')[0]} can open what you send here.
              Photo location data is removed automatically. Apps and scripts can't be sent.
            </p>
          </div>
        </div>,
        document.body,
      )}

      {/* Photo lightbox */}
      {lightbox && createPortal(
        <div className="fixed inset-0 z-50 flex flex-col bg-slate-950/95"
          role="dialog" aria-modal="true" aria-label={`Photo ${lightbox.name}`}
          onClick={() => setLightbox(null)}>
          <div className="flex items-center gap-2 px-3 py-2 pt-[max(0.5rem,env(safe-area-inset-top))]">
            <p className="min-w-0 flex-1 truncate text-sm font-semibold text-white">{lightbox.name}</p>
            <a href={lightbox.url} download={lightbox.name} aria-label={`Download ${lightbox.name}`}
              onClick={(e) => e.stopPropagation()}
              className="grid h-11 w-11 place-items-center rounded-full bg-white/10 text-lg text-white">⬇</a>
            <button type="button" aria-label="Close photo" onClick={() => setLightbox(null)}
              className="grid h-11 w-11 place-items-center rounded-full bg-white/10 text-lg text-white">✕</button>
          </div>
          <div className="grid min-h-0 flex-1 place-items-center p-3">
            <img src={lightbox.url} alt={lightbox.name}
              className="max-h-full max-w-full rounded-2xl object-contain"
              onClick={(e) => e.stopPropagation()} />
          </div>
        </div>,
        document.body,
      )}
    </div>
  )
}
