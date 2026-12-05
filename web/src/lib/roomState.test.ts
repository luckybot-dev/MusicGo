import { describe, expect, test } from 'bun:test'
import {
  activeDJs,
  applySnapshot,
  applyWsEvent,
  calcResyncRetryMs,
  formatEntryRequester,
  getPendingQueue,
  parseSettingNumber,
  resolveCurrentEntry,
} from './roomState'
import type { QueueEntry, RoomMember, RoomSnapshot } from '../types/api'

const entryA: QueueEntry = {
  id: 'e_1',
  track: {
    source: 'youtube',
    source_id: 'dQw4w9WgXcQ',
    title: 'Never Gonna Give You Up',
    artist: 'Rick Astley',
    duration_sec: 212,
    cover_url: 'https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg',
    url: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ',
    capabilities: { background_playback: false },
  },
  requested_by: 'u_alice',
  on_behalf_of: null,
  queued_at: '2026-12-02T14:00:00Z',
}

const entryB: QueueEntry = {
  id: 'e_2',
  track: {
    source: 'fake',
    source_id: 't2',
    title: 'Second Song',
    artist: 'Tester',
    duration_sec: 180,
    cover_url: '',
    url: 'fake://track/t2',
    capabilities: { background_playback: true },
  },
  requested_by: 'u_bot',
  on_behalf_of: 'u_alice',
  queued_at: '2026-12-02T14:01:00Z',
}

const entryC: QueueEntry = {
  ...entryB,
  id: 'e_3',
  requested_by: 'u_carol',
  on_behalf_of: null,
}

function makeSnapshot(): RoomSnapshot {
  return {
    id: 'r_1',
    name: 'Friday Room',
    revision: 10,
    created_at: '2026-12-02T13:00:00Z',
    invite_code: 'ABCD1234',
    settings: {
      vote_ratio: 0.5,
      max_pending_human: 5,
      max_pending_agent: 2,
      order_mode: 'fifo',
      auto_advance_grace_seconds: 3,
    },
    members: [
      { user_id: 'u_alice', kind: 'human', name: 'Alice', role: 'owner', joined_at: '2026-12-02T13:00:00Z' },
      { user_id: 'u_bot', kind: 'agent', name: 'MusicBot', role: 'member', joined_at: '2026-12-02T13:01:00Z' },
    ],
    queue: [entryB],
    playback: {
      entry_id: 'e_1',
      entry: entryA,
      status: 'playing',
      position_sec: 15,
      duration_sec: 212,
      base_position_sec: 15,
      base_at: '2026-12-02T14:05:00Z',
      started_at: '2026-12-02T14:04:45Z',
    },
    votes: { threshold: 1, count: 0, voters: [] },
    online: ['u_alice'],
    bindings: [],
    history: [],
  }
}

