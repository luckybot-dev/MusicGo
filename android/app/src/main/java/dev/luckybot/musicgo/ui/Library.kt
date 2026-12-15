package dev.luckybot.musicgo.ui

import android.content.ClipData
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.luckybot.musicgo.R
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.ApiException
import dev.luckybot.musicgo.api.ExportFormat
import dev.luckybot.musicgo.api.ExportedFile
import dev.luckybot.musicgo.api.Playlist
import dev.luckybot.musicgo.api.PlaylistItem
import dev.luckybot.musicgo.api.SearchSource
import dev.luckybot.musicgo.api.Track
import dev.luckybot.musicgo.api.userMessage
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** 收藏按钮，实心表示已收藏。 */
@Composable
fun FavoriteButton(session: RoomSession, track: Track, entryId: String?, requester: String, modifier: Modifier = Modifier) {
    val isFavorite = session.isFavorite(track)
    IconButton(
        if (isFavorite) R.drawable.ic_favorite else R.drawable.ic_favorite_border,
        if (isFavorite) "取消收藏" else "收藏",
        modifier.testTag("favorite"),
    ) { session.toggleFavorite(track, entryId, requester) }
}

/**
 * 一首歌的更多操作：收藏、加入歌单、去外部平台找。`extra` 放在最前面，比如「点歌」「移除」，参数是关掉菜单。
 * `entryId` 是房间里的条目，收藏时服务端据此记下房间和点歌人。
 */
@Composable
fun TrackMenu(
    session: RoomSession,
    track: Track,
    entryId: String? = null,
    requester: String = "",
    cleanQuery: String = "",
    showsFavorite: Boolean = true,
    extra: @Composable (close: () -> Unit) -> Unit = {},
) {
    var isOpen by remember { mutableStateOf(false) }
    var isPickingPlaylist by remember { mutableStateOf(false) }
    val browser = LocalUriHandler.current
    fun close() {
        isOpen = false
        isPickingPlaylist = false
    }
    Box {
        IconButton(R.drawable.ic_more_vert, "${track.title} 的更多操作", Modifier.testTag("track-menu"), size = 20.dp) { isOpen = true }
        DropdownMenu(isOpen, ::close) {
            if (isPickingPlaylist) {
                for (playlist in session.playlists.filter { !it.isFavorites }) {
                    DropdownMenuItem({ Text(playlist.name) }, {
                        close()
                        session.addToPlaylist(playlist, track, entryId, requester)
                    })
                }
                return@DropdownMenu
            }
            extra(::close)
            if (showsFavorite) {
                val isFavorite = session.isFavorite(track)
                DropdownMenuItem(
                    { Text(if (isFavorite) "取消收藏" else "收藏") },
                    {
                        close()
                        session.toggleFavorite(track, entryId, requester)
                    },
                    leadingIcon = { MenuIcon(if (isFavorite) R.drawable.ic_favorite else R.drawable.ic_favorite_border) },
                )
            }
            if (session.playlists.any { !it.isFavorites }) {
                DropdownMenuItem(
                    { Text("加入歌单…") }, { isPickingPlaylist = true },
                    leadingIcon = { MenuIcon(R.drawable.ic_queue_music) },
                )
            }
            HorizontalDivider()
            for (source in session.searchSources.ordered) {
                val url = source.url(track, cleanQuery) ?: continue
                DropdownMenuItem(
                    { Text("在 ${source.name} 中查找") },
                    {
                        close()
                        browser.openUri(url)
                    },
                    leadingIcon = { MenuIcon(R.drawable.ic_search) },
                )
            }
            SearchSource.webUrl(track.url)?.let { url ->
                DropdownMenuItem(
                    { Text("打开原链接") },
                    {
                        close()
                        browser.openUri(url)
                    },
                )
            }
        }
    }
}

@Composable
fun MenuIcon(icon: Int) {
    Icon(painterResource(icon), null, Modifier.size(20.dp))
}

