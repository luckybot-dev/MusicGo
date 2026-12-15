import MusicGoKit
import SwiftUI
import UIKit

/// 我的收藏和自建歌单。跟着账号走，在哪个房间都能用。
struct LibraryView: View {
    let session: RoomSession

    @Environment(\.dismiss) private var dismiss
    @State private var isCreating = false
    @State private var newName = ""

    var body: some View {
        NavigationStack {
            List {
                Section {
                    ForEach(session.playlists) { playlist in
                        NavigationLink(value: playlist.id) {
                            Label {
                                LabeledContent(playlist.name, value: "\(playlist.itemCount) 首")
                            } icon: {
                                Image(systemName: playlist.isFavorites ? "heart.fill" : "music.note.list")
                                    .foregroundStyle(playlist.isFavorites ? .pink : .accentColor)
                            }
                        }
                        .accessibilityIdentifier(playlist.isFavorites ? "favorites" : "playlist")
                    }
                } footer: {
                    Text("在待播、播放页或最近播放里点 ··· 就能收藏，或加入自建歌单。")
                }
            }
            .overlay {
                if session.playlists.isEmpty { ProgressView() }
            }
            .navigationDestination(for: String.self) { PlaylistView(session: session, playlistID: $0) }
            .navigationTitle("我的收藏")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() } }
                ToolbarItem(placement: .topBarLeading) {
                    Button("新建歌单", systemImage: "plus") {
                        newName = ""
                        isCreating = true
                    }
                    .accessibilityIdentifier("new-playlist")
                }
            }
            .alert("新建歌单", isPresented: $isCreating) {
                TextField("歌单名称，例如：周五深夜场", text: $newName)
                Button("取消", role: .cancel) {}
                Button("创建", action: create)
                    .disabled(newName.trimmingCharacters(in: .whitespaces).isEmpty)
            }
            .refreshable { await session.loadPlaylists(reportsErrors: true) }
            .task { await session.loadPlaylists(reportsErrors: true) }
        }
        .noticeAlert(session)
        .toast(session)
    }

    private func create() {
        let name = String(newName.trimmingCharacters(in: .whitespaces).prefix(60))
        guard !name.isEmpty else { return }
        Task {
            let client = session.client
            if await session.perform({ _ = try await client.createPlaylist(name: name) }) {
                session.show("已新建歌单「\(name)」")
                session.libraryChanged()
            }
        }
    }
}

/// 一个歌单里的歌。可以搜、点进当前房间、移除、导出；自建歌单还能改名和删除。
struct PlaylistView: View {
    let session: RoomSession
    let playlistID: String

    private struct LoadKey: Equatable {
        let search: String
        let version: Int
    }

    @Environment(\.dismiss) private var dismiss
    @State private var playlist: Playlist?
    @State private var items: [PlaylistItem] = []
    @State private var nextCursor: String?
    @State private var search = ""
    @State private var isLoading = true
    @State private var isBusy = false
    @State private var isRenaming = false
    @State private var newName = ""
    @State private var isConfirmingDelete = false
    @State private var sharedFile: SharedFile?

    private var client: APIClient { session.client }
    private var isCustom: Bool { playlist.map { !$0.isFavorites } ?? false }

    var body: some View {
        List {
            if let description = playlist?.description, !description.isEmpty, search.isEmpty {
                Text(description).font(.footnote).foregroundStyle(.secondary)
            }
            ForEach(items) { item in
                TrackRow(track: item.track, detail: item.origin) {
                    TrackMenu(
                        session: session, track: item.track, cleanQuery: item.cleanQuery,
                        showsFavorite: isCustom
                    ) {
                        Button("点进当前房间", systemImage: "plus") { order([item]) }
                        Button(
                            isCustom ? "从歌单移除" : "取消收藏", systemImage: isCustom ? "trash" : "heart.slash",
                            role: .destructive
                        ) { remove(item) }
                    }
                }
                .swipeActions(edge: .leading) {
                    Button("点歌", systemImage: "plus") { order([item]) }.tint(.green)
                }
                .swipeActions {
                    Button(isCustom ? "移除" : "取消收藏", systemImage: "trash", role: .destructive) { remove(item) }
                }
                .accessibilityIdentifier("playlist-item")
            }
            if let nextCursor, !nextCursor.isEmpty {
                Button("加载更多") { Task { await load(after: nextCursor) } }
                    .frame(maxWidth: .infinity)
                    .disabled(isLoading)
            }
        }
        .listStyle(.plain)
        .overlay {
            if items.isEmpty {
                if isLoading {
                    ProgressView()
                } else if !search.isEmpty {
                    ContentUnavailableView.search(text: search)
                } else {
                    ContentUnavailableView(
                        isCustom ? "歌单还是空的" : "还没有收藏歌曲", systemImage: isCustom ? "music.note.list" : "heart",
                        description: Text(isCustom ? "在歌曲的 ··· 里选「加入歌单」" : "在待播或播放页点 ♡ 就会收藏到这里"))
                }
            }
        }
        .searchable(text: $search, prompt: "搜索歌名、歌手或房间")
        .autocorrectionDisabled()
        .task(id: LoadKey(search: search, version: session.libraryVersion)) {
            // 打字时等停下来再搜。
            if !search.isEmpty { try? await Task.sleep(for: .milliseconds(300)) }
            guard !Task.isCancelled else { return }
            await load(after: nil)
        }
        .navigationTitle(playlist?.name ?? "")
        .toolbar {
            ToolbarItem(placement: .primaryAction) { actions }
        }
        .alert("重命名歌单", isPresented: $isRenaming) {
            TextField("歌单名称", text: $newName)
            Button("取消", role: .cancel) {}
            Button("保存", action: rename)
        }
        .confirmationDialog(
            "删除歌单「\(playlist?.name ?? "")」？", isPresented: $isConfirmingDelete, titleVisibility: .visible
        ) {
            Button("删除", role: .destructive, action: delete)
        } message: {
            Text("歌单里的歌不会从收藏里删掉。")
        }
        .sheet(item: $sharedFile) { ShareSheet(file: $0).ignoresSafeArea() }
    }

