// Import and export, all in the browser (nothing is decrypted or read on
// a server). Formats read, from their published descriptions:
//   - Bitwarden's JSON export: plain, encrypted with the account's key,
//     or password-protected (bitwarden.com/help/encrypted-export);
//   - Bitwarden's CSV (bitwarden.com/help/condition-bitwarden-import);
//   - the Passwords app's JSON export (version 3, unencrypted) and its
//     "predefined CSV" (Label, Username, Password, Notes, Url, Custom
//     fields, Folder, Tags, Favorite, ...).
// Exports: Bitwarden's JSON, plain or password-protected.
import { b64 } from './bytes'
import { decryptCipher } from './cipher'
import { BwError, decryptText, encryptText, masterKey, random, stretch, type Argon2, type Kdf, type SymKey } from './crypto'
import {
  blankItem, CARD_FIELDS, HIDDEN, IDENTITY_FIELDS, LOGIN, NOTE, TEXT, TYPE_DATA, type CipherType, type Field, type FieldType, type Item, type Passkey, type UriMatch, type WireCipher,
} from './model'

// Parsed is what an importer found: items, and each one's folder by name
// ("Work/Clients" for a nested one), or null.
export type Parsed = { items: Item[]; folders: (string | null)[]; format: string }

// ---------------------------------------------------------------- CSV --

// csv parses RFC 4180 text: quoted fields, doubled quotes, line breaks
// inside quotes; a BOM and \r\n or \n line ends.
export function csv(text: string, delimiter = ','): string[][] {
  const rows: string[][] = []
  let row: string[] = [], field = '', quoted = false, i = 0
  const s = text.replace(/^﻿/, '')
  while (i < s.length) {
    const c = s[i]
    if (quoted) {
      if (c === '"' && s[i + 1] === '"') { field += '"'; i += 2; continue }
      if (c === '"') { quoted = false; i++; continue }
      field += c
      i++
      continue
    }
    if (c === '"' && field === '') { quoted = true; i++; continue }
    if (c === delimiter) { row.push(field); field = ''; i++; continue }
    if (c === '\r' || c === '\n') {
      row.push(field)
      rows.push(row)
      row = []
      field = ''
      i += c === '\r' && s[i + 1] === '\n' ? 2 : 1
      continue
    }
    field += c
    i++
  }
  if (field !== '' || row.length) {
    row.push(field)
    rows.push(row)
  }
  return rows.filter((r) => r.some((f) => f.trim() !== ''))
}

// records turns CSV rows into objects keyed by the header, the keys lower
// case without spaces or underscores.
function records(rows: string[][]): Record<string, string>[] {
  const [head, ...body] = rows
  if (!head) return []
  const keys = head.map((h) => h.toLowerCase().replace(/[\s_-]/g, ''))
  return body.map((r) => Object.fromEntries(keys.map((k, i) => [k, r[i] ?? ''])))
}

const truthy = (s: string | undefined) => /^(1|true|yes|wahr|ja)$/i.test((s ?? '').trim())

// ------------------------------------------------------ Bitwarden JSON --

type Texts = Record<string, string | null> | null
type ExportItem = Omit<WireCipher, 'id' | 'revisionDate' | 'organizationId' | 'collectionIds' | 'login' | 'card' | 'identity' | 'fields' | 'passwordHistory'> & {
  id?: string
  organizationId?: string | null
  collectionIds?: string[] | null
  login?: {
    username?: string | null; password?: string | null; totp?: string | null; uris?: { uri: string | null; match?: UriMatch }[] | null
    passwordRevisionDate?: string | null; fido2Credentials?: Passkey[] | null; autofillOnPageLoad?: boolean | null
  } | null
  card?: Texts
  identity?: Texts
  fields?: { name: string | null; value: string | null; type: FieldType; linkedId?: number | null }[] | null
  passwordHistory?: { password: string; lastUsedDate: string }[] | null
}
type ExportFile = {
  encrypted: boolean
  passwordProtected?: boolean
  salt?: string
  kdfType?: number
  kdfIterations?: number
  kdfMemory?: number | null
  kdfParallelism?: number | null
  encKeyValidation_DO_NOT_EDIT?: string
  data?: string
  folders?: { id: string; name: string }[]
  items?: ExportItem[]
}

