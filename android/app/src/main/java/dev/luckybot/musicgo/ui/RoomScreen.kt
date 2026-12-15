package dev.luckybot.musicgo.ui

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.ContentTransform
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.luckybot.musicgo.R
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.QueueEntry
import dev.luckybot.musicgo.api.Room
import dev.luckybot.musicgo.player.RoomPlayer
import sh.calvin.reorderable.ReorderableItem
import sh.calvin.reorderable.rememberReorderableLazyListState

// 顺序决定动画方向：后面的页面从下面滑上来。
private enum class Screen { Room, Player, Search, Library, Playlist, Info, Settings, History, SearchSources }

/** 进入房间后的所有页面。 */
@Composable
fun RoomNavigation(session: RoomSession, onLeave: () -> Unit) {
    var stack by rememberSaveable { mutableStateOf(listOf(Screen.Room)) }
    val screens = rememberSaveableStateHolder()
    val snackbar = remember { SnackbarHostState() }
    /** 正在看的歌单。 */
    var playlistId by rememberSaveable { mutableStateOf("favorites") }
    fun open(screen: Screen) {
        if (stack.last() != screen) stack = stack + screen
    }
    fun back() {
        if (stack.size > 1) stack = stack.dropLast(1)
    }

    BackHandler(stack.size > 1) { back() }
    LaunchedEffect(session.notice) {
        val notice = session.notice ?: return@LaunchedEffect
        snackbar.showSnackbar(notice)
        session.notice = null
    }
    // 歌放完了、后面没有歌，或者被移出房间，就回到能看的页面。
    val isIdle = session.room != null && session.room?.playback?.entry == null
    LaunchedEffect(isIdle) { if (isIdle) stack = stack - Screen.Player }
    LaunchedEffect(session.endedReason) { if (session.endedReason != null) stack = listOf(Screen.Room) }

    Box(Modifier.fillMaxSize()) {
        AnimatedContent(
            stack.last(),
            transitionSpec = {
                val isOpening = targetState.ordinal > initialState.ordinal
                if (isOpening) {
                    ContentTransform(slideInVertically { it }, fadeOut(), targetContentZIndex = 1f)
                } else {
                    ContentTransform(fadeIn(), slideOutVertically { it }, targetContentZIndex = -1f)
                }
            },
            label = "页面",
        ) { screen ->
            // 每个歌单的搜索框各记各的。
            screens.SaveableStateProvider(if (screen == Screen.Playlist) "${screen.name}/$playlistId" else screen.name) {
                when (screen) {
                    Screen.Room -> RoomScreen(
                        session, onLeave, { open(Screen.Player) }, { open(Screen.Search) }, { open(Screen.Library) }, { open(Screen.Info) },
                    )
                    Screen.Player -> PlayerScreen(session, ::back, onFindAnother = { open(Screen.Search) })
                    Screen.Search -> {
                        // 从播放页过来是要给当前这首换个版本。
                        val seed = remember { session.room?.playback?.entry?.track?.takeIf { Screen.Player in stack } }
                        SearchScreen(session, seed, ::back)
                    }
                    Screen.Library -> LibraryScreen(session, ::back) {
                        playlistId = it
                        open(Screen.Playlist)
                    }
                    Screen.Playlist -> PlaylistScreen(session, playlistId, ::back)
                    Screen.Info -> RoomInfoScreen(
                        session, ::back, { open(Screen.Settings) }, { open(Screen.History) }, { open(Screen.SearchSources) }, onLeave,
                    )
                    Screen.SearchSources -> SearchSourcesScreen(session.searchSources, ::back)
                    Screen.Settings -> RoomSettingsScreen(session, ::back)
                    Screen.History -> HistoryScreen(session, ::back)
                }
            }
        }
        SnackbarHost(snackbar, Modifier.align(Alignment.BottomCenter).safeDrawingPadding())
    }
}

