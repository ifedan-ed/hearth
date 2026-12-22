// Spaces' side of the API: the types the screens use (generated from the
// server's OpenAPI document) and small helpers for addresses and levels.
// Every rule is the server's (internal/spaces); the screens only hide what
// the server would refuse, from the level it reports.
import { api, csrfToken, type Schemas } from '../../api/client'
import type { operations } from '../../api/schema'

export type Space = Schemas['Space']
export type Home = Schemas['Home']
export type Page = Schemas['Page']
export type PageInfo = Schemas['PageInfo']
export type PageVersion = Schemas['PageVersion']
export type Block = Schemas['Block']
export type Content = Schemas['Content']
export type Library = Schemas['Library']
export type Folder = Schemas['Folder']
export type Doc = Schemas['Doc']
export type SpaceView = Schemas['SpaceView']
export type { Column, ColumnSettings, Filter } from '../tables/tapi'
export type ListInfo = Schemas['ListInfo']
export type ListPage = Schemas['ListPage']
export type Item = Schemas['Row']
export type FormView = Schemas['FormView']
export type Contents = Schemas['Contents']
export type Permissions = Schemas['Permissions']
export type SpaceObject = Schemas['Object']
export type Link = Schemas['Link']

type Json<O extends keyof operations> = operations[O] extends { responses: { 200: { content: { 'application/json': infer T } } } } ? T : never
export type NewsItem = Json<'spaces-news'>['news'][number]
export type Approval = Json<'spaces-approvals'>['approvals'][number]
export type SearchHit = Json<'space-search'>['hits'][number]
export type ItemVersion = Json<'space-item-versions'>['versions'][number]
export type Alert = Json<'space-alerts'>['alerts'][number]

export type Level = 'none' | 'read' | 'edit' | 'full'
const rank: Record<string, number> = { none: 0, read: 1, edit: 2, full: 3 }

// can reports whether a level reaches another: can(space.level, 'edit').
export function can(have: string | undefined, want: Level) {
  return rank[have ?? 'none'] >= rank[want]
}

// The web app's addresses of a space and its parts.
export const spaceHref = (slug: string, rest = '') => `/spaces/${slug}${rest}`
export const pageHref = (slug: string, id: number) => `/spaces/${slug}/pages/${id}`
export const libraryHref = (slug: string, id: number, path = '/') => `/spaces/${slug}/libraries/${id}${path && path !== '/' ? `?path=${encodeURIComponent(path)}` : ''}`
// A library's file, opened over its folder. id: only that file, whatever has
// its name later (a picture on a page follows the name).
export function docHref(slug: string, lib: number, path: string, id?: number) {
  const cut = path.lastIndexOf('/')
  const at = libraryHref(slug, lib, path.slice(0, cut) || '/')
  return `${at}${at.includes('?') ? '&' : '?'}file=${encodeURIComponent(path.slice(cut + 1))}${id ? `&expectedFileId=${id}` : ''}`
}
export const listHref = (slug: string, id: number) => `/spaces/${slug}/lists/${id}`

// The API's address of a space.
export const spaceAPI = (id: number) => `/spaces/${id}`

// A selected document carries its identity through reads and edits. Image
// blocks and news have only a path and intentionally follow that path.
export const reviewETag = (doc: Doc) =>
  'reviewEtag' in doc && typeof doc.reviewEtag === 'string' ? doc.reviewEtag : undefined
export function docQuery(doc: Doc | string) {
  if (typeof doc === 'string') return `path=${encodeURIComponent(doc)}`
  const tag = reviewETag(doc)
  return `path=${encodeURIComponent(doc.path)}&expectedFileId=${doc.id}` + (tag ? `&expectedEtag=${encodeURIComponent(tag)}` : '')
}
export const docURL = (space: number, lib: number, doc: Doc | string, download = false) =>
  `/api/v1/spaces/${space}/libraries/${lib}/content?${docQuery(doc)}${download ? '&download=1' : ''}`
export const previewURL = (space: number, lib: number, doc: Doc | string, size = 256) =>
  `/api/v1/spaces/${space}/libraries/${lib}/preview?${docQuery(doc)}&w=${size}&h=${size}`

// uploadDoc sends one file to a library (the body is the file itself).
export async function uploadDoc(space: number, lib: number, path: string, file: Blob): Promise<Doc> {
  const res = await fetch(`/api/v1/spaces/${space}/libraries/${lib}/content?path=${encodeURIComponent(path)}`, {
    method: 'PUT', body: file, credentials: 'same-origin', headers: { 'X-CSRF-Token': csrfToken() },
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    const { ApiError } = await import('../../api/client')
    throw new ApiError(res.status, data.code ?? 'error', data.message ?? res.statusText)
  }
  return data as Doc
}

export const libraryBuiltIns: Record<string, string> = { name: 'Name', modified: 'Modified', size: 'Size' }

// loadSpaces is the list of one's spaces (the Spaces home, search).
export const loadSpaces = (q = '') => api<Schemas['SpacesList']>('GET', `/spaces${q ? `?q=${encodeURIComponent(q)}` : ''}`)
