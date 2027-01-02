// The page's side of Talk's crypto worker (worker.ts): one worker per tab,
// made when Talk first opens, every call typed. Nothing cryptographic
// happens on the page.
import { csrfToken } from '../../api/client'
import workerUrl from './worker.ts?worker&url'
import type { Calls } from './worker'

// The page enforces Trusted Types: the worker's script URL comes from the
// policy "hearth-talk-worker" (named in the page's CSP), which accepts this
// worker and nothing else.
type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const tt = (globalThis as { trustedTypes?: TT }).trustedTypes
// Made once: the browser refuses a second one of the same name, and a
// worker that stopped is started again.
const policy = tt?.createPolicy('hearth-talk-worker', {
  createScriptURL: (u) => {
    if (u !== workerUrl) throw new TypeError('hearth-talk-worker: only the Talk worker')
    return u
  },
})

let worker: Worker | null = null
let seq = 0
const waiting = new Map<number, { resolve: (v: unknown) => void; reject: (e: Error) => void }>()

// TalkCryptError is a refusal from the worker (or the key calls it made),
// with the server's code when there was one.
export class TalkCryptError extends Error {
  constructor(message: string, readonly code = '', readonly status = 0) {
    super(message)
  }
}

function start(): Worker {
  if (worker) return worker
  worker = new Worker((policy ? policy.createScriptURL(workerUrl) : workerUrl) as string, { type: 'module', name: 'hearth-talk' })
  worker.onmessage = (e: MessageEvent<{ id: number; ok: boolean; value?: unknown; error?: string; code?: string; status?: number }>) => {
    const w = waiting.get(e.data.id)
    if (!w) return
    waiting.delete(e.data.id)
    if (e.data.ok) w.resolve(e.data.value)
    else w.reject(new TalkCryptError(e.data.error ?? 'Talk could not open your messages', e.data.code, e.data.status))
  }
  worker.onerror = (e) => {
    for (const w of waiting.values()) w.reject(new TalkCryptError(e.message || 'The Talk worker stopped'))
    waiting.clear()
    worker = null
  }
  return worker
}

// call runs one of the worker's calls.
export function call<K extends keyof Calls>(name: K, args: Parameters<Calls[K]>[0]): Promise<Awaited<ReturnType<Calls[K]>>> {
  const w = start()
  const id = ++seq
  return new Promise((resolve, reject) => {
    waiting.set(id, { resolve: resolve as (v: unknown) => void, reject })
    w.postMessage({ id, name, args })
  })
}

// The session's CSRF token, for the calls the worker makes itself.
export const csrf = () => csrfToken()
