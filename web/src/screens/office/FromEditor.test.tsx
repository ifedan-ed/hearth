// Save Copy as while there is no connection: the folder window says so,
// once, whatever failed (reading the folder, putting the copy in it). And a
// copy made while the event stream was down is asked for, once.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { OfficeSession } from './api'
import { FromEditor } from './FromEditor'

let told = (_: unknown) => {}
let back = () => {}
vi.mock('../../lib/events', () => ({
  on: (_type: string, h: typeof told) => { told = h; return () => {} },
  onCatchUp: (h: () => void) => { back = h; return () => {} },
}))

let host: HTMLElement
let root: Root
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  // jsdom draws no dialogs.
  HTMLDialogElement.prototype.showModal = function () { this.open = true }
  vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('Failed to fetch') }))
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
  vi.unstubAllGlobals()
})

const session = { fileId: 7, engineOrigin: 'https://office.example', fields: { access_token: 'token-of-this-tab' } } as unknown as OfficeSession

test('no connection is said once', async () => {
  await act(async () => root.render(<FromEditor editor={() => null} post={() => {}} session={session} />))
  await act(async () => told({ id: 9, session: 'of-this-tab', path: '/Docs/Report.epub', name: 'Report.epub' }))
  const alerts = () => [...host.querySelectorAll('[role=alert]')].map((e) => e.textContent)
  await vi.waitFor(() => expect(alerts()).toEqual(['No connectionTry again']))
  // Another folder is chosen, so the copy has to be moved: that fails too.
  await act(async () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Files')!.click())
  const calls = vi.mocked(fetch).mock.calls.length
  await act(async () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Save here')!.click())
  await vi.waitFor(() => expect(vi.mocked(fetch).mock.calls.length).toBeGreaterThan(calls))
  await act(async () => {})
  expect(alerts()).toEqual(['No connectionTry again'])
})

test('a copy missed while the stream was down is asked for, and offered once', async () => {
  const copy = { id: 9, session: 'of-this-tab', path: '/Docs/Report.epub', name: 'Report.epub' }
  const asked: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    asked.push(url)
    if (url.includes('/office/copies/')) return Response.json({ copy })
    throw new TypeError('Failed to fetch')
  }))
  await act(async () => root.render(<FromEditor editor={() => null} post={() => {}} session={session} />))
  await act(async () => back())
  await vi.waitFor(() => expect(host.textContent).toContain('Save Report.epub in'))
  expect(asked[0]).toContain('/office/copies/-of-this-tab')
  // Told of it as well, and the stream back once more: closed, it stays so.
  await act(async () => { told(copy); back() })
  await act(async () => host.querySelector<HTMLElement>('[aria-label=Close]')!.click())
  expect(host.textContent).not.toContain('Save Report.epub in')
})
