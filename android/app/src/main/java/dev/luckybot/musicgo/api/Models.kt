package dev.luckybot.musicgo.api

import java.time.Instant
import java.time.OffsetDateTime
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonNamingStrategy
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

// 字段含义见 docs/api.md。这里只声明客户端用到的字段。

val ApiJson = Json {
    ignoreUnknownKeys = true
    explicitNulls = false
    namingStrategy = JsonNamingStrategy.SnakeCase
}

@Serializable
enum class Role {
    @SerialName("owner") Owner,
    @SerialName("admin") Admin,
    @SerialName("member") Member,
}

@Serializable
enum class UserKind {
    @SerialName("human") Human,
    @SerialName("agent") Agent,
}

@Serializable
data class User(val id: String, val name: String)

@Serializable
data class Source(val id: String, val name: String)

@Serializable
data class Track(
    val source: String,
    val sourceId: String,
    val title: String,
    val artist: String,
    val durationSec: Double? = null,
    val coverUrl: String = "",
    val url: String = "",
    val capabilities: Capabilities = Capabilities(),
) {
    @Serializable
    data class Capabilities(val audioStream: Boolean = false)

    val id get() = "$source/$sourceId"

    /** 音频由服务端转发，可以直接交给播放器。 */
    val isStreamable get() = capabilities.audioStream

    /** 只能用 YouTube 官方的内嵌播放器播放。 */
    val youTubeId get() = sourceId.takeIf { source == "youtube" }

    /** 有的音源给的是 http 地址；这些图床都支持 https。 */
    val cover get() = coverUrl.ifEmpty { null }?.replaceFirst(Regex("^http://"), "https://")
}

@Serializable
data class QueueEntry(
    val id: String,
    val track: Track,
    val requestedBy: String,
    val onBehalfOf: String? = null,
)

@Serializable
data class HistoryItem(
    val entryId: String,
    val track: Track,
    val requestedBy: String,
    val onBehalfOf: String? = null,
)

@Serializable
data class Playback(
    val entry: QueueEntry? = null,
    val status: Status,
    val positionSec: Double = 0.0,
    val durationSec: Double? = null,
    val basePositionSec: Double = 0.0,
    @Serializable(InstantSerializer::class) val baseAt: Instant? = null,
) {
    @Serializable
    enum class Status {
        @SerialName("playing") Playing,
        @SerialName("paused") Paused,
        @SerialName("idle") Idle,
    }
}

@Serializable
data class Member(val userId: String, val name: String, val kind: UserKind, val role: Role)

@Serializable
data class Votes(val count: Int, val threshold: Int, val voters: List<String> = emptyList())

@Serializable
data class RoomSettings(
    val voteRatio: Double,
    val maxPendingHuman: Int,
    val maxPendingAgent: Int,
    val orderMode: OrderMode,
    val autoAdvanceGraceSeconds: Int,
) {
    @Serializable
    enum class OrderMode {
        @SerialName("fair") Fair,
        @SerialName("fifo") Fifo,
    }
}

@Serializable
data class Room(
    val id: String,
    val name: String,
    /** 只有房主和管理员能看到。 */
    val inviteCode: String? = null,
    val settings: RoomSettings,
    val members: List<Member>,
    val queue: List<QueueEntry>,
    val playback: Playback,
    val votes: Votes,
    val online: List<String> = emptyList(),
    val sourceUrl: String? = null,
    val history: List<HistoryItem> = emptyList(),
) {
    fun member(userId: String) = members.find { it.userId == userId }

    fun memberName(userId: String) = member(userId)?.name ?: "已离开的成员"

    /** 「小明 点的」；AI 代人点歌时是「助手（AI）代小明 点的」。 */
    fun requester(userId: String, onBehalfOf: String?) = buildString {
        append(memberName(userId))
        if (member(userId)?.kind == UserKind.Agent) append("（AI）")
        if (!onBehalfOf.isNullOrEmpty()) append("代", memberName(onBehalfOf))
        append(" 点的")
    }

    /** 收藏时记下的点歌人：代人点的记被代的那位。 */
    fun requesterName(userId: String, onBehalfOf: String?) =
        if (!onBehalfOf.isNullOrEmpty()) memberName(onBehalfOf) else memberName(userId)

    // 权限，见 docs/api.md 的权限矩阵

    fun isOwner(userId: String) = member(userId)?.role == Role.Owner

    /** 暂停、继续、跳转、调整顺序，只有房主和管理员能用。 */
    fun canControl(userId: String) = member(userId)?.let { it.role != Role.Member } ?: false

    /** 能直接切歌；不能的话只能投票。 */
    fun canSkip(userId: String) = canControl(userId) || playback.entry?.requestedBy == userId

    fun canRetract(entry: QueueEntry, userId: String) = canControl(userId) || entry.requestedBy == userId

    fun pendingCount(userId: String) = queue.count { it.requestedBy == userId }

    /** 最多能有几首待播；null 表示不限。 */
    fun pendingLimit(userId: String): Int? {
        val member = member(userId) ?: return null
        return when {
            member.kind == UserKind.Agent -> settings.maxPendingAgent
            member.role == Role.Member -> settings.maxPendingHuman
            else -> null
        }
    }
}

@Serializable
data class VoteResult(val count: Int, val threshold: Int, val skipped: Boolean)

/** WebSocket 消息。房间变化时一律重新要快照，所以事件内容不用解析。 */
sealed interface RoomMessage {
    data class Snapshot(val room: Room) : RoomMessage
    data object Changed : RoomMessage

    /** 服务端拒绝了连接。重连时的 HTTP 请求会给出具体原因。 */
    data object Refused : RoomMessage
    data object Other : RoomMessage

    companion object {
        fun parse(text: String): RoomMessage {
            val message = ApiJson.parseToJsonElement(text).jsonObject
            return when (message["type"]?.jsonPrimitive?.content) {
                "snapshot" -> Snapshot(ApiJson.decodeFromJsonElement(Room.serializer(), message.getValue("state")))
                "event" -> Changed
                "error" -> Refused
                else -> Other
            }
        }
    }
}

internal object InstantSerializer : KSerializer<Instant> {
    override val descriptor = PrimitiveSerialDescriptor("Instant", PrimitiveKind.STRING)
    override fun serialize(encoder: Encoder, value: Instant) = encoder.encodeString(value.toString())
    override fun deserialize(decoder: Decoder): Instant = OffsetDateTime.parse(decoder.decodeString()).toInstant()
}
