/**
 * The composer's document as a message: HTML that mail programs show as
 * written, and the plain-text alternative beside it.
 *
 * The input is the editor's document as JSON (ProseMirror's, the schema in
 * editor/schema.ts), so this is pure string building: no DOM, nothing the
 * page's Trusted Types rule has to allow, and every rule here is covered
 * by mailhtml.test.ts.
 *
 * What the HTML is shaped for (decisions.md, 2026-11-27, "the composer's
 * HTML"):
 * - Styles inline on each element, never a <style> block or classes:
 *   Gmail drops most of a <style>, Outlook's Word engine ignores classes.
 * - The person's default font and size on the body's wrapper and again on
 *   each table cell (Outlook does not let cells inherit them).
 * - Paragraphs with no margin, as Gmail and Outlook write them: an empty
 *   line is an empty paragraph.
 * - Pictures with width and height attributes, which Outlook honours where
 *   it ignores CSS, and max-width for phones.
 * - Tables with border, cellpadding and cellspacing attributes as well as
 *   border-collapse, for the same reason.
 * - The quoted message in a div.hearth-quote with blockquote type="cite"
 *   (Apple Mail draws its bar from that), and the signature in a
 *   div.hearth-signature, so a later edit or another Hearth finds them.
 */
import { escapeHtml } from './html'
import { fontByKey, INDENT_PX, isColour, isSize, type Font } from './formats'

/** A node of the editor's document, as ProseMirror's toJSON gives it. */
export interface DocNode {
  type: string
  attrs?: Record<string, unknown>
  content?: DocNode[]
  text?: string
  marks?: { type: string, attrs?: Record<string, unknown> }[]
}

/** The person's default font and size: what text with no font of its own is written in. */
export interface Defaults { font: string, size: number }

const esc = (s: string) => escapeHtml(s)

/** The font record for a key, Sans Serif when the key is not one (an old setting). */
const fontOf = (key: string): Font => fontByKey(key) ?? fontByKey('sans')!

const BORDER = '#c8c8c8'
const HEADING_PT: Record<number, number> = { 1: 20, 2: 16, 3: 13.5 }

function blockStyle(attrs: Record<string, unknown> | undefined, base = 'margin:0'): string {
  const parts = [base]
  const align = attrs?.align
  if (align === 'center' || align === 'right' || align === 'justify') parts.push(`text-align:${align}`)
  const indent = Number(attrs?.indent ?? 0)
  if (indent > 0) parts.push(`margin-left:${indent * INDENT_PX}px`)
  return parts.join(';')
}

/** The inline style of a text run's mailStyle mark. */
function runStyle(attrs: Record<string, unknown> | undefined): string {
  if (!attrs) return ''
  const parts: string[] = []
  const font = typeof attrs.font === 'string' ? fontByKey(attrs.font) : undefined
  if (font) parts.push(`font-family:${font.stack}`)
  if (isSize(attrs.size)) parts.push(`font-size:${attrs.size}pt`)
  if (isColour(attrs.color)) parts.push(`color:#${attrs.color}`)
  if (isColour(attrs.highlight)) parts.push(`background-color:#${attrs.highlight}`)
  return parts.join(';')
}

/** A link's address, when it is one a mail program should open. */
function safeHref(href: unknown): string | null {
  if (typeof href !== 'string') return null
  return /^(https?:|mailto:|tel:)/i.test(href.trim()) ? href.trim() : null
}

function textRun(n: DocNode): string {
  let out = esc(n.text ?? '')
  const marks = n.marks ?? []
  const has = (t: string) => marks.find((m) => m.type === t)
  const style = runStyle(has('mailStyle')?.attrs)
  if (style) out = `<span style="${esc(style)}">${out}</span>`
  if (has('strike')) out = `<s>${out}</s>`
  if (has('underline')) out = `<u>${out}</u>`
  if (has('italic')) out = `<i>${out}</i>`
  if (has('bold')) out = `<b>${out}</b>`
  return out
}

