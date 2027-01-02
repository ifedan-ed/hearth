// Reading Markdown into tokens: GitHub-flavoured Markdown by marked's
// lexer (MIT; only its lexer is used, never its HTML output), plus
// Hearth's own kinds: wiki links [[Title]] (Spaces), citation marks [3]
// (the Copilot) and footnotes [^note] (files).
//
// A long file is read in slices: it is cut at places where a new
// top-level block must begin (a blank line, then a line at the left
// margin that is not a list item, outside code fences and raw HTML
// blocks), and each slice is read on its own, so the page can draw the
// first slice while the rest is still being read (screens/files'
// Markdown view reads a 1 MB file in about sixty short steps rather
// than one long freeze). What a slice needs from the rest of the file,
// the link definitions and footnote names, is gathered first by one
// quick pass over the lines.
import { decodeEntities } from './entities'
import { Lexer, Marked, type Token, type TokenizerExtension, type Tokens } from 'marked'

// DocState is what one document's slices share: link definitions,
// footnote names and numbers, heading ids.
export type DocState = {
  // links: the file's [label]: address definitions, as marked keys them.
  links: Record<string, { href: string; title: string }>
  // footnoteNames: every [^name]: definition in the file.
  footnoteNames: Set<string>
  // footnotes: numbered in the order they are first referred to; their
  // definitions' tokens arrive as the slice holding them is read.
  footnotes: Map<string, { n: number; tokens: Token[] | null; refs: number }>
  // noted counts the footnotes numbered so far.
  noted?: number
  // slugs counts heading ids, so a repeated heading gets "-1", "-2".
  slugs: Map<string, number>
}

// A footnote reference [^name] and definition [^name]: text.
export type FootnoteRef = Tokens.Generic & { type: 'footnoteRef'; name: string; n: number; first: boolean }
export type FootnoteDef = Tokens.Generic & { type: 'footnote'; name: string; tokens: Token[] }
// A slice that could not be read (a file built to exhaust the reader):
// shown as plain text.
export type Plain = Tokens.Generic & { type: 'plain'; text: string }

// Each lexer's document, for the extensions (marked hands them the
// lexer, not the caller's state).
//
// The inline extensions have no "start" function: they all begin with
// "[", where marked's text rule stops anyway. A start function would be
// asked for every run of text and search the rest of the paragraph each
// time, which made a long paragraph of brackets take quadratic time.
const docOf = new WeakMap<Lexer, DocState>()

const wiki: TokenizerExtension = {
  name: 'wiki', level: 'inline',
  tokenizer(src) {
    const m = /^\[\[([^\]\n]{1,200})\]\]/.exec(src)
    if (m) return { type: 'wiki', raw: m[0], title: m[1].trim() }
  },
}

// A citation mark is "[3]" that is neither a link "[3](...)" or
// "[3][ref]" nor a reference to a definition "[3]: ..." in the file (a
// common way to write links, which must keep working). A definition is
// taken out by the block lexer before inline text is read, so "[3]:"
// here is in a sentence ("on page 2 [3]: ...") and is a citation.
const cite: TokenizerExtension = {
  name: 'cite', level: 'inline',
  tokenizer(src) {
    const m = /^\[(\d{1,3})\](?!\()/.exec(src)
    if (!m || this.lexer.tokens.links[m[1]]) return
    // "[1][ref]" with ref defined is a link; "[1][2]", two marks.
    const full = /^\[\d{1,3}\]\[([^\]]{0,999})\]/.exec(src)
    if (full && this.lexer.tokens.links[full[1].toLowerCase().replace(/\s+/g, ' ')]) return
    return { type: 'cite', raw: m[0], n: Number(m[1]) }
  },
}

const footnoteRef: TokenizerExtension = {
  name: 'footnoteRef', level: 'inline',
  tokenizer(src) {
    const m = /^\[\^([^\]\s]{1,100})\]/.exec(src)
    const doc = docOf.get(this.lexer)
    if (m && doc?.footnoteNames.has(m[1].toLowerCase())) return { type: 'footnoteRef', raw: m[0], name: m[1].toLowerCase(), n: 0, first: false }
  },
}

