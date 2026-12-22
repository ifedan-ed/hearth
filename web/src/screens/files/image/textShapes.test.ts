// Texts on a picture: where their lines break, where they sit, what they
// leave out. A letter here is half as wide as the text is high.
import { describe, expect, it } from 'vitest'
import { FULL, initialEdit, recipe, shapeParts, type TextShape } from './editState'
import { boxOf, drag, settle, startSize, undrawable, wrap, type Place } from './textShapes'

const half = (line: string) => line.length / 2
const place: Place = { crop: FULL, frame: [1000, 500] }
const text = (more: Partial<TextShape> = {}): TextShape => ({ kind: 'text', id: 'top', at: 'top', x: 0.5, y: 0.5, text: 'HELLO', lines: [], color: '#ffffff', size: 100, outline: 0.06, font: 'meme', ...more })

describe('wrap', () => {
  it('breaks between words, and inside one only when it must', () => {
    expect(wrap('one two three', 4, half)).toEqual(['one two', 'three'])
    expect(wrap('a unbelievable b', 3, half)).toEqual(['a', 'unbeli', 'evable', 'b'])
    expect(wrap('   ', 3, half)).toEqual([])
  })
})

describe('settle', () => {
  it('keeps a top text under the top edge and a bottom one over the bottom, however many lines', () => {
    const one = settle(text(), place, half)
    expect(one.lines).toEqual(['HELLO'])
    const two = settle(text({ text: 'HELLO\nTHERE' }), place, half)
    const top = (s: TextShape) => s.y * 500 - ((s.lines.length - 1) * 1.16 + 0.86) * 50
    expect(top(one)).toBeCloseTo(20)
    expect(top(two)).toBeCloseTo(20)
    const low = settle(text({ at: 'bottom', text: 'HELLO THERE GENERAL KENOBI' }), place, half)
    expect(low.lines).toEqual(['HELLO THERE', 'GENERAL KENOBI'])
    expect(low.y * 500 + ((low.lines.length - 1) * 1.16 + 0.86) * 50).toBeCloseTo(480)
  })
  it('sits in what the crop keeps', () => {
    const s = settle(text(), { crop: { x: 0.5, y: 0.5, w: 0.5, h: 0.5 }, frame: [1000, 500] }, half)
    expect(s.x).toBe(0.75)
    expect(s.y).toBeGreaterThan(0.5)
  })
  it('leaves a dragged text where it is', () => {
    const s = settle(drag(text(), 0.2, 0.1, place), place, half)
    expect([s.at, s.x, s.y]).toEqual([null, 0.7, 0.6])
  })
  it('leaves out what the letters cannot draw, and says which', () => {
    expect(settle(text({ text: 'Hi 😀 你!' }), place, half).lines).toEqual(['Hi !'])
    expect(undrawable('Hi 😀 你 é ♥ ß Я م')).toEqual(['😀', '你'])
  })
})

it('drags stay on the picture and hold to its middle', () => {
  expect(drag(text(), 5, -5, place)).toMatchObject({ x: 1, y: 0 })
  expect(drag(text({ x: 0.3, y: 0.3 }), 0.205, 0.19, place)).toMatchObject({ x: 0.5, y: 0.5 })
})

it('boxes a text around its middle', () => {
  const s = settle(text(), place, half)
  const b = boxOf(s, place.frame, half)
  expect(b.x + b.w / 2).toBeCloseTo(s.x)
  expect(b.w * 1000).toBeCloseTo(250 + 40)
})

it('starts at a size that suits the picture', () => {
  expect(startSize(place)).toBe(120)
  expect(startSize({ crop: FULL, frame: [500, 1000] })).toBe(60)
})

it('draws one line of letters per line, outlined to be read', () => {
  const s = settle(text({ text: 'A\nB' }), place, half)
  const parts = shapeParts([s], 1000, 500)
  expect(parts.map((p) => p.text)).toEqual(['A', 'B'])
  expect(parts[0].attrs).toMatchObject({ 'text-anchor': 'middle', stroke: '#000000', 'paint-order': 'stroke' })
  expect(shapeParts([{ ...s, color: '#000000' }], 1000, 500)[0].attrs.stroke).toBe('#ffffff')
  expect(shapeParts([{ ...s, outline: 0 }], 1000, 500)[0].attrs.stroke).toBeUndefined()
  // A text with no words yet is no change to save.
  expect(recipe({ ...initialEdit('png'), shapes: [text({ text: '' })] }, 1000, 500).ops).toEqual([])
})
