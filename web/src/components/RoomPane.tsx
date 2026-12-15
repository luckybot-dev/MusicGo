import { useCallback, useEffect, useState, type FormEvent } from 'react'
import {
  ArrowDown,
  ArrowUp,
  Check,
  Copy,
  Download,
  Heart,
  Layers,
  ListPlus,
  LogOut,
  Pencil,
  Plus,
  RefreshCw,
  RotateCcw,
  Shield,
  Trash2,
  UserMinus,
  X,
} from 'lucide-react'
import { formatApiErrorMessage, type MusicGoApiClient } from '../lib/apiClient'
import {
  DEFAULT_SEARCH_SOURCES,
  cloneDefaultSearchSources,
  createCustomSourceId,
  sanitizeHttpUrl,
  trackFavKey,
  validateSearchUrlTemplate,
} from '../lib/externalLinks'
import { sanitizeSourceUrl } from '../lib/lyrics'
import { formatTime } from '../lib/playbackSync'
import {
  canChangeMemberRole,
  canKickMember,
  canManageRoom,
  canTransferOwnership,
  canViewInviteCode,
  isPrivilegedRole,
  type ActorContext,
} from '../lib/permissions'
import { activeDJs, formatEntryRequester, parseSettingNumber } from '../lib/roomState'
import type { YouTubeEnvHints, YouTubeObservedStatus } from '../lib/youtubeRecovery'
import { ExternalMusicMenu } from './ExternalMusicMenu'
import { SearchSourceIcon } from './PlatformIcons'
import { YouTubeRoomSection } from './YouTubeRoomSection'
import type {
  ExportFormat,
  ExternalSearchSource,
  HistorySession,
  OrderMode,
  RoomMember,
  RoomPlayHistoryItem,
  RoomSettings,
  RoomSnapshot,
  Track,
} from '../types/api'

interface RoomPaneProps {
  api?: MusicGoApiClient | null
  snapshot: RoomSnapshot
  actor: ActorContext
  sourceUrl?: string | null
  showYouTube: boolean
  activeYouTubeVideoId: string | null
  ytObservedStatus: YouTubeObservedStatus
  ytEnvHints: YouTubeEnvHints
  favoritedKeys?: Set<string>
  searchSources?: ExternalSearchSource[]
  preferredSourceId?: string
  onChangePreferredSource?: (sourceId: string) => void
  onUpdateSearchSources?: (
    sources: ExternalSearchSource[],
    nextPreferredSourceId?: string,
  ) => void
  onToggleFavoriteTrack?: (
    track: Track,
    entryId?: string,
    ctx?: { room_id?: string; room_name?: string; requested_by_name?: string },
  ) => void
  onPlaylistCreated?: () => void
  onObservedYouTubeStatusChange: (status: YouTubeObservedStatus) => void
  onOpenYouTubeLogin: (videoId?: string | null) => void
  onResetInvite: () => Promise<void>
  onSetRole: (userId: string, role: 'admin' | 'member') => Promise<void>
  onKickMember: (userId: string) => Promise<void>
  onTransferOwner: (userId: string) => Promise<void>
  onUpdateSettings: (patch: Partial<RoomSettings> & { name?: string }) => Promise<void>
  onGrantDJ: (userId: string, durationMinutes: number, coDJ: boolean) => Promise<void>
  onEndDJ: (userId: string) => Promise<void>
  onClearCredentials: () => void
}

const DJ_DURATIONS: { minutes: number; label: string }[] = [
  { minutes: 30, label: '30 分钟' },
  { minutes: 60, label: '1 小时' },
  { minutes: 120, label: '2 小时' },
  { minutes: 240, label: '4 小时' },
  { minutes: 720, label: '12 小时' },
  { minutes: 1440, label: '1 天' },
]

function formatUntil(iso: string): string {
  const d = new Date(iso)
  const sameDay = d.toDateString() === new Date().toDateString()
  const hm = d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
  return sameDay ? hm : `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`
}

const ROLE_LABELS: Record<RoomMember['role'], string> = {
  owner: '房主',
  admin: '管理员',
  member: '成员',
}

const EMPTY_FAVORITED_KEYS = new Set<string>()
const noopChangePreferredSource = () => {}
const noopUpdateSearchSources = () => {}
const noopToggleFavoriteTrack = () => {}

function formatSessionRange(startedAt: string, endedAt: string, ongoing: boolean): string {
  const s = new Date(startedAt)
  const e = new Date(endedAt)
  const sTime = s.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
  const eTime = e.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
  const today = new Date()
  const dayLabel =
    s.toDateString() === today.toDateString()
      ? '今天'
      : `${s.getMonth() + 1}/${s.getDate()}`
  return ongoing ? `${dayLabel} ${sTime} 起 · 进行中` : `${dayLabel} ${sTime}–${eTime}`
}

function defaultSessionPlaylistName(roomName: string, session: HistorySession): string {
  const d = new Date(session.started_at)
  return `${roomName} · ${d.getMonth() + 1}/${d.getDate()}`
}

