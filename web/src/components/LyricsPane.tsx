import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { RefreshCw, RotateCcw, Search, SlidersHorizontal, X } from 'lucide-react'
import { MusicGoApiError } from '../lib/apiClient'
import {
  computeWordProgress,
  convertServerLyrics,
  findActiveLyricIndex,
  formatLyricsSourceLabel,
  getLyricsErrorRetryPolicy,
  LYRICS_UNAVAILABLE_RETRY_DELAYS_MS,
  parseLyrics,
  searchLrclibManual,
  type LrclibRecord,
} from '../lib/lyrics'
import { formatTime } from '../lib/playbackSync'
import type { ServerLyricsResponse, Track } from '../types/api'

interface LyricsPaneProps {
  roomId: string | null
  entryId: string | null
  track: Track | null
  positionSec: number
  playing: boolean
  getExpectedPositionSec?: () => number
  canSeek: boolean
  seekDisabledReason?: string
  idle: boolean
  reducedMotion: boolean
  compact?: boolean
  onFetchLyrics: (entryId: string, signal: AbortSignal) => Promise<ServerLyricsResponse>
  onSeek: (positionSec: number) => void
}

const OFFSET_STORAGE_KEY = 'musicgo.lyric_offsets.v1'
const OVERRIDE_STORAGE_KEY = 'musicgo.lyric_overrides.v1'
const MAX_CACHE_SIZE = 24

// In-memory cache only for definitive server responses (found / none).
// Never cache `unavailable` so tab switches or retries immediately re-query.
const serverLyricsCache = new Map<string, ServerLyricsResponse>()

function cacheServerLyrics(key: string, res: ServerLyricsResponse): void {
  if (res.status !== 'found' && res.status !== 'none') return
  if (serverLyricsCache.has(key)) {
    serverLyricsCache.delete(key)
  }
  serverLyricsCache.set(key, res)
  if (serverLyricsCache.size > MAX_CACHE_SIZE) {
    const oldest = serverLyricsCache.keys().next().value
    if (oldest) serverLyricsCache.delete(oldest)
  }
}

function loadTrackMap<T>(storageKey: string): Record<string, T> {
  try {
    const raw = window.localStorage.getItem(storageKey)
    return raw ? (JSON.parse(raw) as Record<string, T>) : {}
  } catch {
    return {}
  }
}

function saveTrackValue<T>(storageKey: string, trackKey: string, val: T): void {
  try {
    const map = loadTrackMap<T>(storageKey)
    map[trackKey] = val
    window.localStorage.setItem(storageKey, JSON.stringify(map))
  } catch {
    // Ignore storage quota errors
  }
}

function removeTrackValue(storageKey: string, trackKey: string): void {
  try {
    const map = loadTrackMap<unknown>(storageKey)
    if (trackKey in map) {
      delete map[trackKey]
      window.localStorage.setItem(storageKey, JSON.stringify(map))
    }
  } catch {
    // Ignore storage quota errors
  }
}

type FetchPhase =
  | { kind: 'idle' }
  | { kind: 'loading'; key: string }
  | { kind: 'override'; key: string; record: LrclibRecord }
  | { kind: 'server'; key: string; response: ServerLyricsResponse }
  | { kind: 'error'; key: string; message: string; retryable: boolean; retryAfterMs?: number }

