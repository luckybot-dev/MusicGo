package dev.luckybot.musicgo.player

import android.app.PendingIntent
import android.content.Intent
import androidx.media3.session.DefaultMediaNotificationProvider
import androidx.media3.session.MediaSession
import androidx.media3.session.MediaSessionService
import dev.luckybot.musicgo.MainActivity
import dev.luckybot.musicgo.MusicGoApp
import dev.luckybot.musicgo.R

/** 让房间在后台继续播放，并显示播放通知。 */
class PlaybackService : MediaSessionService() {
    private var session: MediaSession? = null
    private var player: RoomPlayer? = null

    override fun onCreate() {
        super.onCreate()
        val player = (application as MusicGoApp).session?.player ?: return
        val open = Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
        session = MediaSession.Builder(this, player.media)
            .setSessionActivity(PendingIntent.getActivity(this, 0, open, PendingIntent.FLAG_IMMUTABLE))
            .build()
        // 暂停后也留一会儿，房间继续播放时能接上。
        setForegroundServiceTimeoutMs(RoomPlayer.MAX_WAIT)
        setMediaNotificationProvider(
            DefaultMediaNotificationProvider(this).apply { setSmallIcon(R.drawable.ic_music_note) },
        )
        this.player = player
        player.hasService = true
    }

    override fun onGetSession(controllerInfo: MediaSession.ControllerInfo) = session

    override fun onDestroy() {
        player?.hasService = false
        session?.release()
        super.onDestroy()
    }
}
