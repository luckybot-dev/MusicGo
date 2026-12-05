import MelismaKitSwiftUI
import MusicGoKit
import SwiftUI

/// 播放页里的歌词。滑动浏览，点一行跳到那里（要有控制权限），长按复制。
struct LyricsPanel: View {
    let session: RoomSession
    let model: LyricsModel
    let entry: QueueEntry

    @Environment(\.scenePhase) private var scenePhase
    @State private var isAdjusting = false

    var body: some View {
        content
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .overlay(alignment: .bottomTrailing) {
                Button("歌词设置", systemImage: "slider.horizontal.3") { isAdjusting = true }
                    .labelStyle(.iconOnly)
                    .frame(width: 40, height: 40)
                    .background(.black.opacity(0.25), in: .circle)
                    .accessibilityIdentifier("lyrics-options")
            }
            .sheet(isPresented: $isAdjusting) { LyricsOptions(session: session, model: model) }
            .task(id: entry.id) { await model.load(entry) }
            .task {
                while !Task.isCancelled {
                    model.synchronize()
                    try? await Task.sleep(for: .seconds(1))
                }
            }
            .onChange(of: session.room?.playback) { model.synchronize() }
            .onChange(of: session.player.state) { model.synchronize() }
            .onChange(of: scenePhase) { model.synchronize() }
    }

    @ViewBuilder private var content: some View {
        switch model.phase {
        case .loading:
            ProgressView().tint(.white)
        case .failed(let reason, let retryIn):
            message(retryIn.map { "\(reason)，\($0) 秒后重试" } ?? reason, canRetry: true)
        case .loaded(let lyrics) where lyrics.status != .found:
            message("这首歌没有歌词", canRetry: false)
        case .loaded(let lyrics) where !lyrics.isSynced:
            ScrollView {
                Text(lyrics.lines.map(\.text).joined(separator: "\n"))
                    .font(.title3.weight(.semibold))
                    .lineSpacing(12)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.bottom, 48)
            }
            .scrollIndicators(.hidden)
        case .loaded:
            MelismaKitViewRepresentable(view: model.surface)
                .mask {
                    LinearGradient(
                        stops: [
                            .init(color: .clear, location: 0), .init(color: .black, location: 0.1),
                            .init(color: .black, location: 0.88), .init(color: .clear, location: 1),
                        ], startPoint: .top, endPoint: .bottom)
                }
                // 歌词自带 20 点边距，抵消掉，好与下面的歌名对齐。
                .padding(.horizontal, -20)
        }
    }

    private func message(_ text: String, canRetry: Bool) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "quote.bubble").font(.largeTitle)
            Text(text).multilineTextAlignment(.center)
            HStack {
                if canRetry {
                    Button("重试") { Task { await model.load(entry, force: true) } }
                }
                Button("手动搜索") { isAdjusting = true }
            }
            .buttonStyle(.bordered)
            .tint(.white)
        }
        .foregroundStyle(.white.opacity(0.7))
    }
}

/// 调整歌词的时间，或换一份歌词。只影响本机。
private struct LyricsOptions: View {
    let session: RoomSession
    let model: LyricsModel

    @Environment(\.dismiss) private var dismiss
    @State private var query = ""
    @State private var results: [LRCLIBRecord]?
    @State private var problem: String?
    @State private var isSearching = false

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    Stepper(value: Binding(get: { model.offset }, set: { model.setOffset($0) }), in: -20...20, step: 0.1) {
                        Text(offsetText).monospacedDigit()
                    }
                    if model.offset != 0 {
                        Button("恢复原来的时间") { model.setOffset(0) }
                    }
                    if case .loaded(let lyrics) = model.phase, lyrics.status == .found {
                        LabeledContent("歌词来源", value: lyrics.sourceName + (model.isOverridden ? "（手动选的）" : ""))
                    }
                    if model.isOverridden {
                        Button("恢复自动匹配的歌词") { choose(nil) }
                    }
                } footer: {
                    Text("只影响这首歌在本机的显示。")
                }
                Section("在 LRCLIB 搜索歌词") {
                    TextField("歌名和歌手", text: $query)
                        .submitLabel(.search)
                        .onSubmit(search)
                    if isSearching { ProgressView() }
                    if let problem { Text(problem).foregroundStyle(.red) }
                    if results?.isEmpty == true { Text("没有找到，换个关键词试试").foregroundStyle(.secondary) }
                    ForEach(results ?? []) { record in
                        Button { choose(record) } label: {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(record.trackName)
                                Text(
                                    "\(record.artistName) · \(formatTime(record.duration)) · \(record.syncedLyrics == nil ? "没有时间轴" : "逐行")"
                                )
                                .font(.footnote)
                                .foregroundStyle(.secondary)
                            }
                        }
                        .tint(.primary)
                    }
                }
            }
            .navigationTitle("歌词设置")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { Button("完成") { dismiss() } }
            }
        }
        .presentationDetents([.medium, .large])
        .onAppear { query = model.searchQuery }
    }

    private var offsetText: String {
        let seconds = abs(model.offset).formatted(.number.precision(.fractionLength(1)))
        if model.offset == 0 { return "歌词时间：原样" }
        return model.offset > 0 ? "歌词提前 \(seconds) 秒" : "歌词延后 \(seconds) 秒"
    }

    private func choose(_ record: LRCLIBRecord?) {
        Task { await model.choose(record) }
        dismiss()
    }

    private func search() {
        let text = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, !isSearching else { return }
        isSearching = true
        problem = nil
        Task {
            defer { isSearching = false }
            do {
                results = try await session.client.searchLRCLIB(text)
            } catch {
                problem = error.localizedDescription
            }
        }
    }
}
