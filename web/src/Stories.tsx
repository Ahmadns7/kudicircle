import { useCallback, useEffect, useRef, useState } from 'react'
import { act, api, btn, card, chip, input, responsiveImg, toast } from './ui'
import { VideoPicker, type VideoRef } from './Video'

// Stories: tray + full-screen viewer anchored to the TOP of the
// viewport (safe-area aware), progress segments, tap/hold/swipe
// navigation, auto-advance, replies, reactions, viewers list,
// audience + close friends, mute, highlights, text/background/caption
// composer, and video stories.

export type Story = {
  id: number; authorId: number; author: string; authorAvatar: string; username: string
  body: string; imageUrl: string; videoUrl: string; videoPosterUrl: string
  createdAt: string; expiresAt: string; viewed: boolean; views: number
  audience: string; bgColor: string; caption: string
  isHighlight: boolean; highlightTitle: string
  reactions: Record<string, number>; myReaction: string
}

type Viewer = { id: number; name: string; username: string; avatarUrl: string; reaction: string; viewedAt: string }
type CloseFriend = { id: number; name: string; username: string; avatarUrl: string; close: boolean }

const BG: Record<string, string> = {
  amber: 'from-amber-400 to-orange-600', orange: 'from-orange-500 to-red-600',
  rose: 'from-rose-400 to-pink-700', violet: 'from-violet-500 to-purple-800',
  blue: 'from-sky-400 to-blue-700', teal: 'from-teal-400 to-emerald-700',
  green: 'from-green-400 to-emerald-800', slate: 'from-slate-600 to-slate-900',
  black: 'from-neutral-800 to-black',
}
const REACTIONS: [string, string][] = [['love', '❤️'], ['haha', '😆'], ['wow', '😮'], ['sad', '😢'], ['fire', '🔥'], ['clap', '👏']]
const AUDIENCE_LABEL: Record<string, string> = {
  public: '🌍 Public', friends: '👥 Friends', close_friends: '💚 Close friends', only_me: '🔒 Only me',
}
const STORY_MS = 5000

function Avatar({ name, avatarUrl, size = 'h-10 w-10' }: { name: string; avatarUrl?: string; size?: string }) {
  return avatarUrl
    ? <img src={avatarUrl} {...responsiveImg(avatarUrl, '40px', [80, 160])} alt="" width={80} height={80} loading="lazy" decoding="async" className={`${size} shrink-0 rounded-full object-cover`} />
    : <span className={`grid ${size} shrink-0 place-items-center rounded-full bg-amber-100 font-extrabold text-amber-700 dark:bg-amber-950`}>{name.charAt(0).toUpperCase()}</span>
}

function timeAgo(createdAt: string): string {
  const then = new Date(createdAt.replace(' ', 'T') + 'Z').getTime()
  const mins = Math.max(0, Math.floor((Date.now() - then) / 60000))
  if (mins < 1) return 'now'
  if (mins < 60) return `${mins}m`
  return `${Math.floor(mins / 60)}h`
}

type Group = { authorId: number; stories: Story[] }

