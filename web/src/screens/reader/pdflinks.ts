// The links a PDF page carries (its Link annotations), drawn over the
// reader's page as a layer of anchors: a link to a place in the document
// (a destination, named or explicit, or a named action such as Next page)
// is followed by the view itself; a link to the web or to mail opens in a
// new tab. Anything else (javascript:, file:, a launch of a program) is no
// link at all. The workspace's viewer has pdf.js's own link layer
// (screens/pdf/viewer.ts); the reader draws pages itself and so needs
// this one.
import type { PDFPageProxy } from 'pdfjs-dist'

// PdfLink is one link: where it is on the page (fractions of the page as
// shown, from the top left), and what it does.
export type PdfLink = { box: [number, number, number, number]; dest?: unknown; action?: string; url?: string }

// The addresses a link may open: the web and mail, as Hearth's other
// links (ui/markdown's safeHref, internal/reader's sanitiser).
const reWeb = /^(https?:\/\/|mailto:)[^\s]+$/i
export const webHref = (url: unknown): string | null => (typeof url === 'string' && reWeb.test(url.trim()) ? url.trim() : null)

// The named actions followed in the document.
export const ACTIONS = new Set(['NextPage', 'PrevPage', 'FirstPage', 'LastPage'])

type Annotation = { subtype?: string; rect?: number[]; dest?: unknown; url?: unknown; action?: unknown }

// linksOf reads a page's links; none when it has none or they cannot be read.
export async function linksOf(page: PDFPageProxy): Promise<PdfLink[]> {
  const all = (await page.getAnnotations({ intent: 'display' }).catch(() => [])) as Annotation[]
  const vp = page.getViewport({ scale: 1 })
  const out: PdfLink[] = []
  for (const a of all) {
    if (a.subtype !== 'Link' || !a.rect || a.rect.length !== 4) continue
    const url = webHref(a.url)
    const action = typeof a.action === 'string' && ACTIONS.has(a.action) ? a.action : undefined
    const dest = a.dest ?? undefined
    if (!url && dest === undefined && !action) continue
    const [x0, y0] = vp.convertToViewportPoint(a.rect[0], a.rect[1])
    const [x1, y1] = vp.convertToViewportPoint(a.rect[2], a.rect[3])
    const box: PdfLink['box'] = [Math.min(x0, x1) / vp.width, Math.min(y0, y1) / vp.height, Math.max(x0, x1) / vp.width, Math.max(y0, y1) / vp.height]
    out.push(url ? { box, url } : { box, dest, action })
  }
  return out
}

// linkLayer is the anchors over a page; follow is called for a link inside
// the document (the web's open in a new tab by themselves).
export function linkLayer(links: PdfLink[], follow: (l: PdfLink) => void): HTMLElement {
  const layer = document.createElement('div')
  layer.className = 'rpdf-links'
  // The file's own geometry: the phones' 44 px floor for links (styles.css)
  // would stretch each over the lines below it.
  layer.dataset.ownLayout = ''
  for (const l of links) {
    const a = document.createElement('a')
    const [x0, y0, x1, y1] = l.box
    a.style.left = `${x0 * 100}%`
    a.style.top = `${y0 * 100}%`
    a.style.width = `${(x1 - x0) * 100}%`
    a.style.height = `${(y1 - y0) * 100}%`
    if (l.url) {
      a.href = l.url
      a.target = '_blank'
      a.rel = 'noopener noreferrer'
      a.title = l.url
      a.setAttribute('aria-label', l.url)
    } else {
      a.href = '#'
      a.dataset.internal = ''
      a.setAttribute('aria-label', 'Link in this document')
    }
    // Neither a tap on the page (read aloud, a highlight) nor a page
    // turn: the link alone.
    a.addEventListener('click', (e) => {
      e.stopPropagation()
      if (l.url) return
      e.preventDefault()
      follow(l)
    })
    layer.append(a)
  }
  return layer
}
