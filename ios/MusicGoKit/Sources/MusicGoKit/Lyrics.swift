import Foundation

public struct Lyrics: Codable, Sendable, Equatable {
    public enum Status: String, Codable, Sendable {
        case found
        /// 确实没有。
        case none
        /// 暂时问不到，可以重试。
        case unavailable
    }

    public let status: Status
    public let source: String
    public let lines: [LyricLine]

    public var isSynced: Bool { lines.contains { $0.atMs > 0 } }

    public var sourceName: String {
        switch source {
        case "netease": "网易云音乐"
        case "qq": "QQ 音乐"
        case "lrclib": "LRCLIB"
        default: source
        }
    }
}

public struct LyricLine: Codable, Sendable, Equatable {
    public struct Word: Codable, Sendable, Equatable {
        public let text: String
        public let startMs: Int
        public let endMs: Int

        public init(text: String, startMs: Int, endMs: Int) {
            self.text = text
            self.startMs = startMs
            self.endMs = endMs
        }
    }

    public let atMs: Int
    public let endMs: Int
    public let text: String
    public let translation: String
    /// `words` 是真的逐字时间，不是按字数估算的。
    public let timed: Bool
    public let words: [Word]

    /// 逐字时间，拼起来正好是 `text`。没有逐字时间，或与原文对不上时为空。
    public var timedWords: [Word] {
        guard timed else { return [] }
        var rest = text[...]
        var result: [Word] = []
        for word in words {
            let core = word.text.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !core.isEmpty else { continue }
            guard let found = rest.range(of: core) else { return [] }
            // 词与词之间的空格归前一个词。中间缺了字，说明对不上。
            let gap = rest[..<found.lowerBound]
            guard gap.allSatisfy(\.isWhitespace) else { return [] }
            if let last = result.popLast() {
                result.append(Word(text: last.text + gap, startMs: last.startMs, endMs: last.endMs))
            }
            result.append(Word(text: core, startMs: word.startMs, endMs: max(word.startMs, word.endMs)))
            rest = rest[found.upperBound...]
        }
        return rest.allSatisfy(\.isWhitespace) ? result : []
    }
}

// MARK: LRC

extension Lyrics {
    /// 解析 LRC。同一时刻有两行时，后一行当作翻译。没有时间轴时用纯文本。
    public init(lrc: String?, plain: String?, source: String) {
        self.source = source
        var offset = 0
        var entries: [(atMs: Int, text: String)] = []
        for line in (lrc ?? "").split(whereSeparator: \.isNewline) {
            if let tag = line.wholeMatch(of: /\s*\[offset:\s*([+-]?\d+)\]\s*/.ignoresCase()) {
                offset = Int(tag.1) ?? 0
                continue
            }
            let stamp = /\[(\d{1,3}):(\d{2})(?:[.:](\d{1,3}))?\]/
            let text = line.replacing(stamp, with: "").trimmingCharacters(in: .whitespaces)
            guard !text.isEmpty else { continue }
            for match in line.matches(of: stamp) {
                let fraction = (match.3.map(String.init) ?? "").padding(toLength: 3, withPad: "0", startingAt: 0)
                let ms = ((Int(match.1) ?? 0) * 60 + (Int(match.2) ?? 0)) * 1000 + (Int(fraction) ?? 0)
                entries.append((ms, text))
            }
        }

        if entries.isEmpty {
            lines = (plain ?? "").split(whereSeparator: \.isNewline)
                .map { $0.trimmingCharacters(in: .whitespaces) }
                .filter { !$0.isEmpty }
                .map { LyricLine(atMs: 0, endMs: 0, text: $0, translation: "", timed: false, words: []) }
            status = lines.isEmpty ? .none : .found
            return
        }

        // sorted 不保证稳定，所以时间相同时按原来的先后排。
        let sorted = entries.enumerated()
            .sorted { ($0.element.atMs, $0.offset) < ($1.element.atMs, $1.offset) }
            .map(\.element)
        var merged: [(atMs: Int, text: String, translation: String)] = []
        for entry in sorted {
            if let last = merged.last, entry.atMs - last.atMs < 20 {
                if last.translation.isEmpty, last.text != entry.text {
                    merged[merged.count - 1].translation = entry.text
                }
            } else {
                merged.append((entry.atMs, entry.text, ""))
            }
        }
        // offset 为正表示歌词要提前。
        lines = merged.enumerated().map { index, line in
            let next = index + 1 < merged.count ? merged[index + 1].atMs : line.atMs + 5000
            return LyricLine(
                atMs: max(0, line.atMs - offset), endMs: max(0, next - offset),
                text: line.text, translation: line.translation, timed: false, words: [])
        }
        status = .found
    }
}

/// LRCLIB 上的一份歌词，用于手动搜索。
public struct LRCLIBRecord: Codable, Sendable, Equatable, Identifiable {
    public let id: Int
    public let trackName: String
    public let artistName: String
    public let duration: Double?
    public let plainLyrics: String?
    public let syncedLyrics: String?

    public var lyrics: Lyrics { Lyrics(lrc: syncedLyrics, plain: plainLyrics, source: "lrclib") }
}
