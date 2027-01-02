// Messages sent later, on the device (docs/plans/talk.md, "Threads and
// send later"). The server cannot write a message, so this device seals
// it when it is written, in the room's current key generation (making the
// next one first when the room needs it), and the server keeps the sealed
// bytes and sends them at the time (internal/talk scheduled.go). To show
// or change one, the device opens its own sealed message; a change seals
// it again under the same client id, so a message is never sent twice.
// When the room's keys moved on before the time (someone left), the
// server waits for this device to seal it again (resealStale), and the
// message goes at once if its time has passed.
//
// Its own chunk: fetched when the send button's menu, the scheduled
// messages or a message waiting to be sealed again first need it.
import { api, ApiError, type Schemas } from '../../api/client'
import { call, csrf } from './crypt'
import { joinable, makeGeneration } from './generation'
import { keepsSealedCopy, me, newClient, ready, refresh, roomOf, sealGen } from './store'
import type { Payload } from './worker'

type Item = Schemas['TalkScheduled']

// Later is one of the person's messages to send later, opened.
export type Later = { id: number; at: string; stale: boolean; ref: number; client: string; ok: boolean; payload: Payload }

// sealFor seals a payload for a room now, with the next key generation
// when the room needs one (kept by the server with the message), under
// client (a fresh id for a new message, the same one when sealed again).
async function sealFor(room: number, payload: Payload, ref: number, client: string) {
  await ready()
  const r = roomOf(room)
  if (!r) throw new Error('That chat is not there')
  const gen = sealGen(r)
  const generation = gen !== 0 && gen !== r.gen ? await makeGeneration(room, gen) : undefined
  const sealed = await call('seal', { room, gen, kind: 1, ref, payload, client })
  return { body: sealed.body, generation, gen, joinable: joinable(r) }
}

// afterGeneration keeps an open conversation's sealed copy of a
// generation this device just made, as a send does.
function afterGeneration(room: number, s: { gen: number; generation?: unknown; joinable: boolean }) {
  if (s.generation && s.joinable && keepsSealedCopy()) void call('putCopies', { room, gens: [s.gen], csrf: csrf() }).catch(() => {})
}

// schedule seals text now and has the server send it at the time; ref:
// the thread it replies in (0 for the chat); reply: the message it quotes.
// Once the server has it, it is scheduled, whether or not the list could
// be read again.
export async function schedule(room: number, text: string, at: Date, ref = 0, reply?: Payload['reply']) {
  const s = await sealFor(room, { v: 1, text, ...(reply ? { reply } : {}) }, ref, newClient())
  await api('POST', `/talk/rooms/${room}/scheduled`, { body: s.body, at: at.toISOString(), ...(s.generation ? { generation: s.generation } : {}) })
  afterGeneration(room, s)
  await refresh().catch(() => {})
}

// list opens the person's messages to send later in a room.
export async function list(room: number): Promise<Later[]> {
  await ready()
  const got = await api<Schemas['TalkScheduledListOutputBody']>('GET', `/talk/rooms/${room}/scheduled`)
  if (got.signers.length) await call('signers', { signers: got.signers })
  if (!got.scheduled.length) return []
  // Only the person's own written message for this chat and thread opens:
  // it may be sealed again below, which signs it anew.
  const opened = await call('open', { messages: got.scheduled.map((x: Item) => ({ room, seq: 0, sender: me(), gen: x.message.gen, kind: 1, ref: x.message.ref, body: x.message.body })) })
  return got.scheduled.map((x: Item, i: number) => ({
    id: x.id, at: x.at, stale: x.stale, ref: x.message.ref ?? 0, client: opened[i]?.client ?? '', ok: !!opened[i]?.ok, payload: opened[i]?.payload ?? {},
  }))
}

// edit gives a message a new text (sealed again under its client id) or
// a new time, or both.
export async function edit(room: number, item: Later, change: { text?: string; at?: Date }) {
  const body: Record<string, unknown> = {}
  if (change.at) body.at = change.at.toISOString()
  let s: Awaited<ReturnType<typeof sealFor>> | undefined
  if (change.text !== undefined) {
    s = await sealFor(room, { ...item.payload, v: 1, text: change.text }, item.ref, item.client || newClient())
    body.body = s.body
    if (s.generation) body.generation = s.generation
  }
  await api('PUT', `/talk/rooms/${room}/scheduled/${item.id}`, body)
  if (s) afterGeneration(room, s)
  await refresh().catch(() => {})
}

// sendNow sends one at once.
export async function sendNow(room: number, id: number) {
  await api('POST', `/talk/rooms/${room}/scheduled/${id}/send`)
  await refresh().catch(() => {})
}

// remove deletes one.
export async function remove(room: number, id: number) {
  await api('DELETE', `/talk/rooms/${room}/scheduled/${id}`)
  await refresh().catch(() => {})
}

// resealStale seals again, in the rooms' current keys, the messages the
// server could not send because the keys moved on, and sends those whose
// time has passed. Once per room at a time.
const resealing = new Set<number>()
export async function resealStale(rooms: number[]) {
  for (const room of rooms) {
    if (resealing.has(room)) continue
    resealing.add(room)
    try {
      for (const it of (await list(room)).filter((x) => x.stale && x.ok)) {
        const s = await sealFor(room, it.payload, it.ref, it.client)
        await api('PUT', `/talk/rooms/${room}/scheduled/${it.id}`, { body: s.body, ...(s.generation ? { generation: s.generation } : {}) })
        afterGeneration(room, s)
        if (new Date(it.at).getTime() <= Date.now()) await api('POST', `/talk/rooms/${room}/scheduled/${it.id}/send`).catch(() => {})
        await refresh()
      }
    } catch (e) {
      // The keys moved again meanwhile: the next list's stale count brings
      // it back here.
      if (!(e instanceof ApiError)) throw e
    } finally {
      resealing.delete(room)
    }
  }
}

// The person's time zone (Settings), for the menu's times; the browser's
// until it is known, and if it cannot be read.
let zoneP: Promise<string> | null = null
export function zone(): Promise<string> {
  zoneP ??= api<{ timeZone: string }>('GET', '/me/timezone').then((r) => r.timeZone || browserZone()).catch(() => browserZone())
  return zoneP
}
const browserZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
