// The store against a stand-in API: windows, sends of each kind (and
// what each sends), words of one frame drawn in one go, the reveal's
// pace (a word or more a frame, all at once on a step or the end), a
// refused question given back, stop; a stream dropped after the server
// took the turn (the saved chat shown, read again while it is busy; the
// reason only when it cannot be read), and Continue; a question sent
// from a screen that was behind (another device asked meanwhile), and
// turns made elsewhere read in as the live event tells of them.
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Chat, ChatItem, TurnEvent } from './capi'

const calls: { path: string; body: Record<string, unknown> }[] = []
let events: TurnEvent[] = []
let refuse: Error | null = null
// drop: thrown after the events, as a stream the network cut.
let drop: Error | null = null
const windows: Record<string, Chat> = {}

function chat(ids: number[], more = false): Chat {
  const items: ChatItem[] = ids.flatMap((q) => [{ kind: 'user', id: String(q), text: `q${q}` }, { kind: 'answer', id: String(q + 1000), text: `a${q}`, run: q * 10 }] as ChatItem[])
  return {
    id: 7, title: 'T', pinned: false, archived: false, createdAt: 'x', updatedAt: 'x', items, sources: [], more, busy: false,
    turns: ids.map((q) => ({ message: q, run: q * 10, runs: [{ id: q * 10, prompt: q, model: 'standin', state: 'done', steps: 1, tokensIn: 1, tokensOut: 1, createdAt: '' }], versions: [q], attachments: [] })),
  }
}

// The live event stream's handlers, called by hand.
const live: Record<string, ((d: any) => void)[]> = {}
const catchUps: (() => void)[] = []
vi.mock('../../lib/events', () => ({
  on: (type: string, h: (d: any) => void) => {
    (live[type] ??= []).push(h)
    return () => { live[type] = live[type].filter((x) => x !== h) }
  },
  onCatchUp: (h: () => void) => {
    catchUps.push(h)
    return () => { catchUps.splice(catchUps.indexOf(h), 1) }
  },
}))

vi.mock('./capi', () => ({
  capi: {
    chat: vi.fn(async (_id: number, w: { turns?: number; before?: number }) => windows[`${w.turns ?? 0}:${w.before ?? 0}`]),
    stop: vi.fn(async () => {}),
    branch: vi.fn(async () => chat([1, 2])),
  },
  streamTurn: vi.fn(async (path: string, body: Record<string, unknown>, on: (e: TurnEvent) => void) => {
    calls.push({ path, body })
    if (refuse) throw refuse
    for (const e of events) on(e)
    if (drop) throw drop
  }),
}))

const { ChatStore, FIRST, OLDER } = await import('./store')
const { watch } = await import('./watch')
const { capi, streamTurn } = await import('./capi')

// A store whose frames are run by hand, 16 ms apart.
function made() {
  const frames: (() => void)[] = []
  let t = 0
  const s = new ChatStore((fn) => frames.push(fn), () => (t += 16))
  let drawn = 0
  s.subscribe(() => drawn++)
  return { s, frames, drawn: () => drawn, flush: () => frames.splice(0).forEach((f) => f()) }
}

beforeEach(() => {
  calls.length = 0
  events = []
  refuse = null
  drop = null
  vi.mocked(capi.chat).mockClear()
  for (const k of Object.keys(windows)) delete windows[k]
  vi.stubGlobal('crypto', { randomUUID: () => 'key-1' })
})

