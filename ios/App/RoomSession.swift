import Foundation
import MusicGoKit
import Observation

/// 一个房间的连接和状态。服务端是唯一事实来源，这里只保留它最近一次给的快照。
@MainActor @Observable
final class RoomSession {
    let client: APIClient
    let player: RoomPlayer
    private(set) var room: Room?
    private(set) var me: User?
    private(set) var clock = PlaybackClock()
    private(set) var isLive = false
    /// 凭据失效或被移出房间，不再重连。
    private(set) var endedReason: String?
    /// 给用户看的一次性提示。
    var notice: String?

    @ObservationIgnored private var connection: Task<Void, Never>?

    init(link: EntryLink) {
        client = APIClient(link: link)
        player = RoomPlayer(client: client)
        player.onNext = { [weak self] in
            guard let self, canSkip else { return }
            Task { await self.skip() }
        }
    }

    func start() {
        guard connection == nil else { return }
        connection = Task { await run() }
    }

    func stop() {
        connection?.cancel()
        connection = nil
        player.stop()
    }

    var position: TimeInterval { room.map { clock.position(of: $0.playback) } ?? 0 }
    var canControl: Bool { me.flatMap { room?.canControl($0.id) } ?? false }
    var canSkip: Bool { me.flatMap { room?.canSkip($0.id) } ?? false }
    var hasVoted: Bool { me.map { room?.votes.voters.contains($0.id) ?? false } ?? false }

    // MARK: 操作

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

    private func perform(_ action: () async throws -> Void) async {
        do {
            try await action()
        } catch {
            notice = error.localizedDescription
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

        let socket = URLSession.shared.webSocketTask(with: client.webSocketRequest())
        socket.resume()
        let ping = Task {
            while !Task.isCancelled {
                try await Task.sleep(for: .seconds(25))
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
        self.room = room
        player.follow(room.playback, clock: clock, canSkip: canSkip)
    }
}
