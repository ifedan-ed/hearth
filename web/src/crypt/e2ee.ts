// End-to-end folders as the web app uses them: one's keys (set up, unlock,
// passphrase), and a folder's signed metadata (who is in it, every name
// and file key below it), read, changed and written back. The server
// stores what this sends and checks only signatures and counters; every
// check that matters to the person happens here, through the core
// (docs/encryption.md, "Folder metadata").
//
// Not independently reviewed yet.
import { api, ApiError } from '../api/client'
import { uniqueName } from '../screens/files/names'
import { call, CryptError, faultOf, fromB64, randomName, toB64 } from './client'

// ------------------------------------------------------------- one's keys --

export type Identity = { username: string; public: string; fingerprint: string; sealedPrivate: string; passWrap: string; recoveryWrap: string }

// myIdentity is one's keys as the server keeps them; null before set-up.
export async function myIdentity(): Promise<Identity | null> {
  try {
    return await api<Identity>('GET', '/crypt/identity')
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) return null
    throw e
  }
}

const account = (id: Identity) => ({
  public: fromB64(id.public), sealedPrivate: fromB64(id.sealedPrivate), passWrap: fromB64(id.passWrap), recoveryWrap: fromB64(id.recoveryWrap),
})

// setUp makes keys on this device under a passphrase, stores them (the
// private part sealed) and gives the recovery key to show once. replace:
// new keys instead of the existing ones (what the old keys opened is lost).
export async function setUp(passphrase: string, replace = false): Promise<{ recoveryKey: string; fingerprint: string }> {
  const c = await call('create', { passphrase })
  await api(replace ? 'PUT' : 'POST', '/crypt/identity', {
    public: c.public, sealedPrivate: c.sealedPrivate, passWrap: c.passWrap, recoveryWrap: c.recoveryWrap,
  })
  // This tab takes them only now: refused, it keeps the ones it has.
  await call('unlock', { public: fromB64(c.public), sealedPrivate: fromB64(c.sealedPrivate), passWrap: fromB64(c.passWrap), passphrase }).catch(lock)
  return { recoveryKey: c.recoveryKey, fingerprint: c.fingerprint }
}

// unlock opens one's private keys in the worker with the passphrase or the
// recovery key.
export async function unlock(id: Identity, secret: { passphrase?: string; recoveryKey?: string }) {
  const a = account(id)
  await call('ready', undefined as never)
  try {
    if (secret.recoveryKey) await call('unlockRecovery', { ...a, recoveryKey: secret.recoveryKey })
    else await call('unlock', { ...a, passphrase: secret.passphrase ?? '' })
  } catch {
    throw new CryptError(secret.recoveryKey ? 'That recovery key does not open your keys' : 'Wrong passphrase')
  }
}

export const unlocked = async () => (await call('status', undefined as never)).unlocked
export const lock = () => call('lock', undefined as never)

// changePassphrase wraps the account key under a new passphrase, proven by
// the old one or by the recovery key.
export async function changePassphrase(id: Identity, next: string, proof: { old?: string; recoveryKey?: string }) {
  let wrap: Uint8Array
  await call('ready', undefined as never)
  try {
    wrap = await call('changePassphrase', { ...account(id), ...proof, next })
  } catch {
    throw new CryptError(proof.recoveryKey ? 'That recovery key does not open your keys' : 'Wrong passphrase')
  }
  await api('PUT', '/crypt/identity/passphrase', { fingerprint: id.fingerprint, passWrap: toB64(wrap) })
}

// ---------------------------------------------------------------- people --

export type Person = { username: string; public: string; fingerprint: string }

// person is someone's public keys, as they are now: they may make new ones
// at any time.
export async function person(username: string): Promise<Person> {
  const p = await api<Person>('GET', `/crypt/people/${encodeURIComponent(username)}`)
  // The server's fingerprint is not trusted: the core computes its own.
  p.fingerprint = await call('fingerprint', { public: fromB64(p.public) })
  return p
}

