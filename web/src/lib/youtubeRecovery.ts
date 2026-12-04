import { cleanTitleAndArtistForSearch, normalizeTrackField } from './lyrics'
import type { PlaybackStatus, Track } from '../types/api'

export const UNATTENDED_REPORT_TIMEOUT_MS = 120_000
export const SKIP_NOTICE_TTL_MS = 12_000
export const YOUTUBE_DIAGNOSTIC_VIDEO_ID = 'M7lc1UVf-VE'
export const RECENT_YT_SUCCESS_STORAGE_KEY = 'musicgo.yt_recent_success.v1'
export const RECENT_YT_SUCCESS_TTL_MS = 24 * 60 * 60 * 1000

export interface StorageLike {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

export interface YouTubeRecoveryState {
  entryId: string
  videoId: string
  title: string
  artist: string
  errorCode: 101 | 150
  message: string
  startedAtMs: number
  deadlineMs: number
  retryCount: number
  isRetrying: boolean
  awaitingReturnRetry: boolean
  hasAttemptedLogin: boolean
  reportedUnplayable: boolean
}

export interface YouTubeObservedStatus {
  kind: 'untested' | 'playable' | 'blocked'
  code?: number | null
  message?: string
  checkedAtMs?: number
  videoId?: string
}

export interface YouTubeEnvHints {
  hostname: string
  isSafari: boolean
  isIpAddress: boolean
  warnings: string[]
  accountNotice: string
}

export type RecoveryScenario =
  | 'ip_origin'
  | 'domain_unauthenticated'
  | 'domain_embed_restricted'

export interface YouTubeRecoveryCopy {
  scenario: RecoveryScenario
  title: string
  description: string
  loginAsPrimary: boolean
  showSwitchVersion: boolean
}

export function isRecoverableYouTubeError(code?: number | null): code is 101 | 150 {
  return code === 101 || code === 150
}

export function isAutoReportYouTubeError(code?: number | null): code is 100 | 2 {
  return code === 100 || code === 2
}

export function describeYouTubeError(code?: number | null): string {
  switch (code) {
    case 2:
      return 'YouTube 视频参数无效（错误码 2）'
    case 5:
      return 'YouTube HTML5 播放器错误（错误码 5）'
    case 100:
      return '该 YouTube 视频已被删除或设为私密（错误码 100）'
    case 101:
    case 150:
      return `YouTube 拒绝播放此视频（错误码 ${code}）`
    default:
      return typeof code === 'number' ? `YouTube 播放器加载失败（错误码 ${code}）` : 'YouTube 播放器加载失败'
  }
}

export function formatYouTubeSkipNotice(
  title: string,
  code?: number | null,
  fallbackMessage?: string,
): string {
  const safeTitle = title.trim() || '当前曲目'
  const reason = typeof code === 'number' ? describeYouTubeError(code) : fallbackMessage || '播放器无法加载'
  return `已就《${safeTitle}》投出「无法播放」切歌票：${reason}`
}

export function buildYouTubeWatchUrl(videoId: string): string {
  return `https://www.youtube.com/watch?v=${encodeURIComponent(videoId)}`
}

export function buildYouTubeLoginUrl(videoId?: string | null): string {
  const trimmed = videoId?.trim()
  const continueTarget = trimmed ? buildYouTubeWatchUrl(trimmed) : 'https://www.youtube.com/'
  const params = new URLSearchParams({
    service: 'youtube',
    continue: continueTarget,
  })
  return `https://accounts.google.com/ServiceLogin?${params.toString()}`
}

export function isSafariBrowser(userAgent: string): boolean {
  if (!userAgent) return false
  const hasSafari = /\bSafari\//i.test(userAgent) && /\bAppleWebKit\//i.test(userAgent)
  if (!hasSafari) return false
  return !/(Chrome|Chromium|CriOS|Edg|EdgA|EdgiOS|FxiOS|OPR|OPT|SamsungBrowser|Brave|Vivaldi)\//i.test(
    userAgent,
  )
}