// A definition runs on over lines indented by two spaces or more (and
// blank lines between them), as GitHub reads it.
const footnoteDef: TokenizerExtension = {
  name: 'footnote', level: 'block',
  // Where a definition could cut a paragraph short: looked for only in
  // files that have definitions, and only up to the paragraph's end, so
  // a long file is not searched to its end once per paragraph.
  start(src) {
    if (!docOf.get(this.lexer)?.footnoteNames.size) return
    const end = src.indexOf('\n\n')
    return indexOrNothing((end < 0 ? src : src.slice(0, end)).search(/(^|\n)\[\^/))
  },
  tokenizer(src) {
    const m = /^\[\^([^\]\s]{1,100})\]:[ \t]?/.exec(src)
    if (!m) return
    const lines = src.slice(m[0].length).split('\n')
    let end = 1
    while (end < lines.length && (/^( {2,}|\t)/.test(lines[end]) || (!lines[end].trim() && end + 1 < lines.length && /^( {2,}|\t)/.test(lines[end + 1])))) end++
    const body = lines.slice(0, end).map((l, i) => (i ? l.replace(/^( {1,4}|\t)/, '') : l)).join('\n')
    const raw = m[0] + lines.slice(0, end).join('\n') + (end < lines.length ? '\n' : '')
    return { type: 'footnote', raw, name: m[1].toLowerCase(), tokens: this.lexer.blockTokens(body, []) }
  },
}

function indexOrNothing(i: number): number | undefined {
  return i < 0 ? undefined : i
}

// Maths, read only where a caller asks for it (the Copilot's answers,
// which models write with TeX): $...$ and \(...\) inline, $$...$$ and
// \[...\] as a block. Elsewhere a dollar is a dollar: a price list in a
// file must not turn into formulas. The inline rule follows pandoc's, so
// "$5 and $10" stays text: no space just inside the dollars and no digit
// straight after the closing one.
export type MathToken = Tokens.Generic & { type: 'math' | 'mathBlock'; text: string; display: boolean }

