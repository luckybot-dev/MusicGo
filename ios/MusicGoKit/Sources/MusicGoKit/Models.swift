import Foundation

// 字段含义见 docs/api.md。这里只声明客户端用到的字段。

public struct User: Codable, Sendable, Equatable {
    public let id: String
    public let name: String
}

public struct Source: Codable, Sendable, Equatable, Identifiable {
    public let id: String
    public let name: String
}

public struct Track: Codable, Sendable, Equatable, Identifiable {
    public struct Capabilities: Codable, Sendable, Equatable {
        /// 音频由服务端转发，可以直接交给播放器。
        public let audioStream: Bool?
    }

    public let source: String
    public let sourceId: String
    public let title: String
    public let artist: String
    public let durationSec: Double?
    public let coverUrl: String
    public let capabilities: Capabilities

    public var id: String { "\(source)/\(sourceId)" }
    public var isStreamable: Bool { capabilities.audioStream == true }
    public var cover: URL? { coverUrl.isEmpty ? nil : URL(string: coverUrl) }
}

public struct QueueEntry: Codable, Sendable, Equatable, Identifiable {
    public let id: String
    public let track: Track
    public let requestedBy: String
}

public struct Playback: Codable, Sendable, Equatable {
    public enum Status: String, Codable, Sendable {
        case playing, paused, idle
    }

    public let entry: QueueEntry?
    public let status: Status
    public let positionSec: Double
    public let durationSec: Double?
    public let basePositionSec: Double
    public let baseAt: Date?
}

public struct Member: Codable, Sendable, Equatable {
    public let userId: String
    public let name: String
    public let role: String
}

public struct Votes: Codable, Sendable, Equatable {
    public let count: Int
    public let threshold: Int
    public let voters: [String]
}

public struct Room: Codable, Sendable, Equatable {
    public let id: String
    public let name: String
    public let revision: Int
    public let members: [Member]
    public let queue: [QueueEntry]
    public let playback: Playback
    public let votes: Votes
    public let online: [String]

    public func memberName(_ userID: String) -> String {
        members.first { $0.userId == userID }?.name ?? "已离开的成员"
    }

    /// 暂停、继续只有房主和管理员能用。
    public func canControl(_ userID: String) -> Bool {
        members.contains { $0.userId == userID && ($0.role == "owner" || $0.role == "admin") }
    }

    /// 能直接切歌；不能的话只能投票。
    public func canSkip(_ userID: String) -> Bool {
        canControl(userID) || playback.entry?.requestedBy == userID
    }
}

public struct VoteResult: Codable, Sendable, Equatable {
    public let count: Int
    public let threshold: Int
    public let skipped: Bool
}

/// WebSocket 消息。房间变化时一律重新要快照，所以事件内容不用解析。
public enum RoomMessage: Sendable, Equatable {
    case snapshot(Room)
    case changed
    /// 服务端拒绝了连接。重连时的 HTTP 请求会给出具体原因。
    case refused
    case other

    public init(_ data: Data) throws {
        struct Envelope: Decodable {
            let type: String
        }
        struct Snapshot: Decodable {
            let state: Room
        }
        switch try JSON.decoder.decode(Envelope.self, from: data).type {
        case "snapshot": self = .snapshot(try JSON.decoder.decode(Snapshot.self, from: data).state)
        case "event": self = .changed
        case "error": self = .refused
        default: self = .other
        }
    }
}

enum JSON {
    static var decoder: JSONDecoder {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        d.dateDecodingStrategy = .custom { decoder in
            let container = try decoder.singleValueContainer()
            let text = try container.decode(String.self)
            guard let date = parseDate(text) else {
                throw DecodingError.dataCorruptedError(in: container, debugDescription: "时间格式错误：\(text)")
            }
            return date
        }
        return d
    }

    /// 服务端的小数秒最多 9 位，系统的解析器不保证认得，所以自己处理小数部分。
    static func parseDate(_ text: String) -> Date? {
        var whole = text
        var fraction = 0.0
        if let dot = text.firstIndex(of: ".") {
            let end = text[dot...].dropFirst().firstIndex { !$0.isNumber } ?? text.endIndex
            guard let value = Double("0" + text[dot..<end]) else { return nil }
            fraction = value
            whole.removeSubrange(dot..<end)
        }
        guard let date = try? Date(whole, strategy: .iso8601) else { return nil }
        return date.addingTimeInterval(fraction)
    }
}
