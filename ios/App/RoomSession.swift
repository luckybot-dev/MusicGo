import Foundation
import MusicGoKit
import Observation

/// 一个房间的连接和状态。服务端是唯一事实来源，这里只保留它最近一次给的快照。
@MainActor @Observable
final class RoomSession {
    let client: APIClient
    let player: RoomPlayer
    let artwork = Artwork()
    private(set) var room: Room?
    private(set) var me: User?
    private(set) var clock = PlaybackClock()
    private(set) var isLive = false
    /// 凭据失效或被移出房间，不再重连。
    private(set) var endedReason: String?
    /// 给用户看的一次性提示。
    var notice: String?

    @ObservationIgnored private var connection: Task<Void, Never>?
    @ObservationIgnored private var coverLoad: Task<Void, Never>?
    @ObservationIgnored private var lastMessage = Date.distantPast
    @ObservationIgnored private var reported: Set<String> = []

    private static let pingInterval = 25.0

    init(link: EntryLink) {
        client = APIClient(link: link)
        player = RoomPlayer(client: client)
        player.onNext = { [weak self] in
            guard let self, canSkip else { return }
            Task { await self.skip() }
        }
        player.onPlay = { [weak self] in
            guard let self, canControl, room?.playback.status == .paused else { return }
            Task { await self.togglePause() }
        }
        player.onSeek = { [weak self] position in
            guard let self else { return }
            Task { await self.seek(to: position) }
        }
        player.onUnplayable = { [weak self] entryID in
            guard let self else { return }
            Task { await self.reportUnplayable(entryID) }
        }
    }

    func start() {
        guard connection == nil else { return }
        connection = Task { await run() }
    }

    func stop() {
        connection?.cancel()
        connection = nil
        coverLoad?.cancel()
        player.stop()
    }

    /// 回到前台。挂起期间连接多半已经断了，不等超时，马上重连。
    func wake() {
        guard connection != nil, endedReason == nil,
            !isLive || Date().timeIntervalSince(lastMessage) > Self.pingInterval + 5
        else { return }
        connection?.cancel()
        isLive = false
        connection = Task { await run() }
    }

    /// 歌词跟着耳朵听到的走，没有出声时跟着房间走。
    var lyricsPosition: TimeInterval { player.heardPosition ?? position }
    var position: TimeInterval { room.map { clock.position(of: $0.playback) } ?? 0 }
    var canControl: Bool { me.flatMap { room?.canControl($0.id) } ?? false }
    var canSkip: Bool { me.flatMap { room?.canSkip($0.id) } ?? false }
    var hasVoted: Bool { me.map { room?.votes.voters.contains($0.id) ?? false } ?? false }

    func canRetract(_ entry: QueueEntry) -> Bool { me.flatMap { room?.canRetract(entry, $0.id) } ?? false }

    // MARK: 操作

    func retract(_ entry: QueueEntry) async {
        await perform { try await self.client.retract(entry.id) }
    }

    /// 先在本机换好位置，免得松手后先弹回去；真正的顺序以服务端随后发来的为准。
    func move(_ entry: QueueEntry, to position: Int) async {
        guard let before = room?.queue, let from = before.firstIndex(where: { $0.id == entry.id }), from != position
        else { return }
        room?.queue.remove(at: from)
        room?.queue.insert(entry, at: position)
        let moved = room?.queue
        let done = await perform { try await self.client.move(entry.id, to: position) }
        if !done, room?.queue == moved { room?.queue = before }
    }

    /// 本机放不了当前这首，投一票切歌。每首只报一次。
    func reportUnplayable(_ entryID: String) async {
        guard reported.insert(entryID).inserted else { return }
        do {
            try await client.reportUnplayable(entryID)
        } catch let error as APIError where error.isRefusal {
        } catch {
            reported.remove(entryID)
        }
    }

    func hasReported(_ entryID: String) -> Bool { reported.contains(entryID) }

    func togglePause() async {
        let paused = room?.playback.status == .paused
        await perform { try await paused ? self.client.resume() : self.client.pause() }
    }

    func seek(to position: TimeInterval) async {
        guard canControl, let entry = room?.playback.entry else { return }
        await perform { try await self.client.seek(entry.id, to: position) }
    }

    func skip() async {
        guard let entry = room?.playback.entry else { return }
        let direct = canSkip
        await perform {
            if direct {
                try await self.client.skip(entry.id)
            } else {
                let vote = try await self.client.voteSkip(entry.id)
                if !vote.skipped { self.notice = "已投票切歌（\(vote.count)/\(vote.threshold)）" }
            }
        }
    }

    @discardableResult
    func perform(_ action: () async throws -> Void) async -> Bool {
        do {
            try await action()
            return true
        } catch {
            notice = error.localizedDescription
            return false
        }
    }

    // MARK: 连接

    private func run() async {
        var delay = 1.0
        while !Task.isCancelled {
            do {
                // 连上过再断开的（如从后台回来），马上重连。
                try await connectOnce { delay = 0.2 }
            } catch let error as APIError where error.endsSession {
                endedReason = error.localizedDescription
                player.stop()
                return
            } catch {}
            guard !Task.isCancelled else { return }
            isLive = false
            try? await Task.sleep(for: .seconds(delay))
            delay = min(max(1, delay * 2), 15)
        }
    }

    /// 连到断开为止。
    private func connectOnce(onLive: () -> Void) async throws {
        me = try await client.me()
        clock = try await client.clock()
        apply(try await client.room())
        player.retry()

        let socket = URLSession.shared.webSocketTask(with: client.webSocketRequest())
        socket.resume()
        let ping = Task {
            var count = 0
            while !Task.isCancelled {
                try await Task.sleep(for: .seconds(Self.pingInterval))
                count += 1
                // 大约每五分钟校一次时钟。
                if count % 12 == 0, let fresh = try? await client.clock() {
                    clock = fresh
                    if let room { apply(room) }
                }
                do {
                    try await socket.send(.string(#"{"type":"ping"}"#))
                } catch {
                    socket.cancel()
                    throw error
                }
            }
        }
        defer {
            ping.cancel()
            socket.cancel(with: .goingAway, reason: nil)
        }

        try await withTaskCancellationHandler {
            while !Task.isCancelled {
                let data: Data
                switch try await socket.receive() {
                case .string(let text): data = Data(text.utf8)
                case .data(let raw): data = raw
                @unknown default: continue
                }
                lastMessage = Date()
                switch try RoomMessage(data) {
                case .snapshot(let room):
                    isLive = true
                    onLive()
                    apply(room)
                case .changed:
                    try await socket.send(.string(#"{"type":"sync"}"#))
                case .refused:
                    return
                case .other:
                    break
                }
            }
        } onCancel: {
            socket.cancel()
        }
    }

    private func apply(_ room: Room) {
        guard !Task.isCancelled else { return }
        let oldCover = self.room?.playback.entry?.track.cover
        self.room = room
        player.follow(room.playback, clock: clock, canSkip: canSkip, canControl: canControl)
        let cover = room.playback.entry?.track.cover
        guard cover != oldCover else { return }
        coverLoad?.cancel()
        player.setCover(nil)
        coverLoad = Task {
            await artwork.load(cover)
            if !Task.isCancelled { player.setCover(artwork.image) }
        }
    }
}
