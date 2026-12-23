// Saved pages' requests (internal/httpapi/savedpages.go).
import { api, type Schemas } from '../../api/client'

export type SavedPage = Schemas['SavedPage']
export type SavedList = Schemas['SavedPageList']
export type OpenPage = Schemas['SavedPageOpen']
export type PageText = Schemas['SavedPageText']
export type Tag = Schemas['SavedPageTag']
export type Status = Schemas['SavedPagesStatus']
export type Test = Schemas['SavedPagesTest']
export type Offer = Schemas['SavedPagesOffer']

const P = '/saved-pages'
const e = encodeURIComponent

export const savedApi = {
  list: (q: string, tag: string, cursor = '', signal?: AbortSignal) => api<SavedList>('GET', `${P}?q=${e(q)}&tag=${e(tag)}&cursor=${e(cursor)}`, undefined, { signal }),
  inside: (q: string, signal: AbortSignal) => api<SavedList>('GET', `${P}/inside?q=${e(q)}`, undefined, { signal }),
  tags: () => api<{ tags: Tag[] }>('GET', `${P}/tags`).then((r) => r.tags),
  open: (id: string) => api<OpenPage>('GET', `${P}/${id}`),
  text: (id: string, all: boolean) => api<PageText>('GET', `${P}/${id}/text${all ? '?all=true' : ''}`),
  status: () => api<Status>('GET', `${P}/connection`),
  connect: (url: string, key: string) => api<Status>('PUT', `${P}/connection`, { url, key }),
  disconnect: () => api('DELETE', `${P}/connection`),
  test: () => api<Test>('POST', `${P}/connection/test`),
  offer: () => api<Offer>('GET', '/admin/saved-pages'),
  setOffer: (o: Offer) => api<Offer>('PUT', '/admin/saved-pages', o),
  add: (url: string) => api<Schemas['SavedPageAdded']>('POST', P, { url }),
}

// The addresses of a page's copies and media.
export const copyURL = (id: string, as: string) => `/api/v1${P}/${id}/saved/${as}`
export const mediaURL = (id: string, n: number, download = false) => `/api/v1${P}/${id}/media/${n}${download ? '?download=true' : ''}`

export const pageHref = (id: string) => `/files/saved/${id}`
export const listHref = (q: string, tag: string) => {
  const p = new URLSearchParams()
  if (q) p.set('q', q)
  if (tag) p.set('tag', tag)
  return '/files/saved' + (p.size ? `?${p}` : '')
}

// day writes when a page was saved.
const days = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
export const day = (iso: string) => days.format(new Date(iso))

// kept is the list as it was left, with how far down the page was when
// one was opened, so Back from a page returns to it at once and in place.
// Connecting another archive, or none, drops it (Settings.tsx).
export const kept: { list?: { q: string; tag: string; list: SavedList; y: number } } = {}
