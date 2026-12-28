// The background before a meeting: the person's picture is the covered one
// or none. What draws it is stood in for (it needs a worker and a canvas).
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { choose } from '../talk/call/background/choice'
import { keep } from '../talk/call/picks'
import { Capture } from './capture'

type Fake = { start: (t: unknown) => Promise<void>; change: ReturnType<typeof vi.fn>; end: ReturnType<typeof vi.fn>; fail: () => void }
const made = vi.hoisted(() => ({ covers: [] as Fake[], start: async () => {} }))
vi.mock('../talk/call/background/cover', () => ({
  Cover: class {
    track = 'covered'
    start = () => made.start()
    change = vi.fn(async () => {})
    end = vi.fn()
    constructor(readonly background: string, readonly fail: () => void) { made.covers.push(this as unknown as Fake) }
  },
}))

class Camera extends EventTarget {
  kind = 'video'
  readyState = 'live'
  stop() { this.readyState = 'ended' }
  getSettings() { return { deviceId: 'front' } }
}
let cameras: Camera[]
let capture: Capture
let seen: Set<unknown>
const settled = () => new Promise((r) => setTimeout(r))
const media = Object.assign(new EventTarget(), {
  async getUserMedia() {
    const c = new Camera()
    cameras.push(c)
    return { getTracks: () => [c] }
  },
  enumerateDevices: async () => [],
})

beforeEach(async () => {
  localStorage.clear()
  keep({ background: 'blur', mic: false })
  cameras = []
  seen = new Set()
  made.covers = []
  made.start = async () => {}
  vi.stubGlobal('navigator', { mediaDevices: media, permissions: { query: async () => ({ state: 'granted' }) } })
  capture = new Capture()
  capture.subscribe(() => seen.add(capture.get().picture))
})
afterEach(() => {
  capture.close()
  vi.unstubAllGlobals()
})
const start = async () => {
  await capture.start(false)
  await settled()
}

it('shows only the covered picture, and ends the drawing with the camera', async () => {
  await start()
  expect(seen).toEqual(new Set([undefined, 'covered']))
  capture.toggle('camera')
  expect(made.covers[0].end).toHaveBeenCalled()
  expect(cameras[0].readyState).toBe('ended')
})

it('another choice goes into the same picture, none gives the camera as it is', async () => {
  await start()
  choose('study')
  await capture.background()
  expect(made.covers[0].change).toHaveBeenCalledWith('study')
  expect(made.covers).toHaveLength(1)
  choose()
  await capture.background()
  expect(capture.get().picture).toBe(cameras[0])
  expect(cameras[0].readyState).toBe('live')
})

it('a failure turns the camera off, at the start and later', async () => {
  made.start = async () => { throw new Error('no worker') }
  await start()
  expect(seen).toEqual(new Set([undefined]))
  expect(cameras[0].readyState).toBe('ended')
  expect(capture.get().camera).toMatchObject({ on: false, problem: 'background' })
  made.start = async () => {}
  capture.toggle('camera')
  await settled()
  expect(capture.get().picture).toBe('covered')
  made.covers.at(-1)!.fail()
  expect(capture.get()).toMatchObject({ picture: undefined, camera: { on: false, problem: 'background' } })
  expect(seen).not.toContain(cameras[1])
  // Choosing none takes the words away; the camera waits for a press.
  choose()
  await capture.background()
  expect(capture.get().camera).toMatchObject({ on: false, problem: undefined })
})

it('none chosen while it starts shows the camera, not the late picture', async () => {
  let ready!: () => void
  made.start = () => new Promise<void>((r) => { ready = r })
  await start()
  choose()
  await capture.background()
  ready()
  await settled()
  expect(capture.get().picture).toBe(cameras[0])
  expect(made.covers[0].end).toHaveBeenCalled()
})

it('the call takes the camera over without the drawing', async () => {
  await start()
  expect(capture.take().tracks).toEqual([cameras[0]])
  expect(made.covers[0].end).toHaveBeenCalled()
  expect(cameras[0].readyState).toBe('live')
})
