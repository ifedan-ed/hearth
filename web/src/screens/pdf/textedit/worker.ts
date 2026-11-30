// The text editor's worker: the PDF engine's text model (pdf/text, built
// to WebAssembly into ./pkg by scripts/build-pdf-text.sh) on the open
// version of the file. It lists a page's blocks and lays out each draft
// with the engine's own paragraph rewrite, off the page's thread, so
// typing never waits for layout and the page never guesses metrics.
//
// Messages are {id, call, args}; answers {id, ok, value | error, ms}, ms
// being the engine's time for the call (performance.md records it).
// fatal is set when the engine itself broke (a WebAssembly trap, such as
// a panic in the engine): this worker's instance is unusable from then
// on, and the page starts a new worker.
import init, * as engine from './pkg/hearth_pdf_text.js'
import wasmUrl from './pkg/hearth_pdf_text_bg.wasm?url'
import type { Frame } from './model'

const ready = init({ module_or_path: wasmUrl })
// The version opened (or being opened), and its opening: a newer one is
// fetched and opened again.
let opened = ''
let opening: Promise<void> = Promise.resolve()

// The complete faces the server's engine embeds for a PDF's subset fonts
// (Hearth's /pdf-fonts: PDF_SERVER_FONTS_DIR, the Office core fonts),
// listed once per worker. A failed listing is asked again at the next
// block; until then drafts are laid out without them.
let serverFonts: Promise<unknown[]> | null = null

// offerServerFaces fetches the faces block `block` of page `page` names
// that the engine has not been given yet (the engine's own rule chooses
// them) and gives them to it, so the draft writes letters a subset lacks
// in the complete face, exactly as the save will. A block whose fonts the
// server does not have fetches nothing; the files are cached for good
// (their address is their hash).
async function offerServerFaces(page: number, block: number) {
  serverFonts ??= fetch('/api/v1/pdf-fonts', { credentials: 'include' })
    .then(async (r) => (r.ok ? ((await r.json()) as { fonts?: unknown[] }).fonts ?? [] : Promise.reject(new Error(String(r.status)))))
  let list: unknown[]
  try {
    list = await serverFonts
  } catch {
    serverFonts = null
    return
  }
  if (list.length === 0) return
  const wanted = JSON.parse(engine.server_faces_wanted(page, block, JSON.stringify(list))) as string[]
  await Promise.all(wanted.map(async (sha) => {
    const r = await fetch(`/api/v1/pdf-fonts/${sha}`, { credentials: 'include' })
    if (r.ok) engine.add_server_face(new Uint8Array(await r.arrayBuffer()))
  }))
}

type Call =
  | { call: 'open'; args: { url: string } }
  | { call: 'blocks'; args: { page: number } }
  | { call: 'begin'; args: { page: number; block: number } }
  | { call: 'layout'; args: { text: string; ranges: unknown[]; size?: number; frame?: Frame } }
  | { call: 'end'; args: Record<string, never> }

async function run(c: Call): Promise<unknown> {
  await ready
  switch (c.call) {
    case 'open': {
      // One opening of a version at a time: a second call for it waits for
      // the first (opening again would end the block being edited).
      if (opened !== c.args.url) {
        const url = c.args.url
        opened = url
        opening = (async () => {
          // The same address pdf.js loaded, so the browser's cache answers.
          const res = await fetch(url, { credentials: 'include' })
          if (!res.ok) throw new Error(`The file could not be read (${res.status})`)
          const bytes = new Uint8Array(await res.arrayBuffer())
          if (opened === url) engine.open(bytes)
        })()
        opening.catch(() => { if (opened === url) opened = '' })
      }
      await opening
      return null
    }
    case 'blocks': await opening; return JSON.parse(engine.blocks(c.args.page - 1))
    case 'begin':
      await opening
      await offerServerFaces(c.args.page - 1, c.args.block)
      return JSON.parse(engine.begin(c.args.page - 1, c.args.block))
    case 'layout': {
      const f = c.args.frame
      return JSON.parse(engine.layout(c.args.text, JSON.stringify(c.args.ranges), c.args.size ?? 0, f?.width ?? 0, f?.dx ?? 0, f?.align ?? ''))
    }
    case 'end': engine.end(); return null
  }
}

self.onmessage = async (e: MessageEvent<Call & { id: number }>) => {
  const { id } = e.data
  const t0 = performance.now()
  try {
    const value = await run(e.data)
    ;(self as unknown as Worker).postMessage({ id, ok: true, value, ms: performance.now() - t0 })
  } catch (err) {
    const fatal = err instanceof WebAssembly.RuntimeError
    ;(self as unknown as Worker).postMessage({ id, ok: false, fatal, error: err instanceof Error ? err.message : String(err), ms: performance.now() - t0 })
  }
}
