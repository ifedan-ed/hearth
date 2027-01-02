// The contacts API as the screens use it.
import { api, type Schemas } from '../../api/client'

// The server always fills these in its answers (the schema marks every
// field optional, as the same shape is what one sends).
export type Contact = Schemas['Contact'] & { book: number; uri: string; etag: string; uid: string; fn: string; hasPhoto: boolean; version: string }
export type Summary = Schemas['ContactSummary']
export type Typed = Schemas['Typed']
export type Address = Schemas['ContactAddress']
export type GroupCount = Schemas['GroupCount']
export type DuplicateSet = Schemas['DuplicateSet']
export type ImportResult = Schemas['ImportResult']
export type Ref = { book: number; uri: string }
// Other contacts: people written to who are in no address book, kept by
// Mail (internal/mailapp others.go) while the person's switch is on.
export type Other = { email: string; name: string; uses: number; lastUsed: string }
export type Others = { enabled: boolean; contacts: Other[] }

const enc = encodeURIComponent

export const keyOf = (r: Ref) => `${r.book}/${r.uri}`
export const contactPath = (r: Ref) => `/contacts/c/${r.book}/${enc(r.uri)}`

export const capi = {
  list: async () => (await api<{ contacts: Summary[] | null }>('GET', '/contacts?books=all')).contacts ?? [],
  groups: async () => (await api<{ groups: GroupCount[] | null }>('GET', '/contacts/groups')).groups ?? [],
  get: (r: Ref) => api<Contact>('GET', `/contacts/${r.book}/${enc(r.uri)}`),
  create: (book: number, contact: Partial<Contact>) => api<Contact>('POST', '/contacts', { book, contact }),
  update: (r: Ref, etag: string, contact: Partial<Contact>) => api<Contact>('PUT', `/contacts/${r.book}/${enc(r.uri)}`, { etag, contact }),
  remove: (r: Ref, etag?: string) => api('DELETE', `/contacts/${r.book}/${enc(r.uri)}` + (etag ? `?etag=${enc(etag)}` : '')),
  setPhoto: (r: Ref, file: Blob) => api<Contact>('PUT', `/contacts/${r.book}/${enc(r.uri)}/photo`, undefined, { raw: file }),
  removePhoto: (r: Ref) => api<Contact>('DELETE', `/contacts/${r.book}/${enc(r.uri)}/photo`),
  copy: (r: Ref, to: number, move: boolean) => api<Contact>('POST', `/contacts/${r.book}/${enc(r.uri)}/copy`, { to, move }),
  members: (group: string, add: boolean, contacts: Ref[]) => api<{ changed: number }>('POST', '/contacts/groups/members', { group, add, contacts }),
  renameGroup: (from: string, to: string) => api<{ changed: number }>('POST', '/contacts/groups/rename', { from, to }),
  duplicates: async () => (await api<{ sets: DuplicateSet[] | null }>('GET', '/contacts/duplicates')).sets ?? [],
  merge: (contacts: Ref[]) => api<Contact>('POST', '/contacts/merge', { contacts }),
  import: (book: number, file: Blob) => api<ImportResult>('POST', `/contacts/import?book=${book}`, undefined, { raw: file }),
  others: () => api<Others>('GET', '/mail/other-contacts'),
  // Off deletes them on the server; the answer is the list after.
  setOthers: (enabled: boolean) => api<Others>('PUT', '/mail/other-contacts', { enabled }),
  // A card in the default book; the server takes the address out of
  // Other contacts.
  addOther: (o: Other) => api<{ result: string }>('PUT', '/mail/contacts', { name: o.name, email: o.email }),
  deleteOther: (email: string) => api<void>('DELETE', `/mail/other-contacts/${enc(email)}`),
}

export const photoURL = (r: Ref, etag: string, size: 64 | 128 | 256 = 64) => `/api/v1/contacts/${r.book}/${enc(r.uri)}/photo?size=${size}&v=${enc(etag)}`
export const exportURL = (book: number, uri?: string) => `/api/v1/contacts/export?book=${book}` + (uri ? `&uri=${enc(uri)}` : '')

// Kinds a phone, email or address may have, as the editor offers them.
export const phoneTypes = ['mobile', 'home', 'work', 'main', 'fax', 'pager', 'other']
export const mailTypes = ['home', 'work', 'other']
export const typeLabel: Record<string, string> = { mobile: 'Mobile', home: 'Home', work: 'Work', main: 'Main', fax: 'Fax', pager: 'Pager', other: 'Other' }

// matches says whether a summary fits a search: every word somewhere in
// its name, emails, phones (digits too), nickname or organisation.
export function matches(c: Summary, q: string): boolean {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  if (words.length === 0) return true
  const hay = [c.fn, c.email ?? '', c.phone ?? '', (c.phone ?? '').replace(/\D/g, ''), c.org ?? '', c.also ?? '', ...(c.groups ?? [])].join(' ').toLowerCase()
  return words.every((w) => hay.includes(w) || (/^\d+$/.test(w) && hay.includes(w)))
}

// birthdayText shows "9 December 1906", or "9 December" without a year.
export function birthdayText(b: string): string {
  const m = /^(\d{4}|-)-?(\d{2})-(\d{2})$/.exec(b)
  if (!m) return b
  const d = new Date(Date.UTC(m[1] === '-' ? 2000 : Number(m[1]), Number(m[2]) - 1, Number(m[3])))
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: m[1] === '-' ? undefined : 'numeric', timeZone: 'UTC' })
}

// addressLines are an address as it is written on an envelope.
export function addressLines(a: Address): string[] {
  return [a.poBox, a.extended, a.street, [a.postalCode, a.locality].filter(Boolean).join(' '), a.region, a.country].filter((x): x is string => !!x && x.trim() !== '')
}
