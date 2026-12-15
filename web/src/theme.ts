// Pre-paint theme application (kept tiny + static so Platform.tsx stays a
// lazy chunk). Mirrors Platform.tsx applyTheme() storage keys.
export function applyTheme() {
  try {
    const choice = localStorage.getItem('kc-theme') ?? 'system'
    const systemDark = window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false
    const dark = choice === 'dark' || (choice === 'system' && systemDark)
    const root = document.documentElement
    root.classList.toggle('dark', dark)
    root.classList.toggle('light', !dark)
    root.dataset.theme = dark ? 'dark' : 'light'
    root.dataset.themeChoice = choice
    root.style.colorScheme = dark ? 'dark' : 'light'
    const size = localStorage.getItem('kc-text-size') ?? 'normal'
    root.classList.toggle('kc-text-lg', size === 'large')
    root.classList.toggle('kc-text-xl', size === 'xlarge')
    const motion = localStorage.getItem('kc-reduce-motion')
    root.classList.toggle('kc-reduce-motion',
      motion === '1' || (motion === null && (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false)))
    root.classList.toggle('kc-data-saver', localStorage.getItem('kc-data-saver') === '1')
    window.matchMedia?.('(prefers-color-scheme: dark)').addEventListener?.('change', () => {
      if ((localStorage.getItem('kc-theme') ?? 'system') === 'system') applyTheme()
    })
  } catch { /* private mode */ }
}
