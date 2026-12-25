// KudiCircle service worker.
//
// Caching rules:
//  - NEVER cache /api/ or /uploads/ (auth, wallet, escrow and every other
//    API/money response must always come from the network), and never
//    intercept non-GET or cross-origin requests.
//  - Navigations: network-first, falling back to the cached app shell,
//    then /offline.html.
//  - Hashed build assets (/assets/) and icons (/icons/): cache-first
//    (filenames are content-hashed / immutable), populated on first use.
//  - /theme-init.js: stale-while-revalidate. It is a synchronous
//    pre-paint script in <head>, so a network-first fetch would block
//    first paint on repeat visits; serve the precached copy instantly
//    and refresh it in the background (a changed file applies from
//    the next load; bump CACHE_VERSION to force it immediately).
//  - Other same-origin GETs: network-first with cache fallback.
//
// Bump CACHE_VERSION whenever this file's precache list or strategy
// changes; old caches are deleted on activate.

const CACHE_VERSION = 'kudicircle-v5'
const STATIC_CACHE = CACHE_VERSION + '-static'
const RUNTIME_CACHE = CACHE_VERSION + '-runtime'
const CURRENT_CACHES = [STATIC_CACHE, RUNTIME_CACHE]

// App shell + offline essentials. Hashed /assets/* files are cached at
// runtime (their names are only known at build time).
const PRECACHE_URLS = [
  '/',
  '/theme-init.js',
  '/offline.html',
  '/manifest.webmanifest',
  '/icons/icon.svg',
  '/icons/icon-192.png',
  '/icons/icon-512.png',
  '/icons/maskable-512.png',
  '/icons/kudi-avatar.svg',
]

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(STATIC_CACHE)
      // Per-URL precache: one missing icon must not fail the whole
      // install (cache.addAll is all-or-nothing).
      .then((cache) => Promise.allSettled(PRECACHE_URLS.map((url) => cache.add(url))))
      .then(() => self.skipWaiting())
  )
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) =>
        Promise.all(keys.filter((key) => !CURRENT_CACHES.includes(key)).map((key) => caches.delete(key)))
      )
      .then(() => self.clients.claim())
      // Navigation preload: browser starts the page fetch in parallel
      // with SW boot instead of waiting for this worker to wake.
      .then(() => {
        if (self.registration.navigationPreload) {
          return self.registration.navigationPreload.enable()
        }
        return undefined
      })
      .catch(() => {})
  )
})

// Page asks a waiting worker to take over immediately (update toast).
self.addEventListener('message', (event) => {
  if (event.data && event.data.type === 'SKIP_WAITING') self.skipWaiting()
})

// Background sync wake-up for the offline outbox: the queue itself
// lives in localStorage (inaccessible here), so wake open clients and
// let the page replay it with its own session. Posts/comments/
// messages only — the page-side allowlist enforces that; money
// actions are never queued.
self.addEventListener('sync', (event) => {
  if (event.tag !== 'kudicircle-outbox') return
  event.waitUntil(
    self.clients
      .matchAll({ type: 'window', includeUncontrolled: true })
      .then((clients) => {
        for (const client of clients) client.postMessage({ type: 'kudicircle:flush-outbox' })
      })
  )
})

// Bound the runtime cache so hashed assets from old deploys cannot
// grow storage without limit on low-end phones.
async function trimCache(name, maxEntries) {
  const cache = await caches.open(name)
  const keys = await cache.keys()
  await Promise.all(keys.slice(0, Math.max(0, keys.length - maxEntries)).map((k) => cache.delete(k)))
}

function isCacheable(response) {
  // Only successful, same-origin ("basic") responses ever enter a cache.
  return response && response.ok && response.type === 'basic'
}

