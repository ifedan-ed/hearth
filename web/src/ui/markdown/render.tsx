// Drawing Markdown tokens (lex.ts) as React elements. This is the one
// gate between a file someone else wrote and the page: only the elements
// written out below are made, each with only the attributes set here, and
// every address goes through the link and picture rules. No HTML string
// is ever handed to the browser, so nothing in a file can run, restyle the
// page or make it fetch from elsewhere.
//
// Raw HTML pieces (html.ts) are fitted between the Markdown ones by a
// stack: "<kbd>", then Markdown text, then "</kbd>" become one <kbd>
// around the text; a tag left open is closed at the end of its block, a
// closing tag with no opening one is ignored.
import { Fragment, type MouseEvent, type ReactNode } from 'react'
import type { Token, Tokens } from 'marked'
import { Link } from '../../lib/router'
import { decodeEntities } from './entities'
import { htmlPieces, tagRule, type HtmlPiece } from './html'
import type { DocState, FootnoteRef, MathToken, Plain } from './lex'

// WikiResolver says where a [[Title]] goes, and whether that page exists
// yet (a missing one is drawn as a link to make it).
export type WikiResolver = (title: string) => { href: string; missing: boolean }

// CiteResolver draws a citation mark "[3]" (the Copilot's sources), or
// null to leave the text as it is.
export type CiteResolver = (n: number, key: string) => ReactNode | null

// PathResolver turns a relative or rooted path in a file ("pic.png",
// "../img/a.png", "/Photos/a.png") into the address the page loads it
// from, or null when it cannot be reached (it is then left out).
export type PathResolver = (path: string) => string | null

// LinkResolver turns a link to another file into an address and,
// optionally, what a click does instead of leaving the page.
export type LinkResolver = (path: string) => { href: string; open?: () => void } | null

// CodeResolver draws a fenced code block its own way (the Copilot's, with
// a copy button and its language); the text is the code as written.
export type CodeResolver = (lang: string, text: string, key: string) => ReactNode

// MathResolver draws a TeX formula (display: a block of its own). Giving
// one also turns maths on in the reading (lex.ts).
export type MathResolver = (tex: string, display: boolean, key: string) => ReactNode

// Options are what a caller may add to the plain rendering.
export type Options = {
  code?: CodeResolver
  math?: MathResolver
  wiki?: WikiResolver
  cite?: CiteResolver
  // mention draws "@name" where a reader finds one (a comment's,
  // ui/comments/read.ts), or null to leave the text as it is.
  mention?: (raw: string, key: string) => ReactNode | null
  // image: pictures are drawn, with relative paths resolved by it. Without
  // it pictures show their alt text (space pages have an image block).
  image?: PathResolver
  // link: links to relative paths; without it a rooted path ("/files")
  // is an address in Hearth and a relative one stays text.
  link?: LinkResolver
  // top: the element "#" becomes (1: <h1>, for a file shown alone; 2,
  // the default, under a page's own title; 3, in a chat's message).
  top?: 1 | 2 | 3
}

type Ctx = { o: Options; doc: DocState; depth: number }

// MAX_DEPTH bounds nesting (quotes in quotes, lists in lists, HTML in
// HTML): beyond it the rest is drawn as text, so a file built thousands
// deep cannot exhaust the page's stack.
const MAX_DEPTH = 40

// The addresses that can never run anything: the web and mail.
const reWeb = /^(https?:\/\/|mailto:)[^\s]+$/i
// A scheme, read the way a browser reads it (it ignores tabs, newlines
// and control characters inside "java\tscript:").
const reScheme = /^([a-z][a-z0-9+.-]*):/i
const reRasterData = /^data:image\/(png|jpe?g|gif|webp|avif|bmp)[;,]/i

// safeHref keeps only addresses that cannot run anything: the web, mail,
// and paths on this server.
export function safeHref(url: string): string | null {
  const u = url.trim()
  if (reWeb.test(u) || /^\/(?!\/)[^\s]*$/.test(u)) return u
  return null
}

// schemeOf is an address's scheme as a browser would see it, or '' for a
// relative path.
function schemeOf(url: string): string {
  const m = reScheme.exec(url.replace(/[\u0000- \u007f]/g, ''))
  return m ? m[1].toLowerCase() : ''
}

type Target =
  | { kind: 'web'; href: string }
  | { kind: 'anchor'; id: string }
  | { kind: 'app'; href: string }
  | { kind: 'file'; href: string; open?: () => void }

