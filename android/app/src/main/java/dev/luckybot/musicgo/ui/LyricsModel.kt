package dev.luckybot.musicgo.ui

import android.content.Context
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableDoubleStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import com.mocharealm.accompanist.lyrics.core.model.SyncedLyrics
import com.mocharealm.accompanist.lyrics.core.model.karaoke.KaraokeAlignment
import com.mocharealm.accompanist.lyrics.core.model.karaoke.KaraokeLine
import com.mocharealm.accompanist.lyrics.core.model.karaoke.KaraokeSyllable
import com.mocharealm.accompanist.lyrics.core.model.synced.SyncedLine
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.ApiException
import dev.luckybot.musicgo.api.LrclibRecord
import dev.luckybot.musicgo.api.Lyrics
import dev.luckybot.musicgo.api.QueueEntry
import dev.luckybot.musicgo.api.Track
import dev.luckybot.musicgo.api.userMessage
import kotlin.math.roundToInt
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.serialization.json.Json

/** 当前歌曲的歌词，以及本机对它的调整。 */
class LyricsModel(private val session: RoomSession) {
    sealed interface Phase {
        data object Loading : Phase
        data class Loaded(val lyrics: Lyrics, val synced: SyncedLyrics?) : Phase

        /** `retryIn` 是几秒后自动重试。 */
        data class Failed(val reason: String, val retryIn: Int?) : Phase
    }

    var phase by mutableStateOf<Phase>(Phase.Loading)
        private set

    /** 用的是手动选的歌词。 */
    var isOverridden by mutableStateOf(false)
        private set

    /** 歌词提前几秒，按歌保存在本机。 */
    var offset by mutableDoubleStateOf(0.0)
        private set

    private var entry: QueueEntry? = null

    suspend fun load(entry: QueueEntry) {
        this.entry = entry
        offset = LyricsPreferences.offset(session.context, entry.track)
        LyricsPreferences.override(session.context, entry.track)?.let {
            show(it.lyrics(), isOverridden = true)
            return
        }

        phase = Phase.Loading
        for (wait in listOf(5, 10, 20, null)) {
            var reason = "暂时查不到歌词"
            try {
                val lyrics = session.client.lyrics(entry.id)
                if (lyrics.status != Lyrics.Status.Unavailable) {
                    show(lyrics, isOverridden = false)
                    return
                }
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                reason = error.userMessage
                if ((error as? ApiException)?.isRefusal == true) {
                    phase = Phase.Failed(reason, null)
                    return
                }
            }
            phase = Phase.Failed(reason, wait)
            delay((wait ?: return) * 1000L)
        }
    }

    private fun show(lyrics: Lyrics, isOverridden: Boolean) {
        this.isOverridden = isOverridden
        phase = Phase.Loaded(lyrics, if (lyrics.isSynced) lyrics.toSynced(entry?.id.orEmpty()) else null)
    }

    suspend fun reload() = entry?.let { load(it) }

    fun changeOffset(value: Double) {
        val entry = entry ?: return
        offset = (value * 10).roundToInt() / 10.0
        LyricsPreferences.setOffset(session.context, entry.track, offset)
    }

    /** 选用手动搜到的歌词；传 null 恢复服务端的歌词。 */
    suspend fun choose(record: LrclibRecord?) {
        val entry = entry ?: return
        LyricsPreferences.setOverride(session.context, entry.track, record)
        load(entry)
    }

    val searchQuery get() = entry?.track?.let { "${it.title} ${it.artist}" }.orEmpty()

    /** 歌词的当前时间，单位毫秒。 */
    val positionMs get() = ((session.lyricsPosition + offset) * 1000).toInt()

    fun seekTo(lyricMs: Int) = session.seek(maxOf(0.0, lyricMs / 1000.0 - offset))
}

private fun Lyrics.toSynced(id: String) = SyncedLyrics(
    id = id,
    lines = lines.filter { it.text.isNotEmpty() }.sortedBy { it.atMs }.map { line ->
        val words = line.timedWords
        val translation = line.translation.ifEmpty { null }
        if (words.isEmpty()) {
            SyncedLine(line.text, translation, line.atMs, maxOf(line.endMs, line.atMs))
        } else {
            KaraokeLine.MainKaraokeLine(
                syllables = words.map { KaraokeSyllable(it.text, it.startMs, it.endMs) },
                translation = translation,
                alignment = KaraokeAlignment.Unspecified,
                start = words.first().startMs,
                end = maxOf(words.first().startMs, words.last().endMs),
            )
        }
    },
)

/** 每首歌的歌词偏移和手动选的歌词，只存在本机。 */
private object LyricsPreferences {
    private fun open(context: Context) = context.getSharedPreferences("lyrics", Context.MODE_PRIVATE)

    fun offset(context: Context, track: Track) = open(context).getFloat("offset:${track.id}", 0f).toDouble()
        .let { (it * 10).roundToInt() / 10.0 }

    fun setOffset(context: Context, track: Track, value: Double) = open(context).edit {
        if (value == 0.0) remove("offset:${track.id}") else putFloat("offset:${track.id}", value.toFloat())
    }

    fun override(context: Context, track: Track) = open(context).getString("lyrics:${track.id}", null)
        ?.let { runCatching { Json.decodeFromString<LrclibRecord>(it) }.getOrNull() }

    fun setOverride(context: Context, track: Track, record: LrclibRecord?) = open(context).edit {
        if (record == null) remove("lyrics:${track.id}") else putString("lyrics:${track.id}", Json.encodeToString(record))
    }
}
