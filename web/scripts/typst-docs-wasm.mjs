// The documentation suite's browser leg (scripts/test-typst-docs.sh):
// compiles every extracted example with the preview's own compiler (the
// same typst.ts WebAssembly the worker runs, compiler.worker.ts), the
// bundled fonts from fonts.json and the preview's file rule (access.ts's
// projectPath), and writes each PDF. Run with type stripping so access.ts
// is the preview's code, not a copy:
//
//   node --experimental-strip-types scripts/typst-docs-wasm.mjs <cases> <files> <out>
//
// It writes <out>/<id>.pdf for each case that compiles and
// <out>/<id>.err with the diagnostics otherwise.
import { mkdirSync, readFileSync, readdirSync, existsSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { opendirSync } from 'node:fs'
import { projectPath } from '../src/screens/files/typst/access.ts'
import { serverOrder } from '../src/screens/files/typst/fontorder.ts'

const [cases, files, out] = process.argv.slice(2)
const pkg = new URL('../node_modules/@myriaddreamin/typst-ts-web-compiler/pkg/', import.meta.url)
const C = await import(new URL('typst_ts_web_compiler.mjs', pkg).href)
await C.default({ module_or_path: readFileSync(new URL('typst_ts_web_compiler_bg.wasm', pkg)) })
const fontDir = new URL('../../typst/fonts/', import.meta.url)
// The fonts in the order the folder lists them, as the server's typst
// finds them and the preview is told (fontorder.ts).
const listed = []
const d = opendirSync(fontDir)
for (let e; (e = d.readSync()); ) listed.push(e.name)
d.closeSync()
const fonts = serverOrder(JSON.parse(readFileSync(new URL('../src/screens/files/typst/fonts.json', import.meta.url), 'utf8')), listed)

// read answers the compiler's file requests as the worker does: a plain
// path inside the folder, from the case's folder or the shared files.
let current = ''
function read(p) {
  const rel = projectPath(p)
  if (rel === null) return undefined
  if (rel === 'main.typ') return new TextEncoder().encode(current)
  for (const dir of [files, cases]) {
    const f = join(dir, rel)
    if (existsSync(f)) return new Uint8Array(readFileSync(f))
  }
  return undefined
}

const b = new C.TypstCompilerBuilder()
await b.set_access_model({}, () => 1, () => true, (p) => p, (p) => read(p))
await b.set_package_registry({}, () => { throw new Error('packages are off on this server') })
for (const f of fonts) await b.add_lazy_font(f.font, () => new Uint8Array(readFileSync(new URL(f.file, fontDir))))
const compiler = await b.build()

mkdirSync(out, { recursive: true })
const ids = readdirSync(cases).filter((f) => /^\d+\.typ$/.test(f)).map((f) => f.slice(0, -4)).sort()
let ok = 0
for (const id of ids) {
  current = readFileSync(join(cases, `${id}.typ`), 'utf8')
  compiler.reset_shadow()
  compiler.add_source('/main.typ', current)
  try {
    const r = compiler.compile('/main.typ', null, 'pdf', 1)
    if (r?.result) {
      writeFileSync(join(out, `${id}.pdf`), r.result)
      ok++
    } else writeFileSync(join(out, `${id}.err`), JSON.stringify(r?.diagnostics ?? r, null, 1))
  } catch (e) {
    writeFileSync(join(out, `${id}.err`), String(e?.message ?? e))
  }
}
console.log(`browser compiler: ${ok} of ${ids.length} compiled`)
