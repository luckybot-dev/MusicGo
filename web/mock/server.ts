import type {
  HistoryItem,
  MeResponse,
  OrderMode,
  PlaybackState,
  QueueEntry,
  RoomMember,
  RoomRole,
  RoomSettings,
  RoomSnapshot,
  ServerLyricLine,
  ServerLyricsResponse,
  Track,
  WsEventPayload,
} from '../src/types/api'

interface MockUser extends MeResponse {
  token: string
}

interface StoredEvent {
  revision: number
  payload: WsEventPayload
}

interface IdempotencyRecord {
  status: number
  body: unknown
}

const USERS: Record<string, MockUser> = {
  mgt_test_owner: {
    id: 'u_alice',
    kind: 'human',
    name: '林小满',
    token: 'mgt_test_owner',
    identities: [{ provider: 'feishu', external_id: 'ou_alice_01' }],
  },
  mgt_test_admin: {
    id: 'u_bob',
    kind: 'human',
    name: '陈知行',
    token: 'mgt_test_admin',
    identities: [{ provider: 'feishu', external_id: 'ou_bob_02' }],
  },
  mgt_test_member: {
    id: 'u_carol',
    kind: 'human',
    name: '周子墨',
    token: 'mgt_test_member',
    identities: [],
  },
  mgt_test_agent: {
    id: 'u_bot',
    kind: 'agent',
    name: '点歌助手',
    token: 'mgt_test_agent',
    identities: [],
  },
  mgt_test_guest: {
    id: 'u_dave',
    kind: 'human',
    name: '赵明远',
    token: 'mgt_test_guest',
    identities: [],
  },
}

const COVER_SVG_NIGHT =
  'data:image/svg+xml;utf8,' +
  encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" width="600" height="600" viewBox="0 0 600 600">
      <rect width="600" height="600" fill="#172c44"/>
      <circle cx="390" cy="210" r="145" fill="#467aa6"/>
      <circle cx="230" cy="390" r="175" fill="#23496d"/>
      <rect x="72" y="456" width="220" height="14" rx="7" fill="#d9e6f2" fill-opacity="0.8"/>
      <rect x="72" y="488" width="140" height="10" rx="5" fill="#d9e6f2" fill-opacity="0.45"/>
    </svg>`,
  )

const COVER_SVG_WARM =
  'data:image/svg+xml;utf8,' +
  encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" width="600" height="600" viewBox="0 0 600 600">
      <rect width="600" height="600" fill="#3a231c"/>
      <circle cx="300" cy="280" r="165" fill="#b35334"/>
      <circle cx="190" cy="420" r="120" fill="#6f3222"/>
      <rect x="72" y="476" width="190" height="12" rx="6" fill="#f2ded6" fill-opacity="0.8"/>
    </svg>`,
  )

