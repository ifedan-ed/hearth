// A message's actions: the row of buttons over a message that is pointed
// at, in focus or (on a touch screen) tapped or held. Its own chunk,
// fetched when the first message shows them: nothing of it is needed to
// draw a chat.
import type { RefObject } from 'react'
import { IconButton, toast } from '../../ui/ui'
import type { Msg } from './store'
import { warm } from './Talk'

// What React and Reply in thread open, warmed when their buttons are
// pointed at or focused (the same chunks the chat itself opens).
const loadPicker = () => import('./reacting')
const loadThread = () => import('./thread')

// copyText puts a message's words on the clipboard, as written (a phone's
// hold shows the actions rather than selecting text, so this is its Copy).
async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    toast('Copied')
  } catch {
    toast('Not copied')
  }
}

// The row's own props (MessageRow), and onQuote already made for this
// message. setActive(0) closes the row (a touch screen's) before an
// action runs. onQuote, onThread, onDraft: offered where the chat gives
// them; pinned: undefined where nothing is pinned (no Pin).
export default function Actions({ m, me, room, pinned, setActive, onMore, onQuote, onThread, onDraft }: {
  m: Msg; me: number; room: number; pinned?: boolean; setActive: (seq: number) => void; onMore: (seq: number, at: DOMRect) => void
  onQuote?: () => void; onThread?: (root: number) => void; onDraft?: RefObject<HTMLTextAreaElement | null>
}) {
  // One that did not open can only be deleted.
  const human = m.ok && m.bot !== 'copilot'
  const done = () => setActive(0)
  // The Copilot's draft of a reply, into the composer (bot.ts).
  const draft = (field: HTMLTextAreaElement | null) => {
    if (field) void import('./bot').then((b) => b.draftReply(room, m.seq, field)).catch((e: Error) => toast(e.message || 'No draft'))
  }
  return (
    <span className="talk-msg-actions" role="toolbar" aria-label="Message actions">
      {m.ok && <IconButton icon="react" label="React" className="icon-btn talk-react-btn" onPointerEnter={warm(loadPicker)} onFocus={warm(loadPicker)}
        onClick={(e) => (done(), onMore(m.seq, e.currentTarget.getBoundingClientRect()))} />}
      {onQuote && human && <IconButton icon="reply" label="Reply" className="icon-btn talk-react-btn" onClick={() => (done(), onQuote())} />}
      {onThread && human && <IconButton icon="comment" label="Reply in thread" className="icon-btn talk-react-btn"
        onPointerEnter={warm(loadThread)} onFocus={warm(loadThread)} onClick={() => (done(), onThread(m.seq))} />}
      {onDraft && m.ok && m.text && human && <IconButton icon="sparkles" label="Draft reply" className="icon-btn talk-react-btn" onClick={() => (done(), draft(onDraft.current))} />}
      {m.ok && m.text && <IconButton icon="copy" label="Copy" className="icon-btn talk-react-btn" onClick={() => (done(), void copyText(m.text))} />}
      {pinned !== undefined && m.ok && m.seq > 0 && m.kind === 1 && <IconButton icon={pinned ? 'unpin' : 'pinned'} label={pinned ? 'Unpin' : 'Pin'} className="icon-btn talk-react-btn"
        onClick={() => (done(), void import('./pins').then((p) => p.setPin(room, m.seq, !pinned)))} />}
      {/* One's own message, the Copilot's answer one's device sent included. */}
      {human && <IconButton icon="forward" label="Forward" className="icon-btn talk-react-btn"
        onClick={() => (done(), void import('./forward').then((f) => (f.forwardable(m) ? f.openForward(m, room, m.sender === me) : toast('This message cannot be forwarded'))))} />}
      {/* Pressed by a finger, the row goes; from the keyboard the focus comes back to it. */}
      {m.seq > 0 && <IconButton icon="trash" label="Delete" className="icon-btn talk-react-btn" onClick={(e) => (done(), e.detail && e.currentTarget.blur(), void import('./deleting').then((d) => d.askDelete(room, m)))} />}
    </span>
  )
}
