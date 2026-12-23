// Sending files into a chat from outside Talk (Photos' Immich side): the
// person's chats to choose from, and the files sent as Upload from device
// sends them. Its own chunk, fetched when the action is chosen; it brings
// Talk's store with it, as a file's chat does (FileChat.tsx).
import { useEffect, useState } from 'react'
import { currentBoot } from '../../lib/boot'
import { Button, Dialog, ErrorText, Loading, toast } from '../../ui/ui'
import { sendDeviceFile } from './attach'
import { Chats } from './forward'
import { open, useTalk, wire, type Room } from './store'
import { roomName } from './Talk'

/** files brings the files once a chat is chosen (they may take a while to arrive). */
export default function SendTo({ files, onClose }: { files: () => Promise<File[]>; onClose: () => void }) {
  const { rooms, status } = useTalk()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    wire()
    open(currentBoot()?.user?.id ?? 0).catch(setError)
  }, [])
  const go = async (r: Room) => {
    setBusy(true)
    setError(null)
    try {
      for (const f of await files()) await sendDeviceFile(r.id, f)
      toast(`Sent to ${roomName(r)}`)
      onClose()
    } catch (e) {
      setError(e)
      setBusy(false)
    }
  }
  return (
    <Dialog open title="Send in Talk" onClose={onClose}>
      <ErrorText error={error} />
      {status === 'error' ? <p className="muted">Talk did not open</p> : status !== 'ready' ? !error && <Loading /> : rooms.length === 0 ? <p className="muted">No chats yet</p> : <Chats rooms={rooms} busy={busy} onPick={(r) => void go(r)} />}
      <div className="actions"><Button kind="ghost" onClick={onClose}>Cancel</Button></div>
    </Dialog>
  )
}
