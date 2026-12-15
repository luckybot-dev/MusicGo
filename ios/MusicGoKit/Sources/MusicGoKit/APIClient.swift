import Foundation

#if canImport(FoundationNetworking)
    import FoundationNetworking
#endif

public struct APIError: Error, Sendable, Equatable, LocalizedError {
    public let status: Int
    public let code: String
    public let message: String
    /// 限流时，多少秒后可以再试。
    public let retryAfter: Double?
    private let limit: Int?

    init(status: Int, body: Data) {
        struct Body: Decodable {
            struct Detail: Decodable {
                struct Details: Decodable {
                    let retryAfterSeconds: Double?
                    let limit: Int?
                }
                let code: String
                let message: String
                let details: Details?
            }
            let error: Detail
        }
        let detail = try? JSON.decoder.decode(Body.self, from: body).error
        self.status = status
        code = detail?.code ?? "internal"
        message = detail?.message ?? "服务器返回了错误（HTTP \(status)）"
        retryAfter = detail?.details?.retryAfterSeconds
        limit = detail?.details?.limit
    }

    public var errorDescription: String? {
        switch code {
        case "unauthorized": "登录凭据无效或已吊销，请重新粘贴进入链接"
        case "stale_entry": "歌曲已经切换了"
        case "duplicate_track": "这首歌已在待播队列中"
        case "invite_invalid": "邀请码无效，请向房主要最新的邀请码"
        case "queue_limit_exceeded": limit.map { "你的待播歌曲已达上限（\($0) 首）" } ?? message
        case "unsupported_url": "认不出这个链接，请换一个，或改用歌名搜索"
        case "rate_limited": retryAfter.map { "操作太频繁，请 \(Int($0.rounded(.up))) 秒后再试" } ?? message
        default: message
        }
    }

    /// 服务端明确拒绝的，再试也一样。
    public var isRefusal: Bool { (400..<500).contains(status) && status != 429 }

    /// 重试也没用：凭据失效、不是成员，或房间不存在。
    public var endsSession: Bool { ["unauthorized", "forbidden", "not_found"].contains(code) }
}

public struct APIClient: Sendable {
    public let link: EntryLink
    private let session: URLSession

    public init(link: EntryLink, session: URLSession = .shared) {
        self.link = link
        self.session = session
    }

    // MARK: 读取

    public func me() async throws -> User {
        try await get("/v1/me")
    }

    public func clock() async throws -> PlaybackClock {
        struct Response: Decodable {
            let unixMs: Double
        }
        let sent = Date()
        let time: Response = try await get("/v1/time")
        return PlaybackClock(sent: sent, received: Date(), serverUnixMs: time.unixMs)
    }

    public func room() async throws -> Room {
        struct Response: Decodable {
            let room: Room
        }
        let response: Response = try await get(roomPath)
        return response.room
    }

    /// 账号所在的房间。
    public func roomIDs() async throws -> [String] {
        struct Response: Decodable {
            struct Summary: Decodable {
                let id: String
            }
            let rooms: [Summary]
        }
        let response: Response = try await get("/v1/rooms")
        return response.rooms.map(\.id)
    }

    public func sources() async throws -> [Source] {
        struct Response: Decodable {
            let sources: [Source]
        }
        let response: Response = try await get("/v1/sources")
        return response.sources
    }

    public func search(_ query: String, source: String) async throws -> [Track] {
        struct Response: Decodable {
            let tracks: [Track]
        }
        let response: Response = try await get("/v1/tracks/search", query: ["source": source, "q": query, "limit": "20"])
        return response.tracks
    }

    public func lyrics(_ entryID: String) async throws -> Lyrics {
        try await get("\(roomPath)/lyrics", query: ["entry_id": entryID])
    }

    /// 在 LRCLIB 上手动找歌词。直接访问第三方网站，不带房间的令牌。
    public func searchLRCLIB(_ query: String) async throws -> [LRCLIBRecord] {
        var parts = URLComponents(string: "https://lrclib.net/api/search")!
        parts.setQuery(["q": query])
        let (data, response) = try await session.data(from: parts.url!)
        guard (response as? HTTPURLResponse)?.statusCode == 200 else { throw URLError(.badServerResponse) }
        return try JSONDecoder().decode([LRCLIBRecord].self, from: data).filter { $0.lyrics.status == .found }
    }

    // MARK: 点歌与播放

