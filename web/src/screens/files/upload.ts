// Uploads: small files in one request, large ones in chunks sent a few at
// a time and resumable. A chunked upload's id is remembered per file (name,
// size, last change, target), so sending the same file again after a
// dropped connection or a reload asks the server which chunks it has and
// sends only the rest.
import { api, ApiError, csrfToken, sendWithProgress, type Progress } from '../../api/client'

export const CHUNK = 10 * 1024 * 1024
export const PARALLEL = 3
const RETRIES = 4

// planChunks numbers the chunks of a file of size bytes (from 1, as the
// server counts them), each with its byte range.
export function planChunks(size: number, chunk = CHUNK): { n: number; start: number; end: number }[] {
  const out = []
  for (let start = 0, n = 1; start < size || (size === 0 && n === 1); start += chunk, n++) {
    out.push({ n, start, end: Math.min(size, start + chunk) })
    if (size === 0) break
  }
  return out
}

// missing are the planned chunks the server does not have yet (or has at
// another size: a chunk cut short is sent again).
export function missing(plan: ReturnType<typeof planChunks>, have: { n: number; size: number }[]) {
  const got = new Map(have.map((c) => [c.n, c.size]))
  return plan.filter((c) => got.get(c.n) !== c.end - c.start)
}

// resumeKey names one file going to one place, for remembering its upload.
export function resumeKey(file: { name: string; size: number; lastModified: number }, dest: string): string {
  return `hearth-upload:${dest}:${file.size}:${file.lastModified}`
}

function remember(key: string, id: string | null) {
  try {
    if (id) localStorage.setItem(key, id)
    else localStorage.removeItem(key)
  } catch {
    /* private mode: no resuming across reloads, uploads still work */
  }
}

function recall(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function newID(): string {
  const b = crypto.getRandomValues(new Uint8Array(12))
  return 'web-' + Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}

export type { Progress }

// put sends bytes with progress.
async function put(url: string, body: Blob, onProgress: Progress, signal: AbortSignal): Promise<void> {
  const r = await sendWithProgress('PUT', url, body, { 'X-CSRF-Token': csrfToken() }, onProgress, signal)
  if (r.status >= 200 && r.status < 300) return
  let code = 'error'
  let message = r.statusText
  try {
    const d = JSON.parse(r.text)
    code = d.code ?? code
    message = d.message ?? message
  } catch {
    /* not JSON */
  }
  throw new ApiError(r.status, code, message)
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

// retry runs fn again after a lost connection or a server error, waiting
// longer each time; refusals (4xx) are not retried.
async function retry<T>(fn: () => Promise<T>, signal: AbortSignal): Promise<T> {
  for (let i = 0; ; i++) {
    try {
      return await fn()
    } catch (e) {
      const transient = e instanceof ApiError && (e.status === 0 || e.status >= 500)
      if (!transient || i >= RETRIES || signal.aborted) throw e
      await sleep(500 * 2 ** i)
    }
  }
}

export type UploadOptions = { overwrite: boolean; signal: AbortSignal; onProgress: Progress; chunk?: number }

// uploadFile sends file to dest and resolves with the stored item.
export async function uploadFile(file: File, dest: string, opt: UploadOptions): Promise<unknown> {
  const mtime = Math.floor(file.lastModified / 1000)
  const chunk = opt.chunk ?? CHUNK
  if (file.size <= chunk) {
    const url = `/api/v1/files/content?path=${encodeURIComponent(dest)}&mtime=${mtime}&overwrite=${opt.overwrite}`
    await retry(() => put(url, file, opt.onProgress, opt.signal), opt.signal)
    return
  }
  const key = resumeKey(file, dest)
  const plan = planChunks(file.size, chunk)
  let id = recall(key)
  let have: { n: number; size: number }[] = []
  if (id) {
    try {
      have = (await api<{ chunks: { n: number; size: number }[] }>('GET', `/files/uploads/${id}`)).chunks ?? []
    } catch {
      id = null
    }
  }
  if (!id) {
    id = newID()
    await api('POST', '/files/uploads', { id, path: dest, size: file.size })
    remember(key, id)
  }
  const todo = missing(plan, have)
  const sent = new Map<number, number>()
  const already = file.size - todo.reduce((s, c) => s + (c.end - c.start), 0)
  const report = () => opt.onProgress(already + [...sent.values()].reduce((a, b) => a + b, 0))
  report()
  let next = 0
  const worker = async () => {
    while (next < todo.length) {
      const c = todo[next++]
      await retry(
        () => put(`/api/v1/files/uploads/${id}/${c.n}`, file.slice(c.start, c.end), (b) => {
          sent.set(c.n, b)
          report()
        }, opt.signal),
        opt.signal,
      )
      sent.set(c.n, c.end - c.start)
      report()
    }
  }
  await Promise.all(Array.from({ length: Math.min(PARALLEL, todo.length) }, worker))
  const done = await api('POST', `/files/uploads/${id}/finish`, { size: file.size, mtime, overwrite: opt.overwrite })
  remember(key, null)
  return done
}
