// citeproc-js's HTML turned into runs of formatted text and paragraphs:
// what the Office editor writes into a citation's field (Hearth Office's
// AddinFieldData.Paragraphs) and what Notes and Spaces draw. citeproc's HTML
// is small and known: <i>, <b>, <sup>, <sub>, spans for small capitals,
// upright text, underline and no decoration, the bibliography's
// csl-entry divs with csl-left-margin and csl-right-inline, and a few
// entities. It is read by a small tokenizer, not an HTML parser:
// DOMParser.parseFromString is a Trusted Types sink, and Hearth's page
// policy allows no HTML from strings.

export type Run = { Text: string; Bold?: boolean; Italic?: boolean; SmallCaps?: boolean; Underline?: boolean; VertAlign?: 'superscript' | 'subscript' }
export type Para = { Runs: Run[]; IndLeft?: number; IndFirstLine?: number }

type Style = { b: boolean; i: boolean; sc: boolean; u: boolean; va: '' | 'superscript' | 'subscript' }

const ENTITIES: Record<string, string> = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' }

/** decode turns HTML entities into characters. */
export function decode(s: string): string {
  return s.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (m, e: string) => {
    if (e[0] === '#') {
      const n = e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10)
      return Number.isFinite(n) ? String.fromCodePoint(n) : m
    }
    return ENTITIES[e.toLowerCase()] ?? m
  })
}

/** Bibliography layout from citeproc's parameters. */
export type Layout = { hanging?: boolean; secondFieldAlign?: boolean; maxOffset?: number }

/**
 * htmlRuns reads citeproc's HTML: each csl-entry div is a paragraph (a
 * citation, which has none, is one paragraph). With a hanging indent the
 * paragraphs get one of half an inch; with second-field-align (numbered
 * bibliographies) the number is followed by a space and the paragraph
 * hangs by the widest number (maxOffset characters, 120 twips each, as
 * Zotero's own Word plugin sets it).
 */
export function htmlRuns(html: string, layout: Layout = {}): { plain: string; paragraphs: Para[] } {
  const paragraphs: Para[] = []
  let cur: Para | null = null
  const stack: { tag: string; style: Style }[] = []
  let style: Style = { b: false, i: false, sc: false, u: false, va: '' }
  let entryDepth = -1
  const start = () => {
    cur = { Runs: [] }
    if (layout.secondFieldAlign && layout.maxOffset) {
      cur.IndLeft = Math.round(layout.maxOffset * 120)
      cur.IndFirstLine = -cur.IndLeft
    } else if (layout.hanging) {
      cur.IndLeft = 720
      cur.IndFirstLine = -720
    }
    paragraphs.push(cur)
  }
  const add = (text: string) => {
    if (!text) return
    if (!cur) start()
    const runs = cur!.Runs
    const r: Run = { Text: text }
    if (style.b) r.Bold = true
    if (style.i) r.Italic = true
    if (style.sc) r.SmallCaps = true
    if (style.u) r.Underline = true
    if (style.va) r.VertAlign = style.va
    const last = runs[runs.length - 1]
    if (last && same(last, r)) last.Text += text
    else runs.push(r)
  }
  const re = /<(\/?)([a-z0-9]+)([^>]*)>|([^<]+)/gi
  let m: RegExpExecArray | null
  while ((m = re.exec(html))) {
    if (m[4] !== undefined) {
      // Whitespace between bibliography divs is layout, not text.
      const t = decode(m[4])
      if (cur || t.trim()) add(t.replace(/\s*\n\s*/g, cur ? ' ' : ''))
      continue
    }
    const close = m[1] === '/'
    const tag = m[2].toLowerCase()
    const attrs = m[3]
    if (tag === 'br') {
      add(' ')
      continue
    }
    if (close) {
      const top = stack.pop()
      if (top) style = top.style
      if (tag === 'div' && stack.length === entryDepth) {
        cur = null
        entryDepth = -1
      } else if (tag === 'div' && /csl-left-margin/.test(top?.tag ?? '')) {
        add(' ')
      }
      continue
    }
    stack.push({ tag: tag + attrs, style })
    style = { ...style }
    if (tag === 'div' && /csl-entry/.test(attrs)) {
      entryDepth = stack.length - 1
      start()
    }
    if (tag === 'i' || tag === 'em') style.i = true
    if (tag === 'b' || tag === 'strong') style.b = true
    if (tag === 'sup') style.va = 'superscript'
    if (tag === 'sub') style.va = 'subscript'
    if (tag === 'span') {
      const css = (/style="([^"]*)"/.exec(attrs)?.[1] ?? '').replace(/\s/g, '').toLowerCase()
      if (css.includes('font-variant:small-caps')) style.sc = true
      if (css.includes('font-style:normal')) style.i = false
      if (css.includes('font-weight:normal')) style.b = false
      if (css.includes('text-decoration:underline')) style.u = true
      if (css.includes('text-decoration:none')) style.u = false
    }
  }
  // Trim each paragraph's ends.
  for (const p of paragraphs) {
    if (p.Runs.length) {
      p.Runs[0].Text = p.Runs[0].Text.replace(/^\s+/, '')
      const last = p.Runs[p.Runs.length - 1]
      last.Text = last.Text.replace(/\s+$/, '')
      p.Runs = p.Runs.filter((r) => r.Text)
    }
  }
  const plain = paragraphs.map((p) => p.Runs.map((r) => r.Text).join('')).join('\n')
  return { plain, paragraphs: paragraphs.filter((p) => p.Runs.length) }
}

function same(a: Run, b: Run) {
  return !!a.Bold === !!b.Bold && !!a.Italic === !!b.Italic && !!a.SmallCaps === !!b.SmallCaps && !!a.Underline === !!b.Underline && a.VertAlign === b.VertAlign
}
