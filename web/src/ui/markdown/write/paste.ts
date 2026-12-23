// Formatted text from the clipboard as Markdown (docs/talk-markdown.md,
// "Pasting"), for every plain field Markdown is written in (format.tsx,
// attach). A browser's copy is HTML; the field is plain text, so
// what was bold, a list, a link or a table is written with Markdown's
// marks and the rest of the HTML is left behind.
//
// The HTML is read on the device only (an Encrypted chat's text never
// goes to the server), into an inert fragment by DOMPurify, as Notes and
// Mail read a paste: nothing in it runs or loads. Its own chunk, fetched
// by the first paste that holds HTML.
import DOMPurify from 'dompurify'

// Out is the converter's state: whether any mark was written (if none,
// the clipboard's own plain text is the better paste).
type Out = { marked: boolean }

// A block of the result. loose: set apart from its neighbours by a
// blank line (a paragraph, a list, a quote); otherwise a line among
// lines.
type Block = { text: string; loose: boolean }

const BLOCKS = new Set(['P', 'DIV', 'SECTION', 'ARTICLE', 'HEADER', 'FOOTER', 'MAIN', 'ASIDE', 'NAV', 'FIGURE', 'FIGCAPTION', 'H1', 'H2', 'H3', 'H4', 'H5', 'H6', 'BLOCKQUOTE', 'PRE', 'UL', 'OL', 'LI', 'TABLE', 'HR', 'DL', 'DT', 'DD', 'ADDRESS'])