// linkTarget applies the link rules: the web and mail open in a new tab;
// "#part" moves within the document; a path goes to the caller's resolver
// (files) or, rooted, to Hearth's own address; anything else (javascript:,
// data:, vbscript:, file:, protocol-relative "//host") is no link at all.
function linkTarget(raw: string, o: Options): Target | null {
  const href = raw.trim()
  if (!href || /[\s\u0000-\u001f]/.test(href)) return null
  if (href.startsWith('#')) return { kind: 'anchor', id: href.slice(1) }
  const scheme = schemeOf(href)
  if (scheme) return (scheme === 'http' || scheme === 'https' || scheme === 'mailto') && reWeb.test(href) ? { kind: 'web', href } : null
  if (href.startsWith('//') || href.startsWith('\\')) return null
  if (o.link) {
    const r = o.link(href)
    return r ? { kind: 'file', href: r.href, open: r.open } : null
  }
  return href.startsWith('/') ? { kind: 'app', href } : null
}

type Picture = { kind: 'local'; src: string } | { kind: 'remote'; href: string }

// pictureTarget applies the picture rules: only when the caller draws
// pictures; raster data: pictures as they are (an SVG one could carry
// script); a path through the caller's resolver; a remote picture is never
// loaded by itself (it would tell its server who reads the file and when),
// it becomes a link the reader may open.
function pictureTarget(raw: string, o: Options): Picture | null {
  if (!o.image) return null
  const src = raw.trim()
  if (!src) return null
  if (reRasterData.test(src)) return /\s/.test(src.slice(0, 64)) ? null : { kind: 'local', src }
  const scheme = schemeOf(src)
  if (scheme === 'http' || scheme === 'https') return reWeb.test(src) ? { kind: 'remote', href: src } : null
  if (src.startsWith('//')) return /^\/\/[^\s/]+/.test(src) ? { kind: 'remote', href: 'https:' + src } : null
  if (scheme || /[\s\u0000-\u001f\\]/.test(src)) return null
  const url = o.image(src)
  return url ? { kind: 'local', src: url } : null
}

// jump moves to a part of the document ("#heading", a footnote) without
// changing the page's address.
function jump(e: MouseEvent, id: string) {
  let name = id
  try {
    name = decodeURIComponent(id)
  } catch {
    /* not percent-encoded: the id as written */
  }
  const el = document.getElementById('user-content-' + name)
  if (!el) return
  e.preventDefault()
  el.scrollIntoView({ block: 'start' })
}

function anchor(t: Target, children: ReactNode, key: string, title?: string): ReactNode {
  switch (t.kind) {
    case 'web':
      return <a key={key} href={t.href} title={title} target="_blank" rel="noopener noreferrer nofollow">{children}</a>
    case 'anchor':
      return <a key={key} href={'#' + t.id} title={title} onClick={(e) => jump(e, t.id)}>{children}</a>
    case 'app':
      return <Link key={key} href={t.href} title={title}>{children}</Link>
    case 'file':
      return (
        <a key={key} href={t.href} title={title} onClick={t.open ? (e) => { if (!e.metaKey && !e.ctrlKey) { e.preventDefault(); t.open!() } } : undefined}>
          {children}
        </a>
      )
  }
}

// The remote picture's stand-in: a framed link with a picture glyph and
// the picture's description or host.
const glyph = 'M21 19V5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2M8.5 13.5l2.5 3 3.5-4.5 4.5 6H5z'
function picture(p: Picture | null, alt: string, key: string, title?: string, size?: { width?: number; height?: number }, align?: string): ReactNode {
  if (!p) return alt || null
  if (p.kind === 'remote') {
    let host = ''
    try {
      host = new URL(p.href).host
    } catch {
      return alt || null
    }
    return (
      <a key={key} className="md-remote" href={p.href} target="_blank" rel="noopener noreferrer nofollow" title={p.href}>
        <svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true"><path d={glyph} fill="currentColor" /></svg>
        <span>{alt || host}</span>
        {alt && <span className="md-remote-host">{host}</span>}
      </a>
    )
  }
  return <img key={key} src={p.src} alt={alt} title={title} loading="lazy" decoding="async" width={size?.width} height={size?.height} className={align ? 'md-align-' + align : undefined} />
}

// ---- HTML pieces and the stack that fits them between Markdown nodes.

type Part = { node: ReactNode } | HtmlPiece
type Frame = { tag: string; attrs: Record<string, string>; kids: ReactNode[]; drop: boolean }