describe('the chat store', () => {
  it('opens a window and fetches older turns above it', async () => {
    windows[`${FIRST}:0`] = chat([5, 6], true)
    windows[`${OLDER}:5`] = chat([3, 4], false)
    const { s } = made()
    await s.open(7)
    expect(s.state.thread.turns.map((t) => t.key)).toEqual([5, 6])
    await s.loadOlder()
    expect(s.state.thread.turns.map((t) => t.key)).toEqual([3, 4, 5, 6])
    expect(s.state.thread.more).toBe(false)
    await s.loadOlder() // nothing more: no request
    expect(vi.mocked(capi.chat).mock.calls.length).toBe(2)
  })

  it('sends after the last answer, edits a version, branches from an earlier answer', async () => {
    windows[`${FIRST}:0`] = chat([1, 2, 3])
    windows['1:0'] = chat([9])
    const { s } = made()
    await s.open(7)
    await s.send({ text: 'next', model: 'standin-large', attachments: [4], page: 'Files' })
    expect(calls[0]).toEqual({ path: '/copilot/send', body: { chat: 7, text: 'next', key: 'key-1', model: 'standin-large', attachments: [4], page: 'Files', seen: 30 } })
    await s.open(7)
    await s.send({ text: 'better', edit: 1 })
    expect(calls[1].body).toMatchObject({ edit: 2 })
    expect(calls[1].body.after).toBeUndefined()
    await s.send({ text: 'other way', after: 0 })
    expect(calls[2].body).toMatchObject({ after: 10 })
    expect(calls[2].body.seen).toBeUndefined()
  })

  it('reads the chat again when the question went after answers asked elsewhere', async () => {
    windows[`${FIRST}:0`] = chat([1])
    const { s } = made()
    const unwatch = watch(s)
    await s.open(7)
    // The server put it after turn 2, asked on another device.
    windows['1:0'] = chat([3])
    windows[`${FIRST}:0`] = chat([1, 2, 3])
    events = [
      { type: 'run', follows: 20, run: { id: 30, prompt: 3, model: 'standin', state: 'running', steps: 0, tokensIn: 0, tokensOut: 0, createdAt: '' } },
      { type: 'done', run: { id: 30, prompt: 3, model: 'standin', state: 'done', steps: 1, tokensIn: 1, tokensOut: 1, createdAt: '' } },
    ]
    await s.send({ text: 'q3' })
    expect(calls[0].body).toMatchObject({ seen: 10 })
    expect(s.state.thread.turns.map((t) => t.key)).toEqual([1, 2, 3])
    unwatch()
  })

  it('shows turns made on another device as the live event tells, but not its own', async () => {
    windows[`${FIRST}:0`] = chat([1])
    const { s } = made()
    const unwatch = watch(s)
    await s.open(7)
    windows[`${FIRST}:0`] = chat([1, 2])
    for (const h of live.copilot_chat) h({ chat: 8, run: 20, busy: false }) // another chat
    await Promise.resolve()
    expect(s.state.thread.turns.map((t) => t.key)).toEqual([1])
    for (const h of live.copilot_chat) h({ chat: 7, run: 20, busy: false })
    await vi.waitFor(() => expect(s.state.thread.turns.map((t) => t.key)).toEqual([1, 2]))
    // While a turn is written here, events are its own: nothing is read.
    let release = () => {}
    vi.mocked(streamTurn).mockImplementationOnce(async (_p, _b, on) => {
      on({ type: 'run', run: { id: 30, prompt: 3, model: 'standin', state: 'running', steps: 0, tokensIn: 0, tokensOut: 0, createdAt: '' } })
      await new Promise<void>((r) => { release = r })
    })
    windows['1:0'] = chat([3])
    const sending = s.send({ text: 'q3' })
    await vi.waitFor(() => expect(s.state.live).not.toBeNull())
    const reads = vi.mocked(capi.chat).mock.calls.length
    for (const h of live.copilot_chat) h({ chat: 7, run: 30, busy: true })
    await Promise.resolve()
    expect(vi.mocked(capi.chat).mock.calls.length).toBe(reads)
    release()
    await sending
    // After the stream was down: read again.
    windows[`${FIRST}:0`] = chat([1, 2, 3, 4])
    catchUps.forEach((h) => h())
    await vi.waitFor(() => expect(s.state.thread.turns.map((t) => t.key)).toEqual([1, 2, 3, 4]))
    unwatch()
    expect(live.copilot_chat.length).toBe(0)
  })

  it('draws the words of one frame once, then settles the turn', async () => {
    windows[`${FIRST}:0`] = chat([1])
    windows['1:0'] = chat([2])
    const { s, flush, drawn } = made()
    await s.open(7)
    events = [
      { type: 'run', run: { id: 20, prompt: 2, model: 'standin', state: 'running', steps: 0, tokensIn: 0, tokensOut: 0, createdAt: '' } },
      ...Array.from({ length: 30 }, () => ({ type: 'text', text: 'w ' }) as TurnEvent),
    ]
    const before = drawn()
    // The stream ends without "done" here, so the turn is still live
    // until finish fetches the settled one.
    const p = s.send({ text: 'q' })
    await Promise.resolve()
    // The start and the run event are drawn at once; the 30 words wait
    // for the frame.
    expect(drawn() - before).toBeLessThanOrEqual(3)
    flush()
    await p
    expect(s.state.live).toBeNull()
    expect(s.state.thread.turns.map((t) => t.key)).toEqual([1, 2])
  })

  it('reveals the answer at a steady pace, and all of it on a step or the end', async () => {
    windows[`${FIRST}:0`] = chat([1])
    windows['1:0'] = chat([2])
    const { s, flush, drawn } = made()
    await s.open(7)
    // The pace and the hold-back are their own chunk (stream/index.ts).
    await (await import('./stream')).loadStream()
    // The stream is held open until the test lets it go on.
    let go = () => {}
    const { streamTurn } = await import('./capi')
    vi.mocked(streamTurn).mockImplementationOnce(async (_p, _b, on) => {
      on({ type: 'run', run: { id: 20, prompt: 2, model: 'standin', state: 'running', steps: 0, tokensIn: 0, tokensOut: 0, createdAt: '' } })
      for (const w of ['One ', 'two ', 'three ']) on({ type: 'text', text: w })
      await new Promise<void>((r) => { go = r })
      on({ type: 'step', step: { id: 's1', tool: 'search_files', state: 'done' } as never })
      on({ type: 'text', text: 'Four five' })
      await new Promise<void>((r) => { go = r })
      on({ type: 'done' })
    })
    const p = s.send({ text: 'q' })
    await Promise.resolve()
    const { revealed } = await import('./stream')
    const shown = () => revealed(s.state.live!).items.filter((it) => it.kind === 'answer').map((it) => it.text).join('|')
    // Nothing is revealed before the first frame; the first word on the
    // first frame, then a word every other frame (GAP), each frame that
    // reveals nothing drawing nothing.
    expect(shown()).toBe('')
    flush()
    expect(shown()).toBe('One ')
    const n = drawn()
    flush()
    expect(shown()).toBe('One ')
    expect(drawn()).toBe(n)
    flush()
    expect(shown()).toBe('One two ')
    // A step makes the words before it working (the Summary's, never
    // the answer: thread.ts asWorking), at once.
    go()
    await Promise.resolve()
    await Promise.resolve()
    expect(shown().startsWith('|')).toBe(true)
    expect(s.state.live!.turn.items[0].reasoning).toBe('One two three ')
    flush()
    expect(shown()).toBe('|Four ')
    // The end shows everything at once.
    go()
    await p
    expect(s.state.live).toBeNull()
  })

  it('draws nothing for words that arrive while the reveal waits', async () => {
    // A word arriving is not drawn by itself: it is buffered, and only
    // the reveal's frames draw. Drawing on each arrival as well made a
    // commit a frame that showed nothing new (488 to 523 commits for a
    // 400-word answer on GitHub, copilot-speed.spec.ts).
    windows[`${FIRST}:0`] = chat([1])
    windows['1:0'] = chat([2])
    const { s, flush, drawn } = made()
    await s.open(7)
    await (await import('./stream')).loadStream()
    let push: (w: string) => void = () => {}
    let end = () => {}
    const { streamTurn } = await import('./capi')
    vi.mocked(streamTurn).mockImplementationOnce(async (_p, _b, on) => {
      on({ type: 'run', run: { id: 20, prompt: 2, model: 'standin', state: 'running', steps: 0, tokensIn: 0, tokensOut: 0, createdAt: '' } })
      push = (w) => on({ type: 'text', text: w })
      await new Promise<void>((r) => { end = r })
      on({ type: 'done' })
    })
    const p = s.send({ text: 'q' })
    await Promise.resolve()
    const { revealed } = await import('./stream')
    const shown = () => revealed(s.state.live!).items.filter((it) => it.kind === 'answer').map((it) => it.text).join('|')
    push('One ')
    flush()
    expect(shown()).toBe('One ')
    // The next word comes within GAP of the first: buffered, not drawn.
    const n = drawn()
    push('two ')
    flush()
    expect(shown()).toBe('One ')
    expect(drawn()).toBe(n)
    // Its frame after GAP reveals it, in one commit.
    flush()
    expect(shown()).toBe('One two ')
    expect(drawn()).toBe(n + 1)
    end()
    await p
  })

  it('keeps every turn when older ones come in while an answer is written', async () => {
    windows[`${FIRST}:0`] = chat([5, 6], true)
    windows[`${OLDER}:5`] = chat([3, 4])
    windows['1:0'] = chat([7])
    const { s } = made()
    await s.open(7)
    let end = () => {}
    vi.mocked(streamTurn).mockImplementationOnce(async (_p, _b, on) => {
      on({ type: 'run', run: { id: 70, prompt: 7, model: 'standin', state: 'running', steps: 0, tokensIn: 0, tokensOut: 0, createdAt: '' } })
      await new Promise<void>((r) => { end = r })
    })
    const p = s.send({ text: 'q7' })
    await s.loadOlder()
    expect(s.state.thread.turns.slice(0, s.state.live!.cut).map((t) => t.key)).toEqual([3, 4, 5, 6])
    // Nothing else is asked meanwhile: the answer being written goes on.
    const writing = s.state.live
    expect(await s.send({ text: 'better', edit: 0 })).toContain('still answering')
    expect(s.state.live).toBe(writing)
    end()
    await p
    expect(s.state.thread.turns.map((t) => t.key)).toEqual([3, 4, 5, 6, 7])
  })

  it('gives a refused question back and leaves the thread as it was', async () => {
    windows[`${FIRST}:0`] = chat([1])
    const { s } = made()
    await s.open(7)
    const { ApiError } = await import('../../api/client')
    refuse = new ApiError(409, 'busy', 'The chat is answering')
    expect(await s.send({ text: 'q' })).toBe('The chat is answering')
    expect(s.state.live).toBeNull()
    expect(s.state.thread.turns.length).toBe(1)
    expect(s.state.error).toBe('The chat is answering')
  })

  it('shows the saved answer when the stream drops after the turn was taken', async () => {
    windows[`${FIRST}:0`] = chat([1])
    const { s } = made()
    await s.open(7)
    events = [{ type: 'run', run: { id: 20, prompt: 2, model: 'standin', state: 'running', steps: 0, tokensIn: 0, tokensOut: 0 } }, { type: 'text', text: 'Half an ' }]
    drop = new TypeError('Load failed')
    windows['1:0'] = chat([2])
    // Still answering on the server at first: read again until it ends.
    vi.mocked(capi.chat).mockImplementationOnce(async () => ({ ...chat([2]), busy: true }))
    vi.useFakeTimers()
    try {
      const p = s.send({ text: 'q2' })
      await vi.advanceTimersByTimeAsync(2000)
      expect(await p).toBe('')
    } finally {
      vi.useRealTimers()
    }
    expect(s.state.error).toBe('')
    expect(s.state.live).toBeNull()
    expect(s.state.thread.turns.map((t) => t.key)).toEqual([1, 2])
    expect(vi.mocked(capi.chat).mock.calls.length).toBe(3)
  })

  it('says why a dropped stream failed only when the chat cannot be read either', async () => {
    windows[`${FIRST}:0`] = chat([1])
    const { s } = made()
    await s.open(7)
    events = [{ type: 'run', run: { id: 20, prompt: 2, model: 'standin', state: 'running', steps: 0, tokensIn: 0, tokensOut: 0 } }]
    drop = new TypeError('Load failed')
    vi.mocked(capi.chat).mockImplementationOnce(async () => { throw new TypeError('Load failed') })
    expect(await s.send({ text: 'q2' })).toBe('')
    expect(s.state.error).toBe('The Copilot could not be reached')
  })

  it('continues the answer of a turn', async () => {
    windows[`${FIRST}:0`] = chat([1, 2])
    windows['1:0'] = chat([2])
    const { s } = made()
    await s.open(7)
    await s.cont(1)
    expect(calls[0]).toEqual({ path: '/copilot/chats/7/runs/20/continue', body: {} })
  })

  it('stops through the server, from any tab', async () => {
    windows[`${FIRST}:0`] = chat([1])
    const { s } = made()
    await s.open(7)
    await s.stop()
    expect(capi.stop).toHaveBeenCalledWith(7)
  })
})
