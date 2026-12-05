package dev.luckybot.musicgo.api

/** 按服务器时钟推算房间的播放进度。`offsetMs` 是服务器时间减本机时间。 */
data class PlaybackClock(val offsetMs: Double = 0.0) {
    /** 用一次 `/v1/time` 的往返校准，取收发时刻的中点。 */
    constructor(sentMs: Long, receivedMs: Long, serverMs: Double) : this(serverMs - (sentMs + receivedMs) / 2.0)

    /** 进度，单位秒。 */
    fun position(playback: Playback, nowMs: Long = System.currentTimeMillis()): Double {
        val position = when (playback.status) {
            Playback.Status.Idle -> return 0.0
            Playback.Status.Paused -> playback.basePositionSec
            Playback.Status.Playing -> playback.baseAt?.let {
                playback.basePositionSec + maxOf(0.0, nowMs - it.toEpochMilli() + offsetMs) / 1000
            } ?: playback.positionSec
        }
        return position.coerceIn(0.0, maxOf(0.0, playback.durationSec ?: Double.POSITIVE_INFINITY))
    }
}

fun formatTime(seconds: Double?): String {
    if (seconds == null || !seconds.isFinite() || seconds < 0) return "--:--"
    val total = seconds.toInt()
    fun pad(n: Int) = n.toString().padStart(2, '0')
    return if (total >= 3600) "${total / 3600}:${pad(total / 60 % 60)}:${pad(total % 60)}"
    else "${total / 60}:${pad(total % 60)}"
}
