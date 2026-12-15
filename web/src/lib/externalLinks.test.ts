import { describe, expect, test } from 'bun:test'
import {
  DEFAULT_SEARCH_SOURCES,
  buildExternalSearchUrl,
  buildSearchUrlForSource,
  createCustomSourceId,
  fallbackCleanQuery,
  getPreferredSearchSourceId,
  loadExternalSearchSources,
  sanitizeHttpUrl,
  validateSearchUrlTemplate,
} from './externalLinks'

describe('externalLinks', () => {
  test('fallbackCleanQuery strips brackets and avoids duplicate artist', () => {
    expect(fallbackCleanQuery('晴天 (Official Music Video) 【4K】', 'Jay Chou - Topic')).toBe(
      'Jay Chou 晴天',
    )
    expect(fallbackCleanQuery('Lemon（完整版）', '米津玄師')).toBe('米津玄師 Lemon')
    expect(fallbackCleanQuery('周杰伦 - 晴天', '搬运号')).toBe('周杰伦 - 晴天')
  })

  test('buildExternalSearchUrl generates expected URLs including QQ Music', () => {
    const ytTrack = {
      source: 'youtube',
      source_id: 'abc123',
      title: '晴天',
      artist: 'Jay Chou',
      url: 'https://www.youtube.com/watch?v=abc123',
    }
    expect(buildExternalSearchUrl('spotify', 'Jay Chou 晴天', ytTrack)).toBe(
      'https://open.spotify.com/search/Jay%20Chou%20%E6%99%B4%E5%A4%A9',
    )
    expect(buildExternalSearchUrl('apple_music', 'Jay Chou 晴天', ytTrack)).toBe(
      'https://music.apple.com/search?term=Jay%20Chou%20%E6%99%B4%E5%A4%A9',
    )
    expect(buildExternalSearchUrl('youtube_music', 'Jay Chou 晴天', ytTrack)).toBe(
      'https://music.youtube.com/watch?v=abc123',
    )
    expect(buildExternalSearchUrl('qqmusic', 'Jay Chou 晴天', ytTrack)).toBe(
      'https://y.qq.com/n/ryqq/search?w=Jay%20Chou%20%E6%99%B4%E5%A4%A9',
    )
    expect(buildExternalSearchUrl('original', '', ytTrack)).toBe(
      'https://www.youtube.com/watch?v=abc123',
    )
  })

  test('validateSearchUrlTemplate checks %s placeholder and URL scheme', () => {
    expect(validateSearchUrlTemplate('https://www.kugou.com/yy/html/search.html?keyword=%s')).toBeNull()
    expect(validateSearchUrlTemplate('https://example.com/search')).toContain('%s')
    expect(validateSearchUrlTemplate('javascript:alert(%s)')).toContain('http://')
    expect(validateSearchUrlTemplate('   ')).toContain('搜索网址模板')
  })

  test('buildSearchUrlForSource substitutes %s and honors custom templates', () => {
    const custom = {
      id: 'kugou',
      urlTemplate: 'https://www.kugou.com/search?key=%s&from=musicgo',
    }
    const track = {
      source: 'bilibili',
      source_id: 'BV1xx',
      title: '七里香',
      artist: '周杰伦',
      url: 'https://www.bilibili.com/video/BV1xx',
    }
    expect(buildSearchUrlForSource(custom, '周杰伦 七里香', track)).toBe(
      'https://www.kugou.com/search?key=%E5%91%A8%E6%9D%B0%E4%BC%A6%20%E4%B8%83%E9%87%8C%E9%A6%99&from=musicgo',
    )
  })

  test('loadExternalSearchSources and getPreferredSearchSourceId safely fall back without storage', () => {
    const defaults = loadExternalSearchSources()
    expect(defaults.map((s) => s.id)).toEqual(DEFAULT_SEARCH_SOURCES.map((s) => s.id))
    expect(getPreferredSearchSourceId(defaults)).toBe('spotify')
    expect(createCustomSourceId(defaults)).toMatch(/^custom_/)
  })

  test('sanitizeHttpUrl rejects javascript and custom schemes', () => {
    expect(sanitizeHttpUrl('javascript:alert(1)')).toBeNull()
    expect(sanitizeHttpUrl('fake://track/1')).toBeNull()
    expect(sanitizeHttpUrl('https://open.spotify.com/track/1')).toBe(
      'https://open.spotify.com/track/1',
    )
  })
})
