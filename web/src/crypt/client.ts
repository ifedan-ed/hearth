// The page's side of end-to-end encryption: one Web Worker (worker.ts)
// holds the Rust core (WebAssembly) and, once unlocked, the person's
// private keys, which never come back to the page. Everything here is a
// typed call into it; nothing cryptographic happens on the page itself.
//
// The worker is made on first use, so screens without encryption never
// load the core.
import { ApiError } from '../api/client'
import { fromB64, toB64 } from '../lib/base64'
import workerUrl from './worker.ts?worker&url'
import type { Calls } from './worker'

// The page enforces Trusted Types: a worker's script URL must come from a
// policy. "hearth-crypt-worker" (named in the page's CSP) accepts exactly
// the encryption worker and nothing else.
type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const tt = (globalThis as { trustedTypes?: TT }).trustedTypes
let policy: { createScriptURL: (u: string) => unknown } | undefined

let worker: Worker | null = null
let seq = 0
const waiting = new Map<number, { resolve: (v: unknown) => void; reject: (e: Error) => void }>()

function start(): Worker {
  if (worker) return worker
  policy ??= tt?.createPolicy('hearth-crypt-worker', {
    createScriptURL: (u) => {
      if (u !== workerUrl) throw new TypeError('hearth-crypt-worker: only the encryption worker')
      return u
    },
  })
  worker = new Worker((policy ? policy.createScriptURL(workerUrl) : workerUrl) as string, { type: 'module', name: 'hearth-crypt' })
  worker.onmessage = (e: MessageEvent<{ id: number; ok: boolean; value?: unknown; error?: string }>) => {
    const w = waiting.get(e.data.id)
    if (!w) return
    waiting.delete(e.data.id)
    if (e.data.ok) w.resolve(e.data.value)
    else w.reject(new CryptError(e.data.error ?? 'Encryption failed'))
  }
  worker.onerror = (e) => {
    for (const w of waiting.values()) w.reject(new CryptError(e.message || 'The encryption worker stopped'))
    waiting.clear()
    worker = null
  }
  return worker
}

// CryptError is any refusal from the core: a wrong passphrase, a file or
// metadata that does not authenticate. Its message is for people, shown as
// any refusal from the server is.
export class CryptError extends ApiError {
  constructor(message: string) {
    super(0, 'crypt', message)
  }
}

// faultOf splits a refusal from the worker, "<code>: <message>".
export function faultOf(e: unknown): { code: string; message: string } {
  const m = e instanceof Error ? e.message : String(e)
  const f = /^([a-z_]+): (.*)$/s.exec(m)
  return f ? { code: f[1], message: f[2] } : { code: 'error', message: m }
}

// call runs one of the worker's calls (worker.ts, Calls).
export function call<K extends keyof Calls>(name: K, args: Parameters<Calls[K]>[0], transfer: Transferable[] = []): Promise<Awaited<ReturnType<Calls[K]>>> {
  const w = start()
  const id = ++seq
  return new Promise((resolve, reject) => {
    waiting.set(id, { resolve: resolve as (v: unknown) => void, reject })
    w.postMessage({ id, name, args }, transfer)
  })
}

// Base64 as the API carries bytes (lib/base64), for the screens that use
// this client.
export { toB64, fromB64 }

// A random server name for a file or folder in an end-to-end folder: 32
// hex digits, the only names the server accepts there.
export function randomName(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (x) => x.toString(16).padStart(2, '0')).join('')
}
