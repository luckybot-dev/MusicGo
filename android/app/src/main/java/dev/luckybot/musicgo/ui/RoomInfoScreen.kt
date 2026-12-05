package dev.luckybot.musicgo.ui

import android.content.ClipData
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import dev.luckybot.musicgo.R
import dev.luckybot.musicgo.RoomSession
import dev.luckybot.musicgo.api.Member
import dev.luckybot.musicgo.api.Role
import dev.luckybot.musicgo.api.RoomSettings
import dev.luckybot.musicgo.api.UserKind
import kotlin.math.roundToInt
import kotlinx.coroutines.launch

private class Confirmation(val title: String, val message: String, val action: String, val onConfirm: () -> Unit)

/** 房间信息：投票、邀请、成员。能做什么由服务端的权限决定。 */
@Composable
fun RoomInfoScreen(session: RoomSession, onBack: () -> Unit, onSettings: () -> Unit, onHistory: () -> Unit, onLeave: () -> Unit) {
    val room = session.room ?: return
    val clipboard = LocalClipboard.current
    val browser = LocalUriHandler.current
    val scope = rememberCoroutineScope()
    var confirmation by remember { mutableStateOf<Confirmation?>(null) }

    Page(room.name, onBack) { padding ->
        LazyColumn(contentPadding = padding) {
            item {
                Section("切歌投票")
                Item("当前这首", "${room.votes.count} / ${room.votes.threshold} 票")
                if (room.votes.voters.isNotEmpty()) Item("已投票", room.votes.voters.joinToString("、", transform = room::memberName))
            }
            room.inviteCode?.let { code ->
                item {
                    Section("邀请")
                    Item("邀请码", code) {
                        IconButton(R.drawable.ic_content_copy, "复制邀请码") {
                            scope.launch { clipboard.setClipEntry(ClipEntry(ClipData.newPlainText("邀请码", code))) }
                        }
                        if (session.isOwner) {
                            IconButton(R.drawable.ic_refresh, "重置邀请码") {
                                confirmation = Confirmation("重置邀请码？", "原来的邀请码会失效。", "重置") {
                                    session.perform { resetInvite() }
                                }
                            }
                        }
                    }
                    Item("房间号", room.id)
                }
            }
            item { Section("成员（在线 ${room.online.size} / ${room.members.size}）") }
            items(room.members, key = { it.userId }) { member ->
                val role = when (member.role) {
                    Role.Owner -> "房主"
                    Role.Admin -> "管理员"
                    Role.Member -> "成员"
                }
                Item(
                    member.name + if (member.userId == session.me?.id) "（我）" else "",
                    listOfNotNull(
                        role, "AI".takeIf { member.kind == UserKind.Agent },
                        if (member.userId in room.online) "在听" else "离线",
                    ).joinToString(" · "),
                ) {
                    if (session.isOwner && member.role != Role.Owner) {
                        MemberMenu(session, member) { confirmation = it }
                    }
                }
            }
            item {
                HorizontalDivider(Modifier.padding(vertical = 8.dp))
                Item("房间设置", modifier = Modifier.clickable(onClick = onSettings).testTag("open-settings"))
                Item("最近播放", modifier = Modifier.clickable(onClick = onHistory).testTag("open-history"))
                Item("源码 · AGPL-3.0", modifier = Modifier.clickable {
                    browser.openUri(room.sourceUrl?.ifEmpty { null } ?: "https://github.com/luckybot-dev/MusicGo")
                })
                Item("退出房间", modifier = Modifier.clickable {
                    confirmation = Confirmation("退出房间？", "只清除本机的登录，再进来要重新粘贴进入链接。", "退出", onLeave)
                })
            }
        }
    }

    confirmation?.let { item ->
        AlertDialog(
            onDismissRequest = { confirmation = null },
            title = { Text(item.title) },
            text = { Text(item.message) },
            confirmButton = {
                TextButton({
                    confirmation = null
                    item.onConfirm()
                }) { Text(item.action) }
            },
            dismissButton = { TextButton({ confirmation = null }) { Text("取消") } },
        )
    }
}

@Composable
private fun MemberMenu(session: RoomSession, member: Member, onConfirm: (Confirmation) -> Unit) {
    var isOpen by remember { mutableStateOf(false) }
    val isAdmin = member.role == Role.Admin
    fun choose(action: () -> Unit) {
        isOpen = false
        action()
    }
    Box {
        IconButton(R.drawable.ic_more_vert, "管理${member.name}") { isOpen = true }
        DropdownMenu(isOpen, { isOpen = false }) {
            DropdownMenuItem({ Text(if (isAdmin) "取消管理员" else "设为管理员") }, {
                choose { session.perform { setRole(member.userId, if (isAdmin) Role.Member else Role.Admin) } }
            })
            DropdownMenuItem({ Text("转让房主") }, {
                choose {
                    onConfirm(Confirmation("把房主转让给${member.name}？", "你会变成管理员，自己不能撤销。", "转让") {
                        session.perform { transferOwner(member.userId) }
                    })
                }
            })
            DropdownMenuItem({ Text("移出房间") }, {
                choose {
                    onConfirm(Confirmation("把${member.name}移出房间？", "TA 点的待播歌曲也会一起移除。", "移出") {
                        session.perform { kick(member.userId) }
                    })
                }
            })
        }
    }
}

