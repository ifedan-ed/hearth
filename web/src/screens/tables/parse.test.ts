// Typed and pasted cells into values, and copied cells into text.
import { describe, expect, it } from 'vitest'
import { blockText, cellText, isoDate, monthFirstIn, parseBlock, parseCell, typedDate } from './parse'

const col = (kind: string, settings = {}) => ({ kind, key: 'k', settings }) as Parameters<typeof parseCell>[0]

describe('typedDate', () => {
  it('reads a date typed into a cell, its digits alone as well', () => {
    expect(typedDate(col('date'), '01052027', true)).toBe('2027-01-05')
    expect(typedDate(col('date'), '01052027', false)).toBe('2027-05-01')
    expect(typedDate(col('date'), '12/25/2026', false)).toBe('2026-12-25')
    expect(typedDate(col('datetime'), '12252026 9:30 pm', true)).toBe(new Date(2026, 11, 25, 21, 30).toISOString())
    expect(typedDate(col('date'), '99992027')).toBeUndefined()
    expect(typedDate(col('date'), ' ')).toBeNull()
  })
})

describe('parseCell', () => {
  it('reads numbers as spreadsheets copy them', () => {
    expect(parseCell(col('number'), '1,234.50')).toBe(1234.5)
    expect(parseCell(col('currency'), '₦ 12')).toBe(12)
    expect(parseCell(col('number'), 'twelve')).toBeUndefined()
    expect(parseCell(col('number'), '  ')).toBeNull()
    expect(parseCell(col('rating'), '4')).toBe(4)
    expect(parseCell(col('rating'), '7')).toBeUndefined()
  })
  it('reads thousands and decimals written either way, and never guesses', () => {
    const n = (t: string) => parseCell(col('number'), t)
    expect([n('12,5'), n('7,25'), n('0,125'), n('1234,567')]).toEqual([12.5, 7.25, 0.125, 1234.567])
    expect([n('1,234'), n('1,234,567'), n('12,34,567.5')]).toEqual([1234, 1234567, 1234567.5])
    expect([n('1.234,56'), n('1.234.567'), n('1.234'), n('1 234,5')]).toEqual([1234.56, 1234567, 1.234, 1234.5])
    expect([n('(500.00)'), n('($1,500)'), n('$(20)'), n('-3.5'), n('€ -4')]).toEqual([-500, -1500, -20, -3.5, -4])
    expect([n('Rs.500'), n('US$.50'), n('12 %'), n('1e3')]).toEqual([500, 0.5, 12, 1000])
    expect([n('1,2,3'), n('1.2.3'), n('12,5,3'), n('(-5)'), n('.'), n('1-2')]).toEqual(Array(6).fill(undefined))
  })
  it('reads the minus sign and a currency after the number, and no other letters there', () => {
    const n = (t: string) => parseCell(col('number'), t)
    expect([n('−500'), n('12 EUR'), n('12,5 kr'), n('100 FCFA'), n('7 €')]).toEqual([-500, 12, 12.5, 100, 7])
    expect([n('1.5M'), n('5k'), n('3 kg')]).toEqual(Array(3).fill(undefined))
  })
  it('takes no date from a text without a year', () => {
    for (const t of ['Room 12', '5', 'May 3']) expect([parseCell(col('date'), t), parseCell(col('datetime'), t)]).toEqual([undefined, undefined])
    expect(parseCell(col('date'), 'Nov 28 2026')).toBe('2026-11-28')
  })
  it('reads the date of a date and time in the order given', () => {
    const at = (...a: [number, number, number, number, number]) => new Date(...a).toISOString()
    const d = (t: string, monthFirst = false) => parseCell(col('datetime'), t, undefined, monthFirst)
    expect(d('05/01/2027 10:00')).toBe(at(2027, 0, 5, 10, 0))
    expect(d('05/01/2027 10:00', true)).toBe(at(2027, 4, 1, 10, 0))
    for (const order of [true, false]) expect(d('5.1.2027, 9:30 pm', order)).toBe(at(2027, 0, 5, 21, 30))
    expect(d('28/11/2026')).toBe(at(2026, 10, 28, 0, 0))
    expect(d('2026-11-28 08:15')).toBe(at(2026, 10, 28, 8, 15))
    expect(d('2026-11-28T08:15:00Z')).toBe('2026-11-28T08:15:00.000Z')
    expect(d('05/01/2027 later')).toBeUndefined()
    expect(d('31/02/2027 10:00')).toBeUndefined()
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
  it('reads a date with slashes in the order given', () => {
    expect(isoDate('05/01/2027', false)).toBe('2027-01-05')
    expect(isoDate('05/01/2027', true)).toBe('2027-05-01')
    expect(parseCell(col('date'), '05/01/2027', undefined, true)).toBe('2027-05-01')
    // Read alike in either order: ISO, dots, a part over 12, no such day.
    for (const order of [true, false]) {
      expect(isoDate('2026-11-28', order)).toBe('2026-11-28')
      expect(isoDate('1.2.26', order)).toBe('2026-02-01')
      expect(isoDate('28/11/2026', order)).toBe('2026-11-28')
      expect(isoDate('11/28/2026', order)).toBe('2026-11-28')
      expect(isoDate('31/02/2026', order)).toBeUndefined()
      expect(isoDate('13/13/2026', order)).toBeUndefined()
    }
  })
  it('takes the order from the language', () => {
    expect(['en-US', 'en-GB', 'en-NG', 'de-DE'].map(monthFirstIn)).toEqual([true, false, false, false])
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
