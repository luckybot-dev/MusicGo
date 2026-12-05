// 改写自 Cassette 的 LyricsView.swift、LyricsLineView.swift 和 LyricsViewModel.swift
// Copyright (C) 2026 Mathieu Dubart
// 本文件按 Mozilla Public License 2.0 授权：https://mozilla.org/MPL/2.0/

import MusicGoKit
import SwiftUI

/// 跟着房间进度滚动的歌词。手动滑动后停几秒再继续跟随。
struct LyricsView: View {
    let session: RoomSession
    let entryID: String

    private enum Phase {
        case loading
        case loaded(Lyrics)
        case failed(String)
    }

    @State private var phase = Phase.loading
    @State private var attempt = 0
    @State private var currentIndex: Int?
    @State private var isBrowsing = false
    @State private var resume: Task<Void, Never>?

    private struct Request: Hashable {
        let entryID: String
        let attempt: Int
    }

    var body: some View {
        Group {
            switch phase {
            case .loading:
                ProgressView().tint(.white)
            case .failed(let reason):
                message(reason, canRetry: true)
            case .loaded(let lyrics):
                switch lyrics.status {
                case .found: lines(lyrics)
                case .none: message("这首歌没有歌词", canRetry: false)
                case .unavailable: message("暂时查不到歌词", canRetry: true)
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .task(id: Request(entryID: entryID, attempt: attempt)) { await load() }
        .onDisappear { resume?.cancel() }
    }

    private func load() async {
        phase = .loading
        currentIndex = nil
        isBrowsing = false
        let lyrics: Lyrics
        do {
            lyrics = try await session.client.lyrics(entryID)
        } catch {
            if !Task.isCancelled { phase = .failed(error.localizedDescription) }
            return
        }
        guard !Task.isCancelled else { return }
        currentIndex = lyrics.lineIndex(at: session.position)
        phase = .loaded(lyrics)
        while lyrics.isSynced, !Task.isCancelled {
            let index = lyrics.lineIndex(at: session.position)
            if index != currentIndex { currentIndex = index }
            try? await Task.sleep(for: .milliseconds(100))
        }
    }

    private func message(_ text: String, canRetry: Bool) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "quote.bubble").font(.largeTitle)
            Text(text)
            if canRetry {
                Button("重试") { attempt += 1 }.buttonStyle(.bordered).tint(.white)
            }
        }
        .foregroundStyle(.white.opacity(0.7))
    }

    private func lines(_ lyrics: Lyrics) -> some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 26) {
                    ForEach(Array(lyrics.lines.enumerated()), id: \.offset) { index, line in
                        LyricsLineView(
                            line: line,
                            distance: lyrics.isSynced && !isBrowsing ? currentIndex.map { abs(index - $0) } : nil,
                            isCurrent: index == currentIndex,
                            position: { session.position }
                        )
                        .contentShape(.rect)
                        .onTapGesture {
                            guard lyrics.isSynced, session.canControl else { return }
                            isBrowsing = false
                            Task { await session.seek(to: Double(line.atMs) / 1000) }
                        }
                    }
                }
                .padding(.vertical, 120)
            }
            .scrollIndicators(.hidden)
            .mask {
                LinearGradient(
                    stops: [
                        .init(color: .clear, location: 0), .init(color: .black, location: 0.12),
                        .init(color: .black, location: 0.85), .init(color: .clear, location: 1),
                    ], startPoint: .top, endPoint: .bottom)
            }
            .onAppear { proxy.scrollTo(currentIndex ?? 0, anchor: .center) }
            .onChange(of: currentIndex) { _, index in
                guard !isBrowsing, let index else { return }
                withAnimation(.smooth(duration: 0.5)) { proxy.scrollTo(index, anchor: .center) }
            }
            .onScrollPhaseChange { _, phase in
                if phase == .interacting {
                    browse()
                } else if phase == .idle, isBrowsing {
                    browse()
                }
            }
        }
    }

    private func browse() {
        isBrowsing = true
        resume?.cancel()
        resume = Task {
            try? await Task.sleep(for: .seconds(3))
            if !Task.isCancelled { isBrowsing = false }
        }
    }
}

/// 离当前行越远越淡、越模糊；当前行逐字点亮。
private struct LyricsLineView: View {
    let line: LyricLine
    /// 与当前行隔几行；nil 表示不分远近，都清楚显示。
    let distance: Int?
    let isCurrent: Bool
    let position: () -> TimeInterval

    private static let blurs: [CGFloat] = [0, 1, 2, 3.5]
    private static let opacities = [1, 0.6, 0.4, 0.25]

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if isCurrent {
                TimelineView(.periodic(from: .now, by: 0.1)) { _ in text(sung: line.sungPrefix(at: position())) }
            } else {
                text(sung: line.text)
            }
            if !line.translation.isEmpty {
                Text(line.translation).font(.body.weight(.medium)).foregroundStyle(.white.opacity(0.7))
            }
        }
        .multilineTextAlignment(.leading)
        .frame(maxWidth: .infinity, alignment: .leading)
        .opacity(distance.map { Self.opacities[min($0, 3)] } ?? 0.9)
        .blur(radius: distance.map { Self.blurs[min($0, 3)] } ?? 0)
        .scaleEffect(isCurrent ? 1 : 0.96, anchor: .leading)
        .animation(.easeInOut(duration: 0.3), value: distance)
    }

    private func text(sung: String) -> some View {
        var shown = AttributedString(line.text.isEmpty ? "♪" : line.text)
        shown.foregroundColor = .white
        if let start = shown.characters.index(
            shown.startIndex, offsetBy: sung.count, limitedBy: shown.endIndex), !line.text.isEmpty
        {
            shown[start..<shown.endIndex].foregroundColor = .white.opacity(0.4)
        }
        return Text(shown).font(.title2.bold())
    }
}
