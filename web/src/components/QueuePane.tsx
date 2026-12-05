import { ArrowDown, ArrowUp, Trash2 } from 'lucide-react'
import { formatTime } from '../lib/playbackSync'
import { canReorderQueue, canRetractEntry, type ActorContext } from '../lib/permissions'
import { formatEntryRequester } from '../lib/roomState'
import type { QueueEntry, RoomMember } from '../types/api'

interface QueuePaneProps {
  entries: QueueEntry[]
  members: RoomMember[]
  actor: ActorContext
  playingEntryId: string | null
  busyEntryId: string | null
  actionError: string | null
  onMove: (entryId: string, newPosition: number) => void
  onRetract: (entryId: string) => void
}

export function QueuePane({
  entries,
  members,
  actor,
  playingEntryId,
  busyEntryId,
  actionError,
  onMove,
  onRetract,
}: QueuePaneProps) {
  const memberMap = new Map(members.map((m) => [m.user_id, m]))
  const reorderPerm = canReorderQueue(actor)

  return (
    <div className="pane-scroll">
      <div className="section-block">
        <div className="field-row section-header-row">
          <h3 className="section-heading">待播队列（{entries.length} 首）</h3>
          {!reorderPerm.allowed && <span className="row-sub">{reorderPerm.reason}</span>}
        </div>

        {actionError && (
          <div className="inline-notice" role="alert">
            <strong>操作失败</strong>
            <span>{actionError}</span>
          </div>
        )}

        {entries.length === 0 ? (
          <div className="list-surface">
            <div className="empty-state">待播队列为空，按 / 键或切换到「点歌」添加歌曲。</div>
          </div>
        ) : (
          <div className="list-surface">
            {entries.map((entry, idx) => {
              const retractPerm = canRetractEntry(actor, entry, playingEntryId)
              const busy = busyEntryId === entry.id

              return (
                <div key={entry.id} className="list-row queue-row">
                  <span className="tnum queue-index">{idx + 1}</span>
                  <div className="row-main">
                    <div className="row-title" title={entry.track.title}>
                      {entry.track.title}
                    </div>
                    <div className="row-sub">
                      {entry.set_id && (
                        <>
                          <span className="queue-set-label">
                            {entries[idx - 1]?.set_id === entry.set_id ? 'DJ 段落（续）' : 'DJ 段落'}
                          </span>
                          {' · '}
                        </>
                      )}
                      {entry.track.artist} · 点歌：{formatEntryRequester(memberMap, entry.requested_by, entry.on_behalf_of)}
                    </div>
                  </div>
                  <span className="tnum row-sub queue-duration">
                    {formatTime(entry.track.duration_sec)}
                  </span>
                  {(reorderPerm.allowed || retractPerm.allowed) && (
                    <div className="row-actions queue-row-actions">
                      {reorderPerm.allowed && (
                        <>
                          <button
                            type="button"
                            className="icon-btn"
                            disabled={busy || idx === 0}
                            title="上移"
                            aria-label={`上移 ${entry.track.title}`}
                            onClick={() => onMove(entry.id, idx - 1)}
                          >
                            <ArrowUp size={15} />
                          </button>
                          <button
                            type="button"
                            className="icon-btn"
                            disabled={busy || idx === entries.length - 1}
                            title="下移"
                            aria-label={`下移 ${entry.track.title}`}
                            onClick={() => onMove(entry.id, idx + 1)}
                          >
                            <ArrowDown size={15} />
                          </button>
                        </>
                      )}
                      {retractPerm.allowed && (
                        <button
                          type="button"
                          className="icon-btn"
                          disabled={busy}
                          title="撤回点歌"
                          aria-label={`撤回 ${entry.track.title}`}
                          onClick={() => onRetract(entry.id)}
                        >
                          <Trash2 size={15} />
                        </button>
                      )}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        )}
      </div>
    </div>
  )
}
