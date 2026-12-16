import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import App from './App.tsx'
import { initInstallPromptCapture } from './install'
import { applyTheme } from './theme'
import { initOfflineQueue, toast } from './ui'
import { installClientErrorReporting } from './voice'

applyTheme()

// Self-hosted client error reporting (admin Master panel → errors).
installClientErrorReporting()

// Offline outbox: retry queued posts/comments/messages on reconnect
// (never money actions — see the allowlist in ui.tsx).
initOfflineQueue()

// Capture the PWA install prompt as early as possible; Landing shows the
// install banner when one is available (see install.ts).
initInstallPromptCapture()

// Telegram Mini App groundwork: when opened from the bot's WebApp
// button, Telegram passes signed initData in the URL hash
// (tgWebAppData). Exchange it server-side for a normal session
// (linked accounts only; server validates the HMAC), then strip it
// from the URL so it never lingers in history/screenshots.
async function telegramMiniAppSignIn(): Promise<void> {
  try {
    const hash = new URLSearchParams(window.location.hash.replace(/^#/, ''))
    const initData = hash.get('tgWebAppData')
    if (!initData) return
    const ctrl = new AbortController()
    const timer = setTimeout(() => ctrl.abort(), 6000)
    await fetch('/api/telegram/miniapp/auth', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ initData }),
      credentials: 'same-origin',
      signal: ctrl.signal,
    }).catch(() => null)
    clearTimeout(timer)
    hash.delete('tgWebAppData')
    const rest = hash.toString()
    window.history.replaceState(null, '', window.location.pathname + window.location.search + (rest ? '#' + rest : ''))
  } catch {
    // Not in Telegram / offline: normal web sign-in still works.
  }
}

void telegramMiniAppSignIn().finally(() => {
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  )
})

// Service worker: production only, so dev never serves stale assets.
// Same-origin /sw.js (copied from web/public); see that file for the
// caching rules (never /api/ or /uploads/).
if (import.meta.env.PROD && 'serviceWorker' in navigator) {
  // A new SW taking control means a deploy landed while this tab was
  // open: offer a reload instead of silently running the old bundle
  // (its lazy chunks may no longer exist). The very first install also
  // fires controllerchange (clients.claim) — that one is not an update.
  let hadController = Boolean(navigator.serviceWorker.controller)
  let reloading = false
  navigator.serviceWorker.addEventListener('controllerchange', () => {
    if (!hadController) { hadController = true; return }
    if (reloading) return
    toast('A new version of KudiCircle is available.', 'info', {
      label: 'Reload',
      onClick: () => {
        if (reloading) return
        reloading = true
        window.location.reload()
      },
    })
  })

  const register = () => {
    navigator.serviceWorker.register('/sw.js')
      .then((registration) => {
        // Long-lived tabs (installed PWA especially) otherwise only
        // check for a new SW on navigation: poll hourly, and whenever
        // the app comes back to the foreground.
        const checkForUpdate = () => { registration.update().catch(() => {}) }
        window.setInterval(checkForUpdate, 60 * 60 * 1000)
        document.addEventListener('visibilitychange', () => {
          if (document.visibilityState === 'visible') checkForUpdate()
        })
      })
      .catch(() => {
        // Offline support is progressive enhancement; ignore failures.
      })
  }
  if (document.readyState === 'complete') register()
  else window.addEventListener('load', register)
}
