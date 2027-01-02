// Loaded for the first reaction row, picker or poll. Ordinary messages
// have no buttons here and require no reaction sending code.
import { call } from './crypt'
import { canWrite, deliver, fold, KIND_REACTION, me, ready, roomOf, roomState, setRoom, type Reaction } from './store'

// react gives or takes back the person's emoji on a message: shown at
// once, sealed and sent as a reaction (kind 4) through the outbox like any
// message. A room whose keys must move on first is left to the next
// written message (a reaction makes no generation).
export async function react(id: number, seq: number, emoji: string) {
  await ready()
  const room = roomOf(id)
  if (!room || !canWrite(room) || !seq) return
  const mine = roomState(id).reacts.get(seq)?.some((r) => r.emoji === emoji && r.users.includes(me()))
  const on = !mine
  // Shown with a sequence number between the newest held and the next,
  // so the server's own (higher) replaces it and an older one cannot.
  const local = roomState(id).maxSeq + 0.5
  const show = (v: boolean, at: number) => setRoom(id, { reacts: fold(id, [{ seq: at, sender: me(), ref: seq, emoji, on: v }], roomState(id).reacts) })
  show(on, local)
  try {
    const sealed = await call('seal', { room: id, gen: room.standard ? 0 : room.gen, kind: KIND_REACTION, ref: seq, payload: { v: 1, emoji, on } })
    await call('outboxPut', { client: sealed.client, room: id, body: sealed.body, at: Date.now() })
    await deliver(id, sealed.client, sealed.body, undefined, 0, undefined, null)
  } catch {
    // Refused (or the keys moved on): back as it was before the press.
    show(!on, local + 0.25)
  }
}

// A number that changes is the only thing in an element of its own, here and
// in Talk's other rows: a browser that translates the page puts each text in
// elements of its own, and React then writes to the text it no longer shows,
// unless it sets the element's whole text.
export default function Reactions({ room, seq, viewer, reactions }: {
  room: number; seq: number; viewer: number; reactions: Reaction[]
}) {
  return (
    <div className="talk-reacts" role="group" aria-label="Reactions">
      {reactions.map((r) => {
        const given = r.users.includes(viewer)
        return (
          <button key={r.emoji} type="button" className="talk-react" aria-pressed={given} aria-label={`${r.emoji} ${r.users.length}`} onClick={() => void react(room, seq, r.emoji)}>
            <span className="talk-react-e">{r.emoji}</span><span>{r.users.length}</span>
          </button>
        )
      })}
    </div>
  )
}
