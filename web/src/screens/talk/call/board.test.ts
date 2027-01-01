import { beforeEach, expect, it, vi } from 'vitest'

// The call as the board sees it: what it sends, who shares a screen, and
// the two ways in (a packet from someone, a change of the call).
const call = vi.hoisted(() => ({
  id: 0, sent: [] as string[], sharing: [] as string[],
  packet: (_: Uint8Array, _from: string) => {}, change: () => {},
}))
vi.mock('./live', () => ({
  getLive: () => ({ phase: 'in', part: 0, call: { id: call.id } }),
  onData: (_: string, fn: typeof call.packet) => { call.packet = fn; return () => {} },
  subscribe: (fn: () => void) => { call.change = fn; return () => {} },
  tiles: () => call.sharing.map((identity) => ({ screen: true, p: { identity, isLocal: identity === 'me' } })),
  lkRoom: () => ({
    localParticipant: { identity: 'me', publishData: async (b: Uint8Array) => { call.sent.push(JSON.parse(new TextDecoder().decode(b)).t) } },
    remoteParticipants: new Map(),
  }),
}))

const plan = vi.hoisted(() => ({ hosts: null as string[] | null }))
vi.mock('./breakouts', () => ({ mayDraw: (who: string) => !plan.hosts || plan.hosts.includes(who) }))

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

it('takes and sends only the hosts\' strokes while a host keeps the drawing to them', async () => {
  plan.hosts = ['cleo']
  from(stroke(1))
  await board.draw([{ id: 'b', version: 1, versionNonce: 1 }])
  expect(board.getBoard().drawn).toBe(false)
  expect(call.sent).toEqual([])
  plan.hosts = ['ben']
  from(stroke(1))
  expect(board.getBoard().drawn).toBe(true)
  plan.hosts = null
})
