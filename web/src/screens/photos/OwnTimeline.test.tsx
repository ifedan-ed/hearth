// The timeline's library while it changes: which answer is shown, what
// stays open and what stays selected. The grid and the viewer are stood
// in for (jsdom lays nothing out); the spine and its windows are made up.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Library } from './api'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }))

// The photos of each view, newest first, and the library's version.
let photos: Record<string, number[]>
let version: number
// Answers held back, by view.
let hold: Record<string, Promise<void> | undefined>

const windowOf = (view: string) => {
  const ids = photos[view]
  return { version, from: 0, ids, keys: ids.map(String), hashes: ids.map(() => ''), flags: ids.map(() => 0), taken: ids.map(() => 0), duration: ids.map(() => 0) }
}

vi.mock('../../api/client', async (real) => ({
  ...(await real<object>()),
  api: vi.fn(async (_method: string, path: string) => {
    const view = new URL(path, 'http://x').searchParams.get('view') ?? 'hidden'
    if (path.includes('/window')) return windowOf(view)
    const first = windowOf(view)
    const answer = { version, count: first.ids.length, days: [1], counts: [first.ids.length], shapes: btoa('\x80'.repeat(first.ids.length)), first }
    await hold[view]
    return answer
  }),
}))

const heard: { photos?: () => void; catchUp?: () => void } = {}
vi.mock('../../lib/events', async (real) => ({
  ...(await real<object>()),
  on: (type: string, f: () => void) => {
    if (type === 'photos') heard.photos = f
    return () => {}
  },
  onCatchUp: (f: () => void) => {
    heard.catchUp = f
    return () => {}
  },
}))

type Grid = { lib: Library; sel: { toggle: (i: number) => void; clear: () => void; size: number; selected: () => number[] }; onStale: () => void }
let grid: Grid
// Every photo the viewer was drawn with.
let seen: (number | undefined)[]
vi.mock('./timeline/Timeline', () => ({ Timeline: (p: Grid) => { grid = p; return <p>{p.lib.view || 'all'}</p> } }))
vi.mock('./viewer/OwnViewer', () => ({ OwnViewer: (p: { lib: Library; index: number }) => { seen.push(p.lib.at(p.index)?.id); return null } }))

const { default: OwnTimeline } = await import('./OwnTimeline')

let host: HTMLElement
let root: Root
const wait = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
const ids = () => Array.from({ length: grid.lib.count }, (_, i) => grid.lib.at(i)?.id)

beforeEach(() => {
  vi.useFakeTimers()
  photos = { '': [30, 20, 10], archive: [5] }
  version = 1
  hold = {}
  seen = []
  history.replaceState(null, '', '/photos')
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.useRealTimers()
})
const draw = async () => {
  await act(async () => root.render(<OwnTimeline dir="/" />))
  await wait(10)
}
const choose = async (label: string) => {
  await act(async () => host.querySelector<HTMLButtonElement>('.ft-mode')!.click())
  const item = [...document.querySelectorAll<HTMLButtonElement>('.rowmenu button')].find((b) => b.textContent === label)!
  await act(async () => item.click())
  await wait(10)
}
// added is a new photo from elsewhere, at the top.
const added = () => {
  photos[''] = [40, ...photos['']]
  version++
}

it('the view already shown, chosen again, stays', async () => {
  await draw()
  await choose('All')
  expect(host.textContent).toContain('all')
  expect(ids()).toEqual([30, 20, 10])
})

it('a late answer of the view before does not replace the one chosen', async () => {
  let letGo = () => {}
  hold[''] = new Promise<void>((r) => { letGo = r })
  await draw()
  await choose('Archived')
  expect(ids()).toEqual([5])
  letGo()
  await wait(10)
  expect(grid.lib.view).toBe('archive')
  expect(ids()).toEqual([5])
})

it('the photo open stays open when one arrives above it', async () => {
  history.replaceState(null, '', '/photos?photo=1')
  await draw()
  expect(seen.at(-1)).toBe(20)
  added()
  heard.photos!()
  await wait(2100)
  expect(ids()).toEqual([40, 30, 20, 10])
  expect(location.search).toBe('?photo=2')
  // Never its neighbour, not even for a moment.
  expect(new Set(seen)).toEqual(new Set([20]))
})

it('a selection stays while photos arrive, and they come once it is let go', async () => {
  await draw()
  await act(async () => grid.sel.toggle(1))
  added()
  heard.photos!()
  await wait(2100)
  expect(grid.sel.selected()).toEqual([1])
  expect(ids()).toEqual([30, 20, 10])
  await act(async () => grid.sel.clear())
  await wait(10)
  expect(ids()).toEqual([40, 30, 20, 10])
})

it('photos that came while the event stream was down are shown after it', async () => {
  await draw()
  added()
  heard.catchUp!()
  await wait(2100)
  expect(ids()).toEqual([40, 30, 20, 10])
})

it('a window of an older library reads the library again', async () => {
  await draw()
  added()
  grid.onStale()
  await wait(2100)
  expect(ids()).toEqual([40, 30, 20, 10])
})
