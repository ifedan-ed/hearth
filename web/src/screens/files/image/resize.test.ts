import { describe, expect, it } from 'vitest'
import { change, changed, fitAspect, FULL, initialEdit, pictureSize, recipe, redo, start, undo, type Edit } from './editState'
import { pixelCrop, resizeFromCropFields, resizePlan, setSide, type Resize } from './resize'

const original = initialEdit('png')
const box = { kind: 'box', width: 500, height: 500, fit: 'contain', fill: '#112233' } as const

describe('single-picture Resize', () => {
  it('carries typed crop dimensions into Fit without applying a crop', () => {
    const resize = resizeFromCropFields(null, 600, 800)
    const edit = { ...original, resize }
    expect(pictureSize(edit, 1200, 900)).toMatchObject({ width: 600, height: 800, image: { x: 0, y: 175, w: 600, h: 450 } })
    expect(recipe(edit, 1200, 900).ops).toEqual([{ op: 'resize', fit: 'contain', width: 600, height: 800, fill: '#ffffff' }])
    expect(resizeFromCropFields(box, null, null)).toBe(box)
    expect(resizeFromCropFields(null, null, 300)).toEqual({ kind: 'height', value: 300 })
    expect(resizeFromCropFields(null, 400, null)).toEqual({ kind: 'width', value: 400 })
    expect(pictureSize({ ...original, resize: resizeFromCropFields(null, 0, 800) }, 1200, 900).error).toBeTruthy()
  })

  it('changes either side without a crop and keeps only the last linked side', () => {
    const width = setSide(null, 'width', 900)
    const height = setSide(width, 'height', 210)
    expect(pictureSize({ ...original, resize: width }, 3000, 2000)).toMatchObject({ width: 900, height: 600 })
    expect(pictureSize({ ...original, resize: height }, 3000, 2000)).toMatchObject({ width: 315, height: 210 })
    expect(recipe({ ...original, resize: height }, 3000, 2000).ops).toEqual([{ op: 'resize', fit: 'inside', height: 210 }])
    expect(pictureSize({ ...original, turns: 1, resize: height }, 3000, 2000)).toMatchObject({ width: 140, height: 210 })
  })

  it('scales both sides of the actual picture directly, even on odd dimensions', () => {
    const e: Edit = { ...original, resize: { kind: 'percent', value: 50 } }
    expect(pictureSize(e, 3, 5)).toMatchObject({ width: 2, height: 3 })
    expect(recipe(e, 3, 5).ops).toEqual([{ op: 'resize', percent: 50 }])
    expect(pictureSize({ ...e, resize: { kind: 'percent', value: 12.5 } }, 4, 8000)).toMatchObject({ width: 1, height: 1000 })
  })

  it('centres the entire picture in a coloured box, including one odd pixel of padding', () => {
    const e = { ...original, resize: box }
    expect(pictureSize(e, 3000, 2000)).toMatchObject({
      width: 500, height: 500, image: { x: 0, y: 84, w: 500, h: 333 }, fill: '#112233',
    })
    expect(recipe(e, 3000, 2000).ops).toEqual([{ op: 'resize', fit: 'contain', width: 500, height: 500, fill: '#112233' }])
    const taller = setSide(box, 'height', 300)
    expect(pictureSize({ ...e, resize: taller }, 1000, 2000).image).toEqual({ x: 175, y: 0, w: 150, h: 300 })
    expect(taller).toMatchObject({ fit: 'contain', fill: '#112233', width: 500 })
  })

  it('stretches only by explicit choice and does not send padding or a crop', () => {
    const e = { ...original, resize: { ...box, fit: 'exact' as const } }
    expect(pictureSize(e, 3000, 2000).image).toEqual({ x: 0, y: 0, w: 500, h: 500 })
    expect(recipe(e, 3000, 2000).ops).toEqual([{ op: 'resize', fit: 'exact', width: 500, height: 500 }])
  })

  it('keeps an intentional Crop, redactions, drawings and watermark when the final size changes or resets', () => {
    const crop = fitAspect(FULL, 3 / 4, 1600, 1200)
    const e: Edit = {
      ...original, crop, aspect: 3 / 4, resize: { kind: 'crop', width: 600, height: 800 },
      redactions: [{ x: 0.3, y: 0, w: 0.1, h: 0.1 }],
      shapes: [{ kind: 'text', id: 'a', at: null, text: 'Notes', lines: ['Notes'], x: 0.4, y: 0.5, color: '#ffffff', size: 12, outline: 0.05, font: 'plain' }],
      watermark: { anchor: 'br', text: 'Proof', size: 0.2, opacity: 0.7, color: '#000000' },
    }
    const before = recipe(e, 1600, 1200).ops
    expect(before.map((op) => op.op)).toEqual(['redact', 'overlay', 'crop', 'watermark', 'resize'])
    expect(before.at(-1)).toEqual({ op: 'resize', fit: 'exact', width: 600, height: 800 })
    const after = change(start(e), { resize: box })
    expect(recipe(after.now, 1600, 1200).ops.slice(0, -1)).toEqual(before.slice(0, -1))
    expect(pictureSize(after.now, 1600, 1200).image).toEqual({ x: 63, y: 0, w: 375, h: 500 })
    const reset = change(after, { resize: null })
    expect(recipe(reset.now, 1600, 1200).ops).toEqual(before.slice(0, -1))
    expect(pictureSize(reset.now, 1600, 1200)).toMatchObject({ width: 900, height: 1200 })
    expect(undo(reset).now).toEqual(after.now)
    expect(redo(undo(reset)).now).toEqual(reset.now)
  })

  it('does not replace a picture or ask to discard changes after its only edit is reset', () => {
    let h = start(original)
    for (let i = 1; i <= 105; i++) h = change(h, { resize: { kind: 'width', value: i } })
    const reset = change(h, { resize: null })
    expect(changed(reset)).toBe(false)
    expect(changed(undo(reset))).toBe(true)
    expect(changed(redo(undo(reset)))).toBe(false)
    expect(changed(change(change(h, { flipH: true }), { resize: null }))).toBe(true)
  })

  it('rounds and clamps a crop before calculating the output', () => {
    const crop = { x: 0.5, y: 0.5, w: 0.5, h: 0.5 }
    expect(pixelCrop(crop, 301, 201)).toEqual({ x: 151, y: 101, w: 150, h: 100 })
    expect(pictureSize({ ...original, crop, resize: { kind: 'percent', value: 50 } }, 301, 201)).toMatchObject({ width: 75, height: 50 })
  })

  it('rejects unfinished fields and out-of-range dimensions before estimating or saving', () => {
    const bad: Resize[] = [
      { kind: 'width', value: null }, { kind: 'width', value: 1.2 }, { kind: 'height', value: 0 },
      { kind: 'height', value: 30001 }, { kind: 'percent', value: 0 }, { kind: 'percent', value: 1000.1 },
      { kind: 'percent', value: NaN }, { kind: 'percent', value: Infinity },
      { ...box, width: null }, { ...box, height: -2 }, { ...box, width: 30001 },
      { kind: 'width', value: 30000 }, // would make the other side 60,000
    ]
    for (const resize of bad) {
      const e = { ...original, resize }
      expect(pictureSize(e, 500, 1000).error).toBeTruthy()
      expect(() => recipe(e, 500, 1000)).toThrow(RangeError)
    }
    const src = { width: 3000, height: 2000 }
    const high = { kind: 'percent', value: 1000 } as const
    expect(resizePlan(high, src, 'png').width).toBe(30000)
    expect(resizePlan(high, src, 'webp').error).toContain('WebP')
  })
  it('fills a box and cuts the rest for a social size', () => {
    const plan = resizePlan({ kind: 'box', width: 1080, height: 1080, fit: 'cover', fill: '#ffffff' }, { width: 1600, height: 1200 }, 'jpeg')
    expect(plan).toMatchObject({ width: 1080, height: 1080, image: { x: -180, y: 0, w: 1440, h: 1080 }, op: { op: 'resize', fit: 'cover', width: 1080, height: 1080 } })
  })
})
