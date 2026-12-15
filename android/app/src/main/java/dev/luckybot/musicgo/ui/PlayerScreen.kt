package dev.luckybot.musicgo.ui

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.basicMarquee
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.SliderState
import androidx.compose.material3.Text
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableDoubleStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.scale
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.view.WindowCompat
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.runtime.DisposableEffect
import dev.luckybot.musicgo.R
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.Playback
import dev.luckybot.musicgo.api.QueueEntry
import dev.luckybot.musicgo.api.Room
import dev.luckybot.musicgo.api.Votes
import dev.luckybot.musicgo.api.formatTime
import kotlinx.coroutines.delay

private enum class Panel { Artwork, Lyrics, Queue }

/** 完整的播放页：封面、歌词或队列，下面是控制。 */
@Composable
fun PlayerScreen(session: RoomSession, onBack: () -> Unit, onFindAnother: () -> Unit) {
    val room = session.room ?: return
    // 退出动画期间歌可能已经没了，留着最后一首。
    var last by remember { mutableStateOf(room.playback.entry) }
    LaunchedEffect(room.playback.entry) { room.playback.entry?.let { last = it } }
    val entry = room.playback.entry ?: last ?: return
    var panel by rememberSaveable { mutableStateOf(Panel.Artwork) }
    val lyrics = remember(session) { LyricsModel(session) }
    LaunchedEffect(entry.id) { lyrics.load(entry) }
    LightSystemBarIcons()

    MaterialTheme(darkColorScheme(primary = Color.White, onSurface = Color.White, surfaceVariant = Color(0x33FFFFFF))) {
        CompositionLocalProvider(LocalContentColor provides Color.White) {
            Box(Modifier.fillMaxSize()) {
                ArtworkBackground(entry.track.cover)
                BoxWithConstraints(Modifier.fillMaxSize().safeDrawingPadding(), Alignment.TopCenter) {
                    if (maxWidth > maxHeight && maxWidth >= 600.dp) {
                        // 横屏和平板：左边播放，右边歌词或队列。手机横屏时左边放不下封面和视频。
                        val isShort = maxHeight < 480.dp
                        val isVideo = entry.track.youTubeId != null
                        Row(Modifier.padding(horizontal = 24.dp), Arrangement.spacedBy(32.dp)) {
                            Column(Modifier.weight(1f), horizontalAlignment = Alignment.CenterHorizontally) {
                                CloseButton(onBack)
                                if (!isShort) Media(session, room, entry, onFindAnother, Modifier.weight(1f))
                                Controls(session, room, entry, panel, showsCover = isShort && !isVideo) { panel = it }
                            }
                            Column(Modifier.weight(1f).fillMaxHeight()) {
                                val showsVideo = isShort && isVideo
                                if (showsVideo) Media(session, room, entry, onFindAnother, Modifier)
                                if (!showsVideo || panel != Panel.Artwork) {
                                    Side(session, room, entry, panel, lyrics, Modifier.weight(1f).fillMaxWidth())
                                }
                            }
                        }
                    } else {
                        Column(
                            Modifier.widthIn(max = 560.dp).padding(horizontal = 24.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                        ) {
                            CloseButton(onBack)
                            val isVideo = entry.track.youTubeId != null
                            // 视频必须看得见，所以看歌词和队列时也留在上面。
                            if (isVideo || panel == Panel.Artwork) {
                                Media(session, room, entry, onFindAnother, if (panel == Panel.Artwork) Modifier.weight(1f) else Modifier)
                            }
                            if (panel != Panel.Artwork) Side(session, room, entry, panel, lyrics, Modifier.weight(1f).fillMaxWidth())
                            Controls(session, room, entry, panel, showsCover = panel != Panel.Artwork && !isVideo) { panel = it }
                        }
                    }
                }
            }
        }
    }
}

/** 播放页总是深色背景，状态栏要用浅色图标。 */
@Composable
private fun LightSystemBarIcons() {
    val window = LocalActivity.current?.window ?: return
    val view = LocalView.current
    val isDark = isSystemInDarkTheme()
    // 旋转屏幕后系统会改回去，要重新设置。
    val configuration = LocalConfiguration.current
    DisposableEffect(isDark, configuration) {
        val bars = WindowCompat.getInsetsController(window, view)
        bars.isAppearanceLightStatusBars = false
        bars.isAppearanceLightNavigationBars = false
        onDispose {
            bars.isAppearanceLightStatusBars = !isDark
            bars.isAppearanceLightNavigationBars = !isDark
        }
    }
}

@Composable
private fun CloseButton(onClick: () -> Unit) {
    IconButton(R.drawable.ic_keyboard_arrow_down, "收起", Modifier.testTag("close-player"), size = 32.dp, onClick = onClick)
}

@Composable
private fun Media(session: RoomSession, room: Room, entry: QueueEntry, onFindAnother: () -> Unit, modifier: Modifier) {
    val videoId = entry.track.youTubeId
    Box(modifier.fillMaxWidth().padding(vertical = 12.dp), Alignment.Center) {
        if (videoId != null) {
            YouTubeView(session, entry, videoId, onFindAnother)
        } else {
            // 暂停时封面缩小。
            val scale by animateFloatAsState(if (room.playback.status == Playback.Status.Playing) 1f else 0.8f, label = "封面")
            Cover(entry.track.cover, Modifier.aspectRatio(1f, matchHeightConstraintsFirst = true).scale(scale), corner = 12.dp)
        }
    }
}

@Composable
private fun Side(session: RoomSession, room: Room, entry: QueueEntry, panel: Panel, lyrics: LyricsModel, modifier: Modifier) {
    if (panel == Panel.Queue) {
        QueueList(session, room, modifier) {
            Text("待播 ${room.queue.size} 首", Modifier.padding(16.dp, 8.dp), style = MaterialTheme.typography.titleMedium)
        }
    } else {
        LyricsPanel(session, lyrics, entry, modifier)
    }
}

@Composable
private fun ColumnScope.Controls(
    session: RoomSession, room: Room, entry: QueueEntry, panel: Panel, showsCover: Boolean, onPanel: (Panel) -> Unit,
) {
    Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(4.dp), Alignment.CenterVertically) {
        if (showsCover) Cover(entry.track.cover, Modifier.padding(end = 8.dp).size(52.dp))
        Column(Modifier.weight(1f)) {
            Text(
                entry.track.title, Modifier.basicMarquee().testTag("now-playing-title"), maxLines = 1,
                style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold,
            )
            Text(
                "${entry.track.artist} · ${room.requester(entry.requestedBy, entry.onBehalfOf)}",
                color = FadedWhite, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
        val requester = room.requesterName(entry.requestedBy, entry.onBehalfOf)
        FavoriteButton(session, entry.track, entry.id, requester)
        TrackMenu(session, entry.track, entry.id, requester, showsFavorite = false)
    }
    Progress(session, room.playback)
    Row(Modifier.fillMaxWidth().height(80.dp), Arrangement.SpaceEvenly, Alignment.CenterVertically) {
        ListenButton(session, Modifier.size(56.dp))
        if (session.canControl) {
            val isPaused = room.playback.status == Playback.Status.Paused
            IconButton(
                if (isPaused) R.drawable.ic_play_arrow else R.drawable.ic_pause, if (isPaused) "继续" else "暂停",
                Modifier.size(72.dp).testTag("toggle-pause"), size = 56.dp, onClick = { session.togglePause() },
            )
        }
        if (session.canSkip) {
            IconButton(R.drawable.ic_skip_next, "切歌", Modifier.size(56.dp).testTag("skip"), size = 40.dp, onClick = session::skip)
        }
        VoteButton(session, room.votes)
    }
    Row(Modifier.fillMaxWidth().padding(bottom = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        PanelButton(Panel.Lyrics, panel, R.drawable.ic_lyrics, "歌词", "show-lyrics", onPanel)
        Text(
            when {
                !session.isLive -> "正在重新连接…"
                room.votes.count > 0 -> "切歌投票 ${room.votes.count} / ${room.votes.threshold}"
                else -> session.player.state.text
            },
            Modifier.weight(1f).testTag("player-state"),
            color = FadedWhite, style = MaterialTheme.typography.bodySmall, textAlign = TextAlign.Center,
        )
        PanelButton(Panel.Queue, panel, R.drawable.ic_queue_music, "待播", "show-queue", onPanel)
    }
}

/** 举手投票切歌，谁都能投。外圈按票数填满，自己投过后手变成实心。 */
@Composable
private fun VoteButton(session: RoomSession, votes: Votes) {
    val hasVoted = session.hasVoted
    val share by animateFloatAsState(votes.count.toFloat() / maxOf(1, votes.threshold), label = "切歌投票")
    Box(Modifier.size(56.dp), Alignment.Center) {
        if (votes.count > 0) {
            CircularProgressIndicator(
                progress = { share.coerceIn(0f, 1f) }, Modifier.fillMaxSize(),
                color = Color.White, strokeWidth = 2.dp, trackColor = Color.White.copy(alpha = 0.2f), gapSize = 0.dp,
            )
        }
        IconButton(
            if (hasVoted) R.drawable.ic_back_hand_fill else R.drawable.ic_back_hand,
            if (hasVoted) "已投票切歌" else "投票切歌",
            Modifier
                .size(48.dp)
                .semantics { stateDescription = "${votes.count} / ${votes.threshold} 票" }
                .testTag("vote-skip"),
            size = 28.dp,
            onClick = session::voteSkip,
        )
    }
}

@Composable
private fun PanelButton(target: Panel, current: Panel, icon: Int, label: String, tag: String, onPanel: (Panel) -> Unit) {
    val isSelected = target == current
    IconButton(
        icon, label,
        Modifier
            .background(if (isSelected) Color.White.copy(alpha = 0.25f) else Color.Transparent, CircleShape)
            .semantics { selected = isSelected }
            .testTag(tag),
    ) { onPanel(if (isSelected) Panel.Artwork else target) }
}

/** 进度条。松手后才跳转；没有权限或时长未知时只能看。 */
@Composable
private fun Progress(session: RoomSession, playback: Playback) {
    var position by remember { mutableDoubleStateOf(session.position) }
    var dragged by remember { mutableStateOf<Float?>(null) }
    LaunchedEffect(playback) {
        while (true) {
            position = session.position
            delay(500)
        }
    }
    val duration = playback.durationSec
    val shown = dragged?.toDouble() ?: position
    Column(Modifier.padding(top = 12.dp)) {
        val state = remember(duration) { SliderState(trackRange = 0f..maxOf(1f, duration?.toFloat() ?: 1f)) }
        state.value = if (duration == null) 0f else shown.toFloat()
        Slider(
            state = state,
            onValueChange = { dragged = it },
            modifier = Modifier.semantics {
                contentDescription = "播放进度"
                stateDescription = "${formatTime(shown)}，共 ${formatTime(duration)}"
            },
            enabled = session.canControl && duration != null,
            onValueChangeFinished = {
                dragged?.let {
                    position = it.toDouble()
                    session.seek(it.toDouble())
                }
                dragged = null
            },
            colors = SliderDefaults.colors(
                thumbColor = Color.White,
                activeTrackColor = Color.White,
                inactiveTrackColor = Color.White.copy(alpha = 0.25f),
                disabledThumbColor = Color.White,
                disabledActiveTrackColor = Color.White,
                disabledInactiveTrackColor = Color.White.copy(alpha = 0.25f),
            ),
        )
        Row(Modifier.fillMaxWidth(), Arrangement.SpaceBetween) {
            val style = MaterialTheme.typography.labelMedium
            Text(formatTime(shown), color = FadedWhite, style = style)
            Text(duration?.let { "-" + formatTime(maxOf(0.0, it - shown)) } ?: formatTime(null), color = FadedWhite, style = style)
        }
    }
}
