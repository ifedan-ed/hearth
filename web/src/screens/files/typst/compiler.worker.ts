// The Typst preview's worker: the compiler (typst.ts, WebAssembly, the
// same typst version as the server's export) and the renderer, off the
// main thread, so typing never waits for a compile.
//
// - Fonts: the bundled set only (typst/fonts, the server's too), each
//   fetched the first time a document uses it (lazy fonts, from the
//   manifest fonts.json); no system fonts, so a page looks the same in
//   every browser and in the exported PDF.
// - Files: the document's other files (includes, pictures, .bib, data)
//   are read on demand through Hearth's file API as the person, inside
//   its folder only (access.ts), and kept for the session.
// - Packages (Typst Universe): from Hearth's own mirror only
//   (GET /typst/packages/..., internal/typstpkg), each version's archive
//   fetched once and unpacked here by the compiler's own untar; nothing
//   is fetched from anywhere but Hearth. With packages off on the server
//   an import says so.
// - Incremental: one compiler and one incremental server live as long as
//   the worker; each compile sends the renderer only what changed.
// - Pages are drawn on request (the visible ones) into an OffscreenCanvas
//   and handed back as an ImageBitmap, never as SVG or HTML: a document
//   cannot put markup, links or script into the page.
//
// The page bounds a compile from outside (preview.ts): one at a time,
// stopped and the worker replaced past a time limit, and replaced too
// when the compiler's memory grows past a limit.

import initCompiler, * as C from '@myriaddreamin/typst-ts-web-compiler/pkg/typst_ts_web_compiler.mjs'
import initRenderer, * as R from '@myriaddreamin/typst-ts-renderer/pkg/typst_ts_renderer.mjs'
import compilerWasm from '@myriaddreamin/typst-ts-web-compiler/pkg/typst_ts_web_compiler_bg.wasm?url'
import rendererWasm from '@myriaddreamin/typst-ts-renderer/pkg/typst_ts_renderer_bg.wasm?url'
// The font manifest is fetched beside the WebAssembly rather than bundled:
// with the faces for other scripts (Noto) it is 6.6 KB gzipped, and the
// worker's own script stays small.
import fontsURL from './fonts.json?url'
import { fileURL, type FileSource } from './access'
import { serverOrder } from './fontorder'
import { runsOf } from './textmap'
import type { Diagnostic, Modules, Request, Response } from './protocol'

declare const __TYPST_FONTS__: string

// The compiler's and renderer's WebAssembly make a few small JavaScript
// functions from source text with new Function: defaults the builder
// sets before Hearth replaces them, and wasm-bindgen's way to the global
// object. The page's policy forbids evaluating strings, in this worker as
// everywhere (no 'unsafe-eval'), so Function is replaced here by a table
// of exactly those functions, written out; any other text is refused.
// Measured from typst.ts 0.7.0's two WebAssembly files: a new version
// with new texts fails loudly here (and in the browser tests), never
// quietly evaluates them.
const known = new Map<string, (...a: unknown[]) => unknown>([
  ['return 0', () => 0],
  ['return true', () => true],
  ['path\u0000return path', (p) => p],
  ['return this', () => globalThis],
  ["throw new Error('Dummy AccessModel, please initialize compiler with withAccessModel()')", () => { throw new Error('no file access') }],
  ["throw new Error('Dummy Registry, please initialize compiler with withPackageRegistry()')", () => { throw new Error('packages are off on this server') }],
])
const NativeFunction = Function
;(globalThis as { Function: unknown }).Function = new Proxy(NativeFunction, {
  construct(_t, args: string[]) {
    const fn = known.get(args.join('\u0000'))
    if (!fn) throw new EvalError('hearth-typst: no code from strings')
    return fn
  },
  apply(_t, _this, args: string[]) {
    const fn = known.get(args.join('\u0000'))
    if (!fn) throw new EvalError('hearth-typst: no code from strings')
    return fn
  },
})

// The renderer checks what it draws on is a CanvasRenderingContext2D,
// which a worker does not have; an OffscreenCanvas's context has the same
// drawing API. (Set before the first draw; the glue reads them only then.)
const g = globalThis as Record<string, unknown>
g.CanvasRenderingContext2D ??= g.OffscreenCanvasRenderingContext2D
g.HTMLCanvasElement ??= g.OffscreenCanvas

let compiler: C.TypstCompiler | null = null
let incr: C.IncrServer | null = null
let renderer: R.TypstRenderer | null = null
let session: R.RenderSession | null = null
let source: FileSource = { prefix: '', folder: null }
let wasmMemory: WebAssembly.Memory | null = null
// given: the compiled WebAssembly the page handed over with the first
// source (none for its first worker); made: what this worker compiled
// itself, handed back once.
let given: Modules | undefined
let made: Modules | undefined
// The document's other files, by project path, read once per session
// (undefined: not there), until the page says one changed.
const files = new Map<string, Uint8Array | undefined>()
// Each file's "modification time" as the compiler sees it: 1 until the
// page says the file changed, then one more each time, so the compiler
// reads it again (it keeps a file while its time stays the same).
const stamps = new Map<string, number>()

