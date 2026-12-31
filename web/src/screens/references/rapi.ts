// References' calls to the API (internal/httpapi/references.go), typed
// from the API's own document. The screen, the editor's tab and the Notes
// picker all come through here.
import { api, type Schemas } from '../../api/client'
import type { Progress } from '../../api/progress'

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
export type Match = Schemas['RefMatch']
export type MergePlan = Schemas['RefMergePlan']
export type MergeField = Schemas['RefMergeField']

/** Which records a list shows: the library's, the trash's, the unfiled,
 * or those of some collections (with those under them when deep). */
export type ListScope = { collections?: number[]; deep?: boolean; unfiled?: boolean; trash?: boolean }

const L = (lib: number) => `/references/libraries/${lib}`

export type PubMedQuery = { q: string; from?: number; to?: number; types?: string[]; free?: boolean; sort?: 'relevance' | 'date'; offset?: number; limit?: number }

export const rapi = {
  libraries: async () => (await api<{ libraries: Library[] }>('GET', '/references/libraries')).libraries,
  tree: async (signal: AbortSignal) =>
    (await api<Schemas['RefTreeOutBody']>('GET', '/references/tree', undefined, { signal })).libraries,
  /** A page for the citation picker. A collection includes its children. */
  page: (lib: number, opt: { collection: number; unfiled: boolean; q: string; quick: boolean; offset: number; limit: number }, signal: AbortSignal) => {
    const p = new URLSearchParams({ offset: String(opt.offset), limit: String(opt.limit) })
    if (opt.collection) p.set('collection', String(opt.collection))
    if (opt.unfiled) p.set('unfiled', 'true')
    if (opt.q) p.set('q', opt.q)
    if (opt.q && opt.quick) p.set('quick', 'true')
    return api<Schemas['RefPage']>('GET', `${L(lib)}/page?${p}`, undefined, { signal })
  },
  view: (lib: number) => api<LibraryView>('GET', L(lib)),
  /** items is a library's rows; quick looks for q in titles, creators and
   * years only (Zotero's "Title, Creator, Year"). */
  items: async (lib: number, opt: ListScope & { q?: string; quick?: boolean } = {}) => {
    const p = new URLSearchParams()
    if (opt.collections?.length) p.set('collections', opt.collections.join(','))
    if (opt.deep) p.set('deep', 'true')
    if (opt.unfiled) p.set('unfiled', 'true')
    if (opt.trash) p.set('trash', 'true')
    if (opt.q) p.set('q', opt.q)
    if (opt.q && opt.quick) p.set('quick', 'true')
    const qs = p.toString()
    return (await api<{ items: Row[] }>('GET', `${L(lib)}/items${qs ? '?' + qs : ''}`)).items
  },
  item: (id: number, signal?: AbortSignal) => api<RecordFull>('GET', `/references/items/${id}`, undefined, { signal }),
  create: (lib: number, csl: CSL, collection?: number, tags?: string[]) => api<RecordFull>('POST', `${L(lib)}/items`, { csl, collection, tags }),
  update: (id: number, change: { csl?: CSL; tags?: string[]; setTags?: boolean }) => api<RecordFull>('PATCH', `/references/items/${id}`, change),
  batch: (lib: number, b: { ids: number[]; addTo?: number; removeFrom?: number; addTags?: string[]; removeTags?: string[] }) => api('POST', `${L(lib)}/batch`, b),
  trash: (lib: number, ids: number[]) => api('POST', `${L(lib)}/trash`, { ids }),
  restore: (lib: number, ids: number[]) => api('POST', `${L(lib)}/restore`, { ids }),
  emptyTrash: (lib: number) => api<{ count: number }>('DELETE', `${L(lib)}/trash`),
  /** duplicates lists a library's duplicate groups, or those with two
   * records or more in a collection and those under it. */
  duplicates: async (lib: number, collection?: number) =>
    (await api<{ groups: DuplicateGroup[] }>('GET', `${L(lib)}/duplicates${collection ? `?collection=${collection}&deep=true` : ''}`)).groups,
  mergePlan: (lib: number, ids: number[], keep?: number) => api<MergePlan>('POST', `${L(lib)}/merge/plan`, { ids, keep }),
  merge: (lib: number, ids: number[], keep: number, picks: Record<string, number>) => api<RecordFull>('POST', `${L(lib)}/merge`, { ids, keep, picks }),
  /** distinct says the records are not duplicates (undo takes it back). */
  distinct: (lib: number, ids: number[], undo = false) => api('POST', `${L(lib)}/distinct`, { ids, undo }),
  /** importFile reads a reference file; copies imports records already in
   * the library as copies instead of using the library's. */
  importFile: (lib: number, file: File, collection?: number, copies = false, onProgress?: Progress) => {
    const p = new URLSearchParams({ name: file.name })
    if (collection) p.set('collection', String(collection))
    if (copies) p.set('copies', 'true')
    return api<Imported>('POST', `${L(lib)}/import?${p}`, undefined, { raw: file, type: 'application/octet-stream', onProgress })
  },
  importIDs: (lib: number, text: string, collection?: number) => api<Imported>('POST', `${L(lib)}/identifiers`, { text, collection }),
  addPubMed: async (lib: number, pmids: string[], collection?: number) => (await api<{ papers: AddedPaper[] }>('POST', `${L(lib)}/pubmed`, { pmids, collection })).papers,
  /** A document also needs the saved citation data. Request it with
   * the add, leaving the ordinary library response small. */
  addPubMedForCiting: (lib: number, pmids: string[], collection?: number) =>
    api<Schemas['RefPubMedAddOutBody']>('POST', `${L(lib)}/pubmed?cite=true`, { pmids, collection }),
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
  resolve: async (ids: number[], signal?: AbortSignal) => (await api<{ records: Record<string, Citable> }>('POST', '/references/resolve', { ids }, { signal })).records,
  /** resolveURIs reads records by the item URIs citations carry. */
  resolveURIs: async (uris: string[], signal?: AbortSignal) => (await api<{ records: Record<string, Citable> }>('POST', '/references/resolve', { uris }, { signal })).records,
  search: async (q: string, limit = 20, quick = false, signal?: AbortSignal) =>
    (await api<{ items: Found[] }>('GET', `/references/search?q=${encodeURIComponent(q)}&limit=${limit}${quick ? '&quick=true' : ''}`, undefined, { signal })).items,
  /** abstracts reads a page of PubMed results' abstracts, by PMID. */
  abstracts: async (pmids: string[], signal?: AbortSignal) => (await api<{ abstracts: Record<string, string> }>('GET', `/references/pubmed/abstracts?pmids=${pmids.join(',')}`, undefined, { signal })).abstracts,
  pubmed: (q: PubMedQuery, signal?: AbortSignal) => {
    const p = new URLSearchParams({ q: q.q })
    if (q.from) p.set('from', String(q.from))
    if (q.to) p.set('to', String(q.to))
    if (q.types?.length) p.set('types', q.types.join(','))
    if (q.free) p.set('free', 'true')
    if (q.sort) p.set('sort', q.sort)
    if (q.offset) p.set('offset', String(q.offset))
    if (q.limit) p.set('limit', String(q.limit))
    return api<PubMedResults>('GET', `/references/pubmed?${p}`, undefined, { signal })
  },
}

