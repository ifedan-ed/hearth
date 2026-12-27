// The numbers an Encrypted chat between servers names itself and its people
// by (docs/talk-servers.md, "What messages and keys name"). In farcrypt.ts's
// chunk inside the worker.

// sealingNumber is 2^52 and the first 52 bits of a SHA-256 over the host's
// name and its number for the chat (internal/talk SealingNumber).
export async function sealingNumber(host: string, room: number): Promise<number> {
  const enc = new TextEncoder()
  const label = enc.encode('hearth talk chat between servers v1\0')
  const name = enc.encode(host.toLowerCase())
  const b = new Uint8Array(label.length + 4 + name.length + 8)
  const v = new DataView(b.buffer)
  b.set(label)
  v.setUint32(label.length, name.length)
  b.set(name, label.length + 4)
  v.setBigUint64(b.length - 8, BigInt(room))
  const h = new DataView(await crypto.subtle.digest('SHA-256', b))
  return Number((1n << 52n) | (h.getBigUint64(0) >> 12n))
}

// People are a chat's numbers for them, each first seen kept: a number is
// never somebody else's later, and nobody has two.
export class People {
  readonly here = new Map<number, number>()
  readonly there = new Map<number, number>()

  // add says whether number is user's.
  add(number: number, user: number): boolean {
    if (!(number > 0)) return false
    if (!this.here.has(number) && !this.there.has(user)) {
      this.here.set(number, user)
      this.there.set(user, number)
    }
    return this.here.get(number) === user
  }
}