describe('roomState', () => {
  test('resolveCurrentEntry reads playback.entry and getPendingQueue reads pending queue', () => {
    const snap = makeSnapshot()
    expect(resolveCurrentEntry(snap)?.id).toBe('e_1')
    expect(getPendingQueue(snap).map((e) => e.id)).toEqual(['e_2'])
  })

  test('applies canonical API.md WS events cleanly and detects revision gaps', () => {
    let state = applySnapshot(makeSnapshot())
    const t0 = Date.parse('2026-12-02T14:06:00Z')

    // Duplicate revision ignored
    state = applyWsEvent(state, 10, { type: 'playback_idle' }, t0)
    expect(state.lastRevision).toBe(10)
    expect(state.snapshot?.playback.status).toBe('playing')

    // playback_paused ({ entry_id, position_sec })
    state = applyWsEvent(state, 11, { type: 'playback_paused', entry_id: 'e_1', position_sec: 25 }, t0)
    expect(state.needsResync).toBe(false)
    expect(state.snapshot?.playback.status).toBe('paused')
    expect(state.snapshot?.playback.base_position_sec).toBe(25)
    expect(state.snapshot?.playback.base_at).toBeNull()

    // playback_resumed ({ entry_id, position_sec })
    state = applyWsEvent(state, 12, { type: 'playback_resumed', entry_id: 'e_1', position_sec: 25 }, t0 + 5000)
    expect(state.snapshot?.playback.status).toBe('playing')
    expect(state.snapshot?.playback.base_at).toBe(new Date(t0 + 5000).toISOString())

    // member_joined ({ user_id, kind, name })
    state = applyWsEvent(state, 13, { type: 'member_joined', user_id: 'u_carol', kind: 'human', name: 'Carol' }, t0)
    expect(state.snapshot?.members.find((m) => m.user_id === 'u_carol')?.role).toBe('member')

    // presence_changed ({ online, online_humans }) recalculates threshold
    state = applyWsEvent(state, 14, { type: 'presence_changed', online: ['u_alice', 'u_carol', 'u_bot'], online_humans: 2 }, t0)
    expect(state.snapshot?.votes.threshold).toBe(1)

    // vote_recorded ({ entry_id, user_id, kind, count, threshold })
    state = applyWsEvent(state, 15, {
      type: 'vote_recorded',
      entry_id: 'e_1',
      user_id: 'u_carol',
      kind: 'skip',
      count: 1,
      threshold: 2,
    }, t0)
    expect(state.snapshot?.votes).toEqual({ count: 1, threshold: 2, voters: ['u_carol'] })

    // track_enqueued + queue_reordered + member_kicked
    state = applyWsEvent(state, 16, { type: 'track_enqueued', entry: entryC }, t0)
    expect(state.snapshot?.queue.map((e) => e.id)).toEqual(['e_2', 'e_3'])

    state = applyWsEvent(state, 17, { type: 'queue_reordered', entry_id: 'e_3', from: 1, to: 0 }, t0)
    expect(state.snapshot?.queue.map((e) => e.id)).toEqual(['e_3', 'e_2'])

    state = applyWsEvent(state, 18, { type: 'member_kicked', user_id: 'u_carol', removed_entry_ids: ['e_3'] }, t0)
    expect(state.snapshot?.members.some((m) => m.user_id === 'u_carol')).toBe(false)
    expect(state.snapshot?.queue.map((e) => e.id)).toEqual(['e_2'])
    expect(state.snapshot?.votes.count).toBe(0)

    // owner_transferred ({ from_user_id, to_user_id })
    state = applyWsEvent(state, 19, { type: 'member_role_changed', user_id: 'u_bot', role: 'admin' }, t0)
    state = applyWsEvent(state, 20, { type: 'owner_transferred', from_user_id: 'u_alice', to_user_id: 'u_bot' }, t0)
    expect(state.snapshot?.members.find((m) => m.user_id === 'u_bot')?.role).toBe('owner')
    expect(state.snapshot?.members.find((m) => m.user_id === 'u_alice')?.role).toBe('admin')

    // playback_skipped + playback_started
    state = applyWsEvent(state, 21, { type: 'playback_skipped', entry_id: 'e_1', by: 'u_alice', reason: 'direct' }, t0)
    expect(state.snapshot?.history[0]?.entry_id).toBe('e_1')

    state = applyWsEvent(state, 22, {
      type: 'playback_started',
      entry_id: 'e_2',
      entry: entryB,
      track: entryB.track,
      requested_by: entryB.requested_by,
    }, t0)
    expect(state.snapshot?.playback.entry_id).toBe('e_2')
    expect(state.snapshot?.playback.entry?.id).toBe('e_2')
    expect(state.snapshot?.queue).toEqual([])
    expect(state.needsResync).toBe(false)

    // Revision gap triggers needsResync
    state = applyWsEvent(state, 25, { type: 'playback_idle' }, t0)
    expect(state.needsResync).toBe(true)
    expect(state.snapshot?.playback.status).toBe('idle')
  })

  test('keeps needsResync sticky across consecutive events until fresh snapshot is applied (bugs #1, #2, #6)', () => {
    const base = makeSnapshot()
    base.settings.order_mode = 'fair'
    let state = applySnapshot(base)
    const t0 = Date.parse('2026-12-02T14:06:00Z')

    // 1. Fair-mode enqueue when queue is non-empty sets needsResync
    state = applyWsEvent(state, 11, { type: 'track_enqueued', entry: entryC }, t0)
    expect(state.needsResync).toBe(true)
    expect(state.lastRevision).toBe(11)

    // 2. Subsequent continuous WS events (no gap) must NOT clear needsResync back to false
    state = applyWsEvent(state, 12, { type: 'playback_paused', entry_id: 'e_1', position_sec: 30 }, t0 + 50)
    expect(state.lastRevision).toBe(12)
    expect(state.needsResync).toBe(true)

    state = applyWsEvent(state, 13, { type: 'presence_changed', online: ['u_alice'], online_humans: 1 }, t0 + 100)
    expect(state.lastRevision).toBe(13)
    expect(state.needsResync).toBe(true)

    // 3. Stale HTTP snapshot (revision < lastRevision) must be rejected without rolling back state
    const staleSnap = { ...makeSnapshot(), revision: 11 }
    const afterStale = applySnapshot(staleSnap, state)
    expect(afterStale.lastRevision).toBe(13)
    expect(afterStale.snapshot?.playback.status).toBe('paused')
    expect(afterStale.needsResync).toBe(true)

    // 4. Up-to-date snapshot (revision >= lastRevision) clears needsResync cleanly
    const freshSnap = { ...makeSnapshot(), revision: 13 }
    const afterFresh = applySnapshot(freshSnap, state)
    expect(afterFresh.lastRevision).toBe(13)
    expect(afterFresh.needsResync).toBe(false)

    // 5. settings_changed without room name triggers sticky needsResync as well
    state = applyWsEvent(
      afterFresh,
      14,
      {
        type: 'settings_changed',
        settings: {
          vote_ratio: 0.6,
          max_pending_human: 5,
          max_pending_agent: 2,
          order_mode: 'fifo',
          auto_advance_grace_seconds: 3,
        },
      },
      t0 + 200,
    )
    expect(state.needsResync).toBe(true)
    expect(state.snapshot?.settings.vote_ratio).toBe(0.6)
    state = applyWsEvent(state, 15, { type: 'playback_resumed', entry_id: 'e_1', position_sec: 30 }, t0 + 300)
    expect(state.needsResync).toBe(true)
  })

  test('detects self-kick and formats requester with on_behalf_of consistently (bugs #4, #5)', () => {
    let state = applySnapshot(makeSnapshot())
    const t0 = Date.parse('2026-12-02T14:06:00Z')

    // Kicking another user leaves kickedSelf false
    state = applyWsEvent(state, 11, { type: 'member_kicked', user_id: 'u_bot', removed_entry_ids: ['e_2'] }, t0, 'u_alice')
    expect(state.kickedSelf).toBe(false)

    // Kicking current user raises kickedSelf and avoids wasted resync
    state = applyWsEvent(state, 12, { type: 'member_kicked', user_id: 'u_alice', removed_entry_ids: [] }, t0 + 50, 'u_alice')
    expect(state.kickedSelf).toBe(true)
    expect(state.needsResync).toBe(false)

    // Requester label formatting matches across queue and history
    const members = new Map<string, RoomMember>(
      makeSnapshot().members.map((m) => [m.user_id, m]),
    )
    expect(formatEntryRequester(members, 'u_bot', 'u_alice')).toBe('MusicBot（AI） · 代 Alice')
    expect(formatEntryRequester(members, 'u_alice', null)).toBe('Alice')
  })

  test('preserves explicit zero settings inputs and bounds resync retry backoff (items B, D)', () => {
    expect(parseSettingNumber('0', 2, 0)).toBe(0)
    expect(parseSettingNumber(' 0 ', 3, 0)).toBe(0)
    expect(parseSettingNumber('', 2, 0)).toBe(2)
    expect(parseSettingNumber('not-a-number', 3, 0)).toBe(3)
    expect(parseSettingNumber('0', 0.5, 0.1, 1)).toBe(0.1)
    expect(parseSettingNumber('1.5', 0.5, 0.1, 1)).toBe(1)

    expect(calcResyncRetryMs(1)).toBe(250)
    expect(calcResyncRetryMs(2)).toBe(500)
    expect(calcResyncRetryMs(3)).toBe(1000)
    expect(calcResyncRetryMs(10)).toBe(10000)
  })
})

