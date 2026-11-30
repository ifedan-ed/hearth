// End-to-end public links, the maker's and members' side
// (docs/encryption.md, "Public links (end to end)"). A link's manifest is
// what it shows: one file, or what is below a folder, with each file's
// key, sealed under a key that only the address's fragment (and the
// password, if any) opens. The server gets the sealed manifest, a
// verifier and the keep (the link's secrets sealed under the folder key,
// so members can copy the link again and seal its manifest anew after a
// change). Loaded only when a link is made or a folder with links changes.
//
// Not independently reviewed yet.
import { api } from '../api/client'
import { call, fromB64, toB64 } from './client'
import { openFolder, type Entries, type Entry, type Folder, type LinkKeep } from './e2ee'

// Link is an end-to-end link as the server lists it (elinks.Link).
export type Link = { id: number; token: string; entry: number; folder: number; gen: number; dir: boolean; hasPassword: boolean; download: boolean; expiresAt?: string; createdAt: string; mine: boolean }

// Manifest is a link's contents (docs/encryption.md, "Sealed manifest").
export type Manifest = { v: 1; dir: boolean; name: string; entries: Entries }

// The token's alphabet, the server's (internal/elinks tokenRE).
const ALPHABET = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'

// newToken is 22 letters and digits, without bias (bytes past the last
// whole multiple of the alphabet are drawn again).
function newToken(): string {
  let out = ''
  while (out.length < 22) {
    for (const b of crypto.getRandomValues(new Uint8Array(32))) {
      if (b < 224 && out.length < 22) out += ALPHABET[b % 56]
    }
  }
  return out
}

const basename = (p: string) => p.slice(p.lastIndexOf('/') + 1)

// sorted copies entries in key order, so the same contents always give
// the same JSON (a change elsewhere seals nothing again).
function sorted(entries: Record<string, Entry>): Entries {
  const out: Entries = {}
  for (const k of Object.keys(entries).sort()) out[k] = entries[k]
  return out
}

// manifestOf is what a link of item (a server name; null for the whole
// folder) holds in the folder as it is; null when the item is gone.
export function manifestOf(f: Folder, item: string | null): Manifest | null {
  if (item === null) return { v: 1, dir: true, name: basename(f.root), entries: sorted(f.entries) }
  const top = f.entries[item]
  if (!top) return null
  if (!top.dir) return { v: 1, dir: false, name: top.name, entries: { [item]: { ...top, parent: '' } } }
  // Below the folder: every entry whose chain of parents reaches it.
  const below: Record<string, Entry> = {}
  const inside = (name: string): boolean => {
    for (let p = f.entries[name]?.parent; p; p = f.entries[p]?.parent) if (p === item) return true
    return false
  }
  for (const [name, e] of Object.entries(f.entries)) {
    if (inside(name)) below[name] = { ...e, parent: e.parent === item ? '' : e.parent }
  }
  return { v: 1, dir: true, name: top.name, entries: sorted(below) }
}

// itemOf is the item a listed link names: null for the folder itself.
const itemOf = (f: Folder, l: LinkKeep) => (l.entry === Number(f.id) ? null : l.name)

// snapshot is each current link's manifest before a change, as JSON.
export function snapshot(f: Folder): Map<number, string> {
  const out = new Map<number, string>()
  for (const l of f.links) if (l.gen === f.gen) out.set(l.id, JSON.stringify(manifestOf(f, itemOf(f, l))))
  return out
}

// refresh seals again, after a change was stored, the manifest of every
// link whose contents changed. A failure leaves that link showing what it
// showed before: the change itself is stored, and the next change tries
// again; nothing the person did is lost.
export async function refresh(f: Folder, before: Map<number, string>) {
  for (const l of f.links) {
    if (l.gen !== f.gen || !before.has(l.id)) continue
    const m = manifestOf(f, itemOf(f, l))
    const json = JSON.stringify(m)
    if (!m || json === before.get(l.id)) continue
    try {
      const k = await call('linkOpenKeep', { folderKey: f.key, folder: f.id, gen: l.gen, token: l.token, sealed: fromB64(l.keep) })
      const sealed = await call('linkSeal', { key: fromB64(k.key), token: l.token, manifest: json })
      await api('PUT', `/crypt/links/${l.id}/manifest`, { path: f.root, manifest: toB64(sealed) })
    } catch (e) {
      console.warn('end-to-end link not updated', l.id, e)
    }
  }
}

// addressOf is a link's whole address: its token and, in the fragment,
// the secret only the link's holders get.
const addressOf = (token: string, fragment: string) => `${location.origin}/e/${token}#${fragment}`

export type MakeOptions = { password?: string; download: boolean; expires?: Date }

// makeLink makes a link of item (a server name, null for the whole
// folder; path is where it is in one's tree) in the end-to-end folder at
// root. Gives the link and its address.
export async function makeLink(root: string, item: string | null, path: string, o: MakeOptions): Promise<{ link: Link; address: string }> {
  const f = await openFolder(root)
  const m = manifestOf(f, item)
  if (!m) throw new Error('Not found')
  const token = newToken()
  const s = await call('linkNew', { password: o.password })
  const key = fromB64(s.key)
  const sealed = await call('linkSeal', { key, token, manifest: JSON.stringify(m) })
  const keep = await call('linkKeep', { folderKey: f.key, folder: f.id, gen: f.gen, token, fragment: s.fragment, key })
  const link = await api<Link>('POST', '/crypt/links', {
    path, token, gen: f.gen, salt: s.salt, verifier: s.verifier, manifest: toB64(sealed), keep: toB64(keep),
    download: o.download, expiresAt: o.expires?.toISOString(),
  })
  return { link, address: addressOf(token, s.fragment) }
}

// linksOf lists the links of the end-to-end folder at root.
export const linksOf = (root: string) => api<{ links: Link[] }>('GET', `/crypt/links?path=${encodeURIComponent(root)}`).then((r) => r.links)

// addressAgain opens a link's keep with the folder key: its address, to
// copy again.
export async function addressAgain(root: string, l: Link): Promise<string> {
  const f = await openFolder(root)
  const kept = f.links.find((k) => k.id === l.id)
  if (!kept || kept.gen !== f.gen) throw new Error('This link no longer works')
  const k = await call('linkOpenKeep', { folderKey: f.key, folder: f.id, gen: kept.gen, token: kept.token, sealed: fromB64(kept.keep) })
  return addressOf(kept.token, k.fragment)
}

export const setOptions = (l: Link, download: boolean, expires?: string) =>
  api<Link>('PATCH', `/crypt/links/${l.id}`, { download, expiresAt: expires })

export const revoke = (l: Link) => api('DELETE', `/crypt/links/${l.id}`)
