import { describe, expect, test } from 'bun:test'
import {
  bindMediaSessionHandlers,
  clearMediaSession,
  updateMediaSessionMetadata,
  updateMediaSessionPlaybackState,
  updateMediaSessionPosition,
  type MediaSessionLike,
} from './mediaSession'

class FakeMediaMetadata {
  title: string
  artist: string
  album?: string
  artwork?: Array<{ src: string }>
  constructor(init: { title: string; artist: string; album?: string; artwork?: Array<{ src: string }> }) {
    this.title = init.title
    this.artist = init.artist
    this.album = init.album
    this.artwork = init.artwork
  }
}

describe('mediaSession helpers', () => {
  test('sets metadata, playbackState, positionState, and handlers cleanly', () => {
    const actions = new Map<string, (() => void) | null>()
    let lastPos: { duration?: number; playbackRate?: number; position?: number } | undefined
    const session: MediaSessionLike = {
      metadata: null,
      playbackState: 'none',
      setActionHandler(action, fn) {
        actions.set(action, fn)
      },
      setPositionState(state) {
        lastPos = state
      },
    }
    const env = { mediaSession: session, MediaMetadataCtor: FakeMediaMetadata }

    expect(
      updateMediaSessionMetadata(
        {
          title: '春日影',
          artist: 'CRYCHIC',
          coverUrl: 'https://example.invalid/cover.jpg',
        },
        env,
      ),
    ).toBe(true)
    expect(session.metadata).toBeInstanceOf(FakeMediaMetadata)
    expect((session.metadata as FakeMediaMetadata).title).toBe('春日影')
    expect((session.metadata as FakeMediaMetadata).artist).toBe('CRYCHIC')
    expect((session.metadata as FakeMediaMetadata).artwork).toEqual([
      { src: 'https://example.invalid/cover.jpg' },
    ])

    expect(updateMediaSessionPlaybackState('playing', env)).toBe(true)
    expect(session.playbackState).toBe('playing')

    expect(updateMediaSessionPosition(215, 64.5, 1, env)).toBe(true)
    expect(lastPos).toEqual({ duration: 215, playbackRate: 1, position: 64.5 })

    // Clamps position to [0, duration] and ignores unknown duration
    expect(updateMediaSessionPosition(100, 150, 1, env)).toBe(true)
    expect(lastPos).toEqual({ duration: 100, playbackRate: 1, position: 100 })
    expect(updateMediaSessionPosition(null, 20, 1, env)).toBe(false)

    const onPlay = () => {}
    const onPause = () => {}
    bindMediaSessionHandlers({ onPlay, onPause, onNextTrack: null }, env)
    expect(actions.get('play')).toBe(onPlay)
    expect(actions.get('pause')).toBe(onPause)
    expect(actions.get('nexttrack')).toBeNull()

    clearMediaSession(env)
    expect(session.metadata).toBeNull()
    expect(session.playbackState).toBe('none')
    expect(actions.get('play')).toBeNull()
    expect(actions.get('pause')).toBeNull()
  })

  test('omits artwork when coverUrl is absent and handles missing mediaSession safely', () => {
    const session: MediaSessionLike = { metadata: null }
    const env = { mediaSession: session, MediaMetadataCtor: FakeMediaMetadata }
    expect(updateMediaSessionMetadata({ title: 'No Cover', artist: 'Artist' }, env)).toBe(true)
    expect((session.metadata as FakeMediaMetadata).artwork).toEqual([])

    expect(updateMediaSessionMetadata({ title: 'X', artist: 'Y' }, { mediaSession: null })).toBe(false)
    expect(updateMediaSessionPlaybackState('playing', { mediaSession: null })).toBe(false)
    expect(updateMediaSessionPosition(120, 10, 1, { mediaSession: null })).toBe(false)
  })
})
