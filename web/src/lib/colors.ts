export interface RgbColor {
  r: number
  g: number
  b: number
}

export interface BackdropPalette {
  top: string
  bottom: string
  fog: string
  accent: string
  tint: RgbColor
}

export function rgbToHsv(r: number, g: number, b: number): [number, number, number] {
  const rn = r / 255
  const gn = g / 255
  const bn = b / 255
  const max = Math.max(rn, gn, bn)
  const min = Math.min(rn, gn, bn)
  const v = max
  if (max === 0) return [0, 0, 0]
  const d = max - min
  const s = d / max
  let h = 0
  if (d !== 0) {
    if (max === rn) h = (((gn - bn) / d) % 6) * 60
    else if (max === gn) h = ((bn - rn) / d + 2) * 60
    else h = ((rn - gn) / d + 4) * 60
    if (h < 0) h += 360
  }
  return [h, s, v]
}

export function hsvToRgb(h: number, s: number, v: number): RgbColor {
  const c = v * s
  const x = c * (1 - Math.abs(((h / 60) % 2) - 1))
  const m = v - c
  let rn = 0
  let gn = 0
  let bn = 0
  if (h < 60) {
    rn = c
    gn = x
  } else if (h < 120) {
    rn = x
    gn = c
  } else if (h < 180) {
    gn = c
    bn = x
  } else if (h < 240) {
    gn = x
    bn = c
  } else if (h < 300) {
    rn = x
    bn = c
  } else {
    rn = c
    bn = x
  }
  return {
    r: Math.round((rn + m) * 255),
    g: Math.round((gn + m) * 255),
    b: Math.round((bn + m) * 255),
  }
}

export function toCssRgb(c: RgbColor): string {
  return `rgb(${c.r}, ${c.g}, ${c.b})`
}

/**
 * Extracts the most vivid representative color from RGBA pixel data.
 */
export function dominantColorFromPixels(pixels: Uint8ClampedArray): RgbColor {
  const buckets = 18
  const weights = new Float64Array(buckets)
  const sumR = new Float64Array(buckets)
  const sumG = new Float64Array(buckets)
  const sumB = new Float64Array(buckets)

  let grayR = 0
  let grayG = 0
  let grayB = 0
  let count = 0

  for (let i = 0; i < pixels.length; i += 4) {
    const a = pixels[i + 3]
    if (a < 32) continue
    const r = pixels[i]
    const g = pixels[i + 1]
    const b = pixels[i + 2]
    count++
    grayR += r
    grayG += g
    grayB += b

    const [h, s, v] = rgbToHsv(r, g, b)
    if (s < 0.15 || v < 0.15) continue
    const w = s * s * v
    const idx = Math.floor((h / 360) * buckets) % buckets
    weights[idx] += w
    sumR[idx] += r * w
    sumG[idx] += g * w
    sumB[idx] += b * w
  }

  let bestIdx = 0
  for (let i = 1; i < buckets; i++) {
    if (weights[i] > weights[bestIdx]) bestIdx = i
  }

  if (weights[bestIdx] < Math.max(0.1, count * 0.01)) {
    if (count === 0) return { r: 62, g: 78, b: 98 }
    return {
      r: Math.round(grayR / count),
      g: Math.round(grayG / count),
      b: Math.round(grayB / count),
    }
  }

  const w = weights[bestIdx]
  return {
    r: Math.round(sumR[bestIdx] / w),
    g: Math.round(sumG[bestIdx] / w),
    b: Math.round(sumB[bestIdx] / w),
  }
}

export function fallbackTintFromKey(key: string): RgbColor {
  let hash = 2166136261
  for (let i = 0; i < key.length; i++) {
    hash ^= key.charCodeAt(i)
    hash = Math.imul(hash, 16777619)
  }
  const hue = (hash >>> 0) % 360
  return hsvToRgb(hue, 0.42, 0.55)
}

/**
 * Clamps extracted cover hue into deep, legibility-safe backdrop tones so white
 * lyrics and controls stay crisp regardless of how bright the cover art is.
 */
export function deriveBackdropPalette(tint: RgbColor): BackdropPalette {
  const [h, rawS] = rgbToHsv(tint.r, tint.g, tint.b)
  const s = rawS > 0.12 ? Math.min(Math.max(rawS * 1.25, 0.42), 0.68) : rawS
  const topRgb = hsvToRgb(h, s, 0.28)
  const bottomRgb = hsvToRgb(h, Math.min(s * 1.05, 0.72), 0.16)
  const fogRgb = hsvToRgb(h, s * 0.65, 0.54)
  const accentSrc = hsvToRgb(h, Math.min(s, 0.62), 0.78)
  const accentRgb: RgbColor = {
    r: Math.round(accentSrc.r * 0.6 + 255 * 0.4),
    g: Math.round(accentSrc.g * 0.6 + 255 * 0.4),
    b: Math.round(accentSrc.b * 0.6 + 255 * 0.4),
  }

  return {
    top: toCssRgb(topRgb),
    bottom: toCssRgb(bottomRgb),
    fog: toCssRgb(fogRgb),
    accent: toCssRgb(accentRgb),
    tint,
  }
}

export async function extractCoverTint(coverUrl: string, fallbackKey: string): Promise<RgbColor> {
  if (!coverUrl || typeof document === 'undefined') {
    return fallbackTintFromKey(fallbackKey)
  }

  return new Promise((resolve) => {
    const img = new Image()
    img.crossOrigin = 'anonymous'
    img.referrerPolicy = 'no-referrer'

    const timer = window.setTimeout(() => {
      resolve(fallbackTintFromKey(fallbackKey))
    }, 5000)

    img.onload = () => {
      window.clearTimeout(timer)
      try {
        const size = 24
        const canvas = document.createElement('canvas')
        canvas.width = size
        canvas.height = size
        const ctx = canvas.getContext('2d')
        if (!ctx) {
          resolve(fallbackTintFromKey(fallbackKey))
          return
        }
        ctx.drawImage(img, 0, 0, size, size)
        const data = ctx.getImageData(0, 0, size, size).data
        resolve(dominantColorFromPixels(data))
      } catch {
        // Cross-origin canvas taint fallback
        resolve(fallbackTintFromKey(fallbackKey))
      }
    }

    img.onerror = () => {
      window.clearTimeout(timer)
      resolve(fallbackTintFromKey(fallbackKey))
    }

    img.src = coverUrl
  })
}
