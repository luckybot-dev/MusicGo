import { describe, expect, test } from 'bun:test'
import {
  computeClockOffsetMs,
  estimatePlaybackPosition,
  formatTime,
  shouldCalibratePlayer,
} from './playbackSync'
import type { PlaybackState } from '../types/api'

describe('playbackSync', () => {
  test('computeClockOffsetMs accounts for symmetric RTT midpoint', () => {
    // local send 1000, recv 1200 -> midpoint 1100; server 1600 -> offset +500ms
    expect(computeClockOffsetMs(1000, 1200, 1600)).toBe(500)
    // server behind local clock by 300ms
    expect(computeClockOffsetMs(2000, 2100, 1750)).toBe(-300)
  })

  test('estimatePlaybackPosition extrapolates playing track from base_position_sec and base_at', () => {
    const baseAt = '2026-12-02T15:00:00.000Z'
    const playback: PlaybackState = {
      entry_id: 'e_1',
      entry: null,
      status: 'playing',
      position_sec: 30,
      duration_sec: 200,
      base_position_sec: 30,
      base_at: baseAt,
      started_at: baseAt,
    }
    const serverNowMs = Date.parse(baseAt) + 12500
    expect(estimatePlaybackPosition(playback, serverNowMs)).toBeCloseTo(42.5, 3)

    // Clamps to duration_sec
    const pastEndMs = Date.parse(baseAt) + 300000
    expect(estimatePlaybackPosition(playback, pastEndMs)).toBe(200)
  })

  test('estimatePlaybackPosition freezes paused track and zeros idle track', () => {
    const paused: PlaybackState = {
      entry_id: 'e_1',
      entry: null,
      status: 'paused',
      position_sec: 47.2,
      duration_sec: 180,
      base_position_sec: 47.2,
      base_at: null,
      started_at: '2026-12-02T14:59:00.000Z',
    }
    expect(estimatePlaybackPosition(paused, Date.now() + 99999)).toBeCloseTo(47.2, 3)

    const idle: PlaybackState = {
      entry_id: null,
      entry: null,
      status: 'idle',
      position_sec: 0,
      duration_sec: null,
      base_position_sec: 0,
      base_at: null,
      started_at: null,
    }
    expect(estimatePlaybackPosition(idle, Date.now())).toBe(0)
  })

  test('estimatePlaybackPosition handles unknown duration (null)', () => {
    const baseAt = '2026-12-02T15:00:00.000Z'
    const playback: PlaybackState = {
      entry_id: 'e_live',
      entry: null,
      status: 'playing',
      position_sec: 10,
      duration_sec: null,
      base_position_sec: 10,
      base_at: baseAt,
      started_at: baseAt,
    }
    expect(estimatePlaybackPosition(playback, Date.parse(baseAt) + 600000)).toBeCloseTo(610, 3)
  })

  test('shouldCalibratePlayer enforces drift threshold and cooldown', () => {
    expect(
      shouldCalibratePlayer({
        actualSec: 40.5,
        expectedSec: 41.2,
        thresholdSec: 1.8,
        lastCalibratedAtMs: 0,
        nowMs: 10000,
      }),
    ).toBe(false)

    expect(
      shouldCalibratePlayer({
        actualSec: 40.0,
        expectedSec: 42.1,
        thresholdSec: 1.8,
        lastCalibratedAtMs: 5000,
        nowMs: 10000,
      }),
    ).toBe(true)

    // Cooldown prevents repeated seek jitter
    expect(
      shouldCalibratePlayer({
        actualSec: 40.0,
        expectedSec: 45.0,
        thresholdSec: 1.8,
        lastCalibratedAtMs: 9000,
        nowMs: 10000,
        cooldownMs: 2500,
      }),
    ).toBe(false)
  })

  test('formatTime formats M:SS, H:MM:SS, and null durations', () => {
    expect(formatTime(null)).toBe('--:--')
    expect(formatTime(0)).toBe('0:00')
    expect(formatTime(65)).toBe('1:05')
    expect(formatTime(3661)).toBe('1:01:01')
  })
})
