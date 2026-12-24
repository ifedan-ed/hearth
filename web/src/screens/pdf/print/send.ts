// Handing pages of a PDF to the browser's print dialog. Everything
// happens in the browser: the bytes are those already opened on screen,
// so nothing new is asked of the server, a mark the server put on them
// stays, and a file encrypted end to end is never sent anywhere.
//
// Two ways, both told exactly the chosen pages:
// - Chrome and Edge on a computer print a PDF from a hidden frame: they
//   are given a PDF of the chosen pages (pdf.js writes it in its worker),
//   so text stays text and each page keeps its own size.
// - Firefox does not let a page print the PDF in its frame, and on phones
//   print() in a frame prints the page around it; Safari's is not proven.
//   There each page is drawn as a picture, one after the other, into this
//   page, and print.css leaves only the pictures on paper.
import { drawScale } from '../../../lib/pdfpixels'
import { dataOptions, keptWorker, pdfjs } from '../../../lib/pdfjs'

// Ready is what is prepared: print opens the browser's dialog, drop lets
// go of it. The browser reads it for as long as its dialog is open and
// does not say reliably when that ends, so the caller keeps it until the
// next print or until the PDF is closed.
export type Ready = { print: () => void; drop: () => void }

// MARKS are the annotations people put on a PDF: comments and what is
// drawn or written over the pages. Form fields and links are not.
const MARKS = new Set(['Text', 'FreeText', 'Highlight', 'Underline', 'Squiggly', 'StrikeOut', 'Ink', 'Line', 'Square', 'Circle',
  'Polygon', 'PolyLine', 'Stamp', 'Caret', 'FileAttachment', 'Sound', 'Popup', 'Redact'])

type Brands = { mobile: boolean; platform: string }

// printsFrames says whether this browser prints a PDF from a frame:
// Chrome's engine on a computer, with its PDF viewer on. (Only that
// engine has userAgentData.)
export function printsFrames(): boolean {
  const ua = (navigator as Navigator & { userAgentData?: Brands }).userAgentData
  return !!ua && !ua.mobile && ua.platform !== 'Android' && navigator.pdfViewerEnabled
}

export type Job = {
  bytes: Uint8Array
  pages: number[]
  // all: pages is the whole document.
  all: boolean
  // marks: comments and marks are printed.
  marks: boolean
  // frames: a frame may be used (printsFrames, and the page allows it).
  frames: boolean
  signal: AbortSignal
  // onPage: page i of the chosen ones is being drawn.
  onPage: (i: number) => void
}

// prepare makes the chosen pages ready for the browser's dialog.
export async function prepare({ bytes, pages, all, marks, frames, signal, onPage }: Job): Promise<Ready> {
  if (frames && all && marks) return frame(bytes)
  const task = pdfjs.getDocument({ data: bytes, worker: keptWorker(), ...dataOptions })
  try {
    const doc = await task.promise
    if (!marks) await leaveOutMarks(doc, pages, signal)
    // The PDF pdf.js writes has no layers: a hidden one would print. Such
    // a file, and one pdf.js cannot take apart (null), is drawn.
    const layers = [...await doc.getOptionalContentConfig()].length > 0
    signal.throwIfAborted()
    const part = frames && !layers ? await doc.extractPages([{ document: null, includePages: pages.map((n) => n - 1) }]) : null
    signal.throwIfAborted()
    return part ? await frame(part) : await pictures(doc, pages, signal, onPage)
  } finally {
    void task.destroy()
  }
}

// leaveOutMarks takes the marks of the chosen pages out of this copy of
// the document, as pdf.js's editors note one deleted: both the PDF it
// writes and the pages it draws for printing are then without them.
async function leaveOutMarks(doc: pdfjs.PDFDocumentProxy, pages: number[], signal: AbortSignal) {
  for (const n of pages) {
    signal.throwIfAborted()
    const page = await doc.getPage(n)
    for (const a of await page.getAnnotations({ intent: 'any' })) {
      if (MARKS.has(a.subtype)) doc.annotationStorage.setValue(`pdfjs_internal_editor_${a.id}`, { deleted: true, id: a.id, popupRef: a.popupRef, pageIndex: n - 1 })
    }
    page.cleanup()
  }
}

