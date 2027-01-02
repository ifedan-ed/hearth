// Leaving an open Office document (screens/office/closing.ts): the editor
// is asked to send its last changes before the screen goes. When it does
// not confirm, the navigation is held and the person can keep editing or
// leave without saving; a frame that is gone holds nothing back. Before
// leave() existed, a stalled editor refused every navigation for good.
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { navigate } from '../../lib/router'
import { officeExit, sendChanges, type ExitState } from './closing'

const origin = 'https://office.test'
let notices: ExitState[]
let sent: { Values: { Request: number } }[]
let frame: HTMLIFrameElement | null
let exit: ReturnType<typeof officeExit>

beforeEach(() => {
  vi.useFakeTimers()
  history.replaceState(null, '', '/office/1')
  notices = []
  sent = []
  frame = { inert: false, contentWindow: { postMessage: (m: string) => { sent.push(JSON.parse(m)) } } } as unknown as HTMLIFrameElement
  exit = officeExit(() => frame, origin, (s) => notices.push(s))
  exit.enable()
})

afterEach(() => {
  exit.stop()
  vi.useRealTimers()
})

test('an editor that confirms lets the navigation go', async () => {
  navigate('/files')
  expect(sent).toHaveLength(1)
  exit.reply(sent[0].Values.Request, true)
  await vi.advanceTimersByTimeAsync(0)
  expect(location.pathname).toBe('/files')
})

test('a stalled editor holds the navigation until the person leaves without saving', async () => {
  navigate('/files')
  await vi.advanceTimersByTimeAsync(13_500)
  expect(location.pathname).toBe('/office/1')
  expect(notices.at(-1)).toBe('failed')
  exit.leave()
  expect(location.pathname).toBe('/files')
  expect(notices.at(-1)).toBe(null)
  // No longer guarded: the next navigation goes at once.
  navigate('/calendar')
  expect(location.pathname).toBe('/calendar')
  expect(sent).toHaveLength(1)
})

test('Back held by a stalled editor goes back when the person leaves', async () => {
  history.pushState(null, '', '/files/folder')
  dispatchEvent(new PopStateEvent('popstate'))
  await vi.advanceTimersByTimeAsync(13_500)
  expect(location.pathname).toBe('/office/1')
  exit.leave()
  await vi.waitFor(() => expect(location.pathname).toBe('/files/folder'))
})

test('a close of its own (a public link) goes when the person leaves', async () => {
  const gone = vi.fn()
  const closed = window.hearthOfficeClose!(gone)
  await vi.advanceTimersByTimeAsync(13_500)
  await expect(closed).resolves.toBe(false)
  expect(gone).not.toHaveBeenCalled()
  exit.leave()
  expect(gone).toHaveBeenCalledTimes(1)
})

test('Keep editing stays on the document', async () => {
  navigate('/files')
  await vi.advanceTimersByTimeAsync(13_500)
  exit.cancel()
  exit.leave()
  expect(location.pathname).toBe('/office/1')
})

test('a frame that is gone does not hold the navigation', async () => {
  frame = null
  navigate('/files')
  await vi.advanceTimersByTimeAsync(0)
  expect(location.pathname).toBe('/files')
  expect(notices).not.toContain('failed')
})

test('sending has the editor send its changes and stays', async () => {
  const sending = sendChanges()
  expect(sent).toHaveLength(1)
  exit.reply(sent[0].Values.Request, true)
  expect(await sending).toBe(true)
  expect(location.pathname).toBe('/office/1')
})

test('sending while the editor is stalled says so, with no choice to leave', async () => {
  const sending = sendChanges()
  await vi.advanceTimersByTimeAsync(13_500)
  expect(await sending).toBe(false)
  expect(notices.filter(Boolean)).toEqual([])
  expect(frame!.inert).toBe(false)
})

test('with no document open there is nothing to send', async () => {
  exit.stop()
  expect(await sendChanges()).toBe(true)
  expect(sent).toHaveLength(0)
})
