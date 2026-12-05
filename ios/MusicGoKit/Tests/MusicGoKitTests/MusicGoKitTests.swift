import Foundation
import Testing

@testable import MusicGoKit

@Suite struct EntryLinkTests {
    @Test(arguments: [
        "https://musicgo.example.com/rooms/r_1#token=mgt_a",
        "  https://musicgo.example.com/rooms/r_1/#token=mgt_a\n",
        "https://musicgo.example.com/?room=r_1#token=mgt_a",
        "https://musicgo.example.com/#room=r_1&token=mgt_a",
    ])
    func parses(_ text: String) throws {
        let link = try EntryLink(text)
        #expect(link.server.absoluteString == "https://musicgo.example.com")
        #expect(link.roomID == "r_1")
        #expect(link.token == "mgt_a")
    }

    @Test func keepsPort() throws {
        #expect(try EntryLink("http://localhost:8870/rooms/r_1#token=t").server.absoluteString == "http://localhost:8870")
    }

    @Test func roomIsOptionalAndInviteIsKept() throws {
        #expect(try EntryLink("https://musicgo.example.com/#token=t").roomID.isEmpty)
        let link = try EntryLink("https://musicgo.example.com/rooms/r_1?invite=Ab3xK9mQ#token=t")
        #expect(link.roomID == "r_1" && link.inviteCode == "Ab3xK9mQ")
    }

    /// 以前存在钥匙串里的链接没有邀请码。
    @Test func readsStoredLinks() throws {
        let old = #"{"server":"https://musicgo.example.com","roomID":"r_1","token":"t"}"#
        #expect(try JSONDecoder().decode(EntryLink.self, from: Data(old.utf8)).roomID == "r_1")
    }

    @Test func explainsWhatIsMissing() {
        #expect(throws: EntryLink.Problem.notALink) { try EntryLink("mgt_a") }
        #expect(throws: EntryLink.Problem.notALink) { try EntryLink("") }
        #expect(throws: EntryLink.Problem.missingToken) { try EntryLink("https://musicgo.example.com/rooms/r_1") }
    }
}

@Suite struct DecodingTests {
    // 取自真实服务端的响应。
    static let room = """
        {"id":"r_1","name":"test","revision":4,"created_at":"2026-12-05T00:45:00.144804454Z","invite_code":"x",
        "settings":{"name":"test","vote_ratio":0.5,"max_pending_human":5,"max_pending_agent":2,"order_mode":"fair",
        "auto_advance_grace_seconds":3},
        "members":[{"user_id":"u_1","name":"iOS","kind":"human","role":"owner","joined_at":"2026-12-05T00:45:00.144804454Z"},
        {"user_id":"u_2","name":"B","kind":"human","role":"member","joined_at":"2026-12-05T00:45:00Z"},
        {"user_id":"u_3","name":"C","kind":"agent","role":"admin","joined_at":"2026-12-05T00:45:00Z"}],
        "queue":[],"playback":{"entry_id":"e_1","entry":{"id":"e_1","track":{"source":"fake","source_id":"song1",
        "title":"Fake","artist":"A","duration_sec":null,"cover_url":"","url":"fake://track/song1",
        "capabilities":{"background_playback":true}},"requested_by":"u_2","queued_at":"2026-12-05T00:45:00.167982579Z"},
        "status":"playing","position_sec":0.01,"duration_sec":null,"base_position_sec":0,
        "base_at":"2026-12-05T00:45:00.167982579Z","started_at":"2026-12-05T00:45:00.167982579Z"},
        "votes":{"count":0,"threshold":1,"voters":[]},"online":[],"bindings":[],"history":[]}
        """

