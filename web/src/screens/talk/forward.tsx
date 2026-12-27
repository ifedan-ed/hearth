// Forward: a message sent on to another chat, marked with whose it was
// (docs/talk-format.md, "Forwarded"), as the apps do. What travels by
// reference goes again (words, a GIF, a pack's sticker, a card, a link's
// preview without its picture); a file sealed into this chat is not
// offered (an attachment belongs to its room). Its own chunk, fetched
// when Forward is first chosen.
import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { api, type Schemas } from '../../api/client'
import { Dialog, toast } from '../../ui/ui'
import { send, useTalk, type Msg, type Room } from './store'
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

// writerOf is whose the message was, as its mark names them: the first
// writer of a message forwarded again, one's own name, a server message's
// own name, the other person of a direct chat, a group member's name.
async function writerOf(m: Msg, room: number, r: Room | undefined, mineMsg: boolean): Promise<string> {
  if (m.fwd) return m.fwd
  if (mineMsg) return myName()
  if (m.sender <= 0) return m.botName || m.from || ''
  if (r?.kind === 'direct') return roomName(r)
  const d = await api<Schemas['TalkDetails']>('GET', `/talk/rooms/${room}`).catch(() => null)
  const p = d?.members.find((x) => x.user === m.sender)
  return p ? p.displayName || p.username : ''
}

// openForward shows the chats to send the message to.
export function openForward(m: Msg, room: number, mineMsg: boolean) {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const close = () => {
    root.unmount()
    host.remove()
  }
  root.render(<Forward m={m} room={room} mineMsg={mineMsg} close={close} />)
}

function Forward({ m, room, mineMsg, close }: { m: Msg; room: number; mineMsg: boolean; close: () => void }) {
  const { rooms } = useTalk()
  // To people of other servers go words, links and GIFs: a card and a pack's
  // sticker name what only this server has.
  const plain = !m.rich || !!m.rich.gif || !!m.rich.preview
  const [busy, setBusy] = useState(false)
  const go = async (to: number) => {
    setBusy(true)
    const from = await writerOf(m, room, rooms.find((r) => r.id === room), mineMsg)
    const rich = m.rich ? { ...m.rich, ...(m.rich.preview ? { preview: { ...m.rich.preview, pic: undefined } } : {}) } : {}
    await send(to, m.text, { ...rich, ...(from ? { fwd: { from } } : {}) })
    toast('Forwarded')
    close()
  }
  return (
    <Dialog open title="Forward to" onClose={close}>
      <Chats rooms={plain ? rooms : rooms.filter((r) => !r.far)} busy={busy} onPick={(r) => void go(r.id)} />
    </Dialog>
  )
}

/** The person's chats to choose one from (Forward, and sending a photo from Photos: sendto.tsx). */
export function Chats({ rooms, busy, onPick }: { rooms: Room[]; busy: boolean; onPick: (r: Room) => void }) {
  return (
    <ul className="talk-forward-list" aria-label="Chats">
      {rooms.map((r) => (
        <li key={r.id}><button type="button" className="talk-forward-row" disabled={busy} onClick={() => onPick(r)}>{roomName(r)}</button></li>
      ))}
    </ul>
  )
}
