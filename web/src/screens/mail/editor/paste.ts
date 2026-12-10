// Pasting from Word, Google Docs and web pages: keep the structure, drop
// the rest. What stays: paragraphs and line breaks, headings, bold,
// italic, underline and strike, links, lists (Word's too, which are not
// lists in its HTML but indented paragraphs with a bullet character),
// tables, quotes, alignment, and pictures that came with the text. What
// goes: fonts, sizes and colours (the person's own font and size apply,
// as Outlook's "merge formatting"), classes, Office's XML and its
// conditional comments, Google's wrapper, and pictures on other sites
// (the page may load pictures from Hearth only, so they could not even be
// shown here).
//
// The HTML becomes nodes through DOMPurify (Trusted Types: never a string
// assigned as HTML), is reshaped here, and the editor's schema reads the
// result (editor/schema.ts).
import DOMPurify from 'dompurify'
import { styleValue } from '../core/formats'
import { HELD_STYLE, holdStyles, styleText } from '../core/html'

const FORBID = ['script', 'style', 'iframe', 'frame', 'object', 'embed', 'form', 'input', 'button', 'textarea', 'select', 'meta', 'link', 'title', 'svg', 'math', 'template', 'noscript']

/** Attributes kept per element; everything else (classes, ids, widths, styles) goes. */
const KEEP: Record<string, string[]> = {
  a: ['href'], img: ['src', 'alt', 'width', 'height'], td: ['colspan', 'rowspan'], th: ['colspan', 'rowspan'], ol: ['start'],
}

/** Pictures that came with the text: raster data and the browser's own blobs. */
const LOCAL_PICTURE = /^(data:image\/(png|jpe?g|gif|webp)[;,]|blob:)/i

/** Unwrap: put an element's children where it stood. */
function unwrap(el: Element) {
  el.replaceWith(...Array.from(el.childNodes))
}

/** Wrap an element's children in a new element (b, i, u, s). */
function wrapInside(el: Element, tag: string) {
  const w = el.ownerDocument.createElement(tag)
  w.append(...Array.from(el.childNodes))
  el.append(w)
}

/**
 * Word's lists: paragraphs with "mso-list: l0 level2 lfo1" in their style,
 * whose first child (inside a span marked mso-list:Ignore) is the bullet
 * or number. Consecutive ones become one <ul> or <ol>, nested by level.
 */
function wordLists(root: DocumentFragment) {
  const doc = root.ownerDocument!
  // DOMPurify's nodes live in a document with no window: tested by node type, not instanceof.
  const isListPara = (n: Node | null): n is HTMLElement => n?.nodeType === 1 && (n as Element).tagName === 'P' && /mso-list:\s*l\d+/i.test(styleText(n as Element) ?? '')
  const done = new Set<Element>()
  for (const first of Array.from(root.querySelectorAll('p'))) {
    if (done.has(first) || !isListPara(first)) continue
    // The run of paragraphs of this one list (Word's l0, l1, ...) starting here.
    const listId = (n: Element) => /mso-list:\s*(l\d+)/i.exec(styleText(n) ?? '')?.[1]
    const run: HTMLElement[] = []
    for (let n: Element | null = first; n && isListPara(n) && listId(n) === listId(first); n = n.nextElementSibling) {
      run.push(n)
      done.add(n)
    }
    const top = doc.createDocumentFragment()
    const stack: { level: number, list: HTMLElement }[] = []
    for (const p of run) {
      const level = Number(/level(\d+)/i.exec(styleText(p) ?? '')?.[1] ?? 1)
      const marker = Array.from(p.querySelectorAll('span')).find((s) => /mso-list:\s*ignore/i.test(styleText(s) ?? ''))
      const ordered = /^\s*([0-9]+|[a-z]{1,4})[.)]/i.test(marker?.textContent ?? '')
      marker?.remove()
      while (stack.length && stack[stack.length - 1].level > level) stack.pop()
      let current = stack[stack.length - 1]
      if (!current || current.level < level) {
        const list = doc.createElement(ordered ? 'ol' : 'ul')
        if (current) {
          // A deeper level goes inside the last item of the level above.
          const lastItem = current.list.lastElementChild ?? current.list.appendChild(doc.createElement('li'))
          lastItem.append(list)
        } else {
          top.append(list)
        }
        current = { level, list }
        stack.push(current)
      }
      const li = doc.createElement('li')
      li.append(...Array.from(p.childNodes))
      current.list.append(li)
    }
    first.before(top)
    for (const p of run) p.remove()
  }
}

