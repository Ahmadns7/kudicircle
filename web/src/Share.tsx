import { useState } from 'react'
import { chip, toast } from './ui'

// WhatsApp / copy-link / native share buttons for KudiCircle share links.
// Paths are the server-rendered OG preview routes (/share/jobs/{id} etc.,
// see internal/app/sharemeta.go): pasting one into WhatsApp renders a rich
// card, and opening one deep-links the SPA to the right view.

export function absoluteUrl(path: string): string {
  return /^https?:\/\//.test(path) ? path : window.location.origin + (path.startsWith('/') ? path : `/${path}`)
}

export function whatsappShareUrl(text: string, url: string): string {
  return `https://wa.me/?text=${encodeURIComponent(`${text}\n${url}`)}`
}

export async function copyToClipboard(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    let ok = false
    try { ok = document.execCommand('copy') } catch { ok = false }
    ta.remove()
    return ok
  }
}

/**
 * Compact share row: WhatsApp (the channel that matters most here),
 * copy link, and the native share sheet when the device offers one.
 * `path` may be a /share/... path or a full URL (referral links).
 */
export function ShareButtons({ path, text, label = 'Share' }: {
  path: string
  text: string
  label?: string
}) {
  const [copied, setCopied] = useState(false)
  const url = absoluteUrl(path)
  const canNativeShare = typeof navigator !== 'undefined' && typeof navigator.share === 'function'
  return (
    <span className="inline-flex flex-wrap items-center gap-2">
      <a
        href={whatsappShareUrl(text, url)}
        target="_blank"
        rel="noreferrer"
        aria-label={`${label} on WhatsApp`}
        className="inline-flex min-h-11 touch-manipulation items-center justify-center rounded-full bg-[#25d366] px-4 py-1.5 text-sm font-bold text-[#07351a] transition enabled:hover:brightness-95 active:scale-[0.98]"
      >
        WhatsApp
      </a>
      <button
        type="button"
        className={chip}
        aria-label={`Copy ${label.toLowerCase()} link`}
        onClick={async () => {
          if (await copyToClipboard(url)) {
            setCopied(true)
            toast('Link copied — paste it anywhere', 'success')
            window.setTimeout(() => setCopied(false), 2500)
          } else {
            toast('Copy failed — long-press the link to copy it manually', 'error')
          }
        }}
      >
        {copied ? '✓ Copied' : 'Copy link'}
      </button>
      {canNativeShare && (
        <button
          type="button"
          className={chip}
          onClick={async () => {
            try { await navigator.share({ title: 'KudiCircle', text, url }) }
            catch { /* user dismissed the share sheet */ }
          }}
        >
          Share…
        </button>
      )}
    </span>
  )
}
