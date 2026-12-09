// A message that holds Markdown, drawn (docs/talk-markdown.md). Its own
// chunk with the reader, fetched by the first such message (text.tsx).
// The drawing is ui/markdown's: the one gate between what someone wrote
// and the page, which makes elements from an allow-list and never hands
// the browser a string of HTML.
import { memo, useMemo, useState } from 'react'
import { blocks, type DocState, type MarkdownOptions } from '../../../ui/markdown'
import { IconButton } from '../../../ui/ui'
import { lexChat } from './lex'
import './md.css'

// Code is a fenced block: it scrolls in its own box, sideways and (a
// long one) down, with a button that copies it.
function Code({ text }: { text: string }) {
  const [done, setDone] = useState(false)
  const copy = () => {
    void navigator.clipboard?.writeText(text).then(() => {
      setDone(true)
      setTimeout(() => setDone(false), 1500)
    }, () => {})
  }
  return (
    <figure className="talk-code">
      {/* In the tab order: a box that scrolls must be reachable by keyboard. */}
      <pre tabIndex={0}><code>{text}</code></pre>
      <IconButton type="button" icon={done ? 'check' : 'copy'} label={done ? 'Copied' : 'Copy code'} className="icon-btn talk-code-copy" onClick={copy} />
    </figure>
  )
}

// What a chat asks of the renderer: "#" as an h3 (the chat's name is
// the page's h1), code with its button. No pictures (image unset), and
// no raw HTML to draw: the chat's reader (lex.ts) never reads any.
const options: MarkdownOptions = { top: 3, code: (_lang, text, key) => <Code key={key} text={text} /> }
// A message has no footnotes, definitions or heading ids: one empty
// document serves them all.
const doc: DocState = { links: Object.create(null), footnoteNames: new Set(), footnotes: new Map(), slugs: new Map() }

export default memo(function MessageMarkdown({ text }: { text: string }) {
  const tokens = useMemo(() => lexChat(text), [text])
  return <div className="talk-md">{blocks(tokens, { o: options, doc, depth: 0 }, 'm')}</div>
})
