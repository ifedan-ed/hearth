// The vault's data in two forms: as Vaultwarden sends and takes it (every
// text a cipher string; the Wire types, named as Bitwarden's API names
// them) and as the screen shows it (decrypted, in memory only).

export type CipherType = 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8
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

// raw is the entry as it came: what this version does not know in it goes
// back with it when the item is saved.
type Kept = { raw?: Obj }
export type Uri = Kept & { uri: string; match: UriMatch }
export type Field = Kept & { name: string; value: string; type: FieldType; linkedId: number | null }
export type HistoryEntry = Kept & { password: string; lastUsedDate: string }
// Passkey is a login's passkey: made and used by Bitwarden's apps, kept
// and carried along here.
export const PASSKEY_FIELDS = ['credentialId', 'keyType', 'keyAlgorithm', 'keyCurve', 'keyValue', 'rpId', 'userHandle', 'userName', 'counter', 'rpName',
  'userDisplayName', 'discoverable'] as const
export type Passkey = Kept & Record<(typeof PASSKEY_FIELDS)[number], string> & { creationDate: string }
export type Attachment = { id: string; fileName: string; size: number; sizeName: string; keyStr: string | null; url: string }

export type Login = { username: string; password: string; totp: string; uris: Uri[]; passwordRevisionDate: string | null; passkeys: Passkey[]; autofillOnPageLoad: boolean | null }
export type Card = { cardholderName: string; brand: string; number: string; expMonth: string; expYear: string; code: string }
export const IDENTITY_FIELDS = ['title', 'firstName', 'middleName', 'lastName', 'company', 'email', 'phone', 'username', 'address1', 'address2', 'address3',
  'city', 'state', 'postalCode', 'country', 'ssn', 'passportNumber', 'licenseNumber'] as const
export type Identity = Record<(typeof IDENTITY_FIELDS)[number], string>
export const CARD_FIELDS = ['cardholderName', 'brand', 'number', 'expMonth', 'expYear', 'code'] as const

// The kinds of item made in Bitwarden's apps only: shown and changed here
// through this one table of their fields.
export const OTHER_LABELS: Record<number, Record<string, string>> = {
  5: { privateKey: 'Private key', publicKey: 'Public key', keyFingerprint: 'Fingerprint' },
  6: {
    bankName: 'Bank', nameOnAccount: 'Name on account', accountType: 'Account type', accountNumber: 'Account number', routingNumber: 'Routing number',
    branchNumber: 'Branch number', pin: 'PIN', swiftCode: 'SWIFT code', iban: 'IBAN', bankContactPhone: 'Bank phone',
  },
  7: {
    firstName: 'First name', middleName: 'Middle name', lastName: 'Last name', dateOfBirth: 'Date of birth', licenseNumber: 'Licence number',
    issuingCountry: 'Issuing country', issuingState: 'Issuing state', issueDate: 'Issued', expirationDate: 'Expires', issuingAuthority: 'Issued by',
    licenseClass: 'Class',
  },
  8: {
    surname: 'Surname', givenName: 'Given name', dateOfBirth: 'Date of birth', sex: 'Sex', birthPlace: 'Place of birth', nationality: 'Nationality',
    issuingCountry: 'Issuing country', passportNumber: 'Passport number', passportType: 'Type', nationalIdentificationNumber: 'National ID number',
    issuingAuthority: 'Issued by', issueDate: 'Issued', expirationDate: 'Expires',
  },
}
export const OTHER_SECRET = new Set(['privateKey', 'accountNumber', 'pin', 'iban', 'licenseNumber', 'passportNumber', 'nationalIdentificationNumber'])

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
  // The fields of the kinds in OTHER_LABELS.
  other: Record<string, string> | null
  fields: Field[]
  history: HistoryEntry[]
  attachments: Attachment[]
  revisionDate: string
  creationDate: string
  deletedDate: string | null
  // Archived in a Bitwarden app: sent back, or saving would undo it.
  archivedDate: string | null
  // What the person may do (shared items can be read-only, or hide the
  // password).
  edit: boolean
  viewPassword: boolean
  // The item's own key, wrapped (Bitwarden's per-item keys), kept as it
  // came so saving keeps using it; null: the owner's key encrypts it.
  keyStr: string | null
  // How it came, for saving it the same way: sealed whole (V2) or field by
  // field, with the data of its type and, of a sealed one, the rest of its
  // content, which may hold what this version does not know. null: new.
  src: { sealed: boolean; data: Obj; content: Obj } | null
}

