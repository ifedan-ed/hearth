// What a save sends (appended.ts): only what pdf.js added after the
// file's own bytes, and the whole file when it was written anew.
import { describe, expect, it } from 'vitest'
import { appended, beyondLatin } from './appended'

const bytes = (s: string) => new TextEncoder().encode(s)

describe('appended', () => {
  it('answers what follows the original bytes', () => {
    const orig = bytes('%PDF-1.7\nbody of the book\n%%EOF\n')
    const saved = bytes('%PDF-1.7\nbody of the book\n%%EOF\n9 0 obj\n<<>>\nendobj\n%%EOF\n')
    expect(new TextDecoder().decode(appended(orig, saved)!)).toBe('9 0 obj\n<<>>\nendobj\n%%EOF\n')
  })
  it('answers null for a file written anew or not longer', () => {
    const orig = bytes('%PDF-1.7\nbody of the book\n%%EOF\n')
    expect(appended(orig, bytes('%PDF-1.7\nbody of the BOOK\n%%EOF\nmore'))).toBeNull()
    expect(appended(orig, orig)).toBeNull()
    expect(appended(orig, bytes('%PDF-1.7\n'))).toBeNull()
  })
  it('compares unaligned views and every last byte', () => {
    const big = new Uint8Array(4099).map((_, i) => i % 251)
    const saved = new Uint8Array(5000)
    saved.set(big)
    saved.set([1, 2, 3], 4099)
    // A view that does not start on a four-byte boundary.
    const shifted = new Uint8Array(new ArrayBuffer(5001), 1)
    shifted.set(saved)
    expect(appended(big, shifted)?.length).toBe(901)
    shifted[4098] ^= 1
    expect(appended(big, shifted)).toBeNull()
    saved[4097] ^= 1
    expect(appended(big, saved)).toBeNull()
  })
})

describe('beyondLatin', () => {
  it('finds typed letters pdf.js stores without drawing, in boxes and fields', () => {
    expect(beyondLatin([{ value: 'plain é' }, { value: true }, { outlines: [] }, null])).toBe(false)
    expect(beyondLatin(undefined)).toBe(false)
    expect(beyondLatin([{ value: 'plain' }, { value: 'Check ✓' }])).toBe(true)
    expect(beyondLatin([{ value: ['one', 'Привет'] }])).toBe(true)
  })
})
