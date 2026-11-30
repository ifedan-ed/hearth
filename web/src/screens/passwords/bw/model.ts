// The vault's data in two forms: as Vaultwarden sends and takes it (every
// text a cipher string; the Wire types, named as Bitwarden's API names
// them) and as the screen shows it (decrypted, in memory only).

export type CipherType = 1 | 2 | 3 | 4
export const LOGIN = 1, NOTE = 2, CARD = 3, IDENTITY = 4

// URI match detection (Bitwarden's UriMatchType); null: the default.
export type UriMatch = 0 | 1 | 2 | 3 | 4 | 5 | null
export const URI_MATCHES: { value: UriMatch; label: string }[] = [
  { value: null, label: 'Default' },
  { value: 0, label: 'Base domain' },
  { value: 1, label: 'Host' },
  { value: 2, label: 'Starts with' },
  { value: 3, label: 'Exact' },
  { value: 4, label: 'Regular expression' },
  { value: 5, label: 'Never' },
]

// Custom field types: text, hidden, a yes/no, or linked to a login's field.
export type FieldType = 0 | 1 | 2 | 3
export const TEXT = 0, HIDDEN = 1, BOOLEAN = 2

export type Uri = { uri: string; match: UriMatch }
export type Field = { name: string; value: string; type: FieldType; linkedId: number | null }
export type HistoryEntry = { password: string; lastUsedDate: string }
export type Attachment = { id: string; fileName: string; size: number; sizeName: string; keyStr: string | null; url: string }

export type Login = { username: string; password: string; totp: string; uris: Uri[]; passwordRevisionDate: string | null }
export type Card = { cardholderName: string; brand: string; number: string; expMonth: string; expYear: string; code: string }
export const IDENTITY_FIELDS = ['title', 'firstName', 'middleName', 'lastName', 'company', 'email', 'phone', 'username', 'address1', 'address2', 'address3',
  'city', 'state', 'postalCode', 'country', 'ssn', 'passportNumber', 'licenseNumber'] as const
export type Identity = Record<(typeof IDENTITY_FIELDS)[number], string>
export const CARD_FIELDS = ['cardholderName', 'brand', 'number', 'expMonth', 'expYear', 'code'] as const

// Item is one decrypted entry.
export type Item = {
  id: string
  orgId: string | null
  folderId: string | null
  collectionIds: string[]
  type: CipherType
  name: string
  notes: string
  favorite: boolean
  reprompt: number
  login: Login | null
  card: Card | null
  identity: Identity | null
  fields: Field[]
  history: HistoryEntry[]
  attachments: Attachment[]
  revisionDate: string
  creationDate: string
  deletedDate: string | null
  // What the person may do (shared items can be read-only, or hide the
  // password).
  edit: boolean
  viewPassword: boolean
  // The item's own key, wrapped (Bitwarden's per-item keys), kept as it
  // came so saving keeps using it; null: the owner's key encrypts it.
  keyStr: string | null
}

export type Folder = { id: string; name: string }
export type Org = { id: string; name: string; type: number; status: number }
// Organisation member types (Bitwarden's OrganizationUserType).
export const ORG_OWNER = 0, ORG_ADMIN = 1, ORG_USER = 2, ORG_MANAGER = 3
export type Collection = { id: string; orgId: string; name: string; readOnly: boolean; hidePasswords: boolean; manage: boolean }

// --------------------------------------------------------- on the wire --

export type WireUri = { uri: string | null; match: UriMatch }
export type WireField = { name: string | null; value: string | null; type: FieldType; linkedId?: number | null }
export type WireCipher = {
  id: string
  organizationId: string | null
  folderId: string | null
  collectionIds?: string[]
  type: number
  name: string
  notes: string | null
  favorite: boolean
  reprompt?: number
  login?: { username: string | null; password: string | null; totp: string | null; uris: WireUri[] | null; passwordRevisionDate?: string | null } | null
  card?: Record<string, string | null> | null
  identity?: Record<string, string | null> | null
  secureNote?: { type: number } | null
  fields?: WireField[] | null
  passwordHistory?: { password: string; lastUsedDate: string }[] | null
  attachments?: { id: string; fileName: string; size: string | number; sizeName: string; key: string | null; url: string }[] | null
  revisionDate: string
  creationDate?: string
  deletedDate?: string | null
  edit?: boolean
  viewPassword?: boolean
  key?: string | null
}

