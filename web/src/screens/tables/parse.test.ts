// Typed and pasted cells into values, and copied cells into text.
import { describe, expect, it } from 'vitest'
import { blockText, cellText, isoDate, parseBlock, parseCell } from './parse'

const col = (kind: string, settings = {}) => ({ kind, key: 'k', settings }) as Parameters<typeof parseCell>[0]

describe('parseCell', () => {
  it('reads numbers as spreadsheets copy them', () => {
    expect(parseCell(col('number'), '1,234.50')).toBe(1234.5)
    expect(parseCell(col('currency'), '₦ 12')).toBe(12)
    expect(parseCell(col('number'), 'twelve')).toBeUndefined()
    expect(parseCell(col('number'), '  ')).toBeNull()
    expect(parseCell(col('rating'), '4')).toBe(4)
    expect(parseCell(col('rating'), '7')).toBeUndefined()
  })
  it('reads yes and no, choices without regard to case', () => {
    expect(parseCell(col('boolean'), 'Yes')).toBe(true)
    expect(parseCell(col('boolean'), 'FALSE')).toBe(false)
    expect(parseCell(col('boolean'), 'maybe')).toBeUndefined()
    const ch = col('choice', { choices: ['Open', 'Done'] })
    expect(parseCell(ch, 'open')).toBe('Open')
    expect(parseCell(ch, 'Lost')).toBeUndefined()
    expect(parseCell(col('multichoice', { choices: ['A', 'B'] }), 'b, a, B')).toEqual(['B', 'A'])
  })
  it('reads people and looked-up rows by the names the table shows', () => {
    const names = { people: { '7': 'Ada Obi' }, lookups: { k: { '3': 'Lagos' } } }
    expect(parseCell(col('person'), 'ada obi', names)).toBe(7)
    expect(parseCell(col('person', { multiple: true }), 'Ada Obi, 9', names)).toEqual([7, 9])
    expect(parseCell(col('person'), 'Nobody', names)).toBeUndefined()
    expect(parseCell(col('lookup'), 'lagos', names)).toBe(3)
  })
})

describe('isoDate', () => {
  it('reads ISO and day-first dates, and refuses impossible ones', () => {
    expect(isoDate('2026-11-28')).toBe('2026-11-28')
    expect(isoDate('28/11/2026')).toBe('2026-11-28')
    expect(isoDate('1.2.26')).toBe('2026-02-01')
    expect(isoDate('31/02/2026')).toBeUndefined()
  })
})

describe('blocks', () => {
  it('splits a pasted block, quotes and all, and writes one back', () => {
    const text = 'a\tb\n"line\none"\t"say ""hi"""\r\n'
    expect(parseBlock(text)).toEqual([['a', 'b'], ['line\none', 'say "hi"']])
    expect(parseBlock(blockText([['x\ty', 'z']]))).toEqual([['x\ty', 'z']])
  })
  it('copies values as plain text', () => {
    expect(cellText(col('boolean'), true)).toBe('Yes')
    expect(cellText(col('multichoice'), ['A', 'B'])).toBe('A, B')
    expect(cellText(col('number'), 1234.5)).toBe('1234.5')
    expect(cellText(col('text'), null)).toBe('')
  })
})
