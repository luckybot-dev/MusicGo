import { MusicGoApiError } from './apiClient'
import type { LyricWord, ServerLyricsResponse, Track } from '../types/api'

export interface LyricLine {
  timeSec: number
  text: string
  translation?: string
  timed?: boolean
  words?: LyricWord[]
}

export interface ParsedLyrics {
  mode: 'synced' | 'plain' | 'none'
  lines: LyricLine[]
  plainLines: string[]
  lrcOffsetSec: number
}

export const LYRICS_UNAVAILABLE_RETRY_DELAYS_MS = [5_000, 10_000, 20_000] as const

export interface LyricsRetryPolicy {
  retryable: boolean
  retryAfterMs?: number
}

export function getLyricsErrorRetryPolicy(err: unknown): LyricsRetryPolicy {
  if (err instanceof MusicGoApiError) {
    if (
      err.status === 400 ||
      err.status === 401 ||
      err.status === 403 ||
      err.code === 'invalid_request'
    ) {
      return { retryable: false }
    }
    if (err.status === 429 || err.code === 'rate_limited') {
      const rawSec = err.details?.retry_after_seconds
      if (typeof rawSec === 'number' && Number.isFinite(rawSec) && rawSec > 0) {
        return { retryable: true, retryAfterMs: Math.ceil(rawSec) * 1000 }
      }
    }
  }
  return { retryable: true }
}

export function convertServerLyrics(response: ServerLyricsResponse | null | undefined): ParsedLyrics {
  if (!response || response.status !== 'found' || !Array.isArray(response.lines) || response.lines.length === 0) {
    return {
      mode: 'none',
      lines: [],
      plainLines: [],
      lrcOffsetSec: 0,
    }
  }

  const lines: LyricLine[] = []
  for (const raw of response.lines) {
    const text = (raw.text ?? '').trim()
    if (!text) continue
    const atMs = Number.isFinite(raw.at_ms) ? Math.max(0, raw.at_ms) : 0
    const translation = (raw.translation ?? '').trim() || undefined
    const timed = Boolean(raw.timed)
    const words =
      timed && Array.isArray(raw.words) && raw.words.length > 0
        ? raw.words.filter((w) => typeof w?.text === 'string' && w.text.length > 0)
        : undefined
    lines.push({
      timeSec: atMs / 1000,
      text,
      translation,
      timed: Boolean(timed && words && words.length > 0),
      words: words && words.length > 0 ? words : undefined,
    })
  }

  if (lines.length === 0) {
    return {
      mode: 'none',
      lines: [],
      plainLines: [],
      lrcOffsetSec: 0,
    }
  }

  lines.sort((a, b) => a.timeSec - b.timeSec)
  return {
    mode: 'synced',
    lines,
    plainLines: lines.map((l) => l.text),
    lrcOffsetSec: 0,
  }
}

export function computeWordProgress(
  word: Pick<LyricWord, 'start_ms' | 'end_ms'>,
  effectiveMs: number,
  reducedMotion = false,
): number {
  if (!Number.isFinite(effectiveMs)) return 0
  if (reducedMotion) {
    return effectiveMs >= word.start_ms ? 1 : 0
  }
  if (effectiveMs <= word.start_ms) return 0
  const spanMs = Math.max(50, word.end_ms - word.start_ms)
  return Math.min(1, Math.max(0, (effectiveMs - word.start_ms) / spanMs))
}

export function formatLyricsSourceLabel(source?: string | null): string {
  switch ((source ?? '').trim().toLowerCase()) {
    case 'netease':
      return '网易云音乐'
    case 'qq':
      return 'QQ 音乐'
    case 'lrclib':
      return 'LRCLIB'
    case '':
      return ''
    default:
      return source?.trim() ?? ''
  }
}

export function sanitizeSourceUrl(raw?: string | null): string | null {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) return null
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') {
      return parsed.toString()
    }
  } catch {
    // ignore invalid URL
  }
  return null
}

export interface LrclibRecord {
  id: number
  name?: string
  trackName: string
  artistName: string
  albumName?: string
  duration: number
  instrumental: boolean
  plainLyrics: string | null
  syncedLyrics: string | null
}

const TIMESTAMP_RE = /\[(\d{1,3}):(\d{2})(?:[.:](\d{1,3}))?\]/g
const OFFSET_TAG_RE = /^\[offset:([+-]?\d+)\]$/i
const META_TAG_RE = /^\[(ti|ar|al|au|by|re|ve|length):.*\]$/i

