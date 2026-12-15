package dev.luckybot.musicgo

import android.content.Intent
import android.os.ParcelFileDescriptor
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.BySelector
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import java.util.regex.Pattern
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

/**
 * 对着真实的服务端走一遍：登录、点歌、出声、歌词、暂停、切歌、后台播放、房间设置。
 * 服务端由 ios/scripts/test-server.sh 启动，用 scripts/ui-test.sh 运行。
 */
@RunWith(AndroidJUnit4::class)
class ListenTogetherTest {
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val device = UiDevice.getInstance(instrumentation)
    private val context = instrumentation.targetContext

    @Test
    fun listenTogether() {
        val link = InstrumentationRegistry.getArguments().getString("link")
        assertNotNull("缺少参数 link", link)
        launch()

        find(id("entry-link")).text = "not a link"
        find(id("enter-room")).click()
        find(By.textContains("这不是网页链接"))
        find(id("entry-link")).text = link
        capture("1-login")
        find(id("enter-room")).click()
        find(By.text("现在没有在放歌"))

        order("first", capture = true)
        find(By.desc("正在放 first 1"))
        order("second")
        find(By.text("second 1"))
        order("third")
        find(By.text("待播 2 首"))
        capture("3-room")

        // 撤回，再拖动换顺序。
        find(By.desc("撤回 second 1")).click()
        gone(By.text("second 1"))
        order("second")
        find(By.text("second 1"))
        assertEquals(listOf("third 1", "second 1"), queue())
        val handle = find(By.desc("拖动调整 second 1 的顺序")).visibleCenter
        val target = find(By.desc("拖动调整 third 1 的顺序")).visibleCenter
        device.drag(handle.x, handle.y, target.x, target.y - 40, 60)
        waitUntil("顺序没有变") { queue() == listOf("second 1", "third 1") }

        find(id("mini-player")).click()
        find(id("now-playing-title").text("first 1"))
        find(id("player-state").text("正在本机播放"))
        capture("4-player")

        find(id("show-lyrics")).click()
        find(id("lyrics"))
        Thread.sleep(3000)
        capture("5-lyrics")
        find(id("lyrics-options")).click()
        find(By.text("歌词时间：原样"))
        find(By.text("+0.5")).click()
        find(By.text("歌词提前 0.5 秒"))
        capture("6-lyrics-options")
        device.pressBack()
        gone(By.text("歌词提前 0.5 秒"))
        find(id("show-queue")).click()
        find(By.text("待播 2 首"))
        capture("7-queue")

        find(id("toggle-pause")).click()
        find(id("player-state").text("已暂停"))
        find(id("toggle-pause")).click()
        find(id("player-state").text("正在本机播放"))
        // 房主也能举手投票；只有一个人在听，一票就切。
        find(id("skip"))
        find(id("vote-skip")).click()
        find(id("now-playing-title").text("second 1"))
        find(id("player-state").text("正在本机播放"))

        // 后台继续播放，通知里能暂停和切歌。
        device.pressHome()
        Thread.sleep(3000)
        assertTrue("后台没有继续播放", mediaSession().contains("state=PLAYING"))
        device.openNotification()
        find(By.text("second 1"))
        capture("8-notification")
        find(By.desc(Pattern.compile("(?i).*next.*|.*下一.*"))).click()
        find(By.text("third 1"))
        waitUntil("切歌后没有接着放") { mediaSession().contains("state=PLAYING") }
        device.pressBack()
        launch()
        find(id("now-playing-title").text("third 1"))
        find(id("player-state").text("正在本机播放"))
        find(id("close-player")).click()

        find(id("open-room-info")).click()
        find(By.text("邀请码"))
        capture("9-room-info")
        find(id("open-settings")).click()
        find(id("room-name")).text = "周六音乐房"
        capture("10-settings")
        find(id("save-settings")).click()
        find(By.text("周六音乐房"))
        find(id("open-history")).click()
        find(By.text("first 1"))

        // 收藏放过的歌，再把这一场存成歌单，到「我的收藏」里看。
        find(By.desc("first 1 的更多操作")).click()
        find(By.text("收藏")).click()
        find(By.text("已收藏"))
        find(id("by-session")).click()
        find(id("pick-session")).click()
        find(id("session-playlist-name")).text = "周五夜"
        capture("11-session")
        find(id("save-session-playlist")).click()
        find(By.textContains("已存为歌单「周五夜」"))
        find(id("back")).click()
        gone(id("by-session"))
        find(id("open-search-sources")).click()
        find(By.text("QQ 音乐"))
        capture("12-search-sources")
        find(id("back")).click()
        gone(By.text("QQ 音乐"))
        find(id("open-search-sources"))
        find(id("back")).click()
        find(id("open-library")).click()
        find(id("favorites")).click()
        find(By.text("first 1"))
        capture("13-favorites")
        find(id("back")).click()
        find(By.text("周五夜")).click()
        find(By.text("second 1"))
        find(By.desc("first 1 的更多操作")).click()
        find(By.text("在 Spotify 中查找"))
        capture("14-playlist")
        device.pressBack()
    }

