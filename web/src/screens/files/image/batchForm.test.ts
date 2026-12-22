import { describe, expect, it } from 'vitest'
import { PRESETS, activePreset, estimateRecipe, initialForm, request, resizeOp, type Form } from './batchForm'

const f = (p: Partial<Form>): Form => ({ ...initialForm, ...p })

describe('batch form', () => {
  it('sends the longest side as longSide, never as a width', () => {
    // The old dialog sent { width: 1920 } for "Longest side": a portrait
    // came out 1920 wide and taller than asked.
    expect(resizeOp(f({ mode: 'long', long: 1920 }))).toEqual({ op: 'resize', longSide: 1920, noEnlarge: true, sharpen: true })
  })
  it('sends a box with its fit and the position only for a fill', () => {
    expect(resizeOp(f({ mode: 'box', width: 800, height: null, noEnlarge: false, sharpen: false }))).toEqual({ op: 'resize', width: 800, fit: 'inside' })
    expect(resizeOp(f({ mode: 'box', width: 800, height: 600, fit: 'cover', position: 'tl' }))).toMatchObject({ width: 800, height: 600, fit: 'cover', position: 'tl' })
    expect(resizeOp(f({ mode: 'box', width: 800, height: 600, fit: 'cover', position: 'c' }))).not.toHaveProperty('position')
    expect(resizeOp(f({ mode: 'box', width: 800, height: null, fit: 'exact' }))).toBeNull()
    expect(resizeOp(f({ mode: 'box', width: null, height: null }))).toBeNull()
  })
  it('sends a percentage', () => {
    expect(resizeOp(f({ mode: 'percent', percent: 25 }))).toMatchObject({ percent: 25 })
    expect(resizeOp(f({ mode: 'percent', percent: 0 }))).toBeNull()
  })
  it('makes copies whenever the format changes', () => {
    expect(request(f({ format: 'webp', copy: false }), [1])!.copy).toBe(true)
    expect(request(f({ copy: false }), [1])!.copy).toBe(false)
    expect(request(f({ action: 'convert', format: 'avif', copy: false }), [1])).toMatchObject({ copy: true, format: 'avif' })
    // Converting to the same format is compressing, which may replace.
    expect(request(f({ action: 'convert', format: '', copy: false, quality: 60 }), [1])).toMatchObject({ copy: false, quality: 60 })
  })
  it('carries colours, details and a size limit', () => {
    const r = request(f({ srgb: true, metadata: 'no_location', maxKB: 500 }), [1, 2])!
    expect(r).toMatchObject({ files: [1, 2], srgb: true, metadata: 'no_location', maxBytes: 512000, quality: 82 })
    expect(request(f({ action: 'convert', bySize: true, maxKB: null }), [1])).toBeNull()
    expect(request(f({ action: 'convert', bySize: false, maxKB: 300 }), [1])).not.toHaveProperty('maxBytes')
    expect(request(f({ action: 'convert', bySize: true, maxKB: 300 }), [1])).toMatchObject({ maxBytes: 307200, ops: [] })
    expect(request(f({ format: 'png' }), [1])).not.toHaveProperty('quality')
  })
  it('fits and pads with a colour, and frames', () => {
    expect(resizeOp(f({ mode: 'box', width: 1080, height: 1080, fit: 'contain', fill: '#000000', position: 'tc' }))).toMatchObject({ fit: 'contain', fill: '#000000', position: 'tc' })
    expect(request(f({ action: 'frame' }), [1])).toBeNull()
    expect(request(f({ action: 'frame', ratio: '4:5', border: 5, fill: '#ffffff00' }), [1])!.ops).toEqual([
      { op: 'pad', ratioW: 4, ratioH: 5, fill: '#ffffff00' }, { op: 'border', border: 0.05, fill: '#ffffff00' }])
  })
  it('watermarks with a text or a picture', () => {
    expect(request(f({ action: 'watermark' }), [1])).toBeNull()
    expect(request(f({ action: 'watermark', markFile: { id: 9, name: 'logo.png' }, markAnchor: 'tile' }), [1])!.ops![0]).toEqual(
      { op: 'watermark', watermark: { anchor: 'tile', size: 0.3, opacity: 0.7, file: 9 } })
    expect(request(f({ action: 'watermark', text: ' Ann ' }), [1])!.ops![0]).toMatchObject({ watermark: { text: 'Ann', color: '#ffffff' } })
  })
  it('turns by any angle with the corners in a colour', () => {
    expect(request(f({ action: 'rotate', turnBy: 'angle', angle: -30, fill: '#000000' }), [1])!.ops).toEqual([{ op: 'angle', degrees: -30, fill: '#000000' }])
    expect(request(f({ action: 'rotate', turnBy: 'angle', angle: 0 }), [1])).toBeNull()
    expect(request(f({ action: 'rotate', turnBy: 'angle', angle: 200 }), [1])).toBeNull()
  })
  it('converts to the formats for copies, an icon without a size limit', () => {
    expect(request(f({ action: 'convert', format: 'gif', quality: 60 }), [1])).toEqual({ files: [1], ops: [], copy: true, format: 'gif' })
    expect(request(f({ action: 'convert', format: 'ico', bySize: true, maxKB: 50 }), [1])).not.toHaveProperty('maxBytes')
    expect(request(f({ action: 'convert', format: 'gif', bySize: true, maxKB: 50 }), [1])).toMatchObject({ maxBytes: 51200 })
  })
  it('fills a social size', () => {
    const p = PRESETS.find((x) => x.id === 'ig-portrait')!
    expect(resizeOp(f(p.patch))).toMatchObject({ width: 1080, height: 1350, fit: 'cover' })
  })
  it('knows its presets', () => {
    expect(activePreset(initialForm)).toBeNull()
    for (const p of PRESETS) expect(activePreset(f(p.patch))).toBe(p.id)
  })
  it('estimates with the picture’s own format, or JPEG for one the engine cannot write', () => {
    const req = request(f({}), [1])!
    expect(estimateRecipe(req, 'png').output.format).toBe('png')
    expect(estimateRecipe(req, null).output.format).toBe('jpeg')
    expect(estimateRecipe(request(f({ format: 'webp' }), [1])!, 'png').output.format).toBe('webp')
  })
})
