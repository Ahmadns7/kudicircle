import { useRef, useState } from 'react'
import { UNAUTHORIZED_EVENT, chip, toast } from './ui'

// Shared video showcase pieces: inline player (lazy, poster, controls,
// never autoplays with sound) and an upload helper that captures a
// poster frame client-side. Limits mirror the server: MP4/WebM,
// 50MB, 2 minutes, 3 videos/day.

export type VideoRef = { videoUrl: string; videoPosterUrl: string }

export function VideoPlayer({ src, poster, label, className = '' }: {
  src: string; poster?: string; label?: string; className?: string
}) {
  if (!src) return null
  return (
    <span className={`relative block overflow-hidden rounded-2xl bg-black ${className}`}>
      <video
        src={src}
        poster={poster || undefined}
        controls
        playsInline
        preload="none"
        aria-label={label ?? 'Video'}
        className="aspect-video max-h-[28rem] w-full object-contain"
      />
      <span aria-hidden="true" className="pointer-events-none absolute left-2 top-2 rounded-full bg-black/60 px-2 py-0.5 text-[11px] font-bold text-white">▶ VIDEO</span>
    </span>
  )
}

async function capturePoster(file: File): Promise<Blob | null> {
  try {
    const url = URL.createObjectURL(file)
    const video = document.createElement('video')
    video.muted = true
    video.playsInline = true
    video.preload = 'metadata'
    video.src = url
    await new Promise<void>((resolve, reject) => {
      video.onloadedmetadata = () => resolve()
      video.onerror = () => reject(new Error('metadata'))
      setTimeout(() => reject(new Error('timeout')), 8000)
    })
    if (video.duration > 121) {
      URL.revokeObjectURL(url)
      throw new Error('Video must be 2 minutes or shorter')
    }
    video.currentTime = Math.min(1, (video.duration || 2) / 2)
    await new Promise<void>((resolve) => {
      video.onseeked = () => resolve()
      setTimeout(resolve, 4000)
    })
    const canvas = document.createElement('canvas')
    const scale = Math.min(1, 1280 / (video.videoWidth || 1280))
    canvas.width = Math.max(2, Math.round((video.videoWidth || 640) * scale))
    canvas.height = Math.max(2, Math.round((video.videoHeight || 360) * scale))
    canvas.getContext('2d')?.drawImage(video, 0, 0, canvas.width, canvas.height)
    URL.revokeObjectURL(url)
    return await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/jpeg', 0.8))
  } catch (e) {
    if (e instanceof Error && e.message.includes('2 minutes')) throw e
    return null
  }
}

export async function uploadVideo(file: File): Promise<VideoRef> {
  if (file.size > 50 * 1024 * 1024) throw new Error('Video must be 50MB or smaller')
  const form = new FormData()
  form.append('video', file)
  const poster = await capturePoster(file)
  if (poster) form.append('poster', poster, 'poster.jpg')
  let res: Response
  try {
    res = await fetch('/api/upload/video', { method: 'POST', body: form, signal: AbortSignal.timeout(180000) })
  } catch {
    throw new Error('Video upload timed out — check your connection and try again')
  }
  const data = await res.json().catch(() => ({})) as { url?: string; posterUrl?: string; error?: string }
  if (!res.ok) {
    if (res.status === 401) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT))
    throw new Error(data.error ?? 'Video upload failed')
  }
  return { videoUrl: data.url ?? '', videoPosterUrl: data.posterUrl ?? '' }
}

export function VideoPicker({ value, onChange, label = '🎬 Video' }: {
  value: VideoRef; onChange: (v: VideoRef) => void; label?: string
}) {
  const ref = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  return (
    <span className="inline-flex flex-wrap items-center gap-2">
      <input ref={ref} type="file" accept="video/mp4,video/webm,.mp4,.webm" className="hidden"
        aria-label="Upload a video (MP4 or WebM, up to 50MB, 2 minutes)"
        onChange={async (e) => {
          const f = e.target.files?.[0]
          e.target.value = ''
          if (!f) return
          setBusy(true)
          try {
            onChange(await uploadVideo(f))
            toast('Video uploaded', 'success')
          } catch (err) {
            toast(err instanceof Error ? err.message : 'Video upload failed', 'error')
          } finally { setBusy(false) }
        }} />
      <button type="button" disabled={busy} onClick={() => ref.current?.click()} className={chip}>
        {busy ? 'Uploading video…' : value.videoUrl ? '🎬 Replace video' : label}
      </button>
      {value.videoUrl && (
        <button type="button" onClick={() => onChange({ videoUrl: '', videoPosterUrl: '' })}
          className="text-xs font-semibold text-red-500">Remove video</button>
      )}
      <span className="text-[11px] text-slate-500">MP4/WebM · 50MB · 2 min</span>
    </span>
  )
}
