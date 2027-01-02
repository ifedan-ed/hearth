// The encryption worker: the Rust core (crypt/wasm, built into ./pkg by
// scripts/build-crypt.sh) and, once someone unlocks, their private keys,
// which stay in this worker's memory only: never posted back to the page,
// never stored. A reload means unlocking again.
//
// Files are sealed in the core's stream format (docs/encryption.md) with
// the bulk AES-GCM done by WebCrypto, which uses the processor's AES
// instructions; the core gives the header, the payload key and each
// chunk's nonce. The core's own AES (WebAssembly, no hardware
// instructions) is used only by the speed comparison, `bench`.
//
// Not independently reviewed yet.
import init, * as core from './pkg/hearth_crypt_wasm.js'
import wasmUrl from './pkg/hearth_crypt_wasm_bg.wasm?url'

// The core, asked for again by the next call when it could not be loaded.
let failed = false
const load = () => {
  failed = false
  return init({ module_or_path: wasmUrl }).catch(() => {
    failed = true
    throw new Error('The encryption part of Hearth could not be loaded')
  })
}
let ready = load()

// New files: 1 MiB chunks (docs/encryption.md). The file is read in
// groups of GROUP chunks (one read of a Blob crosses to the browser
// process, so few large reads are much faster than many small ones), with
// the next group read while this one is sealed.
const EXP = 20
const CHUNK = 1 << EXP
const TAG = 16
const GROUP = 16

type Me = { public: Uint8Array; private: Uint8Array; fingerprint: string }
let me: Me | null = null

function needMe(): Me {
  if (!me) throw new Error('Locked: unlock your encryption keys first')
  return me
}

// Created is what the server keeps of new keys, plus the recovery key to
// show once.
type Created = { public: string; fingerprint: string; sealedPrivate: string; passWrap: string; recoveryWrap: string; recoveryKey: string }
type Account = { public: Uint8Array; sealedPrivate: Uint8Array; passWrap: Uint8Array; recoveryWrap: Uint8Array }

function remember(pub: Uint8Array, priv: Uint8Array) {
  me = { public: pub, private: priv, fingerprint: core.fingerprint(pub) }
  return { fingerprint: me.fingerprint }
}

