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
import { EventBus, LinkTarget, PDFFindController, PDFLinkService, PDFViewer } from 'pdfjs-dist/web/pdf_viewer.mjs'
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
  // jumps: the places links inside the PDF (and Contents) moved from.
  jumps: Jumps
  setDocument: (doc: Doc | null) => void
}

// Spot is where the view was: the page, and the scroll at a zoom.
type Spot = { page: number; scale: number; top: number; left: number }

// Jumps keeps the places a link inside the PDF, a named action or a
// Contents entry moved the view from, the last on top, for Back (as
// Preview's and Acrobat's back after a link). pdf.js's own PDFHistory
// would write them into the address bar, which is Hearth's router's.
export class Jumps {
  private spots: Spot[] = []
  private seen = new Set<() => void>()
  constructor(private viewer: PDFViewer, private container: HTMLElement) {}
  // keep notes where the view is now, before it moves.
  keep() {
    if (!this.viewer.pdfDocument) return
    this.spots = [...this.spots.slice(-49), { page: this.viewer.currentPageNumber, scale: this.viewer.currentScale, top: this.container.scrollTop, left: this.container.scrollLeft }]
    this.tell()
  }
  // last is the page Back goes to, or 0 when there is none.
  last() { return this.spots[this.spots.length - 1]?.page ?? 0 }
  // back returns to the last place kept: the same scroll at the same
  // zoom, else the top of its page.
  back() {
    const s = this.spots.pop()
    if (!s) return
    if (Math.abs(this.viewer.currentScale - s.scale) < 1e-6) {
      this.container.scrollTop = s.top
      this.container.scrollLeft = s.left
    } else this.viewer.currentPageNumber = s.page
    this.tell()
  }
  // clear forgets them (a new version of the file is drawn).
  clear() { this.spots = []; this.tell() }
  on(fn: () => void) { this.seen.add(fn); return () => { this.seen.delete(fn) } }
  private tell() { for (const fn of this.seen) fn() }
}

// The addresses a link may open: the web and mail, as Hearth's other
// links (ui/markdown's safeHref); pdf.js would also open ftp: and tel:.
const reWeb = /^(https?:\/\/|mailto:)[^\s]+$/i

// The page, editor and toolbar may all have different rotations. PDF.js
// uses the individual rotate property to keep the toolbar upright, so
// ordinary transform translations are in screen axes. Move only the bar.
function touchTextBars(root: HTMLElement) {
  const visible = new Set<HTMLElement>()
  const place = () => {
    const port = root.parentElement?.getBoundingClientRect()
    if (!port) return
    for (const bar of visible) {
      const editor = bar.parentElement
      const page = editor?.closest('.annotationEditorLayer')?.getBoundingClientRect()
      if (!editor || !page) continue
      const box = editor.getBoundingClientRect()
      const b = bar.getBoundingClientRect()
      if (!b.width) continue
      const gap = parseFloat(getComputedStyle(bar).getPropertyValue('--editor-toolbar-vert-offset'))
      const left = Math.max(page.left, port.left)
      const right = Math.min(page.right, port.right)
      const x = right - left >= b.width ? Math.max(left, Math.min(box.right, right) - b.width)
        : Math.max(port.left, Math.min(box.right, port.right) - b.width)
      const below = Math.min(page.bottom, port.bottom) - box.bottom
      const above = box.top - Math.max(page.top, port.top)
      const y = below >= b.height + gap || below >= above ? box.bottom + gap : box.top - gap - b.height
      // Account for the previous adjustment without resetting it and
      // forcing another layout during a drag.
      const was = new DOMMatrixReadOnly(bar.style.transform || undefined)
      bar.style.transform = `translate(${x - b.left + was.e}px, ${y - b.top + was.f}px)`
    }
  }

  // A toolbar is reused (display:none while deselected). Observe position
  // changes only for the selected editors, at most once per drag frame.
  let frame = 0
  const moved = new MutationObserver(() => {
    if (!frame) frame = requestAnimationFrame(() => { frame = 0; place() })
  })
  const sizes = new ResizeObserver(entries => {
    for (const { target, contentRect } of entries) {
      if (!(target instanceof HTMLElement)) continue
      if (contentRect.width) visible.add(target)
      else { visible.delete(target); target.style.removeProperty('transform') }
    }
    moved.disconnect()
    for (const bar of visible) {
      const editor = bar.parentElement
      if (!editor) continue
      moved.observe(editor, { attributeFilter: ['style', 'data-editor-rotation'] })
      const layer = editor.closest('.annotationEditorLayer')
      if (layer) moved.observe(layer, { attributeFilter: ['style', 'data-main-rotation'] })
    }
    place()
  })
  return {
    add: (bar: HTMLElement) => sizes.observe(bar),
    stop: () => {
      cancelAnimationFrame(frame)
      sizes.disconnect()
      moved.disconnect()
      for (const bar of visible) bar.style.removeProperty('transform')
    },
  }
}

// On touch Chromium can choose Delete for a nearby point outside the
// button, then move the click inside. Capture the original press before
// PDF.js stops propagation. Keyboard activation has no click count.
function guardPdfDelete(root: HTMLElement) {
  let missed: Element | null = null
  const down = (e: PointerEvent) => {
    missed = null
    if (e.pointerType !== 'touch' || !e.isPrimary || !(e.target instanceof Element)) return
    const button = e.target.closest('.freeTextEditor > .editToolbar button.deleteButton')
    if (!button) return
    const r = button.getBoundingClientRect()
    if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) missed = button
  }
  const click = (e: MouseEvent) => {
    const button = missed
    missed = null
    if (e.detail && e.target instanceof Node && button?.contains(e.target)) {
      e.preventDefault()
      e.stopPropagation()
    }
  }
  root.addEventListener('pointerdown', down, true)
  root.addEventListener('click', click, true)
  return () => {
    root.removeEventListener('pointerdown', down, true)
    root.removeEventListener('click', click, true)
  }
}

