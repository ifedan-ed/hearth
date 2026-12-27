// Talk's crypto worker: the Rust core (WasmTalk, crypt/wasm) holding the
// person's Talk keys, and the device's keystore. Everything secret stays
// here: the unlock key and the room keys never reach the page. The page
// sends sealed bytes in and gets payloads out, or plain payloads in and
// sealed bytes out (docs/talk-format.md).
//
// The keystore is IndexedDB database "hearth-talk": the unlock key and
// every room key opened, each sealed with an AES-GCM key that WebCrypto
// made as not extractable, kept beside them. A reload or a new tab opens
// everything without asking the server; a new sign-in in this browser
// (another device tag) or a sign-out (the shell deletes the database)
// starts again from the server's sealed copy.
//
// The calls that fetch key material (unlock, setup) are made from here, so
// the server's answer with the unlock key is read by the worker alone.
//
// Not independently reviewed yet.
import init, { WasmTalk, talkPrfUnwrap, talkPrfWrap } from '../../crypt/pkg/hearth_crypt_wasm.js'
import wasmUrl from '../../crypt/pkg/hearth_crypt_wasm_bg.wasm?url'

import type { Rich } from './media/types'
import type { CallNotices } from './callnotice'
import { asTold, Kinds, type Told } from './kinds'
import { isPlain } from './plain'

const ready = init({ module_or_path: wasmUrl })

const DB = 'hearth-talk'
const enc = new TextEncoder()

type Sealed = { iv: Uint8Array; ct: Uint8Array }
type IdentityRec = { pgen: number; public: Uint8Array; sealed: Uint8Array }
type Device = { user: number; tag: string; key: CryptoKey; unlock: Sealed; identities: IdentityRec[]; keysTo: number }
type SignerRec = { key: Uint8Array; fingerprint: string }
// What the server sends (bytes in base64).
type RoomKey = { room: number; gen: number; wrap: string; creator: number; creatorPgen: number; commitment: string; signature: string }
type Signer = { user: number; pgen: number; key: string; fingerprint: string }
export type Sealedmsg = Told & { seq: number; body: string }
// payload: what the sender's device sealed (docs/talk-format.md,
// "Messages"); fields a reader does not know are kept and ignored.
export type Opened = { seq: number; room: number; ok: boolean; kind: number; ref: number; client: string; payload?: Payload }
export type Payload = { v?: number; text?: string; emoji?: string; on?: boolean; bot?: string; botName?: string; poll?: unknown; from?: string; guest?: boolean; failed?: boolean; for?: number; notice?: string; video?: boolean; n?: number; title?: string; reply?: { seq: number; from: string; text: string }; fwd?: { from?: unknown } } & Rich

let ring: WasmTalk | null = null
let device: Device | null = null
let dbp: Promise<IDBDatabase> | null = null
// remembered: each known person's fingerprint per key generation, as kept
// in the signers store (first sight wins; a change is reported).
const remembered = new Map<string, string>()
// Calls' media keys (docs/talk-format.md, "Calls"): taken out of the call
// notices as they open, by "room/seq", so a key never reaches the page;
// the page gets it only as a CryptoKey that cannot be exported (callKey),
// which it hands to LiveKit's frame encryption. pendingCall: keys this
// device just made, by the notice's client id, until the server numbers
// the notice.
const notices: CallNotices = { keys: new Map(), at: new Map() }
const pendingCall: CallNotices['keys'] = new Map()
// kinds: each room's kind as this device knows it (kinds.ts), never the
// server's word of the moment. Kept in the keystore's kv as "kind/<room>"
// (true: Standard); a room with keys in roomkeys is Encrypted whatever
// that says.
const kinds = new Kinds()
const kindKey = (room: number) => `kind/${room}`

function b64(s: string): Uint8Array {
  return Uint8Array.from(atob(s), (c) => c.charCodeAt(0))
}
function tob64(b: Uint8Array): string {
  let s = ''
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000))
  return btoa(s)
}
function hex(b: Uint8Array): string {
  return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}

// --------------------------------------------------------------- keystore --

