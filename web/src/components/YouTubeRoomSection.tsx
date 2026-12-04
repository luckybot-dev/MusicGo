import { useEffect, useRef, useState } from 'react'
import { Activity, LogIn } from 'lucide-react'
import { ensureYouTubeIframeApi, type YTPlayerInstance } from './YouTubePlayer'
import { YouTubeEnvNoticeList } from './YouTubeRecoveryCard'
import {
  describeYouTubeError,
  YOUTUBE_DIAGNOSTIC_VIDEO_ID,
  type YouTubeEnvHints,
  type YouTubeObservedStatus,
} from '../lib/youtubeRecovery'

interface YouTubeRoomSectionProps {
  activeYouTubeVideoId: string | null
  observedStatus: YouTubeObservedStatus
  envHints: YouTubeEnvHints
  onObservedStatusChange: (status: YouTubeObservedStatus) => void
  onOpenYouTubeLogin: (videoId?: string | null) => void
}

export function YouTubeRoomSection({
  activeYouTubeVideoId,
  observedStatus,
  envHints,
  onObservedStatusChange,
  onOpenYouTubeLogin,
}: YouTubeRoomSectionProps) {
  const [probing, setProbing] = useState(false)
  const [probeNonce, setProbeNonce] = useState(0)
  const probeHostRef = useRef<HTMLDivElement | null>(null)
  const probeTargetVideoRef = useRef<string>(YOUTUBE_DIAGNOSTIC_VIDEO_ID)
  const latestOnChangeRef = useRef(onObservedStatusChange)
  latestOnChangeRef.current = onObservedStatusChange

  useEffect(() => {
    if (!probing) return
    let cancelled = false
    let player: YTPlayerInstance | null = null
    const videoId = probeTargetVideoRef.current

    const cleanupPlayer = () => {
      if (player) {
        try {
          player.destroy()
        } catch {
          // ignore
        }
        player = null
      }
    }

    const timeoutId = window.setTimeout(() => {
      if (cancelled) return
      cancelled = true
      cleanupPlayer()
      latestOnChangeRef.current({
        kind: 'blocked',
        code: null,
        videoId,
        checkedAtMs: Date.now(),
        message: '检测超时，YouTube 播放器未开始播放（请检查登录状态或网络环境）',
      })
      setProbing(false)
    }, 12_000)

    ensureYouTubeIframeApi()
      .then((YT) => {
        if (cancelled || !probeHostRef.current) return
        const container = document.createElement('div')
        container.style.width = '100%'
        container.style.height = '100%'
        probeHostRef.current.replaceChildren(container)

        player = new YT.Player(container, {
          width: '100%',
          height: '100%',
          videoId,
          playerVars: {
            autoplay: 1,
            mute: 1,
            playsinline: 1,
            rel: 0,
            origin: window.location.origin,
          },
          events: {
            onReady: (ev) => {
              if (cancelled) return
              try {
                ev.target.mute()
                ev.target.playVideo()
              } catch {
                // ignore
              }
            },
            onStateChange: (ev) => {
              if (cancelled) return
              if (ev.data === YT.PlayerState.PLAYING) {
                cancelled = true
                window.clearTimeout(timeoutId)
                cleanupPlayer()
                latestOnChangeRef.current({
                  kind: 'playable',
                  videoId,
                  checkedAtMs: Date.now(),
                  message: `官方内嵌播放器测试通过（视频 ${videoId} 可正常播放）`,
                })
                setProbing(false)
              }
            },
            onError: (ev) => {
              if (cancelled) return
              cancelled = true
              window.clearTimeout(timeoutId)
              cleanupPlayer()
              latestOnChangeRef.current({
                kind: 'blocked',
                code: ev.data,
                videoId,
                checkedAtMs: Date.now(),
                message: describeYouTubeError(ev.data),
              })
              setProbing(false)
            },
          },
        })
      })
      .catch((err) => {
        if (cancelled) return
        cancelled = true
        window.clearTimeout(timeoutId)
        latestOnChangeRef.current({
          kind: 'blocked',
          code: null,
          videoId,
          checkedAtMs: Date.now(),
          message: err instanceof Error ? err.message : '无法加载官方 YouTube IFrame API',
        })
        setProbing(false)
      })

    return () => {
      cancelled = true
      window.clearTimeout(timeoutId)
      cleanupPlayer()
    }
  }, [probing, probeNonce])

  const statusMeta = probing
    ? { dot: 'status-dot--warn', label: '正在检测播放能力…' }
    : observedStatus.kind === 'playable'
      ? { dot: 'status-dot--ok', label: '当前可正常播放' }
      : observedStatus.kind === 'blocked'
        ? {
            dot: 'status-dot--err',
            label:
              typeof observedStatus.code === 'number'
                ? `播放受限（错误码 ${observedStatus.code}）`
                : '播放受限或未就绪',
          }
        : { dot: '', label: '尚未检测' }

  return (
    <div className="section-block" data-testid="room-youtube-section">
      <div className="field-row" style={{ justifyContent: 'space-between' }}>
        <h3 className="section-heading">YouTube 播放</h3>
        <span className="conn-status row-sub">
          <span className={`status-dot ${statusMeta.dot}`} />
          <span data-testid="room-youtube-status">{statusMeta.label}</span>
        </span>
      </div>

      <div className="list-surface yt-room-surface">
        <div className="list-row list-row--stackable">
          <div className="row-main">
            <div className="row-title yt-room-summary">
              {probing
                ? `正在使用官方播放器实测（${probeTargetVideoRef.current}）`
                : observedStatus.message || '房间空闲或未触发播放时，可提前登录 YouTube 或测试当前浏览器能否播放。'}
            </div>
            <div className="row-sub">
              {activeYouTubeVideoId
                ? `当前曲目视频 ID：${activeYouTubeVideoId}`
                : `空闲测试曲目：官方示例视频 ${YOUTUBE_DIAGNOSTIC_VIDEO_ID}`}
            </div>
          </div>

          <div className="row-actions">
            <button
              type="button"
              className="secondary-btn"
              data-testid="room-yt-login-btn"
              onClick={() => onOpenYouTubeLogin(activeYouTubeVideoId)}
            >
              <LogIn size={14} />
              <span>登录 YouTube</span>
            </button>
            <button
              type="button"
              className="primary-btn"
              data-testid="room-yt-check-btn"
              disabled={probing}
              onClick={() => {
                probeTargetVideoRef.current = activeYouTubeVideoId || YOUTUBE_DIAGNOSTIC_VIDEO_ID
                setProbeNonce((n) => n + 1)
                setProbing(true)
              }}
            >
              <Activity size={14} />
              <span>{probing ? '检测中…' : '检测能否播放'}</span>
            </button>
          </div>
        </div>

        {probing && (
          <div className="yt-probe-stage">
            <div ref={probeHostRef} className="yt-frame-wrap yt-frame-wrap--probe" data-testid="room-yt-probe-wrap" />
          </div>
        )}

        <div className="yt-room-notes">
          <YouTubeEnvNoticeList envHints={envHints} />
        </div>
      </div>
    </div>
  )
}