// groups writes a fingerprint as people compare it: 16 groups of four.
export const groups = (fp: string) => fp.match(/.{1,4}/g)?.join(' ') ?? fp

// ---------------------------------------------------------------- folders --

export type Member = { user: string; fp: string; write: boolean; key: string }
export type Entry = { name: string; parent: string; dir: boolean; key?: string; size: number; mime: string; mtime: number }
export type Entries = Record<string, Entry>

// Folder is an opened end-to-end folder.
export type Folder = {
  id: string
  root: string // the folder in one's own tree
  counter: number
  gen: number
  members: Member[]
  key: Uint8Array
  entries: Entries
  write: boolean
  // The folder's end-to-end links (links.ts): each one's keep, so a change
  // here can seal its manifest again.
  links: LinkKeep[]
}

// LinkKeep is one link of the folder as members get it with the metadata.
export type LinkKeep = { id: number; token: string; entry: number; name: string; gen: number; dir: boolean; keep: string }

type Stored = { root: string; id: number; counter: number; envelope: string; signerPublic?: string; write: boolean; links: LinkKeep[] }

// The highest counter seen per folder on this device: an older copy of the
// metadata (a replay by the server) is refused.
const seenKey = (id: string) => `hearth-e2ee-counter:${id}`
function seen(id: string): number {
  try {
    return Number(localStorage.getItem(seenKey(id)) ?? 0) || 0
  } catch {
    return 0
  }
}
function see(id: string, counter: number) {
  try {
    if (counter > seen(id)) localStorage.setItem(seenKey(id), String(counter))
  } catch {
    /* private mode: the check holds for this page only */
  }
}

const text = (b64: string) => new TextDecoder().decode(fromB64(b64))

// open fetches, verifies and decrypts the end-to-end folder at or above
// path. Fails plainly when the metadata does not verify or one is not a
// member.
export async function openFolder(path: string): Promise<Folder> {
  const s = await api<Stored>('GET', `/crypt/metadata?path=${encodeURIComponent(path)}`)
  const envelope = text(s.envelope)
  const id = String(s.id)
  const signerFp = await call('signer', { envelope })
  // The signer's name is in the (signed) member list; their public keys
  // come from the server and must hash to the fingerprint signed there:
  // those kept from the signing, or else the ones they have now.
  const body = JSON.parse(new TextDecoder().decode(fromB64(JSON.parse(envelope).body))) as { members: Member[] }
  const signer = body.members.find((m) => m.fp === signerFp)
  if (!signer) throw new CryptError('The folder’s metadata is signed by someone who is not in it')
  let signerPublic = fromB64(s.signerPublic ?? '')
  if (!s.signerPublic || await call('fingerprint', { public: signerPublic }) !== signerFp) {
    const now = await person(signer.user)
    if (now.fingerprint !== signerFp) throw new CryptError(`${signer.user}’s keys have changed since they signed this folder`)
    signerPublic = fromB64(now.public)
  }
  const min = seen(id)
  let verified: { counter: number; gen: number; members: Member[] }
  try {
    verified = JSON.parse(await call('openMetadata', { envelope, signerPublic, folder: id, minCounter: min }))
  } catch {
    throw new CryptError(s.counter < min ? 'The server gave an older copy of this folder: refused' : 'The folder’s metadata does not verify')
  }
  const status = await call('status', undefined as never)
  if (!status.unlocked) throw new CryptError('Locked')
  const mine = verified.members.find((m) => m.fp === status.fingerprint)
  if (!mine) throw new CryptError('You are not a member of this encrypted folder (or your keys changed)')
  const key = await call('unwrap', { wrapped: fromB64(mine.key), folder: id, gen: verified.gen })
  const data = JSON.parse(await call('decryptMetadata', { envelope, signerPublic, folder: id, minCounter: min, folderKey: key })) as { entries: Entries }
  see(id, verified.counter)
  return { id, root: s.root, counter: verified.counter, gen: verified.gen, members: verified.members, key, entries: data.entries ?? {}, write: s.write, links: s.links ?? [] }
}