/** A collection in a tree: each followed by those inside it, with its
 * depth, its parents' ids and whether it has collections inside it. */
export type TreeRow = { c: Collection; depth: number; parents: number[]; kids: boolean }

/** collectionTree orders a library's collections as a tree. */
export function collectionTree(cols: Collection[]): TreeRow[] {
  const kids = new Map<number, Collection[]>()
  for (const c of cols) kids.set(c.parent ?? 0, [...(kids.get(c.parent ?? 0) ?? []), c])
  const out: TreeRow[] = []
  const walk = (parent: number, parents: number[]) => {
    for (const c of kids.get(parent) ?? []) {
      out.push({ c, depth: parents.length, parents, kids: kids.has(c.id) })
      walk(c.id, [...parents, c.id])
    }
  }
  walk(0, [])
  return out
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

const containerLabels: Readonly<Record<string, string>> = {
  'article-journal': 'Journal', book: 'Series', chapter: 'Book title', 'paper-conference': 'Proceedings',
  article: 'Preprint server', webpage: 'Website', 'article-magazine': 'Magazine',
  'article-newspaper': 'Newspaper', dataset: 'Repository', software: 'Repository', report: 'Series',
}

export function containerLabel(type: string): string {
  return containerLabels[type] ?? 'Source'
}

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
