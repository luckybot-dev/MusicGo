package dev.luckybot.musicgo.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
data class Lyrics(val status: Status, val source: String = "", val lines: List<LyricLine> = emptyList()) {
    @Serializable
    enum class Status {
        @SerialName("found") Found,

        /** 确实没有。 */
        @SerialName("none") None,

        /** 暂时问不到，可以重试。 */
        @SerialName("unavailable") Unavailable,
    }

    val isSynced get() = lines.any { it.atMs > 0 }

    val sourceName
        get() = when (source) {
            "netease" -> "网易云音乐"
            "qq" -> "QQ 音乐"
            "lrclib" -> "LRCLIB"
            else -> source
        }

    companion object {
        private val offsetTag = Regex("""\s*\[offset:\s*([+-]?\d+)]\s*""", RegexOption.IGNORE_CASE)
        private val stamp = Regex("""\[(\d{1,3}):(\d{2})(?:[.:](\d{1,3}))?]""")

        /** 解析 LRC。同一时刻有两行时，后一行当作翻译。没有时间轴时用纯文本。 */
        fun fromLrc(lrc: String?, plain: String?, source: String): Lyrics {
            var offset = 0
            val entries = mutableListOf<Pair<Int, String>>()
            for (line in lrc.orEmpty().lines()) {
                val tag = offsetTag.matchEntire(line)
                if (tag != null) {
                    offset = tag.groupValues[1].toIntOrNull() ?: 0
                    continue
                }
                val text = line.replace(stamp, "").trim()
                if (text.isEmpty()) continue
                for (match in stamp.findAll(line)) {
                    val (minutes, seconds, fraction) = match.destructured
                    entries += (minutes.toInt() * 60 + seconds.toInt()) * 1000 + fraction.padEnd(3, '0').toInt() to text
                }
            }
            if (entries.isEmpty()) {
                val lines = plain.orEmpty().lines().map { it.trim() }.filter { it.isNotEmpty() }.map { LyricLine(text = it) }
                return Lyrics(if (lines.isEmpty()) Status.None else Status.Found, source, lines)
            }

            val merged = mutableListOf<LyricLine>()
            for ((at, text) in entries.sortedBy { it.first }) {
                val last = merged.lastOrNull()
                if (last != null && at - last.atMs < 20) {
                    if (last.translation.isEmpty() && last.text != text) {
                        merged[merged.lastIndex] = last.copy(translation = text)
                    }
                } else {
                    merged += LyricLine(atMs = at, text = text)
                }
            }
            // offset 为正表示歌词要提前。
            return Lyrics(Status.Found, source, merged.mapIndexed { index, line ->
                val next = merged.getOrNull(index + 1)?.atMs ?: (line.atMs + 5000)
                line.copy(atMs = maxOf(0, line.atMs - offset), endMs = maxOf(0, next - offset))
            })
        }
    }
}

@Serializable
data class LyricLine(
    val atMs: Int = 0,
    val endMs: Int = 0,
    val text: String,
    val translation: String = "",
    /** `words` 是真的逐字时间，不是按字数估算的。 */
    val timed: Boolean = false,
    val words: List<Word> = emptyList(),
) {
    @Serializable
    data class Word(val text: String, val startMs: Int, val endMs: Int)

    /** 逐字时间，拼起来正好是 `text`。没有逐字时间，或与原文对不上时为空。 */
    val timedWords: List<Word>
        get() {
            if (!timed) return emptyList()
            val result = mutableListOf<Word>()
            var at = 0
            for (word in words) {
                val core = word.text.trim()
                if (core.isEmpty()) continue
                val found = text.indexOf(core, at)
                // 中间缺了字，说明对不上。
                if (found < 0 || text.substring(at, found).isNotBlank()) return emptyList()
                // 词与词之间的空格归前一个词。
                if (result.isNotEmpty()) {
                    val last = result.removeAt(result.lastIndex)
                    result += last.copy(text = last.text + text.substring(at, found))
                }
                result += Word(core, word.startMs, maxOf(word.startMs, word.endMs))
                at = found + core.length
            }
            return if (text.substring(at).isBlank()) result else emptyList()
        }
}

/** LRCLIB 上的一份歌词，用于手动搜索。 */
@Serializable
data class LrclibRecord(
    val id: Int,
    val trackName: String = "",
    val artistName: String = "",
    val duration: Double? = null,
    val plainLyrics: String? = null,
    val syncedLyrics: String? = null,
) {
    fun lyrics() = Lyrics.fromLrc(syncedLyrics, plainLyrics, "lrclib")
}
