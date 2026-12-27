// Talk's worker, its part for a device's first keys: opened with a passkey's
// secret instead of the sealed copy, that passkey's own wrap added, and the
// person's first keys made. Imported by worker.ts when needed, after the
// crypto core has started there.
import { WasmTalk, talkPrfUnwrap, talkPrfWrap } from '../../crypt/pkg/hearth_crypt_wasm.js'
import type { Device, Tools } from './worker'

// credHash is the SHA-256 (hex) of a credential id given in base64url.
async function credHash(t: Tools, id: string): Promise<string> {
  const raw = Uint8Array.from(atob(id.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((id.length + 3) % 4)), (c) => c.charCodeAt(0))
  return t.hex(new Uint8Array(await crypto.subtle.digest('SHA-256', raw)))
}

// A device with nothing kept, signed in with a passkey that gave its
// PRF secret: the passkey's own wrap opens the unlock key, and the
// sealed copy is never asked for. { ok: false } when this passkey has no
// wrap yet (the caller opens the sealed copy, then adds one).
export async function unlockPrf(t: Tools, a: { user: number; credentialId: string; output: Uint8Array }) {
  const res = await fetch('/api/v1/talk/identities', { credentials: 'same-origin' })
  if (!res.ok) return { ok: false, tag: '' }
  const k = await res.json() as { identities: Array<{ pgen: number; public: string; sealed: string }>; wraps: Array<{ credHash: string; wrap: string }>; tag: string }
  const hash = await credHash(t, a.credentialId)
  const w = k.wraps.find((x) => x.credHash === hash)
  if (!w) return { ok: false, tag: k.tag }
  const unlock = talkPrfUnwrap(a.output, t.b64(w.wrap), a.user)
  a.output.fill(0)
  await t.keep(a.user, k.tag, unlock, k.identities.map((i) => ({ pgen: i.pgen, public: t.b64(i.public), sealed: t.b64(i.sealed) })))
  return { ok: true, tag: k.tag }
}

// Adds the passkey's wrap of the unlock key this device holds, so the
// next sign-in with it opens everything on its own.
export async function addPrfWrap(t: Tools, dev: Device, a: { credentialId: string; output: Uint8Array; csrf: string }) {
  const unlock = await t.unseal(dev.key, dev.unlock)
  const hash = await credHash(t, a.credentialId)
  const raw = Uint8Array.from(hash.match(/../g)!, (h) => parseInt(h, 16))
  const wrap = talkPrfWrap(a.output, unlock, dev.user, raw)
  unlock.fill(0)
  a.output.fill(0)
  await t.post('/talk/unlock-wraps', a.csrf, { credHash: hash, wrap: t.tob64(wrap) })
  return {}
}

// The person's first Talk keys, made here and kept by the server; the
// unlock key goes along only when new keys keep the sealed copy.
export async function setup(t: Tools, a: { user: number; csrf: string; sealedCopy: boolean; tag: string }) {
  const unlock = crypto.getRandomValues(new Uint8Array(32))
  const r = new WasmTalk(a.user)
  const made = JSON.parse(r.createIdentity(unlock, a.user, 1)) as { public: string; sealed: string }
  r.free()
  await t.post('/talk/keys', a.csrf, { public: made.public, sealed: made.sealed, ...(a.sealedCopy ? { unlock: t.tob64(unlock) } : {}) })
  await t.keep(a.user, a.tag, unlock, [{ pgen: 1, public: t.b64(made.public), sealed: t.b64(made.sealed) }])
  return {}
}
