// The generator: lengths, character sets, minimums, look-alikes, and
// passphrases from the word list; and that draws are unbiased.
import { describe, expect, it } from 'vitest'
import { below, DEFAULT_PASSWORD, passphrase, password, strength, wordList } from './generate'

const words = await wordList()

describe('passwords', () => {
  it('has the length and every chosen set', () => {
    for (let i = 0; i < 200; i++) {
      const p = password({ ...DEFAULT_PASSWORD, length: 12 })
      expect(p).toHaveLength(12)
      expect(p).toMatch(/[A-Z]/)
      expect(p).toMatch(/[a-z]/)
      expect(p).toMatch(/[0-9]/)
      expect(p).toMatch(/[!@#$%^&*]/)
    }
  })
  it('meets the minimums and leaves out what is off', () => {
    const p = password({ ...DEFAULT_PASSWORD, length: 16, special: false, minDigits: 5 })
    expect(p.replace(/\D/g, '').length).toBeGreaterThanOrEqual(5)
    expect(p).not.toMatch(/[!@#$%^&*]/)
    expect(password({ ...DEFAULT_PASSWORD, length: 64, avoidAmbiguous: true })).not.toMatch(/[0O1lI]/)
    expect(password({ ...DEFAULT_PASSWORD, upper: false, lower: false, digits: false, special: false, length: 8 })).toMatch(/^[a-z]{8}$/)
    expect(password({ ...DEFAULT_PASSWORD, length: 1 })).toHaveLength(5)
    expect(password({ ...DEFAULT_PASSWORD, length: 999 })).toHaveLength(128)
  })
  it('draws without bias', () => {
    const counts = new Array(6).fill(0)
    for (let i = 0; i < 60000; i++) counts[below(6)]++
    for (const c of counts) expect(Math.abs(c - 10000)).toBeLessThan(500)
  })
})

describe('passphrases', () => {
  it('uses the word list, the separator and the options', () => {
    expect(words).toHaveLength(7776)
    const p = passphrase({ words: 6, separator: '.', capitalize: true, includeNumber: true }, words)
    const parts = p.split('.')
    expect(parts).toHaveLength(6)
    for (const w of parts) expect(words).toContain(w.replace(/\d$/, '').toLowerCase())
    expect(parts.filter((w) => /\d$/.test(w))).toHaveLength(1)
    expect(parts.every((w) => /^[A-Z]/.test(w))).toBe(true)
  })
})

describe('strength', () => {
  it('rates by entropy', () => {
    expect(strength('abc').label).toBe('Weak')
    expect(strength('Fake-Login-Pa55word!').label).toBe('Strong')
  })
})
