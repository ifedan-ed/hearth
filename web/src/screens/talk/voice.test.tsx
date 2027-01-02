// A voice message recorded is not lost with the microphone or the
// connection: it can still be sent.
import { act, createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

const m = vi.hoisted(() => ({ call: vi.fn(), send: vi.fn(), toast: vi.fn() }))
vi.mock('./crypt', () => ({ call: m.call }))
vi.mock('./store', () => ({ send: m.send }))
vi.mock('./voicetype', () => ({ recordType: () => 'audio/mp4' }))
vi.mock('./media/Voice', () => ({ clock: String }))
vi.mock('../../ui/ui', () => ({
  toast: m.toast,
  IconButton: ({ label, disabled, onClick }: { label: string; disabled?: boolean; onClick: () => void }) => createElement('button', { 'aria-label': label, disabled, onClick }),
}))
const { Recorder } = await import('./voice')

// jsdom's may lack it.
Blob.prototype.arrayBuffer ??= function (this: Blob) {
  return new Promise((done) => {
    const r = new FileReader()
    r.onload = () => done(r.result as ArrayBuffer)
    r.readAsArrayBuffer(this)
  })
}

globalThis.IS_REACT_ACT_ENVIRONMENT = true
let root: Root
let mr: { state: string; onstop: () => void; ondataavailable: (e: { data: Blob }) => void; stop: () => void }
const track = { stop: vi.fn() }
const onDone = vi.fn()
class FakeRecorder {
  state = 'inactive'
  mimeType = 'audio/mp4'
  onstop = () => {}
  ondataavailable = (_: { data: Blob }) => {}
  constructor() { mr = this }
  start() { this.state = 'recording' }
  stop() {
    this.state = 'inactive'
    this.onstop()
  }
}
const press = (label: string) => act(async () => document.querySelector<HTMLButtonElement>(`[aria-label="${label}"]`)!.click())
const mount = () => act(async () => root.render(createElement(Recorder, { room: 3, onDone })))

beforeEach(() => {
  vi.resetAllMocks()
  vi.stubGlobal('MediaRecorder', FakeRecorder)
  vi.stubGlobal('AudioContext', class {
    resume() {}
    close() {}
    createAnalyser() { return { fftSize: 0, getByteTimeDomainData() {} } }
    createMediaStreamSource() { return { connect() {} } }
  })
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: { getUserMedia: async () => ({ getTracks: () => [track] }) } })
  document.body.innerHTML = '<div></div>'
  root = createRoot(document.querySelector('div')!)
})
afterEach(async () => {
  await act(async () => root.unmount())
  vi.unstubAllGlobals()
})

it('offers what was recorded when the microphone goes away', async () => {
  m.call.mockResolvedValue({ id: 9, key: 'k' })
  await mount()
  mr.ondataavailable({ data: new Blob(['speech']) })
  await act(async () => mr.stop())
  expect(m.toast).toHaveBeenCalledWith('The recording stopped')
  expect(track.stop).toHaveBeenCalled()
  expect(onDone).not.toHaveBeenCalled()
  await press('Send voice message')
  await vi.waitFor(() => expect(m.send).toHaveBeenCalledOnce())
  expect(m.send.mock.calls[0][2].voice).toMatchObject({ id: 9, key: 'k', mime: 'audio/mp4' })
  expect(onDone).toHaveBeenCalledOnce()
})

it('keeps the recording for a second try when it could not be stored', async () => {
  m.call.mockRejectedValueOnce(new Error('No connection')).mockResolvedValue({ id: 9, key: 'k' })
  await mount()
  mr.ondataavailable({ data: new Blob(['speech']) })
  await press('Send voice message')
  await vi.waitFor(() => expect(m.toast).toHaveBeenCalledWith('No connection'))
  expect(onDone).not.toHaveBeenCalled()
  await act(async () => {})
  await press('Send voice message')
  await vi.waitFor(() => expect(m.send).toHaveBeenCalledOnce())
  expect(m.call.mock.calls.map((c) => c[1].bytes.length)).toEqual([6, 6])
  expect(onDone).toHaveBeenCalledOnce()
})

it('lets go of the microphone when it cannot record', async () => {
  vi.stubGlobal('MediaRecorder', class { constructor() { throw new Error('NotSupportedError') } })
  await mount()
  expect(track.stop).toHaveBeenCalled()
  expect(onDone).toHaveBeenCalledOnce()
})

it('sends nothing once cancelled', async () => {
  await mount()
  await press('Cancel recording')
  expect(m.call).not.toHaveBeenCalled()
  expect(onDone).toHaveBeenCalledOnce()
})
