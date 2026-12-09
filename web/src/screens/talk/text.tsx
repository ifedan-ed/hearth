// A message's text as people write it in chat: line breaks kept, links
// made clickable, and the few Markdown shortcuts chat apps take
// (**bold**, *italic* or _italic_, ~~struck~~, `code`, ``` blocks ```).
// Deliberately not the full Markdown renderer: no pictures or raw HTML from
// someone else's message (a picture would load from wherever its sender
// chose), and a page of fifty messages draws in well under a frame.
import { Fragment, memo, type ReactNode } from 'react'

// A link is http, https or mailto: at a word's start, up to white space
// or an angle bracket. Brackets belong to it only in pairs
// (".../Rust_(language)" is whole; the ")" of a sentence's own brackets
// ends it), and the stop, comma or shortcut's mark after it does not.
const LINK = /\b(?:https?:\/\/|mailto:)(?:[^\s<>()]|\([^\s<>()]*\))*(?:[^\s<>().,;:!?'"*_~`]|\([^\s<>()]*\))/gi
// An underscore inside a word (snake_case) is never italic's mark.
const INLINE = /(`[^`\n]+`|\*\*[^*\n]+\*\*|~~[^~\n]+~~|\*[^*\n]+\*|(?<!\w)_[^_\n]+_(?!\w))/g

// inline draws a line: its links are found first and set aside, so no
// shortcut is ever read inside an address (one with two underscores was
// cut in pieces), then the shortcuts, then each link goes back where it
// stood (a private-use character stands for it meanwhile).
function inline(s: string, key: string): ReactNode[] {
  const held: string[] = []
  let n = 0
  // words draws text with its links. LINK matches http, https and
  // mailto: addresses only, so nothing else (a javascript: address) can
  // become a link. A mailto: link (the one kind that starts with "m")
  // opens Hearth's composer (lib/mailtoLinks.ts), in this tab.
  const words = (t: string, k: string) => t.split('\ue000').flatMap((w, i) => {
    const l = i && held[n++]
    return l ? [<a key={k + i} href={l} target={/^m/i.test(l) ? undefined : '_blank'} rel="noopener noreferrer">{l}</a>, w] : [w]
  })
  return s.replace(LINK, (l) => (held.push(l), '\ue000')).split(INLINE).map((part, i) => {
    const k = key + 'i' + i
    if (i % 2 === 0) return words(part, k)
    // An address inside code is its characters.
    if (part[0] === '`') return <code key={k}>{part.slice(1, -1).replace(/\ue000/g, () => held[n++]!)}</code>
    if (part[1] === '*') return <strong key={k}>{words(part.slice(2, -2), k)}</strong>
    if (part[0] === '~') return <s key={k}>{words(part.slice(2, -2), k)}</s>
    return <em key={k}>{words(part.slice(1, -1), k)}</em>
  })
}

// plainText is a message as one line of a list: the shortcuts' marks
// left out, lines joined.
export function plainText(t: string): string {
  return t.replace(/```\n?/g, '').replace(/(\*\*|~~|`)/g, '').replace(/(^|\s)[*_]([^*_\n]+)[*_](?=\s|$)/g, '$1$2').replace(/\s*\n\s*/g, ' ')
}

// MessageText draws one message's text.
export const MessageText = memo(function MessageText({ text }: { text: string }) {
  const blocks = text.split(/```\n?/)
  return (
    <>
      {blocks.map((b, i) =>
        i % 2 === 1 ? (
          <pre key={i}><code>{b.replace(/\n$/, '')}</code></pre>
        ) : (
          <Fragment key={i}>
            {b.split('\n').map((line, j, all) => (
              <Fragment key={j}>
                {inline(line, `${i}.${j}`)}
                {j < all.length - 1 && <br />}
              </Fragment>
            ))}
          </Fragment>
        ),
      )}
    </>
  )
})
