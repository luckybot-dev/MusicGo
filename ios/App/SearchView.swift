import MusicGoKit
import SwiftUI

/// 搜歌名，或粘贴歌曲链接。点完留在这里，可以接着点。
struct SearchView: View {
    let session: RoomSession
    /// 打开时先搜这个。
    var initialQuery = ""
    var initialSource: String?

    @Environment(\.dismiss) private var dismiss
    @State private var query = ""
    @State private var sources: [Source] = []
    @State private var source = ""
    @State private var results: [Track] = []
    @State private var searched = ""
    @State private var isBusy = false
    @State private var ordered: Set<Track.ID> = []
    @State private var problem: String?

    var body: some View {
        NavigationStack {
            List {
                if sources.count > 1 {
                    Picker("音源", selection: $source) {
                        ForEach(sources) { Text($0.name).tag($0.id) }
                    }
                    .onChange(of: source) { if !searched.isEmpty { submit() } }
                }
                if let limitText {
                    Text(limitText).font(.footnote).foregroundStyle(.secondary)
                }
                if let problem {
                    Label(problem, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
                }
                ForEach(results) { track in
                    let isQueued = isQueued(track)
                    Button { order(track) } label: {
                        HStack {
                            TrackRow(track: track, detail: "")
                            Image(systemName: isQueued ? "checkmark.circle.fill" : "plus.circle").foregroundStyle(.tint)
                        }
                    }
                    .tint(.primary)
                    .disabled(isQueued || isFull)
                    .accessibilityValue(isQueued ? "已点" : "")
                    .accessibilityIdentifier("search-result")
                }
            }
            .overlay {
                if isBusy {
                    ProgressView()
                } else if results.isEmpty, problem == nil, !searched.isEmpty {
                    ContentUnavailableView.search(text: searched)
                }
            }
            .disabled(isBusy)
            .navigationTitle("点歌")
            .navigationBarTitleDisplayMode(.inline)
            .searchable(
                text: $query, placement: .navigationBarDrawer(displayMode: .always), prompt: "歌名、歌手，或歌曲链接")
            // 搜索时也留着「完成」，不用先退出搜索。
            .searchPresentationToolbarBehavior(.avoidHidingContent)
            .autocorrectionDisabled()
            .textInputAutocapitalization(.never)
            .onSubmit(of: .search, submit)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("完成") { dismiss() }.accessibilityIdentifier("close-search")
                }
            }
            .task {
                do {
                    sources = try await client.sources()
                    source = sources.first { $0.id == initialSource }?.id ?? sources.first?.id ?? ""
                    if !initialQuery.isEmpty {
                        query = initialQuery
                        submit()
                    }
                } catch {
                    problem = error.localizedDescription
                }
            }
        }
    }

    private var client: APIClient { session.client }

    private var pending: (count: Int, limit: Int?) {
        guard let me = session.me, let room = session.room else { return (0, nil) }
        return (room.pendingCount(me.id), room.pendingLimit(me.id))
    }

    private var isFull: Bool { pending.limit.map { pending.count >= $0 } ?? false }

    private var limitText: String? {
        let (count, limit) = pending
        guard let limit else { return nil }
        return isFull ? "你的待播歌曲已达上限（\(count) / \(limit) 首）" : "你的待播 \(count) / \(limit) 首"
    }

    private func isQueued(_ track: Track) -> Bool {
        ordered.contains(track.id) || session.room?.queue.contains { $0.track.id == track.id } == true
    }

    private func order(_ track: Track) {
        run { [client] in try await client.enqueue(track) } then: { _ in ordered.insert(track.id) }
    }

    private func submit() {
        let text = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        if text.contains("://") {
            run { [client] in try await client.resolve(url: text) } then: {
                results = [$0]
                searched = text
            }
        } else {
            let source = source
            run { [client] in try await client.search(text, source: source) } then: {
                results = $0
                searched = text
            }
        }
    }

    private func run<T: Sendable>(
        _ request: @escaping @Sendable () async throws -> T, then done: @escaping (T) -> Void
    ) {
        guard !isBusy else { return }
        isBusy = true
        problem = nil
        Task {
            defer { isBusy = false }
            do {
                done(try await request())
            } catch {
                problem = error.localizedDescription
            }
        }
    }
}
