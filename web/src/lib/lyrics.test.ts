import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, test } from 'bun:test'
import { RoomPane } from '../components/RoomPane'
import type { RoomSnapshot, ServerLyricsResponse } from '../types/api'
import { MusicGoApiError } from './apiClient'
import { getYouTubeEnvHints } from './youtubeRecovery'
import {
  computeWordProgress,
  convertServerLyrics,
  findActiveLyricIndex,
  formatLyricsSourceLabel,
  getLyricsErrorRetryPolicy,
  parseLyrics,
  pickBestLrclibCandidate,
  sanitizeSourceUrl,
  type LrclibRecord,
} from './lyrics'

describe('lyrics', () => {
  test('parseLyrics parses synced LRC, multi-timestamps, offset tag, and merges translations', () => {
    const lrc = [
      '[ti:Demo]',
      '[offset:+500]',
      '[00:05.00]Line one',
      '[00:05.00]第一行翻译',
      '[00:12.345][00:40.00]Repeated chorus',
    ].join('\n')

    const parsed = parseLyrics(lrc)
    expect(parsed.mode).toBe('synced')
    expect(parsed.lrcOffsetSec).toBe(0.5)
    expect(parsed.lines).toEqual([
      { timeSec: 5, text: 'Line one', translation: '第一行翻译' },
      { timeSec: 12.345, text: 'Repeated chorus' },
      { timeSec: 40, text: 'Repeated chorus' },
    ])
  })

  test('parseLyrics falls back to plain lyrics and none mode', () => {
    const plain = parseLyrics('', 'Verse 1\n\nChorus')
    expect(plain.mode).toBe('plain')
    expect(plain.plainLines).toEqual(['Verse 1', 'Chorus'])

    const none = parseLyrics('', '')
    expect(none.mode).toBe('none')
  })

  test('findActiveLyricIndex locates current line with offset adjustment', () => {
    const parsed = parseLyrics('[00:10.00]A\n[00:20.00]B\n[00:30.00]C')
    expect(findActiveLyricIndex(parsed.lines, 5)).toBe(-1)
    expect(findActiveLyricIndex(parsed.lines, 10)).toBe(0)
    expect(findActiveLyricIndex(parsed.lines, 19.9)).toBe(0)
    expect(findActiveLyricIndex(parsed.lines, 20)).toBe(1)
    expect(findActiveLyricIndex(parsed.lines, 45)).toBe(2)

    // +0.5s offset advances line earlier: at 19.6s + 0.5s = 20.1s -> line B
    expect(findActiveLyricIndex(parsed.lines, 19.6, 0.5)).toBe(1)
  })

  test('pickBestLrclibCandidate matches accurately and rejects wrong song or large duration mismatch', () => {
    const track = {
      title: 'Never Gonna Give You Up (Official Video)',
      artist: 'Rick Astley',
      duration_sec: 212,
    }
    const candidates: LrclibRecord[] = [
      {
        id: 1,
        trackName: 'Never Gonna Give You Up',
        artistName: 'Somebody Else Cover',
        duration: 212,
        instrumental: false,
        plainLyrics: 'wrong artist',
        syncedLyrics: '[00:01.00]wrong artist',
      },
      {
        id: 2,
        trackName: 'Never Gonna Give You Up',
        artistName: 'Rick Astley',
        duration: 245, // > 5s off
        instrumental: false,
        plainLyrics: 'wrong duration',
        syncedLyrics: '[00:01.00]wrong duration',
      },
      {
        id: 3,
        trackName: 'Never Gonna Give You Up',
        artistName: 'Rick Astley',
        duration: 213,
        instrumental: false,
        plainLyrics: 'We are no strangers to love',
        syncedLyrics: '[00:18.00]We are no strangers to love',
      },
    ]

    expect(pickBestLrclibCandidate(candidates, track)?.id).toBe(3)
    expect(pickBestLrclibCandidate(candidates.slice(0, 2), track)).toBeNull()
  })

  test('convertServerLyrics handles timed word lyrics, line-only lyrics, none, and unavailable', () => {
    const foundTimed: ServerLyricsResponse = {
      entry_id: 'e_1',
      status: 'found',
      source: 'netease',
      lines: [
        {
          at_ms: 12000,
          end_ms: 15500,
          text: '春日影',
          translation: '春日之影',
          timed: true,
          words: [
            { text: '春', start_ms: 12000, end_ms: 12500 },
            { text: '日', start_ms: 12500, end_ms: 13000 },
            { text: '影', start_ms: 13000, end_ms: 14000 },
          ],
        },
        {
          at_ms: 16000,
          end_ms: 20000,
          text: 'Line synced only',
          translation: '',
          timed: false,
          // Estimated words on timed=false should NOT trigger word-level highlight
          words: [{ text: 'Line ', start_ms: 16000, end_ms: 18000 }],
        },
      ],
    }

    const converted = convertServerLyrics(foundTimed)
    expect(converted.mode).toBe('synced')
    expect(converted.lines.length).toBe(2)
    expect(converted.lines[0].timeSec).toBe(12)
    expect(converted.lines[0].translation).toBe('春日之影')
    expect(converted.lines[0].timed).toBe(true)
    expect(converted.lines[0].words?.length).toBe(3)

    expect(converted.lines[1].timed).toBe(false)
    expect(converted.lines[1].words).toBeUndefined()
    expect(converted.lines[1].translation).toBeUndefined()

    expect(
      convertServerLyrics({ entry_id: 'e_1', status: 'none', source: '', lines: [] }).mode,
    ).toBe('none')
    expect(
      convertServerLyrics({ entry_id: 'e_1', status: 'unavailable', source: '', lines: [] }).mode,
    ).toBe('none')
  })

  test('computeWordProgress interpolates smoothly and respects reducedMotion', () => {
    const word = { start_ms: 1000, end_ms: 2000 }
    expect(computeWordProgress(word, 900)).toBe(0)
    expect(computeWordProgress(word, 1000)).toBe(0)
    expect(computeWordProgress(word, 1500)).toBe(0.5)
    expect(computeWordProgress(word, 2100)).toBe(1)

    // reducedMotion snaps cleanly without per-frame interpolation
    expect(computeWordProgress(word, 999, true)).toBe(0)
    expect(computeWordProgress(word, 1000, true)).toBe(1)

    // Zero-span word stays finite
    expect(computeWordProgress({ start_ms: 3000, end_ms: 3000 }, 3025)).toBe(0.5)
  })

  test('formatLyricsSourceLabel and sanitizeSourceUrl handle AGPL link safety', () => {
    expect(formatLyricsSourceLabel('netease')).toBe('网易云音乐')
    expect(formatLyricsSourceLabel('qq')).toBe('QQ 音乐')
    expect(formatLyricsSourceLabel('lrclib')).toBe('LRCLIB')
    expect(formatLyricsSourceLabel('')).toBe('')

    expect(sanitizeSourceUrl('https://github.com/example/musicgo')).toBe(
      'https://github.com/example/musicgo',
    )
    expect(sanitizeSourceUrl('http://git.local/musicgo')).toBe('http://git.local/musicgo')
    expect(sanitizeSourceUrl('javascript:alert(1)')).toBeNull()
    expect(sanitizeSourceUrl('')).toBeNull()
    expect(sanitizeSourceUrl('not-a-url')).toBeNull()

    // Error retry policy: 400 invalid_request & 401/403 do not retry; 429 respects retry_after_seconds
    expect(getLyricsErrorRetryPolicy(new MusicGoApiError(400, 'invalid_request', 'bad'))).toEqual({
      retryable: false,
    })
    expect(getLyricsErrorRetryPolicy(new MusicGoApiError(403, 'forbidden', 'denied'))).toEqual({
      retryable: false,
    })
    expect(
      getLyricsErrorRetryPolicy(
        new MusicGoApiError(429, 'rate_limited', 'slow down', { retry_after_seconds: 12 }),
      ),
    ).toEqual({
      retryable: true,
      retryAfterMs: 12_000,
    })
    expect(getLyricsErrorRetryPolicy(new MusicGoApiError(502, 'source_error', 'upstream'))).toEqual({
      retryable: true,
    })
  })

  test('RoomPane renders configured and default AGPL source links and plain license for unsafe URLs', () => {
    const snapshot: RoomSnapshot = {
      id: 'r_1',
      name: '歌词测试房',
      revision: 1,
      created_at: '2026-12-03T00:00:00Z',
      settings: {
        vote_ratio: 0.5,
        max_pending_human: 5,
        max_pending_agent: 2,
        order_mode: 'fair',
        auto_advance_grace_seconds: 3,
      },
      members: [
        { user_id: 'u_1', kind: 'human', name: '林小满', role: 'owner', joined_at: '2026-12-03T00:00:00Z' },
      ],
      queue: [],
      playback: {
        entry_id: null,
        entry: null,
        status: 'idle',
        position_sec: 0,
        duration_sec: null,
        base_position_sec: 0,
        base_at: null,
        started_at: null,
      },
      votes: { threshold: 1, count: 0, voters: [] },
      online: ['u_1'],
      bindings: [],
      history: [],
    }
    const baseProps = {
      snapshot,
      actor: { userId: 'u_1', kind: 'human' as const, role: 'owner' as const },
      showYouTube: true,
        activeYouTubeVideoId: null,
      ytObservedStatus: { kind: 'untested' as const },
      ytEnvHints: getYouTubeEnvHints({ userAgent: 'Chrome/125.0.0.0', hostname: 'music.example.com' }),
      onObservedYouTubeStatusChange: () => {},
      onOpenYouTubeLogin: () => {},
      onResetInvite: async () => {},
      onSetRole: async () => {},
      onKickMember: async () => {},
      onTransferOwner: async () => {},
      onUpdateSettings: async () => {},
      onGrantDJ: async () => {},
      onEndDJ: async () => {},
      onClearCredentials: () => {},
    }

    const withSourceHtml = renderToStaticMarkup(
      createElement(RoomPane, { ...baseProps, sourceUrl: 'https://github.com/example/musicgo' }),
    )
    expect(withSourceHtml).toContain('data-testid="room-source-link"')
    expect(withSourceHtml).toContain('href="https://github.com/example/musicgo"')
    expect(withSourceHtml).toContain('源码 · AGPL-3.0')

    const defaultSourceHtml = renderToStaticMarkup(
      createElement(RoomPane, { ...baseProps, sourceUrl: null }),
    )
    expect(defaultSourceHtml).toContain('data-testid="room-source-link"')
    expect(defaultSourceHtml).toContain('href="https://github.com/luckybot-dev/MusicGo"')
    expect(defaultSourceHtml).toContain('源码 · AGPL-3.0')

    const unsafeSourceHtml = renderToStaticMarkup(
      createElement(RoomPane, { ...baseProps, sourceUrl: 'javascript:alert(1)' }),
    )
    expect(unsafeSourceHtml).not.toContain('data-testid="room-source-link"')
    expect(unsafeSourceHtml).toContain('data-testid="room-license-text"')
  })
})
