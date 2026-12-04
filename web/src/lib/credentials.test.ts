import { describe, expect, test } from 'bun:test'
import { buildShareRoomUrl, parseCredentialsFromInput } from './credentials'

describe('credentials', () => {
  test('parses room and token from path, query, and hash variants', () => {
    expect(parseCredentialsFromInput('http://127.0.0.1:8870/rooms/r_path99#token=mgt_tok')).toEqual({
      roomId: 'r_path99',
      token: 'mgt_tok',
      inviteCode: undefined,
    })

    expect(parseCredentialsFromInput('http://127.0.0.1:8870/?room=r_abc#token=mgt_xyz')).toEqual({
      roomId: 'r_abc',
      token: 'mgt_xyz',
      inviteCode: undefined,
    })

    expect(parseCredentialsFromInput('http://127.0.0.1:8870/#room=r_abc&token=mgt_xyz&invite=ABCD1234')).toEqual({
      roomId: 'r_abc',
      token: 'mgt_xyz',
      inviteCode: 'ABCD1234',
    })

    expect(parseCredentialsFromInput('http://127.0.0.1:8870/#token=mgt_xyz&room=r_abc&invite=9yqn3jWg')).toEqual({
      roomId: 'r_abc',
      token: 'mgt_xyz',
      inviteCode: '9yqn3jWg',
    })

    expect(parseCredentialsFromInput('?room=r_123#mgt_raw')).toEqual({
      roomId: 'r_123',
      token: 'mgt_raw',
      inviteCode: undefined,
    })
  })

  test('buildShareRoomUrl uses canonical /rooms/<room_id>#token=<token> format', () => {
    const share = buildShareRoomUrl('http://127.0.0.1:8870', 'r_room1', 'mgt_secret')
    expect(share).toBe('http://127.0.0.1:8870/rooms/r_room1#token=mgt_secret')
  })
})
