// One item both ways: an encrypted cipher from Vaultwarden into an Item,
// and an Item into the cipher request Vaultwarden takes. Every text field
// is its own cipher string under the item's key (its own wrapped key when
// it has one, else its owner's: the user key, or its organisation's).
import { decrypt, decryptMaybe, encryptMaybe, symKey, type SymKey } from './crypto'
import {
  CARD_FIELDS, IDENTITY_FIELDS, type Attachment, type CipherType, type Item, type WireCipher, type WireField, type WireUri,
} from './model'

// itemKey is the key an item's fields are encrypted with.
export async function itemKey(owner: SymKey, keyStr: string | null | undefined): Promise<SymKey> {
  return keyStr ? symKey(await decrypt(owner, keyStr)) : owner
}

// decryptCipher opens one cipher. A field that does not decrypt makes the
// whole item fail, so the caller can show it as damaged rather than wrong.
export async function decryptCipher(c: WireCipher, owner: SymKey): Promise<Item> {
  const k = await itemKey(owner, c.key)
  const d = (s: string | null | undefined) => decryptMaybe(k, s)
  const record = async <K extends string>(keys: readonly K[], src: Record<string, string | null> | null | undefined) =>
    src ? (Object.fromEntries(await Promise.all(keys.map(async (f) => [f, await d(src[f])]))) as Record<K, string>) : null
  const login = c.login
    ? {
        username: await d(c.login.username),
        password: await d(c.login.password),
        totp: await d(c.login.totp),
        uris: await Promise.all((c.login.uris ?? []).map(async (u) => ({ uri: await d(u.uri), match: u.match ?? null }))),
        passwordRevisionDate: c.login.passwordRevisionDate ?? null,
      }
    : null
  const [name, notes, card, identity, fields, history, attachments] = await Promise.all([
    d(c.name),
    d(c.notes),
    record(CARD_FIELDS, c.card),
    record(IDENTITY_FIELDS, c.identity),
    Promise.all((c.fields ?? []).map(async (f) => ({ name: await d(f.name), value: await d(f.value), type: f.type, linkedId: f.linkedId ?? null }))),
    Promise.all((c.passwordHistory ?? []).map(async (h) => ({ password: await d(h.password), lastUsedDate: h.lastUsedDate }))),
    Promise.all((c.attachments ?? []).map(async (a): Promise<Attachment> => ({
      id: a.id, fileName: await d(a.fileName), size: Number(a.size), sizeName: a.sizeName, keyStr: a.key, url: a.url,
    }))),
  ])
  return {
    id: c.id, orgId: c.organizationId, folderId: c.folderId, collectionIds: c.collectionIds ?? [], type: c.type as CipherType,
    name, notes, favorite: c.favorite, reprompt: c.reprompt ?? 0, login, card: card as Item['card'], identity: identity as Item['identity'],
    fields, history, attachments, revisionDate: c.revisionDate, creationDate: c.creationDate ?? c.revisionDate,
    deletedDate: c.deletedDate ?? null, edit: c.edit ?? true, viewPassword: c.viewPassword ?? true, keyStr: c.key ?? null,
  }
}

// CipherRequest is what Vaultwarden takes to make or change an item.
// encryptedFor names the account whose key encrypted it (the server
// refuses an item encrypted for someone else).
export type CipherRequest = Omit<WireCipher, 'id' | 'revisionDate' | 'attachments' | 'collectionIds'> & { lastKnownRevisionDate?: string; encryptedFor: string }

// encryptItem makes the request for an item: every field under the
// item's key. Empty texts go as null, as Bitwarden's clients send them.
export async function encryptItem(it: Item, owner: SymKey, encryptedFor: string): Promise<CipherRequest> {
  const k = await itemKey(owner, it.keyStr)
  const e = (s: string | null | undefined) => encryptMaybe(k, s)
  const record = async (keys: readonly string[], src: Record<string, string> | null) =>
    src ? Object.fromEntries(await Promise.all(keys.map(async (f) => [f, await e(src[f])]))) : null
  const uris: WireUri[] = it.login ? await Promise.all(it.login.uris.filter((u) => u.uri.trim()).map(async (u) => ({ uri: await e(u.uri.trim()), match: u.match }))) : []
  const fields: WireField[] = await Promise.all(it.fields.map(async (f) => ({ name: await e(f.name), value: await e(f.value), type: f.type, linkedId: f.linkedId })))
  return {
    type: it.type, organizationId: it.orgId, folderId: it.folderId, name: (await e(it.name.trim()))!, notes: await e(it.notes),
    favorite: it.favorite, reprompt: it.reprompt,
    login: it.login ? { username: await e(it.login.username), password: await e(it.login.password), totp: await e(it.login.totp.trim()), uris, passwordRevisionDate: it.login.passwordRevisionDate } : null,
    card: (await record(CARD_FIELDS, it.card)) as CipherRequest['card'],
    identity: (await record(IDENTITY_FIELDS, it.identity)) as CipherRequest['identity'],
    secureNote: it.type === 2 ? { type: 0 } : null,
    fields,
    passwordHistory: await Promise.all(it.history.map(async (h) => ({ password: (await e(h.password))!, lastUsedDate: h.lastUsedDate }))),
    key: it.keyStr,
    encryptedFor,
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
