import { describe, expect, it } from 'vitest'
import { clamp, FIT, fitted, needsSharper, pinch, swipe, toggle, zoomAt } from './zoom'

const pic = { w: 4000, h: 3000 }
const stage = { w: 400, h: 800 }

describe('viewer zoom', () => {
  it('fits without enlarging', () => {
    expect(fitted(pic, stage)).toEqual({ w: 400, h: 300 })
    expect(fitted({ w: 100, h: 50 }, stage)).toEqual({ w: 100, h: 50 })
  })
  it('keeps the point under the finger while zooming', () => {
    const v = zoomAt(FIT, 2, 100, 50)
    // The picture point at stage (100, 50) was 100 px right of centre at
    // scale 1; at scale 2 it must still be under (100, 50).
    expect(v.x + 100 * 2).toBe(100)
    expect(v).toEqual({ scale: 2, x: -100, y: -50 })
  })
  it('clamps panning to the edges and keeps a small picture centred', () => {
    const v = clamp({ scale: 2, x: 5000, y: 5000 }, pic, stage)
    expect(v).toEqual({ scale: 2, x: 200, y: 0 })
    expect(clamp({ scale: 0.3, x: 10, y: 10 }, pic, stage)).toEqual(FIT)
  })
  it('double tap goes to actual pixels and back', () => {
    const z = toggle(FIT, pic, stage, 0, 0)
    expect(z.scale).toBe(10)
    expect(toggle(z, pic, stage, 0, 0)).toEqual(FIT)
  })
  it('pinches around the fingers', () => {
    const v = pinch(FIT, [-50, 0], [50, 0], [-100, 0], [100, 0])
    expect(v.scale).toBe(2)
    expect(v.x).toBe(0)
  })
  it('reads swipes', () => {
    expect(swipe(-120, 10, 400)).toBe('next')
    expect(swipe(40, 0, 150)).toBe('prev')
    expect(swipe(5, 150, 400)).toBe('close')
    expect(swipe(20, 20, 400)).toBeNull()
  })
  it('asks for a sharper copy only when zoomed past it', () => {
    expect(needsSharper(FIT, pic, stage, { w: 2048, h: 1536 }, 2)).toBe(false)
    expect(needsSharper({ scale: 6, x: 0, y: 0 }, pic, stage, { w: 2048, h: 1536 }, 1)).toBe(true)
  })
})
