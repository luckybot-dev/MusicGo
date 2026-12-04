import { describe, expect, test } from 'bun:test'
import { buildRoomWsUrl, calcReconnectDelayMs, RoomWsClient, type WebSocketLike } from './wsClient'
import type { RoomSnapshot } from '../types/api'

class FakeSocket implements WebSocketLike {
  readyState = 0
  onopen: ((ev: unknown) => void) | null = null
  onmessage: ((ev: { data: string }) => void) | null = null
  onerror: ((ev: unknown) => void) | null = null
  onclose: ((ev: { code?: number; reason?: string }) => void) | null = null
  sent: string[] = []
  closed = false

  constructor(readonly url: string) {}

  open(): void {
    this.readyState = 1
    this.onopen?.({})
  }

  receive(payload: unknown): void {
    this.onmessage?.({ data: JSON.stringify(payload) })
  }

  triggerClose(code = 1006, reason = 'drop'): void {
    this.readyState = 3
    this.onclose?.({ code, reason })
  }

  send(data: string): void {
    this.sent.push(data)
  }

  close(code?: number, reason?: string): void {
    this.closed = true
    this.readyState = 3
    this.onclose?.({ code, reason })
  }
}

const sampleSnapshot: RoomSnapshot = {
  id: 'r_1',
  name: 'Room',
  revision: 42,
  created_at: '2026-12-02T12:00:00Z',
  settings: {
    vote_ratio: 0.5,
    max_pending_human: 5,
    max_pending_agent: 2,
    order_mode: 'fair',
    auto_advance_grace_seconds: 3,
  },
  members: [],
  queue: [],
  playback: {
    entry_id: null,
    entry: null,
    status: 'idle',
    position_sec: 0,
    duration_sec: null,
    base_position_sec: 0,
    base_at: null,
    started_at: null,
  },
  votes: { threshold: 1, count: 0, voters: [] },
  online: [],
  bindings: [],
  history: [],
}

