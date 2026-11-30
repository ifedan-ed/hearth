// Base64 as Hearth's API (Go's encoding of []byte) and Bitwarden's
// protocol write it: the standard alphabet, padded. One copy for every
// screen that carries bytes as text (Notes, encryption, Passwords).

export function toB64(b: Uint8Array): string {
  let s = ''
  // In slices: spreading a whole large buffer into one call overflows the stack.
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000))
  return btoa(s)
}

export function fromB64(s: string): Uint8Array {
  const bin = atob(s)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}
