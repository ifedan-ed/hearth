// Talk's worker, its part for open conversations (docs/plans/talk.md,
// section 4a): joining one, with the room's sealed copy of its keys read
// here alone, and sending that copy for an open conversation. Imported by
// worker.ts on first use, after the crypto core has started there.
import type { Kit } from './worker'

type CopyKey = { gen: number; key: string; creator: number; creatorPgen: number; commitment: string; signature: string }
type Signer = { user: number; pgen: number; key: string; fingerprint: string }

// join joins an open conversation (room) or the one a link leads to
// (token). Each generation's key from the sealed copy is taken only after
// the core checks it against its creator's signature and commitment, kept
// sealed, and wrapped for this person's own identity, which is posted as
// the answer to their own key request: every device of theirs then opens
// the room as any member's does. keyed: false when the copy did not cover
// every generation (a member's device is asked instead).
export async function join(k: Kit, a: { room?: number; token?: string; csrf: string }) {
  const j = await k.post(a.token ? `/talk/links/${a.token}/join` : `/talk/open/${a.room}/join`, a.csrf) as { room: number; keys: CopyKey[]; signers: Signer[] }
  if (!j.keys.length) return { room: j.room, keyed: false }
  await k.signers({ signers: j.signers })
  const own = k.device.identities.reduce((x, y) => (y.pgen > x.pgen ? y : x)).public
  const wraps: Array<{ gen: number; wrap: string }> = []
  const kept: Array<[string, Awaited<ReturnType<Kit['seal']>>]> = []
  for (const c of j.keys) {
    const raw = k.ring.acceptGeneration(k.b64(c.key), j.room, c.gen, c.creator, c.creatorPgen, k.b64(c.commitment), k.b64(c.signature))
    kept.push([`${j.room}/${c.gen}`, await k.seal(k.device.key, raw)])
    raw.fill(0)
    wraps.push({ gen: c.gen, wrap: k.tob64(k.ring.wrapFor(own, j.room, c.gen)) })
  }
  // Sealed before the transaction opens (WebKit closes one that waits).
  const st = await k.store('roomkeys', 'readwrite')
  for (const [key, v] of kept) st.put(v, key)
  // Keys of it are held now: Encrypted for good on this device (kinds.ts).
  k.kinds.hold(j.room)
  await k.post(`/talk/rooms/${j.room}/keys/${k.device.user}`, a.csrf, { wraps })
  return { room: j.room, keyed: true }
}

// putCopies sends an open conversation's sealed copy of these generations
// from the keys held here (those not held are left out): the server keeps
// it for people who join by themselves.
export async function putCopies(k: Kit, a: { room: number; gens: number[]; csrf: string }) {
  const keys: Array<{ gen: number; key: string }> = []
  for (const g of a.gens) {
    if (!k.ring.hasRoomKey(a.room, g)) continue
    const raw = k.ring.exportRoomKey(a.room, g)
    keys.push({ gen: g, key: k.tob64(raw) })
    raw.fill(0)
  }
  if (keys.length) await k.post(`/talk/rooms/${a.room}/copies`, a.csrf, { keys })
  return { sent: keys.length }
}
