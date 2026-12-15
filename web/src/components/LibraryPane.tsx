import { useCallback, useEffect, useState } from 'react'
import {
  Check,
  ChevronDown,
  Copy,
  Download,
  Heart,
  ListPlus,
  Pencil,
  Plus,
  Search,
  Trash2,
} from 'lucide-react'
import { formatApiErrorMessage, MusicGoApiClient } from '../lib/apiClient'
import { formatTime } from '../lib/playbackSync'
import type {
  ExportFormat,
  ExternalSearchSource,
  PlaylistItem,
  PlaylistSummary,
  Track,
} from '../types/api'
import { ExternalMusicMenu } from './ExternalMusicMenu'

interface LibraryPaneProps {
  api: MusicGoApiClient | null
  roomId: string | undefined
  refreshKey: number
  searchSources: ExternalSearchSource[]
  preferredSourceId: string
  onChangePreferredSource: (sourceId: string) => void
  onManageSources?: () => void
  onEnqueueTrack: (track: Track) => Promise<void>
  onLibraryChanged: () => void
}

function triggerFileDownload(filename: string, content: string, mimeType: string) {
  const blob = new Blob([content], { type: mimeType })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

export function LibraryPane({
  api,
  roomId,
  refreshKey,
  searchSources,
  preferredSourceId,
  onChangePreferredSource,
  onManageSources,
  onEnqueueTrack,
  onLibraryChanged,
}: LibraryPaneProps) {
  const [playlists, setPlaylists] = useState<PlaylistSummary[]>([])
  const [selectedId, setSelectedId] = useState<string>('favorites')
  const [activePlaylist, setActivePlaylist] = useState<PlaylistSummary | null>(null)
  const [items, setItems] = useState<PlaylistItem[]>([])
  const [nextCursor, setNextCursor] = useState<string>('')
  const [searchText, setSearchText] = useState<string>('')
  const [loading, setLoading] = useState<boolean>(false)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  // New playlist inline form
  const [creatingOpen, setCreatingOpen] = useState(false)
  const [newName, setNewName] = useState('')
  const [newDesc, setNewDesc] = useState('')

  // Rename inline state
  const [renaming, setRenaming] = useState(false)
  const [renameValue, setRenameValue] = useState('')
  const [exportOpen, setExportOpen] = useState(false)

  const loadPlaylists = useCallback(async () => {
    if (!api) return
    try {
      const list = await api.listPlaylists()
      setPlaylists(list)
      setSelectedId((prev) => {
        if (prev === 'favorites') {
          const fav = list.find((p) => p.kind === 'favorites')
          return fav?.id ?? 'favorites'
        }
        if (list.some((p) => p.id === prev)) {
          return prev
        }
        const fav = list.find((p) => p.kind === 'favorites')
        return fav?.id ?? 'favorites'
      })
    } catch (err) {
      setError(formatApiErrorMessage(err))
    }
  }, [api])

  const loadDetail = useCallback(
    async (playlistId: string, q: string, cursor?: string) => {
      if (!api) return
      setLoading(true)
      setError(null)
      try {
        const res = await api.getPlaylist(playlistId, { q: q.trim() || undefined, limit: 100, cursor })
        setActivePlaylist(res.playlist)
        setNextCursor(res.next_cursor ?? '')
        if (cursor) {
          setItems((prev) => [...prev, ...res.items])
        } else {
          setItems(res.items)
        }
      } catch (err) {
        setError(formatApiErrorMessage(err))
      } finally {
        setLoading(false)
      }
    },
    [api],
  )

  useEffect(() => {
    void loadPlaylists()
  }, [loadPlaylists, refreshKey])

  useEffect(() => {
    const timer = window.setTimeout(() => {
      void loadDetail(selectedId, searchText)
    }, 150)
    return () => window.clearTimeout(timer)
  }, [selectedId, searchText, refreshKey, loadDetail])

  const handleCreatePlaylist = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!api || !newName.trim()) return
    setBusyId('create')
    setError(null)
    try {
      const res = await api.createPlaylist({
        name: newName.trim(),
        description: newDesc.trim() || undefined,
      })
      setNewName('')
      setNewDesc('')
      setCreatingOpen(false)
      await loadPlaylists()
      setSelectedId(res.playlist.id)
      setNotice(`已新建歌单「${res.playlist.name}」`)
    } catch (err) {
      setError(formatApiErrorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  const handleRename = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!api || !activePlaylist || activePlaylist.kind === 'favorites' || !renameValue.trim()) return
    setBusyId('rename')
    setError(null)
    try {
      const res = await api.updatePlaylist(activePlaylist.id, { name: renameValue.trim() })
      setActivePlaylist(res.playlist)
      setRenaming(false)
      await loadPlaylists()
    } catch (err) {
      setError(formatApiErrorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  const handleDeletePlaylist = async () => {
    if (!api || !activePlaylist || activePlaylist.kind === 'favorites') return
    if (!window.confirm(`确定删除歌单「${activePlaylist.name}」吗？`)) return
    setBusyId('delete')
    setError(null)
    try {
      await api.deletePlaylist(activePlaylist.id)
      setSelectedId('favorites')
      await loadPlaylists()
      setNotice(`已删除歌单「${activePlaylist.name}」`)
    } catch (err) {
      setError(formatApiErrorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  const handleRemoveItem = async (item: PlaylistItem) => {
    if (!api || !activePlaylist) return
    setBusyId(item.id)
    setError(null)
    try {
      await api.removePlaylistItem(activePlaylist.id, item.id)
      setItems((prev) => prev.filter((it) => it.id !== item.id))
      await loadPlaylists()
      onLibraryChanged()
    } catch (err) {
      setError(formatApiErrorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  const handleEnqueueSingle = async (item: PlaylistItem) => {
    setBusyId(`enq:${item.id}`)
    setError(null)
    setNotice(null)
    try {
      await onEnqueueTrack({
        source: item.source,
        source_id: item.source_id,
        title: item.title,
        artist: item.artist,
        duration_sec: item.duration_sec,
        cover_url: item.cover_url,
        url: item.url,
        capabilities: { background_playback: true },
      })
      setNotice(`已点歌《${item.title}》`)
    } catch (err) {
      setError(err instanceof Error ? err.message : formatApiErrorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  const handleBatchEnqueue = async () => {
    if (!api || !roomId || items.length === 0) return
    setBusyId('batch-enqueue')
    setError(null)
    setNotice(null)
    try {
      const ops = items.slice(0, 50).map((it) => ({
        op: 'add' as const,
        source: it.source,
        source_id: it.source_id,
      }))
      const res = await api.enqueueBatch(roomId, ops)
      if (res.applied) {
        setNotice(`已将 ${ops.length} 首歌加入当前歌房队列`)
      }
    } catch (err) {
      setError(formatApiErrorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  const handleExport = async (format: ExportFormat, copyToClipboard = false) => {
    if (!api) return
    setBusyId(`exp:${format}`)
    setError(null)
    setNotice(null)
    try {
      const targetId = activePlaylist?.id ?? selectedId
      const res = await api.exportPlaylist(targetId, format, true)
      if (copyToClipboard && format === 'txt') {
        await navigator.clipboard.writeText(res.text)
        setNotice('已复制纯文本歌单（可用于网易云 / Soundiiz 导入）')
      } else {
        const mime =
          format === 'csv'
            ? 'text/csv;charset=utf-8'
            : format === 'json'
              ? 'application/json;charset=utf-8'
              : 'text/plain;charset=utf-8'
        triggerFileDownload(res.filename ?? `musicgo-playlist.${format}`, res.text, mime)
        setNotice(`已导出 ${format.toUpperCase()} 文件（可直接导入 Spotify 迁移工具）`)
      }
    } catch (err) {
      setError(formatApiErrorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  const isCustom = activePlaylist?.kind === 'custom'

  return (
    <div className="pane-scroll">
      <div className="section-block">
        <div className="field-row section-header-row">
          <h3 className="section-heading">我的收藏与歌单</h3>
          <button
            type="button"
            className="mini-btn"
            onClick={() => setCreatingOpen((v) => !v)}
          >
            <Plus size={13} />
            <span>新建歌单</span>
          </button>
        </div>

        {creatingOpen && (
          <form className="library-create-form" onSubmit={(e) => void handleCreatePlaylist(e)}>
            <input
              type="text"
              className="text-input"
              placeholder="歌单名称（例如：周五深夜场）"
              maxLength={60}
              value={newName}
              onChange={(e) => setNewName(e.currentTarget.value)}
            />
            <input
              type="text"
              className="text-input"
              placeholder="简介（可选）"
              maxLength={200}
              value={newDesc}
              onChange={(e) => setNewDesc(e.currentTarget.value)}
            />
            <div className="field-row">
              <button
                type="submit"
                className="primary-btn"
                disabled={!newName.trim() || busyId === 'create'}
              >
                创建
              </button>
              <button
                type="button"
                className="secondary-btn"
                onClick={() => setCreatingOpen(false)}
              >
                取消
              </button>
            </div>
          </form>
        )}

        <div className="playlist-pills" role="tablist" aria-label="歌单列表">
          {playlists.map((pl) => {
            const active = pl.id === selectedId || (selectedId === 'favorites' && pl.kind === 'favorites')
            return (
              <button
                key={pl.id}
                type="button"
                role="tab"
                aria-selected={active}
                className={`playlist-pill ${active ? 'playlist-pill--active' : ''}`}
                onClick={() => {
                  setSelectedId(pl.id)
                  setRenaming(false)
                }}
              >
                {pl.kind === 'favorites' && <Heart size={13} />}
                <span>{pl.name}</span>
                <span className="tnum playlist-pill-count">{pl.item_count}</span>
              </button>
            )
          })}
        </div>

        <div className="library-toolbar-row">
          <div className="library-search-wrap">
            <Search size={14} className="library-search-icon" />
            <input
              type="search"
              className="text-input library-search-input"
              placeholder="搜索歌名、歌手或房间..."
              value={searchText}
              onChange={(e) => setSearchText(e.currentTarget.value)}
            />
          </div>

          <div className="library-actions-row">
            <div className="export-menu">
              <button
                type="button"
                className="secondary-btn library-tool-btn"
                disabled={items.length === 0 || busyId !== null}
                aria-expanded={exportOpen}
                aria-haspopup="menu"
                onClick={() => setExportOpen((v) => !v)}
              >
                <Download size={14} />
                <span>导出</span>
                <ChevronDown size={13} />
              </button>
              {exportOpen && (
                <div className="export-popover" role="menu" aria-label="导出歌单格式">
                  <button
                    type="button"
                    role="menuitem"
                    className="ext-popover-item"
                    onClick={() => {
                      setExportOpen(false)
                      void handleExport('csv')
                    }}
                  >
                    <Download size={13} />
                    <span>导出 CSV（Spotify 迁移）</span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="ext-popover-item"
                    onClick={() => {
                      setExportOpen(false)
                      void handleExport('txt', true)
                    }}
                  >
                    <Copy size={13} />
                    <span>复制纯文本</span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="ext-popover-item"
                    onClick={() => {
                      setExportOpen(false)
                      void handleExport('json')
                    }}
                  >
                    <Download size={13} />
                    <span>导出 JSON</span>
                  </button>
                </div>
              )}
            </div>
            {roomId && items.length > 0 && (
              <button
                type="button"
                className="secondary-btn library-tool-btn"
                disabled={busyId !== null}
                onClick={() => void handleBatchEnqueue()}
                title="将当前歌单批量点入当前房间（受房间待播上限约束）"
              >
                <ListPlus size={14} />
                <span>批量点歌</span>
              </button>
            )}
            {isCustom && (
              <>
                <button
                  type="button"
                  className="icon-btn"
                  title="重命名歌单"
                  aria-label="重命名歌单"
                  onClick={() => {
                    setRenameValue(activePlaylist?.name ?? '')
                    setRenaming((v) => !v)
                  }}
                >
                  <Pencil size={15} />
                </button>
                <button
                  type="button"
                  className="icon-btn mini-btn--danger"
                  disabled={busyId !== null}
                  title="删除歌单"
                  aria-label="删除歌单"
                  onClick={() => void handleDeletePlaylist()}
                >
                  <Trash2 size={15} />
                </button>
              </>
            )}
          </div>
        </div>

        {renaming && isCustom && (
          <form className="field-row library-rename-row" onSubmit={(e) => void handleRename(e)}>
            <input
              type="text"
              className="text-input"
              maxLength={60}
              value={renameValue}
              onChange={(e) => setRenameValue(e.currentTarget.value)}
            />
            <button type="submit" className="mini-btn" disabled={!renameValue.trim() || busyId === 'rename'}>
              <Check size={13} />
              <span>保存</span>
            </button>
          </form>
        )}

        {error && (
          <div className="inline-notice" role="alert">
            <strong>提示</strong>
            <span>{error}</span>
          </div>
        )}
        {notice && (
          <div className="inline-notice inline-notice--ok" role="status">
            <strong>完成</strong>
            <span>{notice}</span>
          </div>
        )}

        {loading && items.length === 0 ? (
          <div className="list-surface">
            <div className="empty-state">加载中...</div>
          </div>
        ) : items.length === 0 ? (
          <div className="list-surface">
            <div className="empty-state">
              {searchText.trim()
                ? '没有匹配的收藏曲目。'
                : '还没有收藏歌曲，在歌房里点击任意歌曲旁的 ♡ 即可收藏到这里。'}
            </div>
          </div>
        ) : (
          <div className="list-surface">
            {items.map((item) => (
              <div key={item.id} className="list-row library-item-row">
                <div className="row-main">
                  <div className="row-title" title={item.title}>
                    {item.title}
                  </div>
                  <div className="row-sub">
                    {item.artist || '未知歌手'}
                    {item.room_name ? ` · 来自「${item.room_name}」` : ''}
                    {item.requested_by_name ? `（${item.requested_by_name} 点歌）` : ''}
                  </div>
                </div>
                <span className="tnum row-sub library-duration">{formatTime(item.duration_sec)}</span>
                <div className="row-actions library-row-actions">
                  <ExternalMusicMenu
                    track={item}
                    cleanQuery={item.clean_query}
                    sources={searchSources}
                    preferredSourceId={preferredSourceId}
                    onChangePreferred={onChangePreferredSource}
                    onManageSources={onManageSources}
                    variant="compact"
                  />
                  {roomId && (
                    <button
                      type="button"
                      className="icon-btn"
                      disabled={busyId !== null}
                      title="点进当前歌房"
                      aria-label={`点歌 ${item.title}`}
                      onClick={() => void handleEnqueueSingle(item)}
                    >
                      <Plus size={15} />
                    </button>
                  )}
                  <button
                    type="button"
                    className="icon-btn"
                    disabled={busyId === item.id}
                    title="从当前歌单移除"
                    aria-label={`移除 ${item.title}`}
                    onClick={() => void handleRemoveItem(item)}
                  >
                    <Trash2 size={15} />
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}

        {nextCursor && (
          <div className="field-row" style={{ marginTop: '0.75rem', justifyContent: 'center' }}>
            <button
              type="button"
              className="secondary-btn"
              disabled={loading}
              onClick={() => void loadDetail(selectedId, searchText, nextCursor)}
            >
              加载更多
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
