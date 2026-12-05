package dev.luckybot.musicgo.api

import kotlinx.serialization.Serializable
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

class LinkException(message: String) : Exception(message)

/**
 * 房间的进入链接：`https://<服务器>/rooms/<房间>#token=<令牌>`，
 * 或 `https://<服务器>/?room=<房间>#token=<令牌>`。服务器地址就来自链接，App 里不写死。
 * 没有房间时进入账号所在的第一个房间；还不是成员时可以带 `invite=<邀请码>` 加入。
 */
@Serializable
data class EntryLink(val server: String, val roomId: String, val token: String, val inviteCode: String? = null) {
    /** 确认能进入房间：需要时选定房间，或用邀请码加入。返回的链接可以存起来反复使用。 */
    suspend fun enter(): EntryLink {
        val room = roomId.ifEmpty {
            ApiClient(this).roomIds().firstOrNull()
                ?: throw LinkException("这个账号还没有加入任何房间，请粘贴带房间的链接")
        }
        val link = EntryLink(server, room, token)
        val client = ApiClient(link)
        try {
            client.room()
        } catch (error: ApiException) {
            if (error.code != "forbidden" || inviteCode == null) throw error
            client.join(inviteCode)
        }
        return link
    }

    companion object {
        fun parse(text: String): EntryLink {
            val url = text.trim().toHttpUrlOrNull()
                ?: throw LinkException("这不是网页链接，请粘贴以 https:// 开头的完整链接")
            if (!url.isHttps && !isLocal(url.host)) {
                throw LinkException("http 链接会泄露登录凭据，只能用于本机或局域网，请改用 https 链接")
            }
            val fragment = url.newBuilder().encodedQuery(url.encodedFragment).build()
            fun value(name: String) =
                (fragment.queryParameter(name) ?: url.queryParameter(name))?.ifEmpty { null }

            val path = url.pathSegments
            val room = if (path.size >= 2 && path[0] == "rooms") path[1].ifEmpty { null } else null
            return EntryLink(
                server = url.newBuilder("/")!!.build().toString().removeSuffix("/"),
                roomId = room ?: value("room").orEmpty(),
                token = value("token") ?: throw LinkException("链接里没有登录凭据，请粘贴自己的进入链接"),
                inviteCode = value("invite") ?: value("invite_code"),
            )
        }

        private fun isLocal(host: String): Boolean {
            if (host == "localhost" || host.endsWith(".local") || host == "::1") return true
            val parts = host.split('.').map { it.toIntOrNull() ?: return false }
            if (parts.size != 4) return false
            return parts[0] == 127 || parts[0] == 10 || (parts[0] == 192 && parts[1] == 168) ||
                (parts[0] == 172 && parts[1] in 16..31)
        }
    }
}