/**
 * 导出：纯文本复制到剪贴板，CSV 和 JSON 让用户选个地方存。`fetch` 去服务端要文件。
 */
class Exporter(private val run: (ExportFormat, suspend () -> ExportedFile) -> Unit) {
    fun export(format: ExportFormat, fetch: suspend () -> ExportedFile) = run(format, fetch)
}

@Composable
fun rememberExporter(session: RoomSession): Exporter {
    val context = LocalContext.current
    val clipboard = LocalClipboard.current
    val scope = rememberCoroutineScope()
    var pending by remember { mutableStateOf<ExportedFile?>(null) }
    fun save(uri: android.net.Uri?) {
        val file = pending ?: return
        pending = null
        uri ?: return
        try {
            context.contentResolver.openOutputStream(uri)?.use { it.write(file.text.toByteArray()) }
            session.show("已保存 ${file.filename}")
        } catch (error: Exception) {
            session.notice = error.userMessage
        }
    }
    val csv = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument(ExportFormat.Csv.mimeType), ::save)
    val json = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument(ExportFormat.Json.mimeType), ::save)
    return remember {
        Exporter { format, fetch ->
            scope.launch {
                val file = try {
                    fetch()
                } catch (error: CancellationException) {
                    throw error
                } catch (error: Exception) {
                    session.notice = error.userMessage
                    return@launch
                }
                when (format) {
                    ExportFormat.Txt -> {
                        clipboard.setClipEntry(ClipEntry(ClipData.newPlainText(file.filename, file.text)))
                        session.show("已复制，可以粘贴到网易云或 Soundiiz 导入")
                    }
                    ExportFormat.Csv -> {
                        pending = file
                        csv.launch(file.filename)
                    }
                    ExportFormat.Json -> {
                        pending = file
                        json.launch(file.filename)
                    }
                }
            }
        }
    }
}

