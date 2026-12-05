import MelismaKit
import MusicGoKit
import SwiftUI
import UIKit

/// 当前歌曲的歌词。滚动和逐字高亮由 MelismaKit 按屏幕刷新率绘制，这里只负责取歌词和对时间。
@MainActor @Observable
final class LyricsModel {
    enum Phase {
        case loading
        case loaded(Lyrics)
        /// `retryIn` 是几秒后自动重试。
        case failed(String, retryIn: Int?)
    }

    private(set) var phase = Phase.loading
    /// 用的是手动选的歌词。
    private(set) var isOverridden = false
    /// 歌词提前几秒，按歌保存在本机。
    private(set) var offset = 0.0

    @ObservationIgnored let surface = MelismaKit.LyricsView(frame: .zero)
    @ObservationIgnored private let session: RoomSession
    @ObservationIgnored private var entry: QueueEntry?

    private static let retryDelays = [5, 10, 20]

    init(session: RoomSession) {
        self.session = session
        var style = LyricsConfiguration()
        style.fontSize = 30
        style.palette.mainInactive = LyricsColor(1, 1, 1, alpha: 0.4)
        style.palette.lineTimingInactive = LyricsColor(1, 1, 1, alpha: 0.4)
        style.palette.translation = LyricsColor(1, 1, 1, alpha: 0.6)
        style.palette.lineTimingSubInactive = LyricsColor(1, 1, 1, alpha: 0.6)
        if UIAccessibility.isReduceMotionEnabled {
            style.spring = false
            style.blur = false
            style.scale = false
            style.emphasis = false
            style.highlightMode = .discrete
        }
        surface.configuration = style
        surface.accessibilityLabel = "歌词"
        surface.accessibilityIdentifier = "lyrics"
        surface.onSeek = { [weak self] time in self?.seek(toLyric: time) }
        surface.onFrame = { [weak surface] frame in
            // 读屏时念当前这一行。
            guard let surface, let groups = surface.document?.groups, groups.indices.contains(frame.timeline.focus) else {
                return
            }
            let text = groups[frame.timeline.focus].main.text
            if surface.accessibilityValue != text { surface.accessibilityValue = text }
        }
    }

    // MARK: 加载

    /// 换歌时调用；同一首歌已经有结果时不重新取。
    func load(_ entry: QueueEntry, force: Bool = false) async {
        if !force, entry.id == self.entry?.id, case .loaded(let lyrics) = phase, lyrics.status != .unavailable { return }
        self.entry = entry
        offset = LyricsPreferences.offset(for: entry.track)
        if let record = LyricsPreferences.override(for: entry.track) {
            show(record.lyrics, isOverridden: true)
            return
        }

        phase = .loading
        for delay in Self.retryDelays + [nil] {
            var reason = "暂时查不到歌词"
            do {
                let lyrics = try await session.client.lyrics(entry.id)
                guard !Task.isCancelled else { return }
                if lyrics.status != .unavailable {
                    show(lyrics, isOverridden: false)
                    return
                }
            } catch {
                guard !Task.isCancelled else { return }
                reason = error.localizedDescription
                if (error as? APIError)?.isRefusal == true {
                    phase = .failed(reason, retryIn: nil)
                    return
                }
            }
            phase = .failed(reason, retryIn: delay)
            guard let delay else { return }
            try? await Task.sleep(for: .seconds(delay))
            guard !Task.isCancelled else { return }
        }
    }

    private func show(_ lyrics: Lyrics, isOverridden: Bool) {
        self.isOverridden = isOverridden
        applyOffset()
        if lyrics.status == .found, lyrics.isSynced {
            surface.install(document: LyricsDocument(lyrics), time: session.lyricsPosition, playing: isMoving)
        } else {
            surface.clear()
        }
        phase = .loaded(lyrics)
    }

    // MARK: 本机调整

    func setOffset(_ value: Double) {
        guard let entry else { return }
        offset = (value * 10).rounded() / 10
        LyricsPreferences.setOffset(offset, for: entry.track)
        applyOffset()
    }

    /// 选用手动搜到的歌词；传 nil 恢复服务端的歌词。
    func choose(_ record: LRCLIBRecord?) async {
        guard let entry else { return }
        LyricsPreferences.setOverride(record, for: entry.track)
        await load(entry, force: true)
    }

    var searchQuery: String { entry.map { "\($0.track.title) \($0.track.artist)" } ?? "" }

    private func applyOffset() {
        surface.configuration.timing.trackOffset = -offset
    }

    // MARK: 对时间

    /// MelismaKit 会自己往前推算，这里定期校准即可。
    func synchronize() {
        surface.synchronize(time: session.lyricsPosition, playing: isMoving, motion: .cascade)
    }

    private var isMoving: Bool {
        session.room?.playback.status == .playing && session.player.state != .loading
    }

    private func seek(toLyric time: TimeInterval) {
        guard session.canControl, session.room?.playback.durationSec != nil else { return }
        Task { await session.seek(to: max(0, time - offset)) }
    }
}

extension LyricsDocument {
    init(_ lyrics: Lyrics) {
        let lines = lyrics.lines.filter { !$0.text.isEmpty }.sorted { $0.atMs < $1.atMs }
        func range(_ start: Int, _ end: Int) -> LyricRange {
            LyricRange(Double(start) / 1000, Double(max(start, end)) / 1000)
        }
        let groups = lines.enumerated().map { index, line -> LyricGroup in
            let timed = line.timedWords
            let words = timed.isEmpty
                ? [LyricLine.Word(text: line.text, startMs: line.atMs, endMs: max(line.endMs, line.atMs + 500))] : timed
            return LyricGroup(
                main: MelismaKit.LyricLine(
                    id: "\(index)", range: range(words[0].startMs, words[words.count - 1].endMs),
                    words: words.enumerated().map { n, word in
                        LyricWord(id: "\(index)-\(n)", text: word.text, range: range(word.startMs, word.endMs))
                    },
                    translations: line.translation.isEmpty
                        ? [] : [LyricTextLayer(language: "zh-Hans", text: line.translation)],
                    isWordTimed: !timed.isEmpty))
        }
        self.init(
            groups: groups, title: "", duration: groups.map(\.main.range.end).max() ?? 0, diagnostics: [],
            timingMode: groups.contains { $0.main.isWordTimed } ? .word : .line)
    }

    private typealias LyricLine = MusicGoKit.LyricLine
}

/// 每首歌的歌词偏移和手动选的歌词，只存在本机。
private enum LyricsPreferences {
    private static let offsets = "lyrics.offsets"
    private static let overrides = "lyrics.overrides"

    static func offset(for track: Track) -> Double {
        UserDefaults.standard.dictionary(forKey: offsets)?[track.id] as? Double ?? 0
    }

    static func setOffset(_ value: Double, for track: Track) {
        set(value == 0 ? nil : value, in: offsets, for: track)
    }

    static func override(for track: Track) -> LRCLIBRecord? {
        (UserDefaults.standard.dictionary(forKey: overrides)?[track.id] as? Data)
            .flatMap { try? JSONDecoder().decode(LRCLIBRecord.self, from: $0) }
    }

    static func setOverride(_ record: LRCLIBRecord?, for track: Track) {
        set(record.flatMap { try? JSONEncoder().encode($0) }, in: overrides, for: track)
    }

    private static func set(_ value: Any?, in key: String, for track: Track) {
        var all = UserDefaults.standard.dictionary(forKey: key) ?? [:]
        all[track.id] = value
        UserDefaults.standard.set(all, forKey: key)
    }
}
