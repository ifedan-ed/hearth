import { describe, expect, it } from 'vitest'
import { autoFields, steps, summary, type Needs } from './needs'

const base: Needs = { version: 1, pages: 2, fields: [], signatures: [], suggestions: [], counts: { fill: 0, sign: 0 } } as unknown as Needs
const sug = (kind: string, page: number, y: number, role = '', block = 1) => ({ kind, page, box: [50, y, 200, y + 20], confidence: 0.8, label: kind, role, block })

describe('summary', () => {
  it('says nothing for an ordinary PDF and counts singular and plural right', () => {
    expect(summary({ fill: 0, sign: 0 })).toBe('')
    expect(summary({ fill: 1, sign: 0 })).toBe('This document has 1 field to fill')
    expect(summary({ fill: 3, sign: 1 })).toBe('This document has 3 fields to fill and 1 place to sign')
    expect(summary({ fill: 0, sign: 2 })).toBe('This document has 2 places to sign')
  })
})

describe('steps', () => {
  it('puts required fields first, then reading order, a radio group once', () => {
    const n = { ...base, fields: [
      { name: 'b', type: 'text', page: 1, box: [10, 300, 100, 320], required: false, filled: false },
      { name: 'a', type: 'text', page: 2, box: [10, 100, 100, 120], required: true, filled: false },
      { name: 'r', type: 'radio', page: 1, box: [10, 50, 20, 60], required: false, filled: false },
      { name: 'r', type: 'radio', page: 1, box: [30, 50, 40, 60], required: false, filled: false },
      { name: 'done', type: 'text', page: 1, box: [10, 10, 100, 20], required: true, filled: true },
    ], suggestions: [sug('signature', 1, 700)] } as unknown as Needs
    expect(steps(n).map((s) => s.key)).toEqual(['f:a', 'f:r', 'f:b', 'g:0'])
  })
})

describe('autoFields', () => {
  const two = { ...base, suggestions: [sug('signature', 1, 600, 'Tenant', 1), sug('date', 1, 630, 'Tenant', 1), sug('signature', 1, 700, 'Landlord', 2)] } as unknown as Needs
  it('gives everything to a lone signer', () => {
    expect(autoFields(two, 1).map((f) => f.signer)).toEqual([0, 0, 0])
  })
  it('assigns named parties in order when they match the signers', () => {
    expect(autoFields(two, 2).map((f) => [f.role, f.signer])).toEqual([['Tenant', 0], ['Tenant', 0], ['Landlord', 1]])
  })
  it('leaves fields unassigned when the layout does not say', () => {
    expect(autoFields(two, 3).every((f) => f.signer === -1)).toBe(true)
    const blocks = { ...base, suggestions: [sug('signature', 1, 600, '', 1), sug('signature', 1, 700, '', 2)] } as unknown as Needs
    expect(autoFields(blocks, 2).map((f) => f.signer)).toEqual([0, 1])
    expect(autoFields(blocks, 3).map((f) => f.signer)).toEqual([-1, -1])
  })
})
