/**
 * Turning a message body into a safe document for the reading frame.
 *
 * Three layers, so that one mistake does not open the door:
 * 1. DOMPurify removes scripts, forms, frames, plugins and event handlers.
 * 2. The frame is sandboxed without allow-scripts, so nothing can run even
 *    if something slipped through.
 * 3. The frame's page, /mail-frame, carries its own Content-Security-Policy
 *    (internal/mailapp/frame.go): no script at all, and no remote load
 *    (tracking pixels, remote CSS, fonts) until the reader chooses to show
 *    images, which loads /mail-frame?remote=1 instead.
 *
 * Hearth's page requires Trusted Types, so no string is ever assigned as
 * HTML here: DOMPurify hands back DOM nodes (its own "dompurify" policy
 * does the parsing), which are moved into the frame or the editor. Only
 * sanitised HTML ever becomes nodes.
 *
 * Unlike a sanitiser that strips <style> to protect the host page, the frame
 * isolates styles, so newsletters keep their layout.
 *
 * The DOMPurify configuration and the idea of guarding data: URIs follow
 * Bulwark webmail's lib/email-sanitization.ts (AGPL-3.0,
 * https://github.com/bulwarkmail/webmail).
 */
import DOMPurify from 'dompurify'
import type { Email, EmailBodyPart } from './types'

const FORBID_TAGS = ['script', 'iframe', 'frame', 'frameset', 'object', 'embed', 'applet', 'form', 'input',
  'button', 'textarea', 'select', 'option', 'meta', 'link', 'base', 'svg', 'math', 'template', 'noscript']

/** http(s), mail and phone links, cid: and blob: images, and raster data: images only. */
const ALLOWED_URI = /^(?:(?:https?|mailto|tel|cid|blob):|data:image\/(?:png|jpe?g|gif|webp|bmp|avif)(?=[;,])|[^a-z]|[a-z+.-]+(?:[^a-z+.\-:]|$))/i

/**
 * A Content-ID, or the address of a cid: link, as the two are compared:
 * without its angle brackets, and with a link's percent-encoding undone
 * (RFC 2392: "cid:logo%40example" is <logo@example>).
 */
export function cidName(s: string): string {
  const bare = s.trim().replace(/^cid:/i, '').replace(/^<|>$/g, '')
  try {
    return decodeURIComponent(bare)
  } catch {
    return bare
  }
}

