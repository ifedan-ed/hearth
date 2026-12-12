// Forward: a message sent on to another chat, marked with whose it was
// (docs/talk-format.md, "Forwarded"), as the apps do. What travels by
// reference goes again (words, a GIF, a pack's sticker, a card, a link's
// preview without its picture); a file sealed into this chat is not
// offered (an attachment belongs to its room). Its own chunk, fetched
// when Forward is first chosen.
import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { api } from '../../api/client'
import { Dialog, toast } from '../../ui/ui'
import { send, useTalk, type Msg } from './store'
import { roomName } from './Talk'
import './forward.css'

// forwardable: nothing of it is sealed into this room alone.
export const forwardable = (m: Msg) =>
  m.ok && m.seq > 0 && !m.poll && !m.notice && !(m.rich && (m.rich.file || m.rich.voice || (m.rich.pic && typeof m.rich.sticker !== 'object')))

// The account's own name, asked once (one's own message forwarded is
// marked with it).
let mine: Promise<string> | null = null
const myName = () => (mine ??= api<{ user: { displayName?: string; username: string } }>('GET', '/auth/me')
  .then((b) => b.user.displayName || b.user.username).catch(() => ((mine = null), '')))

// openForward shows the chats to send the message to.
export function openForward(m: Msg, room: number, writer: string, mineMsg: boolean) {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const close = () => {
    root.unmount()
    host.remove()
  }
  root.render(<Forward m={m} room={room} writer={writer} mineMsg={mineMsg} close={close} />)
}

function Forward({ m, writer, mineMsg, close }: { m: Msg; room: number; writer: string; mineMsg: boolean; close: () => void }) {
  const { rooms } = useTalk()
  const [busy, setBusy] = useState(false)
  const go = async (to: number) => {
    setBusy(true)
    // writer is the row's name: "you" on one's own message, asked for.
    const from = m.fwd || (mineMsg ? await myName() : writer)
    const rich = m.rich ? { ...m.rich, ...(m.rich.preview ? { preview: { ...m.rich.preview, pic: undefined } } : {}) } : {}
    await send(to, m.text, { ...rich, ...(from ? { fwd: { from } } : {}) })
    toast('Forwarded')
    close()
  }
  return (
    <Dialog open title="Forward to" onClose={close}>
      <ul className="talk-forward-list" aria-label="Chats">
        {rooms.map((r) => (
          <li key={r.id}><button type="button" className="talk-forward-row" disabled={busy} onClick={() => void go(r.id)}>{roomName(r)}</button></li>
        ))}
      </ul>
    </Dialog>
  )
}
