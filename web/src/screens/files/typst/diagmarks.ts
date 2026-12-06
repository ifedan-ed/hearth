// The compiler's diagnostics as the editor's decorations (Editor.tsx): a
// tint on each line with a problem and an underline at the problem's
// place. Apart from the editor so the rules can be tested without one.
import type { EditorState } from '@codemirror/state'
import { Decoration, type DecorationSet } from '@codemirror/view'
import type { Diagnostic } from './protocol'

// at is a 1-based line and column as an offset in the document, clamped.
export function at(state: EditorState, line: number, col: number): number {
  const l = state.doc.line(Math.min(Math.max(1, line), state.doc.lines))
  return Math.min(l.from + Math.max(0, col - 1), l.to)
}

// decorate makes the line tints and underlines for a compile's
// diagnostics, as one set.
export function decorate(state: EditorState, ds: Diagnostic[]): DecorationSet {
  const lines = new Set<number>()
  const ranges = []
  for (const d of ds) {
    let from = at(state, d.line, d.column)
    let to = at(state, d.endLine, d.endColumn)
    // typst marks some problems at a point, not over a stretch: "expected
    // expression" after a "#" just typed at the end of the text, where
    // the document ends. An underline needs at least one character, and
    // CodeMirror throws on an empty one ("Mark decorations may not be
    // empty"), which took the whole editor down mid-typing. Widen it to
    // the next character, or at the document's end to the one before;
    // an empty document gets the line's tint alone.
    if (to <= from) {
      to = Math.min(from + 1, state.doc.length)
      if (to <= from) from = Math.max(0, to - 1)
    }
    const line = state.doc.lineAt(from)
    if (!lines.has(line.from)) {
      lines.add(line.from)
      ranges.push(Decoration.line({ class: `ty-line-${d.severity}` }).range(line.from))
    }
    if (to > from) ranges.push(Decoration.mark({ class: `ty-mark-${d.severity}`, attributes: { title: d.message } }).range(from, to))
  }
  // Sorted by the set itself (line marks and underlines interleave).
  return Decoration.set(ranges, true)
}
