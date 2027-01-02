// An unlocked vault: the keys, and everything in it decrypted, in this
// page's memory only. Every change is encrypted here first and sent to
// Vaultwarden through Hearth's relay (/api/v1/passwords/vault/...), then
// the vault is read again, so what is shown is what the server holds.
import { api, csrfToken, ApiError } from '../../../api/client'
import { kdfOf } from './account'
import { b64, fromB64 } from './bytes'
import { decryptCipher, encryptItem, itemKey, withHistory } from './cipher'
import {
  BwError, bytesOf, DEFAULT_KDF, decrypt, decryptFile, decryptText, encrypt, encryptFile, encryptText, forget, newSymKey, inV2, rsaDecrypt, rsaEncrypt, rsaGenerate, symKey, unwrapKey, wrapKey,
  type Kdf, type SymKey,
} from './crypto'
import type { Collection, Folder, Item, Org, WireCipher, WireSync } from './model'

// Transport carries the vault's calls to Vaultwarden: in the app through
// Hearth's relay; in scripts/test-passwords.sh straight to a throwaway
// Vaultwarden, so the same protocol code is what Bitwarden's CLI checks.
export type Transport = {
  json<T>(method: string, path: string, body?: unknown): Promise<T>
  // raw: a call whose body or answer is not JSON (attachments' bytes).
  raw(method: string, path: string, body?: BodyInit): Promise<Response>
}

export const hearthRelay: Transport = {
  json: (method, path, body) => api(method, '/passwords/vault' + path, body),
  raw: (method, path, body) => fetch('/api/v1/passwords/vault' + path, {
    method, body, credentials: 'same-origin', headers: method === 'GET' ? {} : { 'X-CSRF-Token': csrfToken() },
  }),
}

let transport: Transport = hearthRelay

// useTransport replaces the relay (tests only).
export function useTransport(t: Transport) {
  transport = t
}

// vw is one JSON call to Vaultwarden.
export function vw<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  return transport.json<T>(method, path, body)
}

export type Member = {
  id: string
  userId: string
  email: string
  name: string
  type: number
  status: number
  collections: { id: string; readOnly: boolean; hidePasswords: boolean; manage: boolean }[]
}

// Access to a collection, as a member's row or a collection's user shows it.
export type Access = { id: string; readOnly: boolean; hidePasswords: boolean; manage: boolean }

// KeyChanged: the account has another user key than the one held here (a
// Bitwarden app changed it), and only the vault password opens it.
export class KeyChanged extends BwError {
  constructor() {
    super('The vault has a new key: enter the vault password')
  }
}

export class Vault {
  items: Item[] = []
  folders: Folder[] = []
  orgs: Org[] = []
  collections: Collection[] = []
  // Items that would not decrypt (damaged, or a key that changed).
  damaged = 0
  private orgKeys = new Map<string, SymKey>()
  private privateKey: Uint8Array = new Uint8Array()
  // The public key a V2 account signed as its own.
  private publicKey: Uint8Array | null = null
  // New items are sealed whole (a V2 account from security version 2 on).
  private sealNew = false
  userId = ''
  // The account's key derivation settings (for checks of the vault
  // password: deleting an organisation, a new vault password).
  kdf: Kdf = DEFAULT_KDF
  // onChange is told each time the vault's contents were read again (the
  // screens draw anew).
  onChange: (() => void) | null = null
  // onKeyChanged is told when a reading found another key (KeyChanged).
  onKeyChanged: (() => void) | null = null
  // The user key was replaced by the account's new one while the vault was
  // open or being opened: what Hearth keeps of it is out of date.
  rekeyed = false

  private constructor(
    readonly email: string,
    private userKey: SymKey,
  ) {}

  // open reads the vault with the user key (from the vault password or
  // from Hearth's sign-in).
  static async open(email: string, userKey: SymKey, sync?: WireSync): Promise<Vault> {
    const v = new Vault(email, userKey)
    await v.load(sync ?? (await fetchSync()))
    return v
  }

  // The user key's bytes, for "Unlock with Hearth's sign-in".
  get userKeyBytes(): Uint8Array {
    return bytesOf(this.userKey)
  }

