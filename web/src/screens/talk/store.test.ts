// The chats of a tab against a small stand-in of the server: what comes by
// the stream, what a lost connection keeps back, and what is sent.
import { beforeEach, expect, it, vi } from 'vitest'
import { ApiError } from '../../api/client'

type Wire = { seq: number; sender: number; kind: number; gen: number; at: string; body: string }
const m = vi.hoisted(() => ({
  api: vi.fn(), call: vi.fn(), toast: vi.fn(), on: {} as Record<string, (e?: unknown) => void>,
}))
vi.mock('../../api/client', async (real) => ({ ...await real<object>(), api: m.api }))
vi.mock('./crypt', () => ({ call: m.call, csrf: () => '', TalkCryptError: class extends Error {} }))
vi.mock('../../lib/events', () => ({ on: (t: string, h: () => void) => { m.on[t] = h; return () => {} } }))
vi.mock('../../ui/ui', () => ({ toast: m.toast }))

// jsdom has no marks.
performance.mark ??= vi.fn() as never

// An Encrypted chat's next key, made with its first message.
vi.mock('./generation', () => ({ makeGeneration: async (_: number, gen: number) => ({ gen }), generationSent: () => {} }))

const rooms = new Map<number, Wire[]>()
let sealed = false
let down = false
// post: what answers a message sent.
let post: (body: { body: string }) => unknown
const outbox = new Map<string, { client: string; room: number; body: string; at: number }>()

const wire = (seq: number, sender = 2): Wire => ({ seq, sender, kind: 1, gen: 0, at: '2027-01-02T10:00:00Z', body: `words ${seq}` })
const fill = (id: number, from: number, to: number) => {
  const has = rooms.get(id) ?? []
  rooms.set(id, has)
  for (let s = from; s <= to; s++) has.push(wire(s))
}
const roomView = (id: number) => ({ id, kind: 'group', name: `Room ${id}`, standard: !sealed, gen: 0, open: {}, lastSeq: rooms.get(id)!.at(-1)?.seq ?? 0, lastAt: '', readSeq: 0, msgs: rooms.get(id)!.length, unread: 0, threadUnread: 0, scheduled: 0, scheduledStale: 0, favourite: false })
const arrive = (id: number, seq: number) => {
  fill(id, seq, seq)
  m.on.talk({ t: 'message', room: id, message: wire(seq) })
}

// thread: the replies of a thread, as its page gives them.
let replies: number[] = []

async function server(method: string, path: string, body?: unknown): Promise<unknown> {
  if (down) throw new TypeError('offline')
  if (path.startsWith('/talk/rooms?')) return { me: { ready: true, tag: 't' }, rooms: [...rooms.keys()].map(roomView), signers: [], keys: [], keysTo: 0, requests: [], calls: false }
  if (path.includes('/threads/')) return { messages: path.endsWith('/read') ? [] : [wire(1), ...replies.map((n) => ({ ...wire(n), ref: 1 }))], more: false, signers: [], replies: replies.length, unread: 0 }
  const [, id, q] = /^\/talk\/rooms\/(\d+)\/messages\??(.*)$/.exec(path) ?? []
  if (!id) throw new Error(`no answer for ${path}`)
  if (method === 'POST') return post(body as { body: string })
  const p = new URLSearchParams(q)
  const limit = Number(p.get('limit'))
  const all = rooms.get(Number(id))!
  const from = p.has('after') ? all.filter((w) => w.seq > Number(p.get('after'))) : [...all].reverse()
  return { messages: from.slice(0, limit), more: from.length > limit, signers: [] }
}

async function worker(name: string, args: any): Promise<unknown> {
  switch (name) {
    case 'start': return { ready: true, keysTo: 0, tag: 't' }
    case 'rooms': return sealed ? [] : args.rooms.map((r: { id: number }) => r.id)
    case 'far': case 'signers': return
    case 'open': return args.messages.map((w: Wire & { room?: number }) => ({ ok: true, room: w.room, client: w.body, kind: 1, ref: 0, payload: { text: w.body } }))
    case 'seal': return { client: args.client, body: args.payload.text }
    case 'keys': return { keysTo: args.keysTo }
    case 'outboxPut': outbox.set(args.client, args); return
    case 'outboxDelete': outbox.delete(args.client); return
    case 'outboxAll': return [...outbox.values()]
  }
}

const store = await import('./store')
const shown = (id: number) => store.roomStates.get(id)!.messages.map((x) => x.seq)
// settled: everything set off has come to its end.
const settled = () => new Promise((r) => setTimeout(r, 30))

