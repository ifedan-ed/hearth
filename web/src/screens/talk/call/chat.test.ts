import { afterEach, expect, it, vi } from 'vitest'

vi.mock('livekit-client', () => ({ RoomEvent: { Connected: 'in', DataReceived: 'data', ParticipantConnected: 'came', ParticipantActive: 'active' } }))

import * as chat from './chat'

type Handler = (...args: unknown[]) => void
const enc = new TextEncoder()
// A call as the chat sees it; sent: what it gave, packet by packet.
function call(identity: string, joined: number) {
  const on: Record<string, Handler> = {}
  const sent: Uint8Array[] = []
  const room = {
    on: (e: string, h: Handler) => { on[e] = h },
    remoteParticipants: new Map(),
    localParticipant: { identity, joinedAt: new Date(joined), publishData: async (b: Uint8Array) => { sent.push(b) } },
  }
  return { on, sent, room: room as unknown as Parameters<typeof chat.attach>[0] }
}
const person = (identity: string, joined: number) => ({ identity, name: identity, joinedAt: new Date(joined) })

afterEach(() => chat.reset())

it('gives a newcomer a long chat in packets the call carries', async () => {
  const mine = call('ada', 1)
  chat.attach(mine.room, () => {})
  for (let i = 0; i < 40; i++) mine.on.data(enc.encode(JSON.stringify({ t: 'm', id: `m${i}`, text: 'é'.repeat(1500) })), person('ben', 2), undefined, chat.TOPIC)
  // Nothing until she can hear it.
  mine.on.came({ ...person('cleo', 3), isActive: false })
  expect(mine.sent).toHaveLength(0)
  mine.on.active({ ...person('cleo', 3), isActive: false })
  await vi.waitFor(() => expect(mine.sent.flatMap((b) => JSON.parse(new TextDecoder().decode(b)).msgs)).toHaveLength(40))
  expect(Math.max(...mine.sent.map((b) => b.length))).toBeLessThan(15_000)

  // The newcomer puts them together.
  chat.reset()
  const hers = call('cleo', 3)
  chat.attach(hers.room, () => {})
  for (const b of mine.sent) hers.on.data(b, person('ada', 1), undefined, chat.TOPIC)
  expect(chat.getChat().msgs).toHaveLength(40)
})

it('asks for the chat until it has come, and gives it to who asks', async () => {
  vi.useFakeTimers()
  const texts = (c: ReturnType<typeof call>) => c.sent.map((b) => JSON.parse(new TextDecoder().decode(b)).t)
  const hers = call('cleo', 3)
  hers.room.remoteParticipants.set('ada', person('ada', 1) as never)
  chat.attach(hers.room, () => {})
  hers.on.in()
  vi.advanceTimersByTime(1500)
  expect(texts(hers)).toEqual(['a'])
  hers.on.data(enc.encode(JSON.stringify({ t: 'h', msgs: [{ id: 'm1', from: 'ada', name: 'Ada', text: 'Hi', at: 1 }] })), person('ada', 1), undefined, chat.TOPIC)
  vi.advanceTimersByTime(10_000)
  expect(texts(hers)).toEqual(['a'])
  expect(chat.getChat().msgs).toHaveLength(1)
  vi.useRealTimers()

  chat.reset()
  const mine = call('ada', 1)
  chat.attach(mine.room, () => {})
  mine.on.data(enc.encode(JSON.stringify({ t: 'm', id: 'm1', text: 'Hi' })), person('ben', 2), undefined, chat.TOPIC)
  mine.on.data(enc.encode('{"t":"a"}'), person('cleo', 3), undefined, chat.TOPIC)
  await vi.waitFor(() => expect(texts(mine)).toEqual(['h']))
})
