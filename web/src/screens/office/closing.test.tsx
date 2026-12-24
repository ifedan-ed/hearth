// Keep the real frame listener, native bridge and router. Only the engine
// is absent. Its messages come from the frame's window as in the browser.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { arrival, goBack, navigate, usePath, useSearch } from '../../lib/router'
import { OfficeFrame } from './Frame'
import type { OfficeSession } from './api'
import type { Claimed } from './standby'

vi.mock('../../ui/ui', () => ({ Button: 'button', Loading: () => null }))

const ENGINE = 'https://office.example'
const FILES = '/files?sort=name'
const OFFICE = '/office/77'
// at: the page's number in the visit (lib/router.tsx).
const state = { file: 77, at: 1 }
let host: HTMLElement
let root: Root

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  vi.stubGlobal('scrollTo', vi.fn())
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  if (!performance.mark) vi.stubGlobal('performance', { now: () => 0, mark: vi.fn() })
  vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(() => {})
  history.replaceState(null, '', FILES)
  history.pushState(state, '', OFFICE)
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
  history.replaceState(null, '', '/')
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

// Back changes the address before the router is told. Observe the screen
// independently so a premature route change cannot pass for a held one.
function Route() {
  return <output>{usePath() + useSearch()}</output>
}
const screen = () => host.querySelector('output')!.textContent
const address = () => location.pathname + location.search
// leaves waits for the step back that what it does ends in.
async function leaves(what: () => unknown) {
  await act(async () => {
    const popped = new Promise((resolve) => addEventListener('popstate', resolve, { once: true }))
    await what()
    await popped
  })
}
const back = () => leaves(() => history.back())

function open(mode: OfficeSession['mode'] = 'edit', standby?: Claimed) {
  const session: OfficeSession = {
    action: ENGINE + '/edit', engineOrigin: ENGINE, fields: {}, mode, canEdit: true,
    fileId: 77, path: '/draft.docx', name: 'draft.docx', secure: false,
  }
  act(() => root.render(<><Route /><OfficeFrame session={session} standby={standby} onClose={() => goBack(FILES)} /></>))
  const frame = standby?.frame ?? host.querySelector('iframe')!
  const post = vi.spyOn(frame.contentWindow!, 'postMessage').mockImplementation(() => {})
  function request(index = 0): number {
    const [data, origin] = post.mock.calls[index]
    expect(origin).toBe(ENGINE)
    const m = JSON.parse(data)
    expect(m).toMatchObject({ MessageId: 'Hearth_PrepareClose', Values: { Request: expect.any(Number) } })
    return m.Values.Request
  }
  async function send(MessageId: string, Values: object, origin = ENGINE, source = frame.contentWindow) {
    await act(async () => {
      window.dispatchEvent(new MessageEvent('message', { source, origin, data: JSON.stringify({ MessageId, Values }) }))
    })
  }
  const loaded = (capability?: unknown) => send('App_LoadingStatus', { Status: 'Document_Loaded', HearthPrepareClose: capability })
  const reply = (Request: number, Ready: unknown) => send('Hearth_CloseReady', { Request, Ready })
  return { frame, post, request, send, loaded, reply }
}

test('old engines, unadvertised support and read-only documents can close immediately', async () => {
  for (const mode of ['edit', 'view'] as const) {
    const editor = open(mode)
    await editor.loaded(mode === 'view' ? true : undefined)
    if (mode === 'edit') await editor.loaded('true')
    await expect(window.hearthOfficeClose!()).resolves.toBe(true)
    await leaves(() => editor.send('UI_Close', {}))
    expect(screen()).toBe(FILES)
    expect(editor.post).not.toHaveBeenCalled()
    act(() => root.render(null))
    history.pushState(state, '', OFFICE)
  }
})

test('only the active editor can release its own return to Files, once', async () => {
  const editor = open()
  await editor.loaded(true)
  await editor.send('UI_Close', {})
  const Request = editor.request()
  navigate('/mail')
  await expect(window.hearthOfficeClose!()).resolves.toBe(false)
  expect(editor.post).toHaveBeenCalledTimes(1)
  const yes = { Request, Ready: true }
  await editor.send('Hearth_CloseReady', yes, 'https://elsewhere.example')
  await editor.send('Hearth_CloseReady', yes, ENGINE, window)
  await editor.reply(Request + 1, true)
  expect(editor.frame.inert).toBe(true)
  expect(address()).toBe(OFFICE)
  expect(screen()).toBe(OFFICE)
  await leaves(() => editor.reply(Request, true))
  await editor.reply(Request, true)
  expect(editor.frame.inert).toBe(false)
  expect(screen()).toBe(FILES)
  expect(arrival()).toBe('pop')
  // The save was asked for once, not again as the address changed.
  expect(editor.post).toHaveBeenCalledTimes(1)
})

