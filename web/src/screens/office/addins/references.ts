// References' requests (the Citations tab, hearth-references): the
// person's libraries and their collections, a page of a library's records
// (all, unfiled, a collection's, or those matching words in every field or
// in titles, creators and years only), search across every library and
// PubMed with PubMed's abstracts, a record's details, save papers into a
// library or collection, file a record in a collection, resolve records,
// and format
// citations with citeproc, which is loaded only when a citation is first
// formatted.
import { nameText, rapi, yearOf, type Row } from '../../references/rapi'
import { str, unknownOp, type Handler } from './handler'

/** personalLibrary is the person's own library, where papers found in
 * PubMed from the editor are added. */
let personal: Promise<number> | null = null
function personalLibrary() {
  personal ??= rapi.libraries().then((ls) => {
    const l = ls.find((x) => !x.team)
    if (!l) throw new Error('Your library could not be found.')
    return l.id
  })
  personal.catch(() => { personal = null })
  return personal
}

/** tree is every library the person can read (their own and their teams')
 * with its collections, in one answer: the panel loads it once. */
async function tree() {
  const libs = await rapi.libraries()
  const views = await Promise.all(libs.map((l) => rapi.view(l.id)))
  return libs.map((l, i) => ({
    id: l.id, name: l.name, team: l.team ?? 0, can: l.can, items: l.items,
    collections: views[i].collections.map((c) => ({ id: c.id, parent: c.parent ?? 0, name: c.name, items: c.items })),
  }))
}

/** The last list asked for, by its scope, so the panel's later pages come
 * from memory: the list statement answers a whole scope at once (fast,
 * by its index), and only a page at a time crosses to the panel. A first
 * page (offset 0) always reads it again. */
let lastList: { key: string; rows: Row[] } | null = null

/** maxPage bounds one page handed to the panel. */
const maxPage = 100

/** page is a page of one library's rows: all, unfiled, a collection's
 * (with those under it, so a parent collection is never empty) or those
 * matching words there. */
async function page(args: Record<string, unknown>) {
  const lib = Number(args.library)
  if (!Number.isInteger(lib) || lib <= 0) throw new Error('No library was named.')
  const collection = Number(args.collection) || 0
  const unfiled = args.unfiled === true
  const q = str(args.q).trim()
  const quick = args.quick === true
  const offset = Math.max(0, Number(args.offset) || 0)
  const limit = Math.min(maxPage, Math.max(1, Number(args.limit) || 50))
  const key = JSON.stringify([lib, collection, unfiled, q, quick])
  if (offset === 0 || lastList?.key !== key) {
    const rows = await rapi.items(lib, collection ? { collections: [collection], deep: true, q, quick } : { unfiled, q, quick })
    lastList = { key, rows }
  }
  const rows = lastList.rows
  return {
    total: rows.length,
    items: rows.slice(offset, offset + limit).map((r) => ({ id: r.id, title: r.title, authors: r.authors, year: r.year ?? 0, container: r.container ?? '', doi: r.doi ?? '', pmid: r.pmid ?? '' })),
  }
}

/** details is what the panel's details card shows of a record: the
 * whole title, every author, the journal and its volume, the
 * identifiers, the abstract, and where it is filed. */
async function details(id: number) {
  const r = await rapi.item(id)
  const c = r.csl
  const names = c.author?.length ? c.author : c.editor ?? []
  return {
    id: r.id, library: r.library, collections: r.collections,
    title: c.title ?? '',
    authors: names.map(nameText).filter(Boolean),
    journal: c['container-title'] ?? '', volume: c.volume ?? '', issue: c.issue ?? '', pages: c.page ?? '',
    year: yearOf(c),
    doi: c.DOI ?? '', pmid: c.PMID ?? '', abstract: c.abstract ?? '',
  }
}

/** ids reads a list of record ids from an argument (at most 500). */
const ids = (v: unknown) => (Array.isArray(v) ? v.map(Number).filter((n) => Number.isInteger(n) && n > 0).slice(0, 500) : [])

export const handle: Handler = async (op, args) => {
  switch (op) {
    case 'tree':
      return tree()
    case 'items':
      return page(args)
    case 'search':
      return rapi.search(str(args.q), 20, args.quick === true)
    case 'record':
      return details(Number(args.id))
    case 'file': {
      // A record of the library filed in one of its collections (Save to
      // collection on the details card); the API checks the right to edit.
      const lib = Number(args.library), coll = Number(args.collection), id = Number(args.id)
      if (!(lib > 0 && coll > 0 && id > 0)) throw new Error('No collection was named.')
      await rapi.batch(lib, { ids: [id], addTo: coll })
      return { ok: true }
    }
    case 'pubmed':
      return rapi.pubmed({ q: str(args.q), limit: 15 })
    case 'addPubMed': {
      // Papers are saved into the library and collection named (the place
      // the panel is browsing, when the person may edit there), else into
      // the person's own library. The API checks the right to edit.
      const pmids = Array.isArray(args.pmids) ? args.pmids.map(str).filter(Boolean).slice(0, 50) : []
      if (!pmids.length) throw new Error('No paper was named.')
      const lib = Number(args.library) > 0 ? Number(args.library) : await personalLibrary()
      const added = await rapi.addPubMed(lib, pmids, Number(args.collection) > 0 ? Number(args.collection) : undefined)
      const records = await rapi.resolve(added.map((a) => a.id))
      return added.map((a) => ({ pmid: a.pmid, ...records[String(a.id)] }))
    }
    case 'abstracts': {
      // The short abstracts shown under PubMed results, by PMID (one page
      // at a time, as the References screen's PubMed search reads them).
      const pmids = Array.isArray(args.pmids) ? args.pmids.map(str).filter((p) => /^\d{1,9}$/.test(p)).slice(0, 20) : []
      return pmids.length ? rapi.abstracts(pmids) : {}
    }
    case 'resolve':
      return rapi.resolveURIs(Array.isArray(args.uris) ? args.uris.map(str).filter(Boolean).slice(0, 500) : [])
    case 'resolveIds':
      return rapi.resolve(ids(args.ids))
    case 'styles': {
      const { styles } = await import('../../../lib/cite/engine')
      return (await styles()).map((s) => ({ id: s.id, title: s.title, kind: s.kind }))
    }
    case 'format': {
      const { format } = await import('../../../lib/cite/engine')
      return format(str(args.style), (Array.isArray(args.citations) ? args.citations : []) as Parameters<typeof format>[1], !!args.bibliography)
    }
  }
  return unknownOp(op)
}