function db(): Promise<IDBDatabase> {
  dbp ??= new Promise((resolve, reject) => {
    const r = indexedDB.open(DB, 1)
    r.onupgradeneeded = () => {
      const d = r.result
      d.createObjectStore('kv')
      d.createObjectStore('roomkeys')
      d.createObjectStore('signers')
      d.createObjectStore('outbox')
    }
    r.onsuccess = () => resolve(r.result)
    r.onerror = () => reject(r.error)
  })
  return dbp
}

function req<T>(r: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result)
    r.onerror = () => reject(r.error)
  })
}

async function store(name: string, mode: IDBTransactionMode = 'readonly') {
  return (await db()).transaction(name, mode).objectStore(name)
}

async function all<T>(name: string): Promise<Array<[string, T]>> {
  const s = await store(name)
  const [keys, values] = await Promise.all([req(s.getAllKeys()), req(s.getAll())])
  return keys.map((k, i) => [String(k), values[i] as T])
}

async function seal(key: CryptoKey, plain: Uint8Array): Promise<Sealed> {
  const iv = crypto.getRandomValues(new Uint8Array(12))
  return { iv, ct: new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, plain as Uint8Array<ArrayBuffer>)) }
}

async function unseal(key: CryptoKey, s: Sealed): Promise<Uint8Array> {
  return new Uint8Array(await crypto.subtle.decrypt({ name: 'AES-GCM', iv: s.iv as Uint8Array<ArrayBuffer> }, key, s.ct as Uint8Array<ArrayBuffer>))
}

// wipe forgets everything this browser kept of Talk.
async function wipe() {
  remembered.clear()
  kinds.clear()
  notices.keys.clear()
  notices.at.clear()
  pendingCall.clear()
  ring?.free()
  ring = null
  device = null
  const d = await db()
  const t = d.transaction(['kv', 'roomkeys', 'signers', 'outbox'], 'readwrite')
  for (const n of ['kv', 'roomkeys', 'signers', 'outbox']) t.objectStore(n).clear()
  await new Promise((resolve, reject) => {
    t.oncomplete = resolve
    t.onerror = () => reject(t.error)
  })
}

// keep opens the person's identities with the unlock key into a new ring
// and writes the device record.
async function keep(user: number, tag: string, unlock: Uint8Array, identities: IdentityRec[]) {
  await ready
  const r = new WasmTalk(user)
  for (const id of identities) r.openIdentity(unlock, id.sealed, id.public, user, id.pgen)
  const key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'])
  const dev: Device = { user, tag, key, unlock: await seal(key, unlock), identities, keysTo: 0 }
  unlock.fill(0)
  await wipe()
  await req((await store('kv', 'readwrite')).put(dev, 'device'))
  ring = r
  device = dev
  for (const id of identities) ring.addSigner(user, id.pgen, id.public.subarray(5 + 1216))
}

