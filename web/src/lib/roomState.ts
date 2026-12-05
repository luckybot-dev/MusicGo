import type { DJGrant, HistoryItem, QueueEntry, RoomMember, RoomSnapshot, WsEventPayload } from '../types/api'

export interface RoomStoreState {
  snapshot: RoomSnapshot | null
  lastRevision: number
  needsResync: boolean
  kickedSelf?: boolean
}

export const INITIAL_ROOM_STATE: RoomStoreState = {
  snapshot: null,
  lastRevision: 0,
  needsResync: false,
  kickedSelf: false,
}

/**
 * Formats track requester display consistently across current track, queue, and history.
 */
export function formatEntryRequester(
  memberMap: ReadonlyMap<string, RoomMember>,
  requestedBy: string,
  onBehalfOf: string | null,
): string {
  const req = memberMap.get(requestedBy)
  const reqName = req ? `${req.name}${req.kind === 'agent' ? '（AI）' : ''}` : requestedBy
  if (!onBehalfOf) return reqName
  const behalf = memberMap.get(onBehalfOf)
  return `${reqName} · 代 ${behalf?.name ?? onBehalfOf}`
}

/**
 * Parses numeric room settings inputs without letting explicit 0 fall back to defaults.
 */
export function parseSettingNumber(
  raw: string,
  fallback: number,
  min: number,
  max?: number,
): number {
  const trimmed = raw.trim()
  const parsed = trimmed === '' ? null : Number(trimmed)
  const valid = parsed !== null && Number.isFinite(parsed) ? parsed : null
  const value = Math.max(min, valid ?? fallback)
  return max !== undefined ? Math.min(max, value) : value
}

/**
 * Bounded backoff for snapshot resync retries so transient errors never stall recovery.
 */
export function calcResyncRetryMs(retryCount: number): number {
  if (retryCount <= 2) {
    return 250 * Math.max(1, retryCount)
  }
  return Math.min(10000, 1000 * Math.pow(2, retryCount - 3))
}

export function resolveCurrentEntry(snapshot: RoomSnapshot | null): QueueEntry | null {
  if (!snapshot) return null
  if (!snapshot.playback.entry_id || snapshot.playback.status === 'idle') {
    return null
  }
  return snapshot.playback.entry ?? null
}

/** Active DJ grants at `nowMs` (the server drops expired ones a moment later). */
export function activeDJs(snapshot: RoomSnapshot | null, nowMs: number): DJGrant[] {
  return (snapshot?.djs ?? []).filter((g) => Date.parse(g.until) > nowMs)
}

export function getPendingQueue(snapshot: RoomSnapshot | null): QueueEntry[] {
  return snapshot?.queue ?? []
}

export function applySnapshot(snapshot: RoomSnapshot, prev?: RoomStoreState): RoomStoreState {
  if (
    prev?.snapshot &&
    prev.snapshot.id === snapshot.id &&
    snapshot.revision < prev.lastRevision
  ) {
    // Reject stale HTTP snapshots older than already-applied events
    return {
      ...prev,
      needsResync: true,
    }
  }
  return {
    snapshot,
    lastRevision: snapshot.revision,
    needsResync: false,
    kickedSelf: false,
  }
}

function appendHistoryItem(
  history: HistoryItem[],
  endedEntry: QueueEntry | null,
  startedAt: string | null,
  endedIso: string,
): HistoryItem[] {
  if (!endedEntry) return history
  if (history[0]?.entry_id === endedEntry.id) return history
  const item: HistoryItem = {
    entry_id: endedEntry.id,
    track: endedEntry.track,
    requested_by: endedEntry.requested_by,
    on_behalf_of: endedEntry.on_behalf_of ?? null,
    started_at: startedAt ?? endedEntry.queued_at,
    ended_at: endedIso,
  }
  return [item, ...history].slice(0, 100)
}

