// Uploads: small files in one request, large ones in chunks sent a few at
// a time and resumable. A chunked upload's id and the places it was cut
// are remembered per file (name, size, last change, target), so sending
// the same file again after a dropped connection or a reload asks the
// server which chunks it has and sends only the rest. Every chunk says
// where it lies in the file (inPlace, offset), so the server can put the
// file together as the chunks arrive.
//
// A remembered upload belongs to one tab at a time (alone, a Web Lock
// named by the file and its target): the server takes one cut of a file
// under one id, and two tabs sending the same file would each cut it
// their own way as their speeds differ, each refusing the other's chunks.
// So a second tab sending the same file to the same place gets an upload
// of its own, which it neither reads from nor writes to what is
// remembered. Where the browser has no Web Locks (a page not served over
// HTTPS) no tab can know it is alone, and nothing is remembered: every
// upload is new. And should the server ever refuse a remembered upload
// as one that can no longer be completed, it is forgotten and dropped,
// so the next try starts anew instead of meeting the same refusal.
//
// A chunk's size follows the line (chunkSize): every chunk costs one
// round trip and the server's flush to disk before the next can start, a
// fixed pause that 10 MiB chunks pay often on a fast line (measured in
// docs/performance.md, "Transfer speed": 13% of a 1 Gbit/s line). A slow
// line keeps small chunks, so a dropped connection never loses much.
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'
import { sendWithProgress, type Progress } from '../../api/progress'

const MiB = 1024 * 1024
// CHUNK_MIN is the smallest chunk, and the largest file sent in one
// request. CHUNK_MAX stays under 50 MiB, so a chunk passes a proxy that
// caps a request at 100 MB.
export const CHUNK_MIN = 10 * MiB
export const CHUNK_MAX = 48 * MiB
// PARALLEL chunks of one file go up at a time.
export const PARALLEL = 3
// CHUNK_SECONDS is how long one chunk should take at the measured speed.
const CHUNK_SECONDS = 4
// MAX_CHUNKS is the server's bound on the chunks of one upload.
const MAX_CHUNKS = 10000
const RETRIES = 4

/** One chunk: its number (from 1, as the server counts them) and byte range. */
export type Chunk = { n: number; start: number; end: number }

// chunkSize is the size of the next chunk of a file of fileSize bytes
// going up at bytesPerSecond (0: not measured yet): about CHUNK_SECONDS of
// one sender's share of the line, between CHUNK_MIN and CHUNK_MAX, in
// whole MiB. A file too large for MAX_CHUNKS chunks of CHUNK_MIN gets
// larger ones from the start.
export function chunkSize(bytesPerSecond: number, fileSize: number): number {
  const floor = Math.min(CHUNK_MAX, Math.max(CHUNK_MIN, Math.ceil(fileSize / (MAX_CHUNKS - 1) / MiB) * MiB))
  const want = Math.floor((bytesPerSecond * CHUNK_SECONDS) / PARALLEL / MiB) * MiB
  return Math.min(CHUNK_MAX, Math.max(floor, want))
}

// chunksOf are the chunks an upload was cut into so far: cuts[i] is where
// chunk i+1 ends.
export function chunksOf(cuts: number[]): Chunk[] {
  return cuts.map((end, i) => ({ n: i + 1, start: i ? cuts[i - 1] : 0, end }))
}

// missing are the chunks the server does not have yet (or has at another
// size: a chunk cut short is sent again).
export function missing(plan: Chunk[], have: { n: number; size: number }[]): Chunk[] {
  const got = new Map(have.map((c) => [c.n, c.size]))
  return plan.filter((c) => got.get(c.n) !== c.end - c.start)
}

// resumeKey names one file going to one place, for remembering its upload.
export function resumeKey(file: { name: string; size: number; lastModified: number }, dest: string): string {
  return `hearth-upload:${dest}:${file.size}:${file.lastModified}`
}

/** What is remembered of an upload under way: the server's id and the cuts made. */
export type Resume = { id: string; cuts: number[] }

// parseResume reads a remembered upload of a file of size bytes; null for
// anything that is not one (cuts must rise and stay inside the file).
export function parseResume(raw: string | null, size: number): Resume | null {
  if (!raw) return null
  try {
    const v = JSON.parse(raw) as Resume
    if (typeof v.id !== 'string' || !Array.isArray(v.cuts)) return null
    let last = 0
    for (const c of v.cuts) {
      if (!Number.isInteger(c) || c <= last || c > size) return null
      last = c
    }
    return { id: v.id, cuts: v.cuts }
  } catch {
    return null
  }
}

function remember(key: string, r: Resume | null) {
  try {
    if (r) localStorage.setItem(key, JSON.stringify(r))
    else localStorage.removeItem(key)
  } catch {
    /* private mode: no resuming across reloads, uploads still work */
  }
}

