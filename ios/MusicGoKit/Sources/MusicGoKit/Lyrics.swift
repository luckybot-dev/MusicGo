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
    public let lines: [LyricLine]

    public var isSynced: Bool { lines.contains { $0.atMs > 0 } }

    /// 唱到哪一行；还没开始时为 nil。
    public func lineIndex(at position: TimeInterval) -> Int? {
        guard isSynced else { return nil }
        return lines.lastIndex { Double($0.atMs) <= position * 1000 }
    }
}

public struct LyricLine: Codable, Sendable, Equatable {
    public struct Word: Codable, Sendable, Equatable {
        public let text: String
        public let startMs: Int
        public let endMs: Int
    }

    public let atMs: Int
    public let text: String
    public let translation: String
    public let words: [Word]

    /// 这一行里已经唱到的部分。
    public func sungPrefix(at position: TimeInterval) -> String {
        guard !words.isEmpty, words.map(\.text).joined() == text else { return text }
        return words.prefix { Double($0.startMs) <= position * 1000 }.map(\.text).joined()
    }
}
