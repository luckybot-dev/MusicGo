package dev.luckybot.musicgo

import dev.luckybot.musicgo.api.ApiClient
import dev.luckybot.musicgo.api.ApiException
import dev.luckybot.musicgo.api.ApiJson
import dev.luckybot.musicgo.api.EntryLink
import dev.luckybot.musicgo.api.LinkException
import dev.luckybot.musicgo.api.LyricLine
import dev.luckybot.musicgo.api.Lyrics
import dev.luckybot.musicgo.api.Playback
import dev.luckybot.musicgo.api.PlaybackClock
import dev.luckybot.musicgo.api.RoomMessage
import dev.luckybot.musicgo.api.RoomSettings
import dev.luckybot.musicgo.api.Track
import dev.luckybot.musicgo.api.formatTime
import java.time.Instant
import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class EntryLinkTest {
    @Test
    fun parses() {
        for (text in listOf(
            "https://musicgo.example.com/rooms/r_1#token=mgt_a",
            "  https://musicgo.example.com/rooms/r_1/#token=mgt_a\n",
            "https://musicgo.example.com/?room=r_1#token=mgt_a",
            "https://musicgo.example.com/#room=r_1&token=mgt_a",
        )) {
            assertEquals(text, EntryLink("https://musicgo.example.com", "r_1", "mgt_a"), EntryLink.parse(text))
        }
    }

    @Test
    fun roomIsOptionalAndInviteIsKept() {
        assertEquals("", EntryLink.parse("https://musicgo.example.com/#token=t").roomId)
        val link = EntryLink.parse("https://musicgo.example.com/rooms/r_1?invite=Ab3xK9mQ#token=t")
        assertEquals("Ab3xK9mQ", link.inviteCode)
        assertEquals(link, Json.decodeFromString<EntryLink>(Json.encodeToString(link)))
    }

    @Test
    fun plainHttpIsOnlyForLocalServers() {
        for (host in listOf("localhost:8870", "10.0.2.2:8870", "192.168.1.5", "172.20.0.1", "nas.local")) {
            assertEquals("http://$host", EntryLink.parse("http://$host/rooms/r_1#token=t").server)
        }
        for (host in listOf("musicgo.example.com", "8.8.8.8", "172.32.0.1", "10.example.com")) {
            assertThrows(host, LinkException::class.java) { EntryLink.parse("http://$host/rooms/r_1#token=t") }
        }
    }

    @Test
    fun explainsWhatIsMissing() {
        for (text in listOf("mgt_a", "", "https://musicgo.example.com/rooms/r_1")) {
            assertThrows(text, LinkException::class.java) { EntryLink.parse(text) }
        }
    }
}

class DecodingTest {
    // 取自真实服务端的响应。
    private val room = """
        {"id":"r_1","name":"test","revision":4,"created_at":"2026-12-05T00:45:00.144804454Z","invite_code":"x",
        "settings":{"name":"test","vote_ratio":0.5,"max_pending_human":5,"max_pending_agent":2,"order_mode":"fair",
        "auto_advance_grace_seconds":3},
        "members":[{"user_id":"u_1","name":"A","kind":"human","role":"owner","joined_at":"2026-12-05T00:45:00.144804454Z"},
        {"user_id":"u_2","name":"B","kind":"human","role":"member","joined_at":"2026-12-05T00:45:00Z"},
        {"user_id":"u_3","name":"C","kind":"agent","role":"admin","joined_at":"2026-12-05T00:45:00Z"}],
        "queue":[],"playback":{"entry_id":"e_1","entry":{"id":"e_1","track":{"source":"fake","source_id":"song1",
        "title":"Fake","artist":"A","duration_sec":null,"cover_url":"","url":"fake://track/song1",
        "capabilities":{"background_playback":true}},"requested_by":"u_2","queued_at":"2026-12-05T00:45:00.167982579Z"},
        "status":"playing","position_sec":0.01,"duration_sec":null,"base_position_sec":0,
        "base_at":"2026-12-05T08:45:00.167982579+08:00","started_at":"2026-12-05T00:45:00.167982579Z"},
        "votes":{"count":0,"threshold":1,"voters":[]},"online":[],"bindings":[],"history":[]}
    """

    @Test
    fun snapshot() {
        val room = (RoomMessage.parse("""{"type":"snapshot","revision":4,"state":$room}""") as RoomMessage.Snapshot).room
        val track = room.playback.entry!!.track
        assertFalse(track.isStreamable)
        assertNull(track.cover)
        assertEquals(Instant.parse("2026-12-05T00:45:00.167982579Z"), room.playback.baseAt)
        assertTrue(room.canControl("u_1") && room.canSkip("u_1") && room.isOwner("u_1"))
        assertTrue(!room.canControl("u_2") && room.canSkip("u_2"))
        assertTrue(!room.canSkip("u_4") && !room.isOwner("u_3"))
        assertEquals(listOf(null, 5, 2), listOf("u_1", "u_2", "u_3").map(room::pendingLimit))
        assertEquals("C（AI）代B 点的", room.requester("u_3", "u_2"))
        assertEquals("B 点的", room.requester("u_2", ""))
    }

    @Test
    fun coversUseHttps() {
        val track = Track("s", "1", "", "", coverUrl = "http://img.example.com/a.jpg?x=1")
        assertEquals("https://img.example.com/a.jpg?x=1", track.cover)
    }

    @Test
    fun settingsUseTheServersNames() {
        assertEquals(
            """{"vote_ratio":0.5,"max_pending_human":5,"max_pending_agent":2,"order_mode":"fifo","auto_advance_grace_seconds":3}""",
            ApiJson.encodeToString(RoomSettings(0.5, 5, 2, RoomSettings.OrderMode.Fifo, 3)),
        )
    }

