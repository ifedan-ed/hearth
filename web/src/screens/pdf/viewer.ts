// The workspace's drawing surface: pdf.js's own viewer (pdf_viewer.mjs),
// which draws pages only as they scroll into view, keeps a text layer for
// selection and search, fills forms in its annotation layer and hosts its
// annotation editors (highlight, ink, free text, stamp). Hearth adds the
// glue: no fetching of pdf.js's translation files (a small l10n that
// answers in English), and the conversions between the page's CSS pixels
// and PDF points that the server tools take.
import { dataOptions, keptWorker, pdfjs } from '../../lib/pdfjs'
// pdf_viewer.mjs reads pdf.js from globalThis.pdfjsLib as it loads, so the
// global is set (below, by evaluation order) before it is imported.
import './viewer-global'
import { EventBus, PDFFindController, PDFLinkService, PDFViewer } from 'pdfjs-dist/web/pdf_viewer.mjs'
import 'pdfjs-dist/web/pdf_viewer.css'

export { pdfjs }

// openPdf loads a PDF from a Hearth address on the workspace's own
// worker (lib/pdfjs.ts, keptWorker).
export const openPdf = (url: string) => pdfjs.getDocument({ url, withCredentials: true, worker: keptWorker(), ...dataOptions })
export type Doc = import('pdfjs-dist').PDFDocumentProxy
export const EditorType = pdfjs.AnnotationEditorType

// english turns a pdf.js message id into words ("pdfjs-editor-ink-button"
// -> "Editor ink button"), enough for the labels its editors set.
function english(id: string) {
  const w = id.replace(/^pdfjs-/, '').replace(/-/g, ' ')
  return w.charAt(0).toUpperCase() + w.slice(1)
}

// l10n is the interface pdf.js's viewer expects, without its Fluent files.
const l10n = {
  getLanguage: () => 'en',
  getDirection: () => 'ltr',
  get: async (ids: string | string[], _args?: unknown, fallback?: string) =>
    Array.isArray(ids) ? ids.map(english) : (fallback ?? english(ids)),
  translate: async (el: HTMLElement) => {
    for (const n of el.querySelectorAll<HTMLElement>('[data-l10n-id]')) {
      const id = n.dataset.l10nId!
      if (!n.textContent && !n.getAttribute('aria-label')) n.setAttribute('aria-label', english(id))
    }
  },
  translateOnce: async () => {},
  destroy: async () => {},
  pause: () => {},
  resume: () => {},
}

export type Surface = {
  viewer: PDFViewer
  bus: EventBus
  find: PDFFindController
  destroy: () => void
}

// makeSurface builds a viewer in container (absolutely placed, scrolling),
// whose first child is the pages' element.
export function makeSurface(container: HTMLDivElement): Surface {
  const bus = new EventBus()
  const links = new PDFLinkService({ eventBus: bus })
  const find = new PDFFindController({ eventBus: bus, linkService: links })
  const viewer = new PDFViewer({
    container, eventBus: bus, linkService: links, findController: find,
    l10n: l10n as never, annotationEditorMode: pdfjs.AnnotationEditorType.NONE,
    // Room for wide pages on a phone without huge canvases.
    maxCanvasPixels: 2 ** 24,
  })
  links.setViewer(viewer)
  // Form fields' values read in their own direction: pdf.js's inputs are
  // left to right, so an Arabic value ending in digits read "2026لاغوس".
  bus.on('annotationlayerrendered', (e: { source?: { div?: HTMLElement } }) => autoDirection(e.source?.div))
  return { viewer, bus, find, destroy: () => viewer.cleanup() }
}

// lockForm switches the form's inputs off (shown, never typed into or
// ticked): those on the pages now, and each page's as pdf.js draws it. For
// a PDF whose own security settings do not allow filling its form. It
// returns the way to stop.
export function lockForm(surface: Surface): () => void {
  const lock = (root: ParentNode | undefined) => root
    ?.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>('.annotationLayer input, .annotationLayer select, .annotationLayer textarea')
    .forEach((el) => { el.disabled = true })
  const drawn = (e: { source?: { div?: HTMLElement } }) => lock(e.source?.div)
  lock(surface.viewer.container)
  surface.bus.on('annotationlayerrendered', drawn)
  return () => surface.bus.off('annotationlayerrendered', drawn)
}

// autoDirection gives the text inputs of a page's form layer dir="auto":
// the browser then takes each value's direction from its first strong
// letter, as the field's own appearance does (the engine draws a value
// that reads from the right from the right). The field's alignment (its
// text-align from pdf.js) is unchanged.
export function autoDirection(page: HTMLElement | undefined) {
  page?.querySelectorAll<HTMLElement>('.annotationLayer input[type="text"], .annotationLayer input:not([type]), .annotationLayer textarea, .annotationLayer select')
    .forEach((el) => { el.dir = 'auto' })
}

// Box is [x0, y0, x1, y1] in PDF points from the top-left corner of the
// page as displayed (rotation applied): what the server tools take.
export type Box = [number, number, number, number]

// scaleOf is CSS pixels per point for the page element el of page view v.
export function scaleOf(viewer: PDFViewer, page: number): number {
  const v = viewer.getPageView(page - 1)
  if (!v) return 1
  const one = v.viewport.clone({ scale: 1 })
  return v.div.clientWidth / one.width || 1
}

// visibleCentre is the middle of the part of the current page that is in
// view, in points on it: where something placed without a click goes (a
// stamp, a form field), so it lands where the person is looking.
export function visibleCentre(viewer: PDFViewer): { page: number; x: number; y: number } | null {
  const n = viewer.currentPageNumber
  const div = viewer.getPageView(n - 1)?.div as HTMLElement | undefined
  const view = viewer.container as HTMLElement | undefined
  if (!div || !view) return null
  const r = div.getBoundingClientRect(), v = view.getBoundingClientRect()
  const k = scaleOf(viewer, n)
  const x = (Math.max(r.left, v.left) + Math.min(r.right, v.right)) / 2 - r.left
  const y = (Math.max(r.top, v.top) + Math.min(r.bottom, v.bottom)) / 2 - r.top
  return { page: n, x: x / k, y: y / k }
}

// pageAt finds the page element under a pointer event and the point in
// points on it.
export function pageAt(viewer: PDFViewer, e: { clientX: number; clientY: number; target: EventTarget | null }) {
  const div = (e.target as HTMLElement | null)?.closest?.('.page') as HTMLElement | null
  if (!div) return null
  const page = Number(div.dataset.pageNumber)
  const r = div.getBoundingClientRect()
  const s = scaleOf(viewer, page)
  return { page, div, x: (e.clientX - r.left) / s, y: (e.clientY - r.top) / s }
}
