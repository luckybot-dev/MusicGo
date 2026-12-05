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

    @Test func explainsWhatIsMissing() {
        #expect(throws: EntryLink.Problem.notALink) { try EntryLink("mgt_a") }
        #expect(throws: EntryLink.Problem.notALink) { try EntryLink("") }
        #expect(throws: EntryLink.Problem.missingRoom) { try EntryLink("https://musicgo.example.com/#token=t") }
        #expect(throws: EntryLink.Problem.missingToken) { try EntryLink("https://musicgo.example.com/rooms/r_1") }
    }
}

@Suite struct DecodingTests {
    // 取自真实服务端的响应。
    static let room = """
        {"id":"r_1","name":"test","revision":4,"created_at":"2026-12-05T00:45:00.144804454Z","invite_code":"x",
        "settings":{"name":"test","vote_ratio":0.5},
        "members":[{"user_id":"u_1","name":"iOS","kind":"human","role":"owner","joined_at":"2026-12-05T00:45:00.144804454Z"},
        {"user_id":"u_2","name":"B","kind":"human","role":"member","joined_at":"2026-12-05T00:45:00Z"}],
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
        #expect(!room.canSkip("u_3"))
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

    @Test func followsThePosition() throws {
        let lyrics = try JSON.decoder.decode(Lyrics.self, from: Data(Self.found.utf8))
        #expect(lyrics.isSynced)
        #expect(lyrics.lineIndex(at: 0.5) == nil)
        #expect(lyrics.lineIndex(at: 1) == 0)
        #expect(lyrics.lineIndex(at: 3.5) == 0)
        #expect(lyrics.lineIndex(at: 99) == 1)
    }

    @Test func highlightsSungWords() throws {
        let lines = try JSON.decoder.decode(Lyrics.self, from: Data(Self.found.utf8)).lines
        #expect(lines[0].sungPrefix(at: 0.5) == "")
        #expect(lines[0].sungPrefix(at: 1.2) == "春")
        #expect(lines[0].sungPrefix(at: 2) == "春日影")
        // 逐字内容拼不回原文时整行高亮，不能丢字。
        #expect(lines[1].sungPrefix(at: 4.5) == "hello world")
    }

    @Test func missing() throws {
        let text = #"{"entry_id":"e_1","status":"unavailable","source":"","lines":[]}"#
        let lyrics = try JSON.decoder.decode(Lyrics.self, from: Data(text.utf8))
        #expect(lyrics.status == .unavailable && !lyrics.isSynced && lyrics.lineIndex(at: 5) == nil)
    }
}
