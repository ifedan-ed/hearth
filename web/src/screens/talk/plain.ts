// A Standard room's messages (docs/talk-format.md, "Standard rooms"):
// the server can read these, so they are not sealed. The same 54-byte
// header as a sealed message, with magic HRTC, generation and pgen 0,
// then the payload's JSON as it is. No keys and no crypto core, so the
// guest page uses this without Talk's worker, and the worker opens these
// without the core.

const MAGIC = [0x48, 0x52, 0x54, 0x43] // "HRTC"
const HEAD = 54
const enc = new TextEncoder()
const dec = new TextDecoder('utf-8', { fatal: true })

// isPlain: the bytes are a Standard room's message.
export const isPlain = (b: Uint8Array) => b.length > HEAD && MAGIC.every((x, i) => b[i] === x)

// Head is what a reader takes from the header.
export type PlainHead = { kind: number; room: number; sender: number; ref: number; client: Uint8Array }

// plainSeal writes a Standard room's message (generation and pgen 0).
export function plainSeal(h: PlainHead, payload: unknown): Uint8Array {
  const p = enc.encode(JSON.stringify(payload))
  const out = new Uint8Array(HEAD + p.length)
  const v = new DataView(out.buffer)
  out.set(MAGIC, 0)
  out[4] = 1
  out[5] = h.kind
  v.setBigInt64(6, BigInt(h.room))
  v.setBigInt64(18, BigInt(h.sender))
  v.setBigInt64(30, BigInt(h.ref))
  out.set(h.client, 38)
  out.set(p, HEAD)
  return out
}

// plainOpen reads one; null when it is not a well-formed one.
export function plainOpen(b: Uint8Array): { head: PlainHead; payload: Record<string, unknown> } | null {
  if (!isPlain(b) || b[4] !== 1) return null
  const v = new DataView(b.buffer, b.byteOffset, b.byteLength)
  try {
    const payload = JSON.parse(dec.decode(b.subarray(HEAD))) as unknown
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return null
    return {
      head: { kind: b[5], room: Number(v.getBigInt64(6)), sender: Number(v.getBigInt64(18)), ref: Number(v.getBigInt64(30)), client: b.subarray(38, HEAD) },
      payload: payload as Record<string, unknown>,
    }
  } catch {
    return null
  }
}
