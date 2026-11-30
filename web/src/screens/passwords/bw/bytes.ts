// Byte helpers for the vault's protocol: base64 (lib/base64, as
// Bitwarden writes it), UTF-8, joining buffers.
export { toB64 as b64, fromB64 } from '../../../lib/base64'

const enc = new TextEncoder()
const dec = new TextDecoder('utf-8', { fatal: true })
export const utf8 = (s: string) => enc.encode(s)
export const fromUtf8 = (b: Uint8Array) => dec.decode(b)

export function concat(...parts: Uint8Array[]): Uint8Array {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0))
  let at = 0
  for (const p of parts) {
    out.set(p, at)
    at += p.length
  }
  return out
}
