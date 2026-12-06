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
  ApiError: class extends Error {},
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