  // load decrypts a sync: the private key, the organisation keys, then
  // every folder, collection and item at once.
  async load(s: WireSync) {
    this.userId = s.profile.id
    this.kdf = kdfOf(s)
    await this.openAccount(s)
    const orgs = s.profile.organizations.filter((o) => o.status === 2 && o.enabled !== false)
    for (const k of this.orgKeys.values()) forget(k)
    this.orgKeys.clear()
    // An organisation whose key does not open is left out; the rest of the
    // vault is there without it.
    await Promise.all(orgs.map(async (o) => {
      const k = await rsaDecrypt(this.privateKey, o.key).then(symKey).catch(() => null)
      if (k) this.orgKeys.set(o.id, k)
    }))
    this.orgs = orgs.filter((o) => this.orgKeys.has(o.id)).map((o) => ({ id: o.id, name: o.name, type: o.type, status: o.status })).sort(byName)
    const [folders, collections, items] = await Promise.all([
      Promise.all(s.folders.map(async (f) => ({ id: f.id, name: await decryptText(this.userKey, f.name).catch(() => '?') }))),
      Promise.all(s.collections.filter((c) => this.orgKeys.has(c.organizationId)).map(async (c) => ({
        id: c.id, orgId: c.organizationId, name: await decryptText(this.orgKeys.get(c.organizationId)!, c.name).catch(() => '?'),
        readOnly: c.readOnly, hidePasswords: c.hidePasswords, manage: c.manage ?? false,
      }))),
      Promise.all(s.ciphers.map((c) => this.decryptOne(c))),
    ])
    this.folders = folders.sort(byName)
    this.collections = collections.sort(byName)
    this.items = items.filter((i): i is Item => i !== null).sort(byName)
    this.damaged = items.length - this.items.length
    this.onChange?.()
  }

  // openAccount opens the account's own keys with the user key held, or
  // finds that the account has a new one: an app that moves it from V1 to
  // V2 leaves the new key wrapped by the old, and it is taken over here.
  private async openAccount(s: WireSync) {
    const k = s.profile.accountKeys
    const signing = k?.signatureKeyPair, state = k?.securityState, signed = k?.publicKeyEncryptionKeyPair.signedPublicKey
    const v2 = signing && state && signed ? { signing: signing.wrappedSigningKey, state: state.securityState, signed } : null
    const wrapped = v2 ? k!.publicKeyEncryptionKeyPair.wrappedPrivateKey : s.profile.privateKey
    let key = this.userKey
    const token = s.userDecryption?.v2UpgradeToken
    try {
      if (v2 && key.cbc && token) key = await symKey(await inV2((m) => m.upgradeKey(key.raw, token.wrappedUserKey1, token.wrappedUserKey2)))
      if (wrapped) this.privateKey = await decrypt(key, wrapped)
    } catch {
      throw new KeyChanged()
    }
    this.publicKey = null
    this.sealNew = false
    if (v2) {
      // The public key and the security state must be signed by the
      // account's own key: a server cannot swap them.
      const a = await inV2((m) => new m.Account(key.raw, wrapped!, v2.signing, v2.signed, v2.state))
      this.privateKey = a.privateKey() ?? new Uint8Array()
      this.publicKey = a.publicKey()
      this.sealNew = a.version() >= 2
      a.free()
    }
    if (key !== this.userKey) {
      forget(this.userKey)
      this.userKey = key
      this.rekeyed = true
    }
  }

  private async decryptOne(c: WireCipher): Promise<Item | null> {
    const owner = this.ownerKey(c.organizationId)
    if (!owner) return null
    return decryptCipher(c, owner).catch(() => null)
  }

  private ownerKey(orgId: string | null): SymKey | undefined {
    return orgId ? this.orgKeys.get(orgId) : this.userKey
  }

  private key(orgId: string | null): SymKey {
    const k = this.ownerKey(orgId)
    if (!k) throw new BwError('No key for this organisation')
    return k
  }

  async refresh() {
    try {
      await this.load(await fetchSync())
    } catch (e) {
      if (e instanceof KeyChanged) this.onKeyChanged?.()
      throw e
    }
  }

  // write makes a change under the user key. When it is refused and the
  // account turns out to have a new key, it is made once more with that.
  private async write<T>(change: (again: boolean) => Promise<T>): Promise<T> {
    const held = this.userKey
    try {
      return await change(false)
    } catch (e) {
      if (!(e instanceof ApiError)) throw e
      await this.refresh()
      if (this.userKey === held) throw e
      return change(true)
    }
  }

  // wipe overwrites every key's bytes and drops the decrypted data (lock).
  wipe() {
    this.onChange = null
    this.onKeyChanged = null
    forget(this.userKey)
    for (const k of this.orgKeys.values()) forget(k)
    this.orgKeys.clear()
    this.privateKey.fill(0)
    this.items = []
    this.folders = []
    this.collections = []
  }

