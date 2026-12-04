import type { RoomSnapshot, WsEventPayload, WsServerMessage } from '../types/api'

export type WsConnectionStatus =
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'unauthorized'
  | 'closed'

export interface WebSocketLike {
  readonly readyState: number
  onopen: ((ev: unknown) => void) | null
  onmessage: ((ev: { data: string }) => void) | null
  onerror: ((ev: unknown) => void) | null
  onclose: ((ev: { code?: number; reason?: string }) => void) | null
  send(data: string): void
  close(code?: number, reason?: string): void
}

export type WebSocketFactory = (url: string) => WebSocketLike

export interface RoomWsClientOptions {
  wsBaseUrl: string
  roomId: string
  token: string
  initialRevision?: number
  createWebSocket?: WebSocketFactory
  pingIntervalMs?: number
  baseReconnectDelayMs?: number
  maxReconnectDelayMs?: number
  /** Return false when HTTP auth probe confirms 401/unauthorized so WS stops retrying. */
  probeAuth?: (signal?: AbortSignal) => Promise<boolean>
  probeTimeoutMs?: number
  onStatusChange?: (status: WsConnectionStatus) => void
  onHello?: (userId: string, roomId: string, revision: number) => void
  onSnapshot?: (revision: number, state: RoomSnapshot) => void
  onEvent?: (revision: number, payload: WsEventPayload) => void
  onResumed?: (fromRevision: number, toRevision: number) => void
  onServerError?: (code?: string, message?: string) => void
}

export function buildRoomWsUrl(
  wsBaseUrl: string,
  roomId: string,
  token: string,
  lastRevision: number,
): string {
  const cleanBase = wsBaseUrl.replace(/\/+$/, '')
  const params = new URLSearchParams({ token })
  if (lastRevision > 0) {
    params.set('last_revision', String(lastRevision))
  }
  return `${cleanBase}/v1/rooms/${encodeURIComponent(roomId)}/ws?${params.toString()}`
}

export function calcReconnectDelayMs(
  attempt: number,
  baseDelayMs = 600,
  maxDelayMs = 10000,
  jitterRatio = 0,
): number {
  const exp = Math.min(maxDelayMs, baseDelayMs * Math.pow(2, Math.max(0, attempt)))
  return Math.round(exp * (1 + jitterRatio * 0.2))
}

export class RoomWsClient {
  private readonly opts: RoomWsClientOptions
  private readonly wsFactory: WebSocketFactory
  private ws: WebSocketLike | null = null
  private disposed = false
  private epoch = 0
  private attempt = 0
  private lastRevision: number
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  private pingTimer: ReturnType<typeof setInterval> | null = null
  private probeAbort: AbortController | null = null

  constructor(opts: RoomWsClientOptions) {
    this.opts = opts
    this.lastRevision = opts.initialRevision ?? 0
    this.wsFactory =
      opts.createWebSocket ?? ((url) => new WebSocket(url) as unknown as WebSocketLike)
  }

  getLastRevision(): number {
    return this.lastRevision
  }

  setLastRevision(revision: number): void {
    if (revision > this.lastRevision) {
      this.lastRevision = revision
    }
  }