export function applyWsEvent(
  state: RoomStoreState,
  revision: number,
  payload: WsEventPayload,
  serverNowMs = Date.now(),
  selfUserId?: string,
): RoomStoreState {
  if (!state.snapshot) {
    return { ...state, needsResync: true }
  }
  if (revision <= state.lastRevision) {
    return state
  }

  const hasGap = revision !== state.lastRevision + 1
  const prev = state.snapshot
  const next: RoomSnapshot = { ...prev, revision }
  // Sticky resync flag: continuous follow-up events must not clear a pending snapshot fetch
  let needsResync = Boolean(state.needsResync) || hasGap
  let kickedSelf = Boolean(state.kickedSelf)
  const nowIso = new Date(serverNowMs).toISOString()

  switch (payload.type) {
    case 'room_created': {
      next.name = payload.name
      break
    }

    case 'member_joined': {
      const exists = prev.members.some((m) => m.user_id === payload.user_id)
      if (exists) {
        next.members = prev.members.map((m) =>
          m.user_id === payload.user_id
            ? { ...m, kind: payload.kind, name: payload.name }
            : m,
        )
      } else {
        next.members = [
          ...prev.members,
          {
            user_id: payload.user_id,
            kind: payload.kind,
            name: payload.name,
            role: 'member',
            joined_at: nowIso,
          },
        ]
      }
      break
    }

    case 'member_name_changed': {
      next.members = prev.members.map((m) =>
        m.user_id === payload.user_id ? { ...m, name: payload.name } : m,
      )
      break
    }

    case 'member_kind_changed': {
      next.members = prev.members.map((m) =>
        m.user_id === payload.user_id ? { ...m, kind: payload.kind } : m,
      )
      break
    }

    case 'member_role_changed': {
      next.members = prev.members.map((m) =>
        m.user_id === payload.user_id ? { ...m, role: payload.role } : m,
      )
      break
    }

    case 'member_kicked': {
      const removedSet = new Set(payload.removed_entry_ids ?? [])
      next.members = prev.members.filter((m) => m.user_id !== payload.user_id)
      next.online = prev.online.filter((id) => id !== payload.user_id)
      next.queue = prev.queue.filter((e) => !removedSet.has(e.id))
      next.votes = { ...prev.votes, count: 0, voters: [] }
      if (selfUserId && payload.user_id === selfUserId) {
        kickedSelf = true
        needsResync = false
      }
      break
    }

    case 'owner_transferred': {
      next.members = prev.members.map((m) => {
        if (m.user_id === payload.to_user_id) return { ...m, role: 'owner' }
        if (m.user_id === payload.from_user_id) return { ...m, role: 'admin' }
        return m
      })
      break
    }

    case 'invite_reset': {
      // Only owner/admin receive invite_code via snapshot
      if (prev.invite_code !== undefined) {
        needsResync = true
      }
      break
    }

    case 'settings_changed': {
      const { name, ...rest } = payload.settings
      next.settings = { ...prev.settings, ...rest }
      if (typeof name === 'string' && name) {
        next.name = name
      }
      // Server settings_changed payload may omit room name; always resync snapshot
      needsResync = true
      break
    }

    case 'binding_changed': {
      if (payload.action === 'added') {
        const exists = prev.bindings.some(
          (b) => b.provider === payload.provider && b.external_id === payload.external_id,
        )
        if (!exists) {
          next.bindings = [
            ...prev.bindings,
            { provider: payload.provider, external_id: payload.external_id },
          ]
        }
      } else {
        next.bindings = prev.bindings.filter(
          (b) => !(b.provider === payload.provider && b.external_id === payload.external_id),
        )
      }
      break
    }

    case 'track_enqueued': {
      if (!prev.queue.some((e) => e.id === payload.entry.id)) {
        next.queue = [...prev.queue, payload.entry]
        // Fair mode computes insertion slot dynamically on server; resync when queue already has items
        if (prev.settings.order_mode === 'fair' && prev.queue.length > 0) {
          needsResync = true
        }
      }
      break
    }

    case 'entry_retracted': {
      next.queue = prev.queue.filter((e) => e.id !== payload.entry_id)
      break
    }

    case 'queue_reordered': {
      const { entry_id, from, to } = payload
      if (
        entry_id !== undefined &&
        from !== undefined &&
        to !== undefined &&
        from >= 0 &&
        from < prev.queue.length &&
        to >= 0 &&
        to < prev.queue.length &&
        prev.queue[from]?.id === entry_id
      ) {
        const copy = [...prev.queue]
        const [moved] = copy.splice(from, 1)
        copy.splice(to, 0, moved)
        next.queue = copy
      } else {
        needsResync = true
      }
      break
    }

    case 'dj_granted': {
      const others = (prev.djs ?? []).filter((g) => g.user_id !== payload.user_id)
      next.djs = [
        ...others,
        {
          user_id: payload.user_id,
          granted_by: payload.by,
          since: payload.since,
          until: payload.until,
          max_pending: payload.max_pending,
        },
      ]
      break
    }

    case 'dj_ended': {
      next.djs = (prev.djs ?? []).filter((g) => g.user_id !== payload.user_id)
      break
    }

    case 'playback_started': {
      const entry = payload.entry
      next.queue = prev.queue.filter((e) => e.id !== payload.entry_id)
      next.playback = {
        entry_id: payload.entry_id,
        entry,
        status: 'playing',
        position_sec: 0,
        duration_sec: entry.track.duration_sec,
        base_position_sec: 0,
        base_at: nowIso,
        started_at: nowIso,
      }
      next.votes = { ...prev.votes, count: 0, voters: [] }
      break
    }

    case 'playback_paused': {
      if (prev.playback.entry_id === payload.entry_id) {
        next.playback = {
          ...prev.playback,
          status: 'paused',
          position_sec: payload.position_sec,
          base_position_sec: payload.position_sec,
          base_at: null,
        }
      } else {
        needsResync = true
      }
      break
    }

    case 'playback_resumed': {
      if (prev.playback.entry_id === payload.entry_id) {
        next.playback = {
          ...prev.playback,
          status: 'playing',
          position_sec: payload.position_sec,
          base_position_sec: payload.position_sec,
          base_at: nowIso,
        }
      } else {
        needsResync = true
      }
      break
    }

    case 'playback_seeked': {
      if (prev.playback.entry_id === payload.entry_id) {
        next.playback = {
          ...prev.playback,
          position_sec: payload.position_sec,
          base_position_sec: payload.position_sec,
          base_at: prev.playback.status === 'playing' ? nowIso : null,
        }
      } else {
        needsResync = true
      }
      break
    }

    case 'playback_skipped':
    case 'playback_advanced':
    case 'playback_completed': {
      if (prev.playback.entry && prev.playback.entry.id === payload.entry_id) {
        next.history = appendHistoryItem(
          prev.history,
          prev.playback.entry,
          prev.playback.started_at,
          nowIso,
        )
      }
      next.votes = { ...prev.votes, count: 0, voters: [] }
      break
    }

    case 'playback_idle': {
      next.playback = {
        entry_id: null,
        entry: null,
        status: 'idle',
        position_sec: 0,
        duration_sec: null,
        base_position_sec: 0,
        base_at: null,
        started_at: null,
      }
      next.votes = { ...prev.votes, count: 0, voters: [] }
      break
    }

    case 'vote_recorded': {
      const voter = prev.members.find((m) => m.user_id === payload.user_id)
      const isCountedHuman = !voter || voter.kind === 'human'
      const voters =
        isCountedHuman && !prev.votes.voters.includes(payload.user_id)
          ? [...prev.votes.voters, payload.user_id]
          : prev.votes.voters
      next.votes = {
        count: payload.count,
        threshold: payload.threshold,
        voters,
      }
      break
    }

    case 'presence_changed': {
      next.online = payload.online
      next.votes = {
        ...prev.votes,
        threshold: Math.max(1, Math.ceil(payload.online_humans * prev.settings.vote_ratio)),
      }
      break
    }
  }

  return {
    snapshot: next,
    lastRevision: revision,
    needsResync,
    kickedSelf,
  }
}
