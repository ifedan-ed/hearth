// The rows' store: which answers it takes, rows found by their id wherever
// they stand, and every window of a range fetched before it is worked on.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { RETRY, useRows, WINDOW, type RowStore } from './rows'
import type { Ask, Page, Row } from './tapi'

type Call = { ask: Ask; offset: number; answer: (p: Page) => Promise<void>; fail: () => Promise<void> }
const calls = vi.hoisted(() => [] as unknown[])
vi.mock('./tapi', () => ({ tapi: { rows: (_: number, ask: Ask, at: { offset?: number; after?: string }) => new Promise((ok, no) => {
  calls.push({ ask, offset: at.after ? Number(at.after) : at.offset ?? 0, answer: (p: Page) => act(async () => ok(p)), fail: () => act(async () => no(new Error('offline'))) })
}) } }))
const asked = calls as Call[]

const row = (id: number, version = 1) => ({ id, version, data: { title: `Row ${id}` }, canEdit: true }) as unknown as Row
// page is the window at offset of the rows with these ids.
const page = (ids: number[], offset = 0): Page => ({ rows: ids.slice(offset, offset + WINDOW).map((i) => row(i)), total: offset ? 0 : ids.length,
  next: offset + WINDOW < ids.length ? String(offset + WINDOW) : undefined, people: {}, lookups: {} }) as unknown as Page
const upTo = (n: number, from = 1) => Array.from({ length: n }, (_, i) => from + i)

let root: Root
let store: RowStore
function Use({ ask }: { ask: Ask }) { store = useRows(1, ask); return null }
const show = (ask: Ask = {}) => act(async () => root.render(<Use ask={ask} />))
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  asked.length = 0
  root = createRoot(document.createElement('div'))
})
afterEach(() => { act(() => root.unmount()); vi.unstubAllGlobals() })

test('an answer to the filter before is not put among the new rows', async () => {
  const old = upTo(1000), now = upTo(1000, 5001)
  await show()
  await asked[0].answer(page(old))
  act(() => store.want(200, 210))
  const late = asked[1]
  await show({ q: 'new' })
  await asked[2].answer(page(now))
  await late.answer(page(old, 200))
  expect(store.at(0)?.id).toBe(5001)
  expect(store.at(200)).toBeUndefined()
  // The window is asked for again, with the new filter.
  act(() => store.want(200, 210))
  expect(asked[3].ask).toEqual({ q: 'new' })
  await asked[3].answer(page(now, 200))
  expect(store.at(200)?.id).toBe(5201)
})

test('a row is found, and a saved one put, where it stands now', async () => {
  await show()
  await asked[0].answer(page([1, 2, 3]))
  expect(store.partial).toBe(false)
  act(() => store.reload())
  await asked[1].answer(page([9, 1, 2, 3]))
  expect(store.indexOf(2)).toBe(2)
  act(() => store.put(row(2, 7)))
  expect(store.at(2)?.version).toBe(7)
  expect(store.at(1)).toMatchObject({ id: 1, version: 1 })
  act(() => store.put(row(44)))
  expect(store.find(44)).toBeUndefined()
})

test('a range is fetched whole, also when a reload comes in between', async () => {
  const ids = upTo(500)
  await show()
  await asked[0].answer(page(ids))
  expect(store.partial).toBe(true)
  expect(store.load(0, 199)).toBeUndefined()
  let done = false
  const all = store.load(0, 499)!.then(() => { done = true })
  await asked[1].answer(page(ids, 200))
  expect(done).toBe(false)
  act(() => store.reload())
  await asked[3].answer(page([...ids, 501]))
  await asked[2].answer(page(ids, 400))
  expect(done).toBe(false)
  await asked[4].answer(page([...ids, 501], 200))
  await asked[5].answer(page([...ids, 501], 400))
  await all
  expect(store.at(499)?.id).toBe(500)
  expect(store.partial).toBe(false)
})

test('a range that cannot be fetched says so', async () => {
  await show()
  await asked[0].answer(page(upTo(300)))
  const all = store.load(0, 299)!
  const said = expect(all).rejects.toThrow('offline')
  await asked[1].fail()
  await said
})

test('a window that could not be fetched is asked for again after a pause', async () => {
  await show()
  await asked[0].answer(page(upTo(500)))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  act(() => store.want(200, 210))
  const before = store.version
  await asked[1].fail()
  act(() => vi.advanceTimersByTime(RETRY))
  vi.useRealTimers()
  // Drawn again, the grid wants what it shows.
  expect(store.version).toBe(before + 1)
  act(() => store.want(200, 210))
  expect(asked[2].offset).toBe(200)
})