export function isIpHostname(hostname: string): boolean {
  const clean = hostname.trim().replace(/^\[|\]$/g, '')
  if (!clean) return false

  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(clean)) {
    return clean.split('.').every((part) => {
      const n = Number(part)
      return n >= 0 && n <= 255
    })
  }

  if (clean.includes(':') && /^[0-9a-fA-F:.]+$/.test(clean)) {
    return true
  }

  return false
}

export function getYouTubeEnvHints(params?: {
  userAgent?: string
  hostname?: string
}): YouTubeEnvHints {
  const ua =
    params?.userAgent ?? (typeof navigator !== 'undefined' ? navigator.userAgent : '')
  const hostname =
    params?.hostname ?? (typeof window !== 'undefined' ? window.location.hostname : '')

  const safari = isSafariBrowser(ua)
  const ip = isIpHostname(hostname)
  const warnings: string[] = []

  if (safari) {
    warnings.push(
      '检测到当前为 Safari 浏览器：Safari 默认阻止跨站 Cookie，YouTube 登录状态可能无法带入内嵌播放器，建议改用 Chrome 或 Edge。',
    )
  }
  if (ip) {
    warnings.push(
      `当前正通过 IP 地址（${hostname}）访问页面：YouTube 会对 IP 来源限制站外内嵌播放（即使已登录也会显示 Video unavailable），请改用绑定当前服务的域名打开。`,
    )
  }

  return {
    hostname,
    isSafari: safari,
    isIpAddress: ip,
    warnings,
    accountNotice:
      '本页面拿不到也不会保存你的 YouTube 账号与 Cookie；登录状态仅在当前设备、当前浏览器内有效。',
  }
}

export function formatCountdownSec(remainingMs: number): string {
  const totalSec = Math.max(0, Math.ceil(remainingMs / 1000))
  const mins = Math.floor(totalSec / 60)
  const secs = totalSec % 60
  return `${mins}:${String(secs).padStart(2, '0')}`
}

export function startYouTubeRecovery(
  prev: YouTubeRecoveryState | null,
  params: {
    entryId: string
    videoId: string
    title: string
    artist?: string
    errorCode: 101 | 150
    message: string
    nowMs: number
    timeoutMs?: number
    alreadyReported?: boolean
  },
): YouTubeRecoveryState {
  const timeoutMs = params.timeoutMs ?? UNATTENDED_REPORT_TIMEOUT_MS
  const artist = params.artist ?? prev?.artist ?? ''
  if (prev && prev.entryId === params.entryId) {
    return {
      ...prev,
      videoId: params.videoId,
      title: params.title,
      artist,
      errorCode: params.errorCode,
      message: params.message,
      isRetrying: false,
      reportedUnplayable: prev.reportedUnplayable || Boolean(params.alreadyReported),
    }
  }
  return {
    entryId: params.entryId,
    videoId: params.videoId,
    title: params.title,
    artist,
    errorCode: params.errorCode,
    message: params.message,
    startedAtMs: params.nowMs,
    deadlineMs: params.nowMs + timeoutMs,
    retryCount: 0,
    isRetrying: false,
    awaitingReturnRetry: true,
    hasAttemptedLogin: false,
    reportedUnplayable: Boolean(params.alreadyReported),
  }
}

export function markRecoveryLoginClicked(
  state: YouTubeRecoveryState | null,
  nowMs: number,
  timeoutMs = UNATTENDED_REPORT_TIMEOUT_MS,
): YouTubeRecoveryState | null {
  if (!state) return null
  return {
    ...state,
    deadlineMs: nowMs + timeoutMs,
    awaitingReturnRetry: true,
    hasAttemptedLogin: true,
  }
}

export function touchRecoveryActivity(
  state: YouTubeRecoveryState | null,
  nowMs: number,
  timeoutMs = UNATTENDED_REPORT_TIMEOUT_MS,
): YouTubeRecoveryState | null {
  if (!state) return null
  return {
    ...state,
    deadlineMs: nowMs + timeoutMs,
  }
}

