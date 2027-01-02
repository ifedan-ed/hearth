// A room's key generations: making the next one, for the members who have
// keys, and what follows once it is sent. Its own chunk, fetched with a
// chat's first message, the next after somebody left, a call's key,
// a change of who can join or a member waiting for keys.
import { api, type Schemas } from '../../api/client'
import { call, csrf } from './crypt'
import { keepsSealedCopy, roomOf, updateRoom, type Room } from './store'

type RoomView = Schemas['TalkRoomView']

// makeGeneration makes the next generation of a room for its members who
// have keys.
export async function makeGeneration(id: number, gen: number) {
  const details = await api<Schemas['TalkDetails']>('GET', `/talk/rooms/${id}`)
  const keys = await publicKeys(details.members.filter((m) => !m.pending).map((m) => m.user))
  return call('generate', { room: id, gen, members: keys.map((k) => ({ user: k.user, public: k.public })) })
}

// publicKeys gives people's keys, asked for some hundreds at a time: the
// ids go in the address, whose length proxies limit.
export async function publicKeys(ids: number[]) {
  const keys: Schemas['TalkPeopleKeysOutputBody']['keys'] = []
  for (let i = 0; i < ids.length; i += 500) {
    keys.push(...(await api<Schemas['TalkPeopleKeysOutputBody']>('GET', `/talk/people/keys?ids=${ids.slice(i, i + 500).join(',')}`)).keys)
  }
  return keys
}

// joinable: people can join the room by themselves (open, or a link).
export const joinable = (r: RoomView) => r.open.org || !!r.open.team || !!r.link

// Successful sends and call notices publish a generation in the
// same way. An open conversation keeps its sealed copy for joiners.
export function generationSent(room: Room, gen: number) {
  const id = room.id
  updateRoom(id, (r) => ({ ...r, gen, rotate: false }))
  if (joinable(room) && keepsSealedCopy()) void call('putCopies', { room: id, gens: [gen], csrf: csrf() }).catch(() => {})
}

// answerRequests gives pending members the keys this device holds.
export async function answerRequests(reqs: Schemas['TalkList']['requests']) {
  for (const q of reqs) {
    const room = roomOf(q.room)
    if (!room || room.gen < 1) continue
    const wraps = await call('wrapAll', { room: q.room, gens: room.gen, public: q.public })
    if (!wraps) continue
    await api('POST', `/talk/rooms/${q.room}/keys/${q.user}`, { wraps }).catch(() => {})
  }
}
