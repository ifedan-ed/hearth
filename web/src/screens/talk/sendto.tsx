// Sending something into a chat from outside Talk: the person's chats to
// choose from (ChatSend), and Photos' Immich side, whose files go as
// Upload from device sends them (SendTo). Files' own Send to a chat is
// SendToChat.tsx. Its own chunk, fetched when the action is chosen; it
// brings Talk's store with it.
import { useEffect, type ReactNode } from 'react'
import { currentBoot } from '../../lib/boot'
import { Button, Dialog, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { reached } from '../files/fapi'
import { sendDeviceFile } from './attach'
import { Chats } from './forward'
import { open, useTalk, wire, type Room } from './store'
import { roomName } from './Talk'

/** ChatSend asks for a chat and has send put something into it. children: what is said above the chats; only: which of them are offered. */
export function ChatSend({ title, send, onClose, children, only }: { title: string; send: (r: Room) => Promise<void>; onClose: () => void; children?: ReactNode; only?: (r: Room) => boolean }) {
  const { rooms: all, status } = useTalk()
  const rooms = only ? all.filter(only) : all
  useEffect(() => {
    wire()
    void open(currentBoot()?.user?.id ?? 0)
  }, [])
  const go = useAction(async (r: Room) => {
    try { await send(r) } catch (e) { throw reached(e) }
    toast(`Sent to ${roomName(r)}`)
    onClose()
  })
  return (
    <Dialog open title={title} onClose={onClose}>
      {children}
      <ErrorText error={go.error} />
      {status === 'error' ? <p className="muted">Talk did not open</p> : status !== 'ready' ? <Loading />
        : rooms.length === 0 ? <p className="muted">{only ? 'No Encrypted chats yet' : 'No chats yet'}</p> : <Chats rooms={rooms} busy={go.busy} onPick={(r) => void go.run(r)} />}
      <div className="actions"><Button kind="ghost" onClick={onClose}>Cancel</Button></div>
    </Dialog>
  )
}

/** files brings the files once a chat is chosen (they may take a while to arrive). */
export default function SendTo({ files, onClose }: { files: () => Promise<File[]>; onClose: () => void }) {
  return <ChatSend title="Send in Talk" onClose={onClose} send={async (r) => { for (const f of await files()) await sendDeviceFile(r.id, f) }} />
}
