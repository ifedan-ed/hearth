// Readying the reader while Library or Highlights sits idle, so a tap on a
// book, a PDF or a highlight only has the file itself left to load. Before
// (measured on live, docs/performance.md "The readers"), a highlight on
// page 250 of a 300-page PDF took about half a second from the tap to the
// screen, and two thirds of that was pdf.js itself starting: its module
// evaluated, then its worker made and started. Here those happen ahead,
// once a session, and only on screens listing a PDF or a book.
import { whenIdle } from '../../lib/idle'

let warmed = { pdf: false, epub: false }

// warmReader loads the reading screen's code and, for the kinds listed,
// its view's (and for PDFs starts pdf.js's worker) when the browser is
// idle. It returns how to call it off.
export function warmReader(kinds: Iterable<string>): () => void {
  const want = new Set(kinds)
  const pdf = want.has('pdf') && !warmed.pdf
  const epub = want.has('epub') && !warmed.epub
  if (!pdf && !epub) return () => {}
  return whenIdle(() => {
    void import('./Reader')
    if (pdf) {
      warmed = { ...warmed, pdf: true }
      void import('./Pdf')
      void import('../../lib/pdfjs').then((m) => m.keptWorker())
    }
    if (epub) {
      warmed = { ...warmed, epub: true }
      void import('./Epub')
    }
  })
}
