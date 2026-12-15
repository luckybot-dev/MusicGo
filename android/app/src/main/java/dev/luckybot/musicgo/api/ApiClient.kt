package dev.luckybot.musicgo.api

import java.io.IOException
import java.util.UUID
import java.util.concurrent.TimeUnit
import kotlin.math.ceil
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.serializer
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.coroutines.executeAsync

class ApiException(val status: Int, body: String) : Exception() {
    @Serializable
    private data class Body(val error: Detail) {
        @Serializable
        data class Detail(val code: String, val message: String, val details: Details? = null)

        @Serializable
        data class Details(val retryAfterSeconds: Double? = null, val limit: Int? = null)
    }

    private val detail = runCatching { ApiJson.decodeFromString(Body.serializer(), body).error }.getOrNull()
    val code = detail?.code ?: "internal"

    override val message: String
        get() {
            val fallback = detail?.message ?: "服务器返回了错误（HTTP $status）"
            return when (code) {
                "unauthorized" -> "登录凭据无效或已吊销，请重新粘贴进入链接"
                "stale_entry" -> "歌曲已经切换了"
                "duplicate_track" -> "这首歌已在待播队列中"
                "invite_invalid" -> "邀请码无效，请向房主要最新的邀请码"
                "queue_limit_exceeded" -> detail?.details?.limit?.let { "你的待播歌曲已达上限（$it 首）" } ?: fallback
                "unsupported_url" -> "认不出这个链接，请换一个，或改用歌名搜索"
                "rate_limited" -> detail?.details?.retryAfterSeconds
                    ?.let { "操作太频繁，请 ${ceil(it).toInt()} 秒后再试" } ?: fallback
                else -> fallback
            }
        }

    /** 服务端明确拒绝的，再试也一样。 */
    val isRefusal get() = status in 400..499 && status != 429

    /** 重试也没用：凭据失效、不是成员，或房间不存在。 */
    val endsSession get() = code in setOf("unauthorized", "forbidden", "not_found")
}

/** 给用户看的错误。 */
val Throwable.userMessage: String
    get() = when (this) {
        is ApiException, is LinkException -> message.orEmpty()
        is IOException -> "连不上服务器，请检查网络"
        else -> message ?: "出错了"
    }

class ApiClient(val link: EntryLink) {
    private val roomPath = "/v1/rooms/${link.roomId}"

    // 读取

    suspend fun me(): User = get("/v1/me")

    suspend fun clock(): PlaybackClock {
        @Serializable
        data class Response(val unixMs: Double)
        val sent = System.currentTimeMillis()
        val time: Response = get("/v1/time")
        return PlaybackClock(sent, System.currentTimeMillis(), time.unixMs)
    }

    suspend fun room(): Room {
        @Serializable
        data class Response(val room: Room)
        return get<Response>(roomPath).room
    }

    /** 账号所在的房间。 */
    suspend fun roomIds(): List<String> {
        @Serializable
        data class Summary(val id: String)

        @Serializable
        data class Response(val rooms: List<Summary>)
        return get<Response>("/v1/rooms").rooms.map { it.id }
    }

    suspend fun sources(): List<Source> {
        @Serializable
        data class Response(val sources: List<Source>)
        return get<Response>("/v1/sources").sources
    }

    suspend fun search(query: String, source: String): List<Track> {
        @Serializable
        data class Response(val tracks: List<Track>)
        return get<Response>("/v1/tracks/search", mapOf("source" to source, "q" to query, "limit" to "20")).tracks
    }

    suspend fun lyrics(entryId: String): Lyrics = get("$roomPath/lyrics", mapOf("entry_id" to entryId))

    /** 在 LRCLIB 上手动找歌词。直接访问第三方网站，不带房间的令牌。 */
    suspend fun searchLrclib(query: String): List<LrclibRecord> {
        val url = "https://lrclib.net/api/search".toHttpUrl().newBuilder().addQueryParameter("q", query).build()
        val records = send(Request.Builder().url(url).build(), ListSerializer(LrclibRecord.serializer()), camelCase)
        return records.filter { it.lyrics().status == Lyrics.Status.Found }
    }

    // 点歌与播放

    /** 认出链接是哪首歌，不点歌。 */
    suspend fun resolve(url: String): Track = write("POST", "/v1/tracks/resolve", json("url" to url))

    suspend fun enqueue(track: Track) =
        change("POST", "$roomPath/queue", json("source" to track.source, "track_id" to track.sourceId))

    suspend fun retract(entryId: String) = change("DELETE", "$roomPath/queue/$entryId")

    /** `position` 是移动后在待播队列里的下标。 */
    suspend fun move(entryId: String, position: Int) =
        change("POST", "$roomPath/queue/$entryId/move", buildJsonObject { put("position", position) })

    /** 本机放不了这首歌。等于投一票切歌。 */
    suspend fun reportUnplayable(entryId: String) = act("unplayable", entryId)

    /** 时长未知的歌，服务端靠客户端上报播完来切歌。 */
    suspend fun reportCompleted(entryId: String) = act("completed", entryId)