const reMathInline = /^(?:\$\$([^$\n]+?)\$\$|\$(?!\s)((?:\\.|[^\\$\n])+?)(?<!\s)\$(?!\d)|\\\(([^\n]+?)\\\))/
const mathInline: TokenizerExtension = {
  name: 'math', level: 'inline',
  // Text runs stop only where a mark could begin. This is asked once per
  // run and searches the rest of the paragraph, so it is read only in
  // answers (short), never in files (see the wiki rule's note above).
  start(src) {
    const m = /\$|\\\(/.exec(src)
    return m ? m.index : undefined
  },
  tokenizer(src) {
    const m = reMathInline.exec(src)
    if (!m) return
    const display = m[1] !== undefined
    return { type: 'math', raw: m[0], text: (m[1] ?? m[2] ?? m[3]).trim(), display }
  },
}

const reMathBlock = /^ {0,3}(?:\$\$([\s\S]+?)\$\$|\\\[([\s\S]+?)\\\])[ \t]*(?:\n+|$)/
const mathBlock: TokenizerExtension = {
  name: 'mathBlock', level: 'block',
  // Up to the paragraph's end, as footnotes (above).
  start(src) {
    const end = src.indexOf('\n\n')
    return indexOrNothing((end < 0 ? src : src.slice(0, end)).search(/(^|\n) {0,3}(\$\$|\\\[)/))
  },
  tokenizer(src) {
    const m = reMathBlock.exec(src)
    if (m) return { type: 'mathBlock', raw: m[0], text: (m[1] ?? m[2]).trim(), display: true }
  },
}

// The configured readers: GFM (tables, task lists, strikethrough,
// autolinks), no "breaks" (a single newline stays a space, as on GitHub);
// the second also reads maths.
const marked = new Marked({ gfm: true, breaks: false })
marked.use({ extensions: [wiki, cite, footnoteRef, footnoteDef] })
const markedMath = new Marked({ gfm: true, breaks: false })
markedMath.use({ extensions: [mathBlock, wiki, cite, footnoteRef, footnoteDef, mathInline] })

// SLICE is the size a slice grows to before it may be cut: reading 16 KB
// takes about ten milliseconds, and drawing it a few more, short enough
// not to hold up the page.
export const SLICE = 16 * 1024

const reFence = /^ {0,3}(`{3,}|~{3,})/
const reHtmlOpen = /^ {0,3}<(script|pre|style|textarea)[\s>]|^ {0,3}<!--/i
const reListStart = /^([-*+]|\d{1,9}[.)])(\s|$)/

// scan calls line for each line outside fenced code and multi-line raw
// HTML blocks (script, pre, style, textarea, comments), with its offset,
// whether the line before it was blank, and whether it is inside such a
// block (then only for the splitter).
function scan(text: string, line: (l: string, at: number, afterBlank: boolean, inside: boolean) => void) {
  let fence = ''
  let htmlEnd: RegExp | null = null
  let afterBlank = true
  let at = 0
  while (at <= text.length) {
    let nl = text.indexOf('\n', at)
    if (nl < 0) nl = text.length
    const l = text.slice(at, nl)
    const inside = fence !== '' || htmlEnd !== null
    if (fence) {
      const f = reFence.exec(l)
      if (f && f[1][0] === fence[0] && f[1].length >= fence.length && !l.slice(f[0].length).trim()) fence = ''
    } else if (htmlEnd) {
      if (htmlEnd.test(l)) htmlEnd = null
    } else {
      const f = reFence.exec(l)
      const h = reHtmlOpen.exec(l)
      if (f) fence = f[1]
      else if (h) {
        const end = h[1] ? new RegExp(`</${h[1]}>`, 'i') : /-->/
        if (!end.test(l.slice(h[0].length))) htmlEnd = end
      }
    }
    line(l, at, afterBlank, inside)
    afterBlank = !l.trim()
    at = nl + 1
  }
}

// prepare is the one quick pass over a document's lines before it is
// read: its shared state (link definitions and footnote names, outside
// code) and its slices of about size bytes, cut at safe places (see the
// top of this file). A file without such places is one slice.
export function prepare(text: string, size = SLICE): { doc: DocState; slices: string[] } {
  const doc: DocState = { links: Object.create(null), footnoteNames: new Set(), footnotes: new Map(), slugs: new Map() }
  const slices: string[] = []
  let from = 0
  scan(text, (l, at, afterBlank, inside) => {
    if (inside) return
    if (afterBlank && at - from >= size && l && !/^\s/.test(l) && !reListStart.test(l)) {
      slices.push(text.slice(from, at))
      from = at
    }
    if (l.startsWith('[^')) {
      const f = /^\[\^([^\]\s]{1,100})\]:/.exec(l)
      if (f) doc.footnoteNames.add(f[1].toLowerCase())
      return
    }
    if (!l.includes(']:')) return
    const d = /^ {0,3}\[([^\]]{1,999})\]:[ \t]*<?([^\s>]+)>?(?:[ \t]+(?:"([^"]*)"|'([^']*)'|\(([^)]*)\)))?[ \t]*$/.exec(l)
    if (d) {
      const key = d[1].toLowerCase().replace(/\s+/g, ' ')
      doc.links[key] ??= { href: d[2], title: d[3] ?? d[4] ?? d[5] ?? '' }
    }
  })
  slices.push(text.slice(from))
  return { doc, slices }
}

// lexSlice reads one slice with the document's shared state, then numbers
// its footnote references and keeps its footnote definitions. A slice the
// lexer cannot read (a file nested thousands deep, say) comes back as one
// plain-text block instead of breaking the page.
export function lexSlice(doc: DocState, src: string, math = false): Token[] {
  src = clampDepth(src)
  const lexer = new Lexer((math ? markedMath : marked).defaults)
  Object.assign(lexer.tokens.links, doc.links)
  docOf.set(lexer, doc)
  let tokens: Token[]
  try {
    tokens = lexer.lex(src)
  } catch {
    return [{ type: 'plain', raw: src, text: src } as Plain]
  }
  number(doc, tokens)
  return tokens
}

// MAX_INDENT and MAX_QUOTES bound how deep lists and quotes may nest
// (32 levels each, far beyond any real document). marked reads nested
// lists in time that grows with the square of the depth: a list nested
// a thousand deep took nine seconds. Deeper lines are drawn at the
// deepest level instead.
const MAX_INDENT = 64
const MAX_QUOTES = 32
const reTooDeep = new RegExp(`^(?:[ \\t]{${MAX_INDENT + 1}}|(?:[ \\t]{0,3}>){${MAX_QUOTES + 1}})`, 'm')

// clampDepth cuts lines outside fenced code down to the deepest level
// read (see MAX_INDENT); a slice without such lines is returned as it is.
export function clampDepth(src: string): string {
  if (!reTooDeep.test(src)) return src
  const out: string[] = []
  scan(src, (l, _at, _blank, inside) => {
    if (inside) out.push(l)
    else {
      const indent = /^[ \t]*/.exec(l)![0].length
      let line = indent > MAX_INDENT ? l.slice(indent - MAX_INDENT) : l
      const quotes = /^(?:[ \t]{0,3}>)+/.exec(line)
      if (quotes) {
        const marks = quotes[0].split('>').length - 1
        if (marks > MAX_QUOTES) line = '>'.repeat(MAX_QUOTES) + line.slice(quotes[0].length)
      }
      out.push(line)
    }
  })
  return out.join('\n')
}

// lexAll reads a whole (short) text at once: space pages, the Copilot's
// answers (with maths).
export function lexAll(text: string, math = false): { doc: DocState; tokens: Token[] } {
  const { doc, slices } = prepare(text)
  return { doc, tokens: slices.flatMap((s) => lexSlice(doc, s, math)) }
}

// number walks tokens in document order: footnote references get their
// numbers, definitions are kept on the document, headings get ids.
function number(doc: DocState, tokens: Token[]) {
  for (const t of tokens) {
    if (t.type === 'footnoteRef') {
      const r = t as FootnoteRef
      let f = doc.footnotes.get(r.name)
      if (!f) doc.footnotes.set(r.name, (f = { n: 0, tokens: null, refs: 0 }))
      // By its first mention, wherever the note itself stands.
      if (!f.n) f.n = doc.noted = (doc.noted ?? 0) + 1
      r.n = f.n
      r.first = f.refs++ === 0
    } else if (t.type === 'footnote') {
      const d = t as FootnoteDef
      const f = doc.footnotes.get(d.name)
      if (f) f.tokens ??= d.tokens
      else doc.footnotes.set(d.name, { n: 0, tokens: d.tokens, refs: 0 })
    } else if (t.type === 'heading') {
      ;(t as Tokens.Heading & { id?: string }).id = slug(doc, plainText((t as Tokens.Heading).tokens))
    }
    for (const kids of childLists(t)) number(doc, kids)
  }
}

// childLists are the token lists inside a token (its inline tokens, a
// list's items, a table's cells).
export function childLists(t: Token): Token[][] {
  const out: Token[][] = []
  const g = t as Tokens.Generic
  if (Array.isArray(g.tokens)) out.push(g.tokens)
  if (t.type === 'list') for (const it of (t as Tokens.List).items) out.push([it])
  if (t.type === 'table') {
    const tb = t as Tokens.Table
    for (const c of tb.header) out.push(c.tokens)
    for (const r of tb.rows) for (const c of r) out.push(c.tokens)
  }
  return out
}

// plainText is the words of inline tokens, for a heading's id.
export function plainText(tokens: Token[] | undefined): string {
  let s = ''
  for (const t of tokens ?? []) {
    const g = t as Tokens.Generic
    if (Array.isArray(g.tokens)) s += plainText(g.tokens)
    else if (t.type === 'codespan') s += g.text
    else if (t.type !== 'html' && typeof g.text === 'string') s += decodeEntities(g.text)
  }
  return s
}

// slug makes a heading's id as GitHub does (lower case, punctuation out,
// spaces to hyphens), unique within the document.
function slug(doc: DocState, text: string): string {
  const base = text.toLowerCase().trim().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s/g, '-').slice(0, 100)
  const seen = doc.slugs.get(base) ?? 0
  doc.slugs.set(base, seen + 1)
  return seen ? `${base}-${seen}` : base
}
