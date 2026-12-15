import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Disc3,
  FastForward,
  FileText,
  Heart,
  ListMusic,
  Maximize2,
  Minimize2,
  Music,
  Pause,
  Play,
  Search,
  Settings2,
  SkipForward,
  Volume2,
  VolumeX,
  X,
} from 'lucide-react'
import { EntryPrompt } from './components/EntryPrompt'
import { ExternalMusicMenu } from './components/ExternalMusicMenu'
import { FogBackdrop } from './components/FogBackdrop'
import { LibraryPane } from './components/LibraryPane'
import { LyricsPane } from './components/LyricsPane'
import { QueuePane } from './components/QueuePane'
import { RequestPane } from './components/RequestPane'
import { RoomPane } from './components/RoomPane'
import { AudioPlayer, type AudioPlayerHandle } from './components/AudioPlayer'
import { YouTubePlayer, type YouTubePlayerHandle } from './components/YouTubePlayer'
import { YouTubeRecoveryCard } from './components/YouTubeRecoveryCard'
import {
  formatApiErrorMessage,
  loadOrJoinRoomSnapshot,
  MusicGoApiClient,
  MusicGoApiError,
} from './lib/apiClient'
import { deriveBackdropPalette, extractCoverTint, type RgbColor } from './lib/colors'
import {
  clearStoredCredentials,
  consumeBrowserUrlCredentials,
  saveStoredCredentials,
} from './lib/credentials'
import {
  classifyLayoutMode,
  detectWebVolumeSupport,
  getYouTubeMinDimensions,
  isCompactLayout,
  isEditableElement,
  isVirtualKeyboardOpen,
  type LayoutMode,
  type MobileTabId,
} from './lib/mobile'
import {
  canControlPlayback,
  canDirectSkip,
  canVoteSkip,
  type ActorContext,
} from './lib/permissions'
import { computeClockOffsetMs, estimatePlaybackPosition, formatTime } from './lib/playbackSync'
import {
  applySnapshot,
  applyWsEvent,
  calcResyncRetryMs,
  getPendingQueue,
  INITIAL_ROOM_STATE,
  resolveCurrentEntry,
  type RoomStoreState,
} from './lib/roomState'
import {
  beginRecoveryRetry,
  buildAlternativeSearchQuery,
  buildYouTubeLoginUrl,
  decidePlayPauseAction,
  formatCountdownSec,
  formatYouTubeSkipNotice,
  getYouTubeEnvHints,
  hasRecentYouTubePlayback,
  isAutoReportYouTubeError,
  isRecoverableYouTubeError,
  isRecoveryDeadlineDue,
  markRecoveryLoginClicked,
  markRecoveryTimeoutReported,
  recordRecentYouTubePlayback,
  SKIP_NOTICE_TTL_MS,
  startYouTubeRecovery,
  touchRecoveryActivity,
  type YouTubeObservedStatus,
  type YouTubeRecoveryState,
} from './lib/youtubeRecovery'
import {
  getPreferredSearchSourceId,
  loadExternalSearchSources,
  saveExternalSearchSources,
  setPreferredSearchSourceId,
  trackFavKey,
} from './lib/externalLinks'
import { RoomWsClient, type WsConnectionStatus } from './lib/wsClient'
import type {
  ExternalSearchSource,
  MeResponse,
  RoomSettings,
  SourceInfo,
  Track,
} from './types/api'

type TabId = 'lyrics' | 'queue' | 'request' | 'library' | 'room'

const TABS: Array<{ id: TabId; label: string }> = [
  { id: 'lyrics', label: '歌词' },
  { id: 'queue', label: '队列' },
  { id: 'request', label: '点歌' },
  { id: 'library', label: '收藏' },
  { id: 'room', label: '房间' },
]

const MOBILE_TABS: Array<{ id: MobileTabId; label: string }> = [
  { id: 'now', label: '播放' },
  { id: 'lyrics', label: '歌词' },
  { id: 'queue', label: '队列' },
  { id: 'request', label: '点歌' },
  { id: 'library', label: '收藏' },
  { id: 'room', label: '房间' },
]

// Used until the server answers, and with older servers that have no source list.
// For servers too old to list their sources.
const DEFAULT_SOURCES: SourceInfo[] = [
  { id: 'youtube', name: 'YouTube' },
  { id: 'fake', name: '测试音源' },
]

const VOLUME_STORAGE_KEY = 'musicgo.local_volume.v1'

function loadLocalVolume(): number {
  try {
    const raw = window.localStorage.getItem(VOLUME_STORAGE_KEY)
    const num = raw ? Number(raw) : 80
    return Number.isFinite(num) ? Math.min(100, Math.max(0, num)) : 80
  } catch {
    return 80
  }
}

