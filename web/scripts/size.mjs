// The built web app's sizes, gzipped as Caddy serves them: every file,
// the first page (what index.html loads before anything is used: its
// scripts, what they import, and its stylesheets), the Copilot's chunks
// (its panel and its screen, each alone and with what its first use
// fetches that the first page did not already have) and Notes' (its
// shared code, its screen, the sketch and ink editors, its settings and
// opener).
//
//   npm run size            print them
//   npm run size -- --check also fail when one is over its ceiling in
//                           size-budget.json (CI runs this after the build)
//
// firstPageJs is measured with the chunk names it holds given fixed hashes
// (stablesize.mjs), so that only first-page code moves it.
//
// The ceilings are docs/copilot-v2.md C7's (the first page may grow by at
// most 1 KB compressed for all of Copilot v2 over the figures measured
// when the check was added; the panel's chunk stays under 2 KB and the
// screen's under 15 KB) and docs/notes-v2.md B6's (Notes' screen under
// 190 KB and never above its size when the check was added; every other
// piece of Notes its own chunk, held to its size then). Raising one is a decision recorded in
// docs/performance.md, not a fix for a failing build.
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { gzipSync } from 'node:zlib'
import { placeholders, stableGzip } from './stablesize.mjs'

const dir = new URL('../../internal/web/dist/', import.meta.url)
const assets = new URL('assets/', dir)
const gz = (name) => gzipSync(readFileSync(new URL(name, assets)), { level: 9 }).length
const kb = (n) => (n / 1024).toFixed(1)

let js = 0, jsGz = 0, css = 0, cssGz = 0
const rows = []
const files = readdirSync(assets).sort()
for (const name of files) {
  // Folders (Excalidraw's fonts) are not code.
  if (statSync(new URL(name, assets)).isDirectory()) continue
  const size = statSync(new URL(name, assets)).size
  const g = gz(name)
  rows.push(`${name.padEnd(40)} ${kb(size).padStart(7)} KB  ${kb(g).padStart(6)} KB gz`)
  if (name.endsWith('.js')) { js += size; jsGz += g }
  if (name.endsWith('.css')) { css += size; cssGz += g }
}

// What a chunk imports statically (chunks are ES modules naming each
// other "./name.js"), and so loads with it.
const imports = (name) => [...readFileSync(new URL(name, assets), 'utf8').matchAll(/(?:from|import)\s*"\.\/([\w.-]+\.js)"/g)].map((m) => m[1])
function closure(names) {
  const seen = new Set()
  const walk = (n) => {
    if (seen.has(n)) return
    seen.add(n)
    imports(n).forEach(walk)
  }
  names.forEach(walk)
  return seen
}
const sum = (names) => [...names].reduce((n, x) => n + gz(x), 0)
// The first page's script is held to its ceiling by its steady size: its
// chunk names with fixed hashes (stablesize.mjs), so a change to a chunk
// that loads later cannot move it. The real size is printed beside it.
const steadyNames = placeholders(files)
const steadySum = (names) => [...names].reduce((n, x) => n + stableGzip(readFileSync(new URL(x, assets), 'utf8'), steadyNames), 0)

// The first page: index.html's scripts (and what they import), preloads
// and stylesheets.
const html = readFileSync(new URL('index.html', dir), 'utf8')
const linked = [...html.matchAll(/(?:src|href)="\/assets\/([^"]+\.(?:js|css))"/g)].map((m) => m[1])
const firstJs = closure(linked.filter((n) => n.endsWith('.js')))
const firstCss = linked.filter((n) => n.endsWith('.css'))

