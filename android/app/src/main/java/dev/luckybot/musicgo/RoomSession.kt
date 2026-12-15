package dev.luckybot.musicgo

import android.content.Context
import android.os.SystemClock
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import dev.luckybot.musicgo.api.ApiClient
import dev.luckybot.musicgo.api.ApiException
import dev.luckybot.musicgo.api.EntryLink
import dev.luckybot.musicgo.api.FavoriteContext
import dev.luckybot.musicgo.api.Playlist
import dev.luckybot.musicgo.api.Track
import dev.luckybot.musicgo.api.favoriteKey
import dev.luckybot.musicgo.api.Playback
import dev.luckybot.musicgo.api.PlaybackClock
import dev.luckybot.musicgo.api.QueueEntry
import dev.luckybot.musicgo.api.Room
import dev.luckybot.musicgo.api.RoomMessage
import dev.luckybot.musicgo.api.User
import dev.luckybot.musicgo.api.userMessage
import dev.luckybot.musicgo.player.RoomPlayer
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener

/** 一个房间的连接和状态。服务端是唯一事实来源，这里只保留它最近一次给的快照。 */
class RoomSession(val context: Context, link: EntryLink) {
    val scope: CoroutineScope = MainScope()
    val client = ApiClient(link)
    val player = RoomPlayer(context, client, scope)

    var room by mutableStateOf<Room?>(null)
        private set
    var me by mutableStateOf<User?>(null)
        private set
    var isLive by mutableStateOf(false)
        private set

    /** 凭据失效或被移出房间，不再重连。 */
    var endedReason by mutableStateOf<String?>(null)
        private set

    /** 给用户看的一次性提示。 */
    var notice by mutableStateOf<String?>(null)

    /** 去外部平台搜歌的来源，只存在本机。 */
    val searchSources = SearchPreferences(context)

    /** 已收藏的歌，只含房间里看得到的和打开过的歌单里的，键是 `favoriteKey`。 */
    var favoriteKeys by mutableStateOf(emptySet<String>())
        private set

    /** 自己的歌单，第一个是默认收藏。 */
    var playlists by mutableStateOf(emptyList<Playlist>())
        private set

    /** 收藏或歌单变了就加一，打开着的歌单页据此重新加载。 */
    var libraryVersion by mutableIntStateOf(0)
        private set

    private var favoriteCheck: Job? = null
    private var checkedTracks = emptyList<String>()

    /** 本机已经报告放不了的歌。 */
    var reported by mutableStateOf(emptySet<String>())
        private set

    private var clock = PlaybackClock()
    private var connection: Job? = null
    private var lastMessage = 0L

    init {
        player.remote = object : RoomPlayer.Remote {
            override fun onPlay() {
                if (canControl && room?.playback?.status == Playback.Status.Paused) togglePause()
            }

            override fun onNext() {
                if (canSkip) skip()
            }

            override fun onSeek(position: Double) = seek(position)
            override fun onUnplayable(entryId: String) = reportUnplayable(entryId)
        }
        connection = scope.launch { run() }
    }

    fun close() {
        scope.cancel()
        player.release()
    }

    /** 回到前台。后台待久了连接多半已经断了，不等超时，马上重连。 */
    fun wake() {
        val isFresh = SystemClock.elapsedRealtime() - lastMessage < PING_INTERVAL + 5_000
        if (endedReason != null || (isLive && isFresh)) return
        connection?.cancel()
        isLive = false
        connection = scope.launch { run() }
    }

    val position get() = room?.let { clock.position(it.playback) } ?: 0.0

    /** 歌词跟着耳朵听到的走，没有出声时跟着房间走。 */
    val lyricsPosition get() = player.heardPosition ?: position
    val canControl get() = me?.let { room?.canControl(it.id) } ?: false
    val canSkip get() = me?.let { room?.canSkip(it.id) } ?: false
    val isOwner get() = me?.let { room?.isOwner(it.id) } ?: false
    val hasVoted get() = me?.let { room?.votes?.voters?.contains(it.id) } ?: false
    fun canRetract(entry: QueueEntry) = me?.let { room?.canRetract(entry, it.id) } ?: false

