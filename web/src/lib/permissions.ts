import type { QueueEntry, RoomMember, RoomRole, RoomSettings, UserKind } from '../types/api'

export interface ActorContext {
  userId: string
  kind: UserKind
  role: RoomRole
}

export function isPrivilegedRole(role: RoomRole): boolean {
  return role === 'owner' || role === 'admin'
}

export function getPendingLimit(role: RoomRole, kind: UserKind, settings: RoomSettings): number | null {
  // Per API.md: human owner/admin are unlimited; agent admin is still limited.
  if (kind === 'human' && isPrivilegedRole(role)) {
    return null
  }
  return kind === 'agent' ? settings.max_pending_agent : settings.max_pending_human
}

export function canEnqueue(
  actor: ActorContext,
  pendingCountForUser: number,
  settings: RoomSettings,
): { allowed: boolean; reason?: string } {
  const limit = getPendingLimit(actor.role, actor.kind, settings)
  if (limit !== null && pendingCountForUser >= limit) {
    return {
      allowed: false,
      reason: `已达待播上限（当前 ${pendingCountForUser}/${limit} 首）`,
    }
  }
  return { allowed: true }
}

export function canRetractEntry(
  actor: ActorContext,
  entry: QueueEntry,
  playingEntryId: string | null,
): { allowed: boolean; reason?: string } {
  if (entry.id === playingEntryId) {
    return { allowed: false, reason: '正在播放的曲目请使用切歌' }
  }
  if (isPrivilegedRole(actor.role) || entry.requested_by === actor.userId) {
    return { allowed: true }
  }
  return { allowed: false, reason: '仅房主、管理员或点歌人本人可撤回' }
}

export function canReorderQueue(actor: ActorContext): { allowed: boolean; reason?: string } {
  if (isPrivilegedRole(actor.role)) {
    return { allowed: true }
  }
  return { allowed: false, reason: '仅房主或管理员可调整队列顺序' }
}

export function canDirectSkip(
  actor: ActorContext,
  currentEntry: QueueEntry | null,
): { allowed: boolean; reason?: string } {
  if (!currentEntry) {
    return { allowed: false, reason: '当前没有正在播放的曲目' }
  }
  if (isPrivilegedRole(actor.role) || currentEntry.requested_by === actor.userId) {
    return { allowed: true }
  }
  return { allowed: false, reason: '仅房主、管理员或本曲点歌人可直接切歌' }
}

export function canControlPlayback(actor: ActorContext): { allowed: boolean; reason?: string } {
  if (isPrivilegedRole(actor.role)) {
    return { allowed: true }
  }
  return { allowed: false, reason: '仅房主或管理员可暂停、继续或调整进度' }
}

export function canVoteSkip(
  actor: ActorContext,
  hasCurrentTrack: boolean,
  alreadyVoted: boolean,
): { allowed: boolean; counted: boolean; reason?: string } {
  if (!hasCurrentTrack) {
    return { allowed: false, counted: false, reason: '当前无曲目在播' }
  }
  if (alreadyVoted) {
    return { allowed: false, counted: actor.kind === 'human', reason: '已投切歌票' }
  }
  if (actor.kind === 'agent') {
    return { allowed: true, counted: false, reason: 'AI 成员投票不计入门槛' }
  }
  return { allowed: true, counted: true }
}

export function canViewInviteCode(role: RoomRole): boolean {
  return isPrivilegedRole(role)
}

export function canManageBindings(role: RoomRole): boolean {
  return isPrivilegedRole(role)
}

export function canManageRoom(role: RoomRole): boolean {
  return role === 'owner'
}

export function canChangeMemberRole(actor: ActorContext, target: RoomMember): { allowed: boolean; reason?: string } {
  if (actor.role !== 'owner') {
    return { allowed: false, reason: '仅房主可任免管理员' }
  }
  if (target.user_id === actor.userId || target.role === 'owner') {
    return { allowed: false, reason: '不能修改房主角色' }
  }
  return { allowed: true }
}

export function canKickMember(actor: ActorContext, target: RoomMember): { allowed: boolean; reason?: string } {
  if (actor.role !== 'owner') {
    return { allowed: false, reason: '仅房主可踢出成员' }
  }
  if (target.user_id === actor.userId || target.role === 'owner') {
    return { allowed: false, reason: '不能踢出房主或自己' }
  }
  return { allowed: true }
}

export function canTransferOwnership(actor: ActorContext, target: RoomMember): { allowed: boolean; reason?: string } {
  if (actor.role !== 'owner') {
    return { allowed: false, reason: '仅房主可转让房主权限' }
  }
  if (target.user_id === actor.userId || target.role === 'owner') {
    return { allowed: false, reason: '目标已经是房主' }
  }
  return { allowed: true }
}
