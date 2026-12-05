package dev.luckybot.musicgo.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import dev.luckybot.musicgo.R
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.ApiClient
import dev.luckybot.musicgo.api.Source
import dev.luckybot.musicgo.api.Track
import dev.luckybot.musicgo.api.userMessage
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/** 搜歌名，或粘贴歌曲链接。点完留在这里，可以接着点。`seed` 是打开时先搜的歌。 */
@Composable
fun SearchScreen(session: RoomSession, seed: Track?, onBack: () -> Unit) {
    val scope = rememberCoroutineScope()
    val focus = LocalFocusManager.current
    val field = remember { FocusRequester() }
    var query by remember { mutableStateOf(seed?.let { "${it.title} ${it.artist}" }.orEmpty()) }
    var sources by remember { mutableStateOf(emptyList<Source>()) }
    var source by remember { mutableStateOf("") }
    var results by remember { mutableStateOf(emptyList<Track>()) }
    var searched by remember { mutableStateOf("") }
    var ordered by remember { mutableStateOf(emptySet<String>()) }
    var problem by remember { mutableStateOf<String?>(null) }
    var isBusy by remember { mutableStateOf(false) }

    fun run(request: suspend ApiClient.() -> Unit) {
        if (isBusy) return
        isBusy = true
        problem = null
        scope.launch {
            try {
                session.client.request()
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                problem = error.userMessage
            } finally {
                isBusy = false
            }
        }
    }

    fun submit() {
        val text = query.trim()
        if (text.isEmpty()) return
        focus.clearFocus()
        run {
            results = if ("://" in text) listOf(resolve(text)) else search(text, source)
            searched = text
        }
    }

    LaunchedEffect(Unit) {
        if (seed == null) field.requestFocus()
        try {
            sources = session.client.sources()
            source = (sources.find { it.id == seed?.source } ?: sources.firstOrNull())?.id.orEmpty()
            if (seed != null) submit()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            problem = error.userMessage
        }
    }

    val room = session.room
    val me = session.me?.id
    val limit = if (room != null && me != null) room.pendingLimit(me) else null
    val pending = if (room != null && me != null) room.pendingCount(me) else 0
    val isFull = limit != null && pending >= limit

    Page("点歌", onBack) { padding ->
        Column(Modifier.padding(padding).imePadding().fillMaxSize()) {
            OutlinedTextField(
                value = query,
                onValueChange = { query = it },
                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp).focusRequester(field).testTag("search-field"),
                placeholder = { Text("歌名、歌手，或歌曲链接") },
                leadingIcon = { Icon(painterResource(R.drawable.ic_search), null) },
                trailingIcon = {
                    if (query.isNotEmpty()) {
                        IconButton(R.drawable.ic_close, "清空") {
                            query = ""
                            field.requestFocus()
                        }
                    }
                },
                singleLine = true,
                keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Search),
                keyboardActions = KeyboardActions(onSearch = { submit() }),
            )
            if (sources.size > 1) {
                Row(
                    Modifier.horizontalScroll(rememberScrollState()).padding(horizontal = 16.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    for (item in sources) {
                        FilterChip(
                            selected = item.id == source,
                            onClick = {
                                source = item.id
                                if (searched.isNotEmpty()) submit()
                            },
                            label = { Text(item.name) },
                        )
                    }
                }
            }
            if (limit != null) {
                Text(
                    if (isFull) "你的待播歌曲已达上限（$pending / $limit 首）" else "你的待播 $pending / $limit 首",
                    Modifier.padding(16.dp, 4.dp),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            problem?.let { Text(it, Modifier.padding(16.dp, 8.dp), color = MaterialTheme.colorScheme.error) }
            Box(Modifier.fillMaxWidth().padding(top = 8.dp)) {
                if (isBusy) LinearProgressIndicator(Modifier.fillMaxWidth())
            }
            if (results.isEmpty() && searched.isNotEmpty() && problem == null && !isBusy) {
                EmptyMessage("没有找到「$searched」", "换个关键词或音源试试")
            }
            LazyColumn(Modifier.weight(1f)) {
                items(results, key = { it.id }) { track ->
                    val isQueued = track.id in ordered || room?.queue.orEmpty().any { it.track.id == track.id }
                    TrackRow(
                        track,
                        sources.find { it.id == track.source }?.name.orEmpty(),
                        Modifier
                            .clickable(enabled = !isQueued && !isFull && !isBusy, onClickLabel = "点这首") {
                                run {
                                    enqueue(track)
                                    ordered = ordered + track.id
                                }
                            }
                            .semantics { if (isQueued) stateDescription = "已点" }
                            .testTag("search-result"),
                    ) {
                        Icon(
                            painterResource(if (isQueued) R.drawable.ic_check_circle else R.drawable.ic_add),
                            if (isQueued) "已点" else "点歌",
                            Modifier.padding(8.dp).size(24.dp),
                            tint = if (isFull && !isQueued) MaterialTheme.colorScheme.outline else MaterialTheme.colorScheme.primary,
                        )
                    }
                }
            }
        }
    }
}
