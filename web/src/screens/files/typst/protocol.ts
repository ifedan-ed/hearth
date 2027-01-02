// The messages between the Typst preview (preview.ts) and its worker
// (compiler.worker.ts).
import type { FileSource } from './access'

// Diagnostic is one error or warning at its place, 1-based, with its end.
export type Diagnostic = {
  file: string
  line: number
  column: number
  endLine: number
  endColumn: number
  severity: 'error' | 'warning'
  message: string
}

// Page is one page's size in points.
export type Page = { w: number; h: number }

// Modules: the compiler's and the renderer's WebAssembly, compiled. The
// first worker compiles them and hands them to the page, which gives them
// to every later worker (preview.ts): Safari's engine keeps no compiled
// WebAssembly between workers and spent about 400 ms streaming the
// compiler's 28 MB again on every open (Chromium keeps it: 27 ms).
export type Modules = { compiler: WebAssembly.Module; renderer: WebAssembly.Module }

export type Request =
  // Where the document's other files are read from (resets what was read);
  // the first one to a worker carries the compiled modules when the page
  // has them.
  | { kind: 'source'; source: FileSource; modules?: Modules }
  // Compile the document's text (main: its name inside the folder).
  | { kind: 'compile'; seq: number; main: string; text: string }
  // Files of the folder that changed (paths inside it, "refs.bib"): read
  // again at the next compile.
  | { kind: 'changed'; paths: string[] }
  // Where the text of the last good compile stands on its pages (for
  // jumping between the pages and the source; textmap.ts).
  | { kind: 'textmap' }
  // Draw a page at scale pixels per point.
  | { kind: 'draw'; page: number; scale: number }

export type Response =
  // modules: the worker's compiled WebAssembly, in its answer to the
  // first source when it compiled them itself.
  | { kind: 'ok'; modules?: Modules }
  // ok: the document compiled (pages are the new ones); otherwise the
  // last good pages stay and diagnostics say why. memory: the compiler's
  // WebAssembly memory in bytes, for the page's limit.
  | { kind: 'compiled'; seq: number; ok: boolean; pages: Page[]; diagnostics: Diagnostic[]; ms: number; memory: number }
  | { kind: 'drawn'; page: number; scale: number; bitmap: ImageBitmap }
  | { kind: 'textmap'; pages: Run[][] }

// Run is a run of text set on a page: its box in points from the page's
// top left, and its text.
export type Run = { x: number; y: number; w: number; h: number; text: string }

// Mark is a run of text shown on a page (the source line the caret is
// on, textmap.ts).
export type Mark = { page: number; run: Run }
