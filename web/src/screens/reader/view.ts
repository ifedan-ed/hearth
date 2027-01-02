// What the reader screen and its two views (Epub.tsx, Pdf.tsx) say to
// each other.
import type { PDFDocumentProxy } from 'pdfjs-dist'
import type { EpubAnchor, EpubPosition, Mark, PdfAnchor, PdfPosition, TOCEntry } from './api'

// PdfEntry is an entry of a PDF's outline (its bookmarks): where it goes
// is pdf.js's destination, looked up only when it is picked.
export type PdfEntry = { title: string; dest: unknown; children?: PdfEntry[] }

// Entry is an entry of the Contents: a book's or a PDF's.
export type Entry = TOCEntry | PdfEntry

// Selected is text the person selected: where it is, what it says, where
// on screen (for the highlight bar), and its start (for Read from here,
// kept now: on a phone, touching the bar may clear the selection).
export type Selected = { anchor: EpubAnchor | PdfAnchor; quote: string; rect: DOMRect; from: From }

// Segment is one piece read aloud: its words, a key naming its place
// (the same piece has the same key however it was reached, so a tap on a
// sentence already fetched plays it at once), and the ranges on the page
// it covers (made when needed: the page may have been drawn again; a
// sentence across two columns of a PDF is two; none while its chapter is
// not the one drawn). show brings its chapter or page on screen as reading
// comes to it: the pieces are asked for well before they are read.
export type Segment = { text: string; key: string; ranges: () => Range[]; show: () => Promise<void> }

// ReadSource hands read aloud its pieces, a chapter or page at a time,
// from where the person is; null when the file ends.
export type ReadSource = { next: () => Promise<Segment[] | null> }

// From is where to start reading other than the screen's top: a place in
// the text (a selection's start) or a point tapped on the page.
export type From = { node: Node; offset: number } | { x: number; y: number; target: Element }

// Found is a place a search inside the file found (internal/reader
// find.go): a chapter and offset in a book, a page in a PDF; text and
// marks are the words around it.
export type Found = { chapter: number; page?: number; offset: number; length: number; text: string; marks: [number, number][] | null; title?: string; link?: string }

// ViewHandle is what the screen asks of a view.
export type ViewHandle = {
  goToMark: (m: Mark) => void
  goToEntry: (e: Entry) => void
  // pagesOf is the page of each of a PDF's outline destinations (null
  // where one goes nowhere), for Contents to mark the entry one is in.
  pagesOf?: (dests: readonly unknown[], signal?: AbortSignal) => Promise<(number | null)[]>
  // readSource reads from the first sentence on screen, or from the
  // sentence at from; null when from is on no text.
  readSource: (from?: From) => ReadSource | null
  scroller: () => HTMLElement | null
  // goToFound goes to a search's result and shows its words; nth is its
  // place among the results on its page with the same words (text.ts
  // foundNth), for a PDF whose page has them more than once.
  goToFound: (f: Found, nth: number) => void
  // place is where one is now, to keep as a bookmark: the position, how
  // far through and a name for it ("Page 12", the chapter's title).
  place: () => { position: EpubPosition | PdfPosition; percent: number; label: string } | null
  // pdf is the PDF on screen, for Print (none for a book).
  pdf?: () => PDFDocumentProxy | null
  // goToPlace goes to a kept place.
  goToPlace: (p: EpubPosition | PdfPosition) => void
  // findLocal searches the file in the browser, telling each batch of
  // places as it goes (a PDF the index has not read yet; Find.tsx).
  findLocal?: (words: string, signal: AbortSignal, onFound: (found: Found[], done: boolean) => void) => void
}