export function LyricsPane({
  roomId,
  entryId,
  track,
  positionSec,
  playing,
  getExpectedPositionSec,
  canSeek,
  seekDisabledReason,
  idle,
  reducedMotion,
  compact = false,
  onFetchLyrics,
  onSeek,
}: LyricsPaneProps) {
  const trackKey = track ? `${track.source}:${track.source_id}` : ''
  const trackTitle = track?.title ?? ''
  const trackArtist = track?.artist ?? ''
  const fetchKey = roomId && entryId ? `${roomId}:${entryId}` : ''

  const [phase, setPhase] = useState<FetchPhase>({ kind: 'idle' })
  const [retryNonce, setRetryNonce] = useState(0)
  const [autoRetryCount, setAutoRetryCount] = useState(0)
  const [nextAutoRetrySec, setNextAutoRetrySec] = useState<number | null>(null)

  const [userOffsetSec, setUserOffsetSec] = useState(0)
  const [offsetOpen, setOffsetOpen] = useState(false)
  const [manualOpen, setManualOpen] = useState(false)
  const [manualQuery, setManualQuery] = useState('')
  const [manualResults, setManualResults] = useState<LrclibRecord[]>([])
  const [manualSearching, setManualSearching] = useState(false)
  const [manualError, setManualError] = useState<string | null>(null)

  const [precisePosSec, setPrecisePosSec] = useState(positionSec)

  const scrollRef = useRef<HTMLDivElement | null>(null)
  const activeElRef = useRef<HTMLButtonElement | null>(null)
  const lastManualScrollAtRef = useRef(0)
  const lastAutoIndexRef = useRef(-2)

  // Reset per-track UI state when the active track changes
  useEffect(() => {
    if (!trackKey) {
      setUserOffsetSec(0)
      setOffsetOpen(false)
      setManualOpen(false)
      setManualResults([])
      setManualError(null)
      setAutoRetryCount(0)
      setNextAutoRetrySec(null)
      lastAutoIndexRef.current = -2
      return
    }
    const offsets = loadTrackMap<number>(OFFSET_STORAGE_KEY)
    setUserOffsetSec(offsets[trackKey] ?? 0)
    setOffsetOpen(false)
    setManualOpen(false)
    setManualResults([])
    setManualError(null)
    setManualQuery(`${trackTitle} ${trackArtist}`.trim())
    setAutoRetryCount(0)
    setNextAutoRetrySec(null)
    lastAutoIndexRef.current = -2
  }, [trackKey, entryId, trackTitle, trackArtist])

  // Fetch lyrics from server (or apply manual local override)
  useEffect(() => {
    if (!fetchKey || !entryId || !trackKey) {
      setPhase({ kind: 'idle' })
      return
    }

    const overrides = loadTrackMap<LrclibRecord>(OVERRIDE_STORAGE_KEY)
    if (overrides[trackKey]) {
      setPhase({ kind: 'override', key: fetchKey, record: overrides[trackKey] })
      return
    }

    const cached = serverLyricsCache.get(fetchKey)
    if (cached) {
      setPhase({ kind: 'server', key: fetchKey, response: cached })
      return
    }

    const ctrl = new AbortController()
    setPhase({ kind: 'loading', key: fetchKey })

    onFetchLyrics(entryId, ctrl.signal)
      .then((res) => {
        if (ctrl.signal.aborted) return
        cacheServerLyrics(fetchKey, res)
        setPhase({ kind: 'server', key: fetchKey, response: res })
      })
      .catch((err) => {
        if (ctrl.signal.aborted || (err as Error).name === 'AbortError') return
        if (err instanceof MusicGoApiError && (err.status === 404 || err.code === 'not_found')) {
          // Entry likely already advanced while lyrics request was in flight
          setPhase({
            kind: 'server',
            key: fetchKey,
            response: { entry_id: entryId, status: 'none', source: '', lines: [] },
          })
          return
        }
        const policy = getLyricsErrorRetryPolicy(err)
        setPhase({
          kind: 'error',
          key: fetchKey,
          message: err instanceof Error ? err.message : '歌词请求失败',
          retryable: policy.retryable,
          retryAfterMs: policy.retryAfterMs,
        })
      })

    return () => ctrl.abort()
  }, [fetchKey, entryId, trackKey, retryNonce, onFetchLyrics])

  const isCurrentPhase =
    phase.kind === 'idle' ? !fetchKey : phase.key === fetchKey

  const isUnavailable =
    isCurrentPhase &&
    ((phase.kind === 'server' && phase.response.status === 'unavailable') ||
      (phase.kind === 'error' && phase.retryable))

  const retryAfterMs =
    isCurrentPhase && phase.kind === 'error' ? phase.retryAfterMs : undefined

  // Bounded automatic retry for `unavailable` / transient failures (respecting 429 retry_after_seconds)
  useEffect(() => {
    if (!isUnavailable || !fetchKey) {
      setNextAutoRetrySec(null)
      return
    }
    if (autoRetryCount >= LYRICS_UNAVAILABLE_RETRY_DELAYS_MS.length) {
      setNextAutoRetrySec(null)
      return
    }
    const baseDelayMs = LYRICS_UNAVAILABLE_RETRY_DELAYS_MS[autoRetryCount]
    const delayMs = retryAfterMs ? Math.max(baseDelayMs, retryAfterMs) : baseDelayMs
    setNextAutoRetrySec(Math.round(delayMs / 1000))
    const timer = window.setTimeout(() => {
      setAutoRetryCount((c) => c + 1)
      setRetryNonce((n) => n + 1)
    }, delayMs)
    return () => window.clearTimeout(timer)
  }, [isUnavailable, fetchKey, autoRetryCount, retryAfterMs])

  const triggerManualRetry = useCallback(() => {
    if (!fetchKey) return
    serverLyricsCache.delete(fetchKey)
    setAutoRetryCount(0)
    setNextAutoRetrySec(null)
    setRetryNonce((n) => n + 1)
  }, [fetchKey])

  const isFetching =
    Boolean(fetchKey) &&
    (!isCurrentPhase || phase.kind === 'loading')

  const parsed = useMemo(() => {
    if (!isCurrentPhase) {
      return { mode: 'none' as const, lines: [], plainLines: [], lrcOffsetSec: 0 }
    }
    if (phase.kind === 'override') {
      return parseLyrics(phase.record.syncedLyrics, phase.record.plainLyrics)
    }
    if (phase.kind === 'server') {
      return convertServerLyrics(phase.response)
    }
    return { mode: 'none' as const, lines: [], plainLines: [], lrcOffsetSec: 0 }
  }, [isCurrentPhase, phase])

  const hasTimedWords = useMemo(
    () => parsed.mode === 'synced' && parsed.lines.some((line) => Boolean(line.timed && line.words?.length)),
    [parsed],
  )

  // Keep local precise clock synced when positionSec changes (seek / pause / scrub)
  useEffect(() => {
    setPrecisePosSec(positionSec)
  }, [positionSec])

  // Smooth ~25fps local timer ONLY when word-timed lyrics are visible & actively playing
  useEffect(() => {
    if (!playing || !hasTimedWords || reducedMotion || manualOpen || !getExpectedPositionSec) {
      return
    }
    const tick = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      setPrecisePosSec(getExpectedPositionSec())
    }
    tick()
    const id = window.setInterval(tick, 40)
    return () => window.clearInterval(id)
  }, [playing, hasTimedWords, reducedMotion, manualOpen, getExpectedPositionSec])

  const displayPosSec =
    playing && hasTimedWords && !reducedMotion && !manualOpen ? precisePosSec : positionSec
  const totalOffsetSec = parsed.lrcOffsetSec + userOffsetSec
  const effectiveMs = (displayPosSec + totalOffsetSec) * 1000

  const activeIndex = useMemo(() => {
    if (parsed.mode !== 'synced') return -1
    return findActiveLyricIndex(parsed.lines, displayPosSec, totalOffsetSec)
  }, [parsed, displayPosSec, totalOffsetSec])

  // Smoothly keep the active line near 1/3 height of the scroll container
  useEffect(() => {
    if (parsed.mode !== 'synced' || activeIndex === lastAutoIndexRef.current) {
      return
    }
    if (Date.now() - lastManualScrollAtRef.current < 4000) {
      return
    }
    const container = scrollRef.current
    const activeEl = activeElRef.current
    if (!container) return

    lastAutoIndexRef.current = activeIndex
    if (!activeEl || activeIndex < 0) {
      container.scrollTo({ top: 0, behavior: reducedMotion ? 'auto' : 'smooth' })
      return
    }

    const containerRect = container.getBoundingClientRect()
    const itemRect = activeEl.getBoundingClientRect()
    const currentOffset = itemRect.top - containerRect.top + container.scrollTop
    const targetTop = Math.max(0, currentOffset - container.clientHeight * 0.3)

    container.scrollTo({
      top: targetTop,
      behavior: reducedMotion ? 'auto' : 'smooth',
    })
  }, [activeIndex, parsed.mode, reducedMotion])

  // Allow closing overlays / manual search via Escape
  useEffect(() => {
    if (!manualOpen && !offsetOpen) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        if (manualOpen) setManualOpen(false)
        if (offsetOpen) setOffsetOpen(false)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [manualOpen, offsetOpen])

  const adjustOffset = (delta: number) => {
    const next = Math.round((userOffsetSec + delta) * 10) / 10
    setUserOffsetSec(next)
    if (trackKey) {
      saveTrackValue(OFFSET_STORAGE_KEY, trackKey, next)
    }
  }

  const resetOffset = () => {
    setUserOffsetSec(0)
    if (trackKey) {
      saveTrackValue(OFFSET_STORAGE_KEY, trackKey, 0)
    }
  }

  const handleManualSearch = async (e: FormEvent) => {
    e.preventDefault()
    if (!manualQuery.trim()) return
    setManualSearching(true)
    setManualError(null)
    try {
      const results = await searchLrclibManual(manualQuery)
      setManualResults(results.slice(0, 12))
    } catch (err) {
      setManualError(err instanceof Error ? err.message : '搜索失败')
    } finally {
      setManualSearching(false)
    }
  }

  const selectCandidate = (cand: LrclibRecord) => {
    if (trackKey) {
      saveTrackValue(OVERRIDE_STORAGE_KEY, trackKey, cand)
    }
    if (fetchKey) {
      setPhase({ kind: 'override', key: fetchKey, record: cand })
    }
    setManualOpen(false)
    lastAutoIndexRef.current = -2
  }

  const clearManualOverride = () => {
    if (!trackKey || !fetchKey) return
    removeTrackValue(OVERRIDE_STORAGE_KEY, trackKey)
    setAutoRetryCount(0)
    setRetryNonce((n) => n + 1)
  }

  if (!track) {
    return (
      <div className="lyrics-pane">
        <div className="empty-state">当前房间空闲，去「点歌」添加曲目后即可查看同步歌词。</div>
      </div>
    )
  }

  const sourceLabel =
    isCurrentPhase && phase.kind === 'override'
      ? '手动匹配（LRCLIB）'
      : isCurrentPhase && phase.kind === 'server' && phase.response.status === 'found'
        ? formatLyricsSourceLabel(phase.response.source)
        : ''

  const nonRetryableError =
    isCurrentPhase && phase.kind === 'error' && !phase.retryable ? phase.message : null

  return (
    <div className="lyrics-pane">
      {manualOpen ? (
        <div className="pane-scroll">
          <div className="section-block">
            <div className="field-row" style={{ justifyContent: 'space-between' }}>
              <h3 className="section-heading">从 LRCLIB 手动搜索歌词</h3>
              <button type="button" className="mini-btn" onClick={() => setManualOpen(false)}>
                返回歌词
              </button>
            </div>
            <form className="field-row lyrics-manual-form" onSubmit={handleManualSearch}>
              <input
                className="text-input"
                type="text"
                enterKeyHint="search"
                value={manualQuery}
                onChange={(e) => setManualQuery(e.target.value)}
                placeholder="输入歌名或歌手搜索歌词"
                aria-label="搜索歌词"
              />
              <button className="secondary-btn" type="submit" disabled={manualSearching}>
                <Search size={14} />
                <span>{manualSearching ? '搜索中' : '搜索'}</span>
              </button>
            </form>
            {manualError && (
              <div className="inline-notice" role="alert">
                <strong>搜索失败</strong>
                <span>{manualError}</span>
              </div>
            )}
          </div>

          {manualResults.length > 0 && (
            <div className="list-surface">
              {manualResults.map((cand) => (
                <div key={cand.id} className="list-row">
                  <div className="row-main">
                    <div className="row-title">{cand.trackName}</div>
                    <div className="row-sub">
                      {cand.artistName} · <span className="tnum">{formatTime(cand.duration)}</span> ·{' '}
                      {cand.syncedLyrics ? '逐行时间轴' : '纯文本'}
                    </div>
                  </div>
                  <div className="row-actions">
                    <button
                      type="button"
                      className="secondary-btn"
                      onClick={() => selectCandidate(cand)}
                    >
                      使用此歌词
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      ) : (
        <div
          ref={scrollRef}
          className="lyrics-scroll"
          onWheel={() => {
            lastManualScrollAtRef.current = Date.now()
          }}
          onTouchMove={() => {
            lastManualScrollAtRef.current = Date.now()
          }}
        >
          {isFetching && <div className="empty-state">正在获取歌词…</div>}

          {!isFetching && isUnavailable && (
            <div className="empty-state" data-testid="lyrics-unavailable-state" data-track-key={trackKey}>
              <div>
                {phase.kind === 'error'
                  ? `歌词暂时无法获取（${phase.message}）。`
                  : '歌词源暂时不可用，请稍后重试。'}
                {nextAutoRetrySec !== null && `将在 ${nextAutoRetrySec} 秒后自动重试。`}
              </div>
              <div className="field-row" style={{ marginTop: '0.85rem' }}>
                <button
                  type="button"
                  className="secondary-btn"
                  data-testid="lyrics-retry-btn"
                  onClick={triggerManualRetry}
                >
                  <RefreshCw size={14} />
                  <span>立即重试</span>
                </button>
                <button type="button" className="secondary-btn" onClick={() => setManualOpen(true)}>
                  <Search size={14} />
                  <span>手动搜索歌词</span>
                </button>
              </div>
            </div>
          )}

          {!isFetching && nonRetryableError && (
            <div className="empty-state">
              <div>{nonRetryableError}</div>
              <div style={{ marginTop: '0.85rem' }}>
                <button type="button" className="secondary-btn" onClick={() => setManualOpen(true)}>
                  <Search size={14} />
                  <span>手动搜索歌词</span>
                </button>
              </div>
            </div>
          )}

          {!isFetching && !isUnavailable && !nonRetryableError && parsed.mode === 'none' && (
            <div className="empty-state" data-testid="no-lyrics-state" data-track-key={trackKey}>
              <div>没有歌词（未找到与当前曲目匹配的记录）。</div>
              <div style={{ marginTop: '0.85rem' }}>
                <button type="button" className="secondary-btn" onClick={() => setManualOpen(true)}>
                  <Search size={14} />
                  <span>手动搜索歌词</span>
                </button>
              </div>
            </div>
          )}

          {!isFetching && parsed.mode === 'plain' && (
            <div>
              <div className="row-sub" style={{ marginBottom: '0.75rem' }}>
                仅找到纯文本歌词（无时间轴）
              </div>
              {parsed.plainLines.map((line, idx) => (
                <div key={idx} className="lyric-line lyric-line--plain">
                  {line}
                </div>
              ))}
            </div>
          )}

          {!isFetching &&
            parsed.mode === 'synced' &&
            parsed.lines.map((line, idx) => {
              const isActive = idx === activeIndex
              const showTimedWords = isActive && Boolean(line.timed && line.words && line.words.length > 0)
              const targetSeekSec = Math.max(0, line.timeSec - totalOffsetSec)
              return (
                <button
                  key={`${line.timeSec}-${idx}`}
                  ref={isActive ? activeElRef : undefined}
                  type="button"
                  disabled={!canSeek}
                  title={canSeek ? `跳转到 ${formatTime(targetSeekSec)}` : seekDisabledReason}
                  onClick={() => {
                    if (canSeek) {
                      lastManualScrollAtRef.current = 0
                      onSeek(targetSeekSec)
                    }
                  }}
                  className={[
                    'lyric-line',
                    isActive ? 'lyric-line--active' : '',
                    canSeek ? 'lyric-line--interactive' : '',
                  ]
                    .filter(Boolean)
                    .join(' ')}
                >
                  {showTimedWords && line.words ? (
                    <span className="lyric-words" data-testid="lyric-active-words" data-timed="true">
                      {line.words.map((word, wi) => {
                        const lit = computeWordProgress(word, effectiveMs, reducedMotion)
                        const alpha = (0.38 + 0.62 * lit).toFixed(3)
                        return (
                          <span
                            key={wi}
                            className="lyric-word"
                            data-lit={lit >= 0.5 ? 'true' : 'false'}
                            style={{ color: `rgba(255, 255, 255, ${alpha})` }}
                          >
                            {word.text}
                          </span>
                        )
                      })}
                    </span>
                  ) : (
                    <span>{line.text}</span>
                  )}
                  {line.translation && (
                    <span
                      className={`lyric-translation ${isActive ? 'lyric-translation--active' : ''}`}
                      data-testid="lyric-translation"
                    >
                      {line.translation}
                    </span>
                  )}
                </button>
              )
            })}
        </div>
      )}

      {compact && offsetOpen && !manualOpen && (
        <div
          className="lyrics-offset-sheet"
          role="dialog"
          aria-label="歌词偏移调整"
          data-testid="lyrics-offset-sheet"
        >
          <div className="lyrics-offset-sheet-head">
            <span className="lyrics-offset-sheet-title">
              歌词偏移{' '}
              <span className="tnum" style={{ color: 'var(--ink)' }}>
                {userOffsetSec >= 0 ? `+${userOffsetSec.toFixed(1)}s` : `${userOffsetSec.toFixed(1)}s`}
              </span>
            </span>
            <button
              type="button"
              className="icon-btn"
              aria-label="关闭偏移调整"
              onClick={() => setOffsetOpen(false)}
            >
              <X size={16} />
            </button>
          </div>
          <div className="lyrics-offset-sheet-actions">
            <button type="button" className="mini-btn" onClick={() => adjustOffset(-0.5)}>
              -0.5s
            </button>
            <button type="button" className="mini-btn" onClick={() => adjustOffset(-0.1)}>
              -0.1s
            </button>
            {userOffsetSec !== 0 && (
              <button type="button" className="mini-btn" onClick={resetOffset} aria-label="重置时间偏移">
                <RotateCcw size={14} />
              </button>
            )}
            <button type="button" className="mini-btn" onClick={() => adjustOffset(0.1)}>
              +0.1s
            </button>
            <button type="button" className="mini-btn" onClick={() => adjustOffset(0.5)}>
              +0.5s
            </button>
          </div>
        </div>
      )}

      <div className={`lyrics-tools ${idle && !manualOpen && !compact ? 'lyrics-tools--idle' : ''}`}>
        {compact ? (
          <div className="offset-group">
            <button
              type="button"
              className="mini-btn lyrics-offset-trigger"
              aria-expanded={offsetOpen}
              onClick={() => {
                if (manualOpen) setManualOpen(false)
                setOffsetOpen((v) => !v)
              }}
            >
              <SlidersHorizontal size={13} />
              <span className="tnum">
                偏移 {userOffsetSec >= 0 ? `+${userOffsetSec.toFixed(1)}s` : `${userOffsetSec.toFixed(1)}s`}
              </span>
            </button>
          </div>
        ) : (
          <div className="offset-group">
            <span>歌词偏移</span>
            <button type="button" className="mini-btn" onClick={() => adjustOffset(-0.5)}>
              -0.5s
            </button>
            <button type="button" className="mini-btn" onClick={() => adjustOffset(-0.1)}>
              -0.1s
            </button>
            <span className="tnum" style={{ minWidth: '3.5rem', textAlign: 'center', color: 'var(--ink)' }}>
              {userOffsetSec >= 0 ? `+${userOffsetSec.toFixed(1)}s` : `${userOffsetSec.toFixed(1)}s`}
            </span>
            <button type="button" className="mini-btn" onClick={() => adjustOffset(0.1)}>
              +0.1s
            </button>
            <button type="button" className="mini-btn" onClick={() => adjustOffset(0.5)}>
              +0.5s
            </button>
            {userOffsetSec !== 0 && (
              <button type="button" className="mini-btn" onClick={resetOffset} title="重置时间偏移">
                <RotateCcw size={12} />
              </button>
            )}
          </div>
        )}
        <div className="lyrics-tools-right">
          {sourceLabel && (
            <span className="lyrics-source-note" data-testid="lyrics-source-label">
              {sourceLabel}
            </span>
          )}
          {isCurrentPhase && phase.kind === 'override' && (
            <button type="button" className="mini-btn" onClick={clearManualOverride}>
              恢复服务端
            </button>
          )}
          <button
            type="button"
            className="mini-btn"
            onClick={() => {
              setOffsetOpen(false)
              setManualOpen((v) => !v)
            }}
          >
            {manualOpen ? '关闭搜索' : '手动搜词'}
          </button>
        </div>
      </div>
    </div>
  )
}
