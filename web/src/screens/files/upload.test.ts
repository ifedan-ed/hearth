// The uploader's chunks: their size follows the line's speed, stays inside
// its bounds, and a resumed upload sends only what the server lacks. The
// network is a stand-in whose requests take as long as their bytes would
// on a line of a given speed.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CHUNK_MAX, CHUNK_MIN, PARALLEL, chunkSize, parseResume, resumeKey, uploadFile } from './upload'

const MiB = 1024 * 1024

/** What the stand-in server saw. */
type Seen = { puts: { n: number; size: number }[]; started: number; finished: number; dropped: string[] }

// tab stands in for the browser's Web Locks: taken says another tab
// holds the lock of this file's upload.
function tab(taken: boolean) {
  vi.stubGlobal('navigator', {
    locks: { request: (_name: string, _opt: unknown, fn: (lock: object | null) => unknown) => Promise.resolve(fn(taken ? null : {})) },
  })
}

// line stands in for the network: chunk requests (XHR) take their bytes'
// time at bytesPerSecond shared by the requests under way, and the
// upload's other calls (fetch) answer at once. have is what the server
// already holds of the upload.
// refuse, when set, is the code every chunk is refused with (409).
function line(bytesPerSecond: number, have: { n: number; size: number }[] = [], refuse = ''): Seen {
  const seen: Seen = { puts: [], started: 0, finished: 0, dropped: [] }
  let open = 0
  class FakeXHR {
    status = 0
    statusText = ''
    responseText = ''
    upload: { onprogress?: (e: { loaded: number }) => void } = {}
    onload?: () => void
    onerror?: () => void
    onabort?: () => void
    private url = ''
    open(_method: string, url: string) { this.url = url }
    setRequestHeader() {}
    abort() {}
    send(body: { size: number }) {
      open++
      // The share of the line a request has when it starts: enough for a
      // stand-in (the real line evens out as requests come and go).
      const ms = (body.size / (bytesPerSecond / Math.max(open, PARALLEL))) * 1000
      setTimeout(() => {
        open--
        seen.puts.push({ n: Number(new URL(this.url, 'http://x').pathname.split('/').pop()), size: body.size })
        this.upload.onprogress?.({ loaded: body.size })
        this.status = refuse ? 409 : 204
        this.responseText = refuse ? JSON.stringify({ code: refuse, message: 'refused' }) : ''
        this.onload?.()
      }, ms)
    }
  }
  vi.stubGlobal('XMLHttpRequest', FakeXHR)
  vi.stubGlobal('fetch', async (url: string, init: { method: string }) => {
    const json = (status: number, data: unknown) => ({ status, statusText: '', headers: new Headers(), json: async () => data, text: async () => JSON.stringify(data) })
    if (init.method === 'POST' && url.endsWith('/files/uploads?inPlace=true')) { seen.started++; return json(201, {}) }
    if (init.method === 'POST' && url.endsWith('/finish')) { seen.finished++; return json(200, { id: 1 }) }
    if (init.method === 'GET') return json(200, { chunks: have })
    if (init.method === 'DELETE') { seen.dropped.push(url.split('/').pop()!); return json(204, {}) }
    return json(404, {})
  })
  return seen
}

// fileOf is a file of size bytes that holds none of them: only sizes
// matter here.
function fileOf(size: number): File {
  return { name: 'big.bin', size, lastModified: 1_700_000_000_000, slice: (a: number, b: number) => ({ size: b - a }) } as unknown as File
}

async function send(file: File): Promise<void> {
  const done = uploadFile(file, '/big.bin', { overwrite: false, signal: new AbortController().signal, onProgress: () => {} })
  await vi.runAllTimersAsync()
  await done
}

