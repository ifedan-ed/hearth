// Deleting a message (Delete in its actions). Any message can go for the
// person alone, on all their devices (./removing); one's own also for
// everyone: a deletion (kind 3, docs/talk-format.md) naming it, sealed like any message
// in the room's kind (in the clear in a Standard room, sealed and signed
// in an Encrypted one), sent through the outbox after the room's sends
// before it. The server keeps it as a tombstone and refuses a deletion of
// anyone else's message; the stream takes it to every member and device,
// and store.ts takes the message out wherever it is shown.
//
// Its own chunk: fetched at the first Delete pressed.
import { createRoot } from 'react-dom/client'
import { api } from '../../api/client'
import { Button, Dialog, toast } from '../../ui/ui'
import { call } from './crypt'
import { makeGeneration } from './generation'
import { drop } from './removing'
import { applyDeletes, deliver, inOrder, KIND_DELETE, me, merge, mergeThread, ready, removed, roomOf, sealGen, threadStates, tkey, type Msg } from './store'

// undelete puts back a message whose deletion was refused or not taken.
function undelete(id: number, m: Msg) {
  removed.get(id)?.delete(m.seq)
  if (m.ref) {
    if (threadStates.has(tkey(id, m.ref))) mergeThread(id, m.ref, [m])
  } else merge(id, [m])
}

// askDelete asks once whom the message goes for; a refusal (a legal hold,
// no longer a member) is said.
export function askDelete(room: number, m: Msg) {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const close = () => {
    root.unmount()
    host.remove()
  }
  const go = (work: typeof remove) => {
    close()
    work(room, m).catch((e) => toast(e instanceof Error ? e.message : 'Not deleted'))
  }
  root.render(
    <Dialog open title="Delete message" onClose={close}>
      <div className="stack">
        {m.sender === me() && <Button kind="danger" onClick={() => go(remove)}>Delete for everyone</Button>}
        <Button kind="danger" onClick={() => go(removeForMe)}>Delete for me</Button>
      </div>
    </Dialog>,
  )
}

// removeForMe takes the message out at once, for the person alone; it
// comes back when the server did not take it.
async function removeForMe(id: number, m: Msg) {
  drop(id, [m.seq])
  try {
    await api('POST', `/talk/rooms/${id}/removed`, { seqs: [m.seq] })
  } catch (e) {
    undelete(id, m)
    throw e
  }
}

// remove takes the message out at once and sends its deletion. A room
// whose keys must move on makes them first, as a written message does;
// keys that moved on while it was sent seal it again in the next. Refused,
// the message comes back and the error is thrown.
export async function remove(id: number, m: Msg) {
  await ready()
  const room = roomOf(id)
  if (!room || !m.seq || m.pending || m.sender !== me()) return
  applyDeletes(id, [{ sender: m.sender, ref: m.seq }])
  const attempt = (again?: null): Promise<unknown> => inOrder(id, async () => {
    const now = roomOf(id) ?? room
    const gen = sealGen(now)
    const generation = gen !== 0 && gen !== now.gen ? await makeGeneration(id, gen) : undefined
    const sealed = await call('seal', { room: id, gen, kind: KIND_DELETE, ref: m.seq, payload: { v: 1 } })
    await call('outboxPut', { client: sealed.client, room: id, body: sealed.body, at: Date.now() })
    return deliver(id, sealed.client, sealed.body, generation, 0, undefined, again === null ? again : () => void attempt(null).catch((e) => (undelete(id, m), toast(e instanceof Error ? e.message : 'Not deleted'))))
  })
  try {
    await attempt()
  } catch (e) {
    undelete(id, m)
    throw e
  }
}
