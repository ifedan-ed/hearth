// The one way the web app talks to Hearth's API: JSON in and out, the
// session's CSRF token on every changing request, and the API's error
// shape turned into ApiError. Two answers are handled here for every
// screen: confirm_required opens the password prompt and retries once, and
// a lost session sends the app back to sign-in.
import type { components } from './schema'
import { forget } from '../lib/seen'
import { seenBuild } from '../lib/stale'

export type Schemas = components['schemas']
export type Boot = Schemas['Boot']
export type User = Schemas['User']

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    // details: the refusal's facts, when the server sends them (a space's
    // address with the refusal to delete its library from Files).
    readonly details?: Record<string, unknown>,
  ) {
    super(message)
  }
}

let csrf = ''
export function setCsrf(token: string | undefined) {
  csrf = token ?? ''
}
export function csrfToken() {
  return csrf
}

// Hooks the shell installs: the password prompt, and what to do when the
// session is gone.
type Hooks = { confirm: () => Promise<boolean>; signedOut: () => void }
let hooks: Hooks = { confirm: async () => false, signedOut: () => location.assign('/') }
export function setHooks(h: Hooks) {
  hooks = h
}

// raw: a body sent as it is; type: its Content-Type (JSON when not given);
// headers: request conditions such as If-Match (an editor's save);
// onProgress: told the bytes sent so far of a raw body (an upload worth
// watching), which then goes through XHR, as fetch cannot report it;
// signal: stops the request (a long job the person cancelled; the
// server's work stops with the request's context);
// keepalive: the request outlives the page (its body under 64 KB).
type Options = { raw?: BodyInit; type?: string; headers?: Record<string, string>; retried?: boolean; onProgress?: Progress; signal?: AbortSignal; keepalive?: boolean }

export type Progress = (sent: number) => void

export async function api<T = void>(method: string, path: string, body?: unknown, opts: Options = {}): Promise<T> {
  const headers: Record<string, string> = { ...opts.headers }
  let payload: BodyInit | undefined = opts.raw
  if (body !== undefined) {
    payload = JSON.stringify(body)
  }
  if (payload !== undefined) headers['Content-Type'] = opts.type ?? 'application/json'
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf
  let status: number
  let statusText: string
  let data: Record<string, unknown>
  if (opts.onProgress && payload instanceof Blob) {
    const r = await sendWithProgress(method, '/api/v1' + path, payload, headers, opts.onProgress, opts.signal)
    status = r.status
    statusText = r.statusText
    data = parse(r.text)
  } else {
    const res = await fetch('/api/v1' + path, { method, headers, body: payload, credentials: 'same-origin', signal: opts.signal, keepalive: opts.keepalive })
    status = res.status
    statusText = res.statusText
    // The app's build on the server now: a newer one than this page's
    // is taken at the next move to another screen (lib/stale.ts).
    seenBuild(res.headers.get('X-Hearth-Web'))
    data = status === 204 || status === 202 ? {} : await res.json().catch(() => ({}))
  }
  if (method !== 'GET' && status < 300) forget(path.split('/')[1] + ':')
  if (status === 204 || status === 202) return undefined as T
  if (status >= 200 && status < 300) {
    if (data && typeof data.csrf === 'string' && data.csrf) setCsrf(data.csrf)
    return data as T
  }
  const err = new ApiError(status, typeof data.code === 'string' ? data.code : 'error', typeof data.message === 'string' ? data.message : statusText,
    data.details && typeof data.details === 'object' ? (data.details as Record<string, unknown>) : undefined)
  if (err.code === 'confirm_required' && !opts.retried) {
    if (await hooks.confirm()) return api<T>(method, path, body, { ...opts, retried: true })
  }
  // Only "unauthorized" means the session is gone; other 401s are a wrong
  // password or code, shown where it was typed.
  if (err.code === 'unauthorized') hooks.signedOut()
  throw err
}

function parse(text: string): Record<string, unknown> {
  try {
    const d = JSON.parse(text)
    return d && typeof d === 'object' ? d : {}
  } catch {
    return {}
  }
}

// sendWithProgress sends a body through XHR, reporting the bytes sent,
// and resolves with the answer whatever its status (the caller reads it).
// A lost connection rejects with ApiError status 0; an abort with
// AbortError.
export function sendWithProgress(method: string, url: string, body: Blob, headers: Record<string, string>, onProgress: Progress, signal?: AbortSignal): Promise<{ status: number; statusText: string; text: string }> {
  return new Promise((resolve, reject) => {
    const x = new XMLHttpRequest()
    x.open(method, url)
    for (const [k, v] of Object.entries(headers)) x.setRequestHeader(k, v)
    x.upload.onprogress = (e) => onProgress(e.loaded)
    x.onload = () => resolve({ status: x.status, statusText: x.statusText, text: x.responseText })
    x.onerror = () => reject(new ApiError(0, 'network', 'Connection lost'))
    x.onabort = () => reject(new DOMException('Aborted', 'AbortError'))
    signal?.addEventListener('abort', () => x.abort(), { once: true })
    x.send(body)
  })
}
