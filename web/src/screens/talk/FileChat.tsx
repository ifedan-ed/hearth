// A file's own chat, inside its details (Files' details pane, and the
// Office editor's Chat button, which opens the same pane): the file's
// Talk room, made by the first who opens it and joined by anyone who can
// read the file (internal/talk files.go), left again when they no longer
// can (internal/talk/fileaccess). Sealed like every chat and
// listed in Talk. This section's chunk is fetched when it is opened; it
// brings Talk's screen code (the room) with it, nothing before.
import { useEffect, useState } from 'react'
import { api } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import type { DetailSectionProps } from '../../shell/modules'
import { ErrorText, Loading } from '../../ui/ui'
import { RoomPane } from './Talk'
import { open, refresh, useTalk, wire } from './store'

export function FileChat({ item }: DetailSectionProps) {
  const boot = currentBoot()
  const me = boot?.user?.id ?? 0
  const st = useTalk()
  const [id, setId] = useState<number | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    wire()
    void (async () => {
      try {
        await open(me)
        const r = await api<{ id: number }>('POST', `/talk/files/${item.id}/room`)
        await refresh()
        if (live) setId(r.id)
      } catch (e) {
        if (live) setError(e)
      }
    })()
    return () => {
      live = false
    }
  }, [item.id, me])
  const room = id ? st.rooms.find((r) => r.id === id) : undefined
  // Shown once, then gone from the list: the person was taken out because
  // they no longer read the file (internal/talk/fileaccess).
  const [shown, setShown] = useState(false)
  useEffect(() => {
    if (room) setShown(true)
  }, [room])
  if (error) return <ErrorText error={error} />
  if (!room && shown) return <p className="muted">No longer shared with you</p>
  if (!room) return <Loading />
  return (
    <div className="talk talk-file-chat">
      <RoomPane room={room} me={me} copilot={!!boot?.copilot && boot.user?.kind !== 'guest'} embedded />
    </div>
  )
}