const alignments = new Set(['left', 'center', 'right'])
const num = (v: string | undefined, max: number) => {
  const n = v !== undefined && /^\d{1,6}$/.test(v.trim()) ? Number(v) : NaN
  return n > 0 && n <= max ? n : undefined
}

// element draws one allowed HTML element with its checked attributes.
function element(f: Frame, ctx: Ctx, key: string): ReactNode {
  const a = f.attrs
  const align = a.align && alignments.has(a.align.toLowerCase()) ? a.align.toLowerCase() : undefined
  const common = { title: a.title, dir: a.dir as 'ltr' | 'rtl' | 'auto' | undefined, className: align ? 'md-align-' + align : undefined }
  switch (f.tag) {
    case 'a': {
      const t = a.href !== undefined ? linkTarget(a.href, ctx.o) : null
      return t ? anchor(t, f.kids, key, a.title) : <span key={key}>{f.kids}</span>
    }
    case 'img':
      return picture(pictureTarget(a.src ?? '', ctx.o), a.alt ?? '', key, a.title, { width: num(a.width, 4000), height: num(a.height, 4000) }, align)
    case 'br': return <br key={key} />
    case 'hr': return <hr key={key} />
    case 'wbr': return <wbr key={key} />
    case 'strike': return <s key={key} {...common}>{f.kids}</s>
    case 'tt': return <code key={key} {...common}>{f.kids}</code>
    case 'td': case 'th': {
      const C = f.tag
      return <C key={key} {...common} colSpan={num(a.colspan, 100)} rowSpan={num(a.rowspan, 1000)}>{f.kids}</C>
    }
    case 'ol': return <ol key={key} {...common} start={num(a.start, 1e6)}>{f.kids}</ol>
    case 'details': return <details key={key} {...common} open={'open' in a}>{f.kids}</details>
    case 'time': return <time key={key} {...common} dateTime={a.datetime}>{f.kids}</time>
    case 'table': return <div key={key} className="md-table"><table>{f.kids}</table></div>
    default: {
      const C = f.tag as 'span'
      return <C key={key} {...common}>{f.kids}</C>
    }
  }
}

// Elements whose children are other elements: blank text between tags
// in them is layout of the source, not content (and is not allowed
// inside a table).
const structural = new Set(['', 'table', 'thead', 'tbody', 'tfoot', 'tr', 'ul', 'ol', 'dl', 'details'])

// fit turns a run of Markdown nodes and HTML pieces into nodes. block:
// the run is a list of blocks, where blank text between tags is dropped.
function fit(parts: Part[], ctx: Ctx, key: string, block: boolean): ReactNode[] {
  const root: Frame = { tag: '', attrs: {}, kids: [], drop: false }
  const stack: Frame[] = [root]
  let n = 0
  const top = () => stack[stack.length - 1]
  const close = () => {
    const f = stack.pop()!
    if (!f.drop && !top().drop) top().kids.push(element(f, ctx, `${key}h${n++}`))
  }
  for (const p of parts) {
    if ('node' in p) {
      if (!top().drop) top().kids.push(p.node)
    } else if (p.kind === 'text') {
      const t = top()
      if (!t.drop && !(p.text.trim() === '' && structural.has(t.tag) && (block || t.tag !== ''))) t.kids.push(p.text)
    } else if (p.kind === 'open') {
      const rule = tagRule(p.tag)
      if (rule === 'unwrap' || top().drop) continue
      const f: Frame = { tag: p.tag, attrs: p.attrs, kids: [], drop: rule === 'drop' }
      if (p.selfClosing) {
        if (!f.drop) top().kids.push(element(f, ctx, `${key}h${n++}`))
      } else if (stack.length + ctx.depth < MAX_DEPTH || f.drop) stack.push(f)
    } else {
      // Close up to the nearest open element of this name, if any.
      let at = stack.length - 1
      while (at > 0 && stack[at].tag !== p.tag) at--
      if (at > 0) while (stack.length > at) close()
    }
  }
  while (stack.length > 1) close()
  return root.kids
}

// ---- Markdown tokens.