// fromExportItem reads one plain item of Bitwarden's export.
function fromExportItem(x: ExportItem): Item {
  const type = (TYPE_DATA[x.type] ? x.type : NOTE) as CipherType
  const it = blankItem(type)
  it.name = x.name || '(no name)'
  it.notes = x.notes ?? ''
  it.favorite = !!x.favorite
  it.reprompt = x.reprompt ?? 0
  if (it.login && x.login) {
    it.login = {
      username: x.login.username ?? '', password: x.login.password ?? '', totp: x.login.totp ?? '',
      uris: (x.login.uris ?? []).map((u) => ({ uri: u.uri ?? '', match: u.match ?? null })), passwordRevisionDate: x.login.passwordRevisionDate ?? null,
      passkeys: x.login.fido2Credentials ?? [], autofillOnPageLoad: x.login.autofillOnPageLoad ?? null,
    }
  }
  if (it.card && x.card) for (const k of CARD_FIELDS) it.card[k] = x.card[k] ?? ''
  if (it.identity && x.identity) for (const k of IDENTITY_FIELDS) it.identity[k] = x.identity[k] ?? ''
  const other = x[TYPE_DATA[type]] as Texts
  if (it.other && other) for (const k of Object.keys(it.other)) it.other[k] = other[k] ?? ''
  it.fields = (x.fields ?? []).map((f) => ({ name: f.name ?? '', value: f.value ?? '', type: f.type, linkedId: f.linkedId ?? null }))
  it.history = (x.passwordHistory ?? []).map((h) => ({ password: h.password, lastUsedDate: h.lastUsedDate }))
  return it
}

function folderPicker(folders: { id: string; name: string }[] | undefined) {
  const byId = new Map((folders ?? []).map((f) => [f.id, f.name]))
  return (id: string | null | undefined) => (id ? byId.get(id) ?? null : null)
}

// passwordKey is the key of a password-protected export: the KDF over the
// file's password with its own salt, stretched as an account's is.
async function passwordKey(password: string, salt: string, kdf: Kdf, argon2: Argon2): Promise<SymKey> {
  const master = await masterKey(password, salt, kdf, argon2)
  try {
    return await stretch(master)
  } finally {
    master.fill(0)
  }
}

export type Opener = {
  // The file's password, asked for when it is password-protected.
  password?: string
  argon2: Argon2
  // The account's own key, for an export "with this account's key".
  accountKey?: SymKey
}

// bitwardenJson reads a Bitwarden JSON export of any of its three kinds.
export async function bitwardenJson(text: string, open: Opener): Promise<Parsed> {
  let f = JSON.parse(text) as ExportFile
  const protectedFile = !!(f.encrypted && f.passwordProtected)
  if (protectedFile) {
    if (!open.password) throw new NeedPassword()
    const kdf: Kdf = { type: (f.kdfType ?? 0) as 0 | 1, iterations: f.kdfIterations ?? 600000, memory: f.kdfMemory, parallelism: f.kdfParallelism }
    const key = await passwordKey(open.password, f.salt ?? '', kdf, open.argon2)
    try {
      await decryptText(key, f.encKeyValidation_DO_NOT_EDIT ?? '')
    } catch {
      throw new BwError('Wrong password for this file')
    }
    f = JSON.parse(await decryptText(key, f.data ?? '')) as ExportFile
  } else if (f.encrypted) {
    const key = open.accountKey
    if (!key) throw new BwError('This file is encrypted for a Bitwarden account')
    try {
      await decryptText(key, f.encKeyValidation_DO_NOT_EDIT ?? '')
    } catch {
      throw new BwError('This file was encrypted for another account')
    }
    const folders = await Promise.all((f.folders ?? []).map(async (x) => ({ id: x.id, name: await decryptText(key, x.name) })))
    const folderOf = folderPicker(folders)
    const items = await Promise.all((f.items ?? []).map(async (x) => ({ item: await decryptCipher({ ...x, id: '', organizationId: null, revisionDate: '' } as WireCipher, key), folder: folderOf(x.folderId) })))
    return {
      items: items.map(({ item }) => ({ ...item, id: '', keyStr: null, src: null, edit: true, folderId: null, collectionIds: [], attachments: [], revisionDate: '', creationDate: '' })),
      folders: items.map((x) => x.folder), format: 'Bitwarden (encrypted JSON)',
    }
  }
  const folderOf = folderPicker(f.folders)
  const items = f.items ?? []
  return { items: items.map(fromExportItem), folders: items.map((x) => folderOf(x.folderId)), format: protectedFile ? 'Bitwarden (password-protected JSON)' : 'Bitwarden (JSON)' }
}

