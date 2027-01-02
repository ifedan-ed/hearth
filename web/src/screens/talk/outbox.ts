// Messages this browser sealed and could not send (a reload, a lost
// connection), sent now in the order they were written; and what becomes
// of one the server refused, and Retry. Its own chunk, fetched when there
// are any.
import type { ApiError } from '../../api/client'
import { call } from './crypt'
import type { Marks } from './media/types'
import { deliver, fail, inOrder, KIND_MESSAGE, me, messageList, newClient, refresh, replaceList, roomOf, roomState, send, toMsg } from './store'

type Waiting = { room: number; client: string; body: string; at: number; media?: string | Marks }

// again sends a sealed message that was kept, as it was sealed: its server
// may have had it before (sealed anew it would be another message). False
// when it was not kept.
export async function again(room: number, client: string, thread: number): Promise<boolean> {
  const it = (await call('outboxAll', undefined)).find((x) => x.client === client)
  if (!it) return false
  replaceList(room, thread, messageList(room, thread).map((m) => (m.client === client ? { ...m, failed: undefined } : m)))
  await inOrder(room, () => deliver(room, client, it.body, undefined, thread, it.media).catch((e) => fail(room, client, e, thread)))
  return true
}

// resealed: messages sealed again because the room's keys moved on.
const resealed = new Set<string>()

// refused is what deliver does with a message the server refused (e, again:
// deliver's): it throws for one that failed, and returns where it is sent
// once more.
export async function refused(id: number, client: string, e: ApiError, thread: number, again?: (() => void) | null) {
  const stale = e.code === 'talk_stale_keys'
  // Stale a second time: it fails, and stays for Retry or the next visit.
  // The chat's own server may have it, though its answer was lost: the same
  // bytes go again. Kept too when the refusal was not the message's own:
  // signed out, too slow, too many at once.
  if (stale ? resealed.delete(client) : e.code === 'talk_server_away' || [401, 408, 429].includes(e.status)) throw e
  await call('outboxDelete', { client })
  if (!stale || again === null) throw e
  // The room's keys moved on (someone left meanwhile): sealed with the next
  // generation and sent again, once.
  await refresh()
  if (again) again()
  // After this one's turn (inOrder): awaited here, it would wait for itself.
  else void retry(id, client, thread, true)
}

// A new seal needs a fresh client id; a Standard chat's message keeps its
// own, so one that did arrive is not stored twice (an answer lost on the
// way back from another server). Replace only the pending row; a second
// tap or a late acknowledgement must not send another copy.
// stale: sent again by itself, after the keys moved on.
export async function retry(id: number, client: string, thread: number, stale = false) {
  if (!roomOf(id)?.standard && await again(id, client, thread)) return
  const list = messageList(id, thread)
  const old = list.find((m) => m.pending && m.client === client)
  if (!old || (!old.text && !old.rich)) return
  replaceList(id, thread, list.filter((m) => m !== old))
  const { text, rich, bot, title, reply, fwd } = old
  const next = roomOf(id)?.standard ? client : newClient()
  if (stale) resealed.add(next)
  void send(id, text, { ...rich, bot, title, reply, fwd: fwd ? { from: fwd } : undefined }, next, thread)
}

// flush returns the rooms whose messages still cannot go: the first that
// waits there holds the later ones, which would overtake it.
export async function flush(items: Waiting[]) {
  const held = new Set<number>()
  for (const { room, client, body, at, media } of items.sort((a, b) => a.at - b.at)) {
    let root = 0
    if (!roomState(room).messages.some((m) => m.client === client)) {
      const [o] = await call('open', { messages: [{ room, seq: 0, sender: me(), body }] })
      // Only a written message belongs in the list. Use the thread
      // root for both acknowledgement and refusal after reconnect.
      if (o?.kind === KIND_MESSAGE) {
        root = o.ref
        const list = messageList(room, root)
        if (!list.some((m) => m.client === client)) {
          const messages = [...list, { ...toMsg({ seq: 0, sender: me(), at: new Date(at).toISOString(), kind: 1 }, o), client, pending: true }]
          replaceList(room, root, messages)
        }
      }
    }
    if (held.has(room)) continue
    if (await deliver(room, client, body, undefined, root, media).catch((e) => fail(room, client, e, root)) === 0) held.add(room)
  }
  return held
}
