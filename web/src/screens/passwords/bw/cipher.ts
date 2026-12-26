// One item both ways: an encrypted cipher from Vaultwarden into an Item,
// and an Item into the cipher request Vaultwarden takes. An item comes in
// one of two forms, and is saved in the one it came in:
//   - field by field: every text is its own cipher string under the item's
//     key (its own wrapped key when it has one, else its owner's: the user
//     key, or its organisation's);
//   - sealed whole (a V2 account's own items): one value holding the same
//     data in plain, under a key the item's key wraps.
// The two differ in how a text is opened and closed, so one reader and one
// writer serve both. What this version does not know in an item is kept
// and sent back as it came.
import { b64, utf8 } from './bytes'
import { BwError, decryptMaybe, encryptMaybe, inV2, keyId, newSymKey, sha256, unwrapKey, wrapKey, type SymKey } from './crypto'
import {
  CARD_FIELDS, IDENTITY_FIELDS, OTHER_LABELS, PASSKEY_FIELDS, TYPE_DATA, type Attachment, type CipherType, type Item, type Obj, type Passkey, type UriMatch,
  type FieldType, type WireCipher,
} from './model'

// itemKey is the key an item's fields are encrypted with.
export async function itemKey(owner: SymKey, keyStr: string | null | undefined): Promise<SymKey> {
  return keyStr ? unwrapKey(owner, keyStr) : owner
}

const list = (v: unknown) => (Array.isArray(v) ? (v as Obj[]) : [])
const orNull = (v: unknown) => (v ?? null) as string | null

// inside is a field's name in a sealed item, where one has another.
const inside = (k: string, sealed: boolean) => (sealed && k === 'keyFingerprint' ? 'fingerprint' : k)

// decryptCipher opens one cipher. A field that does not decrypt makes the
// whole item fail, so the caller can show it as damaged rather than wrong.
export async function decryptCipher(c: WireCipher, owner: SymKey): Promise<Item> {
  const k = await itemKey(owner, c.key)
  const sealed = typeof c.data === 'string' && c.name == null
  let content: Obj = c
  let exact = true
  if (sealed) {
    const r = JSON.parse(await inV2((m) => m.openBlob(k.raw, c.data as string))) as { content: Obj; exact: boolean }
    content = r.content
    exact = r.exact
  }
  const name = TYPE_DATA[c.type]
  if (!name) throw new BwError('Not a kind of item this version knows')
  const data = ((sealed ? content.typeData : content[name]) ?? {}) as Obj
  if (sealed && data.type !== name) throw new BwError('The item is not of its kind')
  const d = async (v: unknown) => (sealed ? (v == null ? '' : String(v)) : decryptMaybe(k, v as string | null))
  const record = async <K extends string>(keys: readonly K[], src: Obj) =>
    Object.fromEntries(await Promise.all(keys.map(async (f) => [f, await d(src[inside(f, sealed)])]))) as Record<K, string>
  return {
    id: c.id, orgId: c.organizationId, folderId: c.folderId, collectionIds: c.collectionIds ?? [], type: c.type as CipherType,
    name: await d(content.name), notes: await d(content.notes), favorite: c.favorite, reprompt: c.reprompt ?? 0,
    login: name === 'login' ? {
      ...(await record(['username', 'password', 'totp'], data)),
      uris: await Promise.all(list(data.uris).map(async (u) => ({ uri: await d(u.uri), match: (u.match ?? null) as UriMatch, raw: u }))),
      passwordRevisionDate: orNull(data.passwordRevisionDate),
      passkeys: await Promise.all(list(data.fido2Credentials).map(async (p): Promise<Passkey> => ({ ...(await record(PASSKEY_FIELDS, p)), creationDate: p.creationDate as string, raw: p }))),
      autofillOnPageLoad: (data.autofillOnPageLoad ?? null) as boolean | null,
    } : null,
    card: name === 'card' ? await record(CARD_FIELDS, data) : null,
    identity: name === 'identity' ? await record(IDENTITY_FIELDS, data) : null,
    other: OTHER_LABELS[c.type] ? await record(Object.keys(OTHER_LABELS[c.type]), data) : null,
    fields: await Promise.all(list(content.fields).map(async (f) => ({
      name: await d(f.name), value: await d(f.value), type: f.type as FieldType, linkedId: (f.linkedId ?? null) as number | null, raw: f,
    }))),
    history: await Promise.all(list(content.passwordHistory).map(async (h) => ({ password: await d(h.password), lastUsedDate: h.lastUsedDate as string, raw: h }))),
    attachments: await Promise.all((c.attachments ?? []).map(async (a): Promise<Attachment> => ({
      id: a.id, fileName: await decryptMaybe(k, a.fileName), size: Number(a.size), sizeName: a.sizeName, keyStr: a.key, url: a.url,
    }))),
    revisionDate: c.revisionDate, creationDate: c.creationDate ?? c.revisionDate, deletedDate: c.deletedDate ?? null, archivedDate: c.archivedDate ?? null,
    // A sealed item that cannot be written again exactly is read-only.
    edit: (c.edit ?? true) && exact,
    viewPassword: c.viewPassword ?? true, keyStr: c.key ?? null, src: { sealed, data, content: sealed ? content : {} },
  }
}

