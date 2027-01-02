// InkPaths draws a drawing's strokes as SVG paths, for the page that
// shows ink and for the ink editor alike. Highlighters are drawn first,
// so the pen's lines lie over them, as on paper.
//
// Each stroke is its own memoised element over its cached outline
// (ink.ts cachedOutline): when a stroke is added, erased or the file is
// read again, React touches only the strokes that changed, so a drawing
// with thousands of strokes stays as cheap to change as a small one.
import { memo } from 'react'
import {
  cachedOutline, dark, followInk, highlightColorNames, highlightColors, highlightWidths, inkColorNames, inkColors, merge, outline, penWidths, readInk, simulated,
  strokeID, toInk, widthNames, writeInk, type Stroke,
} from './ink'

// A new drawing's file (PageEditor.tsx), from here so that what shows it is
// there by then.
export { emptyInkFile, newInkWidth } from './ink'

const hex = (c: string) => (/^#[0-9a-f]{6}$/i.test(c) ? c : '#1d1d1f')

const StrokePath = memo(function StrokePath({ stroke: s }: { stroke: Stroke }) {
  const d = cachedOutline(s)
  if (!d) return null
  // ink-dark: black and near-black ink drawn light on a dark page.
  return <path d={d} fill={hex(s.c)} fillOpacity={s.hl ? 0.35 : undefined} className={dark(s.c) ? 'ink-dark' : undefined} data-id={s.id} />
}, (a, b) => a.stroke === b.stroke || (a.stroke.id === b.stroke.id && a.stroke.p.length === b.stroke.p.length && a.stroke.c === b.stroke.c))

// hide leaves strokes out (the editor draws a lasso's selection apart,
// so it can move it).
export function InkPaths({ strokes, hide }: { strokes: Stroke[]; hide?: ReadonlySet<string> }) {
  const shown = hide?.size ? strokes.filter((s) => !hide.has(s.id)) : strokes
  return (
    <>
      <g>{shown.map((s) => s.hl && <StrokePath key={s.id} stroke={s} />)}</g>
      <g>{shown.map((s) => !s.hl && <StrokePath key={s.id} stroke={s} />)}</g>
    </>
  )
}

// inkKit is what the ink editor (ink/InkEditor.tsx, its own chunk) uses
// of the drawing code this screen already has, handed to it as a prop.
// Imported statically, these would make Notes' screen chunk export them,
// and the first page's import of that chunk grows (docs/performance.md,
// "Ink: the editor's chunk").
export const inkKit = {
  InkPaths, followInk, merge, outline, simulated, strokeID, toInk, readInk, writeInk,
  inkColors, inkColorNames, highlightColors, highlightColorNames, penWidths, highlightWidths, widthNames,
}
export type InkKit = typeof inkKit