const calls = {
  // Fails when the core is not there: what a later refusal means is then
  // the core's own.
  async ready() {
    await ready
  },
  // Makes new keys under a passphrase. They are not this worker's until
  // the server has them and they are unlocked.
  async create(a: { passphrase: string }): Promise<Created> {
    await ready
    return JSON.parse(core.accountCreate(a.passphrase)) as Created
  },
  async unlock(a: Omit<Account, 'recoveryWrap'> & { passphrase: string }) {
    await ready
    return remember(a.public, core.accountUnlock(a.public, a.sealedPrivate, a.passWrap, a.passphrase))
  },
  async unlockRecovery(a: Omit<Account, 'passWrap'> & { recoveryKey: string }) {
    await ready
    return remember(a.public, core.accountUnlockRecovery(a.public, a.sealedPrivate, a.recoveryWrap, a.recoveryKey))
  },
  // A new passphrase wrap, proven by the old passphrase or the recovery key.
  async changePassphrase(a: Account & { old?: string; recoveryKey?: string; next: string }) {
    await ready
    if (a.recoveryKey) return core.accountResetPassphrase(a.public, a.sealedPrivate, a.recoveryWrap, a.recoveryKey, a.next)
    return core.accountChangePassphrase(a.public, a.sealedPrivate, a.passWrap, a.old ?? '', a.next)
  },
  async lock() {
    if (me) me.private.fill(0)
    me = null
  },
  async status() {
    return { unlocked: me !== null, fingerprint: me?.fingerprint ?? '' }
  },
  async fingerprint(a: { public: Uint8Array }) {
    await ready
    return core.fingerprint(a.public)
  },
  async randomKey() {
    await ready
    return core.randomKey()
  },
  async wrapFor(a: { public: Uint8Array; key: Uint8Array; folder: string; gen: number }) {
    await ready
    return core.wrapKey(a.public, a.key, core.folderContext(a.folder, a.gen))
  },
  async unwrap(a: { wrapped: Uint8Array; folder: string; gen: number }) {
    await ready
    return core.unwrapKey(needMe().private, a.wrapped, core.folderContext(a.folder, a.gen))
  },
  // Seals and signs folder metadata as the unlocked person.
  async sealMetadata(a: { draft: string; entries: string; folderKey: Uint8Array }) {
    await ready
    return core.metadataSeal(a.draft, a.entries, a.folderKey, needMe().private)
  },
  async signer(a: { envelope: string }) {
    await ready
    return core.metadataSigner(a.envelope)
  },
  // Verifies metadata (signer, signature, folder, counter) and gives its
  // body; with a folder key also its entries.
  async openMetadata(a: { envelope: string; signerPublic: Uint8Array; folder: string; minCounter: number }) {
    await ready
    return core.metadataOpen(a.envelope, a.signerPublic, a.folder, a.minCounter)
  },
  async decryptMetadata(a: { envelope: string; signerPublic: Uint8Array; folder: string; minCounter: number; folderKey: Uint8Array }) {
    await ready
    return core.metadataDecrypt(a.envelope, a.signerPublic, a.folder, a.minCounter, a.folderKey)
  },
  async encryptBlob(a: { blob: Blob; fileKey: Uint8Array }) {
    await ready
    return encrypt(a.blob, a.fileKey)
  },
  async decryptBlob(a: { blob: Blob; fileKey: Uint8Array; type?: string }) {
    await ready
    return decrypt(a.blob, a.fileKey, a.type)
  },
  // Fetches a sealed file (same origin, the person's own session) and
  // opens it.
  async decryptUrl(a: { url: string; fileKey: Uint8Array; type?: string }) {
    await ready
    const res = await fetch(a.url, { credentials: 'same-origin' })
    if (!res.ok) throw new Error(`Download failed (${res.status})`)
    return decrypt(await res.blob(), a.fileKey, a.type)
  },
  // Argon2id at the caller's parameters (Passwords' master key,
  // screens/passwords/bw/kdf.ts); the key goes back to the page, which
  // asked for it. Nothing of it stays here.
  async argon2id(a: { password: Uint8Array; salt: Uint8Array; memoryKiB: number; passes: number; lanes: number }) {
    await ready
    return core.argon2id(a.password, a.salt, a.memoryKiB, a.passes, a.lanes)
  },
  async bench(a: { mib: number }) {
    await ready
    return bench(a.mib)
  },

  // ---------------------------------------------------------- links --
  // End-to-end public links (docs/encryption.md, "Public links (end to
  // end)"). The maker's side: new secrets, the manifest sealed, the keep.
  async linkNew(a: { password?: string }) {
    await ready
    return JSON.parse(core.linkNew(a.password || undefined)) as { fragment: string; salt?: string; key: string; verifier: string }
  },
  async linkSeal(a: { key: Uint8Array; token: string; manifest: string }) {
    await ready
    return core.linkSealManifest(a.key, a.token, a.manifest)
  },
  async linkKeep(a: { folderKey: Uint8Array; folder: string; gen: number; token: string; fragment: string; key: Uint8Array }) {
    await ready
    return core.linkSealKeep(a.folderKey, a.folder, a.gen, a.token, a.fragment, a.key)
  },
  async linkOpenKeep(a: { folderKey: Uint8Array; folder: string; gen: number; token: string; sealed: Uint8Array }) {
    await ready
    return JSON.parse(core.linkOpenKeep(a.folderKey, a.folder, a.gen, a.token, a.sealed)) as { fragment: string; key: string }
  },
  // The visitor's side: the key from the fragment (and password), the
  // proof sent once (the server answers with the sealed manifest and the
  // cookie its reads need), the manifest opened for the page.
  async linkUnlock(a: { token: string; fragment: string; password?: string; salt?: Uint8Array }) {
    await ready
    let key: Uint8Array
    try {
      key = core.linkKey(a.fragment, a.password ?? undefined, a.password ? a.salt : undefined)
    } catch {
      throw new LinkFault('link_address', 'This link is not complete')
    }
    // referrerPolicy: a request under "no-referrer" (the link page's)
    // carries Origin: null, which the API refuses as another site's; this
    // same-origin one says its origin (a Referer never has a fragment).
    const res = await fetch(`/api/v1/elink/${encodeURIComponent(a.token)}/unlock`, {
      method: 'POST', credentials: 'same-origin', referrerPolicy: 'same-origin', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ proof: b64out(core.linkProof(key)) }),
    })
    if (!res.ok) {
      const p = await res.json().catch(() => ({})) as { code?: string; detail?: string; message?: string }
      throw new LinkFault(p.code ?? 'error', p.message ?? p.detail ?? `The link did not open (${res.status})`)
    }
    const body = await res.json() as { manifest: string }
    let manifest: string
    try {
      manifest = core.linkOpenManifest(key, a.token, b64(body.manifest))
    } catch {
      throw new LinkFault('link_manifest', 'The link does not open: it was changed or damaged')
    }
    key.fill(0)
    return manifest
  },
  // A whole file below an unlocked link, opened (images, PDFs, text,
  // downloads).
  async linkFile(a: { token: string; path: string; fileKey: Uint8Array; type?: string }) {
    await ready
    const res = await fetch(linkContent(a.token, a.path), { credentials: 'same-origin' })
    if (!res.ok) throw new LinkFault('error', `Download failed (${res.status})`)
    return decrypt(await res.blob(), a.fileKey, a.type)
  },
  // Part of a sealed file at an address of this origin (a folder's or an
  // unlocked link's), for the video relay (public/elink-sw.js): only the
  // sealed chunks the range touches are fetched and opened. end -1: as far
  // as one answer goes (RANGE_MAX).
  async range(a: { url: string; fileKey: Uint8Array; start: number; end: number }) {
    await ready
    return range(a.url, a.fileKey, a.start, a.end)
  },
}