  connect(): void {
    if (this.disposed) return
    this.epoch += 1
    this.clearTimers()

    if (this.ws) {
      const prev = this.ws
      this.ws = null
      prev.onopen = null
      prev.onmessage = null
      prev.onerror = null
      prev.onclose = null
      try {
        prev.close(1000, 'superseded')
      } catch {
        // Ignore close errors on superseded socket
      }
    }

    this.opts.onStatusChange?.(this.attempt === 0 ? 'connecting' : 'reconnecting')
    const url = buildRoomWsUrl(
      this.opts.wsBaseUrl,
      this.opts.roomId,
      this.opts.token,
      this.lastRevision,
    )
    const socket = this.wsFactory(url)
    this.ws = socket

    socket.onopen = () => {
      if (this.disposed || this.ws !== socket) return
      this.attempt = 0
      this.opts.onStatusChange?.('connected')
      this.startPingLoop(socket)
    }

    socket.onmessage = (ev) => {
      if (this.disposed || this.ws !== socket) return
      let msg: WsServerMessage
      try {
        msg = JSON.parse(ev.data) as WsServerMessage
      } catch {
        return
      }

      switch (msg.type) {
        case 'hello':
          if (typeof msg.revision === 'number' && msg.revision < this.lastRevision) {
            this.lastRevision = msg.revision
          }
          this.opts.onHello?.(msg.user_id, msg.room_id, msg.revision)
          break
        case 'snapshot':
          this.lastRevision = msg.revision
          this.opts.onSnapshot?.(msg.revision, msg.state)
          break
        case 'event':
          if (msg.revision > this.lastRevision) {
            this.lastRevision = msg.revision
          }
          this.opts.onEvent?.(msg.revision, msg.payload)
          break
        case 'resumed':
          if (msg.to_revision > this.lastRevision) {
            this.lastRevision = msg.to_revision
          }
          this.opts.onResumed?.(msg.from_revision, msg.to_revision)
          break
        case 'error': {
          const nested = msg.error && 'error' in msg.error ? msg.error.error : msg.error
          this.opts.onServerError?.(msg.code ?? nested?.code, msg.message ?? nested?.message)
          break
        }
        case 'pong':
          break
      }
    }

    socket.onerror = () => {
      // Close handler manages reconnection
    }

    socket.onclose = (ev) => {
      if (this.ws !== socket) {
        return
      }
      this.ws = null
      this.stopPingLoop()
      if (this.disposed) {
        this.opts.onStatusChange?.('closed')
        return
      }
      // 4001 / 4401 / 4403 custom auth failure codes stop retry storm
      if (ev.code === 4001 || ev.code === 4401 || ev.code === 4403) {
        this.disposed = true
        this.clearTimers()
        this.opts.onStatusChange?.('unauthorized')
        return
      }
      // Browsers surface HTTP 401 handshake rejections as opaque close code 1006;
      // probe auth before entering/continuing the exponential reconnect loop.
      if (this.opts.probeAuth) {
        const closeEpoch = this.epoch
        void this.probeAndReconnect(closeEpoch)
        return
      }
      this.scheduleReconnect()
    }
  }

  requestSync(): void {
    if (!this.ws || this.ws.readyState !== 1) return
    this.ws.send(JSON.stringify({ type: 'sync', last_revision: this.lastRevision }))
  }

  disconnect(): void {
    if (this.disposed) return
    this.disposed = true
    this.epoch += 1
    this.clearTimers()
    if (this.ws) {
      const s = this.ws
      this.ws = null
      s.onopen = null
      s.onmessage = null
      s.onerror = null
      s.onclose = null
      try {
        s.close(1000, 'client_closed')
      } catch {
        // Ignore
      }
    }
    this.opts.onStatusChange?.('closed')
  }

  private startPingLoop(socket: WebSocketLike): void {
    this.stopPingLoop()
    const interval = this.opts.pingIntervalMs ?? 25000
    this.pingTimer = setInterval(() => {
      if (this.ws === socket && socket.readyState === 1) {
        socket.send(JSON.stringify({ type: 'ping' }))
      }
    }, interval)
  }

  private stopPingLoop(): void {
    if (this.pingTimer !== null) {
      clearInterval(this.pingTimer)
      this.pingTimer = null
    }
  }

  private scheduleReconnect(): void {
    this.opts.onStatusChange?.('reconnecting')
    const delay = calcReconnectDelayMs(
      this.attempt,
      this.opts.baseReconnectDelayMs ?? 600,
      this.opts.maxReconnectDelayMs ?? 10000,
      Math.random(),
    )
    this.attempt += 1
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null
      this.connect()
    }, delay)
  }

  private async probeAndReconnect(closeEpoch: number): Promise<void> {
    if (!this.opts.probeAuth) {
      this.scheduleReconnect()
      return
    }
    const ctrl = new AbortController()
    this.probeAbort?.abort()
    this.probeAbort = ctrl
    const timeoutMs = this.opts.probeTimeoutMs ?? 3000
    const timeoutId = setTimeout(() => ctrl.abort(), timeoutMs)

    let authorized = true
    try {
      authorized = await this.opts.probeAuth(ctrl.signal)
    } catch {
      // Transient network errors or probe timeouts must keep reconnecting
      authorized = true
    } finally {
      clearTimeout(timeoutId)
      if (this.probeAbort === ctrl) {
        this.probeAbort = null
      }
    }

    if (this.disposed || this.epoch !== closeEpoch || this.ws !== null) {
      return
    }
    if (!authorized) {
      this.disposed = true
      this.clearTimers()
      this.opts.onStatusChange?.('unauthorized')
      return
    }
    this.scheduleReconnect()
  }

  private clearTimers(): void {
    this.stopPingLoop()
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
    if (this.probeAbort !== null) {
      this.probeAbort.abort()
      this.probeAbort = null
    }
  }
}
