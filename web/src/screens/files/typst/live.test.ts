// Co-editing's catching up (live.ts): news of a newer version that comes
// while the editor is still applying its last pull is not lost. On WebKit
// with two windows typing at once, the news of a co-editor's last
// keystrokes came during the previous pull; the editor dropped it and
// showed a text without them until someone typed again
// (e2e/typst-live.spec.ts, 2026-12-05).
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ChangeSet } from '@codemirror/state'
import { EditorView } from '@codemirror/view'

const api = vi.fn()
const handlers = new Map<string, (d: unknown) => void>()
vi.mock('../../../api/client', () => ({
  api: (...a: unknown[]) => api(...a),
  ApiError: class extends Error {
    constructor(readonly status: number, readonly code: string, message: string) { super(message) }
  },
}))
vi.mock('../../../lib/events', () => ({
  on: (t: string, h: (d: unknown) => void) => {
    handlers.set(t, h)
    return () => handlers.delete(t)
  },
}))

const file = 7
const epoch = 'e1'
const start = 'abc'
// Two changes by another editor: "X" at the start (version 1), then "Y"
// at the end (version 2).
const v1 = ChangeSet.of({ from: 0, insert: 'X' }, start.length)
const v2 = ChangeSet.of({ from: 4, insert: 'Y' }, start.length + 1)
const update = (version: number, c: ChangeSet) => ({ version, clientId: 'other', changes: c.toJSON() })

let view: EditorView | null = null
afterEach(() => {
  view?.destroy()
  view = null
  handlers.clear()
})
// Calls the tests do not expect are kept and shown, not thrown inside
// the code under test (where its own catch would hide them).
let unexpected: unknown[][] = []
const odd = (a: unknown[]) => {
  unexpected.push(a)
  return Promise.resolve(undefined)
}
beforeEach(() => {
  api.mockReset()
  unexpected = []
})

test('news of a version that comes during a pull is fetched, not dropped', async () => {
  const { Live } = await import('./live')
  // The server's answers: the session, then each GET /updates held
  // until the test lets it go.
  const pulls: { after: number; answer: (u: unknown) => void }[] = []
  api.mockImplementation((...a: unknown[]) => {
    const path = a[1]
    if (typeof path !== 'string') return odd(a)
    if (path.endsWith('/join')) return Promise.resolve({ epoch, version: 0, text: start, editors: [] })
    if (path.includes('/updates')) {
      const after = Number(new URL(path, 'http://x').searchParams.get('after'))
      return new Promise((answer) => pulls.push({ after, answer }))
    }
    return Promise.resolve({ editors: [] })
  })
  const live = new Live(file, { reset: () => {}, editors: () => {}, state: () => {} })
  const s = await live.join()
  view = new EditorView({ doc: s.text, extensions: live.extension(s), parent: document.body })

  // Version 1 is announced: a pull starts.
  handlers.get('typst.live')!({ file, epoch, version: 1 })
  expect(pulls.map((p) => p.after)).toEqual([0])
  // Version 2 is announced while that pull is still under way (its answer
  // has only version 1).
  handlers.get('typst.live')!({ file, epoch, version: 2 })
  pulls[0].answer({ updates: [update(1, v1)] })
  await vi.waitFor(() => expect(pulls.map((p) => p.after)).toEqual([0, 1]))
  pulls[1].answer({ updates: [update(2, v2)] })
  await vi.waitFor(() => expect(view!.state.doc.toString()).toBe('XabcY'))
  expect(unexpected).toEqual([])
  live.close()
})

test('a pull asked for during another is waited for, with what came since', async () => {
  const { Live } = await import('./live')
  const pulls: ((u: unknown) => void)[] = []
  api.mockImplementation((...a: unknown[]) => {
    const path = a[1]
    if (typeof path !== 'string') return odd(a)
    if (path.endsWith('/join')) return Promise.resolve({ epoch, version: 0, text: start, editors: [] })
    if (path.includes('/updates')) return new Promise((answer) => pulls.push(answer))
    return Promise.resolve({ editors: [] })
  })
  const live = new Live(file, { reset: () => {}, editors: () => {}, state: () => {} })
  const s = await live.join()
  view = new EditorView({ doc: s.text, extensions: live.extension(s), parent: document.body })

  void live.pull()
  let done = false
  // A second caller (a push that just landed) waits until the editor has
  // everything up to the moment it asked, not just the earlier answer.
  const second = live.pull().then(() => { done = true })
  pulls[0]({ updates: [update(1, v1)] })
  await vi.waitFor(() => expect(pulls.length).toBe(2))
  expect(done).toBe(false)
  pulls[1]({ updates: [update(2, v2)] })
  await second
  expect(view.state.doc.toString()).toBe('XabcY')
  expect(unexpected).toEqual([])
  live.close()
})

// The server of the tests below: a session from `start`, and each other
// request answered by what the test gives for its last word.
function server(answers: Record<string, (body: never) => unknown>) {
  api.mockImplementation((...a: unknown[]) => {
    const path = a[1]
    if (typeof path !== 'string') return odd(a)
    const word = path.split('/').pop()!.split('?')[0]
    if (answers[word]) return Promise.resolve().then(() => answers[word](a[2] as never))
    if (word === 'join') return Promise.resolve({ epoch, version: 0, text: start, editors: [] })
    if (word === 'updates') return Promise.resolve({ updates: [] })
    return Promise.resolve({ editors: [] })
  })
}

