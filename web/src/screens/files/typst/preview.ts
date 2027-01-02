// The page's side of the Typst preview: one worker (compiler.worker.ts)
// per open document, and what bounds it.
//
// - Typing never waits: update() only records the newest text. One
//   compile runs at a time; text typed meanwhile is compiled next, the
//   versions in between skipped.
// - A compile that runs past TIME_LIMIT (an endless loop) stops the
//   worker; one whose compiler memory passes MEMORY_LIMIT (a huge
//   allocation) does too. The limit counts from when the
//   compiler is ready: on a slow line its download alone takes longer.
//   Either is reported, and the next change starts a fresh worker. A
//   visitor of a shared document is bounded the same way: their browser
//   does the work, and nothing runs on the server.
import workerUrl from './compiler.worker.ts?worker&url'
import type { FileSource } from './access'
import type { Diagnostic, Modules, Page, Request, Response, Run } from './protocol'

export const TIME_LIMIT = 20_000
export const MEMORY_LIMIT = 1536 << 20

// What the preview shows: the last good pages, and the newest compile's
// diagnostics (or why the preview stopped).
export type Compiled = { pages: Page[]; diagnostics: Diagnostic[]; ms: number; stopped?: string; version: number }

// The page enforces Trusted Types: the worker's script URL comes from a
// policy that accepts exactly this worker ("hearth-typst-worker", named
// in the page's CSP).
type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const tt = (globalThis as { trustedTypes?: TT }).trustedTypes
let policy: { createScriptURL: (u: string) => unknown } | undefined

function newWorker(): Worker {
  policy ??= tt?.createPolicy('hearth-typst-worker', {
    createScriptURL: (u) => {
      if (u !== workerUrl) throw new TypeError('hearth-typst-worker: only the Typst worker')
      return u
    },
  })
  return new Worker((policy ? policy.createScriptURL(workerUrl) : workerUrl) as string, { type: 'module', name: 'hearth-typst' })
}

type Waiting = { resolve: (r: Response) => void; reject: (e: Error) => void }

// The compiler's and renderer's WebAssembly as the first worker compiled
// them, kept for the page's life and given to each new worker (a module
// is shared, not copied): opening a .typ file again then skips the
// compile, which Safari's engine repeats for every worker (about 400 ms
// for the compiler's 28 MB on the test machine, 2026-12-05).
let compiled: Modules | undefined

// What a request ends with when its worker was stopped or closed.
const ended = new Error('closed')

export class Previewer {
  private worker: Worker | null = null
  private seq = 0
  private waiting = new Map<number, Waiting>()
  private busy = false
  private pending: string | null = null
  private pages: Page[] = []
  private version = 0
  private stopped = false
  private closed = false
  // ready: the worker has the compiler and the fonts.
  private ready: Promise<void> = Promise.resolve()

  constructor(private main: string, private source: FileSource, private onCompiled: (c: Compiled) => void) {}

  // update compiles text as soon as the worker is free.
  update(text: string) {
    this.pending = text
    this.stopped = false
    if (!this.busy) void this.next()
  }

  // textmap is where the last good compile's text stands (textmap.ts),
  // worked out once per compile.
  private map: { version: number; pages: Promise<Run[][]> } | null = null
  textmap(): Promise<Run[][]> {
    if (!this.map || this.map.version !== this.version) {
      this.map = { version: this.version, pages: this.call({ kind: 'textmap' }).then((r) => (r.kind === 'textmap' ? r.pages : []), () => []) }
    }
    return this.map.pages
  }

  // draw draws a page of the last good compile at scale pixels per point.
  async draw(page: number, scale: number): Promise<ImageBitmap | null> {
    if (!this.worker) return null
    try {
      const r = await this.call({ kind: 'draw', page, scale })
      return r.kind === 'drawn' ? r.bitmap : null
    } catch {
      return null
    }
  }

  // close ends it for good: nothing starts a worker again.
  close() {
    this.closed = true
    this.end()
  }

  private end() {
    this.worker?.terminate()
    this.worker = null
    for (const w of this.waiting.values()) w.reject(ended)
    this.waiting.clear()
  }

  private start(): Worker {
    const w = newWorker()
    w.onmessage = (e: MessageEvent<{ id: number; ok: boolean; res?: Response; error?: string }>) => {
      const p = this.waiting.get(e.data.id)
      if (!p) return
      this.waiting.delete(e.data.id)
      if (e.data.ok && e.data.res) p.resolve(e.data.res)
      else p.reject(new Error(e.data.error))
    }
    w.onerror = (e) => this.stop(e.message || 'The preview stopped')
    this.worker = w
    this.ready = this.call({ kind: 'source', source: this.source, modules: compiled }).then(
      (r) => { if (r.kind === 'ok' && r.modules) compiled ??= r.modules },
      // Stopped or closed before it answered: the next worker compiles.
      () => {},
    )
    return w
  }

  // reread has the worker read files of the folder again (one written or
  // added meanwhile), then compiles the document's current text.
  reread(paths: string[], text: string) {
    const again = () => this.update(text)
    void this.call({ kind: 'changed', paths }).then(again, again)
  }

  // call sends the worker a request (starting it when none runs).
  call(m: Request): Promise<Response> {
    if (this.closed) return Promise.reject(ended)
    const w = this.worker ?? this.start()
    const id = ++this.seq
    return new Promise((resolve, reject) => {
      this.waiting.set(id, { resolve, reject })
      w.postMessage({ ...m, id })
    })
  }

  private async next() {
    if (this.pending === null || this.stopped) return
    const text = this.pending
    this.pending = null
    this.busy = true
    let timer: ReturnType<typeof setTimeout> | undefined
    try {
      const made = this.call({ kind: 'compile', seq: this.seq, main: this.main, text })
      // (The compile's own failure is caught below, also while waiting here.)
      await Promise.race([this.ready, made])
      timer = setTimeout(() => this.stop(`The preview stopped: the document took longer than ${TIME_LIMIT / 1000} s`), TIME_LIMIT)
      const r = await made
      if (r.kind !== 'compiled') return
      if (r.ok) {
        this.pages = r.pages
        this.version++
      }
      this.onCompiled({ pages: this.pages, diagnostics: r.diagnostics, ms: r.ms, version: this.version })
      if (r.memory > MEMORY_LIMIT) this.stop(`The preview stopped: the document needs more than ${MEMORY_LIMIT >> 20} MB`)
    } catch (e) {
      // Stopped meanwhile (stop reported it) or closed; anything else, the
      // compiler did not start or broke, and that worker stays so.
      if (e !== ended) this.stop('The preview stopped')
    } finally {
      clearTimeout(timer)
      this.busy = false
    }
    void this.next()
  }

  // stop ends the worker (its memory with it) and says why; the next
  // change starts a new one.
  private stop(reason: string) {
    this.end()
    this.stopped = true
    this.pending = null
    this.onCompiled({ pages: this.pages, diagnostics: [], ms: 0, stopped: reason, version: this.version })
  }
}