// CipherRequest is what Vaultwarden takes to make or change an item.
// encryptedFor names the account whose key encrypted it and
// encryptedByKeyId that key (the server refuses an item encrypted for
// someone else, or with a key the account no longer has).
export type CipherRequest = Omit<WireCipher, 'id' | 'revisionDate' | 'attachments' | 'collectionIds'> & {
  lastKnownRevisionDate?: string
  encryptedFor: string
  encryptedByKeyId?: string
}

// encryptItem makes the request for an item. Empty texts go as null, as
// Bitwarden's clients send them. sealNew: a new item of this account is
// sealed whole (an organisation's never is).
export async function encryptItem(item: Item, owner: SymKey, encryptedFor: string, sealNew: boolean): Promise<CipherRequest> {
  const sealed = !item.orgId && (item.src ? item.src.sealed : sealNew)
  let it = item
  // A sealed item always has a key of its own.
  if (sealed && !it.keyStr) it = { ...it, keyStr: await wrapKey(owner, await newSymKey()) }
  const k = await itemKey(owner, it.keyStr)
  const e = async (s: string) => (sealed ? s || null : encryptMaybe(k, s))
  // What came with the item goes back only in the form it came in.
  const was = it.src?.sealed === sealed ? it.src : null
  const raw = (x: { raw?: Obj }) => (was ? x.raw : undefined)
  const record = async (keys: readonly string[], src: Obj) =>
    Object.fromEntries(await Promise.all(keys.map(async (f) => [inside(f, sealed), await e(src[f] as string)]))) as Obj

  let data: Obj = { ...was?.data }
  // The server's own copy of the first address.
  delete data.uri
  if (it.login) {
    const uris = it.login.uris.filter((u) => u.uri.trim())
    Object.assign(data, await record(['username', 'password'], it.login), {
      totp: await e(it.login.totp.trim()), passwordRevisionDate: it.login.passwordRevisionDate, autofillOnPageLoad: it.login.autofillOnPageLoad,
      uris: await Promise.all(uris.map(async (u) => ({
        ...raw(u), uri: await e(u.uri.trim()), match: u.match,
        // Bitwarden's apps leave out an address without its checksum.
        ...(sealed ? {} : { uriChecksum: await e(b64(await sha256(utf8(u.uri.trim())))) }),
      }))),
    })
    const passkeys = await Promise.all(it.login.passkeys.map(async (p) => ({
      ...raw(p), ...(await record(PASSKEY_FIELDS, p)), creationDate: p.creationDate,
      ...(sealed ? { counter: Number(p.counter), discoverable: p.discoverable === 'true' } : {}),
    })))
    if (passkeys.length) data.fido2Credentials = passkeys
  } else if (it.card) Object.assign(data, await record(CARD_FIELDS, it.card))
  else if (it.identity) Object.assign(data, await record(IDENTITY_FIELDS, it.identity))
  else if (it.other) Object.assign(data, await record(Object.keys(OTHER_LABELS[it.type]), it.other))
  else data = { ...(sealed ? { secureNoteType: 0 } : { type: 0 }), ...data }

  const type = TYPE_DATA[it.type]
  const content = {
    name: await e(it.name.trim()), notes: await e(it.notes),
    fields: await Promise.all(it.fields.map(async (f) => ({ ...raw(f), name: await e(f.name), value: await e(f.value), type: f.type, linkedId: f.linkedId }))),
    passwordHistory: await Promise.all(it.history.map(async (h) => ({ ...raw(h), password: await e(h.password), lastUsedDate: h.lastUsedDate }))),
  }
  const body = sealed
    ? { name: null, notes: null, data: await inV2((m) => m.sealBlob(k.raw, JSON.stringify({ ...was?.content, ...content, typeData: { ...data, type } }))) }
    : { ...content, [type]: data }
  return {
    type: it.type, organizationId: it.orgId, folderId: it.folderId, favorite: it.favorite, reprompt: it.reprompt, ...body,
    key: it.keyStr, archivedDate: it.archivedDate, encryptedFor, encryptedByKeyId: it.orgId ? undefined : await keyId(owner),
    lastKnownRevisionDate: it.revisionDate || undefined,
  }
}

// HISTORY_KEEP: how many old passwords an item remembers (Bitwarden's 5).
const HISTORY_KEEP = 5

// withHistory records the password an edit replaced, and when.
export function withHistory(before: Item | null, after: Item): Item {
  if (!before?.login || !after.login || before.login.password === after.login.password) return after
  const now = new Date().toISOString()
  const history = before.login.password
    ? [{ password: before.login.password, lastUsedDate: now }, ...after.history].slice(0, HISTORY_KEEP)
    : after.history
  return { ...after, history, login: { ...after.login, passwordRevisionDate: now } }
}
