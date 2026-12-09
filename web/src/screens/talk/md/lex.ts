// Reading a message's Markdown (docs/talk-markdown.md): CommonMark and
// GitHub's additions by the one reader the rest of Hearth uses (marked's
// lexer, through ui/markdown), set up for a chat:
//
// - a line break typed is a line break drawn;
// - raw HTML is not read at all: its characters are words;
// - bare addresses follow Talk's own rule (text.tsx, LINK), the same one
//   a message without marks is drawn by;
// - a heading is only "#" at a line's start: a line of dashes under
//   words, which people type as a divider or before a signature, is not
//   one (it is a rule from three dashes on, words below that);
// - no link definitions ("[1]: address" stays visible as typed), so no
//   reference links;
// - none of the files' additions (wiki links, citations, footnotes,
//   maths).
//
// A picture becomes a link to it (nothing a sender names is ever
// loaded by a message), and a link to "#part" is words: a message has no
// parts.
import { Lexer, Marked, type Token, type TokenizerExtension, type Tokens } from 'marked'
import { childLists, clampDepth } from '../../../ui/markdown'
import { hrefOf, LINK } from '../text'

// LINK without its "\b", at the start of what is left to read.
const reBare = new RegExp('^' + LINK.source.slice(2), 'i')

// The reader tries this where a run of words stops, which it does
// before every "http://", "https://", "www.", "mailto:" and mail
// address: no search of its own, so a long message costs nothing more.
const bare: TokenizerExtension = {
  name: 'bare', level: 'inline',
  tokenizer(src) {
    // Not inside a link's own words: a link cannot hold a link.
    if (this.lexer.state.inLink) return
    const m = reBare.exec(src)
    if (m) return { type: 'link', raw: m[0], href: hrefOf(m[0]), title: null, text: m[0], tokens: [{ type: 'text', raw: m[0], text: m[0] }] }
  },
}

// none switches one of the reader's own rules off: the text goes on to
// its other rules.
const none = () => undefined

const chat = new Marked({ gfm: true, breaks: true })
chat.use({ extensions: [bare], tokenizer: { html: none, tag: none, lheading: none, def: none, url: none } })

// lexChat reads one message. A text the reader cannot read (built to
// exhaust it) is drawn as it was typed.
export function lexChat(text: string): Token[] {
  try {
    return tidy(new Lexer(chat.defaults).lex(clampDepth(text)))
  } catch {
    return [{ type: 'paragraph', raw: text, text, tokens: [{ type: 'text', raw: text, text }] } as Tokens.Paragraph]
  }
}

// tidy turns pictures into links and takes the address from links to a
// part of the page, all the way down.
function tidy(tokens: Token[]): Token[] {
  for (const t of tokens) {
    if (t.type === 'image') {
      const words = t.text || t.href
      Object.assign(t, { type: 'link', tokens: [{ type: 'text', raw: words, text: words }] })
    } else if (t.type === 'link' && t.href.trim().startsWith('#')) t.href = ''
    childLists(t).forEach(tidy)
  }
  return tokens
}
