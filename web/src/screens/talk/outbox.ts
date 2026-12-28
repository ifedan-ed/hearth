// Messages this browser sealed and could not send (a reload, a lost
// connection), sent now in the order they were written. Its own chunk,
// fetched when there are any.
import { call } from './crypt'
import type { Marks } from './media/types'
import { deliver, fail, inOrder, KIND_MESSAGE, me, messageList, replaceList, roomState, toMsg } from './store'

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

export async function flush(items: Waiting[]) {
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
    await deliver(room, client, body, undefined, root, media).catch((e) => fail(room, client, e, root))
  }
}
