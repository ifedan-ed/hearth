// Read aloud (aloud.ts): the view follows when reading comes to the next
// chapter, not when its words are fetched; a pause holds while the audio
// is on its way; an end that is a failure is said.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { useAloud } from './aloud'
import type { Segment } from './view'
import { whenAnotherSpeaks } from './voice'

const had = vi.hoisted(() => ({ speak: vi.fn() }))
vi.mock('./api', () => ({ speak: had.speak }))
vi.mock('./text', () => ({ showSpeaking: () => {} }))

class FakeAudio {
  static last: FakeAudio
  src = ''
  onended: (() => void) | null = null
  play = vi.fn(async () => {})
  pause = vi.fn()
  removeAttribute() {}
  constructor() { FakeAudio.last = this }
}

let aloud: ReturnType<typeof useAloud>
function Uses() {
  aloud = useAloud(1, () => null, { title: 'A book' })
  return null
}
let root: Root
beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  vi.stubGlobal('Audio', FakeAudio)
  URL.createObjectURL = () => 'blob:x'
  URL.revokeObjectURL = () => {}
  had.speak.mockReset().mockImplementation(async () => new Blob())
  root = createRoot(document.createElement('div'))
  await act(async () => root.render(<Uses />))
})
afterEach(async () => {
  await act(async () => root.unmount())
  vi.unstubAllGlobals()
})

const shown: string[] = []
const piece = (key: string): Segment => ({ text: key, key, ranges: () => [], show: async () => { shown.push(key) } })
const settle = () => act(async () => { await new Promise((r) => setTimeout(r)) })

test('the next chapter is fetched ahead and shown only when reading comes to it', async () => {
  shown.length = 0
  const next = vi.fn<() => Promise<Segment[] | null>>().mockResolvedValueOnce([piece('1:0'), piece('1:9')]).mockResolvedValueOnce([piece('2:0')]).mockResolvedValue(null)
  await act(async () => aloud.start({ next }))
  await settle()
  expect(aloud.state).toBe('playing')
  // Its words are here already.
  expect(next).toHaveBeenCalledTimes(2)
  expect(shown).toEqual(['1:0'])
  for (let i = 0; i < 2; i++) {
    await act(async () => FakeAudio.last.onended!())
    await settle()
  }
  expect(shown).toEqual(['1:0', '1:9', '2:0'])
})

test('a pause while the audio is on its way holds, and Resume reads that sentence', async () => {
  let arrive: (b: Blob) => void = () => {}
  had.speak.mockImplementationOnce(() => new Promise<Blob>((done) => { arrive = done }))
  await act(async () => aloud.start({ next: vi.fn<() => Promise<Segment[] | null>>().mockResolvedValueOnce([piece('1:0')]).mockResolvedValue(null) }))
  await settle()
  expect(aloud.state).toBe('loading')
  await act(async () => aloud.pause())
  await act(async () => arrive(new Blob()))
  await settle()
  expect(aloud.state).toBe('paused')
  await act(async () => aloud.resume())
  await settle()
  expect(aloud.state).toBe('playing')
  expect(FakeAudio.last.play).toHaveBeenCalledTimes(1)
})

test('a chapter that cannot be read ends reading with the reason', async () => {
  const why = new Error('no chapter')
  await act(async () => aloud.start({ next: vi.fn<() => Promise<Segment[] | null>>().mockResolvedValueOnce([piece('1:0')]).mockRejectedValue(why) }))
  await settle()
  await act(async () => FakeAudio.last.onended!())
  await settle()
  expect(aloud.state).toBe('idle')
  expect(aloud.error).toBe(why)
})

test('the other voice gives way before the system\'s player is set', async () => {
  const order: string[] = []
  vi.stubGlobal('navigator', Object.assign(Object.create(navigator), { mediaSession: { setActionHandler: (a: string, h: unknown) => { if (h) order.push(a) }, playbackState: 'none', metadata: null } }))
  const off = whenAnotherSpeaks('audiobook', () => order.push('put away'))
  await act(async () => aloud.start({ next: async () => [piece('1:0')] }))
  off()
  expect(order[0]).toBe('put away')
  expect(order).toContain('play')
})