// LinkFault is a refusal with its code kept, so the page can tell a wrong
// password from a revoked link or a damaged file (client.ts, faultOf).
class LinkFault extends Error {
  constructor(public code: string, message: string) {
    super(`${code}: ${message}`)
  }
}

// DAMAGED is said of any file that does not authenticate, whichever part
// of it (or its key) is wrong.
const DAMAGED = 'The file does not open: it was changed or damaged, or the key is wrong'

// headerOf reads a sealed file's header and, from the sealed size, the
// size of what is inside.
function headerOf(head: Uint8Array, sealed: number) {
  let h: { exp: number; headerLen: number; keyId?: string }
  let plain: number
  try {
    h = JSON.parse(core.parseHeader(head)) as typeof h
    plain = core.plainSize(sealed, h.exp, h.headerLen) // throws on an impossible size
  } catch {
    throw new LinkFault('damaged', DAMAGED)
  }
  if (h.keyId) throw new LinkFault('damaged', 'Not an end-to-end file')
  return { exp: h.exp, headerLen: h.headerLen, header: head.slice(0, h.headerLen), plain }
}

const linkContent = (token: string, path: string) => `/api/v1/elink/${encodeURIComponent(token)}/content?path=${encodeURIComponent(path)}`

// A sealed file's facts, read once per file from its first bytes and the
// size the server gives. Kept by address: one that can change names its
// version in it (e2ee.ts, sealedAt).
type Remote = { header: Uint8Array; exp: number; headerLen: number; plain: number; sealed: number; key: CryptoKey }
const remotes = new Map<string, Promise<Remote>>()

// remote reads a sealed file's header (the first 100 bytes hold any
// header) and its sealed size from the answer's Content-Range.
function remote(url: string, fileKey: Uint8Array): Promise<Remote> {
  let r = remotes.get(url)
  if (!r) {
    r = (async () => {
      const res = await fetch(url, { credentials: 'same-origin', headers: { Range: 'bytes=0-99' } })
      if (!res.ok) throw new LinkFault('error', `Download failed (${res.status})`)
      const head = new Uint8Array(await res.arrayBuffer())
      const total = Number(/\/(\d+)$/.exec(res.headers.get('Content-Range') ?? '')?.[1] ?? head.length)
      const h = headerOf(head, total)
      const key = await crypto.subtle.importKey('raw', core.payloadKey(fileKey, h.header) as BufferSource, 'AES-GCM', false, ['decrypt'])
      return { ...h, sealed: total, key }
    })()
    r.catch(() => remotes.delete(url))
    remotes.set(url, r)
  }
  return r
}

// RANGE_MAX bounds one answer to the video relay: a few chunks, so a seek
// answers fast and the player asks for the next part itself.
const RANGE_MAX = 4 * CHUNK

