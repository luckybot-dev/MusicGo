export type UserKind = 'human' | 'agent'
export type RoomRole = 'owner' | 'admin' | 'member'
export type OrderMode = 'fair' | 'fifo'
export type PlaybackStatus = 'playing' | 'paused' | 'idle'

export type ApiErrorCode =
  | 'invalid_request'
  | 'unauthorized'
  | 'forbidden'
  | 'not_found'
  | 'stale_entry'
  | 'duplicate_track'
  | 'already_member'
  | 'invite_invalid'
  | 'queue_limit_exceeded'
  | 'stale_queue'
  | 'batch_rejected'
  | 'not_embeddable'
  | 'unsupported_url'
  | 'rate_limited'
  | 'idempotency_in_progress'
  | 'source_error'
  | 'youtube_api_key_missing'
  | 'internal'

export interface ApiErrorDetail {
  code: ApiErrorCode | string
  message: string
  details?: Record<string, unknown>
}

export interface ApiErrorResponse {
  error: ApiErrorDetail
}

export interface ExternalIdentity {
  provider: string
  external_id: string
}

export interface MeResponse {
  id: string
  kind: UserKind
  name: string
  identities?: ExternalIdentity[]
}

export interface SourceInfo {
  id: string
  name: string
}

export interface TrackCapabilities {
  background_playback: boolean
  /** The server passes the audio on: ask for its address and play it as plain audio. */
  audio_stream?: boolean
  [key: string]: unknown
}

export interface Track {
  source: string
  source_id: string
  title: string
  artist: string
  duration_sec: number | null
  cover_url: string
  url: string
  capabilities: TrackCapabilities
}

export interface QueueEntry {
  id: string
  track: Track
  requested_by: string
  on_behalf_of: string | null
  queued_at: string
  /** Set when the entry belongs to a DJ segment; nobody else's request lands inside one. */
  set_id?: string
}

export interface DJGrant {
  user_id: string
  granted_by: string
  since: string
  until: string
  max_pending: number
}

export interface PlaybackState {
  entry_id: string | null
  entry: QueueEntry | null
  status: PlaybackStatus
  position_sec: number
  duration_sec: number | null
  base_position_sec: number
  base_at: string | null
  started_at: string | null
}

export interface RoomSettings {
  name?: string
  vote_ratio: number
  max_pending_human: number
  max_pending_agent: number
  order_mode: OrderMode
  auto_advance_grace_seconds: number
}

export interface RoomMember {
  user_id: string
  kind: UserKind
  name: string
  role: RoomRole
  joined_at: string
}

export interface VoteState {
  threshold: number
  count: number
  voters: string[]
}

export interface BindingInfo {
  provider: string
  external_id: string
}

export interface HistoryItem {
  entry_id: string
  track: Track
  requested_by: string
  on_behalf_of: string | null
  set_id?: string
  clean_query?: string
  started_at: string
  ended_at: string | null
}

export interface RoomSnapshot {
  id: string
  name: string
  revision: number
  created_at: string
  invite_code?: string
  source_url?: string
  settings: RoomSettings
  members: RoomMember[]
  queue: QueueEntry[]
  playback: PlaybackState
  votes: VoteState
  online: string[]
  bindings: BindingInfo[]
  history: HistoryItem[]
  /** Active DJs (older servers omit it). */
  djs?: DJGrant[]
  queue_version?: string
  already_member?: boolean
}

export interface RoomSummary {
  id: string
  name: string
  revision: number
  role: RoomRole
  kind: UserKind
  playback_status: PlaybackStatus
  current_entry_id: string
}

export interface ServerTimeResponse {
  unix_ms: number
  iso: string
}

export interface ServerInfoResponse {
  source_url?: string
  license?: string
}

export interface LyricWord {
  text: string
  start_ms: number
  end_ms: number
}

export interface ServerLyricLine {
  at_ms: number
  end_ms: number
  text: string
  translation: string
  timed: boolean
  words: LyricWord[]
}

export type ServerLyricsStatus = 'found' | 'none' | 'unavailable'

export interface ServerLyricsResponse {
  entry_id: string
  status: ServerLyricsStatus
  source: string
  lines: ServerLyricLine[]
}

export type PlaylistKind = 'favorites' | 'custom'

export type ExportFormat = 'csv' | 'txt' | 'json'

export type BuiltinSearchSourceId =
  | 'spotify'
  | 'apple_music'
  | 'youtube_music'
  | 'netease'
  | 'qqmusic'

