// Talk's worker, its part for calls (docs/talk-format.md, "Calls";
// docs/plans/talk.md, section 6): a call's media key made here and sealed
// into the call's notice in the room, and a notice's key handed to the
// page only as a key LiveKit's frame encryption can use and nobody can
// export. Imported by worker.ts on the first call, after the crypto core
// has started there. The keys opened from notices are kept by worker.ts
// (callKeys), which takes them out of the notices as they open.
import type { Kit, Sealedmsg } from './worker'

export { take } from './callnotice'

type Signer = { user: number; pgen: number; key: string; fingerprint: string }


// callSeal makes a new key and seals it into a call notice: a call's first
// ("call", ref 0) or the next after someone was taken out ("callkey", ref
// the first's sequence number, n its place in LiveKit's key ring). The key
// stays here, by the notice's client id, until the server numbers it.
export function callSeal(k: Kit, a: { room: number; gen: number; ref: number; payload: { notice: 'call' | 'callkey'; video?: boolean; n?: number } }) {
  const raw = crypto.getRandomValues(new Uint8Array(32))
  const client = crypto.getRandomValues(new Uint8Array(16))
  const body = k.sealAs(5, a.room, a.gen, a.ref, client, { v: 1, ...a.payload, key: k.tob64(raw) })
  k.pendingCall.set(k.hex(client), { raw, n: a.payload.notice === 'call' ? 0 : a.payload.n ?? 0, start: a.ref })
  return { body: k.tob64(body), client: k.hex(client) }
}

// material is a call's 32 bytes as LiveKit's frame encryption takes them,
// not extractable. PBKDF2, because LiveKit's phone libraries derive the
// frames' key that way and no other; its web library follows the key's own
// algorithm (its createKeyMaterialFromBuffer would say HKDF, and the phones
// could open nothing).
export const material = (raw: Uint8Array) =>
  crypto.subtle.importKey('raw', raw as Uint8Array<ArrayBuffer>, 'PBKDF2', false, ['deriveBits', 'deriveKey'])

// callKey gives the media key of the call notice at seq, which must be
// of the call that began with the notice at start: this device's own
// notice (client), one already opened, or that one notice fetched and
// opened. n is its place in LiveKit's ring.
export async function callKey(k: Kit, a: { room: number; seq: number; start: number; client?: string }): Promise<{ key: CryptoKey; n: number }> {
  const at = `${a.room}/${a.seq}`
  const mine = a.client ? k.pendingCall.get(a.client) : undefined
  if (mine) {
    k.callKeys.set(at, { ...mine, start: mine.start || a.seq })
    k.pendingCall.delete(a.client!)
  }
  if (!k.callKeys.has(at)) {
    const res = await fetch(`/api/v1/talk/rooms/${a.room}/messages?after=${a.seq - 1}&limit=1`, { credentials: 'same-origin' })
    if (!res.ok) throw new Error('The call could not be opened')
    const page = await res.json() as { messages: Sealedmsg[]; signers: Signer[] }
    if (page.signers.length) await k.signers({ signers: page.signers })
    await k.open({ room: a.room, messages: page.messages.filter((m) => m.seq === a.seq) })
  }
  const got = k.callKeys.get(at)
  if (got?.start !== a.start) throw new Error('The call could not be opened')
  return { key: await material(got.raw), n: got.n }
}
