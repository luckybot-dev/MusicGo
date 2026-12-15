import type { BuiltinSearchSourceId, ExternalMusicPlatform, ExternalSearchSource, Track } from '../types/api'

export interface ExternalPlatformOption {
  id: ExternalMusicPlatform
  label: string
  shortLabel: string
}

const DEFAULT_YOUTUBE_MUSIC_TEMPLATE = 'https://music.youtube.com/search?q=%s'
const DEFAULT_NETEASE_TEMPLATE = 'https://music.163.com/#/search/m/?s=%s'

export const DEFAULT_SEARCH_SOURCES: ExternalSearchSource[] = [
  {
    id: 'spotify',
    name: 'Spotify',
    urlTemplate: 'https://open.spotify.com/search/%s',
    builtin: true,
    icon: 'spotify',
  },
  {
    id: 'apple_music',
    name: 'Apple Music',
    urlTemplate: 'https://music.apple.com/search?term=%s',
    builtin: true,
    icon: 'apple_music',
  },
  {
    id: 'youtube_music',
    name: 'YT Music',
    urlTemplate: DEFAULT_YOUTUBE_MUSIC_TEMPLATE,
    builtin: true,
    icon: 'youtube_music',
  },
  {
    id: 'netease',
    name: '网易云',
    urlTemplate: DEFAULT_NETEASE_TEMPLATE,
    builtin: true,
    icon: 'netease',
  },
  {
    id: 'qqmusic',
    name: 'QQ 音乐',
    urlTemplate: 'https://y.qq.com/n/ryqq/search?w=%s',
    builtin: true,
    icon: 'qqmusic',
  },
]

export const EXTERNAL_PLATFORMS: ExternalPlatformOption[] = [
  ...DEFAULT_SEARCH_SOURCES.map((s) => ({
    id: s.id as ExternalMusicPlatform,
    label: `在 ${s.name} 中查找`,
    shortLabel: s.name,
  })),
  { id: 'original', label: '打开原链接', shortLabel: '原链接' },
]

const SEARCH_SOURCES_STORAGE_KEY = 'musicgo:external_search_sources'
const PREFERRED_PLATFORM_STORAGE_KEY = 'musicgo:external_platform'

const VALID_ICONS = new Set<string>([
  'spotify',
  'apple_music',
  'youtube_music',
  'netease',
  'qqmusic',
  'custom',
])

export function isValidExternalPlatform(v: unknown): v is ExternalMusicPlatform {
  return (
    v === 'spotify' ||
    v === 'apple_music' ||
    v === 'youtube_music' ||
    v === 'netease' ||
    v === 'qqmusic' ||
    v === 'original'
  )
}

export function validateSearchUrlTemplate(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed) {
    return '请输入搜索网址模板'
  }
  if (!trimmed.includes('%s')) {
    return '网址模板需包含 %s 作为歌名占位符（例如 https://y.qq.com/n/ryqq/search?w=%s）'
  }
  try {
    const parsed = new URL(trimmed.split('%s').join('MusicGo'))
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return '请填写以 http:// 或 https:// 开头的有效网址'
    }
  } catch {
    return '网址格式不正确，请填写完整网址（需包含 http:// 或 https://）'
  }
  return null
}

function normalizeSource(raw: unknown): ExternalSearchSource | null {
  if (!raw || typeof raw !== 'object') return null
  const obj = raw as Record<string, unknown>
  const id = typeof obj.id === 'string' ? obj.id.trim() : ''
  const name = typeof obj.name === 'string' ? obj.name.trim() : ''
  const urlTemplate = typeof obj.urlTemplate === 'string' ? obj.urlTemplate.trim() : ''
  if (!id || !name || validateSearchUrlTemplate(urlTemplate) !== null) {
    return null
  }
  const icon =
    typeof obj.icon === 'string' && VALID_ICONS.has(obj.icon)
      ? (obj.icon as BuiltinSearchSourceId | 'custom')
      : 'custom'
  return {
    id,
    name: name.slice(0, 24),
    urlTemplate,
    builtin: Boolean(obj.builtin),
    icon,
  }
}

export function cloneDefaultSearchSources(): ExternalSearchSource[] {
  return DEFAULT_SEARCH_SOURCES.map((s) => ({ ...s }))
}

export function loadExternalSearchSources(): ExternalSearchSource[] {
  try {
    const raw = window.localStorage.getItem(SEARCH_SOURCES_STORAGE_KEY)
    if (raw) {
      const parsed: unknown = JSON.parse(raw)
      if (Array.isArray(parsed)) {
        const seen = new Set<string>()
        const list: ExternalSearchSource[] = []
        for (const item of parsed) {
          const normalized = normalizeSource(item)
          if (normalized && !seen.has(normalized.id)) {
            seen.add(normalized.id)
            list.push(normalized)
          }
        }
        if (list.length > 0) {
          return list
        }
      }
    }
  } catch {
    // ignore storage or parse failures
  }
  return cloneDefaultSearchSources()
}

