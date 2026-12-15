import Foundation
import Testing

@testable import MusicGoKit

@Suite struct ExternalSearchTests {
    private func track(_ title: String, _ artist: String, source: String = "bilibili", id: String = "BV1", url: String = "")
        -> Track
    {
        Track(
            source: source, sourceId: id, title: title, artist: artist, durationSec: nil, coverUrl: "", url: url,
            capabilities: .init(audioStream: nil))
    }

    @Test func cleansTitles() {
        #expect(SearchSource.cleanQuery(title: "【MV】晴天 (Official Music Video)", artist: "周杰伦 - Topic") == "周杰伦 晴天")
        #expect(SearchSource.cleanQuery(title: "Shape of You [Lyrics]", artist: "Ed Sheeran VEVO") == "Ed Sheeran Shape of You")
        #expect(SearchSource.cleanQuery(title: "周杰伦 - 晴天", artist: "某频道") == "周杰伦 - 晴天")
        #expect(SearchSource.cleanQuery(title: "晴天 高清", artist: "") == "晴天")
        #expect(SearchSource.cleanQuery(title: "【MV】", artist: "") == "【MV】")
    }

    @Test func buildsURLs() {
        let spotify = SearchSource.defaults[0]
        #expect(
            spotify.url(for: track("晴天", "周杰伦"))?.absoluteString
                == "https://open.spotify.com/search/%E5%91%A8%E6%9D%B0%E4%BC%A6%20%E6%99%B4%E5%A4%A9")
        #expect(spotify.url(for: track("x", "y"), cleanQuery: "A&B")?.absoluteString == "https://open.spotify.com/search/A%26B")
        let ytm = SearchSource.defaults.first { $0.id == "youtube_music" }!
        #expect(ytm.url(for: track("x", "y", source: "youtube", id: "abc"))?.absoluteString == "https://music.youtube.com/watch?v=abc")
        let netease = SearchSource.defaults.first { $0.id == "netease" }!
        let original = "https://music.163.com/song?id=1"
        #expect(netease.url(for: track("x", "y", source: "netease", url: original))?.absoluteString == original)
        let custom = SearchSource(id: "c", name: "Bandcamp", urlTemplate: "https://bandcamp.com/search?q=%s&x=%s")
        #expect(custom.url(for: track("a", ""))?.absoluteString == "https://bandcamp.com/search?q=a&x=a")
    }

    @Test func validatesTemplates() {
        #expect(SearchSource.problem(in: "") != nil)
        #expect(SearchSource.problem(in: "https://example.com/search") != nil)
        #expect(SearchSource.problem(in: "javascript:alert(%s)") != nil)
        #expect(SearchSource.problem(in: "example.com/?q=%s") != nil)
        #expect(SearchSource.problem(in: "https://example.com/?q=%s") == nil)
        #expect(SearchSource.webURL("javascript:alert(1)") == nil)
    }

    @Test func storedListSurvivesBadEntries() {
        #expect(SearchSource.decodeList(nil) == SearchSource.defaults)
        #expect(SearchSource.decodeList(Data("[]".utf8)) == SearchSource.defaults)
        let text = #"[{"id":"a","name":"A","urlTemplate":"https://a.com/?q=%s"},{"id":"a","name":"dup","urlTemplate":"https://b.com/%s"},{"id":"b","name":"B","urlTemplate":"no"}]"#
        #expect(SearchSource.decodeList(Data(text.utf8)).map(\.name) == ["A"])
        let list = [SearchSource(id: "x", name: "X", urlTemplate: "https://x.com/%s")]
        #expect(SearchSource.decodeList(SearchSource.encodeList(list)) == list)
    }
}

@Suite struct LibraryDecodingTests {
    @Test func playlistPage() throws {
        let text = #"""
            {"playlist":{"id":"favorites","name":"我的收藏","kind":"favorites","description":"","item_count":1,"cover_urls":null,
             "created_at":"2026-12-15T10:00:00Z","updated_at":"2026-12-15T10:00:00Z"},
             "items":[{"id":"pi_1","source":"bilibili","source_id":"BV1","title":"晴天","artist":"周杰伦","duration_sec":null,
             "cover_url":"","url":"https://b23.tv/x","clean_query":"周杰伦 晴天","room_id":"r_1","room_name":"一起听",
             "requested_by_name":"小明","added_at":"2026-12-15T10:00:00.123456789Z"}],"next_cursor":""}
            """#
        let page = try JSON.decoder.decode(PlaylistPage.self, from: Data(text.utf8))
        #expect(page.playlist.isFavorites && page.playlist.itemCount == 1)
        #expect(page.items[0].track.favoriteKey == "bilibili:BV1")
        #expect(page.items[0].origin == "来自「一起听」 · 小明 点的")
    }

    @Test func sessions() throws {
        let text = #"""
            {"gap_minutes":60,"sessions":[{"session_key":"s1","started_at":"2026-12-15T10:00:00Z","ended_at":"2026-12-15T11:00:00Z",
             "ongoing":true,"track_count":1,"dj_sets":null,"items":[{"entry_id":"e_1","track":{"source":"bilibili","source_id":"BV1",
             "title":"晴天","artist":"周杰伦","cover_url":"","url":"","capabilities":{}},"clean_query":"周杰伦 晴天","requested_by":"u_1",
             "requested_by_name":"小明","on_behalf_of":"小红","started_at":"2026-12-15T10:00:00Z","ended_at":"0001-01-01T00:00:00Z"}]}]}
            """#
        struct Response: Decodable { let sessions: [ListeningSession] }
        let sessions = try JSON.decoder.decode(Response.self, from: Data(text.utf8)).sessions
        #expect(sessions[0].ongoing && sessions[0].items[0].requester == "小红")
    }
}