export function beginRecoveryRetry(
  state: YouTubeRecoveryState | null,
  nowMs: number,
  source: 'manual' | 'return',
  timeoutMs = UNATTENDED_REPORT_TIMEOUT_MS,
): { nextState: YouTubeRecoveryState | null; shouldRebuild: boolean } {
  if (!state) {
    return { nextState: null, shouldRebuild: false }
  }
  if (source === 'return' && (!state.awaitingReturnRetry || state.isRetrying)) {
    return { nextState: state, shouldRebuild: false }
  }
  return {
    shouldRebuild: true,
    nextState: {
      ...state,
      deadlineMs: nowMs + timeoutMs,
      retryCount: state.retryCount + 1,
      isRetrying: true,
      awaitingReturnRetry: false,
    },
  }
}

export function markRecoveryTimeoutReported(
  state: YouTubeRecoveryState | null,
): YouTubeRecoveryState | null {
  if (!state) return null
  return {
    ...state,
    reportedUnplayable: true,
  }
}

export function isRecoveryDeadlineDue(
  state: YouTubeRecoveryState | null,
  nowMs: number,
): boolean {
  if (!state || state.reportedUnplayable) return false
  return nowMs >= state.deadlineMs
}

export function classifyRecoveryScenario(params: {
  isIpAddress: boolean
  recovery: Pick<YouTubeRecoveryState, 'hasAttemptedLogin' | 'retryCount' | 'isRetrying'>
  hasRecentYouTubeSuccess: boolean
}): RecoveryScenario {
  if (params.isIpAddress) {
    return 'ip_origin'
  }
  const hasConfirmedLogin =
    params.hasRecentYouTubeSuccess ||
    (params.recovery.hasAttemptedLogin &&
      params.recovery.retryCount > 0 &&
      !params.recovery.isRetrying)
  return hasConfirmedLogin ? 'domain_embed_restricted' : 'domain_unauthenticated'
}

export function getYouTubeRecoveryCopy(params: {
  scenario: RecoveryScenario
  hostname: string
  errorCode: 101 | 150
  reportedUnplayable: boolean
  hasAttemptedLogin?: boolean
}): YouTubeRecoveryCopy {
  const votePrefix = params.reportedUnplayable ? '已投出「无法播放」切歌票。' : ''
  switch (params.scenario) {
    case 'ip_origin':
      return {
        scenario: 'ip_origin',
        title: `请用域名打开本页：YouTube 拒绝了 IP 访问（错误码 ${params.errorCode}）`,
        description: `${votePrefix}当前通过 IP 地址（${params.hostname || '当前地址'}）打开。YouTube 会拒绝部分 IP 来源的内嵌播放（即使已登录也会显示 Video unavailable），这类拒播登录或换版本多半无效；仅当左侧播放器明确显示 Sign in / 确认不是机器人 时再点「登录 YouTube」。`,
        loginAsPrimary: false,
        showSwitchVersion: false,
      }
    case 'domain_unauthenticated':
      return {
        scenario: 'domain_unauthenticated',
        title: `YouTube 拒绝播放这首：可能需要登录验证（错误码 ${params.errorCode}）`,
        description: `${votePrefix}请看左侧播放器画面：若显示 Sign in / 确认不是机器人，请点下方「登录 YouTube」，完成登录后回到本页会自动重试一次。`,
        loginAsPrimary: true,
        showSwitchVersion: false,
      }
    case 'domain_embed_restricted':
      return {
        scenario: 'domain_embed_restricted',
        title: `这个版本可能不让站外播放（错误码 ${params.errorCode}）`,
        description: params.hasAttemptedLogin
          ? `${votePrefix}当前已通过域名访问，登录后仍无法内嵌播放（上传者可能禁止在第三方站点播放）。可点「换个版本」前往点歌页搜其他版本，或在 YouTube 打开 / 投票切歌。`
          : `${votePrefix}本页其他 YouTube 视频可正常播放，这个版本多半被禁止站外播放。可点「换个版本」前往点歌页搜其他版本，或在 YouTube 打开 / 投票切歌。`,
        loginAsPrimary: false,
        showSwitchVersion: true,
      }
  }
}