  // -------------------------------------------------------------- items --

  // save makes or changes an item (an organisation's goes into its
  // collections), keeping the replaced password in its history.
  async save(it: Item): Promise<Item> {
    const before = it.id ? this.items.find((x) => x.id === it.id) ?? null : null
    const next = withHistory(before, it)
    const saved = await this.write((again) => this.send(next, again))
    if (next.orgId && before && !sameSet(before.collectionIds, next.collectionIds)) {
      try {
        await vw('PUT', `/api/ciphers/${next.id}/collections`, { collectionIds: next.collectionIds })
      } catch (e) {
        // The item itself is saved: the next try of what the editor
        // holds goes from that, or it would be refused as out of date.
        await this.refresh().catch(() => {})
        Object.assign(it, { history: next.history, login: next.login, revisionDate: this.items.find((x) => x.id === saved.id)?.revisionDate ?? saved.revisionDate })
        throw e
      }
    }
    try {
      await this.refresh()
    } catch (e) {
      // Saved all the same: told as failed, it would be saved a second
      // time. What the server answered is shown until the next reading.
      const kept = e instanceof KeyChanged ? null : await this.decryptOne({ ...saved, collectionIds: next.collectionIds })
      if (!kept) throw e
      this.items = [...this.items.filter((x) => x.id !== kept.id), kept].sort(byName)
      this.onChange?.()
      return kept
    }
    return this.items.find((x) => x.id === saved.id) ?? next
  }

  private async send(next: Item, again: boolean): Promise<WireCipher> {
    // The app that changed the key wrapped the item's key anew.
    const now = again ? this.items.find((x) => x.id === next.id) : undefined
    const it = now ? { ...next, keyStr: now.keyStr, src: now.src, revisionDate: now.revisionDate } : next
    const req = await encryptItem(it, this.key(it.orgId), this.userId, this.sealNew)
    if (it.id) return vw<WireCipher>('PUT', `/api/ciphers/${it.id}`, req)
    return it.orgId
      ? vw<WireCipher>('POST', '/api/ciphers/create', { cipher: req, collectionIds: it.collectionIds })
      : vw<WireCipher>('POST', '/api/ciphers', req)
  }

  // favourite and folder change without re-encrypting anything.
  async setFavourite(it: Item, favorite: boolean) {
    await vw('PUT', `/api/ciphers/${it.id}/partial`, { favorite, folderId: it.folderId })
    await this.refresh()
  }
  async move(it: Item, folderId: string | null) {
    await vw('PUT', `/api/ciphers/${it.id}/partial`, { favorite: it.favorite, folderId })
    await this.refresh()
  }

  // share moves a personal item into an organisation's collections, field
  // by field. Its own key, when it has one, is wrapped with the
  // organisation's; without one every field is encrypted again. Attachments would need
  // their files encrypted again too, so items with attachments stay.
  async share(it: Item, orgId: string, collectionIds: string[]) {
    if (it.attachments.length) throw new BwError('Remove the attachments first, then move the item')
    const org = this.key(orgId)
    const own = it.keyStr ? await unwrapKey(this.userKey, it.keyStr) : null
    const moved: Item = { ...it, orgId, collectionIds, keyStr: own && (await wrapKey(org, own)), src: own ? it.src : null }
    const cipher = await encryptItem(moved, org, this.userId, false)
    await vw('PUT', `/api/ciphers/${it.id}/share`, { cipher, collectionIds })
    await this.refresh()
  }

  async trash(it: Item) {
    await vw('PUT', `/api/ciphers/${it.id}/delete`)
    await this.refresh()
  }
  async restore(it: Item) {
    await vw('PUT', `/api/ciphers/${it.id}/restore`)
    await this.refresh()
  }
  async purge(it: Item) {
    await vw('DELETE', `/api/ciphers/${it.id}`)
    await this.refresh()
  }

  // -------------------------------------------------------- attachments --

