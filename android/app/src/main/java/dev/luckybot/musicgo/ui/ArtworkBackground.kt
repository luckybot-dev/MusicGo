package dev.luckybot.musicgo.ui

import android.graphics.Bitmap
import androidx.compose.animation.Crossfade
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.core.graphics.createBitmap
import androidx.core.graphics.get
import androidx.core.graphics.scale
import androidx.core.graphics.set
import coil3.SingletonImageLoader
import coil3.request.ImageRequest
import coil3.request.allowHardware
import coil3.size.Scale
import coil3.toBitmap
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/** 封面颜色铺成的背景，缓慢流动。 */
@Composable
fun ArtworkBackground(cover: String?, modifier: Modifier = Modifier) {
    val context = LocalContext.current
    var colors by remember { mutableStateOf(fallback) }
    LaunchedEffect(cover) {
        val request = ImageRequest.Builder(context).data(cover).size(60).scale(Scale.FILL).allowHardware(false).build()
        val bitmap = cover?.let { SingletonImageLoader.get(context).execute(request).image?.toBitmap() }
        colors = if (bitmap == null) fallback else withContext(Dispatchers.Default) { blend(bitmap) }
    }
    val drift by rememberInfiniteTransition("背景").animateFloat(
        -1f, 1f, infiniteRepeatable(tween(12_000, easing = LinearEasing), RepeatMode.Reverse), "流动",
    )
    Crossfade(colors, modifier.fillMaxSize().clipToBounds(), tween(600), "换封面") {
        Image(
            it, null,
            Modifier.fillMaxSize().graphicsLayer {
                scaleX = 1.5f
                scaleY = 1.5f
                translationX = size.width * 0.2f * drift
                translationY = size.height * -0.15f * drift
            },
            contentScale = ContentScale.FillBounds,
            filterQuality = FilterQuality.High,
        )
    }
}

private val fallback = grid { x, y ->
    floatArrayOf(0.17f + x * 0.03f, 0.17f + y * 0.02f, 0.30f + y * 0.06f)
}

/** 按九宫格取平均色，更鲜艳一些，再压暗，保证白字看得清。 */
private fun blend(cover: Bitmap): ImageBitmap {
    val small = cover.scale(30, 30)
    return grid { x, y ->
        val sum = FloatArray(3)
        for (dy in 0 until 10) for (dx in 0 until 10) {
            val pixel = small[x * 10 + dx, y * 10 + dy]
            for (channel in 0..2) sum[channel] += (pixel shr (16 - channel * 8) and 0xFF) / 25_500f
        }
        val gray = 0.21f * sum[0] + 0.72f * sum[1] + 0.07f * sum[2]
        FloatArray(3) { (gray + (sum[it] - gray) * 1.3f).coerceIn(0f, 1f) * 0.6f }
    }
}

/** 3×3 的颜色分几次放大，过渡才平滑。 */
private fun grid(color: (x: Int, y: Int) -> FloatArray): ImageBitmap {
    val bitmap = createBitmap(3, 3)
    for (y in 0..2) for (x in 0..2) {
        val (r, g, b) = color(x, y)
        bitmap[x, y] = android.graphics.Color.rgb((r * 255).toInt(), (g * 255).toInt(), (b * 255).toInt())
    }
    return bitmap.scale(6, 6).scale(12, 12).scale(24, 24).scale(96, 96).asImageBitmap()
}
