import { forwardRef, useCallback, useEffect, useImperativeHandle, useRef } from 'react'
import { Music } from 'lucide-react'
import { MusicGoApiError } from '../lib/apiClient'
import {
  bindMediaSessionHandlers,
  clearMediaSession,
  updateMediaSessionMetadata,
  updateMediaSessionPlaybackState,
  updateMediaSessionPosition,
} from '../lib/mediaSession'
import { shouldCalibratePlayer } from '../lib/playbackSync'
import type { PlaybackStatus, Track } from '../types/api'

export interface AudioPlayerHandle {
  /** Starts sound at the room's position. Call it from a click, so the browser allows it. */
  unlockAndPlay: () => void
}

/** How often an entry's audio is tried before giving up. */
const MAX_TRIES = 3

interface AudioPlayerProps {
  entryId: string
  track: Track
  status: PlaybackStatus
  volume: number
  getExpectedPositionSec: () => number
  /** Asks the server for an address of the entry's audio; it works for this entry only. */
  getStreamUrl: (entryId: string, signal: AbortSignal) => Promise<string>
  onAutoplayBlockedChange: (blocked: boolean) => void
  /** The audio couldn't be played, after a few tries. */
  onError: (entryId: string, cause: unknown) => void
  onEnded: (entryId: string) => void
  onMediaPlay?: () => void
  onMediaPause?: () => void
  onMediaNextTrack?: () => void
}

/** Plays tracks whose audio comes from the server (mygo-music plugins), in step with the room. */
export const AudioPlayer = forwardRef<AudioPlayerHandle, AudioPlayerProps>(
  function AudioPlayer(props, ref) {
    const { entryId, track, status, volume, onMediaPlay, onMediaPause, onMediaNextTrack } = props
    const audioRef = useRef<HTMLAudioElement | null>(null)
    const propsRef = useRef(props)
    propsRef.current = props
    const calibratedAtRef = useRef(0)

    const align = useCallback(() => {
      const audio = audioRef.current
      if (!audio || audio.readyState < HTMLMediaElement.HAVE_METADATA) return
      const expected = propsRef.current.getExpectedPositionSec()
      const end = Number.isFinite(audio.duration) ? audio.duration : expected
      audio.currentTime = Math.min(expected, end)
      calibratedAtRef.current = Date.now()
    }, [])

    const play = useCallback(() => {
      const audio = audioRef.current
      if (!audio || !audio.currentSrc || propsRef.current.status !== 'playing') return
      audio.play().then(
        () => propsRef.current.onAutoplayBlockedChange(false),
        (err: unknown) => {
          if (err instanceof DOMException && err.name === 'NotAllowedError') {
            propsRef.current.onAutoplayBlockedChange(true)
          }
        },
      )
    }, [])

    useImperativeHandle(
      ref,
      () => ({
        unlockAndPlay: () => {
          align()
          play()
        },
      }),
      [align, play],
    )

    // Load each entry's audio, and again with a new address if it stops working.
    useEffect(() => {
      const audio = audioRef.current
      if (!audio) return
      const ctrl = new AbortController()
      let tries = 0
      let timer: number | undefined

      const failed = (cause: unknown) => {
        if (ctrl.signal.aborted) return
        // A request the server refuses will be refused again.
        const refused =
          cause instanceof MusicGoApiError && cause.status >= 400 && cause.status < 500 && cause.status !== 429
        if (refused || tries >= MAX_TRIES) propsRef.current.onError(entryId, cause)
        else timer = window.setTimeout(() => void load(), tries * 1000)
      }
      const load = async () => {
        tries++
        try {
          const url = await propsRef.current.getStreamUrl(entryId, ctrl.signal)
          if (ctrl.signal.aborted) return
          audio.src = url
          audio.load()
        } catch (err) {
          failed(err)
        }
      }
      const onMetadata = () => {
        align()
        play()
      }
      const onError = () => failed(audio.error)
      const onEnded = () => propsRef.current.onEnded(entryId)

      audio.addEventListener('loadedmetadata', onMetadata)
      audio.addEventListener('error', onError)
      audio.addEventListener('ended', onEnded)
      void load()
      return () => {
        ctrl.abort()
        window.clearTimeout(timer)
        audio.removeEventListener('loadedmetadata', onMetadata)
        audio.removeEventListener('error', onError)
        audio.removeEventListener('ended', onEnded)
        audio.pause()
        audio.removeAttribute('src')
        audio.load()
      }
    }, [entryId, align, play])

    useEffect(() => {
      if (status === 'playing') {
        align()
        play()
      } else {
        audioRef.current?.pause()
        align()
        propsRef.current.onAutoplayBlockedChange(false)
      }
    }, [status, align, play])

    useEffect(() => {
      if (audioRef.current) audioRef.current.volume = Math.min(1, Math.max(0, volume / 100))
    }, [volume])

    // Sync lock-screen / OS media controls via Media Session API without altering playback sync.
    useEffect(() => {
      updateMediaSessionMetadata({
        title: track.title,
        artist: track.artist,
        coverUrl: track.cover_url,
      })
    }, [track.title, track.artist, track.cover_url])

    useEffect(() => {
      updateMediaSessionPlaybackState(status)
    }, [status])

    useEffect(() => {
      bindMediaSessionHandlers({
        onPlay: onMediaPlay ?? null,
        onPause: onMediaPause ?? null,
        onNextTrack: onMediaNextTrack ?? null,
      })
    }, [onMediaPlay, onMediaPause, onMediaNextTrack])

    useEffect(() => {
      const audio = audioRef.current
      if (!audio) return
      const syncPos = () => {
        if (!Number.isFinite(audio.duration) || audio.duration <= 0) return
        updateMediaSessionPosition(audio.duration, audio.currentTime, audio.playbackRate || 1)
      }
      audio.addEventListener('loadedmetadata', syncPos)
      audio.addEventListener('play', syncPos)
      audio.addEventListener('pause', syncPos)
      audio.addEventListener('seeked', syncPos)
      return () => {
        audio.removeEventListener('loadedmetadata', syncPos)
        audio.removeEventListener('play', syncPos)
        audio.removeEventListener('pause', syncPos)
        audio.removeEventListener('seeked', syncPos)
      }
    }, [])

    useEffect(() => {
      return () => {
        clearMediaSession()
      }
    }, [])

    // Follow seeks in the room, and correct drift.
    useEffect(() => {
      const timer = window.setInterval(() => {
        const audio = audioRef.current
        if (!audio || audio.seeking || audio.ended || audio.readyState < HTMLMediaElement.HAVE_METADATA) return
        const drifted = shouldCalibratePlayer({
          actualSec: audio.currentTime,
          expectedSec: propsRef.current.getExpectedPositionSec(),
          lastCalibratedAtMs: calibratedAtRef.current,
          nowMs: Date.now(),
        })
        if (drifted) align()
      }, 500)
      return () => window.clearInterval(timer)
    }, [align])

    return (
      <div className="cover-frame" data-testid="audio-player-wrap">
        {track.cover_url ? (
          <img className="cover-img" src={track.cover_url} alt={track.title} referrerPolicy="no-referrer" />
        ) : (
          <div className="cover-placeholder">
            <Music size={42} />
            <span>无封面图片</span>
          </div>
        )}
        <audio ref={audioRef} preload="auto" data-testid="room-audio" />
      </div>
    )
  },
)