function parseTimestampToSec(minStr: string, secStr: string, fracStr?: string): number {
  const min = Number(minStr)
  const sec = Number(secStr)
  let frac = 0
  if (fracStr) {
    if (fracStr.length === 1) frac = Number(fracStr) / 10
    else if (fracStr.length === 2) frac = Number(fracStr) / 100
    else frac = Number(fracStr.slice(0, 3)) / 1000
  }
  return min * 60 + sec + frac
}

/**
 * Parses LRC synced lyrics (plus optional plain lyrics fallback).
 * Lines sharing identical timestamps are merged into primary + translation.
 */
export function parseLyrics(syncedLyrics: string | null | undefined, plainLyrics?: string | null): ParsedLyrics {
  const synced = (syncedLyrics ?? '').trim()
  if (synced) {
    let lrcOffsetSec = 0
    const rawEntries: Array<{ timeSec: number; text: string }> = []

    for (const rawLine of synced.split(/\r?\n/)) {
      const line = rawLine.trim()
      if (!line) continue

      const offsetMatch = line.match(OFFSET_TAG_RE)
      if (offsetMatch) {
        const ms = Number(offsetMatch[1])
        if (Number.isFinite(ms)) {
          lrcOffsetSec = ms / 1000
        }
        continue
      }
      if (META_TAG_RE.test(line)) {
        continue
      }

      const timestamps: number[] = []
      let match: RegExpExecArray | null
      TIMESTAMP_RE.lastIndex = 0
      while ((match = TIMESTAMP_RE.exec(line)) !== null) {
        timestamps.push(parseTimestampToSec(match[1], match[2], match[3]))
      }
      if (timestamps.length === 0) {
        continue
      }
      const text = line.replace(TIMESTAMP_RE, '').trim()
      if (!text) {
        continue
      }
      for (const ts of timestamps) {
        rawEntries.push({ timeSec: ts, text })
      }
    }

    if (rawEntries.length > 0) {
      rawEntries.sort((a, b) => a.timeSec - b.timeSec)
      const merged: LyricLine[] = []
      for (const entry of rawEntries) {
        const prev = merged[merged.length - 1]
        if (prev && Math.abs(prev.timeSec - entry.timeSec) < 0.02) {
          if (!prev.translation && entry.text !== prev.text) {
            prev.translation = entry.text
          }
        } else {
          merged.push({ timeSec: entry.timeSec, text: entry.text })
        }
      }
      return {
        mode: 'synced',
        lines: merged,
        plainLines: merged.map((l) => l.text),
        lrcOffsetSec,
      }
    }
  }

  const plain = (plainLyrics ?? '')
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean)

  if (plain.length > 0) {
    return {
      mode: 'plain',
      lines: [],
      plainLines: plain,
      lrcOffsetSec: 0,
    }
  }

  return {
    mode: 'none',
    lines: [],
    plainLines: [],
    lrcOffsetSec: 0,
  }
}

/**
 * Binary-searches active lyric index for playback position.
 * Positive offsetSec advances lyrics earlier (standard LRC offset: effectiveTime = position + offset).
 */
export function findActiveLyricIndex(
  lines: LyricLine[],
  positionSec: number,
  offsetSec = 0,
): number {
  if (lines.length === 0 || !Number.isFinite(positionSec)) {
    return -1
  }
  const t = positionSec + offsetSec
  if (t < lines[0].timeSec) {
    return -1
  }
  let lo = 0
  let hi = lines.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (lines[mid].timeSec <= t) {
      lo = mid
    } else {
      hi = mid - 1
    }
  }
  return lo
}

const NOISE_BRACKET_RE =
  /[([{（【]\s*(official\s*(music\s*)?(video|audio|lyric|mv)|mv|lyrics?|hd|4k|hq|live|remaster(?:ed)?(?:\s*\d{4})?|full\s*ver\.?|tv\s*size|feat\.?[^)\]}）】]*|ft\.?[^)\]}）】]*)\s*[)\]}）】]/gi

