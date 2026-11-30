import { describe, expect, it } from 'vitest'
import { ago, describeIndex } from './indexStatus'

const now = Date.parse('2026-11-23T12:00:00Z')
const base = { account: 1, state: 'idle' as const, indexed: 1234, total: 1290 as number | null, lastSyncAt: '2026-11-23T11:57:00Z', error: null as string | null }

describe('indexing status', () => {
  it('indexing: percent, pending and last update', () => {
    expect(describeIndex({ ...base, state: 'backfilling' }, null, now)).toEqual({ tone: 'working', label: 'Indexing 95%', detail: '1,234 indexed · 56 pending · updated 3 min ago' })
  })
  it('done: nothing pending', () => {
    expect(describeIndex({ ...base, indexed: 1290 }, null, now)).toEqual({ tone: 'ready', label: 'Indexed', detail: '1,290 indexed · updated 3 min ago' })
  })
  it('just switched on: nothing counted yet is still indexing', () => {
    expect(describeIndex({ ...base, indexed: 0, total: null, lastSyncAt: null }, null, now)).toEqual({ tone: 'working', label: 'Indexing', detail: '0 indexed' })
  })
  it('an error wins and says what is wrong', () => {
    expect(describeIndex({ ...base, error: 'Sign in again' }, null, now).tone).toBe('error')
    expect(describeIndex(base, 'The embedding model is not reachable', now).label).toBe('The embedding model is not reachable')
  })
  it('times read naturally', () => {
    expect(ago('2026-11-23T11:59:40Z', now)).toBe('just now')
    expect(ago('2026-11-23T09:00:00Z', now)).toBe('3 h ago')
    expect(ago(null, now)).toBe('')
  })
})