self.addEventListener('fetch', (event) => {
  const { request } = event
  if (request.method !== 'GET') return

  const url = new URL(request.url)
  if (url.origin !== self.location.origin) return

  // Auth, money, uploads: network only, never cached, never intercepted.
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/uploads/')) return

  // Navigations: network-first so deploys land immediately; offline,
  // serve the cached shell, else the branded offline page.
  if (request.mode === 'navigate') {
    event.respondWith(
      Promise.resolve(event.preloadResponse)
        .then((preload) => preload || fetch(request))
        .then((response) => {
          if (isCacheable(response) && url.pathname === '/') {
            const copy = response.clone()
            caches.open(STATIC_CACHE).then((cache) => cache.put('/', copy))
          }
          return response
        })
        .catch(async () => {
          const shell = await caches.match('/')
          if (shell) return shell
          const offline = await caches.match('/offline.html')
          if (offline) return offline
          return new Response('You are offline.', {
            status: 503,
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
          })
        })
    )
    return
  }

  // Pre-paint theme script: stale-while-revalidate (see header).
  if (url.pathname === '/theme-init.js') {
    const network = fetch(request)
      .then((response) => {
        if (isCacheable(response)) {
          const copy = response.clone()
          caches.open(STATIC_CACHE).then((cache) => cache.put(request, copy)).catch(() => {})
        }
        return response
      })
      .catch(() => undefined)
    event.waitUntil(network)
    event.respondWith(caches.match(request).then((cached) => cached || network))
    return
  }

  // Hashed assets and icons: cache-first.
  if (url.pathname.startsWith('/assets/') || url.pathname.startsWith('/icons/')) {
    event.respondWith(
      caches.match(request).then((cached) => {
        if (cached) return cached
        return fetch(request).then((response) => {
          if (isCacheable(response)) {
            const copy = response.clone()
            caches.open(RUNTIME_CACHE)
              .then((cache) => cache.put(request, copy))
              .then(() => trimCache(RUNTIME_CACHE, 80))
              .catch(() => {})
          }
          return response
        })
      })
    )
    return
  }

  // Everything else same-origin (manifest, offline page, robots…):
  // network-first, cache fallback.
  event.respondWith(
    fetch(request)
      .then((response) => {
        if (isCacheable(response)) {
          const copy = response.clone()
          caches.open(RUNTIME_CACHE).then((cache) => cache.put(request, copy))
        }
        return response
      })
      .catch(() => caches.match(request))
  )
})

// --- Web push ---
//
// Payloads are JSON {title, body, url}. Clicks only ever navigate to a
// same-origin path (anything else falls back to '/'), focusing an
// existing window when one is open.

function pushTargetPath(rawUrl) {
  try {
    const url = new URL(rawUrl || '/', self.location.origin)
    if (url.origin !== self.location.origin) return '/'
    return url.pathname + url.search + url.hash
  } catch {
    return '/'
  }
}

self.addEventListener('push', (event) => {
  let payload = {}
  try {
    payload = event.data ? event.data.json() : {}
  } catch {
    payload = { body: event.data ? event.data.text() : '' }
  }
  const title = typeof payload.title === 'string' && payload.title ? payload.title : 'KudiCircle'
  const options = {
    body: typeof payload.body === 'string' ? payload.body : '',
    icon: '/icons/icon-192.png',
    badge: '/icons/icon-192.png',
    data: { url: pushTargetPath(payload.url) },
  }
  event.waitUntil(self.registration.showNotification(title, options))
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const path = pushTargetPath(event.notification.data && event.notification.data.url)
  const target = new URL(path, self.location.origin).href
  event.waitUntil(
    self.clients
      .matchAll({ type: 'window', includeUncontrolled: true })
      .then(async (clients) => {
        for (const client of clients) {
          if (new URL(client.url).origin !== self.location.origin) continue
          if ('navigate' in client) {
            try { await client.navigate(target) } catch { /* keep current page */ }
          }
          return client.focus()
        }
        return self.clients.openWindow(target)
      })
  )
})

// The push service rotated this device's subscription: resubscribe with
// the same options and re-register with the server, best-effort (the
// settings card also re-checks subscription state when opened).
self.addEventListener('pushsubscriptionchange', (event) => {
  const options = event.oldSubscription && event.oldSubscription.options
  if (!options) return
  event.waitUntil(
    self.registration.pushManager
      .subscribe(options)
      .then((sub) => {
        const json = sub.toJSON()
        if (!json.endpoint || !json.keys || !json.keys.p256dh || !json.keys.auth) return undefined
        return fetch('/api/push/subscriptions', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          credentials: 'same-origin',
          body: JSON.stringify({
            endpoint: json.endpoint,
            keys: { p256dh: json.keys.p256dh, auth: json.keys.auth },
          }),
        })
      })
      .catch(() => { /* best-effort; user can re-enable in settings */ })
  )
})