describe('wsClient', () => {
  test('buildRoomWsUrl omits last_revision on initial 0 and includes it on resume', () => {
    expect(buildRoomWsUrl('ws://127.0.0.1:8870', 'r_1', 'mgt_secret', 0)).toBe(
      'ws://127.0.0.1:8870/v1/rooms/r_1/ws?token=mgt_secret',
    )
    expect(buildRoomWsUrl('ws://127.0.0.1:8870', 'r_1', 'mgt_secret', 42)).toBe(
      'ws://127.0.0.1:8870/v1/rooms/r_1/ws?token=mgt_secret&last_revision=42',
    )
  })

  test('reconnects after disconnect with last_revision and handles resumed events', async () => {
    const sockets: FakeSocket[] = []
    const statuses: string[] = []
    const events: number[] = []
    const resumedRanges: Array<[number, number]> = []

    const client = new RoomWsClient({
      wsBaseUrl: 'ws://127.0.0.1:8870',
      roomId: 'r_1',
      token: 'mgt_abc',
      baseReconnectDelayMs: 10,
      maxReconnectDelayMs: 20,
      pingIntervalMs: 50000,
      createWebSocket: (url) => {
        const s = new FakeSocket(url)
        sockets.push(s)
        return s
      },
      onStatusChange: (st) => statuses.push(st),
      onEvent: (rev) => events.push(rev),
      onResumed: (fromRev, toRev) => {
        resumedRanges.push([fromRev, toRev])
      },
    })

    client.connect()
    expect(sockets.length).toBe(1)
    expect(sockets[0].url).toBe('ws://127.0.0.1:8870/v1/rooms/r_1/ws?token=mgt_abc')

    sockets[0].open()
    sockets[0].receive({ type: 'hello', user_id: 'u_1', room_id: 'r_1', revision: 42 })
    sockets[0].receive({ type: 'snapshot', revision: 42, state: sampleSnapshot })
    sockets[0].receive({
      type: 'event',
      revision: 43,
      payload: { type: 'presence_changed', online: ['u_1'], online_humans: 1 },
    })
    expect(client.getLastRevision()).toBe(43)

    // Drop connection -> should reconnect with last_revision=43
    sockets[0].triggerClose(1006)
    await new Promise((r) => setTimeout(r, 40))

    expect(sockets.length).toBe(2)
    expect(sockets[1].url).toBe('ws://127.0.0.1:8870/v1/rooms/r_1/ws?token=mgt_abc&last_revision=43')

    sockets[1].open()
    sockets[1].receive({ type: 'hello', user_id: 'u_1', room_id: 'r_1', revision: 44 })
    sockets[1].receive({ type: 'event', revision: 44, payload: { type: 'playback_idle' } })
    sockets[1].receive({ type: 'resumed', from_revision: 43, to_revision: 44 })

    expect(events).toEqual([43, 44])
    expect(resumedRanges).toEqual([[43, 44]])
    expect(client.getLastRevision()).toBe(44)
    expect(statuses).toContain('reconnecting')
    expect(statuses[statuses.length - 1]).toBe('connected')

    client.disconnect()
  })

  test('stops reconnecting on unauthorized close code 4401', async () => {
    const sockets: FakeSocket[] = []
    let lastStatus = ''

    const client = new RoomWsClient({
      wsBaseUrl: 'ws://127.0.0.1:8870',
      roomId: 'r_1',
      token: 'mgt_bad',
      baseReconnectDelayMs: 10,
      createWebSocket: (url) => {
        const s = new FakeSocket(url)
        sockets.push(s)
        return s
      },
      onStatusChange: (st) => {
        lastStatus = st
      },
    })

    client.connect()
    sockets[0].triggerClose(4401, 'unauthorized')
    await new Promise((r) => setTimeout(r, 30))

    expect(sockets.length).toBe(1)
    expect(lastStatus).toBe('unauthorized')
    client.disconnect()
  })

  test('manual reconnect during CONNECTING closes superseded socket cleanly and isolates ping loop (bug #3)', async () => {
    const sockets: FakeSocket[] = []
    const statuses: string[] = []

    const client = new RoomWsClient({
      wsBaseUrl: 'ws://127.0.0.1:8870',
      roomId: 'r_1',
      token: 'mgt_abc',
      pingIntervalMs: 25,
      baseReconnectDelayMs: 10,
      maxReconnectDelayMs: 20,
      createWebSocket: (url) => {
        const s = new FakeSocket(url)
        sockets.push(s)
        return s
      },
      onStatusChange: (st) => statuses.push(st),
    })

    client.connect()
    expect(sockets.length).toBe(1)
    const staleSocket = sockets[0]
    const savedOnClose = staleSocket.onclose

    // User clicks "立即重连" while first socket is still CONNECTING
    client.connect()
    expect(sockets.length).toBe(2)
    expect(staleSocket.closed).toBe(true)

    // New socket connects and starts ping loop
    sockets[1].open()
    expect(statuses[statuses.length - 1]).toBe('connected')

    // Even if superseded socket fires cached onclose late, it must NOT kill new ping loop or schedule reconnect
    savedOnClose?.({ code: 1006, reason: 'stale_timeout' })
    await new Promise((r) => setTimeout(r, 45))

    expect(sockets.length).toBe(2)
    expect(statuses[statuses.length - 1]).toBe('connected')
    expect(sockets[1].sent.some((msg) => msg.includes('"type":"ping"'))).toBe(true)
    client.disconnect()
  })

  test('handles server revision reset on hello and nested Go error envelopes', () => {
    const sockets: FakeSocket[] = []
    const errs: Array<[string | undefined, string | undefined]> = []

    const client = new RoomWsClient({
      wsBaseUrl: 'ws://127.0.0.1:8870',
      roomId: 'r_1',
      token: 'mgt_abc',
      initialRevision: 42,
      createWebSocket: (url) => {
        const s = new FakeSocket(url)
        sockets.push(s)
        return s
      },
      onServerError: (code, message) => errs.push([code, message]),
    })

    client.connect()
    sockets[0].open()
    sockets[0].receive({ type: 'hello', user_id: 'u_1', room_id: 'r_1', revision: 12 })
    expect(client.getLastRevision()).toBe(12)

    sockets[0].receive({
      type: 'error',
      error: { error: { code: 'forbidden', message: 'not a member' } },
    })
    expect(errs).toEqual([['forbidden', 'not a member']])
    client.disconnect()
  })

  test('stops reconnecting and reports unauthorized when HTTP 401 handshake surfaces as close code 1006', async () => {
    const sockets: FakeSocket[] = []
    const statuses: string[] = []
    let tokenValid = true

    const client = new RoomWsClient({
      wsBaseUrl: 'ws://127.0.0.1:8870',
      roomId: 'r_1',
      token: 'mgt_revoked',
      baseReconnectDelayMs: 10,
      maxReconnectDelayMs: 20,
      pingIntervalMs: 50000,
      createWebSocket: (url) => {
        const s = new FakeSocket(url)
        sockets.push(s)
        return s
      },
      probeAuth: async () => tokenValid,
      onStatusChange: (st) => statuses.push(st),
    })

    client.connect()
    sockets[0].open()
    expect(statuses).toEqual(['connecting', 'connected'])

    // Transient server outage: probe still sees valid auth -> reconnects
    sockets[0].triggerClose(1006, '')
    await new Promise((r) => setTimeout(r, 40))
    expect(sockets.length).toBe(2)
    expect(statuses).toContain('reconnecting')

    // Reconnect handshake rejected with HTTP 401 (browser emits opaque 1006 without onopen)
    tokenValid = false
    sockets[1].triggerClose(1006, '')
    await new Promise((r) => setTimeout(r, 50))

    expect(sockets.length).toBe(2)
    expect(statuses[statuses.length - 1]).toBe('unauthorized')
    // Client remains permanently stopped after unauthorized
    client.connect()
    expect(sockets.length).toBe(2)
    client.disconnect()
    expect(statuses[statuses.length - 1]).toBe('unauthorized')
  })

  test('ignores stale async auth probe result if user triggered manual reconnect in parallel', async () => {
    const sockets: FakeSocket[] = []
    const statuses: string[] = []
    let triggerProbe = (_ok: boolean) => {}
    const signals: Array<AbortSignal | undefined> = []

    const client = new RoomWsClient({
      wsBaseUrl: 'ws://127.0.0.1:8870',
      roomId: 'r_1',
      token: 'mgt_abc',
      baseReconnectDelayMs: 10,
      pingIntervalMs: 50000,
      createWebSocket: (url) => {
        const s = new FakeSocket(url)
        sockets.push(s)
        return s
      },
      probeAuth: (signal) => {
        signals.push(signal)
        return new Promise<boolean>((resolve) => {
          triggerProbe = resolve
        })
      },
      onStatusChange: (st) => statuses.push(st),
    })

    client.connect()
    sockets[0].open()
    sockets[0].triggerClose(1006, '')
    expect(signals.length).toBe(1)
    expect(signals[0]?.aborted).toBe(false)

    // Manual reconnect while probe is still in-flight supersedes it and aborts signal
    client.connect()
    expect(signals[0]?.aborted).toBe(true)
    expect(sockets.length).toBe(2)
    sockets[1].open()

    triggerProbe(false)
    await new Promise((r) => setTimeout(r, 25))

    expect(sockets.length).toBe(2)
    expect(statuses[statuses.length - 1]).toBe('connected')
    client.disconnect()
  })

  test('calcReconnectDelayMs scales exponentially with cap', () => {
    expect(calcReconnectDelayMs(0, 500, 8000, 0)).toBe(500)
    expect(calcReconnectDelayMs(1, 500, 8000, 0)).toBe(1000)
    expect(calcReconnectDelayMs(5, 500, 8000, 0)).toBe(8000)
  })
})
