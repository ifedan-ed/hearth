// What one screen leaves for the composer (lib/handover.ts): taken once,
// and not by a mail begun later.
import { afterEach, expect, test, vi } from 'vitest'
import type { Item } from '../screens/files/fapi'
import { handOver, takeFiles } from './handover'

const item = { id: 5, name: 'Report.docx' } as Item

afterEach(() => { vi.useRealTimers() })

test('a file is taken once', () => {
  handOver({ item })
  expect(takeFiles()).toEqual({ item })
  expect(takeFiles()).toEqual({})
})

test('a mail begun a minute later takes nothing', () => {
  vi.useFakeTimers()
  handOver({ item })
  vi.advanceTimersByTime(60_000)
  expect(takeFiles()).toEqual({})
})
