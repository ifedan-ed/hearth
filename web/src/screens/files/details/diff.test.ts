// Unit tests for comparing a version with the current text.
import { describe, expect, it } from 'vitest'
import { diffLines, hunks, MAX_EDITS, splitLines, type DiffLine } from './diff'

// apply rebuilds both sides from a diff: what was there before (same and
// removed lines) and after (same and added lines).
const sides = (d: DiffLine[]) => ({
  a: d.filter((l) => l.kind !== 'added').map((l) => l.text),
  b: d.filter((l) => l.kind !== 'removed').map((l) => l.text),
})

// A small deterministic random source, so a failure can be replayed.
function rng(seed: number) {
  return () => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff)
}

describe('diffLines', () => {
  it('splits lines of every ending, and a final newline adds none', () => {
    expect(splitLines('a\nb\r\nc\rd\n')).toEqual(['a', 'b', 'c', 'd'])
    expect(splitLines('')).toEqual([''])
  })

  it('finds nothing between equal texts', () => {
    const d = diffLines(['a', 'b'], ['a', 'b'])!
    expect(d.every((l) => l.kind === 'same')).toBe(true)
  })

  it('marks an added, a removed and a changed line, with line numbers', () => {
    const d = diffLines(['one', 'two', 'three', 'four'], ['one', 'two and a half', 'three', 'four', 'five'])!
    expect(d.filter((l) => l.kind !== 'same')).toEqual([
      { kind: 'removed', text: 'two', a: 2 },
      { kind: 'added', text: 'two and a half', b: 2 },
      { kind: 'added', text: 'five', b: 5 },
    ])
    expect(d.find((l) => l.text === 'four')).toEqual({ kind: 'same', text: 'four', a: 4, b: 4 })
  })

  it('handles one side empty', () => {
    expect(diffLines([], ['x', 'y'])!.map((l) => l.kind)).toEqual(['added', 'added'])
    expect(diffLines(['x'], [])!.map((l) => l.kind)).toEqual(['removed'])
  })

  it('is minimal and rebuilds both sides on random edits', () => {
    const r = rng(7)
    for (let round = 0; round < 300; round++) {
      const a = Array.from({ length: Math.floor(r() * 30) }, () => 'abcde'[Math.floor(r() * 5)])
      const b = a.filter(() => r() > 0.2).flatMap((x) => (r() > 0.85 ? [x, 'abcde'[Math.floor(r() * 5)]] : [x]))
      const d = diffLines(a, b)!
      expect(sides(d)).toEqual({ a, b })
      // Minimal: no more edits than the longest common subsequence allows.
      const lcs = lcsLength(a, b)
      expect(d.filter((l) => l.kind !== 'same').length).toBe(a.length + b.length - 2 * lcs)
    }
  })

  it('gives up past MAX_EDITS rather than run long', () => {
    const a = Array.from({ length: MAX_EDITS + 10 }, (_, i) => `a${i}`)
    const b = Array.from({ length: MAX_EDITS + 10 }, (_, i) => `b${i}`)
    expect(diffLines(a, b)).toBeNull()
  })

  it('compares a long file with one change quickly', () => {
    const a = Array.from({ length: 200_000 }, (_, i) => `line ${i}`)
    const b = [...a]
    b[100_000] = 'changed'
    const t = performance.now()
    const d = diffLines(a, b)!
    expect(performance.now() - t).toBeLessThan(500)
    expect(d.filter((l) => l.kind !== 'same')).toHaveLength(2)
  })
})

describe('hunks', () => {
  it('keeps three lines around each change and counts the rest', () => {
    const a = Array.from({ length: 20 }, (_, i) => `l${i}`)
    const b = [...a]
    b[10] = 'x'
    const h = hunks(diffLines(a, b)!)
    expect(h).toHaveLength(2)
    expect(h[0].skipped).toBe(7)
    expect(h[0].lines.map((l) => l.text)).toEqual(['l7', 'l8', 'l9', 'l10', 'x', 'l11', 'l12', 'l13'])
    expect(h[1]).toEqual({ skipped: 6, lines: [] })
  })
})

function lcsLength(a: string[], b: string[]): number {
  const t = Array.from({ length: a.length + 1 }, () => new Array<number>(b.length + 1).fill(0))
  for (let i = 1; i <= a.length; i++) for (let j = 1; j <= b.length; j++) t[i][j] = a[i - 1] === b[j - 1] ? t[i - 1][j - 1] + 1 : Math.max(t[i - 1][j], t[i][j - 1])
  return t[a.length][b.length]
}