    private fun launch() {
        val intent = context.packageManager.getLaunchIntentForPackage(context.packageName)!!
        context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        device.wait(Until.hasObject(By.pkg(context.packageName)), TIMEOUT)
    }

    private fun order(query: String, capture: Boolean = false) {
        find(id("open-search")).click()
        find(id("search-field")).text = query
        device.pressEnter()
        find(By.text("$query 1")).click()
        find(By.desc("已点"))
        if (capture) capture("2-search")
        find(id("back")).click()
        gone(id("search-field"))
    }

    private fun queue() = device.findObjects(By.desc(Pattern.compile("拖动调整 .* 的顺序")))
        .sortedBy { it.visibleCenter.y }
        .map { it.contentDescription.removePrefix("拖动调整 ").removeSuffix(" 的顺序") }

    private fun id(tag: String): BySelector = By.res(tag)

    private fun find(selector: BySelector): UiObject2 {
        var found = device.wait(Until.findObject(selector), TIMEOUT)
        if (found == null && dismissNotResponding()) found = device.wait(Until.findObject(selector), TIMEOUT)
        if (found == null) capture("failure")
        assertNotNull("找不到 $selector", found)
        return found
    }

    /** CI 的模拟器很慢，系统应用会弹「没有响应」，挡住界面。点「等待」关掉。 */
    private fun dismissNotResponding(): Boolean {
        if (!device.hasObject(By.textContains("isn't responding"))) return false
        device.findObject(By.text("Wait"))?.click()
        return device.wait(Until.gone(By.textContains("isn't responding")), TIMEOUT)
    }

    private fun gone(selector: BySelector) = assertTrue("还在 $selector", device.wait(Until.gone(selector), TIMEOUT))

    private fun waitUntil(message: String, condition: () -> Boolean) {
        val end = System.currentTimeMillis() + TIMEOUT
        while (!condition()) {
            if (System.currentTimeMillis() > end) capture("failure")
            assertTrue(message, System.currentTimeMillis() <= end)
            Thread.sleep(200)
        }
    }

    /** 系统看到的本 App 的播放状态。 */
    private fun mediaSession() = shell("dumpsys media_session").substringAfter("package=${context.packageName}", "")
        .lineSequence().take(12).joinToString("\n")

    private fun capture(name: String) {
        shell("mkdir -p $SHOTS")
        shell("screencap -p $SHOTS/$name.png")
    }

    private fun shell(command: String): String =
        ParcelFileDescriptor.AutoCloseInputStream(instrumentation.uiAutomation.executeShellCommand(command))
            .bufferedReader().use { it.readText() }

    private companion object {
        const val TIMEOUT = 15_000L
        const val SHOTS = "/sdcard/Download/musicgo-shots"
    }
}