// range opens plaintext bytes [start, end] of a sealed file.
async function range(url: string, fileKey: Uint8Array, start: number, end: number) {
  const f = await remote(url, fileKey)
  const c = 2 ** f.exp
  if (f.plain === 0) return { start: 0, total: 0, bytes: new ArrayBuffer(0) }
  if (start >= f.plain) throw new LinkFault('range', 'Out of range')
  const stop = Math.min(f.plain - 1, end < 0 ? start + RANGE_MAX - 1 : end, start + RANGE_MAX - 1)
  const chunks = Math.max(1, Math.ceil(f.plain / c))
  const first = Math.floor(start / c)
  const last = Math.floor(stop / c)
  const at = (i: number) => f.headerLen + i * (c + TAG)
  const res = await fetch(url, { credentials: 'same-origin', headers: { Range: `bytes=${at(first)}-${Math.min(f.sealed, at(last + 1)) - 1}` } })
  if (!res.ok) throw new LinkFault('error', `Download failed (${res.status})`)
  const buf = await res.arrayBuffer()
  const parts = await Promise.all(Array.from({ length: last - first + 1 }, (_, k) => {
    const i = first + k
    const off = at(i) - at(first)
    const sealed = new Uint8Array(buf, off, Math.min(c + TAG, buf.byteLength - off))
    return crypto.subtle.decrypt({ name: 'AES-GCM', iv: core.chunkNonce(i, i === chunks - 1) as BufferSource, additionalData: f.header as BufferSource, tagLength: 128 }, f.key, sealed)
      .catch(() => { throw new LinkFault('damaged', DAMAGED) })
  }))
  const out = new Uint8Array(stop - start + 1)
  let pos = 0
  for (let k = 0; k < parts.length; k++) {
    const p = new Uint8Array(parts[k])
    const from = k === 0 ? start - first * c : 0
    const to = Math.min(p.length, stop - (first + k) * c + 1)
    out.set(p.subarray(from, to), pos)
    pos += to - from
  }
  return { start, total: f.plain, bytes: out.buffer }
}

function b64out(b: Uint8Array): string {
  let s = ''
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000))
  return btoa(s)
}

export type Calls = typeof calls

self.onmessage = async (e: MessageEvent<{ id: number; name: keyof Calls; args: never }>) => {
  const { id, name, args } = e.data
  if (failed) ready = load()
  try {
    const value = await (calls[name] as (a: unknown) => Promise<unknown>)(args)
    self.postMessage({ id, ok: true, value })
  } catch (err) {
    self.postMessage({ id, ok: false, error: err instanceof Error ? err.message : String(err) })
  }
}

