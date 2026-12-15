import Foundation

// 字段含义见 docs/api.md。这里只声明客户端用到的字段。

public enum Role: String, Codable, Sendable {
    case owner, admin, member
}

public enum UserKind: String, Codable, Sendable {
    case human, agent
}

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
    public let url: String
    public let capabilities: Capabilities

    public var id: String { "\(source)/\(sourceId)" }
    public var isStreamable: Bool { capabilities.audioStream == true }
    /// 只能用 YouTube 官方的内嵌播放器播放。
    public var youTubeID: String? { source == "youtube" ? sourceId : nil }

    /// 有的音源给的是 http 地址，系统不允许加载；这些图床都支持 https。
    public var cover: URL? {
        guard !coverUrl.isEmpty, var parts = URLComponents(string: coverUrl) else { return nil }
        if parts.scheme == "http" { parts.scheme = "https" }
        return parts.url
    }
}

public struct QueueEntry: Codable, Sendable, Equatable, Identifiable {
    public let id: String
    public let track: Track
    public let requestedBy: String
    public let onBehalfOf: String?
}

public struct HistoryItem: Codable, Sendable, Equatable, Identifiable {
    public let entryId: String
    public let track: Track
    public let requestedBy: String
    public let onBehalfOf: String?

    public var id: String { entryId }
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

public struct Member: Codable, Sendable, Equatable, Identifiable {
    public let userId: String
    public let name: String
    public let kind: UserKind
    public let role: Role

    public var id: String { userId }
}

public struct Votes: Codable, Sendable, Equatable {
    public let count: Int
    public let threshold: Int
    public let voters: [String]
}

public struct RoomSettings: Codable, Sendable, Equatable {
    public enum OrderMode: String, Codable, Sendable, CaseIterable {
        case fair, fifo
    }

    public var voteRatio: Double
    public var maxPendingHuman: Int
    public var maxPendingAgent: Int
    public var orderMode: OrderMode
    public var autoAdvanceGraceSeconds: Int
}

public struct Room: Codable, Sendable, Equatable {
    public let id: String
    public let name: String
    public let revision: Int
    /// 只有房主和管理员能看到。
    public let inviteCode: String?
    public let settings: RoomSettings
    public let members: [Member]
    public var queue: [QueueEntry]
    public let playback: Playback
    public let votes: Votes
    public let online: [String]
    public let sourceUrl: String?
    public let history: [HistoryItem]

    public func member(_ userID: String) -> Member? {
        members.first { $0.userId == userID }
    }

    public func memberName(_ userID: String) -> String {
        member(userID)?.name ?? "已离开的成员"
    }

    /// 「小明 点的」；AI 代人点歌时是「助手（AI）代小明 点的」。
    public func requester(_ userID: String, onBehalfOf: String?) -> String {
        var name = memberName(userID)
        if member(userID)?.kind == .agent { name += "（AI）" }
        if let onBehalfOf, !onBehalfOf.isEmpty { name += "代\(memberName(onBehalfOf))" }
        return "\(name) 点的"
    }

    /// 收藏时记下的点歌人：代人点的记被代的那位。
    public func requesterName(_ userID: String, onBehalfOf: String?) -> String {
        if let onBehalfOf, !onBehalfOf.isEmpty { return memberName(onBehalfOf) }
        return memberName(userID)
    }

    // MARK: 权限，见 docs/api.md 的权限矩阵

    public func isOwner(_ userID: String) -> Bool { member(userID)?.role == .owner }

    /// 暂停、继续、跳转、调整顺序，只有房主和管理员能用。
    public func canControl(_ userID: String) -> Bool {
        member(userID).map { $0.role != .member } ?? false
    }

    /// 能直接切歌；不能的话只能投票。
    public func canSkip(_ userID: String) -> Bool {
        canControl(userID) || playback.entry?.requestedBy == userID
    }

    public func canRetract(_ entry: QueueEntry, _ userID: String) -> Bool {
        canControl(userID) || entry.requestedBy == userID
    }

    public func pendingCount(_ userID: String) -> Int {
        queue.count { $0.requestedBy == userID }
    }

    /// 最多能有几首待播；nil 表示不限。
    public func pendingLimit(_ userID: String) -> Int? {
        guard let member = member(userID) else { return nil }
        if member.kind == .agent { return settings.maxPendingAgent }
        return member.role == .member ? settings.maxPendingHuman : nil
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
    static var encoder: JSONEncoder {
        let e = JSONEncoder()
        e.keyEncodingStrategy = .convertToSnakeCase
        return e
    }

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
