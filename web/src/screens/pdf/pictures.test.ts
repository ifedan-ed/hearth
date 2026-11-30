// The Edit mode's picture and new-text geometry (pictures.ts).
import { describe, expect, it } from 'vitest'
import type { Picture } from './api'
import { dragged, familyOf, isBackground, newPicture, pictureAt, placement, same, shownBox, styleNear, wrapWidth } from './pictures'
import type { TextBlock, TextLine } from './textedit/model'

const page = { w: 600, h: 800 }
const pic = (image: number, rect: [number, number, number, number], visible: number[] | null = null): Picture =>
  ({ image, rect, visible_rect: visible, kind: 'image', pixels: [100, 50] })

function line(text: string, size: number, baseFont: string, bold = false): TextLine {
  return { start: 0, text, stops: [], up: [0, -1], ascent: 9, descent: -3, ink: [0, 0, 0, 0], font: 'F1', baseFont, size, bold, italic: false, color: [0.2, 0, 0] }
}
const block = (index: number, ink: [number, number, number, number], lines: TextLine[]): TextBlock =>
  ({ index, text: lines.map((l) => l.text).join(' '), rect: ink, ink, rotation: 0, refused: null, invisible: false, lines })

describe('pictures', () => {
  it('selects the topmost picture under the point, its crop counting', () => {
    const pics = [pic(1, [100, 100, 300, 200]), pic(2, [150, 150, 400, 300], [150, 150, 250, 250])]
    expect(pictureAt(pics, [200, 180], page)?.image).toBe(2)
    // Outside picture 2's crop: the one under it.
    expect(pictureAt(pics, [280, 180], page)?.image).toBe(1)
    expect(pictureAt(pics, [500, 500], page)).toBeNull()
    expect(shownBox(pics[1])).toEqual([150, 150, 250, 250])
  })

  it('leaves a full-page scan to the page', () => {
    const scan = pic(1, [0, 0, 600, 800])
    expect(isBackground(scan, page)).toBe(true)
    expect(pictureAt([scan], [300, 400], page)).toBeNull()
    expect(isBackground(pic(1, [0, 0, 600, 400]), page)).toBe(false)
  })

  it('moves the whole box, and resizes from a corner keeping the shape', () => {
    const b: [number, number, number, number] = [100, 100, 300, 200]
    expect(dragged(b, 10, -5, null, true)).toEqual([110, 95, 310, 195])
    // The south-east corner 100 right: 300 wide, so 150 high (2:1 kept).
    expect(dragged(b, 100, 0, 'se', true)).toEqual([100, 100, 400, 250])
    // Narrower by a drag sideways: lower too, in the same shape.
    expect(dragged(b, -100, 0, 'se', true)).toEqual([100, 100, 200, 150])
    // The north-west corner: the south-east one stays.
    const nw = dragged(b, 50, 0, 'nw', true)
    expect(nw[2]).toBe(300)
    expect(nw[3]).toBe(200)
    expect((nw[2] - nw[0]) / (nw[3] - nw[1])).toBeCloseTo(2)
    // Never smaller than the least side, never turned inside out.
    const tiny = dragged(b, -500, 0, 'ne', false)
    expect(tiny[2] - tiny[0]).toBeGreaterThanOrEqual(8)
  })

  it('crops only inside the picture', () => {
    const whole: [number, number, number, number] = [100, 100, 300, 200]
    expect(dragged(whole, 400, 400, 'se', false, whole)).toEqual(whole)
    expect(dragged(whole, 20, 10, 'nw', false, whole)).toEqual([120, 110, 300, 200])
  })

  it('carries a crop along when the shown part moves or grows', () => {
    // The whole picture 0..200, its middle 50..150 showing; what shows is
    // doubled and moved to 0..200: the whole box becomes -100..300.
    expect(placement([0, 0, 200, 200], [50, 50, 150, 150], [0, 0, 200, 200])).toEqual([-100, -100, 300, 300])
    expect(same([1, 2, 3, 4], [1.001, 2, 3, 4])).toBe(true)
  })

  it('finds the picture that was added', () => {
    const before = [pic(1, [0, 0, 10, 10])]
    const after = [pic(1, [0, 0, 10, 10]), pic(2, [200, 300, 400, 400])]
    expect(newPicture(before, after)?.image).toBe(2)
  })
})

describe('new text', () => {
  it('looks like the body of the nearest block', () => {
    const blocks = [
      block(0, [72, 72, 500, 90], [line('A Heading', 18, 'ABCDEF+Helvetica-Bold', true)]),
      block(1, [72, 120, 500, 300], [line('Body text that runs on and on', 10.2, 'Times-Roman'), line('more body text here', 10.2, 'Times-Roman'), line('Bold', 10.2, 'Times-Bold', true)]),
    ]
    const s = styleNear(blocks, [100, 320])
    expect(s).toEqual({ font: 'times', size: 10, bold: false, italic: false, color: '#330000' })
    expect(styleNear(blocks, [100, 60]).size).toBe(18)
    expect(styleNear(blocks, [100, 60]).bold).toBe(true)
    expect(styleNear([], [0, 0])).toEqual({ font: 'helvetica', size: 11, bold: false, italic: false, color: '#000000' })
  })

  it('names the standard family a font looks like', () => {
    expect(familyOf('ABCDEF+Arial-BoldMT')).toBe('helvetica')
    expect(familyOf('CMR10')).toBe('times')
    expect(familyOf('NimbusRomNo9L-Regu')).toBe('times')
    expect(familyOf('SourceCodePro-Regular')).toBe('courier')
    expect(familyOf('NotoSans-Regular')).toBe('helvetica')
    expect(familyOf('Unknown')).toBe('helvetica')
  })

  it('wraps at the page text\'s right margin', () => {
    const blocks = [block(0, [72, 72, 540, 90], [line('x', 10, 'Times-Roman')])]
    expect(wrapWidth(100, 612, blocks)).toBe(440)
    expect(wrapWidth(560, 612, blocks)).toBe(72)
  })
})