function b64(s: string): Uint8Array {
  const bin = atob(s)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

// groups runs job over chunk groups [first, end) of a file of `chunks`
// chunks, reading each group's bytes (read gives them) while the
// previous group is still being worked on.
async function groups(chunks: number, read: (first: number, end: number) => Promise<ArrayBuffer>, job: (buf: ArrayBuffer, first: number, end: number) => Promise<void>) {
  let ahead = read(0, Math.min(GROUP, chunks))
  for (let first = 0; first < chunks; first += GROUP) {
    const end = Math.min(chunks, first + GROUP)
    const buf = await ahead
    if (end < chunks) ahead = read(end, Math.min(chunks, end + GROUP))
    await job(buf, first, end)
  }
}

// encrypt seals a blob: the header, then each 1 MiB chunk by WebCrypto.
async function encrypt(blob: Blob, fileKey: Uint8Array): Promise<Blob> {
  const header = core.streamHeader(EXP, crypto.getRandomValues(new Uint8Array(16)))
  const key = await crypto.subtle.importKey('raw', core.payloadKey(fileKey, header) as BufferSource, 'AES-GCM', false, ['encrypt'])
  const n = blob.size
  const chunks = Math.max(1, Math.ceil(n / CHUNK))
  const parts: BlobPart[] = new Array(chunks + 1)
  parts[0] = header as BlobPart
  await groups(chunks, (a, b) => blob.slice(a * CHUNK, Math.min(n, b * CHUNK)).arrayBuffer(), async (buf, first, end) => {
    const jobs = []
    for (let i = first; i < end; i++) {
      const plain = new Uint8Array(buf, (i - first) * CHUNK, Math.min(CHUNK, n - i * CHUNK))
      const iv = core.chunkNonce(i, i === chunks - 1)
      jobs.push(crypto.subtle.encrypt({ name: 'AES-GCM', iv: iv as BufferSource, additionalData: header as BufferSource, tagLength: 128 }, key, plain)
        .then((c) => { parts[i + 1] = c }))
    }
    await Promise.all(jobs)
  })
  return new Blob(parts, { type: 'application/octet-stream' })
}

// decrypt opens a sealed blob, chunk by chunk; any chunk that does not
// authenticate (a changed, cut or reordered file) fails the whole.
async function decrypt(blob: Blob, fileKey: Uint8Array, type = 'application/octet-stream'): Promise<Blob> {
  const head = new Uint8Array(await blob.slice(0, 100).arrayBuffer())
  const h = headerOf(head, blob.size)
  const { header, plain } = h
  const c = 2 ** h.exp
  const chunks = Math.max(1, Math.ceil(plain / c))
  const key = await crypto.subtle.importKey('raw', core.payloadKey(fileKey, header) as BufferSource, 'AES-GCM', false, ['decrypt'])
  const parts: BlobPart[] = new Array(chunks)
  const at = (i: number) => h.headerLen + i * (c + TAG)
  await groups(chunks, (a, b) => blob.slice(at(a), Math.min(blob.size, at(b))).arrayBuffer(), async (buf, first, end) => {
    const jobs = []
    for (let i = first; i < end; i++) {
      const off = at(i) - at(first)
      const sealed = new Uint8Array(buf, off, Math.min(c + TAG, buf.byteLength - off))
      const iv = core.chunkNonce(i, i === chunks - 1)
      jobs.push(crypto.subtle.decrypt({ name: 'AES-GCM', iv: iv as BufferSource, additionalData: header as BufferSource, tagLength: 128 }, key, sealed)
        .then((p) => { parts[i] = p }, () => { throw new LinkFault('damaged', DAMAGED) }))
    }
    await Promise.all(jobs)
  })
  return new Blob(parts, { type })
}

// bench measures sealing and opening in this worker: WebCrypto (what the
// app uses) and the core's WebAssembly AES, over mib MiB of random data.
async function bench(mib: number) {
  const size = mib * 1024 * 1024
  const data = new Uint8Array(size)
  for (let i = 0; i < size; i += 65536) crypto.getRandomValues(data.subarray(i, Math.min(size, i + 65536)))
  const blob = new Blob([data])
  const fileKey = core.randomKey()
  const rate = (ms: number) => Math.round((size / 1e6 / ms) * 1000)

  let t = performance.now()
  const sealed = await encrypt(blob, fileKey)
  const webEnc = rate(performance.now() - t)
  t = performance.now()
  const opened = await decrypt(sealed, fileKey)
  const webDec = rate(performance.now() - t)
  if (opened.size !== size) throw new Error('bench: sizes differ')

  const header = core.streamHeader(EXP, crypto.getRandomValues(new Uint8Array(16)))
  const s = new core.WasmStream(fileKey, header)
  const chunks = Math.ceil(size / CHUNK)
  const out: Uint8Array[] = []
  t = performance.now()
  for (let i = 0; i < chunks; i++) out.push(s.sealChunk(i, i === chunks - 1, data.subarray(i * CHUNK, (i + 1) * CHUNK)))
  const wasmEnc = rate(performance.now() - t)
  t = performance.now()
  for (let i = 0; i < chunks; i++) s.openChunk(i, i === chunks - 1, out[i])
  const wasmDec = rate(performance.now() - t)
  s.free()
  // WebCrypto must produce exactly the core's bytes (the same stream).
  const web = new Uint8Array(await encryptWith(header, fileKey, data.subarray(0, CHUNK), 0, chunks === 1))
  const same = web.length === out[0].length && web.every((b, i) => b === out[0][i])
  return { mib, webEnc, webDec, wasmEnc, wasmDec, same }
}

async function encryptWith(header: Uint8Array, fileKey: Uint8Array, plain: Uint8Array, i: number, last: boolean) {
  const key = await crypto.subtle.importKey('raw', core.payloadKey(fileKey, header) as BufferSource, 'AES-GCM', false, ['encrypt'])
  return crypto.subtle.encrypt({ name: 'AES-GCM', iv: core.chunkNonce(i, last) as BufferSource, additionalData: header as BufferSource, tagLength: 128 }, key, plain as BufferSource)
}
