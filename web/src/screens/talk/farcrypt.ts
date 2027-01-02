// Talk's worker, its part for Encrypted chats between servers
// (docs/talk-servers.md, "Encrypted chats"): fetched when the person has
// one. What such a chat's messages and keys name is not this server's
// chat and people: the chat is named by its sealing number, worked out
// here from its host and its number there, and a person by the host's
// number for them. Far stands in for the keyring in these chats and
// changes one into the other, so the rest of the worker has this server's
// numbers everywhere.
//
// Each chat has a keyring of its own, so a number the host gives somebody
// is only ever theirs in this chat, and never one of this server's
// accounts. Kept in the keystore's kv as "far/<room>": the host and the
// numbers as first seen; what the server says later changes none of them.
import { WasmTalk } from '../../crypt/pkg/hearth_crypt_wasm.js'
import { People, sealingNumber } from './farnumbers'
import type { Told } from './kinds'
import type { Kit, Ring, Signer } from './worker'

export type Sealing = { host: string; room: number; me: number }
// who: each person's number there with their number here.
type Kept = { host: string; there: number; who: Array<[number, number]> }

const key = (room: number) => `far/${room}`

export class Far implements Ring {
  readonly people = new People()
  // twin: another chat on this device has the same sealing number, and
  // nobody can say which of them is meant.
  twin = false
  ring!: WasmTalk
  constructor(readonly host: string, readonly room: number, readonly number: number, private readonly user: number) {}

  get me() {
    return this.people.there.get(this.user) ?? 0
  }

  // told is what the server says of a message, in the chat's own numbers.
  told(m: Told): Told {
    return { ...m, room: this.number, sender: this.people.there.get(m.sender) ?? -1 }
  }

  private mayWrite() {
    if (this.twin) throw new Error('Another chat on this device has the same number, so nothing can be written in this one')
    if (!this.me) throw new Error('This chat is not ready yet. Try again in a moment')
    return this.ring
  }

  seal(kind: number, _room: number, gen: number, ref: number, client: Uint8Array, payload: Uint8Array) {
    return this.mayWrite().seal(kind, this.number, gen, ref, client, payload)
  }
  newGeneration(_room: number, gen: number) {
    return this.mayWrite().newGeneration(this.number, gen)
  }
  wrapFor(pub: Uint8Array, _room: number, gen: number) {
    return this.mayWrite().wrapFor(pub, this.number, gen)
  }
  hasRoomKey(_room: number, gen: number) {
    return this.ring.hasRoomKey(this.number, gen)
  }
  openGeneration(wrap: Uint8Array, _room: number, gen: number, creator: number, pgen: number, commitment: Uint8Array, signature: Uint8Array) {
    return this.ring.openGeneration(wrap, this.number, gen, this.people.there.get(creator) ?? 0, pgen, commitment, signature)
  }
  openMany(all: Uint8Array, lens: Uint32Array) {
    return this.ring.openMany(all, lens)
  }
}

const done = (t: IDBTransaction) => new Promise<void>((resolve, reject) => {
  t.oncomplete = () => resolve()
  t.onerror = t.onabort = () => reject(t.error)
})

// learn takes the person's chats of this kind as the server lists them,
// with those this browser kept. A room it already holds keys of as one of
// this server's stays that.
export async function learn(k: Kit, all: Array<{ id: number; sealing?: Sealing }>) {
  const rooms = all.flatMap(({ id, sealing }) => (sealing ? [{ id, sealing }] : []))
  // Known and with its keys: a build that failed is tried again.
  if (rooms.every((r) => k.far.get(r.id)?.me && k.far.get(r.id)?.ring)) return
  const fresh = new Map<number, Kept>()
  const t = (await k.store('kv')).transaction.db.transaction(['kv', 'roomkeys'], 'readwrite')
  const kv = t.objectStore('kv')
  for (const { id, sealing: s } of rooms) {
    if (k.far.has(id)) continue
    const had = kv.get(key(id))
    const keys = t.objectStore('roomkeys').getKey(IDBKeyRange.bound(`${id}/`, `${id}0`, false, true))
    keys.onsuccess = () => {
      if (had.result) return void fresh.set(id, had.result)
      if (keys.result !== undefined || k.kinds.standard(id)) return
      const made: Kept = { host: s.host, there: s.room, who: [] }
      kv.put(made, key(id))
      fresh.set(id, made)
    }
  }
  await done(t)
  for (const [id, r] of fresh) {
    const f = new Far(r.host, r.there, await sealingNumber(r.host, r.there), k.device.user)
    for (const [number, user] of r.who) f.people.add(number, user)
    k.far.set(id, f)
  }
  for (const { id, sealing: s } of rooms) {
    const f = k.far.get(id)
    if (!f) continue
    const known = f.me
    if (!known && f.people.add(s.me, k.device.user)) await save(k, id, f)
    if (!f.ring || f.me !== known) await build(k, id, f)
  }
  const here = [...k.far.values()]
  for (const f of here) f.twin = here.some((o) => o !== f && o.number === f.number)
}

// save keeps a chat's numbers, with those another tab kept meanwhile.
async function save(k: Kit, id: number, f: Far) {
  const kv = await k.store('kv', 'readwrite')
  const had = kv.get(key(id))
  had.onsuccess = () => {
    for (const [number, user] of (had.result as Kept | undefined)?.who ?? []) f.people.add(number, user)
    kv.put({ host: f.host, there: f.room, who: [...f.people.here] } satisfies Kept, key(id))
  }
  await done(kv.transaction)
}

// build makes a chat's keyring from the keystore: the person's identities,
// the keys of the people whose numbers are known, and the chat's own.
async function build(k: Kit, id: number, f: Far) {
  const ring = new WasmTalk(f.me)
  const unlock = await k.unseal(k.device.key, k.device.unlock)
  for (const i of k.device.identities) ring.openIdentity(unlock, i.sealed, i.public, k.device.user, i.pgen)
  unlock.fill(0)
  for (const [at, s] of await k.all<{ key: Uint8Array }>('signers')) {
    const [user, pgen] = at.split('/').map(Number)
    const number = f.people.there.get(user)
    if (number && user !== k.device.user) ring.addSigner(number, pgen, s.key)
  }
  for (const [at, s] of await k.all<Awaited<ReturnType<Kit['seal']>>>('roomkeys')) {
    const [room, gen] = at.split('/').map(Number)
    if (room !== id) continue
    const raw = await k.unseal(k.device.key, s)
    ring.addRoomKey(f.number, gen, raw)
    raw.fill(0)
  }
  f.ring?.free()
  f.ring = ring
}

// signers takes the people of such chats by their numbers there. One whose
// number is somebody else's, or who had another, is left out: what is
// signed under it does not open.
export async function signers(k: Kit, all: Signer[]) {
  const changed = new Map<number, Far>()
  for (const g of all) {
    const f = g.room ? k.far.get(g.room) : undefined
    if (!f || !g.number) continue
    const known = f.people.there.has(g.user)
    if (!f.people.add(g.number, g.user)) continue
    if (g.user !== k.device.user) f.ring.addSigner(g.number, g.pgen, k.b64(g.key))
    if (!known) changed.set(g.room!, f)
  }
  for (const [id, f] of changed) await save(k, id, f)
}
