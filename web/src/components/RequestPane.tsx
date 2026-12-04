import { useEffect, useState, type FormEvent, type RefObject } from 'react'
import { Link2, Plus, Search } from 'lucide-react'
import { formatTime } from '../lib/playbackSync'
import { canEnqueue, getPendingLimit, type ActorContext } from '../lib/permissions'
import type { QueueEntry, RoomSettings, SourceInfo, Track } from '../types/api'

interface RequestPaneProps {
  inputRef: RefObject<HTMLInputElement | null>
  actor: ActorContext
  settings: RoomSettings
  pendingQueue: QueueEntry[]
  currentEntryId: string | null
  currentTrack: Track | null
  /** Sources the server has turned on. */
  sources: SourceInfo[]
  prefillRequest?: { nonce: number; source: 'youtube' | 'fake'; query: string } | null
  onSearch: (source: string, query: string) => Promise<Track[]>
  onResolveUrl: (url: string) => Promise<Track>
  onEnqueueUrl: (url: string) => Promise<void>
  onEnqueueTrack: (track: Track) => Promise<void>
}

function looksLikeUrl(input: string): boolean {
  return /^(https?:\/\/|fake:\/\/)/i.test(input.trim())
}

export function RequestPane({
  inputRef,
  actor,
  settings,
  pendingQueue,
  currentEntryId,
  currentTrack,
  sources,
  prefillRequest,
  onSearch,
  onResolveUrl,
  onEnqueueUrl,
  onEnqueueTrack,
}: RequestPaneProps) {
  const [query, setQuery] = useState('')
  const [source, setSource] = useState('youtube')
  const [results, setResults] = useState<Track[]>([])
  const [loading, setLoading] = useState(false)
  const [submittingKey, setSubmittingKey] = useState<string | null>(null)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)
  const [infoMsg, setInfoMsg] = useState<string | null>(null)

  const prefillNonce = prefillRequest?.nonce ?? 0
  const prefillSource = prefillRequest?.source ?? 'youtube'
  const prefillQuery = prefillRequest?.query ?? ''

  useEffect(() => {
    if (!prefillNonce || !prefillQuery) return
    setSource(prefillSource)
    setQuery(prefillQuery)
    setResults([])
    setErrorMsg(null)
    setInfoMsg('已为你填好搜索词，请点击「搜索」挑选其他可播版本。')
    window.setTimeout(() => inputRef.current?.focus(), 0)
  }, [prefillNonce, prefillSource, prefillQuery, inputRef])

  const searchSource = sources.some((s) => s.id === source) ? source : sources[0]?.id
  const sourceName = (id: string) => sources.find((s) => s.id === id)?.name ?? id

  const pendingByMe = pendingQueue.filter((e) => e.requested_by === actor.userId).length
  const limit = getPendingLimit(actor.role, actor.kind, settings)
  const enqueueCheck = canEnqueue(actor, pendingByMe, settings)

  const queuedKeys = new Set<string>()
  for (const e of pendingQueue) {
    queuedKeys.add(`${e.track.source}:${e.track.source_id}`)
  }
  if (currentEntryId && currentTrack) {
    queuedKeys.add(`${currentTrack.source}:${currentTrack.source_id}`)
  }

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault()
    const trimmed = query.trim()
    if (!trimmed) return
    setLoading(true)
    setErrorMsg(null)
    setInfoMsg(null)

    try {
      if (looksLikeUrl(trimmed)) {
        const track = await onResolveUrl(trimmed)
        // Preserve query metadata on resolved fake:// URLs when enqueueing via the result button
        setResults([track.source === 'fake' ? { ...track, url: trimmed } : track])
      } else if (!searchSource) {
        setInfoMsg('音源列表还没加载好，请稍后再试。')
      } else {
        const list = await onSearch(searchSource, trimmed)
        setResults(list)
        if (list.length === 0) {
          setInfoMsg('没有找到匹配歌曲，可换个关键词，或粘贴链接。')
        }
      }
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '搜索或解析失败')
    } finally {
      setLoading(false)
    }
  }

  const handleDirectUrlEnqueue = async () => {
    const trimmed = query.trim()
    if (!looksLikeUrl(trimmed)) return
    setSubmittingKey('direct-url')
    setErrorMsg(null)
    setInfoMsg(null)
    try {
      await onEnqueueUrl(trimmed)
      setInfoMsg('已加入待播队列')
      setQuery('')
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '点歌失败')
    } finally {
      setSubmittingKey(null)
    }
  }

  const handlePickTrack = async (track: Track) => {
    const key = `${track.source}:${track.source_id}`
    setSubmittingKey(key)
    setErrorMsg(null)
    setInfoMsg(null)
    try {
      await onEnqueueTrack(track)
      setInfoMsg(`已点歌：${track.title}`)
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '点歌失败')
    } finally {
      setSubmittingKey(null)
    }
  }

  return (
    <div className="request-pane-shell">
      <div className="section-block request-pane-head">
        <div className="field-row section-header-row">
          <h3 className="section-heading">点歌或粘贴链接</h3>
          <span className="row-sub tnum">
            {limit === null ? `我的待播 ${pendingByMe} 首（无上限）` : `我的待播 ${pendingByMe} / ${limit} 首`}
          </span>
        </div>

        <form className="field-row request-form" onSubmit={handleSubmit}>
          {sources.length > 0 && (
            <select
              className="text-input source-select"
              value={searchSource}
              onChange={(e) => setSource(e.target.value)}
              aria-label="搜索音源"
            >
              {sources.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          )}
          <input
            ref={inputRef}
            className="text-input request-search-input"
            type="text"
            enterKeyHint="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索歌名、歌手，或粘贴链接"
            aria-label="搜索歌曲或粘贴链接"
          />
          <button className="primary-btn request-submit-btn" type="submit" disabled={loading}>
            <Search size={15} />
            <span>{loading ? '处理中' : looksLikeUrl(query) ? '解析' : '搜索'}</span>
          </button>
          {looksLikeUrl(query) && (
            <button
              type="button"
              className="secondary-btn request-direct-btn"
              disabled={submittingKey === 'direct-url' || !enqueueCheck.allowed}
              title={enqueueCheck.reason}
              onClick={handleDirectUrlEnqueue}
            >
              <Link2 size={15} />
              <span>直接点歌</span>
            </button>
          )}
        </form>
      </div>

      <div className="pane-scroll request-pane-body">
        {!enqueueCheck.allowed && (
          <div className="inline-notice" role="status">
            <strong>点歌受限</strong>
            <span>{enqueueCheck.reason}</span>
          </div>
        )}

        {errorMsg && (
          <div className="inline-notice" role="alert">
            <strong>点歌提示</strong>
            <span>{errorMsg}</span>
          </div>
        )}

        {infoMsg && (
          <div className="inline-notice" role="status">
            <span>{infoMsg}</span>
          </div>
        )}

        {results.length > 0 && (
          <div className="list-surface">
            {results.map((track) => {
              const key = `${track.source}:${track.source_id}`
              const alreadyInRoom = queuedKeys.has(key)
              const busy = submittingKey === key

              return (
                <div key={key} className="list-row">
                  <div className="row-main">
                    <div className="row-title" title={track.title}>
                      {track.title}
                    </div>
                    <div className="row-sub">
                      {track.artist} · {sourceName(track.source)} ·{' '}
                      <span className="tnum">{formatTime(track.duration_sec)}</span>
                    </div>
                  </div>
                  <div className="row-actions">
                    <button
                      type="button"
                      className="secondary-btn"
                      disabled={busy || !enqueueCheck.allowed}
                      title={!enqueueCheck.allowed ? enqueueCheck.reason : undefined}
                      onClick={() => handlePickTrack(track)}
                    >
                      <Plus size={14} />
                      <span>{busy ? '提交中' : alreadyInRoom ? '已在队列' : '点歌'}</span>
                    </button>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>
    </div>
  )
}