function recall(key: string, size: number): Resume | null {
  try {
    return parseResume(localStorage.getItem(key), size)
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
  let message = ''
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

/** Where an upload's chunks go, and what is known of it already. */
export type Door = {
  /** The cuts made so far (an earlier try's, or none); new ones are added. */
  cuts: number[]
  /** The chunks the server holds. */
  have: { n: number; size: number }[]
  /** A chunk's address. */
  url: (c: Chunk) => string
  /** Told after each new cut, before its chunk goes (to remember it). */
  onCut?: () => void
}

// sendChunks sends what the server lacks of file through door, PARALLEL
// chunks at a time: first the chunks cut before that did not arrive, then
// the rest of the file, cut as it goes at the size the measured speed
// asks for (chunkSize). The signed-in uploader and a public link's use
// it, each with its own start and finish.
export async function sendChunks(file: File, door: Door, opt: Pick<UploadOptions, 'signal' | 'onProgress'>): Promise<void> {
  const { cuts } = door
  const again = missing(chunksOf(cuts), door.have)
  const cut = cuts.length ? cuts[cuts.length - 1] : 0
  const already = cut - again.reduce((s, c) => s + (c.end - c.start), 0)
  const sent = new Map<number, number>()
  const sentNow = () => [...sent.values()].reduce((a, b) => a + b, 0)
  const report = () => opt.onProgress(already + sentNow())
  report()
  // The speed of this run so far, all senders together; 0 until a second
  // has passed (a first moment says nothing about the line).
  const began = performance.now()
  const speed = () => {
    const s = (performance.now() - began) / 1000
    return s < 1 ? 0 : sentNow() / s
  }
  // next is the next chunk to send: one to send again, or a new one cut
  // off the rest of the file. The cut is told before the chunk goes, so
  // a resume knows every chunk.
  const next = (): Chunk | undefined => {
    const c = again.shift()
    if (c) return c
    const start = cuts.length ? cuts[cuts.length - 1] : 0
    if (start >= file.size) return undefined
    const end = Math.min(file.size, start + chunkSize(speed(), file.size))
    cuts.push(end)
    door.onCut?.()
    return { n: cuts.length, start, end }
  }
  const worker = async () => {
    for (let c = next(); c; c = next()) {
      const { n, start, end } = c
      await retry(
        () => put(door.url(c), file.slice(start, end), (b) => {
          sent.set(n, b)
          report()
        }, opt.signal),
        opt.signal,
      )
      sent.set(n, end - start)
      report()
    }
  }
  await Promise.all(Array.from({ length: PARALLEL }, worker))
}

export type UploadOptions = { overwrite: boolean; signal: AbortSignal; onProgress: Progress }

// alone runs fn holding the lock named key, if no other tab holds it: fn
// is told whether it does. The lock is the tab's until fn settles (the
// browser gives it back when the tab closes).
function alone<T>(key: string, fn: (mine: boolean) => Promise<T>): Promise<T> {
  if (!navigator.locks) return fn(false)
  return navigator.locks.request(key, { ifAvailable: true }, (lock) => fn(lock !== null)) as Promise<T>
}

// SPENT are the server's refusals that say an upload can never be
// completed as it is: a chunk that does not fit the chunks it has, chunks
// that do not make the file, or a finish already under way elsewhere.
const SPENT = new Set(['chunk_mismatch', 'upload_incomplete', 'upload_finishing'])

// landed says whether dest already is this file as sent (its size and
// date): an upload whose answer was lost on the way had arrived.
async function landed(file: File, dest: string, mtime: number): Promise<boolean> {
  const it = await api<Schemas['FileItem']>('GET', `/files/stat?path=${encodeURIComponent(dest)}`).catch(() => null)
  return !!it && !it.isDir && it.size === file.size && Math.floor(Date.parse(it.mtime) / 1000) === mtime
}

// uploadFile sends file to dest and resolves with the stored item.
export async function uploadFile(file: File, dest: string, opt: UploadOptions): Promise<unknown> {
  const mtime = Math.floor(file.lastModified / 1000)
  if (file.size <= CHUNK_MIN) {
    const url = `/api/v1/files/content?path=${encodeURIComponent(dest)}&mtime=${mtime}&overwrite=${opt.overwrite}`
    let tries = 0
    try {
      await retry(() => { tries++; return put(url, file, opt.onProgress, opt.signal) }, opt.signal)
    } catch (e) {
      // Sent again after a lost answer, it meets itself.
      if (tries === 1 || !(e instanceof ApiError && e.status === 409) || !(await landed(file, dest, mtime))) throw e
    }
    return
  }
  const key = resumeKey(file, dest)
  return alone(key, (mine) => sendChunked(file, dest, mtime, mine ? key : null, opt))
}

// sendChunked sends a large file in chunks. key is where the upload is
// remembered, for the one tab that may resume it; null for an upload
// nothing remembers.
async function sendChunked(file: File, dest: string, mtime: number, key: string | null, opt: UploadOptions): Promise<unknown> {
  let state = key ? recall(key, file.size) : null
  let have: { n: number; size: number }[] = []
  if (state) {
    try {
      have = (await api<{ chunks: { n: number; size: number }[] }>('GET', `/files/uploads/${state.id}`)).chunks ?? []
    } catch {
      // No longer there: put together already, or dropped.
      if (await landed(file, dest, mtime)) {
        remember(key!, null)
        return
      }
      state = null
    }
  }
  if (!state) {
    state = { id: newID(), cuts: [] }
    await api('POST', '/files/uploads?inPlace=true', { id: state.id, path: dest, size: file.size })
    if (key) remember(key, state)
  }
  const { id, cuts } = state
  try {
    await sendChunks(file, {
      cuts,
      have,
      url: (c) => `/api/v1/files/uploads/${id}/${c.n}?offset=${c.start}`,
      onCut: () => key && remember(key, state),
    }, opt)
    const done = await api('POST', `/files/uploads/${id}/finish`, { size: file.size, mtime, overwrite: opt.overwrite })
    if (key) remember(key, null)
    return done
  } catch (e) {
    if (!(e instanceof ApiError) && !opt.signal.aborted && await landed(file, dest, mtime)) {
      if (key) remember(key, null)
      return
    }
    if (e instanceof ApiError && e.status === 409 && SPENT.has(e.code)) {
      if (key) remember(key, null)
      // Its bytes count against the person's room until it is dropped.
      await api('DELETE', `/files/uploads/${id}`).catch(() => {})
    }
    throw e
  }
}