/** The names of the pictures some HTML shows by cid:. */
export const picturesIn = (html: string) => new Set([...html.matchAll(/cid:[^\s"'<>)]+/gi)].map((m) => cidName(m[0].replace(/&amp;/g, '&'))))

export interface PreparedBody {
  /** Sanitised inner HTML for the frame's <body>. */
  html: string
  /** True when the message loads anything from the network. */
  hasRemote: boolean
  /** True when the message brings its own colours and layout. */
  designed: boolean
}

// (Each run of spaces is read one way only: two ways took a long run's
// square.)
const REMOTE_URL = /url\(\s*(?:['"]\s*)?(?:https?:)?\/\//i

/**
 * DOMPurify lets data: URIs through on media elements whatever
 * ALLOWED_URI_REGEXP says, so raster-only is enforced here. SVG in a data:
 * URI could carry script that the sanitiser never sees.
 */
const SAFE_DATA_URI = /^data:image\/(?:png|jpe?g|gif|webp|bmp|avif)[;,]/i

/**
 * The attribute an element's inline style is kept in while mail HTML is
 * parsed, sanitised and moved about in Hearth's page. The page refuses
 * inline styles, and Safari's engine checks a style attribute against it
 * wherever the element is made: in DOMPurify's parsing, in a detached
 * element, in a document made from the page. Each one was a policy
 * violation in Safari's console, a dozen for one styled message
 * (mail-more.spec, 2026-12-05). Held under another name, the style is
 * text nobody applies until releaseStyles puts it back inside the frame,
 * whose own policy allows inline styles. The composer only reads the text
 * (editor/schema.ts, editor/paste.ts).
 */
export const HELD_STYLE = 'hearth-style'

/** DOMPurify's settings for every piece of mail HTML. */
const CONFIG = {
  FORBID_TAGS,
  FORBID_ATTR: ['formaction', 'xlink:href', 'ping'],
  ADD_TAGS: ['style'],
  // HELD_STYLE is an inline style on its way to the frame (holdStyles);
  // its value is CSS, never a URI, as DOMPurify already treats "style".
  ADD_ATTR: ['target', 'bgcolor', 'background', 'align', 'valign', 'width', 'height', 'cellpadding', 'cellspacing', 'border', HELD_STYLE],
  ADD_URI_SAFE_ATTR: [HELD_STYLE],
  ALLOW_DATA_ATTR: false,
  ALLOWED_URI_REGEXP: ALLOWED_URI,
  FORCE_BODY: true,
}

/**
 * Sanitise HTML and replace cid: references with the object URLs in `cids`.
 * Until `allowRemote`, remote pictures are taken out (not merely blocked
 * by the frame's policy), so nothing is even asked for: no tracking pixel
 * learns the message was opened, and no refusal clutters the console.
 * Inline styles come back held (holdStyles); fillFrame lets them apply
 * once they are inside the frame.
 */
export function prepareHtml(raw: string, cids: Record<string, string> = {}, allowRemote = false): PreparedBody {
  let hasRemote = false
  let designed = false
  DOMPurify.addHook('afterSanitizeAttributes', (node) => {
    const el = node as Element
    if (!el.getAttribute) return
    // Every link (and image map area) opens a new tab: the frame may
    // navigate the page itself only by the links Frame.tsx rewrites for
    // mailto: (allow-top-navigation-by-user-activation).
    if ((el.tagName === 'A' || el.tagName === 'AREA') && el.getAttribute('href')) {
      el.setAttribute('target', '_blank')
      el.setAttribute('rel', 'noopener noreferrer')
    }
    for (const attr of ['src', 'background']) {
      const value = el.getAttribute(attr)
      if (!value) continue
      if (/^\s*data:/i.test(value) && !SAFE_DATA_URI.test(value.trim())) {
        el.removeAttribute(attr)
      } else if (value.toLowerCase().startsWith('cid:')) {
        const replacement = cids[cidName(value)]
        if (replacement) el.setAttribute(attr, replacement)
        else el.removeAttribute(attr)
      } else if (/^(https?:)?\/\//i.test(value)) {
        hasRemote = true
        if (!allowRemote) el.removeAttribute(attr)
      }
    }
    if (el.getAttribute('srcset')) {
      hasRemote = true
      if (!allowRemote) el.removeAttribute('srcset')
    }
    const style = styleText(el)
    if (style) {
      if (REMOTE_URL.test(style)) hasRemote = true
      if (/(^|;)\s*(background(-color)?|color)\s*:/i.test(style)) designed = true
    }
    if (el.hasAttribute('bgcolor')) designed = true
  })
  DOMPurify.addHook('uponSanitizeElement', (node, data) => {
    if (data.tagName === 'style') {
      designed = true
      if (REMOTE_URL.test(node.textContent ?? '') || /@import/i.test(node.textContent ?? '')) hasRemote = true
    }
    if (data.tagName === 'table') designed = true
  })
  let html: string
  try {
    html = DOMPurify.sanitize(holdStyles(raw), CONFIG) as string
  } finally {
    DOMPurify.removeAllHooks()
  }
  return { html: collapseQuotes(html), hasRemote, designed }
}

const escapeMap: Record<string, string> = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }
export const escapeHtml = (s: string) => s.replace(/[&<>"']/g, (c) => escapeMap[c])

// What becomes a link in a line of plain text, or must be escaped in it: an
// address of the web (an apostrophe may stand in it, not end it), or of mail,
// looked for only where a word begins, as a try at each letter of a long
// word took its square.
const LINK_RE = /\b(https?:\/\/[^\s<>"]+[^\s<>"'.,;:!?)\]])|(?<![\w.+-])([.+-]*)(\w[\w.+-]*@[\w-]+(?:\.[\w-]+)+)\b|[&<>"']/g

/** Plain text to HTML: links become links, quoted blocks become quotes. */
export function prepareText(text: string): PreparedBody {
  const lines = text.replace(/\r\n/g, '\n').split('\n')
  const out: string[] = []
  let depth = 0
  for (const line of lines) {
    const m = line.match(/^((?:>\s?)+)/)
    const level = m ? (m[1].match(/>/g) ?? []).length : 0
    while (depth < level) { out.push('<blockquote type="cite">'); depth++ }
    while (depth > level) { out.push('</blockquote>'); depth-- }
    const content = (m ? line.slice(m[1].length) : line).replace(LINK_RE, (match, url, before, mail) => url
      ? `<a href="${escapeHtml(url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(url)}</a>`
      : mail ? `${before}<a href="mailto:${mail}">${mail}</a>` : escapeMap[match])
    out.push(content + '\n')
  }
  while (depth-- > 0) out.push('</blockquote>')
  return { html: collapseQuotes(`<div class="plain">${out.join('')}</div>`), hasRemote: false, designed: false }
}

/**
 * Fold the quoted history of a reply behind a native <details> toggle. It
 * needs no script, so it works inside the sandboxed frame. Only quotes that
 * follow some new text are folded, never a message that is all quote.
 */
export function collapseQuotes(html: string): string {
  if (typeof document === 'undefined') return html
  // A newsletter's <style> blocks wait outside while the quotes are
  // folded: in a document made from the page, Chrome checks a <style>
  // against the page's policy and logs a refusal. Where they sit in the
  // body does not change what they style, so they go back first.
  const styles: string[] = []
  // (Up to the last one that ends, as in holdStyles.)
  let end = 0
  for (const m of html.matchAll(/<\/style\s*>/gi)) end = m.index + m[0].length
  html = html.slice(0, end).replace(/<style\b[^>]*>[\s\S]*?<\/style\s*>/gi, (block) => { styles.push(block); return '' }) + html.slice(end)
  const doc = document.implementation.createHTMLDocument('')
  doc.body.append(toFragment(html))
  const quotes = doc.body.querySelectorAll('div.hearth-quote, blockquote[type="cite"], div.gmail_quote, blockquote.gmail_quote, div#divRplyFwdMsg')
  for (const quote of Array.from(quotes)) {
    if (quote.closest('details.tq')) continue
    if (!hasTextBefore(doc.body, quote)) continue
    const details = doc.createElement('details')
    details.className = 'tq'
    const summary = doc.createElement('summary')
    summary.textContent = '•••'
    summary.setAttribute('aria-label', 'Show quoted text')
    quote.replaceWith(details)
    details.append(summary, quote)
  }
  return styles.join('') + doc.body.innerHTML
}

function hasTextBefore(root: HTMLElement, target: Element): boolean {
  const walker = root.ownerDocument.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  let node: Node | null
  while ((node = walker.nextNode())) {
    if (target.contains(node)) return false
    if ((node.textContent ?? '').trim().length > 0 && !(node.parentElement?.closest('blockquote, .gmail_quote'))) return true
  }
  return false
}

export interface FrameTheme {
  text: string
  muted: string
  link: string
  border: string
  font: string
}

/**
 * HTML as nodes, sanitised on the way: the one way mail code turns a
 * string into DOM (the frame, the composer, reading text out of HTML).
 * The nodes are not in any page yet; appending them somewhere moves them.
 * Inline styles are held (holdStyles): releaseStyles applies them where a
 * document allows them (the frame), styleText reads them anywhere.
 */
export function toFragment(html: string): DocumentFragment {
  return DOMPurify.sanitize(holdStyles(html), { ...CONFIG, RETURN_DOM_FRAGMENT: true }) ?? document.createDocumentFragment()
}

/** Rename style attributes inside tags (never text) to HELD_STYLE. */
export function holdStyles(html: string): string {
  // Up to the last ">": after it no tag ends, and looking for one from
  // every "<" of a long message took minutes.
  const end = html.lastIndexOf('>') + 1
  return html.slice(0, end).replace(/<[a-z][^>]*>/gi, (tag) => tag.replace(/(\s)style(\s*=)/gi, `$1${HELD_STYLE}$2`)) + html.slice(end)
}

/** An element's inline style as text, whether held or not. */
export function styleText(el: Element): string | null {
  return el.getAttribute(HELD_STYLE) ?? el.getAttribute('style')
}

/**
 * Turn held styles back into inline styles under `root`. Call it once the
 * nodes are in the document that shows them (the frame, /mail-frame,
 * whose policy allows inline styles), never before: the attribute is
 * checked against the policy of the document it is set in.
 */
export function releaseStyles(root: ParentNode) {
  for (const el of Array.from(root.querySelectorAll(`[${HELD_STYLE}]`))) {
    el.setAttribute('style', el.getAttribute(HELD_STYLE)!)
    el.removeAttribute(HELD_STYLE)
  }
}

/** The visible text of some HTML (a message's signature, search snippets). */
export function htmlText(html: string): string {
  // An inert document: its pictures are never fetched. <style> and
  // <title> go with their text, which is not the message's words (and a
  // <style> there is a policy refusal in Chrome; collapseQuotes).
  const div = document.implementation.createHTMLDocument('').createElement('div')
  div.append(DOMPurify.sanitize(holdStyles(html), { ...CONFIG, ADD_TAGS: [], FORBID_TAGS: [...FORBID_TAGS, 'style', 'title'], RETURN_DOM_FRAGMENT: true }) ?? document.createDocumentFragment())
  return div.innerText || div.textContent || ''
}

/**
 * Whether a "text/plain" body is really HTML: some senders label their
 * HTML as plain text, or send it as both parts. A body that begins with a
 * doctype or <html>, or holds a whole <html>...</html> document, is read
 * as HTML; any other text stays text.
 */
export function looksLikeHtml(text: string): boolean {
  if (/^\s*(?:<!doctype\s+html|<html[\s>])/i.test(text)) return true
  // The first opening alone: one pass, however many there are.
  const open = text.search(/<html[\s>]/i)
  return open !== -1 && /<\/html\s*>/i.test(text.slice(open))
}

/**
 * A message's HTML body: every text part of it, in order. Mail with a file
 * between two paragraphs comes in several parts (Apple Mail writes it so),
 * and a mailing list adds its footer as a plain one; the first part alone
 * left out what follows. Empty when no part is HTML.
 */
export function htmlBodyOf(e: Pick<Email, 'htmlBody' | 'bodyValues'>): string {
  const parts = (e.htmlBody ?? []).filter((p) => p.type === 'text/html' || p.type === 'text/plain')
  if (!parts.some((p) => p.type === 'text/html')) return ''
  return parts.map((p) => {
    const value = (p.partId ? e.bodyValues?.[p.partId]?.value : undefined) ?? ''
    return p.type === 'text/html' ? value : value.trim() && `<div>${escapeHtml(value).replace(/\r?\n/g, '<br>')}</div>`
  }).join('')
}

/**
 * The message's files, as they are listed under it, forwarded and saved:
 * every attachment but the pictures its HTML shows and an invitation's
 * unnamed calendar part. An inline picture no text shows (a phone's
 * photo sent with plain words) is a file: left out, nobody would see that
 * it came. Hearth's server lists them the same way (internal/mailapp
 * saveall.go, savable).
 */
export function attachedFiles(e: Pick<Email, 'attachments' | 'htmlBody' | 'textBody' | 'bodyValues'>): EmailBodyPart[] {
  const text = (e.textBody ?? []).map((p) => (p.partId ? e.bodyValues?.[p.partId]?.value ?? '' : '')).join('')
  const shown = picturesIn(htmlBodyOf(e) || (looksLikeHtml(text) ? text : ''))
  return (e.attachments ?? []).filter((p) => !(p.disposition === 'inline' && p.cid && /^image\//i.test(p.type) && shown.has(cidName(p.cid)))
    && !(/^text\/calendar/i.test(p.type) && !p.name))
}

/** A picture source the quote keeps as it is: web, blob: and raster data: pictures (cid: ones are given theirs). */
const QUOTED_PICTURE = /^(?:(?:https?:)?\/\/|blob:)/i

/**
 * A message's HTML as the composer's quote: sanitised as the reader's is
 * (CONFIG), without what would act on the composer around it: <style>
 * and <title> go with their text, so a newsletter's `* { box-sizing }`
 * or `body { margin: 0 }` never reaches the page. Inline styles stay
 * held (holdStyles) for the editor to read. Built in an inert document,
 * so no picture is fetched here; the editor draws web pictures without
 * fetching them either (editor/picture.ts), and they go out in the
 * answer as they came. `cids` maps a Content-ID to the blob: address of
 * its picture.
 */
export function quoteHtml(raw: string, cids: Record<string, string> = {}): string {
  const doc = document.implementation.createHTMLDocument('')
  const frag = DOMPurify.sanitize(holdStyles(raw), {
    ...CONFIG,
    ADD_TAGS: [],
    FORBID_TAGS: [...FORBID_TAGS, 'style', 'title'],
    RETURN_DOM_FRAGMENT: true,
  }) ?? document.createDocumentFragment()
  doc.body.append(frag)
  for (const img of Array.from(doc.body.querySelectorAll('img'))) {
    const src = (img.getAttribute('src') ?? '').trim()
    img.removeAttribute('srcset')
    // An inline picture shows by the blob: address of its part (the
    // answer carries the part again: composer.ts quotedPictures); one
    // without a part is left out.
    const cid = /^cid:/i.test(src) ? cids[cidName(src)] : undefined
    if (cid) img.setAttribute('src', cid)
    else if (src.startsWith('//')) img.setAttribute('src', `https:${src}`)
    else if (!QUOTED_PICTURE.test(src) && !SAFE_DATA_URI.test(src)) img.remove()
  }
  return doc.body.innerHTML
}

/**
 * The frame's own style. Designed mail sits on white "paper" (it was made
 * for white); simple mail takes the theme's colours so it reads naturally
 * in dark mode too.
 */
export function frameStyle(body: PreparedBody, theme: FrameTheme): string {
  const colours = body.designed ? 'color:#1d1d1f;background:#fff' : `color:${theme.text};background:transparent`
  const link = body.designed ? '#0b57d0' : theme.link
  const line = body.designed ? '#d0d7de' : theme.border
  // No scroll bars in the frame: it is sized to its content, and a bar
  // appearing would narrow it, change the scale and the height, and so on.
  return `html,body{margin:0;padding:0}
html{overflow:hidden}
body{${colours};font:15px/1.6 ${theme.font};overflow-wrap:anywhere;word-break:normal;padding:${body.designed ? '16px' : '2px 0 8px'}}
:root{color-scheme:${body.designed ? 'light' : 'light dark'}}
a{color:${link}}
img{max-width:100%;height:auto}
table{max-width:100%}
pre,.plain{white-space:pre-wrap;font:inherit;margin:0}
blockquote{margin:8px 0;padding:0 0 0 12px;border-left:3px solid ${line};color:${body.designed ? '#57606a' : theme.muted}}
details.tq{margin:10px 0}
details.tq>summary{display:inline-block;cursor:pointer;list-style:none;padding:0 8px;border-radius:8px;line-height:18px;font-size:12px;letter-spacing:1px;color:${theme.muted};border:1px solid ${line}}
details.tq>summary::-webkit-details-marker{display:none}
details.tq[open]>summary{margin-bottom:6px}`
}

/** Write a prepared body into the frame's document (/mail-frame). */
export function fillFrame(doc: Document, body: PreparedBody, theme: FrameTheme) {
  let style = doc.getElementById('hearth-style')
  if (!style) {
    style = doc.createElement('style')
    style.id = 'hearth-style'
    doc.head.append(style)
  }
  style.textContent = frameStyle(body, theme)
  doc.body.replaceChildren(toFragment(body.html))
  releaseStyles(doc.body)
}

/**
 * A picture the composer's text shows from elsewhere, as a blob
 * (attachments.ts bringPictures): one of Hearth's by its address, one
 * held as a base64 data: address read in place. The page's policy
 * refuses a fetch of a data: address, which left a message quoting such
 * a picture unsaved and unsendable.
 */
export async function pictureBlob(src: string): Promise<Blob> {
  if (!src.startsWith('data:')) {
    const res = await fetch(src, { credentials: 'same-origin' })
    // An error's own words were sent as the picture.
    if (!res.ok) throw new Error('A picture could not be loaded')
    return res.blob()
  }
  const bytes = Uint8Array.from(atob(src.slice(src.indexOf(',') + 1)), (c) => c.charCodeAt(0))
  return new Blob([bytes], { type: src.slice(5, src.indexOf(';')) })
}