export function saveExternalSearchSources(sources: ExternalSearchSource[]): void {
  try {
    window.localStorage.setItem(SEARCH_SOURCES_STORAGE_KEY, JSON.stringify(sources))
  } catch {
    // ignore storage failures
  }
}

export function getPreferredSearchSourceId(sources?: ExternalSearchSource[]): string {
  const list = sources && sources.length > 0 ? sources : DEFAULT_SEARCH_SOURCES
  try {
    const raw = window.localStorage.getItem(PREFERRED_PLATFORM_STORAGE_KEY)
    if (raw && list.some((s) => s.id === raw)) {
      return raw
    }
  } catch {
    // ignore storage failures
  }
  return list[0]?.id ?? 'spotify'
}

export function setPreferredSearchSourceId(sourceId: string): void {
  try {
    window.localStorage.setItem(PREFERRED_PLATFORM_STORAGE_KEY, sourceId)
  } catch {
    // ignore storage failures
  }
}

export function createCustomSourceId(existing: ExternalSearchSource[]): string {
  const existingIds = new Set(existing.map((s) => s.id))
  let idx = existing.length + 1
  let candidate = `custom_${Date.now().toString(36)}_${idx}`
  while (existingIds.has(candidate)) {
    idx += 1
    candidate = `custom_${Date.now().toString(36)}_${idx}`
  }
  return candidate
}

export function getPreferredExternalPlatform(): ExternalMusicPlatform {
  try {
    const raw = window.localStorage.getItem(PREFERRED_PLATFORM_STORAGE_KEY)
    if (isValidExternalPlatform(raw)) {
      return raw
    }
  } catch {
    // ignore storage failures
  }
  return 'spotify'
}

export function setPreferredExternalPlatform(platform: ExternalMusicPlatform): void {
  setPreferredSearchSourceId(platform)
}

export function sanitizeHttpUrl(rawUrl: string | undefined | null): string | null {
  if (!rawUrl) return null
  try {
    const u = new URL(rawUrl)
    if (u.protocol === 'http:' || u.protocol === 'https:') {
      return u.toString()
    }
  } catch {
    // ignore invalid URLs
  }
  return null
}

export function fallbackCleanQuery(title: string, artist: string): string {
  const t = title
    .replace(/【[^】]+】/g, ' ')
    .replace(/\[[^\]]+\]/g, ' ')
    .replace(/（[^）]+）/g, ' ')
    .replace(/\((?:official|music\s*video|lyrics?|mv|m\/v|live)[^)]*\)/gi, ' ')
    .replace(/\s*(?:official\s*(?:music\s*)?(?:video|audio|mv|m\/v)|完整版|高音质|高畫質|高清)\s*$/gi, ' ')
    .replace(/\s+/g, ' ')
    .trim()
  const a = artist
    .replace(/\s*-\s*topic$/i, '')
    .replace(/\s*vevo$/i, '')
    .replace(/\s+official(?:\s+channel)?$/i, '')
    .trim()
  if (!a) return t || title.trim()
  if (!t) return a
  if (t.includes(' - ') || t.toLowerCase().includes(a.toLowerCase())) {
    return t
  }
  return `${a} ${t}`
}

export function buildSearchUrlForSource(
  source: Pick<ExternalSearchSource, 'id' | 'urlTemplate'>,
  cleanQuery: string | undefined,
  track: Pick<Track, 'source' | 'source_id' | 'title' | 'artist' | 'url'>,
): string | null {
  const query = (cleanQuery && cleanQuery.trim()) || fallbackCleanQuery(track.title, track.artist)
  const encoded = encodeURIComponent(query)

  if (
    source.id === 'youtube_music' &&
    source.urlTemplate === DEFAULT_YOUTUBE_MUSIC_TEMPLATE &&
    track.source === 'youtube' &&
    track.source_id
  ) {
    return `https://music.youtube.com/watch?v=${encodeURIComponent(track.source_id)}`
  }

  if (source.id === 'netease' && source.urlTemplate === DEFAULT_NETEASE_TEMPLATE) {
    const safeOriginal = sanitizeHttpUrl(track.url)
    if (safeOriginal && safeOriginal.includes('music.163.com')) {
      return safeOriginal
    }
  }

  if (!query) return null
  if (!source.urlTemplate.includes('%s')) return null
  return sanitizeHttpUrl(source.urlTemplate.split('%s').join(encoded))
}

export function buildExternalSearchUrl(
  platform: ExternalMusicPlatform,
  cleanQuery: string | undefined,
  track: Pick<Track, 'source' | 'source_id' | 'title' | 'artist' | 'url'>,
): string | null {
  if (platform === 'original') {
    return sanitizeHttpUrl(track.url)
  }
  const source = DEFAULT_SEARCH_SOURCES.find((s) => s.id === platform)
  if (!source) return null
  return buildSearchUrlForSource(source, cleanQuery, track)
}

export function trackFavKey(source: string, sourceId: string): string {
  return `${source}:${sourceId}`
}
