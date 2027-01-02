// A message's text (docs/talk-markdown.md has every rule). What was
// typed is what is stored; here it is drawn.
//
// Most messages are plain words: they are drawn at once, their line
// breaks kept and their addresses made links. A message that
// holds a Markdown mark (hasMarks) is drawn by the Markdown renderer
// (md/MessageMarkdown.tsx, a chunk of its own with the reader), fetched by the
// first such message; until it is in, the message shows as typed.
// Neither way makes markup from what a sender wrote: text becomes React
// elements only, and a link is only ever http, https or mailto.
import { Fragment, memo, useEffect, useState, type ComponentType, type ReactNode } from 'react'

// LINK is a bare address in running text: the web (http, https, www.)
// or a whole mailto: link. Brackets belong to it only in pairs
// (".../Rust_(language)" is whole; the ")" of a sentence's own brackets
// ends it), and the stop, comma or mark after it does not. One source
// for both ways of drawing: md/lex.ts reads the same rule (without the
// word's start) at a place in the text.
export const LINK = /\b(?:https?:\/\/|mailto:|www\.)(?:[^\s<>()]|\([^\s<>()]*\))*(?:[^\s<>().,;:!?'"*_~`]|\([^\s<>()]*\))/gi

// hrefOf is where a bare address goes: itself, or https for "www.".
export const hrefOf = (t: string) => (/^w/i.test(t) ? 'https://' + t : t)

function links(s: string, key: string): ReactNode[] {
  const out: ReactNode[] = []
  let at = 0
  for (const m of s.matchAll(LINK)) {
    const href = hrefOf(m[0])
    if (m.index > at) out.push(s.slice(at, m.index))
    // A mailto: link (the one kind that starts with "m") opens Hearth's
    // composer (lib/mailtoLinks.ts), in this tab.
    out.push(<a key={key + m.index} href={href} target={/^m/i.test(href) ? undefined : '_blank'} rel="noopener noreferrer">{m[0]}</a>)
    at = m.index + m[0].length
  }
  if (at < s.length) out.push(s.slice(at))
  return out
}

// hasMarks: the text may hold Markdown, so the renderer reads it. Any
// sign that can start a mark counts (emphasis, code, a table's bar, an
// escape, a link's "](", an <address>, a character reference, and at a
// line's start a list, a quote, a heading, a rule or four spaces of
// code); words without them are drawn the same by both ways, so a wrong
// yes only costs the fetch.
// None of it runs on past a line or over the next "<": a long message of
// nothing but those would be read over and over from each of them.
const MARKS = /[*_~`|\\]|\]\(|<[^\s<>]+>|&[#\w]+;|^([ \t]*([-+>]|#+\s|\d+[.)]\s)|\t| {4})/m
export const hasMarks = (t: string) => MARKS.test(t)

// useLoaded fetches a chunk when need is first true and it is not in
// yet, and draws the caller again when it is. A chunk that cannot be
// fetched leaves things as they were (the page's own check for a new
// release loads it again: lib/stale.ts). It says whether it is still
// waiting: not once the fetch failed.
export function useLoaded(need: boolean, load: () => Promise<unknown>) {
  const [failed, settled] = useState<boolean>()
  useEffect(() => {
    if (need) void load().then(() => settled(false), () => settled(true))
  }, [need, load])
  return need && !failed
}

// once fetches a chunk one time for all who ask; after a failure, again
// for the next.
export function once<T>(load: () => Promise<T>) {
  let going: Promise<T> | null = null
  return () => (going ??= load().catch((e) => {
    going = null
    throw e
  }))
}

// The renderer's chunk, held as a plain component once in (a lazy one
// would wait again at every new row), and the plain version of a text
// (md/plain.ts: a message without its marks, for a list's line, a quote,
// a pin, finding words), a small chunk of its own that comes with the
// renderer or with the first text with marks shown as one line.
let rich: ComponentType<{ text: string }> | null = null
let strip: ((t: string) => string) | null = null
const loadPlain = once(() => import('./md/plain').then((m) => (strip = m.default)))
const loadRich = once(() => Promise.all([import('./md/MessageMarkdown'), loadPlain()]).then(([m]) => (rich = m.default)))

// useMarkdown fetches the renderer when need is first true, and says
// whether it is still on its way.
export const useMarkdown = (need: boolean) => useLoaded(need && !rich, loadRich)

// plainText is a text's plain version once its chunk is in; until then,
// the text as typed.
export const plainText = (t: string) => (strip ? strip(t) : t)

// usePlainText is the plain version of a text on the screen, fetching
// the chunk when the text has marks.
export function usePlainText(t: string): string {
  useLoaded(!strip && hasMarks(t), loadPlain)
  return plainText(t)
}

// MessageText draws one message's text: through the renderer when it
// has marks, otherwise (and until the renderer is in) as typed.
export const MessageText = memo(function MessageText({ text }: { text: string }) {
  const marks = hasMarks(text)
  useMarkdown(marks)
  const R = rich
  return marks && R ? <R text={text} /> : text.split('\n').map((line, j) => <Fragment key={j}>{j > 0 && <br />}{links(line, j + '.')}</Fragment>)
})