export function normalizeTrackField(raw: string): string {
  return raw
    .normalize('NFKC')
    .toLowerCase()
    .replace(NOISE_BRACKET_RE, ' ')
    .replace(/\b(feat|ft)\.?\s+[^-|/]+$/gi, ' ')
    .replace(/['’"`.,!?！？。、:：;；~～\-_/\\|]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
}

export function cleanTitleAndArtistForSearch(track: Pick<Track, 'title' | 'artist'>): {
  title: string
  artist: string
} {
  let title = track.title.replace(NOISE_BRACKET_RE, ' ').replace(/\s+/g, ' ').trim()
  const artist = track.artist.replace(/\s*-\s*topic$/i, '').trim()

  // Handle YouTube "Artist - Song Title" format when channel is generic or matches
  const dashSplit = title.match(/^(.+?)\s[-–—]\s(.+)$/)
  if (dashSplit) {
    const left = normalizeTrackField(dashSplit[1])
    const normArtist = normalizeTrackField(artist)
    if (normArtist && (left === normArtist || normArtist.includes(left) || left.includes(normArtist))) {
      title = dashSplit[2].trim()
    }
  }

  return {
    title: title || track.title.trim(),
    artist,
  }
}

function tokenOverlap(a: string, b: string): number {
  if (!a || !b) return 0
  if (a === b) return 1
  if (a.includes(b) || b.includes(a)) {
    const ratio = Math.min(a.length, b.length) / Math.max(a.length, b.length)
    return 0.72 + 0.28 * ratio
  }
  const ta = new Set(a.split(' ').filter(Boolean))
  const tb = new Set(b.split(' ').filter(Boolean))
  if (ta.size === 0 || tb.size === 0) return 0
  let hit = 0
  for (const t of ta) {
    if (tb.has(t)) hit++
  }
  return hit / Math.max(ta.size, tb.size)
}

export function scoreLrclibCandidate(
  candidate: LrclibRecord,
  track: Pick<Track, 'title' | 'artist' | 'duration_sec'>,
): number {
  if (candidate.instrumental) return -1
  if (!candidate.syncedLyrics && !candidate.plainLyrics) return -1

  const cleaned = cleanTitleAndArtistForSearch(track)
  const targetTitle = normalizeTrackField(cleaned.title)
  const candTitle = normalizeTrackField(candidate.trackName || candidate.name || '')
  const titleScore = tokenOverlap(targetTitle, candTitle)
  if (titleScore < 0.75) {
    return -1
  }

  const targetArtist = normalizeTrackField(cleaned.artist)
  const candArtist = normalizeTrackField(candidate.artistName || '')
  let artistScore = 0
  if (targetArtist && candArtist) {
    artistScore = tokenOverlap(targetArtist, candArtist)
    // Also tolerate YouTube uploader name matching part of title if artist wasn't clean,
    // otherwise reject clearly different artists to avoid wrong lyrics.
    if (artistScore < 0.5) {
      return -1
    }
  } else {
    // Without reliable artist metadata on both sides, require near-exact title + tight duration
    if (titleScore < 0.92) return -1
    artistScore = 0.5
  }

  let durationScore = 0.5
  if (track.duration_sec !== null && Number.isFinite(track.duration_sec) && track.duration_sec > 0) {
    const diff = Math.abs((candidate.duration || 0) - track.duration_sec)
    if (diff > 5) {
      return -1
    }
    durationScore = 1 - diff / 5
  }

  const syncBonus = candidate.syncedLyrics ? 0.35 : 0
  return titleScore * 2.0 + artistScore * 1.4 + durationScore + syncBonus
}

export function pickBestLrclibCandidate(
  candidates: LrclibRecord[],
  track: Pick<Track, 'title' | 'artist' | 'duration_sec'>,
): LrclibRecord | null {
  let best: LrclibRecord | null = null
  let bestScore = -1
  for (const item of candidates) {
    const score = scoreLrclibCandidate(item, track)
    if (score > bestScore) {
      bestScore = score
      best = item
    }
  }
  return bestScore >= 2.2 ? best : null
}

/**
 * Manual LRCLIB search fallback (never sending room tokens).
 * Automatic lyrics lookup is served by GET /v1/rooms/{room_id}/lyrics.
 */
export async function searchLrclibManual(query: string, signal?: AbortSignal): Promise<LrclibRecord[]> {
  const q = query.trim()
  if (!q) return []
  const params = new URLSearchParams({ q })
  const res = await fetch(`https://lrclib.net/api/search?${params.toString()}`, {
    signal,
    referrerPolicy: 'no-referrer',
  })
  if (!res.ok) {
    throw new Error(`LRCLIB 搜索失败（HTTP ${res.status}）`)
  }
  const list = (await res.json()) as LrclibRecord[]
  return (Array.isArray(list) ? list : []).filter((r) => Boolean(r.syncedLyrics || r.plainLyrics))
}