    /// 认出链接是哪首歌，不点歌。
    public func resolve(url: String) async throws -> Track {
        try await post("/v1/tracks/resolve", ["url": url])
    }

    @discardableResult
    public func enqueue(_ track: Track) async throws -> QueueEntry {
        try await enqueue(["source": track.source, "track_id": track.sourceId])
    }

    @discardableResult
    public func enqueue(url: String) async throws -> QueueEntry {
        try await enqueue(["url": url])
    }

    private func enqueue(_ body: [String: String]) async throws -> QueueEntry {
        struct Response: Decodable {
            let entry: QueueEntry
        }
        let response: Response = try await post("\(roomPath)/queue", body)
        return response.entry
    }

    public func retract(_ entryID: String) async throws {
        try await change("DELETE", "\(roomPath)/queue/\(entryID)")
    }

    /// `position` 是移动后在待播队列里的下标。
    public func move(_ entryID: String, to position: Int) async throws {
        try await change("POST", "\(roomPath)/queue/\(entryID)/move", ["position": position])
    }

    /// 本机放不了这首歌。等于投一票切歌。
    public func reportUnplayable(_ entryID: String) async throws {
        try await act("unplayable", ["entry_id": entryID])
    }

    public func skip(_ entryID: String) async throws {
        try await act("skip", ["entry_id": entryID])
    }

    public func voteSkip(_ entryID: String) async throws -> VoteResult {
        try await post("\(roomPath)/playback/vote-skip", ["entry_id": entryID])
    }

    /// 房主和管理员能调整整个房间的进度。
    public func seek(_ entryID: String, to position: TimeInterval) async throws {
        struct Body: Encodable {
            let entry_id: String
            let position_sec: Double
        }
        try await change("POST", "\(roomPath)/playback/seek", Body(entry_id: entryID, position_sec: position))
    }

    public func pause() async throws { try await act("pause", [:]) }
    public func resume() async throws { try await act("resume", [:]) }

    /// 时长未知的歌，服务端靠客户端上报播完来切歌。
    public func reportCompleted(_ entryID: String) async throws {
        try await act("completed", ["entry_id": entryID])
    }

    /// 当前歌曲的音频地址。地址本身就是凭据，不要记录或分享。
    public func streamURL(_ entryID: String) async throws -> URL {
        struct Response: Decodable {
            let url: String
        }
        let response: Response = try await post("\(roomPath)/playback/stream", ["entry_id": entryID])
        guard let url = URL(string: response.url, relativeTo: link.server) else { throw URLError(.badURL) }
        return url.absoluteURL
    }

    /// 实时连接的请求。连着就算在线收听。
    public func webSocketRequest() -> URLRequest {
        var parts = URLComponents(url: link.server, resolvingAgainstBaseURL: false)!
        parts.scheme = parts.scheme == "http" ? "ws" : "wss"
        parts.path = "\(roomPath)/ws"
        var request = URLRequest(url: parts.url!)
        request.setValue("Bearer \(link.token)", forHTTPHeaderField: "Authorization")
        return request
    }

    // MARK: 房间管理

    public func join(inviteCode: String) async throws {
        try await change("POST", "\(roomPath)/join", ["invite_code": inviteCode])
    }

    public func resetInvite() async throws {
        try await change("POST", "\(roomPath)/invite/reset")
    }

    public func setRole(_ role: Role, of userID: String) async throws {
        try await change("POST", "\(roomPath)/members/\(userID)/role", ["role": role])
    }

    public func kick(_ userID: String) async throws {
        try await change("POST", "\(roomPath)/members/\(userID)/kick")
    }

    public func transferOwner(to userID: String) async throws {
        try await change("POST", "\(roomPath)/owner/transfer", ["user_id": userID])
    }

    public func update(name: String, settings: RoomSettings) async throws {
        struct Body: Encodable {
            let name: String
            let settings: RoomSettings

            enum Key: CodingKey { case name }

            func encode(to encoder: Encoder) throws {
                var container = encoder.container(keyedBy: Key.self)
                try container.encode(name, forKey: .name)
                try settings.encode(to: encoder)
            }
        }
        try await change("PATCH", "\(roomPath)/settings", Body(name: name, settings: settings))
    }

    // MARK: 收藏与歌单，跟着账号走，不分房间

    /// 收藏房间里放过或待播的一首，服务端会记下房间和点歌人。
    public func favorite(entryID: String) async throws {
        try await change("PUT", "/v1/me/favorites", ["room_id": link.roomID, "entry_id": entryID])
    }