export function App() {
  const initialCreds = useMemo(() => consumeBrowserUrlCredentials(), [])

  const [token, setToken] = useState<string | undefined>(initialCreds.token)
  const [roomId, setRoomId] = useState<string | undefined>(initialCreds.roomId)
  const [bootstrapNonce, setBootstrapNonce] = useState(0)
  const inviteCodeRef = useRef<string | undefined>(initialCreds.inviteCode)
  const [authError, setAuthError] = useState<string | null>(null)

  const [me, setMe] = useState<MeResponse | null>(null)
  const [roomState, setRoomState] = useState<RoomStoreState>(INITIAL_ROOM_STATE)
  const [resyncNonce, setResyncNonce] = useState(0)
  const [wsStatus, setWsStatus] = useState<WsConnectionStatus>('connecting')
  const [clockOffsetMs, setClockOffsetMs] = useState(0)

  const [activeTab, setActiveTab] = useState<TabId>('lyrics')
  const [mobileTab, setMobileTab] = useState<MobileTabId>('now')
  const [layoutMode, setLayoutMode] = useState<LayoutMode>(() =>
    typeof window !== 'undefined'
      ? classifyLayoutMode(window.innerWidth, window.innerHeight)
      : 'desktop',
  )
  const [keyboardOpen, setKeyboardOpen] = useState(false)
  const webVolumeSupported = useMemo(() => detectWebVolumeSupport(), [])
  const [positionSec, setPositionSec] = useState(0)
  const [scrubPreview, setScrubPreview] = useState<number | null>(null)
  const [volume, setVolume] = useState<number>(loadLocalVolume)

  const [tint, setTint] = useState<RgbColor>({ r: 62, g: 82, b: 108 })
  const [reducedMotion, setReducedMotion] = useState(false)
  const [isFullscreen, setIsFullscreen] = useState(false)
  const [isIdle, setIsIdle] = useState(false)

  const [audioUnlocked, setAudioUnlocked] = useState(false)
  const [autoplayBlocked, setAutoplayBlocked] = useState(false)
  const [favoritedKeys, setFavoritedKeys] = useState<Set<string>>(() => new Set())
  const [libraryRefreshKey, setLibraryRefreshKey] = useState(0)
  const [searchSources, setSearchSourcesState] = useState<ExternalSearchSource[]>(
    loadExternalSearchSources,
  )
  const [preferredSourceId, setPreferredSourceIdState] = useState<string>(() =>
    getPreferredSearchSourceId(searchSources),
  )
  const [playerErrorByEntry, setPlayerErrorByEntry] = useState<{ entryId: string; message: string } | null>(null)
  const [ytRecovery, setYtRecovery] = useState<YouTubeRecoveryState | null>(null)
  const [ytRetryGeneration, setYtRetryGeneration] = useState(0)
  const [recoveryNowMs, setRecoveryNowMs] = useState(() => Date.now())
  const [reportUnplayableBusy, setReportUnplayableBusy] = useState(false)
  const [skipNotice, setSkipNotice] = useState<{ entryId: string; message: string; expiresAtMs: number } | null>(null)
  const [ytObservedStatus, setYtObservedStatus] = useState<YouTubeObservedStatus>({ kind: 'untested' })
  const [hasRecentYouTubeSuccess, setHasRecentYouTubeSuccess] = useState<boolean>(() =>
    hasRecentYouTubePlayback(),
  )
  const [ipBannerDismissed, setIpBannerDismissed] = useState(false)
  const [sources, setSources] = useState<SourceInfo[]>([])
  const [serverSourceUrl, setServerSourceUrl] = useState<string | null>(null)
  const [requestPrefill, setRequestPrefill] = useState<{
    nonce: number
    source: 'youtube' | 'fake'
    query: string
  } | null>(null)
  const [controlError, setControlError] = useState<string | null>(null)
  const [queueError, setQueueError] = useState<string | null>(null)
  const [busyEntryId, setBusyEntryId] = useState<string | null>(null)

  const ytRef = useRef<YouTubePlayerHandle | null>(null)
  const audioRef = useRef<AudioPlayerHandle | null>(null)
  const wsClientRef = useRef<RoomWsClient | null>(null)
  const requestInputRef = useRef<HTMLInputElement | null>(null)
  const clockOffsetRef = useRef(0)
  clockOffsetRef.current = clockOffsetMs
  const roomStateRef = useRef(roomState)
  roomStateRef.current = roomState
  const ytRecoveryRef = useRef<YouTubeRecoveryState | null>(null)
  ytRecoveryRef.current = ytRecovery
  const allowSnapshotResetRef = useRef(false)
  const reportedUnplayableRef = useRef<Set<string>>(new Set())
  const reportedCompletedRef = useRef<Set<string>>(new Set())
  const envHints = useMemo(() => getYouTubeEnvHints(), [])

  const api = useMemo(() => (token ? new MusicGoApiClient(token) : null), [token])

  const invalidateSession = useCallback((message: string, preserveKickNotice = false) => {
    wsClientRef.current?.disconnect()
    clearStoredCredentials()
    setToken(undefined)
    setMe(null)
    setRoomState(INITIAL_ROOM_STATE)
    setAuthError((prev) => (preserveKickNotice && prev === '你已被移出房间' ? prev : message))
  }, [])

  const selectPanelTab = useCallback((tab: TabId) => {
    setActiveTab(tab)
    setMobileTab(tab)
  }, [])

  const handleChangePreferredSource = useCallback((sourceId: string) => {
    setPreferredSourceIdState(sourceId)
    setPreferredSearchSourceId(sourceId)
  }, [])

  const handleUpdateSearchSources = useCallback(
    (nextSources: ExternalSearchSource[], nextPreferredId?: string) => {
      setSearchSourcesState(nextSources)
      saveExternalSearchSources(nextSources)
      if (nextPreferredId) {
        setPreferredSourceIdState(nextPreferredId)
        setPreferredSearchSourceId(nextPreferredId)
      } else {
        setPreferredSourceIdState((prev) => {
          const valid = nextSources.some((s) => s.id === prev)
            ? prev
            : nextSources[0]?.id ?? 'spotify'
          if (valid !== prev) {
            setPreferredSearchSourceId(valid)
          }
          return valid
        })
      }
    },
    [],
  )

  const handleManageSearchSources = useCallback(() => {
    selectPanelTab('room')
    window.requestAnimationFrame(() => {
      window.setTimeout(() => {
        document.getElementById('external-search-prefs')?.scrollIntoView({
          behavior: 'smooth',
          block: 'start',
        })
      }, 60)
    })
  }, [selectPanelTab])

  // Track responsive layout mode across window resize and orientation changes
  useEffect(() => {
    const updateLayout = () => {
      setLayoutMode(classifyLayoutMode(window.innerWidth, window.innerHeight))
    }
    updateLayout()
    window.addEventListener('resize', updateLayout)
    window.addEventListener('orientationchange', updateLayout)
    return () => {
      window.removeEventListener('resize', updateLayout)
      window.removeEventListener('orientationchange', updateLayout)
    }
  }, [])

  // Detect software keyboard visibility via visualViewport so bottom chrome yields to search & results
  useEffect(() => {
    const updateKeyboard = () => {
      const vvHeight = window.visualViewport?.height ?? window.innerHeight
      setKeyboardOpen(
        isVirtualKeyboardOpen(
          window.innerHeight,
          vvHeight,
          isEditableElement(document.activeElement),
        ),
      )
    }
    const vv = window.visualViewport
    vv?.addEventListener('resize', updateKeyboard)
    window.addEventListener('focusin', updateKeyboard)
    window.addEventListener('focusout', updateKeyboard)
    return () => {
      vv?.removeEventListener('resize', updateKeyboard)
      window.removeEventListener('focusin', updateKeyboard)
      window.removeEventListener('focusout', updateKeyboard)
    }
  }, [])

  // Track prefers-reduced-motion
  useEffect(() => {
    const mq = window.matchMedia('(prefers-reduced-motion: reduce)')
    setReducedMotion(mq.matches)
    const onChange = (ev: MediaQueryListEvent) => setReducedMotion(ev.matches)
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])

  // Track fullscreen changes
  useEffect(() => {
    const onFs = () => setIsFullscreen(Boolean(document.fullscreenElement))
    document.addEventListener('fullscreenchange', onFs)
    return () => document.removeEventListener('fullscreenchange', onFs)
  }, [])

  // Idle mouse fade for secondary controls
  useEffect(() => {
    let timer = window.setTimeout(() => setIsIdle(true), 4200)
    const wake = () => {
      setIsIdle(false)
      window.clearTimeout(timer)
      timer = window.setTimeout(() => {
        const activeTag = document.activeElement?.tagName
        if (activeTag !== 'INPUT' && activeTag !== 'TEXTAREA' && activeTag !== 'SELECT') {
          setIsIdle(true)
        }
      }, 4200)
    }

    window.addEventListener('mousemove', wake, { passive: true })
    window.addEventListener('mousedown', wake, { passive: true })
    window.addEventListener('keydown', wake)
    return () => {
      window.clearTimeout(timer)
      window.removeEventListener('mousemove', wake)
      window.removeEventListener('mousedown', wake)
      window.removeEventListener('keydown', wake)
    }
  }, [])

  // Sync server clock offset periodically
  useEffect(() => {
    if (!api) return
    let cancelled = false

    const syncTime = async () => {
      try {
        const t0 = Date.now()
        const res = await api.getTime()
        const t1 = Date.now()
        if (!cancelled) {
          setClockOffsetMs(computeClockOffsetMs(t0, t1, res.unix_ms))
        }
      } catch {
        // Ignore transient clock sync failures
      }
    }

    syncTime()
    const id = window.setInterval(syncTime, 5 * 60 * 1000)
    return () => {
      cancelled = true
      window.clearInterval(id)
    }
  }, [api])

  // Bootstrap identity, room selection, and initial snapshot
  useEffect(() => {
    if (!api || !token) return
    let cancelled = false
    const ctrl = new AbortController()

    async function bootstrap() {
      try {
        setAuthError(null)
        const meRes = await api!.getMe(ctrl.signal)
        if (cancelled) return
        setMe(meRes)

        let targetRoomId = roomId
        if (!targetRoomId) {
          const rooms = await api!.getRooms(ctrl.signal)
          if (cancelled) return
          if (rooms.length === 0) {
            setAuthError('当前账号尚未加入任何房间，请粘贴含房间号的链接')
            return
          }
          targetRoomId = rooms[0].id
          setRoomId(targetRoomId)
          saveStoredCredentials({ roomId: targetRoomId, token })
        }

        api!
          .getServerInfo(ctrl.signal)
          .then((info) => {
            if (!cancelled) {
              setServerSourceUrl(info.source_url?.trim() || null)
            }
          })
          .catch(() => {
            // Optional metadata endpoint; ignore if unavailable
          })

        api!
          .getSources(ctrl.signal)
          .then((list) => {
            if (!cancelled) setSources(list)
          })
          .catch(() => {
            if (!cancelled) setSources((prev) => (prev.length > 0 ? prev : DEFAULT_SOURCES))
          })

        const { snapshot: snap } = await loadOrJoinRoomSnapshot(api!, targetRoomId, {
          inviteCode: inviteCodeRef.current,
          signal: ctrl.signal,
          onJoinAttempt: () => {
            if (!cancelled && !ctrl.signal.aborted) {
              inviteCodeRef.current = undefined
            }
          },
        })
        if (!cancelled) {
          inviteCodeRef.current = undefined
          setRoomState((prev) => applySnapshot(snap, prev))
          wsClientRef.current?.setLastRevision(snap.revision)
        }
      } catch (err) {
        if (cancelled || (err as Error).name === 'AbortError') return
        if (err instanceof MusicGoApiError && (err.status === 401 || err.code === 'unauthorized')) {
          invalidateSession('访问令牌无效或已吊销，请重新粘贴有效链接')
        } else if (err instanceof MusicGoApiError && err.code === 'forbidden') {
          setAuthError('无权限进入该房间（非房间成员或已被移出，请使用带有效邀请码的链接加入）')
        } else {
          setAuthError(formatApiErrorMessage(err))
        }
      }
    }

    bootstrap()
    return () => {
      cancelled = true
      ctrl.abort()
    }
  }, [api, token, roomId, bootstrapNonce, invalidateSession])

  // Connect WebSocket for realtime updates and revision resume after initial snapshot/join succeeds
  const hasSnapshot = Boolean(roomState.snapshot)
  useEffect(() => {
    if (!api || !token || !roomId || !me || !hasSnapshot) return

    const wsProtocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    const wsBaseUrl = `${wsProtocol}//${window.location.host}`

    const client = new RoomWsClient({
      wsBaseUrl,
      roomId,
      token,
      initialRevision: roomState.lastRevision,
      probeAuth: async (signal) => {
        try {
          await api.getMe(signal)
          return true
        } catch (err) {
          if (err instanceof MusicGoApiError && (err.status === 401 || err.code === 'unauthorized')) {
            return false
          }
          return true
        }
      },
      onStatusChange: (st) => {
        setWsStatus(st)
        if (st === 'unauthorized') {
          invalidateSession('凭据已失效，请重新打开链接', true)
        }
      },
      onHello: (_uid, _rid, rev) => {
        if (typeof rev === 'number' && rev < roomStateRef.current.lastRevision) {
          allowSnapshotResetRef.current = true
        }
      },
      onSnapshot: (_rev, snap) => {
        const allowReset = allowSnapshotResetRef.current
        allowSnapshotResetRef.current = false
        setRoomState((prev) => applySnapshot(snap, allowReset ? undefined : prev))
      },
      onResumed: () => {
        if (roomStateRef.current.needsResync) {
          setResyncNonce((n) => n + 1)
        }
      },
      onEvent: (rev, payload) => {
        if (payload.type === 'member_kicked' && payload.user_id === me.id) {
          wsClientRef.current?.disconnect()
        }
        setRoomState((prev) =>
          applyWsEvent(prev, rev, payload, Date.now() + clockOffsetRef.current, me.id),
        )
      },
      onServerError: (_code, message) => {
        if (message) {
          setControlError(message)
        }
      },
    })

    wsClientRef.current = client
    client.connect()

    return () => {
      client.disconnect()
      if (wsClientRef.current === client) {
        wsClientRef.current = null
      }
    }
    // Reconnect only when credentials/identity/snapshot readiness change; initialRevision seeded once per session
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, token, roomId, me?.id, hasSnapshot, invalidateSession])

  // Clear local session if current user was kicked from the room
  useEffect(() => {
    if (!roomState.kickedSelf) return
    invalidateSession('你已被移出房间')
  }, [roomState.kickedSelf, invalidateSession])

  // Resync snapshot if WS event sequence has a gap, fair ordering needs refresh, or settings changed
  useEffect(() => {
    if (!api || !roomId || !roomState.needsResync || roomState.kickedSelf) return
    let cancelled = false
    let retryTimer: number | null = null

    const scheduleRetry = (nextCount: number) => {
      if (cancelled) return
      retryTimer = window.setTimeout(() => attemptResync(nextCount), calcResyncRetryMs(nextCount))
    }

    const attemptResync = (retryCount: number) => {
      api
        .getRoomSnapshot(roomId)
        .then((snap) => {
          if (cancelled) return
          const current = roomStateRef.current
          if (
            current.snapshot &&
            current.snapshot.id === snap.id &&
            snap.revision < current.lastRevision
          ) {
            // Avoid rolling back newer WS events with an older HTTP snapshot
            wsClientRef.current?.requestSync()
            scheduleRetry(retryCount + 1)
            return
          }
          setRoomState((prev) => applySnapshot(snap, prev))
          wsClientRef.current?.setLastRevision(snap.revision)
        })
        .catch((err) => {
          if (cancelled) return
          if (err instanceof MusicGoApiError && (err.status === 401 || err.code === 'unauthorized')) {
            invalidateSession('凭据已失效，请重新打开链接', true)
            return
          }
          wsClientRef.current?.requestSync()
          scheduleRetry(retryCount + 1)
        })
    }

    const timer = window.setTimeout(() => attemptResync(0), 150)

    return () => {
      cancelled = true
      window.clearTimeout(timer)
      if (retryTimer !== null) {
        window.clearTimeout(retryTimer)
      }
    }
  }, [api, roomId, roomState.needsResync, roomState.kickedSelf, resyncNonce, invalidateSession])

  const snapshot = roomState.snapshot
  const currentEntry = useMemo(() => resolveCurrentEntry(snapshot), [snapshot])
  const pendingQueue = useMemo(() => getPendingQueue(snapshot), [snapshot])
  const currentTrack = currentEntry?.track ?? null
  const currentEntryRef = useRef(currentEntry)
  currentEntryRef.current = currentEntry

  const updateYtRecovery = useCallback(
    (updater: YouTubeRecoveryState | null | ((prev: YouTubeRecoveryState | null) => YouTubeRecoveryState | null)) => {
      const next = typeof updater === 'function' ? updater(ytRecoveryRef.current) : updater
      ytRecoveryRef.current = next
      setYtRecovery(next)
      return next
    },
    [],
  )

  const actor: ActorContext = useMemo(() => {
    const myMember = snapshot?.members.find((m) => m.user_id === me?.id)
    return {
      userId: me?.id ?? '',
      kind: myMember?.kind ?? me?.kind ?? 'human',
      role: myMember?.role ?? 'member',
    }
  }, [snapshot?.members, me])

  // Reset per-entry player flags on track switch (preserve timed skipNotice >= 10s across tracks)
  const activeEntryId = currentEntry?.id ?? null
  const activeHasPlayer =
    currentEntry?.track.source === 'youtube' || Boolean(currentEntry?.track.capabilities?.audio_stream)
  useEffect(() => {
    setPlayerErrorByEntry(null)
    setControlError(null)
    if (!activeEntryId || !activeHasPlayer) {
      setAutoplayBlocked(false)
    }
    if (ytRecoveryRef.current && ytRecoveryRef.current.entryId !== activeEntryId) {
      updateYtRecovery(null)
    }
  }, [activeEntryId, activeHasPlayer, updateYtRecovery])

  useEffect(() => {
    if (!skipNotice) return
    const waitMs = Math.max(0, skipNotice.expiresAtMs - Date.now())
    const timer = window.setTimeout(() => setSkipNotice(null), waitMs)
    return () => window.clearTimeout(timer)
  }, [skipNotice])

  // Extract cover dominant color and update backdrop + accent token
  const trackColorKey = currentTrack
    ? `${currentTrack.source}:${currentTrack.source_id}:${currentTrack.cover_url}`
    : 'musicgo-idle'
  const trackCoverUrl = currentTrack?.cover_url ?? ''

  useEffect(() => {
    if (!currentTrack) {
      setTint({ r: 62, g: 82, b: 108 })
      document.documentElement.style.setProperty('--accent', '#7da2c8')
      return
    }
    let cancelled = false

    extractCoverTint(trackCoverUrl, trackColorKey).then((rgb) => {
      if (cancelled) return
      setTint(rgb)
      const palette = deriveBackdropPalette(rgb)
      document.documentElement.style.setProperty('--accent', palette.accent)
    })

    return () => {
      cancelled = true
    }
  }, [currentTrack, trackColorKey, trackCoverUrl])

  // Playback progress extrapolation loop
  const getExpectedPositionSec = useCallback(() => {
    if (!snapshot) return 0
    return estimatePlaybackPosition(snapshot.playback, Date.now() + clockOffsetMs)
  }, [snapshot, clockOffsetMs])

  const handleFetchLyrics = useCallback(
    async (entryId: string, signal: AbortSignal) => {
      if (!api || !roomId) {
        return { entry_id: entryId, status: 'unavailable' as const, source: '', lines: [] }
      }
      return api.getRoomLyrics(roomId, entryId, signal)
    },
    [api, roomId],
  )

  useEffect(() => {
    setPositionSec(getExpectedPositionSec())
    if (!snapshot || snapshot.playback.status !== 'playing') {
      return
    }
    const id = window.setInterval(() => {
      setPositionSec(getExpectedPositionSec())
    }, 250)
    return () => window.clearInterval(id)
  }, [snapshot, getExpectedPositionSec])

  // Playback & room handlers
  const handleTogglePlayPause = useCallback(async () => {
    if (!api || !roomId || !snapshot) return
    const perm = canControlPlayback(actor)
    if (!perm.allowed) {
      setControlError(perm.reason ?? '没有权限')
      return
    }
    const decision = decidePlayPauseAction({
      playbackStatus: snapshot.playback.status,
      trackSource: currentTrack?.source,
      autoplayBlocked,
    })
    if (decision.unlockYouTubeAudio) {
      ytRef.current?.unlockAudio()
    }
    setControlError(null)
    try {
      if (decision.kind === 'pause') {
        await api.pause(roomId, snapshot.playback.entry_id)
      } else {
        await api.resume(roomId, snapshot.playback.entry_id)
      }
    } catch (err) {
      setControlError(formatApiErrorMessage(err))
    }
  }, [api, roomId, snapshot, actor, autoplayBlocked, currentTrack?.source])

  const handleMediaPlay = useCallback(() => {
    if (!api || !roomId || !snapshot?.playback.entry_id) return
    if (!canControlPlayback(actor).allowed) return
    if (snapshot.playback.status === 'paused') {
      void api.resume(roomId, snapshot.playback.entry_id).catch((err) => {
        setControlError(formatApiErrorMessage(err))
      })
    } else if (autoplayBlocked) {
      audioRef.current?.unlockAndPlay()
    }
  }, [api, roomId, snapshot, actor, autoplayBlocked])

  const handleMediaPause = useCallback(() => {
    if (!api || !roomId || !snapshot?.playback.entry_id) return
    if (!canControlPlayback(actor).allowed) return
    if (snapshot.playback.status === 'playing') {
      void api.pause(roomId, snapshot.playback.entry_id).catch((err) => {
        setControlError(formatApiErrorMessage(err))
      })
    }
  }, [api, roomId, snapshot, actor])

  const handleSeek = useCallback(
    async (targetSec: number) => {
      if (!api || !roomId || !snapshot?.playback.entry_id) return
      const perm = canControlPlayback(actor)
      if (!perm.allowed) {
        setControlError(perm.reason ?? '没有权限')
        return
      }
      setControlError(null)
      try {
        await api.seek(roomId, snapshot.playback.entry_id, targetSec)
      } catch (err) {
        setControlError(formatApiErrorMessage(err))
      }
    },
    [api, roomId, snapshot?.playback.entry_id, actor],
  )

  const handleSkip = useCallback(async () => {
    if (!api || !roomId || !currentEntry) return
    const perm = canDirectSkip(actor, currentEntry)
    if (!perm.allowed) {
      setControlError(perm.reason ?? '没有权限')
      return
    }
    setControlError(null)
    try {
      await api.skip(roomId, currentEntry.id)
    } catch (err) {
      setControlError(formatApiErrorMessage(err))
    }
  }, [api, roomId, currentEntry, actor])

  const handleVoteSkip = useCallback(async () => {
    if (!api || !roomId || !currentEntry) return
    setControlError(null)
    try {
      await api.voteSkip(roomId, currentEntry.id)
    } catch (err) {
      setControlError(formatApiErrorMessage(err))
    }
  }, [api, roomId, currentEntry])

  const reportUnplayableOnce = useCallback(
    async (entryId: string) => {
      if (!api || !roomId || reportedUnplayableRef.current.has(entryId)) return
      reportedUnplayableRef.current.add(entryId)
      try {
        await api.reportUnplayable(roomId, entryId)
      } catch {
        // Ignore stale_entry if room already moved on
      }
    },
    [api, roomId],
  )

  const handleYouTubeError = useCallback(
    async (entryId: string, code: number | null, message: string) => {
      const entry = currentEntryRef.current
      if (!entry || entry.id !== entryId) return

      if (isRecoverableYouTubeError(code)) {
        const now = Date.now()
        setAutoplayBlocked(false)
        setPlayerErrorByEntry(null)
        setRecoveryNowMs(now)
        setYtObservedStatus({
          kind: 'blocked',
          code,
          message,
          checkedAtMs: now,
          videoId: entry.track.source_id,
        })
        updateYtRecovery((prev) =>
          startYouTubeRecovery(prev, {
            entryId,
            videoId: entry.track.source_id,
            title: entry.track.title,
            artist: entry.track.artist,
            errorCode: code,
            message,
            nowMs: now,
            alreadyReported: reportedUnplayableRef.current.has(entryId),
          }),
        )
        return
      }

      // Only 100 (deleted/private) and 2 (invalid parameter) auto-report unplayable immediately
      if (ytRecoveryRef.current && ytRecoveryRef.current.entryId === entryId) {
        updateYtRecovery(null)
      }
      if (isAutoReportYouTubeError(code)) {
        const voteMsg = formatYouTubeSkipNotice(entry.track.title, code, message)
        setSkipNotice({
          entryId,
          message: voteMsg,
          expiresAtMs: Date.now() + SKIP_NOTICE_TTL_MS,
        })
        setPlayerErrorByEntry(null)
        await reportUnplayableOnce(entryId)
        return
      }

      // Code 5, unknown errors, or IFrame API load/timeout failures only surface local diagnostics without auto-voting
      setYtObservedStatus({
        kind: 'blocked',
        code,
        message,
        checkedAtMs: Date.now(),
        videoId: entry.track.source_id,
      })
      setPlayerErrorByEntry({ entryId, message })
    },
    [reportUnplayableOnce, updateYtRecovery],
  )

  const handleYouTubePlaybackHealthy = useCallback(
    (entryId: string, videoId: string) => {
      const now = Date.now()
      recordRecentYouTubePlayback(now)
      setHasRecentYouTubeSuccess(true)
      setYtObservedStatus({
        kind: 'playable',
        videoId,
        checkedAtMs: now,
        message: 'YouTube 内嵌播放器当前可正常播放',
      })
      setPlayerErrorByEntry(null)
      if (ytRecoveryRef.current && ytRecoveryRef.current.entryId === entryId) {
        updateYtRecovery(null)
      }
    },
    [updateYtRecovery],
  )

  const handleRoomObservedStatusChange = useCallback((status: YouTubeObservedStatus) => {
    setYtObservedStatus(status)
    if (status.kind === 'playable') {
      const now = status.checkedAtMs ?? Date.now()
      recordRecentYouTubePlayback(now)
      setHasRecentYouTubeSuccess(true)
    }
  }, [])

  const handleYouTubeReadyWhilePaused = useCallback(
    (entryId: string) => {
      const curr = ytRecoveryRef.current
      if (curr && curr.entryId === entryId && curr.isRetrying) {
        updateYtRecovery({ ...curr, isRetrying: false })
      }
    },
    [updateYtRecovery],
  )

  const triggerRecoveryRetry = useCallback(
    (source: 'manual' | 'return') => {
      const curr = ytRecoveryRef.current
      if (!curr) return
      const now = Date.now()
      const { nextState, shouldRebuild } = beginRecoveryRetry(curr, now, source)
      if (!shouldRebuild || !nextState) return
      updateYtRecovery(nextState)
      setRecoveryNowMs(now)
      setYtRetryGeneration((n) => n + 1)
    },
    [updateYtRecovery],
  )

  const handleOpenYouTubeLogin = useCallback(
    (videoId?: string | null) => {
      const targetVideoId = videoId ?? ytRecoveryRef.current?.videoId ?? null
      const url = buildYouTubeLoginUrl(targetVideoId)
      window.open(url, '_blank', 'noopener,noreferrer')
      const now = Date.now()
      if (ytRecoveryRef.current) {
        setRecoveryNowMs(now)
        updateYtRecovery((prev) => markRecoveryLoginClicked(prev, now))
      }
    },
    [updateYtRecovery],
  )

  const handleManualReportUnplayable = useCallback(async () => {
    const curr = ytRecoveryRef.current
    if (!curr || curr.reportedUnplayable || reportUnplayableBusy) return
    setReportUnplayableBusy(true)
    try {
      await reportUnplayableOnce(curr.entryId)
      updateYtRecovery((prev) =>
        prev && prev.entryId === curr.entryId ? markRecoveryTimeoutReported(prev) : prev,
      )
    } finally {
      setReportUnplayableBusy(false)
    }
  }, [reportUnplayableBusy, reportUnplayableOnce, updateYtRecovery])

  const handleJumpToSwitchVersion = useCallback(() => {
    const curr = ytRecoveryRef.current
    if (!curr) return
    const now = Date.now()
    setRecoveryNowMs(now)
    updateYtRecovery((prev) => touchRecoveryActivity(prev, now))
    const query = buildAlternativeSearchQuery({ title: curr.title, artist: curr.artist })
    setRequestPrefill((prev) => ({
      nonce: (prev?.nonce ?? 0) + 1,
      source: 'youtube',
      query,
    }))
    selectPanelTab('request')
  }, [updateYtRecovery, selectPanelTab])

  // Unattended 2-minute countdown for 101/150: cancelled and restarted when deadlineMs updates
  const recoveryEntryId = ytRecovery?.entryId ?? null
  const recoveryDeadlineMs = ytRecovery?.deadlineMs ?? null
  const recoveryReported = ytRecovery?.reportedUnplayable ?? false

  useEffect(() => {
    if (!recoveryEntryId || recoveryDeadlineMs === null || recoveryReported) return
    const targetEntryId = recoveryEntryId
    const deadlineMs = recoveryDeadlineMs

    const fireReport = () => {
      const curr = ytRecoveryRef.current
      if (!curr || curr.entryId !== targetEntryId || !isRecoveryDeadlineDue(curr, Date.now())) {
        return
      }
      updateYtRecovery((prev) =>
        prev && prev.entryId === targetEntryId ? markRecoveryTimeoutReported(prev) : prev,
      )
      void reportUnplayableOnce(targetEntryId)
    }

    const tick = window.setInterval(() => {
      const now = Date.now()
      setRecoveryNowMs(now)
      if (now >= deadlineMs) {
        window.clearInterval(tick)
        fireReport()
      }
    }, 500)

    const waitMs = Math.max(0, deadlineMs - Date.now())
    const timeoutId = window.setTimeout(fireReport, waitMs)

    return () => {
      window.clearInterval(tick)
      window.clearTimeout(timeoutId)
    }
  }, [
    recoveryEntryId,
    recoveryDeadlineMs,
    recoveryReported,
    reportUnplayableOnce,
    updateYtRecovery,
  ])

  // Retry once automatically when user returns from login tab/window (focus / visibilitychange)
  useEffect(() => {
    const tryReturnRetry = () => {
      if (document.visibilityState === 'hidden') return
      const curr = ytRecoveryRef.current
      if (!curr || curr.isRetrying || !curr.awaitingReturnRetry) return
      triggerRecoveryRetry('return')
    }

    const onWindowFocus = (ev: FocusEvent) => {
      if (ev.target !== window && ev.target !== document) return
      tryReturnRetry()
    }
    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        tryReturnRetry()
      }
    }

    window.addEventListener('focus', onWindowFocus)
    document.addEventListener('visibilitychange', onVisibilityChange)
    return () => {
      window.removeEventListener('focus', onWindowFocus)
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  }, [triggerRecoveryRetry])

  const handleGetStreamUrl = useCallback(
    async (entryId: string, signal: AbortSignal) => {
      if (!api || !roomId) throw new Error('未连接到房间')
      return api.getStreamUrl(roomId, entryId, signal)
    },
    [api, roomId],
  )

  const handleAudioError = useCallback(
    (entryId: string, cause: unknown) => {
      // The song was skipped while its audio was being asked for.
      if (cause instanceof MusicGoApiError && cause.code === 'stale_entry') return
      const reason = cause instanceof MusicGoApiError ? formatApiErrorMessage(cause) : '音频加载失败'
      setPlayerErrorByEntry({ entryId, message: `${reason}，已记一票切歌` })
      void reportUnplayableOnce(entryId)
    },
    [reportUnplayableOnce],
  )

  const handlePlayerEnded = useCallback(
    async (entryId: string) => {
      if (!api || !roomId || !snapshot) return
      // Per API.md: server auto-advances known duration tracks; client reports completed when duration is null
      if (snapshot.playback.duration_sec !== null) return
      if (reportedCompletedRef.current.has(entryId)) return
      reportedCompletedRef.current.add(entryId)
      try {
        await api.reportCompleted(roomId, entryId)
      } catch {
        // Ignore stale_entry
      }
    },
    [api, roomId, snapshot],
  )

  const toggleFullscreen = useCallback(() => {
    if (document.fullscreenElement) {
      void document.exitFullscreen().catch(() => {})
    } else {
      void document.documentElement.requestFullscreen().catch(() => {})
    }
  }, [])

  const handleToggleFavoriteTrack = useCallback(
    async (
      track: Track,
      entryId?: string,
      ctx?: { room_id?: string; room_name?: string; requested_by_name?: string },
    ) => {
      if (!api) return
      const key = trackFavKey(track.source, track.source_id)
      const wasFav = favoritedKeys.has(key)
      setFavoritedKeys((prev) => {
        const next = new Set(prev)
        if (wasFav) next.delete(key)
        else next.add(key)
        return next
      })
      try {
        if (wasFav) {
          await api.unfavoriteTrack(track.source, track.source_id)
        } else if (ctx?.room_id && entryId) {
          try {
            await api.favoriteRoomEntry(ctx.room_id, entryId)
          } catch (err) {
            if (err instanceof MusicGoApiError && err.code === 'not_found') {
              await api.favoriteTrack(track, ctx)
            } else {
              throw err
            }
          }
        } else {
          await api.favoriteTrack(track, ctx)
        }
        setLibraryRefreshKey((k) => k + 1)
      } catch (err) {
        setFavoritedKeys((prev) => {
          const next = new Set(prev)
          if (wasFav) next.add(key)
          else next.delete(key)
          return next
        })
        setControlError(formatApiErrorMessage(err))
      }
    },
    [api, favoritedKeys],
  )

  const checkVisibleFavoritesSignature = useMemo(() => {
    const snap = roomState.snapshot
    if (!snap) return ''
    const keys: string[] = []
    if (snap.playback.entry) {
      keys.push(trackFavKey(snap.playback.entry.track.source, snap.playback.entry.track.source_id))
    }
    for (const q of snap.queue) {
      keys.push(trackFavKey(q.track.source, q.track.source_id))
    }
    for (const h of snap.history.slice(0, 20)) {
      keys.push(trackFavKey(h.track.source, h.track.source_id))
    }
    return Array.from(new Set(keys)).sort().join('|')
  }, [roomState.snapshot])

  useEffect(() => {
    if (!api || !checkVisibleFavoritesSignature) return
    const tracks = checkVisibleFavoritesSignature.split('|').map((k) => {
      const idx = k.indexOf(':')
      return { source: k.slice(0, idx), source_id: k.slice(idx + 1) }
    })
    const ac = new AbortController()
    api
      .checkFavorites(tracks, ac.signal)
      .then((favs) => {
        if (!ac.signal.aborted) {
          setFavoritedKeys(new Set(favs))
        }
      })
      .catch(() => {
        // ignore abort or transient check errors
      })
    return () => ac.abort()
  }, [api, checkVisibleFavoritesSignature, libraryRefreshKey])

  // Global keyboard shortcuts: Space, ArrowLeft/Right, /, F
  useEffect(() => {
    if (!snapshot) return
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null
      const tag = target?.tagName
      const isTyping =
        tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target?.isContentEditable

      if (isTyping) return
      if (e.metaKey || e.ctrlKey || e.altKey) return

      if (e.key === ' ') {
        e.preventDefault()
        void handleTogglePlayPause()
      } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
        e.preventDefault()
        setActiveTab((curr) => {
          const idx = TABS.findIndex((t) => t.id === curr)
          const delta = e.key === 'ArrowRight' ? 1 : -1
          return TABS[(idx + delta + TABS.length) % TABS.length].id
        })
      } else if (e.key === '/') {
        e.preventDefault()
        selectPanelTab('request')
        window.setTimeout(() => requestInputRef.current?.focus(), 0)
      } else if (e.key === 'f' || e.key === 'F') {
        e.preventDefault()
        toggleFullscreen()
      }
    }

    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [snapshot, handleTogglePlayPause, toggleFullscreen, selectPanelTab])

  if (!token || (!snapshot && authError)) {
    return (
      <EntryPrompt
        initialRoomId={roomId}
        errorMessage={authError}
        onSubmitCredentials={({ roomId: r, token: t, inviteCode: inv }) => {
          saveStoredCredentials({ roomId: r, token: t })
          setRoomState(INITIAL_ROOM_STATE)
          inviteCodeRef.current = inv
          setRoomId(r)
          setToken(t)
          setAuthError(null)
          setBootstrapNonce((n) => n + 1)
        }}
      />
    )
  }

  if (!snapshot) {
    return (
      <main className="entry-shell">
        <div className="entry-box">
          <h1 className="entry-title">MusicGo</h1>
          <p className="entry-desc">正在连接房间并同步播放状态…</p>
        </div>
      </main>
    )
  }

  const playbackStatus = snapshot.playback.status
  const durationSec = snapshot.playback.duration_sec
  const shownPosition = scrubPreview ?? positionSec
  const maxDuration = durationSec && durationSec > 0 ? durationSec : Math.max(shownPosition, 1)
  const progressPct = Math.min(100, Math.max(0, (shownPosition / maxDuration) * 100))

  const playbackPerm = canControlPlayback(actor)
  const directSkipPerm = canDirectSkip(actor, currentEntry)
  const alreadyVoted = Boolean(me && snapshot.votes.voters.includes(me.id))
  const votePerm = canVoteSkip(actor, Boolean(currentEntry), alreadyVoted)

  const memberMap = new Map(snapshot.members.map((m) => [m.user_id, m]))
  const requester = currentEntry ? memberMap.get(currentEntry.requested_by) : undefined
  const behalfMember =
    currentEntry?.on_behalf_of ? memberMap.get(currentEntry.on_behalf_of) : undefined

  const activeYtRecovery =
    currentEntry && ytRecovery && ytRecovery.entryId === currentEntry.id ? ytRecovery : null
  const isYouTube = Boolean(currentEntry && currentEntry.track.source === 'youtube')
  const isAudio = Boolean(currentEntry?.track.capabilities?.audio_stream)
  const showListenBtn =
    (isYouTube || isAudio) && autoplayBlocked && playbackStatus === 'playing' && !activeYtRecovery

  const statusMeta =
    wsStatus === 'connected'
      ? { dot: 'status-dot--ok', label: '已连接' }
      : wsStatus === 'reconnecting' || wsStatus === 'connecting'
        ? { dot: 'status-dot--warn', label: wsStatus === 'reconnecting' ? '重连中' : '连接中' }
        : { dot: 'status-dot--err', label: '已断开' }

  const activePlayerError =
    playerErrorByEntry && currentEntry && playerErrorByEntry.entryId === currentEntry.id
      ? playerErrorByEntry.message
      : null

  const isPhonePortrait = layoutMode === 'phone-portrait'
  const isCompact = isCompactLayout(layoutMode)
  const effectiveIdle = layoutMode === 'desktop' && isIdle && wsStatus === 'connected'
  const ytMinDims = getYouTubeMinDimensions(layoutMode)
  const showMobileListenBanner = showListenBtn && isCompact
  const showMiniPlayer = isPhonePortrait && mobileTab !== 'now' && !keyboardOpen && Boolean(currentEntry)
  const showBottomNav = isPhonePortrait && !keyboardOpen
  const hideLeftOnMobile = isPhonePortrait && mobileTab !== 'now'
  const hideRightOnMobile = isPhonePortrait && mobileTab === 'now'

  const handleUnlockListen = () => {
    if (isAudio) {
      audioRef.current?.unlockAndPlay()
    } else {
      ytRef.current?.unlockAndPlay()
    }
  }

  return (
    <div
      className="stage-root"
      data-layout={layoutMode}
      data-keyboard={keyboardOpen ? 'open' : 'closed'}
    >
      <FogBackdrop
        tint={tint}
        playing={playbackStatus === 'playing'}
        reducedMotion={reducedMotion}
      />

      <div className="stage-content">
        {wsStatus === 'reconnecting' && (
          <div className="disconnect-banner" role="status" data-testid="ws-disconnected-banner">
            <span>与房间服务器连接中断，正在携带版本 r{roomState.lastRevision} 自动重连续传…</span>
            <button
              type="button"
              className="mini-btn"
              onClick={() => wsClientRef.current?.connect()}
            >
              立即重连
            </button>
          </div>
        )}

        <header className={`topbar ${effectiveIdle ? 'topbar--idle' : ''}`}>
          {!isPhonePortrait && (
            <nav className="tabs-row" role="tablist" aria-label="功能视图">
              {TABS.map((tab) => (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={activeTab === tab.id}
                  className={`tab-btn ${activeTab === tab.id ? 'tab-btn--active' : ''}`}
                  onClick={() => selectPanelTab(tab.id)}
                >
                  {tab.label}
                  {tab.id === 'queue' && pendingQueue.length > 0 ? ` (${pendingQueue.length})` : ''}
                </button>
              ))}
            </nav>
          )}

          <div className="room-meta">
            <span className="room-title-label" title={snapshot.name}>
              {snapshot.name}
            </span>
            <span className="room-meta-right">
              <span className="tnum">{snapshot.online.length} 人在线</span>
              <span className="conn-status">
                <span className={`status-dot ${statusMeta.dot}`} />
                <span>{statusMeta.label}</span>
              </span>
              {layoutMode === 'desktop' && (
                <button
                  type="button"
                  className="icon-btn"
                  title={isFullscreen ? '退出全屏 (F)' : '全屏显示 (F)'}
                  aria-label={isFullscreen ? '退出全屏' : '全屏显示'}
                  onClick={toggleFullscreen}
                >
                  {isFullscreen ? <Minimize2 size={16} /> : <Maximize2 size={16} />}
                </button>
              )}
            </span>
          </div>
        </header>

        {showMobileListenBanner && (
          <button
            type="button"
            className="listen-banner-btn"
            data-testid="mobile-listen-banner"
            onClick={handleUnlockListen}
          >
            <Volume2 size={18} />
            <span>开始收听</span>
            <span className="listen-banner-hint">点此解锁浏览器声音播放</span>
          </button>
        )}

        {sources.some((s) => s.id === 'youtube') && envHints.isIpAddress && !ipBannerDismissed && (
          <div className="disconnect-banner" role="status" data-testid="ip-origin-banner">
            <span>
              当前正在通过 IP 地址（{envHints.hostname}）访问页面：部分 YouTube 视频会拦截 IP 来源（即使已登录也会显示 Video unavailable），请改用绑定当前服务的域名打开。
            </span>
            <button
              type="button"
              className="mini-btn"
              data-testid="ip-origin-banner-close"
              onClick={() => setIpBannerDismissed(true)}
            >
              关闭提示
            </button>
          </div>
        )}

        <main className="main-grid">
          {/* Left Column: Media / Cover, Metadata, Progress, Transport, Volume */}
          <section
            className={`left-col ${hideLeftOnMobile ? 'mobile-panel-hidden' : ''}`}
            data-youtube={isYouTube ? 'true' : 'false'}
            aria-label="正在播放"
            aria-hidden={hideLeftOnMobile || undefined}
          >
            <div className="media-slot">
              {isYouTube && currentEntry ? (
                <YouTubePlayer
                  key={`yt-${ytRetryGeneration}`}
                  ref={ytRef}
                  entryId={currentEntry.id}
                  videoId={currentEntry.track.source_id}
                  status={playbackStatus}
                  getExpectedPositionSec={getExpectedPositionSec}
                  volume={volume}
                  audioUnlocked={audioUnlocked}
                  minWidth={ytMinDims.minWidth}
                  minHeight={ytMinDims.minHeight}
                  onAudioUnlocked={() => setAudioUnlocked(true)}
                  onAutoplayBlockedChange={setAutoplayBlocked}
                  onErrorReport={handleYouTubeError}
                  onPlaybackHealthy={handleYouTubePlaybackHealthy}
                  onReadyWhilePaused={handleYouTubeReadyWhilePaused}
                  onEnded={handlePlayerEnded}
                />
              ) : isAudio && currentEntry ? (
                <AudioPlayer
                  ref={audioRef}
                  entryId={currentEntry.id}
                  track={currentEntry.track}
                  status={playbackStatus}
                  volume={volume}
                  getExpectedPositionSec={getExpectedPositionSec}
                  getStreamUrl={handleGetStreamUrl}
                  onAutoplayBlockedChange={setAutoplayBlocked}
                  onError={handleAudioError}
                  onEnded={handlePlayerEnded}
                  onMediaPlay={playbackPerm.allowed ? handleMediaPlay : undefined}
                  onMediaPause={playbackPerm.allowed ? handleMediaPause : undefined}
                  onMediaNextTrack={directSkipPerm.allowed ? handleSkip : undefined}
                />
              ) : (
                <div className="cover-frame">
                  {currentTrack?.cover_url ? (
                    <img
                      className="cover-img"
                      src={currentTrack.cover_url}
                      alt={currentTrack.title}
                      referrerPolicy="no-referrer"
                    />
                  ) : (
                    <div className="cover-placeholder">
                      <Music size={42} />
                      <span>{currentEntry ? '无封面图片' : '等待点歌'}</span>
                    </div>
                  )}
                </div>
              )}
            </div>

            <div className="player-details">
              <div className="track-meta">
                <h1 className="track-title" title={currentTrack?.title ?? '当前房间空闲'}>
                  {currentTrack ? currentTrack.title : '当前房间空闲'}
                </h1>
                <div className="track-artist" title={currentTrack?.artist}>
                  {currentTrack
                    ? currentTrack.artist
                    : isPhonePortrait
                      ? '点底部「点歌」添加第一首歌曲'
                      : '在右侧「点歌」中添加第一首歌曲'}
                </div>
                {currentEntry && (
                  <div className="track-requester">
                    <span className="requester-name">
                      点歌：{requester?.name ?? currentEntry.requested_by}
                    </span>
                    {requester?.kind === 'agent' && <span className="role-tag">AI 点歌</span>}
                    {currentEntry.on_behalf_of && (
                      <span className="role-tag">
                        代 {behalfMember?.name ?? currentEntry.on_behalf_of}
                      </span>
                    )}
                    {playbackStatus === 'paused' && <span className="role-tag">已暂停</span>}
                  </div>
                )}
                {currentEntry && currentTrack && (
                  <div className="track-quick-actions">
                    <button
                      type="button"
                      className={`secondary-btn heart-btn ${
                        favoritedKeys.has(trackFavKey(currentTrack.source, currentTrack.source_id))
                          ? 'heart-btn--active'
                          : ''
                      }`}
                      onClick={() =>
                        void handleToggleFavoriteTrack(currentTrack, currentEntry.id, {
                          room_id: snapshot.id,
                          room_name: snapshot.name,
                          requested_by_name:
                            currentEntry.on_behalf_of || requester?.name || currentEntry.requested_by,
                        })
                      }
                    >
                      <Heart
                        size={15}
                        fill={
                          favoritedKeys.has(trackFavKey(currentTrack.source, currentTrack.source_id))
                            ? 'currentColor'
                            : 'none'
                        }
                      />
                      <span>
                        {favoritedKeys.has(trackFavKey(currentTrack.source, currentTrack.source_id))
                          ? '已收藏'
                          : '收藏'}
                      </span>
                    </button>
                    <ExternalMusicMenu
                      track={currentTrack}
                      sources={searchSources}
                      preferredSourceId={preferredSourceId}
                      onChangePreferred={handleChangePreferredSource}
                      onManageSources={handleManageSearchSources}
                      variant="dock"
                    />
                  </div>
                )}
              </div>

              <div className="scrubber-wrap">
                <input
                  type="range"
                  className="scrubber-range"
                  aria-label="播放进度"
                  min={0}
                  max={maxDuration}
                  step={0.5}
                  value={Math.min(shownPosition, maxDuration)}
                  disabled={!currentEntry || !playbackPerm.allowed || durationSec === null}
                  title={!playbackPerm.allowed ? playbackPerm.reason : undefined}
                  style={{
                    backgroundImage: `linear-gradient(to right, var(--accent) ${progressPct}%, rgba(255,255,255,0.18) ${progressPct}%)`,
                  }}
                  onChange={(e) => setScrubPreview(Number(e.currentTarget.value))}
                  onMouseUp={(e) => {
                    const target = Number(e.currentTarget.value)
                    setScrubPreview(null)
                    void handleSeek(target)
                  }}
                  onTouchEnd={(e) => {
                    const target = Number(e.currentTarget.value)
                    setScrubPreview(null)
                    void handleSeek(target)
                  }}
                  onKeyUp={(e) => {
                    if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
                      const target = Number(e.currentTarget.value)
                      setScrubPreview(null)
                      void handleSeek(target)
                    }
                  }}
                />
                <div className="scrubber-times tnum">
                  <span>{formatTime(currentEntry ? shownPosition : 0)}</span>
                  <span>
                    {currentEntry
                      ? durationSec !== null
                        ? `-${formatTime(Math.max(0, durationSec - shownPosition))} / ${formatTime(durationSec)}`
                        : '直播或未知时长'
                      : '--:--'}
                  </span>
                </div>
              </div>

              <div className="transport-row">
                {playbackPerm.allowed && (
                  <button
                    type="button"
                    className="primary-btn"
                    disabled={!currentEntry}
                    onClick={() => void handleTogglePlayPause()}
                    title="播放 / 暂停（空格）"
                  >
                    {playbackStatus === 'playing' ? <Pause size={16} /> : <Play size={16} />}
                    <span>{playbackStatus === 'playing' ? '暂停' : '继续'}</span>
                  </button>
                )}

                {directSkipPerm.allowed && (
                  <button
                    type="button"
                    className="secondary-btn"
                    disabled={!currentEntry}
                    onClick={() => void handleSkip()}
                  >
                    <SkipForward size={15} />
                    <span>切歌</span>
                  </button>
                )}

                <button
                  type="button"
                  className="secondary-btn"
                  disabled={!votePerm.allowed}
                  title={votePerm.reason}
                  onClick={() => void handleVoteSkip()}
                >
                  <FastForward size={15} />
                  <span className="tnum">
                    {alreadyVoted ? '已投切歌' : '投票切歌'} {snapshot.votes.count}/{snapshot.votes.threshold}
                  </span>
                </button>

                {showListenBtn && !showMobileListenBanner && (
                  <button
                    type="button"
                    className="listen-unlock-btn"
                    onClick={handleUnlockListen}
                  >
                    <Volume2 size={15} />
                    <span>开始收听</span>
                  </button>
                )}
              </div>

              {webVolumeSupported && (
                <div
                  className={`volume-row ${effectiveIdle ? 'volume-row--idle' : ''}`}
                  data-testid="volume-control-row"
                >
                  <button
                    type="button"
                    className="icon-btn"
                    aria-label={volume === 0 ? '取消静音' : '静音'}
                    onClick={() => {
                      const next = volume === 0 ? 80 : 0
                      setVolume(next)
                      try {
                        window.localStorage.setItem(VOLUME_STORAGE_KEY, String(next))
                      } catch {
                        // ignore
                      }
                    }}
                  >
                    {volume === 0 ? <VolumeX size={16} /> : <Volume2 size={16} />}
                  </button>
                  <input
                    type="range"
                    className="volume-range"
                    aria-label="本机音量"
                    min={0}
                    max={100}
                    value={volume}
                    onChange={(e) => {
                      const next = Number(e.target.value)
                      setVolume(next)
                      try {
                        window.localStorage.setItem(VOLUME_STORAGE_KEY, String(next))
                      } catch {
                        // ignore
                      }
                    }}
                  />
                  <span className="tnum" style={{ fontSize: '0.75rem', minWidth: '2rem' }}>
                    {volume}%
                  </span>
                </div>
              )}

              {((!activeYtRecovery && activePlayerError) || controlError) && (
                <div className="inline-notice inline-notice--dismissible" role="alert">
                  <div className="inline-notice-body">
                    <strong>{!activeYtRecovery && activePlayerError ? '播放异常' : '操作提示'}</strong>
                    <span>{!activeYtRecovery && activePlayerError ? activePlayerError : controlError}</span>
                  </div>
                  {controlError && (activeYtRecovery || !activePlayerError) && (
                    <button
                      type="button"
                      className="icon-btn notice-close-btn"
                      aria-label="关闭提示"
                      onClick={() => setControlError(null)}
                    >
                      <X size={15} />
                    </button>
                  )}
                </div>
              )}

              {isPhonePortrait && mobileTab === 'now' && activeYtRecovery && (
                <YouTubeRecoveryCard
                  recovery={activeYtRecovery}
                  nowMs={recoveryNowMs}
                  envHints={envHints}
                  hasRecentYouTubeSuccess={hasRecentYouTubeSuccess}
                  reportBusy={reportUnplayableBusy}
                  onOpenLogin={() => handleOpenYouTubeLogin(activeYtRecovery.videoId)}
                  onRetryPlay={() => triggerRecoveryRetry('manual')}
                  onJumpToSwitchVersion={handleJumpToSwitchVersion}
                  onReportUnplayable={() => void handleManualReportUnplayable()}
                />
              )}

              {isPhonePortrait && mobileTab === 'now' && skipNotice && (
                <div
                  className="inline-notice inline-notice--dismissible"
                  role="status"
                  data-testid="youtube-skip-notice"
                >
                  <div className="inline-notice-body">
                    <strong>已投出「无法播放」切歌票</strong>
                    <span>{skipNotice.message}</span>
                  </div>
                  <button
                    type="button"
                    className="icon-btn notice-close-btn"
                    aria-label="关闭切歌提示"
                    onClick={() => setSkipNotice(null)}
                  >
                    <X size={15} />
                  </button>
                </div>
              )}
            </div>
          </section>

          {/* Right Column: External Playback Notices + Tabbed Stage */}
          <section
            className={`right-col ${hideRightOnMobile ? 'mobile-panel-hidden' : ''}`}
            aria-label="房间面板"
            aria-hidden={hideRightOnMobile || undefined}
          >
            {!hideRightOnMobile &&
              activeYtRecovery &&
              (activeTab === 'lyrics' ? (
                <YouTubeRecoveryCard
                  recovery={activeYtRecovery}
                  nowMs={recoveryNowMs}
                  envHints={envHints}
                  hasRecentYouTubeSuccess={hasRecentYouTubeSuccess}
                  reportBusy={reportUnplayableBusy}
                  onOpenLogin={() => handleOpenYouTubeLogin(activeYtRecovery.videoId)}
                  onRetryPlay={() => triggerRecoveryRetry('manual')}
                  onJumpToSwitchVersion={handleJumpToSwitchVersion}
                  onReportUnplayable={() => void handleManualReportUnplayable()}
                />
              ) : (
                <div className="yt-recovery-bar" role="status" data-testid="youtube-recovery-mini-bar">
                  <span className="row-sub">
                    {envHints.isIpAddress
                      ? `请用域名打开本页：YouTube 拒绝了 IP 访问（错误码 ${activeYtRecovery.errorCode}`
                      : `YouTube 拒绝播放当前曲目（错误码 ${activeYtRecovery.errorCode}`}
                    {!activeYtRecovery.reportedUnplayable &&
                      ` · ${formatCountdownSec(Math.max(0, activeYtRecovery.deadlineMs - recoveryNowMs))} 后自动投票`}
                    ）
                  </span>
                  <button
                    type="button"
                    className="mini-btn"
                    onClick={() => selectPanelTab('lyrics')}
                  >
                    恢复操作
                  </button>
                </div>
              ))}

            {!hideRightOnMobile && skipNotice && (
              <div className="inline-notice yt-right-notice" role="status" data-testid="youtube-skip-notice">
                <strong>已投出「无法播放」切歌票</strong>
                <span>{skipNotice.message}</span>
              </div>
            )}

            {activeTab === 'lyrics' && (
              <LyricsPane
                roomId={roomId ?? null}
                entryId={currentEntry?.id ?? null}
                track={currentTrack}
                positionSec={shownPosition}
                playing={playbackStatus === 'playing' && scrubPreview === null}
                getExpectedPositionSec={getExpectedPositionSec}
                canSeek={Boolean(currentEntry && playbackPerm.allowed && durationSec !== null)}
                seekDisabledReason={playbackPerm.reason}
                idle={effectiveIdle}
                reducedMotion={reducedMotion}
                compact={layoutMode === 'phone-portrait' || layoutMode === 'phone-landscape'}
                onFetchLyrics={handleFetchLyrics}
                onSeek={(sec) => void handleSeek(sec)}
              />
            )}

            {activeTab === 'queue' && (
              <QueuePane
                entries={pendingQueue}
                members={snapshot.members}
                actor={actor}
                playingEntryId={snapshot.playback.entry_id}
                busyEntryId={busyEntryId}
                actionError={queueError}
                favoritedKeys={favoritedKeys}
                searchSources={searchSources}
                preferredSourceId={preferredSourceId}
                onChangePreferredSource={handleChangePreferredSource}
                onManageSources={handleManageSearchSources}
                onToggleFavorite={(entry) => {
                  const m = snapshot.members.find((mm) => mm.user_id === entry.requested_by)
                  void handleToggleFavoriteTrack(entry.track, entry.id, {
                    room_id: snapshot.id,
                    room_name: snapshot.name,
                    requested_by_name: entry.on_behalf_of || m?.name || entry.requested_by,
                  })
                }}
                onMove={async (entryId, pos) => {
                  if (!api || !roomId) return
                  setBusyEntryId(entryId)
                  setQueueError(null)
                  try {
                    await api.moveEntry(roomId, entryId, pos)
                  } catch (err) {
                    setQueueError(formatApiErrorMessage(err))
                  } finally {
                    setBusyEntryId(null)
                  }
                }}
                onRetract={async (entryId) => {
                  if (!api || !roomId) return
                  setBusyEntryId(entryId)
                  setQueueError(null)
                  try {
                    await api.retractEntry(roomId, entryId)
                  } catch (err) {
                    setQueueError(formatApiErrorMessage(err))
                  } finally {
                    setBusyEntryId(null)
                  }
                }}
              />
            )}

            {activeTab === 'request' && (
              <RequestPane
                inputRef={requestInputRef}
                actor={actor}
                settings={snapshot.settings}
                pendingQueue={pendingQueue}
                currentEntryId={snapshot.playback.entry_id}
                currentTrack={currentTrack}
                sources={sources}
                prefillRequest={requestPrefill}
                onSearch={async (source, q) => {
                  if (!api) return []
                  try {
                    return await api.searchTracks(source, q, 10)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onResolveUrl={async (url) => {
                  if (!api) throw new Error('未连接到房间')
                  try {
                    return await api.resolveTrack(url)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onEnqueueUrl={async (url) => {
                  if (!api || !roomId) return
                  try {
                    await api.enqueueByUrl(roomId, url)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onEnqueueTrack={async (track) => {
                  if (!api || !roomId) return
                  try {
                    if (track.source === 'fake' && track.url) {
                      await api.enqueueByUrl(roomId, track.url)
                    } else {
                      await api.enqueueByTrackId(roomId, track.source, track.source_id)
                    }
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
              />
            )}

            {activeTab === 'library' && (
              <LibraryPane
                api={api}
                roomId={roomId}
                refreshKey={libraryRefreshKey}
                searchSources={searchSources}
                preferredSourceId={preferredSourceId}
                onChangePreferredSource={handleChangePreferredSource}
                onManageSources={handleManageSearchSources}
                onEnqueueTrack={async (track) => {
                  if (!api || !roomId) return
                  try {
                    if (track.source === 'fake' && track.url) {
                      await api.enqueueByUrl(roomId, track.url)
                    } else {
                      await api.enqueueByTrackId(roomId, track.source, track.source_id)
                    }
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onLibraryChanged={() => setLibraryRefreshKey((k) => k + 1)}
              />
            )}

            {activeTab === 'room' && (
              <RoomPane
                api={api}
                snapshot={snapshot}
                actor={actor}
                sourceUrl={serverSourceUrl}
                showYouTube={sources.some((s) => s.id === 'youtube')}
                activeYouTubeVideoId={isYouTube && currentEntry ? currentEntry.track.source_id : null}
                ytObservedStatus={ytObservedStatus}
                ytEnvHints={envHints}
                favoritedKeys={favoritedKeys}
                searchSources={searchSources}
                preferredSourceId={preferredSourceId}
                onChangePreferredSource={handleChangePreferredSource}
                onUpdateSearchSources={handleUpdateSearchSources}
                onToggleFavoriteTrack={(track, entryId, ctx) =>
                  void handleToggleFavoriteTrack(track, entryId, ctx)
                }
                onPlaylistCreated={() => setLibraryRefreshKey((k) => k + 1)}
                onObservedYouTubeStatusChange={handleRoomObservedStatusChange}
                onOpenYouTubeLogin={handleOpenYouTubeLogin}
                onResetInvite={async () => {
                  if (!api || !roomId) return
                  try {
                    await api.resetInvite(roomId)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onSetRole={async (uid, role) => {
                  if (!api || !roomId) return
                  try {
                    await api.setMemberRole(roomId, uid, role)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onKickMember={async (uid) => {
                  if (!api || !roomId) return
                  try {
                    await api.kickMember(roomId, uid)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onTransferOwner={async (uid) => {
                  if (!api || !roomId) return
                  try {
                    await api.transferOwner(roomId, uid)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onUpdateSettings={async (patch: Partial<RoomSettings> & { name?: string }) => {
                  if (!api || !roomId) return
                  try {
                    await api.updateSettings(roomId, patch)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onGrantDJ={async (uid, minutes, coDJ) => {
                  if (!api || !roomId) return
                  try {
                    await api.grantDJ(roomId, uid, minutes, coDJ)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onEndDJ={async (uid) => {
                  if (!api || !roomId) return
                  try {
                    await api.endDJ(roomId, uid)
                  } catch (err) {
                    throw new Error(formatApiErrorMessage(err))
                  }
                }}
                onClearCredentials={() => {
                  wsClientRef.current?.disconnect()
                  clearStoredCredentials()
                  setToken(undefined)
                  setRoomId(undefined)
                  setMe(null)
                  setRoomState(INITIAL_ROOM_STATE)
                  setAuthError(null)
                }}
              />
            )}
          </section>
        </main>

        {showMiniPlayer && currentTrack && (
          <div className="mini-player" data-testid="mobile-mini-player" aria-label="正在播放快捷条">
            <div className="mini-player-progress" aria-hidden="true">
              <div
                className="mini-player-progress-fill"
                style={{ transform: `scaleX(${progressPct / 100})` }}
              />
            </div>
            <div className="mini-player-inner">
              <button
                type="button"
                className="mini-player-main"
                onClick={() => setMobileTab('now')}
                aria-label={`回到正在播放：${currentTrack.title}`}
              >
                <div className="mini-player-thumb">
                  {currentTrack.cover_url ? (
                    <img
                      src={currentTrack.cover_url}
                      alt=""
                      referrerPolicy="no-referrer"
                    />
                  ) : (
                    <Music size={18} />
                  )}
                </div>
                <div className="mini-player-text">
                  <div className="mini-player-title">{currentTrack.title}</div>
                  <div className="mini-player-sub tnum">
                    <span>{currentTrack.artist}</span>
                    <span>
                      {' · '}
                      {playbackStatus === 'paused'
                        ? '已暂停'
                        : durationSec !== null
                          ? `${formatTime(shownPosition)} / ${formatTime(durationSec)}`
                          : formatTime(shownPosition)}
                    </span>
                  </div>
                </div>
              </button>

              <div className="mini-player-actions">
                {playbackPerm.allowed && (
                  <button
                    type="button"
                    className="icon-btn mini-player-btn"
                    data-testid="mini-player-playpause"
                    aria-label={playbackStatus === 'playing' ? '暂停' : '继续'}
                    onClick={() => void handleTogglePlayPause()}
                  >
                    {playbackStatus === 'playing' ? <Pause size={18} /> : <Play size={18} />}
                  </button>
                )}
                {directSkipPerm.allowed ? (
                  <button
                    type="button"
                    className="icon-btn mini-player-btn"
                    data-testid="mini-player-skip"
                    aria-label="切歌"
                    onClick={() => void handleSkip()}
                  >
                    <SkipForward size={18} />
                  </button>
                ) : (
                  <button
                    type="button"
                    className="icon-btn mini-player-btn"
                    data-testid="mini-player-vote-skip"
                    disabled={!votePerm.allowed}
                    aria-label={alreadyVoted ? '已投切歌' : '投票切歌'}
                    onClick={() => void handleVoteSkip()}
                  >
                    <FastForward size={18} />
                  </button>
                )}
              </div>
            </div>
          </div>
        )}

        {showBottomNav && (
          <nav
            className="mobile-bottom-nav"
            role="tablist"
            aria-label="功能视图"
            data-testid="mobile-bottom-nav"
          >
            {MOBILE_TABS.map((tab) => {
              const selected = mobileTab === tab.id
              const Icon =
                tab.id === 'now'
                  ? Disc3
                  : tab.id === 'lyrics'
                    ? FileText
                  : tab.id === 'queue'
                    ? ListMusic
                    : tab.id === 'request'
                      ? Search
                      : tab.id === 'library'
                        ? Heart
                        : Settings2
              return (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  className={`mobile-nav-btn ${selected ? 'mobile-nav-btn--active' : ''}`}
                  onClick={() => {
                    if (tab.id === 'now') {
                      setMobileTab('now')
                    } else {
                      selectPanelTab(tab.id)
                    }
                  }}
                >
                  <span className="mobile-nav-icon">
                    <Icon size={20} />
                    {tab.id === 'queue' && pendingQueue.length > 0 && (
                      <span className="mobile-nav-count tnum" aria-hidden="true">
                        {pendingQueue.length > 99 ? '99+' : pendingQueue.length}
                      </span>
                    )}
                  </span>
                  <span className="mobile-nav-label">
                    {tab.label}
                    {tab.id === 'queue' && pendingQueue.length > 0 ? (
                      <span className="sr-only"> ({pendingQueue.length})</span>
                    ) : null}
                  </span>
                </button>
              )
            })}
          </nav>
        )}
      </div>
    </div>
  )
}