// blocks draws block tokens: paragraphs, headings, lists, quotes, code,
// tables, rules, raw HTML and footnote definitions (drawn at the end).
export function blocks(tokens: Token[], ctx: Ctx, key: string): ReactNode[] {
  if (ctx.depth > MAX_DEPTH) return [<pre key={key} className="md-plain">{tokens.map((t) => t.raw).join('')}</pre>]
  const parts: Part[] = []
  const deeper = { ...ctx, depth: ctx.depth + 1 }
  tokens.forEach((t, i) => {
    const k = `${key}-${i}`
    switch (t.type) {
      case 'space': case 'def': case 'footnote':
        return
      case 'html':
        parts.push(...htmlPieces((t as Tokens.HTML).text))
        return
      case 'paragraph':
        parts.push({ node: <p key={k}>{inline((t as Tokens.Paragraph).tokens, ctx, k)}</p> })
        return
      case 'heading': {
        const h = t as Tokens.Heading & { id?: string }
        const H = `h${Math.min(h.depth + (ctx.o.top ?? 2) - 1, 6)}` as 'h2'
        parts.push({ node: <H key={k} id={h.id !== undefined ? 'user-content-' + h.id : undefined}>{inline(h.tokens, ctx, k)}</H> })
        return
      }
      case 'code': {
        const c = t as Tokens.Code
        const lang = (c.lang ?? '').match(/^[\w+#.-]{1,30}/)?.[0]
        parts.push({ node: ctx.o.code ? ctx.o.code(lang ?? '', c.text, k) : <pre key={k}><code className={lang ? 'language-' + lang : undefined}>{c.text}</code></pre> })
        return
      }
      case 'mathBlock':
        parts.push({ node: ctx.o.math ? ctx.o.math((t as MathToken).text, true, k) : <pre key={k} className="md-plain">{t.raw}</pre> })
        return
      case 'hr':
        parts.push({ node: <hr key={k} /> })
        return
      case 'blockquote':
        parts.push({ node: <blockquote key={k}>{blocks((t as Tokens.Blockquote).tokens, deeper, k)}</blockquote> })
        return
      case 'list':
        parts.push({ node: list(t as Tokens.List, deeper, k) })
        return
      case 'table':
        parts.push({ node: table(t as Tokens.Table, ctx, k) })
        return
      case 'checkbox':
        parts.push({ node: <input key={k} type="checkbox" checked={(t as Tokens.Checkbox).checked} disabled readOnly /> })
        return
      case 'plain':
        parts.push({ node: <pre key={k} className="md-plain">{(t as Plain).text}</pre> })
        return
      case 'text': {
        const x = t as Tokens.Text
        parts.push({ node: x.tokens ? <Fragment key={k}>{inline(x.tokens, ctx, k)}</Fragment> : decodeEntities(x.text) })
        return
      }
      default:
        // A kind this renderer does not know: its words, as text.
        parts.push({ text: t.raw, kind: 'text' })
    }
  })
  return fit(parts, ctx, key, true)
}

function list(l: Tokens.List, ctx: Ctx, key: string): ReactNode {
  const items = l.items.map((it, j) => {
    const k = `${key}i${j}`
    // A tight list's items hold bare text; a loose one's, paragraphs.
    // value: a number that is not the next one, kept (comments' reader).
    return <li key={k} value={(it as { value?: number }).value} className={it.task ? 'md-task' : undefined}>{blocks(it.tokens, ctx, k)}</li>
  })
  const start = typeof l.start === 'number' && l.start !== 1 ? l.start : undefined
  return l.ordered ? <ol key={key} start={start}>{items}</ol> : <ul key={key} className={l.items.some((i) => i.task) ? 'md-tasks' : undefined}>{items}</ul>
}

// A table scrolls inside its own frame, never widening the page.
function table(t: Tokens.Table, ctx: Ctx, key: string): ReactNode {
  const cls = (a: string | null) => (a ? 'md-align-' + a : undefined)
  return (
    <div className="md-table" key={key}>
      <table>
        <thead><tr>{t.header.map((c, j) => <th key={j} className={cls(c.align)}>{inline(c.tokens, ctx, `${key}h${j}`)}</th>)}</tr></thead>
        {t.rows.length > 0 && (
          <tbody>
            {t.rows.map((r, ri) => (
              <tr key={ri}>{r.map((c, j) => <td key={j} className={cls(c.align)}>{inline(c.tokens, ctx, `${key}r${ri}c${j}`)}</td>)}</tr>
            ))}
          </tbody>
        )}
      </table>
    </div>
  )
}

// inline draws inline tokens: text, emphasis, code, links, pictures,
// breaks, raw HTML, and Hearth's wiki links, citations and footnote marks.
export function inline(tokens: Token[] | undefined, ctx: Ctx, key: string): ReactNode[] {
  if (!tokens) return []
  if (ctx.depth > MAX_DEPTH) return [tokens.map((t) => t.raw).join('')]
  const deeper = { ...ctx, depth: ctx.depth + 1 }
  const parts: Part[] = []
  tokens.forEach((t, i) => {
    const k = `${key}-${i}`
    const g = t as Tokens.Generic
    switch (t.type) {
      case 'text': {
        const x = t as Tokens.Text
        parts.push({ node: x.tokens ? <Fragment key={k}>{inline(x.tokens, deeper, k)}</Fragment> : decodeEntities(x.text) })
        return
      }
      case 'escape':
        parts.push({ node: decodeEntities((t as Tokens.Escape).text) })
        return
      case 'html':
        parts.push(...htmlPieces((t as Tokens.HTML).text))
        return
      case 'math': {
        const m = t as MathToken
        parts.push({ node: ctx.o.math ? ctx.o.math(m.text, m.display, k) : m.raw })
        return
      }
      case 'codespan':
        parts.push({ node: <code key={k}>{(t as Tokens.Codespan).text}</code> })
        return
      case 'strong':
        parts.push({ node: <strong key={k}>{inline(g.tokens, deeper, k)}</strong> })
        return
      case 'em':
        parts.push({ node: <em key={k}>{inline(g.tokens, deeper, k)}</em> })
        return
      case 'del':
        parts.push({ node: <del key={k}>{inline(g.tokens, deeper, k)}</del> })
        return
      case 'br':
        parts.push({ node: <br key={k} /> })
        return
      case 'checkbox':
        parts.push({ node: <input key={k} type="checkbox" checked={(t as Tokens.Checkbox).checked} disabled readOnly /> })
        return
      case 'link': {
        const l = t as Tokens.Link
        const target = linkTarget(decodeEntities(l.href), ctx.o)
        const label = inline(l.tokens, deeper, k)
        parts.push({ node: target ? anchor(target, label, k, l.title ? decodeEntities(l.title) : undefined) : <span key={k}>{label}</span> })
        return
      }
      case 'image': {
        const im = t as Tokens.Image
        parts.push({ node: picture(pictureTarget(decodeEntities(im.href), ctx.o), decodeEntities(im.text), k, im.title ? decodeEntities(im.title) : undefined) })
        return
      }
      case 'wiki': {
        const title = g.title as string
        const r = ctx.o.wiki?.(title)
        parts.push({ node: r ? <Link key={k} href={r.href} className={r.missing ? 'md-missing' : 'md-wiki'}>{title}</Link> : title })
        return
      }
      case 'cite':
        parts.push({ node: ctx.o.cite?.(g.n as number, k) ?? t.raw })
        return
      case 'mention':
        parts.push({ node: ctx.o.mention?.(t.raw, k) ?? t.raw })
        return
      case 'footnoteRef': {
        const f = t as FootnoteRef
        const def = ctx.doc.footnotes.get(f.name)
        parts.push({
          node: (
            <sup key={k} className="md-fnref">
              <a href={'#fn-' + f.name} id={f.first ? 'user-content-fnref-' + f.name : undefined} onClick={(e) => jump(e, 'fn-' + f.name)}>{def?.n ?? f.n}</a>
            </sup>
          ),
        })
        return
      }
      default:
        parts.push({ node: t.raw })
    }
  })
  return fit(parts, ctx, key, false)
}

// footnotes draws the numbered notes at the end of the document, each
// with a way back to where it was first referred to (the arrow with
// U+FE0E, so systems draw it as text, not as a coloured emoji).
export function footnotes(ctx: Ctx, key: string): ReactNode {
  const notes = [...ctx.doc.footnotes.entries()].filter(([, f]) => f.n > 0 && f.tokens).sort((a, b) => a[1].n - b[1].n)
  if (!notes.length) return null
  return (
    <section key={key} className="md-footnotes">
      <ol>
        {notes.map(([name, f]) => (
          <li key={name} id={'user-content-fn-' + name} value={f.n}>
            {blocks(f.tokens!, ctx, `${key}-${name}`)}
            <a href={'#fnref-' + name} className="md-backref" aria-label="Back to the text" onClick={(e) => jump(e, 'fnref-' + name)}>{'\u21a9\ufe0e'}</a>
          </li>
        ))}
      </ol>
    </section>
  )
}

export type { Ctx }
