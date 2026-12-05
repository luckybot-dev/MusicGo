package dev.luckybot.musicgo

import android.app.Application
import android.content.Context
import android.content.Intent
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import dev.luckybot.musicgo.api.EntryLink
import dev.luckybot.musicgo.player.PlaybackService
import kotlinx.serialization.json.Json

/** 房间连接归整个进程所有，界面关掉后还能在后台播放。 */
class MusicGoApp : Application() {
    var session by mutableStateOf<RoomSession?>(null)
        private set

    // 存在 App 的私有目录，系统备份已关闭（见 AndroidManifest.xml）。
    private val credentials by lazy { getSharedPreferences("credentials", Context.MODE_PRIVATE) }

    override fun onCreate() {
        super.onCreate()
        credentials.getString(LINK, null)
            ?.let { runCatching { Json.decodeFromString<EntryLink>(it) }.getOrNull() }
            ?.let { session = RoomSession(this, it) }
    }

    fun login(link: EntryLink) {
        credentials.edit { putString(LINK, Json.encodeToString(link)) }
        session = RoomSession(this, link)
    }

    fun logout() {
        credentials.edit { clear() }
        stopService(Intent(this, PlaybackService::class.java))
        session?.close()
        session = null
    }

    private companion object {
        const val LINK = "link"
    }
}
