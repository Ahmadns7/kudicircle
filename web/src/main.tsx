import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import App from './App.tsx'
import { initInstallPromptCapture } from './install'
import { applyTheme } from './theme'

applyTheme()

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
  const register = () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {
      // Offline support is progressive enhancement; ignore failures.
    })
  }
  if (document.readyState === 'complete') register()
  else window.addEventListener('load', register)
}
