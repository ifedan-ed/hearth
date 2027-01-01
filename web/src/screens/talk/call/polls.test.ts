import { beforeEach, expect, it, vi } from 'vitest'

const call = vi.hoisted(() => ({
  id: 0, room: 7, me: '1', hosts: [1, 2], others: new Map<string, { name: string }>(),
  sent: [] as { m: Record<string, unknown>; to?: string[] }[], said: [] as unknown[],
  reconnecting: false, change: () => {},
  packet: (_: Uint8Array, _from: string) => {}, over: () => {},
}))
vi.mock('./live', () => ({
  getLive: () => ({ phase: 'in', reconnecting: call.reconnecting, room: call.room, call: { id: call.id } }),
  onData: (_: string, fn: typeof call.packet) => { call.packet = fn; return () => {} },
  subscribe: (fn: () => void) => { call.change = fn; return () => {} },
  lkRoom: () => ({
    localParticipant: { identity: call.me, name: 'Ann', publishData: async (b: Uint8Array, o: { destinationIdentities?: string[] }) => {
      call.sent.push({ m: JSON.parse(new TextDecoder().decode(b)), to: o.destinationIdentities })
    } },
    remoteParticipants: call.others,
  }),
}))
vi.mock('./breakouts', () => ({ getBreakouts: () => ({ plan: { hosts: call.hosts } }), subscribe: () => () => {} }))
vi.mock('./rooms', () => ({ eachRoom: (enter: (r: unknown) => void, over: () => void) => {
  call.over = over
  enter({})
} }))
vi.mock('../store', () => ({ send: (...a: unknown[]) => call.said.push(a) }))

import * as polls from './polls'

const from = (who: string, m: object) => call.packet(new TextEncoder().encode(JSON.stringify(m)), who)
const asked = { id: 'p1', q: 'Lunch?', choices: ['Soup', 'Salad'], multi: false, anon: false, byName: 'Ben' }
const only = () => polls.getPolls().polls[0]

beforeEach(() => {
  call.over()
  call.id++
  call.others = new Map([['2', { name: 'Ben' }], ['3', { name: 'Cleo' }]])
  polls.follow()
  call.sent = []
  call.said = []
})

it('counts a vote once for each person, and tells everyone and the chat on closing', async () => {
  await polls.ask(' Lunch? ', ['Soup', ' ', 'Salad'], false, false)
  const { id } = only()
  from('2', { t: 'v', id, pick: [0] })
  from('3', { t: 'v', id, pick: [0] })
  from('3', { t: 'v', id, pick: [1] })
  // Not choices of this poll: two of a single one, one it has not.
  from('2', { t: 'v', id, pick: [0, 1] })
  from('2', { t: 'v', id, pick: [5] })
  await polls.vote(only(), [1])
  expect(only()).toMatchObject({ choices: ['Soup', 'Salad'], counts: [1, 2], voters: 3, names: [['Ben'], ['Ann', 'Cleo']], pick: [1] })
  await polls.close(only())
  expect(call.sent.at(-1)).toEqual({ m: { t: 'r', id, counts: [1, 2], voters: 3, names: [['Ben'], ['Ann', 'Cleo']] }, to: undefined })
  expect(call.said).toEqual([[7, 'Poll: Lunch?\n- Soup: 1 (33%), Ben\n- Salad: 2 (67%), Ann, Cleo\n\n3 people voted']])
  from('2', { t: 'v', id, pick: [1] })
  expect(only().counts).toEqual([1, 2])
})

it('names nobody in an anonymous poll', async () => {
  await polls.ask('Lunch?', ['Soup', 'Salad'], true, true)
  from('2', { t: 'v', id: only().id, pick: [0, 1] })
  expect(only()).toMatchObject({ counts: [1, 1], voters: 1, names: [] })
  await polls.close(only())
  expect(call.sent.at(-1)!.m.names).toEqual([])
  expect(call.said[0]).toEqual([7, expect.not.stringContaining('Ben')])
})

it('takes a poll from a host alone, and its results from the one who asked', async () => {
  from('3', { t: 'p', poll: asked })
  expect(polls.getPolls().polls).toEqual([])
  from('2', { t: 'p', poll: asked })
  expect(polls.getPolls().fresh).toEqual(['p1'])
  await polls.vote(only(), [1])
  expect(call.sent.at(-1)).toEqual({ m: { t: 'v', id: 'p1', pick: [1] }, to: ['2'] })
  from('1', { t: 'r', id: 'p1', counts: [9, 9], voters: 9, names: [] })
  expect(only().closed).toBe(false)
  from('2', { t: 'r', id: 'p1', counts: [0, 1], voters: 1, names: [[], ['Ann']] })
  expect(only()).toMatchObject({ closed: true, counts: [0, 1], pick: [1] })
  call.others = new Map()
  expect(polls.reachable(only())).toBe(false)
})

it('gives someone new the polls asked here, and keeps them over a reload', async () => {
  await polls.ask('Lunch?', ['Soup', 'Salad'], false, false)
  const { id } = only()
  from('2', { t: 'v', id, pick: [0] })
  from('3', { t: 'q' })
  expect(call.sent.at(-1)).toMatchObject({ m: { t: 'p', poll: { id, q: 'Lunch?' } }, to: ['3'] })
  vi.resetModules()
  const again = await import('./polls')
  again.follow()
  from('3', { t: 'v', id, pick: [0] })
  expect(again.getPolls().polls[0]).toMatchObject({ mine: true, counts: [2, 0], voters: 2 })
})

it('says nothing before this tab is fully in the room', () => {
  call.over()
  call.id++
  call.reconnecting = true
  polls.follow()
  expect(call.sent).toEqual([])
  call.reconnecting = false
  call.change()
  call.change()
  expect(call.sent.map((x) => x.m.t)).toEqual(['q'])
})
