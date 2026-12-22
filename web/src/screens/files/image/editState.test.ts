import { describe, expect, it } from 'vitest'
import { change, effectiveAdjust, fitAspect, frameSize, initialEdit, pictureSize, overlaySvg, recipe, redo, start, straightenedSize, turnedSize, undo } from './editState'

describe('editor state', () => {
  it('builds no operations for an untouched picture', () => {
    expect(recipe(initialEdit('jpeg'), 4000, 3000)).toEqual({ ops: [], output: { format: 'jpeg', quality: 85, metadata: 'all' } })
  })
  it('compresses to a size limit, except an icon', () => {
    const e = initialEdit('jpeg')
    expect(recipe({ ...e, output: { ...e.output, maxKB: 200 } }, 400, 300).output).toEqual({ format: 'jpeg', quality: 85, metadata: 'all', maxBytes: 204800 })
    expect(recipe({ ...e, output: { ...e.output, format: 'ico', maxKB: 200 } }, 400, 300).output.maxBytes).toBeUndefined()
  })
  it('puts operations in the one order the server applies', () => {
    const e = { ...initialEdit('png'), turns: 1, flipH: true, straighten: 3, crop: { x: 0.1, y: 0.1, w: 0.5, h: 0.5 },
      adjust: { ...initialEdit('png').adjust, exposure: 20 }, redactions: [{ x: 0, y: 0, w: 0.1, h: 0.1 }],
      shapes: [{ kind: 'box' as const, x: 0.2, y: 0.2, w: 0.1, h: 0.1, color: '#ff0000', width: 4 }],
      watermark: { text: 'Hearth', anchor: 'br' as const, size: 0.3, opacity: 0.6, color: '#ffffff' },
      resize: { kind: 'width' as const, value: 800 }, output: { format: 'png' as const, quality: 85, metadata: 'none' as const, maxKB: null } }
    expect(recipe(e, 4000, 3000).ops.map((o) => o.op)).toEqual(['rotate', 'flip', 'straighten', 'adjust', 'redact', 'overlay', 'crop', 'watermark', 'resize'])
  })
  it('matches the server straightening size', () => {
    // imageops/src/ops.rs straighten_keeps_proportions uses the same numbers.
    const [w, h] = straightenedSize(4000, 3000, 10)
    expect(Math.abs(w / h - 4 / 3)).toBeLessThan(0.01)
    expect(straightenedSize(40, 30, 0)).toEqual([40, 30])
    expect(frameSize({ ...initialEdit('jpeg'), turns: 1 }, 4000, 3000)).toEqual([3000, 4000])
  })
  it('keeps the corners when turning by any angle', () => {
    // imageops/src/ops.rs angle_keeps_the_whole_picture and the Go
    // engine's TestAngle use the same numbers.
    expect(turnedSize(40, 30, 30)).toEqual([50, 46])
    expect(turnedSize(400, 300, 30)).toEqual([496, 460])
    expect(turnedSize(400, 300, 90)).toEqual([300, 400])
    const e = { ...initialEdit('png'), angle: -30, angleFill: '#000000' }
    expect(frameSize(e, 400, 300)).toEqual([496, 460])
    expect(recipe(e, 400, 300).ops).toEqual([{ op: 'angle', degrees: -30, fill: '#000000' }])
  })
  it('computes the final size', () => {
    const e = { ...initialEdit('jpeg'), crop: { x: 0, y: 0, w: 0.5, h: 0.5 } }
    expect(pictureSize(e, 4000, 3000)).toMatchObject({ width: 2000, height: 1500 })
    expect(pictureSize({ ...e, resize: { kind: 'width', value: 1000 } }, 4000, 3000)).toMatchObject({ width: 1000, height: 750 })
  })
  it('fits a crop to a ratio', () => {
    const r = fitAspect({ x: 0, y: 0, w: 1, h: 1 }, 1, 4000, 3000)
    expect(r.w * 4000).toBeCloseTo(3000)
    expect(r.h).toBeCloseTo(1)
    expect(r.x).toBeCloseTo(0.125)
  })
  it('adds filters to the sliders, within range', () => {
    const e = { ...initialEdit('jpeg'), filter: 'Mono', adjust: { ...initialEdit('jpeg').adjust, saturation: -50 } }
    expect(effectiveAdjust(e).saturation).toBe(-100)
  })
  it('undoes and redoes, merging slider moves', () => {
    let h = start(initialEdit('jpeg'))
    h = change(h, { turns: 1 })
    h = change(h, { straighten: 1 })
    h = change(h, { straighten: 2 }, true)
    expect(h.past.length).toBe(2)
    h = undo(h)
    expect(h.now.straighten).toBe(0)
    expect(h.now.turns).toBe(1)
    h = redo(h)
    expect(h.now.straighten).toBe(2)
  })
  it('escapes text in the drawing layer', () => {
    const svg = overlaySvg([{ kind: 'text', id: 'a', at: null, x: 0.1, y: 0.1, text: '<script>&', lines: ['<script>&'], color: '#ffffff', size: 40, outline: 0.05, font: 'plain' }], 1000, 500)
    expect(svg).toContain('&lt;script&gt;&amp;')
    expect(svg).not.toContain('<script>')
  })
})