const COVER_SVG_GREEN =
  'data:image/svg+xml;utf8,' +
  encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" width="600" height="600" viewBox="0 0 600 600">
      <rect width="600" height="600" fill="#183028"/>
      <circle cx="330" cy="250" r="150" fill="#367a62"/>
      <circle cx="195" cy="405" r="130" fill="#224c3e"/>
    </svg>`,
  )

const CATALOG: Track[] = [
  {
    source: 'fake',
    source_id: 'rick_astley_demo',
    title: 'Never Gonna Give You Up',
    artist: 'Rick Astley',
    duration_sec: 212,
    cover_url: COVER_SVG_NIGHT,
    url: 'fake://track/rick_astley_demo',
    capabilities: { background_playback: true },
  },
  {
    source: 'fake',
    source_id: 'yoasobi_night',
    title: '夜に駆ける',
    artist: 'YOASOBI',
    duration_sec: 261,
    cover_url: COVER_SVG_WARM,
    url: 'fake://track/yoasobi_night',
    capabilities: { background_playback: true },
  },
  {
    source: 'fake',
    source_id: 'long_title_case',
    title:
      '超长标题测试：深夜电台特别现场版 — この素晴らしい世界に祝福を & Symphony No. 9 in D Minor Op. 125 Movement IV Presto',
    artist: '东京爱乐交响乐团 / Tokyo Philharmonic Orchestra & 特别嘉宾合唱团 feat. 初音ミク',
    duration_sec: 295,
    cover_url: COVER_SVG_WARM,
    url: 'fake://track/long_title_case',
    capabilities: { background_playback: true },
  },
  {
    source: 'fake',
    source_id: 'no_lyrics_ambient',
    title: '雨夜电台纯音测试曲（无歌词占位验证）',
    artist: 'ZXQ-9941 Studio Session',
    duration_sec: 185,
    cover_url: COVER_SVG_GREEN,
    url: 'fake://track/no_lyrics_ambient',
    capabilities: { background_playback: true },
  },
  {
    source: 'youtube',
    source_id: 'M7lc1UVf-VE',
    title: 'YouTube Developers Live: Embedded Player',
    artist: 'Google Developers',
    duration_sec: 1368,
    cover_url: 'https://i.ytimg.com/vi/M7lc1UVf-VE/hqdefault.jpg',
    url: 'https://www.youtube.com/watch?v=M7lc1UVf-VE',
    capabilities: { background_playback: false },
  },
  {
    source: 'youtube',
    source_id: 'LDU_Txk06tM',
    title: 'Crab Rave',
    artist: 'Noisestorm',
    duration_sec: 193,
    cover_url: 'https://i.ytimg.com/vi/LDU_Txk06tM/hqdefault.jpg',
    url: 'https://www.youtube.com/watch?v=LDU_Txk06tM',
    capabilities: { background_playback: false },
  },
  {
    source: 'youtube',
    source_id: 'dQw4w9WgXcQ',
    title: 'Never Gonna Give You Up',
    artist: 'Rick Astley',
    duration_sec: 213,
    cover_url: 'https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg',
    url: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ',
    capabilities: { background_playback: false },
  },
]

interface RoomRuntime {
  id: string
  name: string
  revision: number
  created_at: string
  invite_code: string
  settings: RoomSettings
  members: RoomMember[]
  currentEntry: QueueEntry | null
  queue: QueueEntry[]
  playback: PlaybackState
  voters: Set<string>
  bindings: Array<{ provider: string; external_id: string }>
  history: HistoryItem[]
  events: StoredEvent[]
}

const clients = new Set<{ ws: Bun.ServerWebSocket<{ userId: string; roomId: string; lastRevision: number }>; userId: string }>()
const virtualOnline = new Set<string>()
const idempotency = new Map<string, IdempotencyRecord>()
let nextEntrySeq = 100
let mockSourceUrl = process.env.MOCK_SOURCE_URL ?? ''
let mockLyricsUnavailableRemaining = 0

const MOCK_LYRICS_BY_SOURCE_ID: Record<
  string,
  { source: string; lines: ServerLyricLine[] }
> = {
  rick_astley_demo: {
    source: 'netease',
    lines: [
      {
        at_ms: 14000,
        end_ms: 17800,
        text: "We're no strangers to love",
        translation: '我们对爱并不陌生',
        timed: true,
        words: [
          { text: "We're ", start_ms: 14000, end_ms: 14700 },
          { text: 'no ', start_ms: 14700, end_ms: 15300 },
          { text: 'strangers ', start_ms: 15300, end_ms: 16400 },
          { text: 'to ', start_ms: 16400, end_ms: 16900 },
          { text: 'love', start_ms: 16900, end_ms: 17800 },
        ],
      },
      {
        at_ms: 18000,
        end_ms: 22200,
        text: 'You know the rules and so do I',
        translation: '你懂其中规则，我也同样明白',
        timed: true,
        words: [
          { text: 'You ', start_ms: 18000, end_ms: 18500 },
          { text: 'know ', start_ms: 18500, end_ms: 19100 },
          { text: 'the ', start_ms: 19100, end_ms: 19500 },
          { text: 'rules ', start_ms: 19500, end_ms: 20300 },
          { text: 'and ', start_ms: 20300, end_ms: 20700 },
          { text: 'so ', start_ms: 20700, end_ms: 21200 },
          { text: 'do ', start_ms: 21200, end_ms: 21600 },
          { text: 'I', start_ms: 21600, end_ms: 22200 },
        ],
      },
      {
        at_ms: 22500,
        end_ms: 26800,
        text: "A full commitment's what I'm thinking of",
        translation: '我心中所想的是一份全心全意的承诺',
        timed: true,
        words: [
          { text: 'A ', start_ms: 22500, end_ms: 22900 },
          { text: 'full ', start_ms: 22900, end_ms: 23500 },
          { text: "commitment's ", start_ms: 23500, end_ms: 24700 },
          { text: 'what ', start_ms: 24700, end_ms: 25200 },
          { text: "I'm ", start_ms: 25200, end_ms: 25600 },
          { text: 'thinking ', start_ms: 25600, end_ms: 26300 },
          { text: 'of', start_ms: 26300, end_ms: 26800 },
        ],
      },
      {
        at_ms: 27000,
        end_ms: 31500,
        text: "You wouldn't get this from any other guy",
        translation: '这份心意你不会从别人那里得到',
        timed: true,
        words: [
          { text: 'You ', start_ms: 27000, end_ms: 27500 },
          { text: "wouldn't ", start_ms: 27500, end_ms: 28400 },
          { text: 'get ', start_ms: 28400, end_ms: 28900 },
          { text: 'this ', start_ms: 28900, end_ms: 29400 },
          { text: 'from ', start_ms: 29400, end_ms: 29900 },
          { text: 'any ', start_ms: 29900, end_ms: 30400 },
          { text: 'other ', start_ms: 30400, end_ms: 30900 },
          { text: 'guy', start_ms: 30900, end_ms: 31500 },
        ],
      },
      {
        at_ms: 42000,
        end_ms: 46000,
        text: 'Never gonna give you up',
        translation: '绝不会放弃你',
        timed: true,
        words: [
          { text: 'Never ', start_ms: 42000, end_ms: 42800 },
          { text: 'gonna ', start_ms: 42800, end_ms: 43600 },
          { text: 'give ', start_ms: 43600, end_ms: 44400 },
          { text: 'you ', start_ms: 44400, end_ms: 45100 },
          { text: 'up', start_ms: 45100, end_ms: 46000 },
        ],
      },
    ],
  },
  yoasobi_night: {
    source: 'netease',
    lines: [
      {
        at_ms: 8000,
        end_ms: 12400,
        text: '沈むように溶けてゆくように',
        translation: '仿佛沉没一般 仿佛消融一般',
        timed: true,
        words: [
          { text: '沈む', start_ms: 8000, end_ms: 8800 },
          { text: 'ように', start_ms: 8800, end_ms: 9700 },
          { text: '溶けて', start_ms: 9700, end_ms: 10600 },
          { text: 'ゆく', start_ms: 10600, end_ms: 11300 },
          { text: 'ように', start_ms: 11300, end_ms: 12400 },
        ],
      },
      {
        at_ms: 12600,
        end_ms: 17500,
        text: '二人だけの空が広がる夜に',
        translation: '在只属于二人的天空延展开来的夜晚',
        timed: true,
        words: [
          { text: '二人', start_ms: 12600, end_ms: 13500 },
          { text: 'だけの', start_ms: 13500, end_ms: 14500 },
          { text: '空が', start_ms: 14500, end_ms: 15400 },
          { text: '広がる', start_ms: 15400, end_ms: 16500 },
          { text: '夜に', start_ms: 16500, end_ms: 17500 },
        ],
      },
      {
        at_ms: 18000,
        end_ms: 23000,
        text: '「さよなら」だけだった',
        translation: '只留下了一句「再见」',
        timed: true,
        words: [
          { text: '「さよ', start_ms: 18000, end_ms: 19300 },
          { text: 'なら」', start_ms: 19300, end_ms: 20500 },
          { text: 'だけ', start_ms: 20500, end_ms: 21700 },
          { text: 'だった', start_ms: 21700, end_ms: 23000 },
        ],
      },
      {
        at_ms: 23400,
        end_ms: 28500,
        text: 'その一言で全てが分かった',
        translation: '仅那寥寥一语 便让我明白了全部',
        timed: true,
        words: [
          { text: 'その', start_ms: 23400, end_ms: 24300 },
          { text: '一言で', start_ms: 24300, end_ms: 25700 },
          { text: '全てが', start_ms: 25700, end_ms: 27000 },
          { text: '分かった', start_ms: 27000, end_ms: 28500 },
        ],
      },
    ],
  },
  line_only_demo: {
    source: 'lrclib',
    lines: [
      {
        at_ms: 5000,
        end_ms: 10000,
        text: '夜风吹过安静的站台',
        translation: '',
        timed: false,
        words: [],
      },
      {
        at_ms: 10000,
        end_ms: 16000,
        text: '远处的灯火慢慢亮起来',
        translation: '',
        timed: false,
        words: [],
      },
      {
        at_ms: 16000,
        end_ms: 22000,
        text: '列车穿过雨后的长街',
        translation: '',
        timed: false,
        words: [],
      },
    ],
  },
}

function buildMockLyricsResponse(entry: QueueEntry): ServerLyricsResponse {
  if (mockLyricsUnavailableRemaining > 0) {
    mockLyricsUnavailableRemaining -= 1
    return {
      entry_id: entry.id,
      status: 'unavailable',
      source: '',
      lines: [],
    }
  }
  const hit = MOCK_LYRICS_BY_SOURCE_ID[entry.track.source_id]
  if (!hit) {
    return {
      entry_id: entry.id,
      status: 'none',
      source: '',
      lines: [],
    }
  }
  return {
    entry_id: entry.id,
    status: 'found',
    source: hit.source,
    lines: hit.lines,
  }
}

function createDefaultRoom(): RoomRuntime {
  const now = new Date().toISOString()
  const current: QueueEntry = {
    id: 'e_1',
    track: CATALOG[0],
    requested_by: 'u_bot',
    on_behalf_of: 'u_alice',
    queued_at: '2026-12-02T14:20:00.000Z',
  }
  const q1: QueueEntry = {
    id: 'e_2',
    track: CATALOG[1],
    requested_by: 'u_bob',
    on_behalf_of: null,
    queued_at: '2026-12-02T14:21:00.000Z',
  }
  const q2: QueueEntry = {
    id: 'e_3',
    track: CATALOG[5],
    requested_by: 'u_carol',
    on_behalf_of: null,
    queued_at: '2026-12-02T14:22:00.000Z',
  }
  return {
    id: 'r_musicgo',
    name: '周五晚点歌房',
    revision: 12,
    created_at: '2026-12-02T12:00:00.000Z',
    invite_code: 'MG882026',
    settings: {
      name: '周五晚点歌房',
      vote_ratio: 0.5,
      max_pending_human: 5,
      max_pending_agent: 2,
      order_mode: 'fair',
      auto_advance_grace_seconds: 3,
    },
    members: [
      { user_id: 'u_alice', kind: 'human', name: '林小满', role: 'owner', joined_at: '2026-12-02T12:00:00Z' },
      { user_id: 'u_bob', kind: 'human', name: '陈知行', role: 'admin', joined_at: '2026-12-02T12:05:00Z' },
      { user_id: 'u_carol', kind: 'human', name: '周子墨', role: 'member', joined_at: '2026-12-02T12:10:00Z' },
      { user_id: 'u_bot', kind: 'agent', name: '点歌助手', role: 'member', joined_at: '2026-12-02T12:12:00Z' },
    ],
    currentEntry: current,
    queue: [q1, q2],
    playback: {
      entry_id: current.id,
      entry: current,
      status: 'playing',
      position_sec: 18,
      duration_sec: current.track.duration_sec,
      base_position_sec: 18,
      base_at: now,
      started_at: now,
    },
    voters: new Set<string>(['u_carol']),
    bindings: [{ provider: 'feishu', external_id: 'oc_friday_music_01' }],
    history: [
      {
        entry_id: 'e_0',
        track: CATALOG[3],
        requested_by: 'u_bob',
        on_behalf_of: null,
        started_at: '2026-12-02T14:10:00Z',
        ended_at: '2026-12-02T14:13:05Z',
      },
      {
        entry_id: 'e_h1',
        track: CATALOG[1],
        requested_by: 'u_bot',
        on_behalf_of: 'u_carol',
        started_at: '2026-12-02T14:04:00Z',
        ended_at: '2026-12-02T14:08:21Z',
      },
    ],
    events: [],
  }
}

let room = createDefaultRoom()

function getOnlineUserIds(): string[] {
  const ids = new Set<string>(virtualOnline)
  for (const c of clients) {
    ids.add(c.userId)
  }
  return Array.from(ids)
}

function countOnlineHumans(): number {
  const onlineSet = new Set(getOnlineUserIds())
  let humans = 0
  for (const m of room.members) {
    if (m.kind === 'human' && onlineSet.has(m.user_id)) humans++
  }
  return humans
}

function calcThreshold(): number {
  return Math.max(1, Math.ceil(Math.max(1, countOnlineHumans()) * room.settings.vote_ratio))
}

function computePosition(pb: PlaybackState): number {
  if (pb.status === 'idle' || !pb.entry_id) return 0
  if (pb.status === 'paused' || !pb.base_at) return pb.base_position_sec
  const elapsed = Math.max(0, (Date.now() - Date.parse(pb.base_at)) / 1000)
  const raw = pb.base_position_sec + elapsed
  return pb.duration_sec !== null ? Math.min(raw, pb.duration_sec) : raw
}

function makeSnapshot(forRole?: RoomRole): RoomSnapshot {
  const pos = computePosition(room.playback)
  const playbackCopy: PlaybackState = {
    ...room.playback,
    position_sec: pos,
    entry: room.currentEntry,
  }
  const canSeeInvite = forRole === 'owner' || forRole === 'admin'
  return {
    id: room.id,
    name: room.name,
    revision: room.revision,
    created_at: room.created_at,
    ...(canSeeInvite ? { invite_code: room.invite_code } : {}),
    settings: { ...room.settings },
    members: [...room.members],
    queue: [...room.queue],
    playback: playbackCopy,
    votes: {
      threshold: calcThreshold(),
      count: room.voters.size,
      voters: Array.from(room.voters),
    },
    online: getOnlineUserIds(),
    bindings: [...room.bindings],
    history: [...room.history],
  }
}

function emitEvent(payload: WsEventPayload): void {
  room.revision += 1
  const ev: StoredEvent = { revision: room.revision, payload }
  room.events.push(ev)
  if (room.events.length > 200) room.events.shift()
  const serialized = JSON.stringify({ type: 'event', revision: ev.revision, payload: ev.payload })
  for (const c of clients) {
    try {
      c.ws.send(serialized)
    } catch {
      // ignore
    }
  }
}

type AdvanceTrigger =
  | { type: 'skipped'; by: string; reason: 'direct' | 'vote' | 'unplayable_vote' }
  | { type: 'completed'; by: string }

function advanceToNext(trigger: AdvanceTrigger): void {
  const prevEntry = room.currentEntry
  if (prevEntry) {
    room.history.unshift({
      entry_id: prevEntry.id,
      track: prevEntry.track,
      requested_by: prevEntry.requested_by,
      on_behalf_of: prevEntry.on_behalf_of,
      started_at: room.playback.started_at ?? room.playback.base_at ?? new Date().toISOString(),
      ended_at: new Date().toISOString(),
    })
    if (trigger.type === 'skipped') {
      emitEvent({
        type: 'playback_skipped',
        entry_id: prevEntry.id,
        by: trigger.by,
        reason: trigger.reason,
      })
    } else {
      emitEvent({
        type: 'playback_completed',
        entry_id: prevEntry.id,
        by: trigger.by,
      })
    }
  }
  room.voters.clear()
  const next = room.queue.shift() ?? null
  room.currentEntry = next
  if (next) {
    const startedIso = new Date().toISOString()
    room.playback = {
      entry_id: next.id,
      entry: next,
      status: 'playing',
      position_sec: 0,
      duration_sec: next.track.duration_sec,
      base_position_sec: 0,
      base_at: startedIso,
      started_at: startedIso,
    }
    emitEvent({
      type: 'playback_started',
      entry_id: next.id,
      entry: next,
      track: next.track,
      requested_by: next.requested_by,
    })
  } else {
    room.playback = {
      entry_id: null,
      entry: null,
      status: 'idle',
      position_sec: 0,
      duration_sec: null,
      base_position_sec: 0,
      base_at: null,
      started_at: null,
    }
    emitEvent({
      type: 'playback_idle',
    })
  }
}

function jsonError(status: number, code: string, message: string, details?: Record<string, unknown>): Response {
  return Response.json({ error: { code, message, ...(details ? { details } : {}) } }, { status })
}

function authFromReq(req: Request): MockUser | null {
  const auth = req.headers.get('authorization') ?? ''
  const token = auth.startsWith('Bearer ') ? auth.slice(7).trim() : ''
  return USERS[token] ?? null
}

function memberRole(userId: string): RoomRole | null {
  return room.members.find((m) => m.user_id === userId)?.role ?? null
}

function findOrMakeTrack(body: { url?: string; source?: string; track_id?: string }): Track | null {
  if (body.source && body.track_id) {
    const found = CATALOG.find((t) => t.source === body.source && t.source_id === body.track_id)
    if (found) return found
    if (body.source === 'fake') {
      return {
        source: 'fake',
        source_id: body.track_id,
        title: `测试曲目 ${body.track_id}`,
        artist: 'Mock Artist',
        duration_sec: 180,
        cover_url: COVER_SVG_NIGHT,
        url: `fake://track/${body.track_id}`,
        capabilities: { background_playback: true },
      }
    }
    return null
  }
  const rawUrl = (body.url ?? '').trim()
  if (!rawUrl) return null
  if (rawUrl.startsWith('fake://track/')) {
    const u = new URL(rawUrl.replace('fake://', 'http://fake.local/'))
    const id = u.pathname.replace(/^\/track\//, '') || 'custom'
    const existing = CATALOG.find((t) => t.source === 'fake' && t.source_id === id)
    if (existing && !u.search) return existing
    const dur = u.searchParams.get('duration')
    return {
      source: 'fake',
      source_id: id,
      title: u.searchParams.get('title') || `Fake Track (${id})`,
      artist: u.searchParams.get('artist') || 'Mock Artist',
      duration_sec: dur ? Number(dur) : 180,
      cover_url: COVER_SVG_GREEN,
      url: rawUrl,
      capabilities: { background_playback: true },
    }
  }
  const ytMatch = rawUrl.match(/(?:v=|youtu\.be\/|embed\/)([A-Za-z0-9_-]{6,})/)
  if (ytMatch) {
    const vid = ytMatch[1]
    const known = CATALOG.find((t) => t.source === 'youtube' && t.source_id === vid)
    if (known) return known
    return {
      source: 'youtube',
      source_id: vid,
      title: `YouTube Video (${vid})`,
      artist: 'YouTube',
      duration_sec: 240,
      cover_url: `https://i.ytimg.com/vi/${vid}/hqdefault.jpg`,
      url: `https://www.youtube.com/watch?v=${vid}`,
      capabilities: { background_playback: false },
    }
  }
  return null
}

