// Raw HTML inside Markdown (GitHub READMEs use <br>, <kbd>, <details>,
// <p align="center"> and <img>), read by Hearth's own small tokenizer and
// filtered through an allow-list. Nothing here ever becomes an HTML
// string or a DOM node: the pieces go to the React renderer (render.tsx),
// which draws only the tags and attributes named below, so the page's
// Trusted Types policy needs nothing new and no browser HTML parser sees
// the file at all.
//
// Why not DOMPurify, which mail uses: DOMPurify hands back DOM nodes made
// in the live document, where an <img> starts loading the moment it is
// made; here a picture's address must first be rewritten (a relative path
// to Files, a remote one to a placeholder). And Markdown's raw HTML comes
// in fragments ("<kbd>" and "</kbd>" as separate pieces around Markdown
// text), which a whole-document sanitiser cannot pair up.
import { decodeEntities } from './entities'

// HtmlPiece is one part of a run of raw HTML: text, an opening tag (with
// its attributes, names lower-cased) or a closing tag.
export type HtmlPiece =
  | { kind: 'text'; text: string }
  | { kind: 'open'; tag: string; attrs: Record<string, string>; selfClosing: boolean }
  | { kind: 'close'; tag: string }

// The tags drawn, and the attributes each may keep besides title and dir.
// Their values are checked again where they are used (addresses by the
// link and picture rules, numbers as numbers).
const keep: Record<string, string[]> = {
  a: ['href'], abbr: [], b: [], bdi: [], bdo: [], blockquote: [], br: [], caption: [], cite: [], code: [],
  dd: [], del: [], details: ['open'], dfn: [], div: ['align'], dl: [], dt: [], em: [], figcaption: [], figure: [],
  h1: ['align'], h2: ['align'], h3: ['align'], h4: ['align'], h5: ['align'], h6: ['align'], hr: [], i: [],
  img: ['src', 'alt', 'width', 'height', 'align'], ins: [], kbd: [], li: [], mark: [], ol: ['start'], p: ['align'],
  pre: [], q: [], s: [], samp: [], small: [], span: [], strike: [], strong: [], sub: [], summary: [], sup: [],
  table: [], tbody: [], td: ['colspan', 'rowspan', 'align'], tfoot: [], th: ['colspan', 'rowspan', 'align'],
  thead: [], time: ['datetime'], tr: [], tt: [], u: [], ul: [], var: [], wbr: [],
}

// Tags whose content goes with them: what they hold is script, styles,
// another document or a form, never text meant for the reader.
const dropped = new Set([
  'script', 'style', 'iframe', 'frame', 'frameset', 'object', 'applet', 'noscript', 'noembed', 'noframes',
  'template', 'textarea', 'title', 'xmp', 'plaintext', 'svg', 'math', 'select', 'form', 'canvas', 'video',
  'audio', 'head', 'button', 'datalist', 'dialog', 'portal', 'fencedframe',
])

// Elements with no content: drawn (br, hr, img, wbr) or ignored (the
// rest), never left open.
export const voidTags = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'keygen', 'link', 'meta', 'param', 'source', 'track', 'wbr'])

// tagRule says what happens to a tag: drawn, dropped with its content,
// or left out while its content stays (an unknown tag such as <center>
// or <font> is unwrapped).
export function tagRule(tag: string): 'keep' | 'drop' | 'unwrap' {
  if (Object.hasOwn(keep, tag)) return 'keep'
  if (dropped.has(tag)) return 'drop'
  return 'unwrap'
}

// keepAttrs filters a tag's attributes to the allow-list: no event
// handlers, no style, class or id (no restyling the page, no clobbering
// its elements), no form or frame targets.
function keepAttrs(tag: string, attrs: Record<string, string>): Record<string, string> {
  const allowed = Object.hasOwn(keep, tag) ? keep[tag] : undefined
  const out: Record<string, string> = {}
  if (!allowed) return out
  for (const [k, v] of Object.entries(attrs)) {
    if (allowed.includes(k) || k === 'title' || (k === 'dir' && /^(ltr|rtl|auto)$/i.test(v))) out[k] = v
  }
  return out
}

// The patterns, sticky so each is tried exactly where the scan stands.
// No part of a tag may contain "<": every attempt stops at the next "<"
// at the latest, so a file of "<a<a<a..." is read in linear time rather
// than rescanned from each "<" (a quoted value holding "<" is the price;
// such a tag is shown as text).
const reOpen = /<([A-Za-z][A-Za-z0-9-]{0,31})((?:\s+[^\s"'<>/=]+(?:\s*=\s*(?:"[^"<]*"|'[^'<]*'|[^\s"'<>`]+))?)*)\s*(\/?)>/y
const reClose = /<\/([A-Za-z][A-Za-z0-9-]{0,31})\s*>/y
const reAttr = /([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'<>`]+)))?/g

// htmlPieces reads a run of raw HTML into pieces: comments, doctypes and
// processing instructions are skipped; a "<" that starts no tag is text.
export function htmlPieces(src: string): HtmlPiece[] {
  const out: HtmlPiece[] = []
  let text = ''
  const flush = () => {
    if (text) out.push({ kind: 'text', text: decodeEntities(text) })
    text = ''
  }
  let i = 0
  while (i < src.length) {
    const lt = src.indexOf('<', i)
    if (lt < 0) {
      text += src.slice(i)
      break
    }
    text += src.slice(i, lt)
    i = lt
    if (src.startsWith('<!--', i)) {
      const end = src.indexOf('-->', i + 4)
      i = end < 0 ? src.length : end + 3
      continue
    }
    if (src[i + 1] === '!' || src[i + 1] === '?') {
      const end = src.indexOf('>', i)
      i = end < 0 ? src.length : end + 1
      continue
    }
    reOpen.lastIndex = i
    let m = reOpen.exec(src)
    if (m) {
      flush()
      const tag = m[1].toLowerCase()
      const attrs: Record<string, string> = {}
      for (const a of m[2].matchAll(reAttr)) {
        const name = a[1].toLowerCase()
        if (!(name in attrs)) attrs[name] = decodeEntities(a[2] ?? a[3] ?? a[4] ?? '')
      }
      out.push({ kind: 'open', tag, attrs: keepAttrs(tag, attrs), selfClosing: m[3] === '/' || voidTags.has(tag) })
      i = reOpen.lastIndex
      continue
    }
    reClose.lastIndex = i
    m = reClose.exec(src)
    if (m) {
      flush()
      out.push({ kind: 'close', tag: m[1].toLowerCase() })
      i = reClose.lastIndex
      continue
    }
    text += '<'
    i++
  }
  flush()
  return out
}