    private var actions: some View {
        Menu("歌单操作", systemImage: "ellipsis.circle") {
            Button("全部点进当前房间", systemImage: "text.badge.plus") { order(Array(items.prefix(50))) }
                .disabled(items.isEmpty)
            Section("导出") {
                Button("导出 CSV（Spotify 迁移）", systemImage: "square.and.arrow.up") { export(.csv) }
                Button("复制纯文本", systemImage: "doc.on.doc") { export(.txt) }
                Button("导出 JSON", systemImage: "curlybraces") { export(.json) }
            }
            .disabled(items.isEmpty)
            if isCustom {
                Section {
                    Button("重命名", systemImage: "pencil") {
                        newName = playlist?.name ?? ""
                        isRenaming = true
                    }
                    Button("删除歌单", systemImage: "trash", role: .destructive) { isConfirmingDelete = true }
                }
            }
        }
        .disabled(isBusy || playlist == nil)
        .accessibilityIdentifier("playlist-actions")
    }

    // MARK: 操作

    private func load(after cursor: String?) async {
        isLoading = true
        defer { isLoading = false }
        do {
            let page = try await client.playlist(playlistID, search: search, cursor: cursor)
            playlist = page.playlist
            nextCursor = page.nextCursor
            items = cursor == nil ? page.items : items + page.items
            if isCustom { await session.checkFavorites(page.items.map(\.track)) }
        } catch let error as APIError where error.code == "not_found" {
            dismiss()
        } catch is CancellationError {
        } catch {
            session.notice = error.localizedDescription
        }
    }

    private func remove(_ item: PlaylistItem) {
        guard let playlist else { return }
        items.removeAll { $0.id == item.id }
        run { [client] in try await client.removeFromPlaylist(playlist.id, itemID: item.id) } then: {
            session.libraryChanged()
        }
    }

    /// 一首用普通点歌，好几首一起点。
    private func order(_ chosen: [PlaylistItem]) {
        guard !chosen.isEmpty else { return }
        let tracks = chosen.map(\.track)
        run { [client] in
            if tracks.count == 1 {
                try await client.enqueue(tracks[0])
            } else {
                try await client.enqueue(tracks)
            }
        } then: {
            session.show(tracks.count == 1 ? "已点《\(tracks[0].title)》" : "已点 \(tracks.count) 首")
        }
    }

    private func export(_ format: ExportFormat) {
        let id = playlistID
        run { [client] in try await client.exportPlaylist(id, format: format) } then: { file in
            if format == .txt {
                UIPasteboard.general.string = file.text
                session.show("已复制，可以粘贴到网易云或 Soundiiz 导入")
            } else {
                do {
                    sharedFile = try SharedFile(file)
                } catch {
                    session.notice = error.localizedDescription
                }
            }
        }
    }

    private func rename() {
        let name = String(newName.trimmingCharacters(in: .whitespaces).prefix(60))
        guard let playlist, !name.isEmpty, name != playlist.name else { return }
        run { [client] in try await client.renamePlaylist(playlist.id, to: name) } then: { session.libraryChanged() }
    }

    private func delete() {
        guard let playlist else { return }
        run { [client] in try await client.deletePlaylist(playlist.id) } then: {
            session.show("已删除歌单「\(playlist.name)」")
            session.libraryChanged()
            dismiss()
        }
    }

    private func run<T: Sendable>(_ request: @escaping @Sendable () async throws -> T, then done: @escaping (T) -> Void) {
        guard !isBusy else { return }
        isBusy = true
        Task {
            defer { isBusy = false }
            do {
                done(try await request())
            } catch {
                session.notice = error.localizedDescription
                // 移除失败时把列表改回来。
                session.libraryChanged()
            }
        }
    }
}