// readSync reads an address synchronously (the compiler asks for files
// in the middle of a compile; a worker may block, the page never does).
function readSync(url: string): Uint8Array | undefined {
  const x = new XMLHttpRequest()
  x.open('GET', url, false)
  x.responseType = 'arraybuffer'
  try {
    x.send()
  } catch {
    return undefined
  }
  return x.status === 200 ? new Uint8Array(x.response as ArrayBuffer) : undefined
}

// Packages' files, by the path their version was unpacked under
// (PKG_ROOT/<namespace>/<name>/<version>/...), never read through Files.
const PKG_ROOT = '/@hearth-packages'
const pkgFiles = new Map<string, Uint8Array>()
const pkgDirs = new Map<string, string | undefined>()

// A package spec as the compiler hands it to the registry.
type PackageSpec = { namespace: string; name: string; version: string }
type Untar = { untar: (data: Uint8Array, cb: (path: string, data: Uint8Array, mtime: number) => void) => void }
const specPart = /^[a-z0-9][a-z0-9_.-]{0,63}$/

// resolvePackage is the compiler's package registry: the version's folder,
// its archive fetched from Hearth's mirror and unpacked into memory the
// first time; undefined when Hearth does not have it (the compiler then
// reports the package as not found, and the server's message, read
// from the answer, is kept for the diagnostics).
let packageError = ''
function resolvePackage(ctx: Untar, spec: PackageSpec): string | undefined {
  const id = `${spec.namespace}/${spec.name}/${spec.version}`
  if (pkgDirs.has(id)) return pkgDirs.get(id)
  if (![spec.namespace, spec.name, spec.version].every((p) => specPart.test(p))) return undefined
  const x = new XMLHttpRequest()
  x.open('GET', `/api/v1/typst/packages/${id}`, false)
  x.responseType = 'arraybuffer'
  let dir: string | undefined
  try {
    x.send()
    if (x.status === 200) {
      dir = `${PKG_ROOT}/${id}`
      ctx.untar(new Uint8Array(x.response as ArrayBuffer), (p, data) => {
        const clean = p.split('/').filter((s) => s && s !== '.' && s !== '..').join('/')
        if (clean) pkgFiles.set(`${dir}/${clean}`, data)
      })
    } else {
      packageError = `@${spec.namespace}/${spec.name}:${spec.version}: ` + (() => {
        try { return (JSON.parse(new TextDecoder().decode(x.response as ArrayBuffer)) as { detail?: string }).detail ?? x.statusText } catch { return x.statusText }
      })()
    }
  } catch {
    packageError = 'the package could not be fetched from Hearth'
  }
  pkgDirs.set(id, dir)
  return dir
}

function read(path: string): Uint8Array | undefined {
  if (path.startsWith(PKG_ROOT + '/')) return pkgFiles.get(path)
  if (files.has(path)) return files.get(path)
  const url = fileURL(source, path)
  const data = url === null ? undefined : readSync(url)
  files.set(path, data)
  return data
}

// FontEntry is one bundled font in fonts.json (scripts/typst-fonts.mjs).
type FontEntry = { file: string; sha256: string; font: unknown }

async function start() {
  const [c, , list, order] = await Promise.all([
    initCompiler({ module_or_path: given?.compiler ?? compilerWasm }),
    initRenderer({ module_or_path: given?.renderer ?? rendererWasm }),
    fetch(fontsURL).then((r) => {
      if (!r.ok) throw new Error(`the font list could not be loaded (${r.status})`)
      return r.json() as Promise<FontEntry[]>
    }),
    fetch('/api/v1/typst/fonts').then((r) => {
      if (!r.ok) throw new Error(`the font order could not be loaded (${r.status})`)
      return r.json() as Promise<{ files: string[]; shared?: string[] }>
    }),
  ])
  const fonts = serverOrder(list, order.files)
  wasmMemory = c.memory
  // wasm-bindgen keeps the module it instantiated on its init function.
  if (!given) {
    const compiled = (init: unknown) => (init as { __wbindgen_wasm_module?: WebAssembly.Module }).__wbindgen_wasm_module
    const compilerModule = compiled(initCompiler), rendererModule = compiled(initRenderer)
    if (compilerModule && rendererModule) made = { compiler: compilerModule, renderer: rendererModule }
  }
  const b = new C.TypstCompilerBuilder()
  // A file is "unchanged" (its stamp) until the page says otherwise. Every
  // path is taken for a file (a folder is never read), so a missing one
  // is reported by the read, not as "is a directory".
  await b.set_access_model({}, (p: string) => stamps.get(p) ?? 1, () => true, (p: string) => p, (p: string) => read(p))
  await b.set_package_registry({}, function (this: Untar, spec: PackageSpec) {
    return resolvePackage(this, spec)
  })
  for (const f of fonts) {
    await b.add_lazy_font(f.font, () => {
      const data = readSync(__TYPST_FONTS__ + f.file)
      if (!data) throw new Error(`font ${f.file} could not be loaded`)
      return data
    })
  }
  // Fonts for everyone an admin added, after the bundled ones, in the
  // server's order.
  for (const n of order.shared ?? []) {
    const data = readSync('/api/v1/typst/shared-fonts/' + encodeURIComponent(n))
    if (data) await b.add_raw_font(data)
  }
  // The person's own fonts (font files in the document's folder and its
  // "fonts" folder, as typst.app uses a project's): after the bundled
  // ones, in the order of their names, as the server adds them.
  for (const p of [...(source.fonts ?? [])].sort()) {
    const url = fileURL(source, '/' + p)
    const data = url && readSync(url)
    if (data) await b.add_raw_font(data)
  }
  compiler = await b.build()
  incr = compiler.create_incr_server()
  renderer = await new R.TypstRendererBuilder().build()
  session = renderer.create_session()
}

