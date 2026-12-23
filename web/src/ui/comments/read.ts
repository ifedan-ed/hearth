// Reading a comment's Markdown (docs/spaces.md, "Comments"): the one
// reader Hearth has (marked's lexer, through ui/markdown), set up so that
// a comment written before comments had Markdown, or by someone who does
// not know of it, still reads as it was typed:
//
// - a line break typed is a line break drawn;
// - raw HTML, tables, link definitions and code by indenting are not read:
//   their characters are words. A picture is a link to it;
// - "# words" is a line in bold, never a heading; "# 3" is a number;
// - a star inside a word or a sum (2*3*4) is a star, and one tilde a
//   tilde ("~5 km");
// - a numbered line keeps its number, also when the numbers skip; from
//   three digits on ("2024. A good year") it is words;
// - a quote or a list ends with its last marked line: an answer typed
//   straight under a quote is not part of the quote;
// - "\\server\share" keeps both its backslashes, and a fence is made of
//   backticks only (a row of tildes is a divider).
//
// The people named with @ become tokens of their own ("mention"), outside
// code only.
import { Lexer, Marked, Tokenizer, type Token, type Tokens } from 'marked'
import { clampDepth } from '../markdown'
import { MENTION } from '../mentions'

// base holds the reader's own rules, for those narrowed below.
const base = Tokenizer.prototype
// none switches one of them off: the text goes on to the others.
const none = () => undefined
const reWord = /[A-Za-z0-9]/
const reBullet = /^(?:[-*+]|\d{1,9}[.)])(?:\s|$)/

const reader = new Marked({ gfm: true, breaks: true })
reader.use({
  tokenizer: {
    html: none, tag: none, table: none, lheading: none, def: none, code: none,
    fences: (src) => (/^ {0,3}~/.test(src) ? undefined : false),
    heading: (src) => (/^ {0,3}#{1,6}(?:\s*(?:\n|$)|\s+\d)/.test(src) ? undefined : false),
    del: (src) => (src.startsWith('~~') ? false : undefined),
    escape: (src) => (/^\\\\[A-Za-z0-9]/.test(src) ? { type: 'escape', raw: '\\\\', text: '\\\\' } : false),
    blockquote(src) {
      const own = /^(?: {0,3}>[^\n]*(?:\n|$))+/.exec(src)
      return own ? base.blockquote.call(this, own[0]) : false
    },
    list(src) {
      if (!/^ {0,3}[-*+\d]/.test(src)) return
      // Three digits, or a text that is nothing but the mark.
      if (/^ {0,3}(?:\d{3,}[.)]|(?:[-*+]|\d+[.)])\s*$)/.test(src)) return
      const rows = src.split('\n')
      const end = rows.findIndex((l, i) => i > 0 && /^\S/.test(l) && !reBullet.test(l))
      return base.list.call(this, end < 0 ? src : rows.slice(0, end).join('\n'))
    },
    emStrong(src, masked, prev = '') {
      if (src[0] !== '*' || src[1] === '*') return false
      if (reWord.test(prev)) return
      const t = base.emStrong.call(this, src, masked, prev)
      return t?.type === 'em' && reWord.test(src[t.raw.length] ?? '') ? undefined : t
    },
  },
})

const words = (text: string): Token => ({ type: 'text', raw: text, text })

// readComment reads one comment. A text the reader cannot read (built to
// exhaust it) is drawn as it was typed.
export function readComment(text: string): Token[] {
  try {
    return tidy(new Lexer(reader.defaults).lex(clampDepth(text)))
  } catch {
    return [{ type: 'paragraph', raw: text, text, tokens: [words(text)] } as Tokens.Paragraph]
  }
}

// tidy makes the changes the rules above leave to do, all the way down:
// headings into bold lines, pictures into links, a task's box into its
// character, a list's own numbers, and the people named.
function tidy(tokens: Token[]): Token[] {
  return tokens.flatMap((t): Token[] => {
    const g = t as Tokens.Generic
    if (t.type === 'heading') return [{ type: 'paragraph', raw: t.raw, text: t.text, tokens: [{ type: 'strong', raw: t.raw, text: t.text, tokens: tidy(g.tokens ?? []) }] } as Tokens.Paragraph]
    if (t.type === 'checkbox') return [words(g.checked ? '☑\ufe0e ' : '☐ ')]
    if (t.type === 'image') return [{ ...g, type: 'link', tokens: [words(g.text || g.href)] } as Token]
    if (t.type === 'text' && !g.tokens) return named(g.text)
    // A comment has no parts to link to.
    if (t.type === 'link' && g.href.trim().startsWith('#')) g.href = ''
    if (t.type === 'list') {
      const l = t as Tokens.List
      for (const it of l.items) {
        it.task = false
        it.tokens = tidy(it.tokens)
      }
      if (l.ordered) number(l)
    }
    if (g.tokens) g.tokens = tidy(g.tokens)
    return [t]
  })
}

// number keeps the numbers as typed where they are not one after the
// other ("1. yes, 3. no"); all the same ("1. 1. 1.") is Markdown's way of
// asking for them to be counted.
function number(l: Tokens.List) {
  const typed = l.items.map((it) => Number(/\d+/.exec(it.raw)?.[0]))
  if (typed.every((n, i) => n === typed[0] + i) || typed.every((n) => n === typed[0])) return
  l.items.forEach((it, i) => Object.assign(it, { value: typed[i] }))
}

// named parts a run of words at each "@name".
function named(text: string): Token[] {
  const out: Token[] = []
  let at = 0
  for (const m of text.matchAll(MENTION)) {
    if (m.index > at) out.push(words(text.slice(at, m.index)))
    out.push({ type: 'mention', raw: m[0] } as Tokens.Generic)
    at = m.index + m[0].length
  }
  if (at < text.length || !out.length) out.push(words(text.slice(at)))
  return out
}
