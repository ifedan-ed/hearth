// The emoji picker's host in a chat: for the composer (the emoji goes at
// the caret) or for a message (the quick row first, the person's own
// reactions shown pressed). Its own chunk with the picker, fetched when
// the emoji or a message's React button is first pointed at, focused or
// pressed: nothing of it is needed to draw a chat.
import type { RefObject } from 'react'
import Picker from '../../ui/emoji/Picker'
import { react } from './Reactions'
import type { Reaction } from './store'

// QUICK is the row of reactions offered first.
const QUICK = ['👍', '❤️', '😂', '😮', '😢', '🙏']

// insert puts text at the composer's caret (replacing a selection) and
// tells it, as typing would.
function insert(el: HTMLTextAreaElement | null, text: string) {
  if (!el) return
  el.setRangeText(text, el.selectionStart, el.selectionEnd, 'end')
  el.dispatchEvent(new Event('input', { bubbles: true }))
  el.focus()
}

export default function EmojiHost({ anchor, seq, room, me, reacts, composer, onClose }: {
  anchor: DOMRect; seq?: number; room: number; me: number; reacts?: Reaction[]; composer: RefObject<HTMLTextAreaElement | null>; onClose: () => void
}) {
  return (
    <Picker anchor={anchor} label={seq ? 'React' : 'Emoji'} onClose={onClose} quick={seq ? QUICK : undefined}
      pressed={seq ? new Set((reacts ?? []).filter((r) => r.users.includes(me)).map((r) => r.emoji)) : undefined}
      onPick={(e) => (seq ? void react(room, seq, e) : insert(composer.current, e))} />
  )
}