/**
 * Inline styles that carry structure become elements, before every style
 * is dropped: Google Docs writes bold as a span with font-weight:700 (and
 * wraps everything in a bold tag with font-weight:normal).
 */
function stylesToTags(root: DocumentFragment) {
  for (const el of Array.from(root.querySelectorAll<HTMLElement>('b[id^="docs-internal-guid"]'))) unwrap(el)
  for (const el of Array.from(root.querySelectorAll<HTMLElement>(`[${HELD_STYLE}]`))) {
    const style = styleText(el)
    const weight = styleValue(style, 'font-weight')
    const bold = weight === 'bold' || weight === 'bolder' || (weight !== null && Number(weight) >= 600)
    const plain = weight === 'normal' || weight === '400' || (weight !== null && Number(weight) > 0 && Number(weight) < 600)
    if (bold && !el.closest('b, strong, h1, h2, h3, h4, h5, h6, th')) wrapInside(el, 'strong')
    // Bold tags made plain by their style (Google's wrapper, Word's "b
    // style='font-weight:normal'") are not bold.
    if (plain && (el.tagName === 'B' || el.tagName === 'STRONG')) {
      unwrap(el)
      continue
    }
    if (styleValue(style, 'font-style') === 'italic' && !el.closest('i, em')) wrapInside(el, 'em')
    const deco = `${styleValue(style, 'text-decoration') ?? ''} ${styleValue(style, 'text-decoration-line') ?? ''}`
    if (/underline/.test(deco) && el.tagName !== 'A' && !el.closest('u')) wrapInside(el, 'u')
    if (/line-through/.test(deco) && !el.closest('s, strike, del')) wrapInside(el, 's')
  }
}

/** Every attribute but the few kept; alignment survives as the one style (held, as the schema reads it). */
function stripAttributes(root: DocumentFragment) {
  for (const el of Array.from(root.querySelectorAll('*'))) {
    const tag = el.tagName.toLowerCase()
    const align = styleValue(styleText(el), 'text-align') ?? el.getAttribute('align')
    for (const attr of Array.from(el.attributes)) {
      if (!(KEEP[tag] ?? []).includes(attr.name)) el.removeAttribute(attr.name)
    }
    if (/^(p|h[1-6]|div|li|td|th)$/.test(tag) && align && /^(center|right|justify)$/i.test(align)) el.setAttribute(HELD_STYLE, `text-align:${align.toLowerCase()}`)
  }
}

/** Clean pasted HTML into nodes the editor's schema reads. */
export function cleanPastedHtml(html: string): DocumentFragment {
  const frag = DOMPurify.sanitize(holdStyles(html), { FORBID_TAGS: FORBID, ALLOW_DATA_ATTR: false, ADD_ATTR: [HELD_STYLE], ADD_URI_SAFE_ATTR: [HELD_STYLE], RETURN_DOM_FRAGMENT: true, WHOLE_DOCUMENT: false }) ?? document.createDocumentFragment()
  // Comments (Word's StartFragment and conditional comments), wherever they are.
  const walker = frag.ownerDocument!.createTreeWalker(frag, 128 /* NodeFilter.SHOW_COMMENT */)
  const comments: Node[] = []
  while (walker.nextNode()) comments.push(walker.currentNode)
  for (const c of comments) c.parentNode?.removeChild(c)
  wordLists(frag)
  stylesToTags(frag)
  for (const img of Array.from(frag.querySelectorAll('img'))) {
    if (!LOCAL_PICTURE.test(img.getAttribute('src') ?? '')) img.remove()
  }
  // Office's own tags (o:p and the like) and wrappers with no meaning here.
  for (const el of Array.from(frag.querySelectorAll('*'))) {
    if (el.tagName.includes(':') || /^(span|font|o:p)$/i.test(el.tagName)) unwrap(el)
  }
  stripAttributes(frag)
  return frag
}
