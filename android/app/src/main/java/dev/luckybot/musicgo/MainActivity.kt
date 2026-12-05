package dev.luckybot.musicgo

import android.content.ComponentName
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.key
import androidx.lifecycle.compose.LifecycleStartEffect
import androidx.media3.session.MediaController
import androidx.media3.session.SessionToken
import dev.luckybot.musicgo.player.PlaybackService
import dev.luckybot.musicgo.ui.LoginScreen
import dev.luckybot.musicgo.ui.MusicGoTheme
import dev.luckybot.musicgo.ui.RoomNavigation

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        val app = application as MusicGoApp
        setContent {
            MusicGoTheme {
                val session = app.session
                if (session == null) {
                    LoginScreen(onLogin = app::login)
                } else {
                    key(session) {
                        LifecycleStartEffect(session) {
                            session.player.isVisible = true
                            session.wake()
                            // 连着控制器，播放服务才会启动；开始出声后它自己转入前台。
                            val token = SessionToken(this@MainActivity, ComponentName(this@MainActivity, PlaybackService::class.java))
                            val controller = MediaController.Builder(this@MainActivity, token).buildAsync()
                            onStopOrDispose {
                                session.player.isVisible = false
                                MediaController.releaseFuture(controller)
                            }
                        }
                        RoomNavigation(session, onLeave = app::logout)
                    }
                }
            }
        }
    }
}
