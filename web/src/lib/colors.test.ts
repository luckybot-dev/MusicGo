import { describe, expect, test } from 'bun:test'
import { deriveBackdropPalette, dominantColorFromPixels, rgbToHsv } from './colors'

describe('colors', () => {
  test('dominantColorFromPixels selects dominant vivid color over gray pixels', () => {
    // 4x1 image: 2 gray pixels, 2 vivid blue pixels
    const pixels = new Uint8ClampedArray([
      120, 120, 120, 255,
      100, 100, 100, 255,
      30, 110, 240, 255,
      34, 114, 244, 255,
    ])
    const tint = dominantColorFromPixels(pixels)
    expect(tint.b).toBeGreaterThan(tint.r)
    expect(tint.b).toBeGreaterThan(180)
  })

  test('deriveBackdropPalette clamps bright white covers down for legible dark backdrop', () => {
    const palette = deriveBackdropPalette({ r: 255, g: 245, b: 240 })
    const topMatch = palette.top.match(/\d+/g)!.map(Number)
    const [, , v] = rgbToHsv(topMatch[0], topMatch[1], topMatch[2])
    expect(v).toBeLessThanOrEqual(0.32)
  })
})