export type ExternalMusicPlatform = BuiltinSearchSourceId | 'original'

export interface ExternalSearchSource {
  id: string
  name: string
  urlTemplate: string
  builtin?: boolean
  icon?: BuiltinSearchSourceId | 'custom'
}

export interface PlaylistSummary {
  id: string
  name: string
  kind: PlaylistKind
  description: string
  item_count: number
  cover_urls: string[]
  created_at: string
  updated_at: string
}

export interface PlaylistItem {
  id: string
  source: string
  source_id: string
  title: string
  artist: string
  duration_sec: number | null
  cover_url: string
  url: string
  clean_query: string
  room_id: string
  room_name: string
  requested_by_name: string
  added_at: string
}

export interface PlaylistDetailResponse {
  playlist: PlaylistSummary
  items: PlaylistItem[]
  next_cursor: string
}

export interface RoomPlayHistoryItem {
  entry_id: string
  set_id?: string
  track: Track
  clean_query: string
  requested_by: string
  requested_by_name: string
  on_behalf_of?: string
  end_reason?: string
  ongoing?: boolean
  started_at: string
  ended_at: string
}

export interface HistorySession {
  session_key: string
  started_at: string
  ended_at: string
  ongoing: boolean
  track_count: number
  dj_sets: string[]
  items: RoomPlayHistoryItem[]
}

export interface HistorySessionsResponse {
  gap_minutes: number
  sessions: HistorySession[]
}

export interface VoteSkipResponse {
  counted: boolean
  count: number
  threshold: number
  skipped: boolean
}

export type WsEventPayload =
  | { type: 'room_created'; name: string; owner: string }
  | { type: 'member_joined'; user_id: string; kind: UserKind; name: string }
  | { type: 'member_name_changed'; user_id: string; name: string }
  | { type: 'member_kind_changed'; user_id: string; kind: UserKind }
  | { type: 'member_role_changed'; user_id: string; role: RoomRole }
  | { type: 'member_kicked'; user_id: string; removed_entry_ids: string[] }
  | { type: 'owner_transferred'; from_user_id: string; to_user_id: string }
  | { type: 'invite_reset' }
  | { type: 'settings_changed'; settings: RoomSettings & { name?: string } }
  | {
      type: 'binding_changed'
      action: 'added' | 'removed'
      provider: string
      external_id: string
    }
  | { type: 'track_enqueued'; entry: QueueEntry }
  | { type: 'entry_retracted'; entry_id: string; by: string; reason: 'retract' | 'kicked' }
  | { type: 'queue_reordered'; entry_id?: string; from?: number; to?: number; entry_ids?: string[] }
  | {
      type: 'dj_granted'
      user_id: string
      by: string
      since: string
      until: string
      max_pending: number
    }
  | { type: 'dj_ended'; user_id: string; by: string; reason: 'revoked' | 'resigned' | 'expired' }
  | {
      type: 'playback_started'
      entry_id: string
      entry: QueueEntry
      track: Track
      requested_by: string
    }
  | { type: 'playback_paused'; entry_id: string; position_sec: number }
  | { type: 'playback_resumed'; entry_id: string; position_sec: number }
  | { type: 'playback_seeked'; entry_id: string; position_sec: number; by: string }
  | {
      type: 'playback_skipped'
      entry_id: string
      by: string
      reason: 'direct' | 'vote' | 'unplayable_vote'
    }
  | { type: 'playback_advanced'; entry_id: string; reason: 'duration_reached' }
  | { type: 'playback_idle' }
  | { type: 'playback_completed'; entry_id: string; by: string }
  | {
      type: 'vote_recorded'
      entry_id: string
      user_id: string
      kind: 'skip' | 'unplayable'
      count: number
      threshold: number
    }
  | { type: 'presence_changed'; online: string[]; online_humans: number }

export type WsEventType = WsEventPayload['type']

export type WsServerMessage =
  | { type: 'hello'; user_id: string; room_id: string; revision: number }
  | { type: 'snapshot'; revision: number; state: RoomSnapshot }
  | { type: 'event'; revision: number; payload: WsEventPayload }
  | { type: 'resumed'; from_revision: number; to_revision: number }
  | { type: 'pong' }
  | {
      type: 'error'
      code?: string
      message?: string
      error?: ApiErrorResponse | ApiErrorDetail
    }
