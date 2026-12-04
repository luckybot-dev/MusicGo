export interface RoomCredentials {
  roomId: string
  token: string
}

export interface ParsedEntryInput {
  roomId?: string
  token?: string
  inviteCode?: string
}

const STORAGE_KEY = 'musicgo.credentials.v1'

function parseKeyValueFragment(raw: string): URLSearchParams {
  const trimmed = raw.replace(/^[#?]+/, '')
  return new URLSearchParams(trimmed)
}

/**
 * Parses room and token credentials from a full URL, relative URL, or raw fragment.
 * Supports:
 *   - ?room=r_123#token=mgt_abc
 *   - #room=r_123&token=mgt_abc
 *   - ?room=r_123#mgt_abc
 *   - /rooms/r_123#token=mgt_abc
 */
export function parseCredentialsFromInput(rawInput: string): ParsedEntryInput {
  const input = rawInput.trim()
  if (!input) {
    return {}
  }

  let pathname = ''
  let search = ''
  let hash = ''

  if (/^https?:\/\//i.test(input)) {
    try {
      const parsed = new URL(input)
      pathname = parsed.pathname
      search = parsed.search
      hash = parsed.hash
    } catch {
      return {}
    }
  } else if (input.includes('#') || input.includes('?') || input.startsWith('/')) {
    const hashIdx = input.indexOf('#')
    const beforeHash = hashIdx >= 0 ? input.slice(0, hashIdx) : input
    hash = hashIdx >= 0 ? input.slice(hashIdx) : ''
    const qIdx = beforeHash.indexOf('?')
    pathname = qIdx >= 0 ? beforeHash.slice(0, qIdx) : beforeHash
    search = qIdx >= 0 ? beforeHash.slice(qIdx) : ''
  } else if (input.includes('=')) {
    hash = input
  } else if (input.startsWith('mgt_')) {
    return { token: input }
  } else if (input.startsWith('r_')) {
    return { roomId: input }
  }

  const searchParams = parseKeyValueFragment(search)
  const hashRaw = hash.replace(/^#+/, '')
  const hashParams = parseKeyValueFragment(hashRaw)

  let token = hashParams.get('token') || undefined
  if (!token && hashRaw && !hashRaw.includes('=') && hashRaw.startsWith('mgt_')) {
    token = hashRaw
  }
  if (!token) {
    // Defensive fallback if someone pasted a link with token in query
    token = searchParams.get('token') || undefined
  }

  let roomId = hashParams.get('room') || searchParams.get('room') || undefined
  if (!roomId && pathname) {
    const match = pathname.match(/\/rooms\/(r_[A-Za-z0-9_-]+)/)
    if (match) {
      roomId = match[1]
    }
  }

  const inviteCode =
    hashParams.get('invite') ||
    hashParams.get('invite_code') ||
    searchParams.get('invite') ||
    searchParams.get('invite_code') ||
    undefined

  return {
    roomId: roomId?.trim() || undefined,
    token: token?.trim() || undefined,
    inviteCode: inviteCode?.trim() || undefined,
  }
}

export function loadStoredCredentials(): Partial<RoomCredentials> {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as Partial<RoomCredentials>
    return {
      roomId: typeof parsed.roomId === 'string' && parsed.roomId ? parsed.roomId : undefined,
      token: typeof parsed.token === 'string' && parsed.token ? parsed.token : undefined,
    }
  } catch {
    return {}
  }
}

export function saveStoredCredentials(creds: Partial<RoomCredentials>): void {
  try {
    const existing = loadStoredCredentials()
    const next: Partial<RoomCredentials> = {
      roomId: creds.roomId ?? existing.roomId,
      token: creds.token ?? existing.token,
    }
    if (!next.roomId && !next.token) {
      window.localStorage.removeItem(STORAGE_KEY)
      return
    }
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(next))
  } catch {
    // Ignore storage failures in restricted modes
  }
}

export function clearStoredCredentials(): void {
  try {
    window.localStorage.removeItem(STORAGE_KEY)
  } catch {
    // Ignore
  }
}

/**
 * Reads credentials from window.location, immediately scrubs the hash (and any token query param)
 * from the browser address bar without triggering navigation, and persists locally.
 */
export function consumeBrowserUrlCredentials(): Partial<RoomCredentials> & { inviteCode?: string } {
  const parsed = parseCredentialsFromInput(window.location.href)
  const hasUrlHash = window.location.hash.length > 0
  const url = new URL(window.location.href)
  const hadQueryToken = url.searchParams.has('token')

  if (parsed.token || parsed.roomId) {
    saveStoredCredentials({ roomId: parsed.roomId, token: parsed.token })
  }

  if (hasUrlHash || hadQueryToken) {
    url.hash = ''
    url.searchParams.delete('token')
    const cleanUrl = `${url.pathname}${url.search}`
    window.history.replaceState(null, '', cleanUrl || '/')
  }

  const stored = loadStoredCredentials()
  return {
    roomId: parsed.roomId ?? stored.roomId,
    token: parsed.token ?? stored.token,
    inviteCode: parsed.inviteCode,
  }
}

export function buildShareRoomUrl(origin: string, roomId: string, token?: string): string {
  const base = `${origin}/rooms/${encodeURIComponent(roomId)}`
  return token ? `${base}#token=${encodeURIComponent(token)}` : base
}
