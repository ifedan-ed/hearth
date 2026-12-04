// Ink kept on the device until its save lands (pending.ts): what is
// kept, what comes back, and that putting it back twice changes nothing.
import { describe, expect, it } from 'vitest'
import { emptyInk, merge, type Ink, type Stroke } from '../ink'
import { keep, pendingKey, replay, take, type Store } from './pending'

const stroke = (id: string, y = 10): Stroke => ({ id, c: '#1d1d1f', s: 4, p: [[0, y, 0.5], [50, y, 0.5]] })

// memory is a stand-in for localStorage; full makes every write refused.
function memory(full = false): Store & { data: Map<string, string> } {
  const data = new Map<string, string>()
  return {
    data,
    getItem: (k) => data.get(k) ?? null,
    setItem: (k, v) => { if (full) throw new DOMException('full', 'QuotaExceededError'); data.set(k, v) },
    removeItem: (k) => { data.delete(k) },
  }
}

const key = pendingKey(7, 'Notes/a/_resources/x.ink.svg')

describe('keeping unsaved ink on the device', () => {
  it('keeps the added strokes whole and the ids taken away', () => {
    const s = memory()
    const ink: Ink = { ...emptyInk(), strokes: [stroke('old'), stroke('new', 40)] }
    keep(s, key, ink, new Set(['new']), new Set(['gone']), false)
    const p = take(s, key)!
    expect(p.add).toEqual([stroke('new', 40)])
    expect(p.erase).toEqual(['gone'])
  })

  it('removes the entry once nothing waits', () => {
    const s = memory()
    keep(s, key, { ...emptyInk(), strokes: [stroke('a')] }, new Set(['a']), new Set(), false)
    expect(s.data.size).toBe(1)
    keep(s, key, { ...emptyInk(), strokes: [stroke('a')] }, new Set(), new Set(), false)
    expect(s.data.size).toBe(0)
    expect(take(s, key)).toBeNull()
  })

  it('keeps a size change alone', () => {
    const s = memory()
    keep(s, key, emptyInk(900, 480), new Set(), new Set(), true)
    expect(take(s, key)).toMatchObject({ w: 900, h: 480, add: [], erase: [] })
  })

  it('is one entry per person and drawing', () => {
    expect(pendingKey(1, 'p')).not.toBe(pendingKey(2, 'p'))
    expect(pendingKey(1, 'p')).not.toBe(pendingKey(1, 'q'))
  })

  it('leaves the save as the only copy when the store refuses', () => {
    const s = memory(true)
    expect(() => keep(s, key, { ...emptyInk(), strokes: [stroke('a')] }, new Set(['a']), new Set(), false)).not.toThrow()
    expect(take(s, key)).toBeNull()
  })

  it('drops an entry it cannot read', () => {
    const s = memory()
    s.data.set(key, '{"add":"nope"}')
    expect(take(s, key)).toBeNull()
    expect(s.data.has(key)).toBe(false)
    s.data.set(key, 'not json')
    expect(take(s, key)).toBeNull()
  })
})

describe('putting kept ink back', () => {
  it('adds the kept strokes, takes away the erased ones and grows to the kept size', () => {
    const file: Ink = { v: 1, w: 800, h: 280, strokes: [stroke('theirs'), stroke('erased')] }
    const r = replay(file, { w: 800, h: 480, add: [stroke('mine', 60)], erase: ['erased'] })
    expect(r.ink.strokes.map((s) => s.id)).toEqual(['theirs', 'mine'])
    expect(r.ink.h).toBe(480)
    expect(r.sized).toBe(true)
    expect([...r.added]).toEqual(['mine'])
    expect([...r.erased]).toEqual(['erased'])
  })

  it('saves through the merge, so strokes others added meanwhile stay', () => {
    const shown: Ink = { ...emptyInk(), strokes: [] }
    const r = replay(shown, { w: 800, h: 280, add: [stroke('mine')], erase: [] })
    const fileNow: Ink = { ...emptyInk(), strokes: [stroke('someone-else')] }
    const saved = merge(fileNow, r.ink, r.added, r.erased)
    expect(saved.strokes.map((s) => s.id).sort()).toEqual(['mine', 'someone-else'])
  })

  it('changes nothing when the change had been saved after all', () => {
    const saved: Ink = { ...emptyInk(), strokes: [stroke('a'), stroke('mine', 60)] }
    const p = { w: 800, h: 280, add: [stroke('mine', 60)], erase: ['gone'] }
    const once = replay(saved, p).ink
    expect(replay(once, p).ink).toEqual(once)
    expect(once.strokes).toEqual(saved.strokes)
    expect(replay(saved, p).sized).toBe(false)
  })
})
