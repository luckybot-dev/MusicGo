import MusicGoKit
import Observation
import SwiftUI

/// 去外部平台搜歌的来源和默认来源，存在本机。
@MainActor @Observable
final class SearchPreferences {
    private(set) var sources: [SearchSource]
    private(set) var preferredID: String

    private static let sourcesKey = "external_search_sources"
    private static let preferredKey = "external_search_preferred"

    init(defaults: UserDefaults = .standard) {
        let sources = SearchSource.decodeList(defaults.data(forKey: Self.sourcesKey))
        self.sources = sources
        let preferred = defaults.string(forKey: Self.preferredKey)
        preferredID = sources.first { $0.id == preferred }?.id ?? sources[0].id
    }

    /// 默认来源排在最前面。
    var ordered: [SearchSource] {
        sources.filter { $0.id == preferredID } + sources.filter { $0.id != preferredID }
    }

    func prefer(_ id: String) {
        guard sources.contains(where: { $0.id == id }) else { return }
        preferredID = id
        UserDefaults.standard.set(id, forKey: Self.preferredKey)
    }

    func update(_ sources: [SearchSource]) {
        guard !sources.isEmpty else { return }
        self.sources = sources
        UserDefaults.standard.set(SearchSource.encodeList(sources), forKey: Self.sourcesKey)
        if !sources.contains(where: { $0.id == preferredID }) { prefer(sources[0].id) }
    }

    func reset() {
        update(SearchSource.defaults)
        prefer(SearchSource.defaults[0].id)
    }
}

/// 一首歌的更多操作：收藏、加入歌单、去外部平台找。`extra` 放在最前面，比如「点歌」「移除」。
struct TrackMenu<Extra: View>: View {
    let session: RoomSession
    let track: Track
    /// 房间里的条目，收藏时服务端据此记下房间和点歌人。
    var entryID: String?
    var requester = ""
    var cleanQuery: String?
    var showsFavorite = true
    @ViewBuilder var extra: () -> Extra

    @Environment(\.openURL) private var openURL

    var body: some View {
        Menu {
            extra()
            if showsFavorite {
                let isFavorite = session.isFavorite(track)
                Button(isFavorite ? "取消收藏" : "收藏", systemImage: isFavorite ? "heart.slash" : "heart") {
                    Task { await session.toggleFavorite(track, entryID: entryID, requester: requester) }
                }
            }
            let custom = session.playlists.filter { !$0.isFavorites }
            if !custom.isEmpty {
                Menu("加入歌单", systemImage: "text.badge.plus") {
                    ForEach(custom) { playlist in
                        Button(playlist.name) {
                            Task {
                                await session.addToPlaylist(playlist, track: track, entryID: entryID, requester: requester)
                            }
                        }
                    }
                }
            }
            Section("外部搜歌") {
                ForEach(session.searchSources.ordered) { source in
                    if let url = source.url(for: track, cleanQuery: cleanQuery) {
                        Button("在 \(source.name) 中查找", systemImage: "magnifyingglass") { openURL(url) }
                    }
                }
                if let original = SearchSource.webURL(track.url) {
                    Button("打开原链接", systemImage: "link") { openURL(original) }
                }
            }
        } label: {
            Label("更多操作", systemImage: "ellipsis.circle")
                .labelStyle(.iconOnly)
                .frame(width: 36, height: 36)
                .contentShape(.rect)
        }
        // 在列表里只有点按钮才打开，点整行不打开。
        .buttonStyle(.borderless)
        .accessibilityLabel("\(track.title) 的更多操作")
        .accessibilityIdentifier("track-menu")
    }
}

extension TrackMenu where Extra == EmptyView {
    init(
        session: RoomSession, track: Track, entryID: String? = nil, requester: String = "", cleanQuery: String? = nil,
        showsFavorite: Bool = true
    ) {
        self.init(
            session: session, track: track, entryID: entryID, requester: requester, cleanQuery: cleanQuery,
            showsFavorite: showsFavorite
        ) { EmptyView() }
    }
}

/// 收藏按钮，实心表示已收藏。
struct FavoriteButton: View {
    let session: RoomSession
    let track: Track
    var entryID: String?
    var requester = ""

    var body: some View {
        let isFavorite = session.isFavorite(track)
        Button(isFavorite ? "取消收藏" : "收藏", systemImage: isFavorite ? "heart.fill" : "heart") {
            Task { await session.toggleFavorite(track, entryID: entryID, requester: requester) }
        }
        .contentTransition(.symbolEffect(.replace))
        .accessibilityIdentifier("favorite")
    }
}

/// 导出的文件，交给系统的分享面板。
struct SharedFile: Identifiable {
    let url: URL
    var id: URL { url }

    /// 写到临时目录。
    init(_ file: ExportedFile) throws {
        let url = FileManager.default.temporaryDirectory.appending(path: file.filename)
        try Data(file.text.utf8).write(to: url, options: .atomic)
        self.url = url
    }
}

struct ShareSheet: UIViewControllerRepresentable {
    let file: SharedFile

    func makeUIViewController(context: Context) -> UIActivityViewController {
        UIActivityViewController(activityItems: [file.url], applicationActivities: nil)
    }

    func updateUIViewController(_ controller: UIActivityViewController, context: Context) {}
}

extension View {
    /// 操作成功后在底部短暂显示一句话。
    func toast(_ session: RoomSession) -> some View {
        overlay(alignment: .bottom) {
            if let message = session.toast {
                Text(message)
                    .font(.subheadline.weight(.medium))
                    .padding(.horizontal, 16)
                    .padding(.vertical, 10)
                    .background(.thickMaterial, in: .capsule)
                    .shadow(color: .black.opacity(0.15), radius: 8, y: 2)
                    .padding(.bottom, 80)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                    .accessibilityAddTraits(.isStaticText)
                    .accessibilityIdentifier("toast")
            }
        }
        .animation(.smooth, value: session.toast)
    }
}
