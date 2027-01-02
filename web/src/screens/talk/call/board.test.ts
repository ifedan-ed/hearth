import { beforeEach, expect, it, vi } from 'vitest'

// The call as the board sees it: what it sends, who shares a screen, and
// the two ways in (a packet from someone, a change of the call).
const call = vi.hoisted(() => ({
  id: 0, away: false, sent: [] as string[], sharing: [] as string[],
  packet: (_: Uint8Array, _from: string) => {}, change: () => {},
}))
vi.mock('./live', () => ({
  getLive: () => ({ phase: 'in', part: 0, reconnecting: call.away, call: { id: call.id } }),
  onData: (_: string, fn: typeof call.packet) => { call.packet = fn; return () => {} },
  subscribe: (fn: () => void) => { call.change = fn; return () => {} },
  tiles: () => call.sharing.map((identity) => ({ screen: true, p: { identity, isLocal: identity === 'me' } })),
  lkRoom: () => ({
    localParticipant: { identity: 'me', publishData: async (b: Uint8Array) => { call.sent.push(JSON.parse(new TextDecoder().decode(b)).t) } },
    remoteParticipants: new Map(),
  }),
}))

import * as board from './board'

const from = (m: object) => call.packet(new TextEncoder().encode(JSON.stringify(m)), 'ben')
const stroke = (version: number) => ({ t: 'e', els: [{ id: 'a', version, versionNonce: 1 }] })
const open = () => board.getBoard().view !== 'off'

beforeEach(() => {
  call.id++
  call.sharing = []
  board.follow()
  call.sent = []
})

it('closes for everyone when the one who opened it closes it, and keeps the drawing', () => {
  board.show()
  from(stroke(1))
  board.setView('full')
  board.setView('off')
  expect(call.sent).toEqual(['o', 'c'])
  expect(board.getBoard()).toMatchObject({ shown: false, view: 'off', drawn: true })
})

it('closes here when the one who opened it closes it; a late stroke does not open it again', () => {
  from({ t: 'o' })
  expect(open()).toBe(true)
  from({ t: 'c' })
  from(stroke(1))
  expect(open()).toBe(false)
  expect(board.getBoard().drawn).toBe(true)
  from({ t: 'o' })
  expect(open()).toBe(true)
})

it('hides only here for anyone else, who can bring it back', () => {
  from({ t: 'o' })
  board.setView('off')
  board.show()
  expect(open()).toBe(true)
  board.setView('off')
  expect(call.sent).toEqual([])
  expect(board.getBoard().shown).toBe(true)
})

it('gives way once to a screen someone else starts to share', () => {
  board.show()
  call.sharing = ['me']
  call.change()
  expect(open()).toBe(true)
  call.sharing = ['me', 'ben']
  call.change()
  expect(open()).toBe(false)
  board.show()
  call.change()
  expect(open()).toBe(true)
  expect(call.sent).toEqual(['o'])
})

it('tells who comes late that the board is open, and only then', () => {
  from({ t: 'q' })
  expect(call.sent).toEqual([])
  from({ t: 'o' })
  from({ t: 'q' })
  expect(call.sent).toEqual(['o'])
})

it('closes only here for someone who came late to an open board', () => {
  from({ t: 's', els: stroke(1).els })
  expect(open()).toBe(false)
  from({ t: 'o' })
  expect(open()).toBe(true)
  board.setView('off')
  expect(call.sent).toEqual([])
})

it('asks for what was drawn while the connection was away, and gives what is here', async () => {
  board.show()
  from(stroke(1))
  call.sent = []
  call.away = true
  call.change()
  expect(call.sent).toEqual([])
  call.away = false
  call.change()
  await vi.waitFor(() => expect(call.sent).toEqual(['q', 's', 'o']))
  call.change()
  expect(call.sent).toEqual(['q', 's', 'o'])
})
