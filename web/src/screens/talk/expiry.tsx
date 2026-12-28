// How long a chat's messages stay (Chat details; internal/talk expiry.go).
// It counts for messages sent after it is set; the server takes them away.
// Its own chunk, with the details that show it.
import { api } from '../../api/client'
import { ErrorText, useAction } from '../../ui/ui'
import { after } from './after'
import { sendNotice } from './panels'
import type { Room } from './store'

// CHOICES are the times the server takes, in seconds; 0: never.
const CHOICES = [0, 3600, 28800, 86400, 604800, 2419200]

export default function Expiry({ room }: { room: Room }) {
  const act = useAction(async (seconds: number) => {
    await api('PUT', `/talk/rooms/${room.id}/expiry`, { seconds })
    // Said in the chat by who changed it; text is for an app that does not
    // know the line.
    const said = sendNotice(room.id, { notice: 'expiry', seconds, text: seconds ? `Messages expire after ${after(seconds)}` : 'Messages no longer expire' })
    // An Encrypted chat's server cannot tell this line from a call, and
    // refuses it where a server has no calls: it is set all the same.
    await (room.far && !room.standard ? said.catch(() => {}) : said)
  })
  return (
    <>
      <label className="talk-details-row">
        <strong>Messages expire</strong>
        <select value={room.expire ?? 0} disabled={act.busy || (room.kind === 'group' && room.role !== 'owner')} onChange={(e) => void act.run(Number(e.target.value))}>
          {CHOICES.map((s) => <option key={s} value={s}>{s ? after(s) : 'Never'}</option>)}
        </select>
      </label>
      <ErrorText error={act.error} />
    </>
  )
}
