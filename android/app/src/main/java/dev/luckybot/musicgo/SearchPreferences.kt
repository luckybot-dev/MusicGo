package dev.luckybot.musicgo

import android.content.Context
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import dev.luckybot.musicgo.api.SearchSource

/** 去外部平台搜歌的来源和默认来源，存在本机。 */
class SearchPreferences(context: Context) {
    private val prefs = context.getSharedPreferences("external_search", Context.MODE_PRIVATE)

    var sources by mutableStateOf(SearchSource.decodeList(prefs.getString(SOURCES, null)))
        private set
    var preferredId by mutableStateOf(prefs.getString(PREFERRED, null)?.takeIf { id -> sources.any { it.id == id } } ?: sources[0].id)
        private set

    /** 默认来源排在最前面。 */
    val ordered get() = sources.filter { it.id == preferredId } + sources.filter { it.id != preferredId }

    fun prefer(id: String) {
        if (sources.none { it.id == id }) return
        preferredId = id
        prefs.edit { putString(PREFERRED, id) }
    }

    fun update(sources: List<SearchSource>) {
        if (sources.isEmpty()) return
        this.sources = sources
        prefs.edit { putString(SOURCES, SearchSource.encodeList(sources)) }
        if (sources.none { it.id == preferredId }) prefer(sources[0].id)
    }

    fun reset() {
        update(SearchSource.defaults)
        prefer(SearchSource.defaults[0].id)
    }

    private companion object {
        const val SOURCES = "sources"
        const val PREFERRED = "preferred"
    }
}
