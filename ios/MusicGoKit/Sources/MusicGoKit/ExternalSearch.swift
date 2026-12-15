import Foundation

/// 去外部音乐平台搜一首歌。来源可以自己加，网址里用 `%s` 代表歌名。和网页版的 externalLinks.ts 一致。
public struct SearchSource: Codable, Sendable, Equatable, Identifiable {
    public var id: String
    public var name: String
    public var urlTemplate: String
    public var builtin: Bool

    public init(id: String, name: String, urlTemplate: String, builtin: Bool = false) {
        self.id = id
        self.name = name
        self.urlTemplate = urlTemplate
        self.builtin = builtin
    }

    static let youTubeMusicTemplate = "https://music.youtube.com/search?q=%s"
    static let neteaseTemplate = "https://music.163.com/#/search/m/?s=%s"

    public static let defaults: [SearchSource] = [
        .init(id: "spotify", name: "Spotify", urlTemplate: "https://open.spotify.com/search/%s", builtin: true),
        .init(id: "apple_music", name: "Apple Music", urlTemplate: "https://music.apple.com/search?term=%s", builtin: true),
        .init(id: "youtube_music", name: "YT Music", urlTemplate: youTubeMusicTemplate, builtin: true),
        .init(id: "netease", name: "网易云", urlTemplate: neteaseTemplate, builtin: true),
        .init(id: "qqmusic", name: "QQ 音乐", urlTemplate: "https://y.qq.com/n/ryqq/search?w=%s", builtin: true),
    ]

    public static let maxNameLength = 24

    /// 新加的来源用的编号，不和已有的重复。
    public static func newID(existing: [SearchSource]) -> String {
        let used = Set(existing.map(\.id))
        var index = existing.count + 1
        let stamp = String(Int(Date().timeIntervalSince1970 * 1000), radix: 36)
        while used.contains("custom_\(stamp)_\(index)") { index += 1 }
        return "custom_\(stamp)_\(index)"
    }

    /// 网址模板有问题时返回给用户看的原因。
    public static func problem(in template: String) -> String? {
        let text = template.trimmingCharacters(in: .whitespacesAndNewlines)
        if text.isEmpty { return "请输入搜索网址模板" }
        if !text.contains("%s") { return "网址模板需包含 %s 作为歌名占位符（例如 https://y.qq.com/n/ryqq/search?w=%s）" }
        guard let url = URL(string: text.replacingOccurrences(of: "%s", with: "MusicGo")), let scheme = url.scheme,
            url.host?.isEmpty == false
        else { return "网址格式不正确，请填写完整网址（需包含 http:// 或 https://）" }
        if !["http", "https"].contains(scheme.lowercased()) { return "请填写以 http:// 或 https:// 开头的有效网址" }
        return nil
    }

    /// 在这个来源搜这首歌的网址。`cleanQuery` 是服务端清洗过的搜索词，没有时在本机清洗。
    public func url(for track: Track, cleanQuery: String? = nil) -> URL? {
        let query = cleanQuery.flatMap { $0.trimmingCharacters(in: .whitespaces).isEmpty ? nil : $0 }
            ?? Self.cleanQuery(title: track.title, artist: track.artist)
        // 原本就是 YouTube 的歌，直接打开 YouTube Music 的同一首。
        if id == "youtube_music", urlTemplate == Self.youTubeMusicTemplate, track.source == "youtube", !track.sourceId.isEmpty {
            return URL(string: "https://music.youtube.com/watch?v=\(Self.encode(track.sourceId))")
        }
        if id == "netease", urlTemplate == Self.neteaseTemplate, let original = Self.webURL(track.url),
            original.absoluteString.contains("music.163.com")
        {
            return original
        }
        return url(query: query)
    }

    /// 在这个来源搜一段文字的网址。
    public func url(query: String) -> URL? {
        guard !query.isEmpty, urlTemplate.contains("%s") else { return nil }
        return Self.webURL(urlTemplate.replacingOccurrences(of: "%s", with: Self.encode(query)))
    }

    /// 只放行 http 和 https 的网址。
    public static func webURL(_ text: String?) -> URL? {
        guard let text, let url = URL(string: text), let scheme = url.scheme?.lowercased(),
            scheme == "http" || scheme == "https", url.host?.isEmpty == false
        else { return nil }
        return url
    }

    /// 去掉标题里的【】、[]、（官方 MV）之类，再加上歌手。
    public static func cleanQuery(title: String, artist: String) -> String {
        var t = title
        for pattern in [#"【[^】]+】"#, #"\[[^\]]+\]"#, #"（[^）]+）"#] {
            t = t.replacing(try! Regex(pattern), with: " ")
        }
        t = t.replacing(try! Regex(#"\((?:official|music\s*video|lyrics?|mv|m/v|live)[^)]*\)"#).ignoresCase(), with: " ")
        t = t.replacing(
            try! Regex(#"\s*(?:official\s*(?:music\s*)?(?:video|audio|mv|m/v)|完整版|高音质|高畫質|高清)\s*$"#).ignoresCase(),
            with: " ")
        t = t.replacing(try! Regex(#"\s+"#), with: " ").trimmingCharacters(in: .whitespaces)
        var a = artist
        for pattern in [#"\s*-\s*topic$"#, #"\s*vevo$"#, #"\s+official(?:\s+channel)?$"#] {
            a = a.replacing(try! Regex(pattern).ignoresCase(), with: "")
        }
        a = a.trimmingCharacters(in: .whitespaces)
        if a.isEmpty { return t.isEmpty ? title.trimmingCharacters(in: .whitespaces) : t }
        if t.isEmpty { return a }
        if t.contains(" - ") || t.lowercased().contains(a.lowercased()) { return t }
        return "\(a) \(t)"
    }

    /// 和 JavaScript 的 encodeURIComponent 一样。
    static func encode(_ text: String) -> String {
        var allowed = CharacterSet(charactersIn: "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
        allowed.insert(charactersIn: "-_.!~*'()")
        return text.addingPercentEncoding(withAllowedCharacters: allowed) ?? text
    }

    /// 读取保存过的来源；坏掉的条目跳过，一个都不剩时用默认的。
    public static func decodeList(_ data: Data?) -> [SearchSource] {
        guard let data, let list = try? JSONDecoder().decode([Stored].self, from: data) else { return defaults }
        var seen = Set<String>()
        let sources = list.compactMap { stored -> SearchSource? in
            let id = stored.id?.trimmingCharacters(in: .whitespaces) ?? ""
            let name = stored.name?.trimmingCharacters(in: .whitespaces) ?? ""
            let template = stored.urlTemplate?.trimmingCharacters(in: .whitespaces) ?? ""
            guard !id.isEmpty, !name.isEmpty, problem(in: template) == nil, seen.insert(id).inserted else { return nil }
            return SearchSource(
                id: id, name: String(name.prefix(maxNameLength)), urlTemplate: template, builtin: stored.builtin ?? false)
        }
        return sources.isEmpty ? defaults : sources
    }

    public static func encodeList(_ sources: [SearchSource]) -> Data {
        (try? JSONEncoder().encode(sources)) ?? Data()
    }

    private struct Stored: Decodable {
        let id: String?
        let name: String?
        let urlTemplate: String?
        let builtin: Bool?
    }
}
