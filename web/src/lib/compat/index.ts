// Built-ins newer than Hearth's browser targets (docs/design.md,
// "Browsers"), filled in where an engine lacks them. pdf.js (and the code
// that loads with it) calls them with no fallback of its own: on Android
// WebView 124 the PDF screens drew a blank page ("getOrInsertComputed is
// not a function").
//
// Loaded first by lib/pdfjs.ts, so it runs before pdf.js does, and by
// the sketch editor before Excalidraw (whose Mermaid import calls
// URL.canParse); prepended to pdf.js's worker by the build
// (vite.config.ts, pdfjs-worker-patched). The build keeps it a chunk of
// its own (vite.config.ts, codeSplitting). Never on the first page: a screen that needs it
// imports it. Each file installs only what the engine lacks (define.ts),
// so a current browser runs the feature checks and nothing else.
//
// scripts/compat.mjs lists every built-in beyond the targets, which of
// them this fills in, and fails the build when one shows up in a chunk
// that does not load this first.
import './iterators'
import './collections'
import './bytes'
import './values'
import './arrays'

// The mark the browser tests read to know this ran (e2e/old-engine.ts) and
// scripts/compat.mjs finds this chunk by.
;(globalThis as Record<symbol, boolean>)[Symbol.for('hearth.compat')] = true
