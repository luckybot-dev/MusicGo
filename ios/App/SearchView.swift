import MusicGoKit
import SwiftUI

/// 搜歌名，或粘贴歌曲链接直接点。
struct SearchView: View {
    let client: APIClient

    @Environment(\.dismiss) private var dismiss
    @State private var query = ""
    @State private var sources: [Source] = []
    @State private var source = ""
    @State private var results: [Track] = []
    @State private var searched = ""
    @State private var isBusy = false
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
                if let problem {
                    Label(problem, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
                }
                ForEach(results) { track in
                    Button {
                        run { try await client.enqueue(track) } then: { _ in dismiss() }
                    } label: {
                        HStack {
                            TrackRow(track: track, detail: formatTime(track.durationSec))
                            Spacer()
                            Image(systemName: "plus.circle").foregroundStyle(.tint)
                        }
                    }
                    .tint(.primary)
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
            .autocorrectionDisabled()
            .textInputAutocapitalization(.never)
            .onSubmit(of: .search, submit)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("关闭") { dismiss() } }
            }
            .task {
                do {
                    sources = try await client.sources()
                    source = sources.first?.id ?? ""
                } catch {
                    problem = error.localizedDescription
                }
            }
        }
    }

    private func submit() {
        let text = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        if text.contains("://") {
            run { try await client.enqueue(url: text) } then: { _ in dismiss() }
        } else {
            let source = source
            run { try await client.search(text, source: source) } then: {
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
