import type {
  ApiErrorResponse,
  ExportFormat,
  HistoryItem,
  HistorySessionsResponse,
  MeResponse,
  OrderMode,
  PlaybackState,
  PlaylistDetailResponse,
  PlaylistItem,
  PlaylistSummary,
  QueueEntry,
  RoomRole,
  RoomSettings,
  RoomSnapshot,
  RoomSummary,
  ServerInfoResponse,
  ServerLyricsResponse,
  ServerTimeResponse,
  Track,
  VoteSkipResponse,
  SourceInfo,
} from '../types/api'

export class MusicGoApiError extends Error {
  readonly status: number
  readonly code: string
  readonly details?: Record<string, unknown>

  constructor(status: number, code: string, message: string, details?: Record<string, unknown>) {
    super(message)
    this.name = 'MusicGoApiError'
    this.status = status
    this.code = code
    this.details = details
  }
}

export function formatApiErrorMessage(err: unknown): string {
  if (err instanceof MusicGoApiError) {
    const details = err.details ?? {}
    switch (err.code) {
      case 'unauthorized':
        return '凭据无效或已吊销，请重新粘贴有效房间链接'
      case 'forbidden':
        return '当前角色没有权限执行此操作'
      case 'invite_invalid':
        return '邀请码无效或已过期，请向房主获取最新邀请码'
      case 'not_found':
        return '房间或条目不存在（可能尚未加入该房间）'
      case 'stale_entry':
        return '歌曲状态已切换，本次操作已自动忽略'
      case 'duplicate_track':
        return '这首歌已在待播队列中，请勿重复点歌'
      case 'queue_limit_exceeded': {
        const limit = typeof details.limit === 'number' ? details.limit : undefined
        return limit !== undefined ? `已达到个人待播上限（最多 ${limit} 首）` : '已达到个人待播上限'
      }
      case 'not_embeddable':
        return '该视频不允许在第三方网页内嵌播放'
      case 'unsupported_url':
        return '无法识别该链接，请换一个链接，或改用歌名搜索'
      case 'rate_limited': {
        const retry =
          typeof details.retry_after_seconds === 'number' ? details.retry_after_seconds : undefined
        return retry !== undefined ? `搜索次数已达上限，请 ${retry} 秒后再试` : '请求过于频繁，请稍后再试'
      }
      case 'youtube_api_key_missing':
        return '服务端未配置 YouTube API 密钥，暂时无法搜索 YouTube 曲目'
      case 'source_error':
        return err.message || '音源服务返回错误，请稍后重试'
      default:
        return err.message || `请求失败（${err.code}）`
    }
  }
  if (err instanceof Error) {
    return err.message
  }
  return '网络请求失败，请检查连接'
}