// PDF.js adds a floating toolbar after an annotation is selected. Its
// external delete mask can leave an empty button. Use the same icon as
// the rest of Hearth and name both controls, including for a keyboard
// user. Only watch the drawing layer while a drawing tool is active.
export function editorButtons(root: HTMLElement, trash: SVGElement) {
  const stopGuard = guardPdfDelete(root)
  const bars = matchMedia('(pointer: coarse)').matches ? touchTextBars(root) : null
  const selector = 'button.deleteButton, input.basicColorPicker, button.colorPicker, .freeTextEditor > .internal'
  const decorate = (el: Element) => {
    // PDF.js normally gets this hint from Fluent. Its :empty rule
    // paints it without adding text to the saved document.
    if (el.matches('.freeTextEditor > .internal')) {
      // Only the text belongs to the page's geometry. The buttons
      // beside it still need full phone touch targets.
      el.setAttribute('data-own-layout', '')
      el.setAttribute('aria-label', 'Text box')
      el.setAttribute('default-content', 'Type here')
      return
    }
    if (!el.closest('.editToolbar')) return
    const remove = el.classList.contains('deleteButton')
    if (remove && bars) {
      const bar = el.closest<HTMLElement>('.freeTextEditor > .editToolbar')
      if (bar) bars.add(bar)
    }
    const kind = el.closest('.freeTextEditor') ? 'text box'
      : el.closest('.highlightEditor') ? 'highlight'
        : el.closest('.inkEditor') ? 'drawing' : 'annotation'
    const label = remove ? 'Delete ' + kind : 'Change colour'
    el.setAttribute('aria-label', label)
    el.setAttribute('title', label)
    if (remove && !el.querySelector('svg')) el.append(trash.cloneNode(true))
  }
  const watch = new MutationObserver((changes) => {
    for (const change of changes) for (const el of change.addedNodes) {
      if (!(el instanceof HTMLElement)) continue
      if (el.matches(selector)) decorate(el)
      else if (el.childElementCount) el.querySelectorAll(selector).forEach(decorate)
    }
  })
  root.querySelectorAll(selector).forEach(decorate)
  watch.observe(root, { subtree: true, childList: true })
  return () => { watch.disconnect(); bars?.stop(); stopGuard() }
}

// makeSurface builds a viewer in container (absolutely placed, scrolling),
// whose first child is the pages' element.
export function makeSurface(container: HTMLDivElement): Surface {
  const bus = new EventBus()
  // The web's links open in a new tab, never over Hearth.
  const links = new PDFLinkService({ eventBus: bus, externalLinkTarget: LinkTarget.BLANK, externalLinkRel: 'noopener noreferrer nofollow' })
  const find = new PDFFindController({ eventBus: bus, linkService: links })
  const viewer = new PDFViewer({
    container, eventBus: bus, linkService: links, findController: find,
    l10n: l10n as never, annotationEditorMode: pdfjs.AnnotationEditorType.NONE,
    // Room for wide pages on a phone without huge canvases.
    maxCanvasPixels: 2 ** 24,
    // The highlight colours, by name (pdf.js's own viewer passes these).
    // Without them every highlight threw as it was made or read back
    // (getNonHCMColorName on no colours), and after a Save made in
    // Highlight the next drawing tool never came on: pdf.js turns the
    // file's highlights back into editors as a mode starts, the throw
    // left the switch unfinished, and every later switch waited on it.
    annotationEditorHighlightColors: 'yellow=#FFFF98,green=#53FFBC,blue=#80EBFF,pink=#FFCBE6,red=#FF4F5F,' +
      'yellow_HCM=#FFFFCC,green_HCM=#53FFBC,blue_HCM=#80EBFF,pink_HCM=#F6B8FF,red_HCM=#C50043',
  })
  links.setViewer(viewer)
  // A link inside the PDF (pdf.js's link layer calls these), a named
  // action or a Contents entry keeps the place first, for Back.
  const jumps = new Jumps(viewer, container)
  const goToDestination = links.goToDestination.bind(links)
  links.goToDestination = async (dest) => { jumps.keep(); return goToDestination(dest) }
  const goToPage = links.goToPage.bind(links)
  links.goToPage = (page) => { jumps.keep(); goToPage(page) }
  const named = links.executeNamedAction.bind(links)
  links.executeNamedAction = (action) => { if (action !== 'GoBack') jumps.keep(); else return jumps.back(); named(action) }
  // Any other address pdf.js would link (ftp:, tel:) is no link.
  container.addEventListener('click', (e) => {
    const a = (e.target as Element | null)?.closest?.('.annotationLayer a[href]') as HTMLAnchorElement | null
    const href = a?.getAttribute('href') ?? ''
    if (a && href && !href.startsWith('#') && !reWeb.test(href)) e.preventDefault()
  }, true)
  // Form fields' values read in their own direction: pdf.js's inputs are
  // left to right, so an Arabic value ending in digits read "2026لاغوس".
  bus.on('annotationlayerrendered', (e: { source?: { div?: HTMLElement } }) => autoDirection(e.source?.div))
  // The viewer owns its current document until it detaches the pages.
  // cleanup() alone leaves the render queue able to ask a destroyed
  // worker transport for the form fields while the next version loads.
  const setDocument = (doc: Doc | null) => {
    const previous = viewer.pdfDocument
    viewer.setDocument(doc)
    links.setDocument(doc)
    void previous?.loadingTask.destroy()
  }
  return { viewer, bus, find, jumps, setDocument }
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