// frame loads a PDF into a hidden frame.
function frame(bytes: Uint8Array): Promise<Ready> {
  const url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: 'application/pdf' }))
  const f = document.createElement('iframe')
  f.className = 'pdf-print-frame'
  f.title = 'Print'
  f.tabIndex = -1
  f.setAttribute('aria-hidden', 'true')
  const drop = () => { f.remove(); URL.revokeObjectURL(url) }
  return new Promise((resolve) => {
    f.onload = () => resolve({ print: () => f.contentWindow?.print(), drop })
    f.src = url
    document.body.append(f)
  })
}

// dpiFor is how finely pages are drawn: as sharp as a printer shows for
// a few, less for many, so hundreds still fit in a phone's memory.
const dpiFor = (pages: number) => (pages <= 20 ? 300 : pages <= 100 ? 200 : 150)

// pictures draws the pages one at a time on one canvas, so the tab stays
// usable and holds one page's pixels, not every page's. A page lying the
// other way than the first is turned to fill the same paper.
async function pictures(doc: pdfjs.PDFDocumentProxy, pages: number[], signal: AbortSignal, onPage: (i: number) => void): Promise<Ready> {
  const box = document.createElement('div')
  box.className = 'pdf-print-pages'
  const sheet = new CSSStyleSheet()
  const urls: string[] = []
  const canvas = document.createElement('canvas')
  const drop = () => {
    box.remove()
    for (const u of urls) URL.revokeObjectURL(u)
    document.adoptedStyleSheets = document.adoptedStyleSheets.filter((s) => s !== sheet)
  }
  try {
    let paper: { width: number; height: number } | undefined
    for (const [i, n] of pages.entries()) {
      signal.throwIfAborted()
      onPage(i + 1)
      const page = await doc.getPage(n)
      const flat = page.getViewport({ scale: 1 })
      paper ??= { width: flat.width, height: flat.height }
      const turn = (flat.width > flat.height) !== (paper.width > paper.height)
      const rotation = (page.rotate + (turn ? 90 : 0)) % 360
      const size = page.getViewport({ scale: 1, rotation })
      const viewport = page.getViewport({ scale: drawScale(size.width, size.height, dpiFor(pages.length) / 72, 1), rotation })
      canvas.width = Math.floor(viewport.width)
      canvas.height = Math.floor(viewport.height)
      // (ENABLE_STORAGE: leaveOutMarks' notes are read when drawing.)
      await page.render({ canvas, viewport, intent: 'print', annotationMode: pdfjs.AnnotationMode.ENABLE_STORAGE }).promise
      page.cleanup()
      const blob = await new Promise<Blob | null>((done) => canvas.toBlob(done, 'image/jpeg', 0.95))
      if (!blob) throw new Error('Not enough memory to print this many pages')
      const img = document.createElement('img')
      img.alt = `Page ${n}`
      img.style.width = `${size.width}pt`
      urls.push(URL.createObjectURL(blob))
      await new Promise((done, failed) => { img.onload = done; img.onerror = failed; img.src = urls[i] })
      const sheetOf = document.createElement('div')
      sheetOf.append(img)
      box.append(sheetOf)
    }
    signal.throwIfAborted()
    // The paper's size as the document has it, where the browser takes one.
    sheet.replaceSync(`@page { size: ${paper!.width}pt ${paper!.height}pt; margin: 0 }`)
    document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet]
    document.body.append(box)
    return { print: () => window.print(), drop }
  } catch (e) {
    drop()
    throw e
  } finally {
    // WebKit keeps a canvas's memory until it is resized.
    canvas.width = 0
    canvas.height = 0
  }
}
