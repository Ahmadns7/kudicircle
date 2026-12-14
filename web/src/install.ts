// PWA install-prompt capture. The browser can fire `beforeinstallprompt`
// before the landing page mounts (e.g. while /api/me is still loading), so
// main.tsx starts listening immediately and stashes the event here for
// Landing to pick up via useSyncExternalStore.

export type BeforeInstallPromptEvent = Event & {
  prompt: () => Promise<void>
  userChoice: Promise<{ outcome: 'accepted' | 'dismissed'; platform: string }>
}

let deferred: BeforeInstallPromptEvent | null = null
const listeners = new Set<() => void>()

function notify() {
  listeners.forEach((fn) => fn())
}

export function initInstallPromptCapture() {
  window.addEventListener('beforeinstallprompt', (e) => {
    // Stop Chrome's mini-infobar; we show our own dismissible banner.
    e.preventDefault()
    deferred = e as BeforeInstallPromptEvent
    notify()
  })
  window.addEventListener('appinstalled', () => {
    deferred = null
    notify()
  })
}

export function getInstallPrompt(): BeforeInstallPromptEvent | null {
  return deferred
}

export function clearInstallPrompt() {
  deferred = null
  notify()
}

export function subscribeInstallPrompt(fn: () => void): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}