    suspend fun skip(entryId: String) = act("skip", entryId)

    suspend fun voteSkip(entryId: String): VoteResult =
        write("POST", "$roomPath/playback/vote-skip", json("entry_id" to entryId))

    /** 房主和管理员能调整整个房间的进度。 */
    suspend fun seek(entryId: String, position: Double) = change(
        "POST", "$roomPath/playback/seek",
        buildJsonObject {
            put("entry_id", entryId)
            put("position_sec", position)
        },
    )

    suspend fun pause() = change("POST", "$roomPath/playback/pause")

    suspend fun resume() = change("POST", "$roomPath/playback/resume")

    /** 当前歌曲的音频地址。地址本身就是凭据，不要记录或分享。 */
    suspend fun streamUrl(entryId: String): String {
        @Serializable
        data class Response(val url: String)
        val response: Response = write("POST", "$roomPath/playback/stream", json("entry_id" to entryId))
        return link.server.toHttpUrl().resolve(response.url)?.toString() ?: throw IOException("音频地址无效")
    }

    /** 实时连接的请求。连着就算在线收听。 */
    fun webSocketRequest() = request("$roomPath/ws").build()

    // 房间管理

    suspend fun join(inviteCode: String) = change("POST", "$roomPath/join", json("invite_code" to inviteCode))

    suspend fun resetInvite() = change("POST", "$roomPath/invite/reset")

    suspend fun setRole(userId: String, role: Role) = change(
        "POST", "$roomPath/members/$userId/role",
        buildJsonObject { put("role", ApiJson.encodeToJsonElement(Role.serializer(), role)) },
    )

    suspend fun kick(userId: String) = change("POST", "$roomPath/members/$userId/kick")

    suspend fun transferOwner(userId: String) = change("POST", "$roomPath/owner/transfer", json("user_id" to userId))

    suspend fun update(name: String, settings: RoomSettings) {
        val fields = ApiJson.encodeToJsonElement(RoomSettings.serializer(), settings) as JsonObject
        change("PATCH", "$roomPath/settings", JsonObject(fields + ("name" to JsonPrimitive(name))))
    }

    // 收藏与歌单，跟着账号走，不分房间

    /** 收藏房间里放过或待播的一首，服务端会记下房间和点歌人。 */
    suspend fun favorite(entryId: String) =
        change("PUT", "/v1/me/favorites", json("room_id" to link.roomId, "entry_id" to entryId))

    suspend fun favorite(track: Track, context: FavoriteContext?) =
        change("PUT", "/v1/me/favorites", itemBody(track, context, entryId = null))

    suspend fun unfavorite(track: Track) =
        change("DELETE", "/v1/me/favorites", query = mapOf("source" to track.source, "source_id" to track.sourceId))

    /** 哪些已经收藏了，返回 `favoriteKey`。一次最多查 200 首。 */
    suspend fun favoriteKeys(tracks: List<Track>): Set<String> {
        @Serializable
        data class Response(val favorited: List<String> = emptyList())
        if (tracks.isEmpty()) return emptySet()
        val refs = JsonArray(tracks.take(200).map { json("source" to it.source, "source_id" to it.sourceId) })
        return write<Response>("POST", "/v1/me/favorites/check", JsonObject(mapOf("tracks" to refs))).favorited.toSet()
    }

    /** 第一个是默认收藏。 */
    suspend fun playlists(): List<Playlist> {
        @Serializable
        data class Response(val playlists: List<Playlist> = emptyList())
        return get<Response>("/v1/me/playlists").playlists
    }

    /** `playlistId` 可以写 `favorites`，表示默认收藏。 */
    suspend fun playlist(playlistId: String, search: String = "", cursor: String = ""): PlaylistPage = get(
        "/v1/me/playlists/$playlistId",
        buildMap {
            put("limit", "100")
            if (search.isNotEmpty()) put("q", search)
            if (cursor.isNotEmpty()) put("cursor", cursor)
        },
    )

    /** 新建歌单，可以顺便放进这个房间放过的歌。返回新歌单和实际放进去的首数。 */
    suspend fun createPlaylist(name: String, fromHistory: List<String> = emptyList()): Pair<Playlist, Int> {
        @Serializable
        data class Response(val playlist: Playlist, val added: Int = 0)
        val body = buildJsonObject {
            put("name", name)
            if (fromHistory.isNotEmpty()) {
                put("from_room_history", buildJsonObject {
                    put("room_id", link.roomId)
                    put("entry_ids", JsonArray(fromHistory.map(::JsonPrimitive)))
                })
            }
        }
        val response: Response = write("POST", "/v1/me/playlists", body)
        return response.playlist to response.added
    }

    suspend fun renamePlaylist(playlistId: String, name: String) =
        change("PATCH", "/v1/me/playlists/$playlistId", json("name" to name))

    suspend fun deletePlaylist(playlistId: String) = change("DELETE", "/v1/me/playlists/$playlistId")

