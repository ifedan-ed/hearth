// Opening a call from a chat loads this adapter together with the media
// client. Meeting guests use live.ts directly and never load the store.
import { api, type Schemas } from '../../../api/client'
import { call } from '../crypt'
import { generationSent, makeGeneration } from '../generation'
import { applyCall, hasCallEnded, ready, roomOf, sealGen } from '../store'

export { enter, onEvent, resumeChat } from './live'

// The call's picture (Layer.tsx) comes with it, not after the press.
import('./LiveView').catch(() => {})

// sendCallNotice seals and sends a call's notice with a new media key
// made in the worker (call: a call's first, ref 0; callkey: the next,
// ref the first's seq), making the room's next key generation first when
// it must (a new chat, someone left): the key goes only to who is in the
// room now. Gives the notice's seq and client id, which the worker keeps
// the key under.
async function sendCallNotice(id: number, ref: number, payload: { notice: 'call' | 'callkey'; video?: boolean; n?: number }) {
  await ready()
  const room = roomOf(id)
  if (!room) throw new Error('That chat is not there')
  const gen = sealGen(room)
  const generation = gen !== 0 && gen !== room.gen ? await makeGeneration(id, gen) : undefined
  const sealed = await call('callSeal', { room: id, gen, ref, payload })
  const sent = await api<Schemas['TalkSent']>('POST', `/talk/rooms/${id}/messages`, { body: sealed.body, ...(generation ? { generation } : {}) })
  if (generation) generationSent(room, gen)
  return { seq: sent.seq, client: sealed.client }
}

// callKey is a call notice's media key, as a CryptoKey nobody can export;
// start: the call's first notice, which the one at seq must belong to.
const callKey = (room: number, seq: number, start: number, client?: string) => call('callKey', { room, seq, start, client })

export const chat = { roomOf, callKey, sendCallNotice, applyCall, hasCallEnded }
