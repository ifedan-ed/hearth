// A score sheet's way to the server: one save after another, tried again
// after a lost connection, given up when refused.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ApiError } from '../../api/client'
import { Keeper, type Draft, type SheetView } from './sheet'

const draft = (notes: string): Draft => ({ marks: { 1: 4 }, notes, done: false })
const view = (d: Draft) => ({ ...d, others: [] }) as unknown as SheetView

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers() })

it('saves the last of quick changes, once', async () => {
  const send = vi.fn(async (d: Draft) => view(d))
  const k = new Keeper('/s', send)
  k.put(draft('a'))
  k.put(draft('ab'))
  await vi.advanceTimersByTimeAsync(700)
  expect(send.mock.calls.map(([d]) => d.notes)).toEqual(['ab'])
})

it('sends what was typed during a save after it', async () => {
  const done: (() => void)[] = []
  const send = vi.fn((d: Draft) => new Promise<SheetView>((r) => { done.push(() => r(view(d))) }))
  const k = new Keeper('/s', send)
  const said: string[] = []
  k.told = (state) => said.push(state)
  k.put(draft('a'), 0)
  await vi.advanceTimersByTimeAsync(1)
  k.put(draft('ab'), 0)
  await vi.advanceTimersByTimeAsync(1)
  expect(send).toHaveBeenCalledTimes(1)
  done[0]()
  await vi.advanceTimersByTimeAsync(1)
  done[1]()
  await vi.advanceTimersByTimeAsync(1)
  expect(send.mock.calls.map(([d]) => d.notes)).toEqual(['a', 'ab'])
  expect(said.at(-1)).toBe('saved')
})

it('tries again after a lost connection, and not after a refusal', async () => {
  const send = vi.fn(async (d: Draft) => view(d)).mockRejectedValueOnce(new TypeError('Failed to fetch'))
  const k = new Keeper('/s', send)
  k.put(draft('a'), 0)
  await vi.advanceTimersByTimeAsync(1)
  await vi.advanceTimersByTimeAsync(3100)
  expect(send).toHaveBeenCalledTimes(2)
  send.mockRejectedValueOnce(new ApiError(409, 'interview_scores_closed', 'Scoring is closed'))
  k.put(draft('b'), 0)
  await vi.advanceTimersByTimeAsync(10_000)
  expect(send).toHaveBeenCalledTimes(3)
})

it('knows what has not reached the server yet, also while it is sent', async () => {
  let fail = () => {}
  const send = vi.fn(async (d: Draft) => view(d)).mockImplementationOnce(() => new Promise((_, no) => { fail = () => no(new TypeError('Failed to fetch')) }))
  const k = new Keeper('/s', send)
  k.put(draft('a'), 0)
  await vi.advanceTimersByTimeAsync(1)
  expect(k.waiting?.notes).toBe('a')
  fail()
  await vi.advanceTimersByTimeAsync(1)
  expect(k.waiting?.notes).toBe('a')
  await vi.advanceTimersByTimeAsync(3100)
  expect(k.waiting).toBeNull()
})
