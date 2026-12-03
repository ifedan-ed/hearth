import { describe, expect, it } from 'vitest'
import cases from './rules.cases.json'
import { accepts, check, parseDate, patternOf, showDate, summary, type Rules } from './rules'

// The checks shared with the server (internal/pdfops rules_test.go):
// the same value gives the same message on both sides.
describe('field rules', () => {
  it('give the shared cases their messages', () => {
    for (const c of cases.cases) {
      expect(check(c.rules as Rules, c.value), `${JSON.stringify(c.rules)} ${JSON.stringify(c.value)}`).toBe(c.message)
    }
  })
  it('let typing go only where a value can still go', () => {
    const n: Rules = { kind: 'number', required: false }
    expect(accepts(n, '-12.')).toBe(true)
    expect(accepts(n, '')).toBe(true)
    expect(accepts(n, '12a')).toBe(false)
    expect(accepts(n, '1,000')).toBe(false)
    const w: Rules = { kind: 'text', maxWords: 2, required: false }
    expect(accepts(w, 'two words ')).toBe(true)
    expect(accepts(w, 'two words more')).toBe(false)
    expect(accepts({ kind: 'number', custom: true, required: false }, 'abc')).toBe(true)
    expect(accepts(undefined, 'abc')).toBe(true)
  })
  it('read and write dates in each format', () => {
    expect(parseDate('1/2/2026', 'dd/mm/yyyy')).toBe('2026-02-01')
    expect(parseDate('2/1/2026', 'mm/dd/yyyy')).toBe('2026-02-01')
    expect(parseDate('2026-2-1', 'yyyy-mm-dd')).toBe('2026-02-01')
    expect(parseDate('29.02.2025', 'dd.mm.yyyy')).toBeNull()
    expect(showDate('2026-02-01', 'dd-mm-yyyy')).toBe('01-02-2026')
  })
  it('refuse patterns JavaScript cannot read', () => {
    expect(patternOf('[a-z')).toBeNull()
    expect(patternOf('[a-z]+')?.test('abc')).toBe(true)
    expect(patternOf('[a-z]+')?.test('abc1')).toBe(false)
  })
  it('sum rules up in a few words', () => {
    expect(summary({ kind: 'number', min: 18, max: 99, required: true })).toBe('Number, 18 to 99')
    expect(summary({ kind: 'email', maxChars: 80, required: false })).toBe('Email, 80 characters')
    expect(summary({ kind: 'text', required: false })).toBe('')
    expect(summary({ kind: 'text', custom: true, required: false })).toBe('Custom script')
  })
})