@Composable
private fun RoomScreen(
    session: RoomSession,
    onLeave: () -> Unit,
    onOpenPlayer: () -> Unit,
    onSearch: () -> Unit,
    onLibrary: () -> Unit,
    onInfo: () -> Unit,
) {
    val room = session.room
    val current = room?.playback?.entry
    val ended = session.endedReason
    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(room?.name ?: "MusicGo", maxLines = 1, overflow = TextOverflow.Ellipsis) },
                actions = {
                    if (room != null && ended == null) {
                        IconButton(R.drawable.ic_favorite_border, "我的收藏", Modifier.testTag("open-library"), onClick = onLibrary)
                        IconButton(R.drawable.ic_add, "点歌", Modifier.testTag("open-search"), onClick = onSearch)
                        IconButton(R.drawable.ic_group, "房间", Modifier.testTag("open-room-info"), onClick = onInfo)
                    }
                },
            )
        },
        bottomBar = {
            if (current != null && ended == null) {
                Box(Modifier.fillMaxWidth().navigationBarsPadding().padding(12.dp, 0.dp, 12.dp, 8.dp), Alignment.Center) {
                    MiniPlayer(session, current, onOpenPlayer)
                }
            }
        },
    ) { padding ->
        when {
            ended != null -> EmptyMessage("无法进入房间", ended, Modifier.padding(padding).fillMaxSize()) {
                Button(onLeave) { Text("换一个链接") }
            }
            room == null -> Box(Modifier.fillMaxSize().padding(padding), Alignment.Center) { CircularProgressIndicator() }
            else -> Box(Modifier.fillMaxSize(), Alignment.TopCenter) {
                QueueList(session, room, Modifier.widthIn(max = 720.dp), padding) {
                    Row(
                        Modifier.fillMaxWidth().padding(16.dp, 8.dp),
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        val style = MaterialTheme.typography.labelLarge
                        val color = MaterialTheme.colorScheme.onSurfaceVariant
                        Text("待播 ${room.queue.size} 首", style = style, color = color)
                        Text(if (session.isLive) "${room.online.size} 人在听" else "正在重新连接…", style = style, color = color)
                    }
                }
            }
        }
    }
}

/** 待播队列。⋮ 里收藏或去外部平台找；能撤回的显示撤回按钮；房主和管理员拖右边的把手调整顺序。 */
@Composable
fun QueueList(
    session: RoomSession,
    room: Room,
    modifier: Modifier = Modifier,
    padding: PaddingValues = PaddingValues(),
    header: @Composable () -> Unit,
) {
    val list = rememberLazyListState()
    // 拖动时先在这里换位置，松手才告诉服务端。
    var queue by remember(room.queue) { mutableStateOf(room.queue) }
    val reordering = rememberReorderableLazyListState(list) { from, to ->
        val source = queue.indexOfFirst { it.id == from.key }
        val target = queue.indexOfFirst { it.id == to.key }
        if (source >= 0 && target >= 0) queue = queue.toMutableList().apply { add(target, removeAt(source)) }
    }
    LazyColumn(modifier.fillMaxSize(), list, padding) {
        item(key = "header") { header() }
        if (queue.isEmpty()) {
            item(key = "empty") {
                EmptyMessage(
                    if (room.playback.entry == null) "现在没有在放歌" else "后面还没有歌", "在房间页点右上角的 + 点一首",
                    Modifier.fillParentMaxHeight(0.8f),
                )
            }
        }
        items(queue, key = { it.id }) { entry ->
            ReorderableItem(reordering, key = entry.id) {
                TrackRow(
                    entry.track, room.requester(entry.requestedBy, entry.onBehalfOf), Modifier.testTag("queue-entry"),
                ) {
                    TrackMenu(session, entry.track, entry.id, room.requesterName(entry.requestedBy, entry.onBehalfOf))
                    if (session.canRetract(entry)) {
                        IconButton(R.drawable.ic_close, "撤回 ${entry.track.title}", size = 20.dp) { session.retract(entry) }
                    }
                    if (session.canControl) {
                        Icon(
                            painterResource(R.drawable.ic_drag_handle), "拖动调整 ${entry.track.title} 的顺序",
                            Modifier
                                .draggableHandle(onDragStopped = { session.move(entry.id, queue.indexOfFirst { it.id == entry.id }) })
                                .padding(8.dp)
                                .size(24.dp),
                        )
                    }
                }
            }
        }
    }
}

/** 列表底部的播放条，点开是完整的播放页。 */
@Composable
private fun MiniPlayer(session: RoomSession, entry: QueueEntry, onExpand: () -> Unit) {
    val state = session.player.state
    Surface(
        Modifier.widthIn(max = 560.dp).fillMaxWidth(), RoundedCornerShape(16.dp),
        MaterialTheme.colorScheme.surfaceContainerHigh, shadowElevation = 4.dp,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Row(
                Modifier
                    .weight(1f)
                    .clickable(onClickLabel = "打开播放页", onClick = onExpand)
                    .semantics(mergeDescendants = true) { contentDescription = "正在放 ${entry.track.title}" }
                    .testTag("mini-player")
                    .padding(8.dp),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Cover(entry.track.cover, Modifier.size(44.dp))
                Column {
                    Text(
                        entry.track.title, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        style = MaterialTheme.typography.titleSmall,
                    )
                    Text(
                        when (state) {
                            RoomPlayer.State.Playing, RoomPlayer.State.Idle -> entry.track.artist
                            RoomPlayer.State.Video -> "打开播放页观看"
                            else -> state.text
                        },
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
            ListenButton(session)
        }
    }
}

@Composable
fun ListenButton(session: RoomSession, modifier: Modifier = Modifier) {
    val isListening = session.player.isListening
    IconButton(
        if (isListening) R.drawable.ic_volume_up else R.drawable.ic_volume_off,
        if (isListening) "本机静音" else "在本机播放",
        modifier.testTag("toggle-listening"),
    ) { session.player.listen(!isListening) }
}