  async attach(it: Item, file: File): Promise<void> {
    const k = await itemKey(this.key(it.orgId), it.keyStr)
    const attKey = await newSymKey()
    const data = await encryptFile(attKey, new Uint8Array(await file.arrayBuffer()))
    const meta = await vw<{ attachmentId: string }>('POST', `/api/ciphers/${it.id}/attachment/v2`, {
      key: await wrapKey(k, attKey), fileName: await encryptText(k, file.name), fileSize: data.length,
    })
    forget(attKey)
    const form = new FormData()
    form.append('data', new Blob([data as BlobPart]), 'data')
    const at = `/api/ciphers/${it.id}/attachment/${meta.attachmentId}`
    try {
      const res = await transport.raw('POST', at, form)
      if (!res.ok) throw new ApiError(res.status, 'upload', 'The attachment was not saved')
    } catch (e) {
      // Its entry was made first: without its bytes it goes again.
      await vw('DELETE', at).catch(() => {})
      throw e
    }
    await this.refresh()
  }

  // download fetches an attachment and decrypts it into a Blob.
  async download(it: Item, attId: string): Promise<Blob> {
    const a = it.attachments.find((x) => x.id === attId)
    if (!a?.keyStr) throw new BwError('Attachment not found')
    const where = await vw<{ url: string }>('GET', `/api/ciphers/${it.id}/attachment/${attId}`)
    // Vaultwarden answers with its own public address; the same path and
    // token are fetched through the transport.
    const u = new URL(where.url, 'http://vault.invalid')
    const res = await transport.raw('GET', u.pathname + u.search)
    if (!res.ok) throw new ApiError(res.status, 'download', 'The attachment could not be read')
    const k = await itemKey(this.key(it.orgId), it.keyStr)
    const attKey = await unwrapKey(k, a.keyStr)
    const plain = await decryptFile(attKey, new Uint8Array(await res.arrayBuffer()))
    forget(attKey)
    return new Blob([plain as BlobPart])
  }

  async detach(it: Item, attId: string) {
    await vw('DELETE', `/api/ciphers/${it.id}/attachment/${attId}`)
    await this.refresh()
  }

  // ------------------------------------------------------------ folders --

  async saveFolder(f: { id?: string; name: string }) {
    const held = this.userKey
    const body = { name: await encryptText(held, f.name.trim()) }
    const saved = f.id ? await vw<Folder>('PUT', `/api/folders/${f.id}`, body) : await vw<Folder>('POST', '/api/folders', body)
    await this.refresh()
    // The server does not see that a folder's name is under an old key.
    if (this.userKey !== held) await this.saveFolder({ id: saved.id, name: f.name })
  }
  // Deleting a folder leaves its items, out of any folder.
  async deleteFolder(id: string) {
    await vw('DELETE', `/api/folders/${id}`)
    await this.refresh()
  }

  // -------------------------------------------------------------- import --

  // importItems adds many items at once, with their folders (made here by
  // name, or existing ones reused).
  async importItems(items: Item[], folderNames: (string | null)[]) {
    // With the account's key of this moment: an import is one large call.
    await this.refresh()
    const known = new Map(this.folders.map((f) => [f.name, f.id]))
    // The folders of these items: one that exists by its id, which the
    // server then uses. It takes an item's folder from relations alone.
    const used: { id?: string; name: string }[] = []
    const relations: { key: number; value: number }[] = []
    const ciphers = []
    for (let i = 0; i < items.length; i++) {
      const name = folderNames[i]
      if (name) {
        let at = used.findIndex((f) => f.name === name)
        if (at < 0) at = used.push({ id: known.get(name), name }) - 1
        relations.push({ key: i, value: at })
      }
      ciphers.push(await encryptItem({ ...items[i], orgId: null, keyStr: null, src: null }, this.userKey, this.userId, this.sealNew))
    }
    const folders = await Promise.all(used.map(async (f) => ({ id: f.id, name: await encryptText(this.userKey, f.name) })))
    await vw('POST', '/api/ciphers/import', { ciphers, folders, folderRelationships: relations })
    await this.refresh()
  }

  // ------------------------------------------------------- organisations --

  // createOrg makes an organisation with its key, wrapped for this
  // account's public key, and a first collection.
  async createOrg(name: string, collection: string) {
    const orgKey = await newSymKey()
    const pair = await rsaGenerate()
    const mine = this.publicKey ?? fromB64((await vw<{ publicKey: string }>('GET', `/api/users/${this.userId}/public-key`)).publicKey)
    await vw('POST', '/api/organizations', {
      name: name.trim(), billingEmail: this.email, planType: 0,
      key: await rsaEncrypt(mine, orgKey.raw),
      collectionName: await encryptText(orgKey, collection.trim()),
      keys: { publicKey: b64(pair.publicKey), encryptedPrivateKey: await encrypt(orgKey, pair.privateKey) },
    })
    pair.privateKey.fill(0)
    forget(orgKey)
    await this.refresh()
  }