const port = Number(process.env.MOCK_PORT || 8871)

const server = Bun.serve<{ userId: string; roomId: string; lastRevision: number }>({
  hostname: '127.0.0.1',
  port,
  async fetch(req, srv) {
    const url = new URL(req.url)
    const path = url.pathname

    // WebSocket upgrade
    if (path === `/v1/rooms/${room.id}/ws`) {
      const token = url.searchParams.get('token') ?? ''
      const user = USERS[token]
      if (!user || !memberRole(user.id)) {
        return jsonError(401, 'unauthorized', 'invalid token')
      }
      const lastRevision = Number(url.searchParams.get('last_revision') ?? '0') || 0
      const ok = srv.upgrade(req, { data: { userId: user.id, roomId: room.id, lastRevision } })
      return ok ? undefined : new Response('Upgrade failed', { status: 400 })
    }

    // Mock control helper strictly for automated E2E / screenshot capture
    if (path === '/__mock/scenario' && req.method === 'POST') {
      const body = (await req.json()) as {
        preset?: string
        source_url?: string
        unavailable_count?: number
      }
      if (typeof body.source_url === 'string') {
        mockSourceUrl = body.source_url
      }
      if (typeof body.unavailable_count === 'number') {
        mockLyricsUnavailableRemaining = Math.max(0, Math.floor(body.unavailable_count))
      }
      if (body.preset === 'reset') {
        virtualOnline.clear()
        mockLyricsUnavailableRemaining = 0
        room = createDefaultRoom()
      } else if (body.preset === 'lyrics-timed-ja') {
        virtualOnline.clear()
        mockLyricsUnavailableRemaining = 0
        const entry: QueueEntry = {
          id: `e_${++nextEntrySeq}`,
          track: CATALOG[1],
          requested_by: 'u_alice',
          on_behalf_of: null,
          queued_at: new Date().toISOString(),
        }
        const nowIso = new Date().toISOString()
        room.currentEntry = entry
        room.playback = {
          entry_id: entry.id,
          entry,
          status: 'paused',
          position_sec: 14.8,
          duration_sec: entry.track.duration_sec,
          base_position_sec: 14.8,
          base_at: null,
          started_at: nowIso,
        }
        emitEvent({
          type: 'playback_started',
          entry_id: entry.id,
          entry,
          track: entry.track,
          requested_by: entry.requested_by,
        })
        emitEvent({
          type: 'playback_paused',
          entry_id: entry.id,
          position_sec: 14.8,
        })
      } else if (body.preset === 'lyrics-line-only') {
        virtualOnline.clear()
        mockLyricsUnavailableRemaining = 0
        const track: Track = {
          source: 'fake',
          source_id: 'line_only_demo',
          title: '晚风站台',
          artist: '海港电台',
          duration_sec: 180,
          cover_url: COVER_SVG_NIGHT,
          url: 'fake://track/line_only_demo',
          capabilities: { background_playback: true },
        }
        const entry: QueueEntry = {
          id: `e_${++nextEntrySeq}`,
          track,
          requested_by: 'u_bob',
          on_behalf_of: null,
          queued_at: new Date().toISOString(),
        }
        const nowIso = new Date().toISOString()
        room.currentEntry = entry
        room.playback = {
          entry_id: entry.id,
          entry,
          status: 'paused',
          position_sec: 12.5,
          duration_sec: track.duration_sec,
          base_position_sec: 12.5,
          base_at: null,
          started_at: nowIso,
        }
        emitEvent({
          type: 'playback_started',
          entry_id: entry.id,
          entry,
          track,
          requested_by: entry.requested_by,
        })
        emitEvent({
          type: 'playback_paused',
          entry_id: entry.id,
          position_sec: 12.5,
        })
      } else if (body.preset === 'lyrics-unavailable') {
        virtualOnline.clear()
        mockLyricsUnavailableRemaining = body.unavailable_count ?? 1
        const entry: QueueEntry = {
          id: `e_${++nextEntrySeq}`,
          track: CATALOG[1],
          requested_by: 'u_alice',
          on_behalf_of: null,
          queued_at: new Date().toISOString(),
        }
        const nowIso = new Date().toISOString()
        room.currentEntry = entry
        room.playback = {
          entry_id: entry.id,
          entry,
          status: 'paused',
          position_sec: 14.8,
          duration_sec: entry.track.duration_sec,
          base_position_sec: 14.8,
          base_at: null,
          started_at: nowIso,
        }
        emitEvent({
          type: 'playback_started',
          entry_id: entry.id,
          entry,
          track: entry.track,
          requested_by: entry.requested_by,
        })
        emitEvent({
          type: 'playback_paused',
          entry_id: entry.id,
          position_sec: 14.8,
        })
      } else if (body.preset === 'idle') {
        virtualOnline.add('u_bob')
        virtualOnline.add('u_carol')
        room.voters.clear()
        room.queue = []
        room.currentEntry = null
        room.playback = {
          entry_id: null,
          entry: null,
          status: 'idle',
          position_sec: 0,
          duration_sec: null,
          base_position_sec: 0,
          base_at: null,
          started_at: null,
        }
        emitEvent({
          type: 'playback_idle',
        })
        emitEvent({
          type: 'presence_changed',
          online: getOnlineUserIds(),
          online_humans: countOnlineHumans(),
        })
      } else if (body.preset === 'no-lyrics') {
        virtualOnline.clear()
        const entry: QueueEntry = {
          id: `e_${++nextEntrySeq}`,
          track: CATALOG[3],
          requested_by: 'u_bob',
          on_behalf_of: null,
          queued_at: new Date().toISOString(),
        }
        const nowIso = new Date().toISOString()
        room.currentEntry = entry
        room.playback = {
          entry_id: entry.id,
          entry,
          status: 'playing',
          position_sec: 12,
          duration_sec: entry.track.duration_sec,
          base_position_sec: 12,
          base_at: nowIso,
          started_at: nowIso,
        }
        emitEvent({
          type: 'playback_started',
          entry_id: entry.id,
          entry,
          track: entry.track,
          requested_by: entry.requested_by,
        })
      } else if (body.preset === 'long-title') {
        virtualOnline.clear()
        const entry: QueueEntry = {
          id: `e_${++nextEntrySeq}`,
          track: CATALOG[2],
          requested_by: 'u_bot',
          on_behalf_of: 'u_alice',
          queued_at: new Date().toISOString(),
        }
        const nowIso = new Date().toISOString()
        room.currentEntry = entry
        room.playback = {
          entry_id: entry.id,
          entry,
          status: 'playing',
          position_sec: 45,
          duration_sec: entry.track.duration_sec,
          base_position_sec: 45,
          base_at: nowIso,
          started_at: nowIso,
        }
        emitEvent({
          type: 'playback_started',
          entry_id: entry.id,
          entry,
          track: entry.track,
          requested_by: entry.requested_by,
        })
      } else if (body.preset === 'youtube') {
        // Keep u_bob + u_carol online so 1 unplayable report records 1/2 vote without immediate skip
        virtualOnline.add('u_bob')
        virtualOnline.add('u_carol')
        const entry: QueueEntry = {
          id: `e_${++nextEntrySeq}`,
          track: CATALOG[4],
          requested_by: 'u_alice',
          on_behalf_of: null,
          queued_at: new Date().toISOString(),
        }
        const nowIso = new Date().toISOString()
        room.voters.clear()
        room.currentEntry = entry
        room.playback = {
          entry_id: entry.id,
          entry,
          status: 'playing',
          position_sec: 5,
          duration_sec: entry.track.duration_sec,
          base_position_sec: 5,
          base_at: nowIso,
          started_at: nowIso,
        }
        emitEvent({
          type: 'playback_started',
          entry_id: entry.id,
          entry,
          track: entry.track,
          requested_by: entry.requested_by,
        })
        emitEvent({
          type: 'presence_changed',
          online: getOnlineUserIds(),
          online_humans: countOnlineHumans(),
        })
      }
      return Response.json({ ok: true, revision: room.revision })
    }

    if (path === '/v1/time' && req.method === 'GET') {
      const now = new Date()
      return Response.json({ unix_ms: now.getTime(), iso: now.toISOString() })
    }

    if (path === '/v1/about' && req.method === 'GET') {
      return Response.json({
        source_url: mockSourceUrl,
        license: 'AGPL-3.0',
      })
    }

    const user = authFromReq(req)
    if (!user) {
      return jsonError(401, 'unauthorized', 'missing or invalid token')
    }

    if (path === '/v1/me' && req.method === 'GET') {
      return Response.json({ id: user.id, kind: user.kind, name: user.name, identities: user.identities })
    }

    if (path === '/v1/rooms' && req.method === 'GET') {
      const role = memberRole(user.id)
      return Response.json({
        rooms: role
          ? [
              {
                id: room.id,
                name: room.name,
                revision: room.revision,
                role,
                kind: user.kind,
                playback_status: room.playback.status,
                current_entry_id: room.currentEntry?.id ?? '',
              },
            ]
          : [],
      })
    }

    if (path === '/v1/tracks/resolve' && req.method === 'POST') {
      const body = (await req.json()) as { url?: string }
      if ((body.url ?? '').includes('not_embeddable')) {
        return jsonError(422, 'not_embeddable', 'video cannot be embedded')
      }
      const track = findOrMakeTrack(body)
      if (!track) {
        return jsonError(422, 'unsupported_url', 'unsupported url', { url: body.url })
      }
      return Response.json({ track })
    }

    if (path === '/v1/tracks/search' && req.method === 'GET') {
      const q = (url.searchParams.get('q') ?? '').trim()
      if (q === '__rate_limit') {
        return jsonError(429, 'rate_limited', 'too many searches', { retry_after_seconds: 42 })
      }
      if (q === '__missing_key') {
        return jsonError(503, 'youtube_api_key_missing', 'YOUTUBE_API_KEY not configured')
      }
      const lower = q.toLowerCase()
      const tracks = CATALOG.filter(
        (t) =>
          !lower ||
          t.title.toLowerCase().includes(lower) ||
          t.artist.toLowerCase().includes(lower) ||
          t.source_id.toLowerCase().includes(lower),
      )
      return Response.json({ tracks })
    }

    const role = memberRole(user.id)
    if (!role && !path.endsWith('/join')) {
      if (path === `/v1/rooms/${room.id}` || path.startsWith(`/v1/rooms/${room.id}/`)) {
        return jsonError(403, 'forbidden', '不是房间成员')
      }
      return jsonError(404, 'not_found', 'room not found')
    }

    const idemKey = req.headers.get('idempotency-key')
    const fullIdemKey = idemKey ? `${user.id}:${req.method}:${path}:${idemKey}` : null
    if (fullIdemKey && idempotency.has(fullIdemKey)) {
      const cached = idempotency.get(fullIdemKey)!
      return Response.json(cached.body, {
        status: cached.status,
        headers: { 'Idempotent-Replay': 'true' },
      })
    }

    const respondIdem = (status: number, body: unknown): Response => {
      if (fullIdemKey && status >= 200 && status < 300) {
        idempotency.set(fullIdemKey, { status, body })
      }
      return Response.json(body, { status })
    }

    if (path === `/v1/rooms/${room.id}` && req.method === 'GET') {
      return Response.json({ room: makeSnapshot(role!) })
    }

    if (path === `/v1/rooms/${room.id}/lyrics` && req.method === 'GET') {
      const entryId = (url.searchParams.get('entry_id') ?? '').trim()
      if (!entryId) {
        return jsonError(400, 'invalid_request', 'missing entry_id')
      }
      const targetEntry =
        room.currentEntry?.id === entryId
          ? room.currentEntry
          : room.queue.find((e) => e.id === entryId) ?? null
      if (!targetEntry) {
        return jsonError(404, 'not_found', 'entry not found in room')
      }
      return Response.json(buildMockLyricsResponse(targetEntry))
    }

    if (path === `/v1/rooms/${room.id}/join` && req.method === 'POST') {
      const body = (await req.json()) as { invite_code?: string }
      if (role) {
        return Response.json({ already_member: true, room: makeSnapshot(role) })
      }
      if (body.invite_code !== room.invite_code) {
        return jsonError(403, 'invite_invalid', 'invalid invite code')
      }
      const newMember: RoomMember = {
        user_id: user.id,
        kind: user.kind,
        name: user.name,
        role: 'member',
        joined_at: new Date().toISOString(),
      }
      room.members.push(newMember)
      emitEvent({
        type: 'member_joined',
        user_id: user.id,
        kind: user.kind,
        name: user.name,
      })
      return Response.json({ already_member: false, room: makeSnapshot('member') })
    }

    if (path === `/v1/rooms/${room.id}/queue` && req.method === 'POST') {
      const body = (await req.json()) as {
        url?: string
        source?: string
        track_id?: string
        on_behalf_of?: string
      }
      if (body.url?.includes('not_embeddable')) {
        return jsonError(422, 'not_embeddable', 'not embeddable')
      }
      const track = findOrMakeTrack(body)
      if (!track) {
        return jsonError(422, 'unsupported_url', 'unsupported url', { url: body.url })
      }
      const existing = room.queue.find(
        (e) => e.track.source === track.source && e.track.source_id === track.source_id,
      )
      if (existing) {
        return jsonError(409, 'duplicate_track', 'duplicate track', { existing_entry: existing })
      }
      const pendingByUser = room.queue.filter((e) => e.requested_by === user.id).length
      const limit =
        user.kind === 'human' && (role === 'owner' || role === 'admin')
          ? null
          : user.kind === 'agent'
            ? room.settings.max_pending_agent
            : room.settings.max_pending_human
      if (limit !== null && pendingByUser >= limit) {
        return jsonError(422, 'queue_limit_exceeded', 'pending queue limit exceeded', { limit })
      }
      const entry: QueueEntry = {
        id: `e_${++nextEntrySeq}`,
        track,
        requested_by: user.id,
        on_behalf_of: user.kind === 'agent' ? (body.on_behalf_of ?? null) : null,
        queued_at: new Date().toISOString(),
      }
      if (!room.currentEntry) {
        const nowIso = new Date().toISOString()
        room.currentEntry = entry
        room.playback = {
          entry_id: entry.id,
          entry,
          status: 'playing',
          position_sec: 0,
          duration_sec: entry.track.duration_sec,
          base_position_sec: 0,
          base_at: nowIso,
          started_at: nowIso,
        }
        emitEvent({
          type: 'playback_started',
          entry_id: entry.id,
          entry,
          track: entry.track,
          requested_by: entry.requested_by,
        })
      } else {
        room.queue.push(entry)
        emitEvent({ type: 'track_enqueued', entry })
      }
      return respondIdem(200, { entry })
    }

    const retractMatch = path.match(new RegExp(`^/v1/rooms/${room.id}/queue/(e_[^/]+)$`))
    if (retractMatch && req.method === 'DELETE') {
      const entryId = retractMatch[1]
      if (room.currentEntry?.id === entryId) {
        return jsonError(409, 'stale_entry', 'cannot retract playing entry')
      }
      const idx = room.queue.findIndex((e) => e.id === entryId)
      if (idx < 0) return jsonError(404, 'not_found', 'entry not found')
      const entry = room.queue[idx]
      if (role !== 'owner' && role !== 'admin' && entry.requested_by !== user.id) {
        return jsonError(403, 'forbidden', 'forbidden')
      }
      room.queue.splice(idx, 1)
      emitEvent({ type: 'entry_retracted', entry_id: entryId, by: user.id, reason: 'retract' })
      return respondIdem(200, { ok: true })
    }

    const moveMatch = path.match(new RegExp(`^/v1/rooms/${room.id}/queue/(e_[^/]+)/move$`))
    if (moveMatch && req.method === 'POST') {
      if (role !== 'owner' && role !== 'admin') {
        return jsonError(403, 'forbidden', 'forbidden')
      }
      const entryId = moveMatch[1]
      const body = (await req.json()) as { position?: number }
      const idx = room.queue.findIndex((e) => e.id === entryId)
      if (idx < 0) return jsonError(404, 'not_found', 'entry not found')
      const target = Math.max(0, Math.min(room.queue.length - 1, Number(body.position ?? 0)))
      const [item] = room.queue.splice(idx, 1)
      room.queue.splice(target, 0, item)
      emitEvent({ type: 'queue_reordered', entry_id: entryId, from: idx, to: target })
      return respondIdem(200, { ok: true })
    }

    if (path === `/v1/rooms/${room.id}/playback/pause` && req.method === 'POST') {
      if (role !== 'owner' && role !== 'admin') return jsonError(403, 'forbidden', 'forbidden')
      if (!room.currentEntry) return jsonError(409, 'stale_entry', 'nothing to pause')
      const pos = computePosition(room.playback)
      room.playback = {
        ...room.playback,
        status: 'paused',
        position_sec: pos,
        base_position_sec: pos,
        base_at: null,
      }
      emitEvent({
        type: 'playback_paused',
        entry_id: room.currentEntry.id,
        position_sec: pos,
      })
      return respondIdem(200, { ok: true })
    }

    if (path === `/v1/rooms/${room.id}/playback/resume` && req.method === 'POST') {
      if (role !== 'owner' && role !== 'admin') return jsonError(403, 'forbidden', 'forbidden')
      if (!room.currentEntry) return jsonError(409, 'stale_entry', 'nothing to resume')
      room.playback = {
        ...room.playback,
        status: 'playing',
        base_at: new Date().toISOString(),
      }
      emitEvent({
        type: 'playback_resumed',
        entry_id: room.currentEntry.id,
        position_sec: room.playback.position_sec,
      })
      return respondIdem(200, { ok: true })
    }

    if (path === `/v1/rooms/${room.id}/playback/seek` && req.method === 'POST') {
      if (role !== 'owner' && role !== 'admin') return jsonError(403, 'forbidden', 'forbidden')
      const body = (await req.json()) as { entry_id?: string; position_sec?: number }
      if (!room.currentEntry || body.entry_id !== room.currentEntry.id) {
        return jsonError(409, 'stale_entry', 'stale entry')
      }
      const pos = Math.max(0, Number(body.position_sec ?? 0))
      room.playback = {
        ...room.playback,
        position_sec: pos,
        base_position_sec: pos,
        base_at: room.playback.status === 'playing' ? new Date().toISOString() : null,
      }
      emitEvent({
        type: 'playback_seeked',
        entry_id: room.currentEntry.id,
        position_sec: pos,
        by: user.id,
      })
      return respondIdem(200, { ok: true })
    }

    if (path === `/v1/rooms/${room.id}/playback/skip` && req.method === 'POST') {
      const body = (await req.json()) as { entry_id?: string }
      if (!room.currentEntry || body.entry_id !== room.currentEntry.id) {
        return jsonError(409, 'stale_entry', 'stale entry')
      }
      if (role !== 'owner' && role !== 'admin' && room.currentEntry.requested_by !== user.id) {
        return jsonError(403, 'forbidden', 'forbidden')
      }
      advanceToNext({ type: 'skipped', by: user.id, reason: 'direct' })
      return respondIdem(200, { ok: true })
    }

    if (path === `/v1/rooms/${room.id}/playback/vote-skip` && req.method === 'POST') {
      const body = (await req.json()) as { entry_id?: string }
      if (!room.currentEntry || body.entry_id !== room.currentEntry.id) {
        return jsonError(409, 'stale_entry', 'stale entry')
      }
      const counted = user.kind === 'human'
      if (counted) room.voters.add(user.id)
      const threshold = calcThreshold()
      const count = room.voters.size
      if (count >= threshold) {
        advanceToNext({ type: 'skipped', by: user.id, reason: 'vote' })
        return respondIdem(200, { counted, count, threshold, skipped: true })
      }
      emitEvent({
        type: 'vote_recorded',
        entry_id: room.currentEntry.id,
        user_id: user.id,
        kind: 'skip',
        count,
        threshold,
      })
      return respondIdem(200, { counted, count, threshold, skipped: false })
    }

    if (path === `/v1/rooms/${room.id}/playback/unplayable` && req.method === 'POST') {
      const body = (await req.json()) as { entry_id?: string }
      if (!room.currentEntry || body.entry_id !== room.currentEntry.id) {
        return jsonError(409, 'stale_entry', 'stale entry')
      }
      if (user.kind === 'human') room.voters.add(user.id)
      const threshold = calcThreshold()
      const count = room.voters.size
      if (count >= threshold) {
        advanceToNext({ type: 'skipped', by: user.id, reason: 'unplayable_vote' })
      } else {
        emitEvent({
          type: 'vote_recorded',
          entry_id: room.currentEntry.id,
          user_id: user.id,
          kind: 'unplayable',
          count,
          threshold,
        })
      }
      return respondIdem(200, { ok: true })
    }

    if (path === `/v1/rooms/${room.id}/playback/completed` && req.method === 'POST') {
      const body = (await req.json()) as { entry_id?: string }
      if (!room.currentEntry || body.entry_id !== room.currentEntry.id) {
        return jsonError(409, 'stale_entry', 'stale entry')
      }
      advanceToNext({ type: 'completed', by: user.id })
      return respondIdem(200, { ok: true })
    }

    if (path === `/v1/rooms/${room.id}/invite/reset` && req.method === 'POST') {
      if (role !== 'owner') return jsonError(403, 'forbidden', 'forbidden')
      room.invite_code = Math.random().toString(36).slice(2, 10).toUpperCase()
      emitEvent({ type: 'invite_reset' })
      return Response.json({ invite_code: room.invite_code })
    }

    if (path === `/v1/rooms/${room.id}/settings` && req.method === 'PATCH') {
      if (role !== 'owner') return jsonError(403, 'forbidden', 'forbidden')
      const body = (await req.json()) as Partial<RoomSettings> & { name?: string; order_mode?: OrderMode }
      if (typeof body.name === 'string' && body.name.trim()) {
        room.name = body.name.trim()
        room.settings.name = room.name
      }
      room.settings = { ...room.settings, ...body }
      emitEvent({ type: 'settings_changed', settings: { ...room.settings, name: room.name } })
      return Response.json({ ok: true })
    }

    const roleMatch = path.match(new RegExp(`^/v1/rooms/${room.id}/members/(u_[^/]+)/role$`))
    if (roleMatch && req.method === 'POST') {
      if (role !== 'owner') return jsonError(403, 'forbidden', 'forbidden')
      const targetId = roleMatch[1]
      const body = (await req.json()) as { role?: 'admin' | 'member' }
      const target = room.members.find((m) => m.user_id === targetId)
      if (!target || target.role === 'owner' || !body.role) {
        return jsonError(400, 'invalid_request', 'invalid member target')
      }
      target.role = body.role
      emitEvent({ type: 'member_role_changed', user_id: targetId, role: body.role })
      return Response.json({ ok: true })
    }

    const kickMatch = path.match(new RegExp(`^/v1/rooms/${room.id}/members/(u_[^/]+)/kick$`))
    if (kickMatch && req.method === 'POST') {
      if (role !== 'owner') return jsonError(403, 'forbidden', 'forbidden')
      const targetId = kickMatch[1]
      const target = room.members.find((m) => m.user_id === targetId)
      if (!target || target.role === 'owner') {
        return jsonError(400, 'invalid_request', 'cannot kick owner')
      }
      room.members = room.members.filter((m) => m.user_id !== targetId)
      const removed_entry_ids: string[] = []
      room.queue = room.queue.filter((e) => {
        if (e.requested_by === targetId) {
          removed_entry_ids.push(e.id)
          return false
        }
        return true
      })
      room.voters.clear()
      emitEvent({ type: 'member_kicked', user_id: targetId, removed_entry_ids })
      return Response.json({ ok: true })
    }

    if (path === `/v1/rooms/${room.id}/owner/transfer` && req.method === 'POST') {
      if (role !== 'owner') return jsonError(403, 'forbidden', 'forbidden')
      const body = (await req.json()) as { user_id?: string }
      const target = room.members.find((m) => m.user_id === body.user_id)
      if (!target || target.role === 'owner') {
        return jsonError(400, 'invalid_request', 'invalid transfer target')
      }
      for (const m of room.members) {
        if (m.user_id === user.id) m.role = 'admin'
        if (m.user_id === target.user_id) m.role = 'owner'
      }
      emitEvent({
        type: 'owner_transferred',
        from_user_id: user.id,
        to_user_id: target.user_id,
      })
      return Response.json({ ok: true })
    }

    return jsonError(404, 'not_found', `unknown route ${req.method} ${path}`)
  },
  websocket: {
    open(ws) {
      const { userId, roomId, lastRevision } = ws.data
      const entry = { ws, userId }
      clients.add(entry)
      ws.send(
        JSON.stringify({
          type: 'hello',
          user_id: userId,
          room_id: roomId,
          revision: room.revision,
        }),
      )

      const oldest = room.events[0]?.revision ?? room.revision
      if (lastRevision > 0 && lastRevision >= oldest - 1 && lastRevision <= room.revision) {
        for (const ev of room.events) {
          if (ev.revision > lastRevision) {
            ws.send(JSON.stringify({ type: 'event', revision: ev.revision, payload: ev.payload }))
          }
        }
        ws.send(JSON.stringify({ type: 'resumed', from_revision: lastRevision, to_revision: room.revision }))
      } else {
        const role = memberRole(userId) ?? 'member'
        ws.send(JSON.stringify({ type: 'snapshot', revision: room.revision, state: makeSnapshot(role) }))
      }
      emitEvent({
        type: 'presence_changed',
        online: getOnlineUserIds(),
        online_humans: countOnlineHumans(),
      })
    },
    message(ws, raw) {
      try {
        const msg = JSON.parse(String(raw)) as { type?: string; last_revision?: number }
        if (msg.type === 'ping') {
          ws.send(JSON.stringify({ type: 'pong' }))
        } else if (msg.type === 'sync') {
          // Per API.md: mid-stream sync always replies with a complete snapshot
          const role = memberRole(ws.data.userId) ?? 'member'
          ws.send(JSON.stringify({ type: 'snapshot', revision: room.revision, state: makeSnapshot(role) }))
        }
      } catch {
        // ignore
      }
    },
    close(ws) {
      for (const c of clients) {
        if (c.ws === ws) {
          clients.delete(c)
          break
        }
      }
      emitEvent({
        type: 'presence_changed',
        online: getOnlineUserIds(),
        online_humans: countOnlineHumans(),
      })
    },
  },
})

console.log(`MusicGo mock server listening on http://127.0.0.1:${server.port}`)
