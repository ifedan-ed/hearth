// A message's text as people write it in chat: line breaks kept, links
// made clickable, and the few Markdown shortcuts chat apps take
// (**bold**, *italic* or _italic_, ~~struck~~, `code`, ``` blocks ```).
// Deliberately not the full Markdown renderer: no pictures or raw HTML from
// someone else's message (a picture would load from wherever its sender
// chose), and a page of fifty messages draws in well under a frame.
import { Fragment, memo, type ReactNode } from 'react'

const LINK = /\b(?:https?:\/\/|mailto:)[^\s<>()]+[^\s<>().,;:!?'"]/gi
const INLINE = /(`[^`\n]+`|\*\*[^*\n]+\*\*|~~[^~\n]+~~|\*[^*\n]+\*|_[^_\n]+_)/g

function links(s: string, key: string): ReactNode[] {
  const out: ReactNode[] = []
  let at = 0
  for (const m of s.matchAll(LINK)) {
    // LINK matches http, https and mailto: addresses only, so nothing
    // else (a javascript: address) can become a link. A mailto: link
    // opens Hearth's composer (lib/mailtoLinks.ts).
    if (m.index > at) out.push(s.slice(at, m.index))
    out.push(<a key={`${key}l${m.index}`} href={m[0]} target={/^mailto:/i.test(m[0]) ? undefined : '_blank'} rel="noopener noreferrer">{m[0]}</a>)
    at = m.index + m[0].length
  }
  if (at < s.length) out.push(s.slice(at))
  return out
}

function inline(s: string, key: string): ReactNode[] {
  const out: ReactNode[] = []
  s.split(INLINE).forEach((part, i) => {
    const k = `${key}i${i}`
    if (i % 2 === 0) out.push(...links(part, k))
    else if (part.startsWith('`')) out.push(<code key={k}>{part.slice(1, -1)}</code>)
    else if (part.startsWith('**')) out.push(<strong key={k}>{links(part.slice(2, -2), k)}</strong>)
    else if (part.startsWith('~~')) out.push(<s key={k}>{links(part.slice(2, -2), k)}</s>)
    else out.push(<em key={k}>{links(part.slice(1, -1), k)}</em>)
  })
  return out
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