beforeEach(async () => {
  down = false
  sealed = false
  outbox.clear()
  m.api.mockImplementation(server)
  m.call.mockImplementation(worker)
  post = () => { throw new ApiError(500, 'x', 'no') }
  for (const id of [1, 2]) {
    rooms.delete(id)
    store.roomStates.delete(id)
    fill(id, 1, 10)
  }
  await store.open(7)
  store.wire()
  await store.refresh()
})

it('leaves out what a message made by hand has of another type', () => {
  const at = { seq: 1, sender: 2, at: '', kind: 1 }
  const opened = (payload: object) => ({ seq: 1, room: 1, ok: true, kind: 1, ref: 0, client: 'c', payload }) as never
  const odd = { toString: 1, valueOf: 1 }
  const msg = (payload: object) => store.toMsg(at, opened(payload))
  expect(msg({ text: 5, title: {}, reply: { seq: 1, from: odd, text: odd } })).toMatchObject({ text: '', reply: { seq: 1, from: '', text: '' } })
  expect(msg({ text: 'x', title: {} }).title).toBeUndefined()
  expect(store.lineOf({ text: 5 } as never)).toBe('')
  for (const part of [
    { file: { id: 1, key: 'k', name: 'a.txt' } }, { file: { id: 1, key: 'k', name: {}, mime: 'text/plain' } },
    { card: { kind: 'file', title: {}, url: '/x' } }, { card: { kind: 'file', title: 'x' } }, { gif: { webp: 'x', title: {} } },
    { pic: { id: 1, w: odd, h: 1 } }, { preview: { url: 'https://example.org', site: {} } }, { preview: { url: 'https://example.org', pic: { id: 1, name: {} } } },
  ]) {
    expect(Object.values(msg(part).rich!).every((v) => v === undefined), JSON.stringify(part)).toBe(true)
    expect(store.lineOf(part as never)).toBe('')
  }
  // A field nobody here knows is no reason to leave a part out.
  const file = { id: 1, key: 'k', name: 'a.txt', mime: 'text/plain', size: 3, later: {} }
  expect(msg({ text: 'x', file })).toMatchObject({ text: 'x', rich: { file } })
  expect(store.lineOf({ file })).toBe('a.txt')
})

it('shows what a lost connection kept back, in a chat loaded before', async () => {
  await store.openRoom(1)
  store.closeRoom(1)
  await store.openRoom(2)
  // The stream is down: 11 to 15 are only on the server.
  fill(1, 11, 15)
  m.on.hello()
  await settled()
  arrive(1, 16)
  await settled()
  await store.openRoom(1)
  expect(shown(1)).toEqual(Array.from({ length: 16 }, (_, i) => i + 1))
})

it('shows them in the open chat too, when one comes before the catching up', async () => {
  await store.openRoom(1)
  fill(1, 11, 15)
  arrive(1, 16)
  await settled()
  m.on.hello()
  await settled()
  expect(shown(1)).toEqual(Array.from({ length: 16 }, (_, i) => i + 1))
})

it('asks again only for what came since the last message without a gap', async () => {
  await store.openRoom(1)
  arrive(1, 11)
  await settled()
  m.api.mockClear()
  await store.openRoom(1)
  expect(m.api.mock.calls.map((c) => c[1])).toEqual(['/talk/rooms/1/messages?after=11&limit=200'])
})

it('loads an empty chat again when the connection is back', async () => {
  rooms.set(1, [])
  await store.openRoom(1)
  fill(1, 1, 3)
  m.on.hello()
  await settled()
  expect(shown(1)).toEqual([1, 2, 3])
})

it('sends a message again once when the keys moved on, then keeps it as not sent', async () => {
  sealed = true
  await store.refresh()
  await store.openRoom(1)
  let posts = 0
  post = () => {
    // An end to it here too, or a fault would hang the test.
    if (++posts > 5) return { seq: 11, at: '' }
    throw new ApiError(409, 'talk_stale_keys', 'The chat’s keys changed; send again')
  }
  await store.send(1, 'dear all')
  await settled()
  expect(posts).toBe(2)
  const mine = () => store.roomStates.get(1)!.messages.filter((x) => x.sender === 7)
  expect(mine()).toMatchObject([{ text: 'dear all', pending: true, failed: 'The chat’s keys changed; send again' }])
  expect([...outbox.values()].map((x) => x.body)).toEqual(['dear all'])
  // Retry sends it.
  let n = 0
  post = () => {
    if (n++) return { seq: 11, at: '2027-01-02T10:00:00Z' }
    throw new ApiError(409, 'talk_stale_keys', 'The chat’s keys changed; send again')
  }
  await store.retry(1, mine()[0].client)
  await settled()
  expect(mine()).toMatchObject([{ seq: 11, text: 'dear all', pending: false }])
  expect(mine()[0].failed).toBeUndefined()
  expect(outbox.size).toBe(0)
})

