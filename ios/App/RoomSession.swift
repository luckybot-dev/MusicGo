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
    /// 操作成功后短暂显示的一句话。
    var toast: String?
    /// 去外部平台搜歌的来源，只存在本机。
    let searchSources = SearchPreferences()
    /// 已收藏的歌，只含房间里看得到的那些，键是 `Track.favoriteKey`。
    private(set) var favoriteKeys: Set<String> = []
    /// 自己的歌单，第一个是默认收藏。
    private(set) var playlists: [Playlist] = []
    /// 收藏或歌单变了就加一，打开着的歌单页据此重新加载。
    private(set) var libraryVersion = 0

    @ObservationIgnored private var favoriteCheck: Task<Void, Never>?
    @ObservationIgnored private var checkedTracks: [String] = []
    @ObservationIgnored private var toastClear: Task<Void, Never>?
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
        guard canSkip, let entry = room?.playback.entry else { return }
        await perform { try await self.client.skip(entry.id) }
    }

    /// 投一票，和网页版一样谁都能投，房主也可以；每首歌每人一票。
    func voteSkip() async {
        guard !hasVoted, let entry = room?.playback.entry else { return }
        await perform { _ = try await self.client.voteSkip(entry.id) }
    }

    // MARK: 收藏与歌单

    func isFavorite(_ track: Track) -> Bool { favoriteKeys.contains(track.favoriteKey) }

    /// 收藏时附带的房间和点歌人。
    func context(requester: String) -> FavoriteContext? {
        room.map { FavoriteContext(roomID: $0.id, roomName: $0.name, requestedByName: requester) }
    }

    /// 先在本机切换，失败了再改回来。`entryID` 是房间里的条目，服务端会据此记下来处。
    func toggleFavorite(_ track: Track, entryID: String?, requester: String) async {
        let key = track.favoriteKey
        let wasFavorite = favoriteKeys.contains(key)
        if wasFavorite { favoriteKeys.remove(key) } else { favoriteKeys.insert(key) }
        let context = context(requester: requester)
        let done = await perform { [client] in
            if wasFavorite {
                try await client.unfavorite(track)
            } else if let entryID {
                do {
                    try await client.favorite(entryID: entryID)
                } catch let error as APIError where error.code == "not_found" {
                    try await client.favorite(track, context: context)
                }
            } else {
                try await client.favorite(track, context: context)
            }
        }
        if done {
            show(wasFavorite ? "已取消收藏" : "已收藏")
            libraryChanged()
        } else if wasFavorite {
            favoriteKeys.insert(key)
        } else {
            favoriteKeys.remove(key)
        }
    }

    func addToPlaylist(_ playlist: Playlist, track: Track, entryID: String?, requester: String) async {
        let context = context(requester: requester)
        var added = 0
        let done = await perform { [client] in
            added = try await client.addToPlaylist(playlist.id, track: track, entryID: entryID, context: context)
        }
        guard done else { return }
        show(added > 0 ? "已加入「\(playlist.name)」" : "「\(playlist.name)」里已经有这首了")
        libraryChanged()
    }

    /// `reportsErrors` 为假时，失败了不提示，比如后台顺手刷新。
    func loadPlaylists(reportsErrors: Bool = false) async {
        do {
            playlists = try await client.playlists()
        } catch {
            if reportsErrors { notice = error.localizedDescription }
        }
    }

    /// 查歌单里的歌有没有收藏，结果并进 `favoriteKeys`。
    func checkFavorites(_ tracks: [Track]) async {
        guard let found = try? await client.favoriteKeys(of: tracks) else { return }
        for track in tracks.prefix(200) {
            if found.contains(track.favoriteKey) {
                favoriteKeys.insert(track.favoriteKey)
            } else {
                favoriteKeys.remove(track.favoriteKey)
            }
        }
    }

    /// 收藏或歌单变了：重新查收藏状态和歌单列表，打开着的歌单页也会刷新。
    func libraryChanged() {
        libraryVersion += 1
        checkedTracks = []
        refreshFavorites()
        Task { await loadPlaylists() }
    }

    /// 查正在放的、待播的和最近放过的歌有没有收藏。歌没变就不查。
    private func refreshFavorites() {
        guard let room else { return }
        var tracks = [room.playback.entry?.track].compactMap { $0 } + room.queue.map(\.track)
        tracks += room.history.prefix(20).map(\.track)
        var seen = Set<String>()
        tracks = tracks.filter { seen.insert($0.favoriteKey).inserted }
        let keys = tracks.map(\.favoriteKey).sorted()
        guard keys != checkedTracks else { return }
        checkedTracks = keys
        favoriteCheck?.cancel()
        favoriteCheck = Task { [client] in
            guard let found = try? await client.favoriteKeys(of: tracks), !Task.isCancelled else { return }
            favoriteKeys = found
        }
    }

    func show(_ message: String) {
        toast = message
        toastClear?.cancel()
        toastClear = Task {
            try? await Task.sleep(for: .seconds(2))
            if !Task.isCancelled { toast = nil }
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
        let isFirst = self.room == nil
        self.room = room
        player.follow(room.playback, clock: clock, canSkip: canSkip, canControl: canControl)
        refreshFavorites()
        if isFirst { Task { await loadPlaylists() } }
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