export function StoryViewer({ groups, startAuthor, meId, goProfile, onClose, onChanged }: {
  groups: Group[]; startAuthor: number; meId: number
  goProfile: (id: number) => void; onClose: () => void; onChanged: () => void
}) {
  const [gi, setGi] = useState(() => Math.max(0, groups.findIndex((g) => g.authorId === startAuthor)))
  const [si, setSi] = useState(0)
  const [paused, setPaused] = useState(false)
  const [progressKey, setProgressKey] = useState(0)
  const [reply, setReply] = useState('')
  const [viewers, setViewers] = useState<Viewer[] | null>(null)
  const [menu, setMenu] = useState(false)
  const [myReaction, setMyReaction] = useState('')
  const holdTimer = useRef<number>(0)
  const held = useRef(false)
  const touch = useRef<{ x: number; y: number } | null>(null)
  const videoRef = useRef<HTMLVideoElement>(null)

  const group = groups[gi]
  const story = group?.stories[Math.min(si, (group?.stories.length ?? 1) - 1)]
  const isMine = story?.authorId === meId

  const next = useCallback(() => {
    setViewers(null); setMenu(false)
    if (group && si + 1 < group.stories.length) { setSi(si + 1); setProgressKey((k) => k + 1) }
    else if (gi + 1 < groups.length) { setGi(gi + 1); setSi(0); setProgressKey((k) => k + 1) }
    else onClose()
  }, [group, si, gi, groups.length, onClose])

  const prev = useCallback(() => {
    setViewers(null); setMenu(false)
    if (si > 0) { setSi(si - 1); setProgressKey((k) => k + 1) }
    else if (gi > 0) { setGi(gi - 1); setSi(groups[gi - 1].stories.length - 1); setProgressKey((k) => k + 1) }
  }, [si, gi, groups])

  // Mark viewed + reset reaction state per story.
  useEffect(() => {
    if (!story) return
    setMyReaction(story.myReaction ?? '')
    setReply('')
    if (!isMine) void api(`/api/stories/${story.id}/view`, { method: 'POST' }).catch(() => {})
  }, [story?.id]) // eslint-disable-line react-hooks/exhaustive-deps

  // Auto-advance (paused while holding, typing, or viewing viewers).
  useEffect(() => {
    if (paused || viewers || reply) return
    if (story?.videoUrl) return // video advances on ended
    const t = window.setTimeout(next, STORY_MS)
    return () => window.clearTimeout(t)
  }, [paused, viewers, reply, next, progressKey, story?.videoUrl])

  // Body scroll lock + keyboard.
  useEffect(() => {
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
      if (e.key === 'ArrowRight') next()
      if (e.key === 'ArrowLeft') prev()
    }
    window.addEventListener('keydown', onKey)
    return () => { document.body.style.overflow = prevOverflow; window.removeEventListener('keydown', onKey) }
  }, [next, prev, onClose])

  if (!story) return null

  const pressStart = () => {
    held.current = false
    holdTimer.current = window.setTimeout(() => { held.current = true; setPaused(true); videoRef.current?.pause() }, 220)
  }
  const pressEnd = (side: 'left' | 'right') => {
    window.clearTimeout(holdTimer.current)
    if (held.current) { setPaused(false); void videoRef.current?.play().catch(() => {}); return }
    if (side === 'left') prev(); else next()
  }

  return (
    <div role="dialog" aria-modal="true" aria-label={`Story by ${story.author}`}
      className="fixed inset-0 z-[70] flex h-[100dvh] flex-col bg-black text-white"
      style={{ paddingTop: 'env(safe-area-inset-top)', paddingBottom: 'env(safe-area-inset-bottom)' }}
      onTouchStart={(e) => { touch.current = { x: e.touches[0].clientX, y: e.touches[0].clientY } }}
      onTouchEnd={(e) => {
        if (!touch.current) return
        const dx = e.changedTouches[0].clientX - touch.current.x
        const dy = e.changedTouches[0].clientY - touch.current.y
        touch.current = null
        if (dy > 90) onClose()
        else if (dx < -70) { setGi(Math.min(groups.length - 1, gi + 1)); setSi(0); setProgressKey((k) => k + 1) }
        else if (dx > 70) { setGi(Math.max(0, gi - 1)); setSi(0); setProgressKey((k) => k + 1) }
      }}>
      {/* Progress segments — pinned to the top */}
      <div className="flex gap-1 px-3 pt-3" aria-hidden="true">
        {group.stories.map((st, i) => (
          <span key={st.id} className="h-1 flex-1 overflow-hidden rounded-full bg-white/30">
            {i < si && <span className="block h-full w-full bg-white" />}
            {i === si && (
              <span key={progressKey} className="story-progress block h-full bg-white"
                style={{
                  animationDuration: story.videoUrl ? '120s' : `${STORY_MS}ms`,
                  animationPlayState: paused || viewers || reply ? 'paused' : 'running',
                }} />
            )}
          </span>
        ))}
      </div>
      {/* Header */}
      <div className="flex items-center gap-3 px-4 py-3">
        <Avatar name={story.author} avatarUrl={story.authorAvatar} />
        <span className="min-w-0 flex-1">
          <button onClick={() => { onClose(); goProfile(story.authorId) }} className="block max-w-full truncate text-left font-bold">
            {isMine ? 'Your story' : story.author}
          </button>
          <span className="block text-xs text-white/70">
            @{story.username} · {timeAgo(story.createdAt)} · {AUDIENCE_LABEL[story.audience] ?? story.audience}
            {story.isHighlight ? ' · ⭐ Highlight' : ''}
          </span>
        </span>
        <span className="relative">
          <button aria-label="Story options" onClick={() => setMenu(!menu)} className="grid h-11 w-11 place-items-center rounded-full text-xl">⋯</button>
          {menu && (
            <span className="absolute right-0 top-12 z-10 block w-56 max-w-[calc(100vw-2rem)] rounded-2xl bg-slate-900 p-2 shadow-xl ring-1 ring-white/10">
              {!isMine && (
                <button className="block w-full rounded-xl px-3 py-2.5 text-left text-sm font-semibold hover:bg-white/10"
                  onClick={() => void act(async () => {
                    const r = await api<{ muted: boolean }>(`/api/story-mutes/${story.authorId}`, { method: 'POST' })
                    toast(r.muted ? `Muted ${story.author}'s stories` : 'Stories unmuted', 'success')
                    setMenu(false); onChanged(); if (r.muted) onClose()
                  }, 'Could not mute stories')}>
                  🔇 Mute {story.author.split(' ')[0]}'s stories
                </button>
              )}
              {isMine && (
                <>
                  <button className="block w-full rounded-xl px-3 py-2.5 text-left text-sm font-semibold hover:bg-white/10"
                    onClick={() => void act(async () => {
                      await api(`/api/stories/${story.id}`, { method: 'PATCH', body: JSON.stringify({ isHighlight: !story.isHighlight }) })
                      toast(story.isHighlight ? 'Removed from highlights' : 'Saved to profile highlights ⭐', 'success')
                      setMenu(false); onChanged()
                    }, 'Could not update highlight')}>
                    {story.isHighlight ? '⭐ Remove from highlights' : '⭐ Save to highlights'}
                  </button>
                  <button className="block w-full rounded-xl px-3 py-2.5 text-left text-sm font-semibold text-red-400 hover:bg-white/10"
                    onClick={() => void act(async () => {
                      await api(`/api/stories/${story.id}`, { method: 'DELETE' })
                      toast('Story deleted', 'success'); onChanged(); onClose()
                    }, 'Could not delete story')}>
                    🗑️ Delete story
                  </button>
                </>
              )}
            </span>
          )}
        </span>
        <button aria-label="Close story" onClick={onClose} className="grid h-11 w-11 place-items-center rounded-full text-xl">✕</button>
      </div>

      {/* Content */}
      <div className={`relative mx-auto flex w-full max-w-md flex-1 items-center justify-center overflow-hidden bg-gradient-to-br ${BG[story.bgColor] ?? 'from-slate-800 to-slate-950'} sm:rounded-3xl`}>
        {story.videoUrl ? (
          <video ref={videoRef} key={story.id} src={story.videoUrl} poster={story.videoPosterUrl || undefined}
            autoPlay muted playsInline controls preload="auto" onEnded={next}
            aria-label={`Video story by ${story.author}`}
            className="max-h-full w-full object-contain" />
        ) : story.imageUrl ? (
          <img src={story.imageUrl} {...responsiveImg(story.imageUrl, '(max-width: 640px) 100vw, 480px')} alt={`Story photo by ${story.author}`} decoding="async"
            className="max-h-full w-full object-contain" />
        ) : null}
        {story.body && (
          <p className={`whitespace-pre-wrap break-words px-6 text-center font-bold ${story.imageUrl || story.videoUrl
            ? 'absolute inset-x-0 bottom-16 rounded-2xl bg-black/45 py-2 text-lg'
            : 'text-3xl leading-snug'}`}>{story.body}</p>
        )}
        {story.caption && (
          <p className="absolute inset-x-0 bottom-4 px-6 text-center text-sm font-semibold text-white/90">{story.caption}</p>
        )}
        {paused && <span aria-hidden="true" className="absolute right-3 top-3 rounded-full bg-black/50 px-2 py-0.5 text-xs font-bold">⏸ Paused</span>}
        {/* Tap zones (below header/footer controls) */}
        <button aria-label="Previous story" className="absolute inset-y-0 left-0 w-1/3 cursor-default"
          onPointerDown={pressStart} onPointerUp={() => pressEnd('left')} onPointerLeave={() => window.clearTimeout(holdTimer.current)} />
        <button aria-label="Next story" className="absolute inset-y-0 right-0 w-1/3 cursor-default"
          onPointerDown={pressStart} onPointerUp={() => pressEnd('right')} onPointerLeave={() => window.clearTimeout(holdTimer.current)} />
      </div>

      {/* Footer: reply/react or viewers */}
      <div className="mx-auto w-full max-w-md px-4 py-3">
        {isMine ? (
          <button className="flex min-h-11 w-full items-center justify-center gap-2 rounded-full bg-white/10 px-4 font-semibold"
            onClick={() => void act(async () => {
              setViewers(await api<Viewer[]>(`/api/stories/${story.id}/views`))
            }, 'Could not load viewers')}>
            👁 {story.views} view{story.views === 1 ? '' : 's'}
            {Object.entries(story.reactions ?? {}).map(([k, n]) => (
              <span key={k}>{REACTIONS.find(([kind]) => kind === k)?.[1] ?? k} {n}</span>
            ))}
            <span className="text-white/60">· tap to see who</span>
          </button>
        ) : (
          <div className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center gap-2">
            <input aria-label={`Reply to ${story.author}'s story`} value={reply} maxLength={1000}
              onChange={(e) => setReply(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter' && reply.trim()) document.getElementById('story-reply-send')?.click() }}
              placeholder={`Reply to ${story.author.split(' ')[0]}…`}
              className="min-h-11 min-w-0 basis-full rounded-full sm:basis-auto sm:flex-1 border border-white/30 bg-transparent px-4 text-base outline-none placeholder:text-white/60 focus:border-amber-400" />
            {reply.trim() ? (
              <button id="story-reply-send" aria-label="Send reply" className="grid h-11 w-11 shrink-0 place-items-center rounded-full bg-amber-500 text-lg font-bold"
                onClick={() => void act(async () => {
                  await api(`/api/stories/${story.id}/reply`, { method: 'POST', body: JSON.stringify({ body: reply.trim() }) })
                  setReply(''); toast('Reply sent 💬', 'success')
                }, 'Could not send reply')}>➤</button>
            ) : (
              <span className="flex shrink-0 flex-wrap gap-0.5">
                {REACTIONS.map(([kind, emoji]) => (
                  <button key={kind} aria-label={`React ${kind}`} aria-pressed={myReaction === kind}
                    className={`grid h-11 w-11 shrink-0 place-items-center rounded-full text-xl transition active:scale-125 ${myReaction === kind ? 'bg-white/20 ring-2 ring-amber-400' : ''}`}
                    onClick={() => void act(async () => {
                      const r = await api<{ myReaction: string }>(`/api/stories/${story.id}/react`, { method: 'POST', body: JSON.stringify({ kind }) })
                      setMyReaction(r.myReaction)
                    }, 'Could not react')}>{emoji}</button>
                ))}
              </span>
            )}
            </div>
          </div>
        )}
      </div>

      {/* Viewers sheet */}
      {viewers && (
        <div className="absolute inset-x-0 bottom-0 z-20 max-h-[60dvh] overflow-y-auto rounded-t-3xl bg-slate-900 p-5"
          style={{ paddingBottom: 'calc(env(safe-area-inset-bottom) + 1.25rem)' }}>
          <div className="mb-3 flex items-center justify-between">
            <h2 className="font-extrabold">👁 Viewers ({viewers.length})</h2>
            <button aria-label="Close viewers" onClick={() => setViewers(null)} className="grid h-11 w-11 place-items-center rounded-full text-xl">✕</button>
          </div>
          {viewers.length === 0 && <p className="text-sm text-white/60">No views yet.</p>}
          <ul className="space-y-1">
            {viewers.map((v) => (
              <li key={v.id}>
                <button onClick={() => { onClose(); goProfile(v.id) }}
                  className="flex min-h-11 w-full items-center gap-3 rounded-2xl px-2 py-1.5 text-left hover:bg-white/10">
                  <Avatar name={v.name} avatarUrl={v.avatarUrl} size="h-9 w-9" />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-semibold">{v.name}</span>
                    <span className="block truncate text-xs text-white/60">@{v.username}</span>
                  </span>
                  {v.reaction && <span className="text-lg">{REACTIONS.find(([k]) => k === v.reaction)?.[1]}</span>}
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  )
}

export function StoryTray({ me, goProfile }: { me: { id: number }; goProfile: (id: number) => void }) {
  const [stories, setStories] = useState<Story[]>([])
  const [viewingAuthor, setViewingAuthor] = useState<number | null>(null)
  const [adding, setAdding] = useState(false)
  const [draft, setDraft] = useState('')
  const [caption, setCaption] = useState('')
  const [imageUrl, setImageUrl] = useState('')
  const [video, setVideo] = useState<VideoRef>({ videoUrl: '', videoPosterUrl: '' })
  const [audience, setAudience] = useState('public')
  const [bgColor, setBgColor] = useState('amber')
  const [closeFriends, setCloseFriends] = useState<CloseFriend[] | null>(null)
  const fileRef = useRef<HTMLInputElement>(null)
  const load = useCallback(async () => { setStories(await api<Story[]>('/api/stories')) }, [])
  useEffect(() => { load().catch(() => setStories([])) }, [load])

  // Group by author, oldest first for playback; tray: own first, unseen next.
  const groupsMap = new Map<number, Story[]>()
  for (const st of [...stories].reverse()) {
    const arr = groupsMap.get(st.authorId) ?? []
    arr.push(st); groupsMap.set(st.authorId, arr)
  }
  const groups: Group[] = [...groupsMap.entries()].map(([authorId, sts]) => ({ authorId, stories: sts }))
  const tray = [...groups].sort((a, b) => {
    if (a.authorId === me.id) return -1
    if (b.authorId === me.id) return 1
    const aSeen = a.stories.every((s) => s.viewed) ? 1 : 0
    const bSeen = b.stories.every((s) => s.viewed) ? 1 : 0
    return aSeen - bSeen
  })

  async function uploadImage(file: File): Promise<string> {
    const form = new FormData()
    form.append('image', file)
    const res = await fetch('/api/upload', { method: 'POST', body: form, signal: AbortSignal.timeout(30000) })
    const data = await res.json().catch(() => ({})) as { url?: string; error?: string }
    if (!res.ok) throw new Error(data.error ?? 'Upload failed')
    return data.url ?? ''
  }

  return (
    <div className={`${card} mb-6`}>
      <div className="flex gap-4 overflow-x-auto pb-1">
        <button onClick={() => setAdding(!adding)} className="flex w-16 shrink-0 flex-col items-center gap-1.5 text-xs font-semibold">
          <span className="grid h-14 w-14 place-items-center rounded-full border-2 border-dashed border-amber-500 text-2xl text-amber-700">+</span>
          Your story
        </button>
        {tray.map((g) => {
          const latest = g.stories[g.stories.length - 1]
          const unseen = g.stories.some((s) => !s.viewed)
          return (
            <button key={g.authorId} onClick={() => setViewingAuthor(g.authorId)}
              className="flex w-16 shrink-0 flex-col items-center gap-1.5 text-xs font-semibold"
              aria-label={`View ${latest.author}'s story (${g.stories.length})`}>
              <span className={`rounded-full p-0.5 ${unseen ? 'bg-gradient-to-tr from-amber-400 to-orange-600' : 'bg-slate-300 dark:bg-slate-700'}`}>
                <Avatar name={latest.author} avatarUrl={latest.authorAvatar} size="h-14 w-14" />
              </span>
              <span className="w-full truncate text-center">{g.authorId === me.id ? 'You' : latest.author.split(' ')[0]}</span>
            </button>
          )
        })}
        {tray.length === 0 && <p className="self-center text-sm text-slate-500">No stories yet — they last 24 hours.</p>}
      </div>

      {adding && (
        <div className="mt-4 space-y-3">
          <div className={`rounded-3xl bg-gradient-to-br ${BG[bgColor]} p-4 text-white`}>
            {video.videoUrl
              ? <video src={video.videoUrl} poster={video.videoPosterUrl || undefined} controls playsInline preload="metadata" className="max-h-56 w-full rounded-2xl object-contain" />
              : imageUrl
                ? <img src={imageUrl} {...responsiveImg(imageUrl, '(max-width: 640px) 100vw, 480px')} alt="Story photo preview" loading="lazy" decoding="async" className="max-h-56 w-full rounded-2xl object-cover" />
                : <p className="min-h-24 whitespace-pre-wrap break-words text-center text-2xl font-bold">{draft || 'Your story text'}</p>}
            {caption && <p className="mt-2 text-center text-sm font-semibold">{caption}</p>}
          </div>
          <input aria-label="Story text" value={draft} onChange={(e) => setDraft(e.target.value)} maxLength={280} placeholder="Story text…" className={input} />
          <input aria-label="Story caption" value={caption} onChange={(e) => setCaption(e.target.value)} maxLength={140} placeholder="Caption (optional)…" className={input} />
          <div className="flex flex-wrap items-center gap-2" aria-label="Background colour">
            {Object.keys(BG).map((c) => (
              <button key={c} aria-label={`Background ${c}`} aria-pressed={bgColor === c} onClick={() => setBgColor(c)}
                className={`h-9 w-9 rounded-full bg-gradient-to-br ${BG[c]} ${bgColor === c ? 'ring-2 ring-amber-500 ring-offset-2 dark:ring-offset-slate-900' : ''}`} />
            ))}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <select aria-label="Story audience" value={audience} onChange={(e) => setAudience(e.target.value)}
              className="min-h-11 rounded-full bg-slate-100 px-3 text-sm font-semibold dark:bg-slate-800">
              {Object.entries(AUDIENCE_LABEL).map(([v, label]) => <option key={v} value={v}>{label}</option>)}
            </select>
            {audience === 'close_friends' && (
              <button className={chip} onClick={() => void act(async () => {
                setCloseFriends(await api<CloseFriend[]>('/api/close-friends'))
              }, 'Could not load friends')}>💚 Edit close friends</button>
            )}
            <input ref={fileRef} type="file" accept="image/jpeg,image/png,image/gif,image/webp" className="hidden"
              onChange={async (e) => { const f = e.target.files?.[0]; if (f) { try { setImageUrl(await uploadImage(f)) } catch (err) { toast(err instanceof Error ? err.message : 'Upload failed', 'error') } } }} />
            <button onClick={() => fileRef.current?.click()} className={chip}>📷 Photo</button>
            <VideoPicker value={video} onChange={setVideo} />
          </div>
          {closeFriends && (
            <div className="rounded-2xl bg-slate-50 p-3 dark:bg-slate-800/60">
              <p className="mb-2 text-sm font-bold">💚 Close friends</p>
              {closeFriends.length === 0 && <p className="text-sm text-slate-500">Add friends first — close-friends stories go only to people you pick here.</p>}
              <ul className="max-h-48 space-y-1 overflow-y-auto">
                {closeFriends.map((f) => (
                  <li key={f.id}>
                    <label className="flex min-h-11 cursor-pointer items-center gap-3 rounded-xl px-2 hover:bg-white dark:hover:bg-slate-800">
                      <input type="checkbox" checked={f.close} className="h-5 w-5 accent-emerald-500"
                        onChange={(e) => setCloseFriends(closeFriends.map((x) => x.id === f.id ? { ...x, close: e.target.checked } : x))} />
                      <Avatar name={f.name} avatarUrl={f.avatarUrl} size="h-8 w-8" />
                      <span className="min-w-0 flex-1 truncate text-sm font-semibold">{f.name} <span className="font-normal text-slate-500">@{f.username}</span></span>
                    </label>
                  </li>
                ))}
              </ul>
              <button className={`${btn} mt-2`} onClick={() => void act(async () => {
                await api('/api/close-friends', { method: 'PUT', body: JSON.stringify({ userIds: closeFriends.filter((f) => f.close).map((f) => f.id) }) })
                toast('Close friends saved 💚', 'success'); setCloseFriends(null)
              }, 'Could not save close friends')}>Save close friends</button>
            </div>
          )}
          <button disabled={!draft.trim() && !imageUrl && !video.videoUrl}
            onClick={() => void act(async () => {
              await api('/api/stories', {
                method: 'POST',
                body: JSON.stringify({ body: draft, imageUrl, videoUrl: video.videoUrl, videoPosterUrl: video.videoPosterUrl, audience, bgColor, caption }),
              })
              setDraft(''); setCaption(''); setImageUrl(''); setVideo({ videoUrl: '', videoPosterUrl: '' }); setAdding(false)
              toast('Story posted (24h) 🎉', 'success'); await load()
            }, 'Could not post story')} className={btn}>Post story (24h)</button>
        </div>
      )}

      {viewingAuthor !== null && (
        <StoryViewer groups={tray} startAuthor={viewingAuthor} meId={me.id} goProfile={goProfile}
          onClose={() => { setViewingAuthor(null); void load().catch(() => {}) }}
          onChanged={() => void load().catch(() => {})} />
      )}
    </div>
  )
}

export function HighlightsRow({ userId, meId, goProfile }: { userId: number; meId: number; goProfile: (id: number) => void }) {
  const [highlights, setHighlights] = useState<Story[]>([])
  const [open, setOpen] = useState(false)
  useEffect(() => {
    api<Story[]>(`/api/users/${userId}/highlights`).then(setHighlights).catch(() => setHighlights([]))
  }, [userId])
  if (highlights.length === 0) return null
  return (
    <section aria-label="Story highlights" className="px-1">
      <div className="flex gap-4 overflow-x-auto pb-1">
        {highlights.map((st) => (
          <button key={st.id} onClick={() => setOpen(true)}
            className="flex w-16 shrink-0 flex-col items-center gap-1.5 text-xs font-semibold"
            aria-label={`View highlight ${st.highlightTitle || 'story'}`}>
            <span className="rounded-full bg-gradient-to-tr from-amber-400 to-orange-600 p-0.5">
              {st.videoPosterUrl || st.imageUrl
                ? <img src={st.videoPosterUrl || st.imageUrl} {...responsiveImg(st.videoPosterUrl || st.imageUrl, '56px', [112, 224])} alt="" loading="lazy" decoding="async" className="h-14 w-14 rounded-full object-cover" />
                : <span className={`grid h-14 w-14 place-items-center rounded-full bg-gradient-to-br ${BG[st.bgColor] ?? BG.amber} text-lg text-white`}>⭐</span>}
            </span>
            <span className="w-full truncate text-center">{st.highlightTitle || 'Highlight'}</span>
          </button>
        ))}
      </div>
      {open && (
        <StoryViewer groups={[{ authorId: userId, stories: [...highlights].reverse() }]}
          startAuthor={userId} meId={meId} goProfile={goProfile}
          onClose={() => setOpen(false)} onChanged={() => {}} />
      )}
    </section>
  )
}
