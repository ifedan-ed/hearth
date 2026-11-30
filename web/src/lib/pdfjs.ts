// pdf.js, set up once for every screen that draws PDFs (the Files viewer,
// the reader): its own chunk, and its worker from this space (the page
// allows scripts from here only).
//
// The page enforces Trusted Types: a worker's script URL must come from a
// policy. This one, "hearth-pdf-worker" (named in the page's CSP), accepts
// exactly pdf.js's own worker and nothing else. A policy name may be made
// only once per page, which is why this lives in one module that every
// PDF screen imports. The worker is made here and handed to pdf.js, so
// pdf.js never builds one itself.
//
// The built-ins pdf.js needs that Hearth's older target browsers lack
// are filled in first (lib/compat; the worker gets them from the build).
import './compat'
import * as pdfjs from 'pdfjs-dist'
import workerUrl from 'pdfjs-dist/build/pdf.worker.min.mjs?url'

type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const tt = (globalThis as { trustedTypes?: TT }).trustedTypes
const policy = tt?.createPolicy('hearth-pdf-worker', {
  createScriptURL: (u) => {
    if (u !== workerUrl) throw new TypeError('hearth-pdf-worker: only the pdf.js worker')
    return u
  },
})
const newWorker = () => new Worker((policy ? policy.createScriptURL(workerUrl) : workerUrl) as string, { type: 'module' })

// keptWorker is the one worker every screen opens documents with (pass it
// as getDocument's `worker`). A document opened with a worker it was
// given leaves that worker running when it closes; pdf.js's own global
// worker port is ended with the first document that closes, under any
// opened meanwhile ("the worker is being destroyed"), as happened when
// the workspace reopened a file after each change. Made on first use.
let kept: InstanceType<typeof pdfjs.PDFWorker> | null = null
export function keptWorker() {
  kept ??= new pdfjs.PDFWorker({ port: newWorker() as never })
  return kept
}

// __PDFJS_DATA__ is the folder the build copies pdf.js's data into
// (vite.config.ts, pdfjs-data).
declare const __PDFJS_DATA__: string

// dataOptions are what every document is opened with: where pdf.js finds
// character maps, standard fonts, its image decoders and colour profiles,
// so CJK text without embedded fonts, form fields set in Helvetica, JPEG
// 2000 and JBIG2 scans draw as they are in the file rather than blank or
// in a stand-in face. Fetched by the worker only when a document needs
// them.
export const dataOptions = {
  cMapUrl: __PDFJS_DATA__ + 'cmaps/',
  cMapPacked: true,
  standardFontDataUrl: __PDFJS_DATA__ + 'standard_fonts/',
  wasmUrl: __PDFJS_DATA__ + 'wasm/',
  iccUrl: __PDFJS_DATA__ + 'iccs/',
}

export { pdfjs }
