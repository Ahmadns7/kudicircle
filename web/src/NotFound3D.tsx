import { useCallback, useEffect, useRef, useState } from 'react'
import { LanguageToggle, useI18n } from './i18n'
import './NotFound3D.css'

// Custom 3D interactive 404. Pure CSS 3D (perspective / preserve-3d /
// translateZ layers) instead of Three.js: zero extra dependencies and
// a few KB in this lazy chunk only, so the rest of the app never pays
// for it. The server still returns a real HTTP 404 for unknown routes;
// this is only the view. Drag / move to tilt the scene, tap the ₦
// coins to collect them. Honors prefers-reduced-motion (no parallax,
// no float/spin) and works with keyboard + screen readers.

type Coin = { id: number; left: string; top: string; size: number; depth: number; delay: string }

const COINS: Coin[] = [
  { id: 1, left: '6%', top: '16%', size: 52, depth: 70, delay: '0s' },
  { id: 2, left: '84%', top: '12%', size: 44, depth: 110, delay: '.7s' },
  { id: 3, left: '12%', top: '66%', size: 40, depth: 40, delay: '1.3s' },
  { id: 4, left: '86%', top: '62%', size: 58, depth: 90, delay: '.4s' },
  { id: 5, left: '70%', top: '82%', size: 38, depth: 130, delay: '1.8s' },
  { id: 6, left: '24%', top: '86%', size: 46, depth: 60, delay: '1s' },
]

function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined'
    && (window.matchMedia('(prefers-reduced-motion: reduce)').matches
      || document.documentElement.classList.contains('kc-reduce-motion'))
}

