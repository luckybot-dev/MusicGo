package dev.luckybot.musicgo.player

import android.net.Uri
import android.os.Looper
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.Player
import androidx.media3.common.SimpleBasePlayer
import com.google.common.util.concurrent.Futures
import com.google.common.util.concurrent.ListenableFuture
import dev.luckybot.musicgo.player.RoomPlayer.State as RoomState

/**
 * 把房间的播放状态翻译给系统，通知、锁屏和耳机都通过它操作。
 * 播放、暂停只管本机；「下一首」和拖进度影响整个房间。
 */
class RoomMediaPlayer(private val room: RoomPlayer) : SimpleBasePlayer(Looper.getMainLooper()) {
    private var jumped = false

    /** `jumped` 表示进度跳了一下，要让系统的进度条跟着跳。 */
    fun refresh(jumped: Boolean = false) {
        this.jumped = jumped
        invalidateState()
        this.jumped = false
    }

    override fun getState(): State {
        val playback = room.playback
        val track = playback?.entry?.track
        // 视频只在播放页里放，不进通知。
        val isPresent = playback != null && room.isWaiting && (track == null || track.isStreamable)
        if (!isPresent) return State.Builder().setAvailableCommands(BASIC).build()

        val commands = BASIC.buildUpon()
        if (track != null && room.canSkip) commands.add(Player.COMMAND_SEEK_TO_NEXT)
        val duration = playback.durationSec?.takeIf { track != null }
        if (duration != null && room.canControl) commands.add(Player.COMMAND_SEEK_IN_CURRENT_MEDIA_ITEM)

        val metadata = MediaMetadata.Builder()
            .setTitle(track?.title ?: "等人点下一首")
            .setArtist(track?.artist)
            .setArtworkUri(track?.cover?.let(Uri::parse))
            .build()
        val id = playback.entry?.id ?: "waiting"
        val item = MediaItemData.Builder(id)
            .setMediaItem(MediaItem.Builder().setMediaId(id).setMediaMetadata(metadata).build())
            .setDurationUs(duration?.let { (it * C.MICROS_PER_SECOND).toLong() } ?: C.TIME_UNSET)
            .setIsSeekable(duration != null && room.canControl)
            .build()

        // 换歌、加载和等人点歌时报告「缓冲中」，系统才会让服务继续运行。
        val isPaused = room.state == RoomState.Paused || room.state == RoomState.Off || !room.isListening
        val isMoving = room.state == RoomState.Playing
        val position = (room.clock.position(playback) * 1000).toLong()
        return State.Builder()
            .setAvailableCommands(commands.build())
            .setPlaylist(listOf(item))
            .setPlayWhenReady(!isPaused, Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST)
            .setPlaybackState(if (isPaused || isMoving) Player.STATE_READY else Player.STATE_BUFFERING)
            .setContentPositionMs(
                if (isMoving) PositionSupplier.getExtrapolating(position, 1f) else PositionSupplier.getConstant(position),
            )
            .apply { if (jumped) setPositionDiscontinuity(Player.DISCONTINUITY_REASON_SEEK, position) }
            .build()
    }

    override fun handleSetPlayWhenReady(playWhenReady: Boolean): ListenableFuture<*> {
        room.listen(playWhenReady)
        if (playWhenReady) room.remote?.onPlay()
        return Futures.immediateVoidFuture()
    }

    override fun handleSeek(mediaItemIndex: Int, positionMs: Long, seekCommand: Int): ListenableFuture<*> {
        when (seekCommand) {
            Player.COMMAND_SEEK_TO_NEXT -> room.remote?.onNext()
            Player.COMMAND_SEEK_IN_CURRENT_MEDIA_ITEM -> room.remote?.onSeek(positionMs / 1000.0)
        }
        return Futures.immediateVoidFuture()
    }

    override fun handleStop(): ListenableFuture<*> {
        room.listen(false)
        return Futures.immediateVoidFuture()
    }

    /** 声音由 RoomPlayer 管，这里没有要释放的。 */
    override fun handleRelease(): ListenableFuture<*> = Futures.immediateVoidFuture()

    private companion object {
        val BASIC: Player.Commands = Player.Commands.Builder().addAll(
            Player.COMMAND_PLAY_PAUSE, Player.COMMAND_STOP, Player.COMMAND_RELEASE,
            Player.COMMAND_GET_CURRENT_MEDIA_ITEM, Player.COMMAND_GET_TIMELINE, Player.COMMAND_GET_METADATA,
        ).build()
    }
}