// NeedPassword: the file is password-protected; ask, then try again.
export class NeedPassword extends Error {}

// ------------------------------------------------------- Bitwarden CSV --

export function bitwardenCsv(text: string): Parsed {
  const recs = records(csv(text))
  const items: Item[] = [], folders: (string | null)[] = []
  for (const r of recs) {
    const it = blankItem(r.type === 'note' ? NOTE : LOGIN)
    it.name = r.name || '(no name)'
    it.notes = r.notes ?? ''
    it.favorite = truthy(r.favorite)
    it.reprompt = r.reprompt === '1' ? 1 : 0
    it.fields = fieldLines(r.fields ?? '', ': ')
    if (it.login) {
      it.login.username = r.loginusername ?? ''
      it.login.password = r.loginpassword ?? ''
      it.login.totp = r.logintotp ?? ''
      it.login.uris = (r.loginuri ?? '').split(/[,\n]/).map((u) => u.trim()).filter(Boolean).map((uri) => ({ uri, match: null }))
    }
    items.push(it)
    folders.push(r.folder?.trim() || null)
  }
  return { items, folders, format: 'Bitwarden (CSV)' }
}

// fieldLines reads custom fields written one per line as "name<sep>value".
function fieldLines(s: string, sep: string): Field[] {
  return s.split(/\r?\n/).filter((l) => l.trim()).map((l) => {
    const at = l.indexOf(sep)
    return at < 0 ? { name: l.trim(), value: '', type: TEXT, linkedId: null } : { name: l.slice(0, at).trim(), value: l.slice(at + sep.length), type: TEXT, linkedId: null }
  })
}

// ---------------------------------------------- the Passwords app --

type AppPassword = {
  label?: string; username?: string; password?: string; notes?: string; url?: string; folder?: string; favorite?: boolean; tags?: string[]
  customFields?: { label?: string; type?: string; value?: string }[] | string
}
type AppFile = { version?: number; encrypted?: boolean; passwords?: AppPassword[]; folders?: { id: string; label: string; parent?: string }[]; tags?: { id: string; label: string }[] }

// The Passwords app's root folder id.
const APP_ROOT = '00000000-0000-0000-0000-000000000000'

// appField maps one of its custom fields: secrets stay hidden; e-mail, web
// address, file and data fields are text.
function appField(f: { label?: string; type?: string; value?: string }): Field {
  return { name: f.label ?? '', value: String(f.value ?? ''), type: f.type === 'secret' ? HIDDEN : TEXT, linkedId: null }
}

function appItem(p: AppPassword, tagNames: string[], fields: Field[]): Item {
  const it = blankItem(LOGIN)
  it.name = p.label || p.url || '(no name)'
  it.notes = p.notes ?? ''
  it.favorite = !!p.favorite
  it.login!.username = p.username ?? ''
  it.login!.password = p.password ?? ''
  if (p.url) it.login!.uris = [{ uri: p.url, match: null }]
  it.fields = [...fields]
  // Bitwarden has no tags: they are kept as a field.
  if (tagNames.length) it.fields.push({ name: 'Tags', value: tagNames.join(', '), type: TEXT, linkedId: null })
  return it
}

export function passwordsAppJson(text: string): Parsed {
  const f = JSON.parse(text) as AppFile
  if (f.encrypted) throw new BwError('Export from the Passwords app without a password, then import that file')
  const folders = new Map((f.folders ?? []).map((x) => [x.id, x]))
  // A folder's path, "Parent/Child", as Bitwarden nests folders by name.
  const path = (id: string | undefined, depth = 0): string | null => {
    const x = id && id !== APP_ROOT ? folders.get(id) : undefined
    if (!x || depth > 20) return null
    const up = path(x.parent, depth + 1)
    return up ? `${up}/${x.label}` : x.label
  }
  const tags = new Map((f.tags ?? []).map((t) => [t.id, t.label]))
  const items: Item[] = [], names: (string | null)[] = []
  for (const p of f.passwords ?? []) {
    const fields = Array.isArray(p.customFields) ? p.customFields.filter((c) => c.type !== 'data' || c.value).map(appField) : []
    items.push(appItem(p, (p.tags ?? []).map((t) => tags.get(t) ?? '').filter(Boolean), fields))
    names.push(path(p.folder))
  }
  return { items, folders: names, format: 'Passwords export (JSON)' }
}