function imageHtml(n: DocNode): string {
  const a = n.attrs ?? {}
  const src = typeof a.src === 'string' ? a.src : ''
  if (!src) return ''
  const w = Number(a.width) > 0 ? Math.round(Number(a.width)) : 0
  const h = Number(a.height) > 0 ? Math.round(Number(a.height)) : 0
  const size = `${w ? ` width="${w}"` : ''}${h ? ` height="${h}"` : ''}`
  // height:auto keeps the shape when max-width narrows it on a phone.
  return `<img src="${esc(src)}" alt="${esc(String(a.alt ?? ''))}"${size} border="0" style="max-width:100%;${h ? 'height:auto;' : ''}vertical-align:bottom">`
}

/** The link over a piece of inline content: text, or a picture made a link. */
const linkOf = (n: DocNode) => n.type === 'text' || n.type === 'image' ? safeHref(n.marks?.find((m) => m.type === 'link')?.attrs?.href) : null

/**
 * Inline content: consecutive runs under one link become one <a>, so a
 * link with a bold word in it is still one link. A picture under a link
 * is inside it too (the editor links a selected picture; once sent
 * without its link).
 */
function inline(nodes: DocNode[]): string {
  let out = ''
  let open: string | null = null
  let buf = ''
  const flush = () => {
    if (open !== null) out += `<a href="${esc(open)}">${buf}</a>`
    else out += buf
    buf = ''
  }
  for (const n of nodes) {
    const href = linkOf(n)
    if (href !== open) {
      flush()
      open = href
    }
    if (n.type === 'text') buf += textRun(n)
    else if (n.type === 'hardBreak') buf += '<br>'
    else if (n.type === 'image') buf += imageHtml(n)
  }
  flush()
  return out
}

interface Ctx { font: Font, size: number, inQuote: boolean }

function cellStyle(ctx: Ctx, header: boolean): string {
  const parts = [`border:1px solid ${BORDER}`, 'padding:4px 8px', 'vertical-align:top', `font-family:${ctx.font.stack}`, `font-size:${ctx.size}pt`]
  if (header) parts.push('font-weight:bold', 'text-align:left', 'background-color:#f3f3f3')
  return parts.join(';')
}

function blocks(nodes: DocNode[] | undefined, ctx: Ctx): string {
  return (nodes ?? []).map((n) => block(n, ctx)).join('')
}

function block(n: DocNode, ctx: Ctx): string {
  switch (n.type) {
    case 'paragraph': {
      const body = inline(n.content ?? [])
      return `<p style="${blockStyle(n.attrs)}">${body || '<br>'}</p>`
    }
    case 'heading': {
      const level = Math.min(3, Math.max(1, Number(n.attrs?.level ?? 1)))
      return `<h${level} style="${blockStyle(n.attrs, `margin:12px 0 6px;font-size:${HEADING_PT[level]}pt;font-weight:bold`)}">${inline(n.content ?? [])}</h${level}>`
    }
    case 'bulletList':
      return `<ul style="margin-top:0;margin-bottom:0">${blocks(n.content, ctx)}</ul>`
    case 'orderedList': {
      const start = Number(n.attrs?.start ?? 1)
      return `<ol${start !== 1 ? ` start="${start}"` : ''} style="margin-top:0;margin-bottom:0">${blocks(n.content, ctx)}</ol>`
    }
    case 'listItem': {
      // One paragraph in an item is written bare: a <p> inside <li> gets
      // extra space in Outlook.
      const kids = n.content ?? []
      if (kids.length === 1 && kids[0].type === 'paragraph') return `<li>${inline(kids[0].content ?? [])}</li>`
      return `<li>${blocks(kids, ctx)}</li>`
    }
    case 'blockquote':
      return `<blockquote${ctx.inQuote ? ' type="cite"' : ''} style="margin:0 0 0 0.8ex;border-left:2px solid ${BORDER};padding-left:1ex">${blocks(n.content, ctx)}</blockquote>`
    case 'horizontalRule':
      return `<hr style="border:0;border-top:1px solid ${BORDER};margin:12px 0">`
    case 'table':
      return `<table border="1" cellpadding="6" cellspacing="0" style="border-collapse:collapse;border-color:${BORDER};margin:4px 0">${(n.content ?? []).map((row) => `<tr>${(row.content ?? []).map((cell) => {
        const header = cell.type === 'tableHeader'
        const tag = header ? 'th' : 'td'
        const span = `${Number(cell.attrs?.colspan ?? 1) > 1 ? ` colspan="${Number(cell.attrs?.colspan)}"` : ''}${Number(cell.attrs?.rowspan ?? 1) > 1 ? ` rowspan="${Number(cell.attrs?.rowspan)}"` : ''}`
        return `<${tag}${span} style="${cellStyle(ctx, header)}">${blocks(cell.content, ctx)}</${tag}>`
      }).join('')}</tr>`).join('')}</table>`
    case 'signature':
      return `<div class="hearth-signature">${blocks(n.content, ctx)}</div>`
    case 'quoted':
      return `<div class="hearth-quote">${blocks(n.content, { ...ctx, inQuote: true })}</div>`
    case 'image':
      return `<p style="margin:0">${imageHtml(n)}</p>`
    default:
      // A node this writer does not know keeps its text.
      return n.content ? blocks(n.content, ctx) : ''
  }
}