    @Test func snapshot() throws {
        let message = try RoomMessage(Data(#"{"type":"snapshot","revision":4,"state":\#(Self.room)}"#.utf8))
        guard case .snapshot(let room) = message else { Issue.record("不是快照"); return }
        #expect(room.playback.entry?.track.isStreamable == false)
        #expect(room.playback.entry?.track.cover == nil)
        #expect(room.canControl("u_1") && room.canSkip("u_1"))
        #expect(!room.canControl("u_2") && room.canSkip("u_2"))
        #expect(!room.canSkip("u_4") && !room.isOwner("u_3"))
        #expect(room.pendingLimit("u_1") == nil && room.pendingLimit("u_2") == 5 && room.pendingLimit("u_3") == 2)
        #expect(room.requester("u_3", onBehalfOf: "u_2") == "C（AI）代B 点的")
        #expect(room.requester("u_2", onBehalfOf: "") == "B 点的")
    }

    @Test func coversUseHTTPS() throws {
        let text = #"{"source":"s","source_id":"1","title":"","artist":"","duration_sec":null,"cover_url":"http://img.example.com/a.jpg?x=1","url":"","capabilities":{}}"#
        let track = try JSON.decoder.decode(Track.self, from: Data(text.utf8))
        #expect(track.cover?.absoluteString == "https://img.example.com/a.jpg?x=1")
    }

    @Test func settingsUseTheServersNames() throws {
        let settings = RoomSettings(
            voteRatio: 0.5, maxPendingHuman: 5, maxPendingAgent: 2, orderMode: .fifo, autoAdvanceGraceSeconds: 3)
        let text = String(decoding: try JSON.encoder.encode(settings), as: UTF8.self)
        for field in ["\"vote_ratio\":0.5", "\"max_pending_human\":5", "\"order_mode\":\"fifo\"", "\"auto_advance_grace_seconds\":3"] {
            #expect(text.contains(field))
        }
    }

    @Test func idlePlayback() throws {
        let text = #"{"entry_id":null,"entry":null,"status":"idle","position_sec":0,"duration_sec":null,"base_position_sec":0,"base_at":null,"started_at":null}"#
        let playback = try JSON.decoder.decode(Playback.self, from: Data(text.utf8))
        #expect(playback.entry == nil && PlaybackClock().position(of: playback) == 0)
    }

    @Test func otherMessages() throws {
        #expect(try RoomMessage(Data(#"{"type":"event","revision":5,"payload":{"type":"x"}}"#.utf8)) == .changed)
        #expect(try RoomMessage(Data(#"{"type":"pong"}"#.utf8)) == .other)
        #expect(try RoomMessage(Data(#"{"type":"error","error":{}}"#.utf8)) == .refused)
    }

    @Test func errors() {
        let error = APIError(status: 403, body: Data(#"{"error":{"code":"forbidden","message":"不是房间成员"}}"#.utf8))
        #expect(error.endsSession && error.localizedDescription == "不是房间成员")
        let limited = APIError(
            status: 429, body: Data(#"{"error":{"code":"rate_limited","message":"","details":{"retry_after_seconds":8}}}"#.utf8))
        #expect(limited.localizedDescription.contains("8 秒") && !limited.isRefusal)
        #expect(!APIError(status: 502, body: Data("<html>".utf8)).endsSession)
    }

    @Test func dates() throws {
        let whole = try #require(JSON.parseDate("2026-12-05T00:45:00Z"))
        let nano = try #require(JSON.parseDate("2026-12-05T00:45:00.167982579Z"))
        #expect(abs(nano.timeIntervalSince(whole) - 0.167982579) < 1e-5)
        #expect(JSON.parseDate("yesterday") == nil)
    }
}

@Suite struct PlaybackClockTests {
    let base = Date(timeIntervalSince1970: 1000)

    func playback(_ status: Playback.Status, duration: Double? = 60) -> Playback {
        Playback(entry: nil, status: status, positionSec: 10, durationSec: duration, basePositionSec: 10, baseAt: base)
    }

    @Test func followsTheServerClock() {
        let clock = PlaybackClock(
            sent: Date(timeIntervalSince1970: 990), received: Date(timeIntervalSince1970: 992), serverUnixMs: 996_000)
        #expect(clock.offset == 5)
        #expect(clock.position(of: playback(.playing), at: base) == 15)
        #expect(clock.position(of: playback(.paused), at: base + 30) == 10)
        #expect(clock.position(of: playback(.playing), at: base + 300) == 60)
        #expect(clock.position(of: playback(.playing, duration: nil), at: base + 300) == 315)
    }

    @Test func formats() {
        #expect(formatTime(nil) == "--:--")
        #expect(formatTime(65.9) == "1:05")
        #expect(formatTime(3661) == "1:01:01")
    }
}

@Suite struct RequestTests {
    @Test func escapesQueriesAndKeepsTheTokenOutOfTheURL() throws {
        let client = APIClient(link: try EntryLink("https://musicgo.example.com/rooms/r_1#token=mgt_a"))
        let request = client.request("/v1/tracks/search", query: ["q": "a+b & 夏"])
        #expect(request.url?.absoluteString == "https://musicgo.example.com/v1/tracks/search?q=a%2Bb%20%26%20%E5%A4%8F")
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer mgt_a")
        #expect(client.webSocketRequest().url?.absoluteString == "wss://musicgo.example.com/v1/rooms/r_1/ws")
    }
}

@Suite struct LyricsTests {
    static let found = """
        {"entry_id":"e_1","status":"found","source":"netease","lines":[
        {"at_ms":1000,"end_ms":3000,"text":"春日影","translation":"春日之影","timed":true,
         "words":[{"text":"春","start_ms":1000,"end_ms":1500},{"text":"日影","start_ms":1500,"end_ms":3000}]},
        {"at_ms":4000,"end_ms":6000,"text":"hello world","translation":"","timed":true,
         "words":[{"text":"hello","start_ms":4000,"end_ms":5000},{"text":"world","start_ms":5000,"end_ms":6000}]}]}
        """

    @Test func wordsCoverTheWholeLine() throws {
        let lyrics = try JSON.decoder.decode(Lyrics.self, from: Data(Self.found.utf8))
        #expect(lyrics.isSynced && lyrics.sourceName == "网易云音乐")
        #expect(lyrics.lines[0].timedWords.map(\.text) == ["春", "日影"])
        // 逐字内容里没有空格，要从原文补回来。
        #expect(lyrics.lines[1].timedWords.map(\.text) == ["hello ", "world"])
    }

    @Test func ignoresWordsThatDoNotMatch() {
        func words(_ text: String, _ words: [String], timed: Bool = true) -> [String] {
            let timedWords = words.map { LyricLine.Word(text: $0, startMs: 0, endMs: 1) }
            return LyricLine(atMs: 0, endMs: 1, text: text, translation: "", timed: timed, words: timedWords).timedWords.map(\.text)
        }
        #expect(words("春日影", ["春", "影"]).isEmpty)
        #expect(words("春日影", ["春日"]).isEmpty)
        #expect(words("春日影", ["春日影"], timed: false).isEmpty)
        #expect(words("a b", ["a", " ", "b"]) == ["a ", "b"])
    }

    @Test func parsesLRC() {
        let lyrics = Lyrics(
            lrc: "[ti:x]\n[offset:500]\n[00:03.50][00:10]合唱\n[00:01.00]hello\n[00:01.00]你好\n[00:02.00]", plain: nil, source: "lrclib")
        #expect(lyrics.lines.map(\.atMs) == [500, 3000, 9500])
        #expect(lyrics.lines.map(\.endMs) == [3000, 9500, 14500])
        #expect(lyrics.lines.map(\.text) == ["hello", "合唱", "合唱"])
        #expect(lyrics.lines[0].translation == "你好")
    }

    @Test func plainLyricsHaveNoTimeline() {
        let lyrics = Lyrics(lrc: nil, plain: "a\n\nb", source: "lrclib")
        #expect(lyrics.lines.count == 2 && !lyrics.isSynced)
        #expect(Lyrics(lrc: "", plain: " ", source: "").status == .none)
    }

    @Test func missing() throws {
        let text = #"{"entry_id":"e_1","status":"unavailable","source":"","lines":[]}"#
        let lyrics = try JSON.decoder.decode(Lyrics.self, from: Data(text.utf8))
        #expect(lyrics.status == .unavailable && !lyrics.isSynced)
    }
}
