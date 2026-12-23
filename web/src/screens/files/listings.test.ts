import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Item } from './fapi'

const ask = vi.fn()
vi.mock('./fapi', () => ({ filesApi: { list: ask } }))
const events = vi.hoisted(() => ({ files: () => {}, back: () => {} }))
vi.mock('../../lib/events', () => ({ on: (_: string, h: () => void) => { events.files = h }, onCatchUp: (h: () => void) => { events.back = h } }))
const { askFolder, forget, keep, rest, seen, unchanged } = await import('./listings')

const rows = (n: number, name = 'f') => Array.from({ length: n }, (_, id) => ({ id, name: name + id })) as Item[]
const listing = (n: number) => ({ folder: { id: 1 } as Item, children: rows(n) })

describe('what is remembered', () => {
  it('is bounded, by folders and by rows, the oldest going first', () => {
    for (let i = 0; i < 60; i++) keep('/a' + i, listing(1))
    expect(seen('/a9')).toBeUndefined()
    expect(seen('/a10')).toBeDefined()
    keep('/big', listing(29_990))
    expect(seen('/a10')).toBeUndefined()
    expect(seen('/a59')).toBeDefined()
    // One larger than the bound is kept alone: it is the one on screen.
    keep('/huge', listing(40_000))
    expect(seen('/huge')).toBeDefined()
    expect(seen('/big')).toBeUndefined()
  })
  it('goes with a folder that is gone, and what was inside it', () => {
    for (const d of ['/x', '/x/in', '/xy']) keep(d, listing(1))
    forget('/x')
    expect([seen('/x'), seen('/x/in')]).toEqual([undefined, undefined])
    expect(seen('/xy')).toBeDefined()
  })
  it('leaves out an end-to-end folder, also one just made so', () => {
    keep('/s', listing(1))
    keep('/s', { ...listing(1), folder: { id: 1, crypt: { mode: 'e2ee' } } as Item })
    expect(seen('/s')).toBeUndefined()
  })
  it('knows the same rows from others', () => {
    expect(unchanged(rows(3), rows(3))).toBe(true)
    expect(unchanged(rows(3), rows(4))).toBe(false)
    expect(unchanged(rows(3), rows(3, 'g'))).toBe(false)
  })
})

describe('asking early', () => {
  beforeEach(() => { vi.useFakeTimers(); ask.mockReset().mockResolvedValue({}); forget('') })
  afterEach(() => { rest(null); vi.useRealTimers() })
  it('waits for the pointer to rest, asks once, and the click takes that answer', async () => {
    rest('/p')
    vi.advanceTimersByTime(60)
    rest('/q')
    vi.advanceTimersByTime(79)
    expect(ask).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    rest('/q')
    await askFolder('/q', false)
    expect(ask).toHaveBeenCalledTimes(1)
  })
  it('stops when the pointer moves on, and asks anew for an old answer', async () => {
    rest('/p')
    vi.advanceTimersByTime(80)
    const signal = ask.mock.calls[0][2] as AbortSignal
    rest(null)
    expect(signal.aborted).toBe(true)
    rest('/p')
    vi.advanceTimersByTime(5000)
    await askFolder('/p', false)
    expect(ask).toHaveBeenCalledTimes(3)
  })
  it('asks anew when something changed after the early asking', async () => {
    for (const change of [events.files, events.back]) {
      ask.mockClear()
      rest('/b')
      vi.advanceTimersByTime(80)
      change()
      await askFolder('/b', false)
      expect(ask).toHaveBeenCalledTimes(2)
    }
  })
  it('asks again when the early answer failed, and never on a slow line', async () => {
    ask.mockRejectedValueOnce(new Error('gone'))
    rest('/p')
    vi.advanceTimersByTime(80)
    await askFolder('/p', false)
    expect(ask).toHaveBeenCalledTimes(2)
    vi.stubGlobal('navigator', { connection: { effectiveType: '3g' } })
    rest('/z')
    vi.advanceTimersByTime(500)
    expect(ask).toHaveBeenCalledTimes(2)
    vi.unstubAllGlobals()
  })
})
