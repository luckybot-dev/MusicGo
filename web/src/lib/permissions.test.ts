import { describe, expect, test } from 'bun:test'
import {
  canChangeMemberRole,
  canControlPlayback,
  canDirectSkip,
  canEnqueue,
  canKickMember,
  canManageBindings,
  canManageRoom,
  canReorderQueue,
  canRetractEntry,
  canTransferOwnership,
  canViewInviteCode,
  canVoteSkip,
  getPendingLimit,
} from './permissions'
import type { QueueEntry, RoomMember, RoomSettings } from '../types/api'

const settings: RoomSettings = {
  vote_ratio: 0.5,
  max_pending_human: 5,
  max_pending_agent: 2,
  order_mode: 'fair',
  auto_advance_grace_seconds: 3,
}

const ownEntry: QueueEntry = {
  id: 'e_own',
  track: {
    source: 'fake',
    source_id: '1',
    title: 'Own',
    artist: 'A',
    duration_sec: 100,
    cover_url: '',
    url: 'fake://track/1',
    capabilities: { background_playback: true },
  },
  requested_by: 'u_member',
  on_behalf_of: null,
  queued_at: '2026-12-02T14:00:00Z',
}

const otherEntry: QueueEntry = {
  ...ownEntry,
  id: 'e_other',
  requested_by: 'u_other',
}

const ownerMember: RoomMember = {
  user_id: 'u_owner',
  kind: 'human',
  name: 'Owner',
  role: 'owner',
  joined_at: '2026-12-02T12:00:00Z',
}

const adminMember: RoomMember = {
  user_id: 'u_admin',
  kind: 'human',
  name: 'Admin',
  role: 'admin',
  joined_at: '2026-12-02T12:00:00Z',
}

const regularMember: RoomMember = {
  user_id: 'u_member',
  kind: 'human',
  name: 'Member',
  role: 'member',
  joined_at: '2026-12-02T12:00:00Z',
}

describe('permissions matrix (API.md)', () => {
  test('pending limits: human owner/admin unlimited; agent admin still capped', () => {
    expect(getPendingLimit('owner', 'human', settings)).toBeNull()
    expect(getPendingLimit('admin', 'human', settings)).toBeNull()
    expect(getPendingLimit('member', 'human', settings)).toBe(5)
    expect(getPendingLimit('admin', 'agent', settings)).toBe(2)
    expect(getPendingLimit('member', 'agent', settings)).toBe(2)

    expect(canEnqueue({ userId: 'u_admin', kind: 'human', role: 'admin' }, 99, settings).allowed).toBe(true)
    expect(canEnqueue({ userId: 'u_bot', kind: 'agent', role: 'admin' }, 2, settings).allowed).toBe(false)
    expect(canEnqueue({ userId: 'u_member', kind: 'human', role: 'member' }, 5, settings).allowed).toBe(false)
  })

  test('retract pending entry: owner/admin any, member own only, never playing entry', () => {
    expect(canRetractEntry({ userId: 'u_owner', kind: 'human', role: 'owner' }, otherEntry, 'e_playing').allowed).toBe(true)
    expect(canRetractEntry({ userId: 'u_admin', kind: 'human', role: 'admin' }, otherEntry, 'e_playing').allowed).toBe(true)
    expect(canRetractEntry({ userId: 'u_member', kind: 'human', role: 'member' }, ownEntry, 'e_playing').allowed).toBe(true)
    expect(canRetractEntry({ userId: 'u_member', kind: 'human', role: 'member' }, otherEntry, 'e_playing').allowed).toBe(false)
    expect(canRetractEntry({ userId: 'u_owner', kind: 'human', role: 'owner' }, ownEntry, 'e_own').allowed).toBe(false)
  })

  test('reorder, playback control, direct skip, and vote skip match role matrix', () => {
    expect(canReorderQueue({ userId: 'u_owner', kind: 'human', role: 'owner' }).allowed).toBe(true)
    expect(canReorderQueue({ userId: 'u_admin', kind: 'human', role: 'admin' }).allowed).toBe(true)
    expect(canReorderQueue({ userId: 'u_member', kind: 'human', role: 'member' }).allowed).toBe(false)

    expect(canControlPlayback({ userId: 'u_owner', kind: 'human', role: 'owner' }).allowed).toBe(true)
    expect(canControlPlayback({ userId: 'u_admin', kind: 'human', role: 'admin' }).allowed).toBe(true)
    expect(canControlPlayback({ userId: 'u_member', kind: 'human', role: 'member' }).allowed).toBe(false)

    // Direct skip: member can skip own playing track, not someone else's
    expect(canDirectSkip({ userId: 'u_member', kind: 'human', role: 'member' }, ownEntry).allowed).toBe(true)
    expect(canDirectSkip({ userId: 'u_member', kind: 'human', role: 'member' }, otherEntry).allowed).toBe(false)
    expect(canDirectSkip({ userId: 'u_admin', kind: 'human', role: 'admin' }, otherEntry).allowed).toBe(true)

    // Vote skip: human counted, agent not counted
    expect(canVoteSkip({ userId: 'u_member', kind: 'human', role: 'member' }, true, false)).toEqual({
      allowed: true,
      counted: true,
    })
    expect(canVoteSkip({ userId: 'u_bot', kind: 'agent', role: 'member' }, true, false).counted).toBe(false)
    expect(canVoteSkip({ userId: 'u_member', kind: 'human', role: 'member' }, true, true).allowed).toBe(false)
  })

  test('room administration actions restricted to owner except invite view & bindings', () => {
    expect(canViewInviteCode('owner')).toBe(true)
    expect(canViewInviteCode('admin')).toBe(true)
    expect(canViewInviteCode('member')).toBe(false)

    expect(canManageBindings('admin')).toBe(true)
    expect(canManageBindings('member')).toBe(false)

    expect(canManageRoom('owner')).toBe(true)
    expect(canManageRoom('admin')).toBe(false)
    expect(canManageRoom('member')).toBe(false)

    const ownerActor = { userId: 'u_owner', kind: 'human' as const, role: 'owner' as const }
    const adminActor = { userId: 'u_admin', kind: 'human' as const, role: 'admin' as const }

    expect(canChangeMemberRole(ownerActor, regularMember).allowed).toBe(true)
    expect(canChangeMemberRole(ownerActor, ownerMember).allowed).toBe(false)
    expect(canChangeMemberRole(adminActor, regularMember).allowed).toBe(false)

    expect(canKickMember(ownerActor, adminMember).allowed).toBe(true)
    expect(canKickMember(ownerActor, ownerMember).allowed).toBe(false)
    expect(canKickMember(adminActor, regularMember).allowed).toBe(false)

    expect(canTransferOwnership(ownerActor, adminMember).allowed).toBe(true)
    expect(canTransferOwnership(adminActor, regularMember).allowed).toBe(false)
  })
})
