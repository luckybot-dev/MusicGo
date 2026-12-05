import Foundation

/// 房间的进入链接：`https://<服务器>/rooms/<房间>#token=<令牌>`，
/// 或 `https://<服务器>/?room=<房间>#token=<令牌>`。服务器地址就来自链接，App 里不写死。
/// 没有房间时进入账号所在的第一个房间；还不是成员时可以带 `invite=<邀请码>` 加入。
public struct EntryLink: Codable, Sendable, Equatable {
    public let server: URL
    public let roomID: String
    public let token: String
    public let inviteCode: String?

    public enum Problem: Error, Equatable, LocalizedError {
        case notALink, missingRoom, missingToken

        public var errorDescription: String? {
            switch self {
            case .notALink: "这不是网页链接，请粘贴以 https:// 开头的完整链接"
            case .missingRoom: "这个账号还没有加入任何房间，请粘贴带房间的链接"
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
        func value(_ name: String) -> String? { value(name, in: fragment) ?? value(name, in: link) }
        guard let token = value("token") else { throw .missingToken }

        self.server = server
        self.roomID = pathRoom ?? value("room") ?? ""
        self.token = token
        inviteCode = value("invite") ?? value("invite_code")
    }

    private init(server: URL, roomID: String, token: String) {
        self.server = server
        self.roomID = roomID
        self.token = token
        inviteCode = nil
    }

    /// 确认能进入房间：需要时选定房间，或用邀请码加入。返回的链接可以存起来反复使用。
    public func enter() async throws -> EntryLink {
        var room = roomID
        if room.isEmpty {
            room = try await APIClient(link: self).roomIDs().first ?? ""
            guard !room.isEmpty else { throw Problem.missingRoom }
        }
        let link = EntryLink(server: server, roomID: room, token: token)
        let client = APIClient(link: link)
        do {
            _ = try await client.room()
        } catch let error as APIError where error.code == "forbidden" {
            guard let inviteCode else { throw error }
            try await client.join(inviteCode: inviteCode)
        }
        return link
    }
}
