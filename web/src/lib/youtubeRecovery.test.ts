import { describe, expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { YouTubeRecoveryCard } from '../components/YouTubeRecoveryCard'
import { YouTubeRoomSection } from '../components/YouTubeRoomSection'
import {
  beginRecoveryRetry,
  buildAlternativeSearchQuery,
  buildYouTubeLoginUrl,
  buildYouTubeWatchUrl,
  classifyRecoveryScenario,
  decidePlayPauseAction,
  formatCountdownSec,
  formatYouTubeSkipNotice,
  getYouTubeEnvHints,
  hasRecentYouTubePlayback,
  isAutoReportYouTubeError,
  isIpHostname,
  isRecoverableYouTubeError,
  isRecoveryDeadlineDue,
  isSafariBrowser,
  markRecoveryLoginClicked,
  markRecoveryTimeoutReported,
  RECENT_YT_SUCCESS_TTL_MS,
  recordRecentYouTubePlayback,
  startYouTubeRecovery,
  type StorageLike,
  UNATTENDED_REPORT_TIMEOUT_MS,
} from './youtubeRecovery'

function makeMemoryStorage(): StorageLike {
  const map = new Map<string, string>()
  return {
    getItem: (k) => map.get(k) ?? null,
    setItem: (k, v) => {
      map.set(k, v)
    },
    removeItem: (k) => {
      map.delete(k)
    },
  }
}

describe('youtubeRecovery', () => {
  test('classifies 101/150 as recoverable, narrows auto-report to 100/2, and uses accurate vote phrasing', () => {
    expect(isRecoverableYouTubeError(101)).toBe(true)
    expect(isRecoverableYouTubeError(150)).toBe(true)
    expect(isRecoverableYouTubeError(100)).toBe(false)
    expect(isRecoverableYouTubeError(2)).toBe(false)
    expect(isRecoverableYouTubeError(5)).toBe(false)
    expect(isRecoverableYouTubeError(null)).toBe(false)

    expect(isAutoReportYouTubeError(100)).toBe(true)
    expect(isAutoReportYouTubeError(2)).toBe(true)
    expect(isAutoReportYouTubeError(5)).toBe(false)
    expect(isAutoReportYouTubeError(101)).toBe(false)
    expect(isAutoReportYouTubeError(150)).toBe(false)
    expect(isAutoReportYouTubeError(null)).toBe(false)

    const msg100 = formatYouTubeSkipNotice('Crab Rave', 100)
    expect(msg100).toContain('Crab Rave')
    expect(msg100).toContain('100')
    expect(msg100).toContain('投出「无法播放」切歌票')
    expect(msg100).not.toContain('已跳过')

    const msg2 = formatYouTubeSkipNotice('Test Song', 2)
    expect(msg2).toContain('Test Song')
    expect(msg2).toContain('错误码 2')
    expect(msg2).toContain('投出「无法播放」切歌票')
  })

  test('builds exact Google ServiceLogin continue URL for video and idle state', () => {
    expect(buildYouTubeWatchUrl('LDU_Txk06tM')).toBe(
      'https://www.youtube.com/watch?v=LDU_Txk06tM',
    )
    expect(buildYouTubeLoginUrl('LDU_Txk06tM')).toBe(
      'https://accounts.google.com/ServiceLogin?service=youtube&continue=https%3A%2F%2Fwww.youtube.com%2Fwatch%3Fv%3DLDU_Txk06tM',
    )
    expect(buildYouTubeLoginUrl(null)).toBe(
      'https://accounts.google.com/ServiceLogin?service=youtube&continue=https%3A%2F%2Fwww.youtube.com%2F',
    )
  })

  test('holds 150 error for 2-minute countdown, resets on login/manual retry, and reports once at timeout', () => {
    const t0 = 1_000_000
    let state = startYouTubeRecovery(null, {
      entryId: 'e_crab',
      videoId: 'LDU_Txk06tM',
      title: 'Crab Rave',
      errorCode: 150,
      message: 'err 150',
      nowMs: t0,
    })

    expect(state.reportedUnplayable).toBe(false)
    expect(state.deadlineMs).toBe(t0 + UNATTENDED_REPORT_TIMEOUT_MS)
    expect(formatCountdownSec(state.deadlineMs - t0)).toBe('2:00')
    expect(isRecoveryDeadlineDue(state, t0 + 119_999)).toBe(false)

    // Clicking Login cancels old timer and restarts 2-minute countdown
    const tLogin = t0 + 90_000
    state = markRecoveryLoginClicked(state, tLogin)!
    expect(state.deadlineMs).toBe(tLogin + UNATTENDED_REPORT_TIMEOUT_MS)
    expect(isRecoveryDeadlineDue(state, t0 + 120_000)).toBe(false)
    expect(isRecoveryDeadlineDue(state, tLogin + 119_000)).toBe(false)

    // Returning from login window (focus + visibilitychange) rebuilds player at most once
    const tReturn = tLogin + 15_000
    const firstReturn = beginRecoveryRetry(state, tReturn, 'return')
    expect(firstReturn.shouldRebuild).toBe(true)
    expect(firstReturn.nextState?.retryCount).toBe(1)
    expect(firstReturn.nextState?.awaitingReturnRetry).toBe(false)

    // Duplicate visibilitychange/focus event must NOT trigger another rebuild
    const dupReturn = beginRecoveryRetry(firstReturn.nextState, tReturn + 1, 'return')
    expect(dupReturn.shouldRebuild).toBe(false)

    // If rebuilt player hits 150 again, keep awaitingReturnRetry=false and keep deadlineMs
    state = startYouTubeRecovery(firstReturn.nextState, {
      entryId: 'e_crab',
      videoId: 'LDU_Txk06tM',
      title: 'Crab Rave',
      errorCode: 150,
      message: 'still blocked',
      nowMs: tReturn + 800,
    })
    expect(state.isRetrying).toBe(false)
    expect(state.awaitingReturnRetry).toBe(false)
    expect(state.deadlineMs).toBe(tReturn + UNATTENDED_REPORT_TIMEOUT_MS)

    // Further focus events do NOT loop retries
    expect(beginRecoveryRetry(state, tReturn + 5000, 'return').shouldRebuild).toBe(false)

    // Manual retry resets countdown
    const tManual = tReturn + 10_000
    const manual = beginRecoveryRetry(state, tManual, 'manual')
    expect(manual.shouldRebuild).toBe(true)
    state = manual.nextState!
    expect(state.deadlineMs).toBe(tManual + UNATTENDED_REPORT_TIMEOUT_MS)

    // Timeout triggers report at most once
    expect(isRecoveryDeadlineDue(state, state.deadlineMs)).toBe(true)
    state = markRecoveryTimeoutReported(state)!
    expect(state.reportedUnplayable).toBe(true)
    expect(isRecoveryDeadlineDue(state, state.deadlineMs + 60_000)).toBe(false)
  })

  test('detects Safari and IP hostnames accurately for truthful environment hints', () => {
    const safariMac =
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15'
    const safariIos =
      'Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1'
    const chromeMac =
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36'
    const edgeMac =
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36 Edg/125.0.0.0'

    expect(isSafariBrowser(safariMac)).toBe(true)
    expect(isSafariBrowser(safariIos)).toBe(true)
    expect(isSafariBrowser(chromeMac)).toBe(false)
    expect(isSafariBrowser(edgeMac)).toBe(false)

    expect(isIpHostname('192.0.2.10')).toBe(true)
    expect(isIpHostname('127.0.0.1')).toBe(true)
    expect(isIpHostname('[::1]')).toBe(true)
    expect(isIpHostname('music.example.com')).toBe(false)
    expect(isIpHostname('localhost')).toBe(false)

    const hints = getYouTubeEnvHints({ userAgent: safariMac, hostname: '192.0.2.10' })
    expect(hints.isSafari).toBe(true)
    expect(hints.isIpAddress).toBe(true)
    expect(hints.accountNotice).toContain('拿不到也不会保存')
    expect(hints.warnings.some((w) => w.includes('Chrome 或 Edge'))).toBe(true)
    expect(hints.warnings.some((w) => w.includes('域名'))).toBe(true)

    const cleanHints = getYouTubeEnvHints({ userAgent: chromeMac, hostname: 'music.example.com' })
    expect(cleanHints.warnings).toEqual([])
  })

  test('renders three distinct recovery prompt modes: IP origin, domain unauthenticated, and domain after-login rejected', () => {
    const baseState = startYouTubeRecovery(null, {
      entryId: 'e_dfzz',
      videoId: 'vRG919KG4vc',
      title: '羅大佑 - 東方之珠',
      artist: 'jaytew1970',
      errorCode: 150,
      message: 'err 150',
      nowMs: 1_000_000,
    })

    // Mode 1: IP address open -> primary prompt is "用域名打开本页"; login kept secondary; NO switch-version button
    const ipHints = getYouTubeEnvHints({
      userAgent: 'Chrome/125.0.0.0 Safari/537.36',
      hostname: '192.0.2.10',
    })
    expect(
      classifyRecoveryScenario({
        isIpAddress: true,
        recovery: baseState,
        hasRecentYouTubeSuccess: true,
      }),
    ).toBe('ip_origin')

    const ipHtml = renderToStaticMarkup(
      createElement(YouTubeRecoveryCard, {
        recovery: baseState,
        nowMs: 1_030_000,
        envHints: ipHints,
        hasRecentYouTubeSuccess: true,
        reportBusy: false,
        onOpenLogin: () => {},
        onRetryPlay: () => {},
        onJumpToSwitchVersion: () => {},
        onReportUnplayable: () => {},
      }),
    )
    expect(ipHtml).toContain('请用域名打开本页')
    expect(ipHtml).toContain('192.0.2.10')
    expect(ipHtml).toContain('data-testid="yt-login-btn"')
    expect(ipHtml).toMatch(/class="secondary-btn"[^>]*data-testid="yt-login-btn"/)
    expect(ipHtml).toContain('登录 YouTube')
    expect(ipHtml).toContain('重试播放')
    expect(ipHtml).toContain('在 YouTube 打开')
    expect(ipHtml).toContain('我这里放不了，投票切歌')
    expect(ipHtml).toContain('1:30')
    expect(ipHtml).toContain('https://www.youtube.com/watch?v=vRG919KG4vc')
    expect(ipHtml).toContain('拿不到也不会保存')
    expect(ipHtml).not.toContain('data-testid="yt-switch-version-btn"')
    expect(ipHtml).not.toContain('这个版本可能不让站外播放')

    // Safari hint renders truthfully alongside recovery actions
    const safariDomainHints = getYouTubeEnvHints({
      userAgent:
        'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15',
      hostname: 'music.example.com',
    })
    const safariHtml = renderToStaticMarkup(
      createElement(YouTubeRecoveryCard, {
        recovery: baseState,
        nowMs: 1_030_000,
        envHints: safariDomainHints,
        hasRecentYouTubeSuccess: false,
        reportBusy: false,
        onOpenLogin: () => {},
        onRetryPlay: () => {},
        onJumpToSwitchVersion: () => {},
        onReportUnplayable: () => {},
      }),
    )
    expect(safariHtml).toContain('Chrome 或 Edge')

    // Mode 2: Domain hostname + NOT logged in yet -> prompt login (primary), NO switch-version button yet
    const domainHints = getYouTubeEnvHints({
      userAgent: 'Chrome/125.0.0.0 Safari/537.36',
      hostname: 'music.example.com',
    })
    expect(
      classifyRecoveryScenario({
        isIpAddress: false,
        recovery: baseState,
        hasRecentYouTubeSuccess: false,
      }),
    ).toBe('domain_unauthenticated')

    const domainUnauthHtml = renderToStaticMarkup(
      createElement(YouTubeRecoveryCard, {
        recovery: baseState,
        nowMs: 1_010_000,
        envHints: domainHints,
        hasRecentYouTubeSuccess: false,
        reportBusy: false,
        onOpenLogin: () => {},
        onRetryPlay: () => {},
        onJumpToSwitchVersion: () => {},
        onReportUnplayable: () => {},
      }),
    )
    expect(domainUnauthHtml).toContain('可能需要登录验证')
    expect(domainUnauthHtml).toMatch(/class="primary-btn"[^>]*data-testid="yt-login-btn"/)
    expect(domainUnauthHtml).not.toContain('data-testid="yt-switch-version-btn"')
    expect(domainUnauthHtml).not.toContain('这个版本可能不让站外播放')

    // Mode 3a: Domain hostname + logged in (after login-retry) -> switch-version (secondary) with after-login copy
    const afterLogin = markRecoveryLoginClicked(baseState, 1_005_000)!
    const retried = beginRecoveryRetry(afterLogin, 1_008_000, 'return').nextState!
    const failedAfterLogin = startYouTubeRecovery(retried, {
      entryId: 'e_dfzz',
      videoId: 'vRG919KG4vc',
      title: '羅大佑 - 東方之珠',
      artist: 'jaytew1970',
      errorCode: 150,
      message: 'err 150',
      nowMs: 1_009_000,
    })
    expect(
      classifyRecoveryScenario({
        isIpAddress: false,
        recovery: failedAfterLogin,
        hasRecentYouTubeSuccess: false,
      }),
    ).toBe('domain_embed_restricted')
    expect(
      classifyRecoveryScenario({
        isIpAddress: false,
        recovery: baseState,
        hasRecentYouTubeSuccess: true,
      }),
    ).toBe('domain_embed_restricted')

    const domainRestrictedHtml = renderToStaticMarkup(
      createElement(YouTubeRecoveryCard, {
        recovery: failedAfterLogin,
        nowMs: 1_010_000,
        envHints: domainHints,
        hasRecentYouTubeSuccess: false,
        reportBusy: false,
        onOpenLogin: () => {},
        onRetryPlay: () => {},
        onJumpToSwitchVersion: () => {},
        onReportUnplayable: () => {},
      }),
    )
    expect(domainRestrictedHtml).toContain('这个版本可能不让站外播放')
    expect(domainRestrictedHtml).toContain('登录后仍无法内嵌播放')
    expect(domainRestrictedHtml).toContain('data-testid="yt-switch-version-btn"')
    expect(domainRestrictedHtml).toMatch(/class="secondary-btn"[^>]*data-testid="yt-switch-version-btn"/)
    expect(domainRestrictedHtml).toContain('换个版本')

    // Mode 3b: Domain hostname + recent YouTube playback success without clicking login -> truthful non-login copy
    const recentSuccessRestrictedHtml = renderToStaticMarkup(
      createElement(YouTubeRecoveryCard, {
        recovery: baseState,
        nowMs: 1_010_000,
        envHints: domainHints,
        hasRecentYouTubeSuccess: true,
        reportBusy: false,
        onOpenLogin: () => {},
        onRetryPlay: () => {},
        onJumpToSwitchVersion: () => {},
        onReportUnplayable: () => {},
      }),
    )
    expect(recentSuccessRestrictedHtml).toContain('这个版本可能不让站外播放')
    expect(recentSuccessRestrictedHtml).toContain('本页其他 YouTube 视频可正常播放')
    expect(recentSuccessRestrictedHtml).not.toContain('登录后仍无法内嵌播放')
    expect(recentSuccessRestrictedHtml).toContain('data-testid="yt-switch-version-btn"')

    // Permanent Room tab YouTube section still renders cleanly when idle
    const idleRoomHtml = renderToStaticMarkup(
      createElement(YouTubeRoomSection, {
        activeYouTubeVideoId: null,
        observedStatus: { kind: 'untested' },
        envHints: ipHints,
        onObservedStatusChange: () => {},
        onOpenYouTubeLogin: () => {},
      }),
    )
    expect(idleRoomHtml).toContain('YouTube 播放')
    expect(idleRoomHtml).toContain('尚未检测')
    expect(idleRoomHtml).toContain('登录 YouTube')
    expect(idleRoomHtml).toContain('检测能否播放')
    expect(idleRoomHtml).toContain('M7lc1UVf-VE')
    expect(idleRoomHtml).toContain('192.0.2.10')
  })

  test('cleans alternative search query and tracks 24h recent YouTube playback cleanly', () => {
    expect(
      buildAlternativeSearchQuery({
        title: '羅大佑 - 東方之珠 【高音質完整版】 [HD]',
        artist: '某个人上传频道',
      }),
    ).toBe('羅大佑 東方之珠')

    expect(
      buildAlternativeSearchQuery({
        title: '東方之珠 (Official Music Video)',
        artist: '羅大佑 - Topic',
      }),
    ).toBe('東方之珠 羅大佑')

    const storage = makeMemoryStorage()
    const t0 = 5_000_000
    expect(hasRecentYouTubePlayback(t0, storage)).toBe(false)
    recordRecentYouTubePlayback(t0, storage)
    expect(hasRecentYouTubePlayback(t0 + 60_000, storage)).toBe(true)
    expect(hasRecentYouTubePlayback(t0 + RECENT_YT_SUCCESS_TTL_MS + 1, storage)).toBe(false)
  })

  test('decidePlayPauseAction issues pause on first click even while autoplayBlocked is true', () => {
    expect(
      decidePlayPauseAction({
        playbackStatus: 'playing',
        trackSource: 'youtube',
        autoplayBlocked: true,
      }),
    ).toEqual({
      kind: 'pause',
      unlockYouTubeAudio: false,
    })

    expect(
      decidePlayPauseAction({
        playbackStatus: 'paused',
        trackSource: 'youtube',
        autoplayBlocked: true,
      }),
    ).toEqual({
      kind: 'resume',
      unlockYouTubeAudio: true,
    })
  })
})
