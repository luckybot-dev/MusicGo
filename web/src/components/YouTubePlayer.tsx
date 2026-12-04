import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from 'react'
import { shouldCalibratePlayer } from '../lib/playbackSync'
import { describeYouTubeError } from '../lib/youtubeRecovery'
import type { PlaybackStatus } from '../types/api'

export interface YTPlayerInstance {
  destroy(): void
  loadVideoById(videoId: string, startSeconds?: number): void
  cueVideoById(videoId: string, startSeconds?: number): void
  playVideo(): void
  pauseVideo(): void
  seekTo(seconds: number, allowSeekAhead: boolean): void
  setVolume(volume: number): void
  unMute(): void
  mute(): void
  isMuted(): boolean
  getCurrentTime(): number
  getPlayerState(): number
}

export interface YTNamespace {
  Player: new (
    el: HTMLElement | string,
    opts: {
      width?: string | number
      height?: string | number
      videoId: string
      playerVars?: Record<string, string | number>
      events?: {
        onReady?: (e: { target: YTPlayerInstance }) => void
        onStateChange?: (e: { data: number; target: YTPlayerInstance }) => void
        onError?: (e: { data: number }) => void
      }
    },
  ) => YTPlayerInstance
  PlayerState: {
    UNSTARTED: number
    ENDED: number
    PLAYING: number
    PAUSED: number
    BUFFERING: number
    CUED: number
  }
}

declare global {
  interface Window {
    YT?: YTNamespace
    onYouTubeIframeAPIReady?: () => void
  }
}

let ytApiPromise: Promise<YTNamespace> | null = null

export const YT_IFRAME_API_TIMEOUT_MS = 12_000

export function ensureYouTubeIframeApi(timeoutMs = YT_IFRAME_API_TIMEOUT_MS): Promise<YTNamespace> {
  if (typeof window === 'undefined') {
    return Promise.reject(new Error('No window environment'))
  }
  if (window.YT?.Player) {
    return Promise.resolve(window.YT)
  }
  if (ytApiPromise) {
    return ytApiPromise
  }

  ytApiPromise = new Promise<YTNamespace>((resolve, reject) => {
    let settled = false
    const script = document.querySelector<HTMLScriptElement>(
      'script[src="https://www.youtube.com/iframe_api"]',
    )
    let createdScript: HTMLScriptElement | null = null

    const prevCallback = window.onYouTubeIframeAPIReady
    const cleanupTimer = () => {
      window.clearTimeout(timer)
    }

    const timer = window.setTimeout(() => {
      if (settled) return
      settled = true
      ytApiPromise = null
      ;(createdScript ?? script)?.remove()
      reject(new Error('加载官方 YouTube IFrame API 超时（12 秒），请检查网络连接或访问环境'))
    }, timeoutMs)

    window.onYouTubeIframeAPIReady = () => {
      prevCallback?.()
      if (settled) return
      settled = true
      cleanupTimer()
      if (window.YT?.Player) {
        resolve(window.YT)
      } else {
        ytApiPromise = null
        reject(new Error('YouTube IFrame API 未能正确初始化'))
      }
    }

    if (!script) {
      createdScript = document.createElement('script')
      createdScript.src = 'https://www.youtube.com/iframe_api'
      createdScript.async = true
      createdScript.onerror = () => {
        if (settled) return
        settled = true
        cleanupTimer()
        ytApiPromise = null
        createdScript?.remove()
        reject(new Error('无法加载官方 YouTube IFrame API 脚本'))
      }
      document.head.appendChild(createdScript)
    }
  })

  return ytApiPromise
}

export { describeYouTubeError }

export interface YouTubePlayerHandle {
  unlockAndPlay: () => void
  unlockAudio: () => void
  getCurrentTime: () => number | null
}