// seal signs a folder's next metadata as the unlocked person.
async function seal(f: Folder, counter: number): Promise<string> {
  const draft = JSON.stringify({ folder: f.id, counter, gen: f.gen, members: f.members })
  return call('sealMetadata', { draft, entries: JSON.stringify({ entries: f.entries }), folderKey: f.key })
}

// change applies fn to the folder's latest metadata and stores the result
// as the next counter. Someone else writing first makes the server refuse;
// then it starts again from their version, so no change is lost.
export async function change(path: string, fn: (f: Folder) => void | Promise<void>): Promise<Folder> {
  for (let attempt = 0; ; attempt++) {
    const f = await openFolder(path)
    // What each link holds now: after the change, only a link whose
    // contents changed is sealed again (links.ts).
    const before = f.links.length ? await import('./links').then((m) => m.snapshot(f)) : null
    await fn(f)
    const envelope = await seal(f, f.counter + 1)
    try {
      await api('PUT', '/crypt/metadata', { path: f.root, counter: f.counter + 1, envelope: toB64(new TextEncoder().encode(envelope)) })
      f.counter++
      see(f.id, f.counter)
      if (before) await import('./links').then((m) => m.refresh(f, before))
      return f
    } catch (e) {
      if (!(e instanceof ApiError && e.code === 'crypt_counter') || attempt >= 4) throw e
    }
  }
}

// create makes an empty folder end-to-end: a new folder key, wrapped for
// oneself, in the first metadata.
export async function createFolder(path: string, folderId: number, me: Identity) {
  const id = String(folderId)
  const key = await call('randomKey', undefined as never)
  const wrap = await call('wrapFor', { public: fromB64(me.public), key, folder: id, gen: 1 })
  const f: Folder = {
    id, root: path, counter: 0, gen: 1, key, entries: {}, write: true, links: [],
    members: [{ user: me.username, fp: me.fingerprint, write: true, key: toB64(wrap) }],
  }
  const envelope = await seal(f, 1)
  await api('PUT', '/crypt/folder', { path, mode: 'e2ee', envelope: toB64(new TextEncoder().encode(envelope)) })
  see(id, 1)
}

// addMember wraps the folder key for someone (their keys as fetched, their
// fingerprint shown to the sharer first).
export async function addMember(path: string, p: Person, write: boolean) {
  await change(path, async (f) => {
    const wrap = await call('wrapFor', { public: fromB64(p.public), key: f.key, folder: f.id, gen: f.gen })
    f.members = f.members.filter((m) => m.user.toLowerCase() !== p.username.toLowerCase())
    f.members.push({ user: p.username, fp: p.fingerprint, write, key: toB64(wrap) })
  })
}

// removeMember takes someone out and makes a new folder key for what is
// written from now on, wrapped for everyone left. Who has other keys by now,
// or none, goes too: the keys the folder was shared with are no more, and
// with their account gone nobody could take them out by hand.
export async function removeMember(path: string, username: string) {
  await change(path, async (f) => {
    const left = f.members.filter((m) => m.user.toLowerCase() !== username.toLowerCase())
    f.gen++
    f.key = await call('randomKey', undefined as never)
    f.members = []
    for (const m of left) {
      const p = await person(m.user).catch((e) => {
        if (e instanceof ApiError && e.status === 404) return null
        throw e
      })
      if (p?.fingerprint !== m.fp) continue
      f.members.push({ ...m, key: toB64(await call('wrapFor', { public: fromB64(p.public), key: f.key, folder: f.id, gen: f.gen })) })
    }
  })
}

// ------------------------------------------------------------ the files --

// Where things are: the server path of an entry in one's tree.
export function serverPath(f: Folder, name: string): string {
  const chain: string[] = []
  for (let n: string | undefined = name; n; n = f.entries[n]?.parent || undefined) chain.unshift(n)
  return [f.root, ...chain].join('/')
}

// childrenOf lists the entries directly in a folder ('' for the top).
export const childrenOf = (f: Folder, parent: string) => Object.entries(f.entries).filter(([, e]) => (e.parent || '') === parent)

