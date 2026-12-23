// Tags in a page's text: #tag after the start of a text or a space, never
// in code (internal/notes/doc, Tags and hashtagRe: the server's index has
// the same rule).
import type { Node as PMNode } from '@tiptap/pm/model'
import type { Transaction } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'
import type { Marks } from './tagkey'

const re = /(^|[\s([])#([\p{L}\p{N}_/-]+)/gu
export type Found = { tag: string; from: number; to: number }

// tagsIn are the tags of a text, their places counted from at ('#'
// included).
export function tagsIn(text: string, at = 0): Found[] {
  if (!text.includes('#')) return []
  const out: Found[] = []
  for (const m of text.matchAll(re)) {
    const tag = m[2].replace(/^\/+|\/+$/g, '')
    if (!tag || /^\p{Nd}+$/u.test(tag)) continue
    const from = at + m.index + m[1].length
    out.push({ tag, from, to: from + 1 + m[2].length })
  }
  return out
}

// between are the tags in the text from one place of a document to
// another.
export function between(doc: PMNode, from = 0, to = doc.content.size): Found[] {
  const out: Found[] = []
  doc.nodesBetween(from, to, (n, pos) => {
    if (n.type.spec.code) return false
    if (n.isText && n.text && !n.marks.some((m) => m.type.name === 'code')) out.push(...tagsIn(n.text, pos))
    return true
  })
  return out
}

const draw = (f: Found) => Decoration.inline(f.from, f.to, { class: 'note-tag' })

// marksOf marks every tag of a document; each change after that reads only
// the blocks it touched, so typing costs the same on a long page.
export function marksOf(doc: PMNode): Marks {
  return from(DecorationSet.create(doc, between(doc).map(draw)))
}

function from(set: DecorationSet): Marks {
  const marks: Marks = {
    set,
    next: (tr) => {
      if (!tr.docChanged) return marks
      let now = set.map(tr.mapping, tr.doc)
      for (const [a, b] of touched(tr)) now = now.remove(now.find(a, b)).add(tr.doc, between(tr.doc, a, b).map(draw))
      return from(now)
    },
  }
  return marks
}

// touched are the whole text blocks a change reached, in the document it
// leaves.
function touched(tr: Transaction): [number, number][] {
  const out: [number, number][] = []
  const size = tr.doc.content.size
  tr.mapping.maps.forEach((map, i) => map.forEach((_a, _b, start, end) => {
    const rest = tr.mapping.slice(i + 1)
    const a = tr.doc.resolve(Math.min(size, rest.map(start, -1))), b = tr.doc.resolve(Math.min(size, rest.map(end, 1)))
    out.push([a.parent.isTextblock ? a.start() : a.pos, b.parent.isTextblock ? b.end() : b.pos])
  }))
  return out
}