export interface PlayPauseDecision {
  kind: 'pause' | 'resume'
  unlockYouTubeAudio: boolean
}

/**
 * Resolves the first-click play/pause action for transport button and Spacebar.
 * Clicking Pause while "开始收听" is shown must always issue pause rather than
 * being swallowed by autoplay unlock.
 */
export function decidePlayPauseAction(params: {
  playbackStatus: PlaybackStatus
  trackSource?: Track['source'] | null
  autoplayBlocked: boolean
}): PlayPauseDecision {
  if (params.playbackStatus === 'playing') {
    return {
      kind: 'pause',
      unlockYouTubeAudio: false,
    }
  }
  return {
    kind: 'resume',
    unlockYouTubeAudio: params.trackSource === 'youtube' && params.autoplayBlocked,
  }
}

function getDefaultStorage(storage?: StorageLike | null): StorageLike | null {
  if (storage !== undefined) return storage
  try {
    return typeof window !== 'undefined' ? window.localStorage : null
  } catch {
    return null
  }
}

const CJK_UPLOAD_NOISE_RE =
  /[([{（【]\s*(?:(?:高音質|高音质|完整版|高清版|官方版|原版|無損|无损|音頻|音频|歌詞|歌词|動態歌詞|动态歌词|純享|纯享|现场|MV|1080P|HD|4K|HQ|KTV)(?:\s*[+\-/|、・·]?\s*)?)+\s*[)\]}）】]/gi

export function buildAlternativeSearchQuery(track: Pick<Track, 'title' | 'artist'>): string {
  const withoutCjkNoise = track.title.replace(CJK_UPLOAD_NOISE_RE, ' ').replace(/\s+/g, ' ').trim()
  const cleaned = cleanTitleAndArtistForSearch({
    title: withoutCjkNoise || track.title,
    artist: track.artist,
  })

  const rawTitleClean = withoutCjkNoise.replace(/\s+/g, ' ').trim()
  const hasExplicitDashArtistSong = /^.+?\s[-–—]\s.+$/.test(cleaned.title)
  const normTitle = normalizeTrackField(cleaned.title)
  const normArtist = normalizeTrackField(cleaned.artist)

  let query = cleaned.title
  if (!hasExplicitDashArtistSong && cleaned.artist && (!normArtist || !normTitle.includes(normArtist))) {
    query = `${cleaned.title} ${cleaned.artist}`.trim()
  } else if (hasExplicitDashArtistSong) {
    query = cleaned.title.replace(/\s[-–—]\s/g, ' ').trim()
  }

  return (query || rawTitleClean || track.title).replace(/\s+/g, ' ').trim()
}

export function hasRecentYouTubePlayback(
  nowMs = Date.now(),
  storage?: StorageLike | null,
): boolean {
  const store = getDefaultStorage(storage)
  if (!store) return false
  try {
    const raw = store.getItem(RECENT_YT_SUCCESS_STORAGE_KEY)
    if (!raw) return false
    const ts = Number(raw)
    if (!Number.isFinite(ts)) return false
    return nowMs - ts < RECENT_YT_SUCCESS_TTL_MS && ts <= nowMs + 60_000
  } catch {
    return false
  }
}

export function recordRecentYouTubePlayback(
  nowMs = Date.now(),
  storage?: StorageLike | null,
): void {
  const store = getDefaultStorage(storage)
  if (!store) return
  try {
    store.setItem(RECENT_YT_SUCCESS_STORAGE_KEY, String(nowMs))
  } catch {
    // Ignore storage errors
  }
}
