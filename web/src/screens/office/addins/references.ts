// References' requests (the Citations tab, hearth-references): the
// person's libraries and their collections, a page of a library's records
// (all, unfiled, a collection's, or those matching words in every field or
// in titles, creators and years only), search across every library and
// PubMed with PubMed's abstracts, a record's details, save papers into a
// library or collection, file a record in a collection, resolve records,
// and format
// citations with citeproc, which is loaded only when a citation is first
// formatted.
import { nameText, rapi, yearOf } from '../../references/rapi'
import { str, unknownOp, type Handler } from './handler'

/** personalLibrary finds the fallback destination at save time. An
 * editor opened after an account change must use that person's library. */
async function personalLibrary() {
  const l = (await rapi.libraries()).find((x) => !x.team)
  if (!l) throw new Error('Your library could not be found.')
  return l.id
}

/** tree is every readable library with its collections in one answer.
 * The panel represents a missing team or parent by zero. */
async function tree(signal: AbortSignal) {
  const libs = await rapi.tree(signal)
  return libs.map((l) => ({
    id: l.id, name: l.name, team: l.team ?? 0, can: l.can, items: l.items,
    collections: l.collections.map((c) => ({ id: c.id, parent: c.parent ?? 0, name: c.name, items: c.items })),
  }))
}

/** A page always comes from the current library and grant. The panel
 * can remain open while records are edited or team membership changes. */
function page(args: Record<string, unknown>, signal: AbortSignal) {
  const lib = Number(args.library)
  if (!Number.isSafeInteger(lib) || lib <= 0) throw new Error('No library was named.')
  const collection = Number(args.collection ?? 0)
  if (!Number.isSafeInteger(collection) || collection < 0) throw new Error('No collection was named.')
  const offset = Math.min(2147483647, Math.max(0, Math.trunc(Number(args.offset) || 0)))
  const limit = Math.min(100, Math.max(1, Math.trunc(Number(args.limit) || 50)))
  return rapi.page(lib, {
    collection, unfiled: !collection && args.unfiled === true,
    q: str(args.q).trim(), quick: args.quick === true, offset, limit,
  }, signal)
}

/** details is what the panel's details card shows of a record: the
 * whole title, every author, the journal and its volume, the
 * identifiers, the abstract, and where it is filed. */
async function details(id: number, signal: AbortSignal) {
  const r = await rapi.item(id, signal)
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

export const handle: Handler = async (op, args, { signal }) => {
  switch (op) {
    case 'tree':
      return tree(signal)
    case 'items':
      return page(args, signal)
    case 'search':
      return rapi.search(str(args.q), 20, args.quick === true, signal)
    case 'record':
      return details(Number(args.id), signal)
    case 'file': {
      // A record of the library filed in one of its collections (Save to
      // collection on the details card); the API checks the right to edit.
      const lib = Number(args.library), coll = Number(args.collection), id = Number(args.id)
      if (!(lib > 0 && coll > 0 && id > 0)) throw new Error('No collection was named.')
      await rapi.batch(lib, { ids: [id], addTo: coll })
      return { ok: true }
    }
    case 'pubmed':
      return rapi.pubmed({ q: str(args.q), limit: 15 }, signal)
    case 'addPubMed': {
      // Papers are saved into the library and collection named (the place
      // the panel is browsing, when the person may edit there), else into
      // the person's own library. The API checks the right to edit.
      const pmids = Array.isArray(args.pmids) ? args.pmids.map(str).filter(Boolean).slice(0, 50) : []
      if (!pmids.length) throw new Error('No paper was named.')
      const lib = Number(args.library) > 0 ? Number(args.library) : await personalLibrary()
      const { papers, records } = await rapi.addPubMedForCiting(lib, pmids, Number(args.collection) > 0 ? Number(args.collection) : undefined)
      if (!papers.length) return []
      // The write succeeded. An older server or a failed follow-up read
      // can leave citation data out. Retry just the read, never the add.
      const missing = papers.filter((p) => !records?.[p.id])
      const saved = { ...records }
      if (missing.length) {
        try {
          Object.assign(saved, await rapi.resolve(missing.map((p) => p.id), signal))
        } catch {
          throw new Error('The papers are in your library, but their citations could not be loaded. Open the library to cite them.')
        }
      }
      return papers.map((p) => {
        const record = saved[p.id]
        if (!record) throw new Error('The papers were saved, but a citation is no longer available. Check your library access.')
        return { pmid: p.pmid, ...record }
      })
    }
    case 'abstracts': {
      // The short abstracts shown under PubMed results, by PMID (one page
      // at a time, as the References screen's PubMed search reads them).
      const pmids = Array.isArray(args.pmids) ? args.pmids.map(str).filter((p) => /^\d{1,9}$/.test(p)).slice(0, 20) : []
      return pmids.length ? rapi.abstracts(pmids, signal) : {}
    }
    case 'resolve':
      return rapi.resolveURIs(Array.isArray(args.uris) ? args.uris.map(str).filter(Boolean).slice(0, 500) : [], signal)
    case 'resolveIds':
      return rapi.resolve(ids(args.ids), signal)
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
