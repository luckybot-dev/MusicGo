package dev.luckybot.musicgo.player

import android.content.Context
import android.media.AudioManager
import android.os.PowerManager
import android.os.SystemClock
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.extractor.DefaultExtractorsFactory
import dev.luckybot.musicgo.api.ApiClient
import dev.luckybot.musicgo.api.ApiException
import dev.luckybot.musicgo.api.Playback
import dev.luckybot.musicgo.api.PlaybackClock
import dev.luckybot.musicgo.api.userMessage
import kotlin.math.abs
import kotlin.math.roundToLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** 在本机播放房间里正在放的歌，跟着房间的进度走。只能在主线程使用。 */
class RoomPlayer(context: Context, private val client: ApiClient, private val scope: CoroutineScope) {
    sealed interface State {
        data object Idle : State
        data object Loading : State
        data object Playing : State
        data object Paused : State
        data object Off : State

        /** 由播放页里的 YouTube 播放器播放。 */
        data object Video : State
        data object Unsupported : State
        data class Failed(val reason: String) : State

        val text
            get() = when (this) {
                Idle -> "没有在播放"
                Loading -> "正在加载…"
                Playing -> "正在本机播放"
                Paused -> "已暂停"
                Off -> "本机已静音"
                Video -> "视频只在播放页打开时播放"
                Unsupported -> "这首歌不能在 App 里播放"
                is Failed -> reason
            }
    }

    interface Remote {
        /** 通知、锁屏或耳机上按了「播放」。 */
        fun onPlay()
        fun onNext()
        fun onSeek(position: Double)

        /** 服务端给不出音频，或音频放不了。网络不通不算。 */
        fun onUnplayable(entryId: String)
    }

    var state by mutableStateOf<State>(State.Idle)
        private set

    /** 本机是否出声。不影响房间里的其他人。 */
    var isListening by mutableStateOf(true)
        private set

    var remote: Remote? = null

    /** 界面在前台。 */
    var isVisible = false
        set(value) {
            field = value
            // 被别的 App 抢走声音后，回到这里时它已经停了，就接着放。
            if (value && lostFocus && !audio.isMusicActive) listen(true)
            update()
        }

    /** 后台播放服务在运行。没有它，在后台出声随时会被系统停掉。 */
    var hasService = false
        set(value) {
            field = value
            update()
        }

    /** 给系统看的播放器：通知、锁屏和耳机。 */
    val media: RoomMediaPlayer = RoomMediaPlayer(this)

    internal var playback: Playback? = null
        private set
    internal var clock = PlaybackClock()
        private set
    internal var canSkip = false
        private set
    internal var canControl = false
        private set

