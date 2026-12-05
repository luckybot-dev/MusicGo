package dev.luckybot.musicgo.ui

import android.content.ClipData
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import com.mocharealm.accompanist.lyrics.core.model.ISyncedLine
import com.mocharealm.accompanist.lyrics.core.model.SyncedLyrics
import com.mocharealm.accompanist.lyrics.core.model.karaoke.KaraokeLine
import com.mocharealm.accompanist.lyrics.core.model.synced.SyncedLine
import com.mocharealm.accompanist.lyrics.ui.composable.list.rememberLyricsLazyListState
import com.mocharealm.accompanist.lyrics.ui.composable.lyrics.KaraokeLyricsView
import dev.luckybot.musicgo.R
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.LrclibRecord
import dev.luckybot.musicgo.api.Lyrics
import dev.luckybot.musicgo.api.QueueEntry
import dev.luckybot.musicgo.api.formatTime
import dev.luckybot.musicgo.api.userMessage
import kotlin.math.abs
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/** 播放页里的歌词。滑动浏览，点一行跳到那里（要有控制权限），长按复制。 */
@Composable
fun LyricsPanel(session: RoomSession, model: LyricsModel, entry: QueueEntry, modifier: Modifier = Modifier) {
    val scope = rememberCoroutineScope()
    var isAdjusting by remember(entry.id) { mutableStateOf(false) }
    Box(modifier, Alignment.Center) {
        when (val phase = model.phase) {
            LyricsModel.Phase.Loading -> CircularProgressIndicator()
            is LyricsModel.Phase.Failed -> Message(
                phase.retryIn?.let { "${phase.reason}，$it 秒后重试" } ?: phase.reason,
                onRetry = { scope.launch { model.reload() } }, onSearch = { isAdjusting = true },
            )
            is LyricsModel.Phase.Loaded -> when {
                phase.lyrics.status != Lyrics.Status.Found -> Message("这首歌没有歌词", null) { isAdjusting = true }
                phase.synced != null -> SyncedView(session, model, phase.synced)
                else -> Text(
                    phase.lyrics.lines.joinToString("\n\n") { it.text },
                    Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp, 16.dp, 16.dp, 64.dp),
                    style = MaterialTheme.typography.titleMedium,
                )
            }
        }
        IconButton(
            R.drawable.ic_tune, "歌词设置",
            Modifier.align(Alignment.BottomEnd).background(Color.Black.copy(alpha = 0.25f), CircleShape).testTag("lyrics-options"),
        ) { isAdjusting = true }
    }
    if (isAdjusting) LyricsOptions(session, model) { isAdjusting = false }
}

@Composable
private fun SyncedView(session: RoomSession, model: LyricsModel, lyrics: SyncedLyrics) {
    val list = rememberLyricsLazyListState()
    val clipboard = LocalClipboard.current
    val scope = rememberCoroutineScope()
    // 每帧更新一次，只有歌词自己重画。播放器报的进度会小幅回跳，忽略掉，动画才不会倒退。
    val position = remember(lyrics) { mutableIntStateOf(model.positionMs) }
    LaunchedEffect(lyrics) {
        while (true) {
            withFrameNanos {
                val now = model.positionMs
                if (now > position.intValue || now < position.intValue - 300) position.intValue = now
            }
        }
    }
    val current by remember(lyrics) {
        derivedStateOf { lyrics.lines.lastOrNull { it.start <= position.intValue }?.text.orEmpty() }
    }
    KaraokeLyricsView(
        list, lyrics,
        currentPosition = { position.intValue },
        onLineClicked = {
            if (session.canControl && session.room?.playback?.durationSec != null) {
                model.seekTo(it.start)
                list.resumeAutoScroll(it.start)
            }
        },
        onLinePressed = { line ->
            scope.launch { clipboard.setClipEntry(ClipEntry(ClipData.newPlainText("歌词", line.text))) }
        },
        // 歌词是画出来的，读屏时念当前这一行。
        modifier = Modifier.fillMaxSize().testTag("lyrics").semantics {
            contentDescription = "歌词"
            stateDescription = current
        },
    )
}

