// Getting ready for a meeting's call, against a stand-in for the
// browser's devices: when it may ask, what stays open, what is said.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { keep, picks } from '../talk/call/picks'
import { Capture } from './capture'

class FakeTrack extends EventTarget {
  readyState = 'live'
  constructor(readonly kind: string, readonly id: string) { super() }
  stop() { this.readyState = 'ended' }
  getSettings() { return { deviceId: this.id } }
  // unplug is the device going, which stop() does not announce.
  unplug() {
    this.readyState = 'ended'
    this.dispatchEvent(new Event('ended'))
  }
}

let leave: Record<string, string>
let present: { mic: string[]; camera: string[] }
let refuse: string
let opened: FakeTrack[]
let asked: MediaStreamConstraints[]
let capture: Capture

const media = Object.assign(new EventTarget(), {
  async getUserMedia(c: MediaStreamConstraints) {
    asked.push(c)
    if (refuse) throw new DOMException('no', refuse)
    const tracks = (['audio', 'video'] as const).flatMap((kind) => {
      if (!c[kind]) return []
      const there = present[kind === 'audio' ? 'mic' : 'camera']
      const want = (c[kind] as MediaTrackConstraints).deviceId as { exact?: string; ideal?: string } | undefined
      if (!there.length || (want?.exact && !there.includes(want.exact))) throw new DOMException('none', 'NotFoundError')
      return [new FakeTrack(kind, there.find((id) => id === (want?.exact ?? want?.ideal)) ?? there[0])]
    })
    opened.push(...tracks)
    return { getTracks: () => tracks }
  },
  async enumerateDevices() {
    return [...present.mic.map((id) => ({ kind: 'audioinput', deviceId: id, label: id })), ...present.camera.map((id) => ({ kind: 'videoinput', deviceId: id, label: id }))]
  },
})
const live = (kind: string) => opened.filter((t) => t.kind === kind && t.readyState === 'live')
const settled = () => new Promise((r) => setTimeout(r))

beforeEach(() => {
  localStorage.clear()
  leave = { microphone: 'prompt', camera: 'prompt' }
  present = { mic: ['desk', 'headset'], camera: ['front', 'side'] }
  refuse = ''
  opened = []
  asked = []
  vi.stubGlobal('navigator', { mediaDevices: media, permissions: { query: async ({ name }: { name: string }) => ({ state: leave[name] }) } })
  capture = new Capture()
})
afterEach(() => {
  capture.close()
  vi.unstubAllGlobals()
})

it('never asks by itself without leave, and starts what already has it', async () => {
  await capture.start(false)
  expect(asked).toEqual([])
  expect(capture.get()).toMatchObject({ mic: { on: true }, camera: { on: false } })
  capture.close()
  leave = { microphone: 'granted', camera: 'granted' }
  await capture.start(false)
  expect(asked).toHaveLength(1)
  expect(capture.get()).toMatchObject({ mic: { on: true }, camera: { on: true } })
})

it('opens nothing by itself after a call', async () => {
  leave = { microphone: 'granted', camera: 'granted' }
  await capture.start(true)
  expect(asked).toEqual([])
  expect(capture.get().camera.on).toBe(false)
})

it('remembers what was off, and lets go of a device turned off or left', async () => {
  leave = { microphone: 'granted', camera: 'granted' }
  await capture.start(false)
  capture.toggle('camera')
  expect(live('video')).toHaveLength(0)
  expect(live('audio')).toHaveLength(1)
  expect(picks()).toMatchObject({ camera: false })
  capture.close()
  expect(live('audio')).toHaveLength(0)
  capture = new Capture()
  await capture.start(false)
  expect(capture.get().camera.on).toBe(false)
  expect(live('video')).toHaveLength(0)
})

it('asks once for both when the camera is turned on first', async () => {
  await capture.start(false)
  capture.toggle('camera')
  await settled()
  expect(asked).toHaveLength(1)
  expect(live('audio')).toHaveLength(1)
  expect(live('video')).toHaveLength(1)
})

it('a refusal is said, asks nothing again and joins without', async () => {
  await capture.start(false)
  refuse = 'NotAllowedError'
  leave = { microphone: 'denied', camera: 'denied' }
  capture.toggle('camera')
  await settled()
  expect(asked).toHaveLength(1)
  expect(capture.get()).toMatchObject({ mic: { on: false, problem: 'blocked' }, camera: { on: false, problem: 'blocked' } })
  expect(capture.take()).toMatchObject({ mic: false, camera: false, tracks: [] })
})

it('works with a microphone and no camera', async () => {
  present.camera = []
  await capture.start(false)
  capture.toggle('camera')
  await settled()
  await settled()
  expect(capture.get()).toMatchObject({ mic: { on: true }, camera: { on: false, problem: 'missing' } })
  expect(live('audio')).toHaveLength(1)
})

it('goes to another microphone when one is pulled out, never to another camera', async () => {
  leave = { microphone: 'granted', camera: 'granted' }
  await capture.start(false)
  present = { mic: ['headset'], camera: ['side'] }
  opened.slice().forEach((t) => t.unplug())
  await settled()
  await settled()
  expect(capture.get()).toMatchObject({ mic: { on: true, problem: undefined }, camera: { on: false, problem: 'gone' } })
  expect(live('audio').map((t) => t.id)).toEqual(['headset'])
  expect(live('video')).toHaveLength(0)
  // The last one too; back when one is plugged in.
  present.mic = []
  live('audio')[0].unplug()
  await settled()
  await settled()
  expect(capture.get().mic).toMatchObject({ on: false, problem: 'gone' })
  present.mic = ['desk']
  media.dispatchEvent(new Event('devicechange'))
  await settled()
  expect(live('audio').map((t) => t.id)).toEqual(['desk'])
})

it('keeps the device picked, and falls back when it is gone', async () => {
  leave = { microphone: 'granted', camera: 'granted' }
  await capture.start(false)
  await capture.pick('audioinput', 'headset')
  expect(live('audio').map((t) => t.id)).toEqual(['headset'])
  present.mic = ['desk']
  await capture.pick('audioinput', 'headset')
  expect(live('audio').map((t) => t.id)).toEqual(['desk'])
})

it('hands its tracks to the call, and closing after that leaves them alone', async () => {
  leave = { microphone: 'granted', camera: 'granted' }
  keep({ audioinput: 'headset' })
  await capture.start(false)
  const start = capture.take()
  capture.close()
  expect(start).toMatchObject({ mic: true, camera: true, devices: { audioinput: 'headset' } })
  expect(start.tracks).toHaveLength(2)
  expect(start.tracks.every((t) => t.readyState === 'live')).toBe(true)
})

it('a device that opens after the person left is let go of', async () => {
  await capture.start(false)
  capture.toggle('camera')
  capture.close()
  await settled()
  expect(live('audio')).toHaveLength(0)
  expect(live('video')).toHaveLength(0)
})