    private val audio = context.getSystemService(AudioManager::class.java)
    private val wakeLock = context.getSystemService(PowerManager::class.java)
        .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "MusicGo:room").apply { setReferenceCounted(false) }
    private val player = ExoPlayer.Builder(context)
        // 有的 mp3 没有索引，按码率估算位置才能跳转。
        .setMediaSourceFactory(
            DefaultMediaSourceFactory(context, DefaultExtractorsFactory().setConstantBitrateSeekingEnabled(true)),
        )
        .setAudioAttributes(
            AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MUSIC).build(), true,
        )
        .setHandleAudioBecomingNoisy(true)
        .setWakeMode(C.WAKE_MODE_NETWORK)
        .build()
    private var loading: Job? = null
    private var ticker: Job? = null
    private var tries = 0
    private var failure: String? = null
    private var hasEnded = false
    private var lostFocus = false
    private var alignedAt = 0L
    private var waitUntil = 0L

    init {
        player.addListener(object : Player.Listener {
            override fun onPlayWhenReadyChanged(playWhenReady: Boolean, reason: Int) {
                when (reason) {
                    Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_FOCUS_LOSS -> {
                        listen(false)
                        lostFocus = true
                    }
                    // 拔掉耳机后不要改用扬声器继续放。
                    Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_BECOMING_NOISY -> listen(false)
                }
            }

            override fun onPlaybackStateChanged(state: Int) {
                if (state == Player.STATE_READY) align(tolerance = 0.3)
                if (state == Player.STATE_ENDED && !hasEnded) {
                    hasEnded = true
                    val playback = playback
                    val entry = playback?.entry
                    if (entry != null && playback.durationSec == null) {
                        scope.launch {
                            // 别人也会上报，失败了不用管。
                            val _ = runCatching { client.reportCompleted(entry.id) }
                        }
                    }
                }
                update()
            }

            override fun onIsPlayingChanged(isPlaying: Boolean) = update()

            override fun onPlayerError(error: PlaybackException) {
                val isNetwork = error.errorCode == PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED ||
                    error.errorCode == PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_TIMEOUT
                failed("音频无法播放", canRetry = true, isNetwork = isNetwork)
                update()
            }
        })
    }

    /** 耳朵实际听到的进度，单位秒。没有在出声时为 null。 */
    val heardPosition get() = if (player.isPlaying) player.currentPosition / 1000.0 else null

    /** 还在等下一首，或等房间继续播放。 */
    internal val isWaiting get() = SystemClock.elapsedRealtime() < waitUntil

    fun listen(on: Boolean) {
        lostFocus = false
        isListening = on
        update()
    }

    fun follow(playback: Playback, clock: PlaybackClock, canSkip: Boolean, canControl: Boolean) {
        val changedEntry = playback.entry?.id != this.playback?.entry?.id
        val jumped = playback.basePositionSec != this.playback?.basePositionSec
        this.playback = playback
        this.clock = clock
        this.canSkip = canSkip
        this.canControl = canControl
        if (changedEntry) {
            tries = 0
            load()
        } else if (jumped) {
            align(tolerance = 0.0)
        }
        if (ticker == null) {
            ticker = scope.launch {
                while (true) {
                    delay(500)
                    update()
                }
            }
        }
        update()
        if (jumped) media.refresh(jumped = true)
    }

    fun release() {
        ticker?.cancel()
        playback = null
        waitUntil = 0
        load()
        update()
        player.release()
        if (wakeLock.isHeld) wakeLock.release()
    }

    /** 网络恢复后，再试一次刚才没放成的歌。 */
    fun retry() {
        if (failure == null) return
        tries = 0
        load()
        update()
    }

    private fun load() {
        loading?.cancel()
        player.stop()
        player.clearMediaItems()
        hasEnded = false
        failure = null
        val entry = playback?.entry?.takeIf { it.track.isStreamable } ?: return
        val wait = tries++
        loading = scope.launch {
            delay(wait * 1000L)
            try {
                val url = client.streamUrl(entry.id)
                val start = playback?.let(clock::position) ?: 0.0
                player.setMediaItem(MediaItem.fromUri(url), (start * 1000).roundToLong())
                player.prepare()
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                val refusal = error as? ApiException
                // 刚好切歌了，新的状态马上就到。
                if (refusal?.code == "stale_entry") return@launch
                failed(error.userMessage, canRetry = refusal?.isRefusal != true, isNetwork = refusal == null)
                update()
            }
        }
    }

    private fun failed(reason: String, canRetry: Boolean, isNetwork: Boolean) {
        if (canRetry && tries < MAX_TRIES) return load()
        failure = reason
        val entry = playback?.entry ?: return
        if (!isNetwork) remote?.onUnplayable(entry.id)
    }

    /** 与房间对齐进度，差得不多就不动。 */
    private fun align(tolerance: Double) {
        val playback = playback ?: return
        if (player.playbackState == Player.STATE_IDLE || !player.isCurrentMediaItemSeekable) return
        val target = clock.position(playback)
        if (abs(player.currentPosition / 1000.0 - target) <= tolerance) return
        alignedAt = SystemClock.elapsedRealtime()
        hasEnded = false
        player.seekTo((target * 1000).roundToLong())
    }

    /** 让播放器符合房间状态。每半秒执行一次，状态变化时也会执行。 */
    private fun update() {
        val next = advance()
        if (next == State.Playing || (isVisible && playback != null)) {
            waitUntil = SystemClock.elapsedRealtime() + MAX_WAIT
        }
        // 出声时播放器自己会保持唤醒；换歌和等人点歌时要另外保持，否则收不到房间的消息。
        val needsLock = hasService && isListening && isWaiting && !player.isPlaying
        if (needsLock && !wakeLock.isHeld) wakeLock.acquire(MAX_WAIT)
        if (!needsLock && wakeLock.isHeld) wakeLock.release()
        state = next
        media.refresh()
    }

    private fun advance(): State {
        val playback = playback ?: return State.Idle
        val entry = playback.entry ?: return State.Idle
        if (!entry.track.isStreamable) return if (entry.track.youTubeId != null) State.Video else State.Unsupported
        failure?.let { return State.Failed(it) }

        val shouldPlay = isListening && playback.status == Playback.Status.Playing && (isVisible || hasService)
        if (player.playWhenReady != shouldPlay) {
            if (shouldPlay) align(tolerance = 0.3)
            player.playWhenReady = shouldPlay
        }
        if (!isListening) return State.Off
        if (!shouldPlay) return State.Paused
        if (hasEnded) return State.Playing
        if (!player.isPlaying) return State.Loading
        if (SystemClock.elapsedRealtime() - alignedAt >= ALIGN_INTERVAL) align(tolerance = MAX_DRIFT)
        return State.Playing
    }

    companion object {
        private const val MAX_TRIES = 3

        /** 与房间差多少秒才校准，以及两次校准至少隔多久。 */
        private const val MAX_DRIFT = 1.8
        private const val ALIGN_INTERVAL = 5_000L

        /** 没有声音时，在后台等多久。 */
        const val MAX_WAIT = 30 * 60_000L
    }
}
