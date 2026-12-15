export type LayoutMode = 'desktop' | 'tablet-portrait' | 'phone-landscape' | 'phone-portrait'

export type MobileTabId = 'now' | 'lyrics' | 'queue' | 'request' | 'library' | 'room'

/**
 * Classifies viewport dimensions into one of four layout modes.
 * Keep thresholds aligned with media queries in src/styles/app.css.
 */
export function classifyLayoutMode(width: number, height: number): LayoutMode {
  if (width >= 1024 && height > 540) {
    return 'desktop'
  }
  if (height <= 540 && width >= 560) {
    return 'phone-landscape'
  }
  if (width >= 768) {
    return 'tablet-portrait'
  }
  return 'phone-portrait'
}

export function isCompactLayout(mode: LayoutMode): boolean {
  return mode !== 'desktop'
}

/**
 * Returns the minimum YouTube IFrame dimensions allowed for playback visibility.
 * Desktop preserves 480x270; mobile/tablet uses YouTube's official 200x200 minimum.
 */
export function getYouTubeMinDimensions(mode: LayoutMode): { minWidth: number; minHeight: number } {
  if (mode === 'desktop') {
    return { minWidth: 480, minHeight: 270 }
  }
  return { minWidth: 200, minHeight: 200 }
}

export interface VolumeSupportEnv {
  createAudio?: () => { volume: number }
  userAgent?: string
  platform?: string
  maxTouchPoints?: number
}

/**
 * Detects whether programmatic HTMLMediaElement.volume adjustment actually works
 * in the current browser. Returns false on iOS/iPadOS WebKit and any browser
 * where audio.volume is read-only (hardware volume buttons only).
 */
export function detectWebVolumeSupport(env?: VolumeSupportEnv): boolean {
  const ua =
    env?.userAgent ?? (typeof navigator !== 'undefined' ? navigator.userAgent : '')
  const platform =
    env?.platform ?? (typeof navigator !== 'undefined' ? navigator.platform : '')
  const maxTouchPoints =
    env?.maxTouchPoints ?? (typeof navigator !== 'undefined' ? navigator.maxTouchPoints : 0)

  // iOS and iPadOS browsers (Safari, Feishu WebView, Chrome on iOS) ignore HTMLMediaElement.volume.
  if (/iPhone|iPad|iPod/i.test(ua)) {
    return false
  }
  if (platform === 'MacIntel' && maxTouchPoints > 1) {
    return false
  }

  const createAudio =
    env?.createAudio ??
    (typeof document !== 'undefined' ? () => document.createElement('audio') : undefined)
  if (!createAudio) {
    return true
  }

  try {
    const audio = createAudio()
    audio.volume = 0.5
    return Math.abs(audio.volume - 0.5) < 0.05
  } catch {
    return false
  }
}

/**
 * Detects whether a mobile software keyboard is likely open based on
 * visualViewport height shrinking while a text/form field is focused.
 */
export function isVirtualKeyboardOpen(
  layoutHeight: number,
  visualHeight: number,
  hasFocusedInput: boolean,
): boolean {
  if (!hasFocusedInput) return false
  if (!Number.isFinite(layoutHeight) || !Number.isFinite(visualHeight)) return false
  if (layoutHeight <= 0 || visualHeight <= 0) return false
  return layoutHeight - visualHeight >= 120
}

export function isEditableElement(el: Element | null): boolean {
  if (!el) return false
  const tag = el.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
    return true
  }
  return Boolean((el as HTMLElement).isContentEditable)
}
