// Google Analytics 4 (gtag.js) initialisation.
// Kept in an external same-origin file because the CSP forbids inline
// scripts (script-src 'self' https://www.googletagmanager.com).
// Loaded before the async gtag.js tag in index.html so the dataLayer
// queue exists when gtag.js arrives.
window.dataLayer = window.dataLayer || []
function gtag() {
  window.dataLayer.push(arguments)
}
window.gtag = gtag
gtag('js', new Date())
gtag('config', 'G-DMEPMC1033')