async function post(path: string, csrf: string, body?: unknown) {
  const res = await fetch('/api/v1' + path, {
    method: 'POST', credentials: 'same-origin',
    headers: { 'X-CSRF-Token': csrf, ...(body ? { 'Content-Type': 'application/json' } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw Object.assign(new Error(data.message || 'Talk could not open your messages'), { code: data.code, status: res.status })
  return data
}

// credHash is the SHA-256 (hex) of a credential id given in base64url.
async function credHash(id: string): Promise<string> {
  const raw = Uint8Array.from(atob(id.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((id.length + 3) % 4)), (c) => c.charCodeAt(0))
  return hex(new Uint8Array(await crypto.subtle.digest('SHA-256', raw)))
}

// sealAs writes a message as the person: in the clear (generation 0) only
// in a room this device knows as Standard, where kinds.seal refuses any
// other; sealed by the core otherwise.
function sealAs(kind: number, room: number, gen: number, ref: number, client: Uint8Array, payload: unknown): Uint8Array {
  if (gen === 0) return kinds.seal({ kind, room, sender: device!.user, ref, client }, payload)
  return need().seal(kind, room, gen, ref, client, enc.encode(JSON.stringify(payload)))
}

function need(): WasmTalk {
  if (!ring) throw new Error('Talk is not open on this device')
  return ring
}

const calls = {
  // Opens what this browser kept, if it was kept for this person:
  // { ready, tag, keysTo }.
  async start(a: { user: number }) {
    await ready
    const dev = (await req((await store('kv')).get('device'))) as Device | undefined
    if (!dev || dev.user !== a.user) return { ready: false, tag: '', keysTo: 0 }
    try {
      const unlock = await unseal(dev.key, dev.unlock)
      const r = new WasmTalk(a.user)
      for (const id of dev.identities) r.openIdentity(unlock, id.sealed, id.public, a.user, id.pgen)
      unlock.fill(0)
      for (const id of dev.identities) r.addSigner(a.user, id.pgen, id.public.subarray(5 + 1216))
      const [keys, signers] = await Promise.all([all<Sealed>('roomkeys'), all<SignerRec>('signers')])
      const kv = await store('kv')
      const kept = IDBKeyRange.bound('kind/', 'kind0', false, true)
      const [rooms, std] = await Promise.all([req(kv.getAllKeys(kept)), req(kv.getAll(kept))])
      rooms.forEach((k, i) => kinds.learn(Number(String(k).slice(5)), std[i] === true))
      for (const [k, s] of signers) {
        const [u, p] = k.split('/').map(Number)
        r.addSigner(u, p, s.key)
        remembered.set(k, s.fingerprint)
      }
      const opened = await Promise.all(keys.map(async ([k, s]) => [k, await unseal(dev.key, s)] as const))
      for (const [k, raw] of opened) {
        const [room, gen] = k.split('/').map(Number)
        r.addRoomKey(room, gen, raw)
        kinds.hold(room)
        raw.fill(0)
      }
      ring = r
      device = dev
      return { ready: true, tag: dev.tag, keysTo: dev.keysTo }
    } catch {
      await wipe()
      return { ready: false, tag: '', keysTo: 0 }
    }
  },

  // A device with nothing kept: the unlock key from Hearth's sealed copy.
  async unlock(a: { user: number; csrf: string }) {
    const u = await post('/talk/unlock', a.csrf)
    const ids: IdentityRec[] = u.identities.map((i: { pgen: number; public: string; sealed: string }) => ({ pgen: i.pgen, public: b64(i.public), sealed: b64(i.sealed) }))
    await keep(a.user, u.tag, b64(u.unlock), ids)
    return { tag: u.tag }
  },

  // A device with nothing kept, signed in with a passkey that gave its
  // PRF secret: the passkey's own wrap opens the unlock key, and the
  // sealed copy is never asked for. { ok: false } when this passkey has no
  // wrap yet (the caller opens the sealed copy, then adds one).
  async unlockPrf(a: { user: number; credentialId: string; output: Uint8Array }) {
    await ready
    const res = await fetch('/api/v1/talk/identities', { credentials: 'same-origin' })
    if (!res.ok) return { ok: false, tag: '' }
    const k = await res.json() as { identities: Array<{ pgen: number; public: string; sealed: string }>; wraps: Array<{ credHash: string; wrap: string }>; tag: string }
    const hash = await credHash(a.credentialId)
    const w = k.wraps.find((x) => x.credHash === hash)
    if (!w) return { ok: false, tag: k.tag }
    const unlock = talkPrfUnwrap(a.output, b64(w.wrap), a.user)
    a.output.fill(0)
    await keep(a.user, k.tag, unlock, k.identities.map((i) => ({ pgen: i.pgen, public: b64(i.public), sealed: b64(i.sealed) })))
    return { ok: true, tag: k.tag }
  },

  // Adds the passkey's wrap of the unlock key this device holds, so the
  // next sign-in with it opens everything on its own.
  async addPrfWrap(a: { credentialId: string; output: Uint8Array; csrf: string }) {
    const dev = device
    if (!dev) return {}
    const unlock = await unseal(dev.key, dev.unlock)
    const hash = await credHash(a.credentialId)
    const raw = Uint8Array.from(hash.match(/../g)!, (h) => parseInt(h, 16))
    const wrap = talkPrfWrap(a.output, unlock, dev.user, raw)
    unlock.fill(0)
    a.output.fill(0)
    await post('/talk/unlock-wraps', a.csrf, { credHash: hash, wrap: tob64(wrap) })
    return {}
  },

  // The person's first Talk keys, made here and kept by the server; the
  // unlock key goes along only when new keys keep the sealed copy.
  async setup(a: { user: number; csrf: string; sealedCopy: boolean; tag: string }) {
    await ready
    const unlock = crypto.getRandomValues(new Uint8Array(32))
    const r = new WasmTalk(a.user)
    const made = JSON.parse(r.createIdentity(unlock, a.user, 1)) as { public: string; sealed: string }
    r.free()
    await post('/talk/keys', a.csrf, { public: made.public, sealed: made.sealed, ...(a.sealedCopy ? { unlock: tob64(unlock) } : {}) })
    await keep(a.user, a.tag, unlock, [{ pgen: 1, public: b64(made.public), sealed: b64(made.sealed) }])
    return {}
  },

  // People's signing keys from the server. A key that differs from the
  // one this device remembers for the same person and generation is
  // taken (Talk never blocks) and reported, for the room's details.
  async signers(a: { signers: Signer[] }) {
    const r = need()
    const changed: Array<{ user: number; pgen: number }> = []
    const fresh: Array<[string, SignerRec]> = []
    for (const g of a.signers) {
      const k = `${g.user}/${g.pgen}`
      const before = remembered.get(k)
      if (before === g.fingerprint) continue
      if (before !== undefined) changed.push({ user: g.user, pgen: g.pgen })
      const key = b64(g.key)
      r.addSigner(g.user, g.pgen, key)
      remembered.set(k, g.fingerprint)
      fresh.push([k, { key, fingerprint: g.fingerprint }])
    }
    // One write, only for keys not seen before: a message from someone
    // known costs no IndexedDB at all.
    if (fresh.length) {
      const st = await store('signers', 'readwrite')
      for (const [k, v] of fresh) st.put(v, k)
      await new Promise((resolve, reject) => {
        st.transaction.oncomplete = resolve
        st.transaction.onerror = () => reject(st.transaction.error)
      })
    }
    return { changed }
  },

  // Room keys the device lacked: each generation's signature checked, the
  // wrap opened and matched to its commitment, then kept sealed. keysTo is
  // remembered only once all are kept.
  async keys(a: { keys: RoomKey[]; keysTo: number }) {
    const r = need()
    const dev = device!
    const failed: Array<{ room: number; gen: number }> = []
    const kept: Array<[string, Sealed]> = []
    for (const k of a.keys) {
      try {
        const raw = r.openGeneration(b64(k.wrap), k.room, k.gen, k.creator, k.creatorPgen, b64(k.commitment), b64(k.signature))
        kept.push([`${k.room}/${k.gen}`, await seal(dev.key, raw)])
        kinds.hold(k.room)
        raw.fill(0)
      } catch {
        failed.push({ room: k.room, gen: k.gen })
      }
    }
    const d = await db()
    const t = d.transaction(['roomkeys', 'kv'], 'readwrite')
    for (const [k, s] of kept) t.objectStore('roomkeys').put(s, k)
    dev.keysTo = Math.max(dev.keysTo, a.keysTo)
    t.objectStore('kv').put(dev, 'device')
    await new Promise((resolve) => (t.oncomplete = resolve))
    return { failed, keysTo: dev.keysTo }
  },

  // The rooms of the person's list with the kind the server gives each:
  // a room not seen before is learned and kept (unless another tab kept
  // it, or keys of it, first: then that holds). Gives the rooms that are
  // Standard on this device, which is what the page goes by.
  async rooms(a: { rooms: Array<{ id: number; standard: boolean }> }): Promise<number[]> {
    const fresh = a.rooms.filter((r) => !kinds.known(r.id))
    if (fresh.length) {
      const t = (await db()).transaction(['kv', 'roomkeys'], 'readwrite')
      const kv = t.objectStore('kv')
      // Every step inside the requests' own handlers, so the one
      // transaction reads and writes each room (WebKit closes one that
      // waits on anything else).
      for (const r of fresh) {
        const held = t.objectStore('roomkeys').getKey(IDBKeyRange.bound(`${r.id}/`, `${r.id}0`, false, true))
        held.onsuccess = () => {
          if (held.result !== undefined) return kinds.hold(r.id)
          const had = kv.get(kindKey(r.id))
          had.onsuccess = () => {
            if (had.result === undefined) kv.put(r.standard, kindKey(r.id))
            kinds.learn(r.id, (had.result as boolean | undefined) ?? r.standard)
          }
        }
      }
      await new Promise((resolve, reject) => {
        t.oncomplete = resolve
        t.onerror = t.onabort = () => reject(t.error)
      })
    }
    return a.rooms.filter((r) => kinds.standard(r.id)).map((r) => r.id)
  },

  // Opens messages: one in the clear is read here, in a room known as
  // Standard only (kinds.ts; anywhere else it does not open, so neither
  // its words nor a call's key in it are taken); the sealed ones in one
  // crossing into the core. One whose own header does not say what the
  // server says of it does not open either (kinds.ts asTold). room: the
  // chat they were asked for, where all are of one.
  async open(a: { messages: Sealedmsg[]; room?: number }): Promise<Opened[]> {
    const messages = a.messages.map((m) => ({ ...m, room: a.room ?? m.room }))
    const bodies = messages.map((m) => b64(m.body))
    const told = bodies.map((b, i) => asTold(b, messages[i]))
    const sealed = bodies.map((b, i) => [b, i] as const).filter(([b, i]) => told[i] && !isPlain(b))
    type Res = { k?: number; r?: number; p?: Opened['payload'] & { key?: string }; e?: string }
    const res: Res[] = bodies.map((b, i) => {
      if (!told[i]) return { e: 'bad' }
      if (!isPlain(b)) return {}
      const o = kinds.open(messages[i].room, b)
      return o ? { k: o.head.kind, r: o.head.ref, p: o.payload as Res['p'] } : { e: 'bad' }
    })
    if (sealed.length) {
      const r = need()
      const size = sealed.reduce((n, [b]) => n + b.length, 0)
      const buf = new Uint8Array(size)
      let at = 0
      for (const [b] of sealed) {
        buf.set(b, at)
        at += b.length
      }
      const got = JSON.parse(r.openMany(buf, Uint32Array.from(sealed, ([b]) => b.length))) as Res[]
      sealed.forEach(([, i], j) => (res[i] = got[j]))
    }
    // A call's key is taken out here (callnotice.ts, in callcrypt.ts's chunk).
    for (const [i, x] of res.entries()) {
      if (x.k !== 5 || typeof x.p?.key !== 'string') continue
      const { room, seq } = messages[i]
      if (!(await import('./callcrypt')).take(notices, room, seq, hex(bodies[i].subarray(38, 54)), x.r ?? 0, x.p, b64(x.p.key))) res[i] = { e: 'bad' }
      delete x.p.key
    }
    return res.map((x, i) => ({
      seq: messages[i].seq, room: messages[i].room, ok: !x.e, kind: x.k ?? 0, ref: x.r ?? 0,
      client: bodies[i].length >= 54 ? hex(bodies[i].subarray(38, 54)) : '', payload: x.p,
    }))
  },

  // Seals a payload as the person: the sealed bytes and the client id.
  // Generation 0 is a Standard room's, written in the clear.
  async seal(a: { room: number; gen: number; kind: number; ref: number; payload: unknown; client?: string }) {
    const client = a.client ? Uint8Array.from(a.client.match(/../g)!, (h) => parseInt(h, 16)) : crypto.getRandomValues(new Uint8Array(16))
    return { body: tob64(sealAs(a.kind, a.room, a.gen, a.ref, client, a.payload)), client: hex(client) }
  },

  // Calls' keys (callcrypt.ts, its own chunk inside the worker, fetched
  // on the first call): a new key sealed into a call's notice, and a
  // notice's key handed out as a key that cannot be exported.
  async callSeal(a: { room: number; gen: number; ref: number; payload: { notice: 'call' | 'callkey'; video?: boolean; n?: number } }) {
    return (await import('./callcrypt')).callSeal(kit(), a)
  },
  async callKey(a: { room: number; seq: number; start: number; client?: string }): Promise<{ key: CryptoKey; n: number }> {
    return (await import('./callcrypt')).callKey(kit(), a)
  },

  // A new generation of a room, wrapped for each member's public bundle,
  // and kept: what goes with the message that starts it.
  async generate(a: { room: number; gen: number; members: Array<{ user: number; public: string }> }) {
    const r = need()
    const g = JSON.parse(r.newGeneration(a.room, a.gen)) as { key: string; commitment: string; signature: string }
    const wraps = a.members.map((m) => ({ user: m.user, wrap: tob64(r.wrapFor(b64(m.public), a.room, a.gen)) }))
    const raw = b64(g.key)
    // Sealed before the transaction opens: a transaction that waits on
    // anything but its own requests closes (WebKit is strict about it).
    const kept = await seal(device!.key, raw)
    raw.fill(0)
    await req((await store('roomkeys', 'readwrite')).put(kept, `${a.room}/${a.gen}`))
    kinds.hold(a.room)
    return { gen: a.gen, commitment: g.commitment, signature: g.signature, wraps }
  },

  // Every generation of a room this device holds, wrapped for someone (a
  // new member, a pending one). Null when one is missing here.
  async wrapAll(a: { room: number; gens: number; public: string }) {
    const r = need()
    const pub = b64(a.public)
    const out: Array<{ gen: number; wrap: string }> = []
    for (let g = 1; g <= a.gens; g++) {
      if (!r.hasRoomKey(a.room, g)) return null
      out.push({ gen: g, wrap: tob64(r.wrapFor(pub, a.room, g)) })
    }
    return out
  },

  // Joining an open conversation and keeping its sealed copy: joincrypt.ts,
  // its own chunk inside the worker, fetched on first use.
  async join(a: { room?: number; token?: string; csrf: string }) {
    return (await import('./joincrypt')).join(kit(), a)
  },
  async putCopies(a: { room: number; gens: number[]; csrf: string }) {
    return (await import('./joincrypt')).putCopies(kit(), a)
  },

  // The outbox: sealed messages not yet taken by the server, kept so a
  // reload or a lost connection sends them later.
  async outboxPut(a: { client: string; room: number; body: string; at: number; media?: string }) {
    await req((await store('outbox', 'readwrite')).put(a, a.client))
  },
  async outboxDelete(a: { client: string }) {
    await req((await store('outbox', 'readwrite')).delete(a.client))
  },
  async outboxAll() {
    return (await all<{ client: string; room: number; body: string; at: number; media?: string }>('outbox')).map(([, v]) => v)
  },

  async wipe() {
    await wipe()
  },

  // Pictures sealed into a chat and opened from it: filecrypt.ts, its own
  // chunk inside the worker, fetched on the first sticker or comic.
  async sealFile(a: { room: number; bytes: Uint8Array; csrf: string }) {
    await ready
    return (await import('./filecrypt')).sealFile(a)
  },
  async openFile(a: { room: number; id: number; key: string }) {
    await ready
    return (await import('./filecrypt')).openFile(a)
  },
}

// kit is what joincrypt.ts works with: the keyring, the device's keys and
// the keystore, as this worker holds them.
function kit() {
  return { ring: need(), device: device!, sealAs, seal, store, post, b64, tob64, hex, signers: calls.signers, open: calls.open, callKeys: notices.keys, pendingCall, kinds }
}
export type Kit = ReturnType<typeof kit>

export type Calls = typeof calls

self.onmessage = async (e: MessageEvent<{ id: number; name: keyof Calls; args: unknown }>) => {
  const { id, name, args } = e.data
  try {
    const fn = calls[name] as (a: unknown) => Promise<unknown>
    self.postMessage({ id, ok: true, value: await fn(args) })
  } catch (err) {
    const x = err as { message?: string; code?: string; status?: number }
    self.postMessage({ id, ok: false, error: x.message ?? String(err), code: x.code, status: x.status })
  }
}