    @Test
    fun idlePlayback() {
        val playback = ApiJson.decodeFromString<Playback>(
            """{"entry_id":null,"entry":null,"status":"idle","position_sec":0,"duration_sec":null,"base_position_sec":0,"base_at":null}""",
        )
        assertNull(playback.entry)
        assertEquals(0.0, PlaybackClock().position(playback), 0.0)
    }

    @Test
    fun otherMessages() {
        assertEquals(RoomMessage.Changed, RoomMessage.parse("""{"type":"event","revision":5,"payload":{"type":"x"}}"""))
        assertEquals(RoomMessage.Other, RoomMessage.parse("""{"type":"pong"}"""))
        assertEquals(RoomMessage.Refused, RoomMessage.parse("""{"type":"error","error":{}}"""))
    }

    @Test
    fun errors() {
        val error = ApiException(403, """{"error":{"code":"forbidden","message":"不是房间成员"}}""")
        assertTrue(error.endsSession && error.message == "不是房间成员")
        val limited = ApiException(
            429, """{"error":{"code":"rate_limited","message":"","details":{"retry_after_seconds":8}}}""",
        )
        assertTrue(limited.message.contains("8 秒") && !limited.isRefusal)
        assertFalse(ApiException(502, "<html>").endsSession)
    }

    @Test
    fun queriesAreEscapedAndTheTokenStaysOutOfTheUrl() {
        val client = ApiClient(EntryLink.parse("https://musicgo.example.com/rooms/r_1#token=mgt_a"))
        val request = client.request("/v1/tracks/search", mapOf("q" to "a+b & 夏")).build()
        assertEquals("a+b & 夏", request.url.queryParameter("q"))
        assertTrue(request.url.toString(), "a%2Bb" in request.url.toString())
        assertEquals("Bearer mgt_a", request.header("Authorization"))
        assertFalse("mgt_a" in request.url.toString())
    }
}

class PlaybackClockTest {
    private val base = 1_000_000L

    private fun playback(status: Playback.Status, duration: Double? = 60.0) =
        Playback(null, status, 10.0, duration, 10.0, Instant.ofEpochMilli(base))

    @Test
    fun followsTheServerClock() {
        val clock = PlaybackClock(990_000, 992_000, 996_000.0)
        assertEquals(5000.0, clock.offsetMs, 0.0)
        assertEquals(15.0, clock.position(playback(Playback.Status.Playing), base), 0.0)
        assertEquals(10.0, clock.position(playback(Playback.Status.Paused), base + 30_000), 0.0)
        assertEquals(60.0, clock.position(playback(Playback.Status.Playing), base + 300_000), 0.0)
        assertEquals(315.0, clock.position(playback(Playback.Status.Playing, null), base + 300_000), 0.0)
    }

    @Test
    fun formats() {
        assertEquals(listOf("--:--", "1:05", "1:01:01"), listOf(null, 65.9, 3661.0).map(::formatTime))
    }
}

class LyricsTest {
    @Test
    fun wordsCoverTheWholeLine() {
        val lyrics = ApiJson.decodeFromString<Lyrics>(
            """{"entry_id":"e_1","status":"found","source":"netease","lines":[
            {"at_ms":1000,"end_ms":3000,"text":"春日影","translation":"春日之影","timed":true,
             "words":[{"text":"春","start_ms":1000,"end_ms":1500},{"text":"日影","start_ms":1500,"end_ms":3000}]},
            {"at_ms":4000,"end_ms":6000,"text":"hello world","translation":"","timed":true,
             "words":[{"text":"hello","start_ms":4000,"end_ms":5000},{"text":"world","start_ms":5000,"end_ms":6000}]}]}""",
        )
        assertTrue(lyrics.isSynced && lyrics.sourceName == "网易云音乐")
        assertEquals(listOf("春", "日影"), lyrics.lines[0].timedWords.map { it.text })
        // 逐字内容里没有空格，要从原文补回来。
        assertEquals(listOf("hello ", "world"), lyrics.lines[1].timedWords.map { it.text })
    }

    @Test
    fun ignoresWordsThatDoNotMatch() {
        fun words(text: String, vararg words: String, timed: Boolean = true) =
            LyricLine(text = text, timed = timed, words = words.map { LyricLine.Word(it, 0, 1) }).timedWords.map { it.text }
        assertTrue(words("春日影", "春", "影").isEmpty())
        assertTrue(words("春日影", "春日").isEmpty())
        assertTrue(words("春日影", "春日影", timed = false).isEmpty())
        assertEquals(listOf("a ", "b"), words("a b", "a", " ", "b"))
    }

    @Test
    fun parsesLrc() {
        val lyrics = Lyrics.fromLrc(
            "[ti:x]\n[offset:500]\n[00:03.50][00:10]合唱\n[00:01.00]hello\n[00:01.00]你好\n[00:02.00]", null, "lrclib",
        )
        assertEquals(listOf(500, 3000, 9500), lyrics.lines.map { it.atMs })
        assertEquals(listOf(3000, 9500, 14500), lyrics.lines.map { it.endMs })
        assertEquals(listOf("hello", "合唱", "合唱"), lyrics.lines.map { it.text })
        assertEquals("你好", lyrics.lines[0].translation)
    }

    @Test
    fun plainLyricsHaveNoTimeline() {
        val lyrics = Lyrics.fromLrc(null, "a\n\nb", "lrclib")
        assertTrue(lyrics.lines.size == 2 && !lyrics.isSynced)
        assertEquals(Lyrics.Status.None, Lyrics.fromLrc("", " ", "").status)
    }
}