    public func favorite(_ track: Track, context: FavoriteContext?) async throws {
        try await change("PUT", "/v1/me/favorites", FavoriteBody(track: track, context: context))
    }

    public func unfavorite(_ track: Track) async throws {
        let _: Ignored = try await write(
            "DELETE", "/v1/me/favorites", [String: String](), query: ["source": track.source, "source_id": track.sourceId])
    }

    /// 哪些已经收藏了，返回 `Track.favoriteKey`。一次最多查 200 首。
    public func favoriteKeys(of tracks: [Track]) async throws -> Set<String> {
        struct Ref: Encodable {
            let source: String
            let sourceId: String
        }
        struct Body: Encodable {
            let tracks: [Ref]
        }
        struct Response: Decodable {
            let favorited: [String]?
        }
        guard !tracks.isEmpty else { return [] }
        let refs = tracks.prefix(200).map { Ref(source: $0.source, sourceId: $0.sourceId) }
        let response: Response = try await post("/v1/me/favorites/check", Body(tracks: refs))
        return Set(response.favorited ?? [])
    }

    /// 第一个是默认收藏。
    public func playlists() async throws -> [Playlist] {
        struct Response: Decodable {
            let playlists: [Playlist]?
        }
        let response: Response = try await get("/v1/me/playlists")
        return response.playlists ?? []
    }

    /// `playlistID` 可以写 `favorites`，表示默认收藏。
    public func playlist(_ playlistID: String, search: String = "", cursor: String? = nil) async throws -> PlaylistPage {
        var query = ["limit": "100"]
        if !search.isEmpty { query["q"] = search }
        if let cursor, !cursor.isEmpty { query["cursor"] = cursor }
        return try await get("/v1/me/playlists/\(playlistID)", query: query)
    }

    /// 新建歌单，可以顺便放进这个房间放过的歌。返回新歌单和实际放进去的首数。
    public func createPlaylist(name: String, description: String = "", fromHistory entryIDs: [String] = []) async throws -> (
        Playlist, added: Int
    ) {
        struct Response: Decodable {
            let playlist: Playlist
            let added: Int?
        }
        let response: Response = try await post(
            "/v1/me/playlists",
            PlaylistBody(
                name: name, description: description.isEmpty ? nil : description,
                fromRoomHistory: entryIDs.isEmpty ? nil : .init(roomId: link.roomID, entryIds: entryIDs)))
        return (response.playlist, response.added ?? 0)
    }

    public func renamePlaylist(_ playlistID: String, to name: String) async throws {
        try await change("PATCH", "/v1/me/playlists/\(playlistID)", ["name": name])
    }

    public func deletePlaylist(_ playlistID: String) async throws {
        try await change("DELETE", "/v1/me/playlists/\(playlistID)")
    }

    /// 把一首歌加进自建歌单。返回实际加了几首（已经在里面的不算）。
    @discardableResult
    public func addToPlaylist(_ playlistID: String, track: Track, entryID: String?, context: FavoriteContext?) async throws -> Int {
        struct Body: Encodable {
            let items: [FavoriteBody]
        }
        struct Response: Decodable {
            let added: Int?
        }
        let response: Response = try await post(
            "/v1/me/playlists/\(playlistID)/items",
            Body(items: [FavoriteBody(track: track, context: context, entryID: entryID)]))
        return response.added ?? 0
    }

    public func removeFromPlaylist(_ playlistID: String, itemID: String) async throws {
        try await change("DELETE", "/v1/me/playlists/\(playlistID)/items/\(itemID)")
    }

    public func exportPlaylist(_ playlistID: String, format: ExportFormat) async throws -> ExportedFile {
        try await text(
            "/v1/me/playlists/\(playlistID)/export", query: ["format": format.rawValue, "clean": "1"],
            fallbackName: "musicgo-playlist.\(format.fileExtension)")
    }

    /// 一次点好几首，最多 50 首；有一首点不了就都不点。
    public func enqueue(_ tracks: [Track]) async throws {
        struct Op: Encodable {
            let op = "add"
            let source: String
            let sourceId: String
        }
        struct Body: Encodable {
            let ops: [Op]
        }
        try await change(
            "POST", "\(roomPath)/queue/batch", Body(ops: tracks.prefix(50).map { Op(source: $0.source, sourceId: $0.sourceId) }))
    }

    // MARK: 听歌场次

