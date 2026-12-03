// The first page's size check (web/scripts/stablesize.mjs): two builds
// whose code is the same and whose chunk names differ only in their
// hashes measure the same; a change of code still moves the figure; text
// that only looks like a chunk name, and names of files the build does
// not hold, are left alone.
import { describe, expect, it } from 'vitest'
// @ts-expect-error: a plain .mjs script of the build, without types.
import { placeholders, stableGzip, steady } from '../../scripts/stablesize.mjs'

// first is a first page's script naming its later chunks.
const first = (names: string[]) =>
  `const m=["assets/${names.join('","assets/')}"];import("./${names[0]}");export const x="hello"`.repeat(20)

describe('stablesize', () => {
  const a = ['Customize-C5OkEFql.js', 'dropzone-Bz7RiP-S.js', 'home-files-Bu1S8bOp.css']
  const b = ['Customize-Q9zz_1aB.js', 'dropzone-x-YY0012.js', 'home-files-ZZZZZZZZ.css']

  it('gives two builds differing only in hashes the same figure', () => {
    const ia = first(a), ib = first(b)
    expect(ia).not.toBe(ib)
    expect(stableGzip(ia, placeholders(a))).toBe(stableGzip(ib, placeholders(b)))
    expect(steady(ia, placeholders(a))).toBe(steady(ib, placeholders(b)))
  })

  it('keeps the length, so the figure is still the size sent', () => {
    const s = first(a)
    expect(steady(s, placeholders(a)).length).toBe(s.length)
  })

  it('still moves with the code', () => {
    const n = placeholders(a)
    expect(stableGzip(first(a) + 'let more=1', n)).toBeGreaterThan(stableGzip(first(a), n))
  })

  it('leaves names the build does not hold alone', () => {
    const s = 'see "notes-AbCdEfGh.js" and "Customize-C5OkEFql.js"'
    const out = steady(s, placeholders(['Customize-C5OkEFql.js']))
    expect(out.startsWith('see "notes-AbCdEfGh.js" and "Customize-')).toBe(true)
    expect(out).not.toContain('C5OkEFql')
    expect(out.length).toBe(s.length)
  })
})
