// The composer's document: what a message can hold, how the editor shows
// it, and how HTML (a saved draft, a signature, a paste) is read into it.
//
// Tiptap's starter kit gives paragraphs, headings, lists, quotes, links,
// bold, italic, underline, strike and undo; its table kit gives tables.
// Hearth adds, for mail:
// - mailStyle, one mark for font, size, text colour and highlight, shown
//   by classes (core/formats.ts says why not inline styles) and read from
//   either classes or a message's inline styles;
// - align and indent on paragraphs and headings, the same way;
// - image, inline in the text, with the width and height a sent message
//   carries (a corner handle resizes it);
// - signature and quoted, the two blocks Hearth itself places: the
//   sending address's signature, and the message being answered.
// What a message is written as is core/mailhtml.ts's: this file only
// draws the editor and reads HTML.
import { Extension, Mark, Node, mergeAttributes, type AnyExtension } from '@tiptap/core'
import StarterKit from '@tiptap/starter-kit'
import { TableKit } from '@tiptap/extension-table'
import { DictateInterim } from '../../../ui/dictate/editor'
import {
  ALIGNS, INDENT_MAX, alignClass, colourClass, fontByKey, fontClass, fontOfStack, highlightClass, indentClass,
  isColour, isSize, paletteColour, sizeClass, sizeOf, styleValue, type Align,
} from '../core/formats'
import { styleText } from '../core/html'
import { PictureView } from './picture'

/** What one mailStyle mark sets; null is the default (the person's font and size, no colour). */
export interface RunStyle { font: string | null, size: number | null, color: string | null, highlight: string | null }

const classKey = (el: HTMLElement, prefix: string) => [...el.classList].find((c) => c.startsWith(prefix))?.slice(prefix.length) ?? null

/** A run's style from an element: our classes, else its inline style. */
function readRun(el: HTMLElement): RunStyle {
  const style = styleText(el)
  const font = classKey(el, 'mf-') ?? fontOfStack(styleValue(style, 'font-family') ?? el.getAttribute('face'))
  const sizeText = classKey(el, 'mz-')
  const size = sizeText ? Number(sizeText) : sizeOf(styleValue(style, 'font-size'))
  const color = classKey(el, 'mc-') ?? paletteColour(styleValue(style, 'color') ?? el.getAttribute('color'))
  const highlight = classKey(el, 'mh-') ?? paletteColour(styleValue(style, 'background-color') ?? styleValue(style, 'background'))
  return {
    font: fontByKey(font) ? font : null,
    size: isSize(size) ? size : null,
    color: isColour(color) ? color : null,
    highlight: isColour(highlight) ? highlight : null,
  }
}

const emptyRun = (r: RunStyle) => !r.font && !r.size && !r.color && !r.highlight

export const MailStyle = Mark.create({
  name: 'mailStyle',
  // Spans next to each other with the same style join into one.
  spanning: true,
  addAttributes: () => ({
    font: { default: null, rendered: false },
    size: { default: null, rendered: false },
    color: { default: null, rendered: false },
    highlight: { default: null, rendered: false },
  }),
  parseHTML: () => [
    { tag: 'span', getAttrs: (el) => (emptyRun(readRun(el as HTMLElement)) ? false : readRun(el as HTMLElement)) },
    { tag: 'font', getAttrs: (el) => (emptyRun(readRun(el as HTMLElement)) ? false : readRun(el as HTMLElement)) },
    // <mark> from other editors is a highlight; ours write spans.
    { tag: 'mark', getAttrs: (el) => ({ ...readRun(el as HTMLElement), highlight: readRun(el as HTMLElement).highlight ?? 'ffff00' }) },
  ],
  renderHTML: ({ mark }) => {
    const a = mark.attrs as RunStyle
    const classes = [a.font && fontClass(a.font), a.size && sizeClass(a.size), a.color && colourClass(a.color), a.highlight && highlightClass(a.highlight)].filter(Boolean)
    return ['span', { class: classes.join(' ') }, 0]
  },
})

/** Alignment and indent on paragraphs and headings: classes in the editor, read from classes or styles. */
export const BlockFormat = Extension.create({
  name: 'blockFormat',
  addGlobalAttributes: () => [{
    types: ['paragraph', 'heading'],
    attributes: {
      align: {
        default: 'left',
        parseHTML: (el) => {
          const a = classKey(el, 'ma-') ?? styleValue(styleText(el), 'text-align') ?? el.getAttribute('align')
          return ALIGNS.includes(a as Align) ? a : 'left'
        },
        renderHTML: (attrs) => (attrs.align && attrs.align !== 'left' ? { class: alignClass(attrs.align as Align) } : {}),
      },
      indent: {
        default: 0,
        parseHTML: (el) => {
          const n = Number(classKey(el, 'mi-') ?? Math.round(parseFloat(styleValue(styleText(el), 'margin-left') ?? '0') / 40))
          return Number.isFinite(n) ? Math.max(0, Math.min(INDENT_MAX, n)) : 0
        },
        renderHTML: (attrs) => (attrs.indent ? { class: indentClass(Number(attrs.indent)) } : {}),
      },
    },
  }],
})

/** A picture in the text. src is what the editor shows (a blob:, a Hearth address); sending turns it into an inline part. */
export const Picture = Node.create({
  name: 'image',
  inline: true,
  group: 'inline',
  draggable: true,
  atom: true,
  addAttributes: () => ({
    src: { default: null },
    alt: { default: '' },
    width: { default: null, parseHTML: (el) => Number(el.getAttribute('width')) || null },
    height: { default: null, parseHTML: (el) => Number(el.getAttribute('height')) || null },
  }),
  parseHTML: () => [{ tag: 'img[src]' }],
  renderHTML: ({ HTMLAttributes }) => ['img', mergeAttributes(HTMLAttributes)],
  addNodeView: () => (props) => new PictureView(props),
})

/** The sending address's signature: one per message, swapped when From changes. */
export const Signature = Node.create({
  name: 'signature',
  group: 'block',
  content: 'block+',
  defining: true,
  parseHTML: () => [{ tag: 'div.hearth-signature' }, { tag: 'div.gmail_signature' }],
  renderHTML: () => ['div', { class: 'hearth-signature' }, 0],
})

/** The message being answered or forwarded, with its "On ... wrote:" line. */
export const Quoted = Node.create({
  name: 'quoted',
  group: 'block',
  content: 'block+',
  defining: true,
  parseHTML: () => [{ tag: 'div.hearth-quote' }, { tag: 'div.gmail_quote' }],
  renderHTML: () => ['div', { class: 'hearth-quote' }, 0],
})

/**
 * The extensions of the composer's editor. `extra` adds the parts that
 * need the running editor (paste and drop, the keyboard's Ctrl+K).
 */
export function mailExtensions(extra: AnyExtension[] = []): AnyExtension[] {
  return [
    StarterKit.configure({
      code: false,
      codeBlock: false,
      heading: { levels: [1, 2, 3] },
      link: { openOnClick: false, autolink: true, linkOnPaste: true, defaultProtocol: 'https', protocols: ['mailto', 'tel'], HTMLAttributes: { rel: 'noopener noreferrer', target: null } },
      // Pictures dropped from outside go through paste.ts; the drop
      // cursor shows where.
      dropcursor: { class: 'mail-dropcursor' },
      trailingNode: false,
    }),
    TableKit.configure({ table: { resizable: false } }),
    MailStyle,
    BlockFormat,
    Picture,
    Signature,
    Quoted,
    DictateInterim,
    ...extra,
  ]
}