test('member_name_changed and member_kind_changed update the member in place', () => {
  const base = applySnapshot({
    id: 'r_1',
    revision: 1,
    members: [{ user_id: 'u_x', kind: 'agent', name: 'old', role: 'admin', joined_at: '' }],
    online: [],
    queue: [],
    history: [],
  } as unknown as RoomSnapshot)
  let state = applyWsEvent(base, 2, { type: 'member_name_changed', user_id: 'u_x', name: 'new' }, 0)
  state = applyWsEvent(state, 3, { type: 'member_kind_changed', user_id: 'u_x', kind: 'human' }, 0)
  expect(state.snapshot?.members[0]).toMatchObject({ kind: 'human', name: 'new', role: 'admin' })
})

test('dj_granted / dj_ended keep the DJ list current, and the batch reorder event forces a resync', () => {
  const base = applySnapshot({
    id: 'r_1',
    revision: 1,
    members: [],
    online: [],
    queue: [],
    history: [],
  } as unknown as RoomSnapshot)
  const until = new Date(Date.now() + 3600_000).toISOString()
  let state = applyWsEvent(
    base,
    2,
    { type: 'dj_granted', user_id: 'u_dj', by: 'u_owner', since: '', until, max_pending: 30 },
    0,
  )
  expect(activeDJs(state.snapshot, Date.now()).map((g) => g.user_id)).toEqual(['u_dj'])
  expect(activeDJs(state.snapshot, Date.now() + 7200_000)).toEqual([])
  state = applyWsEvent(state, 3, { type: 'dj_ended', user_id: 'u_dj', by: '', reason: 'expired' }, 0)
  expect(state.snapshot?.djs).toEqual([])
  state = applyWsEvent(state, 4, { type: 'queue_reordered', entry_ids: ['e_1', 'e_2'] }, 0)
  expect(state.needsResync).toBe(true)
})
