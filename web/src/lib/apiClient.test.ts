import { afterEach, describe, expect, test } from 'bun:test'
import {
  formatApiErrorMessage,
  loadOrJoinRoomSnapshot,
  MusicGoApiClient,
  MusicGoApiError,
} from './apiClient'

const origFetch = globalThis.fetch

afterEach(() => {
  globalThis.fetch = origFetch
})

describe('MusicGoApiClient response envelopes', () => {
  test('unwraps real Go server {room}, {already_member, room}, {track}, {playback}, and {rooms} payloads', async () => {
    const sampleRoom = {
      id: 'r_1',
      name: 'Room 1',
      revision: 5,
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
    const sampleTrack = {
      source: 'fake',
      source_id: 'demo',
      title: 'Demo',
      artist: 'Artist',
      duration_sec: 120,
      cover_url: '',
      url: 'fake://track/demo',
      capabilities: { background_playback: true },
    }

    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/v1/rooms/r_1') {
        return Response.json({ room: sampleRoom })
      }
      if (url === '/v1/rooms/r_1/join') {
        return Response.json({ already_member: true, room: sampleRoom })
      }
      if (url === '/v1/tracks/resolve') {
        return Response.json({ track: sampleTrack })
      }
      if (url === '/v1/rooms/r_1/playback') {
        return Response.json({ playback: sampleRoom.playback, revision: 5 })
      }
      if (url === '/v1/rooms') {
        return Response.json({
          rooms: [
            {
              id: 'r_1',
              name: 'Room 1',
              revision: 5,
              role: 'owner',
              kind: 'human',
              playback_status: 'idle',
              current_entry_id: '',
            },
          ],
        })
      }
      throw new Error(`Unexpected URL: ${url}`)
    }) as typeof fetch

    const client = new MusicGoApiClient('mgt_test')

    const snap = await client.getRoomSnapshot('r_1')
    expect(snap.id).toBe('r_1')
    expect(snap.revision).toBe(5)

    const joined = await client.joinRoom('r_1', 'CODE1234')
    expect(joined.id).toBe('r_1')
    expect(joined.already_member).toBe(true)

    const track = await client.resolveTrack('fake://track/demo')
    expect(track.source_id).toBe('demo')

    const pb = await client.getPlayback('r_1')
    expect(pb.status).toBe('idle')

    const rooms = await client.getRooms()
    expect(rooms.length).toBe(1)
    expect(rooms[0].id).toBe('r_1')
  })

  test('getRoomLyrics parses found/none/unavailable and getServerInfo tolerates 404', async () => {
    let infoMode: 'ok' | '404' = 'ok'
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/v1/rooms/r_1/lyrics?entry_id=e_timed') {
        return Response.json({
          entry_id: 'e_timed',
          status: 'found',
          source: 'netease',
          lines: [
            {
              at_ms: 12000,
              end_ms: 15500,
              text: '春日影',
              translation: '春日之影',
              timed: true,
              words: [{ text: '春', start_ms: 12000, end_ms: 12300 }],
            },
          ],
        })
      }
      if (url === '/v1/rooms/r_1/lyrics?entry_id=e_unavail') {
        return Response.json({
          entry_id: 'e_unavail',
          status: 'unavailable',
          source: '',
          lines: [],
        })
      }
      if (url === '/v1/about') {
        if (infoMode === '404') {
          return Response.json({ error: { code: 'not_found', message: 'not found' } }, { status: 404 })
        }
        return Response.json({ source_url: 'https://github.com/example/musicgo', license: 'AGPL-3.0' })
      }
      throw new Error(`Unexpected URL: ${url}`)
    }) as typeof fetch

    const client = new MusicGoApiClient('mgt_test')

    const lyrics = await client.getRoomLyrics('r_1', 'e_timed')
    expect(lyrics.status).toBe('found')
    expect(lyrics.source).toBe('netease')
    expect(lyrics.lines[0].words[0].text).toBe('春')

    const unavail = await client.getRoomLyrics('r_1', 'e_unavail')
    expect(unavail.status).toBe('unavailable')
    expect(unavail.lines).toEqual([])

    const info = await client.getServerInfo()
    expect(info.source_url).toBe('https://github.com/example/musicgo')

    infoMode = '404'
    const fallbackInfo = await client.getServerInfo()
    expect(fallbackInfo).toEqual({})
  })

  test('loadOrJoinRoomSnapshot joins once on real-server 403 forbidden with invite, surfaces invite_invalid, and rejects kicked/no-invite', async () => {
    const joinedRoom = {
      id: 'r_028',
      name: '邀请测试房',
      revision: 3,
      created_at: '2026-12-03T06:00:00Z',
      settings: {
        vote_ratio: 0.5,
        max_pending_human: 5,
        max_pending_agent: 2,
        order_mode: 'fair',
        auto_advance_grace_seconds: 3,
      },
      members: [
        { user_id: 'u_owner', kind: 'human', name: '房主', role: 'owner', joined_at: '2026-12-03T06:00:00Z' },
        { user_id: 'u_guest', kind: 'human', name: '新成员', role: 'member', joined_at: '2026-12-03T06:01:00Z' },
      ],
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
      online: ['u_guest'],
      bindings: [],
      history: [],
    }

    let getCalls = 0
    let joinCalls = 0
    const seenInviteCodes: string[] = []

    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url === '/v1/rooms/r_028' && (init?.method ?? 'GET') === 'GET') {
        getCalls += 1
        return Response.json(
          { error: { code: 'forbidden', message: '不是房间成员' } },
          { status: 403 },
        )
      }
      if (url === '/v1/rooms/r_missing' && (init?.method ?? 'GET') === 'GET') {
        getCalls += 1
        return Response.json(
          { error: { code: 'not_found', message: '房间不存在' } },
          { status: 404 },
        )
      }
      if (url === '/v1/rooms/r_028/join' && init?.method === 'POST') {
        joinCalls += 1
        const body = JSON.parse(String(init.body ?? '{}')) as { invite_code?: string }
        seenInviteCodes.push(body.invite_code ?? '')
        if (body.invite_code === '9yqn3jWg') {
          return Response.json({ already_member: false, room: joinedRoom }, { status: 200 })
        }
        return Response.json(
          { error: { code: 'invite_invalid', message: '邀请码无效' } },
          { status: 403 },
        )
      }
      throw new Error(`Unexpected request: ${init?.method ?? 'GET'} ${url}`)
    }) as typeof fetch

    const client = new MusicGoApiClient('mgt_guest')

    // 1. Non-member with valid invite -> 403 forbidden -> joins once -> returns unwrapped snapshot
    let attempts = 0
    const res = await loadOrJoinRoomSnapshot(client, 'r_028', {
      inviteCode: '9yqn3jWg',
      onJoinAttempt: () => {
        attempts += 1
      },
    })
    expect(res.joined).toBe(true)
    expect(res.snapshot.id).toBe('r_028')
    expect(res.snapshot.already_member).toBe(false)
    expect(getCalls).toBe(1)
    expect(joinCalls).toBe(1)
    expect(attempts).toBe(1)
    expect(seenInviteCodes).toEqual(['9yqn3jWg'])

    // 2. Non-member with invalid invite -> 403 forbidden -> tries join ONCE -> clear invite_invalid message
    getCalls = 0
    joinCalls = 0
    attempts = 0
    let badErr: unknown = null
    try {
      await loadOrJoinRoomSnapshot(client, 'r_028', {
        inviteCode: 'WRONG999',
        onJoinAttempt: () => {
          attempts += 1
        },
      })
    } catch (err) {
      badErr = err
    }
    expect(badErr).toBeInstanceOf(MusicGoApiError)
    expect((badErr as MusicGoApiError).code).toBe('invite_invalid')
    expect(formatApiErrorMessage(badErr)).toContain('邀请码无效')
    expect(getCalls).toBe(1)
    expect(joinCalls).toBe(1)
    expect(attempts).toBe(1)

    // 3. Kicked / non-member WITHOUT invite code -> stays forbidden, NEVER calls /join
    getCalls = 0
    joinCalls = 0
    let kickedErr: unknown = null
    try {
      await loadOrJoinRoomSnapshot(client, 'r_028', {})
    } catch (err) {
      kickedErr = err
    }
    expect(kickedErr).toBeInstanceOf(MusicGoApiError)
    expect((kickedErr as MusicGoApiError).code).toBe('forbidden')
    expect((kickedErr as MusicGoApiError).status).toBe(403)
    expect(getCalls).toBe(1)
    expect(joinCalls).toBe(0)

    // 4. Non-existent room (404 not_found) -> does NOT call /join even if invite code is present
    getCalls = 0
    joinCalls = 0
    let missingErr: unknown = null
    try {
      await loadOrJoinRoomSnapshot(client, 'r_missing', { inviteCode: '9yqn3jWg' })
    } catch (err) {
      missingErr = err
    }
    expect(missingErr).toBeInstanceOf(MusicGoApiError)
    expect((missingErr as MusicGoApiError).code).toBe('not_found')
    expect(joinCalls).toBe(0)
  })
})
