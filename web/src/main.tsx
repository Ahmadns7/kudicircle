import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import App from './App.tsx'
import { initInstallPromptCapture } from './install'
import { applyTheme } from './theme'
import { initOfflineQueue, toast } from './ui'

applyTheme()

// Offline outbox: retry queued posts/comments/messages on reconnect
// (never money actions — see the allowlist in ui.tsx).
initOfflineQueue()

// Capture the PWA install prompt as early as possible; Landing shows the
// install banner when one is available (see install.ts).
initInstallPromptCapture()

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)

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