export type WireProfile = {
  id: string
  email: string
  key: string
  privateKey: string | null
  organizations: { id: string; name: string; key: string; type: number; status: number; enabled?: boolean }[]
}

export type WireSync = {
  profile: WireProfile
  folders: { id: string; name: string }[]
  collections: { id: string; organizationId: string; name: string; readOnly: boolean; hidePasswords: boolean; manage?: boolean }[]
  ciphers: WireCipher[]
  userDecryption?: { masterPasswordUnlock?: { kdf: { kdfType: number; iterations: number; memory: number | null; parallelism: number | null }; salt: string } | null }
}

export function emptyLogin(): Login {
  return { username: '', password: '', totp: '', uris: [], passwordRevisionDate: null }
}
export function emptyCard(): Card {
  return { cardholderName: '', brand: '', number: '', expMonth: '', expYear: '', code: '' }
}
export function emptyIdentity(): Identity {
  return Object.fromEntries(IDENTITY_FIELDS.map((k) => [k, ''])) as Identity
}

// blankItem is a new item of a type, in a folder or collection.
export function blankItem(type: CipherType, at: { folderId?: string | null; orgId?: string | null; collectionIds?: string[] } = {}): Item {
  return {
    id: '', orgId: at.orgId ?? null, folderId: at.folderId ?? null, collectionIds: at.collectionIds ?? [], type, name: '', notes: '', favorite: false, reprompt: 0,
    login: type === LOGIN ? emptyLogin() : null, card: type === CARD ? emptyCard() : null, identity: type === IDENTITY ? emptyIdentity() : null,
    fields: [], history: [], attachments: [], revisionDate: '', creationDate: '', deletedDate: null, edit: true, viewPassword: true, keyStr: null,
  }
}

// The fields' names as people read them.
export const CARD_LABELS: Record<(typeof CARD_FIELDS)[number], string> = {
  cardholderName: 'Cardholder name', brand: 'Brand', number: 'Number', expMonth: 'Expiry month', expYear: 'Expiry year', code: 'Security code',
}
export const IDENTITY_LABELS: Record<(typeof IDENTITY_FIELDS)[number], string> = {
  title: 'Title', firstName: 'First name', middleName: 'Middle name', lastName: 'Last name', company: 'Company', email: 'E-mail', phone: 'Phone',
  username: 'User name', address1: 'Address', address2: 'Address 2', address3: 'Address 3', city: 'City', state: 'State or region',
  postalCode: 'Postal code', country: 'Country', ssn: 'National ID number', passportNumber: 'Passport number', licenseNumber: 'Licence number',
}

export const TYPE_NAMES: Record<CipherType, string> = { 1: 'Login', 2: 'Secure note', 3: 'Card', 4: 'Identity' }

// subtitle is the line under an item's name in the list.
export function subtitle(it: Item): string {
  if (it.login) return it.login.username
  if (it.card) return it.card.brand && it.card.number ? `${it.card.brand}, *${it.card.number.slice(-4)}` : it.card.number ? `*${it.card.number.slice(-4)}` : it.card.brand
  if (it.identity) return [it.identity.firstName, it.identity.lastName].filter(Boolean).join(' ')
  return ''
}

// hostOf is a URI's host, for the item's picture and the list.
export function hostOf(uri: string): string {
  try {
    return new URL(/^[a-z][a-z0-9+.-]*:/i.test(uri) ? uri : `https://${uri}`).hostname
  } catch {
    return ''
  }
}