@Composable
fun RoomSettingsScreen(session: RoomSession, onBack: () -> Unit) {
    val room = remember { session.room } ?: return
    val scope = rememberCoroutineScope()
    val canEdit = session.isOwner
    var name by remember { mutableStateOf(room.name) }
    var settings by remember { mutableStateOf(room.settings) }
    var isSaving by remember { mutableStateOf(false) }
    val isChanged = name.trim() != room.name || settings != room.settings

    Page("房间设置", onBack, actions = {
        if (canEdit) {
            TextButton(
                {
                    isSaving = true
                    scope.launch {
                        val saved = session.attempt { update(name.trim(), settings) }
                        isSaving = false
                        if (saved) onBack()
                    }
                },
                Modifier.testTag("save-settings"),
                enabled = isChanged && name.isNotBlank() && !isSaving,
            ) { Text("保存") }
        }
    }) { padding ->
        val isEnabled = canEdit && !isSaving
        Column(Modifier.padding(padding).imePadding().verticalScroll(rememberScrollState())) {
            if (!canEdit) {
                Text("只有房主能修改。", Modifier.padding(16.dp, 4.dp), color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            OutlinedTextField(
                name, { name = it }, Modifier.fillMaxWidth().padding(16.dp, 8.dp).testTag("room-name"),
                enabled = isEnabled, label = { Text("房间名称") }, singleLine = true,
            )
            Section("播放顺序")
            Row(Modifier.padding(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                for ((mode, label) in listOf(RoomSettings.OrderMode.Fair to "轮流播放", RoomSettings.OrderMode.Fifo to "先点先播")) {
                    FilterChip(settings.orderMode == mode, { settings = settings.copy(orderMode = mode) }, { Text(label) }, enabled = isEnabled)
                }
            }
            Text(
                "轮流播放：大家点的歌穿插着放，不会被一个人占满。", Modifier.padding(16.dp, 4.dp),
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            Section("切歌")
            Stepper("投票达到在线人数的", (settings.voteRatio * 100).roundToInt(), "%", 10..100, isEnabled, step = 5) {
                settings = settings.copy(voteRatio = it / 100.0)
            }
            Stepper("放完后再等", settings.autoAdvanceGraceSeconds, " 秒", 0..60, isEnabled) {
                settings = settings.copy(autoAdvanceGraceSeconds = it)
            }
            Section("每人最多待播")
            Stepper("成员", settings.maxPendingHuman, " 首", 1..100, isEnabled) { settings = settings.copy(maxPendingHuman = it) }
            Stepper("AI", settings.maxPendingAgent, " 首", 0..100, isEnabled) { settings = settings.copy(maxPendingAgent = it) }
        }
    }
}

@Composable
private fun Stepper(
    label: String, value: Int, unit: String, range: IntRange, enabled: Boolean, step: Int = 1, onChange: (Int) -> Unit,
) {
    Item(label, "$value$unit") {
        TextButton({ onChange((value - step).coerceIn(range)) }, enabled = enabled && value > range.first) { Text("减少") }
        TextButton({ onChange((value + step).coerceIn(range)) }, enabled = enabled && value < range.last) { Text("增加") }
    }
}

@Composable
fun HistoryScreen(session: RoomSession, onBack: () -> Unit) {
    val room = session.room ?: return
    Page("最近播放", onBack) { padding ->
        if (room.history.isEmpty()) EmptyMessage("还没有放过歌", modifier = Modifier.padding(padding))
        LazyColumn(contentPadding = padding) {
            items(room.history.take(20), key = { it.entryId }) {
                TrackRow(it.track, room.requester(it.requestedBy, it.onBehalfOf))
            }
        }
    }
}

@Composable
private fun Section(title: String) {
    Text(
        title, Modifier.padding(16.dp, 16.dp, 16.dp, 4.dp),
        style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary,
    )
}

@Composable
private fun Item(title: String, detail: String = "", modifier: Modifier = Modifier, trailing: @Composable () -> Unit = {}) {
    Row(modifier.fillMaxWidth().padding(16.dp, 10.dp, 8.dp, 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(title)
            if (detail.isNotEmpty()) {
                Text(detail, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        trailing()
    }
}
