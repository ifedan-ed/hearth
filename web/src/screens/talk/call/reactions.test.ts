import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { getShown, hear, react } from './reactions'

const call = vi.hoisted(() => ({ heard: (_: Uint8Array, __: string) => {}, publishData: vi.fn(async () => {}) }))
vi.mock('./live', () => ({
  onData: (_: string, fn: typeof call.heard) => { call.heard = fn; return () => {} },
  lkRoom: () => ({ localParticipant: { identity: '1', publishData: call.publishData } }),
}))
const say = (text: string, from: string) => call.heard(new TextEncoder().encode(text), from)
const now = () => getShown().map((s) => s.who + s.emoji)

beforeEach(() => { vi.useFakeTimers(); hear() })
afterEach(() => { vi.runAllTimers(); vi.useRealTimers() })

it('shows a person’s last reaction for a moment', () => {
  react('👍')
  say('👏', '2')
  expect(now()).toEqual(['1👍', '2👏'])
  expect(call.publishData).toHaveBeenCalledOnce()
  vi.advanceTimersByTime(3000)
  say('🎉', '2')
  vi.advanceTimersByTime(1500)
  expect(now()).toEqual(['2🎉'])
  vi.advanceTimersByTime(3000)
  expect(now()).toEqual([])
})

it('takes nothing but the emoji there are', () => {
  say('🐙', '2')
  say('Click here', '2')
  say('👍', '')
  expect(now()).toEqual([])
})