  async renameOrg(org: Org, name: string) {
    await vw('PUT', `/api/organizations/${org.id}`, { name: name.trim(), billingEmail: this.email })
    await this.refresh()
  }

  async leaveOrg(org: Org) {
    await vw('POST', `/api/organizations/${org.id}/leave`)
    await this.refresh()
  }

  // deleteOrg needs the vault password: Vaultwarden checks its hash.
  async deleteOrg(org: Org, authHash: string) {
    await vw('DELETE', `/api/organizations/${org.id}`, { masterPasswordHash: authHash })
    await this.refresh()
  }

  async saveCollection(orgId: string, c: { id?: string; name: string }, users: { id: string; readOnly: boolean; hidePasswords: boolean; manage: boolean }[]) {
    const body = { name: await encryptText(this.key(orgId), c.name.trim()), groups: [], users }
    if (c.id) await vw('PUT', `/api/organizations/${orgId}/collections/${c.id}`, body)
    else await vw('POST', `/api/organizations/${orgId}/collections`, body)
    await this.refresh()
  }

  async deleteCollection(orgId: string, id: string) {
    await vw('DELETE', `/api/organizations/${orgId}/collections/${id}`)
    await this.refresh()
  }

  // collectionDetails is who has each of an organisation's collections.
  async collectionDetails(orgId: string) {
    return (await vw<{ data: { id: string; users?: Access[] }[] }>('GET', `/api/organizations/${orgId}/collections/details`)).data
  }

  async members(orgId: string): Promise<Member[]> {
    const r = await vw<{ data: Member[] }>('GET', `/api/organizations/${orgId}/users?includeCollections=true`)
    return r.data.map((m) => ({ ...m, collections: m.collections ?? [] }))
  }

  // addMembers invites Hearth people by their vault sign-in names and
  // confirms them at once: each gets the organisation key wrapped for
  // their own public key (Vaultwarden accepts existing accounts itself
  // when it sends no mail).
  async addMembers(orgId: string, emails: string[], type: number, collections: Access[]) {
    await vw('POST', `/api/organizations/${orgId}/users/invite`, { emails, type, collections, groups: [], permissions: {} })
    await this.confirmPending(orgId)
  }

  // confirmPending confirms every accepted member still waiting for the
  // organisation key.
  async confirmPending(orgId: string) {
    // A copy of its own: the vault read again, or locked, overwrites its
    // keys, and those still to come would get zeros.
    const orgKey = bytesOf(this.key(orgId)).slice()
    try {
      for (const m of await this.members(orgId)) {
        if (m.status !== 1) continue
        const pk = await vw<{ publicKey: string }>('GET', `/api/users/${m.userId}/public-key`)
        await vw('POST', `/api/organizations/${orgId}/users/${m.id}/confirm`, { key: await rsaEncrypt(fromB64(pk.publicKey), orgKey) })
      }
    } finally {
      orgKey.fill(0)
    }
  }

  async editMember(orgId: string, m: Member, type: number, collections: Access[]) {
    await vw('PUT', `/api/organizations/${orgId}/users/${m.id}`, { type, collections, groups: [], permissions: {} })
  }

  async removeMember(orgId: string, m: Member) {
    await vw('DELETE', `/api/organizations/${orgId}/users/${m.id}`)
  }

  // ------------------------------------------------------ vault password --

  // changePassword wraps the same user key under a new vault password;
  // nothing else changes (items, "Unlock with Hearth's sign-in").
  async changePassword(oldHash: string, next: { hash: string; stretched: SymKey }) {
    // First the account's key of this moment: an old one wrapped here would
    // shut the vault.
    await this.refresh()
    await vw('POST', '/api/accounts/password', { masterPasswordHash: oldHash, newMasterPasswordHash: next.hash, key: await wrapKey(next.stretched, this.userKey) })
  }

  // accountKey opens an export made "with this account's key"
  // (Bitwarden's account-restricted export), which only this account reads.
  get accountKey(): SymKey {
    return this.userKey
  }
}

export function fetchSync(): Promise<WireSync> {
  return vw<WireSync>('GET', '/api/sync?excludeDomains=true')
}

const byName = (a: { name: string }, b: { name: string }) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base' })

function sameSet(a: string[], b: string[]) {
  return a.length === b.length && a.every((x) => b.includes(x))
}