beforeEach(() => {
  vi.useFakeTimers()
  // The uploader measures with performance.now: the same faked clock.
  vi.spyOn(performance, 'now').mockImplementation(() => Date.now())
  localStorage.clear()
  tab(false)
})

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('chunk sizes', () => {
  it('stay between the bounds, in whole MiB', () => {
    expect(chunkSize(0, 1024 * MiB)).toBe(CHUNK_MIN)
    expect(chunkSize(1e6, 1024 * MiB)).toBe(CHUNK_MIN)
    expect(chunkSize(12.5e6, 1024 * MiB)).toBe(15 * MiB) // 100 Mbit/s: about four seconds a chunk
    expect(chunkSize(125e6, 1024 * MiB)).toBe(CHUNK_MAX)
    expect(chunkSize(1e12, 1024 * MiB)).toBe(CHUNK_MAX)
    // A proxy that caps a request at 100 MB lets every chunk through.
    expect(CHUNK_MAX).toBeLessThanOrEqual(50 * MiB)
  })
  it('grow with a file too large for ten thousand small chunks', () => {
    const big = 200 * 1024 * MiB // 200 GiB
    expect(chunkSize(0, big)).toBe(21 * MiB)
    expect(Math.ceil(big / chunkSize(0, big))).toBeLessThanOrEqual(10000)
    // Never past the largest chunk, whatever the file.
    expect(chunkSize(0, 1024 * big)).toBe(CHUNK_MAX)
  })
})

describe('a chunked upload', () => {
  it('sends larger chunks on a fast line', async () => {
    const seen = line(120e6) // about 1 Gbit/s
    const size = 1024 * MiB
    await send(fileOf(size))
    const sizes = seen.puts.sort((a, b) => a.n - b.n).map((p) => p.size)
    expect(sizes.reduce((a, b) => a + b, 0)).toBe(size)
    expect(seen.puts.map((p) => p.n)).toEqual(sizes.map((_, i) => i + 1))
    // The first chunks go before anything is measured; then they grow.
    expect(sizes.slice(0, PARALLEL)).toEqual(Array(PARALLEL).fill(CHUNK_MIN))
    expect(Math.max(...sizes)).toBe(CHUNK_MAX)
    expect(sizes.length).toBeLessThan(40) // 103 chunks of 10 MiB before
    expect(seen.finished).toBe(1)
    // Nothing is remembered once the upload is finished.
    expect(localStorage.length).toBe(0)
  })

  it('keeps small chunks on a slow line', async () => {
    const seen = line(1e6) // 8 Mbit/s
    const size = 45 * MiB
    await send(fileOf(size))
    expect(seen.puts.sort((a, b) => a.n - b.n).map((p) => p.size)).toEqual([10 * MiB, 10 * MiB, 10 * MiB, 10 * MiB, 5 * MiB])
  })

  it('resumes from the cuts it remembered, sending only what the server lacks', async () => {
    const file = fileOf(100 * MiB)
    // An earlier try cut three chunks; the second never arrived whole.
    localStorage.setItem(resumeKey(file, '/big.bin'), JSON.stringify({ id: 'web-abc', cuts: [10 * MiB, 20 * MiB, 68 * MiB] }))
    const seen = line(1e6, [{ n: 1, size: 10 * MiB }, { n: 2, size: 3 * MiB }, { n: 3, size: 48 * MiB }])
    await send(file)
    expect(seen.started).toBe(0) // the same upload goes on
    const puts = seen.puts.sort((a, b) => a.n - b.n)
    expect(puts.map((p) => p.n)).toEqual([2, 4, 5, 6, 7])
    expect(puts[0].size).toBe(10 * MiB)
    expect(puts.slice(1).reduce((s, p) => s + p.size, 0)).toBe(32 * MiB)
  })

  it('starts anew when what it remembered is not an upload of this file', async () => {
    const file = fileOf(30 * MiB)
    localStorage.setItem(resumeKey(file, '/big.bin'), JSON.stringify({ id: 'web-abc', cuts: [10 * MiB, 99 * MiB] }))
    const seen = line(1e6)
    await send(file)
    expect(seen.started).toBe(1)
    expect(seen.puts.map((p) => p.n).sort()).toEqual([1, 2, 3])
  })
})

