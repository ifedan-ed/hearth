// Hearth's browser targets and the built-ins newer than them, in one place
// (docs/design.md, "Browsers"). Read by vite.config.ts (the build's syntax
// target), scripts/compat.mjs (the check over the built app) and
// e2e/old-engine.ts (the browser tests that take the filled-in built-ins
// away again, as an older engine has them).
//
// The targets (set 2026-11-30, after pdf.js 6.5 drew blank pages on
// Android WebView 124): Safari and iOS Safari of the last two years (18
// and later), Chrome, Edge and Android WebView 109 and later (the last
// Chrome for Windows 7 and 8), Firefox ESR 128 and later.
export const targets = { chrome: 109, firefox: 128, safari: 18 }

// The build's target for syntax: what esbuild-style names oxc lowers to.
export const buildTarget = [`chrome${targets.chrome}`, `edge${targets.chrome}`, `firefox${targets.firefox}`, `safari${targets.safari}`]

// Each built-in the check looks for: a pattern over minified code, the
// first versions that have it (Infinity: not shipped in that engine
// yet), and either `filled` (the paths web/src/lib/compat installs, which
// the old-engine tests delete before the page runs) or nothing, meaning
// no chunk may use it bare. `allowed` lists reviewed uses that are not the
// built-in or are feature-tested: a file name pattern or the text just
// before the use, with the reason.
export const builtins = [
  {
    name: 'Map and WeakMap getOrInsert, getOrInsertComputed',
    find: /\.getOrInsert(Computed)?\(/g,
    since: { chrome: 145, firefox: 144, safari: 26.2 },
    filled: ['Map.prototype.getOrInsert', 'Map.prototype.getOrInsertComputed', 'WeakMap.prototype.getOrInsert', 'WeakMap.prototype.getOrInsertComputed'],
  },
  { name: 'Promise.try', find: /\bPromise\.try\(/g, since: { chrome: 128, firefox: 134, safari: 18.2 }, filled: ['Promise.try'] },
  { name: 'Promise.withResolvers', find: /\.withResolvers\(/g, since: { chrome: 119, firefox: 121, safari: 17.4 }, filled: ['Promise.withResolvers'] },
  {
    name: 'Uint8Array base64 and hex',
    find: /\.(fromBase64|fromHex|setFromBase64|setFromHex)\(|\.toBase64\(|\.toHex\(\)/g,
    since: { chrome: 140, firefox: 133, safari: 18.2 },
    filled: ['Uint8Array.fromBase64', 'Uint8Array.fromHex', 'Uint8Array.prototype.toBase64', 'Uint8Array.prototype.toHex', 'Uint8Array.prototype.setFromBase64', 'Uint8Array.prototype.setFromHex'],
  },
  { name: 'Math.sumPrecise', find: /\bMath\.sumPrecise\b/g, since: { chrome: 147, firefox: 137, safari: 26.2 }, filled: ['Math.sumPrecise'] },
  {
    name: 'Set methods',
    find: /\.(union|intersection|difference|symmetricDifference|isSubsetOf|isSupersetOf|isDisjointFrom)\(/g,
    since: { chrome: 122, firefox: 127, safari: 17 },
    filled: ['Set.prototype.union', 'Set.prototype.intersection', 'Set.prototype.difference', 'Set.prototype.symmetricDifference', 'Set.prototype.isSubsetOf', 'Set.prototype.isSupersetOf', 'Set.prototype.isDisjointFrom'],
    allowed: [
      { file: /^(cytoscape\.esm|architectureDiagram|layout-cose|cose-base)/, why: "Cytoscape's own collection methods (eles.union, eles.intersection), in Mermaid's diagrams" },
    ],
  },
  { name: 'URL.parse', find: /\bURL\.parse\(/g, since: { chrome: 126, firefox: 126, safari: 18 }, filled: ['URL.parse'] },
  { name: 'URL.canParse', find: /\bURL\.canParse\(/g, since: { chrome: 120, firefox: 115, safari: 17 }, filled: ['URL.canParse'] },
  { name: 'AbortSignal.any', find: /\bAbortSignal\.any\(/g, since: { chrome: 116, firefox: 124, safari: 17.4 }, filled: ['AbortSignal.any'] },
  {
    name: "Blob's and Response's bytes()",
    find: /\.bytes\(\)/g,
    since: { chrome: 132, firefox: 128, safari: 18 },
    filled: ['Blob.prototype.bytes', 'Response.prototype.bytes', 'Request.prototype.bytes'],
    allowed: [
      { near: /(this\.textDecoder\.decode\(this|case \w+\.BYTES:return \w+)$/, why: "protobuf-es's BinaryReader.bytes() (LiveKit's signalling), not Body's" },
    ],
  },
  {
    name: 'ArrayBuffer transfer, transferToFixedLength',
    find: /\.transfer(ToFixedLength)?\(/g,
    since: { chrome: 114, firefox: 122, safari: 17.4 },
    filled: ['ArrayBuffer.prototype.transfer', 'ArrayBuffer.prototype.transferToFixedLength'],
  },
  {
    // Array.prototype.with is filled too; `.with(` is too common a name to
    // look for.
    name: 'Arrays changed by copy',
    find: /\.(toSorted|toReversed|toSpliced)\(/g,
    since: { chrome: 110, firefox: 115, safari: 16 },
    filled: ['Array.prototype.toSorted', 'Array.prototype.toReversed', 'Array.prototype.toSpliced', 'Array.prototype.with'],
  },
  {
    name: 'RegExp.escape',
    find: /\bRegExp\.escape\b/g,
    since: { chrome: 136, firefox: 134, safari: 18.2 },
    filled: ['RegExp.escape'],
    allowed: [{ near: /=$/, why: 'feature-tested where it is assigned (`RegExp.escape||fallback`, a library in the Notes screen)', after: /^\|\|/ }],
  },
  {
    name: 'Iterator and its helpers',
    find: /\bIterator\.(from|prototype)\b|\.(values|keys|entries)\(\)\.(map|filter|some|every|find|flatMap|reduce|toArray|forEach|take|drop)\(/g,
    since: { chrome: 122, firefox: 131, safari: 18.4 },
    filled: [
      'Iterator', 'Iterator.from', 'Iterator.prototype.map', 'Iterator.prototype.filter', 'Iterator.prototype.take', 'Iterator.prototype.drop', 'Iterator.prototype.flatMap',
      'Iterator.prototype.reduce', 'Iterator.prototype.toArray', 'Iterator.prototype.forEach', 'Iterator.prototype.some', 'Iterator.prototype.every', 'Iterator.prototype.find',
    ],
    allowed: [{ near: /getRecords\(\.\.\.\w+\)\{return \w+\.length===0\?this\.records\.values\(\):this\.records$/, why: "Langium's profiler (Mermaid's parser), which nothing in Hearth turns on" }],
  },
  // Not filled in: none may be used bare. A library that feature-tests
  // one is listed under `allowed` with the test it makes.
  { name: 'Object.groupBy, Map.groupBy', find: /\b(Object|Map)\.groupBy\(/g, since: { chrome: 117, firefox: 119, safari: 17.4 } },
  { name: 'Array.fromAsync', find: /\bArray\.fromAsync\b/g, since: { chrome: 121, firefox: 115, safari: 16.4 } },
  { name: 'String isWellFormed, toWellFormed', find: /\.(isWellFormed|toWellFormed)\(/g, since: { chrome: 111, firefox: 119, safari: 16.4 } },
  { name: 'Error.isError', find: /\bError\.isError\b/g, since: { chrome: 134, firefox: 138, safari: Infinity } },
  { name: 'Iterator.concat', find: /\bIterator\.concat\b/g, since: { chrome: Infinity, firefox: 147, safari: Infinity } },
  {
    name: 'Float16Array, Math.f16round',
    find: /\bnew Float16Array\b|\bMath\.f16round\b/g,
    since: { chrome: 135, firefox: 129, safari: 18.2 },
    allowed: [{ near: /\?$/, why: "pdf.js's FeatureTest.isFloat16ArraySupported ? new Float16Array : Float32Array" }],
  },
  {
    name: 'Explicit resource management',
    find: /\b(Async)?DisposableStack\b|\bSymbol\.(asyncDispose|dispose)\b/g,
    since: { chrome: 134, firefox: 135, safari: Infinity },
    allowed: [{ near: /(^|[;,{}(])$/, after: /^&&/, why: "wasm-bindgen's `Symbol.dispose&&(X.prototype[Symbol.dispose]=X.prototype.free)`" }, { near: /prototype\[$/, why: 'the assignment guarded just before it' }],
  },
  { name: 'JSON.rawJSON', find: /\bJSON\.(rawJSON|isRawJSON)\b/g, since: { chrome: 114, firefox: 135, safari: Infinity } },
  { name: 'Atomics.waitAsync', find: /\bAtomics\.waitAsync\b/g, since: { chrome: 87, firefox: 145, safari: 16.4 } },
  // Not built-ins, but nothing can fill them either: they are kept out of
  // the code (pdf.js's are rewritten by scripts/pdfjs-page-patches.mjs).
  {
    // The build lowers a /.../v literal to new RegExp(`...`, `v`), which
    // parses everywhere and throws where the flag is unknown.
    name: 'The RegExp v flag',
    find: /RegExp\(`(?:[^`\\]|\\.)*`,`[dgimsuy]*v[dgimsuy]*`\)/g,
    since: { chrome: 112, firefox: 116, safari: 17 },
  },
  {
    name: 'CSS round() set from script',
    find: /[`"']round\((down|up|nearest|to-zero),/g,
    since: { chrome: 125, firefox: 118, safari: 15.4 },
    allowed: [
      { near: /\?$/, why: 'pdf.js\'s layer sizes, behind the patched check for round() (pdfjs-page-patches.mjs)' },
      { near: /\.style\.width=$/, why: "pdf.js's own test for round() (calcRound)" },
      { near: /CSS\.supports\([`"']width[`"'],$/, why: 'the test for round() the patch adds' },
    ],
  },
]

// beyond says whether a built-in is newer than one of the targets.
export const beyond = (b) => Object.entries(targets).some(([engine, v]) => b.since[engine] > v)
