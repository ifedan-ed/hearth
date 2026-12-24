// Talk's worker, its part for pictures sealed into a chat (a sticker, an
// xkcd comic): Hearth's sealed stream (docs/encryption.md) under a fresh
// file key, uploaded to the room; the key goes back to the page only to
// travel inside the sealed message. Imported by worker.ts on first use,
// after the crypto core has started there.
import { parseHeader, plainSize, streamHeader, WasmStream } from '../../crypt/pkg/hearth_crypt_wasm.js'

const CHUNK = 16

function b64(s: string): Uint8Array {
  return Uint8Array.from(atob(s), (c) => c.charCodeAt(0))
}
function tob64(b: Uint8Array): string {
  let s = ''
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000))
  return btoa(s)
}

// sealFile seals bytes in 64 KiB chunks and uploads them to the room.
export async function sealFile(a: { room: number; bytes: Uint8Array; csrf: string }) {
  const key = crypto.getRandomValues(new Uint8Array(32))
  const header = streamHeader(CHUNK, crypto.getRandomValues(new Uint8Array(16)))
  const s = new WasmStream(key, header)
  const parts: Uint8Array[] = [header]
  const size = 1 << CHUNK
  const n = Math.max(1, Math.ceil(a.bytes.length / size))
  for (let i = 0; i < n; i++) parts.push(s.sealChunk(i, i === n - 1, a.bytes.subarray(i * size, (i + 1) * size)))
  s.free()
  // As bytes, not a Blob: Safari's engine once sent a Blob just made in a
  // worker so that the server found no sealed file in it (422).
  const body = await new Blob(parts as BlobPart[]).arrayBuffer()
  const res = await fetch(`/api/v1/talk/rooms/${a.room}/attachments`, {
    method: 'POST', credentials: 'same-origin', body,
    headers: { 'X-CSRF-Token': a.csrf, 'Content-Type': 'application/octet-stream' },
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw Object.assign(new Error(data.message || 'The picture was not sent'), { code: data.code, status: res.status })
  const out = { id: data.id as number, key: tob64(key) }
  key.fill(0)
  return out
}

// openFile fetches a chat's sealed picture and opens it: its bytes, for a
// blob the page shows. A wrong key or changed bytes fail.
export async function openFile(a: { room: number; id: number; key: string }) {
  const res = await fetch(`/api/v1/talk/rooms/${a.room}/attachments/${a.id}`, { credentials: 'same-origin' })
  if (!res.ok) throw new Error('The picture is not there')
  const blob = new Uint8Array(await res.arrayBuffer())
  const h = JSON.parse(parseHeader(blob)) as { exp: number; headerLen: number; keyId?: string }
  if (h.keyId) throw new Error('Not a chat picture')
  const plain = plainSize(blob.length, h.exp, h.headerLen)
  const key = b64(a.key)
  const s = new WasmStream(key, blob.subarray(0, h.headerLen))
  const out = new Uint8Array(plain)
  const size = 1 << h.exp
  const n = Math.max(1, Math.ceil(plain / size))
  try {
    for (let i = 0, at = h.headerLen; i < n; i++) {
      const len = Math.min(size, plain - i * size) + 16
      out.set(s.openChunk(i, i === n - 1, blob.subarray(at, at + len)), i * size)
      at += len
    }
  } finally {
    s.free()
    key.fill(0)
  }
  return out
}
