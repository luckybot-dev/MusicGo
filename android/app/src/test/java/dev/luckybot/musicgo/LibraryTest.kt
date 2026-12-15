package dev.luckybot.musicgo

import dev.luckybot.musicgo.api.ApiJson
import dev.luckybot.musicgo.api.ListeningSession
import dev.luckybot.musicgo.api.PlaylistPage
import dev.luckybot.musicgo.api.SearchSource
import dev.luckybot.musicgo.api.Track
import dev.luckybot.musicgo.api.favoriteKey
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ExternalSearchTest {
    private fun track(title: String, artist: String, source: String = "bilibili", id: String = "BV1", url: String = "") =
        Track(source, id, title, artist, url = url)

    @Test
    fun cleansTitles() {
        assertEquals("周杰伦 晴天", SearchSource.cleanQuery("【MV】晴天 (Official Music Video)", "周杰伦 - Topic"))
        assertEquals("Ed Sheeran Shape of You", SearchSource.cleanQuery("Shape of You [Lyrics]", "Ed Sheeran VEVO"))
        assertEquals("周杰伦 - 晴天", SearchSource.cleanQuery("周杰伦 - 晴天", "某频道"))
        assertEquals("晴天", SearchSource.cleanQuery("晴天 高清", ""))
        assertEquals("【MV】", SearchSource.cleanQuery("【MV】", ""))
    }

    @Test
    fun buildsUrls() {
        val spotify = SearchSource.defaults[0]
        assertEquals(
            "https://open.spotify.com/search/%E5%91%A8%E6%9D%B0%E4%BC%A6%20%E6%99%B4%E5%A4%A9",
            spotify.url(track("晴天", "周杰伦")),
        )
        assertEquals("https://open.spotify.com/search/A%26B!", spotify.url(track("x", "y"), "A&B!"))
        val ytm = SearchSource.defaults.first { it.id == "youtube_music" }
        assertEquals("https://music.youtube.com/watch?v=abc", ytm.url(track("x", "y", "youtube", "abc")))
        val netease = SearchSource.defaults.first { it.id == "netease" }
        val original = "https://music.163.com/song?id=1"
        assertEquals(original, netease.url(track("x", "y", "netease", url = original)))
        val custom = SearchSource("c", "Bandcamp", "https://bandcamp.com/search?q=%s&x=%s")
        assertEquals("https://bandcamp.com/search?q=a&x=a", custom.url(track("a", "")))
    }

    @Test
    fun validatesTemplates() {
        assertNotNull(SearchSource.problem(""))
        assertNotNull(SearchSource.problem("https://example.com/search"))
        assertNotNull(SearchSource.problem("javascript:alert(%s)"))
        assertNotNull(SearchSource.problem("example.com/?q=%s"))
        assertNull(SearchSource.problem("https://example.com/?q=%s"))
        assertNull(SearchSource.webUrl("javascript:alert(1)"))
    }

    @Test
    fun storedListSurvivesBadEntries() {
        assertEquals(SearchSource.defaults, SearchSource.decodeList(null))
        assertEquals(SearchSource.defaults, SearchSource.decodeList("[]"))
        val text = """[{"id":"a","name":"A","urlTemplate":"https://a.com/?q=%s"},{"id":"a","name":"dup","urlTemplate":"https://b.com/%s"},{"id":"b","name":"B","urlTemplate":"no"}]"""
        assertEquals(listOf("A"), SearchSource.decodeList(text).map { it.name })
        val list = listOf(SearchSource("x", "X", "https://x.com/%s"))
        assertEquals(list, SearchSource.decodeList(SearchSource.encodeList(list)))
    }
}

class LibraryDecodingTest {
    @Test
    fun playlistPage() {
        val text = """
            {"playlist":{"id":"favorites","name":"我的收藏","kind":"favorites","description":"","item_count":1,"cover_urls":null},
             "items":[{"id":"pi_1","source":"bilibili","source_id":"BV1","title":"晴天","artist":"周杰伦","duration_sec":null,
             "cover_url":"","url":"https://b23.tv/x","clean_query":"周杰伦 晴天","room_id":"r_1","room_name":"一起听",
             "requested_by_name":"小明","added_at":"2026-12-15T10:00:00Z"}],"next_cursor":""}
        """
        val page = ApiJson.decodeFromString(PlaylistPage.serializer(), text)
        assertTrue(page.playlist.isFavorites)
        assertEquals("bilibili:BV1", page.items[0].track.favoriteKey)
        assertEquals("来自「一起听」 · 小明 点的", page.items[0].origin)
    }

    @Test
    fun sessions() {
        val text = """
            {"session_key":"s1","started_at":"2026-12-15T10:00:00Z","ended_at":"2026-12-15T11:00:00.123456789Z",
             "ongoing":true,"track_count":1,"dj_sets":null,"items":[{"entry_id":"e_1","track":{"source":"bilibili","source_id":"BV1",
             "title":"晴天","artist":"周杰伦","cover_url":"","url":"","capabilities":{}},"clean_query":"周杰伦 晴天","requested_by":"u_1",
             "requested_by_name":"小明","on_behalf_of":"小红","started_at":"2026-12-15T10:00:00Z","ended_at":"0001-01-01T00:00:00Z"}]}
        """
        val session = ApiJson.decodeFromString(ListeningSession.serializer(), text)
        assertTrue(session.ongoing)
        assertEquals("小红", session.items[0].requester)
    }
}
