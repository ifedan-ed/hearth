// A PDF page that cannot be read is said on its place and not asked for
// without end; Try again opens the document anew.
import { act, createRef } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Opened } from './api'
import Pdf from './Pdf'
import type { ViewHandle } from './view'

const had = vi.hoisted(() => ({ getDocument: vi.fn() }))
vi.mock('../../lib/pdfjs', () => ({
  pdfjs: { getDocument: had.getDocument, TextLayer: class { render() { return Promise.resolve() } cancel() {} } },
  keptWorker: () => ({}), dataOptions: {},
}))
vi.mock('./progress', () => ({ useProgress: () => () => {} }))
vi.mock('./pdflinks', () => ({ linksOf: async () => [], linkLayer: () => null }))

const page = {
  getViewport: ({ scale }: { scale: number }) => ({ width: 600 * scale, height: 400 * scale }),
  render: () => ({ promise: Promise.resolve(), cancel: () => {} }),
  streamTextContent: () => null, imageCoordinates: null,
}
// asked counts how often page 2 was asked for. The mock stops answering
// long after any right number, so a view that asks without end fails the
// test instead of holding it.
let asked = 0
let lost = true
const doc = {
  numPages: 2, getOutline: async () => null, getMetadata: async () => ({}),
  getPage: (n: number) => {
    if (n === 1 || !lost) return Promise.resolve(page)
    return ++asked > 50 ? new Promise(() => {}) : Promise.reject(new Error('the network is away'))
  },
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  vi.spyOn(Element.prototype, 'clientWidth', 'get').mockReturnValue(700)
  vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(900)
  asked = 0
  lost = true
  had.getDocument.mockReset().mockImplementation(() => ({ promise: Promise.resolve(doc), destroy: async () => {} }))
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const opened = { file: { id: 1, path: '/a.pdf', etag: 'e' }, title: 'A', progress: { position: null, percent: 0 }, marks: [] } as unknown as Opened

test('a page that cannot be read says so, once, and Try again reopens', async () => {
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => root.render(<Pdf opened={opened} marks={[]} zoom={1} onSelect={() => {}} onMark={() => {}} onPosition={() => {}} />))
  const broken = () => host.querySelector('.rpdf-page[data-page="2"] .rpdf-broken')
  await vi.waitFor(() => expect(broken()).not.toBeNull())
  // Once to draw it, and once for its size while idle.
  expect(asked).toBeLessThan(5)
  expect(host.querySelector('.rpdf-page[data-page="1"] canvas')).not.toBeNull()
  expect(host.querySelector('.rpdf-page[data-page="1"] .rpdf-broken')).toBeNull()

  lost = false
  await act(async () => broken()!.querySelector('button')!.click())
  await vi.waitFor(() => expect(host.querySelector('.rpdf-page[data-page="2"] canvas')).not.toBeNull())
  expect(had.getDocument).toHaveBeenCalledTimes(2)
  expect(broken()).toBeNull()
  await act(async () => root.unmount())
  host.remove()
})

test('a first page that cannot be read ends Loading with the error', async () => {
  had.getDocument.mockImplementation(() => ({ promise: Promise.resolve({ ...doc, getPage: () => Promise.reject(new Error('broken')) }), destroy: async () => {} }))
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => root.render(<Pdf opened={opened} marks={[]} zoom={1} onSelect={() => {}} onMark={() => {}} onPosition={() => {}} />))
  await vi.waitFor(() => expect(host.querySelector('.loading')).toBeNull())
  expect(host.textContent).not.toBe('')
  await act(async () => root.unmount())
  host.remove()
})

test('Find in the browser passes over a page that cannot be read', async () => {
  const words = { items: [{ str: 'asthma here', hasEOL: true }] }
  had.getDocument.mockImplementation(() => ({ promise: Promise.resolve({ ...doc, numPages: 3, getPage: async (n: number) => ({ ...page, getTextContent: async () => { if (n === 2) throw new Error('broken'); return words } }) }), destroy: async () => {} }))
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const view = createRef<ViewHandle>()
  await act(async () => root.render(<Pdf ref={view} opened={opened} marks={[]} zoom={1} onSelect={() => {}} onMark={() => {}} onPosition={() => {}} />))
  await vi.waitFor(() => expect(view.current?.pdf?.()).toBeTruthy())
  const found = vi.fn()
  view.current!.findLocal!('asthma', new AbortController().signal, found)
  await vi.waitFor(() => expect(found).toHaveBeenLastCalledWith([expect.objectContaining({ page: 1 }), expect.objectContaining({ page: 3 })], true))
  await act(async () => root.unmount())
  host.remove()
})