// A screen's chunk by its module's name (Panel-<hash>.js), and its first
// use: its own static imports the first page lacks, and their
// stylesheets (vite names a chunk's CSS after the chunk). Several modules
// share a name (each app's Settings.tsx): marker, a string only the
// wanted chunk holds (one of its labels), picks it.
function chunk(base, marker) {
  let found = files.filter((f) => new RegExp(`^${base}-[\\w-]+\\.js$`).test(f))
  if (marker) found = found.filter((f) => readFileSync(new URL(f, assets), 'utf8').includes(marker))
  if (found.length !== 1) throw new Error(`size: expected one ${base} chunk${marker ? ` holding "${marker}"` : ''}, found ${found.join(', ') || 'none'}`)
  const added = [...closure(found)].filter((n) => !firstJs.has(n))
  const styles = files.filter((f) => f.endsWith('.css') && added.some((a) => f.replace(/\.css$/, '') === a.replace(/\.js$/, '')))
  return { own: gz(found[0]), firstUse: sum(added) + sum(styles), steadyFirstUse: steadySum(added) + sum(styles) }
}
const panel = chunk('Panel'), screen = chunk('Copilot')
// Notes (docs/notes-v2.md B6): the code shared by its registration's
// widget and its screens (napi and the widget's styles, loaded on the
// first app screen), its screen, and what loads only on first use: a
// sketch's editor (Excalidraw), the ink editor (the pen's tools, loaded
// when a page that can be edited is idle), the settings section, the
// opener Files uses.
const notesShared = chunk('notes'), notesScreen = chunk('NotesScreen'), notesSketch = chunk('Sketch'), notesInk = chunk('InkEditor')
const notesSettings = chunk('Settings', 'Clip to Hearth'), notesOpener = chunk('OpenPage')
// Typst (docs/performance.md, "Typst documents"): what a .typ file or
// the New dialog loads (one entry: the screen, the dialog and its
// templates, and what they import), the editor (CodeMirror, on Edit),
// the preview's worker, and
// the compiler's and renderer's WebAssembly, which the worker fetches
// once and the browser then keeps.
const typstScreen = chunk('entry', 'New Typst document'), typstEditor = chunk('Editor', 'Typst source')
const oneFile = (re) => {
  const found = files.filter((f) => re.test(f))
  if (found.length !== 1) throw new Error(`size: expected one file matching ${re}, found ${found.join(', ') || 'none'}`)
  return gz(found[0])
}
const cssOf = (base) => sum(files.filter((f) => new RegExp(`^${base}-[\\w-]+\\.css$`).test(f)))
// References: its screen; the Office editor's add-in bridge (loaded when a
// document opens with add-ins) and the citation formatter it loads on the
// first citation (citeproc-js, the largest single chunk References adds).
const refs = chunk('ReferencesScreen'), bridge = chunk('bridge'), citeproc = chunk('citeproc_commonjs')
// Mail (docs/performance.md, "Mail: the composer"): its screen, and the
// composer's first use: what opening it fetches beyond the mail screen
// (the editor, shared with Notes, among it), script and style.
const mail = chunk('Mail')
// Tables (docs/plans/phase-8a.md, "Speed budgets"): the grid's chunk (the
// table's view: bar, grid, record, cards) beside the app's screen; the
// import dialog, loaded when it is first opened.
const tablesScreen = chunk('Tables'), tablesView = chunk('TableView'), tablesImport = chunk('TableImport')
// Forms (docs/plans/phase-8a.md, "Speed budgets"): the app's one screen
// chunk (Home, the editor, the summary, the settings) and its style; the
// fill page is the server's own, never the web app.
const formsScreen = chunk('Forms')
const mailLoaded = closure(files.filter((f) => /^Mail-[\w-]+\.js$/.test(f)))
const composerFiles = files.filter((f) => /^Composer-[\w-]+\.js$/.test(f))
const composerAdded = [...closure(composerFiles)].filter((n) => !firstJs.has(n) && !mailLoaded.has(n))
// Their styles from vite's manifest: a chunk's CSS is named after the
// chunk but with a hash of its own, so names alone do not pair them.
const manifest = Object.values(JSON.parse(readFileSync(new URL('.vite/manifest.json', dir), 'utf8')))
const mailStyles = new Set(manifest.filter((m) => mailLoaded.has(m.file.replace('assets/', ''))).flatMap((m) => m.css ?? []))
const composerStyles = [...new Set(manifest.filter((m) => composerAdded.includes(m.file.replace('assets/', ''))).flatMap((m) => m.css ?? []))]
  .filter((c) => !mailStyles.has(c)).map((c) => c.replace('assets/', ''))

// Talk (docs/plans/talk.md section 8; docs/performance.md, "Talk"): its
// screen, what opening it fetches, and its crypto worker (the crypto
// core's WebAssembly is the one end-to-end folders load).
const talk = chunk('Talk'), talkWorker = chunk('worker', '/talk/unlock')
// Talk's calls (docs/plans/talk.md, section 6): the small chunk that
// rings and mounts the call layer (call/index.ts), and the call itself
// (call/live.ts, which holds LiveKit's client) with what its first use
// fetches, the call's view with its style, and LiveKit's frame encryption
// worker.
const talkCall = chunk('call', '/decline'), talkCallLive = chunk('live', 'No answer'), talkCallView = chunk('LiveView')
// The shared emoji picker (ui/emoji): its own chunk, with its list.
const emojiPicker = chunk('Picker', 'hearth-emoji-recent')

