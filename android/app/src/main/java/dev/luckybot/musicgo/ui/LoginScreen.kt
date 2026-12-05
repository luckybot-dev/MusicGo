package dev.luckybot.musicgo.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import dev.luckybot.musicgo.api.EntryLink
import dev.luckybot.musicgo.api.userMessage
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

@Composable
fun LoginScreen(onLogin: (EntryLink) -> Unit) {
    val scope = rememberCoroutineScope()
    var text by remember { mutableStateOf("") }
    var problem by remember { mutableStateOf<String?>(null) }
    var isChecking by remember { mutableStateOf(false) }

    fun login() {
        if (isChecking || text.isBlank()) return
        isChecking = true
        problem = null
        scope.launch {
            try {
                onLogin(EntryLink.parse(text).enter())
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                problem = error.userMessage
            } finally {
                isChecking = false
            }
        }
    }

    Surface(Modifier.fillMaxSize()) {
        Column(
            Modifier.safeDrawingPadding().imePadding().padding(24.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp, Alignment.CenterVertically),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Text("MusicGo", style = MaterialTheme.typography.headlineLarge)
            OutlinedTextField(
                value = text,
                onValueChange = {
                    text = it
                    problem = null
                },
                modifier = Modifier.widthIn(max = 480.dp).fillMaxWidth().testTag("entry-link"),
                label = { Text("进入链接") },
                placeholder = { Text("https://…/rooms/…#token=…", maxLines = 1) },
                supportingText = {
                    Text(problem ?: "粘贴 MusicGo 房间的完整链接。链接里有你的登录凭据，不要发给别人。")
                },
                isError = problem != null,
                singleLine = true,
                keyboardOptions = KeyboardOptions(
                    autoCorrectEnabled = false, keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go,
                ),
                keyboardActions = KeyboardActions(onGo = { login() }),
            )
            Button(::login, Modifier.testTag("enter-room"), enabled = text.isNotBlank() && !isChecking) {
                if (isChecking) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp) else Text("进入房间")
            }
        }
    }
}