export function NotFound3D({ onHome, onJobs }: { onHome: () => void; onJobs: () => void }) {
  const { t } = useI18n()
  const sceneRef = useRef<HTMLDivElement>(null)
  const tiltRef = useRef({ x: 0, y: 0, tx: 0, ty: 0, raf: 0, dragging: false, lastX: 0, lastY: 0 })
  const [collected, setCollected] = useState<ReadonlySet<number>>(new Set())
  const [spinning, setSpinning] = useState(false)
  const [reduced] = useState(prefersReducedMotion)

  useEffect(() => { document.title = `${t('nf.title')} · KudiCircle` }, [t])

  // Smooth parallax: pointer position (or drag) sets a target tilt and
  // a rAF loop lerps toward it, writing CSS vars on the scene element.
  useEffect(() => {
    if (reduced) return
    const el = sceneRef.current
    if (!el) return
    const s = tiltRef.current
    const tick = () => {
      s.x += (s.tx - s.x) * 0.08
      s.y += (s.ty - s.y) * 0.08
      el.style.setProperty('--nf-rx', `${s.x.toFixed(2)}deg`)
      el.style.setProperty('--nf-ry', `${s.y.toFixed(2)}deg`)
      if (Math.abs(s.tx - s.x) > 0.01 || Math.abs(s.ty - s.y) > 0.01) {
        s.raf = requestAnimationFrame(tick)
      } else {
        s.raf = 0
      }
    }
    const kick = () => { if (!s.raf) s.raf = requestAnimationFrame(tick) }
    const onMove = (e: PointerEvent) => {
      if (s.dragging) {
        s.ty = Math.max(-26, Math.min(26, s.ty + (e.clientX - s.lastX) * 0.25))
        s.tx = Math.max(-18, Math.min(18, s.tx - (e.clientY - s.lastY) * 0.2))
        s.lastX = e.clientX; s.lastY = e.clientY
      } else if (e.pointerType === 'mouse') {
        const r = el.getBoundingClientRect()
        s.ty = ((e.clientX - r.left) / r.width - 0.5) * 22
        s.tx = -((e.clientY - r.top) / r.height - 0.5) * 14
      } else {
        return
      }
      kick()
    }
    const onDown = (e: PointerEvent) => {
      if ((e.target as HTMLElement).closest('button, a')) return
      s.dragging = true; s.lastX = e.clientX; s.lastY = e.clientY
    }
    const onUp = () => {
      if (!s.dragging) return
      s.dragging = false; s.tx = 0; s.ty = 0; kick()
    }
    el.addEventListener('pointermove', onMove)
    el.addEventListener('pointerdown', onDown)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
    return () => {
      el.removeEventListener('pointermove', onMove)
      el.removeEventListener('pointerdown', onDown)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
      if (s.raf) cancelAnimationFrame(s.raf)
      s.raf = 0
    }
  }, [reduced])

  const collect = useCallback((id: number) => {
    setCollected((prev) => {
      if (prev.has(id)) return prev
      const next = new Set(prev); next.add(id); return next
    })
  }, [])

  const flipCoin = useCallback(() => {
    if (spinning) return
    setSpinning(true)
    window.setTimeout(() => setSpinning(false), reduced ? 60 : 1100)
  }, [spinning, reduced])

  const allCollected = collected.size === COINS.length

  return (
    <main className="nf-page">
      <div className="nf-topbar">
        <button onClick={onHome} className="nf-brand" aria-label="KudiCircle home">
          <span aria-hidden="true" className="nf-brand-mark">◉</span> KudiCircle
        </button>
        <LanguageToggle compact />
      </div>

      <div ref={sceneRef} className="nf-scene" role="group" aria-label={t('nf.hint')}>
        <div className="nf-world">
          <div aria-hidden="true" className="nf-floor" />
          <div aria-hidden="true" className="nf-ring nf-ring-a" />
          <div aria-hidden="true" className="nf-ring nf-ring-b" />
          <div aria-hidden="true" className="nf-orb nf-orb-a" />
          <div aria-hidden="true" className="nf-orb nf-orb-b" />

          {COINS.map((coin) => {
            const got = collected.has(coin.id)
            return (
              <button
                key={coin.id}
                type="button"
                disabled={got}
                onClick={() => collect(coin.id)}
                aria-label={got ? t('nf.coinGot') : t('nf.coinTap')}
                className={`nf-coin${got ? ' nf-coin-got' : ''}`}
                style={{
                  left: coin.left, top: coin.top,
                  width: coin.size, height: coin.size,
                  fontSize: coin.size * 0.44,
                  transform: `translateZ(${coin.depth}px)`,
                  animationDelay: coin.delay,
                }}
              >
                <span aria-hidden="true" className="nf-coin-face">₦</span>
              </button>
            )
          })}

          <div className="nf-digits" aria-hidden="true">
            <span className="nf-digit nf-digit-l">4</span>
            <button
              type="button"
              onClick={flipCoin}
              aria-label={t('nf.flip')}
              className={`nf-zero${spinning ? ' nf-zero-spin' : ''}`}
            >
              <span className="nf-zero-face nf-zero-front">0</span>
              <span className="nf-zero-face nf-zero-back">₦</span>
            </button>
            <span className="nf-digit nf-digit-r">4</span>
          </div>

          <span aria-hidden="true" className="nf-chip nf-chip-jobs">💼 {t('nav.jobs')}</span>
          <span aria-hidden="true" className="nf-chip nf-chip-verify">✓ {t('nav.verify')}</span>
          <span aria-hidden="true" className="nf-chip nf-chip-escrow">🔐 Escrow</span>
        </div>
      </div>

      <div className="nf-copy">
        <h1 className="nf-heading">{t('nf.heading')}</h1>
        <p className="nf-body">{t('nf.body')}</p>
        <p className="nf-hint" aria-live="polite">
          {allCollected
            ? t('nf.allCoins')
            : collected.size > 0
              ? `${t('nf.coins')} ${collected.size} / ${COINS.length}`
              : t('nf.hint')}
        </p>
        <div className="nf-actions">
          <button onClick={onHome} className="nf-btn nf-btn-primary">{t('nf.home')}</button>
          <button onClick={onJobs} className="nf-btn">{t('nf.jobs')}</button>
          <a href="/verify" className="nf-btn">{t('nf.verify')}</a>
        </div>
        <p className="nf-by">KudiCircle by MercuReal Tech Solutions</p>
      </div>
    </main>
  )
}
