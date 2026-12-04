import { useEffect, useRef } from 'react'
import { deriveBackdropPalette, type RgbColor } from '../lib/colors'

interface FogBackdropProps {
  tint: RgbColor
  playing: boolean
  reducedMotion: boolean
}

const CANVAS_W = 240
const CANVAS_H = 135
const FRAME_INTERVAL_MS = 65 // ~15fps keeps CPU/GPU overhead negligible

interface DustSpeck {
  x: number
  y: number
  speed: number
  phase: number
  radius: number
}

const SPECKS: DustSpeck[] = Array.from({ length: 18 }, (_, i) => ({
  x: ((i * 73 + 19) % 100) / 100,
  y: ((i * 41 + 37) % 100) / 100,
  speed: 0.012 + (i % 5) * 0.005,
  phase: i * 1.37,
  radius: 0.6 + (i % 3) * 0.3,
}))

export function FogBackdrop({ tint, playing, reducedMotion }: FogBackdropProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  const palette = deriveBackdropPalette(tint)

  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return
    const ctx = canvas.getContext('2d')
    if (!ctx) return

    let rafId = 0
    let lastDraw = 0
    let drift = 0

    const drawFrame = (timeSec: number) => {
      const grad = ctx.createLinearGradient(0, 0, 0, CANVAS_H)
      grad.addColorStop(0, palette.top)
      grad.addColorStop(1, palette.bottom)
      ctx.fillStyle = grad
      ctx.fillRect(0, 0, CANVAS_W, CANVAS_H)

      // Three soft billowing fog clouds using cover-derived hue
      const clouds = [
        {
          cx: CANVAS_W * (0.36 + 0.1 * Math.sin(timeSec * 0.14)),
          cy: CANVAS_H * (0.42 + 0.08 * Math.cos(timeSec * 0.11)),
          r: CANVAS_W * 0.44,
          alpha: 0.34,
        },
        {
          cx: CANVAS_W * (0.68 + 0.12 * Math.cos(timeSec * 0.12)),
          cy: CANVAS_H * (0.52 + 0.09 * Math.sin(timeSec * 0.16)),
          r: CANVAS_W * 0.4,
          alpha: 0.28,
        },
        {
          cx: CANVAS_W * (0.5 + 0.08 * Math.sin(timeSec * 0.09 + 1.8)),
          cy: CANVAS_H * (0.28 + 0.06 * Math.cos(timeSec * 0.13)),
          r: CANVAS_W * 0.36,
          alpha: 0.22,
        },
      ]

      for (const cloud of clouds) {
        const rg = ctx.createRadialGradient(cloud.cx, cloud.cy, 0, cloud.cx, cloud.cy, cloud.r)
        const rgbMatch = palette.fog.match(/\d+/g)
        const [r, g, b] = rgbMatch ? rgbMatch : ['100', '120', '145']
        rg.addColorStop(0, `rgba(${r}, ${g}, ${b}, ${cloud.alpha})`)
        rg.addColorStop(1, `rgba(${r}, ${g}, ${b}, 0)`)
        ctx.fillStyle = rg
        ctx.fillRect(0, 0, CANVAS_W, CANVAS_H)
      }

      // Faint rising dust specks (static when reducedMotion is enabled)
      if (!reducedMotion) {
        for (const s of SPECKS) {
          const yPos = ((s.y - timeSec * s.speed) % 1 + 1) % 1
          const glint = 0.15 + 0.25 * (0.5 + 0.5 * Math.sin(timeSec * 1.4 + s.phase))
          ctx.fillStyle = `rgba(235, 242, 255, ${glint.toFixed(3)})`
          ctx.beginPath()
          ctx.arc(s.x * CANVAS_W, yPos * CANVAS_H, s.radius, 0, Math.PI * 2)
          ctx.fill()
        }
      }
    }

    drawFrame(drift)

    if (reducedMotion || !playing) {
      return
    }

    const tick = (now: number) => {
      if (document.visibilityState === 'visible' && now - lastDraw >= FRAME_INTERVAL_MS) {
        const dt = lastDraw === 0 ? 0.05 : Math.min(0.2, (now - lastDraw) / 1000)
        drift += dt
        lastDraw = now
        drawFrame(drift)
      }
      rafId = window.requestAnimationFrame(tick)
    }

    rafId = window.requestAnimationFrame(tick)
    return () => {
      window.cancelAnimationFrame(rafId)
    }
  }, [palette.top, palette.bottom, palette.fog, playing, reducedMotion])

  return (
    <div className="backdrop-layer" aria-hidden="true">
      <canvas ref={canvasRef} className="backdrop-canvas" width={CANVAS_W} height={CANVAS_H} />
      <div className="backdrop-vignette" />
    </div>
  )
}
