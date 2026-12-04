import type { PlaybackState } from '../types/api'

/**
 * Estimates (serverNowMs - localNowMs) from /v1/time round-trip timing.
 */
export function computeClockOffsetMs(
  localSendMs: number,
  localRecvMs: number,
  serverUnixMs: number,
): number {
  const midpoint = (localSendMs + localRecvMs) / 2
  return serverUnixMs - midpoint
}

function clampDuration(posSec: number, durationSec: number | null): number {
  const safe = Number.isFinite(posSec) ? Math.max(0, posSec) : 0
  if (durationSec !== null && Number.isFinite(durationSec) && durationSec >= 0) {
    return Math.min(safe, durationSec)
  }
  return safe
}

/**
 * Estimates current playback position in seconds using server baseline state and server clock.
 */
export function estimatePlaybackPosition(playback: PlaybackState, serverNowMs: number): number {
  if (playback.status === 'idle' || !playback.entry_id) {
    return 0
  }

  if (playback.status === 'paused') {
    const frozen = Number.isFinite(playback.base_position_sec)
      ? playback.base_position_sec
      : playback.position_sec
    return clampDuration(frozen, playback.duration_sec)
  }

  if (playback.base_at) {
    const baseMs = Date.parse(playback.base_at)
    if (Number.isFinite(baseMs)) {
      const elapsedSec = Math.max(0, (serverNowMs - baseMs) / 1000)
      return clampDuration(playback.base_position_sec + elapsedSec, playback.duration_sec)
    }
  }

  return clampDuration(playback.position_sec, playback.duration_sec)
}

/**
 * Decides whether a media player's position has drifted far enough from server position
 * to warrant seeking, guarded by a cooldown to avoid constant seeking jitter.
 */
export function shouldCalibratePlayer(params: {
  actualSec: number
  expectedSec: number
  thresholdSec?: number
  lastCalibratedAtMs: number
  nowMs: number
  cooldownMs?: number
}): boolean {
  const {
    actualSec,
    expectedSec,
    thresholdSec = 1.8,
    lastCalibratedAtMs,
    nowMs,
    cooldownMs = 2500,
  } = params

  if (!Number.isFinite(actualSec) || !Number.isFinite(expectedSec)) {
    return false
  }
  if (nowMs - lastCalibratedAtMs < cooldownMs) {
    return false
  }
  return Math.abs(actualSec - expectedSec) >= thresholdSec
}

export function formatTime(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) {
    return '--:--'
  }
  const total = Math.floor(seconds)
  const hrs = Math.floor(total / 3600)
  const mins = Math.floor((total % 3600) / 60)
  const secs = total % 60
  if (hrs > 0) {
    return `${hrs}:${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`
  }
  return `${mins}:${String(secs).padStart(2, '0')}`
}
