// The uploader: a folder with something unreadable in it goes on and says
// so, and the page is held until what was queued has gone.
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { fromDrop, useUploader, type Uploader } from './uploads'
import type { Captured } from './dropcapture'

const had = vi.hoisted(() => ({ toast: vi.fn(), send: vi.fn(), mkdir: vi.fn() }))
vi.mock('./upload', () => ({ uploadFile: had.send }))
vi.mock('./links', () => ({ clearLinks: () => {}, linkActive: () => false, linkName: () => '', useLinkUploads: () => [] }))
vi.mock('./fapi', async (real) => ({ ...await real<object>(), filesApi: { mkdir: had.mkdir, list: async () => ({ children: [] }) } }))
vi.mock('../../ui/ui', async (real) => ({ ...await real<object>(), toast: had.toast }))

const file = (name: string) => ({
  isDirectory: false, name,
  file: (ok: (f: File) => void, bad: (e: Error) => void) => (name === 'locked' ? bad(new Error('NotReadableError')) : ok(new File(['x'], name))),
})
const folder = (name: string, inside: object[]) => ({
  isDirectory: true, name,
  createReader: () => { let left = inside; return { readEntries: (ok: (es: object[]) => void) => { ok(left); left = [] } } },
})
const drop = (e: object) => [{ entry: e, file: null }] as unknown as Captured[]

let host: HTMLElement
let up: Uploader
function Screen() {
  up = useUploader(() => {})
  return up.elements
}
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  for (const f of Object.values(had)) f.mockReset()
  had.mkdir.mockResolvedValue({})
  host = document.body.appendChild(document.createElement('div'))
})
afterEach(() => { host.remove(); vi.unstubAllGlobals() })

const leaving = () => {
  const e = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(e)
  return e.defaultPrevented
}
const later = (ms: number) => act(() => new Promise<void>((r) => setTimeout(r, ms)))

test('a walk goes on past what cannot be read, and counts it', async () => {
  const names: string[] = []
  let unread = 0
  await fromDrop(drop(folder('Trip', [file('a'), file('locked'), file('b'), folder('Day 2', [file('c')])])))
    .walk((files, _, n = 0) => { names.push(...files.map((f) => f.rel)); unread += n }, new AbortController().signal)
  expect(names.sort()).toEqual(['Trip/Day 2/c', 'Trip/a', 'Trip/b'])
  expect(unread).toBe(1)
})

test('the panel says what was not uploaded', async () => {
  had.send.mockResolvedValue(undefined)
  const root = createRoot(host)
  act(() => root.render(<Screen />))
  await act(() => up.send(fromDrop(drop(folder('Trip', [file('a'), file('locked'), file('b')]))), '/', []))
  await later(500)
  expect(host.textContent).toContain('1 not uploaded')
  act(() => root.unmount())
})

test('the page is held while files go up, also once the screen is left, and a failure is then said', async () => {
  let fail = (_: Error) => {}
  had.send.mockReturnValue(new Promise((_, no) => { fail = no }))
  const root = createRoot(host)
  act(() => root.render(<Screen />))
  expect(leaving()).toBe(false)
  await act(() => up.send(fromDrop(drop(folder('Trip', [file('a')]))), '/', []))
  await later(300)
  expect(leaving()).toBe(true)
  act(() => root.unmount())
  expect(leaving()).toBe(true)
  fail(new Error('gone'))
  await later(500)
  expect(leaving()).toBe(false)
  expect(had.toast).toHaveBeenCalledWith('1 file was not uploaded')
})

test('a folder sent again is made again', async () => {
  had.send.mockResolvedValue(undefined)
  const root = createRoot(host)
  act(() => root.render(<Screen />))
  for (const times of [1, 2]) {
    await act(() => up.send(fromDrop(drop(folder('Trip', [file('a')]))), '/', []))
    await later(300)
    expect(had.mkdir).toHaveBeenCalledTimes(times)
  }
  act(() => root.unmount())
})

test('an upload that failed without a network goes on once it is back', async () => {
  vi.stubGlobal('navigator', { onLine: false })
  had.send.mockRejectedValueOnce(new Error('lost')).mockResolvedValue(undefined)
  const root = createRoot(host)
  act(() => root.render(<Screen />))
  await act(() => up.send(fromDrop(drop(folder('Trip', [file('a')]))), '/', []))
  await later(300)
  expect(host.textContent).toContain('1 not uploaded')
  act(() => void window.dispatchEvent(new Event('online')))
  await later(500)
  expect(had.send).toHaveBeenCalledTimes(2)
  expect(host.textContent).not.toContain('not uploaded')
  act(() => root.unmount())
})
