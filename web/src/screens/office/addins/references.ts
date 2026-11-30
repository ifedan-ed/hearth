// References' requests (the Citations tab, hearth-references): search the
// person's libraries and PubMed, add papers, resolve records, and format
// citations with citeproc, which is loaded only when a citation is first
// formatted.
import { rapi } from '../../references/rapi'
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

export const handle: Handler = async (op, args) => {
  switch (op) {
    case 'search':
      return rapi.search(str(args.q), 20)
    case 'pubmed':
      return rapi.pubmed({ q: str(args.q), limit: 15 })
    case 'addPubMed': {
      const pmids = Array.isArray(args.pmids) ? args.pmids.map(str).filter(Boolean).slice(0, 50) : []
      const lib = await personalLibrary()
      const added = await rapi.addPubMed(lib, pmids)
      const records = await rapi.resolve(added.map((a) => a.id))
      return added.map((a) => ({ pmid: a.pmid, ...records[String(a.id)] }))
    }
    case 'resolve':
      return rapi.resolveURIs(Array.isArray(args.uris) ? args.uris.map(str).filter(Boolean).slice(0, 500) : [])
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