it('keeps a message being sent when the list brings the chat a key', async () => {
  sealed = true
  await store.refresh()
  await store.openRoom(1)
  let answer = (_: unknown) => {}
  post = () => new Promise((r) => { answer = r })
  const sent = store.send(1, 'on its way')
  await settled()
  m.api.mockImplementation(async (method: string, path: string, body?: unknown) => {
    const a = await server(method, path, body)
    return path.startsWith('/talk/rooms?') ? { ...a as object, keys: [{ room: 1, gen: 1 }], keysTo: 0 } : a
  })
  await store.refresh()
  await settled()
  expect(shown(1)).toEqual([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 0])
  expect(store.roomStates.get(1)!.messages.at(-1)).toMatchObject({ text: 'on its way', pending: true })
  // The chat's later messages wait for this one.
  answer({ seq: 11, at: '' })
  await sent
})

it('reads the open thread again when the connection is back', async () => {
  const { openThread } = await import('./threadload')
  await store.openRoom(1)
  replies = [2, 3]
  await openThread(1, 1)
  const held = () => store.threadStates.get(store.tkey(1, 1))!.messages.map((x) => x.seq)
  expect(held()).toEqual([2, 3])
  replies = [2, 3, 4]
  m.on.hello()
  await settled()
  expect(held()).toEqual([2, 3, 4])
  store.closeThread(1, 1)
})

it('sends what waits in other chats though the open one is gone', async () => {
  await store.openRoom(1)
  outbox.set('c', { client: 'c', room: 2, body: 'waiting', at: 1 })
  m.api.mockImplementation(async (method: string, path: string, body?: unknown) => {
    if (path.startsWith('/talk/rooms/1/')) throw new ApiError(404, 'not_found', 'no')
    return server(method, path, body)
  })
  const sent = vi.fn(() => ({ seq: 11, at: '2027-01-02T10:00:00Z' }))
  post = sent
  m.on.hello()
  await settled()
  expect(sent).toHaveBeenCalledOnce()
  expect(outbox.size).toBe(0)
})

it('keeps a message refused only because the person was signed out or too quick', async () => {
  for (const status of [401, 408, 429]) {
    outbox.clear()
    post = () => { throw new ApiError(status, 'x', 'not now') }
    await store.send(1, 'words to keep')
    expect([...outbox.values()].map((o) => o.body), String(status)).toEqual(['words to keep'])
  }
  outbox.clear()
  post = () => { throw new ApiError(403, 'x', 'never') }
  await store.send(1, 'refused')
  expect(outbox.size).toBe(0)
})

it('sends what was written offline before the next message', async () => {
  await store.openRoom(1)
  post = () => { throw new TypeError('offline') }
  await Promise.all(['off 0', 'off 1', 'off 2'].map((t) => store.send(1, t)))
  // The first goes, the next finds the connection gone again.
  const got: string[] = []
  let left = 1
  post = ({ body }) => {
    if (left-- <= 0) throw new TypeError('offline')
    got.push(body)
    return { seq: 10 + got.length, at: '2027-01-02T10:00:00Z' }
  }
  await store.send(1, 'on 3')
  expect(got).toEqual(['off 0'])
  expect([...outbox.values()].map((o) => o.body)).toEqual(['off 1', 'off 2', 'on 3'])
  left = 99
  await store.send(1, 'on 4')
  expect(got).toEqual(['off 0', 'off 1', 'off 2', 'on 3', 'on 4'])
  expect(outbox.size).toBe(0)
  expect(shown(1).slice(-5)).toEqual([11, 12, 13, 14, 15])
})

it('holds up no message for one the server alone fails at', async () => {
  await store.openRoom(1)
  const got: string[] = []
  post = ({ body }) => {
    if (body === 'bad') throw new ApiError(500, 'x', 'no')
    got.push(body)
    return { seq: 10 + got.length, at: '2027-01-02T10:00:00Z' }
  }
  await store.send(1, 'bad')
  await store.send(1, 'good')
  expect(got).toEqual(['good'])
})
