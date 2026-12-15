import Foundation

// 个人收藏、歌单和听歌场次。字段含义见 docs/api.md 的「个人收藏与歌单」。

/// 个人歌单。第一个固定是默认收藏。
public struct Playlist: Codable, Sendable, Equatable, Identifiable {
    public let id: String
    public let name: String
    public let kind: String
    public let description: String?
    public let itemCount: Int

    /// 默认收藏，不能改名或删除。
    public var isFavorites: Bool { kind == "favorites" }
}

public struct PlaylistItem: Codable, Sendable, Equatable, Identifiable {
    public let id: String
    public let source: String
    public let sourceId: String
    public let title: String
    public let artist: String
    public let durationSec: Double?
    public let coverUrl: String
    public let url: String
    /// 服务端清洗过的搜索词，去外部平台搜这首歌时用。
    public let cleanQuery: String?
    public let roomName: String?
    public let requestedByName: String?

    public var track: Track {
        Track(
            source: source, sourceId: sourceId, title: title, artist: artist, durationSec: durationSec,
            coverUrl: coverUrl, url: url, capabilities: .init(audioStream: nil))
    }

    /// 「来自 某房间 · 小明 点的」
    public var origin: String {
        [roomName.flatMap { $0.isEmpty ? nil : "来自「\($0)」" }, requestedByName.flatMap { $0.isEmpty ? nil : "\($0) 点的" }]
            .compactMap { $0 }
            .joined(separator: " · ")
    }
}

public struct PlaylistPage: Decodable, Sendable, Equatable {
    public let playlist: Playlist
    public let items: [PlaylistItem]
    /// 空字符串表示没有下一页。
    public let nextCursor: String?
}

/// 一次听歌：中间静默不超过一小时的连续播放。
public struct ListeningSession: Decodable, Sendable, Equatable, Identifiable {
    public struct Item: Decodable, Sendable, Equatable, Identifiable {
        public let entryId: String
        public let setId: String?
        public let track: Track
        public let cleanQuery: String?
        public let requestedByName: String?
        /// 代谁点的，是名字。
        public let onBehalfOf: String?
        public let startedAt: Date

        public var id: String { entryId }

        public var requester: String {
            if let onBehalfOf, !onBehalfOf.isEmpty { return onBehalfOf }
            return requestedByName ?? ""
        }
    }

    public let sessionKey: String
    public let startedAt: Date
    public let endedAt: Date
    public let ongoing: Bool
    public let trackCount: Int
    public let djSets: [String]?
    public let items: [Item]

    public var id: String { sessionKey }
}

/// 导出的格式。CSV 可以导入 Spotify 的迁移工具，纯文本可以粘贴到网易云或 Soundiiz。
public enum ExportFormat: String, Sendable, CaseIterable {
    case csv, txt, json

    public var fileExtension: String { rawValue }
}

public struct ExportedFile: Sendable, Equatable {
    public let filename: String
    public let text: String
}

/// 收藏时附带的来处，网页和其他客户端会显示。
public struct FavoriteContext: Sendable, Equatable {
    public let roomID: String
    public let roomName: String
    public let requestedByName: String

    public init(roomID: String, roomName: String, requestedByName: String) {
        self.roomID = roomID
        self.roomName = roomName
        self.requestedByName = requestedByName
    }
}

extension Track {
    /// 收藏状态用的键，和服务端 `favorites/check` 返回的一样。
    public var favoriteKey: String { "\(source):\(sourceId)" }
}
