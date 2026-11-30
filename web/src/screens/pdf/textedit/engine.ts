// The page's side of the text editor's worker (./worker.ts): typed calls,
// the newest draft only (a draft laid out while another was in flight
// replaces the one waiting, so a fast typist never builds a queue), and
// the engine's layout times for the speed figures.
//
// A worker whose engine broke (a WebAssembly trap: the instance is
// unusable after it) is replaced by a new one, which opens the same
// version again; the call that broke it fails with EngineBroke, and the
// editor keeps the page's own text visible and says so at the block.
import type { Draft, Frame, TextBlock, Variants } from './model'
import workerUrl from './worker.ts?worker&url'

// The page enforces Trusted Types: a worker's script URL must come from a
// policy. "hearth-pdf-text-worker" (named in the page's CSP) accepts
// exactly this worker and nothing else.
type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const tt = (globalThis as { trustedTypes?: TT }).trustedTypes
let policy: { createScriptURL: (u: string) => unknown } | undefined

type Pending = { resolve: (v: unknown) => void; reject: (e: Error) => void }

// EngineBroke is the error of a call during which the engine broke.
export class EngineBroke extends Error {}

export type Engine = ReturnType<typeof makeEngine>

// makeEngine starts the worker. One per workspace; close() ends it.
export function makeEngine() {
  policy ??= tt?.createPolicy('hearth-pdf-text-worker', {
    createScriptURL: (u) => {
      if (u !== workerUrl) throw new TypeError('hearth-pdf-text-worker: only the text editor\'s worker')
      return u
    },
  })
  const pending = new Map<number, Pending>()
  let next = 1
  // The engine's milliseconds for each layout, newest last (at most 200).
  const times: number[] = []
  // The version last opened, opened again in a replacement worker.
  let opened: string | null = null
  let closed = false

  const start = () => {
    const w = new Worker((policy ? policy.createScriptURL(workerUrl) : workerUrl) as string, { type: 'module', name: 'hearth-pdf-text' })
    w.onmessage = (e: MessageEvent<{ id: number; ok: boolean; fatal?: boolean; value?: unknown; error?: string; ms: number }>) => {
      const p = pending.get(e.data.id)
      pending.delete(e.data.id)
      if (p) {
        if (e.data.ok) p.resolve(e.data.value)
        else p.reject(e.data.fatal ? new EngineBroke(e.data.error) : new Error(e.data.error))
      }
      if (e.data.fatal) restart()
    }
    return w
  }
  let worker = start()
  // restart replaces a broken worker: every call in flight fails, the new
  // worker opens the version the old one had.
  const restart = () => {
    worker.terminate()
    for (const p of pending.values()) p.reject(new EngineBroke('the editor stopped'))
    pending.clear()
    if (closed) return
    worker = start()
    if (opened) void call('open', { url: opened }).catch(() => {})
  }

  const call = <T>(name: string, args: Record<string, unknown>, timed = false) => new Promise<T>((resolve, reject) => {
    const id = next++
    const t0 = performance.now()
    pending.set(id, {
      resolve: (v) => {
        if (timed) {
          times.push(performance.now() - t0)
          if (times.length > 200) times.shift()
          // Each layout's round trip, for the speed test and the browser's tools.
          performance.measure('pdf-text-layout', { start: t0 })
        }
        resolve(v as T)
      },
      reject,
    })
    worker.postMessage({ id, call: name, args })
  })

  // The draft waiting while one is laid out, and who waits for it.
  let busy = false
  let waiting: { text: string; ranges: unknown[]; size?: number; frame?: Frame; resolve: (d: Draft | null) => void; reject: (e: Error) => void } | null = null
  const pump = async () => {
    if (busy || !waiting) return
    const w = waiting
    waiting = null
    busy = true
    try {
      w.resolve(await call<Draft>('layout', { text: w.text, ranges: w.ranges, size: w.size, frame: w.frame }, true))
    } catch (e) {
      w.reject(e as Error)
    } finally {
      busy = false
      void pump()
    }
  }

  return {
    // open makes url (one version of the file) the document.
    open: (url: string) => { opened = url; return call<null>('open', { url }) },
    blocks: (page: number) => call<TextBlock[]>('blocks', { page }),
    begin: (page: number, block: number) => call<{ block: TextBlock; variants: Variants }>('begin', { page, block }),
    end: () => call<null>('end', {}),
    // layout lays out a draft (size: the whole block in that size; frame:
    // in a box of the editor's choosing); a newer call before this one
    // started answers this one with null.
    layout: (text: string, ranges: unknown[], size?: number, frame?: Frame) => new Promise<Draft | null>((resolve, reject) => {
      waiting?.resolve(null)
      waiting = { text, ranges, size, frame, resolve, reject }
      void pump()
    }),
    // times are the layouts' round trips in milliseconds.
    times: () => [...times],
    close: () => { closed = true; worker.terminate(); for (const p of pending.values()) p.reject(new Error('closed')) },
  }
}
