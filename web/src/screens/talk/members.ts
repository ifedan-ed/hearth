// Changing a room and who is in it. Adding someone gives them every
// generation of the room's keys, wrapped for them by this device in the same
// request, so they read the history from before they joined (Maintainer,
// 2026-11-28); someone without Talk keys yet is added with none and is given
// them by a member's device once they have keys (generation.ts, answerRequests).
// Conversations (docs/plans/talk.md, section 4a): making one with nobody
// in it, Note to self, joining an open one, who can find it, its picture.
// In the panels' chunk with them: nothing here is on a chat's first draw.
import { api, type Schemas } from '../../api/client'
import { call, csrf } from './crypt'
import { joinable, publicKeys } from './generation'
import { keepsSealedCopy, refresh, type Room } from './store'

// reread brings the list up to date after a change. The change is made
// whether or not that works: the next event or visit reads it again.
export const reread = () => refresh().catch(() => {})

export async function addMembers(room: Room, users: number[]) {
  const byUser = new Map((await publicKeys(users)).map((k) => [k.user, k.public]))
  const joiners = []
  for (const user of users) {
    const pub = byUser.get(user)
    if (!pub || room.gen < 1) {
      joiners.push({ user })
      continue
    }
    const wraps = await call('wrapAll', { room: room.id, gens: room.gen, public: pub })
    if (!wraps) throw new Error('This device does not hold all of the chat’s keys yet')
    joiners.push({ user, wraps })
  }
  await api('POST', `/talk/rooms/${room.id}/members`, { joiners })
  await reread()
}

export async function leave(room: number, me: number) {
  await api('DELETE', `/talk/rooms/${room}/members/${me}`)
  await reread()
}

// setAbout names and describes a group again.
export async function setAbout(room: number, name: string, description: string) {
  await api('PUT', `/talk/rooms/${room}/about`, { name, description })
  await reread()
}

// setPicture makes a picture the group's (the server makes it small);
// null takes it away.
export async function setPicture(room: number, file: File | null) {
  if (file) await api('PUT', `/talk/rooms/${room}/picture`, undefined, { raw: file, type: file.type || 'application/octet-stream' })
  else await api('DELETE', `/talk/rooms/${room}/picture`)
  await reread()
}

// startConversation makes a group with only the person in it (people are
// added later), named and described, open to whom open says.
export async function startConversation(name: string, description: string, openTo: Schemas['TalkOpenness'], standard: boolean) {
  const r = await api<{ id: number }>('POST', '/talk/rooms', { kind: 'group', name, description, members: [], open: openTo, standard })
  await reread()
  return r.id
}

// noteToSelf opens the person's Note to self, made on first use.
export async function noteToSelf() {
  const r = await api<{ id: number }>('POST', '/talk/self')
  await reread()
  return r.id
}

// join joins an open conversation or the one a link leads to; the keys
// come through the worker (its join).
export async function join(to: { room: number } | { token: string }) {
  const r = await call('join', { ...to, csrf: csrf() })
  await reread()
  return r.room
}

// setAccess changes who can find a group and its link. Made joinable, the
// owner's device sends the sealed copy of every generation it holds.
export async function setAccess(room: Room, openTo: Schemas['TalkOpenness'], link: 'keep' | 'new' | 'off') {
  const r = await api<Schemas['TalkAccessSet']>('PUT', `/talk/rooms/${room.id}/access`, { open: openTo, link })
  const now = openTo.org || !!openTo.team || !!r.link
  if (now && !joinable(room) && keepsSealedCopy() && room.gen > 0) {
    await call('putCopies', { room: room.id, gens: Array.from({ length: room.gen }, (_, i) => i + 1), csrf: csrf() }).catch(() => {})
  }
  await reread()
  return r
}
