import Foundation

#if canImport(FoundationNetworking)
    import FoundationNetworking
#endif

public struct APIError: Error, Sendable, Equatable, LocalizedError {
    public let status: Int
    public let code: String
    public let message: String

    init(status: Int, body: Data) {
        struct Body: Decodable {
            struct Detail: Decodable {
                let code: String
                let message: String
            }
            let error: Detail
        }
        let detail = try? JSON.decoder.decode(Body.self, from: body).error
        self.status = status
        code = detail?.code ?? "internal"
        message = detail?.message ?? "服务器返回了错误（HTTP \(status)）"
    }

    public var errorDescription: String? {
        switch code {
        case "unauthorized": "登录凭据无效或已吊销，请重新粘贴进入链接"
        case "stale_entry": "歌曲已经切换了"
        case "duplicate_track": "这首歌已在待播队列中"
        default: message
        }
    }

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

    // MARK: 点歌与播放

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
        let _: Ignored = try await post("\(roomPath)/playback/seek", Body(entry_id: entryID, position_sec: position))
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

    // MARK: 请求

    private var roomPath: String { "/v1/rooms/\(link.roomID)" }

    private struct Ignored: Decodable {}

    private func act(_ action: String, _ body: [String: String]) async throws {
        let _: Ignored = try await post("\(roomPath)/playback/\(action)", body)
    }

    private func get<T: Decodable>(_ path: String, query: [String: String] = [:]) async throws -> T {
        try await send(request(path, query: query))
    }

    private func post<T: Decodable>(_ path: String, _ body: some Encodable) async throws -> T {
        var request = request(path)
        request.httpMethod = "POST"
        request.httpBody = try JSONEncoder().encode(body)
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue(UUID().uuidString, forHTTPHeaderField: "Idempotency-Key")
        return try await send(request)
    }

    func request(_ path: String, query: [String: String] = [:]) -> URLRequest {
        var parts = URLComponents(url: link.server, resolvingAgainstBaseURL: false)!
        parts.path = path
        if !query.isEmpty {
            parts.queryItems = query.sorted { $0.key < $1.key }.map { URLQueryItem(name: $0.key, value: $0.value) }
            // URLComponents 不转义 +，而服务端会把它当成空格。
            parts.percentEncodedQuery = parts.percentEncodedQuery?.replacingOccurrences(of: "+", with: "%2B")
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