    /// 按静默超过一小时分成一场一场，新的在前；每场里按播放先后排。
    public func listeningSessions() async throws -> [ListeningSession] {
        struct Response: Decodable {
            let sessions: [ListeningSession]?
        }
        let response: Response = try await get(
            "\(roomPath)/history/sessions", query: ["gap_minutes": "60", "limit_sessions": "20"])
        return response.sessions ?? []
    }

    public func exportHistory(_ entryIDs: [String], format: ExportFormat) async throws -> ExportedFile {
        try await text(
            "\(roomPath)/history/export",
            query: ["format": format.rawValue, "clean": "1", "entry_ids": entryIDs.prefix(500).joined(separator: ",")],
            fallbackName: "musicgo-session.\(format.fileExtension)")
    }

    private struct FavoriteBody: Encodable {
        let track: Track
        let roomId: String?
        let roomName: String?
        let requestedByName: String?
        let entryId: String?

        init(track: Track, context: FavoriteContext?, entryID: String? = nil) {
            self.track = track
            roomId = context?.roomID
            roomName = context?.roomName
            requestedByName = context?.requestedByName
            entryId = entryID
        }
    }

    private struct PlaylistBody: Encodable {
        struct History: Encodable {
            let roomId: String
            let entryIds: [String]
        }
        let name: String
        let description: String?
        let fromRoomHistory: History?
    }

    // MARK: 请求

    private var roomPath: String { "/v1/rooms/\(link.roomID)" }

    private struct Ignored: Decodable {}

    private func act(_ action: String, _ body: [String: String]) async throws {
        try await change("POST", "\(roomPath)/playback/\(action)", body)
    }

    /// 只关心成不成功的写请求。
    private func change(_ method: String, _ path: String, _ body: some Encodable = [String: String]()) async throws {
        let _: Ignored = try await write(method, path, body)
    }

    private func get<T: Decodable>(_ path: String, query: [String: String] = [:]) async throws -> T {
        try await send(request(path, query: query))
    }

    private func post<T: Decodable>(_ path: String, _ body: some Encodable) async throws -> T {
        try await write("POST", path, body)
    }

    /// 导出文件这类不是 JSON 的回应。
    private func text(_ path: String, query: [String: String], fallbackName: String) async throws -> ExportedFile {
        let (data, response) = try await session.data(for: request(path, query: query))
        let http = response as? HTTPURLResponse
        let status = http?.statusCode ?? 0
        guard (200..<300).contains(status) else { throw APIError(status: status, body: data) }
        let disposition = http?.value(forHTTPHeaderField: "Content-Disposition") ?? ""
        let name = disposition.firstMatch(of: /filename="([^"]+)"/).map { String($0.1) } ?? fallbackName
        var text = String(decoding: data, as: UTF8.self)
        // CSV 开头的 BOM 是给 Excel 看的，复制成文字时不要。
        if text.hasPrefix("\u{FEFF}"), !name.hasSuffix(".csv") { text.removeFirst() }
        return ExportedFile(filename: name, text: text)
    }

    private func write<T: Decodable>(
        _ method: String, _ path: String, _ body: some Encodable, query: [String: String] = [:]
    ) async throws -> T {
        var request = request(path, query: query)
        request.httpMethod = method
        request.httpBody = try JSON.encoder.encode(body)
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue(UUID().uuidString, forHTTPHeaderField: "Idempotency-Key")
        return try await send(request)
    }

    func request(_ path: String, query: [String: String] = [:]) -> URLRequest {
        var parts = URLComponents(url: link.server, resolvingAgainstBaseURL: false)!
        parts.path = path
        if !query.isEmpty {
            parts.setQuery(query)
        }
        var request = URLRequest(url: parts.url!, timeoutInterval: 20)
        request.setValue("Bearer \(link.token)", forHTTPHeaderField: "Authorization")
        return request
    }

    private func send<T: Decodable>(_ request: URLRequest) async throws -> T {
        let (data, response) = try await session.data(for: request)
        let status = (response as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(status) else { throw APIError(status: status, body: data) }
        return try JSON.decoder.decode(T.self, from: data)
    }
}

extension URLComponents {
    fileprivate mutating func setQuery(_ query: [String: String]) {
        queryItems = query.sorted { $0.key < $1.key }.map { URLQueryItem(name: $0.key, value: $0.value) }
        // URLComponents 不转义 +，而服务端会把它当成空格。
        percentEncodedQuery = percentEncodedQuery?.replacingOccurrences(of: "+", with: "%2B")
    }
}
