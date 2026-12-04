import type { PlaybackStatus } from '../types/api'

export interface MediaSessionTrackInput {
  title: string
  artist: string
  coverUrl?: string | null
}

export interface MediaSessionHandlers {
  onPlay?: (() => void) | null
  onPause?: (() => void) | null
  onNextTrack?: (() => void) | null
}

export interface MediaSessionLike {
  metadata: unknown
  playbackState?: 'none' | 'paused' | 'playing'
  setActionHandler?: (action: string, handler: (() => void) | null) => void
  setPositionState?: (state?: {
    duration?: number
    playbackRate?: number
    position?: number
  }) => void
}

export interface MediaSessionEnv {
  mediaSession?: MediaSessionLike | null
  MediaMetadataCtor?: new (init: {
    title: string
    artist: string
    album?: string
    artwork?: Array<{ src: string }>
  }) => unknown
}

function resolveEnv(env?: MediaSessionEnv): {
  session: MediaSessionLike | null
  MediaMetadataCtor: MediaSessionEnv['MediaMetadataCtor']
} {
  if (env) {
    return {
      session: env.mediaSession ?? null,
      MediaMetadataCtor: env.MediaMetadataCtor,
    }
  }
  const session =
    typeof navigator !== 'undefined' && 'mediaSession' in navigator
      ? (navigator.mediaSession as unknown as MediaSessionLike)
      : null
  const MediaMetadataCtor =
    typeof globalThis !== 'undefined' && 'MediaMetadata' in globalThis
      ? (globalThis.MediaMetadata as unknown as MediaSessionEnv['MediaMetadataCtor'])
      : undefined
  return { session, MediaMetadataCtor }
}

export function updateMediaSessionMetadata(
  track: MediaSessionTrackInput | null,
  env?: MediaSessionEnv,
): boolean {
  const { session, MediaMetadataCtor } = resolveEnv(env)
  if (!session) return false
  try {
    if (!track) {
      session.metadata = null
      return true
    }
    const artwork = track.coverUrl ? [{ src: track.coverUrl }] : []
    const init = {
      title: track.title,
      artist: track.artist || '',
      album: '',
      artwork,
    }
    session.metadata = MediaMetadataCtor ? new MediaMetadataCtor(init) : init
    return true
  } catch {
    return false
  }
}

export function updateMediaSessionPlaybackState(
  status: PlaybackStatus,
  env?: MediaSessionEnv,
): boolean {
  const { session } = resolveEnv(env)
  if (!session) return false
  try {
    session.playbackState =
      status === 'playing' ? 'playing' : status === 'paused' ? 'paused' : 'none'
    return true
  } catch {
    return false
  }
}

export function updateMediaSessionPosition(
  durationSec: number | null,
  positionSec: number,
  playbackRate = 1,
  env?: MediaSessionEnv,
): boolean {
  const { session } = resolveEnv(env)
  if (!session?.setPositionState) return false
  try {
    if (
      durationSec === null ||
      !Number.isFinite(durationSec) ||
      durationSec <= 0 ||
      !Number.isFinite(positionSec)
    ) {
      return false
    }
    const clampedPos = Math.min(durationSec, Math.max(0, positionSec))
    session.setPositionState({
      duration: durationSec,
      playbackRate,
      position: clampedPos,
    })
    return true
  } catch {
    return false
  }
}

export function bindMediaSessionHandlers(
  handlers: MediaSessionHandlers,
  env?: MediaSessionEnv,
): void {
  const { session } = resolveEnv(env)
  if (!session?.setActionHandler) return
  const pairs: Array<[string, (() => void) | null]> = [
    ['play', handlers.onPlay ?? null],
    ['pause', handlers.onPause ?? null],
    ['nexttrack', handlers.onNextTrack ?? null],
  ]
  for (const [action, fn] of pairs) {
    try {
      session.setActionHandler(action, fn)
    } catch {
      // Ignore unsupported media session actions in older browsers
    }
  }
}

export function clearMediaSession(env?: MediaSessionEnv): void {
  const { session } = resolveEnv(env)
  if (!session) return
  try {
    session.metadata = null
    session.playbackState = 'none'
  } catch {
    // ignore
  }
  bindMediaSessionHandlers({ onPlay: null, onPause: null, onNextTrack: null }, env)
}
