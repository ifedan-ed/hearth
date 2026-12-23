// A comment's text, drawn (read.ts has the rules): under Spaces' pages,
// on a card in Deck and on a file in Files. The drawing is ui/markdown's,
// the one gate between what someone wrote and the page: elements from an
// allow-list, never a string of HTML, and nothing loaded from elsewhere.
import { useMemo } from 'react'
import { blocks, type DocState, type MarkdownOptions } from '../markdown'
import { readComment } from './read'
import './comments.css'

// A comment has no footnotes, definitions or heading ids: one empty
// document serves them all.
const doc: DocState = { links: Object.create(null), footnoteNames: new Set(), footnotes: new Map(), slugs: new Map() }

// people are those the comment mentions: their @username is shown as
// their name, marked. Anyone else's stays as typed.
export function CommentText({ text, people = [] }: { text: string; people?: { username: string; name: string }[] }) {
  const tokens = useMemo(() => readComment(text), [text])
  const o: MarkdownOptions = {
    mention: (raw, key) => {
      const who = people.find((p) => p.username.toLowerCase() === raw.slice(1).toLowerCase())
      return who ? <span key={key} className="mention" title={raw}>@{who.name}</span> : null
    },
  }
  return <div className="md comment-text">{blocks(tokens, { o, doc, depth: 0 }, 'c')}</div>
}