    // 操作

    /** 执行一个操作，失败时提示。 */
    fun perform(action: suspend ApiClient.() -> Unit): Job = scope.launch { attempt(action) }

    suspend fun attempt(action: suspend ApiClient.() -> Unit): Boolean = try {
        client.action()
        true
    } catch (error: CancellationException) {
        throw error
    } catch (error: Exception) {
        notice = error.userMessage
        false
    }

    fun retract(entry: QueueEntry) = perform { retract(entry.id) }

    /** 先在本机换好位置，免得松手后先弹回去；真正的顺序以服务端随后发来的为准。 */
    fun move(entryId: String, position: Int) {
        val before = room ?: return
        val entry = before.queue.find { it.id == entryId } ?: return
        if (before.queue.indexOf(entry) == position) return
        val moved = before.queue.minus(entry).toMutableList().apply { add(position.coerceIn(0, size), entry) }
        room = before.copy(queue = moved)
        scope.launch {
            val done = attempt { move(entryId, position) }
            val now = room
            if (!done && now?.queue == moved) room = now.copy(queue = before.queue)
        }
    }

    /** 本机放不了当前这首，投一票切歌。每首只报一次。 */
    fun reportUnplayable(entryId: String) {
        if (entryId in reported) return
        reported = reported + entryId
        scope.launch {
            try {
                client.reportUnplayable(entryId)
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                if ((error as? ApiException)?.isRefusal != true) reported = reported - entryId
            }
        }
    }

    fun togglePause() {
        val isPaused = room?.playback?.status == Playback.Status.Paused
        perform { if (isPaused) resume() else pause() }
    }

    fun seek(position: Double) {
        val entry = room?.playback?.entry ?: return
        if (canControl) perform { seek(entry.id, position) }
    }

    fun skip() {
        val entry = room?.playback?.entry ?: return
        if (canSkip) perform { skip(entry.id) }
    }

    /** 投一票，和网页版一样谁都能投，房主也可以；每首歌每人一票。 */
    fun voteSkip() {
        val entry = room?.playback?.entry ?: return
        if (!hasVoted) perform { voteSkip(entry.id) }
    }

    // 收藏与歌单

    fun isFavorite(track: Track) = track.favoriteKey in favoriteKeys

    /** 收藏时附带的房间和点歌人。 */
    fun context(requester: String) = room?.let { FavoriteContext(it.id, it.name, requester) }

    /** 先在本机切换，失败了再改回来。`entryId` 是房间里的条目，服务端会据此记下来处。 */
    fun toggleFavorite(track: Track, entryId: String?, requester: String) {
        val key = track.favoriteKey
        val wasFavorite = key in favoriteKeys
        favoriteKeys = if (wasFavorite) favoriteKeys - key else favoriteKeys + key
        val context = context(requester)
        scope.launch {
            val done = attempt {
                when {
                    wasFavorite -> unfavorite(track)
                    entryId != null -> try {
                        favorite(entryId)
                    } catch (error: ApiException) {
                        if (error.code != "not_found") throw error
                        favorite(track, context)
                    }
                    else -> favorite(track, context)
                }
            }
            if (done) {
                show(if (wasFavorite) "已取消收藏" else "已收藏")
                libraryChanged()
            } else {
                favoriteKeys = if (wasFavorite) favoriteKeys + key else favoriteKeys - key
            }
        }
    }

    fun addToPlaylist(playlist: Playlist, track: Track, entryId: String?, requester: String) {
        val context = context(requester)
        scope.launch {
            var added = 0
            if (!attempt { added = addToPlaylist(playlist.id, track, entryId, context) }) return@launch
            show(if (added > 0) "已加入「${playlist.name}」" else "「${playlist.name}」里已经有这首了")
            libraryChanged()
        }
    }

    /** `reportsErrors` 为假时，失败了不提示，比如后台顺手刷新。 */
    suspend fun loadPlaylists(reportsErrors: Boolean = false) {
        try {
            playlists = client.playlists()
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            if (reportsErrors) notice = error.userMessage
        }
    }

