import { describe, expect, it } from 'vitest'
import { autoFields, handStep, steps, summary, type Needs } from './needs'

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
    ] } as unknown as Needs
    expect(steps(n).map((s) => s.key)).toEqual(['f:a', 'f:r', 'f:b'])
  })

  // An author form's rows (2026-12-08): name, degree and date fields and
  // a signature field each, and places the analysis suggested on printed
  // lines. The steps are the document's own fields only, in reading
  // order; a suggestion is never a step, and a text field stays a field.
  it('takes only the document\'s own fields and signature fields', () => {
    const row = (r: number) => {
      const y = 505 + r * 24
      return [
        { name: `Name ${r}`, type: 'text', page: 2, box: [104, y, 227, y + 22], required: false, filled: false },
        { name: `Deg ${r}`, type: 'text', page: 2, box: [287, y, 343, y + 22], required: false, filled: false },
        { name: `Date ${r}`, type: 'text', page: 2, box: [514, y, 568, y + 22], required: false, filled: false },
      ]
    }
    const n = { ...base,
      fields: [...row(1), ...row(2)],
      signatures: [1, 2].map((r) => ({ field: `Signature ${r}`, page: 2, box: [385, 505 + r * 24, 484, 527 + r * 24], signed: false })),
      suggestions: [sug('signature', 2, 529), sug('date', 2, 553)],
    } as unknown as Needs
    const got = steps(n)
    expect(got.map((s) => s.key)).toEqual(['s:Signature 1', 's:Signature 2', 'f:Name 1', 'f:Deg 1', 'f:Date 1', 'f:Name 2', 'f:Deg 2', 'f:Date 2'])
    // A signature field's place names its field (signed in the field).
    expect(got.filter((s) => s.kind === 'place').map((s) => s.kind === 'place' && s.field)).toEqual(['Signature 1', 'Signature 2'])
    expect(got.filter((s) => s.kind === 'place').every((s) => s.key.startsWith('s:'))).toBe(true)
  })

  it('has nothing for a flat document, however many places were suggested', () => {
    expect(steps({ ...base, suggestions: [sug('signature', 1, 700), sug('date', 1, 730)] } as unknown as Needs)).toEqual([])
  })
})

describe('handStep', () => {
  it('centres the place on the point, inside the page', () => {
    expect(handStep('h:1', 'signature', { page: 1, x: 300, y: 400 }, { width: 612, height: 792 }).box).toEqual([220, 380, 380, 420])
    expect(handStep('h:1', 'signature', { page: 1, x: 300, y: 400 }, { width: 612, height: 792 })).not.toHaveProperty('field')
    expect(handStep('h:2', 'initials', { page: 3, x: 2, y: 790 }, { width: 612, height: 792 })).toMatchObject({ page: 3, box: [0, 762, 60, 792], place: 'initials', required: false })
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

describe('autoFields with a table of signatures', () => {
  // An author list: 5 rows of name, signature and date (table 1), and a
  // signature of its own below (no table).
  const rows = Array.from({ length: 5 }, (_, r) => [
    { ...sug('name', 1, 250 + 22 * r, '', r + 1), table: 1, row: r + 1 },
    { ...sug('signature', 1, 250 + 22 * r, '', r + 1), table: 1, row: r + 1 },
    { ...sug('date', 1, 250 + 22 * r, '', r + 1), table: 1, row: r + 1 },
  ]).flat()
  const form = { ...base, suggestions: [...rows, sug('signature', 1, 600, '', 6)] } as unknown as Needs
  it('gives the rows to the signers in order and leaves the rest', () => {
    const got = autoFields(form, 3)
    for (let r = 0; r < 5; r++) expect(got.slice(3 * r, 3 * r + 3).map((f) => f.signer)).toEqual(Array(3).fill(r < 3 ? r : -1))
    expect(got[15].signer).toBe(-1)
  })
  it('lets no count of blocks beside a table decide', () => {
    const two = { ...base, suggestions: [...rows, sug('signature', 1, 100, '', 7), sug('signature', 1, 600, '', 6)] } as unknown as Needs
    expect(autoFields(two, 2).slice(-2).map((f) => f.signer)).toEqual([-1, -1])
  })
  it('gives a lone signer one row, never every row', () => {
    const got = autoFields(form, 1)
    expect(got.filter((f) => f.kind === 'signature' && f.signer === 0)).toHaveLength(2)
    expect(got.slice(3).filter((f) => f.signer === 0 && f.kind !== 'signature')).toHaveLength(0)
  })
  it('numbers the rows of a table of signature fields too', () => {
    const fields = { ...base, signatures: [1, 2, 3, 4].map((r) => ({ field: `Author ${r} signature`, page: 1, box: [338, 240 + 22 * r, 476, 254 + 22 * r], signed: false, table: 1, row: r })) } as unknown as Needs
    expect(autoFields(fields, 2).map((f) => f.signer)).toEqual([0, 1, -1, -1])
  })
})