// upload seals a file on this device and sends it under a new random name,
// then records it in the metadata. send is the app's uploader (chunked,
// resumable); it gets the sealed file. Gives the new name.
export async function upload(path: string, parent: string, file: File, send: (sealed: File, dest: string) => Promise<void>): Promise<string> {
  const f = await openFolder(path)
  const name = randomName()
  const key = await call('randomKey', undefined as never)
  const sealed = await call('encryptBlob', { blob: file, fileKey: key })
  await send(new File([sealed], name, { lastModified: file.lastModified }), serverPath(f, parent) + '/' + name)
  await change(path, (g) => {
    // The server cannot see that the name is taken: numbered here.
    const taken = Object.values(g.entries).filter((e) => e.parent === parent).map((e) => e.name)
    g.entries[name] = { name: uniqueName(file.name, taken), parent, dir: false, key: toB64(key), size: file.size, mime: file.type || 'application/octet-stream', mtime: Math.floor(file.lastModified / 1000) }
  })
  return name
}

// replace seals a file's new content on this device, under the file's own
// key (docs/encryption.md: older versions stay readable, and each sealing
// has a new salt), and hands it to put, the app's write with If-Match. The
// size and date in the metadata follow; should that fail, the content is
// stored all the same and only they stay as they were.
export async function replace<T>(path: string, name: string, content: Blob, put: (sealed: Blob) => Promise<T>): Promise<T> {
  const f = await openFolder(path)
  const key = f.entries[name]?.key
  if (!key) throw new CryptError('No key for this file')
  const stored = await put(await call('encryptBlob', { blob: content, fileKey: fromB64(key) }))
  try {
    await change(path, (g) => {
      const e = g.entries[name]
      if (e) Object.assign(e, { size: content.size, mtime: Math.floor(Date.now() / 1000) })
    })
  } catch (e) {
    console.warn('end-to-end size not updated', e)
  }
  return stored
}

// mkdir makes a folder: a random name on the server, the real one in the
// metadata.
export async function mkdir(path: string, parent: string, label: string, make: (dest: string) => Promise<void>) {
  const f = await openFolder(path)
  const name = randomName()
  await make(serverPath(f, parent) + '/' + name)
  await change(path, (g) => {
    g.entries[name] = { name: label, parent, dir: true, size: 0, mime: 'httpd/unix-directory', mtime: Math.floor(Date.now() / 1000) }
  })
}

// rename changes only the metadata: the server never knew the name.
export const rename = (path: string, name: string, label: string) => change(path, (f) => {
  if (f.entries[name]) f.entries[name].name = label
})

// forget takes an entry and everything below it out of the metadata (after
// the server deleted the files).
export const forget = (path: string, name: string) => change(path, (f) => {
  const gone = new Set([name])
  for (let grew = true; grew;) {
    grew = false
    for (const [n, e] of Object.entries(f.entries)) if (!gone.has(n) && gone.has(e.parent)) { gone.add(n); grew = true }
  }
  for (const n of gone) delete f.entries[n]
})

// sealedAt is where a file's sealed bytes are and the key that opens
// them. etag: only that version, so the parts of one reading are of one
// file (another version is refused, 412).
export function sealedAt(f: Folder, name: string, etag?: string): { url: string; fileKey: Uint8Array } {
  const key = f.entries[name]?.key
  if (!key) throw new CryptError('No key for this file')
  return {
    url: `/api/v1/files/content?path=${encodeURIComponent(serverPath(f, name))}${etag ? `&expectedEtag=${encodeURIComponent(etag)}` : ''}`,
    fileKey: fromB64(key),
  }
}

// decrypt downloads and opens one file, as a Blob of its type.
export async function decrypt(f: Folder, name: string, etag?: string): Promise<Blob> {
  try {
    return await call('decryptUrl', { ...sealedAt(f, name, etag), type: f.entries[name].mime })
  } catch (e) {
    throw new CryptError(faultOf(e).message)
  }
}