describe('the same file in two tabs', () => {
  // Seen failing before the change: the second tab took the first one's
  // id and sent its own cut of the file under it.
  it('gets an upload of its own in the second tab, which leaves what is remembered alone', async () => {
    const file = fileOf(30 * MiB)
    const key = resumeKey(file, '/big.bin')
    const first = JSON.stringify({ id: 'web-first', cuts: [10 * MiB] })
    localStorage.setItem(key, first)
    tab(true)
    const seen = line(1e6, [{ n: 1, size: 10 * MiB }])
    await send(file)
    expect(seen.started).toBe(1) // not the first tab's upload
    expect(seen.puts.map((p) => p.n).sort()).toEqual([1, 2, 3])
    expect(localStorage.getItem(key)).toBe(first)
  })

  it('remembers nothing where the browser has no locks', async () => {
    vi.stubGlobal('navigator', {})
    const file = fileOf(30 * MiB)
    localStorage.setItem(resumeKey(file, '/big.bin'), JSON.stringify({ id: 'web-first', cuts: [10 * MiB] }))
    const seen = line(1e6, [{ n: 1, size: 10 * MiB }])
    await send(file)
    expect(seen.started).toBe(1)
    expect(localStorage.length).toBe(1)
  })

  it('forgets and drops an upload the server says can never be completed', async () => {
    const file = fileOf(30 * MiB)
    const key = resumeKey(file, '/big.bin')
    localStorage.setItem(key, JSON.stringify({ id: 'web-stuck', cuts: [10 * MiB] }))
    const seen = line(1e6, [], 'chunk_mismatch')
    const done = uploadFile(file, '/big.bin', { overwrite: false, signal: new AbortController().signal, onProgress: () => {} })
    const failed = expect(done).rejects.toMatchObject({ status: 409, code: 'chunk_mismatch' })
    await vi.runAllTimersAsync()
    await failed
    expect(seen.dropped).toEqual(['web-stuck'])
    expect(localStorage.getItem(key)).toBeNull() // the next try starts anew
  })
})

describe('a remembered upload', () => {
  it('is read back only when its cuts rise inside the file', () => {
    expect(parseResume(JSON.stringify({ id: 'a', cuts: [5, 9] }), 10)).toEqual({ id: 'a', cuts: [5, 9] })
    expect(parseResume(JSON.stringify({ id: 'a', cuts: [5, 5] }), 10)).toBeNull()
    expect(parseResume(JSON.stringify({ id: 'a', cuts: [5, 11] }), 10)).toBeNull()
    expect(parseResume('web-0123', 10)).toBeNull()
    expect(parseResume(null, 10)).toBeNull()
  })
})

describe('an upload whose answer was lost', () => {
  const small = () => ({ name: 'a.txt', size: 5, lastModified: 1_700_000_000_000 }) as unknown as File
  // The first try is stored but its answer never comes; the second is told
  // the name is taken. there is what the folder then holds.
  function lossy(there: object) {
    let tries = 0
    vi.stubGlobal('XMLHttpRequest', class {
      status = 0
      responseText = ''
      upload = {}
      onload?: () => void
      onerror?: () => void
      open() {}
      setRequestHeader() {}
      abort() {}
      send() {
        if (tries++ === 0) { this.onerror?.(); return }
        this.status = 409
        this.responseText = JSON.stringify({ code: 'exists', message: 'Something with this name is already there' })
        this.onload?.()
      }
    })
    vi.stubGlobal('fetch', async () => ({ ok: true, status: 200, statusText: '', headers: new Headers(), json: async () => there, text: async () => JSON.stringify(there) }))
  }
  it('is taken as done when the file there is the one sent', async () => {
    lossy({ isDir: false, size: 5, mtime: '2023-11-14T22:13:20Z' })
    await send(small())
  })
  it('is refused when another file has the name', async () => {
    lossy({ isDir: false, size: 6, mtime: '2023-11-14T22:13:20Z' })
    const done = uploadFile(small(), '/a.txt', { overwrite: false, signal: new AbortController().signal, onProgress: () => {} })
    const refused = expect(done).rejects.toMatchObject({ status: 409 })
    await vi.runAllTimersAsync()
    await refused
  })
})