private val ISyncedLine.text
    get() = when (this) {
        is KaraokeLine -> syllables.joinToString("") { it.content }
        is SyncedLine -> content
        else -> ""
    }

@Composable
private fun Message(text: String, onRetry: (() -> Unit)?, onSearch: () -> Unit) {
    Column(Modifier.padding(16.dp), Arrangement.spacedBy(12.dp), Alignment.CenterHorizontally) {
        Text(text, color = FadedWhite, textAlign = TextAlign.Center)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (onRetry != null) OutlinedButton(onRetry) { Text("重试") }
            OutlinedButton(onSearch) { Text("手动搜索") }
        }
    }
}

/** 调整歌词的时间，或换一份歌词。只影响本机。 */
@Composable
private fun LyricsOptions(session: RoomSession, model: LyricsModel, onClose: () -> Unit) {
    val scope = rememberCoroutineScope()
    var query by remember { mutableStateOf(model.searchQuery) }
    var results by remember { mutableStateOf<List<LrclibRecord>?>(null) }
    var problem by remember { mutableStateOf<String?>(null) }
    var isSearching by remember { mutableStateOf(false) }

    fun search() {
        if (query.isBlank() || isSearching) return
        isSearching = true
        problem = null
        scope.launch {
            try {
                results = session.client.searchLrclib(query.trim())
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                problem = error.userMessage
            } finally {
                isSearching = false
            }
        }
    }

    // 随面板关闭而取消的话，换歌词会半途而废，所以用房间的 scope。
    fun choose(record: LrclibRecord?) {
        session.scope.launch { model.choose(record) }
        onClose()
    }

    ModalBottomSheet(onClose, containerColor = Color(0xFF26242E)) {
        LazyColumn(Modifier.padding(horizontal = 16.dp)) {
            item {
                val seconds = "%.1f".format(abs(model.offset))
                Text(
                    when {
                        model.offset > 0 -> "歌词提前 $seconds 秒"
                        model.offset < 0 -> "歌词延后 $seconds 秒"
                        else -> "歌词时间：原样"
                    },
                    Modifier.testTag("lyrics-offset"),
                    style = MaterialTheme.typography.titleMedium,
                )
                Row {
                    for ((label, change) in listOf("-0.5" to -0.5, "-0.1" to -0.1, "+0.1" to 0.1, "+0.5" to 0.5)) {
                        TextButton({ model.changeOffset(model.offset + change) }) { Text(label) }
                    }
                    if (model.offset != 0.0) TextButton({ model.changeOffset(0.0) }) { Text("还原") }
                }
                val loaded = (model.phase as? LyricsModel.Phase.Loaded)?.lyrics
                Text(
                    listOfNotNull(
                        loaded?.takeIf { it.status == Lyrics.Status.Found }
                            ?.let { "来源：${it.sourceName}${if (model.isOverridden) "（手动选的）" else ""}" },
                        "只影响这首歌在本机的显示",
                    ).joinToString(" · "),
                    color = FadedWhite, style = MaterialTheme.typography.bodySmall,
                )
                if (model.isOverridden) TextButton({ choose(null) }) { Text("恢复自动匹配的歌词") }
                OutlinedTextField(
                    query, { query = it }, Modifier.fillMaxWidth().padding(vertical = 12.dp),
                    label = { Text("在 LRCLIB 搜索歌词") },
                    trailingIcon = { IconButton(R.drawable.ic_search, "搜索歌词", onClick = ::search) },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                    keyboardActions = KeyboardActions(onSearch = { search() }),
                )
                if (isSearching) CircularProgressIndicator()
                problem?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                if (results?.isEmpty() == true) Text("没有找到，换个关键词试试", color = FadedWhite)
            }
            items(results.orEmpty(), key = { it.id }) { record ->
                Column(Modifier.fillMaxWidth().clickable { choose(record) }.padding(vertical = 10.dp)) {
                    Text(record.trackName)
                    Text(
                        "${record.artistName} · ${formatTime(record.duration)} · ${if (record.syncedLyrics == null) "没有时间轴" else "逐行"}",
                        color = FadedWhite, style = MaterialTheme.typography.bodySmall,
                    )
                }
            }
        }
    }
}