test('what is unsent holds the page and is not reported as sent', async () => {
  const { Live } = await import('./live')
  const { ApiError } = await import('../../../api/client')
  let refuse: Error | null = new TypeError('Failed to fetch')
  let pushes = 0
  server({ push: () => { pushes++; if (refuse) throw refuse; return { version: 1 } } })
  const states: string[] = []
  const live = new Live(file, { reset: () => {}, editors: () => {}, state: (s, why) => states.push(why ?? s) })
  const s = await live.join()
  view = new EditorView({ doc: s.text, extensions: live.extension(s), parent: document.body })
  expect(live.unsent()).toBe(false)
  view.dispatch({ changes: { from: 3, insert: 'd' } })
  expect(live.unsent()).toBe(true)
  expect(await live.settle()).toBe(false)
  expect(states).toContain('offline')
  const leave = new Event('beforeunload', { cancelable: true })
  dispatchEvent(leave)
  expect(leave.defaultPrevented).toBe(true)
  // A refusal is said in the server's words.
  refuse = new ApiError(413, 'too_large', 'The change is too large')
  expect(await live.settle()).toBe(false)
  expect(states.at(-1)).toBe('The change is too large')
  expect(pushes).toBe(2)
  live.close()
})

test('a refused push is not tried again by itself, a failed one is, once at a time', async () => {
  const { Live } = await import('./live')
  const { ApiError } = await import('../../../api/client')
  vi.useFakeTimers()
  try {
    let error: Error = new TypeError('Failed to fetch')
    let pushes = 0
    server({ push: () => { pushes++; throw error } })
    const live = new Live(file, { reset: () => {}, editors: () => {}, state: () => {} })
    const s = await live.join()
    view = new EditorView({ doc: s.text, extensions: live.extension(s), parent: document.body })
    for (let i = 0; i < 3; i++) {
      view.dispatch({ changes: { from: 0, insert: 'd' } })
      await vi.advanceTimersByTimeAsync(1)
    }
    expect(pushes).toBe(3)
    // Three failures, one retry.
    await vi.advanceTimersByTimeAsync(3000)
    expect(pushes).toBe(4)
    error = new ApiError(403, 'forbidden', 'No')
    await vi.advanceTimersByTimeAsync(3000)
    expect(pushes).toBe(5)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(pushes).toBe(5)
    live.close()
  } finally {
    vi.useRealTimers()
  }
})

test('a file no longer shared stands still, and that is said once', async () => {
  const { Live } = await import('./live')
  const { ApiError } = await import('../../../api/client')
  server({ push: () => { throw new ApiError(404, 'not_found', 'Not found') } })
  const said: (string | undefined)[] = []
  const live = new Live(file, { reset: () => {}, editors: () => {}, state: (_, why) => said.push(why) })
  const s = await live.join()
  view = new EditorView({ doc: s.text, extensions: live.extension(s), parent: document.body })
  view.dispatch({ changes: { from: 0, insert: 'd' } })
  expect(await live.settle()).toBe(false)
  expect(await live.settle()).toBe(false)
  expect(said.filter(Boolean)).toEqual(['You no longer have access to this file'])
  expect(view.state.readOnly).toBe(true)
  live.close()
})

test('typing while the session is joined again is merged, and a failed rejoin is offline', async () => {
  const { Live } = await import('./live')
  const { ApiError } = await import('../../../api/client')
  type Body = { base: string; text: string }
  const asked: Body[] = []
  let answer: 'fail' | 'ok' = 'fail'
  server({
    push: () => { throw new ApiError(409, 'live_epoch', 'over') },
    rejoin: (b: Body) => {
      if (answer === 'fail') throw new TypeError('Failed to fetch')
      asked.push({ base: b.base, text: b.text })
      // Typed while the server answers the first time.
      if (asked.length === 1) view!.dispatch({ changes: { from: view!.state.doc.length, insert: 'e' } })
      return { epoch: 'e2', version: 4, text: b.text, editors: [] }
    },
  })
  const states: string[] = []
  const resets: string[] = []
  const live = new Live(file, { reset: (s) => resets.push(s.text), editors: () => {}, state: (s) => states.push(s) })
  const s = await live.join()
  view = new EditorView({ doc: s.text, extensions: live.extension(s), parent: document.body })
  view.dispatch({ changes: { from: 3, insert: 'd' } })
  expect(await live.settle()).toBe(false)
  expect(states).toEqual(['offline'])
  answer = 'ok'
  await live.settle()
  expect(asked).toEqual([{ base: 'abc', text: 'abcd' }, { base: 'abcd', text: 'abcde' }])
  expect(resets).toEqual(['abcde'])
  live.close()
})

test('a file the server could not write is said once, until it is written', async () => {
  const { Live } = await import('./live')
  server({})
  const states: [string, string | undefined][] = []
  const live = new Live(file, { reset: () => {}, editors: () => {}, state: (s, why) => states.push([s, why]) })
  await live.join()
  const tell = (type: string, d: object) => handlers.get(type)!(d)
  tell('typst.unsaved', { file: file + 1, message: 'No room' })
  expect(states).toEqual([])
  tell('typst.unsaved', { file, message: 'No room' })
  tell('typst.unsaved', { file, message: 'No room' })
  tell('typst.saved', { file })
  tell('typst.unsaved', { file, message: '' })
  expect(states.map((s) => s[0])).toEqual(['refused', 'refused', 'saved', 'refused'])
  expect(states[0][1]).toContain('No room')
  expect(states[1][1]).toBeUndefined()
  expect(states[3][1]).toMatch(/tries again\.$/)
  live.close()
})
