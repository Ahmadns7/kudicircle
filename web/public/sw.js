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
//  - Other same-origin GETs: network-first with cache fallback.
//
// Bump CACHE_VERSION whenever this file's precache list or strategy
// changes; old caches are deleted on activate.

const CACHE_VERSION = 'kudicircle-v1'
const STATIC_CACHE = CACHE_VERSION + '-static'
const RUNTIME_CACHE = CACHE_VERSION + '-runtime'
const CURRENT_CACHES = [STATIC_CACHE, RUNTIME_CACHE]

// App shell + offline essentials. Hashed /assets/* files are cached at
// runtime (their names are only known at build time).
const PRECACHE_URLS = [
  '/',
  '/offline.html',
  '/manifest.webmanifest',
  '/icons/icon.svg',
  '/icons/icon-192.png',
  '/icons/icon-512.png',
  '/icons/maskable-512.png',
]

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(STATIC_CACHE)
      .then((cache) => cache.addAll(PRECACHE_URLS))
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
  )
})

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
      fetch(request)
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

  // Hashed assets and icons: cache-first.
  if (url.pathname.startsWith('/assets/') || url.pathname.startsWith('/icons/')) {
    event.respondWith(
      caches.match(request).then((cached) => {
        if (cached) return cached
        return fetch(request).then((response) => {
          if (isCacheable(response)) {
            const copy = response.clone()
            caches.open(RUNTIME_CACHE).then((cache) => cache.put(request, copy))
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
