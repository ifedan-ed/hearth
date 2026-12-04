// @mentions in a comment box, shared by Deck's cards and Spaces' pages:
// finding the "@name" being typed, the list of people to pick from under
// the box, and drawing a comment with its mentions marked (as text, never
// as HTML).
import { Fragment, type ReactNode } from 'react'
import { Avatar } from './ui'
import './mentions.css'

// mentionAt finds the "@name" being typed just before the caret.
export function mentionAt(text: string, caret: number): { start: number; q: string } | null {
  const m = /(?:^|\s)@([A-Za-z0-9._-]*)$/.exec(text.slice(0, caret))
  return m ? { start: caret - m[1].length - 1, q: m[1].toLowerCase() } : null
}

export type MentionPerson = { id: number; name: string; username?: string }

// MentionList lists people under the box (inside a .mention-wrap); a
// press picks one without taking the focus from the box.
export function MentionList<P extends MentionPerson>({ people, onPick }: { people: P[]; onPick: (p: P) => void }) {
  return (
    <ul className="mention-list" role="listbox" aria-label="Mention">
      {people.map((p) => (
        <li key={p.id} role="option" aria-selected={false} onMouseDown={(e) => { e.preventDefault(); onPick(p) }}>
          <Avatar name={p.name} size={22} />{p.name}
        </li>
      ))}
    </ul>
  )
}

// withMentions draws a text with each @username of names (lowercased user
// name to the name shown) marked.
export function withMentions(text: string, names: Map<string, string>): ReactNode[] {
  return text.split(/(@[A-Za-z0-9._-]+)/g).map((part, i) => {
    const who = part.startsWith('@') ? names.get(part.slice(1).toLowerCase()) : undefined
    return who ? <span key={i} className="mention" title={part}>@{who}</span> : <Fragment key={i}>{part}</Fragment>
  })
}
