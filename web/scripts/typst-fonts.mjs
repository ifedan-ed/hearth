// Writes src/screens/files/typst/fonts.json: each bundled font
// (../typst/fonts, the same files the server's typst uses) with what the
// compiler needs to know about it before loading it (its families,
// styles and coverage, from the compiler's own reader), so the browser
// fetches a font only when a document uses it.
//
//   node scripts/typst-fonts.mjs     after adding or changing a font
//
// The vitest check (fonts.test.ts) fails when the list and the folder
// differ, so a font change cannot land without this.
import { readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { createHash } from 'node:crypto'

const pkg = new URL('../node_modules/@myriaddreamin/typst-ts-web-compiler/pkg/', import.meta.url)
const C = await import(new URL('typst_ts_web_compiler.mjs', pkg).href)
C.initSync({ module: readFileSync(new URL('typst_ts_web_compiler_bg.wasm', pkg)) })
const dir = new URL('../../typst/fonts/', import.meta.url)
const fb = new C.TypstFontResolverBuilder()
const fonts = readdirSync(dir).filter((f) => /\.(otf|ttf)$/.test(f)).sort().map((file) => {
  const data = readFileSync(new URL(file, dir))
  // The reader's whole answer: the faces (info) and when each applies
  // (conditions), as the compiler's lazy fonts take it.
  return { file, sha256: createHash('sha256').update(data).digest('hex'), font: fb.get_font_info(new Uint8Array(data)) }
})
writeFileSync(new URL('../src/screens/files/typst/fonts.json', import.meta.url), JSON.stringify(fonts) + '\n')
// The server's font choice (internal/typst, fonts.go) matches families by
// typst's own names, which typst works out with rules and exceptions of
// its own ("NewCM10-Regular" is "New Computer Modern"); they are written
// beside the fonts from the same reader, so the server never guesses.
// With each face's flags (MONOSPACE, SERIF, MATH): typst's fallback
// prefers a font like the one in use by them, and the server's choice
// follows that rule (docfonts.go).
const families = Object.fromEntries(fonts.map((f) => [f.file, { family: f.font.info[0].family, flags: f.font.info[0].flags }]))
writeFileSync(new URL('families.json', dir), JSON.stringify(families, null, 1) + '\n')
console.log(`${fonts.length} fonts`)