// diagnostics turns the compiler's ("2:1-2:7", 0-based) into 1-based
// lines and columns with an end, and says packages plainly.
type Raw = { path: string; range: string; severity: string; message: string }
function diagnostics(raw: Raw[] | undefined): Diagnostic[] {
  return (raw ?? []).map((d) => {
    const m = /^(\d+):(\d+)-(\d+):(\d+)$/.exec(d.range) ?? ['', '0', '0', '0', '0']
    let message = d.message.replace(/, hints: .*$/s, '')
    // A package Hearth could not give: the server's reason, not typst's
    // "not found" for an empty registry.
    if (/package/.test(message) && /not found|download/.test(message) && packageError) message = packageError
    return {
      file: d.path.replace(/^\//, ''), severity: d.severity === 'warning' ? 'warning' : 'error', message,
      line: +m[1] + 1, column: +m[2] + 1, endLine: +m[3] + 1, endColumn: +m[4] + 1,
    }
  })
}

let ready: Promise<void> | null = null

async function handle(m: Request): Promise<Response> {
  // The source comes first (preview.ts): the compiler is built knowing
  // the person's fonts.
  if (m.kind === 'source' && !ready) {
    source = m.source
    given = m.modules
  }
  ready ??= start()
  await ready
  if (!compiler || !incr || !renderer || !session) throw new Error('the compiler did not start')
  switch (m.kind) {
    case 'source':
      // A new folder or share: what was read for the last is forgotten.
      source = m.source
      files.clear()
      compiler.reset_shadow()
      incr.reset()
      if (made) {
        const modules = made
        made = undefined
        return { kind: 'ok', modules }
      }
      return { kind: 'ok' }
    case 'changed':
      for (const p of m.paths) {
        const key = '/' + p.replace(/^\/+/, '')
        files.delete(key)
        stamps.set(key, (stamps.get(key) ?? 1) + 1)
      }
      return { kind: 'ok' }
    case 'compile': {
      const t0 = performance.now()
      compiler.add_source('/' + m.main, m.text)
      const r = compiler.incr_compile('/' + m.main, null, incr, 3) as { result?: Uint8Array; diagnostics?: Raw[] }
      const diags = diagnostics(r.diagnostics)
      if (r.result) renderer.manipulate_data(session, 'merge', r.result)
      const info = session.pages_info
      const pages: { w: number; h: number }[] = []
      for (let i = 0; i < info.page_count; i++) {
        const p = info.page(i)
        pages.push({ w: p.width_pt, h: p.height_pt })
      }
      return { kind: 'compiled', seq: m.seq, ok: !!r.result, pages, diagnostics: diags, ms: performance.now() - t0, memory: wasmMemory?.buffer.byteLength ?? 0 }
    }
    case 'textmap':
      // The SVG string is read here and dropped; it never reaches a page.
      return { kind: 'textmap', pages: runsOf(renderer.svg_data(session)) }
    case 'draw': {
      const p = session.pages_info.page(m.page)
      const canvas = new OffscreenCanvas(Math.max(1, Math.ceil(p.width_pt * m.scale)), Math.max(1, Math.ceil(p.height_pt * m.scale)))
      const opts = new R.RenderPageImageOptions()
      opts.page_off = m.page
      opts.pixel_per_pt = m.scale
      opts.background_color = '#ffffff'
      await renderer.render_page_to_canvas(session, canvas.getContext('2d'), opts)
      return { kind: 'drawn', page: m.page, scale: m.scale, bitmap: canvas.transferToImageBitmap() }
    }
  }
}

self.onmessage = (e: MessageEvent<Request & { id: number }>) => {
  const { id } = e.data
  handle(e.data).then(
    (res) => {
      const transfer: Transferable[] = res.kind === 'drawn' ? [res.bitmap]  : []
      postMessage({ id, ok: true, res }, { transfer })
    },
    (err) => postMessage({ id, ok: false, error: err instanceof Error ? err.message : String(err) }),
  )
}
