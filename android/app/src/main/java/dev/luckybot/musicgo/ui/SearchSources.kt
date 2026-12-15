package dev.luckybot.musicgo.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.luckybot.musicgo.R
import dev.luckybot.musicgo.SearchPreferences
import dev.luckybot.musicgo.api.SearchSource

/** 外部搜歌来源：在歌曲的 ⋮ 里去这些平台搜同一首。只存在本机。 */
@Composable
fun SearchSourcesScreen(preferences: SearchPreferences, onBack: () -> Unit) {
    /** 正在编辑的来源；新加的是 null。 */
    var editing by remember { mutableStateOf<SearchSource?>(null) }
    var isAdding by remember { mutableStateOf(false) }
    var isConfirmingReset by remember { mutableStateOf(false) }
    val sources = preferences.sources

    fun swap(from: Int, to: Int) {
        preferences.update(sources.toMutableList().apply { add(to, removeAt(from)) })
    }

    Page("外部搜歌来源", onBack, actions = {
        IconButton(R.drawable.ic_add, "添加来源", Modifier.testTag("add-search-source")) { isAdding = true }
    }) { padding ->
        LazyColumn(contentPadding = padding) {
            item {
                Text(
                    "点选设为默认，默认的排在菜单最前面。网址里用 %s 代表歌名。", Modifier.padding(16.dp, 8.dp),
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            itemsIndexed(sources, key = { _, it -> it.id }) { index, source ->
                Row(
                    Modifier.fillMaxWidth().clickable { preferences.prefer(source.id) }.padding(4.dp, 4.dp, 4.dp, 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    RadioButton(source.id == preferences.preferredId, { preferences.prefer(source.id) })
                    Column(Modifier.weight(1f)) {
                        Text(source.name)
                        Text(
                            source.urlTemplate, maxLines = 1, overflow = TextOverflow.Ellipsis,
                            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                    IconButton(R.drawable.ic_arrow_upward, "上移 ${source.name}", enabled = index > 0, size = 20.dp) {
                        swap(index, index - 1)
                    }
                    IconButton(R.drawable.ic_arrow_downward, "下移 ${source.name}", enabled = index < sources.lastIndex, size = 20.dp) {
                        swap(index, index + 1)
                    }
                    IconButton(R.drawable.ic_edit, "编辑 ${source.name}", size = 20.dp) { editing = source }
                    IconButton(R.drawable.ic_delete, "删除 ${source.name}", enabled = sources.size > 1, size = 20.dp) {
                        preferences.update(sources - source)
                    }
                }
            }
            item {
                TextButton({ isConfirmingReset = true }, Modifier.padding(8.dp)) { Text("恢复默认的 5 个平台") }
            }
        }
    }

    if (isAdding || editing != null) {
        val original = editing
        SourceDialog(original, {
            isAdding = false
            editing = null
        }) { name, template ->
            isAdding = false
            editing = null
            if (original != null) {
                preferences.update(sources.map { if (it.id == original.id) it.copy(name = name, urlTemplate = template) else it })
            } else {
                preferences.update(sources + SearchSource(SearchSource.newId(sources), name, template))
            }
        }
    }
    if (isConfirmingReset) {
        AlertDialog(
            onDismissRequest = { isConfirmingReset = false },
            title = { Text("恢复默认的 5 个平台？") },
            text = { Text("自己加的来源会被删掉。") },
            confirmButton = {
                TextButton({
                    isConfirmingReset = false
                    preferences.reset()
                }) { Text("恢复默认") }
            },
            dismissButton = { TextButton({ isConfirmingReset = false }) { Text("取消") } },
        )
    }
}

@Composable
private fun SourceDialog(original: SearchSource?, onDismiss: () -> Unit, onSave: (name: String, template: String) -> Unit) {
    var name by remember { mutableStateOf(original?.name.orEmpty()) }
    var template by remember { mutableStateOf(original?.urlTemplate.orEmpty()) }
    var problem by remember { mutableStateOf<String?>(null) }
    val example = template.trim().takeIf { SearchSource.problem(it) == null }
        ?.let { SearchSource("", "", it).url("周杰伦 晴天") }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (original == null) "添加来源" else "编辑来源") },
        text = {
            Column {
                OutlinedTextField(
                    name, {
                        name = it
                        problem = null
                    },
                    Modifier.fillMaxWidth().testTag("source-name"), label = { Text("名称") },
                    placeholder = { Text("如：酷狗音乐 / Bandcamp") }, singleLine = true,
                )
                OutlinedTextField(
                    template, {
                        template = it
                        problem = null
                    },
                    Modifier.fillMaxWidth().padding(top = 8.dp).testTag("source-template"), label = { Text("搜索网址") },
                    placeholder = { Text("https://example.com/search?q=%s") },
                    isError = problem != null,
                    supportingText = {
                        Text(problem ?: example?.let { "示例：$it" } ?: "在平台上随便搜一首歌，把地址栏里的歌名换成 %s。")
                    },
                )
            }
        },
        confirmButton = {
            TextButton({
                val trimmedName = name.trim()
                val trimmedTemplate = template.trim()
                problem = if (trimmedName.isEmpty()) "请输入搜索来源名称（例如：酷狗音乐）" else SearchSource.problem(trimmedTemplate)
                if (problem == null) onSave(trimmedName.take(SearchSource.MAX_NAME_LENGTH), trimmedTemplate)
            }, Modifier.testTag("save-source")) { Text(if (original == null) "添加" else "保存") }
        },
        dismissButton = { TextButton(onDismiss) { Text("取消") } },
    )
}
