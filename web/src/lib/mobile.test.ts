import { describe, expect, test } from 'bun:test'
import {
  classifyLayoutMode,
  detectWebVolumeSupport,
  getYouTubeMinDimensions,
  isCompactLayout,
  isVirtualKeyboardOpen,
} from './mobile'

describe('mobile layout & capability helpers', () => {
  test('classifies target viewports accurately into desktop, tablet, phone landscape, and phone portrait', () => {
    expect(classifyLayoutMode(1920, 1080)).toBe('desktop')
    expect(classifyLayoutMode(1440, 900)).toBe('desktop')
    expect(classifyLayoutMode(1024, 768)).toBe('desktop')
    expect(classifyLayoutMode(820, 1180)).toBe('tablet-portrait')
    expect(classifyLayoutMode(768, 1024)).toBe('tablet-portrait')
    expect(classifyLayoutMode(844, 390)).toBe('phone-landscape')
    expect(classifyLayoutMode(640, 360)).toBe('phone-landscape')
    expect(classifyLayoutMode(390, 844)).toBe('phone-portrait')
    expect(classifyLayoutMode(360, 640)).toBe('phone-portrait')

    expect(isCompactLayout('desktop')).toBe(false)
    expect(isCompactLayout('tablet-portrait')).toBe(true)
    expect(isCompactLayout('phone-landscape')).toBe(true)
    expect(isCompactLayout('phone-portrait')).toBe(true)
  })

  test('returns 480x270 YouTube minimum on desktop and 200x200 on mobile/tablet', () => {
    expect(getYouTubeMinDimensions('desktop')).toEqual({ minWidth: 480, minHeight: 270 })
    expect(getYouTubeMinDimensions('tablet-portrait')).toEqual({ minWidth: 200, minHeight: 200 })
    expect(getYouTubeMinDimensions('phone-landscape')).toEqual({ minWidth: 200, minHeight: 200 })
    expect(getYouTubeMinDimensions('phone-portrait')).toEqual({ minWidth: 200, minHeight: 200 })
  })

  test('detectWebVolumeSupport returns false on iOS/iPadOS and read-only audio.volume browsers', () => {
    expect(
      detectWebVolumeSupport({
        userAgent:
          'Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148',
        createAudio: () => ({ volume: 1 }),
      }),
    ).toBe(false)

    // iPadOS Safari reports MacIntel with multi-touch points
    expect(
      detectWebVolumeSupport({
        userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15',
        platform: 'MacIntel',
        maxTouchPoints: 5,
        createAudio: () => ({ volume: 1 }),
      }),
    ).toBe(false)

    // Read-only volume property on any mobile WebView
    expect(
      detectWebVolumeSupport({
        userAgent: 'Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36',
        createAudio: () => {
          const fake = {}
          Object.defineProperty(fake, 'volume', {
            get: () => 1,
            set: () => {},
          })
          return fake as { volume: number }
        },
      }),
    ).toBe(false)

    // Writable volume property on desktop or supporting mobile browser
    expect(
      detectWebVolumeSupport({
        userAgent: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130.0.0.0',
        platform: 'Linux x86_64',
        maxTouchPoints: 0,
        createAudio: () => ({ volume: 1 }),
      }),
    ).toBe(true)
  })

  test('isVirtualKeyboardOpen triggers only when input is focused and visual viewport shrinks >= 120px', () => {
    expect(isVirtualKeyboardOpen(844, 520, true)).toBe(true)
    expect(isVirtualKeyboardOpen(844, 520, false)).toBe(false)
    expect(isVirtualKeyboardOpen(844, 780, true)).toBe(false)
    expect(isVirtualKeyboardOpen(640, 340, true)).toBe(true)
  })
})
