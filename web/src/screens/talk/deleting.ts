// Deleting one's own message for everyone (Delete in its actions): a
// deletion (kind 3, docs/talk-format.md) naming it, sealed like any message
// in the room's kind (in the clear in a Standard room, sealed and signed
// in an Encrypted one), sent through the outbox after the room's sends
// before it. The server keeps it as a tombstone and refuses a deletion of
// anyone else's message; the stream takes it to every member and device,
// and store.ts takes the message out wherever it is shown.
//
// Its own chunk: fetched at the first Delete pressed.
import { ask, toast } from '../../ui/ui'
import { call } from './crypt'
import { makeGeneration } from './generation'
import { applyDeletes, deliver, inOrder, KIND_DELETE, me, merge, mergeThread, ready, removed, roomOf, sealGen, threadStates, tkey, type Msg } from './store'

// undelete puts back a message whose deletion the server refused.
function undelete(id: number, m: Msg) {
  removed.get(id)?.delete(m.seq)
  if (m.ref) {
    if (threadStates.has(tkey(id, m.ref))) mergeThread(id, m.ref, [m])
  } else merge(id, [m])
}

// deleteMessage asks once, then deletes one of the person's own messages
// for everyone; a refusal (a legal hold, no longer a member) is said.
export async function deleteMessage(room: number, m: Msg) {
  if (!(await ask('Delete this message for everyone?', 'Delete'))) return
  try {
    await remove(room, m)
  } catch (e) {
    toast(e instanceof Error ? e.message : 'Not deleted')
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
  const attempt = (): Promise<unknown> => inOrder(id, async () => {
    const now = roomOf(id) ?? room
    const gen = sealGen(now)
    const generation = gen !== 0 && gen !== now.gen ? await makeGeneration(id, gen) : undefined
    const sealed = await call('seal', { room: id, gen, kind: KIND_DELETE, ref: m.seq, payload: { v: 1 } })
    await call('outboxPut', { client: sealed.client, room: id, body: sealed.body, at: Date.now() })
    return deliver(id, sealed.client, sealed.body, generation, 0, undefined, () => void attempt().catch(() => undelete(id, m)))
  })
  try {
    await attempt()
  } catch (e) {
    undelete(id, m)
    throw e
  }
}
