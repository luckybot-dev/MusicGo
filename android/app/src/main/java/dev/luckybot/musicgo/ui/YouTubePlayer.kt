package dev.luckybot.musicgo.ui

import android.annotation.SuppressLint
import android.content.Context
import android.webkit.JavascriptInterface
import android.webkit.WebView
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.compose.LifecycleStartEffect
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.Playback
import dev.luckybot.musicgo.api.QueueEntry
import kotlinx.coroutines.delay
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** YouTube 官方的内嵌播放器。按 YouTube 的规定，视频必须看得见，也不能在后台播放。 */
@SuppressLint("SetJavaScriptEnabled")
private class YouTubePlayer(context: Context, private val server: String) {
    /** YouTube 给的错误码；-1 表示播放器加载不出来。 */
    var error by mutableStateOf<Int?>(null)
    var onEnded: () -> Unit = {}

    val view = WebView(context).apply {
        settings.javaScriptEnabled = true
        settings.domStorageEnabled = true
        settings.mediaPlaybackRequiresUserGesture = false
        setBackgroundColor(android.graphics.Color.BLACK)
        addJavascriptInterface(Receiver(), "MusicGo")
    }

    init {
        reload()
    }

    fun reload() {
        error = null
        // YouTube 要知道是哪个网站在内嵌，所以用房间服务器的地址。
        view.loadDataWithBaseURL("$server/", PAGE, "text/html", "utf-8", null)
    }

    fun synchronize(videoId: String, position: Double, isPlaying: Boolean, isMuted: Boolean) {
        val wanted = buildJsonObject {
            put("id", videoId)
            put("at", position)
            put("playing", isPlaying)
            put("muted", isMuted)
        }
        view.evaluateJavascript("window.sync && sync($wanted)", null)
    }

    /** 网页在别的线程上调用。 */
    private inner class Receiver {
        @JavascriptInterface
        fun state(code: Int) {
            view.post {
                if (code == 0) onEnded()
                if (code == 1) error = null
            }
        }

        @JavascriptInterface
        fun error(code: Int) {
            view.post { error = code }
        }
    }

    private companion object {
        const val PAGE = """<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1">
<style>html,body,#p{margin:0;width:100%;height:100%;background:#000;overflow:hidden}</style>
<div id="p"></div>
<script>
let want, player, ready = false, failed = false, current, seekAt = 0
function sync(w) {
  want = w
  if (!player) { if (window.YT && YT.Player) create() } else if (ready) apply()
}
function onYouTubeIframeAPIReady() { if (want && !player) create() }
function create() {
  current = want.id
  player = new YT.Player('p', {
    width: '100%', height: '100%', videoId: want.id,
    playerVars: { playsinline: 1, rel: 0, start: Math.floor(want.at), origin: location.origin },
    events: {
      onReady: () => { ready = true; apply() },
      onStateChange: (e) => MusicGo.state(e.data),
      onError: (e) => { failed = true; MusicGo.error(e.data) },
    },
  })
}
function apply() {
  if (current !== want.id) {
    current = want.id; failed = false; seekAt = Date.now()
    if (want.playing) player.loadVideoById(want.id, want.at)
    else player.cueVideoById(want.id, want.at)
    return
  }
  if (failed) return
  if (want.muted) player.mute(); else player.unMute()
  const state = player.getPlayerState()
  if (state === 0 && want.at > player.getDuration() - 2) return
  if (!want.playing) { if (state === 1 || state === 3) player.pauseVideo(); return }
  if (state !== 1 && state !== 3) player.playVideo()
  if (Math.abs(player.getCurrentTime() - want.at) > 2 && Date.now() - seekAt > 2500) {
    seekAt = Date.now(); player.seekTo(want.at, true)
  }
}
setTimeout(() => { if (!ready) MusicGo.error(-1) }, 12000)
</script>
<script src="https://www.youtube.com/iframe_api"></script>"""
    }
}

/** 播放页里的视频，以及放不了时的处理办法。 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun YouTubeView(session: RoomSession, entry: QueueEntry, videoId: String, onFindAnother: () -> Unit) {
    val context = LocalContext.current
    val browser = LocalUriHandler.current
    val player = remember { YouTubePlayer(context, session.client.link.server) }
    /** 还有几秒没人处理就自动投票切歌；0 表示不计时。 */
    var countdown by remember { mutableIntStateOf(0) }
    val playback = session.room?.playback
    val isListening = session.player.isListening

    DisposableEffect(player) { onDispose { player.view.destroy() } }
    LifecycleStartEffect(player) {
        player.view.onResume()
        onStopOrDispose { player.view.onPause() }
    }
    LaunchedEffect(entry.id) { player.error = null }
    LaunchedEffect(entry.id, playback, isListening) {
        player.onEnded = {
            // 已知时长的歌由服务端切换。
            if (session.room?.playback?.let { it.entry?.id == entry.id && it.durationSec == null } == true) {
                session.perform { reportCompleted(entry.id) }
            }
        }
        while (true) {
            player.synchronize(videoId, session.position, playback?.status == Playback.Status.Playing, !isListening)
            delay(1000)
        }
    }
    LaunchedEffect(entry.id, player.error) {
        countdown = 0
        when (player.error) {
            2, 100 -> session.reportUnplayable(entry.id)
            // 多半是要登录，或不让站外播放；给两分钟处理。
            101, 150, 153 -> {
                countdown = 120
                while (countdown > 0) {
                    delay(1000)
                    if (--countdown == 0) session.reportUnplayable(entry.id)
                }
            }
        }
    }

    Column(Modifier.fillMaxWidth(), Arrangement.spacedBy(8.dp), Alignment.CenterHorizontally) {
        AndroidView({ player.view }, Modifier.fillMaxWidth().aspectRatio(16f / 9).clip(RoundedCornerShape(12.dp)))
        val error = player.error ?: return@Column
        val isReported = entry.id in session.reported
        Text(
            when (error) {
                -1 -> "YouTube 播放器加载不出来，请检查网络"
                2 -> "这个视频的地址无效"
                100 -> "这个视频已被删除或设为私密"
                101, 150, 153 -> "YouTube 不让在这里播放这个视频（错误码 $error）"
                else -> "YouTube 播放器出错了（错误码 $error）"
            },
            textAlign = TextAlign.Center,
        )
        if (isReported || countdown > 0) {
            Text(
                if (isReported) "已投票切歌" else "$countdown 秒后自动投票切歌",
                color = FadedWhite, style = MaterialTheme.typography.bodySmall,
            )
        }
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally)) {
            OutlinedButton(player::reload) { Text("重试") }
            OutlinedButton(onFindAnother) { Text("换个版本") }
            if (entry.track.url.isNotEmpty()) {
                OutlinedButton({ browser.openUri(entry.track.url) }) { Text("去 YouTube 看") }
            }
            if (!isReported) OutlinedButton({ session.reportUnplayable(entry.id) }) { Text("我这里放不了，投票切歌") }
        }
    }
}
