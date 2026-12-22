// Where a text on a picture breaks and sits, as arithmetic over a
// measure of its letters (the Text tool, TextTool.tsx, has one from the
// browser; the tests bring their own).
import { LINE, TEXT_FONTS, type Rect, type TextFont, type TextShape } from './editState'

// Measure is how wide a line is, as a multiple of the text's size.
export type Measure = (line: string, font: TextFont) => number
// Place is what a text keeps to: the part of the frame that is kept (the
// crop) and the frame's size.
export type Place = { crop: Rect; frame: [number, number] }

export const SIZE = { min: 15, max: 300 }
// The most of the picture's width a line takes, and the space kept above
// a top text and under a bottom one, as shares of the crop.
const WIDTH = 0.94
const EDGE = 0.04

const unit = ([w, h]: [number, number]) => Math.max(w, h) / 1000

// startSize suits a few words across the picture.
export const startSize = ({ crop, frame }: Place) => clampSize(crop.w * frame[0] * 0.12 / unit(frame))
export const clampSize = (n: number) => Math.round(Math.min(SIZE.max, Math.max(SIZE.min, n)))

// The characters the picture engine's letters have none for: emoji and
// the scripts outside its two fonts. They are left out of the lines, so
// that the preview shows what will be saved, and named to the person.
const FOREIGN = /[^\p{Script=Latin}\p{Script=Greek}\p{Script=Cyrillic}\p{Script=Arabic}\p{Script=Hebrew}\p{Script=Armenian}\p{Script=Georgian}\p{Script=Common}\p{Script=Inherited}]|\p{Emoji_Presentation}|\p{Emoji_Modifier}|\uFE0F/gu
export const undrawable = (text: string) => [...new Set(text.match(FOREIGN) ?? [])].filter((c) => c !== '\uFE0F')

// wrap breaks one paragraph into lines no wider than max: between words,
// and inside a word only when it is wider by itself.
export function wrap(text: string, max: number, measure: (line: string) => number): string[] {
  const lines: string[] = []
  let line = ''
  for (const word of text.split(/\s+/).filter(Boolean)) {
    const longer = line ? `${line} ${word}` : word
    if (measure(longer) <= max) { line = longer; continue }
    if (line) lines.push(line)
    line = ''
    for (const c of word) {
      if (line && measure(line + c) > max) { lines.push(line); line = '' }
      line += c
    }
  }
  return line ? [...lines, line] : lines
}

const height = (s: TextShape) => (Math.max(0, s.lines.length - 1) * LINE + TEXT_FONTS[s.font].caps) * s.size

// settle breaks a text into its lines and, until it has been dragged,
// puts it at its edge of what is kept of the picture.
export function settle(s: TextShape, place: Place, measure: Measure): TextShape {
  const { crop, frame } = place
  const u = unit(frame)
  const max = crop.w * frame[0] * WIDTH / (s.size * u)
  const lines = s.text.replace(FOREIGN, '').split('\n').flatMap((p) => wrap(p, max, (l) => measure(l, s.font)))
  const next = { ...s, lines }
  if (!s.at) return next
  const half = height(next) * u / frame[1] / 2 + EDGE * Math.min(crop.w * frame[0], crop.h * frame[1]) / frame[1]
  return { ...next, x: crop.x + crop.w / 2, y: s.at === 'top' ? crop.y + half : crop.y + crop.h - half }
}

// boxOf is the box around a text's letters, in fractions of the frame.
export function boxOf(s: TextShape, frame: [number, number], measure: Measure): Rect {
  const px = unit(frame)
  const pad = s.size * 0.2
  const w = (Math.max(1, ...s.lines.map((l) => measure(l, s.font))) * s.size + 2 * pad) * px / frame[0]
  const h = (height(s) + 2 * pad) * px / frame[1]
  return { x: s.x - w / 2, y: s.y - h / 2, w, h }
}

// drag moves a text by a part of the frame and holds its middle inside
// what is kept; near the middle of the picture it stays on it.
export function drag(s: TextShape, dx: number, dy: number, { crop }: Place): TextShape {
  const hold = (v: number, from: number, size: number) => {
    const mid = from + size / 2
    return Math.abs(v - mid) < size * 0.015 ? mid : Math.min(from + size, Math.max(from, v))
  }
  return { ...s, at: null, x: hold(s.x + dx, crop.x, crop.w), y: hold(s.y + dy, crop.y, crop.h) }
}
