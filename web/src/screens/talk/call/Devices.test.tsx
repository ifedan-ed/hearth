// The menus over the arrows of the call's bar: what each lists, the keys,
// where the focus goes, and a choice that works or does not.
import { act, createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import Devices from './Devices'

const call = vi.hoisted(() => ({ active: {} as Record<string, string>, works: true, speaker: true }))
vi.mock('livekit-client', () => ({ RoomEvent: {}, Track: { Source: {} }, supportsAudioOutputSelection: () => call.speaker }))
vi.mock('./hear', () => ({ testSound: vi.fn(), listen: () => () => {} }))
vi.mock('./live', () => {
  const room = { getActiveDevice: (k: string) => call.active[k], on: () => {}, off: () => {}, localParticipant: { getTrackPublication: () => undefined } }
  const names: Record<string, string[]> = { audioinput: ['Built-in', 'Headset'], audiooutput: ['Speakers'], videoinput: ['Webcam'] }
  return {
    subscribe: () => () => {}, getLive: () => null, lkRoom: () => room,
    devices: async (k: string) => names[k].map((label) => ({ kind: k, label, deviceId: label })),
    useDevice: vi.fn(async (k: string, id: string) => { if (call.works) call.active[k] = id; return call.works }),
  }
})

globalThis.IS_REACT_ACT_ENVIRONMENT = true
let root: Root
let arrow: HTMLButtonElement
const closed = vi.fn(() => root.render(null))
const items = () => [...document.querySelectorAll<HTMLElement>('[role^=menuitem]')]
const names = () => items().map((i) => (i.getAttribute('aria-checked') === 'true' ? '*' : '') + i.textContent)
const key = (k: string) => act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true })) })
const open = async (first: string) => {
  await act(async () => root.render(createElement(Devices, { first, from: arrow, onClose: closed })))
}

beforeEach(() => {
  Object.assign(call, { active: { audioinput: 'Headset' }, works: true, speaker: true })
  localStorage.clear()
  document.body.innerHTML = '<div><button></button><span></span></div>'
  arrow = document.querySelector('button')!
  arrow.focus()
  root = createRoot(document.querySelector('span')!)
})
afterEach(() => {
  act(() => root.unmount())
  closed.mockClear()
})

it('lists microphones and speakers, or cameras, with the one in use ticked and focused', async () => {
  await open('microphone')
  // No speaker is named as in use: the browser's first.
  expect(names()).toEqual(['Built-in', '*Headset', '*Speakers', 'Test microphone and speaker'])
  expect(document.activeElement!.textContent).toBe('Headset')
  await act(async () => root.render(null))
  await open('camera')
  expect(names()).toEqual(['*Webcam'])
})

it('moves with the arrow keys and gives the focus back on Escape', async () => {
  await open('microphone')
  const at = () => document.activeElement!.textContent
  await key('ArrowDown')
  expect(at()).toBe('Speakers')
  await key('End')
  expect(at()).toBe('Test microphone and speaker')
  await key('ArrowDown')
  expect(at()).toBe('Built-in')
  await key('ArrowUp')
  expect(at()).toBe('Test microphone and speaker')
  await key('Home')
  expect(at()).toBe('Built-in')
  await key('Escape')
  expect(closed).toHaveBeenCalledOnce()
  expect(document.activeElement).toBe(arrow)
})

it('uses a choice at once, keeps it and closes', async () => {
  await open('microphone')
  await act(async () => items()[0].click())
  expect(call.active.audioinput).toBe('Built-in')
  expect(JSON.parse(localStorage.getItem('hearth.callDevices')!)).toEqual({ audioinput: 'Built-in' })
  expect(closed).toHaveBeenCalledOnce()
  expect(document.activeElement).toBe(arrow)
})

it('stays open and says so when a device cannot be used', async () => {
  call.works = false
  await open('microphone')
  await act(async () => items()[0].click())
  expect(document.querySelector('[role=status]')!.textContent).toMatch(/^Microphone unavailable/)
  expect(names()).toContain('*Headset')
  expect(localStorage.getItem('hearth.callDevices')).toBeNull()
  expect(closed).not.toHaveBeenCalled()
})

it('leaves speakers out where the browser cannot choose one', async () => {
  call.speaker = false
  await open('microphone')
  expect(names()).toEqual(['Built-in', '*Headset', 'Test microphone'])
})
