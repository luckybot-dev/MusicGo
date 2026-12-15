package dev.luckybot.musicgo.api

import java.net.URI
import java.net.URLEncoder
import java.time.Instant
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json

// 个人收藏、歌单和听歌场次。字段含义见 docs/api.md 的「个人收藏与歌单」。

/** 个人歌单。第一个固定是默认收藏。 */
@Serializable
data class Playlist(
    val id: String,
    val name: String,
    val kind: String,
    val description: String = "",
    val itemCount: Int = 0,
) {
    /** 默认收藏，不能改名或删除。 */
    val isFavorites get() = kind == "favorites"
}

@Serializable
data class PlaylistItem(
    val id: String,
    val source: String,
    val sourceId: String,
    val title: String,
    val artist: String,
    val durationSec: Double? = null,
    val coverUrl: String = "",
    val url: String = "",
    /** 服务端清洗过的搜索词，去外部平台搜这首歌时用。 */
    val cleanQuery: String = "",
    val roomName: String = "",
    val requestedByName: String = "",
) {
    val track get() = Track(source, sourceId, title, artist, durationSec, coverUrl, url)

    /** 「来自「某房间」 · 小明 点的」 */
    val origin
        get() = listOfNotNull(
            roomName.takeIf { it.isNotEmpty() }?.let { "来自「$it」" },
            requestedByName.takeIf { it.isNotEmpty() }?.let { "$it 点的" },
        ).joinToString(" · ")
}

@Serializable
data class PlaylistPage(val playlist: Playlist, val items: List<PlaylistItem> = emptyList(), val nextCursor: String = "")

/** 一次听歌：中间静默不超过一小时的连续播放。 */
@Serializable
data class ListeningSession(
    val sessionKey: String,
    @Serializable(InstantSerializer::class) val startedAt: Instant,
    @Serializable(InstantSerializer::class) val endedAt: Instant,
    val ongoing: Boolean = false,
    val trackCount: Int = 0,
    val djSets: List<String>? = null,
    val items: List<Item> = emptyList(),
) {
    @Serializable
    data class Item(
        val entryId: String,
        val setId: String? = null,
        val track: Track,
        val cleanQuery: String = "",
        val requestedByName: String = "",
        /** 代谁点的，是名字。 */
        val onBehalfOf: String? = null,
    ) {
        val requester get() = onBehalfOf?.takeIf { it.isNotEmpty() } ?: requestedByName
    }
}

/** 导出的格式。CSV 可以导入 Spotify 的迁移工具，纯文本可以粘贴到网易云或 Soundiiz。 */
enum class ExportFormat(val value: String, val mimeType: String) {
    Csv("csv", "text/csv"),
    Txt("txt", "text/plain"),
    Json("json", "application/json"),
}

data class ExportedFile(val filename: String, val text: String)

/** 收藏时附带的来处，网页和其他客户端会显示。 */
data class FavoriteContext(val roomId: String, val roomName: String, val requestedByName: String)

/** 收藏状态用的键，和服务端 `favorites/check` 返回的一样。 */
val Track.favoriteKey get() = "$source:$sourceId"

/** 去外部音乐平台搜一首歌。来源可以自己加，网址里用 `%s` 代表歌名。和网页版的 externalLinks.ts 一致。 */
@Serializable
data class SearchSource(val id: String, val name: String, val urlTemplate: String, val builtin: Boolean = false) {
    /** 在这个来源搜这首歌的网址。`cleanQuery` 是服务端清洗过的搜索词，没有时在本机清洗。 */
    fun url(track: Track, cleanQuery: String = ""): String? {
        val query = cleanQuery.trim().ifEmpty { cleanQuery(track.title, track.artist) }
        // 原本就是 YouTube 的歌，直接打开 YouTube Music 的同一首。
        if (id == "youtube_music" && urlTemplate == YOUTUBE_MUSIC && track.source == "youtube" && track.sourceId.isNotEmpty()) {
            return "https://music.youtube.com/watch?v=${encode(track.sourceId)}"
        }
        if (id == "netease" && urlTemplate == NETEASE) {
            webUrl(track.url)?.takeIf { "music.163.com" in it }?.let { return it }
        }
        return url(query)
    }

    /** 在这个来源搜一段文字的网址。 */
    fun url(query: String): String? {
        if (query.isEmpty() || "%s" !in urlTemplate) return null
        return webUrl(urlTemplate.replace("%s", encode(query)))
    }