    /** 把一首歌加进自建歌单。返回实际加了几首（已经在里面的不算）。 */
    suspend fun addToPlaylist(playlistId: String, track: Track, entryId: String?, context: FavoriteContext?): Int {
        @Serializable
        data class Response(val added: Int = 0)
        val body = JsonObject(mapOf("items" to JsonArray(listOf(itemBody(track, context, entryId)))))
        return write<Response>("POST", "/v1/me/playlists/$playlistId/items", body).added
    }

    suspend fun removeFromPlaylist(playlistId: String, itemId: String) =
        change("DELETE", "/v1/me/playlists/$playlistId/items/$itemId")

    suspend fun exportPlaylist(playlistId: String, format: ExportFormat) = text(
        "/v1/me/playlists/$playlistId/export", mapOf("format" to format.value, "clean" to "1"),
        "musicgo-playlist.${format.value}",
    )

    /** 一次点好几首，最多 50 首；有一首点不了就都不点。 */
    suspend fun enqueue(tracks: List<Track>) {
        val ops = tracks.take(50).map { json("op" to "add", "source" to it.source, "source_id" to it.sourceId) }
        change("POST", "$roomPath/queue/batch", JsonObject(mapOf("ops" to JsonArray(ops))))
    }

    // 听歌场次

    /** 按静默超过一小时分成一场一场，新的在前；每场里按播放先后排。 */
    suspend fun listeningSessions(): List<ListeningSession> {
        @Serializable
        data class Response(val sessions: List<ListeningSession>? = null)
        return get<Response>("$roomPath/history/sessions", mapOf("gap_minutes" to "60", "limit_sessions" to "20"))
            .sessions.orEmpty()
    }

    suspend fun exportHistory(entryIds: List<String>, format: ExportFormat) = text(
        "$roomPath/history/export",
        mapOf("format" to format.value, "clean" to "1", "entry_ids" to entryIds.take(500).joinToString(",")),
        "musicgo-session.${format.value}",
    )

    private fun itemBody(track: Track, context: FavoriteContext?, entryId: String?) = buildJsonObject {
        put("track", ApiJson.encodeToJsonElement(Track.serializer(), track))
        context?.let {
            put("room_id", it.roomId)
            put("room_name", it.roomName)
            put("requested_by_name", it.requestedByName)
        }
        entryId?.let { put("entry_id", it) }
    }

    /** 导出文件这类不是 JSON 的回应。 */
    private suspend fun text(path: String, query: Map<String, String>, fallbackName: String): ExportedFile =
        withContext(Dispatchers.IO) {
            http.newCall(request(path, query).build()).executeAsync().use { response ->
                val body = response.body.string()
                if (!response.isSuccessful) throw ApiException(response.code, body)
                val name = Regex("filename=\"([^\"]+)\"").find(response.header("Content-Disposition").orEmpty())
                    ?.groupValues?.get(1) ?: fallbackName
                // CSV 开头的 BOM 是给 Excel 看的，复制成文字时不要。
                ExportedFile(name, if (name.endsWith(".csv")) body else body.removePrefix("\uFEFF"))
            }
        }

    // 请求

    private fun json(vararg fields: Pair<String, String>) =
        JsonObject(fields.associate { (key, value) -> key to JsonPrimitive(value) })

    private suspend fun act(action: String, entryId: String) =
        change("POST", "$roomPath/playback/$action", json("entry_id" to entryId))

    /** 只关心成不成功的写请求。 */
    private suspend fun change(method: String, path: String, body: JsonObject = json(), query: Map<String, String> = emptyMap()) {
        write<JsonObject>(method, path, body, query)
    }

    private suspend inline fun <reified T> get(path: String, query: Map<String, String> = emptyMap()): T =
        send(request(path, query).build(), serializer<T>())

    private suspend inline fun <reified T> write(
        method: String, path: String, body: JsonObject, query: Map<String, String> = emptyMap(),
    ): T = send(
        request(path, query)
            .method(method, body.toString().toRequestBody("application/json".toMediaType()))
            .header("Idempotency-Key", UUID.randomUUID().toString())
            .build(),
        serializer<T>(),
    )

    internal fun request(path: String, query: Map<String, String> = emptyMap()): Request.Builder {
        val url = link.server.toHttpUrl().newBuilder().encodedPath(path)
        query.forEach { (name, value) -> url.addQueryParameter(name, value) }
        return Request.Builder().url(url.build()).header("Authorization", "Bearer ${link.token}")
    }

    private suspend fun <T> send(request: Request, type: KSerializer<T>, format: Json = ApiJson): T =
        withContext(Dispatchers.IO) {
            http.newCall(request).executeAsync().use { response ->
                val body = response.body.string()
                if (!response.isSuccessful) throw ApiException(response.code, body)
                format.decodeFromString(type, body)
            }
        }

    companion object {
        val http: OkHttpClient = OkHttpClient.Builder()
            .callTimeout(20, TimeUnit.SECONDS)
            .pingInterval(25, TimeUnit.SECONDS)
            .build()

        /** LRCLIB 的字段是 camelCase。 */
        internal val camelCase = Json { ignoreUnknownKeys = true }
    }
}