/** 我的收藏和自建歌单。跟着账号走，在哪个房间都能用。 */
@Composable
fun LibraryScreen(session: RoomSession, onBack: () -> Unit, onOpen: (String) -> Unit) {
    var isCreating by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) { session.loadPlaylists(reportsErrors = true) }

    Page("我的收藏", onBack, actions = {
        IconButton(R.drawable.ic_add, "新建歌单", Modifier.testTag("new-playlist")) { isCreating = true }
    }) { padding ->
        if (session.playlists.isEmpty()) {
            Box(Modifier.fillMaxSize().padding(padding), Alignment.Center) { CircularProgressIndicator() }
        }
        LazyColumn(contentPadding = padding) {
            items(session.playlists, key = { it.id }) { playlist ->
                Row(
                    Modifier
                        .fillMaxWidth()
                        .clickable { onOpen(playlist.id) }
                        .testTag(if (playlist.isFavorites) "favorites" else "playlist")
                        .padding(16.dp, 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Icon(
                        painterResource(if (playlist.isFavorites) R.drawable.ic_favorite else R.drawable.ic_queue_music), null,
                        tint = if (playlist.isFavorites) Color(0xFFE91E63) else MaterialTheme.colorScheme.primary,
                    )
                    Text(playlist.name, Modifier.weight(1f).padding(horizontal = 16.dp), maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text("${playlist.itemCount} 首", color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
            item {
                Text(
                    "在待播、播放页或最近播放里点 ⋮ 就能收藏，或加入自建歌单。", Modifier.padding(16.dp),
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
    }

    if (isCreating) {
        NameDialog("新建歌单", "", "创建", { isCreating = false }) { name ->
            isCreating = false
            session.perform {
                createPlaylist(name)
                session.show("已新建歌单「$name」")
                session.libraryChanged()
            }
        }
    }
}

/** 一个歌单里的歌。可以搜、点进当前房间、移除、导出；自建歌单还能改名和删除。 */
@Composable
fun PlaylistScreen(session: RoomSession, playlistId: String, onBack: () -> Unit) {
    val scope = rememberCoroutineScope()
    val exporter = rememberExporter(session)
    var playlist by remember { mutableStateOf<Playlist?>(null) }
    var items by remember { mutableStateOf(emptyList<PlaylistItem>()) }
    var nextCursor by remember { mutableStateOf("") }
    var search by rememberSaveable { mutableStateOf("") }
    var isLoading by remember { mutableStateOf(true) }
    var isMenuOpen by remember { mutableStateOf(false) }
    var isRenaming by remember { mutableStateOf(false) }
    var isConfirmingDelete by remember { mutableStateOf(false) }
    val isCustom = playlist?.isFavorites == false

    suspend fun load(cursor: String) {
        isLoading = true
        try {
            val page = session.client.playlist(playlistId, search.trim(), cursor)
            playlist = page.playlist
            nextCursor = page.nextCursor
            items = if (cursor.isEmpty()) page.items else items + page.items
            if (!page.playlist.isFavorites) session.checkFavorites(page.items.map { it.track })
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            if ((error as? ApiException)?.code == "not_found") onBack() else session.notice = error.userMessage
        } finally {
            isLoading = false
        }
    }
    LaunchedEffect(search, session.libraryVersion) {
        // 打字时等停下来再搜。
        if (search.isNotEmpty()) delay(300)
        load("")
    }

    fun remove(item: PlaylistItem) {
        val id = playlist?.id ?: return
        items = items - item
        session.perform {
            try {
                removeFromPlaylist(id, item.id)
            } finally {
                // 失败了也重新加载，把列表改回来。
                session.libraryChanged()
            }
        }
    }

    /** 一首用普通点歌，好几首一起点。 */
    fun order(chosen: List<PlaylistItem>) {
        if (chosen.isEmpty()) return
        val tracks = chosen.map { it.track }
        session.perform {
            if (tracks.size == 1) enqueue(tracks[0]) else enqueue(tracks)
            session.show(if (tracks.size == 1) "已点《${tracks[0].title}》" else "已点 ${tracks.size} 首")
        }
    }

    Page(playlist?.name.orEmpty(), onBack, actions = {
        Box {
            IconButton(R.drawable.ic_more_vert, "歌单操作", Modifier.testTag("playlist-actions"), enabled = playlist != null) {
                isMenuOpen = true
            }
            DropdownMenu(isMenuOpen, { isMenuOpen = false }) {
                fun choose(action: () -> Unit) {
                    isMenuOpen = false
                    action()
                }
                val hasItems = items.isNotEmpty()
                DropdownMenuItem({ Text("全部点进当前房间") }, { choose { order(items.take(50)) } }, enabled = hasItems)
                HorizontalDivider()
                for ((format, label) in listOf(
                    ExportFormat.Csv to "导出 CSV（Spotify 迁移）", ExportFormat.Txt to "复制纯文本", ExportFormat.Json to "导出 JSON",
                )) {
                    DropdownMenuItem({ Text(label) }, {
                        choose { exporter.export(format) { session.client.exportPlaylist(playlistId, format) } }
                    }, enabled = hasItems)
                }
                if (isCustom) {
                    HorizontalDivider()
                    DropdownMenuItem({ Text("重命名") }, { choose { isRenaming = true } })
                    DropdownMenuItem({ Text("删除歌单") }, { choose { isConfirmingDelete = true } })
                }
            }
        }
    }) { padding ->
        LazyColumn(Modifier.fillMaxSize(), contentPadding = padding) {
            item(key = "search") {
                OutlinedTextField(
                    search, { search = it }, Modifier.fillMaxWidth().padding(16.dp, 4.dp, 16.dp, 8.dp),
                    placeholder = { Text("搜索歌名、歌手或房间") }, singleLine = true,
                    leadingIcon = { Icon(painterResource(R.drawable.ic_search), null) },
                )
            }
            playlist?.description?.takeIf { it.isNotEmpty() && search.isEmpty() }?.let {
                item(key = "description") {
                    Text(it, Modifier.padding(16.dp, 0.dp), style = MaterialTheme.typography.bodySmall)
                }
            }
            if (items.isEmpty()) {
                item(key = "empty") {
                    if (isLoading) {
                        Box(Modifier.fillMaxWidth().padding(32.dp), Alignment.Center) { CircularProgressIndicator() }
                    } else {
                        EmptyMessage(
                            when {
                                search.isNotEmpty() -> "没有匹配的歌"
                                isCustom -> "歌单还是空的"
                                else -> "还没有收藏歌曲"
                            },
                            when {
                                search.isNotEmpty() -> ""
                                isCustom -> "在歌曲的 ⋮ 里选「加入歌单」"
                                else -> "在待播或播放页点 ♡ 就会收藏到这里"
                            },
                        )
                    }
                }
            }
            items(items, key = { it.id }) { item ->
                TrackRow(item.track, item.origin, Modifier.testTag("playlist-item")) {
                    TrackMenu(session, item.track, cleanQuery = item.cleanQuery, showsFavorite = isCustom) { close ->
                        DropdownMenuItem({ Text("点进当前房间") }, {
                            close()
                            order(listOf(item))
                        }, leadingIcon = { MenuIcon(R.drawable.ic_add) })
                        DropdownMenuItem({ Text(if (isCustom) "从歌单移除" else "取消收藏") }, {
                            close()
                            remove(item)
                        }, leadingIcon = { MenuIcon(R.drawable.ic_delete) })
                    }
                }
            }
            if (nextCursor.isNotEmpty()) {
                item(key = "more") {
                    Box(Modifier.fillMaxWidth(), Alignment.Center) {
                        TextButton({ scope.launch { load(nextCursor) } }, enabled = !isLoading) { Text("加载更多") }
                    }
                }
            }
        }
    }

    if (isRenaming) {
        NameDialog("重命名歌单", playlist?.name.orEmpty(), "保存", { isRenaming = false }) { name ->
            isRenaming = false
            val id = playlist?.id ?: return@NameDialog
            session.perform {
                renamePlaylist(id, name)
                session.libraryChanged()
            }
        }
    }
    if (isConfirmingDelete) {
        val current = playlist
        AlertDialog(
            onDismissRequest = { isConfirmingDelete = false },
            title = { Text("删除歌单「${current?.name}」？") },
            text = { Text("歌单里的歌不会从收藏里删掉。") },
            confirmButton = {
                TextButton({
                    isConfirmingDelete = false
                    current ?: return@TextButton
                    scope.launch {
                        if (session.attempt { deletePlaylist(current.id) }) {
                            session.show("已删除歌单「${current.name}」")
                            session.libraryChanged()
                            onBack()
                        }
                    }
                }) { Text("删除") }
            },
            dismissButton = { TextButton({ isConfirmingDelete = false }) { Text("取消") } },
        )
    }
}

/** 输入一个名字，最长 60 个字。 */
@Composable
fun NameDialog(title: String, initial: String, action: String, onDismiss: () -> Unit, onConfirm: (String) -> Unit) {
    var name by remember { mutableStateOf(initial) }
    val trimmed = name.trim().take(60)
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = {
            Column {
                OutlinedTextField(
                    name, { name = it }, Modifier.fillMaxWidth().testTag("name-field"),
                    placeholder = { Text("歌单名称，例如：周五深夜场") }, singleLine = true,
                )
            }
        },
        confirmButton = {
            TextButton({ onConfirm(trimmed) }, Modifier.testTag("confirm-name"), enabled = trimmed.isNotEmpty() && trimmed != initial) {
                Text(action)
            }
        },
        dismissButton = { TextButton(onDismiss) { Text("取消") } },
    )
}