function downloadExportText(filename: string, content: string, mimeType: string) {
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

export function RoomPane({
  api = null,
  snapshot,
  actor,
  sourceUrl,
  showYouTube,
  activeYouTubeVideoId,
  ytObservedStatus,
  ytEnvHints,
  favoritedKeys = EMPTY_FAVORITED_KEYS,
  searchSources = DEFAULT_SEARCH_SOURCES,
  preferredSourceId = 'spotify',
  onChangePreferredSource = noopChangePreferredSource,
  onUpdateSearchSources = noopUpdateSearchSources,
  onToggleFavoriteTrack = noopToggleFavoriteTrack,
  onPlaylistCreated,
  onObservedYouTubeStatusChange,
  onOpenYouTubeLogin,
  onResetInvite,
  onSetRole,
  onKickMember,
  onTransferOwner,
  onUpdateSettings,
  onGrantDJ,
  onEndDJ,
  onClearCredentials,
}: RoomPaneProps) {
  const [djUserInput, setDjUserInput] = useState('')
  const [djMinutesInput, setDjMinutesInput] = useState(120)
  const [djCoInput, setDjCoInput] = useState(false)
  const [nameInput, setNameInput] = useState(snapshot.name)
  const [voteRatioInput, setVoteRatioInput] = useState(String(snapshot.settings.vote_ratio))
  const [maxHumanInput, setMaxHumanInput] = useState(String(snapshot.settings.max_pending_human))
  const [maxAgentInput, setMaxAgentInput] = useState(String(snapshot.settings.max_pending_agent))
  const [orderModeInput, setOrderModeInput] = useState<OrderMode>(snapshot.settings.order_mode)
  const [graceInput, setGraceInput] = useState(String(snapshot.settings.auto_advance_grace_seconds))

  const [saving, setSaving] = useState(false)
  const [formDirty, setFormDirty] = useState(false)
  const [sourceEditorMode, setSourceEditorMode] = useState<'closed' | 'add' | string>('closed')
  const [sourceNameInput, setSourceNameInput] = useState('')
  const [sourceUrlInput, setSourceUrlInput] = useState('')
  const [sourceFormError, setSourceFormError] = useState<string | null>(null)
  const [statusMsg, setStatusMsg] = useState<string | null>(null)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)
  const [confirmTransferId, setConfirmTransferId] = useState<string | null>(null)

  // Session history & export picker state
  const [historyMode, setHistoryMode] = useState<'timeline' | 'sessions'>('timeline')
  const [sessions, setSessions] = useState<HistorySession[]>([])
  const [sessionsLoading, setSessionsLoading] = useState(false)
  const [sessionsError, setSessionsError] = useState<string | null>(null)
  const [sessionsNotice, setSessionsNotice] = useState<string | null>(null)
  const [pickerSessionKey, setPickerSessionKey] = useState<string | null>(null)
  const [pickerItems, setPickerItems] = useState<RoomPlayHistoryItem[]>([])
  const [pickerChecked, setPickerChecked] = useState<Set<string>>(new Set())
  const [pickerMergedIdx, setPickerMergedIdx] = useState<number>(0)
  const [pickerName, setPickerName] = useState('')
  const [pickerBusy, setPickerBusy] = useState(false)

  const loadSessions = useCallback(async () => {
    if (!api) return
    setSessionsLoading(true)
    setSessionsError(null)
    try {
      const res = await api.getHistorySessions(snapshot.id, { gapMinutes: 60, limitSessions: 20 })
      setSessions(res.sessions)
    } catch (err) {
      setSessionsError(formatApiErrorMessage(err))
    } finally {
      setSessionsLoading(false)
    }
  }, [api, snapshot.id])

  useEffect(() => {
    if (historyMode === 'sessions') {
      void loadSessions()
    }
  }, [historyMode, snapshot.history.length, loadSessions])

  const openSessionPicker = (sessionIdx: number) => {
    const sess = sessions[sessionIdx]
    if (!sess) return
    if (pickerSessionKey === sess.session_key) {
      setPickerSessionKey(null)
      return
    }
    setPickerSessionKey(sess.session_key)
    setPickerItems(sess.items)
    setPickerChecked(new Set(sess.items.map((it) => it.entry_id)))
    setPickerMergedIdx(sessionIdx)
    setPickerName(defaultSessionPlaylistName(snapshot.name, sess))
    setSessionsNotice(null)
    setSessionsError(null)
  }

  const handleMergePreviousSession = () => {
    const nextIdx = pickerMergedIdx + 1
    const older = sessions[nextIdx]
    if (!older) return
    const existingIds = new Set(pickerItems.map((it) => it.entry_id))
    const merged = [
      ...older.items.filter((it) => !existingIds.has(it.entry_id)),
      ...pickerItems,
    ]
    setPickerItems(merged)
    setPickerChecked((prev) => {
      const next = new Set(prev)
      for (const it of older.items) {
        next.add(it.entry_id)
      }
      return next
    })
    setPickerMergedIdx(nextIdx)
  }

  const handleSaveSessionPlaylist = async () => {
    if (!api || !pickerName.trim()) return
    const selectedIds = pickerItems
      .filter((it) => pickerChecked.has(it.entry_id))
      .map((it) => it.entry_id)
    if (selectedIds.length === 0) return
    setPickerBusy(true)
    setSessionsError(null)
    try {
      const res = await api.createPlaylist({
        name: pickerName.trim(),
        from_room_history: { room_id: snapshot.id, entry_ids: selectedIds },
      })
      setSessionsNotice(`已存为歌单「${res.playlist.name}」（共 ${res.added} 首）`)
      setPickerSessionKey(null)
      onPlaylistCreated?.()
    } catch (err) {
      setSessionsError(formatApiErrorMessage(err))
    } finally {
      setPickerBusy(false)
    }
  }

  const handleExportSession = async (format: ExportFormat, copyTxt = false) => {
    if (!api) return
    const selectedIds = pickerItems
      .filter((it) => pickerChecked.has(it.entry_id))
      .map((it) => it.entry_id)
    if (selectedIds.length === 0) return
    setPickerBusy(true)
    setSessionsError(null)
    try {
      const res = await api.exportRoomHistory(snapshot.id, format, {
        entryIds: selectedIds,
        clean: true,
      })
      if (copyTxt && format === 'txt') {
        await navigator.clipboard.writeText(res.text)
        setSessionsNotice('已复制本场歌单文本（可粘贴到网易云 / Soundiiz）')
      } else {
        const mime =
          format === 'csv'
            ? 'text/csv;charset=utf-8'
            : format === 'json'
              ? 'application/json;charset=utf-8'
              : 'text/plain;charset=utf-8'
        downloadExportText(res.filename ?? `musicgo-session.${format}`, res.text, mime)
        setSessionsNotice(`已导出本场 ${format.toUpperCase()} 文件`)
      }
    } catch (err) {
      setSessionsError(formatApiErrorMessage(err))
    } finally {
      setPickerBusy(false)
    }
  }

  useEffect(() => {
    setFormDirty(false)
  }, [snapshot.id])

  useEffect(() => {
    if (formDirty) return
    setNameInput(snapshot.name)
    setVoteRatioInput(String(snapshot.settings.vote_ratio))
    setMaxHumanInput(String(snapshot.settings.max_pending_human))
    setMaxAgentInput(String(snapshot.settings.max_pending_agent))
    setOrderModeInput(snapshot.settings.order_mode)
    setGraceInput(String(snapshot.settings.auto_advance_grace_seconds))
  }, [
    snapshot.id,
    snapshot.name,
    snapshot.settings.vote_ratio,
    snapshot.settings.max_pending_human,
    snapshot.settings.max_pending_agent,
    snapshot.settings.order_mode,
    snapshot.settings.auto_advance_grace_seconds,
    formDirty,
  ])

  const onlineSet = new Set(snapshot.online)
  const memberMap = new Map(snapshot.members.map((m) => [m.user_id, m]))
  const djs = activeDJs(snapshot, Date.now())
  const djSet = new Set(djs.map((g) => g.user_id))
  const canAppointDJ = isPrivilegedRole(actor.role)
  const djCandidates = snapshot.members.filter((m) => !djSet.has(m.user_id))
  const nameCounts = new Map<string, number>()
  for (const m of snapshot.members) nameCounts.set(m.name, (nameCounts.get(m.name) ?? 0) + 1)
  const dupNames = new Set([...nameCounts].filter(([, n]) => n > 1).map(([name]) => name))
  const canSeeInvite = canViewInviteCode(actor.role)
  const isOwner = canManageRoom(actor.role)
  const safeSourceUrl = sanitizeSourceUrl(sourceUrl ?? snapshot.source_url ?? 'https://github.com/luckybot-dev/MusicGo')

  const votePct =
    snapshot.votes.threshold > 0
      ? Math.min(100, Math.round((snapshot.votes.count / snapshot.votes.threshold) * 100))
      : 0

  const voterNames = snapshot.votes.voters
    .map((id) => memberMap.get(id)?.name ?? id)
    .join('、')

  const copyText = async (text: string, label: string) => {
    try {
      await navigator.clipboard.writeText(text)
      setStatusMsg(`已复制${label}`)
      setErrorMsg(null)
    } catch {
      setErrorMsg(`浏览器未授予剪贴板权限，请手动复制：${text}`)
    }
  }

  const runAction = async (fn: () => Promise<void>, doneText: string): Promise<boolean> => {
    setSaving(true)
    setErrorMsg(null)
    setStatusMsg(null)
    try {
      await fn()
      setStatusMsg(doneText)
      return true
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '操作失败')
      return false
    } finally {
      setSaving(false)
    }
  }

  const handleSaveSettings = async (e: FormEvent) => {
    e.preventDefault()
    const ok = await runAction(
      () =>
        onUpdateSettings({
          name: nameInput.trim() || snapshot.name,
          vote_ratio: parseSettingNumber(voteRatioInput, snapshot.settings.vote_ratio, 0.1, 1),
          max_pending_human: parseSettingNumber(maxHumanInput, snapshot.settings.max_pending_human, 1),
          max_pending_agent: parseSettingNumber(maxAgentInput, snapshot.settings.max_pending_agent, 0),
          order_mode: orderModeInput,
          auto_advance_grace_seconds: parseSettingNumber(
            graceInput,
            snapshot.settings.auto_advance_grace_seconds,
            0,
          ),
        }),
      '房间设置已更新',
    )
    if (ok) {
      setFormDirty(false)
    }
  }

  return (
    <div className="pane-scroll">
      {errorMsg && (
        <div className="inline-notice" role="alert">
          <strong>操作失败</strong>
          <span>{errorMsg}</span>
        </div>
      )}
      {statusMsg && (
        <div className="inline-notice" role="status">
          <span>{statusMsg}</span>
        </div>
      )}

      {/* Skip Vote Progress */}
      <div className="section-block">
        <div className="field-row section-header-row">
          <h3 className="section-heading">切歌投票进度</h3>
          <span className="row-sub tnum">
            {snapshot.votes.count} / {snapshot.votes.threshold} 票
          </span>
        </div>
        <div className="list-surface" style={{ padding: '0.85rem 1rem', display: 'flex', flexDirection: 'column', gap: '0.5rem' }}>
          <div className="vote-bar-track">
            <div className="vote-bar-fill" style={{ transform: `scaleX(${votePct / 100})` }} />
          </div>
          <div className="row-sub">
            {snapshot.votes.voters.length > 0 ? `已投票：${voterNames}` : '当前无人投票切歌'}
          </div>
        </div>
      </div>

      {/* Permanent YouTube Playback & Login Diagnostic (works even when room is idle) */}
      {showYouTube && (
        <YouTubeRoomSection
          activeYouTubeVideoId={activeYouTubeVideoId}
          observedStatus={ytObservedStatus}
          envHints={ytEnvHints}
          onObservedStatusChange={onObservedYouTubeStatusChange}
          onOpenYouTubeLogin={onOpenYouTubeLogin}
        />
      )}

      {/* Invite & Room Access */}
      {canSeeInvite && (
        <div className="section-block">
          <h3 className="section-heading">房间邀请</h3>
          <div className="list-surface">
            <div className="list-row list-row--stackable">
              <div className="row-main">
                <div className="row-title tnum">邀请码：{snapshot.invite_code || '未获取'}</div>
                <div className="row-sub">房间号：{snapshot.id}</div>
              </div>
              <div className="row-actions">
                {snapshot.invite_code && (
                  <button
                    type="button"
                    className="secondary-btn"
                    onClick={() => copyText(snapshot.invite_code!, '邀请码')}
                  >
                    <Copy size={14} />
                    <span>复制邀请码</span>
                  </button>
                )}
                {isOwner && (
                  <button
                    type="button"
                    className="secondary-btn"
                    disabled={saving}
                    onClick={() => runAction(onResetInvite, '已重置邀请码')}
                  >
                    <RefreshCw size={14} />
                    <span>重置</span>
                  </button>
                )}
              </div>
            </div>
          </div>
        </div>
      )}

      {/* DJ mode */}
      {(djs.length > 0 || canAppointDJ) && (
        <div className="section-block">
          <h3 className="section-heading">DJ</h3>
          <div className="list-surface">
            <div className="list-row">
              <div className="row-sub">
                DJ 在设定时间内能多点歌，还能把自己的歌编成段落。段落中间不会被插队，大家点的歌排在段落之间。
              </div>
            </div>
            {djs.map((g) => {
              const m = memberMap.get(g.user_id)
              const canEnd = canAppointDJ || g.user_id === actor.userId
              return (
                <div key={g.user_id} className="list-row">
                  <div className="row-main">
                    <div className="row-title">
                      {m?.name ?? g.user_id}
                      {m?.kind === 'agent' ? '（AI）' : ''}
                    </div>
                    <div className="row-sub tnum">
                      到 {formatUntil(g.until)} · 最多待播 {g.max_pending} 首
                    </div>
                  </div>
                  {canEnd && (
                    <div className="row-actions">
                      <button
                        type="button"
                        className="mini-btn"
                        disabled={saving}
                        onClick={() =>
                          runAction(() => onEndDJ(g.user_id), `${m?.name ?? g.user_id} 已结束 DJ`)
                        }
                      >
                        {g.user_id === actor.userId ? '下台' : '结束'}
                      </button>
                    </div>
                  )}
                </div>
              )
            })}
            {canAppointDJ && djCandidates.length > 0 && (
              <form
                className="list-row list-row--stackable"
                onSubmit={(e) => {
                  e.preventDefault()
                  const uid = djUserInput || djCandidates[0].user_id
                  const name = memberMap.get(uid)?.name ?? uid
                  const handover = !djCoInput && djs.some((g) => g.user_id !== uid)
                  void runAction(
                    () => onGrantDJ(uid, djMinutesInput, djCoInput),
                    handover ? `已交接给 ${name}` : `已指定 ${name} 当 DJ`,
                  )
                }}
              >
                <div className="row-main dj-form-fields">
                  <select
                    className="text-input"
                    aria-label="选择 DJ"
                    value={djUserInput || djCandidates[0].user_id}
                    onChange={(e) => setDjUserInput(e.target.value)}
                  >
                    {djCandidates.map((m) => (
                      <option key={m.user_id} value={m.user_id}>
                        {m.name}
                        {m.kind === 'agent' ? '（AI）' : ''}
                        {dupNames.has(m.name) ? `（${m.user_id.slice(-4)}）` : ''}
                      </option>
                    ))}
                  </select>
                  <select
                    className="text-input"
                    aria-label="DJ 时长"
                    value={djMinutesInput}
                    onChange={(e) => setDjMinutesInput(Number(e.target.value))}
                  >
                    {DJ_DURATIONS.map((d) => (
                      <option key={d.minutes} value={d.minutes}>
                        {d.label}
                      </option>
                    ))}
                  </select>
                  {djs.length > 0 && (
                    <label className="row-sub dj-co-label">
                      <input
                        type="checkbox"
                        checked={djCoInput}
                        onChange={(e) => setDjCoInput(e.target.checked)}
                      />{' '}
                      和现任 DJ 同时值班（不勾选则交接，现任 DJ 下台，已排段落照常播完）
                    </label>
                  )}
                </div>
                <div className="row-actions">
                  <button type="submit" className="secondary-btn" disabled={saving}>
                    {djs.length > 0 && !djCoInput ? '交接' : '指定 DJ'}
                  </button>
                </div>
              </form>
            )}
          </div>
        </div>
      )}

      {/* Members & Online Status */}
      <div className="section-block">
        <div className="field-row section-header-row">
          <h3 className="section-heading">成员（在线 {snapshot.online.length} / {snapshot.members.length}）</h3>
          <span className="row-sub">我的身份：{ROLE_LABELS[actor.role]}</span>
        </div>
        <div className="list-surface">
          {snapshot.members.map((m) => {
            const isOnline = onlineSet.has(m.user_id)
            const rolePerm = canChangeMemberRole(actor, m)
            const kickPerm = canKickMember(actor, m)
            const transferPerm = canTransferOwnership(actor, m)
            const hasActions = isOwner && (rolePerm.allowed || transferPerm.allowed || kickPerm.allowed)

            return (
              <div key={m.user_id} className={`list-row ${hasActions ? 'list-row--stackable' : ''}`}>
                <div className="row-main">
                  <div className="row-title member-title-row">
                    <span
                      className={`status-dot ${isOnline ? 'status-dot--ok' : ''}`}
                      title={isOnline ? '在线' : '离线'}
                    />
                    <span className="member-name" title={m.name}>{m.name}</span>
                    {m.kind === 'agent' && <span className="role-tag">AI</span>}
                    <span className="role-tag">{ROLE_LABELS[m.role]}</span>
                    {djSet.has(m.user_id) && <span className="role-tag">DJ</span>}
                  </div>
                  <div className="row-sub">
                    {isOnline ? '在线收听中' : '离线'} · {m.user_id}
                  </div>
                </div>

                {hasActions && (
                  <div className="row-actions">
                    {rolePerm.allowed && (
                      <button
                        type="button"
                        className="mini-btn"
                        disabled={saving}
                        onClick={() =>
                          runAction(
                            () => onSetRole(m.user_id, m.role === 'admin' ? 'member' : 'admin'),
                            `已更新 ${m.name} 的角色`,
                          )
                        }
                      >
                        <Shield size={12} style={{ verticalAlign: 'middle', marginRight: '0.25rem' }} />
                        {m.role === 'admin' ? '取消管理' : '设为管理'}
                      </button>
                    )}
                    {transferPerm.allowed &&
                      (confirmTransferId === m.user_id ? (
                        <button
                          type="button"
                          className="mini-btn"
                          disabled={saving}
                          onClick={() => {
                            setConfirmTransferId(null)
                            runAction(() => onTransferOwner(m.user_id), `已将房主转让给 ${m.name}`)
                          }}
                        >
                          确认转让
                        </button>
                      ) : (
                        <button
                          type="button"
                          className="mini-btn"
                          disabled={saving}
                          onClick={() => setConfirmTransferId(m.user_id)}
                        >
                          转让房主
                        </button>
                      ))}
                    {kickPerm.allowed && (
                      <button
                        type="button"
                        className="icon-btn"
                        disabled={saving}
                        title={`踢出 ${m.name}`}
                        aria-label={`踢出 ${m.name}`}
                        onClick={() => runAction(() => onKickMember(m.user_id), `已移出 ${m.name}`)}
                      >
                        <UserMinus size={14} />
                      </button>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      </div>

      {/* Room Settings (owner edits; others read-only summary) */}
      <div className="section-block">
        <div className="field-row section-header-row">
          <h3 className="section-heading">房间设置</h3>
          {!isOwner && <span className="row-sub">仅房主可修改房间设置</span>}
        </div>
        <div className="list-surface">
          {isOwner ? (
            <form className="settings-grid" onSubmit={handleSaveSettings}>
              <label className="setting-field">
                <span>房间名称</span>
                <input
                  className="text-input"
                  value={nameInput}
                  onChange={(e) => {
                    setNameInput(e.target.value)
                    setFormDirty(true)
                  }}
                />
              </label>
              <label className="setting-field">
                <span>排序规则</span>
                <select
                  className="text-input"
                  value={orderModeInput}
                  onChange={(e) => {
                    setOrderModeInput(e.target.value as OrderMode)
                    setFormDirty(true)
                  }}
                >
                  <option value="fair">公平轮转（fair）</option>
                  <option value="fifo">先来先播（fifo）</option>
                </select>
              </label>
              <label className="setting-field">
                <span>切歌投票比例（0.1–1.0）</span>
                <input
                  className="text-input tnum"
                  type="number"
                  step="0.05"
                  min="0.1"
                  max="1"
                  value={voteRatioInput}
                  onChange={(e) => {
                    setVoteRatioInput(e.target.value)
                    setFormDirty(true)
                  }}
                />
              </label>
              <label className="setting-field">
                <span>人类待播上限</span>
                <input
                  className="text-input tnum"
                  type="number"
                  min="1"
                  value={maxHumanInput}
                  onChange={(e) => {
                    setMaxHumanInput(e.target.value)
                    setFormDirty(true)
                  }}
                />
              </label>
              <label className="setting-field">
                <span>AI 待播上限</span>
                <input
                  className="text-input tnum"
                  type="number"
                  min="0"
                  value={maxAgentInput}
                  onChange={(e) => {
                    setMaxAgentInput(e.target.value)
                    setFormDirty(true)
                  }}
                />
              </label>
              <label className="setting-field">
                <span>切歌宽限秒数</span>
                <input
                  className="text-input tnum"
                  type="number"
                  min="0"
                  value={graceInput}
                  onChange={(e) => {
                    setGraceInput(e.target.value)
                    setFormDirty(true)
                  }}
                />
              </label>
              <div style={{ gridColumn: '1 / -1', display: 'flex', justifyContent: 'flex-end' }}>
                <button type="submit" className="primary-btn" disabled={saving}>
                  保存设置
                </button>
              </div>
            </form>
          ) : (
            <div className="settings-grid">
              <div className="setting-field">
                <span>排序规则</span>
                <span style={{ color: 'var(--ink)' }}>
                  {snapshot.settings.order_mode === 'fair' ? '公平轮转（fair）' : '先来先播（fifo）'}
                </span>
              </div>
              <div className="setting-field">
                <span>切歌投票比例</span>
                <span className="tnum" style={{ color: 'var(--ink)' }}>
                  {snapshot.settings.vote_ratio}
                </span>
              </div>
              <div className="setting-field">
                <span>待播上限（人类 / AI）</span>
                <span className="tnum" style={{ color: 'var(--ink)' }}>
                  {snapshot.settings.max_pending_human} / {snapshot.settings.max_pending_agent}
                </span>
              </div>
              <div className="setting-field">
                <span>自动切歌宽限</span>
                <span className="tnum" style={{ color: 'var(--ink)' }}>
                  {snapshot.settings.auto_advance_grace_seconds}s
                </span>
              </div>
            </div>
          )}
        </div>
      </div>

      {/* Recent History */}
      <div className="section-block">
        <div className="field-row section-header-row">
          <h3 className="section-heading">最近播放（{snapshot.history.length} 首）</h3>
          <div className="history-mode-toggle" role="tablist" aria-label="历史显示方式">
            <button
              type="button"
              role="tab"
              aria-selected={historyMode === 'timeline'}
              className={`mini-btn ${historyMode === 'timeline' ? 'mini-btn--active' : ''}`}
              onClick={() => setHistoryMode('timeline')}
            >
              时间线
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={historyMode === 'sessions'}
              className={`mini-btn ${historyMode === 'sessions' ? 'mini-btn--active' : ''}`}
              onClick={() => setHistoryMode('sessions')}
            >
              <Layers size={13} />
              <span>按场次</span>
            </button>
          </div>
        </div>

        {sessionsError && (
          <div className="inline-notice" role="alert">
            <strong>提示</strong>
            <span>{sessionsError}</span>
          </div>
        )}
        {sessionsNotice && (
          <div className="inline-notice inline-notice--ok" role="status">
            <strong>完成</strong>
            <span>{sessionsNotice}</span>
          </div>
        )}

        {historyMode === 'timeline' ? (
          <div className="list-surface">
            {snapshot.history.length === 0 ? (
              <div className="empty-state">暂无播放历史记录。</div>
            ) : (
              snapshot.history.slice(0, 20).map((item) => {
                const reqLabel = formatEntryRequester(memberMap, item.requested_by, item.on_behalf_of)
                const isFav = favoritedKeys.has(trackFavKey(item.track.source, item.track.source_id))
                return (
                  <div key={`${item.entry_id}-${item.started_at}`} className="list-row">
                    <div className="row-main">
                      <div className="row-title" title={item.track.title}>
                        {item.track.title}
                      </div>
                      <div className="row-sub">
                        {item.track.artist} · 点歌：{reqLabel}
                      </div>
                    </div>
                    <span className="tnum row-sub">{formatTime(item.track.duration_sec)}</span>
                    <div className="row-actions">
                      <button
                        type="button"
                        className={`icon-btn heart-btn ${isFav ? 'heart-btn--active' : ''}`}
                        title={isFav ? '取消收藏' : '收藏这首歌'}
                        aria-label={`收藏 ${item.track.title}`}
                        onClick={() =>
                          onToggleFavoriteTrack(item.track, item.entry_id, {
                            room_id: snapshot.id,
                            room_name: snapshot.name,
                            requested_by_name: reqLabel,
                          })
                        }
                      >
                        <Heart size={15} fill={isFav ? 'currentColor' : 'none'} />
                      </button>
                      <ExternalMusicMenu
                        track={item.track}
                        cleanQuery={item.clean_query}
                        sources={searchSources}
                        preferredSourceId={preferredSourceId}
                        onChangePreferred={onChangePreferredSource}
                        variant="compact"
                      />
                    </div>
                  </div>
                )
              })
            )}
          </div>
        ) : sessionsLoading ? (
          <div className="list-surface">
            <div className="empty-state">正在按听歌场次整理...</div>
          </div>
        ) : sessions.length === 0 ? (
          <div className="list-surface">
            <div className="empty-state">暂无场次记录。</div>
          </div>
        ) : (
          <div className="session-list">
            {sessions.map((sess, idx) => {
              const pickerOpen = pickerSessionKey === sess.session_key
              return (
                <div key={sess.session_key} className="session-card">
                  <div className="session-card-head">
                    <div className="row-main">
                      <div className="row-title">
                        {formatSessionRange(sess.started_at, sess.ended_at, sess.ongoing)}
                      </div>
                      <div className="row-sub">
                        共 {sess.track_count} 首
                        {sess.dj_sets.length > 0 ? ` · 含 ${sess.dj_sets.length} 个 DJ 段落` : ''}
                      </div>
                    </div>
                    <button
                      type="button"
                      className="mini-btn"
                      onClick={() => openSessionPicker(idx)}
                    >
                      <ListPlus size={13} />
                      <span>{pickerOpen ? '收起' : '存歌单 / 导出'}</span>
                    </button>
                  </div>

                  {pickerOpen && (
                    <div className="session-picker">
                      <div className="session-picker-tools">
                        <input
                          type="text"
                          className="text-input"
                          maxLength={60}
                          value={pickerName}
                          onChange={(e) => setPickerName(e.currentTarget.value)}
                          placeholder="歌单名称"
                        />
                        <button
                          type="button"
                          className="mini-btn"
                          disabled={pickerBusy || pickerChecked.size === 0 || !pickerName.trim()}
                          onClick={() => void handleSaveSessionPlaylist()}
                        >
                          <ListPlus size={13} />
                          <span>存为歌单 ({pickerChecked.size})</span>
                        </button>
                      </div>
                      <div className="session-picker-actions">
                        <button
                          type="button"
                          className="mini-btn"
                          disabled={pickerBusy || pickerChecked.size === 0}
                          onClick={() => void handleExportSession('csv')}
                        >
                          <Download size={13} />
                          <span>导出 CSV</span>
                        </button>
                        <button
                          type="button"
                          className="mini-btn"
                          disabled={pickerBusy || pickerChecked.size === 0}
                          onClick={() => void handleExportSession('txt', true)}
                        >
                          <Copy size={13} />
                          <span>复制文本</span>
                        </button>
                        <button
                          type="button"
                          className="mini-btn"
                          disabled={pickerBusy || pickerChecked.size === 0}
                          onClick={() => void handleExportSession('json')}
                        >
                          <Download size={13} />
                          <span>JSON</span>
                        </button>
                        {pickerMergedIdx + 1 < sessions.length && (
                          <button
                            type="button"
                            className="mini-btn"
                            disabled={pickerBusy}
                            onClick={handleMergePreviousSession}
                          >
                            合并上一场
                          </button>
                        )}
                      </div>
                      <div className="session-picker-list">
                        {pickerItems.map((it) => {
                          const checked = pickerChecked.has(it.entry_id)
                          return (
                            <label key={it.entry_id} className="session-check-row">
                              <input
                                type="checkbox"
                                checked={checked}
                                onChange={(e) => {
                                  const on = e.currentTarget.checked
                                  setPickerChecked((prev) => {
                                    const next = new Set(prev)
                                    if (on) next.add(it.entry_id)
                                    else next.delete(it.entry_id)
                                    return next
                                  })
                                }}
                              />
                              <span className="session-check-title">{it.track.title}</span>
                              <span className="row-sub">{it.track.artist}</span>
                            </label>
                          )
                        })}
                      </div>
                    </div>
                  )}

                  <div className="list-surface">
                    {sess.items.map((item) => {
                      const isFav = favoritedKeys.has(
                        trackFavKey(item.track.source, item.track.source_id),
                      )
                      return (
                        <div key={item.entry_id} className="list-row">
                          <div className="row-main">
                            <div className="row-title" title={item.track.title}>
                              {item.track.title}
                            </div>
                            <div className="row-sub">
                              {item.track.artist || '未知歌手'} · {item.on_behalf_of || item.requested_by_name}
                              {item.set_id ? ' · DJ 段落' : ''}
                            </div>
                          </div>
                          <div className="row-actions">
                            <button
                              type="button"
                              className={`icon-btn heart-btn ${isFav ? 'heart-btn--active' : ''}`}
                              title={isFav ? '取消收藏' : '收藏这首歌'}
                              aria-label={`收藏 ${item.track.title}`}
                              onClick={() =>
                                onToggleFavoriteTrack(item.track, item.entry_id, {
                                  room_id: snapshot.id,
                                  room_name: snapshot.name,
                                  requested_by_name: item.on_behalf_of || item.requested_by_name,
                                })
                              }
                            >
                              <Heart size={15} fill={isFav ? 'currentColor' : 'none'} />
                            </button>
                            <ExternalMusicMenu
                              track={item.track}
                              cleanQuery={item.clean_query}
                              sources={searchSources}
                              preferredSourceId={preferredSourceId}
                              onChangePreferred={onChangePreferredSource}
                              variant="compact"
                            />
                          </div>
                        </div>
                      )
                    })}
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* Local External Search Preference */}
      <div className="section-block" id="external-search-prefs">
        <div className="field-row section-header-row">
          <h3 className="section-heading">本机偏好 · 外部搜歌来源</h3>
          <span className="row-sub">支持排序与 %s 模板自定义，仅保存在当前设备</span>
        </div>

        <div className="list-surface pref-card">
          <div className="pref-toolbar">
            <span className="row-sub">
              共 {searchSources.length} 个来源 · 在搜索网址中用 <code>%s</code> 表示歌名
            </span>
            <div className="pref-toolbar-actions">
              <button
                type="button"
                className="secondary-btn secondary-btn--sm"
                onClick={() => {
                  setSourceEditorMode('add')
                  setSourceNameInput('')
                  setSourceUrlInput('')
                  setSourceFormError(null)
                }}
              >
                <Plus size={14} />
                <span>添加来源</span>
              </button>
              <button
                type="button"
                className="secondary-btn secondary-btn--sm"
                title="恢复为默认的 5 个音乐平台"
                onClick={() => {
                  onUpdateSearchSources(cloneDefaultSearchSources(), 'spotify')
                  setSourceEditorMode('closed')
                  setSourceFormError(null)
                }}
              >
                <RotateCcw size={13} />
                <span>恢复默认</span>
              </button>
            </div>
          </div>

          {sourceEditorMode !== 'closed' ? (
            <form
              className="pref-source-form"
              onSubmit={(e: FormEvent) => {
                e.preventDefault()
                const trimmedName = sourceNameInput.trim()
                const trimmedUrl = sourceUrlInput.trim()
                if (!trimmedName) {
                  setSourceFormError('请输入搜索来源名称（例如：酷狗音乐）')
                  return
                }
                const urlErr = validateSearchUrlTemplate(trimmedUrl)
                if (urlErr) {
                  setSourceFormError(urlErr)
                  return
                }
                if (sourceEditorMode === 'add') {
                  const created: ExternalSearchSource = {
                    id: createCustomSourceId(searchSources),
                    name: trimmedName.slice(0, 24),
                    urlTemplate: trimmedUrl,
                    builtin: false,
                    icon: 'custom',
                  }
                  onUpdateSearchSources([...searchSources, created])
                } else {
                  const next = searchSources.map((src) =>
                    src.id === sourceEditorMode
                      ? { ...src, name: trimmedName.slice(0, 24), urlTemplate: trimmedUrl }
                      : src,
                  )
                  onUpdateSearchSources(next)
                }
                setSourceEditorMode('closed')
                setSourceNameInput('')
                setSourceUrlInput('')
                setSourceFormError(null)
              }}
            >
              <div className="pref-form-head">
                <span>{sourceEditorMode === 'add' ? '新增搜索来源' : '编辑搜索来源'}</span>
                <button
                  type="button"
                  className="icon-btn"
                  aria-label="关闭表单"
                  onClick={() => {
                    setSourceEditorMode('closed')
                    setSourceFormError(null)
                  }}
                >
                  <X size={14} />
                </button>
              </div>
              <div className="pref-form-fields">
                <input
                  type="text"
                  className="text-input"
                  maxLength={24}
                  placeholder="名称，如：酷狗音乐 / Bandcamp"
                  aria-label="搜索来源名称"
                  value={sourceNameInput}
                  onChange={(e) => {
                    setSourceNameInput(e.target.value)
                    setSourceFormError(null)
                  }}
                />
                <input
                  type="url"
                  className="text-input"
                  placeholder="搜索网址模板，如：https://www.kugou.com/yy/html/search.html#searchType=song&searchKeyWord=%s"
                  aria-label="搜索网址模板"
                  value={sourceUrlInput}
                  onChange={(e) => {
                    setSourceUrlInput(e.target.value)
                    setSourceFormError(null)
                  }}
                />
              </div>
              {(() => {
                const candidate = sourceUrlInput.trim()
                const preview =
                  candidate && !validateSearchUrlTemplate(candidate)
                    ? sanitizeHttpUrl(
                        candidate.split('%s').join(encodeURIComponent('周杰伦 晴天')),
                      )
                    : null
                return preview ? (
                  <div className="pref-preview-url" title={preview}>
                    示例预览：{preview}
                  </div>
                ) : null
              })()}
              {sourceFormError ? <p className="inline-notice">{sourceFormError}</p> : null}
              <div className="pref-form-actions">
                <button
                  type="button"
                  className="secondary-btn secondary-btn--sm"
                  onClick={() => {
                    setSourceEditorMode('closed')
                    setSourceFormError(null)
                  }}
                >
                  取消
                </button>
                <button type="submit" className="primary-btn">
                  <Check size={14} />
                  <span>{sourceEditorMode === 'add' ? '添加' : '保存'}</span>
                </button>
              </div>
            </form>
          ) : null}

          <div className="pref-source-list" role="list" aria-label="外部搜歌来源列表">
            {searchSources.map((src, idx) => {
              const isDefault = src.id === preferredSourceId
              const canMoveUp = idx > 0
              const canMoveDown = idx < searchSources.length - 1
              const canDelete = searchSources.length > 1
              return (
                <div
                  key={src.id}
                  role="listitem"
                  className={`pref-source-row ${isDefault ? 'pref-source-row--default' : ''}`}
                >
                  <div className="pref-source-main">
                    <div className="pref-source-icon">
                      <SearchSourceIcon source={src} size={16} />
                    </div>
                    <div className="pref-source-meta">
                      <div className="pref-source-name-row">
                        <span className="pref-source-name">{src.name}</span>
                        {isDefault ? <span className="pref-default-tag">默认</span> : null}
                      </div>
                      <div className="pref-source-url" title={src.urlTemplate}>
                        {src.urlTemplate}
                      </div>
                    </div>
                  </div>
                  <div className="pref-source-actions">
                    <button
                      type="button"
                      className={`secondary-btn secondary-btn--sm ${isDefault ? 'pref-btn-active' : ''}`}
                      disabled={isDefault}
                      aria-label={isDefault ? `${src.name} 当前为默认来源` : `设 ${src.name} 为默认`}
                      onClick={() => onChangePreferredSource(src.id)}
                    >
                      <span>{isDefault ? '当前默认' : '设为默认'}</span>
                    </button>
                    <button
                      type="button"
                      className="icon-btn"
                      disabled={!canMoveUp}
                      title="上移"
                      aria-label={`上移 ${src.name}`}
                      onClick={() => {
                        if (!canMoveUp) return
                        const next = [...searchSources]
                        ;[next[idx - 1], next[idx]] = [next[idx], next[idx - 1]]
                        onUpdateSearchSources(next)
                      }}
                    >
                      <ArrowUp size={14} />
                    </button>
                    <button
                      type="button"
                      className="icon-btn"
                      disabled={!canMoveDown}
                      title="下移"
                      aria-label={`下移 ${src.name}`}
                      onClick={() => {
                        if (!canMoveDown) return
                        const next = [...searchSources]
                        ;[next[idx + 1], next[idx]] = [next[idx], next[idx + 1]]
                        onUpdateSearchSources(next)
                      }}
                    >
                      <ArrowDown size={14} />
                    </button>
                    <button
                      type="button"
                      className="icon-btn"
                      title="编辑"
                      aria-label={`编辑 ${src.name}`}
                      onClick={() => {
                        setSourceEditorMode(src.id)
                        setSourceNameInput(src.name)
                        setSourceUrlInput(src.urlTemplate)
                        setSourceFormError(null)
                      }}
                    >
                      <Pencil size={14} />
                    </button>
                    <button
                      type="button"
                      className="icon-btn"
                      disabled={!canDelete}
                      title={canDelete ? '删除' : '至少保留一个搜索来源'}
                      aria-label={`删除 ${src.name}`}
                      onClick={() => {
                        if (!canDelete) return
                        const next = searchSources.filter((s) => s.id !== src.id)
                        const nextPref =
                          preferredSourceId === src.id ? next[0]?.id : undefined
                        onUpdateSearchSources(next, nextPref)
                        if (sourceEditorMode === src.id) {
                          setSourceEditorMode('closed')
                          setSourceFormError(null)
                        }
                      }}
                    >
                      <Trash2 size={14} />
                    </button>
                  </div>
                </div>
              )
            })}
          </div>
        </div>
      </div>

      {/* Local Credential Management */}
      <div className="section-block">
        <div className="field-row room-cred-row">
          <span className="row-sub">仅清除本机保存的访问凭据，不影响房间内其他人。</span>
          <button type="button" className="secondary-btn" onClick={onClearCredentials}>
            <LogOut size={14} />
            <span>清除本机凭据</span>
          </button>
        </div>
      </div>

      {/* AGPL-3.0 Source & License Footer */}
      <footer className="room-legal-footer" aria-label="许可与源码">
        {safeSourceUrl ? (
          <a
            className="room-source-link"
            href={safeSourceUrl}
            target="_blank"
            rel="noopener noreferrer"
            data-testid="room-source-link"
          >
            源码 · AGPL-3.0
          </a>
        ) : (
          <span data-testid="room-license-text">AGPL-3.0</span>
        )}
      </footer>
    </div>
  )
}
