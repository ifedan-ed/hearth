// A PDF outline's entries as an outline tree's items, and the page each
// goes to, for the reader (screens/reader/Pdf.tsx) and the PDF workspace
// (screens/pdf/Bookmarks.tsx), which both hold a pdf.js document.
//
// An entry's destination is a name (looked up in the document's name
// tree) or explicit ([page reference, kind, ...]); its page takes a
// round trip to pdf.js's worker. A book's thousands of entries are asked
// in slices, each slice's answers awaited before the next, so the worker
// and the page stay free for drawing while the panel fills in; a page
// reference asked once is not asked again.

// The part of pdf.js's document this uses.
export type PdfDoc = {
  getOutline(): Promise<unknown[] | null>
  getDestination(id: string): Promise<unknown[] | null>
  getPageIndex(ref: { num: number; gen: number }): Promise<number>
}

// PdfOutlineEntry is an outline entry: its title, where it goes, and the
// entries under it.
export type PdfOutlineEntry = { title: string; dest: unknown; children?: PdfOutlineEntry[] }

type Raw = { title: string; dest: unknown; items?: Raw[] }
const entries = (items: Raw[]): PdfOutlineEntry[] => items.map((o) => ({ title: o.title, dest: o.dest, children: o.items?.length ? entries(o.items) : undefined }))

// readOutline is the document's outline as entries; empty when it has
// none, or when the document cannot say (closed meanwhile: a newer
// version replaced it; pdf.js then throws at the call itself, before
// there is a promise to catch from).
export async function readOutline(doc: PdfDoc): Promise<PdfOutlineEntry[]> {
  let o: unknown[] | null = null
  try {
    o = await doc.getOutline()
  } catch {
    // No outline to show.
  }
  return o?.length ? entries(o as Raw[]) : []
}

// destTarget is where an explicit destination goes on its page: the page
// reference (or index), and the height given (in PDF points from the
// page's foot), for /XYZ, /FitH and /FitBH; null for the rest.
export function destTarget(d: unknown[]): { ref: unknown; top: number | null } {
  const kind = (d[1] as { name?: string } | undefined)?.name
  const top = kind === 'XYZ' ? d[3] : kind === 'FitH' || kind === 'FitBH' ? d[2] : null
  return { ref: d[0], top: typeof top === 'number' ? top : null }
}

// explicit is an entry's destination as an explicit one (a name looked
// up), or null when it goes nowhere in this document.
export async function explicit(doc: PdfDoc, dest: unknown): Promise<unknown[] | null> {
  const d = typeof dest === 'string' ? await doc.getDestination(dest).catch(() => null) : dest
  return Array.isArray(d) && d.length ? d : null
}

// The pages already known per document: a page reference's key ("12R0")
// or a name, to its page from 1.
const known = new WeakMap<object, Map<string, number | null>>()

const SLICE = 200

// pagesOf is the page (from 1) of each destination, null for one that
// goes nowhere; signal stops it between slices.
export async function pagesOf(doc: PdfDoc, dests: readonly unknown[], signal?: AbortSignal): Promise<(number | null)[]> {
  let cache = known.get(doc)
  if (!cache) known.set(doc, (cache = new Map()))
  const out: (number | null)[] = new Array(dests.length).fill(null)
  const one = async (dest: unknown): Promise<number | null> => {
    const named = typeof dest === 'string' ? 'n:' + dest : ''
    if (named && cache.has(named)) return cache.get(named)!
    const d = await explicit(doc, dest)
    let page: number | null = null
    if (d) {
      const ref = d[0]
      if (typeof ref === 'number') page = ref + 1
      else if (ref && typeof ref === 'object' && 'num' in ref) {
        const r = ref as { num: number; gen: number }
        const key = `${r.num}R${r.gen}`
        if (cache.has(key)) page = cache.get(key)!
        else {
          page = await doc.getPageIndex(r).then((x) => x + 1, () => null)
          cache.set(key, page)
        }
      }
    }
    if (named) cache.set(named, page)
    return page
  }
  for (let from = 0; from < dests.length; from += SLICE) {
    if (signal?.aborted) break
    const to = Math.min(dests.length, from + SLICE)
    const got = await Promise.all(dests.slice(from, to).map(one))
    for (let k = 0; k < got.length; k++) out[from + k] = got[k]
  }
  return out
}