function makeIdempotencyKey(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return `mg-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

export class MusicGoApiClient {
  private readonly token: string

  constructor(token: string) {
    this.token = token
  }

  private async request<T>(
    path: string,
    options: {
      method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'
      body?: unknown
      idempotent?: boolean
      signal?: AbortSignal
    } = {},
  ): Promise<T> {
    const method = options.method ?? 'GET'
    const headers: Record<string, string> = {
      Authorization: `Bearer ${this.token}`,
    }
    if (options.body !== undefined) {
      headers['Content-Type'] = 'application/json'
    }
    if (options.idempotent) {
      headers['Idempotency-Key'] = makeIdempotencyKey()
    }

    const res = await fetch(path, {
      method,
      headers,
      body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
      signal: options.signal,
      referrerPolicy: 'no-referrer',
    })

    const text = await res.text()
    let data: unknown = null
    if (text) {
      try {
        data = JSON.parse(text)
      } catch {
        data = null
      }
    }

    if (!res.ok) {
      const errBody = data as Partial<ApiErrorResponse> | null
      const code = errBody?.error?.code ?? 'internal'
      const message = errBody?.error?.message ?? `HTTP ${res.status}`
      const details = errBody?.error?.details
      throw new MusicGoApiError(res.status, code, message, details)
    }

    return data as T
  }

  private async requestText(
    path: string,
    signal?: AbortSignal,
  ): Promise<{ text: string; filename: string | null }> {
    const res = await fetch(path, {
      method: 'GET',
      headers: {
        Authorization: `Bearer ${this.token}`,
      },
      signal,
      referrerPolicy: 'no-referrer',
    })
    const text = await res.text()
    if (!res.ok) {
      let data: Partial<ApiErrorResponse> | null = null
      try {
        data = JSON.parse(text) as Partial<ApiErrorResponse>
      } catch {
        data = null
      }
      throw new MusicGoApiError(
        res.status,
        data?.error?.code ?? 'internal',
        data?.error?.message ?? `HTTP ${res.status}`,
        data?.error?.details,
      )
    }
    const disp = res.headers.get('Content-Disposition') ?? ''
    const match = disp.match(/filename="([^"]+)"/)
    return { text, filename: match?.[1] ?? null }
  }

  getTime(signal?: AbortSignal): Promise<ServerTimeResponse> {
    return this.request<ServerTimeResponse>('/v1/time', { signal })
  }

  async getServerInfo(signal?: AbortSignal): Promise<ServerInfoResponse> {
    try {
      const data = await this.request<ServerInfoResponse | { info?: ServerInfoResponse }>('/v1/about', {
        signal,
      })
      if (data && typeof data === 'object' && 'info' in data && data.info) {
        return data.info
      }
      return (data as ServerInfoResponse) ?? {}
    } catch (err) {
      if (err instanceof MusicGoApiError && (err.status === 404 || err.code === 'not_found')) {
        return {}
      }
      throw err
    }
  }

  async getRoomLyrics(
    roomId: string,
    entryId: string,
    signal?: AbortSignal,
  ): Promise<ServerLyricsResponse> {
    const params = new URLSearchParams({ entry_id: entryId })
    const data = await this.request<ServerLyricsResponse>(
      `/v1/rooms/${encodeURIComponent(roomId)}/lyrics?${params.toString()}`,
      { signal },
    )
    return {
      entry_id: data?.entry_id ?? entryId,
      status:
        data?.status === 'found' || data?.status === 'none' || data?.status === 'unavailable'
          ? data.status
          : 'unavailable',
      source: typeof data?.source === 'string' ? data.source : '',
      lines: Array.isArray(data?.lines) ? data.lines : [],
    }
  }

  getMe(signal?: AbortSignal): Promise<MeResponse> {
    return this.request<MeResponse>('/v1/me', { signal })
  }

  async getRooms(signal?: AbortSignal): Promise<RoomSummary[]> {
    const data = await this.request<{ rooms: RoomSummary[] }>('/v1/rooms', {
      signal,
    })
    return Array.isArray(data?.rooms) ? data.rooms : []
  }

  async getRoomSnapshot(roomId: string, signal?: AbortSignal): Promise<RoomSnapshot> {
    const data = await this.request<RoomSnapshot | { room: RoomSnapshot }>(
      `/v1/rooms/${encodeURIComponent(roomId)}`,
      { signal },
    )
    return 'room' in data ? data.room : data
  }

  async joinRoom(roomId: string, inviteCode: string, signal?: AbortSignal): Promise<RoomSnapshot> {
    const data = await this.request<
      RoomSnapshot | { already_member?: boolean; room: RoomSnapshot }
    >(`/v1/rooms/${encodeURIComponent(roomId)}/join`, {
      method: 'POST',
      body: { invite_code: inviteCode },
      signal,
    })
    if ('room' in data) {
      return {
        ...data.room,
        ...(data.already_member !== undefined ? { already_member: data.already_member } : {}),
      }
    }
    return data
  }

  async resolveTrack(url: string): Promise<Track> {
    const data = await this.request<Track | { track: Track }>('/v1/tracks/resolve', {
      method: 'POST',
      body: { url },
    })
    return 'track' in data ? data.track : data
  }

  async getSources(signal?: AbortSignal): Promise<SourceInfo[]> {
    const res = await this.request<{ sources: SourceInfo[] }>('/v1/sources', { signal })
    return Array.isArray(res.sources) ? res.sources.filter((s) => s && s.id && s.name) : []
  }

  /** The address holds no credentials of ours: it's random, and works for this entry only. */
  async getStreamUrl(roomId: string, entryId: string, signal?: AbortSignal): Promise<string> {
    const res = await this.request<{ url: string }>(
      `/v1/rooms/${encodeURIComponent(roomId)}/playback/stream`,
      { method: 'POST', body: { entry_id: entryId }, signal },
    )
    return res.url
  }

  async searchTracks(source: string, query: string, limit = 10, signal?: AbortSignal): Promise<Track[]> {
    const params = new URLSearchParams({
      source,
      q: query,
      limit: String(limit),
    })
    const res = await this.request<{ tracks: Track[] }>(`/v1/tracks/search?${params.toString()}`, {
      signal,
    })
    return Array.isArray(res.tracks) ? res.tracks : []
  }

  enqueueByUrl(roomId: string, url: string, onBehalfOf?: string): Promise<{ entry: QueueEntry }> {
    return this.request<{ entry: QueueEntry }>(`/v1/rooms/${encodeURIComponent(roomId)}/queue`, {
      method: 'POST',
      idempotent: true,
      body: onBehalfOf ? { url, on_behalf_of: onBehalfOf } : { url },
    })
  }

  enqueueByTrackId(
    roomId: string,
    source: string,
    trackId: string,
    onBehalfOf?: string,
  ): Promise<{ entry: QueueEntry }> {
    return this.request<{ entry: QueueEntry }>(`/v1/rooms/${encodeURIComponent(roomId)}/queue`, {
      method: 'POST',
      idempotent: true,
      body: onBehalfOf
        ? { source, track_id: trackId, on_behalf_of: onBehalfOf }
        : { source, track_id: trackId },
    })
  }

  retractEntry(roomId: string, entryId: string): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/queue/${encodeURIComponent(entryId)}`, {
      method: 'DELETE',
      idempotent: true,
    })
  }

  moveEntry(roomId: string, entryId: string, position: number): Promise<unknown> {
    return this.request(
      `/v1/rooms/${encodeURIComponent(roomId)}/queue/${encodeURIComponent(entryId)}/move`,
      {
        method: 'POST',
        idempotent: true,
        body: { position },
      },
    )
  }

  grantDJ(roomId: string, userId: string, durationMinutes: number, coDJ = false): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/djs`, {
      method: 'POST',
      body: { user_id: userId, duration_minutes: durationMinutes, ...(coDJ ? { co_dj: true } : {}) },
    })
  }

  endDJ(roomId: string, userId: string): Promise<unknown> {
    return this.request(
      `/v1/rooms/${encodeURIComponent(roomId)}/djs/${encodeURIComponent(userId)}`,
      { method: 'DELETE' },
    )
  }

  getHistory(roomId: string): Promise<{ items: HistoryItem[] }> {
    return this.request<{ items: HistoryItem[] }>(`/v1/rooms/${encodeURIComponent(roomId)}/history`)
  }

  async getPlayback(roomId: string): Promise<PlaybackState> {
    const data = await this.request<PlaybackState | { playback: PlaybackState; revision?: number }>(
      `/v1/rooms/${encodeURIComponent(roomId)}/playback`,
    )
    return 'playback' in data ? data.playback : data
  }

  skip(roomId: string, entryId: string): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/playback/skip`, {
      method: 'POST',
      idempotent: true,
      body: { entry_id: entryId },
    })
  }

  voteSkip(roomId: string, entryId: string): Promise<VoteSkipResponse> {
    return this.request<VoteSkipResponse>(`/v1/rooms/${encodeURIComponent(roomId)}/playback/vote-skip`, {
      method: 'POST',
      idempotent: true,
      body: { entry_id: entryId },
    })
  }

  reportUnplayable(roomId: string, entryId: string): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/playback/unplayable`, {
      method: 'POST',
      idempotent: true,
      body: { entry_id: entryId },
    })
  }

  pause(roomId: string, entryId?: string | null): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/playback/pause`, {
      method: 'POST',
      idempotent: true,
      body: entryId ? { entry_id: entryId } : {},
    })
  }

  resume(roomId: string, entryId?: string | null): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/playback/resume`, {
      method: 'POST',
      idempotent: true,
      body: entryId ? { entry_id: entryId } : {},
    })
  }

  seek(roomId: string, entryId: string, positionSec: number): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/playback/seek`, {
      method: 'POST',
      idempotent: true,
      body: { entry_id: entryId, position_sec: positionSec },
    })
  }

  reportCompleted(roomId: string, entryId: string): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/playback/completed`, {
      method: 'POST',
      idempotent: true,
      body: { entry_id: entryId },
    })
  }

  resetInvite(roomId: string): Promise<{ invite_code: string }> {
    return this.request<{ invite_code: string }>(`/v1/rooms/${encodeURIComponent(roomId)}/invite/reset`, {
      method: 'POST',
    })
  }

  setMemberRole(roomId: string, userId: string, role: Extract<RoomRole, 'admin' | 'member'>): Promise<unknown> {
    return this.request(
      `/v1/rooms/${encodeURIComponent(roomId)}/members/${encodeURIComponent(userId)}/role`,
      {
        method: 'POST',
        body: { role },
      },
    )
  }

  kickMember(roomId: string, userId: string): Promise<unknown> {
    return this.request(
      `/v1/rooms/${encodeURIComponent(roomId)}/members/${encodeURIComponent(userId)}/kick`,
      {
        method: 'POST',
      },
    )
  }

  transferOwner(roomId: string, userId: string): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/owner/transfer`, {
      method: 'POST',
      body: { user_id: userId },
    })
  }

  updateSettings(
    roomId: string,
    patch: Partial<RoomSettings> & { name?: string; order_mode?: OrderMode },
  ): Promise<unknown> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/settings`, {
      method: 'PATCH',
      body: patch,
    })
  }

  enqueueBatch(
    roomId: string,
    ops: Array<{ op: 'add'; source: string; source_id: string; set?: string }>,
    options?: { ifQueueVersion?: string; dryRun?: boolean },
  ): Promise<{
    applied: boolean
    queue: QueueEntry[]
    queue_version?: string
    results: Array<{ index: number; op: string; ok: boolean; entry?: QueueEntry }>
  }> {
    return this.request(`/v1/rooms/${encodeURIComponent(roomId)}/queue/batch`, {
      method: 'POST',
      idempotent: true,
      body: {
        ops,
        if_queue_version: options?.ifQueueVersion,
        dry_run: options?.dryRun,
      },
    })
  }

  async listPlaylists(signal?: AbortSignal): Promise<PlaylistSummary[]> {
    const res = await this.request<{ playlists?: PlaylistSummary[] }>('/v1/me/playlists', { signal })
    return res.playlists ?? []
  }

  createPlaylist(input: {
    name: string
    description?: string
    items?: Array<{
      track?: Track
      room_id?: string
      entry_id?: string
      room_name?: string
      requested_by_name?: string
    }>
    from_room_history?: { room_id: string; entry_ids: string[] }
  }): Promise<{ playlist: PlaylistSummary; added: number; skipped: number }> {
    return this.request('/v1/me/playlists', {
      method: 'POST',
      body: input,
    })
  }

  getPlaylist(
    playlistId: string,
    options?: { q?: string; limit?: number; cursor?: string; signal?: AbortSignal },
  ): Promise<PlaylistDetailResponse> {
    const params = new URLSearchParams()
    if (options?.q) params.set('q', options.q)
    if (options?.limit) params.set('limit', String(options.limit))
    if (options?.cursor) params.set('cursor', options.cursor)
    const qs = params.toString()
    return this.request(
      `/v1/me/playlists/${encodeURIComponent(playlistId)}${qs ? `?${qs}` : ''}`,
      { signal: options?.signal },
    )
  }

  updatePlaylist(
    playlistId: string,
    patch: { name?: string; description?: string },
  ): Promise<{ playlist: PlaylistSummary }> {
    return this.request(`/v1/me/playlists/${encodeURIComponent(playlistId)}`, {
      method: 'PATCH',
      body: patch,
    })
  }

  deletePlaylist(playlistId: string): Promise<{ deleted: boolean }> {
    return this.request(`/v1/me/playlists/${encodeURIComponent(playlistId)}`, {
      method: 'DELETE',
    })
  }

  addPlaylistItems(
    playlistId: string,
    input: {
      items?: Array<{
        track?: Track
        room_id?: string
        entry_id?: string
        room_name?: string
        requested_by_name?: string
      }>
      from_room_history?: { room_id: string; entry_ids: string[] }
    },
  ): Promise<{ added: number; skipped: number; items: PlaylistItem[] }> {
    return this.request(`/v1/me/playlists/${encodeURIComponent(playlistId)}/items`, {
      method: 'POST',
      body: input,
    })
  }

  removePlaylistItem(playlistId: string, itemId: string): Promise<{ removed: boolean }> {
    return this.request(
      `/v1/me/playlists/${encodeURIComponent(playlistId)}/items/${encodeURIComponent(itemId)}`,
      { method: 'DELETE' },
    )
  }

  getFavorites(options?: {
    q?: string
    limit?: number
    cursor?: string
    signal?: AbortSignal
  }): Promise<PlaylistDetailResponse> {
    const params = new URLSearchParams()
    if (options?.q) params.set('q', options.q)
    if (options?.limit) params.set('limit', String(options.limit))
    if (options?.cursor) params.set('cursor', options.cursor)
    const qs = params.toString()
    return this.request(`/v1/me/favorites${qs ? `?${qs}` : ''}`, { signal: options?.signal })
  }

  favoriteRoomEntry(roomId: string, entryId: string): Promise<{ added: boolean; item: PlaylistItem }> {
    return this.request('/v1/me/favorites', {
      method: 'PUT',
      body: { room_id: roomId, entry_id: entryId },
    })
  }

  favoriteTrack(
    track: Track,
    context?: { room_id?: string; room_name?: string; requested_by_name?: string },
  ): Promise<{ added: boolean; item: PlaylistItem }> {
    return this.request('/v1/me/favorites', {
      method: 'PUT',
      body: {
        track,
        room_id: context?.room_id,
        room_name: context?.room_name,
        requested_by_name: context?.requested_by_name,
      },
    })
  }

  unfavoriteTrack(source: string, sourceId: string): Promise<{ removed: boolean }> {
    const params = new URLSearchParams({ source, source_id: sourceId })
    return this.request(`/v1/me/favorites?${params.toString()}`, {
      method: 'DELETE',
    })
  }

  async checkFavorites(
    tracks: Array<{ source: string; source_id: string }>,
    signal?: AbortSignal,
  ): Promise<string[]> {
    if (tracks.length === 0) return []
    const res = await this.request<{ favorited?: string[] }>('/v1/me/favorites/check', {
      method: 'POST',
      body: { tracks: tracks.slice(0, 200) },
      signal,
    })
    return res.favorited ?? []
  }

  getHistorySessions(
    roomId: string,
    options?: { gapMinutes?: number; limitSessions?: number; before?: string; signal?: AbortSignal },
  ): Promise<HistorySessionsResponse> {
    const params = new URLSearchParams()
    if (options?.gapMinutes) params.set('gap_minutes', String(options.gapMinutes))
    if (options?.limitSessions) params.set('limit_sessions', String(options.limitSessions))
    if (options?.before) params.set('before', options.before)
    const qs = params.toString()
    return this.request(
      `/v1/rooms/${encodeURIComponent(roomId)}/history/sessions${qs ? `?${qs}` : ''}`,
      { signal: options?.signal },
    )
  }

  exportPlaylist(
    playlistId: string,
    format: ExportFormat,
    clean = true,
  ): Promise<{ text: string; filename: string | null }> {
    const params = new URLSearchParams({ format, clean: clean ? '1' : '0' })
    return this.requestText(
      `/v1/me/playlists/${encodeURIComponent(playlistId)}/export?${params.toString()}`,
    )
  }

  exportRoomHistory(
    roomId: string,
    format: ExportFormat,
    options?: { entryIds?: string[]; clean?: boolean },
  ): Promise<{ text: string; filename: string | null }> {
    const params = new URLSearchParams({
      format,
      clean: options?.clean === false ? '0' : '1',
    })
    if (options?.entryIds && options.entryIds.length > 0) {
      params.set('entry_ids', options.entryIds.join(','))
    }
    return this.requestText(
      `/v1/rooms/${encodeURIComponent(roomId)}/history/export?${params.toString()}`,
    )
  }
}

export interface LoadOrJoinRoomResult {
  snapshot: RoomSnapshot
  joined: boolean
}

/**
 * Loads the initial room snapshot; when the server rejects a non-member with 403 forbidden
 * and an invite code was provided, attempts POST /v1/rooms/{id}/join at most once.
 */
export async function loadOrJoinRoomSnapshot(
  client: Pick<MusicGoApiClient, 'getRoomSnapshot' | 'joinRoom'>,
  roomId: string,
  options: {
    inviteCode?: string
    signal?: AbortSignal
    onJoinAttempt?: () => void
  } = {},
): Promise<LoadOrJoinRoomResult> {
  try {
    const snapshot = await client.getRoomSnapshot(roomId, options.signal)
    return { snapshot, joined: false }
  } catch (err) {
    const trimmedInvite = options.inviteCode?.trim()
    if (
      trimmedInvite &&
      !options.signal?.aborted &&
      err instanceof MusicGoApiError &&
      (err.code === 'forbidden' || err.status === 403)
    ) {
      options.onJoinAttempt?.()
      const snapshot = await client.joinRoom(roomId, trimmedInvite, options.signal)
      return { snapshot, joined: true }
    }
    throw err
  }
}