export function passwordsAppCsv(text: string): Parsed {
  const recs = records(csv(text))
  const items: Item[] = [], names: (string | null)[] = []
  for (const r of recs) {
    // Custom fields: one per line, "label, type: value".
    const fields = (r.customfields ?? '').split(/\r?\n/).filter((l) => l.trim()).map((l) => {
      const m = /^(.*?), (\w+): (.*)$/.exec(l)
      return m ? appField({ label: m[1], type: m[2], value: m[3] }) : appField({ label: l, value: '' })
    })
    const tagNames = (r.taglabels ?? r.tags ?? '').split(',').map((t) => t.trim()).filter(Boolean)
    items.push(appItem({ label: r.label, username: r.username, password: r.password, notes: r.notes, url: r.url, favorite: truthy(r.favorite) }, tagNames, fields))
    names.push((r.folderlabel ?? r.folder ?? '').trim() || null)
  }
  return { items, folders: names, format: 'Passwords export (CSV)' }
}

// parseImport reads a file in whichever of the formats it is.
export async function parseImport(name: string, text: string, open: Opener): Promise<Parsed> {
  const t = text.replace(/^﻿/, '').trimStart()
  if (t.startsWith('{')) {
    const f = JSON.parse(t) as Record<string, unknown>
    if ('passwords' in f || ('version' in f && !('items' in f))) return passwordsAppJson(t)
    if ('items' in f || 'encrypted' in f) return bitwardenJson(t, open)
    throw new BwError('Not a Bitwarden or Passwords export')
  }
  const head = (csv(t.split(/\r?\n/, 1)[0])[0] ?? []).map((h) => h.toLowerCase().replace(/[\s_-]/g, ''))
  if (head.includes('loginusername') || head.includes('loginpassword')) return bitwardenCsv(t)
  if (head.includes('label') && head.includes('password')) return passwordsAppCsv(t)
  throw new BwError(`${name}: not a Bitwarden or Passwords export`)
}

// -------------------------------------------------------------- export --

function exportItem(it: Item, folderId: string | null) {
  return {
    id: it.id, organizationId: null, folderId, type: it.type, reprompt: it.reprompt, name: it.name, notes: it.notes || null, favorite: it.favorite,
    login: it.login ? { uris: it.login.uris.map((u) => ({ match: u.match, uri: u.uri })), username: it.login.username || null, password: it.login.password || null, totp: it.login.totp || null,
      fido2Credentials: it.login.passkeys.map(({ raw: _, ...p }) => p) } : undefined,
    card: it.card ? Object.fromEntries(CARD_FIELDS.map((k) => [k, it.card![k] || null])) : undefined,
    identity: it.identity ? Object.fromEntries(IDENTITY_FIELDS.map((k) => [k, it.identity![k] || null])) : undefined,
    secureNote: it.type === NOTE ? { type: 0 } : undefined,
    ...(it.other ? { [TYPE_DATA[it.type]]: Object.fromEntries(Object.entries(it.other).map(([k, v]) => [k, v || null])) } : {}),
    fields: it.fields.map((f) => ({ name: f.name, value: f.value, type: f.type, linkedId: f.linkedId })),
    passwordHistory: it.history.length ? it.history.map((h) => ({ password: h.password, lastUsedDate: h.lastUsedDate })) : null,
    collectionIds: null,
  }
}

// exportPlain is Bitwarden's plain JSON export of the personal vault.
export function exportPlain(items: Item[], folders: { id: string; name: string }[]): string {
  const ids = new Set(folders.map((f) => f.id))
  return JSON.stringify({
    encrypted: false,
    folders: folders.map((f) => ({ id: f.id, name: f.name })),
    items: items.map((it) => exportItem(it, it.folderId && ids.has(it.folderId) ? it.folderId : null)),
  }, null, 2)
}

// exportProtected is Bitwarden's password-protected export: the plain
// export encrypted with a key from the file's own password (PBKDF2,
// 600,000 rounds, a random salt), readable by any Bitwarden client.
export async function exportProtected(plain: string, password: string, argon2: Argon2): Promise<string> {
  const salt = b64(random(16))
  const kdf: Kdf = { type: 0, iterations: 600000 }
  const key = await passwordKey(password, salt, kdf, argon2)
  const out = {
    encrypted: true, passwordProtected: true, salt, kdfType: 0, kdfIterations: 600000, kdfMemory: null, kdfParallelism: null,
    encKeyValidation_DO_NOT_EDIT: await encryptText(key, crypto.randomUUID()),
    data: await encryptText(key, plain),
  }
  key.raw.fill(0)
  return JSON.stringify(out, null, 2)
}