// esc keeps characters that would be read as marks as the characters
// they are: a backslash before punctuation (before a letter it is one
// already: "C:\temp"), a backtick, a star, and an underscore at a
// word's edge (inside a word it is never a mark).
const esc = (s: string) => s.replace(/\\(?=[!-/:-@[-`{-~]|$)|[`*]|(^|[^A-Za-z0-9])_|_(?![A-Za-z0-9])/g, (m, lead?: string) => (m.length > 1 ? lead + '\\_' : '\\' + m))

// escLine: a line of words that begins like a block (a heading, a
// quote, a bullet, a number) keeps its first character as a character.
const escLine = (s: string) => s.replace(/^(\s*)(#{1,6}\s|>|[-+]\s)/gm, '$1\\$2').replace(/^(\s*\d{1,9})([.)]\s)/gm, '$1\\$2')

// How an element's own style changes its words: editors write bold and
// italic as styles on spans, and Google Docs wraps a whole copy in a
// <b> that is not bold.
function styleOf(el: HTMLElement) {
  const w = el.style.fontWeight
  const tag = el.tagName
  const light = w === 'normal' || (w !== '' && Number(w) < 600)
  return {
    bold: !light && (tag === 'B' || tag === 'STRONG' || w === 'bold' || Number(w) >= 600),
    italic: tag === 'I' || tag === 'EM' || el.style.fontStyle === 'italic',
    strike: tag === 'S' || tag === 'DEL' || tag === 'STRIKE' || el.style.textDecoration.includes('line-through') || el.style.textDecorationLine.includes('line-through'),
  }
}

// around puts a mark around words, their outer spaces left outside it.
function around(s: string, mark: string, o: Out): string {
  const core = s.trim()
  if (!core) return s
  o.marked = true
  const lead = s.length - s.trimStart().length
  return s.slice(0, lead) + mark + core + mark + s.slice(lead + core.length)
}

// inline is one node's words within a line.
function inline(n: Node, o: Out): string {
  if (n.nodeType === 3) return esc((n.nodeValue ?? '').replace(/\s+/g, ' '))
  if (n.nodeType !== 1) return ''
  const el = n as HTMLElement
  const tag = el.tagName
  if (tag === 'BR') return '\n'
  if (tag === 'CODE' || tag === 'KBD' || tag === 'SAMP' || tag === 'TT') {
    const code = el.textContent ?? ''
    if (!code.trim()) return code
    o.marked = true
    // Code holding a backtick is fenced by two.
    return code.includes('`') ? '`` ' + code + ' ``' : '`' + code + '`'
  }
  let s = inlines(el, o)
  if (tag === 'A') {
    const href = el.getAttribute('href')?.trim() ?? ''
    if (!/^(https?:\/\/|mailto:)\S+$/i.test(href) || !s.trim()) return s
    // An address shown as itself is a link already once typed.
    if (el.textContent?.trim() === href || 'mailto:' + el.textContent?.trim() === href) return el.textContent ?? ''
    o.marked = true
    return `[${s.trim()}](${href})`
  }
  const st = styleOf(el)
  if (st.strike) s = around(s, '~~', o)
  if (st.italic) s = around(s, '*', o)
  if (st.bold) s = around(s, '**', o)
  return s
}

const inlines = (el: Node, o: Out) => [...el.childNodes].map((c) => inline(c, o)).join('')

// tidyLines: no spaces around a line's ends, as a browser shows it.
const tidyLines = (s: string) => s.split('\n').map((l) => l.trim()).join('\n').trim()

// indent hangs the lines after the first under the first's own text.
const indent = (s: string, first: string) => first + s.replace(/\n/g, '\n' + ' '.repeat(first.length))

// blocks reads an element's children into blocks: runs of inline nodes
// become lines, block elements their Markdown.
function blocks(parent: Node, o: Out): Block[] {
  const out: Block[] = []
  let run = ''
  const flush = () => {
    const t = tidyLines(run)
    if (t) out.push({ text: escLine(t), loose: false })
    run = ''
  }
  for (const c of parent.childNodes) {
    const el = c as HTMLElement
    const tag = c.nodeType === 1 ? el.tagName : ''
    if (!BLOCKS.has(tag)) {
      run += inline(c, o)
      continue
    }
    flush()
    // What is written with a block's mark stands apart.
    const mark = (text: string) => {
      if (!text) return
      o.marked = true
      out.push({ text, loose: true })
    }
    if (/^H[1-6]$/.test(tag)) mark('#'.repeat(Number(tag[1])) + ' ' + tidyLines(inlines(el, o)).replace(/\n+/g, ' '))
    else if (tag === 'HR') mark('---')
    else if (tag === 'PRE') mark('```\n' + (el.textContent ?? '').replace(/\n$/, '') + '\n```')
    else if (tag === 'BLOCKQUOTE') mark(join(blocks(el, o)).replace(/^/gm, '> '))
    else if (tag === 'UL' || tag === 'OL') {
      const items = [...el.children].filter((li) => li.tagName === 'LI').map((li, i) => indent(blocks(li, o).map((b) => b.text).join('\n'), tag === 'OL' ? `${i + 1}. ` : '- '))
      mark(items.join('\n'))
    } else if (tag === 'TABLE') mark(table(el as HTMLTableElement, o))
    else {
      // A paragraph stands apart; any other box (a line of an editor's
      // copy, a wrapper) is its children as they are.
      const inner = blocks(el, o)
      if (tag === 'P') inner.forEach((b) => (b.loose = true))
      out.push(...inner)
    }
  }
  flush()
  return out
}

// join puts blocks together: a blank line around a loose one, a line
// break between lines.
function join(bs: Block[]): string {
  let s = ''
  bs.forEach((b, i) => {
    if (i) s += b.loose || bs[i - 1].loose ? '\n\n' : '\n'
    s += b.text
  })
  return s
}

// table writes rows of cells as GitHub's tables: the first row is the
// head, cells on one line each.
function table(t: HTMLTableElement, o: Out): string {
  const rows = [...t.rows].map((r) => [...r.cells].map((c) => tidyLines(inlines(c, o)).replace(/\n+/g, ' ').replace(/\|/g, '\\|')))
  const width = Math.max(0, ...rows.map((r) => r.length))
  if (!width) return ''
  const line = (cells: string[]) => '| ' + Array.from({ length: width }, (_, i) => cells[i] ?? '').join(' | ') + ' |'
  return [line(rows[0]), line(Array(width).fill('---')), ...rows.slice(1).map(line)].join('\n')
}

// fromHtml is the clipboard's HTML as Markdown, or null when it holds
// no formatting worth a mark (then its plain text is pasted as it is).
export function fromHtml(html: string): string | null {
  const frag = DOMPurify.sanitize(html, { RETURN_DOM_FRAGMENT: true, FORBID_TAGS: ['img', 'style', 'script', 'svg', 'math', 'iframe', 'form', 'title', 'head'] })
  if (!frag) return null
  const o: Out = { marked: false }
  const md = join(blocks(frag, o))
  return o.marked && md ? md : null
}