    companion object {
        private const val YOUTUBE_MUSIC = "https://music.youtube.com/search?q=%s"
        private const val NETEASE = "https://music.163.com/#/search/m/?s=%s"
        const val MAX_NAME_LENGTH = 24

        val defaults = listOf(
            SearchSource("spotify", "Spotify", "https://open.spotify.com/search/%s", true),
            SearchSource("apple_music", "Apple Music", "https://music.apple.com/search?term=%s", true),
            SearchSource("youtube_music", "YT Music", YOUTUBE_MUSIC, true),
            SearchSource("netease", "网易云", NETEASE, true),
            SearchSource("qqmusic", "QQ 音乐", "https://y.qq.com/n/ryqq/search?w=%s", true),
        )

        /** 新加的来源用的编号，不和已有的重复。 */
        fun newId(existing: List<SearchSource>): String {
            val used = existing.map { it.id }.toSet()
            val stamp = System.currentTimeMillis().toString(36)
            var index = existing.size + 1
            while ("custom_${stamp}_$index" in used) index++
            return "custom_${stamp}_$index"
        }

        /** 网址模板有问题时返回给用户看的原因。 */
        fun problem(template: String): String? {
            val text = template.trim()
            if (text.isEmpty()) return "请输入搜索网址模板"
            if ("%s" !in text) return "网址模板需包含 %s 作为歌名占位符（例如 https://y.qq.com/n/ryqq/search?w=%s）"
            val uri = runCatching { URI(text.replace("%s", "MusicGo")) }.getOrNull()
            if (uri?.scheme == null || uri.host.isNullOrEmpty()) return "网址格式不正确，请填写完整网址（需包含 http:// 或 https://）"
            if (uri.scheme.lowercase() !in setOf("http", "https")) return "请填写以 http:// 或 https:// 开头的有效网址"
            return null
        }

        /** 只放行 http 和 https 的网址。 */
        fun webUrl(text: String?): String? {
            if (text.isNullOrBlank()) return null
            val uri = runCatching { URI(text.trim()) }.getOrNull() ?: return null
            if (uri.scheme?.lowercase() !in setOf("http", "https") || uri.host.isNullOrEmpty()) return null
            return text.trim()
        }

        /** 去掉标题里的【】、[]、（官方 MV）之类，再加上歌手。 */
        fun cleanQuery(title: String, artist: String): String {
            var t = title
                .replace(Regex("【[^】]+】"), " ")
                .replace(Regex("\\[[^\\]]+]"), " ")
                .replace(Regex("（[^）]+）"), " ")
                .replace(Regex("\\((?:official|music\\s*video|lyrics?|mv|m/v|live)[^)]*\\)", RegexOption.IGNORE_CASE), " ")
                .replace(
                    Regex("\\s*(?:official\\s*(?:music\\s*)?(?:video|audio|mv|m/v)|完整版|高音质|高畫質|高清)\\s*$", RegexOption.IGNORE_CASE),
                    " ",
                )
            t = t.replace(Regex("\\s+"), " ").trim()
            var a = artist
            for (pattern in listOf("\\s*-\\s*topic$", "\\s*vevo$", "\\s+official(?:\\s+channel)?$")) {
                a = a.replace(Regex(pattern, RegexOption.IGNORE_CASE), "")
            }
            a = a.trim()
            return when {
                a.isEmpty() -> t.ifEmpty { title.trim() }
                t.isEmpty() -> a
                " - " in t || a.lowercase() in t.lowercase() -> t
                else -> "$a $t"
            }
        }

        /** 和 JavaScript 的 encodeURIComponent 一样。 */
        internal fun encode(text: String): String = URLEncoder.encode(text, "UTF-8")
            .replace("+", "%20")
            .replace("%21", "!")
            .replace("%27", "'")
            .replace("%28", "(")
            .replace("%29", ")")
            .replace("%7E", "~")

        private val storage = Json { ignoreUnknownKeys = true }

        /** 读取保存过的来源；坏掉的条目跳过，一个都不剩时用默认的。 */
        fun decodeList(text: String?): List<SearchSource> {
            val list = text?.let { runCatching { storage.decodeFromString(ListSerializer(serializer()), it) }.getOrNull() }
                ?: return defaults
            val seen = mutableSetOf<String>()
            val sources = list.mapNotNull {
                val id = it.id.trim()
                val name = it.name.trim()
                val template = it.urlTemplate.trim()
                if (id.isEmpty() || name.isEmpty() || problem(template) != null || !seen.add(id)) return@mapNotNull null
                SearchSource(id, name.take(MAX_NAME_LENGTH), template, it.builtin)
            }
            return sources.ifEmpty { defaults }
        }

        fun encodeList(sources: List<SearchSource>) = storage.encodeToString(ListSerializer(serializer()), sources)
    }
}
