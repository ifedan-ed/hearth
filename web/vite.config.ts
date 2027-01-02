// Vite builds the web app into the Go binary's embed folder
// (internal/web/dist), which internal/web serves with the first screen's
// data filled in. `npm run dev` proxies the API to a local hearth.
import { createHash } from 'node:crypto'
import { cpSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { build as bundle } from 'rolldown'
import { patchWorker } from './scripts/pdfjs-worker-patches.mjs'
import { pagePatchFor, patchPage } from './scripts/pdfjs-page-patches.mjs'
import { buildTarget } from './scripts/compat-list.mjs'
import { helpDocs } from './scripts/help-docs.mjs'
import { vtracerBrowser } from './scripts/vtracer-browser.mjs'

const out = '../internal/web/dist'
const pdfjsVersion = JSON.parse(readFileSync('node_modules/pdfjs-dist/package.json', 'utf8')).version as string
// The bundled Typst fonts (../typst/fonts, the server's too) are served
// under a folder named by their checksums, so they can be cached for good
// and a changed font is a new address.
const typstFonts = `assets/typst-fonts-${createHash('sha256').update(readFileSync('../typst/fonts/SHA256SUMS')).digest('hex').slice(0, 10)}/`

// compatForWorker is src/lib/compat as one minified script, for the
// front of pdf.js's worker (a worker cannot share the page's chunk of it
// without one more request at every first open). The banner lets
// scripts/compat.mjs see the worker begins with it. Rolldown is the
// bundler Vite builds with (its own dependency, pinned by Vite's).
const PREPENDED = '/*hearth.compat*/'
async function compatForWorker() {
  const out = await bundle({
    input: 'src/lib/compat/index.ts',
    write: false,
    transform: { target: buildTarget },
    // In a function of its own: the worker's own top-level names (short,
    // minified) would collide with the compat code's.
    output: { format: 'iife', minify: true },
  })
  return PREPENDED + out.output[0].code
}

export default defineConfig({
  // Where pdf.js's data is served (the pdfjs-data plugin below).
  define: { __PDFJS_DATA__: JSON.stringify(`/assets/pdfjs-${pdfjsVersion}/`), __TYPST_FONTS__: JSON.stringify('/' + typstFonts) },
  plugins: [
    react(),
    // The manual, packed for Help (screens/help).
    helpDocs(),
    {
      // emptyOutDir removes the placeholder go:embed needs; put it back.
      name: 'keep-embed-placeholder',
      closeBundle() {
        writeFileSync(`${out}/.gitkeep`, '')
      },
    },
    {
      // Excalidraw adds its CDN (esm.sh) behind every font address it is
      // given, as a fallback; the page's policy refuses it, and Hearth
      // loads nothing from elsewhere. The fallback becomes Hearth's own
      // copy of the fonts (below).
      name: 'excalidraw-no-cdn',
      transform(code, id) {
        if (!id.includes('@excalidraw/excalidraw') || !code.includes('https://esm.sh/')) return null
        return code.replace(/`https:\/\/esm\.sh\/\$\{.*?\}\/dist\/(prod|dev)\/`/g, '(location.origin+"/assets/excalidraw/")')
      },
    },
    {
      // Excalidraw's fonts (Notes' sketches), served by Hearth rather
      // than its CDN (EXCALIDRAW_ASSET_PATH, screens/notes/Sketch.tsx).
      // Their names carry content hashes, so they live under assets/ and
      // are cached for good. Xiaolai (13 MB of Chinese glyphs) is left
      // out: such text falls back to the system's fonts.
      name: 'excalidraw-fonts',
      closeBundle() {
        const from = 'node_modules/@excalidraw/excalidraw/dist/prod/fonts'
        for (const family of readdirSync(from)) {
          if (family !== 'Xiaolai') cpSync(`${from}/${family}`, `${out}/assets/excalidraw/fonts/${family}`, { recursive: true })
        }
      },
    },
    {
      // pdf.js's page-side code with Hearth's changes for older browsers
      // (scripts/pdfjs-page-patches.mjs: CSS round() and the link finder's
      // v flag).
      name: 'pdfjs-page-patched',
      enforce: 'pre',
      transform(code, id) {
        const file = pagePatchFor(id)
        return file ? { code: patchPage(code, file), map: null } : null
      },
    },
    {
      // pdf.js's worker with Hearth's changes to how it saves forms
      // (scripts/pdfjs-worker-patches.mjs says what and why), after the
      // built-ins older browsers lack (src/lib/compat), emitted under its
      // content's hash.
      name: 'pdfjs-worker-patched',
      apply: 'build',
      enforce: 'pre',
      async load(id) {
        if (!id.endsWith('pdfjs-dist/build/pdf.worker.min.mjs?url')) return null
        const source = (await compatForWorker()) + '\n' + patchWorker(readFileSync(id.slice(0, -'?url'.length), 'utf8'), 'min')
        const fileName = `assets/pdf.worker-${createHash('sha256').update(source).digest('hex').slice(0, 10)}.mjs`
        this.emitFile({ type: 'asset', fileName, source })
        return `export default ${JSON.stringify('/' + fileName)}`
      },
    },
    {
      // The Typst preview's fonts (screens/files/typst/compiler.worker.ts
      // fetches each when a document first uses it).
      name: 'typst-fonts',
      apply: 'build',
      closeBundle() {
        for (const f of readdirSync('../typst/fonts')) {
          if (/\.(otf|ttf)$/.test(f)) cpSync(`../typst/fonts/${f}`, `${out}/${typstFonts}${f}`)
        }
      },
    },
    {
      // pdf.js's own data, fetched by its worker only when a document
      // needs it: character maps (CJK text whose fonts are not embedded),
      // the standard fonts' metrics and outlines (form fields in Helvetica,
      // non-embedded base fonts), the JPEG 2000 and JBIG2 decoders and the
      // colour management module (scans), and the CMYK profile. Without
      // them such pages draw with blanks or substitute faces. Served from
      // Hearth (src/lib/pdfjs.ts names the folder), under the version so
      // the files can be cached for good. pdf.js's JavaScript engine for
      // form scripts (quickjs) is left out: Hearth runs no PDF scripts.
      name: 'pdfjs-data',
      closeBundle() {
        const from = 'node_modules/pdfjs-dist'
        const to = `${out}/assets/pdfjs-${pdfjsVersion}`
        for (const dir of ['cmaps', 'standard_fonts', 'iccs']) cpSync(`${from}/${dir}`, `${to}/${dir}`, { recursive: true })
        for (const f of readdirSync(`${from}/wasm`)) {
          if (!f.startsWith('quickjs') && !f.includes('QUICKJS')) cpSync(`${from}/wasm/${f}`, `${to}/wasm/${f}`)
        }
      },
    },
  ],
  // The Typst preview's worker imports its WebAssembly glue as modules.
  // Workers are bundled apart, with plugins of their own.
  worker: { format: 'es', plugins: () => [vtracerBrowser()] },
  build: {
    outDir: out,
    emptyOutDir: true,
    // The browser targets (scripts/compat-list.mjs; docs/design.md,
    // "Browsers"): syntax newer than they read is lowered. Built-ins are
    // not; scripts/compat.mjs checks those.
    target: buildTarget,
    // Small enough to inline never helps: the CSP allows no data: scripts.
    assetsInlineLimit: 0,
    sourcemap: false,
    // dist/.vite/manifest.json: the server reads it to preload the chunk
    // of the screen a page opens on (internal/web, Page.Preload).
    manifest: true,
    // Fewer, larger chunks where a page needs them all anyway (speed.spec,
    // performance.md "Home's requests"). Left to itself the bundler cut
    // the first page into six scripts (React's JSX runtime, the API
    // client, the router and two helpers each a chunk of its own, because
    // lazy screens share them), each one more request on every page:
    // everything the first page imports is one chunk with the entry. The
    // two small helpers nearly every screen uses beside it (times and
    // devices written out, a screen's data loading), which Home's widgets
    // and the header's menus need too, are one chunk rather than two.
    rolldownOptions: {
      // An import the bundler cannot resolve (a package missing from
      // node_modules) fails the build. Left to itself it only warned and
      // kept the bare name ("@codemirror/collab") in the output, which no
      // browser can load: the Typst editor never opened (2026-11-26).
      onwarn(warning, warn) {
        if (warning.code === 'UNRESOLVED_IMPORT') throw new Error(`unresolved import: ${warning.message}`)
        warn(warning)
      },
      output: {
        codeSplitting: {
          groups: [
            { name: 'first', tags: ['$initial'] },
            // With them, taking dropped files (lib/filedrop.ts, the hook
            // without its overlay): Home draws with it, and a chunk of its
            // own was a request more before Home was usable (speed.spec).
            // And trying again once the network is back, which Talk does too.
            { name: 'common', test: /src[\\/]lib[\\/](data|format|filedrop|online)\.ts$/ },
            // Small parts many screens have, but not Talk's or Copilot's: what
            // stands where a load failed, leaving with changes not saved, an
            // action on an open file, a secret with its copy button.
            { name: 'leave', test: /src[\\/](ui[\\/](leave\.ts|(waiting|copy)\.tsx)|screens[\\/]files[\\/]ItemAction\.tsx)$/ },
            // What only some screens ask of files' names and of fields (a
            // password's), kept off the first page.
            { name: 'rarer', test: /src[\\/](ui[\\/]rarer\.tsx|screens[\\/]files[\\/]names\.ts)$/ },
            // Each chunk's name is on the first page, so small pieces that
            // are used together share one: a long list's window and the
            // place it was left at.
            { name: 'place', test: /src[\\/]screens[\\/]files[\\/](place|virtual)\.ts$/ },
            // Notes' requests and its styles, which its screen, its settings
            // and what each loads later share (size.mjs, notesShared).
            { name: 'notes', test: /src[\\/]screens[\\/]notes[\\/](napi\.ts|notes\.css)$/ },
            { name: 'viewer', test: /src[\\/]screens[\\/]files[\\/]viewerFocus\.ts$/ },
            // A call's kept choices and its workers, which the call and what
            // draws a background both have.
            { name: 'picks', test: /src[\\/]screens[\\/]talk[\\/]call[\\/](picks|e2ee)\.ts$/ },
            // The built-ins older browsers lack, a chunk of its own that
            // the screens needing it import first (src/lib/compat).
            { name: 'compat', test: /src[\\/]lib[\\/]compat[\\/]/ },
          ],
        },
      },
    },
  },
  server: {
    proxy: { '/api': 'http://localhost:8080' },
  },
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.ts', 'src/**/*.test.tsx'],
  },
})