export type Folder = { id: string; name: string }
export type Org = { id: string; name: string; type: number; status: number }
// Organisation member types (Bitwarden's OrganizationUserType).
export const ORG_OWNER = 0, ORG_ADMIN = 1, ORG_USER = 2, ORG_MANAGER = 3
export type Collection = { id: string; orgId: string; name: string; readOnly: boolean; hidePasswords: boolean; manage: boolean }

// --------------------------------------------------------- on the wire --

// Obj is JSON that may hold more than this version knows.
export type Obj = Record<string, unknown>

// What each kind's data is called, on the wire and in a sealed item.
export const TYPE_DATA: Record<number, 'login' | 'secureNote' | 'card' | 'identity' | 'sshKey' | 'bankAccount' | 'driversLicense' | 'passport'> = {
  1: 'login', 2: 'secureNote', 3: 'card', 4: 'identity', 5: 'sshKey', 6: 'bankAccount', 7: 'driversLicense', 8: 'passport',
}

export type WireCipher = {
  id: string
  organizationId: string | null
  folderId: string | null
  collectionIds?: string[]
  type: number
  // null when the item is sealed whole, in data.
  name: string | null
  notes: string | null
  data?: unknown
  favorite: boolean
  reprompt?: number
  // The data of its kind is under TYPE_DATA's name.
  login?: Obj | null
  card?: Obj | null
  identity?: Obj | null
  secureNote?: Obj | null
  sshKey?: Obj | null
  bankAccount?: Obj | null
  driversLicense?: Obj | null
  passport?: Obj | null
  fields?: Obj[] | null
  passwordHistory?: Obj[] | null
  attachments?: { id: string; fileName: string; size: string | number; sizeName: string; key: string | null; url: string }[] | null
  revisionDate: string
  creationDate?: string
  deletedDate?: string | null
  archivedDate?: string | null
  edit?: boolean
  viewPassword?: boolean
  key?: string | null
}

export type WireProfile = {
  id: string
  email: string
  key: string
  privateKey: string | null
  // A V2 account's keys: also a signing key, and what it signed.
  accountKeys?: {
    publicKeyEncryptionKeyPair: { wrappedPrivateKey: string; signedPublicKey?: string | null }
    signatureKeyPair?: { wrappedSigningKey: string } | null
    securityState?: { securityState: string } | null
  } | null
  organizations: { id: string; name: string; key: string; type: number; status: number; enabled?: boolean }[]
}

export type WireSync = {
  profile: WireProfile
  folders: { id: string; name: string }[]
  collections: { id: string; organizationId: string; name: string; readOnly: boolean; hidePasswords: boolean; manage?: boolean }[]
  ciphers: WireCipher[]
  userDecryption?: {
    // Given for a while after an app moved the account to V2: the old key
    // under the new one, and the new one under the old.
    v2UpgradeToken?: { wrappedUserKey1: string; wrappedUserKey2: string } | null
    masterPasswordUnlock?: { kdf: { kdfType: number; iterations: number; memory: number | null; parallelism: number | null }; salt: string } | null
  }
}

export function emptyLogin(): Login {
  return { username: '', password: '', totp: '', uris: [], passwordRevisionDate: null, passkeys: [], autofillOnPageLoad: null }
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
    other: OTHER_LABELS[type] ? Object.fromEntries(Object.keys(OTHER_LABELS[type]).map((k) => [k, ''])) : null,
    fields: [], history: [], attachments: [], revisionDate: '', creationDate: '', deletedDate: null, archivedDate: null, edit: true, viewPassword: true, keyStr: null,
    src: null,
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

export const TYPE_NAMES: Record<CipherType, string> = { 1: 'Login', 2: 'Secure note', 3: 'Card', 4: 'Identity', 5: 'SSH key', 6: 'Bank account', 7: 'Driving licence', 8: 'Passport' }

// subtitle is the line under an item's name in the list.
export function subtitle(it: Item): string {
  if (it.login) return it.login.username
  if (it.card) return it.card.brand && it.card.number ? `${it.card.brand}, *${it.card.number.slice(-4)}` : it.card.number ? `*${it.card.number.slice(-4)}` : it.card.brand
  if (it.identity) return [it.identity.firstName, it.identity.lastName].filter(Boolean).join(' ')
  if (it.other) return it.other.bankName ?? it.other.issuingCountry ?? it.other.keyFingerprint ?? ''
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
