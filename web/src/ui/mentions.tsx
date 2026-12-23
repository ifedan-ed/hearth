// @mentions in a comment (ui/comments): finding the "@name" being typed,
// the list of people to pick from under the box, and the names in a
// finished text.
import { Avatar } from './ui'
import './mentions.css'

// mentionAt finds the "@name" being typed just before the caret, inside
// Markdown's marks too ("**@be").
export function mentionAt(text: string, caret: number): { start: number; q: string } | null {
  const m = /(?:^|[^A-Za-z0-9./@-])@([A-Za-z0-9._-]*)$/.exec(text.slice(0, caret))
  return m ? { start: caret - m[1].length - 1, q: m[1].toLowerCase() } : null
}

export const optionId = (list: string, i: number) => `${list}-${i}`

export type MentionPerson = { id: number; name: string; username?: string }

// MentionList lists people under the box (inside a .mention-wrap); a
// press picks one without taking the focus from the box. at is the one
// the box's arrow keys stand on, named to the box by its id (optionId).
export function MentionList<P extends MentionPerson>({ id, people, at, onPick }: { id: string; people: P[]; at: number; onPick: (p: P) => void }) {
  return (
    <ul className="mention-list" role="listbox" aria-label="Mention" id={id}>
      {people.map((p, i) => (
        <li key={p.id} id={optionId(id, i)} role="option" aria-selected={i === at} onMouseDown={(e) => { e.preventDefault(); onPick(p) }}>
          <Avatar name={p.name} size={22} />{p.name}
        </li>
      ))}
    </ul>
  )
}

// MENTION is an "@name" in a finished text: not inside a mail or web
// address, and without the stop after it. internal/deck reads the same.
export const MENTION = /(?<![A-Za-z0-9./@-])@([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9_-])?)/g

// namedIn are the picked people (user name to id) still named in a text,
// a name before an underscore mark too ("_@bea_").
export function namedIn(text: string, picked: Map<string, number>): number[] {
  const names = [...text.matchAll(MENTION)].map((m) => m[1].toLowerCase())
  return [...picked].filter(([name]) => names.some((n) => n.startsWith(name) && /^_*$/.test(n.slice(name.length)))).map(([, id]) => id)
}