    /** 查歌单里的歌有没有收藏，结果并进 `favoriteKeys`。 */
    suspend fun checkFavorites(tracks: List<Track>) {
        val checked = tracks.take(200)
        val found = runCatching { client.favoriteKeys(checked) }.getOrElse {
            if (it is CancellationException) throw it
            return
        }
        val keys = checked.map { it.favoriteKey }.toSet()
        favoriteKeys = favoriteKeys - keys + found
    }

    /** 收藏或歌单变了：重新查收藏状态和歌单列表，打开着的歌单页也会刷新。 */
    fun libraryChanged() {
        libraryVersion++
        checkedTracks = emptyList()
        refreshFavorites()
        scope.launch { loadPlaylists() }
    }

    /** 操作成功的提示，和出错一样在底部弹出。 */
    fun show(message: String) {
        notice = message
    }

    /** 查正在放的、待播的和最近放过的歌有没有收藏。歌没变就不查。 */
    private fun refreshFavorites() {
        val room = room ?: return
        val tracks = (listOfNotNull(room.playback.entry?.track) + room.queue.map { it.track } + room.history.take(20).map { it.track })
            .distinctBy { it.favoriteKey }
        val keys = tracks.map { it.favoriteKey }.sorted()
        if (keys == checkedTracks) return
        checkedTracks = keys
        favoriteCheck?.cancel()
        favoriteCheck = scope.launch {
            runCatching { client.favoriteKeys(tracks) }.onSuccess { favoriteKeys = it }
        }
    }

    // 连接

    private suspend fun run() {
        var wait = 1000L
        while (true) {
            try {
                // 连上过再断开的，马上重连。
                connectOnce { wait = 200 }
            } catch (error: CancellationException) {
                throw error
            } catch (error: ApiException) {
                if (error.endsSession) {
                    isLive = false
                    endedReason = error.message
                    player.listen(false)
                    player.follow(IDLE, clock, canSkip = false, canControl = false)
                    return
                }
            } catch (_: Exception) {
                // 网络问题，稍后重连。
            }
            isLive = false
            delay(wait)
            wait = (wait * 2).coerceIn(1000, 15_000)
        }
    }

    /** 连到断开为止。 */
    private suspend fun connectOnce(onLive: () -> Unit) = coroutineScope {
        me = client.me()
        clock = client.clock()
        apply(client.room())
        player.retry()

        val messages = Channel<RoomMessage>(Channel.UNLIMITED)
        val socket = ApiClient.http.newWebSocket(client.webSocketRequest(), object : WebSocketListener() {
            override fun onMessage(webSocket: WebSocket, text: String) {
                try {
                    messages.trySend(RoomMessage.parse(text))
                } catch (error: IllegalArgumentException) {
                    messages.close(error)
                }
            }

            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                webSocket.close(1000, null)
                messages.close()
            }

            override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                messages.close()
            }

            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                messages.close()
            }
        })
        val ping = launch {
            var count = 0
            while (isActive) {
                delay(PING_INTERVAL)
                socket.send("""{"type":"ping"}""")
                // 大约每五分钟校一次时钟。
                if (++count % 12 == 0) {
                    runCatching { client.clock() }.onSuccess {
                        clock = it
                        room?.let(::apply)
                    }
                }
            }
        }
        try {
            for (message in messages) {
                lastMessage = SystemClock.elapsedRealtime()
                when (message) {
                    is RoomMessage.Snapshot -> {
                        isLive = true
                        onLive()
                        apply(message.room)
                    }
                    RoomMessage.Changed -> socket.send("""{"type":"sync"}""")
                    RoomMessage.Refused -> break
                    RoomMessage.Other -> {}
                }
            }
        } finally {
            ping.cancel()
            socket.cancel()
        }
    }

    private fun apply(room: Room) {
        val isFirst = this.room == null
        this.room = room
        player.follow(room.playback, clock, canSkip, canControl)
        refreshFavorites()
        if (isFirst) scope.launch { loadPlaylists() }
    }

    private companion object {
        const val PING_INTERVAL = 25_000L
        val IDLE = Playback(status = Playback.Status.Idle)
    }
}
