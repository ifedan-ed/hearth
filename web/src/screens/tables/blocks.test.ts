// Where a pasted block lands and what of it fits, and a copied block's text.
import { describe, expect, it } from 'vitest'
import { copyBlock, pasteAt, pasted } from './blocks'
import type { GridCol } from './Grid'
import type { Row } from './tapi'

const col = (key: string, kind: string) => ({ key, kind, builtin: false, title: key, width: 100, col: { key, kind, settings: {} } }) as unknown as GridCol
const cols = [col('title', 'text'), col('amount', 'number')]
const rows = [{ id: 1, canEdit: true }, { id: 2, canEdit: false }] as Row[]
const store = { at: (i: number): Row | undefined => rows[i], names: { people: {}, lookups: {} } }
const at = (r0: number, r1: number, c0: number, c1: number) => ({ r0, r1, c0, c1 })

describe('a pasted block', () => {
  it('fills the chosen block with one cell', () => {
    const p = pasteAt('5', at(0, 0, 0, 1), { r: 0, c: 1 })
    expect(pasted(p, cols, store, true)).toEqual({ changes: [{ row: rows[0], data: { title: '5', amount: 5 } }], fresh: [], left: 0 })
  })
  it('lands from the active cell, adds rows past the last and counts what fits nowhere', () => {
    const p = pasteAt('Ink\t2\tx\nPen\t3\nCup\tmany\n', at(0, 0, 0, 0), { r: 0, c: 0 })
    expect([p.r0, p.r1]).toEqual([0, 2])
    // Left: the third column, both values of the row not to be changed, "many".
    expect(pasted(p, cols, store, true)).toEqual({ changes: [{ row: rows[0], data: { title: 'Ink', amount: 2 } }], fresh: [{ title: 'Cup' }], left: 4 })
  })
  it('copies a block by rows and columns', () => {
    expect(copyBlock(at(1, 2, 0, 1), (r, c) => `${r}${c}`)).toBe('10\t11\n20\t21')
  })
})
