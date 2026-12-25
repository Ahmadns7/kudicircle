// Apply the saved theme before first paint (no dark-mode flash).
// Kept in an external same-origin file because the CSP forbids inline
// scripts (script-src 'self' https://www.googletagmanager.com), same
// precedent as analytics-ga.js. Loaded synchronously in <head> before
// any stylesheet/module script so it runs pre-paint.
// Mirrors the 'kc-theme' key / dark class / colorScheme handling in
// web/src/theme.ts applyTheme(), which re-applies the full theme
// (light class, dataset, text size, motion, data-saver) in main.tsx.
try {
  var t = localStorage.getItem('kc-theme')
  var dark = t === 'dark' || (t !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.classList.toggle('dark', dark)
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light'
} catch (e) {}
