import Foundation

/// 房间的进入链接：`https://<服务器>/rooms/<房间>#token=<令牌>`，
/// 或 `https://<服务器>/?room=<房间>#token=<令牌>`。服务器地址就来自链接，App 里不写死。
public struct EntryLink: Codable, Sendable, Equatable {
    public let server: URL
    public let roomID: String
    public let token: String

    public enum Problem: Error, Equatable, LocalizedError {
        case notALink, missingRoom, missingToken

        public var errorDescription: String? {
            switch self {
            case .notALink: "这不是网页链接，请粘贴以 https:// 开头的完整链接"
            case .missingRoom: "链接里没有房间，请重新复制完整链接"
            case .missingToken: "链接里没有登录凭据，请粘贴自己的进入链接"
            }
        }
    }

    public init(_ text: String) throws(Problem) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let link = URLComponents(string: trimmed),
            let scheme = link.scheme?.lowercased(), scheme == "https" || scheme == "http",
            let host = link.host, !host.isEmpty
        else { throw .notALink }

        var origin = URLComponents()
        origin.scheme = scheme
        origin.host = host
        origin.port = link.port
        guard let server = origin.url else { throw .notALink }

        var fragment = URLComponents()
        fragment.percentEncodedQuery = link.percentEncodedFragment
        func value(_ name: String, in parts: URLComponents) -> String? {
            parts.queryItems?.first { $0.name == name }?.value.flatMap { $0.isEmpty ? nil : $0 }
        }

        let path = link.path.split(separator: "/")
        let pathRoom = path.count >= 2 && path[0] == "rooms" ? String(path[1]) : nil
        guard let room = pathRoom ?? value("room", in: fragment) ?? value("room", in: link),
            room.hasPrefix("r_")
        else { throw .missingRoom }
        guard let token = value("token", in: fragment) ?? value("token", in: link) else { throw .missingToken }

        self.server = server
        self.roomID = room
        self.token = token
    }
}