const figures = {
  firstPageJs: steadySum(firstJs),
  firstPageCss: sum(firstCss),
  copilotPanel: panel.own,
  copilotPanelFirstUse: panel.firstUse,
  copilotScreen: screen.own,
  // With steady names, as the first page: the same code measured 39,488 to
  // 39,528 bytes from one branch to the next, by its chunks' hashes alone.
  copilotScreenFirstUse: screen.steadyFirstUse,
  notesShared: notesShared.own,
  notesSharedCss: cssOf('notes'),
  notesScreen: notesScreen.own,
  notesScreenFirstUse: notesScreen.firstUse,
  notesSketch: notesSketch.own,
  notesSketchFirstUse: notesSketch.firstUse,
  notesInk: notesInk.own,
  notesInkCss: cssOf('InkEditor'),
  notesSettings: notesSettings.own,
  notesOpener: notesOpener.own,
  referencesScreen: refs.own,
  referencesScreenFirstUse: refs.firstUse,
  officeBridge: bridge.own,
  citeproc: citeproc.own,
  typstScreen: typstScreen.own,
  typstScreenFirstUse: typstScreen.firstUse,
  typstEditor: typstEditor.own,
  typstWorker: oneFile(/^compiler\.worker-[\w-]+\.js$/),
  typstCompilerWasm: oneFile(/^typst_ts_web_compiler_bg-[\w-]+\.wasm$/),
  typstRendererWasm: oneFile(/^typst_ts_renderer_bg-[\w-]+\.wasm$/),
  talkScreen: talk.own,
  talkScreenFirstUse: talk.firstUse,
  talkWorker: talkWorker.own,
  talkCall: talkCall.own,
  talkCallLive: talkCallLive.firstUse,
  talkCallView: talkCallView.own + cssOf('LiveView'),
  talkCallWorker: oneFile(/^livekit-client\.e2ee\.worker-[\w-]+\.js$/),
  emojiPicker: emojiPicker.own,
  mailScreen: mail.own,
  mailComposer: sum(composerFiles),
  mailComposerFirstUse: sum(composerAdded) + sum(composerStyles),
  tablesScreen: tablesScreen.own,
  tablesGrid: tablesView.own,
  tablesGridCss: cssOf('TableView'),
  tablesImport: tablesImport.own,
  tablesImportCss: cssOf('TableImport'),
  formsScreen: formsScreen.own,
  formsScreenCss: cssOf('Forms'),
}

console.log(rows.join('\n'))
console.log(`JS total  ${kb(js)} KB, ${kb(jsGz)} KB gzipped`)
console.log(`CSS total ${kb(css)} KB, ${kb(cssGz)} KB gzipped`)
console.log('')
for (const [k, v] of Object.entries(figures)) console.log(`${k.padEnd(24)} ${kb(v).padStart(6)} KB gz`)
console.log(`firstPageJs is ${figures.firstPageJs} bytes gzipped with its chunk names steady (the figure checked), ${sum(firstJs)} as built`)

// Bare module names left in the output ("@codemirror/collab" where a
// package was missing from node_modules): no browser can load them, and
// the screen that imports one never opens. The build refuses an import it
// cannot resolve (vite.config.ts); this catches any that slip past it,
// workers included. An import is `import"x"`, `from"x"` or `import("x")`
// as the minifier writes them; names starting with ., / or a scheme are
// addresses, and only a package's shape counts (text in strings that
// follows the word "from" is not an import).
const bare = []
for (const name of files.filter((f) => /\.m?js$/.test(f))) {
  const code = readFileSync(new URL(name, assets), 'utf8')
  for (const m of code.matchAll(/(?:\bimport|\bfrom)\s*\(?\s*["']([^"']+)["']/g)) {
    // Only what reads as a package's name ("react", "@scope/pkg/sub"),
    // not text that happens to follow the word in a string.
    if (/^(@[a-z0-9][\w.-]*\/)?[a-z0-9][\w.-]*(\/[\w.@-]+)*$/i.test(m[1]) && !/^[a-z][a-z0-9+.-]*:/i.test(m[1])) bare.push(`${name}: "${m[1]}"`)
  }
}

if (process.argv.includes('--check')) {
  if (bare.length) {
    for (const b of bare) console.error(`bare module name in the build: ${b}`)
    process.exit(1)
  }
  const { ceilings } = JSON.parse(readFileSync(new URL('../size-budget.json', import.meta.url), 'utf8'))
  const over = Object.entries(ceilings).filter(([k, max]) => figures[k] === undefined || figures[k] > max * 1024)
  for (const [k, max] of over) console.error(`over budget: ${k} is ${figures[k] === undefined ? 'missing' : `${kb(figures[k])} KB (${figures[k]} bytes)`}, ceiling ${max} KB (${Math.floor(max * 1024)} bytes)`)
  // Within 100 bytes of a ceiling, in bytes: a tenth of a kilobyte rounds
  // away whether the next change fits.
  for (const [k, max] of Object.entries(ceilings)) {
    const left = max * 1024 - (figures[k] ?? 0)
    if (left >= 0 && left < 100) console.log(`near budget: ${k} is ${figures[k]} bytes, ${Math.floor(left)} under its ceiling`)
  }
  if (over.length) process.exit(1)
  console.log('every size is under its ceiling (web/size-budget.json)')
}