/**
 * The message's HTML body (the part inside <body>): the document in a
 * wrapper carrying the default font and size.
 */
export function toMailHtml(doc: DocNode, defaults: Defaults): string {
  const font = fontOf(defaults.font)
  const size = isSize(defaults.size) ? defaults.size : 11
  return `<div style="font-family:${esc(font.stack)};font-size:${size}pt">${blocks(doc.content, { font, size, inQuote: false })}</div>`
}

// ---------------------------------------------------------------------------
// The plain-text alternative.

/** A picture in the plain text: its description, as mail programs write it. */
const imageText = (n: DocNode) => `[image: ${String(n.attrs?.alt || 'picture')}]`

function inlineText(nodes: DocNode[]): string {
  let out = ''
  let i = 0
  while (i < nodes.length) {
    const n = nodes[i]
    const href = linkOf(n)
    if (href) {
      // A link's words (a linked picture as its [image: ...]), then its
      // address when the words are not it.
      let words = ''
      while (i < nodes.length && linkOf(nodes[i]) === href) {
        const m = nodes[i++]
        words += m.type === 'image' ? imageText(m) : m.text ?? ''
      }
      const bare = href.replace(/^mailto:/i, '')
      out += words.trim() === href || words.trim() === bare ? words : `${words} <${href}>`
      continue
    }
    if (n.type === 'text') out += n.text ?? ''
    else if (n.type === 'hardBreak') out += '\n'
    else if (n.type === 'image') out += imageText(n)
    i++
  }
  return out
}

const prefix = (text: string, first: string, rest = ' '.repeat(first.length)) =>
  text.split('\n').map((l, i) => (i === 0 ? first : rest) + l).join('\n')

function textBlocks(nodes: DocNode[] | undefined): string[] {
  return (nodes ?? []).map(textBlock).filter((b) => b !== null) as string[]
}

/** Each block's text; the caller joins them with line breaks. */
function textBlock(n: DocNode): string | null {
  switch (n.type) {
    case 'paragraph':
    case 'heading':
      return inlineText(n.content ?? [])
    case 'bulletList':
      return (n.content ?? []).map((li) => prefix(textBlocks(li.content).join('\n'), '- ', '  ')).join('\n')
    case 'orderedList': {
      const start = Number(n.attrs?.start ?? 1)
      return (n.content ?? []).map((li, i) => prefix(textBlocks(li.content).join('\n'), `${start + i}. `)).join('\n')
    }
    case 'blockquote':
      return textBlocks(n.content).join('\n').split('\n').map((l) => (l ? `> ${l}` : '>')).join('\n')
    case 'horizontalRule':
      return '----------'
    case 'table':
      return (n.content ?? []).map((row) => (row.content ?? []).map((cell) => textBlocks(cell.content).join(' ').replace(/\s*\n\s*/g, ' ')).join(' | ')).join('\n')
    case 'signature':
      // The usual delimiter (RFC 3676 4.3), which mail programs and
      // Hearth's own signature reader look for.
      return `-- \n${textBlocks(n.content).join('\n')}`
    case 'quoted':
      return textBlocks(n.content).join('\n')
    case 'image':
      return inlineText([n])
    default:
      return n.content ? textBlocks(n.content).join('\n') : null
  }
}

/** The plain-text alternative: lists as "- " and "1. ", quotes as "> ", links with their address. */
export function toMailText(doc: DocNode): string {
  return textBlocks(doc.content).join('\n').replace(/[ \t]+$/gm, '').replace(/^--$/gm, '-- ').replace(/\n{3,}/g, '\n\n').trim()
}
