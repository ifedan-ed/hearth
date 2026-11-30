// References' calls to the API (internal/httpapi/references.go), typed
// from the API's own document. The screen, the editor's tab and the Notes
// picker all come through here.
import { api, type Schemas } from '../../api/client'

export type Library = Schemas['RefLibrary']
export type Row = Schemas['RefRow']
export type RecordFull = Schemas['RefRecord']
export type Collection = Schemas['RefCollection']
export type Tag = Schemas['RefTag']
export type Note = Schemas['RefNote']
export type LinkedFile = Schemas['RefLinkedFile']
export type Imported = Schemas['RefImported']
export type DuplicateGroup = Schemas['RefDuplicateGroup']
export type Found = Schemas['RefFound']
export type Paper = Schemas['RefPaper']
export type PubMedResults = Schemas['RefPubMedResults']
export type AddedPaper = Schemas['RefAddedPaper']
export type LibraryView = Schemas['RefLibraryView']
export type CSL = Schemas['CSLItem']
export type CSLName = Schemas['CSLName']
export type Citable = Schemas['RefCitable']

const L = (lib: number) => `/references/libraries/${lib}`

export type PubMedQuery = { q: string; from?: number; to?: number; types?: string[]; free?: boolean; sort?: 'relevance' | 'date'; offset?: number; limit?: number }

export const rapi = {
  libraries: async () => (await api<{ libraries: Library[] }>('GET', '/references/libraries')).libraries,
  view: (lib: number) => api<LibraryView>('GET', L(lib)),
  items: async (lib: number, opt: { collection?: number; trash?: boolean; q?: string } = {}) => {
    const p = new URLSearchParams()
    if (opt.collection) p.set('collection', String(opt.collection))
    if (opt.trash) p.set('trash', 'true')
    if (opt.q) p.set('q', opt.q)
    const qs = p.toString()
    return (await api<{ items: Row[] }>('GET', `${L(lib)}/items${qs ? '?' + qs : ''}`)).items
  },
  item: (id: number) => api<RecordFull>('GET', `/references/items/${id}`),
  create: (lib: number, csl: CSL, collection?: number, tags?: string[]) => api<RecordFull>('POST', `${L(lib)}/items`, { csl, collection, tags }),
  update: (id: number, change: { csl?: CSL; tags?: string[]; setTags?: boolean }) => api<RecordFull>('PATCH', `/references/items/${id}`, change),
  batch: (lib: number, b: { ids: number[]; addTo?: number; removeFrom?: number; addTags?: string[]; removeTags?: string[] }) => api('POST', `${L(lib)}/batch`, b),
  trash: (lib: number, ids: number[]) => api('POST', `${L(lib)}/trash`, { ids }),
  restore: (lib: number, ids: number[]) => api('POST', `${L(lib)}/restore`, { ids }),
  emptyTrash: (lib: number) => api<{ count: number }>('DELETE', `${L(lib)}/trash`),
  duplicates: async (lib: number) => (await api<{ groups: DuplicateGroup[] }>('GET', `${L(lib)}/duplicates`)).groups,
  importFile: (lib: number, file: File, collection?: number) =>
    api<Imported>('POST', `${L(lib)}/import?name=${encodeURIComponent(file.name)}${collection ? '&collection=' + collection : ''}`, undefined, { raw: file, type: 'application/octet-stream' }),
  importIDs: (lib: number, text: string, collection?: number) => api<Imported>('POST', `${L(lib)}/identifiers`, { text, collection }),
  addPubMed: async (lib: number, pmids: string[], collection?: number) => (await api<{ papers: AddedPaper[] }>('POST', `${L(lib)}/pubmed`, { pmids, collection })).papers,
  exportURL: (lib: number, format: string, opt: { collection?: number; ids?: number[] } = {}) => {
    const p = new URLSearchParams({ format })
    if (opt.collection) p.set('collection', String(opt.collection))
    if (opt.ids?.length) p.set('ids', opt.ids.join(','))
    return `/api/v1${L(lib)}/export?${p}`
  },
  createCollection: (lib: number, name: string, parent?: number) => api<Collection>('POST', `${L(lib)}/collections`, { name, parent }),
  updateCollection: (id: number, name: string, parent?: number) => api('PATCH', `/references/collections/${id}`, { name, parent }),
  deleteCollection: (id: number) => api('DELETE', `/references/collections/${id}`),
  addNote: (item: number, body: string) => api<Note>('POST', `/references/items/${item}/notes`, { body }),
  editNote: (id: number, body: string) => api<Note>('PATCH', `/references/notes/${id}`, { body }),
  deleteNote: (id: number) => api('DELETE', `/references/notes/${id}`),
  linkFile: (item: number, path: string) => api<LinkedFile>('POST', `/references/items/${item}/files`, { path }),
  unlinkFile: (id: number) => api('DELETE', `/references/files/${id}`),
  /** resolve reads records by id, keyed by the id as text. */
  resolve: async (ids: number[]) => (await api<{ records: Record<string, Citable> }>('POST', '/references/resolve', { ids })).records,
  /** resolveURIs reads records by the item URIs citations carry. */
  resolveURIs: async (uris: string[]) => (await api<{ records: Record<string, Citable> }>('POST', '/references/resolve', { uris })).records,
  search: async (q: string, limit = 20) => (await api<{ items: Found[] }>('GET', `/references/search?q=${encodeURIComponent(q)}&limit=${limit}`)).items,
  pubmed: (q: PubMedQuery) => {
    const p = new URLSearchParams({ q: q.q })
    if (q.from) p.set('from', String(q.from))
    if (q.to) p.set('to', String(q.to))
    if (q.types?.length) p.set('types', q.types.join(','))
    if (q.free) p.set('free', 'true')
    if (q.sort) p.set('sort', q.sort)
    if (q.offset) p.set('offset', String(q.offset))
    if (q.limit) p.set('limit', String(q.limit))
    return api<PubMedResults>('GET', `/references/pubmed?${p}`)
  },
}

/** The CSL types people pick from, with their names. */
export const TYPES: [string, string][] = [
  ['article-journal', 'Journal article'], ['book', 'Book'], ['chapter', 'Book chapter'], ['paper-conference', 'Conference paper'],
  ['report', 'Report'], ['thesis', 'Thesis'], ['webpage', 'Web page'], ['article', 'Preprint'], ['article-magazine', 'Magazine article'],
  ['article-newspaper', 'Newspaper article'], ['dataset', 'Dataset'], ['patent', 'Patent'], ['legislation', 'Legislation'],
  ['standard', 'Standard'], ['software', 'Software'], ['manuscript', 'Manuscript'], ['personal_communication', 'Personal communication'],
  ['document', 'Document'],
]

const typeNames = new Map(TYPES)

/** typeName is a CSL type in words ("Journal article"). */
export function typeName(t: string): string {
  return typeNames.get(t) ?? t.replace(/[-_]/g, ' ').replace(/^./, (c) => c.toUpperCase())
}

/** nameText is a CSL name as a person reads it. */
export function nameText(n: CSLName): string {
  if (n.literal) return n.literal
  return [n.given, n['dropping-particle'], n['non-dropping-particle'], n.family, n.suffix].filter(Boolean).join(' ')
}

/** yearOf is a CSL item's year, or 0. */
export function yearOf(it: CSL): number {
  const p = it.issued?.['date-parts']?.[0]?.[0]
  return typeof p === 'number' ? p : Number(p) || 0
}
