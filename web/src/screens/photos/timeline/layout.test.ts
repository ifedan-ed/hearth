// The timeline's layout: exact, fast, and in step with the server.
import { describe, expect, it } from 'vitest'
import { layout, rowAt, dayAt, shapeRatio } from './layout'
import { thumbHashToRGBA } from './thumbhash'

// A made-up library: n photos over days of 1 to 40 photos, shapes of a
// phone library (4:3 both ways, 16:9, squares, panoramas).
function library(n: number) {
  const shapes = new Uint8Array(n)
  const counts: number[] = []
  let left = n
  let seed = 7
  const rnd = () => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff)
  const pick = [181, 75, 200, 55, 128, 236]
  for (let i = 0; i < n; i++) shapes[i] = pick[Math.floor(rnd() * pick.length)]
  while (left > 0) {
    const c = Math.min(left, 1 + Math.floor(rnd() * 40))
    counts.push(c)
    left -= c
  }
  return { shapes, counts }
}

describe('the timeline layout', () => {
  it('matches the server: square is 128, 1:8 is 0, 8:1 is 255', () => {
    expect(shapeRatio(128)).toBeCloseTo(1, 1)
    expect(shapeRatio(0)).toBeCloseTo(1 / 8, 5)
    expect(shapeRatio(255)).toBeCloseTo(8, 5)
    // internal/photos ShapeOf(4032, 3024) is 145.
    expect(shapeRatio(145)).toBeCloseTo(4 / 3, 1)
  })

  it('fills each row to the width exactly, the last of a day at most the target', () => {
    const { shapes, counts } = library(2000)
    const o = { width: 1200, target: 220, gap: 4, heading: 48, padding: 4 }
    const l = layout(counts, shapes, o)
    for (let r = 0; r < l.rows; r++) {
      const a = l.rowStart[r], b = l.rowStart[r + 1]
      const right = l.x[b - 1] + l.w[b - 1]
      const lastOfDay = [...l.dayStart, shapes.length].includes(b)
      if (!lastOfDay) expect(Math.abs(right - (o.width - o.padding))).toBeLessThan(0.5)
      else expect(l.rowHeight[r]).toBeLessThanOrEqual(o.target + 1e-3)
      for (let k = a; k < b; k++) expect(l.y[k]).toBe(l.rowTop[r])
    }
    // Days follow each other, headings above their photos.
    for (let d = 1; d < l.dayTop.length; d++) expect(l.dayTop[d]).toBeGreaterThan(l.dayTop[d - 1])
    expect(rowAt(l, 0)).toBe(0)
    expect(dayAt(l, l.dayTop[5] + 1)).toBe(5)
  })

  it('lays out 100,000 photos in under 20 ms', () => {
    const { shapes, counts } = library(100_000)
    layout(counts, shapes, { width: 1400, target: 220, gap: 4, heading: 48, padding: 4 }) // warm up
    const times: number[] = []
    for (let i = 0; i < 7; i++) {
      const t = performance.now()
      layout(counts, shapes, { width: 1400, target: 220, gap: 4, heading: 48, padding: 4 })
      times.push(performance.now() - t)
    }
    times.sort((a, b) => a - b)
    const median = times[3]
    console.log(`layout of 100,000: ${median.toFixed(1)} ms median`)
    expect(median).toBeLessThan(20)
  })
})

describe('ThumbHash', () => {
  // Made by internal/photos Thumbhash from a 300x200 gradient (red rising
  // to the right, blue falling downwards); TestThumbhash in Go pins the
  // same bytes, so the encoder and this decoder cannot drift apart.
  it('decodes a hash the server made', () => {
    const hash = new Uint8Array([94, 86, 10, 85, 154, 128, 135, 135, 141, 136, 136, 135, 136, 136, 135, 135, 131, 128, 8, 136, 120])
    const { w, h, rgba } = thumbHashToRGBA(hash)
    expect(w).toBeGreaterThan(h)
    const px = (x: number, y: number) => rgba.slice((y * w + x) * 4, (y * w + x) * 4 + 4)
    const mid = Math.floor(h / 2)
    expect(px(w - 2, mid)[0]).toBeGreaterThan(px(1, mid)[0] + 60) // redder to the right
    expect(px(Math.floor(w / 2), 1)[2]).toBeGreaterThan(px(Math.floor(w / 2), h - 2)[2] + 30) // bluer at the top
  })
})