interface YouTubePlayerProps {
  entryId: string
  videoId: string
  status: PlaybackStatus
  getExpectedPositionSec: () => number
  volume: number
  audioUnlocked: boolean
  onAudioUnlocked: () => void
  onAutoplayBlockedChange: (blocked: boolean) => void
  onErrorReport: (entryId: string, code: number | null, message: string) => void
  onPlaybackHealthy?: (entryId: string, videoId: string) => void
  onReadyWhilePaused?: (entryId: string) => void
  onEnded: (entryId: string) => void
  minWidth?: number
  minHeight?: number
}

export const YouTubePlayer = forwardRef<YouTubePlayerHandle, YouTubePlayerProps>(
  function YouTubePlayer(
    {
      entryId,
      videoId,
      status,
      getExpectedPositionSec,
      volume,
      audioUnlocked,
      onAudioUnlocked,
      onAutoplayBlockedChange,
      onErrorReport,
      onPlaybackHealthy,
      onReadyWhilePaused,
      onEnded,
      minWidth = 480,
      minHeight = 270,
    },
    ref,
  ) {
    const wrapRef = useRef<HTMLDivElement | null>(null)
    const hostRef = useRef<HTMLDivElement | null>(null)
    const playerRef = useRef<YTPlayerInstance | null>(null)
    const readyRef = useRef(false)
    const erroredRef = useRef(false)
    const visibleRef = useRef(true)
    const lastSeekAtRef = useRef(0)
    const lastEntryKeyRef = useRef(`${entryId}:${videoId}`)
    const [isVisible, setIsVisible] = useState(true)

    const latestPropsRef = useRef({
      entryId,
      videoId,
      status,
      getExpectedPositionSec,
      volume,
      audioUnlocked,
      onAudioUnlocked,
      onAutoplayBlockedChange,
      onErrorReport,
      onPlaybackHealthy,
      onReadyWhilePaused,
      onEnded,
    })
    latestPropsRef.current = {
      entryId,
      videoId,
      status,
      getExpectedPositionSec,
      volume,
      audioUnlocked,
      onAudioUnlocked,
      onAutoplayBlockedChange,
      onErrorReport,
      onPlaybackHealthy,
      onReadyWhilePaused,
      onEnded,
    }

    useImperativeHandle(
      ref,
      () => ({
        unlockAndPlay() {
          const props = latestPropsRef.current
          props.onAudioUnlocked()
          props.onAutoplayBlockedChange(false)
          const player = playerRef.current
          if (!player || !readyRef.current) return
          try {
            player.unMute()
            player.setVolume(props.volume)
            const expected = props.getExpectedPositionSec()
            player.seekTo(expected, true)
            lastSeekAtRef.current = Date.now()
            if (props.status === 'playing') {
              player.playVideo()
            }
          } catch {
            // Ignore transient API errors before iframe ready
          }
        },
        unlockAudio() {
          const props = latestPropsRef.current
          props.onAudioUnlocked()
          props.onAutoplayBlockedChange(false)
          const player = playerRef.current
          if (!player || !readyRef.current) return
          try {
            player.unMute()
            player.setVolume(props.volume)
          } catch {
            // Ignore transient API errors
          }
        },
        getCurrentTime() {
          const player = playerRef.current
          if (!player || !readyRef.current) return null
          try {
            const t = player.getCurrentTime()
            return Number.isFinite(t) ? t : null
          } catch {
            return null
          }
        },
      }),
      [],
    )

    // Track actual visibility (only play when player is visible and meets minimum dimensions)
    useEffect(() => {
      const el = wrapRef.current
      if (!el) return

      let lastIntersecting = true
      const updateVis = (intersecting: boolean) => {
        lastIntersecting = intersecting
        const rect = el.getBoundingClientRect()
        const vis =
          intersecting &&
          document.visibilityState === 'visible' &&
          rect.width >= minWidth &&
          rect.height >= minHeight
        visibleRef.current = vis
        setIsVisible(vis)
      }

      const io = new IntersectionObserver(
        (entries) => {
          const first = entries[0]
          updateVis(first ? first.isIntersecting : true)
        },
        { threshold: 0.1 },
      )
      io.observe(el)

      const ro =
        typeof ResizeObserver !== 'undefined'
          ? new ResizeObserver(() => updateVis(lastIntersecting))
          : null
      ro?.observe(el)

      const onVisChange = () => updateVis(lastIntersecting)
      document.addEventListener('visibilitychange', onVisChange)
      window.addEventListener('resize', onVisChange)
      updateVis(true)

      return () => {
        io.disconnect()
        ro?.disconnect()
        document.removeEventListener('visibilitychange', onVisChange)
        window.removeEventListener('resize', onVisChange)
      }
    }, [minWidth, minHeight])

    // Initialize YT.Player once while mounted
    useEffect(() => {
      let cancelled = false
      const host = hostRef.current
      if (!host) return

      ensureYouTubeIframeApi()
        .then((YT) => {
          if (cancelled || !hostRef.current) return
          const props = latestPropsRef.current
          const startPos = Math.floor(props.getExpectedPositionSec())
          erroredRef.current = false
          lastEntryKeyRef.current = `${props.entryId}:${props.videoId}`

          const container = document.createElement('div')
          container.style.width = '100%'
          container.style.height = '100%'
          hostRef.current.replaceChildren(container)

          const player = new YT.Player(container, {
            width: '100%',
            height: '100%',
            videoId: props.videoId,
            playerVars: {
              autoplay: props.status === 'playing' && visibleRef.current ? 1 : 0,
              playsinline: 1,
              rel: 0,
              start: startPos,
              origin: window.location.origin,
            },
            events: {
              onReady: (ev) => {
                if (cancelled) return
                readyRef.current = true
                const p = ev.target
                const cur = latestPropsRef.current
                try {
                  p.setVolume(cur.volume)
                  if (cur.audioUnlocked) {
                    p.unMute()
                  }
                  const expected = cur.getExpectedPositionSec()
                  if (expected > 1) {
                    p.seekTo(expected, true)
                    lastSeekAtRef.current = Date.now()
                  }
                  if (cur.status === 'playing' && visibleRef.current) {
                    p.playVideo()
                    window.setTimeout(() => {
                      if (cancelled || !readyRef.current || erroredRef.current) return
                      try {
                        const st = p.getPlayerState()
                        if (
                          latestPropsRef.current.status === 'playing' &&
                          visibleRef.current &&
                          st !== YT.PlayerState.PLAYING &&
                          st !== YT.PlayerState.BUFFERING
                        ) {
                          latestPropsRef.current.onAutoplayBlockedChange(true)
                        } else if (st === YT.PlayerState.PLAYING && !p.isMuted()) {
                          latestPropsRef.current.onAudioUnlocked()
                          latestPropsRef.current.onAutoplayBlockedChange(false)
                        }
                      } catch {
                        // ignore
                      }
                    }, 900)
                  } else {
                    p.pauseVideo()
                    cur.onReadyWhilePaused?.(cur.entryId)
                  }
                } catch {
                  // ignore
                }
              },
              onStateChange: (ev) => {
                if (cancelled) return
                const cur = latestPropsRef.current
                if (ev.data === YT.PlayerState.PLAYING) {
                  erroredRef.current = false
                  cur.onPlaybackHealthy?.(cur.entryId, cur.videoId)
                  try {
                    if (!ev.target.isMuted()) {
                      cur.onAudioUnlocked()
                      cur.onAutoplayBlockedChange(false)
                    }
                  } catch {
                    // ignore
                  }
                } else if (ev.data === YT.PlayerState.ENDED) {
                  cur.onEnded(cur.entryId)
                }
              },
              onError: (ev) => {
                if (cancelled) return
                erroredRef.current = true
                const cur = latestPropsRef.current
                cur.onAutoplayBlockedChange(false)
                cur.onErrorReport(cur.entryId, ev.data, describeYouTubeError(ev.data))
              },
            },
          })
          playerRef.current = player
        })
        .catch((err) => {
          if (!cancelled) {
            erroredRef.current = true
            const cur = latestPropsRef.current
            cur.onAutoplayBlockedChange(false)
            cur.onErrorReport(
              cur.entryId,
              null,
              err instanceof Error ? err.message : 'YouTube 播放器加载失败',
            )
          }
        })

      return () => {
        cancelled = true
        readyRef.current = false
        if (playerRef.current) {
          try {
            playerRef.current.destroy()
          } catch {
            // ignore
          }
          playerRef.current = null
        }
      }
    }, [])

    // Handle track change
    useEffect(() => {
      const player = playerRef.current
      if (!player || !readyRef.current) return
      const entryKey = `${entryId}:${videoId}`
      if (lastEntryKeyRef.current === entryKey) return

      lastEntryKeyRef.current = entryKey
      erroredRef.current = false
      const expected = getExpectedPositionSec()
      try {
        if (status === 'playing' && isVisible) {
          player.loadVideoById(videoId, expected)
        } else {
          player.cueVideoById(videoId, expected)
        }
        lastSeekAtRef.current = Date.now()
      } catch {
        // ignore
      }
    }, [entryId, videoId, status, isVisible, getExpectedPositionSec])

    // Sync play/pause & visibility
    useEffect(() => {
      const player = playerRef.current
      if (!player || !readyRef.current || !window.YT?.PlayerState) return

      try {
        const ytState = player.getPlayerState()
        if (status === 'playing' && isVisible) {
          if (
            ytState !== window.YT.PlayerState.PLAYING &&
            ytState !== window.YT.PlayerState.BUFFERING
          ) {
            const expected = getExpectedPositionSec()
            const actual = player.getCurrentTime()
            if (Math.abs(actual - expected) >= 1.8) {
              player.seekTo(expected, true)
              lastSeekAtRef.current = Date.now()
            }
            player.playVideo()
          }
        } else if (ytState === window.YT.PlayerState.PLAYING || ytState === window.YT.PlayerState.BUFFERING) {
          player.pauseVideo()
        }
      } catch {
        // ignore
      }
    }, [status, isVisible, getExpectedPositionSec])

    // Sync volume
    useEffect(() => {
      const player = playerRef.current
      if (!player || !readyRef.current) return
      try {
        player.setVolume(volume)
      } catch {
        // ignore
      }
    }, [volume])

    // Periodic drift calibration
    useEffect(() => {
      const timer = window.setInterval(() => {
        const player = playerRef.current
        if (!player || !readyRef.current || !window.YT?.PlayerState) return
        if (!isVisible) return

        try {
          const expected = getExpectedPositionSec()
          const actual = player.getCurrentTime()
          const st = player.getPlayerState()
          if (
            status === 'playing' &&
            st === window.YT.PlayerState.PLAYING &&
            shouldCalibratePlayer({
              actualSec: actual,
              expectedSec: expected,
              thresholdSec: 2.0,
              lastCalibratedAtMs: lastSeekAtRef.current,
              nowMs: Date.now(),
              cooldownMs: 2500,
            })
          ) {
            player.seekTo(expected, true)
            lastSeekAtRef.current = Date.now()
          } else if (status === 'paused' && Math.abs(actual - expected) >= 1.5) {
            if (Date.now() - lastSeekAtRef.current >= 1500) {
              player.seekTo(expected, true)
              lastSeekAtRef.current = Date.now()
            }
          }
        } catch {
          // ignore
        }
      }, 1000)

      return () => window.clearInterval(timer)
    }, [status, isVisible, getExpectedPositionSec])

    return (
      <div ref={wrapRef} className="yt-frame-wrap" data-testid="youtube-player-wrap">
        <div ref={hostRef} className="yt-host" />
      </div>
    )
  },
)
