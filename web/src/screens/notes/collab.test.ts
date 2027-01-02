// NoteSync with the network gone: the edit is kept and tried again at a
// calm pace. It once asked again at once, thousands of times a second.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import * as Y from 'yjs'
import { ApiError } from '../../api/client'

const push = vi.fn()
const save = vi.fn()
const join = vi.fn(async () => [])
const missed = vi.fn(async () => ({ updates: [], last: 0 }))
const page = vi.fn()
const heard = new Map<string, (d: object) => void>()
vi.mock('./napi', () => ({
  // (a test's own bytes, or an update with nothing in it)
  fromB64: (s: unknown) => s instanceof Uint8Array ? s : new Uint8Array(2),
  napi: { page, push, save, join, leave: async () => {}, updatesAfter: missed },
}))
vi.mock('../../lib/events', () => ({ on: (type: string, f: (d: object) => void) => { heard.set(type, f); return () => {} } }))

const { NoteSync } = await import('./collab')

beforeEach(() => void vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

it('tries a dropped edit every two seconds, and sends it once when the network is back', async () => {
  push.mockReset().mockRejectedValue(new TypeError('offline'))
  const sync = new NoteSync('p', true, null, 0, { reload: () => {}, viewers: () => {}, changed: () => {} })
  sync.doc.getText('t').insert(0, 'a')
  await vi.advanceTimersByTimeAsync(9_000)
  expect(push.mock.calls.length).toBe(5)
  expect(sync.idle()).toBe(false)
  push.mockReset().mockResolvedValue({ seq: 1 })
  await vi.advanceTimersByTimeAsync(5_000)
  expect(push).toHaveBeenCalledTimes(1)
  expect(sync.idle()).toBe(true)
  sync.close()
})

const hooks = { reload: () => {}, viewers: () => {}, changed: () => {} }
const text = (doc: Y.Doc) => ({ type: 'doc', text: doc.getText('t').toString() })

it('sends what was typed last though the page was left meanwhile', async () => {
  let arrive = (_: { seq: number }) => {}
  push.mockReset().mockImplementationOnce(() => new Promise((ok) => { arrive = ok })).mockResolvedValue({ seq: 2 })
  const sync = new NoteSync('p', true, null, 0, hooks)
  sync.doc.getText('t').insert(0, 'a')
  sync.doc.getText('t').insert(1, 'b')
  sync.close()
  arrive({ seq: 1 })
  await vi.advanceTimersByTimeAsync(1)
  expect(push).toHaveBeenCalledTimes(2)
  expect(sync.idle()).toBe(true)
})

it('saves a page left without a connection once it is back', async () => {
  push.mockReset().mockRejectedValue(new TypeError('offline'))
  save.mockReset()
  const sync = new NoteSync('q', true, null, 0, hooks)
  sync.doc.getText('t').insert(0, 'typed offline')
  sync.close()
  const saved = sync.saveLater(text)
  await vi.advanceTimersByTimeAsync(9_000)
  expect(save).not.toHaveBeenCalled()
  push.mockReset().mockResolvedValue({ seq: 1 })
  save.mockRejectedValueOnce(new ApiError(502, '', '')).mockResolvedValue({})
  await vi.advanceTimersByTimeAsync(9_000)
  expect(await saved).toBe(true)
  expect(save.mock.calls.map((c) => [c[1].text, c[3]])).toEqual([['typed offline', 1], ['typed offline', 1]])
})

it('stops at a refusal, and says so', async () => {
  push.mockReset().mockRejectedValue(new ApiError(404, 'not_found', 'Gone'))
  save.mockReset().mockRejectedValue(new ApiError(404, 'not_found', 'Gone'))
  const sync = new NoteSync('r', true, null, 0, hooks)
  sync.doc.getText('t').insert(0, 'a')
  sync.close()
  const saved = sync.saveLater(text)
  await vi.advanceTimersByTimeAsync(9_000)
  expect(await saved).toBe(false)
  const asked = push.mock.calls.length
  await vi.advanceTimersByTimeAsync(9_000)
  expect(push).toHaveBeenCalledTimes(asked)
})

it('joins again when another tab of the browser left the page', async () => {
  const viewers = vi.fn()
  const sync = new NoteSync('s', true, null, 0, { ...hooks, viewers })
  await vi.advanceTimersByTimeAsync(1)
  join.mockClear()
  missed.mockClear()
  viewers.mockClear()
  heard.get('notes.presence')!({ page: 'other', viewers: [], left: true })
  expect(join).not.toHaveBeenCalled()
  heard.get('notes.presence')!({ page: 's', viewers: [], left: true })
  await vi.advanceTimersByTimeAsync(1)
  expect(join).toHaveBeenCalledTimes(1)
  expect(missed).toHaveBeenCalledTimes(1)
  sync.close()
})

it('saves what another typed when nobody else does, and says so when it was lost', async () => {
  const changed = vi.fn()
  const reload = vi.fn()
  const sync = new NoteSync('w', true, null, 0, { ...hooks, changed, reload })
  await vi.advanceTimersByTimeAsync(1)
  // An update with nothing in it.
  const came = () => heard.get('notes.update')!({ page: 'w', client: 'other', seq: 1, data: '' })
  came()
  await vi.advanceTimersByTimeAsync(5_000)
  heard.get('notes.saved')!({ page: 'w' })
  await vi.advanceTimersByTimeAsync(20_000)
  expect(changed).not.toHaveBeenCalled()
  came()
  heard.get('notes.reset')!({ page: 'w' })
  expect(reload).toHaveBeenCalledWith(true)
  await vi.advanceTimersByTimeAsync(13_000)
  expect(changed).toHaveBeenCalledTimes(1)
  sync.close()
})

it('takes a newer state in where it stands, and loads a text started again', async () => {
  const folded = new ApiError(409, 'not_ready', 'Open the page again')
  const first = new Y.Doc()
  first.getText('t').insert(0, 'first ')
  const opened = Y.encodeStateAsUpdate(first)
  push.mockReset().mockRejectedValue(new TypeError('offline'))
  const reload = vi.fn()
  const sync = new NoteSync('u', true, opened, 1, { ...hooks, reload })
  await vi.advanceTimersByTimeAsync(1)
  sync.doc.getText('t').insert(6, 'mine ')
  first.getText('t').insert(0, 'theirs ')
  missed.mockRejectedValueOnce(folded)
  page.mockResolvedValueOnce({ ystate: Y.encodeStateAsUpdate(first), yseq: 7 })
  await sync.catchUp()
  expect(sync.doc.getText('t').toString()).toBe('theirs first mine ')
  expect([sync.seq, reload.mock.calls.length]).toEqual([7, 0])

  const again = new Y.Doc()
  again.getText('t').insert(0, 'another text')
  missed.mockRejectedValueOnce(folded)
  page.mockResolvedValueOnce({ ystate: Y.encodeStateAsUpdate(again), yseq: 9 })
  await sync.catchUp()
  expect(sync.doc.getText('t').toString()).toBe('theirs first mine ')
  expect(reload).toHaveBeenCalledTimes(1)
  sync.close()
})
