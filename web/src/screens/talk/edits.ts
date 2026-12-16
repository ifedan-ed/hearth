// Edits (kind 2) in Talk's chats: new words for a message, from its
// writer alone (Hearth Talk's apps offer Edit; docs/talk-format.md).
// Loaded with the first edit read (store.ts applyDeletes), so the chat's
// first use carries none of it. Each room keeps the newest edit of each
// message; an older one read later changes nothing.
import { hooks, rekeep, type Msg } from './store'

const edits = new Map<number, Map<number, [seq: number, sender: number, text: string]>>()

// edited gives msgs their edits; the same array when none changes.
function edited(id: number, msgs: Msg[]): Msg[] {
  const e = edits.get(id)
  if (!e) return msgs
  let changed = false
  const out = msgs.map((m) => {
    const x = m.seq ? e.get(m.seq) : undefined
    if (!x || x[1] !== m.sender || x[2] === m.text) return m
    changed = true
    return { ...m, text: x[2], edited: true }
  })
  return changed ? out : msgs
}
hooks.edited = edited

// applyEdits keeps a room's edits and gives the messages shown their words.
export function applyEdits(id: number, es: Array<{ seq: number; sender: number; ref: number; text?: string }>) {
  let e = edits.get(id)
  if (!e) edits.set(id, (e = new Map()))
  for (const x of es) {
    if (typeof x.text === 'string' && (e.get(x.ref)?.[0] ?? 0) < x.seq) e.set(x.ref, [x.seq, x.sender, x.text])
  }
  rekeep(id)
}