test('Back closes a menu immediately, but the document only after a successful retry', async () => {
  const editor = open()
  await editor.loaded(true)
  history.pushState({ menu: true }, '', OFFICE)
  await back()
  expect(editor.post).not.toHaveBeenCalled()
  await back()
  expect(address()).toBe(FILES)
  expect(screen()).toBe(OFFICE)
  await editor.reply(editor.request(), false)
  expect(address()).toBe(OFFICE)
  expect(history.state).toEqual(state)
  expect(screen()).toBe(OFFICE)
  expect(host.querySelector('[role=alert]')).not.toBeNull()
  await back()
  await editor.reply(editor.request(1), true)
  expect(screen()).toBe(FILES)
  expect(arrival()).toBe('pop')
})

test('a native close can be cancelled and retried without navigating or accepting a late save', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const editor = open()
  await editor.loaded(true)
  const first = window.hearthOfficeClose!()
  const old = editor.request()
  act(() => { vi.advanceTimersByTime(249) })
  expect(host.querySelector('[role=status]')).toBeNull()
  act(() => { vi.advanceTimersByTime(1) })
  const keep = host.querySelector<HTMLButtonElement>('[role=status] button')!
  expect(keep.textContent).toBe('Keep editing')
  act(() => keep.click())
  await expect(first).resolves.toBe(false)
  expect(editor.frame.inert).toBe(false)
  expect(host.querySelector('[role=alert], [role=status]')).toBeNull()
  const second = window.hearthOfficeClose!()
  await editor.reply(old, true)
  expect(editor.frame.inert).toBe(true)
  await editor.reply(editor.request(1), 'true')
  await expect(second).resolves.toBe(false)
  const third = window.hearthOfficeClose!()
  await editor.reply(editor.request(2), true)
  await expect(third).resolves.toBe(true)
  expect(address()).toBe(OFFICE)
  expect(screen()).toBe(OFFICE)
  expect(host.querySelector('[role=alert], [role=status]')).toBeNull()
})

test('an unanswered request times out with the editor usable and a later reply ignored', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const editor = open()
  await editor.loaded(true)
  const result = window.hearthOfficeClose!()
  act(() => { vi.advanceTimersByTime(13_499) })
  expect(editor.frame.inert).toBe(true)
  act(() => { vi.advanceTimersByTime(1) })
  await expect(result).resolves.toBe(false)
  await editor.reply(editor.request(), true)
  expect(editor.frame.inert).toBe(false)
  expect(host.querySelector('[role=alert]')?.textContent).toContain('could not confirm')
  expect(address()).toBe(OFFICE)
})

test('a failed post stays on the page and a stopped standby frame releases its pending check', async () => {
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(8, 52, 340, 640))
  const frame = document.body.appendChild(document.createElement('iframe'))
  const editor = open('edit', { frame, open: () => {}, release: () => frame.remove() })
  await editor.loaded(true)
  editor.post.mockImplementationOnce(() => { throw new Error('editor gone') })
  await act(async () => { await expect(window.hearthOfficeClose!()).resolves.toBe(false) })
  expect(frame.inert).toBe(false)
  // The phone's editor screen forms a stacking context below the kept
  // frame. Its notice belongs beside that frame at the same coordinates.
  const layer = document.querySelector<HTMLElement>('.office-exit-layer')!
  expect(layer.parentElement).toBe(document.body)
  expect(layer.style.left).toBe('8px')
  expect(layer.style.top).toBe('52px')
  expect(layer.style.width).toBe('340px')
  const keep = layer.querySelector<HTMLButtonElement>('[role=alert] button')!
  expect(keep.textContent).toBe('Keep editing')
  act(() => keep.click())
  expect(layer.querySelector('[role=alert]')).toBeNull()
  expect(frame.parentElement).toBe(document.body)
  const old = window.hearthOfficeClose!
  const second = old()
  expect(frame.inert).toBe(true)
  act(() => root.render(null))
  await expect(second).resolves.toBe(false)
  await expect(old()).resolves.toBe(false)
  expect(frame.inert).toBe(false)
  expect(frame.isConnected).toBe(false)
  expect(layer.isConnected).toBe(false)
  expect(window.hearthOfficeClose).toBeUndefined()
  navigate('/mail')
  expect(address()).toBe('/mail')
})

test('Back during a native close leaves the editor at its own address when the save fails', async () => {
  const editor = open()
  await editor.loaded(true)
  const result = window.hearthOfficeClose!()
  await back()
  expect(editor.post).toHaveBeenCalledTimes(1)
  expect(screen()).toBe(OFFICE)
  await editor.reply(editor.request(), false)
  await expect(result).resolves.toBe(false)
  expect(address()).toBe(OFFICE)
  expect(history.state).toEqual(state)
  // A retry must still traverse to the original Files entry.
  await back()
  await editor.reply(editor.request(1), true)
  expect(screen()).toBe(FILES)
})
