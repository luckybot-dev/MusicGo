package dev.luckybot.musicgo.ui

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
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTagsAsResourceId
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.ExportFormat
import dev.luckybot.musicgo.api.ListeningSession
import dev.luckybot.musicgo.api.userMessage
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/** 最近播放：按时间排，或者按一场一场听歌分开。一场可以存成歌单或导出。 */
@Composable
fun HistoryScreen(session: RoomSession, onBack: () -> Unit) {
    val room = session.room ?: return
    var bySession by rememberSaveable { mutableStateOf(false) }
    var sessions by remember { mutableStateOf<List<ListeningSession>?>(null) }
    var picking by remember { mutableStateOf<ListeningSession?>(null) }
    LaunchedEffect(bySession, room.history.firstOrNull()?.entryId) {
        if (!bySession) return@LaunchedEffect
        try {
            sessions = session.client.listeningSessions()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            if (sessions == null) sessions = emptyList()
            session.notice = error.userMessage
        }
    }

    Page("最近播放", onBack) { padding ->
        LazyColumn(Modifier.fillMaxSize(), contentPadding = padding) {
            item(key = "mode") {
                Row(Modifier.padding(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    FilterChip(!bySession, { bySession = false }, { Text("时间线") })
                    FilterChip(bySession, { bySession = true }, { Text("按场次") }, Modifier.testTag("by-session"))
                }
            }
            if (!bySession) {
                if (room.history.isEmpty()) item(key = "empty") { EmptyMessage("还没有放过歌") }
                items(room.history.take(20), key = { it.entryId }) {
                    TrackRow(it.track, room.requester(it.requestedBy, it.onBehalfOf)) {
                        TrackMenu(session, it.track, it.entryId, room.requesterName(it.requestedBy, it.onBehalfOf))
                    }
                }
            } else {
                val list = sessions
                when {
                    list == null -> item(key = "loading") {
                        Box(Modifier.fillMaxWidth().padding(32.dp), Alignment.Center) { CircularProgressIndicator() }
                    }
                    list.isEmpty() -> item(key = "empty") { EmptyMessage("还没有放过歌") }
                }
                for (listened in list.orEmpty()) {
                    item(key = listened.sessionKey) {
                        Row(Modifier.fillMaxWidth().padding(16.dp, 16.dp, 8.dp, 4.dp), verticalAlignment = Alignment.CenterVertically) {
                            Column(Modifier.weight(1f)) {
                                Text(listened.title, style = MaterialTheme.typography.titleSmall, color = MaterialTheme.colorScheme.primary)
                                Text(listened.summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                            OutlinedButton({ picking = listened }, Modifier.testTag("pick-session")) { Text("存歌单 / 导出") }
                        }
                    }
                    items(listened.items, key = { "${listened.sessionKey}/${it.entryId}" }) { item ->
                        val detail = listOf(item.requester, if (item.setId != null) "DJ 段落" else "").filter { it.isNotEmpty() }
                        TrackRow(item.track, detail.joinToString(" · ")) {
                            TrackMenu(session, item.track, item.entryId, item.requester, item.cleanQuery)
                        }
                    }
                }
            }
        }
    }

    picking?.let { start ->
        SessionPicker(session, sessions.orEmpty(), start) { picking = null }
    }
}

private val timeFormat = DateTimeFormatter.ofPattern("HH:mm")
private val dayFormat = DateTimeFormatter.ofPattern("M/d")

/** 「今天 20:10–22:30」「12/3 20:10 起 · 进行中」 */
val ListeningSession.title: String
    get() {
        val zone = ZoneId.systemDefault()
        val start = startedAt.atZone(zone)
        val day = if (start.toLocalDate() == LocalDate.now(zone)) "今天" else dayFormat.format(start)
        val end = timeFormat.format(endedAt.atZone(zone))
        return if (ongoing) "$day ${timeFormat.format(start)} 起 · 进行中" else "$day ${timeFormat.format(start)}–$end"
    }

val ListeningSession.summary: String
    get() {
        val sets = djSets?.size ?: 0
        return "共 $trackCount 首" + if (sets > 0) " · 含 $sets 个 DJ 段落" else ""
    }

/** 从一场里挑歌，存成歌单或导出。可以把更早的一场也并进来。 */
@Composable
private fun SessionPicker(session: RoomSession, sessions: List<ListeningSession>, start: ListeningSession, onDismiss: () -> Unit) {
    val scope = rememberCoroutineScope()
    val exporter = rememberExporter(session)
    var items by remember { mutableStateOf(start.items) }
    var chosen by remember { mutableStateOf(start.items.map { it.entryId }.toSet()) }
    /** 已经并进来的最早一场在 `sessions` 里的位置。 */
    var oldest by remember { mutableIntStateOf(sessions.indexOfFirst { it.sessionKey == start.sessionKey }.coerceAtLeast(0)) }
    var name by remember {
        mutableStateOf("${session.room?.name ?: "MusicGo"} · ${dayFormat.format(start.startedAt.atZone(ZoneId.systemDefault()))}")
    }
    var isBusy by remember { mutableStateOf(false) }
    val chosenIds = items.map { it.entryId }.filter { it in chosen }
    val trimmed = name.trim().take(60)

    Dialog(onDismiss, DialogProperties(usePlatformDefaultWidth = false)) {
        // 对话框是另一个窗口，界面测试要重新打开 testTag。
        Surface(Modifier.fillMaxSize().semantics { testTagsAsResourceId = true }) {
            Page("存歌单 / 导出", onDismiss, actions = {
                TextButton(
                    {
                        isBusy = true
                        scope.launch {
                            var added = 0
                            val saved = session.attempt { added = createPlaylist(trimmed, chosenIds).second }
                            isBusy = false
                            if (saved) {
                                session.show("已存为歌单「$trimmed」，共 $added 首")
                                session.libraryChanged()
                                onDismiss()
                            }
                        }
                    },
                    Modifier.testTag("save-session-playlist"),
                    enabled = !isBusy && chosenIds.isNotEmpty() && trimmed.isNotEmpty(),
                ) { Text("存为歌单") }
            }) { padding ->
                LazyColumn(contentPadding = padding) {
                    item {
                        OutlinedTextField(
                            name, { name = it }, Modifier.fillMaxWidth().padding(16.dp, 8.dp).testTag("session-playlist-name"),
                            label = { Text("歌单名称") }, singleLine = true,
                            supportingText = { Text("会存成你的自建歌单，不影响房间。") },
                        )
                        Row(Modifier.padding(horizontal = 8.dp)) {
                            for ((format, label) in listOf(ExportFormat.Csv to "导出 CSV", ExportFormat.Txt to "复制文本", ExportFormat.Json to "JSON")) {
                                TextButton(
                                    { exporter.export(format) { session.client.exportHistory(chosenIds, format) } },
                                    enabled = chosenIds.isNotEmpty(),
                                ) { Text(label) }
                            }
                        }
                        if (oldest + 1 < sessions.size) {
                            TextButton(
                                {
                                    val older = sessions[oldest + 1]
                                    val known = items.map { it.entryId }.toSet()
                                    items = older.items.filter { it.entryId !in known } + items
                                    chosen = chosen + older.items.map { it.entryId }
                                    oldest++
                                },
                                Modifier.padding(horizontal = 8.dp),
                            ) { Text("并入上一场") }
                        }
                        Text(
                            "已选 ${chosenIds.size} / ${items.size} 首", Modifier.padding(16.dp, 8.dp),
                            style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary,
                        )
                    }
                    items(items, key = { it.entryId }) { item ->
                        val isChosen = item.entryId in chosen
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .clickable { chosen = if (isChosen) chosen - item.entryId else chosen + item.entryId }
                                .padding(8.dp, 4.dp, 16.dp, 4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Checkbox(isChosen, null)
                            Column(Modifier.padding(start = 8.dp)) {
                                Text(item.track.title, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                Text(
                                    listOf(item.track.artist, item.requester).filter { it.isNotEmpty() }.joinToString(" · "),
                                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}
