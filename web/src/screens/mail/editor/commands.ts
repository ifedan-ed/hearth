// The composer's editing steps that Tiptap does not have as one command:
// font, size and colours on a mark that holds all four; Outlook's clear
// formatting; indent that is a list's level in a list and a paragraph's
// margin elsewhere; and placing or swapping the signature. Each is one
// transaction, so one Undo takes it back.
import type { Editor } from '@tiptap/core'
import { DOMParser as PMDOMParser, type Node as PMNode } from '@tiptap/pm/model'
import { INDENT_MAX } from '../core/formats'
import { toEditorFragment } from '../core/html'
import type { RunStyle } from './schema'

const NONE: RunStyle = { font: null, size: null, color: null, highlight: null }
const isEmpty = (r: RunStyle) => !r.font && !r.size && !r.color && !r.highlight

/** The mailStyle at the cursor (stored marks first: what typing will use). */
export function currentStyle(editor: Editor): RunStyle {
  const { state } = editor
  const type = state.schema.marks.mailStyle
  const marks = state.storedMarks ?? state.selection.$from.marks()
  const m = marks.find((x) => x.type === type)
  return m ? { ...NONE, ...(m.attrs as RunStyle) } : NONE
}

/**
 * Set some of font, size, colour and highlight on the selection, keeping
 * the others each run already has; a value of null takes that one off.
 * With no selection it applies to what is typed next.
 */
export function applyStyle(editor: Editor, patch: Partial<RunStyle>) {
  const { state, view } = editor
  const type = state.schema.marks.mailStyle
  const { from, to, empty } = state.selection
  const tr = state.tr
  if (empty) {
    const next = { ...currentStyle(editor), ...patch }
    const others = (state.storedMarks ?? state.selection.$from.marks()).filter((m) => m.type !== type)
    tr.setStoredMarks(isEmpty(next) ? others : [...others, type.create(next)])
  } else {
    state.doc.nodesBetween(from, to, (node, pos) => {
      if (!node.isText) return
      const start = Math.max(pos, from)
      const end = Math.min(pos + node.nodeSize, to)
      const had = node.marks.find((m) => m.type === type)
      const next = { ...NONE, ...(had?.attrs as RunStyle | undefined), ...patch }
      if (isEmpty(next)) tr.removeMark(start, end, type)
      else tr.addMark(start, end, type.create(next))
    })
  }
  view.dispatch(tr)
  view.focus()
}

/**
 * Clear formatting, as Outlook's: every mark but links goes, headings and
 * quotes become paragraphs, alignment and indent go back to plain.
 */
export function clearFormatting(editor: Editor) {
  const { state } = editor
  const { from, to } = state.selection
  const tr = state.tr
  for (const type of Object.values(state.schema.marks)) {
    if (type.name !== 'link') tr.removeMark(from, to, type)
  }
  tr.setStoredMarks([])
  editor.view.dispatch(tr)
  editor.chain().focus().clearNodes().updateAttributes('paragraph', { align: 'left', indent: 0 }).run()
}

/** Indent or outdent: a list item's level in a list, else the paragraph's margin. */
export function indent(editor: Editor, by: 1 | -1) {
  if (editor.isActive('listItem')) {
    if (by > 0) editor.chain().focus().sinkListItem('listItem').run()
    else editor.chain().focus().liftListItem('listItem').run()
    return
  }
  const { state } = editor
  const tr = state.tr
  state.doc.nodesBetween(state.selection.from, state.selection.to, (node, pos) => {
    if (node.type.name !== 'paragraph' && node.type.name !== 'heading') return
    const n = Math.max(0, Math.min(INDENT_MAX, Number(node.attrs.indent ?? 0) + by))
    tr.setNodeMarkup(pos, undefined, { ...node.attrs, indent: n })
    return false
  })
  editor.view.dispatch(tr)
  editor.view.focus()
}

/** HTML as a signature node of this editor's schema (null for none). */
function signatureNode(editor: Editor, html: string | null): PMNode | null {
  if (!html?.trim()) return null
  const holder = document.createElement('div')
  holder.append(toEditorFragment(html))
  const box = document.createElement('div')
  box.className = 'hearth-signature'
  box.append(...Array.from(holder.childNodes))
  const wrap = document.createElement('div')
  wrap.append(box)
  const doc = PMDOMParser.fromSchema(editor.schema).parse(wrap)
  let sig: PMNode | null = null
  doc.descendants((n) => {
    if (!sig && n.type.name === 'signature') sig = n
    return !sig
  })
  return sig
}

/**
 * Put this signature in the message in place of the one there (the From
 * address changed), or where it belongs when there is none: above the
 * quoted message, or below it, or at the end of new mail. null removes it.
 */
export function placeSignature(editor: Editor, html: string | null, position: 'above' | 'below') {
  const { state } = editor
  let at: { pos: number, size: number } | null = null
  let quote: { pos: number, size: number } | null = null
  state.doc.forEach((n, pos) => {
    if (n.type.name === 'signature' && !at) at = { pos, size: n.nodeSize }
    if (n.type.name === 'quoted' && !quote) quote = { pos, size: n.nodeSize }
  })
  const node = signatureNode(editor, html)
  const tr = state.tr
  const old = at as { pos: number, size: number } | null
  const q = quote as { pos: number, size: number } | null
  if (old) {
    if (node) tr.replaceWith(old.pos, old.pos + old.size, node)
    else tr.delete(old.pos, old.pos + old.size)
  } else if (node) {
    const where = q ? (position === 'above' ? q.pos : q.pos + q.size) : state.doc.content.size
    tr.insert(where, node)
  } else {
    return
  }
  editor.view.dispatch(tr)
}
